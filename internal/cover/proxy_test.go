package cover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"mgb-light/internal/fetch"
)

type stubFetcher struct {
	mu          sync.Mutex
	calls       int
	active      int
	maxActive   int
	body        []byte
	status      int
	kind        fetch.Kind
	header      http.Header
	err         error
	lastRequest fetch.Request
}

func (s *stubFetcher) Get(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	s.mu.Lock()
	s.calls++
	s.active++
	s.lastRequest = request
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
	}()
	time.Sleep(2 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	status := s.status
	if status == 0 {
		status = http.StatusOK
	}
	kind := s.kind
	if kind == "" {
		kind = fetch.OK
	}
	return &fetch.Response{Status: status, Kind: kind, Body: append([]byte(nil), s.body...), Header: s.header.Clone()}, nil
}

func (s *stubFetcher) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *stubFetcher) peak() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxActive
}

func (s *stubFetcher) request() fetch.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastRequest
}

func pngBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	source := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			source.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 90, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, source); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func newTestProxy(fetcher Fetcher) *Proxy {
	return &Proxy{
		Fetcher:      fetcher,
		Cache:        NewMediaCache(""),
		Concurrency:  4,
		AllowPrivate: true,
		Headers:      func(string, string, string) map[string]string { return nil },
	}
}

func TestProxyFetchesValidatesAndCaches(t *testing.T) {
	fetcher := &stubFetcher{body: pngBytes(t, 40, 60)}
	proxy := newTestProxy(fetcher)
	proxy.Cache = NewMediaCache(t.TempDir())
	result, err := proxy.Fetch(context.Background(), "movie", "candidate", "avfan", "https://img.test/a.png", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.ContentType != "image/png" || result.Width != 40 || result.Height != 60 {
		t.Fatalf("result = %#v", result)
	}
	if fetcher.callCount() != 1 {
		t.Fatalf("calls = %d", fetcher.callCount())
	}
	second, err := proxy.Fetch(context.Background(), "movie", "candidate", "avfan", "https://img.test/a.png", "")
	if err != nil {
		t.Fatal(err)
	}
	if !second.FromCache || fetcher.callCount() != 1 {
		t.Fatalf("second fetch was not served from cache: %#v calls=%d", second, fetcher.callCount())
	}
}

func TestProxyKeepsCandidateVersionsSeparate(t *testing.T) {
	fetcher := &stubFetcher{body: pngBytes(t, 12, 18)}
	proxy := newTestProxy(fetcher)
	proxy.Cache = NewMediaCache(t.TempDir())
	if _, err := proxy.Fetch(context.Background(), "movie", "one", "avfan", "https://img.test/a.png", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := proxy.Fetch(context.Background(), "movie", "two", "avfan", "https://img.test/b.png", ""); err != nil {
		t.Fatal(err)
	}
	if fetcher.callCount() != 2 {
		t.Fatalf("distinct candidates shared a cache entry: calls=%d", fetcher.callCount())
	}
}

func TestProxyRejectsInvalidResponses(t *testing.T) {
	proxy := newTestProxy(&stubFetcher{body: []byte("not an image"), header: http.Header{"Content-Type": []string{"text/plain"}}})
	proxy.Cache = NewMediaCache(t.TempDir())
	if _, err := proxy.Fetch(context.Background(), "movie", "candidate", "avfan", "https://img.test/a.jpg", ""); err == nil {
		t.Fatal("non-image response was accepted")
	}
	status, _ := proxy.Status("movie", "candidate")
	if status != "failed" {
		t.Fatalf("status = %q", status)
	}
}

func TestProxyRejectsOversizedPixelCount(t *testing.T) {
	fetcher := &stubFetcher{body: pngBytes(t, 40, 60)}
	proxy := newTestProxy(fetcher)
	proxy.Cache = NewMediaCache(t.TempDir())
	proxy.MaxPixels = 100
	if _, err := proxy.Fetch(context.Background(), "movie", "candidate", "avfan", "https://img.test/a.png", ""); err == nil {
		t.Fatal("oversized image was accepted")
	}
}

func TestProxyRejectsOversizedBody(t *testing.T) {
	fetcher := &stubFetcher{body: pngBytes(t, 40, 60)}
	proxy := newTestProxy(fetcher)
	proxy.Cache = NewMediaCache(t.TempDir())
	proxy.MaxBytes = 8
	if _, err := proxy.Fetch(context.Background(), "movie", "candidate", "avfan", "https://img.test/a.png", ""); err == nil {
		t.Fatal("oversized body was accepted")
	}
}

func TestProxyBoundsConcurrentUpstreamFetches(t *testing.T) {
	fetcher := &stubFetcher{body: pngBytes(t, 10, 15)}
	proxy := newTestProxy(fetcher)
	proxy.Cache = NewMediaCache(t.TempDir())
	proxy.Concurrency = 2
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, _ = proxy.Fetch(context.Background(), "movie", fmt.Sprintf("candidate-%d", index), "avfan", "https://img.test/a.png", "")
		}(i)
	}
	wg.Wait()
	if fetcher.peak() > 2 {
		t.Fatalf("peak concurrency = %d, want <= 2", fetcher.peak())
	}
	if fetcher.callCount() != 8 {
		t.Fatalf("calls = %d, want 8", fetcher.callCount())
	}
}

func TestProxyRejectsMissingTarget(t *testing.T) {
	proxy := newTestProxy(&stubFetcher{})
	if _, err := proxy.Fetch(context.Background(), "movie", "candidate", "avfan", "", ""); err == nil {
		t.Fatal("empty URL was accepted")
	}
	if _, err := proxy.Fetch(context.Background(), "", "candidate", "avfan", "https://img.test/a.png", ""); err == nil {
		t.Fatal("empty movie id was accepted")
	}
}

func TestProxyReportsUpstreamFailure(t *testing.T) {
	proxy := newTestProxy(&stubFetcher{status: http.StatusInternalServerError, kind: fetch.NetworkError, err: errors.New("boom")})
	proxy.Cache = NewMediaCache(t.TempDir())
	if _, err := proxy.Fetch(context.Background(), "movie", "candidate", "avfan", "https://img.test/a.png", ""); err == nil {
		t.Fatal("upstream failure was reported as success")
	}
}

func TestProxyCoalescesConcurrentCandidateRequests(t *testing.T) {
	fetcher := &stubFetcher{body: pngBytes(t, 30, 45)}
	proxy := newTestProxy(fetcher)
	proxy.Cache = NewMediaCache(t.TempDir())
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]FetchResult, 8)
	errs := make([]error, 8)
	for index := 0; index < len(results); index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			results[index], errs[index] = proxy.Fetch(context.Background(), "movie", "same", "avfan", "https://img.test/same.png", "")
		}(index)
	}
	close(start)
	wg.Wait()
	for index := range results {
		if errs[index] != nil {
			t.Fatalf("fetch %d failed: %v", index, errs[index])
		}
		if results[index].Width != 30 || results[index].Height != 45 {
			t.Fatalf("fetch %d result = %#v", index, results[index])
		}
	}
	if calls := fetcher.callCount(); calls != 1 {
		t.Fatalf("same candidate was fetched %d times", calls)
	}
}

func TestProxyStatusReadsOnlyCacheMetadata(t *testing.T) {
	fetcher := &stubFetcher{body: pngBytes(t, 10, 15)}
	proxy := newTestProxy(fetcher)
	proxy.Cache = NewMediaCache(t.TempDir())
	if _, err := proxy.Fetch(context.Background(), "movie", "candidate", "avfan", "https://img.test/meta.png", ""); err != nil {
		t.Fatal(err)
	}
	imagePath, _ := proxy.Cache.path("movie", "candidate")
	if err := os.Remove(imagePath); err != nil {
		t.Fatal(err)
	}
	// The status is a metadata read; a missing image body does not turn it into
	// a failure. Fetch then revalidates and downloads the image again.
	if status, meta := proxy.Status("movie", "candidate"); status != "ready" || meta.Width != 10 {
		t.Fatalf("status = %q meta = %#v", status, meta)
	}
	result, err := proxy.Fetch(context.Background(), "movie", "candidate", "avfan", "https://img.test/meta.png", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.FromCache || fetcher.callCount() != 2 {
		t.Fatalf("missing body was not refetched: %#v calls=%d", result, fetcher.callCount())
	}
}

func TestProxyAcceptsWebPHeaders(t *testing.T) {
	body := testWebPHeader(800, 600)
	fetcher := &stubFetcher{
		body:   body,
		header: http.Header{"Content-Type": []string{"image/webp"}},
	}
	proxy := newTestProxy(fetcher)
	proxy.Cache = NewMediaCache(t.TempDir())
	result, err := proxy.Fetch(context.Background(), "movie", "webp", "sehuatang", "https://img.test/legacy.webp", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.ContentType != "image/webp" || result.Width != 800 || result.Height != 600 {
		t.Fatalf("webp result = %#v", result)
	}
	if data, meta, ok := proxy.Cache.Get("movie", "webp"); !ok || meta.ContentType != "image/webp" || len(data) != len(body) {
		t.Fatalf("webp was not cached: %#v", meta)
	}
}

func testWebPHeader(width, height int) []byte {
	body := make([]byte, 30)
	copy(body[0:4], "RIFF")
	copy(body[8:12], "WEBP")
	copy(body[12:16], "VP8X")
	// Chunk size is 10 bytes: 4 flags/reserved plus 3-byte width and height.
	body[19] = 10
	widthMinusOne := uint32(width - 1)
	heightMinusOne := uint32(height - 1)
	body[24] = byte(widthMinusOne)
	body[25] = byte(widthMinusOne >> 8)
	body[26] = byte(widthMinusOne >> 16)
	body[27] = byte(heightMinusOne)
	body[28] = byte(heightMinusOne >> 8)
	body[29] = byte(heightMinusOne >> 16)
	return body
}

func TestProxyFailureCacheHasHardCap(t *testing.T) {
	proxy := newTestProxy(&stubFetcher{})
	proxy.Cache = NewMediaCache(t.TempDir())
	for index := 0; index < maxFailureEntries+512; index++ {
		proxy.recordFailure("movie", fmt.Sprintf("candidate-%d", index), "boom")
	}
	proxy.failMu.Lock()
	size := len(proxy.failures)
	proxy.failMu.Unlock()
	if size > maxFailureEntries {
		t.Fatalf("failure cache grew past its cap: %d", size)
	}
}

func TestProxyRequestsVerifiedProxyTunnelWithCoverLookup(t *testing.T) {
	fetcher := &stubFetcher{body: pngBytes(t, 20, 30)}
	proxy := newTestProxy(fetcher)
	proxy.AllowPrivate = false
	proxy.Cache = NewMediaCache(t.TempDir())
	var lookupCalls int
	proxy.Lookup = func(_ context.Context, network, host string) ([]netip.Addr, error) {
		lookupCalls++
		if network != "ip" || host != "img.example" {
			return nil, errors.New("unexpected lookup")
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	if _, err := proxy.Fetch(context.Background(), "movie", "candidate", "avfan", "https://img.example/a.png", ""); err != nil {
		t.Fatal(err)
	}
	request := fetcher.request()
	if !request.VerifiedProxyTunnel {
		t.Fatal("cover request did not enable the verified proxy tunnel")
	}
	if request.AllowUnverifiedProxyRoute {
		t.Fatal("cover request fell back to the unverified proxy policy")
	}
	if !request.StripCredentialsOnProxy {
		t.Fatal("cover request stopped stripping credentials on proxied routes")
	}
	if request.URLGuard == nil || request.DialGuard == nil {
		t.Fatal("cover request is missing its guards")
	}
	target, _ := url.Parse("https://img.example/a.png")
	if err := request.URLGuard(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	if lookupCalls == 0 {
		t.Fatal("URL guard used the system resolver instead of the cover lookup")
	}
	dialed, err := request.DialGuard(context.Background(), "tcp", "img.example:443")
	if err != nil {
		t.Fatal(err)
	}
	if dialed != "93.184.216.34:443" {
		t.Fatalf("dial guard returned %q", dialed)
	}

	proxy.Lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("198.18.0.44")}, nil
	}
	fetcher2 := &stubFetcher{body: pngBytes(t, 20, 30)}
	proxy2 := newTestProxy(fetcher2)
	proxy2.AllowPrivate = false
	proxy2.Cache = NewMediaCache(t.TempDir())
	proxy2.Lookup = proxy.Lookup
	if _, err := proxy2.Fetch(context.Background(), "movie", "candidate", "avfan", "https://img.example/a.png", ""); err != nil {
		t.Fatal(err)
	}
	fakeTarget, _ := url.Parse("https://img.example/a.png")
	if err := fetcher2.request().URLGuard(context.Background(), fakeTarget); err == nil {
		t.Fatal("cover guard accepted the fake-IP resolver answer")
	}
}
