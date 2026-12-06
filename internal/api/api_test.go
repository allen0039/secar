package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/api"
	"mgb-light/internal/app"
	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/integrations"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store/storetest"
	"mgb-light/internal/testproxy"
)

type testEnvironment struct {
	app       *app.App
	server    *api.Server
	http      *httptest.Server
	client    *http.Client
	config    config.Config
	csrfToken string
}

func clearEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"MGB_CONFIG", "MGB_PROXY_URL", "MGB_NO_PROXY", "MGB_PROXY_LOCK",
		"MGB_PROXY_CONNECT_TIMEOUT", "MGB_PROXY_REQUEST_TIMEOUT",
		"MGB_FLARESOLVERR_URL", "MGB_FLARESOLVERR_ENABLED", "MGB_FLARESOLVERR_TIMEOUT",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	} {
		t.Setenv(name, "")
	}
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MGB_MASTER_KEY", "api-test-"+hex.EncodeToString(key))
}

func newEnvironment(t *testing.T, configure func(*config.Config)) *testEnvironment {
	t.Helper()
	clearEnv(t)
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Database.URL = storetest.DSN(t)
	cfg.App.Listen = "127.0.0.1:0"
	cfg.Proxy.Enabled = false
	cfg.Proxy.DefaultURL = ""
	cfg.Proxy.NoProxy = nil
	cfg.Proxy.Source = "default"
	for name, source := range cfg.Sources {
		source.MinInterval = 0
		source.MaxRetries = 0
		source.Timeout = config.Duration(2 * time.Second)
		cfg.Sources[name] = source
	}
	for name, source := range cfg.Delivery {
		source.MinInterval = 0
		source.MaxRetries = 0
		cfg.Delivery[name] = source
	}
	if configure != nil {
		configure(&cfg)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	application, err := app.New(context.Background(), cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	if err := application.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	server := api.NewServer(application, logger)
	httpServer := httptest.NewServer(server.Router())
	t.Cleanup(httpServer.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnvironment{
		app:    application,
		server: server,
		http:   httpServer,
		client: &http.Client{Jar: jar, Timeout: 3 * time.Second},
		config: cfg,
	}
	return env
}

func (e *testEnvironment) request(t *testing.T, method, path string, body any, token string) (int, map[string]any, http.Header) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, e.http.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("X-CSRF-Token", token)
	}
	response, err := e.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	var decoded map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &decoded)
	}
	return response.StatusCode, decoded, response.Header
}

func (e *testEnvironment) csrf(t *testing.T) string {
	t.Helper()
	status, body, _ := e.request(t, http.MethodGet, "/api/settings/proxy", nil, "")
	if status != http.StatusOK {
		t.Fatalf("GET proxy status=%d body=%#v", status, body)
	}
	token, _ := body["csrf_token"].(string)
	if token == "" {
		t.Fatal("missing CSRF token")
	}
	e.csrfToken = token
	return token
}

func TestProxySettingsReadMaskedAndCSRF(t *testing.T) {
	runtimeCredential := "runtime-" + randomHex(t)
	env := newEnvironment(t, func(cfg *config.Config) {
		cfg.Proxy.Enabled = true
		cfg.Proxy.DefaultURL = "http://proxy-user:" + runtimeCredential + "@proxy.example:8080"
		cfg.Proxy.Source = "config"
	})
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodGet, "/api/settings/proxy", nil, "")
	if status != http.StatusOK {
		t.Fatalf("status=%d", status)
	}
	serialized, _ := json.Marshal(body)
	if bytes.Contains(serialized, []byte(runtimeCredential)) || bytes.Contains(serialized, []byte("proxy-user")) {
		t.Fatalf("GET leaked credentials: %s", serialized)
	}
	if body["credential_present"] != true {
		t.Fatalf("credential_present = %#v", body["credential_present"])
	}
	if !strings.Contains(body["url"].(string), "proxy.example:8080") {
		t.Fatalf("url = %#v", body["url"])
	}
	auditView := make(map[string]any, len(body))
	for key, value := range body {
		if key != "csrf_token" {
			auditView[key] = value
		}
	}
	masked, _ := json.Marshal(auditView)
	t.Logf("masked GET response: %s", masked)

	status, body, _ = env.request(t, http.MethodPut, "/api/settings/proxy", map[string]any{
		"enabled": true, "url": "http://proxy.example:8080", "no_proxy": []string{},
		"connect_timeout": "10s", "request_timeout": "30s", "sources": map[string]any{},
	}, "")
	if status != http.StatusForbidden || body["error"].(map[string]any)["code"] != "csrf_invalid" {
		t.Fatalf("CSRF status=%d body=%#v", status, body)
	}

	request, _ := http.NewRequest(http.MethodPut, env.http.URL+"/api/settings/proxy", strings.NewReader(`{`))
	request.Header.Set("X-CSRF-Token", token)
	response, err := env.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid JSON status=%d", response.StatusCode)
	}
}

func TestProxySaveEncryptedBlankCredentialAndHotSwap(t *testing.T) {
	proxyOne := testproxy.New()
	defer proxyOne.Close()
	proxyTwo := testproxy.New()
	defer proxyTwo.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()
	proxyOne.ForwardTarget = target.URL
	proxyTwo.ForwardTarget = target.URL
	runtimeCredential := "runtime-" + randomHex(t)
	proxyTwo.Username = "api-proxy-user"
	proxyTwo.Password = runtimeCredential
	proxyTwoURL, _ := url.Parse(proxyTwo.URL)
	proxyTwoURL.User = url.UserPassword(proxyTwo.Username, runtimeCredential)

	env := newEnvironment(t, func(cfg *config.Config) {
		cfg.Proxy.Enabled = true
		cfg.Proxy.DefaultURL = proxyOne.URL
		cfg.Proxy.Source = "config"
		source := cfg.Sources["avfan"]
		source.Proxy = "inherit"
		cfg.Sources["avfan"] = source
	})
	token := env.csrf(t)

	if _, err := env.app.Fetcher.Get(context.Background(), fetch.Request{
		SourceID: "avfan", URL: "http://hot-swap.example.test/one",
	}); err != nil {
		t.Fatal(err)
	}
	if proxyOne.Hits.Load() != 1 {
		t.Fatalf("bootstrap proxy hits = %d", proxyOne.Hits.Load())
	}

	update := map[string]any{
		"enabled":         true,
		"url":             proxyTwoURL.String(),
		"no_proxy":        []string{},
		"connect_timeout": "5s",
		"request_timeout": "9s",
		"sources": map[string]any{
			"avfan":       map[string]any{"mode": "inherit", "url": ""},
			"sehuatang":   map[string]any{"mode": "inherit", "url": ""},
			"agaghhh":     map[string]any{"mode": "inherit", "url": ""},
			"qbittorrent": map[string]any{"mode": "direct", "url": ""},
			"clouddrive2": map[string]any{"mode": "direct", "url": ""},
		},
	}
	status, body, _ := env.request(t, http.MethodPut, "/api/settings/proxy", update, token)
	if status != http.StatusOK {
		t.Fatalf("PUT status=%d body=%#v", status, body)
	}
	serialized, _ := json.Marshal(body)
	if bytes.Contains(serialized, []byte(runtimeCredential)) || bytes.Contains(serialized, []byte(proxyTwo.Username)) {
		t.Fatalf("PUT response leaked credentials: %s", serialized)
	}
	if body["revision"].(float64) < 2 {
		t.Fatalf("revision = %#v", body["revision"])
	}
	if body["credential_present"] != true {
		t.Fatal("credential_present should be true")
	}

	raw, err := env.app.Store.RawSettingBytes(context.Background(), proxy.DBProxyKey)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(runtimeCredential)) || bytes.Contains(raw, []byte(proxyTwo.Username)) {
		t.Fatal("proxy credentials were stored in plaintext")
	}
	t.Logf("encrypted setting bytes=%d plaintext_detected=false", len(raw))

	if _, err := env.app.Fetcher.Get(context.Background(), fetch.Request{
		SourceID: "avfan", URL: "http://hot-swap.example.test/two",
	}); err != nil {
		t.Fatal(err)
	}
	if proxyTwo.Hits.Load() != 1 {
		t.Fatalf("new proxy hits = %d", proxyTwo.Hits.Load())
	}
	if proxyOne.Hits.Load() != 1 {
		t.Fatalf("old proxy received new request, hits = %d", proxyOne.Hits.Load())
	}

	maskedURL, _ := body["url"].(string)
	update["url"] = maskedURL
	update["sources"] = map[string]any{}
	status, body, _ = env.request(t, http.MethodPut, "/api/settings/proxy", update, token)
	if status != http.StatusOK {
		t.Fatalf("blank credential PUT status=%d body=%#v", status, body)
	}
	settings := env.app.ProxyManager.Settings()
	parsed, _ := url.Parse(settings.URL)
	if parsed.User == nil {
		t.Fatal("blank credential removed stored userinfo")
	}
	password, _ := parsed.User.Password()
	if password != runtimeCredential {
		t.Fatal("blank credential did not retain stored credential")
	}
	t.Logf("blank-password update retained credential=true")
	if _, err := env.app.Fetcher.Get(context.Background(), fetch.Request{
		SourceID: "avfan", URL: "http://hot-swap.example.test/three",
	}); err != nil {
		t.Fatal(err)
	}
	if proxyTwo.Hits.Load() != 2 {
		t.Fatalf("credential-retained request hits = %d", proxyTwo.Hits.Load())
	}
}

func TestProxyTestFailureDoesNotReplaceSnapshot(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	before := env.app.ProxyManager.Registry().Current()
	env.server.Probe = func(context.Context, proxy.Settings) error {
		return &fetch.Error{Kind: fetch.NetworkError, Message: "proxy probe failed: network_error"}
	}
	status, body, _ := env.request(t, http.MethodPut, "/api/settings/proxy", map[string]any{
		"enabled":           true,
		"url":               "http://127.0.0.1:9",
		"no_proxy":          []string{},
		"connect_timeout":   "3s",
		"request_timeout":   "5s",
		"sources":           map[string]any{},
		"test_before_apply": true,
	}, token)
	if status != http.StatusBadGateway {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	after := env.app.ProxyManager.Registry().Current()
	if after.Revision != before.Revision || after.Settings.URL != before.Settings.URL {
		t.Fatal("failed probe replaced runtime snapshot")
	}
	if _, err := env.app.Store.RawSettingBytes(context.Background(), proxy.DBProxyKey); err == nil {
		t.Fatal("failed probe wrote proxy settings")
	}
}

func TestInvalidProxyUpdateIsRejectedAndRedacted(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	before := env.app.ProxyManager.Registry().Current()
	runtimeSecret := "runtime-" + randomHex(t)
	status, body, _ := env.request(t, http.MethodPut, "/api/settings/proxy", map[string]any{
		"enabled":         true,
		"url":             "ftp://proxy-user:" + runtimeSecret + "@proxy.example:21",
		"no_proxy":        []string{},
		"connect_timeout": "3s",
		"request_timeout": "5s",
		"sources":         map[string]any{},
	}, token)
	if status != http.StatusBadRequest || body["error"].(map[string]any)["code"] != "invalid_proxy_config" {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	serialized, _ := json.Marshal(body)
	if bytes.Contains(serialized, []byte(runtimeSecret)) || bytes.Contains(serialized, []byte("proxy-user")) {
		t.Fatalf("validation response leaked credentials: %s", serialized)
	}
	after := env.app.ProxyManager.Registry().Current()
	if after.Revision != before.Revision {
		t.Fatal("invalid update replaced runtime snapshot")
	}
	if _, err := env.app.Store.RawSettingBytes(context.Background(), proxy.DBProxyKey); err == nil {
		t.Fatal("invalid update wrote proxy settings")
	}
}

func TestProxyResetRestoresBootstrap(t *testing.T) {
	env := newEnvironment(t, func(cfg *config.Config) {
		cfg.Proxy.Source = "config"
	})
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPut, "/api/settings/proxy", map[string]any{
		"enabled":         true,
		"url":             "http://127.0.0.1:9",
		"no_proxy":        []string{},
		"connect_timeout": "3s",
		"request_timeout": "5s",
		"sources":         map[string]any{},
	}, token)
	if status != http.StatusOK {
		t.Fatalf("save status=%d body=%#v", status, body)
	}
	if env.app.ProxyManager.Origin() != "database" {
		t.Fatalf("origin = %q", env.app.ProxyManager.Origin())
	}
	status, body, _ = env.request(t, http.MethodPost, "/api/settings/proxy/reset", map[string]any{}, token)
	if status != http.StatusOK {
		t.Fatalf("reset status=%d body=%#v", status, body)
	}
	if env.app.ProxyManager.Origin() != "config" {
		t.Fatalf("origin after reset = %q", env.app.ProxyManager.Origin())
	}
	if _, err := env.app.Store.RawSettingBytes(context.Background(), proxy.DBProxyKey); err == nil {
		t.Fatal("reset left database override behind")
	}
}

func TestProxyLockIsReadOnly(t *testing.T) {
	env := newEnvironment(t, func(cfg *config.Config) {
		cfg.Proxy.Lock = true
	})
	token := env.csrf(t)
	_, body, _ := env.request(t, http.MethodGet, "/api/settings/proxy", nil, "")
	if body["locked"] != true {
		t.Fatalf("locked = %#v", body["locked"])
	}
	status, body, _ := env.request(t, http.MethodPut, "/api/settings/proxy", map[string]any{
		"enabled":         true,
		"url":             "http://127.0.0.1:9",
		"no_proxy":        []string{},
		"connect_timeout": "3s",
		"request_timeout": "5s",
		"sources":         map[string]any{},
	}, token)
	if status != http.StatusLocked || body["error"].(map[string]any)["code"] != "proxy_locked" {
		t.Fatalf("PUT lock status=%d body=%#v", status, body)
	}
	status, _, _ = env.request(t, http.MethodPost, "/api/settings/proxy/reset", map[string]any{}, token)
	if status != http.StatusLocked {
		t.Fatalf("reset lock status=%d", status)
	}
}

func TestProxyTestEndpointUsesInjectedProbeAndCSRF(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	called := false
	env.server.Probe = func(_ context.Context, settings proxy.Settings) error {
		called = true
		return nil
	}
	status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/test", map[string]any{
		"enabled": true, "url": "http://127.0.0.1:9", "no_proxy": []string{},
		"connect_timeout": "2s", "request_timeout": "3s", "sources": map[string]any{},
	}, "")
	if status != http.StatusForbidden {
		t.Fatalf("test without CSRF status=%d", status)
	}
	status, body, _ = env.request(t, http.MethodPost, "/api/settings/proxy/test", map[string]any{
		"enabled": true, "url": "http://127.0.0.1:9", "no_proxy": []string{},
		"connect_timeout": "2s", "request_timeout": "3s", "sources": map[string]any{},
	}, token)
	if status != http.StatusOK || !called || body["ok"] != true {
		t.Fatalf("test status=%d called=%v body=%#v", status, called, body)
	}
}

func TestAPIErrorCodes(t *testing.T) {
	env := newEnvironment(t, nil)
	status, body, _ := env.request(t, http.MethodGet, "/api/movies/missing", nil, "")
	if status != http.StatusNotFound || body["error"].(map[string]any)["code"] != "movie_not_found" {
		t.Fatalf("movie status=%d body=%#v", status, body)
	}
	status, body, _ = env.request(t, http.MethodGet, "/does-not-exist", nil, "")
	if status != http.StatusNotFound || body["error"].(map[string]any)["code"] != "not_found" {
		t.Fatalf("route status=%d body=%#v", status, body)
	}
	token := env.csrf(t)
	status, body, _ = env.request(t, http.MethodPost, "/api/sources/sehuatang/sync", map[string]any{}, token)
	if status != http.StatusUnprocessableEntity || body["error"].(map[string]any)["code"] != "unsupported_source" {
		t.Fatalf("source status=%d body=%#v", status, body)
	}
}

func TestMatchAPIProducesDryRunWithoutJobs(t *testing.T) {
	env := newEnvironment(t, nil)
	ctx := context.Background()
	movie := domain.Movie{NormalizedCode: "EBWH-361", Title: "acceptance title", ReleaseDate: "2026-09-11"}
	if err := env.app.Store.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI: "magnet-demo-local", Infohash: "0123456789abcdef",
		Name: "[EBWH-361] acceptance title 1080p",
	}
	if err := env.app.Store.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/match", map[string]any{}, token)
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	if body["mode"] != "dry-run" || body["would_create_jobs"].(float64) != 1 {
		t.Fatalf("plan = %#v", body)
	}
	candidates, _ := body["candidates"].([]any)
	if len(candidates) != 1 {
		t.Fatalf("candidates = %#v", body["candidates"])
	}
	candidate := candidates[0].(map[string]any)
	if candidate["score"].(float64) != 100 || candidate["target"] != "qbittorrent" || candidate["would_duplicate"] != false {
		t.Fatalf("candidate = %#v", candidate)
	}
	stats, err := env.app.Store.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TableCounts["delivery_jobs"] != 0 {
		t.Fatalf("dry-run API created %d delivery jobs", stats.TableCounts["delivery_jobs"])
	}
}

func TestCandidateAPIsExcludeResourcesFromOtherMovies(t *testing.T) {
	env := newEnvironment(t, nil)
	ctx := context.Background()
	target := domain.Movie{NormalizedCode: "TARG-777", Title: "target movie", ReleaseDate: "2026-02-03"}
	other := domain.Movie{NormalizedCode: "OTHR-999", Title: "other movie"}
	for _, movie := range []*domain.Movie{&other, &target} {
		if err := env.app.Store.UpsertMovie(ctx, movie); err != nil {
			t.Fatal(err)
		}
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: other.ID, AssetType: "magnet",
		URI: "mgb-demo://cross-movie/TARG-777", Infohash: "0123456789abcdef",
		Name: "[TARG-777] resource attached to another movie",
	}
	if err := env.app.Store.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}

	status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+target.ID+"/candidates", nil, "")
	if status != http.StatusOK {
		t.Fatalf("candidates status=%d body=%#v", status, body)
	}
	if candidates, _ := body["candidates"].([]any); len(candidates) != 0 {
		t.Fatalf("GET candidates leaked cross-movie resources: %#v", candidates)
	}

	token := env.csrf(t)
	status, body, _ = env.request(t, http.MethodPost, "/api/movies/"+target.ID+"/match", map[string]any{}, token)
	if status != http.StatusOK {
		t.Fatalf("match status=%d body=%#v", status, body)
	}
	if candidates, _ := body["candidates"].([]any); len(candidates) != 0 ||
		body["would_create_jobs"].(float64) != 0 {
		t.Fatalf("match plan leaked cross-movie resources: %#v", body)
	}
	stats, err := env.app.Store.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TableCounts["delivery_jobs"] != 0 {
		t.Fatalf("API created %d delivery jobs", stats.TableCounts["delivery_jobs"])
	}
}

func TestProxyPageSecurityHeaders(t *testing.T) {
	env := newEnvironment(t, nil)
	response, err := env.client.Get(env.http.URL + "/settings/proxy")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("Network proxy")) {
		t.Fatalf("page status=%d", response.StatusCode)
	}
	if response.Header.Get("Content-Security-Policy") == "" || response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing security headers")
	}
	if !strings.Contains(response.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("content type = %q", response.Header.Get("Content-Type"))
	}
}

func TestProxyCSRFCookieIsSecureBehindTLSProxy(t *testing.T) {
	env := newEnvironment(t, nil)
	request, err := http.NewRequest(http.MethodGet, env.http.URL+"/api/settings/proxy", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Forwarded-Proto", "https")
	response, err := env.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", response.StatusCode)
	}
	cookies := strings.Join(response.Header.Values("Set-Cookie"), "\n")
	if !strings.Contains(cookies, "Secure") || !strings.Contains(cookies, "SameSite=Strict") {
		t.Fatalf("Set-Cookie = %q", cookies)
	}
}

func TestOriginValidation(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	request, _ := http.NewRequest(http.MethodPut, env.http.URL+"/api/settings/proxy", strings.NewReader(`{}`))
	request.Header.Set("X-CSRF-Token", token)
	request.Header.Set("Origin", "https://evil.example")
	response, err := env.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status=%d", response.StatusCode)
	}
}

func TestAVFan401DoesNotWriteDatabase(t *testing.T) {
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("login required"))
	}))
	defer unauthorized.Close()
	env := newEnvironment(t, func(cfg *config.Config) {
		source := cfg.Sources["avfan"]
		source.BaseURL = unauthorized.URL
		cfg.Sources["avfan"] = source
	})
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPost, "/api/sources/avfan/sync?kind=hot_24h", map[string]any{}, token)
	if status != http.StatusUnauthorized || body["error"].(map[string]any)["code"] != "unauthorized" {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	stats, err := env.app.Store.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.TableCounts["movies"] != 0 || stats.TableCounts["ranking_snapshots"] != 0 {
		t.Fatalf("401 wrote database: %#v", stats.TableCounts)
	}
}

func TestAVFanChallengeDoesNotWriteDatabase(t *testing.T) {
	challenge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><title>Just a moment...</title></html>"))
	}))
	defer challenge.Close()
	env := newEnvironment(t, func(cfg *config.Config) {
		source := cfg.Sources["avfan"]
		source.BaseURL = challenge.URL
		cfg.Sources["avfan"] = source
	})
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPost, "/api/sources/avfan/sync?kind=hot_24h", map[string]any{}, token)
	if status != http.StatusForbidden || body["error"].(map[string]any)["code"] != "challenge_detected" {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	stats, err := env.app.Store.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.TableCounts["movies"] != 0 || stats.TableCounts["ranking_snapshots"] != 0 {
		t.Fatalf("challenge wrote database: %#v", stats.TableCounts)
	}
}

func TestAVFanLoginValidatesAndEncryptsSessionCookie(t *testing.T) {
	const (
		cookieName   = "sess_af"
		cookieValue  = "valid-session-value"
		rememberName = "remember_token"
		remember     = "valid-remember-value"
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/en/sign_in":
			if r.Header.Get("Cookie") == cookieName+"="+cookieValue+"; "+rememberName+"="+remember {
				http.Redirect(w, r, "/en", http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><title>Sign in</title><input type="password"></html>`))
		case "/en":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><title>AVFan</title></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	env := newEnvironment(t, func(cfg *config.Config) {
		source := cfg.Sources["avfan"]
		source.BaseURL = server.URL
		cfg.Sources["avfan"] = source
	})
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPost, "/api/settings/integrations/avfan/login", map[string]any{
		"cookie": "Cookie: " + cookieName + "=" + cookieValue + "; cf_clearance=browser-bound; " + rememberName + "=" + remember,
	}, token)
	if status != http.StatusOK || body["logged_in"] != true {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	serialized, _ := json.Marshal(body)
	if bytes.Contains(serialized, []byte(cookieValue)) {
		t.Fatalf("login response leaked cookie: %s", serialized)
	}
	rawSetting, err := env.app.Store.RawSettingBytes(context.Background(), integrations.DBKey)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawSetting, []byte(cookieValue)) {
		t.Fatal("AVFan cookie was stored in plaintext")
	}
	if got := env.app.Integrations.Settings().AVFanCookie; got != cookieName+"="+cookieValue+"; "+rememberName+"="+remember {
		t.Fatalf("stored AVFan cookie = %q", got)
	}
}

func TestProxyTestFailureSanitizesUnexpectedErrors(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	runtimeSecret := "runtime-" + randomHex(t)
	env.server.Probe = func(context.Context, proxy.Settings) error {
		return errors.New("dial http://user:" + runtimeSecret + "@proxy.example:8080 failed")
	}
	status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/test", map[string]any{
		"enabled": true, "url": "http://127.0.0.1:9", "no_proxy": []string{},
		"connect_timeout": "2s", "request_timeout": "3s", "sources": map[string]any{},
	}, token)
	if status != http.StatusBadGateway {
		t.Fatalf("status=%d", status)
	}
	serialized, _ := json.Marshal(body)
	if bytes.Contains(serialized, []byte(runtimeSecret)) {
		t.Fatalf("API leaked probe credential: %s", serialized)
	}
}

func TestConsoleRoutesAndIntegrationSettings(t *testing.T) {
	env := newEnvironment(t, nil)

	pageResponse, err := env.client.Get(env.http.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	pageBody, _ := io.ReadAll(pageResponse.Body)
	pageResponse.Body.Close()
	if pageResponse.StatusCode != http.StatusOK || !bytes.Contains(pageBody, []byte("影片与投递管理台")) {
		t.Fatalf("console page status=%d body=%q", pageResponse.StatusCode, pageBody)
	}
	if csp := pageResponse.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "img-src 'self' data: https: blob:") {
		t.Fatalf("console CSP = %q", csp)
	}
	if csp := pageResponse.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "media-src 'self' https:") {
		t.Fatalf("console CSP missing media-src: %q", csp)
	}

	scriptResponse, err := env.client.Get(env.http.URL + "/console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	scriptResponse.Body.Close()
	if scriptResponse.StatusCode != http.StatusOK || !strings.Contains(scriptResponse.Header.Get("Content-Type"), "javascript") {
		t.Fatalf("console script status=%d type=%q", scriptResponse.StatusCode, scriptResponse.Header.Get("Content-Type"))
	}
	themeResponse, err := env.client.Get(env.http.URL + "/console/theme.js")
	if err != nil {
		t.Fatal(err)
	}
	themeBody, _ := io.ReadAll(themeResponse.Body)
	themeResponse.Body.Close()
	if themeResponse.StatusCode != http.StatusOK ||
		!strings.Contains(themeResponse.Header.Get("Content-Type"), "javascript") ||
		!bytes.Contains(themeBody, []byte("secar.theme")) {
		t.Fatalf("console theme status=%d type=%q body=%q", themeResponse.StatusCode, themeResponse.Header.Get("Content-Type"), themeBody)
	}
	proxyResponse, err := env.client.Get(env.http.URL + "/settings/proxy")
	if err != nil {
		t.Fatal(err)
	}
	proxyResponse.Body.Close()
	if proxyResponse.StatusCode != http.StatusOK {
		t.Fatalf("proxy settings page status=%d", proxyResponse.StatusCode)
	}

	status, dashboard, _ := env.request(t, http.MethodGet, "/api/dashboard", nil, "")
	if status != http.StatusOK {
		t.Fatalf("dashboard status=%d body=%#v", status, dashboard)
	}
	token, _ := dashboard["csrf_token"].(string)
	if token == "" {
		t.Fatal("dashboard did not issue a CSRF token")
	}
	if status, body, _ := env.request(t, http.MethodGet, "/api/search?q=", nil, ""); status != http.StatusOK || body["movies"] == nil {
		t.Fatalf("local search status=%d body=%#v", status, body)
	}
	if status, _, _ := env.request(t, http.MethodGet, "/api/tasks/not-a-task", nil, ""); status != http.StatusNotFound {
		t.Fatalf("missing task status=%d", status)
	}
	if status, _, _ := env.request(t, http.MethodPost, "/api/search", map[string]any{"query": ""}, token); status != http.StatusBadRequest {
		t.Fatalf("empty remote search status=%d", status)
	}
	if status, _, _ := env.request(t, http.MethodPost, "/api/rankings/sync", map[string]any{"kind": "unknown"}, token); status != http.StatusBadRequest {
		t.Fatalf("invalid ranking kind status=%d", status)
	}
	if status, _, _ := env.request(t, http.MethodPost, "/api/sehuatang/sync", map[string]any{"max_pages": 1}, token); status != http.StatusBadRequest {
		t.Fatalf("unconfigured SeHuaTang sync status=%d", status)
	}
	status, forumsBody, _ := env.request(t, http.MethodGet, "/api/sehuatang/forums", nil, "")
	if status != http.StatusOK || len(forumsBody["forums"].([]any)) < 6 || forumsBody["default_forum_id"] != "103" {
		t.Fatalf("forum catalog status=%d body=%#v", status, forumsBody)
	}
	collectionForums, ok := forumsBody["collection_forums"].([]any)
	if !ok || len(collectionForums) == 0 {
		t.Fatalf("collection forum catalog missing: %#v", forumsBody)
	}
	excludedGroups := map[string]bool{
		"在线视频区": true,
		"色花文学":  true,
		"色花图片":  true,
		"原档收藏":  true,
	}
	for _, raw := range collectionForums {
		forum := raw.(map[string]any)
		if excludedGroups[forum["group"].(string)] {
			t.Fatalf("collection forum catalog includes %#v", forum)
		}
	}

	cookieSecret := "cookie-" + randomHex(t)
	avfanCookieSecret := "sess_af=avfan-" + randomHex(t)
	credentialSecret := "credential-" + randomHex(t)
	tokenSecret := "token-" + randomHex(t)
	status, settingsBody, _ := env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"avfan_base_url":        "https://avfan.com",
		"avfan_cookie":          avfanCookieSecret,
		"sehuatang_base_url":    "https://sehuatang.net",
		"sehuatang_cookie":      cookieSecret,
		"qbittorrent_url":       "http://qb.example:8080",
		"qbittorrent_user":      "alice",
		"qbittorrent_password":  credentialSecret,
		"qbittorrent_save_dir":  "/downloads",
		"cd2_url":               "http://cd2.example:19798",
		"cd2_token":             tokenSecret,
		"cd2_save_dir":          "/115/Downloads",
		"auto_sync":             false,
		"sync_interval_minutes": 30,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("save integrations status=%d body=%#v", status, settingsBody)
	}
	if status, _, _ := env.request(t, http.MethodPost, "/api/sehuatang/sync", map[string]any{
		"max_pages": 1, "forum_id": "not-a-forum",
	}, token); status != http.StatusBadRequest {
		t.Fatalf("invalid forum sync status=%d", status)
	}
	if status, _, _ := env.request(t, http.MethodPost, "/api/sehuatang/sync", map[string]any{
		"max_pages": 1, "forum_id": "41",
	}, token); status != http.StatusBadRequest {
		t.Fatalf("excluded forum sync status=%d", status)
	}
	status, planBody, _ := env.request(t, http.MethodPost, "/api/collection-plans", map[string]any{
		"name":             "SeHuaTang 每日采集",
		"forum_id":         "95",
		"type_id":          "716",
		"start_page":       2,
		"end_page":         3,
		"interval_minutes": 180,
		"include_keywords": []string{"三上悠亚", "桥本有菜"},
		"exclude_keywords": []string{"广告"},
	}, token)
	if status != http.StatusOK {
		t.Fatalf("create collection plan status=%d body=%#v", status, planBody)
	}
	planID, _ := planBody["id"].(string)
	if planID == "" || planBody["next_run_at"] == nil {
		t.Fatalf("created collection plan = %#v", planBody)
	}
	status, cronBody, _ := env.request(t, http.MethodPost, "/api/collection-plans", map[string]any{
		"name": "Cron 每日采集", "forum_id": "95", "type_id": "716",
		"start_page": 1, "end_page": 1, "schedule_type": "cron",
		"cron_expression": "0 3 * * *", "cron_timezone": "Asia/Shanghai",
	}, token)
	if status != http.StatusOK || cronBody["schedule_type"] != "cron" ||
		cronBody["cron_expression"] != "0 3 * * *" || cronBody["next_run_at"] == nil {
		t.Fatalf("create cron collection plan status=%d body=%#v", status, cronBody)
	}
	if status, _, _ := env.request(t, http.MethodDelete,
		"/api/collection-plans/"+cronBody["id"].(string), nil, token); status != http.StatusNoContent {
		t.Fatalf("delete cron collection plan status=%d", status)
	}
	status, listBody, _ := env.request(t, http.MethodGet, "/api/collection-plans", nil, "")
	if status != http.StatusOK || len(listBody["plans"].([]any)) != 1 {
		t.Fatalf("list collection plans status=%d body=%#v", status, listBody)
	}
	disabled := false
	status, planBody, _ = env.request(t, http.MethodPut,
		"/api/collection-plans/"+planID, map[string]any{
			"name": "SeHuaTang 每日采集", "enabled": disabled, "forum_id": "95",
			"type_id": "716", "start_page": 2, "end_page": 3, "interval_minutes": 180,
		}, token)
	if status != http.StatusOK || planBody["enabled"] != false {
		t.Fatalf("pause collection plan status=%d body=%#v", status, planBody)
	}
	if status, _, _ := env.request(t, http.MethodPost,
		"/api/collection-plans/"+planID+"/run", map[string]any{}, token); status != http.StatusBadRequest {
		t.Fatalf("run paused collection plan status=%d", status)
	}
	if status, _, _ := env.request(t, http.MethodPost, "/api/collection-plans", map[string]any{
		"name": "invalid pages", "forum_id": "95", "start_page": 3, "end_page": 2,
	}, token); status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid collection plan status=%d", status)
	}
	if status, _, _ := env.request(t, http.MethodPost, "/api/collection-plans", map[string]any{
		"name": "excluded forum", "forum_id": "41", "start_page": 1, "end_page": 1,
	}, token); status != http.StatusUnprocessableEntity {
		t.Fatalf("excluded forum collection plan status=%d", status)
	}
	if status, _, _ := env.request(t, http.MethodPost, "/api/collection-plans", map[string]any{
		"name": "invalid cron", "forum_id": "95", "start_page": 1, "end_page": 1,
		"schedule_type": "cron", "cron_expression": "not a cron",
	}, token); status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid cron collection plan status=%d", status)
	}
	if status, _, _ := env.request(t, http.MethodDelete,
		"/api/collection-plans/"+planID, nil, token); status != http.StatusNoContent {
		t.Fatalf("delete collection plan status=%d", status)
	}
	serialized, _ := json.Marshal(settingsBody)
	for _, secret := range []string{cookieSecret, avfanCookieSecret, credentialSecret, tokenSecret} {
		if bytes.Contains(serialized, []byte(secret)) {
			t.Fatalf("integration response leaked a secret: %s", serialized)
		}
	}
	rawSetting, err := env.app.Store.RawSettingBytes(context.Background(), integrations.DBKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{cookieSecret, avfanCookieSecret, credentialSecret, tokenSecret} {
		if bytes.Contains(rawSetting, []byte(secret)) {
			t.Fatal("integration settings were stored in plaintext")
		}
	}
}

func randomHex(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 10)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(raw)
}
