package fetch

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/testproxy"
)

func newTunnelTestFetcher(t *testing.T, transport *http.Transport) *Fetcher {
	t.Helper()
	return newTunnelTestFetcherWithTimeout(t, transport, 3*time.Second)
}

func newTunnelTestFetcherWithTimeout(t *testing.T, transport *http.Transport, timeout time.Duration) *Fetcher {
	t.Helper()
	cfg := config.Defaults()
	source := cfg.Sources["cover"]
	source.MinInterval = 0
	source.MaxRetries = 0
	source.Timeout = config.Duration(timeout)
	cfg.Sources["cover"] = source
	fetcher := New(staticProvider{transport: transport, mode: "inherit"}, cfg, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	t.Cleanup(fetcher.Close)
	fetcher.backoff = time.Millisecond
	return fetcher
}

func tlsTestTransport(t *testing.T, server *httptest.Server, proxyURL *url.URL) *http.Transport {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return &http.Transport{
		Proxy:           http.ProxyURL(proxyURL),
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
	}
}

func serverPort(t *testing.T, server *httptest.Server) string {
	t.Helper()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Port()
}

type dialRecord struct {
	mu      sync.Mutex
	address []string
}

func (r *dialRecord) add(address string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.address = append(r.address, address)
}

func (r *dialRecord) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.address...)
}

func TestVerifiedProxyTunnelBindsValidatedAddressAndOriginalTLSHost(t *testing.T) {
	seen := make(chan *http.Request, 1)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(context.Background())
		_, _ = w.Write([]byte("cover-bytes"))
	}))
	defer origin.Close()

	proxyServer := testproxy.New()
	defer proxyServer.Close()
	proxyURL, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := serverPort(t, origin)
	validated := net.JoinHostPort("127.0.0.1", port)

	var record dialRecord
	guard := func(_ context.Context, _, address string) (string, error) {
		record.add(address)
		host, gotPort, err := net.SplitHostPort(address)
		if err != nil {
			return "", err
		}
		if host != "example.com" || gotPort != port {
			return "", errors.New("unexpected target")
		}
		return validated, nil
	}
	fetcher := newTunnelTestFetcher(t, tlsTestTransport(t, origin, proxyURL))
	response, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID: "cover",
		URL:      "https://example.com:" + port + "/cover.jpg",
		Headers: map[string]string{
			"Cookie":     "session=test",
			"Referer":    "https://example.com/page",
			"User-Agent": "cover-test",
		},
		Purpose:                 "movie_cover",
		ProtectRedirect:         true,
		URLGuard:                func(context.Context, *url.URL) error { return nil },
		DialGuard:               guard,
		VerifiedProxyTunnel:     true,
		StripCredentialsOnProxy: true,
	})
	if fetchErr != nil {
		t.Fatal(fetchErr)
	}
	if response.Status != http.StatusOK || string(response.Body) != "cover-bytes" {
		t.Fatalf("status=%d body=%q", response.Status, response.Body)
	}
	if proxyServer.ConnectHits.Load() != 1 {
		t.Fatalf("connect hits = %d, want 1", proxyServer.ConnectHits.Load())
	}
	if got := proxyServer.LastConnectTarget(); got != validated {
		t.Fatalf("CONNECT target = %q, want the validated address %q", got, validated)
	}
	if calls := record.all(); len(calls) != 1 || calls[0] != "example.com:"+port {
		t.Fatalf("guard calls = %v", calls)
	}
	var request *http.Request
	select {
	case request = <-seen:
	case <-time.After(time.Second):
		t.Fatal("origin was not reached")
	}
	if request.TLS == nil {
		t.Fatal("origin did not receive TLS")
	}
	if request.TLS.ServerName != "example.com" {
		t.Fatalf("TLS server name = %q", request.TLS.ServerName)
	}
	if request.Host != "example.com:"+port {
		t.Fatalf("origin Host = %q, want the original host", request.Host)
	}
	if request.Header.Get("Cookie") != "" {
		t.Fatal("proxied request leaked credentials to the origin")
	}
	if request.Header.Get("Referer") != "https://example.com/page" {
		t.Fatalf("origin Referer = %q", request.Header.Get("Referer"))
	}
	if request.Header.Get("Proxy-Authorization") != "" {
		t.Fatal("proxy credentials crossed to the origin")
	}
}

func TestVerifiedProxyTunnelRevalidatesEveryRedirectHop(t *testing.T) {
	finalHit := make(chan string, 1)
	var final *httptest.Server
	final = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		finalHit <- r.Host
		_, _ = w.Write([]byte("redirected-cover"))
	}))
	defer final.Close()
	finalPort := serverPort(t, final)

	var first *httptest.Server
	first = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com:"+finalPort+"/final", http.StatusFound)
	}))
	defer first.Close()
	firstPort := serverPort(t, first)

	proxyServer := testproxy.New()
	defer proxyServer.Close()
	proxyURL, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(first.Certificate())
	roots.AddCert(final.Certificate())
	transport := &http.Transport{
		Proxy:           http.ProxyURL(proxyURL),
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
	}

	var record dialRecord
	guard := func(_ context.Context, _, address string) (string, error) {
		record.add(address)
		host, port, err := net.SplitHostPort(address)
		if err != nil || host != "example.com" {
			return "", errors.New("unexpected target")
		}
		return net.JoinHostPort("127.0.0.1", port), nil
	}
	var guarded sync.Map
	urlGuard := func(_ context.Context, target *url.URL) error {
		guarded.Store(target.Path, true)
		return nil
	}
	fetcher := newTunnelTestFetcher(t, transport)
	response, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID:                "cover",
		URL:                     "https://example.com:" + firstPort + "/start",
		Purpose:                 "movie_cover",
		ProtectRedirect:         true,
		URLGuard:                urlGuard,
		DialGuard:               guard,
		VerifiedProxyTunnel:     true,
		StripCredentialsOnProxy: true,
	})
	if fetchErr != nil {
		t.Fatal(fetchErr)
	}
	if string(response.Body) != "redirected-cover" {
		t.Fatalf("body = %q", response.Body)
	}
	select {
	case host := <-finalHit:
		if host != "example.com:"+finalPort {
			t.Fatalf("redirected origin Host = %q", host)
		}
	default:
		t.Fatal("redirect target was not reached")
	}
	calls := record.all()
	if len(calls) != 2 {
		t.Fatalf("dial guard calls = %v, want one for each hop", calls)
	}
	if calls[0] != "example.com:"+firstPort || calls[1] != "example.com:"+finalPort {
		t.Fatalf("dial guard calls = %v", calls)
	}
	wantTarget := net.JoinHostPort("127.0.0.1", finalPort)
	if got := proxyServer.LastConnectTarget(); got != wantTarget {
		t.Fatalf("last CONNECT target = %q, want %q", got, wantTarget)
	}
	if _, ok := guarded.Load("/final"); !ok {
		t.Fatal("redirect hop skipped the URL guard")
	}
}

func TestVerifiedProxyTunnelHonoursRedirectGuardRefusal(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://blocked.example.net/cover.jpg", http.StatusFound)
	}))
	defer origin.Close()

	proxyServer := testproxy.New()
	defer proxyServer.Close()
	proxyURL, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	fetcher := newTunnelTestFetcher(t, tlsTestTransport(t, origin, proxyURL))
	_, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID: "cover",
		URL:      "https://example.com:" + serverPort(t, origin) + "/start",
		Purpose:  "movie_cover",
		URLGuard: func(_ context.Context, target *url.URL) error {
			if strings.HasSuffix(target.Hostname(), "example.net") {
				return errors.New("blocked")
			}
			return nil
		},
		DialGuard: func(_ context.Context, _, address string) (string, error) {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				return "", err
			}
			return net.JoinHostPort("127.0.0.1", port), nil
		},
		VerifiedProxyTunnel: true,
	})
	var classified *Error
	if !errors.As(fetchErr, &classified) || classified.Kind != NetworkError {
		t.Fatalf("redirect refusal error = %#v", fetchErr)
	}
	if proxyServer.ConnectHits.Load() != 1 {
		t.Fatalf("proxy was contacted for the refused redirect: %d", proxyServer.ConnectHits.Load())
	}
}

func TestVerifiedProxyTunnelKeepsProxyCredentialsOnConnect(t *testing.T) {
	seen := make(chan *http.Request, 1)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(context.Background())
		_, _ = w.Write([]byte("ok"))
	}))
	defer origin.Close()

	proxyServer := testproxy.New()
	proxyServer.Username = "alice"
	proxyServer.Password = "s3cret"
	defer proxyServer.Close()
	parsed, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.UserPassword("alice", "s3cret")
	port := serverPort(t, origin)
	fetcher := newTunnelTestFetcher(t, tlsTestTransport(t, origin, parsed))
	_, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID:                "cover",
		URL:                     "https://example.com:" + port + "/cover.jpg",
		Headers:                 map[string]string{"Cookie": "must-not-leak", "Authorization": "Bearer must-not-leak"},
		URLGuard:                func(context.Context, *url.URL) error { return nil },
		DialGuard:               func(_ context.Context, _, _ string) (string, error) { return net.JoinHostPort("127.0.0.1", port), nil },
		VerifiedProxyTunnel:     true,
		StripCredentialsOnProxy: true,
	})
	if fetchErr != nil {
		t.Fatal(fetchErr)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:s3cret"))
	if got := proxyServer.LastAuthorization(); got != wantAuth {
		t.Fatalf("proxy authorization = %q", got)
	}
	if proxyServer.LastConnectTarget() != net.JoinHostPort("127.0.0.1", port) {
		t.Fatalf("CONNECT target = %q", proxyServer.LastConnectTarget())
	}
	select {
	case request := <-seen:
		if request.Header.Get("Proxy-Authorization") != "" {
			t.Fatal("proxy credentials were sent to the origin")
		}
		if request.Header.Get("Cookie") != "" || request.Header.Get("Authorization") != "" {
			t.Fatal("origin credentials crossed the proxied route")
		}
	case <-time.After(time.Second):
		t.Fatal("origin was not reached")
	}
}

func TestVerifiedProxyTunnelFailureIsGeneric(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("origin must not be reached when proxy authentication fails")
	}))
	defer origin.Close()

	proxyServer := testproxy.New()
	proxyServer.Username = "alice"
	proxyServer.Password = "s3cret"
	defer proxyServer.Close()
	parsed, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.UserPassword("alice", "wrong")
	port := serverPort(t, origin)
	fetcher := newTunnelTestFetcher(t, tlsTestTransport(t, origin, parsed))
	_, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID:            "cover",
		URL:                 "https://example.com:" + port + "/cover.jpg",
		URLGuard:            func(context.Context, *url.URL) error { return nil },
		DialGuard:           func(_ context.Context, _, _ string) (string, error) { return net.JoinHostPort("127.0.0.1", port), nil },
		VerifiedProxyTunnel: true,
	})
	var classified *Error
	if !errors.As(fetchErr, &classified) || classified.Kind != NetworkError {
		t.Fatalf("proxy failure = %#v", fetchErr)
	}
	message := classified.Error()
	for _, forbidden := range []string{"example.com", "127.0.0.1", "alice", "s3cret", "http", "https"} {
		if strings.Contains(message, forbidden) {
			t.Fatalf("proxy failure leaked %q in %q", forbidden, message)
		}
	}
}

func TestVerifiedProxyTunnelPlaintextStripsCredentials(t *testing.T) {
	seen := make(chan *http.Request, 1)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(context.Background())
		_, _ = w.Write([]byte("plain-cover"))
	}))
	defer origin.Close()
	parsedOrigin, err := url.Parse(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxyServer := testproxy.New()
	defer proxyServer.Close()
	proxyURL, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	port := parsedOrigin.Port()
	validated := net.JoinHostPort("127.0.0.1", port)
	fetcher := newTunnelTestFetcher(t, transport)
	response, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID:                "cover",
		URL:                     "http://example.com:" + port + "/cover.jpg",
		Headers:                 map[string]string{"Cookie": "must-not-leak", "Authorization": "must-not-leak"},
		URLGuard:                func(context.Context, *url.URL) error { return nil },
		DialGuard:               func(_ context.Context, _, _ string) (string, error) { return validated, nil },
		VerifiedProxyTunnel:     true,
		StripCredentialsOnProxy: true,
	})
	if fetchErr != nil {
		t.Fatal(fetchErr)
	}
	if string(response.Body) != "plain-cover" {
		t.Fatalf("body = %q", response.Body)
	}
	if proxyServer.LastConnectTarget() != validated {
		t.Fatalf("CONNECT target = %q, want %q", proxyServer.LastConnectTarget(), validated)
	}
	select {
	case request := <-seen:
		if request.Host != "example.com:"+port {
			t.Fatalf("origin Host = %q", request.Host)
		}
		if request.Header.Get("Cookie") != "" || request.Header.Get("Authorization") != "" {
			t.Fatal("plaintext proxy route leaked credentials")
		}
	case <-time.After(time.Second):
		t.Fatal("origin was not reached")
	}
}

// silentProxy accepts TCP connections and never answers CONNECT. It records
// both acceptance and the moment the client closes the accepted socket.
type silentProxy struct {
	listener net.Listener
	url      string
	accepted chan struct{}
	closed   chan struct{}
}

func newSilentProxy(t *testing.T) *silentProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxy := &silentProxy{
		listener: listener,
		url:      "http://" + listener.Addr().String(),
		accepted: make(chan struct{}, 1),
		closed:   make(chan struct{}, 1),
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			select {
			case proxy.accepted <- struct{}{}:
			default:
			}
			go proxy.serve(conn)
		}
	}()
	return proxy
}

func (p *silentProxy) serve(conn net.Conn) {
	defer conn.Close()
	defer func() {
		select {
		case p.closed <- struct{}{}:
		default:
		}
	}()
	buf := make([]byte, 512)
	for {
		if _, err := conn.Read(buf); err != nil {
			return
		}
	}
}

func (p *silentProxy) waitAccepted(t *testing.T) {
	t.Helper()
	select {
	case <-p.accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("silent proxy did not accept the tunnel connection")
	}
}

func (p *silentProxy) waitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-p.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("client socket was not closed after the request ended")
	}
}

func TestVerifiedProxyTunnelSilentProxyHonoursRequestDeadline(t *testing.T) {
	proxyServer := newSilentProxy(t)
	proxyURL, err := url.Parse(proxyServer.url)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	fetcher := newTunnelTestFetcherWithTimeout(t, transport, 400*time.Millisecond)
	started := time.Now()
	_, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID: "cover",
		URL:      "https://example.com/cover.jpg",
		Purpose:  "movie_cover",
		DialGuard: func(context.Context, string, string) (string, error) {
			return "93.184.216.34:443", nil
		},
		VerifiedProxyTunnel: true,
	})
	elapsed := time.Since(started)
	var classified *Error
	if !errors.As(fetchErr, &classified) || classified.Kind != NetworkError {
		t.Fatalf("silent proxy error = %#v", fetchErr)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("silent proxy held the request for %v", elapsed)
	}
	proxyServer.waitAccepted(t)
	proxyServer.waitClosed(t)
}

func TestVerifiedProxyTunnelSilentProxyHonoursCallerCancellation(t *testing.T) {
	proxyServer := newSilentProxy(t)
	proxyURL, err := url.Parse(proxyServer.url)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	fetcher := newTunnelTestFetcher(t, transport)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := fetcher.Get(ctx, Request{
			SourceID: "cover",
			URL:      "https://example.com/cover.jpg",
			Purpose:  "movie_cover",
			DialGuard: func(context.Context, string, string) (string, error) {
				return "93.184.216.34:443", nil
			},
			VerifiedProxyTunnel: true,
		})
		result <- err
	}()
	proxyServer.waitAccepted(t)
	cancel()
	select {
	case fetchErr := <-result:
		if fetchErr == nil {
			t.Fatal("canceled silent proxy request succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled silent proxy request did not return promptly")
	}
	proxyServer.waitClosed(t)
}

func TestVerifiedProxyTunnelHTTPSProxyForcesHTTP1ALPN(t *testing.T) {
	seen := make(chan *http.Request, 1)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(context.Background())
		_, _ = w.Write([]byte("https-proxy-cover"))
	}))
	defer origin.Close()

	proxyServer := testproxy.NewTLSWithNextProtos("h2", "http/1.1")
	defer proxyServer.Close()
	proxyURL, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(proxyServer.Certificate())
	roots.AddCert(origin.Certificate())
	transport := &http.Transport{
		Proxy: http.ProxyURL(proxyURL),
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    roots,
			// Simulate an origin transport configured for h2. The CONNECT clone
			// must override this for the proxy connection only.
			NextProtos: []string{"h2", "http/1.1"},
		},
	}
	port := serverPort(t, origin)
	fetcher := newTunnelTestFetcher(t, transport)
	response, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID: "cover",
		URL:      "https://example.com:" + port + "/cover.jpg",
		Purpose:  "movie_cover",
		URLGuard: func(context.Context, *url.URL) error { return nil },
		DialGuard: func(_ context.Context, _, _ string) (string, error) {
			return net.JoinHostPort("127.0.0.1", port), nil
		},
		VerifiedProxyTunnel: true,
	})
	if fetchErr != nil {
		t.Fatal(fetchErr)
	}
	if string(response.Body) != "https-proxy-cover" {
		t.Fatalf("body = %q", response.Body)
	}
	if got := proxyServer.LastTLSProtocol(); got != "http/1.1" {
		t.Fatalf("proxy ALPN = %q, want http/1.1 for CONNECT", got)
	}
	select {
	case request := <-seen:
		if request.TLS == nil || request.TLS.ServerName != "example.com" {
			t.Fatalf("origin TLS server name = %#v", request.TLS)
		}
	case <-time.After(time.Second):
		t.Fatal("origin was not reached through the HTTPS proxy")
	}
}
