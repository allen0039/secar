package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

// copySehuatangFixture copies the shared fixture and rewrites one detail role
// into a fatal status, so a run can commit earlier threads and then fail.
func copySehuatangFixture(t *testing.T, role string, status int) string {
	t.Helper()
	return copySehuatangFixtureRoles(t, []string{role}, status)
}

// copySehuatangFixtureRoles rewrites several fixture pages at once. Every
// detail page set to 404 turns each thread into a placeholder post, which is
// how a run that parsed nothing but still "finished" is reproduced.
func copySehuatangFixtureRoles(t *testing.T, roles []string, status int) string {
	t.Helper()
	wanted := make(map[string]bool, len(roles))
	for _, role := range roles {
		wanted[role] = true
	}
	source := filepath.Join("..", "..", "testdata", "sehuatang")
	target := t.TempDir()
	err := filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if entry.IsDir() {
			return os.MkdirAll(destination, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(target, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	pages, _ := manifest["pages"].([]any)
	for _, page := range pages {
		entry, _ := page.(map[string]any)
		if role, _ := entry["role"].(string); wanted[role] {
			entry["status"] = status
			delete(wanted, role)
		}
	}
	if len(wanted) != 0 {
		t.Fatalf("fixture roles %v not found", roles)
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	return manifestPath
}

func TestSehuatangPartialFailureKeepsCommittedProgress(t *testing.T) {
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

	// The list order is 100001, 100003, 100002. Turning the third thread into a
	// login failure lets two posts commit before the run must stop.
	manifest := copySehuatangFixture(t, "detail-ed2k", 401)
	summary, err := application.SyncSehuatangPages(context.Background(), manifest, 1)
	if err == nil {
		t.Fatal("a fatal thread failure was reported as success")
	}
	if summary == nil {
		t.Fatal("partial failure discarded the committed summary")
	}
	if summary.Posts != 2 {
		t.Fatalf("committed posts = %d, want 2", summary.Posts)
	}
	if summary.Stage == "completed" || summary.Stage == "" {
		t.Fatalf("failed stage = %q", summary.Stage)
	}
	if !strings.Contains(err.Error(), "after 2 posts") {
		t.Fatalf("error summary lost committed progress: %v", err)
	}
	// The committed threads remain readable and the failed thread was not
	// written as a placeholder.
	if _, err := application.Store.ContentPostByExternalID(context.Background(), "sehuatang", "100001"); err != nil {
		t.Fatalf("committed post missing: %v", err)
	}
}

func TestSehuatangPlaceholderOnlyRunIsNotSuccess(t *testing.T) {
	application := newCollectionTestApp(t)
	// Every thread returns a recoverable 404, so the run "finishes" but only
	// writes degraded placeholder posts. That must not be reported as success.
	manifest := copySehuatangFixtureRoles(t,
		[]string{"detail-magnet", "detail-ed2k", "detail-torrent"}, http.StatusNotFound)
	summary, err := application.SyncSehuatangPages(context.Background(), manifest, 1)
	if err == nil {
		t.Fatal("a run that extracted no resource was reported as success")
	}
	if summary == nil {
		t.Fatal("zero-resource failure discarded the committed summary")
	}
	if summary.Posts != 3 || summary.Resources != 0 {
		t.Fatalf("placeholder summary = %#v", summary)
	}
	if summary.Stage == "completed" || summary.Stage == "" {
		t.Fatalf("failed stage = %q", summary.Stage)
	}
	if !strings.Contains(err.Error(), "no resource was extracted") {
		t.Fatalf("zero-resource error = %v", err)
	}
}
