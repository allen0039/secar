package app

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/store/storetest"
)

func newRecommendTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("MGB_MASTER_KEY", "recommend-test-master-key-material")
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Database.URL = storetest.DSN(t)
	cfg.Proxy.Enabled = false
	cfg.Proxy.DefaultURL = ""
	application, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	if err := application.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return application
}

func seedRecommendMovie(t *testing.T, application *App, code string, tune func(*domain.Movie)) domain.Movie {
	t.Helper()
	movie := domain.Movie{NormalizedCode: code, Title: code + " title"}
	if tune != nil {
		tune(&movie)
	}
	if err := application.Store.UpsertMovie(context.Background(), &movie); err != nil {
		t.Fatalf("upsert %s: %v", code, err)
	}
	return movie
}

func seedRecommendMagnet(t *testing.T, application *App, movie domain.Movie, hash string) domain.Resource {
	t.Helper()
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI: "magnet:?xt=urn:btih:" + hash, Infohash: hash,
		Name: movie.NormalizedCode + " magnet",
	}
	if err := application.Store.UpsertResource(context.Background(), &resource); err != nil {
		t.Fatalf("upsert resource: %v", err)
	}
	return resource
}

// acceptDelivery simulates a target accepting a push: a delivery job plus the
// success attempt the delivery services write on acceptance.
func acceptDelivery(t *testing.T, application *App, movie domain.Movie, resource domain.Resource, acceptedAt time.Time) {
	t.Helper()
	ctx := context.Background()
	key := "qbittorrent:magnet:" + resource.Infohash
	job, _, err := application.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
		SavePath: "/downloads", DeliveryKey: key,
	})
	if err != nil {
		t.Fatalf("create delivery job: %v", err)
	}
	if _, err := application.Store.AppendDeliveryAttempt(ctx, job.ID, "success", "", "",
		acceptedAt.Add(-time.Second), acceptedAt); err != nil {
		t.Fatalf("append success attempt: %v", err)
	}
}

func TestRecommendationsUsePushHistoryAndPreferUnpushedDeliverable(t *testing.T) {
	application := newRecommendTestApp(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// The pushed movie establishes the series preference.
	pushed := seedRecommendMovie(t, application, "PUSH-001", func(m *domain.Movie) {
		m.Series = "HIT Series"
	})
	pushedResource := seedRecommendMagnet(t, application, pushed, "1111111111111111111111111111111111111111")
	acceptDelivery(t, application, pushed, pushedResource, now.Add(-3*24*time.Hour))

	// A related movie with a local deliverable resource should rank first.
	ready := seedRecommendMovie(t, application, "READY-001", func(m *domain.Movie) {
		m.Series = "HIT Series"
	})
	seedRecommendMagnet(t, application, ready, "2222222222222222222222222222222222222222")

	// A hot, unrelated movie without push affinity.
	seedRecommendMovie(t, application, "HOT-001", func(m *domain.Movie) {
		m.Rating = 4.9
	})

	items, err := application.Recommendations(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("no recommendations returned")
	}
	if items[0].Movie.NormalizedCode != "READY-001" {
		t.Fatalf("top recommendation = %q, want READY-001", items[0].Movie.NormalizedCode)
	}
	if items[0].Reason != "和已推送影片同系列" {
		t.Fatalf("top reason = %q", items[0].Reason)
	}
	if !items[0].HasDeliverableResource {
		t.Fatal("top recommendation does not flag its deliverable resource")
	}
	// The pushed movie only fills leftover slots and must not outrank the
	// unpushed related movie.
	for index, item := range items {
		if item.Movie.NormalizedCode == "PUSH-001" && index == 0 {
			t.Fatal("already pushed movie topped the list")
		}
	}
}

func TestRecommendationsFallBackToPopularityWithoutHistory(t *testing.T) {
	application := newRecommendTestApp(t)
	ctx := context.Background()

	seedRecommendMovie(t, application, "LOW-001", func(m *domain.Movie) {
		m.Rating = 1
	})
	seedRecommendMovie(t, application, "HIGH-001", func(m *domain.Movie) {
		m.Rating = 4.8
	})
	items, err := application.Recommendations(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("no recommendations returned")
	}
	if items[0].Movie.NormalizedCode != "HIGH-001" {
		t.Fatalf("fallback order = %q, want HIGH-001", items[0].Movie.NormalizedCode)
	}
	for _, item := range items {
		if item.Reason != "近期热门" && item.Reason != "评分较高" && item.Reason != "片库补充" {
			t.Fatalf("fallback reason = %q", item.Reason)
		}
	}
}
