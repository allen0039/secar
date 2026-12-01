package rules

import (
	"testing"

	"mgb-light/internal/domain"
)

func TestRuleEvaluate(t *testing.T) {
	uncensored := true
	rule := Rule{
		ID: "r1", Name: "FC2 4K", Enabled: true, Priority: 10, Target: "qbittorrent",
		Conditions: Conditions{
			CodePrefixes: []string{"FC2-PPV-"}, MinSizeBytes: 1 << 30,
			Uncensored: &uncensored, AssetTypes: []string{"magnet"},
			TitleRegex: `4K|2160p`,
		},
	}
	if err := rule.Validate(); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{
		NormalizedCode: "FC2-PPV-1234567", Title: "FC2 4K title",
		Metadata: map[string]any{"import": map[string]any{"uncensored": true}},
	}
	resource := domain.Resource{
		AssetType: "magnet", SourceID: "agaghhh", SizeBytes: 2 << 30,
		Name: "FC2-PPV-1234567",
		Metadata: map[string]any{"import": map[string]any{
			"forum_id": "5208", "forum_type": "FC2HD", "tags": []any{"solo"},
		}},
	}
	decision := rule.Evaluate(movie, resource)
	if !decision.Matched {
		t.Fatalf("decision=%#v", decision)
	}
	resource.SizeBytes = 100
	if decision := rule.Evaluate(movie, resource); decision.Matched || decision.Error != "below_min_size" {
		t.Fatalf("size decision=%#v", decision)
	}
}

func TestCollectionRequiresOptIn(t *testing.T) {
	rule := Rule{
		ID: "r2", Name: "tags", Enabled: true, Target: "qbittorrent",
		Conditions: Conditions{Tags: []string{"collection"}},
	}
	resource := domain.Resource{Metadata: map[string]any{"kind": "collection"}}
	if decision := rule.Evaluate(domain.Movie{}, resource); decision.Matched {
		t.Fatalf("collection matched without opt-in: %#v", decision)
	}
}

func TestUnimplementedAria2TargetIsRejected(t *testing.T) {
	rule := Rule{ID: "r3", Name: "aria2", Target: "aria2", Conditions: Conditions{CodePrefixes: []string{"TEST-"}}}
	if err := rule.Validate(); err == nil {
		t.Fatal("aria2 target was accepted but no delivery adapter exists")
	}
	for _, target := range []string{"qbittorrent", "clouddrive2", "cd2"} {
		rule := Rule{ID: "r-" + target, Name: target, Target: target,
			Conditions: Conditions{CodePrefixes: []string{"TEST-"}}}
		if err := rule.Validate(); err != nil {
			t.Fatalf("target %q rejected: %v", target, err)
		}
	}
}
