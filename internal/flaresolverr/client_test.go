package flaresolverr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNormalizeEndpointAddsV1(t *testing.T) {
	cases := map[string]string{
		"http://192.168.1.1:18191":     "http://192.168.1.1:18191/v1",
		"http://192.168.1.1:18191/v1":  "http://192.168.1.1:18191/v1",
		"https://flare.local:8191/v1/": "https://flare.local:8191/v1",
	}
	for input, want := range cases {
		got, err := NormalizeEndpoint(input)
		if err != nil {
			t.Fatalf("NormalizeEndpoint(%q) error: %v", input, err)
		}
		if got != want {
			t.Fatalf("NormalizeEndpoint(%q) = %q, want %q", input, got, want)
		}
	}
	for _, bad := range []string{"", "ftp://flare:21", "not-a-url"} {
		if _, err := NormalizeEndpoint(bad); err == nil {
			t.Fatalf("NormalizeEndpoint(%q) should fail", bad)
		}
	}
}

func TestSolvePostsCommandAndParsesSolution(t *testing.T) {
	var received commandRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"message": "Challenge solved!",
			"solution": map[string]any{
				"url":       "https://example.com/final",
				"status":    200,
				"headers":   map[string]string{"Content-Type": "text/html"},
				"response":  "<html>solved</html>",
				"userAgent": "Mozilla/5.0 solver",
			},
		})
	}))
	defer server.Close()

	client, err := New(server.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	solution, err := client.Solve(context.Background(), SolveRequest{
		Method:  http.MethodGet,
		URL:     "https://example.com/page",
		Headers: map[string]string{"Cookie": "a=b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if received.Cmd != "request.get" || received.URL != "https://example.com/page" {
		t.Fatalf("unexpected command: %#v", received)
	}
	if received.Headers["Cookie"] != "a=b" {
		t.Fatalf("headers not forwarded: %#v", received.Headers)
	}
	if solution.Status != 200 || string(solution.Body) != "<html>solved</html>" {
		t.Fatalf("unexpected solution: %#v", solution)
	}
	if solution.URL != "https://example.com/final" || solution.UserAgent == "" {
		t.Fatalf("solution metadata lost: %#v", solution)
	}
}

func TestSolveSurfacesServiceError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "error",
			"message": "Error: challenge not solved",
		})
	}))
	defer server.Close()

	client, err := New(server.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Solve(context.Background(), SolveRequest{URL: "https://example.com"})
	if err == nil || !strings.Contains(err.Error(), "challenge not solved") {
		t.Fatalf("expected service error, got %v", err)
	}
}

func TestPingWithoutTargetCreatesAndDestroysSession(t *testing.T) {
	var commands []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request commandRequest
		_ = json.NewDecoder(r.Body).Decode(&request)
		commands = append(commands, request.Cmd)
		if request.Cmd == "sessions.create" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "session": "session-1"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	}))
	defer server.Close()

	client, err := New(server.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Ping(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if len(commands) != 2 || commands[0] != "sessions.create" || commands[1] != "sessions.destroy" {
		t.Fatalf("unexpected commands: %v", commands)
	}
}

func TestPingWithTargetSolvesPage(t *testing.T) {
	var received commandRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&received)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"solution": map[string]any{
				"url":      "https://javdb.com/search?q=SSIS-001",
				"status":   200,
				"response": "<html>ok</html>",
			},
		})
	}))
	defer server.Close()

	client, err := New(server.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Ping(context.Background(), "https://javdb.com/search?q=SSIS-001"); err != nil {
		t.Fatal(err)
	}
	if received.Cmd != "request.get" || !strings.Contains(received.URL, "javdb.com") {
		t.Fatalf("unexpected probe command: %#v", received)
	}
}
