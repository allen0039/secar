package cd2

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"mgb-light/internal/delivery"
	"mgb-light/internal/delivery/cd2pb"
	"mgb-light/internal/domain"
	"mgb-light/internal/ed2k"
	"mgb-light/internal/fetch"
	"mgb-light/internal/store"
)

const (
	TargetID = delivery.TargetCloudDrive2

	// AuthModeToken uses a long-lived API token created in the CloudDrive2 UI.
	AuthModeToken = "token"
	// AuthModePassword exchanges the CloudDrive2 account login for a bearer
	// token through the public GetToken RPC and refreshes it when it expires.
	AuthModePassword = "password"

	// tokenRefreshMargin renews password-mode tokens slightly before they expire.
	tokenRefreshMargin = time.Minute
)

var jobLocks sync.Map

var ErrExplicitRetry = errors.New("delivery previously failed; explicit retry is required")

type Config struct {
	Endpoint string
	// AuthMode is AuthModeToken (default) or AuthModePassword.
	AuthMode string
	Token    string
	Username string
	Password string
	SaveRoot string
	Timeout  time.Duration
	Store    *store.Store
}

type Service struct {
	cfg    Config
	conn   *grpc.ClientConn
	client cd2pb.CloudDriveFileSrvClient
	auth   *authenticator
}

type ApplyResult struct {
	Job            *domain.DeliveryJob `json:"job"`
	Added          bool                `json:"added"`
	Duplicate      bool                `json:"duplicate"`
	ResultPath     string              `json:"result_path,omitempty"`
	RemoteState    string              `json:"remote_state,omitempty"`
	FailureMessage string              `json:"failure_message,omitempty"`
}

type Error struct {
	Kind      fetch.Kind
	Status    int
	Retryable bool
	Message   string
}

func (e *Error) Error() string { return e.Message }

func NewService(ctx context.Context, cfg Config) (*Service, error) {
	mode, err := normalizeAuthMode(cfg.AuthMode, cfg.Token, cfg.Username, cfg.Password)
	if err != nil {
		return nil, err
	}
	if cfg.Store == nil {
		return nil, errors.New("CloudDrive2 store is required")
	}
	cfg.AuthMode = mode
	target, secure, err := endpointTarget(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if strings.TrimSpace(cfg.SaveRoot) == "" {
		cfg.SaveRoot = "/"
	}
	transportCredentials := insecure.NewCredentials()
	if secure {
		transportCredentials = credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	}
	dialCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	conn, err := grpc.DialContext(dialCtx, target,
		grpc.WithTransportCredentials(transportCredentials),
		grpc.WithBlock(),
		grpc.WithUserAgent("mgb-light/0.3"),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(2<<20)),
	)
	if err != nil {
		return nil, &Error{Kind: fetch.NetworkError, Retryable: true, Message: "CloudDrive2 connection failed"}
	}
	client := cd2pb.NewCloudDriveFileSrvClient(conn)
	return &Service{
		cfg:    cfg,
		conn:   conn,
		client: client,
		auth: &authenticator{
			client:   client,
			mode:     mode,
			token:    strings.TrimSpace(cfg.Token),
			username: strings.TrimSpace(cfg.Username),
			password: cfg.Password,
			timeout:  cfg.Timeout,
		},
	}, nil
}

func normalizeAuthMode(mode, token, username, password string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", AuthModeToken:
		if strings.TrimSpace(token) == "" {
			return "", errors.New("CloudDrive2 API token is not configured")
		}
		return AuthModeToken, nil
	case AuthModePassword:
		if strings.TrimSpace(username) == "" || password == "" {
			return "", errors.New("CloudDrive2 username and password are not configured")
		}
		return AuthModePassword, nil
	default:
		return "", errors.New(`CloudDrive2 auth mode must be "token" or "password"`)
	}
}

func (s *Service) Close() error {
	if s == nil || s.conn == nil {
		return nil
	}
	return s.conn.Close()
}

func (s *Service) Capability(assetType string) domain.DeliveryCapability {
	return delivery.Capability(TargetID, assetType)
}

func (s *Service) Test(ctx context.Context) error {
	folder := strings.TrimSpace(s.cfg.SaveRoot)
	if folder == "" {
		folder = "/"
	}
	if _, err := authorizedCall(s, ctx, func(callCtx context.Context) (struct{}, error) {
		_, err := s.client.ListOfflineFilesByPath(callCtx, &cd2pb.FileRequest{Path: folder})
		return struct{}{}, err
	}); err != nil {
		// A missing folder is by far the most common cause of NotFound here, and
		// a token scoped to another root reports the same code.
		if status.Code(err) == codes.NotFound {
			return missingFolderError(folder)
		}
		return mapGRPCError(err, "CloudDrive2 connection test")
	}
	return nil
}

func (s *Service) Apply(ctx context.Context, movie domain.Movie, resource domain.Resource, savePath string) (*ApplyResult, error) {
	hash, savePath, err := s.validate(movie, resource, savePath)
	if err != nil {
		return nil, err
	}
	return s.apply(ctx, movie, resource, hash, savePath)
}

// validate checks everything Apply and Retry need before any state is touched.
func (s *Service) validate(movie domain.Movie, resource domain.Resource, savePath string) (string, string, error) {
	capability := s.Capability(resource.AssetType)
	if !capability.Supported {
		return "", "", fmt.Errorf("CloudDrive2 delivery rejected: %s", capability.Reason)
	}
	if resource.ID == "" || movie.ID == "" {
		return "", "", errors.New("movie and resource must be persisted before delivery")
	}
	if resource.MovieID != movie.ID {
		return "", "", errors.New("resource is not linked to target movie")
	}
	assetType := strings.ToLower(strings.TrimSpace(resource.AssetType))
	hash := ""
	switch assetType {
	case "magnet":
		hash = strings.ToLower(strings.TrimSpace(resource.Infohash))
		if hash == "" {
			return "", "", errors.New("resource infohash is unavailable")
		}
	case "ed2k":
		hash = strings.ToLower(strings.TrimSpace(resource.ED2KHash))
		if len(hash) != 32 {
			return "", "", errors.New("resource ED2K hash is unavailable or invalid")
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return "", "", errors.New("resource ED2K hash is unavailable or invalid")
		}
	default:
		return "", "", fmt.Errorf("CloudDrive2 delivery rejected: %s", capability.Reason)
	}
	savePath = strings.TrimSpace(savePath)
	if savePath == "" {
		savePath = s.cfg.SaveRoot
	}
	if !strings.HasPrefix(savePath, "/") {
		return "", "", errors.New("CloudDrive2 folder must be an absolute path")
	}
	return hash, savePath, nil
}

// DeleteFile removes one file or directory from CloudDrive2. The path is
// validated defensively before it reaches the RPC: an upgrade cleanup must
// never be able to delete outside the configured save root or climb with "..".
func (s *Service) DeleteFile(ctx context.Context, cloudPath string) error {
	if err := s.validateDeletePath(cloudPath); err != nil {
		return err
	}
	result, err := authorizedCall(s, ctx, func(callCtx context.Context) (*cd2pb.FileOperationResult, error) {
		return s.client.DeleteFile(callCtx, &cd2pb.FileRequest{Path: cloudPath})
	})
	if err != nil {
		return mapGRPCError(err, "CloudDrive2 delete")
	}
	if result == nil || !result.GetSuccess() {
		message := safeRemoteMessage(result.GetErrorMessage())
		if message == "" {
			message = "CloudDrive2 rejected the delete request"
		}
		return &Error{Kind: fetch.ParseError, Message: message}
	}
	return nil
}

func (s *Service) validateDeletePath(cloudPath string) error {
	path := strings.TrimSpace(cloudPath)
	if path == "" {
		return errors.New("CloudDrive2 delete path is required")
	}
	if !strings.HasPrefix(path, "/") {
		return errors.New("CloudDrive2 delete path must be absolute")
	}
	if path == "/" {
		return errors.New("CloudDrive2 delete path must not be the filesystem root")
	}
	if strings.Contains(path, `\`) {
		return errors.New("CloudDrive2 delete path must use forward slashes")
	}
	for _, char := range path {
		if char < 0x20 || char == 0x7f {
			return errors.New("CloudDrive2 delete path contains control characters")
		}
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == ".." {
			return errors.New("CloudDrive2 delete path must not contain '..'")
		}
	}
	root := strings.TrimSpace(s.cfg.SaveRoot)
	if root != "" && root != "/" {
		root = strings.TrimRight(root, "/")
		if path == root || !strings.HasPrefix(path, root+"/") {
			return errors.New("CloudDrive2 delete path must be beneath the configured save root")
		}
	}
	return nil
}

func (s *Service) apply(ctx context.Context, movie domain.Movie, resource domain.Resource, hash, savePath string) (*ApplyResult, error) {
	deliveryKey := delivery.DeliveryKey(TargetID, resource)
	job, _, err := s.cfg.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: TargetID,
		SavePath: savePath, DeliveryKey: deliveryKey, State: domain.DeliveryPending,
	})
	if err != nil {
		return nil, err
	}
	lockValue, _ := jobLocks.LoadOrStore(job.ID, &sync.Mutex{})
	lock := lockValue.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	// Re-read under the lock. A concurrent Apply for the same job may have
	// already submitted it after our CreateOrGetDeliveryJob call, and acting
	// on the stale copy would submit the offline task twice.
	if latest, readErr := s.cfg.Store.DeliveryJobByID(ctx, job.ID); readErr == nil {
		job = latest
	} else {
		return nil, readErr
	}
	switch job.State {
	case domain.DeliveryPending:
	case domain.DeliveryFailed:
		return &ApplyResult{Job: job}, ErrExplicitRetry
	default:
		return &ApplyResult{Job: job, Duplicate: true}, nil
	}
	remote, err := s.findOffline(ctx, savePath, hash)
	if err != nil {
		s.failDelivery(ctx, job, "remote_lookup_failed", err)
		return nil, err
	}
	if remote != nil {
		state, _ := mapOfflineState(remote.Status)
		// A freshly created job starts pending. Record the submission step
		// first so the normal state machine can then advance to the remote
		// state (downloading/completed/failed) without a special-case edge.
		if job.State == domain.DeliveryPending && state != domain.DeliverySubmitted {
			if submitErr := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, hash); submitErr != nil &&
				!errors.Is(submitErr, store.ErrInvalidState) {
				return nil, submitErr
			}
		}
		// Do not swallow the transition error: if the state machine rejects
		// the step the job would stay pending while the response claims
		// success, leaving it stuck.
		if transitionErr := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, state, hash); transitionErr != nil &&
			!errors.Is(transitionErr, store.ErrInvalidState) {
			return nil, transitionErr
		}
		if latest, readErr := s.cfg.Store.DeliveryJobByID(ctx, job.ID); readErr == nil {
			job = latest
		} else {
			job.State = state
			job.ExternalID = hash
		}
		return &ApplyResult{Job: job, Duplicate: true, RemoteState: remote.Status.String()}, nil
	}
	uri, err := s.cfg.Store.ResourceURI(ctx, resource.ID)
	uri = strings.TrimSpace(uri)
	switch strings.ToLower(strings.TrimSpace(resource.AssetType)) {
	case "magnet":
		if err != nil || !strings.HasPrefix(strings.ToLower(uri), "magnet:") {
			return nil, &Error{Kind: fetch.ParseError, Message: "stored magnet URI is unavailable"}
		}
	case "ed2k":
		if err != nil || !strings.HasPrefix(strings.ToLower(uri), "ed2k://") {
			return nil, &Error{Kind: fetch.ParseError, Message: "stored ED2K URI is unavailable"}
		}
		link, parseErr := ed2k.Parse(uri)
		if parseErr != nil || !strings.EqualFold(link.Hash, hash) {
			return nil, &Error{Kind: fetch.ParseError, Message: "stored ED2K URI does not match the resource hash"}
		}
	default:
		return nil, &Error{Kind: fetch.ParseError, Message: "stored resource URI is not supported by CloudDrive2"}
	}
	result, err := authorizedCall(s, ctx, func(callCtx context.Context) (*cd2pb.FileOperationResult, error) {
		return s.client.AddOfflineFiles(callCtx, &cd2pb.AddOfflineFileRequest{
			Urls:     uri,
			ToFolder: savePath,
		})
	})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			folderErr := missingFolderError(savePath)
			s.failDelivery(ctx, job, "folder_not_found", folderErr)
			return nil, folderErr
		}
		mapped := mapGRPCError(err, "CloudDrive2 add offline task")
		// Mark the job failed so /retry can pick it up; otherwise a transient
		// gRPC error leaves it pending with no attempt recorded.
		s.failDelivery(ctx, job, "grpc_error", mapped)
		return nil, mapped
	}
	if !result.GetSuccess() {
		message := safeRemoteMessage(result.GetErrorMessage())
		_ = s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, "")
		if _, attemptErr := s.cfg.Store.AppendDeliveryAttempt(ctx, job.ID, "failed",
			"remote_rejected", message, job.UpdatedAt, time.Now().UTC()); attemptErr != nil &&
			!errors.Is(attemptErr, store.ErrAttemptLimit) {
			slog.Default().Warn("record CloudDrive2 delivery attempt failed",
				"job", job.ID, "error", attemptErr.Error())
		}
		if latest, readErr := s.cfg.Store.DeliveryJobByID(ctx, job.ID); readErr == nil {
			job = latest
		}
		return &ApplyResult{Job: job, FailureMessage: message}, &Error{Kind: fetch.ParseError, Message: message}
	}
	if err := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, hash); err != nil {
		return nil, err
	}
	job.State = domain.DeliverySubmitted
	job.ExternalID = hash
	// Record the acceptance like qBittorrent does, so delivery history has a
	// durable success row for this target too. cloudDrive2 accepted the offline
	// task here (Success == true), while the duplicate path above never reaches
	// this point. Attempt bookkeeping is best effort: the submission stands.
	if _, attemptErr := s.cfg.Store.AppendDeliveryAttempt(ctx, job.ID, "success", "", "",
		job.UpdatedAt, time.Now().UTC()); attemptErr != nil &&
		!errors.Is(attemptErr, store.ErrAttemptLimit) {
		slog.Default().Warn("record CloudDrive2 delivery attempt failed",
			"job", job.ID, "error", attemptErr.Error())
	}
	resultPath := ""
	if len(result.GetResultFilePaths()) > 0 {
		resultPath = result.GetResultFilePaths()[0]
	}
	return &ApplyResult{Job: job, Added: true, ResultPath: resultPath, RemoteState: "submitted"}, nil
}

// failDelivery moves a job to failed and records a redacted attempt. State
// transition and attempt logging are best-effort: the caller still receives
// the original error.
func (s *Service) failDelivery(ctx context.Context, job *domain.DeliveryJob, kind string, cause error) {
	if job == nil {
		return
	}
	if err := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, ""); err != nil &&
		!errors.Is(err, store.ErrInvalidState) {
		slog.Default().Warn("mark CloudDrive2 delivery failed",
			"job", job.ID, "error", err.Error())
	}
	message := ""
	if cause != nil {
		message = cause.Error()
	}
	if _, err := s.cfg.Store.AppendDeliveryAttempt(ctx, job.ID, "failed", kind, message,
		job.UpdatedAt, time.Now().UTC()); err != nil && !errors.Is(err, store.ErrAttemptLimit) {
		slog.Default().Warn("record CloudDrive2 delivery attempt failed",
			"job", job.ID, "error", err.Error())
	}
}

// Retry re-submits a failed job in a new attempt round. The offline-file
// preflight for the infohash keeps repeated retries idempotent.
func (s *Service) Retry(ctx context.Context, job *domain.DeliveryJob) (*ApplyResult, error) {
	if job == nil {
		return nil, errors.New("delivery job is required")
	}
	if job.State != domain.DeliveryFailed {
		return nil, fmt.Errorf("only failed delivery jobs can be retried")
	}
	movie, err := s.cfg.Store.MovieByID(ctx, job.MovieID)
	if err != nil {
		return nil, err
	}
	resource, err := s.cfg.Store.ResourceByID(ctx, job.ResourceID)
	if err != nil {
		return nil, err
	}
	// Validate before the job leaves failed: delivery is synchronous, so a
	// rejected retry that reverted nothing would strand the job in pending.
	hash, savePath, err := s.validate(*movie, *resource, job.SavePath)
	if err != nil {
		return nil, err
	}
	prepared, err := s.cfg.Store.PrepareDeliveryRetry(ctx, job.ID)
	if err != nil {
		return nil, err
	}
	result, err := s.apply(ctx, *movie, *resource, hash, savePath)
	if err != nil {
		if revertErr := s.cfg.Store.RevertDeliveryRetry(ctx, prepared.ID); revertErr != nil {
			return result, revertErr
		}
	}
	return result, err
}

func (s *Service) Refresh(ctx context.Context, job *domain.DeliveryJob) (*domain.DeliveryJob, error) {
	if job == nil {
		return nil, errors.New("delivery job is required")
	}
	if job.State != domain.DeliverySubmitted && job.State != domain.DeliveryDownloading {
		return job, nil
	}
	remote, err := s.findOffline(ctx, job.SavePath, strings.ToLower(strings.TrimSpace(job.ExternalID)))
	if err != nil || remote == nil {
		return job, err
	}
	next, _ := mapOfflineState(remote.Status)
	if next != job.State {
		if err := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, next, job.ExternalID); err != nil {
			return job, err
		}
		job.State = next
	}
	return job, nil
}

func (s *Service) JobsByCode(ctx context.Context, code string) ([]domain.DeliveryJobView, error) {
	return s.cfg.Store.DeliveryJobsByCodeTarget(ctx, code, TargetID)
}

func (s *Service) findOffline(ctx context.Context, path, hash string) (*cd2pb.OfflineFile, error) {
	result, err := authorizedCall(s, ctx, func(callCtx context.Context) (*cd2pb.OfflineFileListResult, error) {
		return s.client.ListOfflineFilesByPath(callCtx, &cd2pb.FileRequest{Path: path})
	})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, missingFolderError(path)
		}
		return nil, mapGRPCError(err, "CloudDrive2 offline task query")
	}
	for _, file := range result.GetOfflineFiles() {
		if strings.EqualFold(strings.TrimSpace(file.GetInfoHash()), hash) ||
			strings.Contains(strings.ToLower(file.GetUrl()), strings.ToLower(hash)) {
			return file, nil
		}
	}
	return nil, nil
}

// missingFolderError names the path: a restricted API token and a typo in the
// folder both surface as NotFound from CloudDrive2.
func missingFolderError(path string) error {
	return &Error{
		Kind:    fetch.ParseError,
		Message: fmt.Sprintf("CloudDrive2 folder %s does not exist or is not visible to these credentials", path),
	}
}

// authorizedCall attaches the current bearer token and retries once with a
// freshly exchanged token when CloudDrive2 rejects a password-mode token.
func authorizedCall[T any](s *Service, ctx context.Context, call func(context.Context) (T, error)) (T, error) {
	var zero T
	for attempt := 0; ; attempt++ {
		token, err := s.auth.Token(ctx)
		if err != nil {
			return zero, err
		}
		callCtx, cancel := context.WithTimeout(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token), s.cfg.Timeout)
		value, err := call(callCtx)
		cancel()
		if err == nil {
			return value, nil
		}
		if attempt == 0 && s.auth.refreshable() && isAuthRejection(err) {
			s.auth.Invalidate()
			continue
		}
		return zero, err
	}
}

// authenticator caches the bearer token. In token mode the configured API token
// never changes; in password mode tokens are exchanged on demand and renewed
// before they expire or after CloudDrive2 rejects them.
type authenticator struct {
	mu       sync.Mutex
	client   cd2pb.CloudDriveFileSrvClient
	mode     string
	token    string
	username string
	password string
	timeout  time.Duration
	expiry   time.Time
}

func (a *authenticator) refreshable() bool {
	return a != nil && a.mode == AuthModePassword
}

func (a *authenticator) Token(ctx context.Context) (string, error) {
	if a == nil {
		return "", errors.New("CloudDrive2 authentication is not configured")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mode != AuthModePassword {
		return a.token, nil
	}
	if a.token != "" && (a.expiry.IsZero() || time.Until(a.expiry) > tokenRefreshMargin) {
		return a.token, nil
	}
	return a.loginLocked(ctx)
}

func (a *authenticator) Invalidate() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mode != AuthModePassword {
		return
	}
	a.token = ""
	a.expiry = time.Time{}
}

func (a *authenticator) loginLocked(ctx context.Context) (string, error) {
	timeout := a.timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	loginCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, err := a.client.GetToken(loginCtx, &cd2pb.GetTokenRequest{
		UserName: a.username,
		Password: a.password,
	})
	if err != nil {
		if isAuthRejection(err) {
			return "", &Error{Kind: fetch.Unauthorized, Message: safeLoginMessage(status.Convert(err).Message(), a.password)}
		}
		return "", mapGRPCError(err, "CloudDrive2 login")
	}
	if !result.GetSuccess() {
		return "", &Error{Kind: fetch.Unauthorized, Message: safeLoginMessage(result.GetErrorMessage(), a.password)}
	}
	token := strings.TrimSpace(result.GetToken())
	if token == "" {
		return "", &Error{Kind: fetch.Unauthorized, Message: "CloudDrive2 login returned no token"}
	}
	a.token = token
	// Only trust an expiration that still leaves room to refresh; otherwise keep
	// the token and renew it when CloudDrive2 rejects it.
	a.expiry = time.Time{}
	if expiration := result.GetExpiration(); expiration != nil {
		if deadline := expiration.AsTime(); time.Until(deadline) > tokenRefreshMargin {
			a.expiry = deadline
		}
	}
	return a.token, nil
}

func isAuthRejection(err error) bool {
	code := status.Code(err)
	return code == codes.Unauthenticated || code == codes.PermissionDenied
}

// safeLoginMessage keeps a rejected-login reason without leaking the password.
func safeLoginMessage(value, password string) string {
	message := strings.TrimSpace(value)
	if message == "" || (password != "" && strings.Contains(message, password)) {
		return "CloudDrive2 rejected the account login"
	}
	if len(message) > 240 {
		message = message[:240]
	}
	return "CloudDrive2 rejected the account login: " + message
}

func endpointTarget(raw string) (string, bool, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", false, errors.New("CloudDrive2 endpoint must be an http:// or https:// URL")
	}
	host := parsed.Host
	if _, _, err := net.SplitHostPort(host); err != nil {
		port := "19798"
		if parsed.Scheme == "https" {
			port = "19799"
		}
		host = net.JoinHostPort(parsed.Hostname(), port)
	}
	return host, parsed.Scheme == "https", nil
}

func mapOfflineState(state cd2pb.OfflineFileStatus) (domain.DeliveryState, bool) {
	switch state {
	case cd2pb.OfflineFileStatus_OFFLINE_FINISHED:
		return domain.DeliveryCompleted, true
	case cd2pb.OfflineFileStatus_OFFLINE_DOWNLOADING:
		return domain.DeliveryDownloading, true
	case cd2pb.OfflineFileStatus_OFFLINE_ERROR:
		return domain.DeliveryFailed, true
	default:
		return domain.DeliverySubmitted, false
	}
}

func mapGRPCError(err error, operation string) error {
	// Errors raised by this package (login rejection, config problems) are
	// already classified; re-mapping would demote them to generic failures.
	var mapped *Error
	if errors.As(err, &mapped) {
		return err
	}
	code := status.Code(err)
	switch code {
	case codes.Unauthenticated, codes.PermissionDenied:
		return &Error{Kind: fetch.Unauthorized, Message: operation + " was rejected by CloudDrive2"}
	case codes.Unavailable, codes.DeadlineExceeded:
		return &Error{Kind: fetch.NetworkError, Retryable: true, Message: operation + " timed out or is unavailable"}
	case codes.ResourceExhausted:
		return &Error{Kind: fetch.RateLimited, Retryable: true, Message: operation + " was rate limited"}
	case codes.NotFound:
		return &Error{Kind: fetch.ParseError, Message: operation + ": CloudDrive2 path was not found"}
	case codes.InvalidArgument, codes.FailedPrecondition:
		return &Error{Kind: fetch.ParseError, Message: operation + " was rejected by CloudDrive2"}
	default:
		return &Error{Kind: fetch.ParseError, Message: operation + " failed: " + code.String()}
	}
}

func safeRemoteMessage(value string) string {
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	for _, marker := range []string{"magnet:", "ed2k:", "http://", "https://", "bearer ", "token"} {
		if strings.Contains(lower, marker) {
			return "CloudDrive2 rejected the offline download request"
		}
	}
	if len(value) > 240 {
		value = value[:240]
	}
	if value == "" {
		return "CloudDrive2 rejected the offline download request"
	}
	return value
}
