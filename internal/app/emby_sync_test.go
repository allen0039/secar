package app

import (
	"context"
	"encoding/json"
	"fmt"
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
	afterPage func(libraryID string)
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
	afterPage := f.afterPage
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
	if afterPage != nil {
		afterPage(libraryID)
	}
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

func TestEmbyTrustedBaselineRequiresNonAnomalousCompleteScan(t *testing.T) {
	t.Run("first complete scan of a new scope is trusted", func(t *testing.T) {
		fixture := newEmbyScanFixture()
		fixture.libraries["lib-a"] = []emby.Item{
			{ID: "emby-base-1", Name: "BASE-001", Type: "Movie", Path: "/media/BASE-001.mkv"},
		}
		application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
		ctx := context.Background()
		result, err := application.SyncEmby(ctx)
		if err != nil || result.Run.Status != "completed" {
			t.Fatalf("first sync = %#v err=%v", result, err)
		}
		if !result.Run.TrustedBaseline {
			t.Fatalf("complete first scan was not trusted: %#v", result.Run)
		}
		if ready, reason := application.EmbyScopeBaselineReady(ctx); !ready {
			t.Fatalf("complete first scan left the scope unready: %s", reason)
		}
	})

	t.Run("abnormal empty scan is not a baseline", func(t *testing.T) {
		fixture := newEmbyScanFixture()
		application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
		ctx := context.Background()
		// Only a webhook-observed row exists; the library scan then returns an
		// empty page. That must not be able to declare the library empty.
		if err := application.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "emby-webhook-only-1", Name: "WEB-001", Code: "WEB-001",
			LibraryID: "lib-a", Status: "active",
			ConnectionFingerprint: application.EmbyConnectionFingerprint(),
		}); err != nil {
			t.Fatal(err)
		}
		result, err := application.SyncEmby(ctx)
		if err != nil || result.Run.Status != "completed" {
			t.Fatalf("empty sync = %#v err=%v", result, err)
		}
		if !result.BreakerTripped {
			t.Fatalf("empty scan did not trip the removal breaker: %#v", result.Run)
		}
		if result.Run.TrustedBaseline {
			t.Fatalf("abnormal empty scan became a trusted baseline: %#v", result.Run)
		}
		if ready, reason := application.EmbyScopeBaselineReady(ctx); ready {
			t.Fatalf("abnormal empty scan unlocked the scope (reason=%q)", reason)
		}
	})

	t.Run("first scan that loses most of a known library is not a baseline", func(t *testing.T) {
		fixture := newEmbyScanFixture()
		for index := 0; index < 5; index++ {
			fixture.libraries["lib-a"] = append(fixture.libraries["lib-a"], emby.Item{
				ID: fmt.Sprintf("emby-seen-%d", index), Name: fmt.Sprintf("SEEN-%03d", index),
				Type: "Movie", Path: fmt.Sprintf("/media/SEEN-%03d.mkv", index),
			})
		}
		application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
		ctx := context.Background()
		// Forty items were observed through webhooks for this exact connection and
		// scope, but this first scan only returns five. Having no previous run must
		// not let a mass disappearance through as a trusted baseline.
		for index := 0; index < 40; index++ {
			if err := application.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
				EmbyID: fmt.Sprintf("emby-known-%d", index),
				Name:   fmt.Sprintf("KNOWN-%03d", index), Code: fmt.Sprintf("KNOWN-%03d", index),
				LibraryID: "lib-a", Status: "active",
				ConnectionFingerprint: application.EmbyConnectionFingerprint(),
			}); err != nil {
				t.Fatal(err)
			}
		}
		result, err := application.SyncEmby(ctx)
		if err != nil || result.Run.Status != "completed" {
			t.Fatalf("first sync = %#v err=%v", result, err)
		}
		if !result.BreakerTripped {
			t.Fatalf("first-scan mass loss did not trip the removal breaker: %#v", result.Run)
		}
		if result.Run.TrustedBaseline {
			t.Fatalf("first-scan mass loss became a trusted baseline: %#v", result.Run)
		}
		if ready, reason := application.EmbyScopeBaselineReady(ctx); ready {
			t.Fatalf("first-scan mass loss unlocked the scope (reason=%q)", reason)
		}
	})

	t.Run("genuinely empty library is trusted", func(t *testing.T) {
		fixture := newEmbyScanFixture()
		application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
		ctx := context.Background()
		result, err := application.SyncEmby(ctx)
		if err != nil || result.Run.Status != "completed" {
			t.Fatalf("empty-library sync = %#v err=%v", result, err)
		}
		if !result.Run.TrustedBaseline {
			t.Fatalf("a legal empty library was not trusted: %#v", result.Run)
		}
		if ready, reason := application.EmbyScopeBaselineReady(ctx); !ready {
			t.Fatalf("legal empty library left the scope unready: %s", reason)
		}
	})
}

// A scan is only proof of absence for the configuration period it ran in.
// Switching A→B→A without ever scanning B must not make A's old scan unlock the
// scope again; a fresh complete scan of A does.
func TestEmbyBaselineDoesNotSurviveConfigurationRoundTrip(t *testing.T) {
	fixture := newEmbyScanFixture()
	fixture.libraries["lib-a"] = []emby.Item{
		{ID: "emby-a-rt", Name: "RT-001", Type: "Movie", Path: "/media/RT-001.mkv"},
	}
	application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
	ctx := context.Background()
	baseURL := application.EffectiveEmbySettings().BaseURL
	if result, err := application.SyncEmby(ctx); err != nil || !result.Run.TrustedBaseline {
		t.Fatalf("baseline sync = %#v err=%v", result, err)
	}
	if ready, reason := application.EmbyScopeBaselineReady(ctx); !ready {
		t.Fatalf("baseline scope is not ready: %s", reason)
	}

	// Switch to B and back before B is ever scanned.
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		EmbyURL: "http://emby-b.roundtrip.test",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		EmbyURL: baseURL,
	}); err != nil {
		t.Fatal(err)
	}
	if ready, reason := application.EmbyScopeBaselineReady(ctx); ready {
		t.Fatalf("round-tripped configuration reused an old scan (reason=%q)", reason)
	}
	if result, err := application.SyncEmby(ctx); err != nil || !result.Run.TrustedBaseline {
		t.Fatalf("fresh scan after round trip = %#v err=%v", result, err)
	}
	if ready, reason := application.EmbyScopeBaselineReady(ctx); !ready {
		t.Fatalf("fresh scan did not restore readiness: %s", reason)
	}

	// Disabling Emby imposes no Emby-based decision; re-enabling starts a new
	// period and requires its own complete scan.
	disabled := false
	if _, err := application.Integrations.Update(ctx, integrations.Update{EmbyEnabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if ready, reason := application.EmbyScopeBaselineReady(ctx); !ready {
		t.Fatalf("disabled Emby was not ready: %s", reason)
	}
	enabled := true
	if _, err := application.Integrations.Update(ctx, integrations.Update{EmbyEnabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	if ready, reason := application.EmbyScopeBaselineReady(ctx); ready {
		t.Fatalf("re-enabled Emby reused an old scan (reason=%q)", reason)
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

// A scan page belongs to the configuration period it was fetched in. Switching
// A→B→A while the page is in flight restores the fingerprint and scope but not
// the period, so the stale page must not keep writing rows or become a baseline.
func TestEmbyScanAbortsWhenConfigurationChangesMidRun(t *testing.T) {
	fixture := newEmbyScanFixture()
	fixture.libraries["lib-a"] = []emby.Item{
		{ID: "emby-mid-1", Name: "MID-001", Type: "Movie", Path: "/media/MID-001.mkv"},
	}
	application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
	ctx := context.Background()
	baseURL := application.EffectiveEmbySettings().BaseURL
	fixture.mu.Lock()
	fixture.onFirst = func(libraryID string) {
		if libraryID != "lib-a" {
			return
		}
		if _, err := application.Integrations.Update(ctx, integrations.Update{
			EmbyURL: "http://emby-midscan.test",
		}); err != nil {
			t.Errorf("switch away during scan: %v", err)
			return
		}
		if _, err := application.Integrations.Update(ctx, integrations.Update{
			EmbyURL: baseURL,
		}); err != nil {
			t.Errorf("switch back during scan: %v", err)
		}
	}
	fixture.mu.Unlock()
	result, err := application.SyncEmby(ctx)
	if err == nil {
		t.Fatalf("mid-scan configuration change was ignored: %#v", result)
	}
	if result.Run.Status != "partial" {
		t.Fatalf("mid-scan configuration change status = %q, want partial", result.Run.Status)
	}
	if result.Run.TrustedBaseline {
		t.Fatalf("mid-scan configuration change became a baseline: %#v", result.Run)
	}
	if ready, reason := application.EmbyScopeBaselineReady(ctx); ready {
		t.Fatalf("mid-scan configuration change unlocked the scope (reason=%q)", reason)
	}
}

func TestEmbyConnectionSwitchKeepsOldServerItems(t *testing.T) {
	oldFixture := newEmbyScanFixture()
	oldFixture.libraries["lib-a"] = []emby.Item{
		{ID: "emby-old-1", Name: "OLD-001", Type: "Movie", Path: "/media/OLD-001.mkv"},
		{ID: "emby-old-2", Name: "OLD-002", Type: "Movie", Path: "/media/OLD-002.mkv"},
	}
	application := newEmbySyncTestApp(t, oldFixture, []string{"lib-a"})
	ctx := context.Background()
	if result, err := application.SyncEmby(ctx); err != nil || result.Run.Status != "completed" {
		t.Fatalf("baseline sync = %#v err=%v", result, err)
	}

	// Point the same configured scope at a different Emby server: the library
	// id and item ids look alike, but the connection fingerprint differs.
	newFixture := newEmbyScanFixture()
	newFixture.libraries["lib-a"] = []emby.Item{
		{ID: "emby-new-1", Name: "NEW-001", Type: "Movie", Path: "/media/NEW-001.mkv"},
	}
	server := httptest.NewServer(http.HandlerFunc(newFixture.handler))
	t.Cleanup(server.Close)
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		EmbyURL: server.URL,
	}); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 2; round++ {
		result, err := application.SyncEmby(ctx)
		if err != nil || result.Run.Status != "completed" {
			t.Fatalf("switched sync %d = %#v err=%v", round, result, err)
		}
	}
	storedOld, err := application.Store.EmbyItemByEmbyID(ctx, "emby-old-2")
	if err != nil {
		t.Fatal(err)
	}
	if storedOld.Status != "active" {
		t.Fatalf("item from the previous Emby connection was marked %q", storedOld.Status)
	}
	storedNew, err := application.Store.EmbyItemByEmbyID(ctx, "emby-new-1")
	if err != nil || storedNew.Status != "active" {
		t.Fatalf("new connection item = %#v err=%v", storedNew, err)
	}
}

func TestEmbyAnomalousDecreaseUsesScannedScopeDenominator(t *testing.T) {
	fixture := newEmbyScanFixture()
	for index := 0; index < 40; index++ {
		code := fmt.Sprintf("AAA-%03d", index)
		fixture.libraries["lib-a"] = append(fixture.libraries["lib-a"], emby.Item{
			ID: fmt.Sprintf("emby-a-%02d", index), Name: code, Type: "Movie",
			Path: "/media/" + code + ".mkv",
		})
	}
	application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
	ctx := context.Background()
	if result, err := application.SyncEmby(ctx); err != nil || result.Run.Status != "completed" {
		t.Fatalf("baseline sync = %#v err=%v", result, err)
	}

	// A large unmonitored library must not dilute the anomaly denominator.
	fingerprint := embyConnectionFingerprint(application.EffectiveEmbySettings())
	for index := 0; index < 200; index++ {
		item := &domain.EmbyItem{
			EmbyID: fmt.Sprintf("emby-b-%03d", index), Name: fmt.Sprintf("BBB-%03d", index),
			Path: fmt.Sprintf("/media/BBB-%03d.mkv", index), LibraryID: "lib-b",
			ConnectionFingerprint: fingerprint,
		}
		if err := application.Store.UpsertEmbyItem(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	// The monitored library suddenly reports only five of its forty items.
	fixture.mu.Lock()
	fixture.libraries["lib-a"] = fixture.libraries["lib-a"][:5]
	fixture.mu.Unlock()
	result, err := application.SyncEmby(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !result.BreakerTripped || result.Run.RemovedItems != 0 {
		t.Fatalf("anomalous decrease was not deferred: %#v", result.Run)
	}
	if result.Run.TrustedBaseline {
		t.Fatalf("an anomalous decrease became a trusted baseline: %#v", result.Run)
	}
	if global, err := application.Store.ActiveEmbyItemCount(ctx); err != nil || global < 200 {
		t.Fatalf("global active count = %d err=%v; the test would not distinguish the scoped denominator", global, err)
	}
	scoped, err := application.Store.ActiveEmbyItemCountForConnection(ctx, fingerprint, []string{"lib-a"})
	if err != nil || scoped != 40 {
		t.Fatalf("scoped active count = %d err=%v, want 40", scoped, err)
	}
	stored, err := application.Store.EmbyItemByEmbyID(ctx, "emby-a-39")
	if err != nil || stored.Status != "active" {
		t.Fatalf("item beyond the short scan = %#v err=%v", stored, err)
	}
}

func TestEmbyCancellationAfterFinalPageIsNotABaseline(t *testing.T) {
	fixture := newEmbyScanFixture()
	fixture.libraries["lib-a"] = []emby.Item{
		{ID: "emby-cancel-1", Name: "CAN-001", Type: "Movie", Path: "/media/CAN-001.mkv"},
	}
	application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fixture.mu.Lock()
	fixture.afterPage = func(libraryID string) {
		if libraryID == "lib-a" {
			cancel()
		}
	}
	fixture.mu.Unlock()
	result, err := application.SyncEmby(ctx)
	if err == nil {
		t.Fatal("a canceled run was reported as a clean success")
	}
	if result == nil || result.Run.Status == "completed" || result.Run.Status == "" {
		t.Fatalf("canceled run = %#v", result)
	}
	_, _, hasPrevious, err := application.Store.PreviousCompletedEmbySyncLibraries(context.Background(), result.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hasPrevious {
		t.Fatal("a canceled run became a completed baseline")
	}
}

func TestEmbyStalePageNeverResurrectsWebhookRemoval(t *testing.T) {
	fixture := newEmbyScanFixture()
	fixture.libraries["lib-a"] = []emby.Item{
		{ID: "emby-race-1", Name: "RACE-001", Type: "Movie", Path: "/media/RACE-001.mkv"},
	}
	application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
	ctx := context.Background()
	if result, err := application.SyncEmby(ctx); err != nil || result.Run.Status != "completed" {
		t.Fatalf("baseline sync = %#v err=%v", result, err)
	}
	// The page containing the item was fetched before this removal callback,
	// but the item is processed after it. The older page must not undo it.
	fixture.mu.Lock()
	fixture.fired = map[string]bool{}
	fixture.onFirst = func(libraryID string) {
		if libraryID != "lib-a" {
			return
		}
		if _, err := application.IngestEmbyWebhook(ctx, &emby.WebhookEvent{
			Event: "library.deleted",
			Item: emby.Item{
				ID: "emby-race-1", Name: "RACE-001", Type: "Movie", LibraryID: "lib-a",
			},
		}); err != nil {
			t.Errorf("webhook removal during scan: %v", err)
		}
	}
	fixture.mu.Unlock()
	result, err := application.SyncEmby(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Run.Status != "completed" {
		t.Fatalf("race sync status = %q", result.Run.Status)
	}
	stored, err := application.Store.EmbyItemByEmbyID(ctx, "emby-race-1")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != "removed" {
		t.Fatalf("a stale scan page resurrected a webhook removal: %#v", stored)
	}
}

func TestEmbyConfigChangeDuringScanIsNeverABaseline(t *testing.T) {
	fixture := newEmbyScanFixture()
	fixture.libraries["lib-a"] = []emby.Item{
		{ID: "emby-change-1", Name: "CHG-001", Type: "Movie", Path: "/media/CHG-001.mkv"},
	}
	application := newEmbySyncTestApp(t, fixture, []string{"lib-a"})
	ctx := context.Background()
	if result, err := application.SyncEmby(ctx); err != nil || result.Run.Status != "completed" {
		t.Fatalf("baseline sync = %#v err=%v", result, err)
	}
	fixture.mu.Lock()
	fixture.fired = map[string]bool{}
	fixture.onFirst = func(libraryID string) {
		disabled := false
		if _, err := application.Integrations.Update(ctx, integrations.Update{
			EmbyEnabled: &disabled,
		}); err != nil {
			t.Errorf("disable Emby during scan: %v", err)
		}
	}
	fixture.mu.Unlock()
	result, err := application.SyncEmby(ctx)
	if err == nil {
		t.Fatal("a scan whose configuration changed was reported as a clean success")
	}
	if result == nil || result.Run.Status != "partial" {
		t.Fatalf("changed-config run = %#v", result)
	}
	latest, err := application.Store.LatestEmbySync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if latest.ID != result.Run.ID || latest.Status == "completed" || latest.Error == "" {
		t.Fatalf("changed-config run was persisted as a baseline: %#v", latest)
	}
}

// A same-ID item seen by a new server must not inherit the previous server's
// movie link, tier or media sources, and operational reads must only use the
// current connection inside the monitored scope.
func TestEmbySameItemIDAcrossConnectionsDoesNotInheritEvidence(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	ctx := context.Background()
	movie := &domain.Movie{NormalizedCode: "OLD-001", Title: "old link"}
	if err := application.Store.UpsertMovie(ctx, movie); err != nil {
		t.Fatal(err)
	}
	enabled := true
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		EmbyEnabled:    &enabled,
		EmbyURL:        "http://emby-a.invalid",
		EmbyAPIKey:     "{{SECRET_oldserver1}}",
		EmbyLibraryIDs: []string{"lib-a"},
	}); err != nil {
		t.Fatal(err)
	}
	fingerprintA := application.EmbyConnectionFingerprint()
	if fingerprintA == "" {
		t.Fatal("connection A has no fingerprint")
	}
	old := &domain.EmbyItem{
		EmbyID: "shared-item-1", Name: "OLD-001", Code: "OLD-001", MovieID: movie.ID,
		LibraryID: "lib-a", VersionTier: 4, Status: "active",
		MediaSources:          []domain.EmbyMediaSource{{Path: "/media/OLD-001-4k.mkv", Size: 9}},
		ConnectionFingerprint: fingerprintA,
	}
	if err := application.Store.UpsertEmbyItem(ctx, old); err != nil {
		t.Fatal(err)
	}
	items, err := application.ActiveEmbyItemsForMovie(ctx, movie.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("connection A operational items = %#v err=%v", items, err)
	}

	if _, err := application.Integrations.Update(ctx, integrations.Update{
		EmbyURL:    "http://emby-b.invalid",
		EmbyAPIKey: "{{SECRET_newserver2}}",
	}); err != nil {
		t.Fatal(err)
	}
	fingerprintB := application.EmbyConnectionFingerprint()
	if fingerprintB == "" || fingerprintB == fingerprintA {
		t.Fatalf("connection B fingerprint = %q (A = %q)", fingerprintB, fingerprintA)
	}
	// B happens to reuse the same Emby item id, but its payload has no code and
	// no rich media. It must replace A's actionable fields, not merge them.
	if err := application.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
		EmbyID: "shared-item-1", Name: "unknown", Status: "active",
		ConnectionFingerprint: fingerprintB,
	}); err != nil {
		t.Fatal(err)
	}
	stored, err := application.Store.EmbyItemByEmbyID(ctx, "shared-item-1")
	if err != nil {
		t.Fatal(err)
	}
	if stored.ConnectionFingerprint != fingerprintB {
		t.Fatalf("stored fingerprint = %q, want B", stored.ConnectionFingerprint)
	}
	if stored.MovieID != "" || stored.LibraryID != "" || stored.VersionTier != 0 ||
		len(stored.MediaSources) != 0 || stored.Code != "" {
		t.Fatalf("connection B inherited connection A evidence: %#v", stored)
	}
	items, err = application.ActiveEmbyItemsForMovie(ctx, movie.ID)
	if err != nil || len(items) != 0 {
		t.Fatalf("connection B operational items = %#v err=%v", items, err)
	}
	if inLibrary, err := application.EmbyMovieInLibrary(ctx, movie.ID); err != nil || inLibrary {
		t.Fatalf("connection A history reported in-library for B: %v err=%v", inLibrary, err)
	}

	// Even a current-connection row is invisible outside the monitored scope.
	if err := application.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
		EmbyID: "b-outside-scope", Name: "OUT-001", Code: "OUT-001", MovieID: movie.ID,
		LibraryID: "lib-b", Status: "active", ConnectionFingerprint: fingerprintB,
	}); err != nil {
		t.Fatal(err)
	}
	if inLibrary, err := application.EmbyMovieInLibrary(ctx, movie.ID); err != nil || inLibrary {
		t.Fatalf("out-of-scope item reported in-library: %v err=%v", inLibrary, err)
	}

	// Disabling Emby removes all operational evidence, even for current rows.
	disabled := false
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		EmbyEnabled: &disabled,
	}); err != nil {
		t.Fatal(err)
	}
	if items, err := application.ActiveEmbyItemsForMovie(ctx, movie.ID); err != nil || len(items) != 0 {
		t.Fatalf("disabled Emby operational items = %#v err=%v", items, err)
	}
}
