package fetch

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/config"
)

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

type stubSolver struct {
	results []*SolverResult
	errs    []error
	calls   int
	last    SolverRequest
}

func (s *stubSolver) Solve(_ context.Context, req SolverRequest) (*SolverResult, error) {
	s.last = req
	index := s.calls
	s.calls++
	if index < len(s.errs) && s.errs[index] != nil {
		return nil, s.errs[index]
	}
	if index < len(s.results) {
		return s.results[index], nil
	}
	return nil, errors.New("no solver result queued")
}

func newSolverFetcher(t *testing.T, target string) *Fetcher {
	t.Helper()
	cfg := config.Defaults()
	source := cfg.Sources["javdb"]
	source.MinInterval = 0
	source.MaxRetries = 0
	source.Timeout = config.Duration(2 * time.Second)
	cfg.Sources["javdb"] = source
	parsed := mustParseURL(t, target)
	port := parsed.Port()
	if port == "" {
		port = "80"
	}
	address := net.JoinHostPort(parsed.Hostname(), port)
	dialer := &net.Dialer{Timeout: time.Second}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, requested string) (net.Conn, error) {
		// FlareSolverr traffic must not touch this fake source server; only the
		// original host is rewritten so both share one listener.
		if strings.Contains(requested, "flare.invalid") {
			return dialer.DialContext(ctx, network, address)
		}
		return dialer.DialContext(ctx, network, requested)
	}}
	fetcher := New(staticProvider{transport: transport}, cfg, nil)
	t.Cleanup(fetcher.Close)
	return fetcher
}

func TestSolverFallbackReplacesChallengePage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><title>Just a moment...</title>cf_chl_opt</html>"))
	}))
	defer server.Close()

	fetcher := newSolverFetcher(t, server.URL)
	solver := &stubSolver{results: []*SolverResult{
		{Status: 200, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: []byte("<html>real content</html>")},
	}}
	fetcher.SetSolver(solver)

	response, err := fetcher.Get(context.Background(), Request{
		SourceID: "javdb",
		URL:      server.URL + "/page",
		Headers:  map[string]string{"User-Agent": "test"},
	})
	if err != nil {
		t.Fatalf("expected solved response, got %v", err)
	}
	if response.Kind != OK || string(response.Body) != "<html>real content</html>" {
		t.Fatalf("unexpected solved response: %#v", response)
	}
	if solver.calls != 1 || solver.last.URL != server.URL+"/page" {
		t.Fatalf("solver not invoked with request URL: %#v (calls=%d)", solver.last, solver.calls)
	}
	if solver.last.Headers["User-Agent"] != "test" {
		t.Fatalf("request headers not forwarded to solver: %#v", solver.last.Headers)
	}
}

func TestSolverFallbackKeepsChallengeWhenSolverFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><title>Just a moment...</title></html>"))
	}))
	defer server.Close()

	fetcher := newSolverFetcher(t, server.URL)
	fetcher.SetSolver(&stubSolver{errs: []error{errors.New("solver down")}})

	_, err := fetcher.Get(context.Background(), Request{SourceID: "javdb", URL: server.URL + "/page"})
	var fetchErr *Error
	if !errors.As(err, &fetchErr) || fetchErr.Kind != Challenge {
		t.Fatalf("expected challenge error when solver fails, got %v", err)
	}
}

func TestSolverRejectsStillChallengedBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><title>Just a moment...</title></html>"))
	}))
	defer server.Close()

	fetcher := newSolverFetcher(t, server.URL)
	fetcher.SetSolver(&stubSolver{results: []*SolverResult{
		{Status: 200, Body: []byte("<html><title>Just a moment...</title></html>")},
	}})

	_, err := fetcher.Get(context.Background(), Request{SourceID: "javdb", URL: server.URL + "/page"})
	var fetchErr *Error
	if !errors.As(err, &fetchErr) || fetchErr.Kind != Challenge {
		t.Fatalf("a still-challenged solve must not be accepted: %v", err)
	}
}

func TestSolverRejectsErrorStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><title>Just a moment...</title></html>"))
	}))
	defer server.Close()

	fetcher := newSolverFetcher(t, server.URL)
	fetcher.SetSolver(&stubSolver{results: []*SolverResult{
		{Status: http.StatusForbidden, Body: []byte("<html>real forbidden page</html>")},
	}})

	_, err := fetcher.Get(context.Background(), Request{SourceID: "javdb", URL: server.URL + "/page"})
	var fetchErr *Error
	if !errors.As(err, &fetchErr) || fetchErr.Kind != Challenge {
		t.Fatalf("a solver error status must not be accepted: %v", err)
	}
}

func TestSolverSkipsNonChallengeResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>normal page</html>"))
	}))
	defer server.Close()

	fetcher := newSolverFetcher(t, server.URL)
	solver := &stubSolver{}
	fetcher.SetSolver(solver)

	if _, err := fetcher.Get(context.Background(), Request{SourceID: "javdb", URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	if solver.calls != 0 {
		t.Fatalf("solver must not be called for a normal page, calls=%d", solver.calls)
	}
}

func TestSolverFallbackOnTransportFailure(t *testing.T) {
	fetcher := newSolverFetcher(t, "http://127.0.0.1:1")
	fetcher.SetSolver(&stubSolver{results: []*SolverResult{
		{Status: 200, Body: []byte("<html>solved after dial failure</html>")},
	}})

	response, err := fetcher.Get(context.Background(), Request{SourceID: "javdb", URL: "http://127.0.0.1:1/page"})
	if err != nil {
		t.Fatalf("solver should recover transport failure: %v", err)
	}
	if string(response.Body) != "<html>solved after dial failure</html>" {
		t.Fatalf("unexpected response: %#v", response)
	}
}
