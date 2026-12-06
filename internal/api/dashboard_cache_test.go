package api

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"mgb-light/internal/app"
	"mgb-light/internal/domain"
	"mgb-light/internal/pgtest"
	"mgb-light/internal/store"
)

// TestDashboardCountsRecomputeAfterTTL pins the stale-entry path: once the
// cached counts are older than dashboardCountsTTL, a rebuild must query the
// tables again instead of replaying the stale map forever. Concurrent rebuilds
// still coalesce on the single-flight lock (exercised under -race).
func TestDashboardCountsRecomputeAfterTTL(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), pgtest.NewSchema(t))
	st, err := store.Open(ctx, dsn, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	server := &Server{
		App:    &app.App{Store: st},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	save := func(externalID string) {
		t.Helper()
		post := domain.ContentPost{
			SourceID: "sehuatang", ExternalID: externalID, Title: externalID,
			URL: "https://fixture.invalid/" + externalID,
		}
		if err := st.SaveContentBundle(ctx, &post, nil); err != nil {
			t.Fatal(err)
		}
	}

	save("dashboard-first")
	counts, err := server.dashboardCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts["content_posts"] != 1 {
		t.Fatalf("cold dashboard counts = %#v", counts)
	}

	// Age the entry past the TTL, then add a row the cached map cannot know.
	server.dashboardMu.Lock()
	server.dashboardCache.at = time.Now().Add(-dashboardCountsTTL - time.Second)
	server.dashboardMu.Unlock()
	save("dashboard-second")

	const workers = 8
	var wg sync.WaitGroup
	results := make([]map[string]int64, workers)
	errs := make([]error, workers)
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index], errs[index] = server.rebuildDashboardCounts(ctx)
		}(index)
	}
	wg.Wait()
	for index := 0; index < workers; index++ {
		if errs[index] != nil {
			t.Fatalf("concurrent rebuild %d: %v", index, errs[index])
		}
		if results[index]["content_posts"] != 2 {
			t.Fatalf("rebuild %d returned stale counts %#v", index, results[index])
		}
	}
	server.dashboardMu.Lock()
	cached := server.dashboardCache.value
	cachedPosts := cached["content_posts"]
	server.dashboardMu.Unlock()
	if cachedPosts != 2 {
		t.Fatalf("dashboard cache was not refreshed: %#v", cached)
	}

	// A young entry is still reused, so ordinary dashboard loads stay cheap.
	save("dashboard-third")
	reused, err := server.rebuildDashboardCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if reused["content_posts"] != 2 {
		t.Fatalf("fresh cache was recomputed: %#v", reused)
	}
}
