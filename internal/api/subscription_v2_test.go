package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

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

// Renaming an existing subscription from the console round-trips the saved
// type, advanced conditions, initial mode and delivery behavior; the drawer
// must not fall back to defaults for fields it keeps hidden.
func TestSubscriptionNameOnlyUpdateKeepsSavedBehavior(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	ctx := context.Background()
	saved := subscription.Subscription{
		ID: "sub-name-only", Name: "old name", Enabled: true, Kind: subscription.KindPoolRule,
		Conditions: subscription.Conditions{
			CodePrefixes: []string{"SSIS-"}, TitleRegex: "^SSIS-",
		},
		Sources: []string{"sehuatang"}, Forums: []string{"103"},
		IncludeKeywords: []string{"中文字幕"}, ExcludeKeywords: []string{"合集"},
		MinSizeBytes: 2 << 30, MaxSizeBytes: 8 << 30, RequiredTier: 2,
		IntervalMinutes: 180, InitialMode: subscription.ModeBackfill,
		DeliveryTarget: subscription.DeliveryQB, SavePath: "/AV/keep",
		SkipEmbyExisting: true, AutoPush: false, Notify: true,
		UpgradeEnabled: true, UpgradeCutoffTier: 3, UpgradeCleanupMode: "keep", DelayHours: 48,
		State: subscription.StateWatch, Cursor: map[string]any{"page": 2},
		NextRunAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	if err := env.app.Store.SaveSubscription(ctx, &saved); err != nil {
		t.Fatal(err)
	}
	status, body, _ := env.request(t, http.MethodGet, "/api/subscriptions/"+saved.ID, nil, "")
	if status != http.StatusOK {
		t.Fatalf("get status=%d body=%#v", status, body)
	}
	// The drawer snapshot is now stale: a run advanced the scheduler state
	// after the operator opened it.
	advanced := saved
	advanced.State = subscription.StatePaused
	advanced.Cursor = map[string]any{"page": 9}
	advanced.NextRunAt = time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	lastRun := time.Date(2026, 1, 3, 4, 5, 6, 0, time.UTC)
	advanced.LastRunAt = &lastRun
	if err := env.app.Store.SaveSubscription(ctx, &advanced); err != nil {
		t.Fatal(err)
	}
	body["name"] = "new name"
	status, updated, _ := env.request(t, http.MethodPut, "/api/subscriptions/"+saved.ID, body, token)
	if status != http.StatusOK {
		t.Fatalf("update status=%d body=%#v", status, updated)
	}
	reloaded, err := env.app.Store.SubscriptionByID(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The PUT response must describe the row actually stored, including the
	// scheduler-owned columns the form payload never carried.
	if updated["state"] != reloaded.State {
		t.Fatalf("response state = %v, stored = %q", updated["state"], reloaded.State)
	}
	nextText, _ := updated["next_run_at"].(string)
	nextAt, parseErr := time.Parse(time.RFC3339Nano, nextText)
	if parseErr != nil || !nextAt.Equal(reloaded.NextRunAt) {
		t.Fatalf("response next_run_at = %q, stored = %s", nextText, reloaded.NextRunAt)
	}
	createdText, _ := updated["created_at"].(string)
	createdAt, parseErr := time.Parse(time.RFC3339Nano, createdText)
	if parseErr != nil || !createdAt.Equal(reloaded.CreatedAt) {
		t.Fatalf("response created_at = %q, stored = %s", createdText, reloaded.CreatedAt)
	}
	if reloaded.Name != "new name" || reloaded.Kind != saved.Kind {
		t.Fatalf("name/kind = %q/%q, want new name/%q", reloaded.Name, reloaded.Kind, saved.Kind)
	}
	if reloaded.InitialMode != subscription.ModeBackfill || reloaded.IntervalMinutes != 180 {
		t.Fatalf("run mode = %q/%d, want backfill/180", reloaded.InitialMode, reloaded.IntervalMinutes)
	}
	if reloaded.DeliveryTarget != subscription.DeliveryQB || reloaded.SavePath != "/AV/keep" {
		t.Fatalf("delivery = %q/%q", reloaded.DeliveryTarget, reloaded.SavePath)
	}
	if reloaded.AutoPush || !reloaded.Notify || !reloaded.SkipEmbyExisting {
		t.Fatalf("delivery flags = auto:%v notify:%v skipEmby:%v",
			reloaded.AutoPush, reloaded.Notify, reloaded.SkipEmbyExisting)
	}
	if len(reloaded.Forums) != 1 || reloaded.Forums[0] != "103" ||
		len(reloaded.IncludeKeywords) != 1 || reloaded.IncludeKeywords[0] != "中文字幕" {
		t.Fatalf("advanced filters = %#v", reloaded)
	}
	if reloaded.UpgradeCutoffTier != 3 || reloaded.UpgradeCleanupMode != "keep" || reloaded.DelayHours != 48 {
		t.Fatalf("upgrade fields = %#v", reloaded)
	}
	if reloaded.Conditions.TitleRegex != "^SSIS-" || len(reloaded.Conditions.CodePrefixes) != 1 {
		t.Fatalf("conditions = %#v", reloaded.Conditions)
	}
	// The stale drawer payload must not rewind the scheduler.
	if reloaded.State != subscription.StatePaused || reloaded.Cursor["page"] != float64(9) {
		t.Fatalf("scheduler state/cursor = %q/%#v, want paused/page 9", reloaded.State, reloaded.Cursor)
	}
	if !reloaded.NextRunAt.Equal(advanced.NextRunAt) {
		t.Fatalf("next_run_at = %s, want %s", reloaded.NextRunAt, advanced.NextRunAt)
	}
	if reloaded.LastRunAt == nil || !reloaded.LastRunAt.Equal(lastRun) {
		t.Fatalf("last_run_at = %#v, want %s", reloaded.LastRunAt, lastRun)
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
