package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/emby"
	"mgb-light/internal/integrations"
)

// embyScanFixture is a deterministic Emby library endpoint: it serves one page
// per configured library and can fail a library or run a hook before the first
// page, which is enough to exercise partial scans and concurrent arrivals.
type embyScanFixture struct {
	mu        sync.Mutex
	libraries map[string][]emby.Item
	fail      map[string]bool
	onFirst   func(libraryID string)
	fired     map[string]bool
}

func newEmbyScanFixture() *embyScanFixture {
	return &embyScanFixture{
		libraries: map[string][]emby.Item{},
		fail:      map[string]bool{},
		fired:     map[string]bool{},
	}
}

func (f *embyScanFixture) handler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/System/Info" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Id":"fixture","ServerName":"fixture","Version":"4.8.0"}`))
		return
	}
	if strings.HasPrefix(r.URL.Path, "/Items/") {
		id := strings.TrimPrefix(r.URL.Path, "/Items/")
		f.mu.Lock()
		var found *emby.Item
		for _, items := range f.libraries {
			for index := range items {
				if items[index].ID == id {
					item := items[index]
					found = &item
					break
				}
			}
		}
		f.mu.Unlock()
		if found == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeFixtureJSON(w, found)
		return
	}
	if r.URL.Path != "/Items" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	libraryID := r.URL.Query().Get("ParentId")
	start, _ := strconv.Atoi(r.URL.Query().Get("StartIndex"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("Limit"))
	if limit <= 0 {
		limit = 500
	}
	f.mu.Lock()
	if f.fail[libraryID] {
		f.mu.Unlock()
		http.Error(w, "synthetic library failure", http.StatusInternalServerError)
		return
	}
	hook := f.onFirst
	fire := hook != nil && !f.fired[libraryID]
	if fire {
		f.fired[libraryID] = true
	}
	items := append([]emby.Item(nil), f.libraries[libraryID]...)
	f.mu.Unlock()
	if fire {
		hook(libraryID)
	}
	if start > len(items) {
		start = len(items)
	}
	end := start + limit
	if end > len(items) {
		end = len(items)
	}
	writeFixtureJSON(w, map[string]any{
		"Items":            items[start:end],
		"TotalRecordCount": len(items),
	})
}

func writeFixtureJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func newEmbySyncTestApp(t *testing.T, fixture *embyScanFixture, libraryIDs []string) *App {
	t.Helper()
	application, _, _ := newJavDBTestApp(t)
	server := httptest.NewServer(http.HandlerFunc(fixture.handler))
	t.Cleanup(server.Close)
	enabled := true
	if _, err := application.Integrations.Update(context.Background(), integrations.Update{
		EmbyEnabled:      &enabled,
		EmbyURL:          server.URL,
		EmbyAPIKey:       "synthetic-emby-api-key",
		EmbyWebhookToken: "synthetic-webhook-token",
		EmbyLibraryIDs:   libraryIDs,
	}); err != nil {
		t.Fatal(err)
	}
	return application
}

func TestEmbyScopeNarrowingNeverRemovesUnscannedLibrary(t *testing.T) {
	fixture := newEmbyScanFixture()
	fixture.libraries["lib-a"] = []emby.Item{
		{ID: "emby-a1", Name: "AAA-001", Type: "Movie", Path: "/media/AAA-001.mkv"},
	}
	fixture.libraries["lib-b"] = []emby.Item{
		{ID: "emby-b1", Name: "BBB-001", Type: "Movie", Path: "/media/BBB-001.mkv"},
	}
	application := newEmbySyncTestApp(t, fixture, []string{"lib-a", "lib-b"})
	ctx := context.Background()

	first, err := application.SyncEmby(ctx)
	if err != nil || first.Run.Status != "completed" {
		t.Fatalf("first sync = %#v err=%v", first, err)
	}

	// Narrow the scope to lib-a. The first narrowed run defers because the
	// baseline covered a wider scope; the next identical run trusts its
	// predecessor but must still never touch lib-b.
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		EmbyLibraryIDs: []string{"lib-a"},
	}); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 2; round++ {
		result, err := application.SyncEmby(ctx)
		if err != nil {
			t.Fatalf("narrowed sync %d: %v", round, err)
		}
		if result.Run.Status != "completed" {
			t.Fatalf("narrowed sync %d status = %q", round, result.Run.Status)
		}
	}
	storedB, err := application.Store.EmbyItemByEmbyID(ctx, "emby-b1")
	if err != nil {
		t.Fatal(err)
	}
	if storedB.Status != "active" {
		t.Fatalf("item outside the narrowed scope was removed: %#v", storedB)
	}
	storedA, err := application.Store.EmbyItemByEmbyID(ctx, "emby-a1")
	if err != nil || storedA.Status != "active" {
		t.Fatalf("scanned item = %#v err=%v", storedA, err)
	}
}

func TestEmbyPartialScanIsNeverABaseline(t *testing.T) {
	fixture := newEmbyScanFixture()
	fixture.libraries["lib-a"] = []emby.Item{
		{ID: "emby-a1", Name: "AAA-001", Type: "Movie", Path: "/media/AAA-001.mkv"},
	}
	fixture.libraries["lib-b"] = []emby.Item{
		{ID: "emby-b1", Name: "BBB-001", Type: "Movie", Path: "/media/BBB-001.mkv"},
	}
	fixture.fail["lib-b"] = true
	application := newEmbySyncTestApp(t, fixture, []string{"lib-a", "lib-b"})
	ctx := context.Background()

	result, err := application.SyncEmby(ctx)
	if err == nil {
		t.Fatal("a partial scan was reported as a clean success")
	}
	if result == nil || result.Run.Status != "partial" {
		t.Fatalf("partial run = %#v", result)
	}
	if len(result.Run.LibraryIDs) != 1 || result.Run.LibraryIDs[0] != "lib-a" {
		t.Fatalf("partial run scope = %#v", result.Run.LibraryIDs)
	}
	if result.Run.Error == "" {
		t.Fatal("partial run did not record a redacted error")
	}
	_, scopeKnown, hasPrevious, err := application.Store.PreviousCompletedEmbySyncLibraries(ctx, result.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hasPrevious {
		t.Fatalf("a partial run became a baseline: scopeKnown=%v", scopeKnown)
	}
}

func TestEmbyConcurrentWebhookArrivalSurvivesStaleScan(t *testing.T) {
	fixture := newEmbyScanFixture()
	fixture.libraries["lib-a"] = []emby.Item{
		{ID: "emby-a1", Name: "AAA-001", Type: "Movie", Path: "/media/AAA-001.mkv"},
	}
	application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
	ctx := context.Background()
	if _, err := application.SyncEmby(ctx); err != nil {
		t.Fatal(err)
	}

	// The arrival is persisted after the second reconciliation starts but before
	// its removal pass. The scan never sees it, so only the started-at guard can
	// keep it from being recorded as a user deletion. Writing the snapshot
	// directly keeps the fixture free of a nested HTTP request against the same
	// single-slot source limiter.
	fixture.mu.Lock()
	fixture.onFirst = func(libraryID string) {
		if libraryID != "lib-a" {
			return
		}
		if err := application.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "emby-webhook-during-scan", Name: "DDD-001",
			Path: "/media/DDD-001.mkv", Code: "DDD-001", LibraryID: "lib-a",
		}); err != nil {
			t.Errorf("webhook arrival during scan: %v", err)
		}
	}
	fixture.mu.Unlock()
	result, err := application.SyncEmby(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Run.Status != "completed" || result.Run.RemovedItems != 0 {
		t.Fatalf("run removed items during a concurrent arrival: %#v", result.Run)
	}
	stored, err := application.Store.EmbyItemByEmbyID(ctx, "emby-webhook-during-scan")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != "active" {
		t.Fatalf("concurrent webhook arrival was marked %q", stored.Status)
	}
}
