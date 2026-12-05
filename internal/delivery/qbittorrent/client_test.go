package qbittorrent

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
	"mgb-light/internal/store/storetest"
	"mgb-light/internal/testproxy"
	"mgb-light/internal/testqb"
	"mgb-light/internal/torrentmeta"
)

func TestApplyMagnetAndRepeatIsIdempotent(t *testing.T) {
	service, st, movie, resource := newServiceFixture(t, nil, 0)
	result, err := service.Apply(context.Background(), movie, resource)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Added || result.Job.State != domain.DeliverySubmitted || result.Job.ExternalID != resource.Infohash {
		t.Fatalf("apply result = %#v", result)
	}
	records := serviceStateServer(t, service).Requests()
	adds := recordsForPath(records, "/api/v2/torrents/add")
	if len(adds) != 1 || adds[0].Hash != resource.Infohash {
		t.Fatalf("add records = %#v", adds)
	}
	if adds[0].SavePath != "/downloads/sehuatang/2026/EBWH-361" {
		t.Fatalf("save path = %q", adds[0].SavePath)
	}
	firstRequestCount := len(records)
	again, err := service.Apply(context.Background(), movie, resource)
	if err != nil {
		t.Fatal(err)
	}
	if again.Added || again.Job.ID != result.Job.ID {
		t.Fatalf("repeated apply = %#v", again)
	}
	if got := len(serviceStateServer(t, service).Requests()); got != firstRequestCount {
		t.Fatalf("repeated apply made %d additional qB requests", got-firstRequestCount)
	}
	var jobCount int
	if err := st.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM delivery_jobs`).Scan(&jobCount); err != nil {
		t.Fatal(err)
	}
	if jobCount != 1 {
		t.Fatalf("job count = %d", jobCount)
	}
	serialized, _ := json.Marshal(result)
	if strings.Contains(string(serialized), "magnet:?xt=") || strings.Contains(string(serialized), "fixture-pass") {
		t.Fatalf("apply result leaked sensitive values: %s", serialized)
	}
}

func TestApplyToUsesExplicitSavePath(t *testing.T) {
	service, _, movie, resource := newServiceFixture(t, nil, 0)
	if _, err := service.ApplyTo(context.Background(), movie, resource, "/downloads/rule-target"); err != nil {
		t.Fatal(err)
	}
	adds := recordsForPath(serviceStateServer(t, service).Requests(), "/api/v2/torrents/add")
	if len(adds) != 1 || adds[0].SavePath != "/downloads/rule-target" {
		t.Fatalf("save path = %#v", adds)
	}
}

func TestApplyRejectsResourceLinkedToAnotherMovie(t *testing.T) {
	service, st, movie, _ := newServiceFixture(t, nil, 0)
	other := domain.Movie{NormalizedCode: "OTHER-999", Title: "other fixture movie"}
	if err := st.UpsertMovie(context.Background(), &other); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: other.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + strings.Repeat("b", 40) + "&dn=fixture",
		Infohash: strings.Repeat("b", 40), Name: "cross-movie fixture",
	}
	if err := st.UpsertResource(context.Background(), &resource); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Apply(context.Background(), movie, resource); err == nil {
		t.Fatal("cross-movie resource unexpectedly reached qBittorrent")
	}
	if got := len(serviceStateServer(t, service).Requests()); got != 0 {
		t.Fatalf("cross-movie apply made %d qB request(s)", got)
	}
	var jobs int
	if err := st.DB().QueryRowContext(context.Background(),
		`SELECT count(*) FROM delivery_jobs`,
	).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("cross-movie apply created %d job(s)", jobs)
	}
}

func TestConcurrentApplyCreatesSingleAdd(t *testing.T) {
	service, _, movie, resource := newServiceFixture(t, nil, 0)
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := service.Apply(context.Background(), movie, resource); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := serviceStateServer(t, service).AddCount(); got != 1 {
		t.Fatalf("add count = %d", got)
	}
}

func TestRemoteDuplicateSkipsAdd(t *testing.T) {
	service, _, movie, resource := newServiceFixture(t, nil, 0)
	serviceStateServer(t, service).SetTorrentState(resource.Infohash, "uploading", 1)
	result, err := service.Apply(context.Background(), movie, resource)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Duplicate || result.Job.State != domain.DeliverySkippedDuplicate {
		t.Fatalf("duplicate result = %#v", result)
	}
	if got := serviceStateServer(t, service).AddCount(); got != 0 {
		t.Fatalf("duplicate preflight made %d add request(s)", got)
	}
}

func TestPendingJobWithRemoteHashDoesNotAddAgain(t *testing.T) {
	service, st, movie, resource := newServiceFixture(t, nil, 0)
	key := "qbittorrent:magnet:" + resource.Infohash
	if _, _, err := st.CreateOrGetDeliveryJob(context.Background(), domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
		SavePath: "/downloads/sehuatang/2026/EBWH-361", DeliveryKey: key,
	}); err != nil {
		t.Fatal(err)
	}
	serviceStateServer(t, service).SetTorrentState(resource.Infohash, "downloading", 0.4)
	result, err := service.Apply(context.Background(), movie, resource)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Duplicate || result.Job.State != domain.DeliverySkippedDuplicate {
		t.Fatalf("recovered pending result = %#v", result)
	}
	if got := serviceStateServer(t, service).AddCount(); got != 0 {
		t.Fatalf("pending recovery made %d add request(s)", got)
	}
}

func TestTorrentPayloadUsesMultipartAndComputedHash(t *testing.T) {
	service, st, movie, _ := newServiceFixture(t, nil, 0)
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "sehuatang", "attachments", "EBWH-362-fixture.torrent"))
	if err != nil {
		t.Fatal(err)
	}
	infohash, err := torrentmeta.InfoHash(data)
	if err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "torrent_file",
		URI:     "https://sehuatang.invalid/forum.php?mod=attachment&aid=fixtureattachment",
		URIHash: domain.HashName("fixture-attachment"), Infohash: infohash,
		TorrentSHA1: sha1Hex(data), Name: "EBWH-362 fixture torrent",
		Attachment: "EBWH-362-fixture.torrent", PublishedAt: "2026-01-03 04:05:06",
		Payload: &domain.TorrentPayload{FileName: "EBWH-362-fixture.torrent", Data: data},
	}
	if err := st.UpsertResource(context.Background(), &resource); err != nil {
		t.Fatal(err)
	}
	result, err := service.Apply(context.Background(), movie, resource)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Added {
		t.Fatalf("torrent apply = %#v", result)
	}
	adds := recordsForPath(serviceStateServer(t, service).Requests(), "/api/v2/torrents/add")
	if len(adds) != 1 || adds[0].AssetType != "torrent_file" || adds[0].Hash != infohash {
		t.Fatalf("multipart add records = %#v", adds)
	}
}

func TestED2KNeverReachesQbittorrent(t *testing.T) {
	service, st, movie, _ := newServiceFixture(t, nil, 0)
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|fixture.bin|1024|22222222222222222222222222222222|/",
		ED2KHash: strings.Repeat("2", 32), Name: "fixture ED2K",
	}
	if err := st.UpsertResource(context.Background(), &resource); err != nil {
		t.Fatal(err)
	}
	if capability := service.Capability("ed2k"); capability.Supported {
		t.Fatal("ED2K capability must be false")
	}
	if _, err := service.Apply(context.Background(), movie, resource); err == nil {
		t.Fatal("ED2K apply unexpectedly succeeded")
	}
	if got := len(serviceStateServer(t, service).Requests()); got != 0 {
		t.Fatalf("ED2K caused %d qB request(s)", got)
	}
	var jobs int
	if err := st.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM delivery_jobs`).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("ED2K created %d job(s)", jobs)
	}
}

func TestRefreshRejectsED2KWithoutAnyQbRequest(t *testing.T) {
	service, st, movie, _ := newServiceFixture(t, nil, 0)
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|fixture-refresh.bin|1024|33333333333333333333333333333333|/",
		ED2KHash: strings.Repeat("3", 32), Name: "fixture ED2K refresh",
	}
	if err := st.UpsertResource(context.Background(), &resource); err != nil {
		t.Fatal(err)
	}

	for _, targetState := range []domain.DeliveryState{
		domain.DeliverySubmitted,
		domain.DeliveryDownloading,
	} {
		t.Run(string(targetState), func(t *testing.T) {
			job, _, err := st.CreateOrGetDeliveryJob(context.Background(), domain.DeliveryJob{
				MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
				SavePath:    "/downloads/agaghhz/2026/EBWH-361",
				DeliveryKey: "qbittorrent:ed2k:refresh-" + string(targetState),
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.TransitionDeliveryJob(context.Background(), job.ID, domain.DeliverySubmitted, resource.ED2KHash); err != nil {
				t.Fatal(err)
			}
			if targetState == domain.DeliveryDownloading {
				if err := st.TransitionDeliveryJob(context.Background(), job.ID, domain.DeliveryDownloading, resource.ED2KHash); err != nil {
					t.Fatal(err)
				}
			}
			job, err = st.DeliveryJobByID(context.Background(), job.ID)
			if err != nil {
				t.Fatal(err)
			}
			refreshed, err := service.Refresh(context.Background(), job)
			if !errors.Is(err, ErrUnsupportedAsset) {
				t.Fatalf("refresh error = %v", err)
			}
			if refreshed == nil || refreshed.State != targetState {
				t.Fatalf("refresh changed job to %#v", refreshed)
			}
			if strings.Contains(err.Error(), resource.URI) {
				t.Fatal("refresh error leaked the full ED2K URI")
			}
			if got := len(serviceStateServer(t, service).Requests()); got != 0 {
				t.Fatalf("ED2K refresh caused %d qB request(s)", got)
			}
		})
	}
}

func TestRetryRejectsED2KWithoutAnyQbRequest(t *testing.T) {
	service, st, movie, _ := newServiceFixture(t, nil, 0)
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|fixture-retry.bin|1024|44444444444444444444444444444444|/",
		ED2KHash: strings.Repeat("4", 32), Name: "fixture ED2K retry",
	}
	if err := st.UpsertResource(context.Background(), &resource); err != nil {
		t.Fatal(err)
	}
	job, _, err := st.CreateOrGetDeliveryJob(context.Background(), domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
		SavePath:    "/downloads/agaghhz/2026/EBWH-361",
		DeliveryKey: "qbittorrent:ed2k:retry",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(context.Background(), job.ID, domain.DeliveryFailed, resource.ED2KHash); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(context.Background(),
		`UPDATE delivery_jobs SET retry_round = 2 WHERE id = $1`, job.ID,
	); err != nil {
		t.Fatal(err)
	}
	job, err = st.DeliveryJobByID(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.Retry(context.Background(), job); !errors.Is(err, ErrUnsupportedAsset) {
		t.Fatalf("retry error = %v", err)
	}
	reloaded, err := st.DeliveryJobByID(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.State != domain.DeliveryFailed || reloaded.RetryRound != 2 {
		t.Fatalf("rejected retry changed job: %#v", reloaded)
	}
	if got := len(serviceStateServer(t, service).Requests()); got != 0 {
		t.Fatalf("ED2K retry caused %d qB request(s)", got)
	}
}

// A rejected retry must not leave the job stuck in pending: delivery is
// synchronous, so nothing would ever pick it up again.
func TestRetryRejectedWithoutInfohashLeavesJobFailed(t *testing.T) {
	service, st, movie, resource := newServiceFixture(t, nil, 0)
	ctx := context.Background()
	job, _, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
		SavePath: "/downloads/fixture", DeliveryKey: delivery.DeliveryKey("qbittorrent", resource),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, ""); err != nil {
		t.Fatal(err)
	}
	// The stored resource loses its infohash, so the retry cannot resolve a
	// remote hash.
	if _, err := st.DB().ExecContext(ctx, `UPDATE resources SET infohash = NULL WHERE id = $1`, resource.ID); err != nil {
		t.Fatal(err)
	}
	resource.Infohash = ""
	failedJob, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	before := serviceStateServer(t, service).AddCount()
	if _, err := service.Retry(ctx, failedJob); err == nil {
		t.Fatal("retry without an infohash was accepted")
	}
	after, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != domain.DeliveryFailed {
		t.Fatalf("state after rejected retry = %q, want failed", after.State)
	}
	if after.RetryRound != failedJob.RetryRound {
		t.Fatalf("retry round changed on rejection: %d -> %d", failedJob.RetryRound, after.RetryRound)
	}
	if serviceStateServer(t, service).AddCount() != before {
		t.Fatal("rejected retry submitted a torrent")
	}
	if count, err := st.DeliveryAttemptCount(ctx, job.ID); err != nil || count != 0 {
		t.Fatalf("rejected retry recorded %d attempt(s) err=%v", count, err)
	}
}

// TestExplicitRetryStartsNewRoundAfterFailure covers the failed -> retry ->
// submitted chain and verifies that attempt history is preserved per round.
func TestExplicitRetryStartsNewRoundAfterFailure(t *testing.T) {
	service, st, movie, resource := newServiceFixture(t, nil, 0)
	ctx := context.Background()
	fake := serviceStateServer(t, service)
	for index := 0; index < 3; index++ {
		fake.InjectNext("/api/v2/torrents/add", http.StatusInternalServerError, "fixture failure")
	}
	if _, err := service.Apply(ctx, movie, resource); err == nil {
		t.Fatal("three failing adds unexpectedly succeeded")
	}
	job, err := st.DeliveryJobByKey(ctx, delivery.DeliveryKey("qbittorrent", resource))
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.DeliveryFailed {
		t.Fatalf("state = %q", job.State)
	}
	if _, err := service.Apply(ctx, movie, resource); !errors.Is(err, ErrExplicitRetry) {
		t.Fatalf("apply on failed job error = %v", err)
	}
	addsBefore := fake.AddCount()

	result, err := service.Retry(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Added || result.Job.State != domain.DeliverySubmitted {
		t.Fatalf("retry result = %#v", result)
	}
	if fake.AddCount() != addsBefore+1 {
		t.Fatalf("retry add count = %d, want %d", fake.AddCount(), addsBefore+1)
	}
	reloaded, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.RetryRound != 1 {
		t.Fatalf("retry round = %d", reloaded.RetryRound)
	}
	if history, err := st.DeliveryAttemptHistory(ctx, job.ID); err != nil || history != 4 {
		t.Fatalf("attempt history = %d err=%v", history, err)
	}
	if _, err := service.Retry(ctx, reloaded); err == nil {
		t.Fatal("retry of a submitted job was accepted")
	}
	if fake.AddCount() != addsBefore+1 {
		t.Fatal("retry of a submitted job submitted another torrent")
	}
}

func TestTorrentWithoutInfoHashIsRejectedBeforeDelivery(t *testing.T) {
	service, st, movie, _ := newServiceFixture(t, nil, 0)
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "torrent_file",
		URI:         "https://sehuatang.invalid/forum.php?mod=attachment&aid=missing-infohash",
		TorrentSHA1: strings.Repeat("3", 40), Name: "missing-infohash.torrent",
		Payload: &domain.TorrentPayload{FileName: "missing-infohash.torrent", Data: []byte("fixture")},
	}
	if err := st.UpsertResource(context.Background(), &resource); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Apply(context.Background(), movie, resource); err == nil {
		t.Fatal("torrent without infohash unexpectedly succeeded")
	}
	if got := len(serviceStateServer(t, service).Requests()); got != 0 {
		t.Fatalf("missing infohash caused %d qB request(s)", got)
	}
	var jobs int
	if err := st.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM delivery_jobs`).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("missing infohash created %d job(s)", jobs)
	}
}

func TestUnauthorizedReauthenticatesOnce(t *testing.T) {
	service, _, movie, resource := newServiceFixture(t, nil, 0)
	serviceStateServer(t, service).InjectNext("/api/v2/torrents/add", http.StatusUnauthorized, "Unauthorized")
	result, err := service.Apply(context.Background(), movie, resource)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Added {
		t.Fatalf("result = %#v", result)
	}
	records := serviceStateServer(t, service).Requests()
	logins := recordsForPath(records, "/api/v2/auth/login")
	if len(logins) != 2 {
		t.Fatalf("login count = %d", len(logins))
	}
}

func TestRetryableAddFailuresAndAttemptCap(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			service, st, movie, resource := newServiceFixture(t, nil, 0)
			serviceStateServer(t, service).InjectNext("/api/v2/torrents/add", status, "fixture failure")
			result, err := service.Apply(context.Background(), movie, resource)
			if err != nil {
				t.Fatal(err)
			}
			if !result.Added || result.Attempts != 2 {
				t.Fatalf("retry result = %#v", result)
			}
			if attempts, _ := st.DeliveryAttemptCount(context.Background(), result.Job.ID); attempts != 2 {
				t.Fatalf("attempt records = %d", attempts)
			}
		})
	}
	t.Run("three failures", func(t *testing.T) {
		service, st, movie, resource := newServiceFixture(t, nil, 0)
		for index := 0; index < 3; index++ {
			serviceStateServer(t, service).InjectNext("/api/v2/torrents/add", http.StatusInternalServerError, "fixture failure")
		}
		result, err := service.Apply(context.Background(), movie, resource)
		if result == nil {
			t.Fatalf("three failures returned nil result: %v", err)
		}
		if err == nil || result.Attempts != 3 {
			t.Fatalf("failure result=%#v err=%v", result, err)
		}
		if result.Job.State != domain.DeliverySubmitted {
			// The in-memory job copy is not refreshed after the final transition.
			reloaded, lookupErr := st.DeliveryJobByKey(context.Background(), result.Job.DeliveryKey)
			if lookupErr != nil || reloaded.State != domain.DeliveryFailed {
				t.Fatalf("final job state = %#v err=%v", reloaded, lookupErr)
			}
		}
		if attempts, _ := st.DeliveryAttemptCount(context.Background(), result.Job.ID); attempts != 3 {
			t.Fatalf("attempt records = %d", attempts)
		}
	})
}

func TestTimeoutStopsAfterThreeAttempts(t *testing.T) {
	service, st, movie, resource := newServiceFixture(t, nil, 25*time.Millisecond)
	for index := 0; index < 3; index++ {
		serviceStateServer(t, service).InjectNextDelay("/api/v2/torrents/info", http.StatusOK, "[]", 100*time.Millisecond)
	}
	result, err := service.Apply(context.Background(), movie, resource)
	if err == nil {
		t.Fatal("timeout unexpectedly succeeded")
	}
	if result.Attempts != 3 {
		t.Fatalf("attempts = %d", result.Attempts)
	}
	reloaded, lookupErr := st.DeliveryJobByKey(context.Background(), result.Job.DeliveryKey)
	if lookupErr != nil || reloaded.State != domain.DeliveryFailed {
		t.Fatalf("job after timeout = %#v err=%v", reloaded, lookupErr)
	}
}

func TestAuthenticationFailureDoesNotAdd(t *testing.T) {
	service, _, movie, resource := newServiceFixture(t, nil, 0)
	service.cfg.Password = "wrong" + "-pass"
	result, err := service.Apply(context.Background(), movie, resource)
	if err == nil {
		t.Fatal("authentication failure was accepted")
	}
	if result == nil || result.Job.State != domain.DeliveryPending {
		t.Fatalf("auth failure result = %#v", result)
	}
	if got := serviceStateServer(t, service).AddCount(); got != 0 {
		t.Fatalf("authentication failure made %d add request(s)", got)
	}
}

func TestWrongAddBodyFailsClosed(t *testing.T) {
	service, st, movie, resource := newServiceFixture(t, nil, 0)
	serviceStateServer(t, service).InjectNext("/api/v2/torrents/add", http.StatusOK, "Fails.")
	result, err := service.Apply(context.Background(), movie, resource)
	if err == nil {
		t.Fatal("Fails response was accepted")
	}
	if result == nil {
		t.Fatal("wrong-body response returned nil result")
	}
	reloaded, lookupErr := st.DeliveryJobByKey(context.Background(), result.Job.DeliveryKey)
	if lookupErr != nil || reloaded.State != domain.DeliveryFailed {
		t.Fatalf("job after wrong body = %#v err=%v", reloaded, lookupErr)
	}
	if got := serviceStateServer(t, service).AddCount(); got != 1 {
		t.Fatalf("wrong-body add count = %d", got)
	}
}

func TestQBUsesDirectTransportDespiteGlobalProxy(t *testing.T) {
	proxyServer := testproxy.New()
	defer proxyServer.Close()
	service, _, movie, resource := newServiceFixture(t, proxyServer, 0)
	if _, err := service.Apply(context.Background(), movie, resource); err != nil {
		t.Fatal(err)
	}
	if proxyServer.Hits.Load() != 0 || proxyServer.ConnectHits.Load() != 0 {
		t.Fatalf("qB proxy hits=%d connect=%d", proxyServer.Hits.Load(), proxyServer.ConnectHits.Load())
	}
	if info := service.cfg.Registry.InfoFor("qbittorrent"); info.Mode != proxy.ModeDirect {
		t.Fatalf("qB mode = %q", info.Mode)
	}
}

func TestStatusRefreshTransitionsToCompleted(t *testing.T) {
	service, st, movie, resource := newServiceFixture(t, nil, 0)
	result, err := service.Apply(context.Background(), movie, resource)
	if err != nil {
		t.Fatal(err)
	}
	fake := serviceStateServer(t, service)
	fake.SetTorrentState(resource.Infohash, "downloading", 0.25)
	job, err := service.Refresh(context.Background(), result.Job)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.DeliveryDownloading {
		t.Fatalf("downloading state = %q", job.State)
	}
	fake.SetTorrentState(resource.Infohash, "uploading", 1)
	job, err = service.Refresh(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.DeliveryCompleted {
		t.Fatalf("completed state = %q", job.State)
	}
	persisted, err := st.DeliveryJobByKey(context.Background(), job.DeliveryKey)
	if err != nil || persisted.State != domain.DeliveryCompleted {
		t.Fatalf("persisted status = %#v err=%v", persisted, err)
	}
}

var fixtureServers sync.Map

func newServiceFixture(t *testing.T, globalProxy *testproxy.Server, timeout time.Duration) (*Service, *store.Store, domain.Movie, domain.Resource) {
	t.Helper()
	st, _ := storetest.New(t)
	if err := st.SeedSources(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryTarget(context.Background(), "qbittorrent", "qbittorrent", "qBittorrent", true); err != nil {
		t.Fatal(err)
	}
	fake := testqb.New()
	t.Cleanup(fake.Close)
	fixtureServers.Store(st, fake)

	settings := proxy.Settings{
		Enabled:        globalProxy != nil,
		NoProxy:        nil,
		ConnectTimeout: time.Second,
		RequestTimeout: time.Second,
		Sources: map[string]proxy.SourceSettings{
			"qbittorrent": {Mode: proxy.ModeDirect},
			"sehuatang":   {Mode: proxy.ModeDirect},
		},
	}
	if globalProxy != nil {
		settings.URL = globalProxy.URL
	}
	registry, err := proxy.NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewService(Config{
		BaseURL: fake.URL, Username: fake.Username, Password: fake.Password,
		SaveRoot: "/downloads", Timeout: timeout, Registry: registry, Store: st,
	})
	if err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "EBWH-361", Title: "fixture movie", ReleaseDate: "2026-01-02"}
	if err := st.UpsertMovie(context.Background(), &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + strings.Repeat("a", 40) + "&dn=fixture",
		Infohash: strings.Repeat("a", 40), Name: "EBWH-361 fixture magnet",
	}
	if err := st.UpsertResource(context.Background(), &resource); err != nil {
		t.Fatal(err)
	}
	return service, st, movie, resource
}

func TestDeleteTorrentRemovesTorrentAndFiles(t *testing.T) {
	service, _, movie, resource := newServiceFixture(t, nil, 0)
	ctx := context.Background()
	if _, err := service.Apply(ctx, movie, resource); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteTorrent(ctx, strings.ToUpper(resource.Infohash), true); err != nil {
		t.Fatal(err)
	}
	deletes := recordsForPath(serviceStateServer(t, service).Requests(), "/api/v2/torrents/delete")
	if len(deletes) != 1 {
		t.Fatalf("delete records = %#v", deletes)
	}
	if deletes[0].Hash != resource.Infohash || !deletes[0].DeleteFiles {
		t.Fatalf("delete record = %#v", deletes[0])
	}
	exists, err := service.remoteExists(ctx, resource.Infohash)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("torrent still exists after DeleteTorrent")
	}
}

func TestDeleteTorrentRejectsEmptyHash(t *testing.T) {
	service, _, _, _ := newServiceFixture(t, nil, 0)
	if err := service.DeleteTorrent(context.Background(), "  ", true); err == nil {
		t.Fatal("empty hash must be rejected")
	}
	if records := recordsForPath(serviceStateServer(t, service).Requests(), "/api/v2/torrents/delete"); len(records) != 0 {
		t.Fatalf("invalid delete reached qB: %#v", records)
	}
}

func serviceStateServer(t *testing.T, service *Service) *testqb.Server {
	t.Helper()
	value, ok := fixtureServers.Load(service.cfg.Store)
	if !ok {
		t.Fatal("fake qB server not registered")
	}
	return value.(*testqb.Server)
}

func recordsForPath(records []testqb.Request, path string) []testqb.Request {
	var out []testqb.Request
	for _, record := range records {
		if record.Path == path {
			out = append(out, record)
		}
	}
	return out
}

func sha1Hex(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}
