package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/discovery/sehuatang"
	"mgb-light/internal/domain"
	"mgb-light/internal/integrations"
	"mgb-light/internal/store"
	"mgb-light/internal/store/storetest"
	"mgb-light/internal/tasks"
)

func newCollectionTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("MGB_MASTER_KEY", "collection-plan-test-master-key")
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Database.URL = storetest.DSN(t)
	cfg.Proxy.Enabled = false
	cfg.Proxy.DefaultURL = ""
	application, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	if err := application.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return application
}

func TestCollectionPlanKeywordFilter(t *testing.T) {
	options := collectionPlanOptions{
		IncludeKeywords: []string{"三上", "桥本"},
		ExcludeKeywords: []string{"广告"},
	}
	if !collectionKeywordsMatch(domain.ContentPost{Title: "桥本有菜 新作"}, options) {
		t.Fatal("included keyword was rejected")
	}
	if !collectionKeywordsMatch(domain.ContentPost{BodyText: "三上悠亚出演"}, options) {
		t.Fatal("body keyword was rejected")
	}
	if collectionKeywordsMatch(domain.ContentPost{Title: "桥本有菜 广告版"}, options) {
		t.Fatal("excluded keyword was accepted")
	}
	if collectionKeywordsMatch(domain.ContentPost{Title: "素人作品"}, options) {
		t.Fatal("post without an include keyword was accepted")
	}
	if !collectionKeywordsMatch(domain.ContentPost{Title: "任意标题"},
		collectionPlanOptions{ExcludeKeywords: []string{"广告"}}) {
		t.Fatal("exclude-only filter rejected an unrelated post")
	}
}

func TestCollectionPlanSaveSchedulingAndPause(t *testing.T) {
	application := newCollectionTestApp(t)
	ctx := context.Background()
	plan, err := application.SaveCollectionPlan(ctx, "", CollectionPlanInput{
		Name: "综合情色分享", ForumID: "95", TypeID: "716",
		StartPage: 2, EndPage: 4, IntervalMinutes: 180,
		IncludeKeywords: []string{"三上悠亚", " 三上悠亚 "}, ExcludeKeywords: []string{"广告"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Enabled || plan.EndPage != 4 || plan.IntervalMinutes != 180 ||
		len(plan.IncludeKeywords) != 1 {
		t.Fatalf("saved plan = %#v", plan)
	}
	if plan.NextRunAt.After(time.Now().Add(5 * time.Second)) {
		t.Fatalf("new plan should be due now: %s", plan.NextRunAt)
	}

	scheduled := plan.NextRunAt
	edited, err := application.SaveCollectionPlan(ctx, plan.ID, CollectionPlanInput{
		Name: "综合情色分享（改名）", ForumID: "95", TypeID: "716",
		StartPage: 2, EndPage: 4, IntervalMinutes: 180,
		IncludeKeywords: plan.IncludeKeywords, ExcludeKeywords: plan.ExcludeKeywords,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !edited.NextRunAt.Equal(scheduled) {
		t.Fatalf("same-scope edit moved schedule: %s != %s", edited.NextRunAt, scheduled)
	}

	disabled := false
	paused, err := application.SaveCollectionPlan(ctx, plan.ID, CollectionPlanInput{
		Name: edited.Name, Enabled: &disabled, ForumID: "95", TypeID: "716",
		StartPage: 2, EndPage: 4, IntervalMinutes: 180,
	})
	if err != nil {
		t.Fatal(err)
	}
	if paused.Enabled || paused.ForumID != "95" || paused.StartPage != 2 {
		t.Fatalf("paused plan = %#v", paused)
	}
	if _, err := application.StartCollectionPlan(plan.ID); err == nil {
		t.Fatal("paused plan was started")
	}

	enabled := true
	resumed, err := application.SaveCollectionPlan(ctx, plan.ID, CollectionPlanInput{
		Name: edited.Name, Enabled: &enabled, ForumID: "95", TypeID: "716",
		StartPage: 2, EndPage: 4, IntervalMinutes: 180,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resumed.Enabled || resumed.NextRunAt.After(time.Now().Add(5*time.Second)) {
		t.Fatalf("resumed plan should be due now: %#v", resumed)
	}
}

func TestCollectionPlanKeepsAllThreadTypes(t *testing.T) {
	application := newCollectionTestApp(t)
	plan, err := application.SaveCollectionPlan(context.Background(), "", CollectionPlanInput{
		Name: "综合全部类型", ForumID: "95", TypeID: "all",
		StartPage: 1, EndPage: 1, IntervalMinutes: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.TypeID != "all" {
		t.Fatalf("all thread types stored as %q", plan.TypeID)
	}
}

func TestCollectionPlanCronScheduling(t *testing.T) {
	application := newCollectionTestApp(t)
	plan, err := application.SaveCollectionPlan(context.Background(), "", CollectionPlanInput{
		Name: "每天凌晨三点", ForumID: "95", TypeID: "716",
		StartPage: 1, EndPage: 1, ScheduleType: "cron",
		CronExpression: "0 3 * * *", CronTimezone: "Asia/Shanghai",
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.ScheduleType != "cron" || plan.CronExpression != "0 3 * * *" ||
		plan.CronTimezone != "Asia/Shanghai" {
		t.Fatalf("saved cron plan = %#v", plan)
	}
	now := time.Now().UTC()
	if !plan.NextRunAt.After(now) || plan.NextRunAt.After(now.Add(25*time.Hour)) {
		t.Fatalf("unexpected next cron run: %s", plan.NextRunAt)
	}
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	local := plan.NextRunAt.In(location)
	if local.Hour() != 3 || local.Minute() != 0 {
		t.Fatalf("cron next run in Shanghai = %s", local)
	}
}

func TestCollectionPlanCronScheduleUsesConfiguredTimezone(t *testing.T) {
	plan := domain.CollectionPlan{
		ScheduleType: "cron", CronExpression: "0 3 * * *", CronTimezone: "Asia/Shanghai",
	}
	after := time.Date(2026, 12, 3, 18, 30, 0, 0, time.UTC)
	next, err := nextCollectionPlanRunAt(plan, after)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 3, 19, 0, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("next run = %s, want %s", next, want)
	}
}

func TestCollectionPlanRejectsInvalidCronExpression(t *testing.T) {
	application := newCollectionTestApp(t)
	_, err := application.SaveCollectionPlan(context.Background(), "", CollectionPlanInput{
		Name: "无效 Cron", ForumID: "95", StartPage: 1, EndPage: 1,
		ScheduleType: "cron", CronExpression: "not a cron", CronTimezone: "Asia/Shanghai",
	})
	if err == nil {
		t.Fatal("invalid cron expression was accepted")
	}
}

func TestCollectionPlanUpdateRequiresExistingPlan(t *testing.T) {
	application := newCollectionTestApp(t)
	_, err := application.SaveCollectionPlan(context.Background(), "missing-plan", CollectionPlanInput{
		Name: "不存在的计划", ForumID: "103", StartPage: 1, EndPage: 1, IntervalMinutes: 60,
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("update missing plan error = %v", err)
	}
}

func TestCollectionPlanRejectsExcludedForumGroups(t *testing.T) {
	for _, forumID := range []string{"41", "154", "155", "145"} {
		plan := &domain.CollectionPlan{
			Name: "不支持的定时采集", SourceID: sehuatang.SourceID, ForumID: forumID,
			StartPage: 1, EndPage: 1, IntervalMinutes: 60,
		}
		if err := normalizeCollectionPlan(plan); err == nil {
			t.Fatalf("excluded forum %s was accepted", forumID)
		}
	}
}

func TestCollectionPlanResultDoesNotOverwritePausedEditorState(t *testing.T) {
	application := newCollectionTestApp(t)
	ctx := context.Background()
	plan, err := application.SaveCollectionPlan(ctx, "", CollectionPlanInput{
		Name: "运行中暂停", ForumID: "95", TypeID: "716",
		StartPage: 1, EndPage: 1, IntervalMinutes: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Store.MarkCollectionPlanRunning(ctx, plan.ID); err != nil {
		t.Fatal(err)
	}
	disabled := false
	if _, err := application.SaveCollectionPlan(ctx, plan.ID, CollectionPlanInput{
		Name: "运行中暂停", Enabled: &disabled, ForumID: "95", TypeID: "716",
		StartPage: 1, EndPage: 1, IntervalMinutes: 60,
	}); err != nil {
		t.Fatal(err)
	}
	finished := time.Now().UTC()
	nextRunAt := finished.Add(60 * time.Minute)
	if err := application.Store.RecordCollectionPlanResult(ctx, plan.ID,
		"completed", "", 12, 3, finished, nextRunAt); err != nil {
		t.Fatal(err)
	}
	loaded, err := application.Store.CollectionPlanByID(ctx, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Enabled {
		t.Fatal("finishing a run re-enabled a paused plan")
	}
	if loaded.LastStatus != "completed" || loaded.LastPosts != 12 || loaded.LastResources != 3 {
		t.Fatalf("result metadata = %#v", loaded)
	}
	if loaded.NextRunAt.Before(finished.Add(59*time.Minute)) ||
		loaded.NextRunAt.After(finished.Add(61*time.Minute)) {
		t.Fatalf("next run = %s", loaded.NextRunAt)
	}
}

func TestCollectionPlanSharesManualCollectionLock(t *testing.T) {
	application := newCollectionTestApp(t)
	ctx := context.Background()
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		SehuatangBaseURL: "https://sehuatang.invalid",
		SehuatangCookie:  "sid=fixture",
	}); err != nil {
		t.Fatal(err)
	}
	plan, err := application.SaveCollectionPlan(ctx, "", CollectionPlanInput{
		Name: "定时锁", ForumID: "103", StartPage: 1, EndPage: 1, IntervalMinutes: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	blocked, err := application.Tasks.Start("sehuatang", "sehuatang_sync", "手动采集",
		30*time.Minute, func(context.Context, func(int, string)) (any, error) {
			<-release
			return nil, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		close(release)
		application.Tasks.Cancel(blocked.ID)
	})
	if _, err := application.StartCollectionPlan(plan.ID); !errors.Is(err, tasks.ErrAlreadyRunning) {
		t.Fatalf("overlapping plan error = %v", err)
	}
}

func TestCollectionPlanUnconfiguredCookieDefersWithoutRunHistory(t *testing.T) {
	application := newCollectionTestApp(t)
	plan, err := application.SaveCollectionPlan(context.Background(), "", CollectionPlanInput{
		Name: "未配置 Cookie", ForumID: "103", StartPage: 1, EndPage: 1, IntervalMinutes: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	runs, err := application.RunDueCollectionPlans(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 0 {
		t.Fatalf("unconfigured plan wrote run history: %#v", runs)
	}
	plan, err = application.Store.CollectionPlanByID(context.Background(), plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.LastStatus != "failed" || plan.LastError == "" ||
		plan.NextRunAt.Before(start.Add(59*time.Minute)) ||
		plan.NextRunAt.After(start.Add(61*time.Minute)) {
		t.Fatalf("deferred plan schedule = %#v", plan)
	}
}

func TestSehuatangSyncReportsNewThenExistingResources(t *testing.T) {
	application := newCollectionTestApp(t)
	manifest := filepath.Join("..", "..", "testdata", "sehuatang", "manifest.json")
	first, err := application.SyncSehuatangPages(context.Background(), manifest, 1)
	if err != nil {
		t.Fatal(err)
	}
	if first.Posts != 3 || first.NewPosts != 3 || first.UpdatedPosts != 0 {
		t.Fatalf("first post counts = %#v", first)
	}
	if first.Resources != 3 || first.NewResources != 3 || first.ExistingResources != 0 {
		t.Fatalf("first resource counts = %#v", first)
	}
	if first.Stage != "completed" {
		t.Fatalf("first stage = %q", first.Stage)
	}
	second, err := application.SyncSehuatangPages(context.Background(), manifest, 1)
	if err != nil {
		t.Fatal(err)
	}
	if second.Posts != 3 || second.NewPosts != 0 || second.UpdatedPosts != 3 {
		t.Fatalf("rerun post counts = %#v", second)
	}
	if second.Resources != 3 || second.NewResources != 0 || second.ExistingResources != 3 {
		t.Fatalf("rerun resource counts = %#v", second)
	}
}

func TestCollectionPlanExecuteWritesPostsWithKeywords(t *testing.T) {
	application := newCollectionTestApp(t)
	if _, err := application.Integrations.Update(context.Background(), integrations.Update{
		SehuatangBaseURL: "https://sehuatang.invalid",
		SehuatangCookie:  "sid=fixture",
	}); err != nil {
		t.Fatal(err)
	}
	if got := application.Integrations.Settings().SehuatangCookie; got != "sid=fixture" {
		t.Fatalf("settings cookie = %q", got)
	}
	if _, err := application.SaveCollectionPlan(context.Background(), "", CollectionPlanInput{
		Name: "夹具采集", ForumID: "103", StartPage: 1, EndPage: 1,
		IntervalMinutes: 60, IncludeKeywords: []string{"EBWH-361"},
	}); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join("..", "..", "testdata", "sehuatang", "manifest.json")
	outcome, err := application.syncSehuatangRange(context.Background(), manifest,
		SehuatangPageRange{StartPage: 1, EndPage: 1}, "103", "", &collectionPlanOptions{
			IncludeKeywords: []string{"EBWH-361"}, ExcludeKeywords: []string{"ED2K"},
		}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Summary.Posts != 1 || outcome.Summary.Skipped != 2 || outcome.Summary.Resources != 1 {
		t.Fatalf("filtered summary = %#v", outcome.Summary)
	}
	posts, err := application.Store.RecentContentPosts(context.Background(), "sehuatang", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 || posts[0].Title == "" {
		t.Fatalf("persisted posts = %#v", posts)
	}
	stats, err := application.Store.CollectionStats(context.Background(), "sehuatang")
	if err != nil {
		t.Fatal(err)
	}
	if stats.Posts != 1 || stats.Resources != 1 {
		t.Fatalf("collection stats = %#v", stats)
	}
}
