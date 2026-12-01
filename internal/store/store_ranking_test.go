package store

import (
	"context"
	"testing"
	"time"

	"mgb-light/internal/domain"
)

func saveRankingPage(t *testing.T, st *Store, kind string, page int, captured time.Time, codes ...string) {
	t.Helper()
	entries := make([]domain.RankingEntry, 0, len(codes))
	for index, code := range codes {
		entries = append(entries, domain.RankingEntry{
			Rank: index + 1,
			Movie: domain.Movie{
				NormalizedCode: code,
				Title:          code + " title",
				ReleaseDate:    "2026-01-02",
			},
		})
	}
	ranking := domain.Ranking{
		SourceID: "avfan", Kind: kind, Page: page, CapturedAt: captured,
		RawHash: "hash-" + kind + "-" + time.Duration(page).String(),
		Entries: entries,
	}
	if err := st.SaveRanking(context.Background(), &ranking); err != nil {
		t.Fatalf("save ranking page %d: %v", page, err)
	}
}

func TestLatestRankingPagesReturnsEveryPageOfNewestBatch(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	batch := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	saveRankingPage(t, st, "hot_24h", 1, batch, "AAAA-001", "AAAA-002")
	saveRankingPage(t, st, "hot_24h", 2, batch, "BBBB-001", "BBBB-002")
	saveRankingPage(t, st, "hot_24h", 3, batch, "CCCC-001")
	// Older batch that must not leak into the result.
	saveRankingPage(t, st, "hot_24h", 1, batch.Add(-24*time.Hour), "OLD-001")

	ranking, err := st.LatestRankingPages(ctx, "avfan", "hot_24h", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(ranking.Entries) != 5 {
		t.Fatalf("entries = %d: %#v", len(ranking.Entries), ranking.Entries)
	}
	want := []string{"AAAA-001", "AAAA-002", "BBBB-001", "BBBB-002", "CCCC-001"}
	for index, entry := range ranking.Entries {
		if got := entry.Movie.NormalizedCode; got != want[index] {
			t.Fatalf("entry %d code = %q, want %q", index, got, want[index])
		}
		wantPage := index/2 + 1
		if entry.Page != wantPage {
			t.Fatalf("entry %d page = %d, want %d", index, entry.Page, wantPage)
		}
	}
	if ranking.Pages != 3 {
		t.Fatalf("pages = %d", ranking.Pages)
	}
}

func TestLatestRankingPagesHonorsPageLimitAndDeduplicates(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	batch := time.Date(2026, 5, 2, 10, 0, 0, 0, time.UTC)
	saveRankingPage(t, st, "hot_7d", 1, batch, "DUP-001", "UNIQ-001")
	saveRankingPage(t, st, "hot_7d", 2, batch, "DUP-001", "UNIQ-002")
	saveRankingPage(t, st, "hot_7d", 3, batch, "UNIQ-003")

	single, err := st.LatestRankingPages(ctx, "avfan", "hot_7d", 1)
	if err != nil {
		t.Fatal(err)
	}
	if single.Pages != 1 || len(single.Entries) != 2 {
		t.Fatalf("single page result = %#v", single)
	}

	two, err := st.LatestRankingPages(ctx, "avfan", "hot_7d", 2)
	if err != nil {
		t.Fatal(err)
	}
	if two.Pages != 2 || len(two.Entries) != 3 {
		t.Fatalf("two page result = %#v", two)
	}
	seen := map[string]bool{}
	for _, entry := range two.Entries {
		if seen[entry.Movie.ID] {
			t.Fatalf("duplicate movie in merged entries: %#v", two.Entries)
		}
		seen[entry.Movie.ID] = true
	}
}

func TestLatestRankingPagesEmptyStore(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.LatestRankingPages(context.Background(), "avfan", "hot_24h", 3); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
