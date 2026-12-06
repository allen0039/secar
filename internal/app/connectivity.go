package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/proxy"
)

// ErrUnknownConnectivityTarget is returned when a probe asks for a target the
// server catalog does not know. Callers translate it into a 400 invalid_target;
// the catalog itself is the SSRF boundary, because a target id is the only thing
// a client can choose — never a URL.
var ErrUnknownConnectivityTarget = errors.New("unknown connectivity target")

const (
	ConnectivityGroupBaseline = "baseline"
	ConnectivityGroupSources  = "sources"
	ConnectivityGroupServices = "services"

	ConnectivityStatusOK           = "ok"
	ConnectivityStatusReachable    = "reachable"
	ConnectivityStatusDegraded     = "degraded"
	ConnectivityStatusFailed       = "failed"
	ConnectivityStatusUnconfigured = "unconfigured"

	// connectivityBudget caps one probe so a dead route cannot hold the modal
	// open for the user's full request timeout.
	connectivityBudget = 8 * time.Second
	connectivityUA     = "mgbd/0.3 connectivity-probe"
)

// ConnectivityTarget is one probe destination. URL is deliberately unexported
// from JSON: the browser must never learn a credential-bearing business URL, so
// it only ever receives host names.
type ConnectivityTarget struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Group      string `json:"group"`
	SourceID   string `json:"source_id"`
	Configured bool   `json:"configured"`
	URL        string `json:"-"`
}

// ConnectivityResult is a single probe outcome. Status is one of ok, reachable,
// degraded, failed, unconfigured; reachable means the network path works but the
// site answered with an auth/challenge status.
type ConnectivityResult struct {
	Target     string `json:"target"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	SourceID   string `json:"source_id"`
	RouteMode  string `json:"route_mode"`
	ViaProxy   bool   `json:"via_proxy"`
	Status     string `json:"status"`
	HTTPStatus int    `json:"http_status,omitempty"`
	LatencyMS  int64  `json:"latency_ms"`
	Message    string `json:"message"`
}

// ConnectivityTargets returns the fixed, ordered probe catalog. Every address is
// resolved from live configuration so the dialog tests what SECAR actually uses,
// and Host is reduced to host:port so credentials never reach the browser.
func (a *App) ConnectivityTargets() []ConnectivityTarget {
	integrations := a.Integrations.Settings()
	effectiveEmby := a.EffectiveEmbySettings()
	embyVisible := !a.Config.Emby.EnabledSet || effectiveEmby.Enabled
	embyURL := ""
	if embyVisible {
		embyURL = firstNonEmptyURL(effectiveEmby.BaseURL, sourceBaseURL(a.Config, "emby"))
	}
	targets := []ConnectivityTarget{
		{
			ID: "google", Name: "Google（国际出口基准）", Group: ConnectivityGroupBaseline,
			SourceID: "global", URL: "https://www.google.com/generate_204",
		},
		{
			ID: "github", Name: "GitHub", Group: ConnectivityGroupBaseline,
			SourceID: "global", URL: "https://github.com",
		},
		{
			ID: "avfan", Name: "AVFan", Group: ConnectivityGroupSources, SourceID: "avfan",
			URL: firstNonEmptyURL(integrations.AVFanBaseURL, sourceBaseURL(a.Config, "avfan"), "https://avfan.com"),
		},
		{
			ID: "sehuatang", Name: "SeHuaTang", Group: ConnectivityGroupSources, SourceID: "sehuatang",
			URL: firstNonEmptyURL(integrations.SehuatangBaseURL, sourceBaseURL(a.Config, "sehuatang"), "https://sehuatang.net"),
		},
		{
			ID: "agaghhh", Name: "x1080 / AGAGHHH", Group: ConnectivityGroupSources, SourceID: "agaghhh",
			URL: sourceBaseURL(a.Config, "agaghhh"),
		},
		{
			ID: "javdb", Name: "JavDB 网页", Group: ConnectivityGroupSources, SourceID: "javdb",
			URL: firstNonEmptyURL(integrations.JavDBBaseURL, a.Config.JavDB.BaseURL, "https://javdb.com"),
		},
		{
			ID: "javdbapi", Name: "JavDB API", Group: ConnectivityGroupSources, SourceID: "javdbapi",
			URL: firstNonEmptyURL(integrations.JavDBAppBaseURL, a.Config.JavDB.AppBaseURL, "https://jdforrepam.com/api"),
		},
		{
			ID: "telegram", Name: "Telegram API", Group: ConnectivityGroupServices, SourceID: "telegram",
			URL: firstNonEmptyURL(a.Config.Telegram.BaseURL, "https://api.telegram.org"),
		},
		{
			ID: "qbittorrent", Name: "qBittorrent", Group: ConnectivityGroupServices, SourceID: "qbittorrent",
			URL: strings.TrimSpace(integrations.QBittorrentURL),
		},
		{
			ID: "clouddrive2", Name: "CloudDrive2", Group: ConnectivityGroupServices, SourceID: "clouddrive2",
			URL: strings.TrimSpace(integrations.CD2URL),
		},
		{
			ID: "emby", Name: "Emby 媒体库", Group: ConnectivityGroupServices, SourceID: "emby",
			// MGB_EMBY_URL / YAML land on Config.Emby.BaseURL, not on the sources
			// map; reading only the map left real deployments "未配置" forever.
			URL: embyURL,
		},
	}
	for index := range targets {
		target := &targets[index]
		host, ok := connectivityHost(target.URL)
		if !ok {
			target.Configured = false
			target.Host = ""
			target.URL = ""
			continue
		}
		target.Configured = true
		target.Host = host
	}
	if !embyVisible {
		targets = targets[:len(targets)-1]
	}
	return targets
}

// ProbeConnectivity measures one catalog target through the route the given
// settings would use. It never accepts a frontend URL, so it cannot be turned
// into an SSRF primitive, and every error string is redacted before it leaves
// this function.
func (a *App) ProbeConnectivity(ctx context.Context, settings proxy.Settings, targetID string) (ConnectivityResult, error) {
	target, ok := a.connectivityTarget(targetID)
	if !ok {
		return ConnectivityResult{}, ErrUnknownConnectivityTarget
	}
	result := ConnectivityResult{
		Target: target.ID, Name: target.Name, Host: target.Host, SourceID: target.SourceID,
	}

	transport, routeMode, viaProxy, release, err := a.connectivityRoute(settings, target)
	if err != nil {
		return ConnectivityResult{}, err
	}
	defer release()
	result.RouteMode = routeMode
	result.ViaProxy = viaProxy
	if !target.Configured {
		result.Status = ConnectivityStatusUnconfigured
		result.Message = "未配置"
		return result, nil
	}

	timeout := settings.RequestTimeout
	if timeout <= 0 || timeout > connectivityBudget {
		timeout = connectivityBudget
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	// CloudDrive2 speaks gRPC over h2c, so an HTTP/1.1 GET can be rejected with
	// "malformed HTTP response" even though the service is healthy. A bare TCP
	// dial is the honest liveness check — and it is also the right call when a
	// no_proxy entry bypasses the proxy, because transport.Proxy stays non-nil
	// there while the actual connection is direct.
	if isCloudDrive2Target(target) && (!viaProxy || transport.Proxy == nil) {
		if message := dialOnlyProbe(probeCtx, transport, target.URL); message != "" {
			result.LatencyMS = time.Since(start).Milliseconds()
			result.Status = ConnectivityStatusFailed
			result.Message = message
			return result, nil
		}
		result.LatencyMS = time.Since(start).Milliseconds()
		result.Status = ConnectivityStatusOK
		result.Message = "正常"
		return result, nil
	}

	status, elapsed, err := httpProbe(probeCtx, transport, target.URL)
	result.LatencyMS = elapsed.Milliseconds()
	if err != nil {
		result.Status = ConnectivityStatusFailed
		result.Message = connectivityErrorMessage(err)
		return result, nil
	}
	result.HTTPStatus = status
	switch {
	case status >= 200 && status < 400:
		result.Status = ConnectivityStatusOK
		result.Message = "正常"
	case status == http.StatusUnauthorized || status == http.StatusForbidden ||
		status == http.StatusNotFound || status == http.StatusMethodNotAllowed ||
		status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable:
		// The proxy chain demonstrably reached the site; only auth or a bot
		// challenge stood in the way, so this is not a network failure.
		result.Status = ConnectivityStatusReachable
		result.Message = fmt.Sprintf("可达（HTTP %d）", status)
	case status >= 500:
		result.Status = ConnectivityStatusDegraded
		result.Message = fmt.Sprintf("服务端异常（HTTP %d）", status)
	default:
		result.Status = ConnectivityStatusReachable
		result.Message = fmt.Sprintf("可达（HTTP %d）", status)
	}
	return result, nil
}

func (a *App) connectivityTarget(targetID string) (ConnectivityTarget, bool) {
	wanted := strings.TrimSpace(targetID)
	if wanted == "" {
		return ConnectivityTarget{}, false
	}
	for _, target := range a.ConnectivityTargets() {
		if target.ID == wanted {
			return target, true
		}
	}
	return ConnectivityTarget{}, false
}

// connectivityRoute resolves the transport for one target plus the routing facts
// the dialog displays. The returned release func frees the transport's pool.
func (a *App) connectivityRoute(settings proxy.Settings, target ConnectivityTarget) (
	*http.Transport, string, bool, func(), error,
) {
	if target.SourceID == "global" {
		rawProxy := ""
		if settings.Enabled {
			rawProxy = settings.URL
		}
		transport, err := proxy.BuildProbeTransport(rawProxy, settings.NoProxy, settings.ConnectTimeout)
		if err != nil {
			return nil, proxy.ModeInherit, false, func() {}, err
		}
		viaProxy, err := proxy.ShouldProxyURL(rawProxy, settings.NoProxy, target.URL)
		if err != nil {
			transport.CloseIdleConnections()
			return nil, proxy.ModeInherit, false, func() {}, err
		}
		return transport, proxy.ModeInherit, viaProxy, transport.CloseIdleConnections, nil
	}

	snapshot, err := a.ProxyManager.Registry().Build(settings, "connectivity-probe")
	if err != nil {
		return nil, "", false, func() {}, err
	}
	release := snapshot.CloseIdleConnections
	transport, routeMode, err := snapshot.TransportFor(target.SourceID)
	if err != nil {
		release()
		return nil, "", false, func() {}, err
	}
	// An unconfigured target has no URL to evaluate against no_proxy, and
	// ShouldProxyURL rejects an empty one. Reporting via_proxy=false here is what
	// keeps the endpoint at 200 unconfigured instead of 400 invalid_proxy_config.
	if !target.Configured || strings.TrimSpace(target.URL) == "" {
		return transport, routeMode, false, release, nil
	}
	source := snapshot.Settings.Sources[target.SourceID]
	rawProxy := ""
	switch routeMode {
	case proxy.ModeInherit:
		if settings.Enabled {
			rawProxy = settings.URL
		}
	case proxy.ModeCustom:
		rawProxy = source.URL
	}
	viaProxy, err := proxy.ShouldProxyURL(rawProxy, settings.NoProxy, target.URL)
	if err != nil {
		release()
		return nil, routeMode, false, func() {}, err
	}
	return transport, routeMode, viaProxy, release, nil
}

// isCloudDrive2Target keeps the gRPC special case in one place: the CD2 delivery
// source is the only backend that is not an HTTP/1.1 endpoint.
func isCloudDrive2Target(target ConnectivityTarget) bool {
	return target.SourceID == "clouddrive2"
}

func httpProbe(ctx context.Context, transport *http.Transport, rawURL string) (int, time.Duration, error) {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, time.Since(start), err
	}
	req.Header.Set("User-Agent", connectivityUA)
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many probe redirects")
			}
			return nil
		},
	}
	response, err := client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		return 0, elapsed, err
	}
	defer response.Body.Close()
	// Drain a bounded slice so the connection can be reused; the body itself is
	// never surfaced, it only proves the endpoint answered.
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	return response.StatusCode, elapsed, nil
}

// dialOnlyProbe returns "" on success or a Chinese failure message. It is used
// for non-HTTP/1.1 services so a protocol mismatch is not reported as downtime.
func dialOnlyProbe(ctx context.Context, transport *http.Transport, rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return "地址无效"
	}
	port := parsed.Port()
	if port == "" {
		if strings.EqualFold(parsed.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	dial := transport.DialContext
	if dial == nil {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		dial = dialer.DialContext
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(parsed.Hostname(), port))
	if err != nil {
		return connectivityErrorMessage(err)
	}
	_ = conn.Close()
	return ""
}

// connectivityErrorMessage maps a transport error onto a short Chinese cause.
// proxy.RedactText runs first so a proxy URL embedded in a dial error cannot leak
// the account or password that produced it.
func connectivityErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "连接超时"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "连接超时"
	}
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return "TLS 握手失败"
	}
	text := strings.ToLower(proxy.RedactText(err.Error()))
	switch {
	// Never key authentication off "proxyconnect": the standard library prefixes
	// every CONNECT failure with it, including a proxy that is simply not running.
	// Only a real 407 / auth challenge means the credential was rejected; every
	// other cause must fall through to its own more specific diagnosis. Match the
	// status token, not a bare "407", so a connection-refused port such as
	// :40773 is not misdiagnosed as a proxy authentication failure.
	case strings.Contains(text, "407 ") || strings.Contains(text, "proxy authentication"):
		return "代理认证失败"
	case strings.Contains(text, "timeout") || strings.Contains(text, "timed out"):
		return "连接超时"
	case strings.Contains(text, "connection refused"):
		return "连接被拒绝"
	case strings.Contains(text, "no such host") || strings.Contains(text, "lookup "):
		return "DNS 解析失败"
	case strings.Contains(text, "tls:") || strings.Contains(text, "x509:") ||
		strings.Contains(text, "certificate"):
		return "TLS 握手失败"
	case strings.Contains(text, "eof") || strings.Contains(text, "connection reset"):
		return "连接被重置"
	}
	return "连接失败"
}

// connectivityHost reduces a URL to host:port. It is the only URL-derived value
// handed to the browser, which is why userinfo, path and query are dropped here.
func connectivityHost(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return "", false
	}
	return parsed.Host, true
}

func sourceBaseURL(cfg config.Config, name string) string {
	if source, ok := cfg.Sources[name]; ok {
		return strings.TrimSpace(source.BaseURL)
	}
	return ""
}

func firstNonEmptyURL(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
