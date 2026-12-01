package metadata

import (
	"testing"

	"mgb-light/internal/domain"
)

func TestMergeIsFillOnly(t *testing.T) {
	primary := domain.Movie{
		NormalizedCode: "ABC-123",
		Title:          "Primary title",
		CoverURL:       "primary.jpg",
		Rating:         4.8,
		Tags:           []string{"primary"},
		Metadata:       map[string]any{"field_authorship": map[string]any{"title": "avbase"}},
	}
	secondary := domain.Movie{
		NormalizedCode: "ABC-123",
		Title:          "JavDB title",
		Description:    "supplement",
		CoverURL:       "secondary.jpg",
		Maker:          "Maker",
		Rating:         3.0,
		Tags:           []string{"secondary"},
	}
	merged, filled := Merge(primary, "avbase", secondary, "javdb")
	if merged.Title != "Primary title" || merged.CoverURL != "primary.jpg" || merged.Rating != 4.8 {
		t.Fatalf("primary overwritten: %#v", merged)
	}
	if merged.Description != "supplement" || merged.Maker != "Maker" {
		t.Fatalf("secondary not used as fill: %#v", merged)
	}
	if len(merged.Tags) != 2 || len(filled) == 0 {
		t.Fatalf("tags=%v filled=%v", merged.Tags, filled)
	}
	authorship := stringMap(merged.Metadata["field_authorship"])
	if authorship["title"] != "avbase" || authorship["description"] != "javdb" {
		t.Fatalf("authorship=%v", authorship)
	}
}
