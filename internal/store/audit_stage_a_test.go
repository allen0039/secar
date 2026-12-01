package store

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"mgb-light/internal/domain"
)

// AUDIT (independent): a sparse listing must never erase detail fields, and
// metadata lists must survive an empty-array update.
func TestAuditA4SparseUpdateNeverErasesDetails(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	full := domain.Movie{
		NormalizedCode: "AUD-001", Title: "full", Description: "desc",
		ReleaseDate: "2026-02-03", DurationMinutes: 90, Rating: 4.1, RatingCount: 7,
		CoverURL: "https://example.invalid/c.jpg", Maker: "M1", Publisher: "P1", Series: "S1",
		Directors: []string{"D1"}, Performers: []domain.Performer{{Name: "Alice"}}, Tags: []string{"t1"},
	}
	if err := st.UpsertMovie(ctx, &full); err != nil {
		t.Fatal(err)
	}
	// second writer sends explicit empty lists and empty strings
	sparse := domain.Movie{
		ID: full.ID, NormalizedCode: "AUD-001", Title: "",
		Directors: []string{}, Performers: []domain.Performer{}, Tags: []string{},
	}
	if err := st.UpsertMovie(ctx, &sparse); err != nil {
		t.Fatal(err)
	}
	got, err := st.MovieByID(ctx, full.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "full" || got.Description != "desc" || got.ReleaseDate != "2026-02-03" ||
		got.DurationMinutes != 90 || got.Rating != 4.1 || got.RatingCount != 7 ||
		got.CoverURL != "https://example.invalid/c.jpg" || got.Maker != "M1" ||
		got.Publisher != "P1" || got.Series != "S1" {
		raw, _ := json.Marshal(got)
		t.Fatalf("scalar fields wiped: %s", raw)
	}
	if len(got.Directors) != 1 || len(got.Performers) != 1 || len(got.Tags) != 1 {
		raw, _ := json.Marshal(got)
		t.Fatalf("list fields wiped: %s", raw)
	}
}

// AUDIT: ranking pages of the newest batch must all be readable, ordered by
// page then rank, and the same movie must appear once.
func TestAuditA3MultiPageBatchIsFullyReadable(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	batch := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	save := func(page int, codes ...string) {
		entries := make([]domain.RankingEntry, 0, len(codes))
		for i, code := range codes {
			entries = append(entries, domain.RankingEntry{
				Rank:  i + 1,
				Movie: domain.Movie{NormalizedCode: code, Title: code},
			})
		}
		r := domain.Ranking{SourceID: "avfan", Kind: "hot_24h", Page: page, CapturedAt: batch,
			RawHash: fmt.Sprintf("p%d", page), Entries: entries}
		if err := st.SaveRanking(ctx, &r); err != nil {
			t.Fatal(err)
		}
	}
	save(1, "P1-001", "P1-002")
	save(2, "P2-001", "P1-001") // duplicate movie across pages
	save(3, "P3-001")

	last, err := st.LatestRanking(ctx, "avfan", "hot_24h")
	if err != nil {
		t.Fatal(err)
	}
	if len(last.Entries) != 2 {
		t.Fatalf("single-page semantic broken: %d entries", len(last.Entries))
	}
	merged, err := st.LatestRankingPages(ctx, "avfan", "hot_24h", 3)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Pages != 3 {
		t.Fatalf("pages = %d", merged.Pages)
	}
	var codes []string
	for _, e := range merged.Entries {
		codes = append(codes, e.Movie.NormalizedCode)
	}
	want := []string{"P1-001", "P1-002", "P2-001", "P3-001"}
	if len(codes) != len(want) {
		t.Fatalf("codes = %#v want %#v", codes, want)
	}
	for i := range want {
		if codes[i] != want[i] {
			t.Fatalf("codes = %#v want %#v", codes, want)
		}
	}
}
