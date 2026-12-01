package store

import (
	"context"
	"testing"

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
