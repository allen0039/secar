package store

import (
	"context"
	"sync"
	"testing"
	"time"

	"mgb-light/internal/domain"
)

// TestStoreQueriesDoNotDeadlock reproduces the old pattern where each method
// held an outer cursor open while issuing inner queries. Concurrent callers
// used to exhaust the pool and hang forever.
func TestStoreQueriesDoNotDeadlock(t *testing.T) {
	st := newTestStore(t)
	st.DB().SetMaxOpenConns(1)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "DEAD-001", Title: "deadlock regression"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	captured := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	saveRankingPage(t, st, "deadlock_24h", 1, captured, "DEAD-001")
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		Infohash: "0123456789ABCDEF0123456789ABCDEF01234567",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordWatchEvent(ctx, &domain.WatchEvent{
		MovieID: movie.ID, EventType: "view", Weight: 1, CreatedAt: captured,
	}); err != nil {
		t.Fatal(err)
	}

	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var wait sync.WaitGroup
	errs := make(chan error, 24)
	for index := 0; index < 24; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			switch index % 4 {
			case 0:
				_, err := st.Rankings(runCtx, "avfan", "deadlock_24h", 20)
				errs <- err
			case 1:
				_, err := st.ExportExchange(runCtx, movie.ID, "", 100, false)
				errs <- err
			case 2:
				_, err := st.ExportExchange(runCtx, "", "sehuatang", 100, false)
				errs <- err
			default:
				_, err := st.RecommendationDeliveryHistory(runCtx, 365, 100)
				errs <- err
			}
		}(index)
	}
	done := make(chan struct{})
	go func() {
		wait.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("concurrent store queries did not finish; connection pool deadlock")
	}
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent query failed: %v", err)
		}
	}
}
