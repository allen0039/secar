package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/integrations"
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
		NewEmbyPaths: []string{"/mnt/" + code + "/v2_zh_sub_apitok/a.strm"},
		NewCD2Path:   "/AV/" + code + "/v2_zh_sub_apitok",
		NewPathToken: "apitok",
		Mode:         "confirm", Status: status,
	}
	// Fixtures model a cleanup created by the current code: it binds the Emby
	// connection and library scope that observed the old version. Tests that
	// need a legacy row create it through the store directly.
	if fingerprint := env.app.EmbyConnectionFingerprint(); fingerprint != "" {
		cleanup.ConnectionFingerprint = fingerprint
		cleanup.LibraryIDs = env.app.EmbyLibraryScope()
	}
	if mutate != nil {
		mutate(cleanup)
	}
	if err := env.app.Store.CreateUpgradeCleanup(ctx, cleanup); err != nil {
		t.Fatal(err)
	}
	return cleanup
}

// configureAPIUpgradeEmby enables Emby against a fake that serves the live item
// inventory. The cleanup executor re-reads the new version from this endpoint
// before deleting anything, so the API path needs a live source too.
func configureAPIUpgradeEmby(t *testing.T, env *testEnvironment, live map[string][]string) {
	t.Helper()
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/Items/")
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mu.Lock()
		paths, ok := live[id]
		mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		sources := make([]map[string]any, 0, len(paths))
		for _, candidate := range paths {
			sources = append(sources, map[string]any{"Path": candidate})
		}
		payload := map[string]any{"Id": id, "Name": id, "MediaSources": sources}
		if len(paths) > 0 {
			payload["Path"] = paths[0]
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(server.Close)
	enabled := true
	if _, err := env.app.Integrations.Update(context.Background(), integrations.Update{
		EmbyEnabled: &enabled,
		EmbyURL:     server.URL,
		EmbyAPIKey:  "api-test-emby-key",
	}); err != nil {
		t.Fatal(err)
	}
}

func seedActiveUpgradeEmby(t *testing.T, env *testEnvironment, movieID, embyID, code string) {
	t.Helper()
	fingerprint := env.app.EmbyConnectionFingerprint()
	if fingerprint == "" {
		t.Fatal("upgrade fixture needs an enabled Emby connection")
	}
	item := &domain.EmbyItem{
		EmbyID: embyID, Name: code, Code: code, MovieID: movieID,
		VersionTier: 2, Status: "active",
		Path:                  "/mnt/" + code + "/v2_zh_sub_apitok/a.strm",
		MediaSources:          []domain.EmbyMediaSource{{Path: "/mnt/" + code + "/v2_zh_sub_apitok/a.strm"}},
		ConnectionFingerprint: fingerprint,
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
	configureAPIUpgradeEmby(t, env, map[string][]string{
		"emby-new-SSIS-111": {"/mnt/SSIS-111/v2_zh_sub_apitok/a.strm"},
		"emby-new-SSIS-115": {"/mnt/SSIS-115/v2_zh_sub_apitok/a.strm"},
	})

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

	// A legacy row without a connection fingerprint cannot be attributed to the
	// current Emby, so it must not authorize cleanup even when the current
	// connection can see a qualified new version.
	legacyMovie := &domain.Movie{NormalizedCode: "SSIS-117", Title: "SSIS-117 fixture"}
	if err := env.app.Store.UpsertMovie(context.Background(), legacyMovie); err != nil {
		t.Fatal(err)
	}
	unattributed := &domain.UpgradeCleanup{
		MovieID: legacyMovie.ID, Code: "SSIS-117", OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-old-SSIS-117"},
		NewEmbyIDs:   []string{"emby-new-SSIS-117"},
		OldEmbyPaths: []string{"/mnt/SSIS-117/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/SSIS-117/v2_zh_sub_apitok/a.strm"},
		NewCD2Path:   "/AV/SSIS-117/v2_zh_sub_apitok",
		NewPathToken: "apitok", Mode: "confirm", Status: domain.UpgradePendingConfirm,
	}
	if err := env.app.Store.CreateUpgradeCleanup(context.Background(), unattributed); err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.UpsertEmbyItem(context.Background(), &domain.EmbyItem{
		EmbyID: "emby-new-SSIS-117", Name: "SSIS-117", Code: "SSIS-117",
		MovieID: unattributed.MovieID, VersionTier: 2, Status: "active",
		Path:         "/mnt/SSIS-117/v2_zh_sub_apitok/a.strm",
		MediaSources: []domain.EmbyMediaSource{{Path: "/mnt/SSIS-117/v2_zh_sub_apitok/a.strm"}},
	}); err != nil {
		t.Fatal(err)
	}
	status, _, _ = env.request(t, http.MethodPost, "/api/upgrades/"+unattributed.ID+"/confirm-cleanup", nil, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("unattributed confirm status=%d", status)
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
