package api_test

import (
	"context"
	"net/http"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/rules"
	"mgb-light/internal/store"
)

func TestListPushRunsFiltersByMovie(t *testing.T) {
	env := newEnvironment(t, nil)
	for _, movie := range []domain.Movie{
		{ID: "movie_test", NormalizedCode: "TEST-001", Title: "test movie"},
		{ID: "movie_other", NormalizedCode: "TEST-002", Title: "other movie"},
	} {
		copy := movie
		if err := env.app.Store.UpsertMovie(context.Background(), &copy); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.app.Store.EnsureSource(context.Background(), "sehuatang", "content", "SeHuaTang", ""); err != nil {
		t.Fatal(err)
	}
	for _, resource := range []domain.Resource{
		{ID: "resource-a", SourceID: "sehuatang", MovieID: "movie_test", AssetType: "magnet",
			URI: "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		{ID: "resource-b", SourceID: "sehuatang", MovieID: "movie_other", AssetType: "magnet",
			URI: "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
	} {
		copy := resource
		if err := env.app.Store.UpsertResource(context.Background(), &copy); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.app.Store.SavePushRule(context.Background(), &rules.Rule{
		ID: "rule-1", Name: "test rule", Enabled: true, Target: "qbittorrent",
		Conditions: rules.Conditions{CodePrefixes: []string{"TEST-"}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, run := range []store.PushRuleRun{
		{ID: "run-a", RuleID: "rule-1", MovieID: "movie_test", ResourceID: "resource-a", Matched: true, Action: "applied"},
		{ID: "run-b", RuleID: "rule-1", MovieID: "movie_other", ResourceID: "resource-b", Matched: false, Action: "skipped"},
	} {
		if err := env.app.Store.RecordPushRuleRun(context.Background(), run); err != nil {
			t.Fatal(err)
		}
	}
	status, body, _ := env.request(t, http.MethodGet, "/api/push-runs", nil, "")
	if status != http.StatusOK {
		t.Fatalf("unfiltered status=%d body=%#v", status, body)
	}
	if runs, _ := body["runs"].([]any); len(runs) != 2 {
		t.Fatalf("unfiltered runs=%#v", body["runs"])
	}
	status, body, _ = env.request(t, http.MethodGet, "/api/push-runs?movie_id=movie_test&limit=10", nil, "")
	if status != http.StatusOK {
		t.Fatalf("filtered status=%d body=%#v", status, body)
	}
	runs, _ := body["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("filtered runs=%#v", runs)
	}
	run, _ := runs[0].(map[string]any)
	if run["movie_id"] != "movie_test" || run["id"] != "run-a" {
		t.Fatalf("filtered run=%#v", run)
	}
}
