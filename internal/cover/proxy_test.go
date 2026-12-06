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
	"sync"
	"testing"
	"time"

	"mgb-light/internal/fetch"
)

type stubFetcher struct {
	mu        sync.Mutex
	calls     int
	active    int
	maxActive int
	body      []byte
	status    int
	kind      fetch.Kind
	header    http.Header
	err       error
}

func (s *stubFetcher) Get(_ context.Context, _ fetch.Request) (*fetch.Response, error) {
	s.mu.Lock()
	s.calls++
	s.active++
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
