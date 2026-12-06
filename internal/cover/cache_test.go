package cover

import (
	"bytes"
	"testing"
)

func TestMediaCacheIsolatesCandidates(t *testing.T) {
	cache := NewMediaCache(t.TempDir())
	first, err := cache.Put("movie-a", "candidate-one", "image/jpeg", 10, 15, []byte("first-image"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Put("movie-a", "candidate-two", "image/png", 20, 30, []byte("second-image")); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Put("movie-b", "candidate-one", "image/jpeg", 5, 5, []byte("other-movie")); err != nil {
		t.Fatal(err)
	}
	data, meta, ok := cache.Get("movie-a", "candidate-one")
	if !ok || string(data) != "first-image" || meta.Width != first.Width || meta.Height != 15 {
		t.Fatalf("first candidate = %q %#v ok=%v", data, meta, ok)
	}
	data, _, ok = cache.Get("movie-a", "candidate-two")
	if !ok || string(data) != "second-image" {
		t.Fatalf("second candidate = %q ok=%v", data, ok)
	}
	data, _, ok = cache.Get("movie-b", "candidate-one")
	if !ok || string(data) != "other-movie" {
		t.Fatalf("movie isolation = %q ok=%v", data, ok)
	}
	if info, ok := cache.Info("movie-a", "candidate-two"); !ok || info.ContentType != "image/png" {
		t.Fatalf("info = %#v ok=%v", info, ok)
	}
}

func TestMediaCachePrunesLeastRecentlyUsed(t *testing.T) {
	cache := NewMediaCache(t.TempDir())
	cache.MaxEntries = 2
	cache.MaxBytes = 1 << 20
	payload := bytes.Repeat([]byte("x"), 64)
	for _, candidate := range []string{"one", "two", "three"} {
		if _, err := cache.Put("movie", candidate, "image/jpeg", 1, 1, payload); err != nil {
			t.Fatal(err)
		}
	}
	// MaxEntries=2 prunes to 80% (one entry), so the newest survives and the
	// oldest disappears.
	if _, _, ok := cache.Get("movie", "one"); ok {
		t.Fatal("oldest candidate was not pruned")
	}
	if _, _, ok := cache.Get("movie", "three"); !ok {
		t.Fatal("newest candidate was pruned")
	}
}

func TestMediaCacheRejectsEmptyPut(t *testing.T) {
	cache := NewMediaCache(t.TempDir())
	if _, err := cache.Put("movie", "candidate", "image/jpeg", 1, 1, nil); err == nil {
		t.Fatal("empty image was cached")
	}
}

func TestMediaCacheCountsFirstWriteOnceAndOverwriteByDelta(t *testing.T) {
	cache := NewMediaCache(t.TempDir())
	if _, err := cache.Put("movie", "candidate", "image/jpeg", 4, 6, []byte("123456")); err != nil {
		t.Fatal(err)
	}
	if cache.total != 6 {
		t.Fatalf("first write counted %d bytes, want 6", cache.total)
	}
	if _, err := cache.Put("movie", "candidate", "image/jpeg", 4, 6, []byte("123")); err != nil {
		t.Fatal(err)
	}
	if cache.total != 3 {
		t.Fatalf("overwrite left total at %d, want 3", cache.total)
	}
	// A fresh process indexes the same key once, not once per writer.
	reloaded := NewMediaCache(cache.Dir)
	if _, err := reloaded.Put("movie", "candidate", "image/jpeg", 4, 6, []byte("12345")); err != nil {
		t.Fatal(err)
	}
	if reloaded.total != 5 {
		t.Fatalf("reloaded cache total = %d, want 5", reloaded.total)
	}
}
