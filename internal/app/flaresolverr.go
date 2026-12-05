package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"mgb-light/internal/fetch"
	"mgb-light/internal/flaresolverr"
)

// errFlareSolverrDisabled is returned when the operator has not turned the
// integration on. Callers surface it as a normal "not configured" message.
var errFlareSolverrDisabled = errors.New("FlareSolverr 未启用或未填写服务地址")

// EnableFlareSolverr installs (or removes) the challenge solver on the shared
// fetcher according to the current settings. It is idempotent and safe to call
// after every settings save so enabling/disabling takes effect immediately.
func (a *App) EnableFlareSolverr() {
	if a == nil || a.Fetcher == nil {
		return
	}
	settings := a.effectiveJavDBSettings()
	if !settings.FlareSolverrEnabled || strings.TrimSpace(settings.FlareSolverrEndpoint) == "" {
		a.closeFlareSolverrClient()
		a.Fetcher.SetSolver(nil)
		return
	}
	a.Fetcher.SetSolver(solverFetcher{app: a})
}

func (a *App) closeFlareSolverrClient() {
	a.flareSolverrMu.Lock()
	defer a.flareSolverrMu.Unlock()
	if a.flareClient != nil {
		a.flareClient.Close()
		a.flareClient = nil
	}
	a.flareSolverrKey = ""
}

// solverFetcher adapts Fetcher to fetch.Solver using the live integration
// settings. It is wired once at startup and keeps working across settings
// changes because it reads the manager on every call.
type solverFetcher struct {
	app *App
}

func (s solverFetcher) Solve(ctx context.Context, req fetch.SolverRequest) (*fetch.SolverResult, error) {
	solution, err := s.app.solveForSource(ctx, flaresolverr.SolveRequest{
		Method:  http.MethodGet,
		URL:     req.URL,
		Headers: req.Headers,
	})
	if err != nil {
		return nil, err
	}
	return &fetch.SolverResult{
		Status:   solution.Status,
		Body:     solution.Body,
		FinalURL: solution.URL,
		Header:   solution.Headers,
	}, nil
}

// flareSolverrSettings returns the effective endpoint and enabled flag. Runtime
// integration settings win over the environment bootstrap.
func (a *App) flareSolverrSettings() (string, bool, time.Duration) {
	settings := a.effectiveJavDBSettings()
	endpoint := strings.TrimSpace(settings.FlareSolverrEndpoint)
	enabled := settings.FlareSolverrEnabled
	timeout := a.Config.FlareSolverr.Timeout.Duration()
	if timeout <= 0 {
		timeout = flaresolverr.DefaultMaxTimeout + 15*time.Second
	}
	return endpoint, enabled, timeout
}

// flareSolverrClient builds a client for the current endpoint, or returns
// errFlareSolverrDisabled when the feature is off.
func (a *App) flareSolverrClient() (*flaresolverr.Client, error) {
	endpoint, enabled, timeout := a.flareSolverrSettings()
	if !enabled || endpoint == "" {
		return nil, errFlareSolverrDisabled
	}
	key := endpoint + "\x00" + timeout.String()
	a.flareSolverrMu.Lock()
	defer a.flareSolverrMu.Unlock()
	if a.flareClient != nil && a.flareSolverrKey == key {
		return a.flareClient, nil
	}
	client, err := flaresolverr.New(endpoint, timeout)
	if err != nil {
		return nil, err
	}
	if a.flareClient != nil {
		a.flareClient.Close()
	}
	a.flareClient = client
	a.flareSolverrKey = key
	return client, nil
}

// solveForSource runs one solve but refuses to hand back a page that points at
// a different host than the requested source. A misconfigured or malicious
// solver must not be able to redirect authenticated scrapes to another site.
func (a *App) solveForSource(ctx context.Context, req flaresolverr.SolveRequest) (*flaresolverr.Solution, error) {
	client, err := a.flareSolverrClient()
	if err != nil {
		return nil, err
	}
	solution, err := client.Solve(ctx, req)
	if err != nil {
		return nil, err
	}
	requested, requestErr := url.Parse(req.URL)
	final, finalErr := url.Parse(solution.URL)
	if requestErr == nil && finalErr == nil && requested.Host != "" && final.Host != "" &&
		!strings.EqualFold(requested.Hostname(), final.Hostname()) {
		return nil, errors.New("FlareSolverr returned a different host")
	}
	return solution, nil
}

// TestFlareSolverr verifies the service is reachable. It accepts an optional
// endpoint override so the UI can "test connection" against an unsaved draft.
func (a *App) TestFlareSolverr(ctx context.Context, endpointOverride string) (time.Duration, error) {
	endpoint := strings.TrimSpace(endpointOverride)
	timeout := a.Config.FlareSolverr.Timeout.Duration()
	if timeout <= 0 {
		timeout = flaresolverr.DefaultMaxTimeout + 15*time.Second
	}
	if endpoint == "" {
		var enabled bool
		endpoint, enabled, timeout = a.flareSolverrSettings()
		if !enabled || endpoint == "" {
			return 0, errFlareSolverrDisabled
		}
	}
	client, err := flaresolverr.New(endpoint, timeout)
	if err != nil {
		return 0, err
	}
	defer client.Close()
	latency, err := client.Ping(ctx, "")
	if err != nil {
		return 0, fmt.Errorf("FlareSolverr 连接失败: %w", err)
	}
	return latency, nil
}
