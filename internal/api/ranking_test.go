package api_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"mgb-light/internal/domain"
)

func seedRankingPages(t *testing.T, env *testEnvironment, kind string, captured time.Time, pages [][]string) {
	t.Helper()
	ctx := context.Background()
	for pageIndex, codes := range pages {
		entries := make([]domain.RankingEntry, 0, len(codes))
		for index, code := range codes {
			entries = append(entries, domain.RankingEntry{
				Rank:  index + 1,
				Movie: domain.Movie{NormalizedCode: code, Title: code + " title", ReleaseDate: "2026-01-02"},
			})
		}
		ranking := domain.Ranking{
			SourceID: "avfan", Kind: kind, Page: pageIndex + 1, CapturedAt: captured,
			RawHash: fmt.Sprintf("%s-%d", kind, pageIndex+1),
			Entries: entries,
		}
		if err := env.app.Store.SaveRanking(ctx, &ranking); err != nil {
			t.Fatal(err)
		}
	}
}

func rankingCodes(t *testing.T, body map[string]any) []string {
	t.Helper()
	ranking, ok := body["ranking"].(map[string]any)
	if !ok {
		t.Fatalf("ranking payload = %#v", body)
	}
	rawEntries, ok := ranking["entries"].([]any)
	if !ok {
		t.Fatalf("entries = %#v", ranking["entries"])
	}
	codes := make([]string, 0, len(rawEntries))
	for _, raw := range rawEntries {
		entry, _ := raw.(map[string]any)
		movie, _ := entry["movie"].(map[string]any)
		code, _ := movie["normalized_code"].(string)
		codes = append(codes, code)
	}
	return codes
}

func TestLatestRankingMergesRequestedPages(t *testing.T) {
	env := newEnvironment(t, nil)
	batch := time.Date(2026, 5, 3, 9, 0, 0, 0, time.UTC)
	seedRankingPages(t, env, "hot_24h", batch, [][]string{
		{"AAAA-001", "AAAA-002"},
		{"BBBB-001", "BBBB-002"},
		{"CCCC-001"},
	})

	status, body, _ := env.request(t, http.MethodGet, "/api/rankings/latest?kind=hot_24h&pages=3", nil, "")
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	codes := rankingCodes(t, body)
	want := []string{"AAAA-001", "AAAA-002", "BBBB-001", "BBBB-002", "CCCC-001"}
	if len(codes) != len(want) {
		t.Fatalf("codes = %#v, want %#v", codes, want)
	}
	for index := range want {
		if codes[index] != want[index] {
			t.Fatalf("codes = %#v, want %#v", codes, want)
		}
	}

	status, single, _ := env.request(t, http.MethodGet, "/api/rankings/latest?kind=hot_24h&pages=1", nil, "")
	if status != http.StatusOK {
		t.Fatalf("single status=%d body=%#v", status, single)
	}
	if codes := rankingCodes(t, single); len(codes) != 2 {
		t.Fatalf("pages=1 returned %#v", codes)
	}

	status, defaults, _ := env.request(t, http.MethodGet, "/api/rankings/latest?kind=hot_24h", nil, "")
	if status != http.StatusOK {
		t.Fatalf("default status=%d body=%#v", status, defaults)
	}
	if codes := rankingCodes(t, defaults); len(codes) != 2 {
		t.Fatalf("default pages returned %#v", codes)
	}
}

func TestLatestRankingPageBounds(t *testing.T) {
	env := newEnvironment(t, nil)
	for _, raw := range []string{"0", "11", "abc", "-1"} {
		status, body, _ := env.request(t, http.MethodGet, "/api/rankings/latest?pages="+raw, nil, "")
		if status != http.StatusBadRequest {
			t.Fatalf("pages=%s status=%d body=%#v", raw, status, body)
		}
	}
	if status, _, _ := env.request(t, http.MethodGet, "/api/rankings/latest", nil, ""); status != http.StatusOK {
		t.Fatalf("empty ranking status=%d", status)
	}
}
