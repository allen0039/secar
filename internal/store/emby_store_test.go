package store

import (
	"context"
	"testing"
	"time"

	"mgb-light/internal/domain"
)

func TestEmbyStatsUseDistinctLinkedMovies(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movies := []domain.Movie{
		{NormalizedCode: "EMB-001", Title: "linked"},
		{NormalizedCode: "EMB-002", Title: "not linked"},
	}
	for index := range movies {
		if err := st.UpsertMovie(ctx, &movies[index]); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []domain.EmbyItem{
		{EmbyID: "emby-1", Name: "first", Code: "EMB-001", MovieID: movies[0].ID},
		{EmbyID: "emby-2", Name: "second", Code: "EMB-001", MovieID: movies[0].ID},
	} {
		if err := st.UpsertEmbyItem(ctx, &item); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := st.EmbyStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Items != 2 || stats.LinkedMovies != 1 || stats.Movies != 2 {
		t.Fatalf("Emby stats = %#v", stats)
	}
	if stats.MoviesWithoutEmby != 1 || stats.CoveragePercent != 50 {
		t.Fatalf("coverage stats = %#v", stats)
	}
}

func TestEmbyRemovalDiffEventsAndReactivation(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	for _, item := range []domain.EmbyItem{
		{EmbyID: "emby-1", Name: "one", Status: "active", LastSyncRunID: "run-1", VersionTier: 2},
		{EmbyID: "emby-2", Name: "two", Status: "active", LastSyncRunID: "run-1", VersionTier: 1},
	} {
		stored := item
		if err := st.UpsertEmbyItem(ctx, &stored); err != nil {
			t.Fatal(err)
		}
	}
	if count, err := st.ActiveEmbyItemCount(ctx); err != nil || count != 2 {
		t.Fatalf("active count = %d error = %v", count, err)
	}

	// Only emby-1 was touched by run-2, so emby-2 must be marked removed.
	keep := domain.EmbyItem{EmbyID: "emby-1", Name: "one", Status: "active", LastSyncRunID: "run-2", VersionTier: 3}
	if err := st.UpsertEmbyItem(ctx, &keep); err != nil {
		t.Fatal(err)
	}
	removed, err := st.MarkEmbyItemsRemovedExcept(ctx, "run-2", time.Now().UTC(), "user_deleted")
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0].EmbyID != "emby-2" || removed[0].RemovalCause != "user_deleted" {
		t.Fatalf("removed = %#v", removed)
	}
	if count, _ := st.ActiveEmbyItemCount(ctx); count != 1 {
		t.Fatalf("active count after diff = %d", count)
	}
	items, err := st.ListEmbyItems(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].EmbyID != "emby-1" {
		t.Fatalf("active items = %#v", items)
	}

	// A re-arrival reactivates the row and clears the removal metadata.
	again := domain.EmbyItem{EmbyID: "emby-2", Name: "two", Status: "active", LastSyncRunID: "run-3"}
	if err := st.UpsertEmbyItem(ctx, &again); err != nil {
		t.Fatal(err)
	}
	reactivated, err := st.EmbyItemByEmbyID(ctx, "emby-2")
	if err != nil {
		t.Fatal(err)
	}
	if reactivated.Status != "active" || reactivated.RemovedAt != nil || reactivated.RemovalCause != "" {
		t.Fatalf("reactivated = %#v", reactivated)
	}
	if err := st.InsertEmbyEvent(ctx, &domain.EmbyEvent{
		EmbyID: "emby-2", EventType: "added", Source: "test", NewTier: 2,
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	events, err := st.ListEmbyEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].EventType != "added" {
		t.Fatalf("events = %#v", events)
	}
}
