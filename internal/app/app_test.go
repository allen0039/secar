package app

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/store/storetest"
)

func TestSehuatangFixtureCreatesSearchableMovieAndResources(t *testing.T) {
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Database.URL = storetest.DSN(t)
	cfg.Proxy.Enabled = false
	cfg.Proxy.DefaultURL = ""
	application, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	if err := application.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}

	manifest := filepath.Join("..", "..", "testdata", "sehuatang", "manifest.json")
	summary, err := application.SyncSehuatangPages(context.Background(), manifest, 1)
	if err != nil {
		t.Fatal(err)
	}
	if summary.CreatedMovies != 3 || summary.Resources != 3 {
		t.Fatalf("summary = %#v", summary)
	}
	movie, err := application.Store.MovieByCode(context.Background(), "EBWH-361")
	if err != nil {
		t.Fatal(err)
	}
	if movie.Title == "" {
		t.Fatal("fixture movie title is empty")
	}
	resources, err := application.Store.ResourcesForMovie(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 1 || resources[0].AssetType != "magnet" {
		t.Fatalf("resources = %#v", resources)
	}
	movies, err := application.SearchMovies(context.Background(), "EBWH-361", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 || movies[0].ID != movie.ID {
		t.Fatalf("search movies = %#v", movies)
	}
}

func TestInitialAVFanSyncAtWaitsForConfiguredInterval(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "app-test-master-key-material")
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Database.URL = storetest.DSN(t)
	cfg.Proxy.Enabled = false
	cfg.Proxy.DefaultURL = ""
	application, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	if err := application.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	if got, want := application.initialAVFanSyncAt(now), now.Add(15*time.Second); !got.Equal(want) {
		t.Fatalf("initial sync without snapshots = %s, want %s", got, want)
	}

	stale := now.Add(-2 * time.Hour)
	for _, kind := range avfanRankingKinds {
		ranking := &domain.Ranking{
			SourceID:   "avfan",
			Kind:       kind,
			CapturedAt: stale,
			Page:       1,
			RawHash:    kind + "-stale",
		}
		if err := application.Store.SaveRanking(context.Background(), ranking); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := application.initialAVFanSyncAt(now), now.Add(15*time.Second); !got.Equal(want) {
		t.Fatalf("initial sync with stale snapshots = %s, want %s", got, want)
	}

	captured := now.Add(-5 * time.Minute)
	for _, kind := range avfanRankingKinds {
		ranking := &domain.Ranking{
			SourceID:   "avfan",
			Kind:       kind,
			CapturedAt: captured,
			Page:       1,
			RawHash:    kind + "-recent",
		}
		if err := application.Store.SaveRanking(context.Background(), ranking); err != nil {
			t.Fatal(err)
		}
	}
	want := captured.Add(application.Integrations.Interval())
	if got := application.initialAVFanSyncAt(now); !got.Equal(want) {
		t.Fatalf("initial sync with recent snapshots = %s, want %s", got, want)
	}
}

func TestMergeMoviePreservesDetailMetadata(t *testing.T) {
	destination := domain.Movie{
		Title: "listing",
		Metadata: map[string]any{
			"screenshots": []string{},
		},
	}
	source := domain.Movie{
		Description: "detail",
		Metadata: map[string]any{
			"screenshots": []string{"https://img.test/sample-1.jpg"},
			"trailer_url": "https://media.test/trailer.mp4",
		},
	}
	mergeMovie(&destination, &source)
	if destination.Description != "detail" {
		t.Fatalf("description = %q", destination.Description)
	}
	screenshots, _ := destination.Metadata["screenshots"].([]string)
	if len(screenshots) != 1 || screenshots[0] != "https://img.test/sample-1.jpg" {
		t.Fatalf("screenshots = %#v", screenshots)
	}
	if trailer, _ := destination.Metadata["trailer_url"].(string); trailer != "https://media.test/trailer.mp4" {
		t.Fatalf("trailer = %q", trailer)
	}
}
