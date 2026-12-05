package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/integrations"
	"mgb-light/internal/store"
)

func TestEmbyWebhookTokenAndIgnoredEvents(t *testing.T) {
	env := newEnvironment(t, func(cfg *config.Config) {
		cfg.Emby.Enabled = true
		cfg.Emby.BaseURL = "http://127.0.0.1:1"
		cfg.Emby.APIKey = "{{SECRET_xnjr5t4m}}"
		cfg.Emby.WebhookToken = "webhook-token-for-test"
	})
	post := func(path string, body string) (int, map[string]any) {
		request, err := http.NewRequest(http.MethodPost, env.http.URL+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := env.client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var decoded map[string]any
		_ = json.NewDecoder(response.Body).Decode(&decoded)
		return response.StatusCode, decoded
	}

	status, body := post("/emby/webhook?token=webhook-token-for-test", `{"Event":"system.update","Item":{}}`)
	if status != http.StatusOK || body["status"] != "ignored" {
		t.Fatalf("test event status=%d body=%#v", status, body)
	}
	status, body = post("/emby/webhook", `{"Event":"system.update","Item":{}}`)
	if status != http.StatusUnauthorized {
		t.Fatalf("missing token status=%d body=%#v", status, body)
	}
	status, _ = post("/emby/webhook?token=wrong", `{"Event":"system.update","Item":{}}`)
	if status != http.StatusUnauthorized {
		t.Fatalf("wrong token status=%d", status)
	}
	status, body = post("/emby/webhook?token=webhook-token-for-test",
		`{"Event":"library.new","Item":{"ID":"episode-1","Type":"Episode","Name":"x"}}`)
	if status != http.StatusOK || body["status"] != "ignored" {
		t.Fatalf("non-movie event status=%d body=%#v", status, body)
	}
}

func TestEmbyWebhookBodyOverOneMiBReturns413(t *testing.T) {
	env := newEnvironment(t, func(cfg *config.Config) {
		cfg.Emby.Enabled = true
		cfg.Emby.BaseURL = "http://127.0.0.1:1"
		cfg.Emby.APIKey = "{{SECRET_xnjr5t4m}}"
		cfg.Emby.WebhookToken = "webhook-token-for-test"
	})
	body := `{"Event":"system.update","Padding":"` + strings.Repeat("x", (1<<20)+1024) + `"}`
	request, err := http.NewRequest(http.MethodPost,
		env.http.URL+"/emby/webhook?token=webhook-token-for-test", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := env.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d, want 413", response.StatusCode)
	}
	var payload map[string]any
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatalf("413 body is not JSON: %v", err)
	}
	errorBody, _ := payload["error"].(map[string]any)
	if errorBody["code"] != "request_too_large" {
		t.Fatalf("error body = %#v", payload)
	}
}

func TestMovieResourcesEmbyInLibrary(t *testing.T) {
	ctx := context.Background()
	newMovie := func(t *testing.T, env *testEnvironment, code string) domain.Movie {
		t.Helper()
		movie := domain.Movie{NormalizedCode: code, Title: "emby status"}
		if err := env.app.Store.UpsertMovie(ctx, &movie); err != nil {
			t.Fatal(err)
		}
		return movie
	}

	t.Run("disabled never reports in-library", func(t *testing.T) {
		env := newEnvironment(t, nil)
		movie := newMovie(t, env, "EMBY-OFF-1")
		if err := env.app.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "emby-off", Name: "linked", MovieID: movie.ID,
		}); err != nil {
			t.Fatal(err)
		}
		status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/resources", nil, "")
		if status != http.StatusOK {
			t.Fatalf("status=%d body=%#v", status, body)
		}
		if body["emby_in_library"] != false {
			t.Fatalf("emby_in_library should be false when Emby is disabled: %#v", body)
		}
	})

	t.Run("enabled reports linked movie", func(t *testing.T) {
		env := newEnvironment(t, func(cfg *config.Config) {
			cfg.Emby.Enabled = true
			cfg.Emby.BaseURL = "http://emby.invalid"
			cfg.Emby.APIKey = "{{SECRET_xnjr5t4m}}"
		})
		fingerprint := env.app.EmbyConnectionFingerprint()
		linked := newMovie(t, env, "EMBY-ON-1")
		unlinked := newMovie(t, env, "EMBY-ON-2")
		if err := env.app.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "emby-on", Name: "linked", MovieID: linked.ID,
			ConnectionFingerprint: fingerprint,
		}); err != nil {
			t.Fatal(err)
		}
		status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+linked.ID+"/resources", nil, "")
		if status != http.StatusOK || body["emby_in_library"] != true {
			t.Fatalf("linked movie status=%d body=%#v", status, body)
		}
		status, body, _ = env.request(t, http.MethodGet, "/api/movies/"+unlinked.ID+"/resources", nil, "")
		if status != http.StatusOK || body["emby_in_library"] != false {
			t.Fatalf("unlinked movie status=%d body=%#v", status, body)
		}
	})

	t.Run("other connection does not report in-library", func(t *testing.T) {
		env := newEnvironment(t, func(cfg *config.Config) {
			cfg.Emby.Enabled = true
			cfg.Emby.BaseURL = "http://emby-current.invalid"
			cfg.Emby.APIKey = "{{SECRET_xnjr5t4m}}"
		})
		movie := newMovie(t, env, "EMBY-OLD-1")
		if err := env.app.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "emby-old-server", Name: "old", MovieID: movie.ID,
			ConnectionFingerprint: "fingerprint-from-a-previous-server",
		}); err != nil {
			t.Fatal(err)
		}
		status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/resources", nil, "")
		if status != http.StatusOK || body["emby_in_library"] != false {
			t.Fatalf("stale-connection movie status=%d body=%#v", status, body)
		}
	})
}

func TestEmbyWebhookVerifiesLibraryScopeOverHTTP(t *testing.T) {
	var ancestors atomic.Int32
	embyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/Ancestors"):
			ancestors.Add(1)
			if !strings.HasPrefix(r.URL.Path, "/Items/") {
				t.Errorf("ancestor lookup used a non-official route: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/Items/"), "/Ancestors")
			if id == "" || strings.Contains(id, "/") {
				t.Errorf("ancestor lookup path is malformed: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if strings.Contains(id, "conflict") {
				_, _ = w.Write([]byte(`[{"Id":"folder-b"},{"Id":"lib-b"}]`))
				return
			}
			_, _ = w.Write([]byte(`[{"Id":"folder-a"},{"Id":"lib-a"}]`))
		case strings.HasPrefix(r.URL.Path, "/Items/"):
			id := strings.TrimPrefix(r.URL.Path, "/Items/")
			parent := "folder-a"
			if strings.Contains(id, "conflict") {
				parent = "folder-b"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": id, "Name": "WEB-001", "Type": "Movie",
				"Path": "/media/" + id + ".mkv", "ParentId": parent,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(embyServer.Close)
	env := newEnvironment(t, func(cfg *config.Config) {
		cfg.Emby.Enabled = true
		cfg.Emby.BaseURL = embyServer.URL
		cfg.Emby.APIKey = "{{SECRET_xnjr5t4m}}"
		cfg.Emby.WebhookToken = "webhook-token-for-test"
	})
	ctx := context.Background()
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		EmbyLibraryIDs: []string{"lib-a"},
	}); err != nil {
		t.Fatal(err)
	}
	post := func(body string) (int, map[string]any) {
		request, err := http.NewRequest(http.MethodPost,
			env.http.URL+"/emby/webhook?token=webhook-token-for-test", bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := env.client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var decoded map[string]any
		_ = json.NewDecoder(response.Body).Decode(&decoded)
		return response.StatusCode, decoded
	}

	status, body := post(`{"Event":"library.new","Item":{"Id":"emby-proven","Name":"WEB-001","Type":"Movie","Path":"/media/emby-proven.mkv"},"Library":{"Id":"lib-a"}}`)
	if status != http.StatusOK || body["status"] == "ignored" {
		t.Fatalf("proven arrival status=%d body=%#v", status, body)
	}
	stored, err := env.app.Store.EmbyItemByEmbyID(ctx, "emby-proven")
	if err != nil || stored.LibraryID != "lib-a" {
		t.Fatalf("proven item = %#v err=%v", stored, err)
	}
	if ancestors.Load() == 0 {
		t.Fatal("scope verification did not use a real ancestor lookup")
	}
	if status := env.app.EmbyStatus(); status != "active" {
		t.Fatalf("verified callback status = %q", status)
	}

	// The callback claims a monitored library, but the item's actual ancestors
	// place it in an unmonitored one. Nothing may be stored.
	status, body = post(`{"Event":"library.new","Item":{"Id":"emby-conflict","Name":"WEB-002","Type":"Movie","Path":"/media/emby-conflict.mkv"},"Library":{"Id":"lib-a"}}`)
	if status != http.StatusOK || body["status"] != "ignored" {
		t.Fatalf("conflicting arrival status=%d body=%#v", status, body)
	}
	if _, err := env.app.Store.EmbyItemByEmbyID(ctx, "emby-conflict"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unmonitored item was stored: %#v err=%v", stored, err)
	}

	// A saved item in an unmonitored library cannot be removed by a callback
	// that merely claims a monitored library.
	if err := env.app.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
		EmbyID: "emby-saved-b", Name: "WEB-003", LibraryID: "lib-b", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	status, body = post(`{"Event":"library.deleted","Item":{"Id":"emby-saved-b","Name":"WEB-003","Type":"Movie"},"Library":{"Id":"lib-a"}}`)
	if status != http.StatusOK || body["status"] != "ignored" {
		t.Fatalf("conflicting removal status=%d body=%#v", status, body)
	}
	saved, err := env.app.Store.EmbyItemByEmbyID(ctx, "emby-saved-b")
	if err != nil || saved.Status != "active" {
		t.Fatalf("out-of-scope saved item was removed: %#v err=%v", saved, err)
	}
}

func TestEmbyWebhookRotationMidRequestDoesNotVerifyNewToken(t *testing.T) {
	embyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/Ancestors") {
			if !strings.HasPrefix(r.URL.Path, "/Items/") {
				t.Errorf("ancestor lookup used a non-official route: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`[{"Id":"lib-a"}]`))
			return
		}
		_, _ = w.Write([]byte(`{"Id":"emby-rotate","Name":"ROT-001","Type":"Movie","Path":"/media/ROT-001.mkv"}`))
	}))
	t.Cleanup(embyServer.Close)
	env := newEnvironment(t, func(cfg *config.Config) {
		cfg.Emby.Enabled = true
		cfg.Emby.BaseURL = embyServer.URL
		cfg.Emby.APIKey = "{{SECRET_xnjr5t4m}}"
		cfg.Emby.WebhookToken = "webhook-token-for-test"
	})
	ctx := context.Background()
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		EmbyLibraryIDs: []string{"lib-a"},
	}); err != nil {
		t.Fatal(err)
	}
	env.app.OnEmbyItemArrived = func(ctx context.Context, _ *domain.EmbyItem) {
		if _, err := env.app.Integrations.Update(ctx, integrations.Update{
			EmbyWebhookToken: "hook-token",
		}); err != nil {
			t.Errorf("rotate token: %v", err)
		}
	}
	request, err := http.NewRequest(http.MethodPost,
		env.http.URL+"/emby/webhook?token=webhook-token-for-test",
		bytes.NewBufferString(`{"Event":"library.new","Item":{"Id":"emby-rotate","Name":"ROT-001","Type":"Movie","Path":"/media/ROT-001.mkv"},"Library":{"Id":"lib-a"}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := env.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if status := env.app.EmbyStatus(); status != "awaiting_callback" {
		t.Fatalf("old-token callback verified the rotated token: status=%q", status)
	}
}

// A temporary failure while proving an arrival's library must not be turned
// into a successful "ignored" response: dropping the event would lose the real
// arrival with no retry from Emby.
func TestEmbyWebhookAncestorFailureIsObservable(t *testing.T) {
	embyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/Ancestors") {
			http.Error(w, "synthetic rate limit", http.StatusServiceUnavailable)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/Items/") {
			id := strings.TrimPrefix(r.URL.Path, "/Items/")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": id, "Name": "RETRY-001", "Type": "Movie", "Path": "/media/" + id + ".mkv",
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(embyServer.Close)
	env := newEnvironment(t, func(cfg *config.Config) {
		cfg.Emby.Enabled = true
		cfg.Emby.BaseURL = embyServer.URL
		cfg.Emby.APIKey = "{{SECRET_xnjr5t4m}}"
		cfg.Emby.WebhookToken = "webhook-token-for-test"
	})
	ctx := context.Background()
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		EmbyLibraryIDs: []string{"lib-a"},
	}); err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost,
		env.http.URL+"/emby/webhook?token=webhook-token-for-test",
		bytes.NewBufferString(`{"Event":"library.new","Item":{"Id":"emby-retry","Name":"RETRY-001","Type":"Movie","Path":"/media/emby-retry.mkv"}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := env.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("transient ancestor failure status = %d, want 500", response.StatusCode)
	}
	if _, err := env.app.Store.EmbyItemByEmbyID(ctx, "emby-retry"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unverified arrival was stored: err=%v", err)
	}
}
