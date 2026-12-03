package fetch

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCacheEnforcesEntryAndByteLimits(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("ETag", `"`+r.URL.RawQuery+`"`)
		_, _ = w.Write([]byte(strings.Repeat("x", 40)))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	fetcher.cacheMaxEntries = 4
	fetcher.cacheMaxBytes = 120
	for index := 0; index < 12; index++ {
		if _, err := fetcher.Get(context.Background(), Request{
			SourceID: "avfan", URL: fmt.Sprintf("%s/?i=%d", server.URL, index),
		}); err != nil {
			t.Fatal(err)
		}
		entries, bytes := fetcher.CacheStats()
		if entries > 4 {
			t.Fatalf("cache entries = %d, want <= 4", entries)
		}
		if bytes > 120 {
			t.Fatalf("cache bytes = %d, want <= 120", bytes)
		}
	}
	if requests.Load() != 12 {
		t.Fatalf("requests = %d", requests.Load())
	}
}

func TestCacheSkipsPOSTAndNoCache(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"always"`)
		_, _ = w.Write([]byte("body"))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	if _, err := fetcher.Get(context.Background(), Request{
		SourceID: "avfan", Method: http.MethodPost, URL: server.URL, Body: []byte("payload"),
	}); err != nil {
		t.Fatal(err)
	}
	if entries, _ := fetcher.CacheStats(); entries != 0 {
		t.Fatalf("POST response entered the cache: entries=%d", entries)
	}
	for index := 0; index < 3; index++ {
		if _, err := fetcher.Get(context.Background(), Request{
			SourceID: "avfan", URL: fmt.Sprintf("%s/?token=secret-%d", server.URL, index), NoCache: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if entries, bytes := fetcher.CacheStats(); entries != 0 || bytes != 0 {
		t.Fatalf("NoCache responses entered the cache: entries=%d bytes=%d", entries, bytes)
	}
}

func TestCacheExpiresAfterTTL(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("ETag", `"ttl"`)
		_, _ = w.Write([]byte("body"))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	fetcher.cacheTTL = 20 * time.Millisecond
	first, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if first.FromCache {
		t.Fatal("first response unexpectedly came from cache")
	}
	deadline := time.Now().Add(time.Second)
	for {
		if entries, bytes := fetcher.CacheStats(); entries == 0 && bytes == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expired body remains in the cache without subsequent requests")
		}
		time.Sleep(5 * time.Millisecond)
	}
	second, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if second.FromCache {
		t.Fatal("expired cache entry was reused")
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, want 2", requests.Load())
	}
}

func TestCacheDropsResponseWithoutValidators(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch call := requests.Add(1); call {
		case 1:
			w.Header().Set("ETag", `"first"`)
		case 2:
			if got := r.Header.Get("If-None-Match"); got != `"first"` {
				t.Errorf("conditional header = %q", got)
			}
		default:
			if got := r.Header.Get("If-None-Match"); got != "" {
				t.Errorf("stale conditional header = %q", got)
			}
		}
		_, _ = w.Write([]byte("body"))
	}))
	defer server.Close()
	fetcher := newTestFetcher(t, 0, 1<<20, 0)
	for call := 1; call <= 3; call++ {
		if _, err := fetcher.Get(context.Background(), Request{SourceID: "avfan", URL: server.URL}); err != nil {
			t.Fatal(err)
		}
		if entries, bytes := fetcher.CacheStats(); call > 1 && (entries != 0 || bytes != 0) {
			t.Fatalf("response without validators was retained: %d entries, %d bytes", entries, bytes)
		}
	}
}
