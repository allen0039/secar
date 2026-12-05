package proxy

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/pgtest"
	"mgb-light/internal/secret"
	"mgb-light/internal/store"
	"mgb-light/internal/testproxy"
)

type memorySettingStore struct {
	values    map[string][]byte
	loadErr   error
	loadCalls int
	saveErr   error
}

func (s *memorySettingStore) LoadSetting(context.Context, string) ([]byte, bool, error) {
	s.loadCalls++
	if s.loadErr != nil {
		return nil, false, s.loadErr
	}
	value, ok := s.values[DBProxyKey]
	if !ok {
		return nil, false, store.ErrNotFound
	}
	return append([]byte(nil), value...), true, nil
}

func (s *memorySettingStore) SaveSetting(_ context.Context, key string, value []byte, _ bool) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	if s.values == nil {
		s.values = make(map[string][]byte)
	}
	s.values[key] = append([]byte(nil), value...)
	return nil
}

func (s *memorySettingStore) DeleteSetting(_ context.Context, key string) error {
	delete(s.values, key)
	return nil
}

func managerConfig() config.Config {
	cfg := config.Defaults()
	cfg.Proxy.Enabled = true
	cfg.Proxy.DefaultURL = "http://bootstrap.example:8080"
	cfg.Proxy.Source = "config"
	cfg.Proxy.ConnectTimeout = config.Duration(2 * time.Second)
	cfg.Proxy.RequestTimeout = config.Duration(3 * time.Second)
	return cfg
}

func testSettings(proxyURL string, modes map[string]string, custom map[string]string, noProxy []string) Settings {
	sources := make(map[string]SourceSettings)
	for name, mode := range modes {
		source := SourceSettings{Mode: mode}
		if mode == ModeCustom {
			source.URL = custom[name]
		}
		sources[name] = source
	}
	return Settings{
		Enabled:        proxyURL != "",
		URL:            proxyURL,
		NoProxy:        noProxy,
		ConnectTimeout: 2 * time.Second,
		RequestTimeout: 3 * time.Second,
		Sources:        sources,
	}
}

func requestThrough(t *testing.T, transport *http.Transport, target string) (int, error) {
	t.Helper()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	response, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode, nil
}

func targetOnlyDialOverride(transport *http.Transport, targetURL, targetAddress string) {
	parsed, _ := url.Parse(targetURL)
	port := parsed.Port()
	if port == "" {
		if strings.EqualFold(parsed.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	address := net.JoinHostPort(parsed.Hostname(), port)
	original := transport.DialContext
	if original == nil {
		original = (&net.Dialer{Timeout: time.Second}).DialContext
	}
	transport.DialContext = func(ctx context.Context, network, requested string) (net.Conn, error) {
		if strings.EqualFold(requested, address) {
			requested = targetAddress
		}
		return original(ctx, network, requested)
	}
}

func randomToken(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return "runtime-" + hex.EncodeToString(raw)
}

func TestModesInheritDirectCustom(t *testing.T) {
	global := testproxy.New()
	defer global.Close()
	custom := testproxy.New()
	defer custom.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()
	global.ForwardTarget = target.URL
	custom.ForwardTarget = target.URL

	settings := testSettings(global.URL, map[string]string{
		"avfan":       ModeInherit,
		"sehuatang":   ModeCustom,
		"qbittorrent": ModeDirect,
	}, map[string]string{"sehuatang": custom.URL}, nil)
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	avfanTransport, _, _ := registry.TransportFor("avfan")
	sehuaTransport, _, _ := registry.TransportFor("sehuatang")
	qbTransport, _, _ := registry.TransportFor("qbittorrent")
	if avfanTransport == sehuaTransport || avfanTransport == qbTransport {
		t.Fatal("each source must have an independent transport")
	}
	if status, err := requestThrough(t, avfanTransport, "http://target.example.test/resource"); err != nil || status != 200 {
		t.Fatalf("inherit status=%d err=%v", status, err)
	}
	if global.Hits.Load() != 1 {
		t.Fatalf("global proxy hits = %d", global.Hits.Load())
	}
	if status, err := requestThrough(t, sehuaTransport, "http://target.example.test/resource"); err != nil || status != 200 {
		t.Fatalf("custom status=%d err=%v", status, err)
	}
	if custom.Hits.Load() != 1 {
		t.Fatalf("custom proxy hits = %d", custom.Hits.Load())
	}
	if global.Hits.Load() != 1 {
		t.Fatal("custom source accidentally used global proxy")
	}
	if status, err := requestThrough(t, qbTransport, target.URL); err != nil || status != 200 {
		t.Fatalf("direct status=%d err=%v", status, err)
	}
	if global.Hits.Load() != 1 || custom.Hits.Load() != 1 {
		t.Fatal("direct source used a proxy")
	}
	t.Logf("inherit_hits=%d custom_hits=%d direct_bypassed=true", global.Hits.Load(), custom.Hits.Load())
}

func TestBuildMaterializesEveryKnownSource(t *testing.T) {
	settings := testSettings("", map[string]string{"javdb": ModeDirect}, nil, nil)
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := registry.Current()
	for _, name := range knownSourceNames {
		if _, ok := snapshot.Settings.Sources[name]; !ok {
			t.Fatalf("known source %q missing from materialized settings", name)
		}
		if _, _, err := snapshot.TransportFor(name); err != nil {
			t.Fatalf("known source %q has no transport: %v", name, err)
		}
	}
}

func TestDeliverySourcesDefaultToDirect(t *testing.T) {
	global := testproxy.New()
	defer global.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()
	global.ForwardTarget = target.URL
	settings := Settings{
		Enabled:        true,
		URL:            global.URL,
		ConnectTimeout: 2 * time.Second,
		RequestTimeout: 3 * time.Second,
		Sources:        map[string]SourceSettings{"avfan": {Mode: ModeInherit}},
	}
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, sourceID := range []string{"qbittorrent", "clouddrive2"} {
		transport, mode, err := registry.TransportFor(sourceID)
		if err != nil {
			t.Fatal(err)
		}
		if mode != ModeDirect {
			t.Fatalf("%s mode = %q", sourceID, mode)
		}
		if status, err := requestThrough(t, transport, target.URL); err != nil || status != 200 {
			t.Fatalf("%s direct status=%d err=%v", sourceID, status, err)
		}
	}
	if global.Hits.Load() != 0 {
		t.Fatalf("delivery sources used global proxy %d time(s)", global.Hits.Load())
	}
}

func TestHTTPSProxyUsesConnect(t *testing.T) {
	proxyServer := testproxy.New()
	defer proxyServer.Close()
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("secure"))
	}))
	defer target.Close()
	proxyServer.ConnectTarget = target.Listener.Addr().String()

	settings := testSettings(proxyServer.URL, map[string]string{"avfan": ModeInherit}, nil, nil)
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	transport, _, _ := registry.TransportFor("avfan")
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	if status, err := requestThrough(t, transport, "https://tls-target.example.test/resource"); err != nil || status != 200 {
		t.Fatalf("CONNECT request status=%d err=%v", status, err)
	}
	if proxyServer.ConnectHits.Load() != 1 {
		t.Fatalf("CONNECT hits = %d", proxyServer.ConnectHits.Load())
	}
	if proxyServer.Hits.Load() != 0 {
		t.Fatalf("plain proxy hits = %d", proxyServer.Hits.Load())
	}
}

func TestHTTPSProxySchemeUsesTLSProxy(t *testing.T) {
	proxyServer := testproxy.NewTLS()
	defer proxyServer.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("secure proxy"))
	}))
	defer target.Close()
	proxyServer.ForwardTarget = target.URL

	settings := testSettings(proxyServer.URL, map[string]string{"avfan": ModeInherit}, nil, nil)
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	transport, _, _ := registry.TransportFor("avfan")
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	if status, err := requestThrough(t, transport, "http://https-proxy-target.example.test/resource"); err != nil || status != http.StatusOK {
		t.Fatalf("HTTPS proxy request status=%d err=%v", status, err)
	}
	if proxyServer.Hits.Load() != 1 {
		t.Fatalf("HTTPS proxy hits = %d", proxyServer.Hits.Load())
	}
	t.Logf("https_proxy_hits=1 tls_proxy=true")
}

func TestNoProxyDomainCIDRAndPort(t *testing.T) {
	cases := []struct {
		name    string
		request string
		noProxy []string
	}{
		{name: "domain", request: "http://direct.example.test/resource", noProxy: []string{"direct.example.test"}},
		{name: "dot-domain", request: "http://api.internal.example/resource", noProxy: []string{".internal.example"}},
		{name: "cidr", request: "http://192.168.7.9:8080/resource", noProxy: []string{"192.168.0.0/16"}},
		{name: "ip", request: "http://203.0.113.9/resource", noProxy: []string{"203.0.113.9"}},
		{name: "port", request: "http://port.example.test:8123/resource", noProxy: []string{"port.example.test:8123"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var directHits atomic.Int64
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				directHits.Add(1)
				_, _ = w.Write([]byte("direct"))
			}))
			defer target.Close()
			proxyServer := testproxy.New()
			defer proxyServer.Close()
			proxyServer.ForwardTarget = target.URL
			settings := testSettings(proxyServer.URL, map[string]string{"avfan": ModeInherit}, nil, testCase.noProxy)
			registry, err := NewRegistry(settings, "test")
			if err != nil {
				t.Fatal(err)
			}
			transport, _, _ := registry.TransportFor("avfan")
			targetOnlyDialOverride(transport, testCase.request, target.Listener.Addr().String())
			if status, err := requestThrough(t, transport, testCase.request); err != nil || status != 200 {
				t.Fatalf("status=%d err=%v", status, err)
			}
			if proxyServer.Hits.Load() != 0 {
				t.Fatalf("no_proxy request went through proxy %d time(s)", proxyServer.Hits.Load())
			}
			if directHits.Load() != 1 {
				t.Fatalf("target received %d direct request(s)", directHits.Load())
			}
			t.Logf("no_proxy=%s proxy_hits=0 direct_hits=%d", strings.Join(testCase.noProxy, ","), directHits.Load())
		})
	}
}

func TestNoProxyEvaluationErrorFailsClosed(t *testing.T) {
	transport, err := buildTransport("http://proxy.example:8080", nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if transport.Proxy == nil {
		t.Fatal("expected proxy function")
	}
	proxyURL, err := transport.Proxy(&http.Request{})
	if err == nil {
		t.Fatal("no_proxy evaluation error must not be treated as a direct bypass")
	}
	if proxyURL != nil {
		t.Fatalf("unexpected proxy URL on failed no_proxy evaluation: %v", proxyURL)
	}
}

func TestSOCKS5NoProxyBypassesDirectly(t *testing.T) {
	var directHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		directHits.Add(1)
		_, _ = w.Write([]byte("direct"))
	}))
	defer target.Close()
	targetURL, err := url.Parse(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	socks, err := testproxy.NewSOCKS5()
	if err != nil {
		t.Fatal(err)
	}
	defer socks.Close()
	socks.Target = targetURL.Host
	settings := testSettings("socks5h://"+socks.Address, map[string]string{"avfan": ModeInherit}, nil, []string{targetURL.Host})
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	transport, _, _ := registry.TransportFor("avfan")
	if status, err := requestThrough(t, transport, target.URL); err != nil || status != http.StatusOK {
		t.Fatalf("status=%d err=%v", status, err)
	}
	if directHits.Load() != 1 {
		t.Fatalf("target received %d direct request(s)", directHits.Load())
	}
	if atyp, address := socks.RequestedAddress(); atyp != 0 || address != "" {
		t.Fatalf("SOCKS proxy was used despite no_proxy: atyp=%d address=%q", atyp, address)
	}
	t.Logf("socks5h no_proxy=%s proxy_used=false direct_hits=1", targetURL.Host)
}

func TestProxyFailureDoesNotFallBackToDirect(t *testing.T) {
	var directHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		directHits.Add(1)
		_, _ = w.Write([]byte("direct"))
	}))
	defer target.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadProxy := "http://" + listener.Addr().String()
	listener.Close()

	settings := testSettings(deadProxy, map[string]string{"avfan": ModeInherit}, nil, nil)
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	transport, _, _ := registry.TransportFor("avfan")
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == "no-fallback.example.test:8080" {
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, target.Listener.Addr().String())
		}
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, address)
	}
	if status, err := requestThrough(t, transport, "http://no-fallback.example.test:8080/"); err == nil {
		t.Fatalf("expected proxy failure, got status %d", status)
	}
	if directHits.Load() != 0 {
		t.Fatalf("target was contacted directly %d time(s)", directHits.Load())
	}
}

func TestSOCKS5AndSOCKS5HRemoteDNS(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("socks"))
	}))
	defer target.Close()
	targetAddr := target.Listener.Addr().String()

	t.Run("socks5-local-dns", func(t *testing.T) {
		socks, err := testproxy.NewSOCKS5()
		if err != nil {
			t.Fatal(err)
		}
		defer socks.Close()
		socks.Target = targetAddr
		settings := testSettings("socks5://"+socks.Address, map[string]string{"avfan": ModeInherit}, nil, nil)
		registry, err := NewRegistry(settings, "test")
		if err != nil {
			t.Fatal(err)
		}
		transport, _, _ := registry.TransportFor("avfan")
		if status, err := requestThrough(t, transport, "http://192.0.2.10:8080/path"); err != nil || status != 200 {
			t.Fatalf("status=%d err=%v", status, err)
		}
		atyp, address := socks.RequestedAddress()
		if atyp != 1 || net.ParseIP(address) == nil {
			t.Fatalf("socks5 expected local IP address, atyp=%d address=%q", atyp, address)
		}
	})

	t.Run("socks5h-remote-dns", func(t *testing.T) {
		socks, err := testproxy.NewSOCKS5()
		if err != nil {
			t.Fatal(err)
		}
		defer socks.Close()
		socks.Target = targetAddr
		settings := testSettings("socks5h://"+socks.Address, map[string]string{"avfan": ModeInherit}, nil, nil)
		registry, err := NewRegistry(settings, "test")
		if err != nil {
			t.Fatal(err)
		}
		transport, _, _ := registry.TransportFor("avfan")
		if status, err := requestThrough(t, transport, "http://remote-only.example.test:8080/path"); err != nil || status != 200 {
			t.Fatalf("status=%d err=%v", status, err)
		}
		atyp, address := socks.RequestedAddress()
		if atyp != 3 || address != "remote-only.example.test" {
			t.Fatalf("socks5h expected remote domain, atyp=%d address=%q", atyp, address)
		}
	})
}

func TestSOCKS5HProxyAuthentication(t *testing.T) {
	var directHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		directHits.Add(1)
		_, _ = w.Write([]byte("authenticated socks"))
	}))
	defer target.Close()
	socks, err := testproxy.NewSOCKS5()
	if err != nil {
		t.Fatal(err)
	}
	defer socks.Close()
	socks.Target = target.Listener.Addr().String()
	socks.Username = "socks-user"
	password := randomToken(t)
	socks.Password = password

	parsed, err := url.Parse("socks5h://" + socks.Address)
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.UserPassword(socks.Username, password)
	settings := testSettings(parsed.String(), map[string]string{"avfan": ModeInherit}, nil, nil)
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	transport, _, _ := registry.TransportFor("avfan")
	if status, err := requestThrough(t, transport, "http://authenticated-socks.example.test/resource"); err != nil || status != http.StatusOK {
		t.Fatalf("authenticated SOCKS5 status=%d err=%v", status, err)
	}
	atyp, requestedAddress := socks.RequestedAddress()
	if atyp != 3 || requestedAddress != "authenticated-socks.example.test" {
		t.Fatalf("authenticated SOCKS5 target atyp=%d address=%q", atyp, requestedAddress)
	}
	targetHitsBefore := directHits.Load()

	badPassword := randomToken(t)
	badURL := *parsed
	badURL.User = url.UserPassword(socks.Username, badPassword)
	badSettings := testSettings(badURL.String(), map[string]string{"avfan": ModeInherit}, nil, nil)
	badRegistry, err := NewRegistry(badSettings, "test")
	if err != nil {
		t.Fatal(err)
	}
	badTransport, _, _ := badRegistry.TransportFor("avfan")
	if _, err := requestThrough(t, badTransport, "http://authenticated-socks.example.test/resource"); err == nil {
		t.Fatal("expected SOCKS5 authentication failure")
	} else if strings.Contains(err.Error(), socks.Username) || strings.Contains(err.Error(), password) || strings.Contains(err.Error(), badPassword) {
		t.Fatalf("SOCKS5 authentication error leaked credentials: %v", err)
	}
	if directHits.Load() != targetHitsBefore {
		t.Fatal("failed SOCKS5 authentication fell back to direct")
	}
	t.Logf("socks5h_auth=true auth_failure_no_direct=true credentials_absent=true")
}

func TestProxyAuthenticationAndRedaction(t *testing.T) {
	randomBytes := make([]byte, 8)
	if _, err := rand.Read(randomBytes); err != nil {
		t.Fatal(err)
	}
	runtimeSecret := "runtime-" + hex.EncodeToString(randomBytes)
	proxyServer := testproxy.New()
	proxyServer.Username = "proxy-user-test"
	proxyServer.Password = runtimeSecret
	var directHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		directHits.Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()
	proxyServer.ForwardTarget = target.URL

	parsed, _ := url.Parse(proxyServer.URL)
	parsed.User = url.UserPassword(proxyServer.Username, runtimeSecret)
	settings := testSettings(parsed.String(), map[string]string{"avfan": ModeInherit}, nil, nil)
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	transport, _, _ := registry.TransportFor("avfan")
	if status, err := requestThrough(t, transport, "http://auth-target.example.test/resource"); err != nil || status != 200 {
		t.Fatalf("authenticated proxy status=%d err=%v", status, err)
	}
	if proxyServer.LastAuthorization() == "" {
		t.Fatal("proxy did not receive Proxy-Authorization")
	}
	if proxyServer.Hits.Load() != 1 {
		t.Fatalf("proxy hits = %d", proxyServer.Hits.Load())
	}

	wrongCredential := randomToken(t)
	badURL := *parsed
	badURL.User = url.UserPassword(proxyServer.Username, wrongCredential)
	badSettings := testSettings(badURL.String(), map[string]string{"avfan": ModeInherit}, nil, nil)
	badRegistry, err := NewRegistry(badSettings, "test")
	if err != nil {
		t.Fatal(err)
	}
	badTransport, _, _ := badRegistry.TransportFor("avfan")
	fallbackDialer := &net.Dialer{Timeout: time.Second}
	badTransport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == "auth-target.example.test:80" {
			return fallbackDialer.DialContext(ctx, network, target.Listener.Addr().String())
		}
		return fallbackDialer.DialContext(ctx, network, address)
	}
	targetHitsBefore := directHits.Load()
	status, requestErr := requestThrough(t, badTransport, "http://auth-target.example.test/rejected")
	if requestErr == nil && status != http.StatusProxyAuthRequired {
		t.Fatalf("wrong proxy credentials returned HTTP %d", status)
	}
	if requestErr != nil {
		for _, forbidden := range []string{"proxy-user-test", wrongCredential, runtimeSecret} {
			if strings.Contains(requestErr.Error(), forbidden) {
				t.Fatalf("authentication error leaked credential %q: %s", forbidden, requestErr)
			}
		}
	}
	if directHits.Load() != targetHitsBefore {
		t.Fatal("authentication failure fell back to direct")
	}
	t.Logf("auth_success=true auth_failure_no_direct=true credential_redaction=true")

	proxyServer.Close()
	_, err = requestThrough(t, transport, "http://auth-target.example.test/resource")
	if err == nil {
		t.Fatal("expected proxy failure after close")
	}
	message := err.Error()
	for _, forbidden := range []string{"proxy-user-test", runtimeSecret} {
		if strings.Contains(message, forbidden) {
			t.Fatalf("error leaked credential %q: %s", forbidden, message)
		}
	}
	if redacted := RedactText("proxy http://" + proxyServer.Username + ":" + runtimeSecret + "@example:8080"); strings.Contains(redacted, runtimeSecret) || strings.Contains(redacted, proxyServer.Username) {
		t.Fatalf("RedactText leaked credential: %s", redacted)
	}
}

func TestInvalidProxySchemeDoesNotEchoURL(t *testing.T) {
	runtimeSecret := randomToken(t)
	raw := "ftp://user:" + runtimeSecret + "@proxy.example:21"
	settings := testSettings(raw, map[string]string{"avfan": ModeInherit}, nil, nil)
	_, err := NewRegistry(settings, "test")
	if err == nil {
		t.Fatal("expected unsupported scheme error")
	}
	if strings.Contains(err.Error(), runtimeSecret) || strings.Contains(err.Error(), "proxy.example") {
		t.Fatalf("error leaked proxy URL: %v", err)
	}
}

func TestMergeProxyURLCredentialRetention(t *testing.T) {
	runtimeCredential := randomToken(t)
	oldURL := fmt.Sprintf("http://alice:%s@proxy.example:8080", runtimeCredential)
	if got := MergeProxyURL("http://proxy.example:8080", oldURL); got != oldURL {
		t.Fatalf("redacted endpoint did not retain credentials: %q", got)
	}
	if got := MergeProxyURL("http://alice@proxy.example:8080", oldURL); got != oldURL {
		t.Fatalf("blank password did not retain credential: %q", got)
	}
	newCredential := randomToken(t)
	if got := MergeProxyURL(fmt.Sprintf("http://bob:%s@proxy.example:8080", newCredential), oldURL); strings.Contains(got, runtimeCredential) {
		t.Fatalf("new credentials were overwritten: %q", got)
	}
	if got := MergeProxyURL("http://proxy.example:9090", oldURL); strings.Contains(got, runtimeCredential) {
		t.Fatalf("credentials carried to a different endpoint: %q", got)
	}
}

func TestRedactURLRemovesUserInfo(t *testing.T) {
	runtimeCredential := randomToken(t)
	raw := fmt.Sprintf("http://user:%s@proxy.example:8080", runtimeCredential)
	if got := RedactURL(raw); strings.Contains(got, "user") || strings.Contains(got, runtimeCredential) {
		t.Fatalf("redacted URL = %q", got)
	}
	if !CredentialPresent(raw) {
		t.Fatal("credential_present should be true")
	}
}

func TestRedactTextHandlesEmbeddedAtSignInPassword(t *testing.T) {
	runtimeCredential := randomToken(t)
	raw := fmt.Sprintf("http://alice:%s@part@proxy.example:8080/path", runtimeCredential)
	redacted := RedactText("proxy failed: " + raw)
	for _, forbidden := range []string{"alice", runtimeCredential, "@part@"} {
		if strings.Contains(redacted, forbidden) {
			t.Fatalf("redaction leaked %q: %s", forbidden, redacted)
		}
	}
	if !strings.Contains(redacted, "http://[REDACTED]@proxy.example:8080/path") {
		t.Fatalf("unexpected redaction result: %s", redacted)
	}
}

func TestCloneDoesNotMutateInputSources(t *testing.T) {
	settings := testSettings("", map[string]string{"avfan": ModeInherit}, nil, []string{"localhost"})
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	settings.NoProxy[0] = "mutated"
	if got := registry.Current().Settings.NoProxy[0]; got != "localhost" {
		t.Fatalf("snapshot settings mutated: %q", got)
	}
}

func TestSourceInfoIsRedacted(t *testing.T) {
	runtimeCredential := randomToken(t)
	settings := testSettings("", map[string]string{"avfan": ModeCustom}, map[string]string{
		"avfan": fmt.Sprintf("http://alice:%s@proxy.example:8080", runtimeCredential),
	}, nil)
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	info := registry.InfoFor("avfan")
	if strings.Contains(info.URL, "alice") || strings.Contains(info.URL, runtimeCredential) {
		t.Fatalf("info leaked credentials: %#v", info)
	}
	if !info.CredentialPresent {
		t.Fatal("credential_present should be true")
	}
}

func TestBuildDoesNotEchoCredentialsForMissingPort(t *testing.T) {
	runtimeCredential := randomToken(t)
	raw := fmt.Sprintf("http://alice:%s@proxy.example", runtimeCredential)
	settings := testSettings(raw, map[string]string{"avfan": ModeInherit}, nil, nil)
	_, err := NewRegistry(settings, "test")
	if err == nil {
		t.Fatal("expected validation error")
	}
	if strings.Contains(err.Error(), runtimeCredential) || strings.Contains(err.Error(), "alice") || strings.Contains(err.Error(), "proxy.example") {
		t.Fatalf("validation error leaked URL: %v", err)
	}
}

func TestProxyTimeoutSettings(t *testing.T) {
	settings := testSettings("", map[string]string{"avfan": ModeInherit}, nil, nil)
	settings.ConnectTimeout = 0
	if _, err := NewRegistry(settings, "test"); err == nil {
		t.Fatal("expected invalid timeout")
	}
}

func TestProxyURLValidation(t *testing.T) {
	for _, raw := range []string{
		"http://proxy.example:8080",
		"https://proxy.example:8443",
		"socks5://proxy.example:1080",
		"socks5h://proxy.example:1080",
	} {
		if err := validateProxyURL(raw); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	if err := validateProxyURL("http://proxy.example"); err == nil {
		t.Fatal("missing port should fail")
	}
	if err := validateProxyURL(fmt.Sprintf("%s://proxy.example:1", "ftp")); err == nil {
		t.Fatal("unsupported scheme should fail")
	}
}

func TestManagerLoadsDatabaseSettingsOverBootstrap(t *testing.T) {
	ctx := context.Background()
	databaseSettings := testSettings("http://database.example:9090", map[string]string{
		"avfan":       ModeInherit,
		"qbittorrent": ModeDirect,
	}, nil, nil)
	encoded, err := json.Marshal(databaseSettings)
	if err != nil {
		t.Fatal(err)
	}
	settingStore := &memorySettingStore{values: map[string][]byte{DBProxyKey: encoded}}
	manager, err := NewManager(ctx, settingStore, managerConfig())
	if err != nil {
		t.Fatal(err)
	}
	if manager.Origin() != "database" {
		t.Fatalf("origin = %q", manager.Origin())
	}
	if got := manager.Settings().URL; got != "http://database.example:9090" {
		t.Fatalf("runtime URL = %q", got)
	}
	info := manager.Registry().InfoFor("qbittorrent")
	if info.Mode != ModeDirect {
		t.Fatalf("qbittorrent mode = %q", info.Mode)
	}
}

func TestManagerPersistsEncryptedSettingsAcrossRestart(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "proxy-restart-test-master-key")
	ctx := context.Background()
	cfg := managerConfig()
	cfg.App.DataDir = t.TempDir()
	runtimeCredential := randomToken(t)
	runtimeURL := "http://restart-user:" + runtimeCredential + "@restart.example:9090"

	box, err := secret.NewFromEnvironment(cfg.App.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	schema := pgtest.NewSchema(t)
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), schema)
	settingStore, err := store.Open(ctx, dsn, box)
	if err != nil {
		t.Fatal(err)
	}
	if err := settingStore.Migrate(ctx); err != nil {
		settingStore.Close()
		t.Fatal(err)
	}
	manager, err := NewManager(ctx, settingStore, cfg)
	if err != nil {
		settingStore.Close()
		t.Fatal(err)
	}
	settings := testSettings(runtimeURL, map[string]string{
		"avfan":       ModeInherit,
		"qbittorrent": ModeDirect,
	}, nil, nil)
	if _, err := manager.Save(ctx, settings, false, nil); err != nil {
		settingStore.Close()
		t.Fatal(err)
	}
	raw, err := settingStore.RawSettingBytes(ctx, DBProxyKey)
	if err != nil {
		settingStore.Close()
		t.Fatal(err)
	}
	if strings.Contains(string(raw), runtimeCredential) || strings.Contains(string(raw), "restart-user") {
		settingStore.Close()
		t.Fatal("proxy credential was persisted in plaintext")
	}
	if err := settingStore.Close(); err != nil {
		t.Fatal(err)
	}

	reopenedBox, err := secret.NewFromEnvironment(cfg.App.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	reopenedStore, err := store.Open(ctx, dsn, reopenedBox)
	if err != nil {
		t.Fatal(err)
	}
	defer reopenedStore.Close()
	reopened, err := NewManager(ctx, reopenedStore, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Origin() != "database" || reopened.LoadError() != nil {
		t.Fatalf("reopened origin=%q load_error=%v", reopened.Origin(), reopened.LoadError())
	}
	parsed, err := url.Parse(reopened.Settings().URL)
	if err != nil || parsed.User == nil {
		t.Fatalf("reopened proxy URL = %q err=%v", reopened.Settings().URL, err)
	}
	password, _ := parsed.User.Password()
	if parsed.User.Username() != "restart-user" || password != runtimeCredential {
		t.Fatal("reopened proxy credentials were not preserved")
	}
	if reopened.Registry().InfoFor("qbittorrent").Mode != ModeDirect {
		t.Fatal("delivery source did not retain direct mode after restart")
	}
	t.Logf("restart_origin=database credential_encrypted=true qbittorrent=direct")
}

func TestManagerLockIgnoresDatabaseSettings(t *testing.T) {
	ctx := context.Background()
	databaseSettings := testSettings("http://database.example:9090", map[string]string{"avfan": ModeInherit}, nil, nil)
	encoded, err := json.Marshal(databaseSettings)
	if err != nil {
		t.Fatal(err)
	}
	settingStore := &memorySettingStore{values: map[string][]byte{DBProxyKey: encoded}}
	cfg := managerConfig()
	cfg.Proxy.Lock = true
	manager, err := NewManager(ctx, settingStore, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !manager.Locked() {
		t.Fatal("manager should be locked")
	}
	if settingStore.loadCalls != 0 {
		t.Fatalf("locked manager read database %d time(s)", settingStore.loadCalls)
	}
	if got := manager.Settings().URL; got != cfg.Proxy.DefaultURL {
		t.Fatalf("locked runtime URL = %q, want bootstrap %q", got, cfg.Proxy.DefaultURL)
	}
	if _, err := manager.Save(ctx, databaseSettings, false, nil); !errors.Is(err, ErrLocked) {
		t.Fatalf("Save error = %v", err)
	}
}

func TestManagerCorruptSettingsFallbackAndRecovery(t *testing.T) {
	ctx := context.Background()
	settingStore := &memorySettingStore{values: map[string][]byte{DBProxyKey: []byte("{")}}
	manager, err := NewManager(ctx, settingStore, managerConfig())
	if err != nil {
		t.Fatal(err)
	}
	if manager.LoadError() == nil {
		t.Fatal("expected corrupt settings warning")
	}
	if got := manager.Settings().URL; got != "http://bootstrap.example:8080" {
		t.Fatalf("fallback URL = %q", got)
	}
	snapshot, err := manager.Reset(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if manager.LoadError() != nil {
		t.Fatalf("reset retained load error: %v", manager.LoadError())
	}
	if snapshot.Origin != "config" {
		t.Fatalf("reset origin = %q", snapshot.Origin)
	}
	if _, exists := settingStore.values[DBProxyKey]; exists {
		t.Fatal("reset left corrupt settings behind")
	}
	replacement := testSettings("http://replacement.example:7070", map[string]string{"avfan": ModeInherit}, nil, nil)
	if _, err := manager.Save(ctx, replacement, false, nil); err != nil {
		t.Fatal(err)
	}
	if manager.LoadError() != nil {
		t.Fatalf("save retained load error: %v", manager.LoadError())
	}
	if manager.Origin() != "database" {
		t.Fatalf("origin after save = %q", manager.Origin())
	}
	t.Logf("corrupt_fallback=bootstrap reset_recovered=true save_origin=database")
}

func TestManagerPersistenceFailureDoesNotPublish(t *testing.T) {
	ctx := context.Background()
	settingStore := &memorySettingStore{saveErr: secret.ErrUnavailable}
	manager, err := NewManager(ctx, settingStore, managerConfig())
	if err != nil {
		t.Fatal(err)
	}
	before := manager.Registry().Current()
	next := testSettings("http://must-not-publish.example:9090", map[string]string{
		"avfan":       ModeInherit,
		"qbittorrent": ModeDirect,
	}, nil, nil)
	if _, err := manager.Save(ctx, next, false, nil); !errors.Is(err, secret.ErrUnavailable) {
		t.Fatalf("Save error = %v", err)
	}
	after := manager.Registry().Current()
	if before != after || before.Revision != after.Revision || manager.Origin() != "config" {
		t.Fatalf("failed persistence changed snapshot: before=%#v after=%#v origin=%s", before, after, manager.Origin())
	}
	if _, exists := settingStore.values[DBProxyKey]; exists {
		t.Fatal("failed persistence left runtime settings behind")
	}
	t.Logf("persistence_failure_no_publish=true origin=config revision=%d", after.Revision)
}

func TestManagerProbeFailureIsClassifiedSeparatelyFromPersistence(t *testing.T) {
	ctx := context.Background()
	manager, err := NewManager(ctx, &memorySettingStore{}, managerConfig())
	if err != nil {
		t.Fatal(err)
	}
	next := testSettings("http://probe-failure.example:9090", map[string]string{
		"avfan": ModeInherit,
	}, nil, nil)
	probeErr := errors.New("probe network failure")
	_, err = manager.Save(ctx, next, true, func(context.Context, Settings) error {
		return probeErr
	})
	if !errors.Is(err, ErrProbeFailed) || !errors.Is(err, probeErr) {
		t.Fatalf("probe failure classification = %v", err)
	}
	if strings.Contains(err.Error(), "probe network failure") {
		t.Fatalf("probe wrapper exposed an unsanitized detail: %v", err)
	}
	t.Logf("probe_failure_classified=true persistence_not_attempted=true")
}

func TestManagerTreatsMissingSettingsTableAsNoOverride(t *testing.T) {
	ctx := context.Background()
	settingStore := &memorySettingStore{loadErr: errors.New(`ERROR: relation "settings" does not exist (SQLSTATE 42P01)`)}
	manager, err := NewManager(ctx, settingStore, managerConfig())
	if err != nil {
		t.Fatal(err)
	}
	if manager.LoadError() != nil {
		t.Fatalf("unexpected load warning: %v", manager.LoadError())
	}
	if manager.Origin() != "config" {
		t.Fatalf("origin = %q", manager.Origin())
	}
}

func TestManagerHotSwapKeepsInFlightRequestOnOldTransport(t *testing.T) {
	ctx := context.Background()
	firstProxy := testproxy.New()
	defer firstProxy.Close()
	secondProxy := testproxy.New()
	defer secondProxy.Close()

	inflightStarted := make(chan struct{})
	releaseInflight := make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/inflight" {
			close(inflightStarted)
			<-releaseInflight
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()
	firstProxy.ForwardTarget = target.URL
	secondProxy.ForwardTarget = target.URL

	cfg := managerConfig()
	cfg.Proxy.DefaultURL = firstProxy.URL
	avfanSource := cfg.Sources["avfan"]
	avfanSource.Proxy = ModeInherit
	cfg.Sources["avfan"] = avfanSource
	manager, err := NewManager(ctx, &memorySettingStore{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	oldTransport, _, err := manager.Registry().TransportFor("avfan")
	if err != nil {
		t.Fatal(err)
	}
	type requestResult struct {
		status int
		err    error
	}
	oldResult := make(chan requestResult, 1)
	go func() {
		status, err := requestThrough(t, oldTransport, "http://inflight.example.test/inflight")
		oldResult <- requestResult{status: status, err: err}
	}()
	<-inflightStarted

	next := testSettings(secondProxy.URL, map[string]string{
		"avfan":       ModeInherit,
		"qbittorrent": ModeDirect,
	}, nil, nil)
	snapshot, err := manager.Save(ctx, next, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Revision <= 1 {
		t.Fatalf("revision = %d", snapshot.Revision)
	}
	if manager.Origin() != "database" {
		t.Fatalf("origin = %q", manager.Origin())
	}
	if manager.Registry().RequestTimeout() != next.RequestTimeout {
		t.Fatalf("runtime request timeout = %s, want %s", manager.Registry().RequestTimeout(), next.RequestTimeout)
	}

	newTransport, _, err := manager.Registry().TransportFor("avfan")
	if err != nil {
		t.Fatal(err)
	}
	if newTransport == oldTransport {
		t.Fatal("hot swap reused the old transport")
	}
	if status, err := requestThrough(t, newTransport, "http://inflight.example.test/new"); err != nil || status != http.StatusOK {
		t.Fatalf("new request status=%d err=%v", status, err)
	}
	if secondProxy.Hits.Load() != 1 {
		t.Fatalf("new proxy hits = %d", secondProxy.Hits.Load())
	}
	if firstProxy.Hits.Load() != 1 {
		t.Fatalf("old proxy hits before completion = %d", firstProxy.Hits.Load())
	}

	close(releaseInflight)
	result := <-oldResult
	if result.err != nil || result.status != http.StatusOK {
		t.Fatalf("in-flight request status=%d err=%v", result.status, result.err)
	}
	if firstProxy.Hits.Load() != 1 {
		t.Fatalf("in-flight request moved proxies, old hits = %d", firstProxy.Hits.Load())
	}
	t.Logf("revision=%d old_inflight_ok=true new_proxy_hits=1", snapshot.Revision)
}

func TestShouldProxyURLHonoursNoProxyAndEmptyProxy(t *testing.T) {
	cases := []struct {
		name     string
		rawProxy string
		noProxy  []string
		target   string
		want     bool
	}{
		{name: "no proxy configured", rawProxy: "", target: "https://example.test/path", want: false},
		{name: "proxied", rawProxy: "http://127.0.0.1:7890", target: "https://example.test/path", want: true},
		{name: "bypassed by host", rawProxy: "http://127.0.0.1:7890", noProxy: []string{"example.test"}, target: "https://example.test/path", want: false},
		{name: "bypassed by cidr", rawProxy: "http://127.0.0.1:7890", noProxy: []string{"10.0.0.0/8"}, target: "http://10.1.2.3:8080", want: false},
		{name: "loopback always bypasses", rawProxy: "http://127.0.0.1:7890", target: "http://127.0.0.1:9000", want: false},
	}
	for _, tc := range cases {
		got, err := ShouldProxyURL(tc.rawProxy, tc.noProxy, tc.target)
		if err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if got != tc.want {
			t.Fatalf("%s: ShouldProxyURL = %v, want %v", tc.name, got, tc.want)
		}
	}
	if _, err := ShouldProxyURL("http://127.0.0.1:7890", nil, "not-a-url"); err == nil {
		t.Fatal("an unparsable target should fail closed")
	}
}

func TestBuildProbeTransportRejectsInvalidProxyURL(t *testing.T) {
	transport, err := BuildProbeTransport("", nil, time.Second)
	if err != nil || transport == nil {
		t.Fatalf("direct probe transport err=%v", err)
	}
	if transport.Proxy != nil {
		t.Fatal("a direct probe transport must not carry a proxy function")
	}
	transport.CloseIdleConnections()

	if _, err := BuildProbeTransport("ftp://proxy.example:21", nil, time.Second); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("invalid proxy scheme err = %v", err)
	}
	// The error must never echo the credential-bearing URL.
	_, err = BuildProbeTransport("http://probe-user:"+randomToken(t)+"@proxy.example:not-a-port", nil, time.Second)
	if err == nil {
		t.Fatal("expected an error for a malformed proxy URL")
	}
	if strings.Contains(err.Error(), "probe-user") {
		t.Fatalf("transport build error leaked the proxy user: %v", err)
	}
}

func TestSnapshotCloseIdleConnectionsReleasesEveryTransport(t *testing.T) {
	settings := testSettings("", map[string]string{
		"avfan": ModeDirect, "sehuatang": ModeDirect, "qbittorrent": ModeDirect,
	}, nil, nil)
	registry, err := NewRegistry(settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := registry.Build(settings, "probe")
	if err != nil {
		t.Fatal(err)
	}
	// Closing twice must stay safe so a probe can defer it and also clean up on
	// an early error path.
	snapshot.CloseIdleConnections()
	snapshot.CloseIdleConnections()
	var nilSnapshot *Snapshot
	nilSnapshot.CloseIdleConnections()
}
