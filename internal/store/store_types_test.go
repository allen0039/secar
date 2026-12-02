package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/domain"
)

func TestJSONBRoundTrip(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{
		NormalizedCode: "JSONB-001",
		Title:          `中文标题 "quoted" \ backslash`,
		Directors:      []string{"导演一", `director "two"`},
		Tags:           []string{},
		ParseWarnings:  []string{`警告：缺少 "field"`},
	}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.MovieByCode(ctx, "jsonb-001")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Title != movie.Title {
		t.Fatalf("title = %q", loaded.Title)
	}
	if strings.Join(loaded.Directors, "|") != strings.Join(movie.Directors, "|") {
		t.Fatalf("directors = %#v", loaded.Directors)
	}
	if loaded.Tags == nil || len(loaded.Tags) != 0 {
		t.Fatalf("tags = %#v, want empty non-nil slice", loaded.Tags)
	}
	if strings.Join(loaded.ParseWarnings, "|") != strings.Join(movie.ParseWarnings, "|") {
		t.Fatalf("parse warnings = %#v", loaded.ParseWarnings)
	}

	post := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "jsonb-post", Title: "jsonb post",
		URL: "https://example.invalid/jsonb", ContentHash: "jsonb-hash",
		Images:        []string{"https://example.invalid/cover.jpg"},
		ParseWarnings: []string{},
		Metadata:      map[string]any{"resolution": "1080p"},
	}
	if err := st.UpsertContentPostRecord(ctx, &post); err != nil {
		t.Fatal(err)
	}
	stored, err := st.ContentPostByExternalID(ctx, "sehuatang", "jsonb-post")
	if err != nil {
		t.Fatal(err)
	}
	if stored.ParseWarnings == nil || len(stored.ParseWarnings) != 0 {
		t.Fatalf("empty parse warnings round trip = %#v", stored.ParseWarnings)
	}
	if len(stored.Images) != 1 || stored.Images[0] != "https://example.invalid/cover.jpg" {
		t.Fatalf("images round trip = %#v", stored.Images)
	}
	if stored.Metadata["resolution"] != "1080p" {
		t.Fatalf("metadata round trip = %#v", stored.Metadata)
	}

	resource := domain.Resource{
		SourceID: "sehuatang", AssetType: "magnet", URI: "magnet-jsonb",
		Quality:   []string{"1080p", `4K "best"`},
		Subtitles: []string{"中文"},
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	resourceLoaded, err := st.ResourceByID(ctx, resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(resourceLoaded.Quality, "|") != strings.Join(resource.Quality, "|") {
		t.Fatalf("quality = %#v", resourceLoaded.Quality)
	}
	if strings.Join(resourceLoaded.Subtitles, "|") != "中文" {
		t.Fatalf("subtitles = %#v", resourceLoaded.Subtitles)
	}
}

func TestBooleanRoundTrip(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryTarget(ctx, "qb-off", "qbittorrent", "off", false); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryTarget(ctx, "qb-on", "qbittorrent", "on", true); err != nil {
		t.Fatal(err)
	}
	sources, err := st.ListSources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		if enabled, ok := source["enabled"].(bool); !ok || !enabled {
			t.Fatalf("source %v enabled = %#v", source["id"], source["enabled"])
		}
	}
	if err := st.SaveSetting(ctx, "flag.secret", []byte("v"), true); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSetting(ctx, "flag.plain", []byte("v"), false); err != nil {
		t.Fatal(err)
	}
	_, secretFlag, err := st.LoadSetting(ctx, "flag.secret")
	if err != nil || !secretFlag {
		t.Fatalf("is_secret = %v err = %v", secretFlag, err)
	}
	_, secretFlag, err = st.LoadSetting(ctx, "flag.plain")
	if err != nil || secretFlag {
		t.Fatalf("is_secret = %v err = %v", secretFlag, err)
	}
	var enabled bool
	if err := st.DB().QueryRowContext(ctx,
		`SELECT enabled FROM delivery_targets WHERE id = 'qb-off'`).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("enabled stored as true for a false target")
	}
}

func TestTimestampOrdering(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	order := []time.Duration{0, 250 * time.Microsecond, 750 * time.Microsecond}
	for index, offset := range order {
		ranking := &domain.Ranking{
			SourceID:   "avfan",
			Kind:       "hot_24h",
			CapturedAt: base.Add(offset),
			Page:       1,
			RawHash:    "hash-" + string(rune('a'+index)),
		}
		if err := st.SaveRanking(ctx, ranking); err != nil {
			t.Fatal(err)
		}
	}
	rankings, err := st.Rankings(ctx, "avfan", "hot_24h", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rankings) != 3 {
		t.Fatalf("rankings = %d", len(rankings))
	}
	for index := 1; index < len(rankings); index++ {
		if rankings[index-1].CapturedAt.Before(rankings[index].CapturedAt) {
			t.Fatalf("rankings not ordered by true timestamp: %v then %v",
				rankings[index-1].CapturedAt, rankings[index].CapturedAt)
		}
	}
	if !rankings[0].CapturedAt.Equal(base.Add(750 * time.Microsecond)) {
		t.Fatalf("newest CapturedAt = %v", rankings[0].CapturedAt)
	}
}

func TestSearchMoviesJSONB(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movie := domain.Movie{
		NormalizedCode: "SEARCH-001",
		Title:          "plain title",
		Tags:           []string{"zebraapple"},
	}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	found, err := st.SearchMovies(ctx, "zebraapple", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].ID != movie.ID {
		t.Fatalf("jsonb search results = %#v", found)
	}
}
