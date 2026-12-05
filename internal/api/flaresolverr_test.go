package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFlareSolverrTestEndpointProbesDraft(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)

	var commands []string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		_ = json.NewDecoder(r.Body).Decode(&request)
		command, _ := request["cmd"].(string)
		commands = append(commands, command)
		if command == "sessions.create" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "session": "s-1"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	}))
	defer service.Close()

	status, body, _ := env.request(t, http.MethodPost, "/api/settings/integrations/test", map[string]any{
		"target":   "flaresolverr",
		"endpoint": service.URL,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("test endpoint status=%d body=%#v", status, body)
	}
	if body["ok"] != true {
		t.Fatalf("unexpected body: %#v", body)
	}
	if len(commands) != 2 || commands[0] != "sessions.create" || commands[1] != "sessions.destroy" {
		t.Fatalf("unexpected FlareSolverr commands: %v", commands)
	}

	// Testing the draft must not persist it.
	if env.app.Integrations.View().FlareSolverrConfigured {
		t.Fatal("test connection persisted the FlareSolverr endpoint")
	}
}

func TestFlareSolverrSaveEnablesSolverAndTestRejectsBadEndpoint(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	}))
	defer service.Close()

	status, body, _ := env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"flaresolverr_enabled":  true,
		"flaresolverr_endpoint": service.URL,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("save status=%d body=%#v", status, body)
	}
	settings := env.app.Integrations.View()
	if !settings.FlareSolverrEnabled || !settings.FlareSolverrConfigured {
		t.Fatalf("FlareSolverr not saved: %#v", settings)
	}
	if env.app.Fetcher.Solver() == nil {
		t.Fatal("saving enabled FlareSolverr did not install the fetch solver")
	}

	status, body, _ = env.request(t, http.MethodPost, "/api/settings/integrations/test", map[string]any{
		"target":   "flaresolverr",
		"endpoint": "ftp://flare:21",
	}, token)
	if status != http.StatusBadGateway || body["error"].(map[string]any)["code"] != "flaresolverr_test_failed" {
		t.Fatalf("invalid endpoint status=%d body=%#v", status, body)
	}

	status, body, _ = env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"flaresolverr_enabled": false,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("disable status=%d body=%#v", status, body)
	}
	if env.app.Fetcher.Solver() != nil {
		t.Fatal("disabling FlareSolverr did not remove the fetch solver")
	}
	// A partial save (no endpoint field) must keep the endpoint for re-enable.
	if env.app.Integrations.View().FlareSolverrEndpoint == "" {
		t.Fatal("disabling FlareSolverr cleared the endpoint")
	}
}
