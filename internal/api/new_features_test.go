package api_test

import (
	"context"
	"net/http"
	"testing"

	"mgb-light/internal/domain"
)

func TestScrapeStatsAndPushRuleAPI(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	ctx := context.Background()
	movie := domain.Movie{NormalizedCode: "AUTO-001", Title: "metadata gap"}
	if err := env.app.Store.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}

	status, body, _ := env.request(t, http.MethodGet, "/api/stats/scrape", nil, "")
	if status != http.StatusOK {
		t.Fatalf("scrape stats status=%d body=%#v", status, body)
	}
	if body["unscraped"] != float64(1) || body["missing_cover"] != float64(1) {
		t.Fatalf("scrape stats = %#v", body)
	}
	status, body, _ = env.request(t, http.MethodGet, "/api/movies/unscraped?limit=10", nil, "")
	if status != http.StatusOK || len(body["movies"].([]any)) != 1 {
		t.Fatalf("unscraped status=%d body=%#v", status, body)
	}

	rule := map[string]any{
		"name": "auto prefix", "enabled": true, "priority": 10,
		"conditions": map[string]any{"code_prefixes": []string{"AUTO-"}},
		"target":     "clouddrive2", "auto_apply": true,
	}
	status, body, _ = env.request(t, http.MethodPost, "/api/push-rules", rule, token)
	if status != http.StatusOK {
		t.Fatalf("create push rule status=%d body=%#v", status, body)
	}
	ruleID, _ := body["id"].(string)
	if ruleID == "" {
		t.Fatalf("push rule id missing: %#v", body)
	}
	rule["id"] = ruleID
	rule["enabled"] = false
	status, body, _ = env.request(t, http.MethodPut, "/api/push-rules/"+ruleID, rule, token)
	if status != http.StatusOK || body["enabled"] != false {
		t.Fatalf("update push rule status=%d body=%#v", status, body)
	}
	status, _, _ = env.request(t, http.MethodDelete, "/api/push-rules/"+ruleID, nil, token)
	if status != http.StatusNoContent {
		t.Fatalf("delete push rule status=%d", status)
	}
}

func TestSehuatangSubscriptionAPI(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPost, "/api/subscriptions", map[string]any{
		"id": "sub-forum", "name": "forum", "enabled": true,
		"kind": "sehuatang_sync", "initial_mode": "watch", "max_pages": 1,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("create forum subscription status=%d body=%#v", status, body)
	}
	if body["source_id"] != "sehuatang" {
		t.Fatalf("subscription source = %#v", body)
	}
}
