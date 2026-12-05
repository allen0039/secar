package api_test

import (
	"context"
	"net/http"
	"testing"

	"mgb-light/internal/domain"
)

func seedUpgradeCleanupAPI(t *testing.T, env *testEnvironment, code string, status string, mutate func(*domain.UpgradeCleanup)) *domain.UpgradeCleanup {
	t.Helper()
	ctx := context.Background()
	movie := &domain.Movie{NormalizedCode: code, Title: code + " fixture"}
	if err := env.app.Store.UpsertMovie(ctx, movie); err != nil {
		t.Fatal(err)
	}
	cleanup := &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: code, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-" + code}, NewEmbyIDs: []string{"emby-new-" + code},
		OldEmbyPaths: []string{"/mnt/" + code + "/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/" + code + "/v2_zh_sub/a.strm"},
		Mode:         "confirm", Status: status,
	}
	if mutate != nil {
		mutate(cleanup)
	}
	if err := env.app.Store.CreateUpgradeCleanup(ctx, cleanup); err != nil {
		t.Fatal(err)
	}
	return cleanup
}

func seedActiveUpgradeEmby(t *testing.T, env *testEnvironment, movieID, embyID, code string) {
	t.Helper()
	item := &domain.EmbyItem{
		EmbyID: embyID, Name: code, Code: code, MovieID: movieID,
		VersionTier: 2, Status: "active",
		Path:         "/mnt/" + code + "/v2_zh_sub/a.strm",
		MediaSources: []domain.EmbyMediaSource{{Path: "/mnt/" + code + "/v2_zh_sub/a.strm"}},
	}
	if err := env.app.Store.UpsertEmbyItem(context.Background(), item); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeAPIListFiltersAndDefaults(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	seedUpgradeCleanupAPI(t, env, "SSIS-101", domain.UpgradePendingConfirm, nil)
	seedUpgradeCleanupAPI(t, env, "SSIS-102", domain.UpgradeCompleted, nil)

	status, body, _ := env.request(t, http.MethodGet, "/api/upgrades", nil, "")
	if status != http.StatusOK {
		t.Fatalf("list status=%d body=%#v", status, body)
	}
	upgrades, _ := body["upgrades"].([]any)
	if len(upgrades) != 2 {
		t.Fatalf("upgrades len=%d body=%#v", len(upgrades), body)
	}
	if body["default_cleanup_mode"] != "confirm" {
		t.Fatalf("default_cleanup_mode=%v", body["default_cleanup_mode"])
	}
	if body["emby_allow_delete"] != false {
		t.Fatalf("emby_allow_delete=%v", body["emby_allow_delete"])
	}
	counts, _ := body["counts"].(map[string]any)
	if counts == nil || counts["pending_confirm"].(float64) != 1 || counts["completed"].(float64) != 1 {
		t.Fatalf("counts=%#v", body["counts"])
	}

	status, body, _ = env.request(t, http.MethodGet, "/api/upgrades?status=pending_confirm", nil, "")
	if status != http.StatusOK {
		t.Fatalf("filtered list status=%d", status)
	}
	if filtered, _ := body["upgrades"].([]any); len(filtered) != 1 {
		t.Fatalf("filtered upgrades=%#v", body["upgrades"])
	}

	status, body, _ = env.request(t, http.MethodPut, "/api/settings/upgrade-defaults",
		map[string]any{"upgrade_cleanup_default_mode": "auto", "emby_allow_delete": true}, token)
	if status != http.StatusOK {
		t.Fatalf("defaults status=%d body=%#v", status, body)
	}
	if body["default_cleanup_mode"] != "auto" || body["emby_allow_delete"] != true {
		t.Fatalf("defaults response=%#v", body)
	}
	_, body, _ = env.request(t, http.MethodGet, "/api/upgrades", nil, "")
	if body["default_cleanup_mode"] != "auto" || body["emby_allow_delete"] != true {
		t.Fatalf("defaults not persisted: %#v", body)
	}

	status, body, _ = env.request(t, http.MethodPut, "/api/settings/upgrade-defaults",
		map[string]any{"upgrade_cleanup_default_mode": "sometimes"}, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid defaults status=%d body=%#v", status, body)
	}
}

func TestUpgradeAPIConfirmDismissRetry(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)

	// Confirm succeeds when the new version is active in Emby.
	runnable := seedUpgradeCleanupAPI(t, env, "SSIS-111", domain.UpgradePendingConfirm, nil)
	seedActiveUpgradeEmby(t, env, runnable.MovieID, "emby-new-SSIS-111", "SSIS-111")
	status, body, _ := env.request(t, http.MethodPost, "/api/upgrades/"+runnable.ID+"/confirm-cleanup", nil, token)
	if status != http.StatusOK {
		t.Fatalf("confirm status=%d body=%#v", status, body)
	}
	if body["status"] != domain.UpgradeCompleted {
		t.Fatalf("confirm body=%#v", body)
	}

	// A waiting_emby cleanup cannot be executed yet.
	waiting := seedUpgradeCleanupAPI(t, env, "SSIS-112", domain.UpgradeWaitingEmby, nil)
	status, body, _ = env.request(t, http.MethodPost, "/api/upgrades/"+waiting.ID+"/confirm-cleanup", nil, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("waiting confirm status=%d body=%#v", status, body)
	}
	status, body, _ = env.request(t, http.MethodPost, "/api/upgrades/"+waiting.ID+"/dismiss", nil, token)
	if status != http.StatusOK || body["status"] != domain.UpgradeDismissed {
		t.Fatalf("waiting dismiss status=%d body=%#v", status, body)
	}
	cleaning := seedUpgradeCleanupAPI(t, env, "SSIS-116", domain.UpgradeCleaning, nil)
	status, body, _ = env.request(t, http.MethodPost, "/api/upgrades/"+cleaning.ID+"/dismiss", nil, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("cleaning dismiss status=%d body=%#v", status, body)
	}

	// Pending-confirm but the new version is not in Emby yet: refuse.
	unsafe := seedUpgradeCleanupAPI(t, env, "SSIS-113", domain.UpgradePendingConfirm,
		func(cleanup *domain.UpgradeCleanup) { cleanup.NewEmbyIDs = []string{"emby-missing"} })
	status, _, _ = env.request(t, http.MethodPost, "/api/upgrades/"+unsafe.ID+"/confirm-cleanup", nil, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("unsafe confirm status=%d", status)
	}

	// Dismiss keeps both versions and moves the row to dismissed.
	dismissable := seedUpgradeCleanupAPI(t, env, "SSIS-114", domain.UpgradePendingConfirm, nil)
	status, body, _ = env.request(t, http.MethodPost, "/api/upgrades/"+dismissable.ID+"/dismiss", nil, token)
	if status != http.StatusOK || body["status"] != domain.UpgradeDismissed {
		t.Fatalf("dismiss status=%d body=%#v", status, body)
	}

	// Retry re-runs a partial failure once the new version is active.
	retryable := seedUpgradeCleanupAPI(t, env, "SSIS-115", domain.UpgradePartialFailed, nil)
	seedActiveUpgradeEmby(t, env, retryable.MovieID, "emby-new-SSIS-115", "SSIS-115")
	status, body, _ = env.request(t, http.MethodPost, "/api/upgrades/"+retryable.ID+"/retry-cleanup", nil, token)
	if status != http.StatusOK || body["status"] != domain.UpgradeCompleted {
		t.Fatalf("retry status=%d body=%#v", status, body)
	}

	// Unknown id and missing CSRF are rejected.
	status, _, _ = env.request(t, http.MethodPost, "/api/upgrades/upgc-missing/dismiss", nil, token)
	if status != http.StatusNotFound {
		t.Fatalf("missing dismiss status=%d", status)
	}
	status, _, _ = env.request(t, http.MethodPost, "/api/upgrades/"+dismissable.ID+"/dismiss", nil, "")
	if status != http.StatusForbidden {
		t.Fatalf("dismiss without csrf status=%d", status)
	}
}
