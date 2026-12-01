package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
	"mgb-light/internal/testqb"
)

// AUDIT A1: dry-run, delivery API and the CD2 service must agree on ED2K.
func TestAuditA1ED2KCapabilityNeverContradicts(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	ctx := context.Background()
	if err := env.app.Store.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "AUD-900", Title: "audit ed2k", ReleaseDate: "2026-04-05"}
	if err := env.app.Store.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|AUD-900.mp4|1|abcdef0123456789abcdef0123456789|/",
		ED2KHash: "abcdef0123456789abcdef0123456789", Name: "[AUD-900] audit ed2k",
	}
	if err := env.app.Store.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}

	// API preview says ED2K is supported by CD2.
	status, body, _ := env.request(t, http.MethodPost, "/api/delivery", map[string]any{
		"movie_id": movie.ID, "resource_id": resource.ID, "target": "cd2", "apply": false,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("preview status=%d body=%#v", status, body)
	}
	capability, _ := body["capability"].(map[string]any)
	if supported, _ := capability["supported"].(bool); !supported {
		t.Fatalf("preview did not offer ED2K->CD2: %#v", body)
	}
	// API resource view exposes the same verdict.
	status, body, _ = env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/resources", nil, "")
	if status != http.StatusOK {
		t.Fatalf("resources status=%d body=%#v", status, body)
	}
	for _, raw := range body["resources"].([]any) {
		item := raw.(map[string]any)
		cd2cap := item["cd2_capability"].(map[string]any)
		if supported, _ := cd2cap["supported"].(bool); !supported {
			t.Fatalf("resource view did not offer ED2K->CD2: %#v", item)
		}
	}
	// The single source of truth itself.
	if got := delivery.Capability(delivery.TargetCloudDrive2, "ed2k"); !got.Supported {
		t.Fatalf("delivery.Capability = %#v", got)
	}
	// Applying fails only because CD2 credentials are not configured.
	status, body, _ = env.request(t, http.MethodPost, "/api/delivery", map[string]any{
		"movie_id": movie.ID, "resource_id": resource.ID, "target": "cd2", "apply": true,
	}, token)
	if status == http.StatusUnprocessableEntity || status == http.StatusBadRequest {
		errorBody, _ := body["error"].(map[string]any)
		if code, _ := errorBody["code"].(string); code == "delivery_unsupported" {
			t.Fatalf("ED2K was refused as unsupported: %#v", body)
		}
	}
}

// AUDIT A2: the qB save path derives from the resource source, not a constant.
func TestAuditA2SavePathUsesResourceSource(t *testing.T) {
	fake := testqb.New()
	defer fake.Close()
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	configureQB(t, env, token, fake)
	movie, resource := seedDeliveryMovie(t, env, "agaghhh")
	status, body, _ := env.request(t, http.MethodPost, "/api/delivery", map[string]any{
		"movie_id": movie.ID, "resource_id": resource.ID, "target": "qbittorrent", "apply": false,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("preview status=%d body=%#v", status, body)
	}
	savePath, _ := body["save_path"].(string)
	if !strings.Contains(savePath, "/agaghhh/") {
		t.Fatalf("save path = %q, want the resource source", savePath)
	}
	if strings.Contains(savePath, "/sehuatang/") {
		t.Fatalf("save path still hardcodes sehuatang: %q", savePath)
	}
	if err := env.app.Store.UpsertMovie(context.Background(), &movie); err != nil {
		t.Fatal(err)
	}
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
	if !strings.Contains(job.SavePath, "/agaghhh/") {
		t.Fatalf("job save path = %q", job.SavePath)
	}
}

// AUDIT A5: retry must be idempotent against the remote side and must refuse
// jobs that are not failed.
func TestAuditA5RetryIsIdempotentAgainstRemote(t *testing.T) {
	fake := testqb.New()
	defer fake.Close()
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	configureQB(t, env, token, fake)
	movie, resource := seedDeliveryMovie(t, env, "sehuatang")
	for i := 0; i < 3; i++ {
		fake.InjectNext("/api/v2/torrents/add", http.StatusInternalServerError, "fixture failure")
	}
	status, _, _ := env.request(t, http.MethodPost, "/api/delivery", map[string]any{
		"movie_id": movie.ID, "resource_id": resource.ID, "target": "qbittorrent", "apply": true,
	}, token)
	if status == http.StatusOK {
		t.Fatal("expected the injected failures to fail the delivery")
	}
	job, err := env.app.Store.DeliveryJobByKey(context.Background(), "qbittorrent:magnet:"+resource.Infohash)
	if err != nil {
		t.Fatal(err)
	}
	// The torrent shows up remotely between the failure and the retry.
	fake.SetTorrentState(resource.Infohash, "downloading", 0.1)
	addsBefore := fake.AddCount()
	status, body, _ := env.request(t, http.MethodPost, "/api/deliveries/"+job.ID+"/retry", map[string]any{}, token)
	if status != http.StatusOK {
		t.Fatalf("retry status=%d body=%#v", status, body)
	}
	if fake.AddCount() != addsBefore {
		t.Fatalf("retry re-added a torrent already present remotely: %d -> %d", addsBefore, fake.AddCount())
	}
	if state := deliveryState(t, env, job.ID); state != domain.DeliverySkippedDuplicate {
		t.Fatalf("state = %q, want skipped_duplicate", state)
	}
}
