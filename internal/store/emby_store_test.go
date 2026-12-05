package store

import (
	"context"
	"testing"
	"time"

	"mgb-light/internal/domain"
)

func TestEmbySyncScopePersistsAndCountsRemovalCandidates(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	first := &EmbySyncRun{ID: "run-1", Status: "running", LibraryIDs: []string{"lib-b", "lib-a"},
		ScopeKnown: true, StartedAt: time.Now().UTC().Add(-time.Hour)}
	if err := st.CreateEmbySyncRun(ctx, first); err != nil {
		t.Fatal(err)
	}
	finished := first.StartedAt.Add(time.Minute)
	first.Status = "completed"
	first.FinishedAt = &finished
	if err := st.FinishEmbySyncRun(ctx, first); err != nil {
		t.Fatal(err)
	}
	latest, err := st.LatestEmbySync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest.LibraryIDs) != 2 || latest.LibraryIDs[0] != "lib-b" {
		t.Fatalf("persisted library ids = %#v", latest.LibraryIDs)
	}
	if !latest.ScopeKnown {
		t.Fatal("persisted run lost its scope-known marker")
	}

	second := &EmbySyncRun{ID: "run-2", Status: "running", LibraryIDs: []string{"lib-a"},
		ScopeKnown: true, StartedAt: time.Now().UTC().Add(time.Hour)}
	if err := st.CreateEmbySyncRun(ctx, second); err != nil {
		t.Fatal(err)
	}
	previous, scopeKnown, hasPrevious, err := st.PreviousCompletedEmbySyncLibraries(ctx, second.ID)
	if err != nil || !hasPrevious || !scopeKnown {
		t.Fatalf("previous scope = %#v, scopeKnown=%v, hasPrevious=%v, err=%v",
			previous, scopeKnown, hasPrevious, err)
	}
	if len(previous) != 2 {
		t.Fatalf("previous scope = %#v", previous)
	}

	for _, item := range []domain.EmbyItem{
		{EmbyID: "emby-a", Name: "a", LibraryID: "lib-a", Status: "active", LastSyncRunID: second.ID},
		{EmbyID: "emby-b", Name: "b", LibraryID: "lib-b", Status: "active", LastSyncRunID: first.ID},
		{EmbyID: "emby-c", Name: "c", LibraryID: "lib-a", Status: "active"},
		{EmbyID: "emby-d", Name: "d", Status: "active"},
	} {
		stored := item
		if err := st.UpsertEmbyItem(ctx, &stored); err != nil {
			t.Fatal(err)
		}
	}
	candidates, err := st.CountEmbyItemsNotInRun(ctx, second.ID, []string{"lib-a"}, second.StartedAt)
	if err != nil {
		t.Fatal(err)
	}
	// lib-b is outside this run's scope and the unknown-library row has no proof
	// of scope; only emby-c in lib-a is a genuine candidate.
	if candidates != 1 {
		t.Fatalf("removal candidates = %d, want 1", candidates)
	}
	removed, err := st.MarkEmbyItemsRemovedExcept(ctx, second.ID, []string{"lib-a"},
		second.StartedAt, time.Now().UTC(), "user_deleted")
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0].EmbyID != "emby-c" {
		t.Fatalf("removed = %#v", removed)
	}
	for _, id := range []string{"emby-b", "emby-d"} {
		stored, err := st.EmbyItemByEmbyID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Status != "active" {
			t.Fatalf("%s was removed outside the scanned scope: %#v", id, stored)
		}
	}
}

func TestEmbyLegacyRunScopeIsNotABaseline(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	legacy := &EmbySyncRun{ID: "legacy", Status: "completed",
		StartedAt: time.Now().UTC().Add(-time.Hour)}
	if err := st.CreateEmbySyncRun(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	current := &EmbySyncRun{ID: "current", Status: "running", ScopeKnown: true,
		StartedAt: time.Now().UTC()}
	if err := st.CreateEmbySyncRun(ctx, current); err != nil {
		t.Fatal(err)
	}
	_, scopeKnown, hasPrevious, err := st.PreviousCompletedEmbySyncLibraries(ctx, current.ID)
	if err != nil || !hasPrevious {
		t.Fatalf("hasPrevious=%v err=%v", hasPrevious, err)
	}
	if scopeKnown {
		t.Fatal("a run created before the scope column existed was treated as a known baseline")
	}
}

func TestEmbyRemovalRespectsScannedLibraryScope(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	first := &EmbySyncRun{ID: "run-ab", Status: "completed", ScopeKnown: true,
		LibraryIDs: []string{"lib-a", "lib-b"}, StartedAt: time.Now().UTC().Add(-3 * time.Hour)}
	finished := time.Now().UTC().Add(-2 * time.Hour)
	first.FinishedAt = &finished
	if err := st.CreateEmbySyncRun(ctx, first); err != nil {
		t.Fatal(err)
	}
	second := &EmbySyncRun{ID: "run-a", Status: "completed", ScopeKnown: true,
		LibraryIDs: []string{"lib-a"}, StartedAt: time.Now().UTC().Add(time.Hour)}
	secondFinished := time.Now().UTC().Add(time.Hour + time.Minute)
	second.FinishedAt = &secondFinished
	if err := st.CreateEmbySyncRun(ctx, second); err != nil {
		t.Fatal(err)
	}
	third := &EmbySyncRun{ID: "run-a-again", Status: "running", ScopeKnown: true,
		LibraryIDs: []string{"lib-a"}, StartedAt: time.Now().UTC().Add(2 * time.Hour)}
	if err := st.CreateEmbySyncRun(ctx, third); err != nil {
		t.Fatal(err)
	}
	for _, item := range []domain.EmbyItem{
		{EmbyID: "emby-a", Name: "a", LibraryID: "lib-a", Status: "active", LastSyncRunID: second.ID},
		{EmbyID: "emby-b", Name: "b", LibraryID: "lib-b", Status: "active", LastSyncRunID: first.ID},
	} {
		stored := item
		if err := st.UpsertEmbyItem(ctx, &stored); err != nil {
			t.Fatal(err)
		}
	}
	// The narrowed run only scanned lib-a; lib-b was never in its snapshot and
	// must survive both this pass and the next identical pass.
	candidates, err := st.CountEmbyItemsNotInRun(ctx, second.ID, []string{"lib-a"}, second.StartedAt)
	if err != nil {
		t.Fatal(err)
	}
	if candidates != 0 {
		t.Fatalf("candidates outside scope = %d, want 0", candidates)
	}
	removed, err := st.MarkEmbyItemsRemovedExcept(ctx, second.ID, []string{"lib-a"},
		second.StartedAt, time.Now().UTC(), "user_deleted")
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 0 {
		t.Fatalf("removed = %#v", removed)
	}
	// The next identical pass rescans lib-a and touches emby-a again. lib-b is
	// still outside the scope and must never become a candidate.
	touched := domain.EmbyItem{EmbyID: "emby-a", Name: "a", LibraryID: "lib-a",
		Status: "active", LastSyncRunID: third.ID}
	if err := st.UpsertEmbyItem(ctx, &touched); err != nil {
		t.Fatal(err)
	}
	candidates, err = st.CountEmbyItemsNotInRun(ctx, third.ID, []string{"lib-a"}, third.StartedAt)
	if err != nil {
		t.Fatal(err)
	}
	if candidates != 0 {
		t.Fatalf("second narrowed pass candidates = %d, want 0", candidates)
	}
	storedB, err := st.EmbyItemByEmbyID(ctx, "emby-b")
	if err != nil {
		t.Fatal(err)
	}
	if storedB.Status != "active" {
		t.Fatalf("lib-b item was removed by a lib-a scan: %#v", storedB)
	}
}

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
		{EmbyID: "emby-1", Name: "one", LibraryID: "lib-a", Status: "active", LastSyncRunID: "run-1", VersionTier: 2},
		{EmbyID: "emby-2", Name: "two", LibraryID: "lib-a", Status: "active", LastSyncRunID: "run-1", VersionTier: 1},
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
	keep := domain.EmbyItem{EmbyID: "emby-1", Name: "one", LibraryID: "lib-a", Status: "active", LastSyncRunID: "run-2", VersionTier: 3}
	if err := st.UpsertEmbyItem(ctx, &keep); err != nil {
		t.Fatal(err)
	}
	removed, err := st.MarkEmbyItemsRemovedExcept(ctx, "run-2", []string{"lib-a"},
		time.Now().UTC().Add(time.Hour), time.Now().UTC(), "user_deleted")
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
