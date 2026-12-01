package store

import (
	"context"
	"testing"

	"mgb-light/internal/domain"
)

func detailedMovie() domain.Movie {
	return domain.Movie{
		NormalizedCode:  "MERG-001",
		Title:           "detailed title",
		Description:     "detailed description",
		ReleaseDate:     "2026-03-04",
		DurationMinutes: 120,
		Rating:          4.5,
		RatingCount:     321,
		CoverURL:        "https://example.invalid/cover.jpg",
		Maker:           "Maker A",
		Publisher:       "Publisher A",
		Series:          "Series A",
		Directors:       []string{"Director A"},
		Performers:      []domain.Performer{{Name: "Alice", Gender: "female"}},
		Tags:            []string{"4K", "CNSUB"},
	}
}

func sparseMovie(id string) domain.Movie {
	return domain.Movie{ID: id, NormalizedCode: "MERG-001", Title: "sparse listing title"}
}

func assertDetailed(t *testing.T, movie *domain.Movie) {
	t.Helper()
	if movie.Description != "detailed description" ||
		movie.ReleaseDate != "2026-03-04" || movie.DurationMinutes != 120 ||
		movie.Rating != 4.5 || movie.RatingCount != 321 ||
		movie.CoverURL != "https://example.invalid/cover.jpg" ||
		movie.Maker != "Maker A" || movie.Publisher != "Publisher A" || movie.Series != "Series A" {
		t.Fatalf("scalar fields were wiped: %#v", movie)
	}
	if len(movie.Directors) != 1 || movie.Directors[0] != "Director A" {
		t.Fatalf("directors = %#v", movie.Directors)
	}
	if len(movie.Performers) != 1 || movie.Performers[0].Name != "Alice" {
		t.Fatalf("performers = %#v", movie.Performers)
	}
	if len(movie.Tags) != 2 || movie.Tags[0] != "4K" {
		t.Fatalf("tags = %#v", movie.Tags)
	}
}

func TestUpsertMovieKeepsExistingDetailsOnSparseUpdate(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	detailed := detailedMovie()
	if err := st.UpsertMovie(ctx, &detailed); err != nil {
		t.Fatal(err)
	}
	sparse := sparseMovie(detailed.ID)
	if err := st.UpsertMovie(ctx, &sparse); err != nil {
		t.Fatal(err)
	}
	stored, err := st.MovieByID(ctx, detailed.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertDetailed(t, stored)
	if stored.Title != "sparse listing title" {
		t.Fatalf("title = %q", stored.Title)
	}
}

func TestUpsertMovieTxKeepsExistingDetailsOnSparseUpdate(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	detailed := detailedMovie()
	ranking := domain.Ranking{
		SourceID: "avfan", Kind: "hot_24h", Page: 1, RawHash: "fixture",
		Entries: []domain.RankingEntry{{Rank: 1, Movie: detailed}},
	}
	if err := st.SaveRanking(ctx, &ranking); err != nil {
		t.Fatal(err)
	}
	movieID := ranking.Entries[0].Movie.ID
	if movieID == "" {
		t.Fatal("ranking save did not assign a movie id")
	}
	sparse := sparseMovie(movieID)
	sparseRanking := domain.Ranking{
		SourceID: "avfan", Kind: "hot_7d", Page: 1, RawHash: "fixture-2",
		Entries: []domain.RankingEntry{{Rank: 1, Movie: sparse}},
	}
	if err := st.SaveRanking(ctx, &sparseRanking); err != nil {
		t.Fatal(err)
	}
	stored, err := st.MovieByID(ctx, movieID)
	if err != nil {
		t.Fatal(err)
	}
	assertDetailed(t, stored)
	if stored.Title != "sparse listing title" {
		t.Fatalf("title = %q", stored.Title)
	}
}

func TestUpsertMovieUpdatesPopulatedFields(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	detailed := detailedMovie()
	if err := st.UpsertMovie(ctx, &detailed); err != nil {
		t.Fatal(err)
	}
	update := domain.Movie{
		ID: detailed.ID, NormalizedCode: "MERG-001", Title: "new title",
		Description: "new description", CoverURL: "https://example.invalid/new.jpg",
		Rating: 4.9, RatingCount: 999, Maker: "Maker B",
		Performers: []domain.Performer{{Name: "Bob", Gender: "female"}},
		Tags:       []string{"1080p"},
	}
	if err := st.UpsertMovie(ctx, &update); err != nil {
		t.Fatal(err)
	}
	stored, err := st.MovieByID(ctx, detailed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Title != "new title" || stored.Description != "new description" ||
		stored.CoverURL != "https://example.invalid/new.jpg" || stored.Rating != 4.9 ||
		stored.RatingCount != 999 || stored.Maker != "Maker B" {
		t.Fatalf("populated update ignored: %#v", stored)
	}
	if len(stored.Performers) != 1 || stored.Performers[0].Name != "Bob" {
		t.Fatalf("performers = %#v", stored.Performers)
	}
	if len(stored.Tags) != 1 || stored.Tags[0] != "1080p" {
		t.Fatalf("tags = %#v", stored.Tags)
	}
	if stored.ReleaseDate != "2026-03-04" || stored.Series != "Series A" || stored.DurationMinutes != 120 {
		t.Fatalf("fields absent from the update were wiped: %#v", stored)
	}
}

func TestUpsertMovieKeepsTitleWhenIncomingTitleIsEmpty(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	detailed := detailedMovie()
	if err := st.UpsertMovie(ctx, &detailed); err != nil {
		t.Fatal(err)
	}
	blank := domain.Movie{ID: detailed.ID, NormalizedCode: "MERG-001", Title: ""}
	if err := st.UpsertMovie(ctx, &blank); err != nil {
		t.Fatal(err)
	}
	stored, err := st.MovieByID(ctx, detailed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Title != "detailed title" {
		t.Fatalf("title = %q", stored.Title)
	}
}

func TestUpsertMovieKeepsCodeWhenIncomingCodeIsEmpty(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	detailed := detailedMovie()
	if err := st.UpsertMovie(ctx, &detailed); err != nil {
		t.Fatal(err)
	}
	blank := domain.Movie{ID: detailed.ID, Title: "no code entry"}
	if err := st.UpsertMovie(ctx, &blank); err != nil {
		t.Fatal(err)
	}
	stored, err := st.MovieByID(ctx, detailed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.NormalizedCode != "MERG-001" {
		t.Fatalf("normalized code = %q", stored.NormalizedCode)
	}
}
