package api_test

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"mgb-light/internal/config"
	"mgb-light/internal/testproxy"
)

// connectivityFixture wires every probe target that a test is allowed to touch
// to a local listener, so no test ever reaches the real internet.
type connectivityFixture struct {
	ok         *httptest.Server
	reachable  *httptest.Server
	degraded   *httptest.Server
	closedURL  string
	cd2Address string
}

func newConnectivityFixture(t *testing.T) *connectivityFixture {
	t.Helper()
	fixture := &connectivityFixture{}
	fixture.ok = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(fixture.ok.Close)
	fixture.reachable = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "login required", http.StatusForbidden)
	}))
	t.Cleanup(fixture.reachable.Close)
	fixture.degraded = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	t.Cleanup(fixture.degraded.Close)

	// A listener that is closed again yields a deterministic connection refused
	// instead of depending on an unroutable address.
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fixture.closedURL = "http://" + closed.Addr().String()
	_ = closed.Close()

	// CloudDrive2 speaks gRPC, so the probe must accept a bare TCP listener that
	// never answers an HTTP/1.1 request.
	grpc, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = grpc.Close() })
	go func() {
		for {
			conn, err := grpc.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	fixture.cd2Address = "http://" + grpc.Addr().String()
	return fixture
}

func connectivityConfig(fixture *connectivityFixture) func(*config.Config) {
	return func(cfg *config.Config) {
		okSource := cfg.Sources["avfan"]
		okSource.BaseURL = fixture.ok.URL
		cfg.Sources["avfan"] = okSource

		reachableSource := cfg.Sources["sehuatang"]
		reachableSource.BaseURL = fixture.reachable.URL
		cfg.Sources["sehuatang"] = reachableSource

		degradedSource := cfg.Sources["agaghhh"]
		degradedSource.BaseURL = fixture.degraded.URL
		cfg.Sources["agaghhh"] = degradedSource

		failedSource := cfg.Sources["emby"]
		failedSource.BaseURL = fixture.closedURL
		cfg.Sources["emby"] = failedSource
	}
}

func TestProxyConnectivityTargetsCatalog(t *testing.T) {
	fixture := newConnectivityFixture(t)
	env := newEnvironment(t, connectivityConfig(fixture))

	status, body, _ := env.request(t, http.MethodGet, "/api/settings/proxy/targets", nil, "")
	if status != http.StatusOK {
		t.Fatalf("targets status=%d body=%#v", status, body)
	}
	if token, _ := body["csrf_token"].(string); token == "" {
		t.Fatal("targets response is missing the CSRF token")
	}
	targets, _ := body["targets"].([]any)
	if len(targets) != 11 {
		t.Fatalf("targets = %d, want 11", len(targets))
	}
	wantOrder := []string{
		"google", "github", "avfan", "sehuatang", "agaghhh", "javdb",
		"javdbapi", "telegram", "qbittorrent", "clouddrive2", "emby",
	}
	for index, want := range wantOrder {
		target, _ := targets[index].(map[string]any)
		if target["id"] != want {
			t.Fatalf("target[%d] = %#v, want %q", index, target["id"], want)
		}
	}
	byID := map[string]map[string]any{}
	for _, raw := range targets {
		target, _ := raw.(map[string]any)
		byID[target["id"].(string)] = target
	}
	if byID["google"]["group"] != "baseline" || byID["google"]["source_id"] != "global" {
		t.Fatalf("google target = %#v", byID["google"])
	}
	if byID["avfan"]["group"] != "sources" || byID["qbittorrent"]["group"] != "services" {
		t.Fatalf("grouping is wrong: avfan=%#v qbittorrent=%#v", byID["avfan"], byID["qbittorrent"])
	}
	// Host must be host:port only — never the full URL, and never any userinfo.
	okHost, _ := url.Parse(fixture.ok.URL)
	if byID["avfan"]["host"] != okHost.Host {
		t.Fatalf("avfan host = %#v, want %q", byID["avfan"]["host"], okHost.Host)
	}
	serialized, _ := json.Marshal(body)
	if strings.Contains(string(serialized), "://") {
		t.Fatalf("targets response leaked a full URL: %s", serialized)
	}
	// Sources with no configured address must be reported, not silently dropped.
	if byID["qbittorrent"]["configured"] != false || byID["qbittorrent"]["host"] != "" {
		t.Fatalf("qbittorrent should be unconfigured: %#v", byID["qbittorrent"])
	}
	if byID["clouddrive2"]["configured"] != false {
		t.Fatalf("cd2 should be unconfigured: %#v", byID["clouddrive2"])
	}
	if byID["avfan"]["configured"] != true {
		t.Fatalf("avfan should be configured: %#v", byID["avfan"])
	}
}

func TestProxyConnectivityTargetsStripCredentials(t *testing.T) {
	env := newEnvironment(t, func(cfg *config.Config) {
		cfg.Sources["avfan"] = withBaseURL(cfg.Sources["avfan"], "http://avfan-user:avfan-pass@internal.example:8081/secret/path?token=abc")
	})
	status, body, _ := env.request(t, http.MethodGet, "/api/settings/proxy/targets", nil, "")
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	serialized, _ := json.Marshal(body)
	for _, forbidden := range []string{"avfan-user", "avfan-pass", "token=abc", "secret/path"} {
		if bytes.Contains(serialized, []byte(forbidden)) {
			t.Fatalf("targets response leaked %q: %s", forbidden, serialized)
		}
	}
	targets, _ := body["targets"].([]any)
	for _, raw := range targets {
		target, _ := raw.(map[string]any)
		if target["id"] != "avfan" {
			continue
		}
		if target["host"] != "internal.example:8081" {
			t.Fatalf("avfan host = %#v", target["host"])
		}
		if target["configured"] != true {
			t.Fatalf("avfan should still be configured: %#v", target)
		}
	}
}

func TestProxyConnectivityProbeStatuses(t *testing.T) {
	fixture := newConnectivityFixture(t)
	env := newEnvironment(t, connectivityConfig(fixture))
	token := env.csrf(t)

	cases := []struct {
		target     string
		wantStatus string
		wantHTTP   int
		wantRoute  string
	}{
		{target: "avfan", wantStatus: "ok", wantHTTP: http.StatusNoContent, wantRoute: "direct"},
		{target: "sehuatang", wantStatus: "reachable", wantHTTP: http.StatusForbidden, wantRoute: "inherit"},
		{target: "agaghhh", wantStatus: "degraded", wantHTTP: http.StatusBadGateway, wantRoute: "inherit"},
		{target: "emby", wantStatus: "failed", wantRoute: "direct"},
	}
	for _, tc := range cases {
		status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/connectivity",
			map[string]any{"target": tc.target}, token)
		if status != http.StatusOK {
			t.Fatalf("%s status=%d body=%#v", tc.target, status, body)
		}
		if body["status"] != tc.wantStatus {
			t.Fatalf("%s status=%#v message=%#v", tc.target, body["status"], body["message"])
		}
		if body["route_mode"] != tc.wantRoute {
			t.Fatalf("%s route_mode=%#v", tc.target, body["route_mode"])
		}
		if tc.wantHTTP != 0 && int(body["http_status"].(float64)) != tc.wantHTTP {
			t.Fatalf("%s http_status=%#v", tc.target, body["http_status"])
		}
		if body["target"] != tc.target {
			t.Fatalf("%s echo target=%#v", tc.target, body["target"])
		}
	}

	// A failed probe is a normal 200 measurement, never an error envelope.
	_, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/connectivity",
		map[string]any{"target": "emby"}, token)
	if body["status"] != "failed" || body["message"] != "连接被拒绝" {
		t.Fatalf("failed probe = %#v", body)
	}
	if _, ok := body["error"]; ok {
		t.Fatalf("failed probe returned an error envelope: %#v", body)
	}
}

func TestProxyConnectivityUnconfiguredTarget(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/connectivity",
		map[string]any{"target": "qbittorrent"}, token)
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	if body["status"] != "unconfigured" || body["message"] != "未配置" || body["via_proxy"] != false {
		t.Fatalf("unconfigured body=%#v", body)
	}
	if body["route_mode"] != "direct" {
		t.Fatalf("qbittorrent route_mode = %#v", body["route_mode"])
	}
}

func TestProxyConnectivityRejectsUnknownTargetAndMissingCSRF(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)

	status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/connectivity",
		map[string]any{"target": "https://evil.example/ssrf"}, "")
	if status != http.StatusForbidden {
		t.Fatalf("missing CSRF status=%d body=%#v", status, body)
	}

	for _, target := range []string{"", "   ", "https://evil.example/ssrf", "golden"} {
		status, body, _ = env.request(t, http.MethodPost, "/api/settings/proxy/connectivity",
			map[string]any{"target": target}, token)
		if status != http.StatusBadRequest {
			t.Fatalf("target %q status=%d body=%#v", target, status, body)
		}
		if body["error"].(map[string]any)["code"] != "invalid_target" {
			t.Fatalf("target %q code=%#v", target, body["error"])
		}
	}

	// The target catalog is the SSRF boundary: an arbitrary URL cannot be injected.
	status, body, _ = env.request(t, http.MethodPost, "/api/settings/proxy/connectivity",
		map[string]any{"target": "avfan", "url": "http://169.254.169.254/latest/meta-data"}, token)
	if status != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d body=%#v", status, body)
	}
}

func TestProxyConnectivityRejectsInvalidDraft(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/connectivity", map[string]any{
		"target": "avfan",
		"draft": map[string]any{
			"enabled":         true,
			"url":             "ftp://proxy-user:proxy-secret@proxy.example:21",
			"no_proxy":        []string{},
			"connect_timeout": "3s",
			"request_timeout": "5s",
			"sources":         map[string]any{},
		},
	}, token)
	if status != http.StatusBadRequest || body["error"].(map[string]any)["code"] != "invalid_proxy_config" {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	serialized, _ := json.Marshal(body)
	if bytes.Contains(serialized, []byte("proxy-secret")) || bytes.Contains(serialized, []byte("proxy-user")) {
		t.Fatalf("draft validation leaked credentials: %s", serialized)
	}
}

func TestProxyConnectivityUsesDraftRoute(t *testing.T) {
	fixture := newConnectivityFixture(t)
	env := newEnvironment(t, func(cfg *config.Config) {
		connectivityConfig(fixture)(cfg)
		// no_proxy always bypasses loopback hosts, so a proxy-routed probe needs a
		// DNS name the forward proxy rewrites to the local test server.
		cfg.Sources["sehuatang"] = withBaseURL(cfg.Sources["sehuatang"], "http://sehuatang.example.test")
	})
	token := env.csrf(t)

	forwarder := testproxy.New()
	defer forwarder.Close()
	forwarder.ForwardTarget = fixture.ok.URL

	status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/connectivity", map[string]any{
		"target": "sehuatang",
		"draft": map[string]any{
			"enabled":         true,
			"url":             forwarder.URL,
			"no_proxy":        []string{},
			"connect_timeout": "3s",
			"request_timeout": "5s",
			"sources":         map[string]any{},
		},
	}, token)
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	if body["via_proxy"] != true || body["route_mode"] != "inherit" {
		t.Fatalf("draft route not applied: %#v", body)
	}
	if body["status"] != "ok" {
		t.Fatalf("draft route probe status = %#v", body["status"])
	}
	if forwarder.Hits.Load() == 0 {
		t.Fatal("draft proxy was never used")
	}
	// The live configuration must stay untouched: a probe is not a save.
	if env.app.ProxyManager.Settings().URL == forwarder.URL {
		t.Fatal("probe persisted the draft proxy")
	}
	if env.app.ProxyManager.Settings().Enabled {
		t.Fatal("probe enabled the global proxy")
	}
}

func TestProxyConnectivityLockedIgnoresDraft(t *testing.T) {
	fixture := newConnectivityFixture(t)
	env := newEnvironment(t, func(cfg *config.Config) {
		connectivityConfig(fixture)(cfg)
		cfg.Proxy.Lock = true
	})
	token := env.csrf(t)

	// A locked deployment must ignore the client draft, so the dead proxy below
	// would fail the probe if it were honoured.
	status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/connectivity", map[string]any{
		"target": "avfan",
		"draft": map[string]any{
			"enabled":         true,
			"url":             fixture.closedURL,
			"no_proxy":        []string{},
			"connect_timeout": "1s",
			"request_timeout": "2s",
			"sources":         map[string]any{},
		},
	}, token)
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	if body["status"] != "ok" {
		t.Fatalf("locked probe used the draft: %#v", body)
	}
	if body["via_proxy"] != false {
		t.Fatalf("locked probe reported a proxy route: %#v", body)
	}
}

func TestProxyConnectivityNeverLeaksProxyCredentials(t *testing.T) {
	fixture := newConnectivityFixture(t)
	env := newEnvironment(t, func(cfg *config.Config) {
		connectivityConfig(fixture)(cfg)
		// inherit + a real DNS name means the dead proxy below is genuinely used.
		cfg.Sources["sehuatang"] = withBaseURL(cfg.Sources["sehuatang"], "http://sehuatang.example.test")
	})
	token := env.csrf(t)

	secret := "proxy-pass-" + randomHex(t)
	proxyURL := "http://probe-user:" + secret + "@" + strings.TrimPrefix(fixture.closedURL, "http://")
	status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/connectivity", map[string]any{
		"target": "sehuatang",
		"draft": map[string]any{
			"enabled":         true,
			"url":             proxyURL,
			"no_proxy":        []string{},
			"connect_timeout": "1s",
			"request_timeout": "2s",
			"sources":         map[string]any{},
		},
	}, token)
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	if body["status"] != "failed" {
		t.Fatalf("dead proxy should fail the probe: %#v", body)
	}
	if body["via_proxy"] != true {
		t.Fatalf("dead proxy was not the selected route: %#v", body)
	}
	serialized, _ := json.Marshal(body)
	for _, forbidden := range []string{secret, "probe-user"} {
		if bytes.Contains(serialized, []byte(forbidden)) {
			t.Fatalf("probe response leaked %q: %s", forbidden, serialized)
		}
	}
	message, _ := body["message"].(string)
	if message == "" || strings.Contains(message, "://") {
		t.Fatalf("probe message is not a sanitised Chinese cause: %q", message)
	}
}

func TestProxyConnectivityCloudDrive2AcceptsRawTCP(t *testing.T) {
	fixture := newConnectivityFixture(t)
	env := newEnvironment(t, connectivityConfig(fixture))
	token := env.csrf(t)

	status, body, _ := env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"cd2_url": fixture.cd2Address,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("integration save status=%d body=%#v", status, body)
	}

	status, body, _ = env.request(t, http.MethodPost, "/api/settings/proxy/connectivity",
		map[string]any{"target": "clouddrive2"}, token)
	if status != http.StatusOK {
		t.Fatalf("cd2 status=%d body=%#v", status, body)
	}
	if body["status"] != "ok" {
		t.Fatalf("cd2 probe must treat a raw TCP port as reachable: %#v", body)
	}
	if body["message"] != "正常" {
		t.Fatalf("cd2 message = %#v", body["message"])
	}
}

func withBaseURL(source config.Source, baseURL string) config.Source {
	source.BaseURL = baseURL
	return source
}

func TestProxyConnectivityEmbyTargetUsesEmbyBaseURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	env := newEnvironment(t, func(cfg *config.Config) {
		// MGB_EMBY_URL writes Config.Emby.BaseURL, so the catalog has to read it.
		cfg.Emby.BaseURL = server.URL
	})
	status, body, _ := env.request(t, http.MethodGet, "/api/settings/proxy/targets", nil, "")
	if status != http.StatusOK {
		t.Fatalf("targets status=%d body=%#v", status, body)
	}
	targets, _ := body["targets"].([]any)
	for _, raw := range targets {
		target, _ := raw.(map[string]any)
		if target["id"] != "emby" {
			continue
		}
		if target["configured"] != true {
			t.Fatalf("emby should be configured from Config.Emby.BaseURL: %#v", target)
		}
		parsed, _ := url.Parse(server.URL)
		if target["host"] != parsed.Host {
			t.Fatalf("emby host = %#v, want %q", target["host"], parsed.Host)
		}
	}

	token := env.csrf(t)
	status, body, _ = env.request(t, http.MethodPost, "/api/settings/proxy/connectivity",
		map[string]any{"target": "emby"}, token)
	if status != http.StatusOK {
		t.Fatalf("emby probe status=%d body=%#v", status, body)
	}
	if body["status"] != "ok" {
		t.Fatalf("emby probe = %#v", body)
	}
}

func TestProxyConnectivityUnconfiguredSourceWithProxyEnabledIsNot400(t *testing.T) {
	forwarder := testproxy.New()
	defer forwarder.Close()

	env := newEnvironment(t, nil)
	token := env.csrf(t)

	// agaghhh has no base URL: with the global proxy on and inherit routing there
	// is no URL to evaluate no_proxy against, which used to escape as 400.
	status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/connectivity", map[string]any{
		"target": "agaghhh",
		"draft": map[string]any{
			"enabled":         true,
			"url":             forwarder.URL,
			"no_proxy":        []string{},
			"connect_timeout": "3s",
			"request_timeout": "5s",
			"sources":         map[string]any{},
		},
	}, token)
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	if body["status"] != "unconfigured" || body["message"] != "未配置" {
		t.Fatalf("body = %#v", body)
	}
	if body["via_proxy"] != false || body["route_mode"] != "inherit" {
		t.Fatalf("unconfigured route = %#v", body)
	}
	if forwarder.Hits.Load() != 0 {
		t.Fatalf("an unconfigured target dialed the proxy %d times", forwarder.Hits.Load())
	}
}

func TestProxyConnectivityDeadHTTPProxyOnHTTPSTargetIsNotAuthFailure(t *testing.T) {
	fixture := newConnectivityFixture(t)
	env := newEnvironment(t, func(cfg *config.Config) {
		connectivityConfig(fixture)(cfg)
		cfg.Sources["sehuatang"] = withBaseURL(cfg.Sources["sehuatang"], "https://sehuatang.example.test")
	})
	token := env.csrf(t)

	// A proxy that is not listening makes the HTTPS CONNECT fail with a
	// "proxyconnect tcp: ... connection refused" error, which must not be
	// reported as an authentication problem.
	status, body, _ := env.request(t, http.MethodPost, "/api/settings/proxy/connectivity", map[string]any{
		"target": "sehuatang",
		"draft": map[string]any{
			"enabled":         true,
			"url":             strings.TrimPrefix(fixture.closedURL, "http://"),
			"no_proxy":        []string{},
			"connect_timeout": "1s",
			"request_timeout": "2s",
			"sources":         map[string]any{},
		},
	}, token)
	if status != http.StatusBadRequest {
		// A bare host:port is not a valid proxy URL, so this proves validation runs.
		t.Fatalf("status=%d body=%#v", status, body)
	}

	status, body, _ = env.request(t, http.MethodPost, "/api/settings/proxy/connectivity", map[string]any{
		"target": "sehuatang",
		"draft": map[string]any{
			"enabled":         true,
			"url":             fixture.closedURL,
			"no_proxy":        []string{},
			"connect_timeout": "1s",
			"request_timeout": "2s",
			"sources":         map[string]any{},
		},
	}, token)
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	if body["status"] != "failed" {
		t.Fatalf("dead proxy should fail: %#v", body)
	}
	if body["via_proxy"] != true {
		t.Fatalf("dead proxy was not the selected route: %#v", body)
	}
	if body["message"] == "代理认证失败" {
		t.Fatalf("dead proxy misreported as an auth failure: %#v", body)
	}
	if body["message"] != "连接被拒绝" {
		t.Fatalf("message = %#v, want 连接被拒绝", body["message"])
	}
}

func TestProxyConnectivityCloudDrive2WithNoProxyBypassUsesTCP(t *testing.T) {
	fixture := newConnectivityFixture(t)
	forwarder := testproxy.New()
	defer forwarder.Close()
	env := newEnvironment(t, connectivityConfig(fixture))
	token := env.csrf(t)

	status, body, _ := env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"cd2_url": fixture.cd2Address,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("integration save status=%d body=%#v", status, body)
	}

	// cd2 is inherit by default. With the proxy on but its host in no_proxy, the
	// request is actually direct, so the gRPC port must still be probed by TCP
	// rather than with an HTTP/1.1 GET.
	cd2Host, _ := url.Parse(fixture.cd2Address)
	status, body, _ = env.request(t, http.MethodPost, "/api/settings/proxy/connectivity", map[string]any{
		"target": "clouddrive2",
		"draft": map[string]any{
			"enabled":         true,
			"url":             forwarder.URL,
			"no_proxy":        []string{cd2Host.Hostname()},
			"connect_timeout": "2s",
			"request_timeout": "3s",
			"sources": map[string]any{
				"clouddrive2": map[string]any{"mode": "inherit", "url": ""},
			},
		},
	}, token)
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	if body["via_proxy"] != false {
		t.Fatalf("no_proxy should bypass the proxy: %#v", body)
	}
	if body["status"] != "ok" {
		t.Fatalf("cd2 tcp probe failed: %#v", body)
	}
	if forwarder.Hits.Load() != 0 || forwarder.ConnectHits.Load() != 0 {
		t.Fatal("a no_proxy bypass must not touch the proxy")
	}
}
