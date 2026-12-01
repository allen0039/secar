package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/testqb"
)

func seedDeliveryMovie(t *testing.T, env *testEnvironment, sourceID string) (domain.Movie, domain.Resource) {
	t.Helper()
	ctx := context.Background()
	if err := env.app.Store.EnsureSource(ctx, sourceID, "content", sourceID, ""); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{
		NormalizedCode: "EBWH-361",
		Title:          "fixture movie",
		ReleaseDate:    "2026-01-02",
	}
	if err := env.app.Store.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: sourceID, MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + strings.Repeat("a", 40) + "&dn=fixture",
		Infohash: strings.Repeat("a", 40), Name: "[EBWH-361] " + sourceID + " magnet",
	}
	if err := env.app.Store.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	return movie, resource
}

func TestDeliveryPreviewAndApplyUseResourceSourceInSavePath(t *testing.T) {
	for _, sourceID := range []string{"sehuatang", "agaghhz"} {
		t.Run(sourceID, func(t *testing.T) {
			fake := testqb.New()
			defer fake.Close()
			env := newEnvironment(t, nil)
			token := env.csrf(t)
			status, body, _ := env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
				"avfan_base_url":        "https://avfan.com",
				"sehuatang_base_url":    "https://sehuatang.net",
				"qbittorrent_url":       fake.URL,
				"qbittorrent_user":      fake.Username,
				"qbittorrent_password":  fake.Password,
				"qbittorrent_save_dir":  "/root",
				"cd2_url":               "",
				"cd2_save_dir":          "",
				"auto_sync":             false,
				"sync_interval_minutes": 30,
			}, token)
			if status != http.StatusOK {
				t.Fatalf("save integrations status=%d body=%#v", status, body)
			}
			movie, resource := seedDeliveryMovie(t, env, sourceID)
			want := "/root/" + sourceID + "/2026/EBWH-361"

			status, preview, _ := env.request(t, http.MethodPost, "/api/delivery", map[string]any{
				"movie_id": movie.ID, "resource_id": resource.ID, "target": "qbittorrent",
			}, token)
			if status != http.StatusOK {
				t.Fatalf("preview status=%d body=%#v", status, preview)
			}
			if got := preview["save_path"]; got != want {
				t.Fatalf("preview save_path = %#v, want %q", got, want)
			}

			status, result, _ := env.request(t, http.MethodPost, "/api/delivery", map[string]any{
				"movie_id": movie.ID, "resource_id": resource.ID, "target": "qbittorrent", "apply": true,
			}, token)
			if status != http.StatusOK {
				t.Fatalf("apply status=%d body=%#v", status, result)
			}
			var addSavePath string
			for _, record := range fake.Requests() {
				if record.Path == "/api/v2/torrents/add" {
					addSavePath = record.SavePath
				}
			}
			if addSavePath != want {
				t.Fatalf("qBittorrent savepath = %q, want %q", addSavePath, want)
			}
		})
	}
}

func TestAPIRefreshRejectsED2KWithoutAnyQbRequest(t *testing.T) {
	fake := testqb.New()
	defer fake.Close()
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	configureQB(t, env, token, fake)
	movie, _ := seedDeliveryMovie(t, env, "agaghhz")
	ctx := context.Background()
	resource := domain.Resource{
		SourceID: "agaghhz", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|fixture-api-refresh.bin|1024|55555555555555555555555555555555|/",
		ED2KHash: strings.Repeat("5", 32), Name: "fixture API ED2K refresh",
	}
	if err := env.app.Store.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
		SavePath:    "/downloads/agaghhz/2026/EBWH-361",
		DeliveryKey: "qbittorrent:ed2k:api-refresh",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, resource.ED2KHash); err != nil {
		t.Fatal(err)
	}

	status, body, _ := env.request(t, http.MethodPost, "/api/deliveries/"+job.ID+"/refresh", map[string]any{}, token)
	if status < 400 || status >= 500 {
		t.Fatalf("ED2K refresh status=%d body=%#v", status, body)
	}
	errorBody, _ := body["error"].(map[string]any)
	if code, _ := errorBody["code"].(string); code != "delivery_unsupported" {
		t.Fatalf("ED2K refresh error code=%#v body=%#v", errorBody["code"], body)
	}
	if got := len(fake.Requests()); got != 0 {
		t.Fatalf("ED2K API refresh caused %d qB request(s)", got)
	}
}

func configureQB(t *testing.T, env *testEnvironment, token string, fake *testqb.Server) {
	t.Helper()
	status, body, _ := env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"avfan_base_url":        "https://avfan.com",
		"sehuatang_base_url":    "https://sehuatang.net",
		"qbittorrent_url":       fake.URL,
		"qbittorrent_user":      fake.Username,
		"qbittorrent_password":  fake.Password,
		"qbittorrent_save_dir":  "/downloads",
		"cd2_url":               "",
		"cd2_save_dir":          "",
		"auto_sync":             false,
		"sync_interval_minutes": 30,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("save integrations status=%d body=%#v", status, body)
	}
}

func deliveryState(t *testing.T, env *testEnvironment, jobID string) domain.DeliveryState {
	t.Helper()
	job, err := env.app.Store.DeliveryJobByID(context.Background(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	return job.State
}

func TestFailedDeliveryCanBeRetriedThroughAPI(t *testing.T) {
	fake := testqb.New()
	defer fake.Close()
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	configureQB(t, env, token, fake)
	movie, resource := seedDeliveryMovie(t, env, "sehuatang")

	for index := 0; index < 3; index++ {
		fake.InjectNext("/api/v2/torrents/add", http.StatusInternalServerError, "fixture failure")
	}
	status, body, _ := env.request(t, http.MethodPost, "/api/delivery", map[string]any{
		"movie_id": movie.ID, "resource_id": resource.ID, "target": "qbittorrent", "apply": true,
	}, token)
	if status == http.StatusOK {
		t.Fatalf("failing delivery reported success: %#v", body)
	}
	job, err := env.app.Store.DeliveryJobByKey(context.Background(), "qbittorrent:magnet:"+resource.Infohash)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.DeliveryFailed {
		t.Fatalf("job state after failures = %q", job.State)
	}
	addsBefore := fake.AddCount()

	status, retried, _ := env.request(t, http.MethodPost, "/api/deliveries/"+job.ID+"/retry", map[string]any{}, token)
	if status != http.StatusOK {
		t.Fatalf("retry status=%d body=%#v", status, retried)
	}
	if state := deliveryState(t, env, job.ID); state != domain.DeliverySubmitted {
		t.Fatalf("state after retry = %q", state)
	}
	if fake.AddCount() != addsBefore+1 {
		t.Fatalf("retry add count = %d, want %d", fake.AddCount(), addsBefore+1)
	}
	reloaded, err := env.app.Store.DeliveryJobByID(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.RetryRound != 1 {
		t.Fatalf("retry round = %d", reloaded.RetryRound)
	}
	if history, err := env.app.Store.DeliveryAttemptHistory(context.Background(), job.ID); err != nil || history != 4 {
		t.Fatalf("attempt history = %d err=%v", history, err)
	}
}

// A retry that cannot be validated must leave the job failed, not pending, and
// repeated clicks must stay idempotent.
func TestRetryRejectionLeavesJobFailedAndStaysIdempotent(t *testing.T) {
	fake := testqb.New()
	defer fake.Close()
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	configureQB(t, env, token, fake)
	movie, resource := seedDeliveryMovie(t, env, "sehuatang")
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(context.Background(), domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
		SavePath:    "/downloads/sehuatang/2026/EBWH-361",
		DeliveryKey: "qbittorrent:magnet:" + resource.Infohash,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(context.Background(), job.ID, domain.DeliveryFailed, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.Store.DB().ExecContext(context.Background(),
		`UPDATE resources SET infohash = NULL WHERE id = $1`, resource.ID); err != nil {
		t.Fatal(err)
	}

	for attempt := 0; attempt < 3; attempt++ {
		status, body, _ := env.request(t, http.MethodPost, "/api/deliveries/"+job.ID+"/retry", map[string]any{}, token)
		if status == http.StatusOK {
			t.Fatalf("retry %d unexpectedly succeeded: %#v", attempt, body)
		}
		after, err := env.app.Store.DeliveryJobByID(context.Background(), job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if after.State != domain.DeliveryFailed || after.RetryRound != 0 {
			t.Fatalf("retry %d left job %#v", attempt, after)
		}
	}
	if fake.AddCount() != 0 {
		t.Fatalf("rejected retries made %d add request(s)", fake.AddCount())
	}
}

func TestRetryRejectsNonFailedDelivery(t *testing.T) {
	fake := testqb.New()
	defer fake.Close()
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	configureQB(t, env, token, fake)
	movie, resource := seedDeliveryMovie(t, env, "sehuatang")
	status, applied, _ := env.request(t, http.MethodPost, "/api/delivery", map[string]any{
		"movie_id": movie.ID, "resource_id": resource.ID, "target": "qbittorrent", "apply": true,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("apply status=%d body=%#v", status, applied)
	}
	job, err := env.app.Store.DeliveryJobByKey(context.Background(), "qbittorrent:magnet:"+resource.Infohash)
	if err != nil {
		t.Fatal(err)
	}
	addsBefore := fake.AddCount()
	status, body, _ := env.request(t, http.MethodPost, "/api/deliveries/"+job.ID+"/retry", map[string]any{}, token)
	if status != http.StatusConflict {
		t.Fatalf("retry of submitted job status=%d body=%#v", status, body)
	}
	if fake.AddCount() != addsBefore {
		t.Fatal("retry of a submitted job submitted another torrent")
	}
	if status, _, _ := env.request(t, http.MethodPost, "/api/deliveries/missing/retry", map[string]any{}, token); status != http.StatusNotFound {
		t.Fatalf("missing job retry status=%d", status)
	}
}
