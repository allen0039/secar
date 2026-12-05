package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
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
		env := newEnvironment(t, func(cfg *config.Config) { cfg.Emby.Enabled = true })
		linked := newMovie(t, env, "EMBY-ON-1")
		unlinked := newMovie(t, env, "EMBY-ON-2")
		if err := env.app.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "emby-on", Name: "linked", MovieID: linked.ID,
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
}
