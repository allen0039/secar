package store

import (
	"context"
	"testing"

	"mgb-light/internal/domain"
)

func TestScrapeStatsAndUnscrapedMovies(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movies := []domain.Movie{
		{
			NormalizedCode: "FULL-001", Title: "complete",
			Description: "description", CoverURL: "https://img.example/1.jpg",
			Maker: "Maker", Performers: []domain.Performer{{Name: "Actor"}},
		},
		{
			NormalizedCode: "PART-002", Title: "missing fields",
			Description: "", CoverURL: "",
			Maker: "", Performers: nil,
		},
		{
			NormalizedCode: "", Title: "missing code and maker",
			Description: "description", CoverURL: "https://img.example/3.jpg",
			Maker: "", Performers: []domain.Performer{{Name: "Actor"}},
		},
	}
	for index := range movies {
		if err := st.UpsertMovie(ctx, &movies[index]); err != nil {
			t.Fatal(err)
		}
	}

	stats, err := st.ScrapeStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Movies != 3 || stats.Complete != 1 || stats.Unscraped != 2 {
		t.Fatalf("scrape stats = %#v", stats)
	}
	if stats.MissingCover != 1 || stats.MissingDescription != 1 ||
		stats.MissingPerformers != 1 || stats.MissingMaker != 2 || stats.MissingCode != 1 {
		t.Fatalf("field stats = %#v", stats)
	}
	if stats.ScrapeCompleteRatio < 33 || stats.ScrapeCompleteRatio > 34 {
		t.Fatalf("complete ratio = %f", stats.ScrapeCompleteRatio)
	}

	unscraped, err := st.UnscrapedMovies(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(unscraped) != 2 {
		t.Fatalf("unscraped movies = %#v", unscraped)
	}
	for _, movie := range unscraped {
		if !IsUnscraped(movie) {
			t.Fatalf("movie not classified as unscraped: %#v", movie)
		}
	}
}
