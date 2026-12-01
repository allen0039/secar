package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/testqb"
)

// AUDIT B0-3: an ED2K job must never reach qBittorrent through the refresh or
// retry API, and a refusal must not change the persisted job.
func TestAuditB0RefreshED2KIsRejectedWithoutQbTraffic(t *testing.T) {
	fake := testqb.New()
	defer fake.Close()
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	configureQB(t, env, token, fake)
	job := seedAuditED2KJob(t, env, domain.DeliverySubmitted, "api-audit-refresh")

	status, body, _ := env.request(t, http.MethodPost, "/api/deliveries/"+job.ID+"/refresh", map[string]any{}, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("refresh status=%d body=%#v, want 422", status, body)
	}
	errorBody, _ := body["error"].(map[string]any)
	if code, _ := errorBody["code"].(string); code != "delivery_unsupported" {
		t.Fatalf("refresh error code=%#v body=%#v", errorBody["code"], body)
	}
	if got := len(fake.Requests()); got != 0 {
		t.Fatalf("ED2K refresh reached qBittorrent %d time(s)", got)
	}
	reloaded, err := env.app.Store.DeliveryJobByID(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.State != domain.DeliverySubmitted {
		t.Fatalf("rejected refresh changed job state to %s", reloaded.State)
	}
}

func TestAuditB0RetryED2KIsRejectedWithoutQbTraffic(t *testing.T) {
	fake := testqb.New()
	defer fake.Close()
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	configureQB(t, env, token, fake)
	job := seedAuditED2KJob(t, env, domain.DeliveryFailed, "api-audit-retry")
	if _, err := env.app.Store.DB().ExecContext(context.Background(),
		`UPDATE delivery_jobs SET retry_round = 4 WHERE id = $1`, job.ID,
	); err != nil {
		t.Fatal(err)
	}

	status, body, _ := env.request(t, http.MethodPost, "/api/deliveries/"+job.ID+"/retry", map[string]any{}, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("retry status=%d body=%#v, want 422", status, body)
	}
	errorBody, _ := body["error"].(map[string]any)
	if code, _ := errorBody["code"].(string); code != "delivery_unsupported" {
		t.Fatalf("retry error code=%#v body=%#v", errorBody["code"], body)
	}
	if got := len(fake.Requests()); got != 0 {
		t.Fatalf("ED2K retry reached qBittorrent %d time(s)", got)
	}
	reloaded, err := env.app.Store.DeliveryJobByID(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.State != domain.DeliveryFailed || reloaded.RetryRound != 4 {
		t.Fatalf("rejected retry changed job: state=%s round=%d", reloaded.State, reloaded.RetryRound)
	}
}

func seedAuditED2KJob(t *testing.T, env *testEnvironment, state domain.DeliveryState, key string) domain.DeliveryJob {
	t.Helper()
	ctx := context.Background()
	if err := env.app.Store.EnsureSource(ctx, "agaghhh", "content", "agaghhh", ""); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "AUD-B0-1", Title: "audit b0 ed2k", ReleaseDate: "2026-05-06"}
	if err := env.app.Store.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|audit-b0.bin|1024|" + strings.Repeat("b", 32) + "|/",
		ED2KHash: strings.Repeat("b", 32), Name: "[AUD-B0-1] audit ED2K",
	}
	if err := env.app.Store.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
		SavePath:    "/downloads/agaghhh/2026/AUD-B0-1",
		DeliveryKey: "qbittorrent:audit-b0:" + key,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, job.ID, state, resource.ED2KHash); err != nil {
		t.Fatal(err)
	}
	reloaded, err := env.app.Store.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	return *reloaded
}
