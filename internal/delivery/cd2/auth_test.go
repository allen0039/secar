package cd2

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"mgb-light/internal/delivery/cd2pb"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
)

// authFakeCloudDrive is a CloudDrive2 stand-in that only accepts tokens minted
// through GetToken, so the password login path is exercised end to end.
type authFakeCloudDrive struct {
	cd2pb.UnimplementedCloudDriveFileSrvServer

	mu          sync.Mutex
	username    string
	password    string
	tokens      map[string]bool
	issued      int
	folders     map[string]bool
	addCalls    int
	addedURL    string
	addedFolder string
	// loginStatusError mimics shipped CloudDrive2 builds, which answer a bad
	// login with a gRPC Unauthenticated error instead of success=false.
	loginStatusError bool
}

func (f *authFakeCloudDrive) GetToken(_ context.Context, request *cd2pb.GetTokenRequest) (*cd2pb.JWTToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if request.GetUserName() != f.username || request.GetPassword() != f.password {
		if f.loginStatusError {
			return nil, status.Error(codes.Unauthenticated, "invalid login Invalid username or password")
		}
		return &cd2pb.JWTToken{Success: false, ErrorMessage: "invalid password"}, nil
	}
	f.issued++
	token := "jwt-" + string(rune('0'+f.issued))
	f.tokens[token] = true
	return &cd2pb.JWTToken{
		Success:    true,
		Token:      token,
		Expiration: timestamppb.New(time.Now().Add(time.Hour)),
	}, nil
}

func (f *authFakeCloudDrive) authorize(ctx context.Context) error {
	values := metadata.ValueFromIncomingContext(ctx, "authorization")
	if len(values) != 1 {
		return status.Error(codes.Unauthenticated, "missing token")
	}
	token := strings.TrimPrefix(values[0], "Bearer ")
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.tokens[token] {
		return status.Error(codes.Unauthenticated, "invalid token")
	}
	return nil
}

func (f *authFakeCloudDrive) ListOfflineFilesByPath(ctx context.Context, request *cd2pb.FileRequest) (*cd2pb.OfflineFileListResult, error) {
	if err := f.authorize(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.folders[request.GetPath()] {
		return nil, status.Error(codes.NotFound, "path not found")
	}
	return &cd2pb.OfflineFileListResult{}, nil
}

func (f *authFakeCloudDrive) AddOfflineFiles(ctx context.Context, request *cd2pb.AddOfflineFileRequest) (*cd2pb.FileOperationResult, error) {
	if err := f.authorize(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addCalls++
	f.addedURL = request.GetUrls()
	f.addedFolder = request.GetToFolder()
	return &cd2pb.FileOperationResult{Success: true}, nil
}

func (f *authFakeCloudDrive) allowToken(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens[token] = true
}

func (f *authFakeCloudDrive) issueCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.issued
}

func (f *authFakeCloudDrive) revokeTokens() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens = map[string]bool{}
}

func newAuthCloudDriveFixture(t *testing.T, folders ...string) (*authFakeCloudDrive, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fake := &authFakeCloudDrive{
		loginStatusError: true,
		username:         "user@example.com",
		password:         "hunter2-cd2",
		tokens:           map[string]bool{},
		folders:          map[string]bool{},
	}
	for _, folder := range folders {
		fake.folders[folder] = true
	}
	server := grpc.NewServer()
	cd2pb.RegisterCloudDriveFileSrvServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	return fake, "http://" + listener.Addr().String()
}

func TestCloudDrive2PasswordLoginCachesToken(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "cd2-password-login-test-key")
	fake, endpoint := newAuthCloudDriveFixture(t, "/115open/云下载")
	st := openDeliveryStore(t)
	ctx := context.Background()
	movie, resource := seedMagnetDelivery(t, st)

	service, err := NewService(ctx, Config{
		Endpoint: endpoint,
		AuthMode: AuthModePassword,
		Username: fake.username,
		Password: fake.password,
		SaveRoot: "/115open/云下载",
		Timeout:  3 * time.Second,
		Store:    st,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	if err := service.Test(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := service.Apply(ctx, movie, resource, "")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Added {
		t.Fatalf("apply result = %#v", result)
	}
	if fake.addCalls != 1 || fake.addedFolder != "/115open/云下载" || !strings.HasPrefix(fake.addedURL, "magnet:?") {
		t.Fatalf("add request = calls:%d folder:%q url:%q", fake.addCalls, fake.addedFolder, fake.addedURL)
	}
	if got := fake.issueCount(); got != 1 {
		t.Fatalf("GetToken calls = %d, want 1 (token should be cached)", got)
	}
}

func TestCloudDrive2PasswordLoginRefreshesRejectedToken(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "cd2-password-refresh-test-key")
	fake, endpoint := newAuthCloudDriveFixture(t, "/115open")
	st := openDeliveryStore(t)
	ctx := context.Background()

	service, err := NewService(ctx, Config{
		Endpoint: endpoint,
		AuthMode: AuthModePassword,
		Username: fake.username,
		Password: fake.password,
		SaveRoot: "/115open",
		Timeout:  3 * time.Second,
		Store:    st,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	if err := service.Test(ctx); err != nil {
		t.Fatal(err)
	}
	fake.revokeTokens()
	if err := service.Test(ctx); err != nil {
		t.Fatalf("test after revoke = %v", err)
	}
	if got := fake.issueCount(); got != 2 {
		t.Fatalf("GetToken calls = %d, want 2", got)
	}
}

func TestCloudDrive2PasswordLoginRejectsWrongPassword(t *testing.T) {
	for _, statusError := range []bool{true, false} {
		name := "success=false"
		if statusError {
			name = "grpc-unauthenticated"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("MGB_MASTER_KEY", "cd2-password-reject-test-key")
			fake, endpoint := newAuthCloudDriveFixture(t, "/115open")
			fake.loginStatusError = statusError
			st := openDeliveryStore(t)
			ctx := context.Background()

			service, err := NewService(ctx, Config{
				Endpoint: endpoint,
				AuthMode: AuthModePassword,
				Username: "user@example.com",
				Password: "wrong-password",
				SaveRoot: "/115open",
				Timeout:  3 * time.Second,
				Store:    st,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()

			err = service.Test(ctx)
			var cd2Err *Error
			if !errors.As(err, &cd2Err) || cd2Err.Kind != fetch.Unauthorized {
				t.Fatalf("test error = %v", err)
			}
			if !strings.Contains(err.Error(), "rejected the account login") {
				t.Fatalf("error message = %v", err)
			}
			if strings.Contains(err.Error(), "wrong-password") {
				t.Fatalf("error leaks the password: %v", err)
			}
		})
	}
}

func TestCloudDrive2ConnectionTestReportsMissingFolder(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "cd2-missing-folder-test-key")
	fake, endpoint := newAuthCloudDriveFixture(t, "/115open")
	fake.allowToken("api-token")
	st := openDeliveryStore(t)
	ctx := context.Background()

	service, err := NewService(ctx, Config{
		Endpoint: endpoint,
		AuthMode: AuthModeToken,
		Token:    "api-token",
		SaveRoot: "/115open/云下载",
		Timeout:  3 * time.Second,
		Store:    st,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	err = service.Test(ctx)
	if err == nil || !strings.Contains(err.Error(), "/115open/云下载") {
		t.Fatalf("test error = %v", err)
	}
}

func TestCloudDrive2RejectsIncompletePasswordConfig(t *testing.T) {
	for _, cfg := range []Config{
		{Endpoint: "http://127.0.0.1:19798", AuthMode: AuthModePassword, Username: "only-user"},
		{Endpoint: "http://127.0.0.1:19798", AuthMode: AuthModePassword, Password: "only-password"},
		{Endpoint: "http://127.0.0.1:19798", AuthMode: "kerberos", Token: "api-token"},
	} {
		if _, err := NewService(context.Background(), cfg); err == nil {
			t.Fatalf("config %#v was accepted", cfg)
		}
	}
}

func seedMagnetDelivery(t *testing.T, st interface {
	UpsertMovie(context.Context, *domain.Movie) error
	UpsertResource(context.Context, *domain.Resource) error
}) (domain.Movie, domain.Resource) {
	t.Helper()
	ctx := context.Background()
	movie := domain.Movie{NormalizedCode: "CD2-PW-001", Title: "password login fixture"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID:  "sehuatang",
		MovieID:   movie.ID,
		AssetType: "magnet",
		URI:       "magnet:?xt=urn:btih:abcdefabcdefabcdefabcdefabcdefabcdefabcd",
		Infohash:  "abcdefabcdefabcdefabcdefabcdefabcdefabcd",
		Name:      "CD2-PW-001 magnet",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	return movie, resource
}
