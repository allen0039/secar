package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/emby"
	"mgb-light/internal/integrations"
	"mgb-light/internal/store"
	"mgb-light/internal/store/storetest"
)

func TestIngestEmbyWebhookRemovalRecordsCause(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	application := &App{
		Config: config.Defaults(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:  st,
	}
	item := emby.Item{ID: "emby-200", Name: "ABC-123-C", Type: "Movie", Code: "ABC-123", Path: "/media/ABC-123-C.mkv"}
	if _, err := application.linkEmbyItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	removed, err := application.IngestEmbyWebhook(ctx, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  emby.Item{ID: item.ID, Type: "Movie", Code: "ABC-123"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if removed == nil || removed.Status != "removed" || removed.RemovalCause != "user_deleted" {
		t.Fatalf("removed = %#v", removed)
	}
	events, err := st.ListEmbyEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 || events[0].EventType != "removed" || events[0].Cause != "user_deleted" {
		t.Fatalf("events = %#v", events)
	}
}

func TestIngestEmbyWebhookUsesDeleteExpectation(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	application := &App{
		Config: config.Defaults(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:  st,
	}
	item := emby.Item{ID: "emby-300", Name: "XYZ-999", Type: "Movie", Code: "XYZ-999"}
	if _, err := application.linkEmbyItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	application.RegisterEmbyDeleteExpectation(item.ID)
	removed, err := application.IngestEmbyWebhook(ctx, &emby.WebhookEvent{
		Event: "item.removed", Item: emby.Item{ID: item.ID, Type: "Movie"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if removed == nil || removed.RemovalCause != "upgrade_cleanup" {
		t.Fatalf("removed = %#v", removed)
	}
	if application.ConsumeEmbyDeleteExpectation(item.ID) {
		t.Fatal("expectation was not consumed")
	}
}

func TestIngestEmbyWebhookIgnoresUnsupportedEvents(t *testing.T) {
	st, _ := storetest.New(t)
	application := &App{
		Config: config.Defaults(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:  st,
	}
	cases := []*emby.WebhookEvent{
		{Event: "system.update"},
		{Event: "library.new", Item: emby.Item{ID: "series-1", Type: "Series"}},
		{Event: "playback.start", Item: emby.Item{ID: "emby-1", Type: "Movie"}},
		{Event: "item.removed", Item: emby.Item{ID: "emby-1", Type: "Episode"}},
	}
	for _, event := range cases {
		if _, err := application.IngestEmbyWebhook(context.Background(), event); !errors.Is(err, ErrEmbyWebhookIgnored) {
			t.Fatalf("event %+v error = %v, want ignored", event, err)
		}
	}
}

func TestLinkEmbyItemClassifiesVersionAndFingerprint(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	application := &App{
		Config: config.Defaults(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:  st,
	}
	item := emby.Item{
		ID: "emby-400", Name: "ABC-123-UC", Type: "Movie", Code: "ABC-123",
		Path: "/media/ABC-123-UC.strm",
		MediaSources: []emby.MediaSource{{
			Path: "/media/ABC-123-UC.strm", Size: 2048,
			MediaStreams: []emby.MediaStream{{Type: "Video", Height: 2160}},
		}},
	}
	first, err := application.linkEmbyItem(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	if first.Item == nil || first.Item.VersionTier != 4 || !first.Item.IsStrm {
		t.Fatalf("item = %#v", first.Item)
	}
	if first.Item.VersionProfile["resolution"] != "4K" {
		t.Fatalf("profile = %#v", first.Item.VersionProfile)
	}
	if first.Item.ContentFingerprint == "" || first.Item.FileSize != 2048 {
		t.Fatalf("fingerprint = %q size = %d", first.Item.ContentFingerprint, first.Item.FileSize)
	}
	item.MediaSources[0].Size = 4096
	second, err := application.linkEmbyItem(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	if second.Item.ContentFingerprint == first.Item.ContentFingerprint {
		t.Fatal("fingerprint did not change after size change")
	}
}

func TestLinkEmbyItemOnlyFlagsNewAssociation(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	movie := domain.Movie{NormalizedCode: "EMB-100", Title: "existing"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	application := &App{
		Config: config.Defaults(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:  st,
	}
	item := emby.Item{ID: "emby-100", Name: "existing", Code: "EMB-100"}
	first, err := application.linkEmbyItem(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Linked || first.Created || first.MovieID != movie.ID {
		t.Fatalf("first link = %#v", first)
	}
	second, err := application.linkEmbyItem(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	if second.Linked || second.Created || second.MovieID != movie.ID {
		t.Fatalf("second link = %#v", second)
	}
	if pushed, failed := application.autoPushEmbyMovie(ctx, movie.ID); pushed != 0 || failed != 0 {
		t.Fatalf("disabled auto push = pushed:%d failed:%d", pushed, failed)
	}
}

func TestEmbyConfiguredUsesRuntimeSettings(t *testing.T) {
	env := newUpgradeTestEnv(t)
	if !env.app.EmbyConfigured() {
		t.Fatal("runtime-enabled Emby settings were reported as unconfigured")
	}
	if env.app.EmbyWebhookEnabled() {
		t.Fatal("webhook was exempted without a configured token")
	}
	if _, err := env.app.Integrations.Update(context.Background(), integrations.Update{
		EmbyWebhookToken: "runtime-webhook-token",
	}); err != nil {
		t.Fatal(err)
	}
	if !env.app.EmbyWebhookEnabled() {
		t.Fatal("runtime webhook token was not honored")
	}
	disabled := false
	if _, err := env.app.Integrations.Update(context.Background(), integrations.Update{
		EmbyEnabled: &disabled,
	}); err != nil {
		t.Fatal(err)
	}
	if env.app.EmbyConfigured() {
		t.Fatal("disabled Emby integration was reported as configured")
	}
}

func TestEmbyRemovalDeferralGuard(t *testing.T) {
	cases := []struct {
		name          string
		scanned       int
		activeBefore  int
		candidates    int
		previousScope []string
		currentScope  []string
		hasPrevious   bool
		scopeKnown    bool
		configChanged bool
		want          string
	}{
		{"empty scan", 0, 10, 0, []string{"lib-a"}, []string{"lib-a"}, true, true, false, "empty_scan"},
		{"first run", 10, 10, 2, nil, nil, false, false, false, "no_baseline"},
		// A first scan can legitimately have no previous baseline, but a large
		// disappearance among items already attributed to this connection and
		// scope is still an anomaly and must not be masked by hasPrevious=false.
		{"first run with mass loss", 5, 40, 35, nil, []string{"lib-a"}, false, false, false, "anomalous_decrease"},
		{"legacy run without scope", 10, 10, 2, nil, []string{"lib-a"}, true, false, false, "unknown_baseline_scope"},
		{"scope narrowed", 10, 10, 2, []string{"lib-a", "lib-b"}, []string{"lib-a"}, true, true, false, "library_scope_changed"},
		{"scope widened", 10, 10, 2, nil, []string{"lib-a"}, true, true, false, "library_scope_changed"},
		{"connection changed mid-run", 10, 10, 2, []string{"lib-a"}, []string{"lib-a"}, true, true, true, "connection_changed"},
		{"mass disappearance", 10, 100, 30, []string{"lib-a"}, []string{"lib-a"}, true, true, false, "anomalous_decrease"},
		{"small library below threshold", 5, 12, 5, nil, nil, true, true, false, ""},
		{"normal diff", 90, 100, 10, []string{"lib-a"}, []string{"lib-a"}, true, true, false, ""},
		{"scope order does not matter", 95, 100, 5, []string{"lib-b", "lib-a"}, []string{"lib-a", "lib-b"}, true, true, false, ""},
	}
	for _, tc := range cases {
		previousFingerprint, currentFingerprint := "connection-a", "connection-a"
		if tc.configChanged {
			previousFingerprint = "connection-old"
		}
		got := embyRemovalDeferralReason(tc.scanned, tc.activeBefore, tc.candidates,
			tc.previousScope, tc.scopeKnown, tc.hasPrevious,
			previousFingerprint, currentFingerprint, tc.currentScope)
		if got != tc.want {
			t.Fatalf("%s: reason = %q, want %q", tc.name, got, tc.want)
		}
	}
	// A completed run from an older build recorded no connection fingerprint
	// and cannot serve as a baseline for the current server.
	if got := embyRemovalDeferralReason(10, 10, 2, []string{"lib-a"}, true, true,
		"", "connection-a", []string{"lib-a"}); got != "connection_changed" {
		t.Fatalf("legacy baseline reason = %q, want connection_changed", got)
	}
}

func TestEmbyWebhookRepeatedEventDoesNotRepeatSideEffects(t *testing.T) {
	env := newUpgradeTestEnv(t)
	arrivals := 0
	env.app.OnEmbyItemArrived = func(context.Context, *domain.EmbyItem) { arrivals++ }
	event := &emby.WebhookEvent{
		Event: "library.new",
		Item: emby.Item{
			ID: "emby-webhook-dup", Name: "DUP-001", Type: "Movie",
			Code: "DUP-001", Path: "/media/DUP-001.mkv",
		},
	}
	if _, err := env.app.IngestEmbyWebhook(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.IngestEmbyWebhook(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if arrivals != 1 {
		t.Fatalf("arrival side effects ran %d times, want 1", arrivals)
	}
}

func TestProvisionEmbyWebhookKeepsAndRotatesServerToken(t *testing.T) {
	app, _, _ := newJavDBTestApp(t)
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/System/Info" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Id":"srv-1","ServerName":"fixture","Version":"4.8.0"}`))
	}))
	t.Cleanup(server.Close)

	token, err := app.ProvisionEmbyWebhook(ctx, server.URL, "synthetic-emby-api-key", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 48 {
		t.Fatalf("generated token length = %d, want 48", len(token))
	}
	if !app.EmbyWebhookEnabled() {
		t.Fatal("provisioned webhook was not enabled")
	}
	if status := app.EmbyStatus(); status != "awaiting_callback" {
		t.Fatalf("status = %q, want awaiting_callback", status)
	}
	kept, err := app.ProvisionEmbyWebhook(ctx, server.URL, "synthetic-emby-api-key", false)
	if err != nil {
		t.Fatal(err)
	}
	if kept != token {
		t.Fatal("provisioning without rotation replaced the existing token")
	}
	rotated, err := app.ProvisionEmbyWebhook(ctx, server.URL, "synthetic-emby-api-key", true)
	if err != nil {
		t.Fatal(err)
	}
	if rotated == token || len(rotated) != 48 {
		t.Fatalf("rotated token = %q", rotated)
	}
	// A real callback is what proves the current token and server work; a
	// database row left by an older configuration must not.
	if _, err := app.IngestEmbyWebhook(ctx, &emby.WebhookEvent{
		Event: "library.new",
		Item:  emby.Item{ID: "emby-status-1", Name: "STAT-001", Type: "Movie", Code: "STAT-001"},
	}); err != nil {
		t.Fatal(err)
	}
	if status := app.EmbyStatus(); status != "active" {
		t.Fatalf("status after a valid callback = %q, want active", status)
	}
	if _, err := app.ProvisionEmbyWebhook(ctx, server.URL, "synthetic-emby-api-key", true); err != nil {
		t.Fatal(err)
	}
	if status := app.EmbyStatus(); status != "awaiting_callback" {
		t.Fatalf("status after token rotation = %q, want awaiting_callback", status)
	}
}

func TestEmbyEmptyScanCircuitBreakerCoversSmallLibraries(t *testing.T) {
	cases := []struct {
		scanned      int
		activeBefore int
		want         bool
	}{
		{0, 1, true},
		{0, 10, true},
		{0, 100, true},
		{0, 0, false},
		{1, 10, false},
	}
	for _, tc := range cases {
		if got := embyEmptyScanShouldTrip(tc.scanned, tc.activeBefore); got != tc.want {
			t.Fatalf("embyEmptyScanShouldTrip(%d, %d) = %v, want %v",
				tc.scanned, tc.activeBefore, got, tc.want)
		}
	}
}

func TestEmbyConcurrentDuplicateWebhookRunsSideEffectsOnce(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	var arrivals atomic.Int32
	application.OnEmbyItemArrived = func(context.Context, *domain.EmbyItem) {
		arrivals.Add(1)
		time.Sleep(30 * time.Millisecond)
	}
	event := &emby.WebhookEvent{
		Event: "library.new",
		Item: emby.Item{
			ID: "emby-concurrent-dup", Name: "DUP-002", Type: "Movie",
			Path: "/media/DUP-002.mkv",
		},
	}
	var wg sync.WaitGroup
	for index := 0; index < 2; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := application.IngestEmbyWebhook(context.Background(), event); err != nil {
				t.Errorf("concurrent webhook: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := arrivals.Load(); got != 1 {
		t.Fatalf("arrival side effects ran %d times, want 1", got)
	}
}

func TestEmbyWebhookVerificationCountsSameContentAndRemoval(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		EmbyWebhookToken: "{{SECRET_wqkz6hfr}}",
	}); err != nil {
		t.Fatal(err)
	}
	arrivals := 0
	env.app.OnEmbyItemArrived = func(context.Context, *domain.EmbyItem) { arrivals++ }
	sameContent := &emby.WebhookEvent{
		Event: "item.updated", Item: emby.Item{
			ID: "emby-same-content", Name: "SAME-001", Type: "Movie",
			Code: "SAME-001", Path: "/media/SAME-001.mkv", LibraryID: "lib-a",
		},
	}
	if _, err := env.app.IngestEmbyWebhook(ctx, sameContent); err != nil {
		t.Fatal(err)
	}
	arrivals = 0
	// An unchanged item produces no business effect, but the callback still
	// proves the current token and server.
	if _, err := env.app.IngestEmbyWebhook(ctx, sameContent); err != nil {
		t.Fatal(err)
	}
	if arrivals != 0 {
		t.Fatalf("unchanged item repeated %d arrival side effects", arrivals)
	}
	if status := env.app.EmbyStatus(); status != "active" {
		t.Fatalf("status after unchanged callback = %q, want active", status)
	}

	// A removal callback is a valid proof even when the snapshot is already
	// gone (ErrNotFound is not a failure).
	if _, err := env.app.IngestEmbyWebhook(ctx, &emby.WebhookEvent{
		Event: "library.deleted", Item: emby.Item{
			ID: "emby-unknown-removal", Name: "GONE-001", Type: "Movie", LibraryID: "lib-a",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if status := env.app.EmbyStatus(); status != "active" {
		t.Fatalf("status after removal callback = %q, want active", status)
	}

	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		EmbyWebhookToken: "hook-token",
	}); err != nil {
		t.Fatal(err)
	}
	if status := env.app.EmbyStatus(); status != "awaiting_callback" {
		t.Fatalf("status after token rotation = %q, want awaiting_callback", status)
	}
}

// A callback authenticated against one connection must not apply effects after
// the operator has switched the live configuration; the event belongs to the
// configuration that is already gone.
func TestEmbyWebhookRejectsConfigChangeAfterAuthentication(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		EmbyWebhookToken: "{{SECRET_wqkz6hfr}}",
	}); err != nil {
		t.Fatal(err)
	}
	auth := env.app.EmbyWebhookAuthSnapshot()
	if !auth.Ready() {
		t.Fatal("test environment webhook auth is not ready")
	}
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		EmbyURL: "http://emby-replacement.invalid",
	}); err != nil {
		t.Fatal(err)
	}
	_, err := env.app.IngestEmbyWebhookAuthenticated(ctx, &emby.WebhookEvent{
		Event: "library.new",
		Item: emby.Item{
			ID: "emby-after-auth-change", Name: "CHG-001", Type: "Movie",
			Code: "CHG-001", Path: "/media/CHG-001.mkv",
		},
	}, auth)
	if !errors.Is(err, ErrEmbyWebhookIgnored) {
		t.Fatalf("config-changed callback error = %v, want ignored", err)
	}
	if _, err := env.app.Store.EmbyItemByEmbyID(ctx, "emby-after-auth-change"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("callback applied effects to a replaced connection: %#v err=%v", nil, err)
	}
}

// A settings save that lands while the detail request is in flight must stop the
// callback before it writes. The check before that request is not enough.
func TestEmbyWebhookRechecksConfigAfterDetailFetch(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	changed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Items/emby-detail-change" {
			mu.Lock()
			first := !changed
			changed = true
			mu.Unlock()
			if first {
				if _, err := application.Integrations.Update(ctx, integrations.Update{
					EmbyURL: "http://emby-replacement.invalid",
				}); err != nil {
					t.Errorf("change Emby during detail fetch: %v", err)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"emby-detail-change","Name":"DET-001","Type":"Movie","Path":"/media/DET-001.mkv"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	enabled := true
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		EmbyEnabled:      &enabled,
		EmbyURL:          server.URL,
		EmbyAPIKey:       "{{SECRET_detailchange1}}",
		EmbyWebhookToken: "{{SECRET_detailchange2}}",
	}); err != nil {
		t.Fatal(err)
	}
	auth := application.EmbyWebhookAuthSnapshot()
	if !auth.Ready() {
		t.Fatal("webhook auth is not ready")
	}
	_, err := application.IngestEmbyWebhookAuthenticated(ctx, &emby.WebhookEvent{
		Event: "library.new",
		Item: emby.Item{
			ID: "emby-detail-change", Name: "DET-001", Type: "Movie",
			Code: "DET-001", Path: "/media/DET-001.mkv",
		},
	}, auth)
	if !errors.Is(err, ErrEmbyWebhookIgnored) {
		t.Fatalf("config-changed-after-detail error = %v, want ignored", err)
	}
	if _, err := application.Store.EmbyItemByEmbyID(ctx, "emby-detail-change"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("callback wrote an item after the configuration changed: err=%v", err)
	}
}

// A→B→A restores the connection fingerprint but not the configuration period.
// A callback authenticated before the round trip still belongs to the discarded
// period and must not write into the new one.
func TestEmbyWebhookRejectsConfigRoundTripAfterDetailFetch(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	ctx := context.Background()
	var mu sync.Mutex
	changed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Items/emby-detail-roundtrip" {
			mu.Lock()
			first := !changed
			changed = true
			mu.Unlock()
			if first {
				baseURL := application.EffectiveEmbySettings().BaseURL
				if _, err := application.Integrations.Update(ctx, integrations.Update{
					EmbyURL: "http://emby-roundtrip.invalid",
				}); err != nil {
					t.Errorf("switch away during detail fetch: %v", err)
				} else if _, err := application.Integrations.Update(ctx, integrations.Update{
					EmbyURL: baseURL,
				}); err != nil {
					t.Errorf("switch back during detail fetch: %v", err)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"emby-detail-roundtrip","Name":"RDT-001","Type":"Movie","Path":"/media/RDT-001.mkv"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	enabled := true
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		EmbyEnabled:      &enabled,
		EmbyURL:          server.URL,
		EmbyAPIKey:       "{{SECRET_a1b2c3d4}}",
		EmbyWebhookToken: "{{SECRET_e5f6a7b8}}",
	}); err != nil {
		t.Fatal(err)
	}
	auth := application.EmbyWebhookAuthSnapshot()
	if !auth.Ready() {
		t.Fatal("webhook auth is not ready")
	}
	_, err := application.IngestEmbyWebhookAuthenticated(ctx, &emby.WebhookEvent{
		Event: "library.new",
		Item: emby.Item{
			ID: "emby-detail-roundtrip", Name: "RDT-001", Type: "Movie",
			Code: "RDT-001", Path: "/media/RDT-001.mkv",
		},
	}, auth)
	if !errors.Is(err, ErrEmbyWebhookIgnored) {
		t.Fatalf("config-round-trip callback error = %v, want ignored", err)
	}
	if _, err := application.Store.EmbyItemByEmbyID(ctx, "emby-detail-roundtrip"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("callback wrote an item after the configuration round trip: err=%v", err)
	}
}
