package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/integrations"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store/storetest"
)

// setProbeBaseURL points the AVFan probe target at a local listener. It goes
// through the integrations manager because that value wins over the config
// default, and a test that only rewrote the config would silently probe the
// real site.
func setProbeBaseURL(t *testing.T, application *App, baseURL string) {
	t.Helper()
	if _, err := application.Integrations.Update(context.Background(), integrations.Update{
		AVFanBaseURL: baseURL,
	}); err != nil {
		t.Fatal(err)
	}
}

func connectivityTestApp(t *testing.T) *App {
	t.Helper()
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Database.URL = storetest.DSN(t)
	cfg.Proxy.Enabled = false
	cfg.Proxy.DefaultURL = ""
	cfg.Proxy.NoProxy = nil
	application, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	if err := application.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return application
}

func TestConnectivityTargetsCatalogIsOrderedAndRedacted(t *testing.T) {
	application := connectivityTestApp(t)
	targets := application.ConnectivityTargets()
	want := []string{
		"google", "github", "avfan", "sehuatang", "agaghhh", "javdb",
		"javdbapi", "telegram", "qbittorrent", "clouddrive2", "emby",
	}
	if len(targets) != len(want) {
		t.Fatalf("targets = %d, want %d", len(targets), len(want))
	}
	for index, id := range want {
		if targets[index].ID != id {
			t.Fatalf("target[%d] = %q, want %q", index, targets[index].ID, id)
		}
	}
	for _, target := range targets {
		if strings.Contains(target.Host, "://") || strings.Contains(target.Host, "@") {
			t.Fatalf("target %q exposes a URL or credential in Host: %q", target.ID, target.Host)
		}
		if target.Configured && target.Host == "" {
			t.Fatalf("configured target %q has no host", target.ID)
		}
	}
	if !targets[0].Configured || targets[0].Group != ConnectivityGroupBaseline {
		t.Fatalf("google baseline = %#v", targets[0])
	}
	// qBittorrent and CloudDrive2 start unconfigured; the catalog still lists them
	// so the dialog can render a grey "未配置" row instead of hiding them.
	for _, target := range targets {
		if target.ID == "qbittorrent" || target.ID == "clouddrive2" {
			if target.Configured {
				t.Fatalf("%q should be unconfigured by default: %#v", target.ID, target)
			}
			if target.Host != "" || target.URL != "" {
				t.Fatalf("%q leaks an address while unconfigured: %#v", target.ID, target)
			}
		}
	}
}

func TestConnectivityTargetsStripCredentialsFromHost(t *testing.T) {
	application := connectivityTestApp(t)
	base, err := url.Parse("http://internal-user:avfan-pass@internal.example:8081/deep/path?token=abc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := application.Integrations.Update(context.Background(), integrations.Update{
		AVFanBaseURL: base.String(),
	}); err != nil {
		t.Fatal(err)
	}

	for _, target := range application.ConnectivityTargets() {
		if target.ID != "avfan" {
			continue
		}
		if target.Host != "internal.example:8081" {
			t.Fatalf("avfan host = %q", target.Host)
		}
		// The credential-bearing URL stays server-side; only the host is exposed.
		if !strings.Contains(target.URL, "internal-user") {
			t.Fatalf("server-side URL should keep the configured address: %q", target.URL)
		}
		return
	}
	t.Fatal("avfan target missing")
}

func TestProbeConnectivityRejectsUnknownTargetBeforeDialing(t *testing.T) {
	application := connectivityTestApp(t)
	_, err := application.ProbeConnectivity(context.Background(), application.ProxyManager.Settings(), "https://evil.example/ssrf")
	if !errors.Is(err, ErrUnknownConnectivityTarget) {
		t.Fatalf("err = %v, want ErrUnknownConnectivityTarget", err)
	}
}

func TestProbeConnectivityClassifiesHTTPStatuses(t *testing.T) {
	application := connectivityTestApp(t)
	cases := []struct {
		name       string
		status     int
		wantStatus string
		wantMsg    string
	}{
		{name: "2xx", status: http.StatusNoContent, wantStatus: ConnectivityStatusOK, wantMsg: "正常"},
		{name: "3xx", status: http.StatusMovedPermanently, wantStatus: ConnectivityStatusOK, wantMsg: "正常"},
		{name: "401", status: http.StatusUnauthorized, wantStatus: ConnectivityStatusReachable, wantMsg: "可达（HTTP 401）"},
		{name: "403", status: http.StatusForbidden, wantStatus: ConnectivityStatusReachable, wantMsg: "可达（HTTP 403）"},
		{name: "429", status: http.StatusTooManyRequests, wantStatus: ConnectivityStatusReachable, wantMsg: "可达（HTTP 429）"},
		{name: "502", status: http.StatusBadGateway, wantStatus: ConnectivityStatusDegraded, wantMsg: "服务端异常（HTTP 502）"},
		{name: "418", status: http.StatusTeapot, wantStatus: ConnectivityStatusReachable, wantMsg: "可达（HTTP 418）"},
	}
	for _, tc := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// A 3xx redirect has to land somewhere that answers, otherwise the
			// probe would follow it in circles and report a transport failure.
			if tc.status == http.StatusMovedPermanently && r.URL.Path != "/moved" {
				w.Header().Set("Location", "/moved")
				w.WriteHeader(http.StatusMovedPermanently)
				return
			}
			if tc.status == http.StatusMovedPermanently {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.WriteHeader(tc.status)
		}))
		setProbeBaseURL(t, application, server.URL)
		result, err := application.ProbeConnectivity(context.Background(), application.ProxyManager.Settings(), "avfan")
		server.Close()
		if err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if result.Status != tc.wantStatus || result.Message != tc.wantMsg {
			t.Fatalf("%s: status=%q message=%q", tc.name, result.Status, result.Message)
		}
		if result.Target != "avfan" || result.SourceID != "avfan" {
			t.Fatalf("%s: result = %#v", tc.name, result)
		}
	}
}

func TestProbeConnectivityReportsConnectionRefused(t *testing.T) {
	application := connectivityTestApp(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	setProbeBaseURL(t, application, "http://"+address)

	result, err := application.ProbeConnectivity(context.Background(), application.ProxyManager.Settings(), "avfan")
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != ConnectivityStatusFailed || result.Message != "连接被拒绝" {
		t.Fatalf("result = %#v", result)
	}
}

func TestProbeConnectivityUnconfiguredTargetKeepsRouteMode(t *testing.T) {
	application := connectivityTestApp(t)
	result, err := application.ProbeConnectivity(context.Background(), application.ProxyManager.Settings(), "qbittorrent")
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != ConnectivityStatusUnconfigured || result.Message != "未配置" {
		t.Fatalf("result = %#v", result)
	}
	if result.RouteMode != proxy.ModeDirect || result.ViaProxy {
		t.Fatalf("unconfigured route = %#v", result)
	}
}

func TestConnectivityErrorMessageIsChineseAndRedacted(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "deadline", err: context.DeadlineExceeded, want: "连接超时"},
		{name: "refused", err: errors.New("dial tcp 127.0.0.1:9: connect: connection refused"), want: "连接被拒绝"},
		{name: "refused port containing 407", err: errors.New("dial tcp 127.0.0.1:40773: connect: connection refused"), want: "连接被拒绝"},
		{name: "dns", err: errors.New("dial tcp: lookup nowhere.invalid: no such host"), want: "DNS 解析失败"},
		{name: "tls", err: errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority"), want: "TLS 握手失败"},
		{name: "reset", err: errors.New("read tcp: connection reset by peer"), want: "连接被重置"},
		{name: "proxy auth", err: errors.New("proxyconnect tcp: 407 Proxy Authentication Required"), want: "代理认证失败"},
		{name: "unknown", err: errors.New("something odd happened"), want: "连接失败"},
	}
	for _, tc := range cases {
		if got := connectivityErrorMessage(tc.err); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	leaked := connectivityErrorMessage(errors.New("dial http://probe-user:avfan-pass@proxy.example:8080: connection refused"))
	if strings.Contains(leaked, "probe-user") || strings.Contains(leaked, "://") {
		t.Fatalf("error message leaked proxy details: %q", leaked)
	}
}

func TestConnectivityTargetsReadEmbyBaseURL(t *testing.T) {
	application := connectivityTestApp(t)
	// MGB_EMBY_URL and the YAML key both land on Config.Emby.BaseURL; reading only
	// the sources map left Emby permanently "未配置" in real deployments.
	application.Config.Emby.BaseURL = "https://emby.example.test:8096"

	var found bool
	for _, target := range application.ConnectivityTargets() {
		if target.ID != "emby" {
			continue
		}
		found = true
		if !target.Configured {
			t.Fatal("emby target must be configured when Config.Emby.BaseURL is set")
		}
		if target.Host != "emby.example.test:8096" {
			t.Fatalf("emby host = %q", target.Host)
		}
	}
	if !found {
		t.Fatal("emby target missing")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	application.Config.Emby.BaseURL = server.URL
	result, err := application.ProbeConnectivity(context.Background(), application.ProxyManager.Settings(), "emby")
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != ConnectivityStatusReachable || result.Message != "可达（HTTP 401）" {
		t.Fatalf("emby probe = %#v", result)
	}
}

func TestProbeConnectivityUnconfiguredSourceWithProxyEnabled(t *testing.T) {
	application := connectivityTestApp(t)
	// agaghhh has no base URL by default, and inherit would resolve to the global
	// proxy. Evaluating no_proxy against an empty URL used to fail the whole probe
	// with 400 invalid_proxy_config instead of reporting "未配置".
	settings := application.ProxyManager.Settings()
	settings.Enabled = true
	settings.URL = "http://127.0.0.1:7890"
	settings.ConnectTimeout = 2 * time.Second
	settings.RequestTimeout = 3 * time.Second

	result, err := application.ProbeConnectivity(context.Background(), settings, "agaghhh")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Status != ConnectivityStatusUnconfigured {
		t.Fatalf("status = %q", result.Status)
	}
	if result.ViaProxy {
		t.Fatal("an unconfigured target cannot report via_proxy")
	}
	if result.RouteMode != proxy.ModeInherit {
		t.Fatalf("route_mode = %q, want inherit", result.RouteMode)
	}
}

func TestConnectivityErrorMessageKeepsProxyconnectCause(t *testing.T) {
	// The standard library prefixes every CONNECT failure with "proxyconnect",
	// including a proxy that is simply not listening, so it must not be read as an
	// authentication failure.
	cases := []struct {
		name string
		text string
		want string
	}{
		{
			name: "dead http proxy on an https target",
			text: `Get "https://github.com": proxyconnect tcp: dial tcp 192.168.50.3:7890: connect: connection refused`,
			want: "连接被拒绝",
		},
		{
			name: "proxy host does not resolve",
			text: `Get "https://github.com": proxyconnect tcp: dial tcp: lookup nowhere.invalid: no such host`,
			want: "DNS 解析失败",
		},
		{
			name: "proxy connect times out",
			text: `Get "https://github.com": proxyconnect tcp: dial tcp 192.168.50.3:7890: i/o timeout`,
			want: "连接超时",
		},
		{
			name: "real auth challenge",
			text: `Get "https://github.com": proxyconnect tcp: 407 Proxy Authentication Required`,
			want: "代理认证失败",
		},
	}
	for _, tc := range cases {
		if got := connectivityErrorMessage(errors.New(tc.text)); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
