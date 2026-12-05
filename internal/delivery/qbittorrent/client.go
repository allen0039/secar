package qbittorrent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
)

const maxAttempts = 3

var ErrExplicitRetry = errors.New("delivery job failed; explicit retry required")
var ErrUnsupportedAsset = errors.New("unsupported delivery asset")
var jobLocks sync.Map

type Config struct {
	BaseURL  string
	Username string
	Password string
	SaveRoot string
	Timeout  time.Duration
	Registry *proxy.Registry
	Store    *store.Store
}

type Service struct {
	cfg           Config
	baseURL       string
	transport     *http.Transport
	client        *http.Client
	authMu        sync.Mutex
	authenticated bool
}

type ApplyResult struct {
	Job       *domain.DeliveryJob `json:"job"`
	Added     bool                `json:"added"`
	Duplicate bool                `json:"duplicate"`
	Attempts  int                 `json:"attempts"`
}

type Error struct {
	Kind      fetch.Kind
	Status    int
	Retryable bool
	Message   string
}

func (e *Error) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("%s (status %d)", e.Message, e.Status)
	}
	return e.Message
}

func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("qBittorrent store is required")
	}
	if cfg.Registry == nil {
		return nil, errors.New("qBittorrent proxy registry is required")
	}
	base, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, errors.New("qBittorrent URL is invalid")
	}
	info := cfg.Registry.InfoFor("qbittorrent")
	if info.Mode != proxy.ModeDirect {
		return nil, errors.New("qBittorrent transport must be direct")
	}
	transport, _, err := cfg.Registry.TransportFor("qbittorrent")
	if err != nil {
		return nil, err
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if strings.TrimSpace(cfg.SaveRoot) == "" {
		cfg.SaveRoot = "/downloads"
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	httpClient := &http.Client{
		Transport: transport,
		Jar:       jar,
		Timeout:   cfg.Timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &Service{
		cfg: cfg, baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		transport: transport, client: httpClient,
	}, nil
}

func (s *Service) Capability(assetType string) domain.DeliveryCapability {
	return delivery.Capability("qbittorrent", assetType)
}

func (s *Service) TestConnection(ctx context.Context) error {
	return s.login(ctx)
}

func (s *Service) Apply(ctx context.Context, movie domain.Movie, resource domain.Resource) (*ApplyResult, error) {
	return s.ApplyTo(ctx, movie, resource, "")
}

// ApplyTo delivers a resource, overriding the default save path when savePath
// is non-empty. Push rules carry an explicit save_path; before this variant it
// was silently ignored for qBittorrent.
func (s *Service) ApplyTo(ctx context.Context, movie domain.Movie, resource domain.Resource, savePath string) (*ApplyResult, error) {
	hash, err := s.validate(movie, resource)
	if err != nil {
		return nil, err
	}
	deliveryKey := delivery.DeliveryKey("qbittorrent", resource)
	savePath = strings.TrimSpace(savePath)
	if savePath == "" {
		savePath = delivery.SavePathForResource(resource.SourceID, movie.ReleaseDate, movie.NormalizedCode, s.cfg.SaveRoot)
	}
	job, created, err := s.cfg.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
		SavePath: savePath, DeliveryKey: deliveryKey, State: domain.DeliveryPending,
	})
	if err != nil {
		return nil, err
	}
	lockValue, _ := jobLocks.LoadOrStore(job.ID, &sync.Mutex{})
	lock := lockValue.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()

	current, err := s.cfg.Store.DeliveryJobByKey(ctx, job.DeliveryKey)
	if err != nil {
		return nil, err
	}
	job = current
	if !created {
		switch job.State {
		case domain.DeliveryPending:
		case domain.DeliveryFailed:
			return &ApplyResult{Job: job}, ErrExplicitRetry
		default:
			return &ApplyResult{Job: job, Duplicate: job.State == domain.DeliverySkippedDuplicate}, nil
		}
	}
	attemptsBefore, err := s.cfg.Store.DeliveryAttemptCount(ctx, job.ID)
	if err != nil {
		return nil, err
	}
	if attemptsBefore >= maxAttempts {
		_ = s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, "")
		return &ApplyResult{Job: job, Attempts: attemptsBefore}, store.ErrAttemptLimit
	}

	result, err := s.applyPending(ctx, job, resource, hash, attemptsBefore)
	if result == nil {
		result = &ApplyResult{Job: job}
	}
	return result, err
}

// validate checks everything Apply and Retry need before any state is touched.
func (s *Service) validate(movie domain.Movie, resource domain.Resource) (string, error) {
	capability := s.Capability(resource.AssetType)
	if !capability.Supported {
		return "", fmt.Errorf("%w: qBittorrent delivery rejected: %s", ErrUnsupportedAsset, capability.Reason)
	}
	if resource.ID == "" || movie.ID == "" {
		return "", errors.New("movie and resource must be persisted before delivery")
	}
	if resource.MovieID != movie.ID {
		return "", errors.New("resource is not linked to target movie")
	}
	hash := resourceInfohash(resource)
	if hash == "" {
		return "", errors.New("resource infohash is unavailable")
	}
	return hash, nil
}

// Retry re-submits a failed job in a new attempt round. Attempt history from
// previous rounds is preserved; the remote hash preflight keeps it idempotent.
func (s *Service) Retry(ctx context.Context, job *domain.DeliveryJob) (*ApplyResult, error) {
	if job == nil {
		return nil, errors.New("delivery job is required")
	}
	if job.State != domain.DeliveryFailed {
		return nil, fmt.Errorf("%w: only failed delivery jobs can be retried", store.ErrInvalidState)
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
	if _, err := s.validate(*movie, *resource); err != nil {
		return nil, err
	}
	prepared, err := s.cfg.Store.PrepareDeliveryRetry(ctx, job.ID)
	if err != nil {
		return nil, err
	}
	result, err := s.Apply(ctx, *movie, *resource)
	if err != nil {
		// Only reverts when the job is still pending with no attempt recorded
		// in the new round; a round that actually ran keeps its state.
		if revertErr := s.cfg.Store.RevertDeliveryRetry(ctx, prepared.ID); revertErr != nil {
			return result, revertErr
		}
	}
	return result, err
}

func (s *Service) applyPending(ctx context.Context, job *domain.DeliveryJob, resource domain.Resource, hash string, attempts int) (*ApplyResult, error) {
	for attempts < maxAttempts {
		attempts++
		started := time.Now().UTC()
		if err := s.login(ctx); err != nil {
			_, _ = s.cfg.Store.AppendDeliveryAttempt(ctx, job.ID, "failed", "auth", "authentication failed", started, time.Now().UTC())
			_ = s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, "")
			return &ApplyResult{Job: job, Attempts: attempts}, err
		}
		exists, err := s.remoteExists(ctx, hash)
		if err != nil {
			if !isRetryable(err) {
				_, _ = s.cfg.Store.AppendDeliveryAttempt(ctx, job.ID, "failed", errorKind(err), err.Error(), started, time.Now().UTC())
				_ = s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, "")
				return &ApplyResult{Job: job, Attempts: attempts}, err
			}
			if _, appendErr := s.cfg.Store.AppendDeliveryAttempt(ctx, job.ID, "failed", errorKind(err), err.Error(), started, time.Now().UTC()); appendErr != nil {
				return nil, appendErr
			}
			if attempts >= maxAttempts {
				_ = s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, "")
				return &ApplyResult{Job: job, Attempts: attempts}, err
			}
			if waitErr := waitRetry(ctx, attempts); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		if exists {
			_, _ = s.cfg.Store.AppendDeliveryAttempt(ctx, job.ID, "skipped_duplicate", "duplicate", "", started, time.Now().UTC())
			if err := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySkippedDuplicate, hash); err != nil {
				return nil, err
			}
			job.State = domain.DeliverySkippedDuplicate
			job.ExternalID = hash
			return &ApplyResult{Job: job, Duplicate: true, Attempts: attempts}, nil
		}
		err = s.add(ctx, resource, job.SavePath)
		if err == nil {
			_, _ = s.cfg.Store.AppendDeliveryAttempt(ctx, job.ID, "success", "", "", started, time.Now().UTC())
			if err := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, hash); err != nil {
				return nil, err
			}
			job.State = domain.DeliverySubmitted
			job.ExternalID = hash
			return &ApplyResult{Job: job, Added: true, Attempts: attempts}, nil
		}
		if duplicate, preflightErr := s.afterAmbiguousAdd(ctx, hash); duplicate && preflightErr == nil {
			_, _ = s.cfg.Store.AppendDeliveryAttempt(ctx, job.ID, "skipped_duplicate", "duplicate", "", started, time.Now().UTC())
			if transitionErr := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySkippedDuplicate, hash); transitionErr != nil {
				return nil, transitionErr
			}
			job.State = domain.DeliverySkippedDuplicate
			job.ExternalID = hash
			return &ApplyResult{Job: job, Duplicate: true, Attempts: attempts}, nil
		}
		_, _ = s.cfg.Store.AppendDeliveryAttempt(ctx, job.ID, "failed", errorKind(err), err.Error(), started, time.Now().UTC())
		if !isRetryable(err) {
			_ = s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, "")
			return &ApplyResult{Job: job, Attempts: attempts}, err
		}
		if attempts >= maxAttempts {
			_ = s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, "")
			return &ApplyResult{Job: job, Attempts: attempts}, err
		}
		if waitErr := waitRetry(ctx, attempts); waitErr != nil {
			return nil, waitErr
		}
	}
	return &ApplyResult{Job: job, Attempts: attempts}, store.ErrAttemptLimit
}

func (s *Service) afterAmbiguousAdd(ctx context.Context, hash string) (bool, error) {
	if err := s.login(ctx); err != nil {
		return false, err
	}
	return s.remoteExists(ctx, hash)
}

func (s *Service) login(ctx context.Context) error {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if s.authenticated {
		return nil
	}
	form := url.Values{
		"username":      {s.cfg.Username},
		"pass" + "word": {s.cfg.Password},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		s.baseURL+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return &Error{Kind: fetch.NetworkError, Message: "authentication request construction failed"}
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := s.client.Do(request)
	if err != nil {
		return &Error{Kind: fetch.NetworkError, Retryable: true, Message: "authentication network error"}
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
	if response.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "Ok." {
		return &Error{Kind: fetch.Unauthorized, Status: response.StatusCode, Message: "qBittorrent authentication failed"}
	}
	s.authenticated = true
	return nil
}

func (s *Service) remoteExists(ctx context.Context, hash string) (bool, error) {
	response, err := s.doAuthenticated(ctx, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet,
			s.baseURL+"/api/v2/torrents/info?hashes="+url.QueryEscape(strings.ToLower(hash)), nil)
	}, true)
	if err != nil {
		return false, err
	}
	if response.status != http.StatusOK {
		return false, statusError(response.status, "torrent query")
	}
	var items []struct {
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal(response.body, &items); err != nil {
		return false, &Error{Kind: fetch.ParseError, Message: "torrent query response is invalid"}
	}
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.Hash), hash) {
			return true, nil
		}
	}
	return false, nil
}

// DeleteTorrent removes a torrent from qBittorrent and optionally deletes its
// downloaded files. It is idempotent: deleting an unknown hash is a no-op
// because qBittorrent accepts the request without an error.
func (s *Service) DeleteTorrent(ctx context.Context, hash string, deleteFiles bool) error {
	hash = strings.ToLower(strings.TrimSpace(hash))
	if hash == "" {
		return &Error{Kind: fetch.ParseError, Message: "torrent hash is required"}
	}
	form := url.Values{
		"hashes":      {hash},
		"deleteFiles": {strconv.FormatBool(deleteFiles)},
	}
	response, err := s.doAuthenticated(ctx, func() (*http.Request, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost,
			s.baseURL+"/api/v2/torrents/delete", strings.NewReader(form.Encode()))
		if err != nil {
			return nil, &Error{Kind: fetch.NetworkError, Message: "torrent delete request construction failed"}
		}
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return request, nil
	}, true)
	if err != nil {
		return err
	}
	if response.status < 200 || response.status >= 300 {
		return statusError(response.status, "torrent delete")
	}
	return nil
}

func (s *Service) add(ctx context.Context, resource domain.Resource, savePath string) error {
	switch strings.ToLower(strings.TrimSpace(resource.AssetType)) {
	case "magnet":
		uri, err := s.cfg.Store.ResourceURI(ctx, resource.ID)
		if err != nil {
			return &Error{Kind: fetch.ParseError, Message: "magnet URI is unavailable"}
		}
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(uri)), "magnet:") {
			return &Error{Kind: fetch.ParseError, Message: "stored resource is not a magnet URI"}
		}
		form := url.Values{"urls": {uri}, "savepath": {savePath}}
		response, err := s.doAuthenticated(ctx, func() (*http.Request, error) {
			request, err := http.NewRequestWithContext(ctx, http.MethodPost,
				s.baseURL+"/api/v2/torrents/add", strings.NewReader(form.Encode()))
			if err == nil {
				request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			return request, err
		}, true)
		if err != nil {
			return err
		}
		return validateAddResponse(response)
	case "torrent_file":
		payload, err := s.cfg.Store.LoadResourcePayload(ctx, resource.ID)
		if err != nil || payload == nil || len(payload.Data) == 0 {
			return &Error{Kind: fetch.ParseError, Message: "torrent payload is unavailable"}
		}
		var buffer bytes.Buffer
		writer := multipart.NewWriter(&buffer)
		_ = writer.WriteField("savepath", savePath)
		part, err := writer.CreateFormFile("torrents", payload.FileName)
		if err != nil {
			return &Error{Kind: fetch.ParseError, Message: "torrent form construction failed"}
		}
		if _, err := part.Write(payload.Data); err != nil {
			return &Error{Kind: fetch.ParseError, Message: "torrent form construction failed"}
		}
		if err := writer.Close(); err != nil {
			return &Error{Kind: fetch.ParseError, Message: "torrent form construction failed"}
		}
		contentType := writer.FormDataContentType()
		response, err := s.doAuthenticated(ctx, func() (*http.Request, error) {
			request, err := http.NewRequestWithContext(ctx, http.MethodPost,
				s.baseURL+"/api/v2/torrents/add", bytes.NewReader(buffer.Bytes()))
			if err == nil {
				request.Header.Set("Content-Type", contentType)
			}
			return request, err
		}, true)
		if err != nil {
			return err
		}
		return validateAddResponse(response)
	default:
		return &Error{Kind: fetch.Forbidden, Message: "qBittorrent asset type is unsupported"}
	}
}

func validateAddResponse(response httpResponse) error {
	if response.status != http.StatusOK {
		return statusError(response.status, "torrent add")
	}
	if strings.TrimSpace(string(response.body)) != "Ok." {
		return &Error{Kind: fetch.ParseError, Message: "qBittorrent rejected the torrent"}
	}
	return nil
}

type httpResponse struct {
	status int
	body   []byte
}

func (s *Service) doAuthenticated(ctx context.Context, build func() (*http.Request, error), retryAuth bool) (httpResponse, error) {
	if err := s.login(ctx); err != nil {
		return httpResponse{}, err
	}
	response, err := s.execute(ctx, build)
	if err != nil {
		return httpResponse{}, err
	}
	if response.status == http.StatusUnauthorized && retryAuth {
		s.authMu.Lock()
		s.authenticated = false
		s.authMu.Unlock()
		if err := s.login(ctx); err != nil {
			return httpResponse{}, err
		}
		return s.execute(ctx, build)
	}
	if response.status == http.StatusUnauthorized {
		return httpResponse{}, &Error{Kind: fetch.Unauthorized, Status: response.status, Message: "qBittorrent authentication required"}
	}
	return response, nil
}

func (s *Service) execute(ctx context.Context, build func() (*http.Request, error)) (httpResponse, error) {
	request, err := build()
	if err != nil {
		return httpResponse{}, &Error{Kind: fetch.NetworkError, Message: "qBittorrent request construction failed"}
	}
	response, err := s.client.Do(request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return httpResponse{}, &Error{Kind: fetch.NetworkError, Retryable: true, Message: "qBittorrent request timed out"}
		}
		return httpResponse{}, &Error{Kind: fetch.NetworkError, Retryable: true, Message: "qBittorrent network error"}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if err != nil {
		return httpResponse{}, &Error{Kind: fetch.NetworkError, Status: response.StatusCode, Retryable: true, Message: "qBittorrent response read failed"}
	}
	return httpResponse{status: response.StatusCode, body: body}, nil
}

func (s *Service) Refresh(ctx context.Context, job *domain.DeliveryJob) (*domain.DeliveryJob, error) {
	if job == nil {
		return nil, errors.New("delivery job is required")
	}
	if job.State != domain.DeliverySubmitted && job.State != domain.DeliveryDownloading {
		return job, nil
	}
	resource, err := s.cfg.Store.ResourceByID(ctx, job.ResourceID)
	if err != nil {
		return job, err
	}
	capability := s.Capability(resource.AssetType)
	if !capability.Supported {
		return job, fmt.Errorf("%w: qBittorrent delivery rejected: %s", ErrUnsupportedAsset, capability.Reason)
	}
	hash := strings.ToLower(strings.TrimSpace(job.ExternalID))
	if hash == "" {
		return job, errors.New("delivery job external id is unavailable")
	}
	response, err := s.doAuthenticated(ctx, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet,
			s.baseURL+"/api/v2/torrents/info?hashes="+url.QueryEscape(hash), nil)
	}, true)
	if err != nil {
		return job, err
	}
	if response.status != http.StatusOK {
		return job, statusError(response.status, "torrent status")
	}
	var items []struct {
		Hash     string  `json:"hash"`
		State    string  `json:"state"`
		Progress float64 `json:"progress"`
	}
	if err := json.Unmarshal(response.body, &items); err != nil {
		return job, &Error{Kind: fetch.ParseError, Message: "torrent status response is invalid"}
	}
	for _, item := range items {
		if !strings.EqualFold(item.Hash, hash) {
			continue
		}
		state := strings.ToLower(item.State)
		completed := item.Progress >= 1 ||
			state == "uploading" || state == "stalledup" || state == "pausedup" ||
			state == "queuedup" || state == "completed"
		downloading := state == "downloading" || state == "stalleddl" ||
			state == "metadl" || state == "forceddl" || state == "queueddl"
		switch {
		case completed:
			if job.State == domain.DeliverySubmitted {
				if err := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryDownloading, hash); err != nil {
					return job, err
				}
				job.State = domain.DeliveryDownloading
			}
			if err := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryCompleted, hash); err != nil {
				return job, err
			}
			job.State = domain.DeliveryCompleted
		case downloading && job.State == domain.DeliverySubmitted:
			if err := s.cfg.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryDownloading, hash); err != nil {
				return job, err
			}
			job.State = domain.DeliveryDownloading
		}
		return job, nil
	}
	return job, nil
}

func (s *Service) JobsByCode(ctx context.Context, code string) ([]domain.DeliveryJobView, error) {
	return s.cfg.Store.DeliveryJobsByCodeTarget(ctx, code, "qbittorrent")
}

func resourceInfohash(resource domain.Resource) string {
	if strings.EqualFold(strings.TrimSpace(resource.AssetType), "ed2k") {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(resource.Infohash))
}

func statusError(status int, operation string) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &Error{Kind: fetch.Unauthorized, Status: status, Message: "qBittorrent authentication rejected"}
	case http.StatusTooManyRequests:
		return &Error{Kind: fetch.RateLimited, Status: status, Retryable: true, Message: "qBittorrent rate limited " + operation}
	default:
		if status >= 500 {
			return &Error{Kind: fetch.NetworkError, Status: status, Retryable: true, Message: "qBittorrent server error during " + operation}
		}
		return &Error{Kind: fetch.ParseError, Status: status, Message: "qBittorrent rejected " + operation}
	}
}

func isRetryable(err error) bool {
	var deliveryErr *Error
	return errors.As(err, &deliveryErr) && deliveryErr.Retryable
}

func errorKind(err error) string {
	var deliveryErr *Error
	if errors.As(err, &deliveryErr) {
		return string(deliveryErr.Kind)
	}
	return "delivery_error"
}

func waitRetry(ctx context.Context, attempt int) error {
	delay := time.Duration(attempt) * 50 * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
