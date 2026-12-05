package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/emby"
	"mgb-light/internal/integrations"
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
