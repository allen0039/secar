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
	"google.golang.org/grpc/metadata"

	"mgb-light/internal/delivery"
	"mgb-light/internal/delivery/cd2pb"
	"mgb-light/internal/domain"
	"mgb-light/internal/store"
	"mgb-light/internal/store/storetest"
)

type fakeCloudDrive struct {
	cd2pb.UnimplementedCloudDriveFileSrvServer
	mu          sync.Mutex
	token       string
	offline     []*cd2pb.OfflineFile
	addedURL    string
	addedFolder string
	addCalls    int
	addErr      error
	deleted     []string
	deleteFail  bool
}

func (f *fakeCloudDrive) DeleteFile(ctx context.Context, request *cd2pb.FileRequest) (*cd2pb.FileOperationResult, error) {
	if err := f.authorize(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, request.GetPath())
	if f.deleteFail {
		return &cd2pb.FileOperationResult{Success: false, ErrorMessage: "delete rejected"}, nil
	}
	return &cd2pb.FileOperationResult{Success: true}, nil
}

func (f *fakeCloudDrive) authorize(ctx context.Context) error {
	values := metadata.ValueFromIncomingContext(ctx, "authorization")
	if len(values) != 1 || values[0] != "Bearer "+f.token {
		return grpc.Errorf(16, "unauthorized")
	}
	return nil
}

func (f *fakeCloudDrive) AddOfflineFiles(ctx context.Context, request *cd2pb.AddOfflineFileRequest) (*cd2pb.FileOperationResult, error) {
	if err := f.authorize(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addErr != nil {
		return nil, f.addErr
	}
	f.addCalls++
	f.addedURL = request.GetUrls()
	f.addedFolder = request.GetToFolder()
	infoHash := strings.TrimPrefix(request.GetUrls(), "magnet:?xt=urn:btih:")
	if strings.HasPrefix(strings.ToLower(request.GetUrls()), "ed2k://") {
		parts := strings.Split(strings.TrimPrefix(request.GetUrls(), "ed2k://"), "|")
		if len(parts) >= 5 {
			infoHash = parts[4]
		}
	}
	f.offline = append(f.offline, &cd2pb.OfflineFile{
		Name:     "test",
		Url:      request.GetUrls(),
		InfoHash: infoHash,
		Status:   cd2pb.OfflineFileStatus_OFFLINE_DOWNLOADING,
	})
	return &cd2pb.FileOperationResult{
		Success:         true,
		ResultFilePaths: []string{"/115/Downloads/test"},
	}, nil
}

func (f *fakeCloudDrive) ListOfflineFilesByPath(ctx context.Context, _ *cd2pb.FileRequest) (*cd2pb.OfflineFileListResult, error) {
	if err := f.authorize(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	files := make([]*cd2pb.OfflineFile, len(f.offline))
	copy(files, f.offline)
	return &cd2pb.OfflineFileListResult{OfflineFiles: files}, nil
}

func (f *fakeCloudDrive) setStatus(status cd2pb.OfflineFileStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.offline) > 0 {
		f.offline[0].Status = status
	}
}

func (f *fakeCloudDrive) seedOffline(hash string, status cd2pb.OfflineFileStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.offline = append(f.offline, &cd2pb.OfflineFile{
		Name: "remote-existing", InfoHash: hash, Status: status,
		Url: "magnet:?xt=urn:btih:" + hash,
	})
}

func (f *fakeCloudDrive) setAddError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addErr = err
}

func (f *fakeCloudDrive) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addCalls
}

func TestCloudDrive2MagnetDeliveryAndRefresh(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "cd2-delivery-test-master-key")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeCloudDrive{token: "fixture-cloud-token"}
	grpcServer := grpc.NewServer()
	cd2pb.RegisterCloudDriveFileSrvServer(grpcServer, fake)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = listener.Close()
	})

	st := openDeliveryStore(t)
	movie := domain.Movie{NormalizedCode: "TEST-001", Title: "fixture"}
	if err := st.UpsertMovie(context.Background(), &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID:  "sehuatang",
		MovieID:   movie.ID,
		AssetType: "magnet",
		URI:       "magnet:?xt=urn:btih:abcdefabcdefabcdefabcdefabcdefabcdefabcd",
		Infohash:  "abcdefabcdefabcdefabcdefabcdefabcdefabcd",
		Name:      "TEST-001 magnet",
	}
	if err := st.UpsertResource(context.Background(), &resource); err != nil {
		t.Fatal(err)
	}

	service, err := NewService(context.Background(), Config{
		Endpoint: "http://" + listener.Addr().String(),
		Token:    fake.token,
		SaveRoot: "/115/Downloads",
		Timeout:  3 * time.Second,
		Store:    st,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if err := service.Test(context.Background()); err != nil {
		t.Fatal(err)
	}

	result, err := service.Apply(context.Background(), movie, resource, "/115/Downloads")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Added || result.Job.State != domain.DeliverySubmitted {
		t.Fatalf("apply result = %#v", result)
	}
	if fake.addCalls != 1 || fake.addedFolder != "/115/Downloads" || !strings.HasPrefix(fake.addedURL, "magnet:?") {
		t.Fatalf("add request = calls:%d folder:%q url:%q", fake.addCalls, fake.addedFolder, fake.addedURL)
	}

	duplicate, err := service.Apply(context.Background(), movie, resource, "/115/Downloads")
	if err != nil {
		t.Fatal(err)
	}
	if !duplicate.Duplicate || fake.addCalls != 1 {
		t.Fatalf("duplicate apply = %#v, add calls=%d", duplicate, fake.addCalls)
	}

	job, err := st.DeliveryJobByID(context.Background(), result.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	refreshed, err := service.Refresh(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.State != domain.DeliveryDownloading {
		t.Fatalf("downloading state = %q", refreshed.State)
	}
	fake.setStatus(cd2pb.OfflineFileStatus_OFFLINE_FINISHED)
	refreshed, err = service.Refresh(context.Background(), refreshed)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.State != domain.DeliveryCompleted {
		t.Fatalf("completed state = %q", refreshed.State)
	}
}

func TestCloudDrive2SupportsED2K(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "cd2-ed2k-test-master-key")
	service := &Service{cfg: Config{SaveRoot: "/115/Downloads"}}
	capability := service.Capability("ed2k")
	if !capability.Supported {
		t.Fatalf("capability = %#v", capability)
	}
}

func TestCloudDrive2DeleteFilePathSafety(t *testing.T) {
	service := &Service{cfg: Config{SaveRoot: "/115/Downloads"}}
	for _, path := range []string{
		"", "relative/file.mkv", "/", "/115/Downloads", "/115/Downloads/../secret",
		`/115/Downloads\file.mkv`, "/115/Downloads/file\nname", "/other/file.mkv",
	} {
		if err := service.validateDeletePath(path); err == nil {
			t.Fatalf("path %q was accepted", path)
		}
	}
	for _, path := range []string{
		"/115/Downloads/file.mkv",
		"/115/Downloads/ABC-123/ABC-123.strm",
	} {
		if err := service.validateDeletePath(path); err != nil {
			t.Fatalf("path %q rejected: %v", path, err)
		}
	}
	rootService := &Service{cfg: Config{SaveRoot: "/"}}
	if err := rootService.validateDeletePath("/anywhere/file.mkv"); err != nil {
		t.Fatalf("root save root rejected absolute path: %v", err)
	}
}

func TestCloudDrive2DeleteFileCallsRPC(t *testing.T) {
	fake, service, _, _, _ := newCloudDriveFixture(t)
	ctx := context.Background()
	if err := service.DeleteFile(ctx, "/115/Downloads/ABC-123/ABC-123.mkv"); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	deleted := append([]string(nil), fake.deleted...)
	fake.mu.Unlock()
	if len(deleted) != 1 || deleted[0] != "/115/Downloads/ABC-123/ABC-123.mkv" {
		t.Fatalf("deleted paths = %#v", deleted)
	}
}

func TestCloudDrive2DeleteFileReportsRemoteFailure(t *testing.T) {
	fake, service, _, _, _ := newCloudDriveFixture(t)
	fake.mu.Lock()
	fake.deleteFail = true
	fake.mu.Unlock()
	if err := service.DeleteFile(context.Background(), "/115/Downloads/ABC-123/ABC-123.mkv"); err == nil {
		t.Fatal("remote delete failure was ignored")
	}
}

func newCloudDriveFixture(t *testing.T) (*fakeCloudDrive, *Service, *store.Store, domain.Movie, domain.Resource) {
	t.Helper()
	t.Setenv("MGB_MASTER_KEY", "{{SECRET_vdvhq2xe}}")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeCloudDrive{token: "{{SECRET_h25naps2}}"}
	grpcServer := grpc.NewServer()
	cd2pb.RegisterCloudDriveFileSrvServer(grpcServer, fake)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = listener.Close()
	})
	st := openDeliveryStore(t)
	ctx := context.Background()
	movie := domain.Movie{NormalizedCode: "RETRY-001", Title: "retry fixture"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:abcdefabcdefabcdefabcdefabcdefabcdefabcdefab",
		Infohash: "abcdefabcdefabcdefabcdefabcdefabcdefabcdefab",
		Name:     "RETRY-001 magnet",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	service, err := NewService(ctx, Config{
		Endpoint: "http://" + listener.Addr().String(),
		Token:    fake.token,
		SaveRoot: "/115/Downloads",
		Timeout:  3 * time.Second,
		Store:    st,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return fake, service, st, movie, resource
}

func TestCloudDrive2ExplicitRetryAfterFailure(t *testing.T) {
	fake, service, st, movie, resource := newCloudDriveFixture(t)
	ctx := context.Background()
	job, _, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: TargetID,
		SavePath: "/115/Downloads", DeliveryKey: delivery.DeliveryKey(TargetID, resource),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Apply(ctx, movie, resource, "/115/Downloads"); !errors.Is(err, ErrExplicitRetry) {
		t.Fatalf("apply on failed job error = %v", err)
	}
	if fake.addCalls != 0 {
		t.Fatalf("failed job triggered %d add call(s)", fake.addCalls)
	}

	failedJob, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Retry(ctx, failedJob)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Added || result.Job.State != domain.DeliverySubmitted {
		t.Fatalf("retry result = %#v", result)
	}
	if fake.addCalls != 1 {
		t.Fatalf("retry add calls = %d", fake.addCalls)
	}
	reloaded, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.RetryRound != 1 || reloaded.State != domain.DeliverySubmitted {
		t.Fatalf("job after retry = %#v", reloaded)
	}
	if _, err := service.Retry(ctx, reloaded); err == nil {
		t.Fatal("retry of a submitted job was accepted")
	}
	if fake.addCalls != 1 {
		t.Fatalf("duplicate retry submitted another offline task: %d", fake.addCalls)
	}
}

func TestCloudDrive2ED2KDeliveryAndDuplicate(t *testing.T) {
	fake, service, st, movie, resource := newCloudDriveFixture(t)
	ctx := context.Background()
	ed2k := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|RETRY-001.mp4|1|22222222222222222222222222222222|/",
		ED2KHash: strings.Repeat("2", 32), Name: "RETRY-001 ed2k",
	}
	if err := st.UpsertResource(ctx, &ed2k); err != nil {
		t.Fatal(err)
	}
	result, err := service.Apply(ctx, movie, ed2k, "/115/Downloads")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Added || result.Job.State != domain.DeliverySubmitted {
		t.Fatalf("apply result = %#v", result)
	}
	if fake.addCalls != 1 || !strings.HasPrefix(fake.addedURL, "ed2k://") {
		t.Fatalf("add request = calls:%d url:%q", fake.addCalls, fake.addedURL)
	}
	duplicate, err := service.Apply(ctx, movie, ed2k, "/115/Downloads")
	if err != nil {
		t.Fatal(err)
	}
	if !duplicate.Duplicate || fake.addCalls != 1 {
		t.Fatalf("duplicate apply = %#v, add calls=%d", duplicate, fake.addCalls)
	}
	job, err := st.DeliveryJobByID(ctx, result.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.DeliverySubmitted || job.ExternalID != ed2k.ED2KHash {
		t.Fatalf("stored ED2K job = %#v", job)
	}
	_ = resource
}

func TestCloudDrive2RetryED2K(t *testing.T) {
	fake, service, st, movie, _ := newCloudDriveFixture(t)
	ctx := context.Background()
	ed2k := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|RETRY-001.mp4|1|22222222222222222222222222222222|/",
		ED2KHash: strings.Repeat("2", 32), Name: "RETRY-001 ed2k",
	}
	if err := st.UpsertResource(ctx, &ed2k); err != nil {
		t.Fatal(err)
	}
	job, _, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: ed2k.ID, TargetID: TargetID,
		SavePath: "/115/Downloads", DeliveryKey: delivery.DeliveryKey(TargetID, ed2k),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, ""); err != nil {
		t.Fatal(err)
	}
	failedJob, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Retry(ctx, failedJob)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Added || result.Job.State != domain.DeliverySubmitted {
		t.Fatalf("retry result = %#v", result)
	}
	if fake.addCalls != 1 || !strings.HasPrefix(fake.addedURL, "ed2k://") {
		t.Fatalf("ED2K retry request = calls:%d url:%q", fake.addCalls, fake.addedURL)
	}
	reloaded, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.State != domain.DeliverySubmitted || reloaded.RetryRound != 1 {
		t.Fatalf("job after ED2K retry = %#v", reloaded)
	}
}

func TestCloudDrive2RefreshSubmittedToFailedOnRemoteError(t *testing.T) {
	fake, service, st, movie, resource := newCloudDriveFixture(t)
	ctx := context.Background()
	result, err := service.Apply(ctx, movie, resource, "/115/Downloads")
	if err != nil {
		t.Fatal(err)
	}
	if result.Job.State != domain.DeliverySubmitted {
		t.Fatalf("initial state = %q", result.Job.State)
	}
	fake.setStatus(cd2pb.OfflineFileStatus_OFFLINE_ERROR)
	job, err := st.DeliveryJobByID(ctx, result.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	refreshed, err := service.Refresh(ctx, job)
	if err != nil {
		t.Fatalf("refresh submitted->failed: %v", err)
	}
	if refreshed.State != domain.DeliveryFailed {
		t.Fatalf("state = %q, want failed", refreshed.State)
	}
}

func TestCloudDrive2ApplyGRPCFailureRecordsFailedAndRetrySucceeds(t *testing.T) {
	fake, service, st, movie, resource := newCloudDriveFixture(t)
	ctx := context.Background()
	fake.setAddError(grpc.Errorf(14, "temporary transport failure"))
	if _, err := service.Apply(ctx, movie, resource, "/115/Downloads"); err == nil {
		t.Fatal("Apply succeeded despite a gRPC failure")
	}
	jobs, err := st.DeliveryJobs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].State != domain.DeliveryFailed {
		t.Fatalf("jobs after gRPC failure = %#v", jobs)
	}
	attempts, err := st.DeliveryAttemptCount(ctx, jobs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if attempts == 0 {
		t.Fatal("gRPC failure did not append a delivery attempt")
	}
	fake.setAddError(nil)
	failed, err := st.DeliveryJobByID(ctx, jobs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Retry(ctx, failed)
	if err != nil {
		t.Fatalf("retry after gRPC failure: %v", err)
	}
	if !result.Added || result.Job.State != domain.DeliverySubmitted {
		t.Fatalf("retry result = %#v", result)
	}
}

func TestCloudDrive2RemoteExistingAdvancesJob(t *testing.T) {
	fake, service, st, movie, resource := newCloudDriveFixture(t)
	ctx := context.Background()
	fake.seedOffline(resource.Infohash, cd2pb.OfflineFileStatus_OFFLINE_DOWNLOADING)
	result, err := service.Apply(ctx, movie, resource, "/115/Downloads")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Duplicate || result.Job.State != domain.DeliveryDownloading {
		t.Fatalf("remote-existing result = %#v", result)
	}
	if fake.calls() != 0 {
		t.Fatalf("remote-existing job submitted %d new offline task(s)", fake.calls())
	}
	stored, err := st.DeliveryJobByID(ctx, result.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != domain.DeliveryDownloading {
		t.Fatalf("stored state = %q, want downloading", stored.State)
	}
}

func TestCloudDrive2ConcurrentApplySubmitsOnce(t *testing.T) {
	fake, service, _, movie, resource := newCloudDriveFixture(t)
	ctx := context.Background()
	var wait sync.WaitGroup
	errs := make(chan error, 8)
	for index := 0; index < 8; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := service.Apply(ctx, movie, resource, "/115/Downloads")
			errs <- err
		}()
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent apply failed: %v", err)
		}
	}
	if calls := fake.calls(); calls != 1 {
		t.Fatalf("concurrent Apply submitted %d offline tasks, want 1", calls)
	}
}

func TestCloudDrive2RecordsAcceptedPushAndSkipsDuplicateEvidence(t *testing.T) {
	fake, service, st, movie, resource := newCloudDriveFixture(t)
	ctx := context.Background()
	result, err := service.Apply(ctx, movie, resource, "/115/Downloads")
	if err != nil {
		t.Fatal(err)
	}
	successes, err := successAttempts(ctx, st, result.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if successes != 1 {
		t.Fatalf("accepted push wrote %d success attempts, want 1", successes)
	}

	// A remote-existing duplicate is not a new acceptance, so it must not add a
	// second success row.
	other := domain.Movie{NormalizedCode: "DUP-002", Title: "duplicate fixture"}
	if err := st.UpsertMovie(ctx, &other); err != nil {
		t.Fatal(err)
	}
	duplicateResource := domain.Resource{
		SourceID: "sehuatang", MovieID: other.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + strings.Repeat("1", 40),
		Infohash: strings.Repeat("1", 40), Name: "DUP-002 magnet",
	}
	if err := st.UpsertResource(ctx, &duplicateResource); err != nil {
		t.Fatal(err)
	}
	fake.seedOffline(duplicateResource.Infohash, cd2pb.OfflineFileStatus_OFFLINE_DOWNLOADING)
	duplicate, err := service.Apply(ctx, other, duplicateResource, "/115/Downloads")
	if err != nil {
		t.Fatal(err)
	}
	if !duplicate.Duplicate {
		t.Fatalf("remote-existing apply = %#v", duplicate)
	}
	duplicateSuccesses, err := successAttempts(ctx, st, duplicate.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if duplicateSuccesses != 0 {
		t.Fatalf("duplicate wrote %d success attempts, want 0", duplicateSuccesses)
	}
}

func successAttempts(ctx context.Context, st *store.Store, jobID string) (int, error) {
	var count int
	err := st.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM delivery_attempts WHERE job_id = $1 AND status = 'success'`,
		jobID).Scan(&count)
	return count, err
}

func openDeliveryStore(t *testing.T) *store.Store {
	t.Helper()
	st, _ := storetest.New(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct {
		id   string
		name string
	}{
		{id: "qbittorrent", name: "qBittorrent"},
		{id: TargetID, name: "CloudDrive2"},
	} {
		if err := st.InsertDeliveryTarget(ctx, target.id, target.id, target.name, true); err != nil {
			t.Fatal(err)
		}
	}
	return st
}
