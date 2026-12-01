package subscription

import (
	"testing"

	"mgb-light/internal/domain"
)

func TestConditionsMatch(t *testing.T) {
	uncensored := true
	conditions := Conditions{
		CodePrefixes: []string{"SSIS-"},
		Actors:       []string{"Yua"},
		MinRating:    4,
		Uncensored:   &uncensored,
	}
	movie := domain.Movie{
		NormalizedCode: "SSIS-123",
		Title:          "Sample",
		Rating:         4.5,
		Performers:     []domain.Performer{{Name: "Yua"}},
		Metadata: map[string]any{
			"import": map[string]any{"uncensored": true},
		},
	}
	if !conditions.Match(movie) {
		t.Fatal("expected match")
	}
	movie.Rating = 3
	if conditions.Match(movie) {
		t.Fatal("expected rating mismatch")
	}
}

func TestSehuatangSubscriptionNormalizesSource(t *testing.T) {
	item := Subscription{ID: "sub-1", Name: "forum", Kind: KindSeHuaTang}
	item.Normalize()
	if item.SourceID != "sehuatang" {
		t.Fatalf("source_id = %q", item.SourceID)
	}
	if err := item.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestJavDBAPISubscriptionNormalizesSource(t *testing.T) {
	item := Subscription{ID: "sub-2", Name: "app", Kind: KindJavDBAPISearch, Query: "SSIS-001"}
	item.Normalize()
	if item.SourceID != "javdbapi" {
		t.Fatalf("source_id = %q", item.SourceID)
	}
	if err := item.Validate(); err != nil {
		t.Fatal(err)
	}
	missing := Subscription{ID: "sub-3", Name: "app", Kind: KindJavDBAPISearch}
	if err := missing.Validate(); err == nil {
		t.Fatal("App API subscription without a query must be rejected")
	}
}
