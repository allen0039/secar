package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"mgb-light/internal/app"
	"mgb-light/internal/domain"
	"mgb-light/internal/subscription"
)

func TestSubscriptionPreviewAPIIsReadOnly(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	ctx := context.Background()
	movie := domain.Movie{NormalizedCode: "API-PREV-001", Title: "preview movie"}
	if err := env.app.Store.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	infohash := strings.Repeat("7", 40)
	resource := domain.Resource{SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI: "magnet:?xt=urn:btih:" + infohash, Infohash: infohash,
		Name: "API-PREV-001 中文字幕 1080p", SizeBytes: int64(4) << 30,
		Metadata: map[string]any{"import": map[string]any{"forum_id": "103"}}}
	if err := env.app.Store.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}

	status, body, _ := env.request(t, http.MethodPost, "/api/subscriptions/preview", map[string]any{
		"name": "preview", "kind": "pool_rule", "enabled": true,
		"include_keywords": []string{"中文字幕"},
	}, token)
	if status != http.StatusOK {
		t.Fatalf("preview status=%d body=%#v", status, body)
	}
	if matched, _ := body["matched"].(float64); matched != 1 {
		t.Fatalf("preview matched = %#v", body["matched"])
	}
	if samples, _ := body["samples"].([]any); len(samples) != 1 {
		t.Fatalf("preview samples = %#v", body["samples"])
	}

	status, list, _ := env.request(t, http.MethodGet, "/api/subscriptions", nil, "")
	if status != http.StatusOK {
		t.Fatalf("list status=%d", status)
	}
	if items, _ := list["subscriptions"].([]any); len(items) != 0 {
		t.Fatalf("preview persisted subscriptions: %#v", list)
	}
	jobs, err := env.app.Store.DeliveryJobs(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("preview created delivery jobs: %#v", jobs)
	}
}

func TestQuickSubscriptionAPIIsIdempotent(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	body := map[string]any{"kind": "movie", "value": "API-QUICK-001"}

	status, first, _ := env.request(t, http.MethodPost, "/api/subscriptions/quick", body, token)
	if status != http.StatusCreated {
		t.Fatalf("first quick status=%d body=%#v", status, first)
	}
	firstID, _ := first["id"].(string)
	if firstID == "" || first["kind"] != "movie" {
		t.Fatalf("first quick body = %#v", first)
	}
	status, second, _ := env.request(t, http.MethodPost, "/api/subscriptions/quick", body, token)
	if status != http.StatusOK {
		t.Fatalf("second quick status=%d body=%#v", status, second)
	}
	if secondID, _ := second["id"].(string); secondID != firstID {
		t.Fatalf("quick subscription duplicated: %q vs %q", firstID, secondID)
	}

	status, bad, _ := env.request(t, http.MethodPost, "/api/subscriptions/quick",
		map[string]any{"kind": "bogus", "value": "x"}, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("bad quick status=%d body=%#v", status, bad)
	}
}

func TestSubscriptionItemsAPIAndActions(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	ctx := context.Background()
	sub, _, err := env.app.QuickSubscribe(ctx, subscription.KindMovie, "API-ITEM-001",
		app.QuickSubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "API-ITEM-001", Title: "item movie"}
	if err := env.app.Store.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	infohash := strings.Repeat("8", 40)
	resource := domain.Resource{SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI: "magnet:?xt=urn:btih:" + infohash, Infohash: infohash,
		Name: "API-ITEM-001 中文字幕 1080p", SizeBytes: int64(4) << 30}
	if err := env.app.Store.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	itemKey := "movie:" + movie.ID
	item := subscription.Item{SubscriptionID: sub.ID, ItemKey: itemKey, MovieID: movie.ID,
		Code: "API-ITEM-001", State: subscription.ItemPendingReview}
	if err := env.app.Store.UpsertSubscriptionItem(ctx, &item); err != nil {
		t.Fatal(err)
	}

	status, list, _ := env.request(t, http.MethodGet, "/api/subscriptions/"+sub.ID+"/items?state=pending_review", nil, "")
	if status != http.StatusOK {
		t.Fatalf("items status=%d body=%#v", status, list)
	}
	if items, _ := list["items"].([]any); len(items) != 1 {
		t.Fatalf("items = %#v", list)
	}

	status, acted, _ := env.request(t, http.MethodPost,
		"/api/subscriptions/"+sub.ID+"/items/"+itemKey+"/action", map[string]any{"action": "ignore"}, token)
	if status != http.StatusOK {
		t.Fatalf("ignore status=%d body=%#v", status, acted)
	}
	if acted["state"] != subscription.ItemIgnored {
		t.Fatalf("ignore state = %#v", acted["state"])
	}

	status, retried, _ := env.request(t, http.MethodPost,
		"/api/subscriptions/"+sub.ID+"/items/"+itemKey+"/action", map[string]any{"action": "retry"}, token)
	if status != http.StatusOK {
		t.Fatalf("retry status=%d body=%#v", status, retried)
	}
	if retried["state"] != subscription.ItemPendingReview {
		t.Fatalf("retry state = %#v", retried["state"])
	}
	if retried["resource_id"] != resource.ID {
		t.Fatalf("retry resource = %#v", retried["resource_id"])
	}

	status, _, _ = env.request(t, http.MethodPost,
		"/api/subscriptions/"+sub.ID+"/items/"+itemKey+"/action", map[string]any{"action": "bogus"}, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("bogus action status=%d", status)
	}
	status, _, _ = env.request(t, http.MethodGet, "/api/subscriptions/sub-missing/items", nil, "")
	if status != http.StatusNotFound {
		t.Fatalf("missing subscription items status=%d", status)
	}

	status, body, _ := env.request(t, http.MethodGet, "/api/subscriptions", nil, "")
	if status != http.StatusOK {
		t.Fatalf("list status=%d body=%#v", status, body)
	}
	subscriptions, _ := body["subscriptions"].([]any)
	if len(subscriptions) != 1 {
		t.Fatalf("subscriptions = %#v", subscriptions)
	}
	counts, _ := subscriptions[0].(map[string]any)["counts"].(map[string]any)
	if total, _ := counts["total"].(float64); total != 1 {
		t.Fatalf("counts = %#v", counts)
	}
}
