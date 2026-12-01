package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mgb-light/internal/config"
)

func TestEmbyWebhookTokenAndIgnoredEvents(t *testing.T) {
	env := newEnvironment(t, func(cfg *config.Config) {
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
