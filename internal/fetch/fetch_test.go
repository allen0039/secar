package fetch

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/testproxy"
)

type staticProvider struct {
	transport *http.Transport
	mode      string
}

func (p staticProvider) TransportFor(string) (*http.Transport, string, error) {
	mode := p.mode
	if mode == "" {
		mode = "direct"
	}
	return p.transport, mode, nil
}

type dynamicTimeoutProvider struct {
	transport *http.Transport
	timeout   atomic.Int64
}

func (p *dynamicTimeoutProvider) TransportFor(string) (*http.Transport, string, error) {
	return p.transport, "direct", nil
}

func (p *dynamicTimeoutProvider) RequestTimeout() time.Duration {
	return time.Duration(p.timeout.Load())
}

type switchingProvider struct {
	mu         sync.Mutex
	transports []*http.Transport
	calls      int
}

func (p *switchingProvider) TransportFor(string) (*http.Transport, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	index := p.calls
	if index >= len(p.transports) {
		index = len(p.transports) - 1
	}
	p.calls++
	return p.transports[index], "direct", nil
}

func (p *switchingProvider) Calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func routedTransport(t *testing.T, targetURL, address string) *http.Transport {
	t.Helper()
	parsed, err := url.Parse(targetURL)
	if err != nil {
		t.Fatal(err)
	}
	port := parsed.Port()
	if port == "" {
		port = "80"
	}
	targetAddress := net.JoinHostPort(parsed.Hostname(), port)
	dialer := &net.Dialer{Timeout: time.Second}
	return &http.Transport{DialContext: func(ctx context.Context, network, requested string) (net.Conn, error) {
		if requested == targetAddress {
			requested = address
		}
		return dialer.DialContext(ctx, network, requested)
	}}
}

func newTestFetcher(t *testing.T, retries int, maxBytes int64, minInterval time.Duration) *Fetcher {
	t.Helper()
	cfg := config.Defaults()
	source := cfg.Sources["avfan"]
	source.MinInterval = config.Duration(minInterval)
	source.MaxRetries = retries
	source.MaxBodyBytes = maxBytes
	source.Timeout = config.Duration(2 * time.Second)
	cfg.Sources["avfan"] = source
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	fetcher := New(staticProvider{transport: &http.Transport{}}, cfg, logger)
	t.Cleanup(fetcher.Close)
	fetcher.backoff = time.Millisecond
	return fetcher
}

func TestStatusClassification(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   Kind
	}{
		{name: "ok", status: 200, body: "<html>content</html>", want: OK},
		{name: "not-found", status: 404, body: "missing", want: NotFound},
		{name: "unauthorized", status: 401, body: "login", want: Unauthorized},
		{name: "forbidden", status: 403, body: "forbidden", want: Forbidden},
		{name: "challenge-403", status: 403, body: "<title>Just a moment...</title>", want: Challenge},
		{name: "rate-limited", status: 429, body: "slow down", want: RateLimited},
		{name: "proxy-authentication", status: 407, body: "proxy authentication required", want: NetworkError},
		{name: "server-error", status: 500, body: "error", want: NetworkError},
		{name: "challenge-200", status: 200, body: "<html><title>Attention Required! | Cloudflare</title></html>", want: Challenge},
		{name: "captcha-200", status: 200, body: "<div class='h-captcha'>Verify you are human</div>", want: Challenge},
		{name: "turnstile-403", status: 403, body: `<html><head><title>Security verification</title></head><body><div class="cf-turnstile"></div><script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script></body></html>`, want: Challenge},
		{name: "safeid-anti-bot-200", status: 200, body: `<html><head><link rel="stylesheet" href="static/safe/css/main.css" /></head><body><script>var safeid='abc123';</script><script src="static/safe/js/mainv2.js"></script></body></html>`, want: Challenge},
		{name: "login-200", status: 200, body: `<html><title>Sign in</title><input type="password"></html>`, want: LoginRequired},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := "/"
			if testCase.want == LoginRequired {
				path = "/sign_in"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(testCase.status)
				_, _ = w.Write([]byte(testCase.body))
			}))
			defer server.Close()
			fetcher := newTestFetcher(t, 0, 1<<20, 0)
			response, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL + path})
			if testCase.want == OK {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if response.Status != testCase.status {
					t.Fatalf("status = %d", response.Status)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected %s error", testCase.want)
			}
			var fetchErr *Error
			if !errors.As(err, &fetchErr) || fetchErr.Kind != testCase.want {
				t.Fatalf("error = %#v", err)
			}
			if response == nil || response.Kind != testCase.want {
				t.Fatalf("response kind = %#v", response)
			}
		})
	}
}

func TestLoginPageDetection(t *testing.T) {
	body := `<html><head><title>Sign in</title></head><body><form><input type="password" name="p"></form></body></html>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	_, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL + "/sign_in"})
	var fetchErr *Error
	if !errors.As(err, &fetchErr) || fetchErr.Kind != LoginRequired {
		t.Fatalf("expected login requirement, got %v", err)
	}
}

func TestNetworkBlockDetection(t *testing.T) {
	body := `<html><body>Due to copyright restrictions, the network you are using cannot access the content of this site.</body></html>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	_, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL + "/en/sign_in"})
	var fetchErr *Error
	if !errors.As(err, &fetchErr) || fetchErr.Kind != Blocked {
		t.Fatalf("expected network block, got %v", err)
	}
}

func TestETagCacheAnd304(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("If-None-Match") == `"fixture-v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"fixture-v1"`)
		_, _ = w.Write([]byte("cached body"))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	first, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if first.FromCache {
		t.Fatal("first response should not be cached")
	}
	second, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if !second.FromCache || second.Status != http.StatusOK || string(second.Body) != "cached body" {
		t.Fatalf("cached response = %#v", second)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d", requests.Load())
	}
}

func TestUnsolicited304WithoutCacheIsRejected(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	response, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL})
	if err == nil {
		t.Fatalf("unsolicited 304 returned a successful empty response: %#v", response)
	}
	var fetchErr *Error
	if !errors.As(err, &fetchErr) || fetchErr.Kind != NetworkError || fetchErr.Status != http.StatusNotModified {
		t.Fatalf("unsolicited 304 error = %#v", err)
	}
	if response == nil || response.Kind != NetworkError {
		t.Fatalf("unsolicited 304 response = %#v", response)
	}
}

func TestMaxBodyBytes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 64))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 32, 0)
	_, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL})
	var fetchErr *Error
	if !errors.As(err, &fetchErr) || !strings.Contains(fetchErr.Message, "exceeds") {
		t.Fatalf("expected body limit error, got %v", err)
	}
}

func TestRequestMaxBodyBytesOverridesSourceLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 2048))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 64, 0)
	// The source default still rejects the larger body.
	if _, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL}); err == nil {
		t.Fatal("expected source body limit to reject the response")
	}
	// A positive per-request override applies to this request only.
	response, err := fetcher.Get(context.Background(), Request{
		SourceID: "avfan", URL: server.URL, MaxBodyBytes: 4096,
	})
	if err != nil {
		t.Fatalf("request override failed: %v", err)
	}
	if len(response.Body) != 2048 {
		t.Fatalf("body length = %d", len(response.Body))
	}
	// The next request without an override falls back to the source limit.
	if _, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL}); err == nil {
		t.Fatal("request override leaked into the source default")
	}
}

func TestRequestMaxBodyBytesRejectsInvalidAndOversized(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	if _, err := fetcher.Get(context.Background(), Request{
		SourceID: "avfan", URL: server.URL, MaxBodyBytes: -1,
	}); err == nil {
		t.Fatal("expected negative override to be rejected")
	}
	if _, err := fetcher.Get(context.Background(), Request{
		SourceID: "avfan", URL: server.URL, MaxBodyBytes: MaxRequestBodyBytes + 1,
	}); err == nil {
		t.Fatal("expected over-limit override to be rejected")
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid overrides reached the network: %d", calls.Load())
	}
}

func TestPerSourceConcurrencyOne(t *testing.T) {
	var active atomic.Int64
	var maximum atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		current := active.Add(1)
		for {
			old := maximum.Load()
			if current <= old || maximum.CompareAndSwap(old, current) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		active.Add(-1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL})
		}()
	}
	wg.Wait()
	if maximum.Load() != 1 {
		t.Fatalf("maximum concurrent requests = %d", maximum.Load())
	}
}

func TestCoverSourceUsesConfiguredConcurrency(t *testing.T) {
	cfg := config.Defaults()
	if got := cfg.Sources["cover"].Concurrency; got != 10 {
		t.Fatalf("default cover concurrency = %d, want 10", got)
	}
	fetcher := New(staticProvider{transport: &http.Transport{}}, cfg, nil)
	t.Cleanup(fetcher.Close)
	if got := cap(fetcher.state("cover").limiter); got != 10 {
		t.Fatalf("cover limiter capacity = %d, want 10", got)
	}
	if got := cap(fetcher.state("avfan").limiter); got != 1 {
		t.Fatalf("avfan limiter capacity = %d, want 1", got)
	}
}

func TestRetryOn500(t *testing.T) {
	var attempts atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("ok after retry"))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 2, 1<<20, 0)
	response, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != 200 || attempts.Load() != 3 {
		t.Fatalf("status=%d attempts=%d", response.Status, attempts.Load())
	}
}

func TestRateLimitMinimumInterval(t *testing.T) {
	var times []time.Time
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 60*time.Millisecond)
	for i := 0; i < 3; i++ {
		if _, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL}); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for i := 1; i < len(times); i++ {
		if elapsed := times[i].Sub(times[i-1]); elapsed < 30*time.Millisecond {
			t.Fatalf("requests were only %s apart", elapsed)
		}
	}
}

func TestRetriesRespectMinimumInterval(t *testing.T) {
	var times []time.Time
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		attempt := len(times)
		mu.Unlock()
		if attempt == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("ok after retry"))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 1, 1<<20, 60*time.Millisecond)
	response, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != http.StatusOK {
		t.Fatalf("status=%d", response.Status)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(times) != 2 {
		t.Fatalf("attempts=%d", len(times))
	}
	if elapsed := times[1].Sub(times[0]); elapsed < 30*time.Millisecond {
		t.Fatalf("retry arrived only %s after the first attempt", elapsed)
	}
}

func TestRetriesKeepRequestTransportSnapshot(t *testing.T) {
	var firstHits, secondHits atomic.Int64
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		firstHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondHits.Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer second.Close()
	targetURL := "http://snapshot.example.test/resource"
	firstTransport := routedTransport(t, targetURL, first.Listener.Addr().String())
	defer firstTransport.CloseIdleConnections()
	secondTransport := routedTransport(t, targetURL, second.Listener.Addr().String())
	defer secondTransport.CloseIdleConnections()
	provider := &switchingProvider{transports: []*http.Transport{firstTransport, secondTransport}}

	cfg := config.Defaults()
	source := cfg.Sources["avfan"]
	source.MinInterval = 0
	source.MaxRetries = 1
	source.MaxBodyBytes = 1 << 20
	source.Timeout = config.Duration(2 * time.Second)
	cfg.Sources["avfan"] = source
	fetcher := New(provider, cfg, nil)
	fetcher.backoff = time.Millisecond

	response, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: targetURL})
	if err == nil {
		t.Fatalf("expected retry failure, got status %d", response.Status)
	}
	if provider.Calls() != 1 {
		t.Fatalf("transport snapshot was resolved %d time(s) for one request", provider.Calls())
	}
	if firstHits.Load() != 2 || secondHits.Load() != 0 {
		t.Fatalf("retry crossed snapshots: first=%d second=%d", firstHits.Load(), secondHits.Load())
	}
	t.Logf("transport_lookups=1 retry_hits_on_original=2 retry_hits_on_replacement=0")
}

func TestNetworkErrorHasNoURL(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := target.URL
	target.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	_, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: url})
	if err == nil {
		t.Fatal("expected network error")
	}
	if strings.Contains(err.Error(), url) {
		t.Fatalf("network error leaked full URL: %v", err)
	}
}

func TestDetectChallengeDoesNotFlagNormalSignInLink(t *testing.T) {
	body := []byte(`<html><body><a href="/en/sign_in">Sign in</a><h1>movie</h1></body></html>`)
	u, _ := http.NewRequest(http.MethodGet, "https://avfan.com/en/movies/abc", nil)
	if got := DetectChallenge(u.URL, http.Header{"Content-Type": []string{"text/html"}}, body); got != "" {
		t.Fatalf("false challenge: %s", got)
	}
}

func TestDetectChallengeDoesNotFlagSafePathText(t *testing.T) {
	body := []byte(`<html><body><h1>Forum</h1><p>Keep your account safe</p><a href="/forum.php?mod=viewthread&tid=1">thread</a></body></html>`)
	u, _ := http.NewRequest(http.MethodGet, "https://sehuatang.net/forum.php?mod=forumdisplay&fid=103&page=1", nil)
	if got := DetectChallenge(u.URL, http.Header{"Content-Type": []string{"text/html"}}, body); got != "" {
		t.Fatalf("false challenge: %s", got)
	}
}

func TestNormalAVFanFixturesAreNotChallenges(t *testing.T) {
	for _, name := range []string{
		"home.html", "home-page2.html", "detail.html", "search.html", "ranking-last24h.html",
	} {
		t.Run(name, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "avfan", name))
			if err != nil {
				t.Fatal(err)
			}
			target, err := url.Parse("https://avfan.com/en/movies/fixture")
			if err != nil {
				t.Fatal(err)
			}
			if reason := DetectChallenge(target, http.Header{"Content-Type": []string{"text/html"}}, body); reason != "" {
				t.Fatalf("normal fixture classified as challenge: %s", reason)
			}
		})
	}
}

func TestChallengePausesSource(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			_, _ = w.Write([]byte("<html><title>Just a moment...</title></html>"))
			return
		}
		_, _ = w.Write([]byte("<html><body>content</body></html>"))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	fetcher.challengeCooldown = 100 * time.Millisecond
	request := Request{SourceID: "avfan", URL: server.URL}
	if _, err := fetcher.Get(context.Background(), request); err == nil {
		t.Fatal("expected initial challenge")
	}
	if _, err := fetcher.Get(context.Background(), request); err == nil {
		t.Fatal("expected paused source error")
	} else {
		var fetchErr *Error
		if !errors.As(err, &fetchErr) || fetchErr.Kind != Challenge {
			t.Fatalf("paused error = %#v", err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("paused source issued %d requests", hits.Load())
	}
	time.Sleep(150 * time.Millisecond)
	response, err := fetcher.Get(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != http.StatusOK || hits.Load() != 2 {
		t.Fatalf("status=%d hits=%d", response.Status, hits.Load())
	}
}

func TestChallengeCooldownIsRecheckedAfterLimiterWait(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("<html><body>content</body></html>"))
	}))
	defer server.Close()

	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	fetcher.challengeCooldown = time.Hour
	state := fetcher.state("avfan")

	// Hold the source slot so the second request passes the initial cooldown
	// check, then pause the source before releasing the slot.
	state.limiter <- struct{}{}
	done := make(chan error, 1)
	go func() {
		_, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL})
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	state.pauseForChallenge(time.Hour)
	<-state.limiter

	select {
	case err := <-done:
		var fetchErr *Error
		if !errors.As(err, &fetchErr) || fetchErr.Kind != Challenge {
			t.Fatalf("cooldown error = %#v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("request did not return after limiter release")
	}
	if hits.Load() != 0 {
		t.Fatalf("paused request reached the server %d time(s)", hits.Load())
	}
}

func TestLoginPageDoesNotPauseSource(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/protected":
			http.Redirect(w, r, "/sign_in", http.StatusFound)
		case "/sign_in":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><title>Sign in</title><form><input type="password"></form></html>`))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body>public content</body></html>"))
		}
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	fetcher.challengeCooldown = time.Hour

	_, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL + "/protected"})
	var fetchErr *Error
	if !errors.As(err, &fetchErr) || fetchErr.Kind != LoginRequired {
		t.Fatalf("login page error = %#v", err)
	}
	response, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL + "/public"})
	if err != nil {
		t.Fatalf("login page paused source: %v", err)
	}
	if response.Status != http.StatusOK || hits.Load() != 3 {
		t.Fatalf("status=%d hits=%d", response.Status, hits.Load())
	}
}

func TestProxyCredentialsAbsentFromFetchLogsAndErrors(t *testing.T) {
	proxyServer := testproxy.New()
	defer proxyServer.Close()
	username := "fetch-proxy-user"
	credential := "test-" + strings.Repeat("x", 16)
	proxyServer.Username = username
	proxyServer.Password = credential + "-different"

	parsed, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.UserPassword(username, credential)
	transport := &http.Transport{Proxy: http.ProxyURL(parsed)}
	defer transport.CloseIdleConnections()

	cfg := config.Defaults()
	source := cfg.Sources["avfan"]
	source.MaxRetries = 0
	source.MaxBodyBytes = 1 << 20
	source.Timeout = config.Duration(2 * time.Second)
	cfg.Sources["avfan"] = source
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	fetcher := New(staticProvider{transport: transport, mode: "inherit"}, cfg, logger)

	_, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID: "avfan",
		URL:      "http://redaction-target.example.test/resource",
		Purpose:  "redaction_test",
	})
	if fetchErr == nil {
		t.Fatal("expected proxy authentication failure")
	}
	var classified *Error
	if !errors.As(fetchErr, &classified) || classified.Kind != NetworkError || classified.Status != http.StatusProxyAuthRequired {
		t.Fatalf("unexpected fetch error = %#v", fetchErr)
	}
	if classified.ProxyMode != "inherit" {
		t.Fatalf("proxy mode = %q, want inherit", classified.ProxyMode)
	}
	for _, output := range []string{fetchErr.Error(), logs.String()} {
		if strings.Contains(output, username) || strings.Contains(output, credential) {
			t.Fatalf("proxy credential leaked: %s", output)
		}
	}
	if !strings.Contains(logs.String(), "proxy_mode=inherit") {
		t.Fatalf("fetch log omitted proxy mode: %s", logs.String())
	}
	t.Logf("fetch_error=%q credentials_absent=true proxy_mode=inherit", fetchErr.Error())
}

func TestRequestTimeoutHotUpdateAppliesToNewRequests(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(80 * time.Millisecond)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	provider := &dynamicTimeoutProvider{transport: &http.Transport{}}
	defer provider.transport.CloseIdleConnections()
	provider.timeout.Store(int64(20 * time.Millisecond))
	cfg := config.Defaults()
	source := cfg.Sources["avfan"]
	source.Timeout = config.Duration(time.Second)
	source.MaxRetries = 0
	cfg.Sources["avfan"] = source
	fetcher := New(provider, cfg, nil)
	request := Request{SourceID: "avfan", URL: server.URL}

	if _, err := fetcher.Get(context.Background(), request); err == nil {
		t.Fatal("expected request timeout from runtime proxy settings")
	} else {
		var fetchErr *Error
		if !errors.As(err, &fetchErr) || fetchErr.Kind != NetworkError {
			t.Fatalf("timeout error = %#v", err)
		}
	}

	provider.timeout.Store(int64(500 * time.Millisecond))
	response, err := fetcher.Get(context.Background(), request)
	if err != nil {
		t.Fatalf("request after timeout hot update: %v", err)
	}
	if response.Status != http.StatusOK {
		t.Fatalf("status after timeout hot update = %d", response.Status)
	}
	t.Logf("runtime_timeout=20ms timed_out=true runtime_timeout=500ms succeeded=true")
}

func newTelegramSolverTestFetcher(t *testing.T) *Fetcher {
	t.Helper()
	cfg := config.Defaults()
	source := cfg.Sources["telegram"]
	source.MinInterval = config.Duration(0)
	source.MaxRetries = 0
	source.Timeout = config.Duration(2 * time.Second)
	cfg.Sources["telegram"] = source
	fetcher := New(staticProvider{transport: &http.Transport{}}, cfg, nil)
	t.Cleanup(fetcher.Close)
	return fetcher
}

func TestTelegramChallengeNeverReachesSolver(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><title>Just a moment...</title>cf_chl_opt</html>"))
	}))
	defer server.Close()
	fetcher := newTelegramSolverTestFetcher(t)
	solver := &stubSolver{results: []*SolverResult{{Status: http.StatusOK, Body: []byte("<html>solved content</html>")}}}
	fetcher.SetSolver(solver)

	secret := "123456:path-token"
	_, err := fetcher.Get(context.Background(), Request{
		SourceID: "telegram", Method: http.MethodGet,
		URL:     server.URL + "/bot" + secret + "/getUpdates",
		Purpose: "telegram_poll", NoCache: true, NoSolver: true, NoRedirect: true,
	})
	if err == nil {
		t.Fatal("challenge page was accepted")
	}
	if solver.calls != 0 {
		t.Fatalf("Telegram request reached the solver %d time(s)", solver.calls)
	}
	var fetchErr *Error
	if !errors.As(err, &fetchErr) || fetchErr.Kind != Challenge {
		t.Fatalf("challenge classification = %#v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("challenge error leaked the token: %s", err.Error())
	}
}

func TestTelegramNetworkFailureNeverReachesSolver(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := server.URL
	server.Close()

	fetcher := newTelegramSolverTestFetcher(t)
	solver := &stubSolver{results: []*SolverResult{{Status: http.StatusOK, Body: []byte("<html>solved content</html>")}}}
	fetcher.SetSolver(solver)

	secret := "123456:path-token"
	_, err := fetcher.Get(context.Background(), Request{
		SourceID: "telegram", Method: http.MethodGet,
		URL:     closedURL + "/bot" + secret + "/getUpdates",
		Purpose: "telegram_poll", NoCache: true, NoSolver: true, NoRedirect: true,
	})
	if err == nil {
		t.Fatal("network failure was not reported")
	}
	if solver.calls != 0 {
		t.Fatalf("Telegram network failure reached the solver %d time(s)", solver.calls)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("network error leaked the token: %s", err.Error())
	}
}

func TestTelegramRedirectIsNotFollowed(t *testing.T) {
	var targetHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte("should not be reached"))
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusFound)
	}))
	defer source.Close()

	fetcher := newTelegramSolverTestFetcher(t)
	_, err := fetcher.Get(context.Background(), Request{
		SourceID: "telegram", Method: http.MethodGet,
		URL:     source.URL + "/bot123456:path-token/getUpdates",
		Purpose: "telegram_poll", NoCache: true, NoSolver: true, NoRedirect: true,
	})
	if err == nil {
		t.Fatal("redirect was reported as success")
	}
	if targetHits.Load() != 0 {
		t.Fatalf("Telegram token was replayed to the redirect target %d time(s)", targetHits.Load())
	}
}

func TestCrossOriginRedirectStripsCredentialHeadersAndReferer(t *testing.T) {
	type captured struct {
		authorization string
		cookie        string
		apiKey        string
		referer       string
	}
	got := make(chan captured, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- captured{
			authorization: r.Header.Get("Authorization"),
			cookie:        r.Header.Get("Cookie"),
			apiKey:        r.Header.Get("X-Api-Key"),
			referer:       r.Header.Get("Referer"),
		}
		_, _ = w.Write([]byte("<html>target</html>"))
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/landing", http.StatusFound)
	}))
	defer source.Close()

	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	_, err := fetcher.Get(context.Background(), Request{
		SourceID: "avfan",
		// The query stands in for any credential a source may put in a URL.
		URL:             source.URL + "/resource?api_key=query-secret",
		ProtectRedirect: true,
		Headers: map[string]string{
			"Authorization": "Bearer header-secret",
			"Cookie":        "session=cookie-secret",
			"X-Api-Key":     "custom-header-secret",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case headers := <-got:
		for name, value := range map[string]string{
			"Authorization": headers.authorization,
			"Cookie":        headers.cookie,
			"X-Api-Key":     headers.apiKey,
			"Referer":       headers.referer,
		} {
			if value != "" {
				t.Fatalf("%s crossed origins: %q", name, value)
			}
		}
	case <-time.After(time.Second):
		t.Fatal("redirect target was not reached")
	}
}

func TestSameOriginRedirectKeepsRequestHeaders(t *testing.T) {
	got := make(chan string, 1)
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, server.URL+"/finish", http.StatusFound)
			return
		}
		got <- r.Header.Get("X-Api-Key")
		_, _ = w.Write([]byte("<html>same origin</html>"))
	}))
	defer server.Close()

	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	_, err := fetcher.Get(context.Background(), Request{
		SourceID: "avfan", URL: server.URL + "/start", ProtectRedirect: true,
		Headers: map[string]string{"X-Api-Key": "same-origin-key"},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case key := <-got:
		if key != "same-origin-key" {
			t.Fatalf("same-origin redirect dropped a non-sensitive header: %q", key)
		}
	case <-time.After(time.Second):
		t.Fatal("same-origin redirect was not followed")
	}
}

func TestOrdinaryRedirectKeepsLegacyBehaviorWithoutOptIn(t *testing.T) {
	var targetHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte("<html>legacy target</html>"))
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/landing", http.StatusFound)
	}))
	defer source.Close()

	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	_, err := fetcher.Get(context.Background(), Request{
		SourceID: "avfan", URL: source.URL + "/resource",
	})
	if err != nil {
		t.Fatal(err)
	}
	if targetHits.Load() != 1 {
		t.Fatalf("ordinary source redirect was not followed as before: %d", targetHits.Load())
	}
}

func TestDialGuardDialsTheAddressItValidated(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("cover bytes"))
	}))
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	var dialed atomic.Value
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		dialed.Store(address)
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, serverURL.Host)
	}}
	cfg := config.Defaults()
	source := cfg.Sources["avfan"]
	source.MinInterval = 0
	source.MaxRetries = 0
	source.Timeout = config.Duration(2 * time.Second)
	cfg.Sources["avfan"] = source
	fetcher := New(staticProvider{transport: transport}, cfg, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	defer fetcher.Close()

	guard := func(context.Context, string, string) (string, error) { return serverURL.Host, nil }
	response, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID:  "avfan",
		URL:       "http://target.example.test/resource",
		DialGuard: guard,
	})
	if fetchErr != nil {
		t.Fatal(fetchErr)
	}
	if response.Status != http.StatusOK {
		t.Fatalf("status = %d", response.Status)
	}
	if got, _ := dialed.Load().(string); got != serverURL.Host {
		t.Fatalf("dialed %q, want the validated address %q", got, serverURL.Host)
	}
}

func TestDialGuardRejectsAnUnverifiableProxyRoute(t *testing.T) {
	proxyServer := testproxy.New()
	defer proxyServer.Close()
	parsed, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	source := cfg.Sources["avfan"]
	source.MinInterval = 0
	source.MaxRetries = 0
	source.Timeout = config.Duration(2 * time.Second)
	cfg.Sources["avfan"] = source
	fetcher := New(staticProvider{
		transport: &http.Transport{Proxy: http.ProxyURL(parsed)},
		mode:      "inherit",
	}, cfg, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	defer fetcher.Close()

	var guardCalled atomic.Bool
	_, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID: "avfan",
		URL:      "http://target.example.test/resource",
		DialGuard: func(context.Context, string, string) (string, error) {
			guardCalled.Store(true)
			return "93.184.216.34:80", nil
		},
	})
	var classified *Error
	if !errors.As(fetchErr, &classified) || classified.Kind != NetworkError ||
		!strings.Contains(classified.Message, "cannot be verified") {
		t.Fatalf("proxy route error = %#v", fetchErr)
	}
	if guardCalled.Load() {
		t.Fatal("guard was called even though the proxy receives the hostname")
	}
	if proxyServer.Hits.Load() != 0 {
		t.Fatalf("proxy was contacted despite the policy refusal: %d", proxyServer.Hits.Load())
	}
}

func TestAllowUnverifiedProxyRouteIsAnExplicitPolicy(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxied cover"))
	}))
	defer target.Close()
	proxyServer := testproxy.New()
	defer proxyServer.Close()
	proxyServer.ForwardTarget = target.URL
	parsed, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	source := cfg.Sources["avfan"]
	source.MinInterval = 0
	source.MaxRetries = 0
	source.Timeout = config.Duration(2 * time.Second)
	cfg.Sources["avfan"] = source
	fetcher := New(staticProvider{
		transport: &http.Transport{Proxy: http.ProxyURL(parsed)},
		mode:      "inherit",
	}, cfg, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	defer fetcher.Close()

	response, fetchErr := fetcher.Get(context.Background(), Request{
		SourceID:                  "avfan",
		URL:                       "http://target.example.test/resource",
		DialGuard:                 func(context.Context, string, string) (string, error) { return "93.184.216.34:80", nil },
		AllowUnverifiedProxyRoute: true,
	})
	if fetchErr != nil {
		t.Fatal(fetchErr)
	}
	if response.Status != http.StatusOK || string(response.Body) != "proxied cover" {
		t.Fatalf("status=%d body=%q", response.Status, response.Body)
	}
	if proxyServer.Hits.Load() == 0 {
		t.Fatal("explicit policy did not route through the proxy")
	}
}
