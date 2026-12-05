package app

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/emby"
	"mgb-light/internal/integrations"
	"mgb-light/internal/store"
	"mgb-light/internal/subscription"
	"mgb-light/internal/telegram"
	"mgb-light/internal/testqb"
)

func configureSubscriptionQB(t *testing.T, application *App, fake *testqb.Server) {
	t.Helper()
	if _, err := application.Integrations.Update(context.Background(), integrations.Update{
		QBittorrentURL:     fake.URL,
		QBittorrentUser:    fake.Username,
		QBittorrentPass:    fake.Password,
		QBittorrentSaveDir: "/downloads",
	}); err != nil {
		t.Fatal(err)
	}
}

// configureSubscriptionEmby enables a synthetic Emby connection and returns the
// fingerprint that operational reads require. Without it, active rows are
// history only and must not suppress a subscription.
func configureSubscriptionEmby(t *testing.T, application *App) string {
	t.Helper()
	enabled := true
	if _, err := application.Integrations.Update(context.Background(), integrations.Update{
		EmbyEnabled: &enabled,
		EmbyURL:     "http://emby.subscription.test",
		EmbyAPIKey:  "test-key",
	}); err != nil {
		t.Fatal(err)
	}
	fingerprint := application.EmbyConnectionFingerprint()
	if fingerprint == "" {
		t.Fatal("synthetic Emby connection has no fingerprint")
	}
	return fingerprint
}

func subscriptionItemByMovie(t *testing.T, application *App, subscriptionID, movieID string) *subscription.Item {
	t.Helper()
	item, err := application.Store.SubscriptionItemByKey(context.Background(), subscriptionID, "movie:"+movieID)
	if err != nil {
		t.Fatalf("load subscription item: %v", err)
	}
	return item
}

func seedSubscriptionMovie(t *testing.T, application *App, code string) *domain.Movie {
	t.Helper()
	movie := &domain.Movie{NormalizedCode: code, Title: code + " fixture"}
	if err := application.Store.UpsertMovie(context.Background(), movie); err != nil {
		t.Fatal(err)
	}
	return movie
}

func seedSubscriptionResource(t *testing.T, application *App, movie *domain.Movie, name string) *domain.Resource {
	t.Helper()
	sum := sha1.Sum([]byte(movie.NormalizedCode + "\x00" + name))
	infohash := hex.EncodeToString(sum[:])
	resource := &domain.Resource{
		SourceID:  "sehuatang",
		MovieID:   movie.ID,
		AssetType: "magnet",
		URI:       "magnet:?xt=urn:btih:" + infohash,
		Infohash:  infohash,
		Name:      name,
		SizeBytes: int64(5) << 30,
		Metadata: map[string]any{
			"import": map[string]any{"forum_id": "103", "forum_name": "中文字幕"},
		},
	}
	if err := application.Store.UpsertResource(context.Background(), resource); err != nil {
		t.Fatal(err)
	}
	return resource
}

// Scenario 1: a single-movie subscription waits for the pool, then a simulated
// sehuatang ingest auto-delivers exactly once and Emby arrival completes it.
func TestMovieSubscriptionWaitsThenDeliversAndCompletes(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	fake := testqb.New()
	defer fake.Close()
	configureSubscriptionQB(t, application, fake)
	ctx := context.Background()

	sub, created, err := application.QuickSubscribe(ctx, subscription.KindMovie, "SSIS-001",
		QuickSubscribeOptions{AutoPush: true, DeliveryTarget: subscription.DeliveryQB})
	if err != nil || !created {
		t.Fatalf("quick subscribe created=%v err=%v", created, err)
	}
	if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	movie, err := application.Store.MovieByCode(ctx, "SSIS-001")
	if err != nil {
		t.Fatalf("placeholder anchor movie missing: %v", err)
	}
	item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
	if item.State != subscription.ItemWaitingResource {
		t.Fatalf("first run state = %q, want waiting_resource", item.State)
	}
	if fake.AddCount() != 0 {
		t.Fatalf("waiting subscription submitted %d download(s)", fake.AddCount())
	}

	resource := seedSubscriptionResource(t, application, movie, "SSIS-001 中文字幕 1080p")
	if err := application.OnResourcesIngested(ctx, []string{movie.ID}, []string{resource.ID}); err != nil {
		t.Fatal(err)
	}
	item = subscriptionItemByMovie(t, application, sub.ID, movie.ID)
	if item.State != subscription.ItemPushed {
		t.Fatalf("after ingest state = %q, want pushed", item.State)
	}
	if item.ResourceID != resource.ID || item.DeliveryJobID == "" {
		t.Fatalf("after ingest resource=%q job=%q", item.ResourceID, item.DeliveryJobID)
	}
	if fake.AddCount() != 1 {
		t.Fatalf("qB add count = %d, want 1", fake.AddCount())
	}

	embyItem := &domain.EmbyItem{EmbyID: "emby-ssis-001", Name: "SSIS-001 中文字幕", Code: "SSIS-001",
		MovieID: movie.ID, VersionTier: 2, Status: "active"}
	if err := application.Store.UpsertEmbyItem(ctx, embyItem); err != nil {
		t.Fatal(err)
	}
	application.handleEmbyArrivalForSubscriptions(ctx, embyItem)
	item = subscriptionItemByMovie(t, application, sub.ID, movie.ID)
	if item.State != subscription.ItemCompleted {
		t.Fatalf("after Emby arrival state = %q, want completed", item.State)
	}
	if len(item.EmbyItemIDs) != 1 || item.EmbyItemIDs[0] != "emby-ssis-001" {
		t.Fatalf("emby item ids = %#v", item.EmbyItemIDs)
	}

	// A second ingest pass must not re-deliver a terminal item.
	resource2 := seedSubscriptionResource(t, application, movie, "SSIS-001 中文字幕 2160p")
	if err := application.OnResourcesIngested(ctx, []string{movie.ID}, []string{resource2.ID}); err != nil {
		t.Fatal(err)
	}
	item = subscriptionItemByMovie(t, application, sub.ID, movie.ID)
	if item.State != subscription.ItemCompleted || fake.AddCount() != 1 {
		t.Fatalf("terminal item regressed: state=%q adds=%d", item.State, fake.AddCount())
	}
	counts, err := application.Store.SubscriptionItemCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot := counts[sub.ID]; snapshot.Completed != 1 || snapshot.Total != 1 {
		t.Fatalf("counts = %#v", snapshot)
	}
}

// Scenario 2: skip_emby_existing marks the item skipped instead of downloading.
func TestSubscriptionSkipsWhenEmbyAlreadyHasMovie(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	fake := testqb.New()
	defer fake.Close()
	configureSubscriptionQB(t, application, fake)
	ctx := context.Background()

	movie := seedSubscriptionMovie(t, application, "SSIS-002")
	fingerprint := configureSubscriptionEmby(t, application)
	embyItem := &domain.EmbyItem{EmbyID: "emby-ssis-002", Name: "SSIS-002", Code: "SSIS-002",
		MovieID: movie.ID, VersionTier: 3, Status: "active", ConnectionFingerprint: fingerprint}
	if err := application.Store.UpsertEmbyItem(ctx, embyItem); err != nil {
		t.Fatal(err)
	}
	sub, created, err := application.QuickSubscribe(ctx, subscription.KindMovie, "SSIS-002",
		QuickSubscribeOptions{AutoPush: true, DeliveryTarget: subscription.DeliveryQB})
	if err != nil || !created {
		t.Fatalf("quick subscribe created=%v err=%v", created, err)
	}
	if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
	if item.State != subscription.ItemSkippedEmby {
		t.Fatalf("state = %q, want skipped_emby", item.State)
	}
	if item.CurrentTier != 3 {
		t.Fatalf("current tier = %d, want 3", item.CurrentTier)
	}
	if fake.AddCount() != 0 {
		t.Fatalf("skipped subscription submitted %d download(s)", fake.AddCount())
	}
}

// Scenario 3: an Emby user deletion converges the item to user_deleted and a
// later ingest must not download the movie again.
func TestUserDeletedEmbyItemBlocksLaterReDelivery(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	fake := testqb.New()
	defer fake.Close()
	configureSubscriptionQB(t, application, fake)
	ctx := context.Background()

	movie := seedSubscriptionMovie(t, application, "SSIS-003")
	fingerprint := configureSubscriptionEmby(t, application)
	embyItem := &domain.EmbyItem{EmbyID: "emby-ssis-003", Name: "SSIS-003", Code: "SSIS-003",
		MovieID: movie.ID, VersionTier: 2, Status: "active", ConnectionFingerprint: fingerprint}
	if err := application.Store.UpsertEmbyItem(ctx, embyItem); err != nil {
		t.Fatal(err)
	}
	sub, created, err := application.QuickSubscribe(ctx, subscription.KindMovie, "SSIS-003",
		QuickSubscribeOptions{AutoPush: true, DeliveryTarget: subscription.DeliveryQB})
	if err != nil || !created {
		t.Fatalf("quick subscribe created=%v err=%v", created, err)
	}
	if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	if item := subscriptionItemByMovie(t, application, sub.ID, movie.ID); item.State != subscription.ItemSkippedEmby {
		t.Fatalf("pre-delete state = %q", item.State)
	}

	if _, err := application.IngestEmbyWebhook(ctx, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  emby.Item{ID: "emby-ssis-003", Name: "SSIS-003", Type: "Movie", Code: "SSIS-003"},
	}); err != nil {
		t.Fatalf("webhook deletion: %v", err)
	}
	item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
	if item.State != subscription.ItemUserDeleted {
		t.Fatalf("post-delete state = %q, want user_deleted", item.State)
	}

	resource := seedSubscriptionResource(t, application, movie, "SSIS-003 中文字幕 1080p")
	if err := application.OnResourcesIngested(ctx, []string{movie.ID}, []string{resource.ID}); err != nil {
		t.Fatal(err)
	}
	item = subscriptionItemByMovie(t, application, sub.ID, movie.ID)
	if item.State != subscription.ItemUserDeleted {
		t.Fatalf("user_deleted item was resurrected: %q", item.State)
	}
	if fake.AddCount() != 0 {
		t.Fatalf("user-deleted movie was downloaded again (%d adds)", fake.AddCount())
	}
}

// Scenario 4: pool rules filter by keyword/forum/tier and select one best
// resource, so duplicate magnets never produce duplicate downloads.
func TestPoolRuleFiltersAndPicksOneBestResource(t *testing.T) {
	sub := subscription.Subscription{
		ID: "sub-pool", Name: "pool", Kind: subscription.KindPoolRule,
		Enabled: true, AutoPush: true, DeliveryTarget: subscription.DeliveryQB,
		SkipEmbyExisting: true, IncludeKeywords: []string{"中文字幕"},
		ExcludeKeywords: []string{"合集"}, Forums: []string{"103"},
		RequiredTier: 2,
	}
	sub.Normalize()
	if err := sub.Validate(); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "POOL-001", Title: "Pool Movie"}
	importMeta := map[string]any{"import": map[string]any{"forum_id": "103", "kind": "resource"}}
	base := domain.Resource{SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI: "magnet:?xt=urn:btih:" + strings.Repeat("b", 40), Infohash: strings.Repeat("b", 40),
		SizeBytes: int64(4) << 30, Metadata: importMeta}

	plain := base
	plain.ID = "r-plain"
	plain.Name = "POOL-001 1080p"
	plain.Infohash = strings.Repeat("c", 40)
	if ok, _ := sub.MatchResource(movie, plain); ok {
		t.Fatal("resource without the include keyword must be rejected")
	}

	excluded := base
	excluded.ID = "r-excluded"
	excluded.Name = "POOL-001 中文字幕 合集"
	excluded.Infohash = strings.Repeat("d", 40)
	if ok, reasons := sub.MatchResource(movie, excluded); ok || len(reasons) == 0 {
		t.Fatalf("exclude keyword not applied: ok=%v reasons=%#v", ok, reasons)
	}

	collection := base
	collection.ID = "r-collection"
	collection.Name = "POOL-001 中文字幕"
	collection.Infohash = strings.Repeat("e", 40)
	collection.Metadata = map[string]any{"import": map[string]any{"forum_id": "103", "kind": "collection"}}
	if ok, _ := sub.MatchResource(movie, collection); ok {
		t.Fatal("collection resources must be rejected")
	}

	wrongForum := base
	wrongForum.ID = "r-forum"
	wrongForum.Name = "POOL-001 中文字幕"
	wrongForum.Infohash = strings.Repeat("f", 40)
	wrongForum.Metadata = map[string]any{"import": map[string]any{"forum_id": "999", "kind": "resource"}}
	if ok, _ := sub.MatchResource(movie, wrongForum); ok {
		t.Fatal("forum filter not applied")
	}

	zhSub := base
	zhSub.ID = "r-zhsub"
	zhSub.Name = "POOL-001 中文字幕 1080p"
	zhSub.Infohash = strings.Repeat("1", 40)
	if ok, reasons := sub.MatchResource(movie, zhSub); !ok {
		t.Fatalf("tier-2 resource rejected: %#v", reasons)
	}

	best := base
	best.ID = "r-best"
	best.Name = "POOL-001 中文字幕 -UC"
	best.Infohash = strings.Repeat("2", 40)
	best.SizeBytes = int64(6) << 30

	duplicate := best
	duplicate.ID = "r-duplicate"
	duplicate.Infohash = strings.Repeat("3", 40)

	picked, profile, _ := subscription.PickBestResource(sub, movie,
		[]domain.Resource{plain, excluded, collection, wrongForum, zhSub, best, duplicate})
	if picked == nil {
		t.Fatal("expected one best resource")
	}
	if picked.ID != best.ID {
		t.Fatalf("picked %q, want highest-tier resource %q", picked.ID, best.ID)
	}
	if int(profile.Tier) < 4 {
		t.Fatalf("profile tier = %d, want the uncensored+zh-sub ladder", profile.Tier)
	}
}

// Scenario 5: the preview is strictly read-only and never creates rows or jobs.
func TestPreviewSubscriptionIsReadOnly(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	ctx := context.Background()
	movie := seedSubscriptionMovie(t, application, "PREV-001")
	resource := seedSubscriptionResource(t, application, movie, "PREV-001 中文字幕 1080p")

	sub := subscription.Subscription{Name: "preview", Kind: subscription.KindPoolRule,
		Enabled: true, AutoPush: true, IncludeKeywords: []string{"中文字幕"}}
	preview, err := application.PreviewSubscription(ctx, sub, 10)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Matched != 1 || len(preview.Samples) != 1 {
		t.Fatalf("preview matched=%d samples=%#v", preview.Matched, preview.Samples)
	}
	if preview.Samples[0].Action != "push" || preview.Samples[0].ResourceID != resource.ID {
		t.Fatalf("preview sample = %#v", preview.Samples[0])
	}

	subscriptions, err := application.Store.ListSubscriptions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(subscriptions) != 0 {
		t.Fatalf("preview persisted subscriptions: %#v", subscriptions)
	}
	jobs, err := application.Store.DeliveryJobs(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("preview created delivery jobs: %#v", jobs)
	}
	items, err := application.Store.ListSubscriptionItems(ctx, "preview", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("preview persisted items: %#v", items)
	}
}

// Scenario 6: quick subscription is idempotent and item actions drive states.
func TestQuickSubscribeIdempotentAndItemActions(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	ctx := context.Background()

	first, created, err := application.QuickSubscribe(ctx, subscription.KindMovie, "ssis-006", QuickSubscribeOptions{})
	if err != nil || !created {
		t.Fatalf("first create=%v err=%v", created, err)
	}
	second, created, err := application.QuickSubscribe(ctx, subscription.KindMovie, "SSIS-006", QuickSubscribeOptions{})
	if err != nil || created {
		t.Fatalf("second create=%v err=%v", created, err)
	}
	if first.ID != second.ID {
		t.Fatalf("quick subscription ids differ: %q vs %q", first.ID, second.ID)
	}

	movie := seedSubscriptionMovie(t, application, "SSIS-006")
	seedSubscriptionResource(t, application, movie, "SSIS-006 中文字幕 1080p")
	item := &subscription.Item{SubscriptionID: first.ID, ItemKey: "movie:" + movie.ID,
		MovieID: movie.ID, Code: "SSIS-006", State: subscription.ItemPendingReview}
	if err := application.Store.UpsertSubscriptionItem(ctx, item); err != nil {
		t.Fatal(err)
	}

	retried, err := application.ActOnSubscriptionItem(ctx, first.ID, item.ItemKey, "retry")
	if err != nil {
		t.Fatal(err)
	}
	if retried.State != subscription.ItemPendingReview {
		t.Fatalf("retry without auto_push state = %q, want pending_review", retried.State)
	}
	if retried.ResourceID == "" {
		t.Fatal("retry re-evaluated the item but did not bind the pool resource")
	}
	ignored, err := application.ActOnSubscriptionItem(ctx, first.ID, item.ItemKey, "ignore")
	if err != nil {
		t.Fatal(err)
	}
	if ignored.State != subscription.ItemIgnored {
		t.Fatalf("ignore state = %q", ignored.State)
	}
	if _, err := application.ActOnSubscriptionItem(ctx, first.ID, item.ItemKey, "nope"); err == nil {
		t.Fatal("unknown item action must fail")
	}
}

// Scenario 7: Telegram /sub creates a subscription and reports duplicates.
func TestTelegramSubCommandCreatesSubscription(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	ctx := context.Background()

	reply, err := application.handleTelegramMessage(ctx, telegram.Message{Text: "/sub movie SSIS-777"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "已创建订阅") || !strings.Contains(reply, "单部追片") {
		t.Fatalf("reply = %q", reply)
	}
	again, err := application.handleTelegramMessage(ctx, telegram.Message{Text: "/sub SSIS-777"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(again, "订阅已存在") {
		t.Fatalf("duplicate reply = %q", again)
	}
	items, err := application.Store.ListSubscriptions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != subscription.KindMovie || items[0].TargetValue != "SSIS-777" {
		t.Fatalf("subscriptions = %#v", items)
	}
	usage, err := application.handleTelegramMessage(ctx, telegram.Message{Text: "/sub"})
	if err != nil || !strings.Contains(usage, "用法") {
		t.Fatalf("usage reply = %q err=%v", usage, err)
	}
	actor, err := application.handleTelegramMessage(ctx, telegram.Message{Text: "/sub actor Yua Mikami"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(actor, "演员追更") {
		t.Fatalf("actor reply = %q", actor)
	}
	// Unknown/unsupported kinds are rejected without creating a row.
	if _, _, err := application.QuickSubscribe(ctx, "bogus", "x", QuickSubscribeOptions{}); err == nil {
		t.Fatal("unsupported quick kind must be rejected")
	}
}

// Emby history from a previous connection, or from a now-disabled integration,
// must not make a current subscription believe the movie is already in the
// library and skip its download.
func TestEmbyHistoryDoesNotSuppressCurrentSubscription(t *testing.T) {
	t.Run("previous connection", func(t *testing.T) {
		application, _, _ := newJavDBTestApp(t)
		fake := testqb.New()
		defer fake.Close()
		configureSubscriptionQB(t, application, fake)
		ctx := context.Background()
		fingerprintA := configureSubscriptionEmby(t, application)
		movie := seedSubscriptionMovie(t, application, "SSIS-004")
		if err := application.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "emby-old-ssis-004", Name: "SSIS-004", Code: "SSIS-004",
			MovieID: movie.ID, VersionTier: 3, Status: "active",
			ConnectionFingerprint: fingerprintA,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := application.Integrations.Update(ctx, integrations.Update{
			EmbyURL:    "http://emby-b.subscription.test",
			EmbyAPIKey: "{{SECRET_newserver3}}",
		}); err != nil {
			t.Fatal(err)
		}
		seedSubscriptionResource(t, application, movie, "SSIS-004 中文字幕 1080p")
		sub, created, err := application.QuickSubscribe(ctx, subscription.KindMovie, "SSIS-004",
			QuickSubscribeOptions{AutoPush: true, DeliveryTarget: subscription.DeliveryQB})
		if err != nil || !created {
			t.Fatalf("quick subscribe created=%v err=%v", created, err)
		}
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		// The new connection has no trusted baseline yet, so its empty scoped read
		// is not proof of absence and the first automatic push waits.
		item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State == subscription.ItemSkippedEmby {
			t.Fatal("previous connection's active item suppressed the current subscription")
		}
		if item.State != subscription.ItemPendingReview || fake.AddCount() != 0 {
			t.Fatalf("before baseline state=%q adds=%d, want pending_review/0", item.State, fake.AddCount())
		}
		if item.Metadata["waiting_reason"] != "emby_baseline_pending" {
			t.Fatalf("waiting_reason = %#v", item.Metadata["waiting_reason"])
		}
		// Once the new connection has a trusted full baseline, the previous
		// connection's history must still not suppress the delivery.
		recordCompletedEmbyBaseline(t, application, nil)
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		item = subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPushed || fake.AddCount() != 1 {
			t.Fatalf("state=%q adds=%d, want pushed/1", item.State, fake.AddCount())
		}
	})

	t.Run("disabled integration", func(t *testing.T) {
		application, _, _ := newJavDBTestApp(t)
		fake := testqb.New()
		defer fake.Close()
		configureSubscriptionQB(t, application, fake)
		ctx := context.Background()
		fingerprint := configureSubscriptionEmby(t, application)
		movie := seedSubscriptionMovie(t, application, "SSIS-005")
		if err := application.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "emby-disabled-ssis-005", Name: "SSIS-005", Code: "SSIS-005",
			MovieID: movie.ID, VersionTier: 3, Status: "active",
			ConnectionFingerprint: fingerprint,
		}); err != nil {
			t.Fatal(err)
		}
		disabled := false
		if _, err := application.Integrations.Update(ctx, integrations.Update{
			EmbyEnabled: &disabled,
		}); err != nil {
			t.Fatal(err)
		}
		seedSubscriptionResource(t, application, movie, "SSIS-005 中文字幕 1080p")
		sub, created, err := application.QuickSubscribe(ctx, subscription.KindMovie, "SSIS-005",
			QuickSubscribeOptions{AutoPush: true, DeliveryTarget: subscription.DeliveryQB})
		if err != nil || !created {
			t.Fatalf("quick subscribe created=%v err=%v", created, err)
		}
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State == subscription.ItemSkippedEmby {
			t.Fatal("disabled Emby history suppressed the current subscription")
		}
		if item.State != subscription.ItemPushed || fake.AddCount() != 1 {
			t.Fatalf("state=%q adds=%d, want pushed/1", item.State, fake.AddCount())
		}
	})
}

// recordCompletedEmbyBaseline writes the trusted first-scan marker that makes an
// empty scoped read mean "confirmed absent" rather than "not observed yet".
func recordCompletedEmbyBaseline(t *testing.T, application *App, libraryIDs []string) {
	t.Helper()
	fingerprint := application.EmbyConnectionFingerprint()
	if fingerprint == "" {
		t.Fatal("baseline fixture needs an enabled Emby connection")
	}
	now := time.Now().UTC()
	run := &store.EmbySyncRun{
		Status: "completed", ScopeKnown: true, TrustedBaseline: true,
		ConnectionFingerprint: fingerprint,
		ConfigGeneration:      application.EmbyConfigGeneration(),
		LibraryIDs:            append([]string(nil), libraryIDs...),
		StartedAt:             now, FinishedAt: &now,
	}
	if err := application.Store.CreateEmbySyncRun(context.Background(), run); err != nil {
		t.Fatal(err)
	}
}

// Before the first trusted baseline for the current connection/scope, an empty
// scoped Emby read must not be treated as proof the library lacks the movie.
// Emby-dependent automatic delivery waits in visible pending review instead.
func TestSubscriptionDefersUntilEmbyBaseline(t *testing.T) {
	t.Run("legacy upgraded history", func(t *testing.T) {
		application, _, _ := newJavDBTestApp(t)
		fake := testqb.New()
		defer fake.Close()
		configureSubscriptionQB(t, application, fake)
		configureSubscriptionEmby(t, application)
		ctx := context.Background()
		movie := seedSubscriptionMovie(t, application, "SSIS-201")
		// A row migrated from the previous build has no fingerprint. It is history
		// only and must not make the current subscription think it is confirmed.
		if err := application.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "legacy-ssis-201", Name: "SSIS-201", Code: "SSIS-201",
			MovieID: movie.ID, VersionTier: 3, Status: "active",
		}); err != nil {
			t.Fatal(err)
		}
		seedSubscriptionResource(t, application, movie, "SSIS-201 中文字幕 1080p")
		sub, created, err := application.QuickSubscribe(ctx, subscription.KindMovie, "SSIS-201",
			QuickSubscribeOptions{AutoPush: true, DeliveryTarget: subscription.DeliveryQB})
		if err != nil || !created {
			t.Fatalf("quick subscribe created=%v err=%v", created, err)
		}
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPendingReview {
			t.Fatalf("pre-baseline state = %q, want pending_review", item.State)
		}
		if item.Metadata["waiting_reason"] != "emby_baseline_pending" {
			t.Fatalf("waiting reason = %#v", item.Metadata["waiting_reason"])
		}
		if fake.AddCount() != 0 {
			t.Fatalf("pre-baseline run submitted %d download(s)", fake.AddCount())
		}

		recordCompletedEmbyBaseline(t, application, nil)
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		item = subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPushed || fake.AddCount() != 1 {
			t.Fatalf("post-baseline state=%q adds=%d", item.State, fake.AddCount())
		}
	})

	t.Run("switched library scope", func(t *testing.T) {
		application, _, _ := newJavDBTestApp(t)
		fake := testqb.New()
		defer fake.Close()
		configureSubscriptionQB(t, application, fake)
		configureSubscriptionEmby(t, application)
		ctx := context.Background()
		// A baseline exists for the all-libraries scope used before the switch.
		recordCompletedEmbyBaseline(t, application, nil)
		if _, err := application.Integrations.Update(ctx, integrations.Update{
			EmbyLibraryIDs: []string{"lib-a"},
		}); err != nil {
			t.Fatal(err)
		}
		movie := seedSubscriptionMovie(t, application, "SSIS-202")
		seedSubscriptionResource(t, application, movie, "SSIS-202 中文字幕 1080p")
		sub, _, err := application.QuickSubscribe(ctx, subscription.KindMovie, "SSIS-202",
			QuickSubscribeOptions{AutoPush: true, DeliveryTarget: subscription.DeliveryQB})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPendingReview || fake.AddCount() != 0 {
			t.Fatalf("switched-scope state=%q adds=%d", item.State, fake.AddCount())
		}
		recordCompletedEmbyBaseline(t, application, []string{"lib-a"})
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		item = subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPushed || fake.AddCount() != 1 {
			t.Fatalf("restored-scope state=%q adds=%d", item.State, fake.AddCount())
		}
	})

	t.Run("automatic upgrade", func(t *testing.T) {
		application, _, _ := newJavDBTestApp(t)
		fake := testqb.New()
		defer fake.Close()
		configureSubscriptionQB(t, application, fake)
		configureSubscriptionEmby(t, application)
		ctx := context.Background()
		const code = "SSIS-203"
		movie := seedSubscriptionMovie(t, application, code)
		seedSubscriptionResource(t, application, movie, code+" 中文字幕 1080p")
		sub := createUpgradeSubscription(t, application, code, func(sub *subscription.Subscription) {
			sub.DeliveryTarget = subscription.DeliveryQB
			sub.SavePath = "/downloads/2026/" + code
		})
		existing := &subscription.Item{
			SubscriptionID: sub.ID, ItemKey: "movie:" + movie.ID, MovieID: movie.ID,
			Code: movie.NormalizedCode, State: subscription.ItemCompleted, CurrentTier: 1,
		}
		if err := application.Store.UpsertSubscriptionItem(ctx, existing); err != nil {
			t.Fatal(err)
		}
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPendingReview {
			t.Fatalf("pre-baseline upgrade state = %q", item.State)
		}
		if item.Metadata["waiting_reason"] != "emby_baseline_pending" {
			t.Fatalf("upgrade waiting reason = %#v", item.Metadata["waiting_reason"])
		}
		if fake.AddCount() != 0 {
			t.Fatalf("pre-baseline upgrade submitted %d download(s)", fake.AddCount())
		}
		recordCompletedEmbyBaseline(t, application, nil)
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		item = subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemUpgrading || fake.AddCount() != 1 {
			t.Fatalf("post-baseline upgrade state=%q adds=%d", item.State, fake.AddCount())
		}
	})

	t.Run("upgrade with a single observed item", func(t *testing.T) {
		application, _, _ := newJavDBTestApp(t)
		fake := testqb.New()
		defer fake.Close()
		configureSubscriptionQB(t, application, fake)
		configureSubscriptionEmby(t, application)
		ctx := context.Background()
		const code = "SSIS-204"
		movie := seedSubscriptionMovie(t, application, code)
		// A webhook observed exactly one item of the current connection. That is
		// not a complete inventory, so an automatic upgrade must still wait.
		if err := application.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "emby-webhook-ssis-204", Name: code, Code: code,
			MovieID: movie.ID, VersionTier: 1, Status: "active",
			ConnectionFingerprint: application.EmbyConnectionFingerprint(),
		}); err != nil {
			t.Fatal(err)
		}
		seedSubscriptionResource(t, application, movie, code+" 中文字幕 1080p")
		sub := createUpgradeSubscription(t, application, code, func(sub *subscription.Subscription) {
			sub.DeliveryTarget = subscription.DeliveryQB
			sub.SavePath = "/downloads/2026/" + code
		})
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPendingReview || fake.AddCount() != 0 {
			t.Fatalf("observed-item pre-baseline state=%q adds=%d", item.State, fake.AddCount())
		}
		if deferred, _ := item.Metadata["upgrade_pending"].(bool); !deferred {
			t.Fatalf("observed-item upgrade was not deferred: %#v", item.Metadata)
		}
		if item.Metadata["waiting_reason"] != "emby_baseline_pending" {
			t.Fatalf("observed-item waiting reason = %#v", item.Metadata["waiting_reason"])
		}
		recordCompletedEmbyBaseline(t, application, nil)
		if _, err := application.RunSubscription(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		item = subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemUpgrading || fake.AddCount() != 1 {
			t.Fatalf("observed-item post-baseline state=%q adds=%d", item.State, fake.AddCount())
		}
	})
}

// A subscription batch captures one Emby configuration period. A save that
// lands after the resource query — even A→B→A, which restores the fingerprint
// and scope — invalidates the captured readiness and item evidence. Every
// automatic action that depends on Emby must wait instead of delivering under
// the new period.
func TestSubscriptionDeliveryDefersWhenEmbyConfigChangesMidBatch(t *testing.T) {
	switchAwayAndBack := func(t *testing.T, application *App) {
		t.Helper()
		ctx := context.Background()
		baseURL := application.EffectiveEmbySettings().BaseURL
		if _, err := application.Integrations.Update(ctx, integrations.Update{
			EmbyURL: "http://emby.midbatch.test",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := application.Integrations.Update(ctx, integrations.Update{
			EmbyURL: baseURL,
		}); err != nil {
			t.Fatal(err)
		}
	}
	setup := func(t *testing.T, mutate func(*subscription.Subscription)) (*App, *testqb.Server, *domain.Movie, *domain.Resource, *subscription.Subscription, embyEvaluationScope) {
		t.Helper()
		application, _, _ := newJavDBTestApp(t)
		fake := testqb.New()
		t.Cleanup(fake.Close)
		configureSubscriptionQB(t, application, fake)
		configureSubscriptionEmby(t, application)
		ctx := context.Background()
		const code = "SSIS-206"
		movie := seedSubscriptionMovie(t, application, code)
		resource := seedSubscriptionResource(t, application, movie, code+" 中文字幕 1080p")
		recordCompletedEmbyBaseline(t, application, nil)
		sub := createUpgradeSubscription(t, application, code, func(sub *subscription.Subscription) {
			sub.DeliveryTarget = subscription.DeliveryQB
			sub.SavePath = "/downloads/2026/" + code
			if mutate != nil {
				mutate(sub)
			}
		})
		emby := application.embyEvaluationSnapshot(ctx)
		if !emby.baselineReady {
			t.Fatalf("fixture baseline not ready: %s", emby.baselineReason)
		}
		return application, fake, movie, resource, sub, emby
	}

	t.Run("first delivery", func(t *testing.T) {
		application, fake, movie, resource, sub, emby := setup(t, nil)
		ctx := context.Background()
		activeEmby, activeEmbyErr := application.activeEmbyItemsForMovie(ctx, movie.ID, emby.scope)
		if activeEmbyErr != nil {
			t.Fatal(activeEmbyErr)
		}
		switchAwayAndBack(t, application)
		if _, err := application.evaluateSubscriptionMovie(ctx, *sub, *movie,
			[]domain.Resource{*resource}, activeEmby, activeEmbyErr, emby, false, false); err != nil {
			t.Fatal(err)
		}
		item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPendingReview || fake.AddCount() != 0 {
			t.Fatalf("stale-config first delivery state=%q adds=%d", item.State, fake.AddCount())
		}
		if item.Metadata["waiting_reason"] != "emby_config_changed" {
			t.Fatalf("stale-config first delivery reason = %#v", item.Metadata["waiting_reason"])
		}
	})

	t.Run("dedup delivery", func(t *testing.T) {
		application, fake, movie, resource, sub, emby := setup(t, func(sub *subscription.Subscription) {
			sub.UpgradeEnabled = false
		})
		ctx := context.Background()
		activeEmby, activeEmbyErr := application.activeEmbyItemsForMovie(ctx, movie.ID, emby.scope)
		if activeEmbyErr != nil {
			t.Fatal(activeEmbyErr)
		}
		switchAwayAndBack(t, application)
		if _, err := application.evaluateSubscriptionMovie(ctx, *sub, *movie,
			[]domain.Resource{*resource}, activeEmby, activeEmbyErr, emby, false, false); err != nil {
			t.Fatal(err)
		}
		item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPendingReview || fake.AddCount() != 0 {
			t.Fatalf("stale-config dedup state=%q adds=%d", item.State, fake.AddCount())
		}
		if item.Metadata["waiting_reason"] != "emby_config_changed" {
			t.Fatalf("stale-config dedup reason = %#v", item.Metadata["waiting_reason"])
		}
	})

	t.Run("read failure is not a miss", func(t *testing.T) {
		application, fake, movie, resource, sub, emby := setup(t, func(sub *subscription.Subscription) {
			sub.UpgradeEnabled = false
		})
		ctx := context.Background()
		// The baseline for this period is ready, but the evidence read failed.
		// The empty slice must not be read as "the library does not have it".
		if _, err := application.evaluateSubscriptionMovie(ctx, *sub, *movie,
			[]domain.Resource{*resource}, nil, errors.New("scoped read failed"),
			emby, false, false); err != nil {
			t.Fatal(err)
		}
		item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPendingReview || fake.AddCount() != 0 {
			t.Fatalf("failed-read state=%q adds=%d", item.State, fake.AddCount())
		}
		if item.Metadata["waiting_reason"] != "emby_read_failed" {
			t.Fatalf("failed-read reason = %#v", item.Metadata["waiting_reason"])
		}
	})

	t.Run("upgrade delivery", func(t *testing.T) {
		application, fake, movie, resource, sub, emby := setup(t, nil)
		ctx := context.Background()
		const code = "SSIS-206"
		// The current connection already owns a tier-1 version, so the settled
		// path would normally start an upgrade once auto-push is on.
		if err := application.Store.UpsertEmbyItem(ctx, &domain.EmbyItem{
			EmbyID: "emby-upgrade-ssis-206", Name: code, Code: code,
			MovieID: movie.ID, VersionTier: 1, Status: "active",
			ConnectionFingerprint: application.EmbyConnectionFingerprint(),
		}); err != nil {
			t.Fatal(err)
		}
		activeEmby, activeEmbyErr := application.activeEmbyItemsForMovie(ctx, movie.ID, emby.scope)
		if activeEmbyErr != nil || len(activeEmby) != 1 {
			t.Fatalf("upgrade evidence = %#v err=%v", activeEmby, activeEmbyErr)
		}
		// Anchor the owned version without starting the upgrade yet.
		anchor := *sub
		anchor.AutoPush = false
		if _, err := application.evaluateSubscriptionMovie(ctx, anchor, *movie,
			[]domain.Resource{*resource}, activeEmby, activeEmbyErr, emby, false, false); err != nil {
			t.Fatal(err)
		}
		item := subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemUpgrading && item.State != subscription.ItemPendingReview {
			t.Fatalf("upgrade anchor state = %q", item.State)
		}
		switchAwayAndBack(t, application)
		if _, err := application.evaluateSubscriptionMovie(ctx, *sub, *movie,
			[]domain.Resource{*resource}, activeEmby, activeEmbyErr, emby, false, false); err != nil {
			t.Fatal(err)
		}
		item = subscriptionItemByMovie(t, application, sub.ID, movie.ID)
		if item.State != subscription.ItemPendingReview || fake.AddCount() != 0 {
			t.Fatalf("stale-config upgrade state=%q adds=%d", item.State, fake.AddCount())
		}
		if item.Metadata["waiting_reason"] != "emby_config_changed" {
			t.Fatalf("stale-config upgrade reason = %#v", item.Metadata["waiting_reason"])
		}
		if deferred, _ := item.Metadata["upgrade_pending"].(bool); !deferred {
			t.Fatalf("stale-config upgrade was not resumable: %#v", item.Metadata)
		}
	})
}
