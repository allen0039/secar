package app

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	"mgb-light/internal/delivery/cd2pb"
	"mgb-light/internal/domain"
	"mgb-light/internal/integrations"
	"mgb-light/internal/quality"
	"mgb-light/internal/subscription"
)

// upgradeCD2Fake records the offline submissions and delete calls made by the
// three-layer cleanup so a test can assert exactly which path was removed.
type upgradeCD2Fake struct {
	cd2pb.UnimplementedCloudDriveFileSrvServer
	mu      sync.Mutex
	added   []string
	deleted []string
}

func (f *upgradeCD2Fake) AddOfflineFiles(_ context.Context, request *cd2pb.AddOfflineFileRequest) (*cd2pb.FileOperationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added = append(f.added, request.GetToFolder())
	return &cd2pb.FileOperationResult{Success: true}, nil
}

func (f *upgradeCD2Fake) ListOfflineFilesByPath(context.Context, *cd2pb.FileRequest) (*cd2pb.OfflineFileListResult, error) {
	return &cd2pb.OfflineFileListResult{}, nil
}

func (f *upgradeCD2Fake) DeleteFile(_ context.Context, request *cd2pb.FileRequest) (*cd2pb.FileOperationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, request.GetPath())
	return &cd2pb.FileOperationResult{Success: true}, nil
}

func (f *upgradeCD2Fake) addedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.added...)
}

func (f *upgradeCD2Fake) deletedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.deleted...)
}

type upgradeEmbyFake struct {
	mu      sync.Mutex
	deleted []string
}

func (f *upgradeEmbyFake) deleteCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.deleted...)
}

type upgradeTestEnv struct {
	app     *App
	cd2     *upgradeCD2Fake
	emby    *upgradeEmbyFake
	embyURL string
}

func newUpgradeTestEnv(t *testing.T) *upgradeTestEnv {
	t.Helper()
	application, _, _ := newJavDBTestApp(t)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fakeCD2 := &upgradeCD2Fake{}
	grpcServer := grpc.NewServer()
	cd2pb.RegisterCloudDriveFileSrvServer(grpcServer, fakeCD2)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = listener.Close()
	})

	fakeEmby := &upgradeEmbyFake{}
	embyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			id := strings.TrimPrefix(r.URL.Path, "/Items/")
			fakeEmby.mu.Lock()
			fakeEmby.deleted = append(fakeEmby.deleted, id)
			fakeEmby.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(embyServer.Close)

	enabled := true
	allowDelete := true
	defaultMode := "confirm"
	if _, err := application.Integrations.Update(context.Background(), integrations.Update{
		CD2URL:                    "http://" + listener.Addr().String(),
		CD2AuthMode:               "token",
		CD2Token:                  "fixture-cloud-token",
		CD2SaveDir:                "/AV",
		EmbyEnabled:               &enabled,
		EmbyURL:                   embyServer.URL,
		EmbyAPIKey:                "test-api-key",
		EmbyAllowDelete:           &allowDelete,
		UpgradeCleanupDefaultMode: &defaultMode,
	}); err != nil {
		t.Fatal(err)
	}
	return &upgradeTestEnv{app: application, cd2: fakeCD2, emby: fakeEmby, embyURL: embyServer.URL}
}

func seedUpgradeMovie(t *testing.T, application *App, code string) *domain.Movie {
	t.Helper()
	movie := &domain.Movie{NormalizedCode: code, Title: code + " fixture", ReleaseDate: "2026-01-01"}
	if err := application.Store.UpsertMovie(context.Background(), movie); err != nil {
		t.Fatal(err)
	}
	return movie
}

func seedUpgradeResource(t *testing.T, application *App, movie *domain.Movie, name, forumID string) *domain.Resource {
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
		SizeBytes: int64(4) << 30,
	}
	if strings.TrimSpace(forumID) != "" {
		resource.Metadata = map[string]any{
			"import": map[string]any{"forum_id": forumID},
		}
	}
	if err := application.Store.UpsertResource(context.Background(), resource); err != nil {
		t.Fatal(err)
	}
	return resource
}

func seedUpgradeEmbyItem(t *testing.T, application *App, movie *domain.Movie, embyID string, tier int, paths ...string) *domain.EmbyItem {
	t.Helper()
	sources := make([]domain.EmbyMediaSource, 0, len(paths))
	for _, path := range paths {
		sources = append(sources, domain.EmbyMediaSource{Path: path})
	}
	item := &domain.EmbyItem{
		EmbyID: embyID, Name: movie.NormalizedCode, Code: movie.NormalizedCode,
		MovieID: movie.ID, VersionTier: tier, Status: "active",
		MediaSources: sources,
	}
	if len(paths) > 0 {
		item.Path = paths[0]
	}
	if err := application.Store.UpsertEmbyItem(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	return item
}

func createUpgradeSubscription(t *testing.T, application *App, code string, mutate func(*subscription.Subscription)) *subscription.Subscription {
	t.Helper()
	sub := subscription.Subscription{
		ID:                 "sub_upgrade_" + strings.ToLower(code),
		Name:               "洗版订阅 " + code,
		Enabled:            true,
		Kind:               subscription.KindMovie,
		TargetValue:        code,
		Query:              code,
		DeliveryTarget:     subscription.DeliveryCD2,
		SavePath:           "/AV/2026/" + code,
		AutoPush:           true,
		IntervalMinutes:    60,
		InitialMode:        subscription.ModeWatch,
		MaxPages:           1,
		SkipEmbyExisting:   true,
		UpgradeEnabled:     true,
		UpgradeCutoffTier:  4,
		UpgradeCleanupMode: "confirm",
	}
	if mutate != nil {
		mutate(&sub)
	}
	if err := application.Store.SaveSubscription(context.Background(), &sub); err != nil {
		t.Fatal(err)
	}
	return &sub
}

func upgradeItems(t *testing.T, application *App, subID, movieID string) *subscription.Item {
	t.Helper()
	item, err := application.Store.SubscriptionItemByKey(context.Background(), subID, "movie:"+movieID)
	if err != nil {
		t.Fatalf("load subscription item: %v", err)
	}
	return item
}

// TestUpgradeLadderExcludes4K pins the default four-step ladder and proves a
// resolution-only change never triggers an upgrade.
func TestUpgradeLadderExcludes4K(t *testing.T) {
	movie := domain.Movie{NormalizedCode: "SSIS-001", Title: "SSIS-001"}
	cases := []struct {
		name    string
		want    quality.Tier
		forumID string
	}{
		{"SSIS-001 1080p", quality.TierBase, ""},
		{"SSIS-001 4K 2160p", quality.TierBase, ""},
		{"SSIS-001 中文字幕 1080p", quality.TierZhSub, "103"},
		{"SSIS-001 无码破解 1080p", quality.TierUncensored, "36"},
		{"SSIS-001 无码破解 中文字幕 4K", quality.TierUncensoredZhSub, "103"},
	}
	for _, tc := range cases {
		resource := domain.Resource{Name: tc.name}
		if tc.forumID != "" {
			resource.Metadata = map[string]any{"import": map[string]any{"forum_id": tc.forumID}}
		}
		if got := quality.ClassifyResource(movie, resource).Tier; got != tc.want {
			t.Fatalf("%q tier = %d, want %d", tc.name, got, tc.want)
		}
	}

	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	sub := createUpgradeSubscription(t, env.app, "SSIS-020", nil)
	movie = *seedUpgradeMovie(t, env.app, "SSIS-020")
	seedUpgradeEmbyItem(t, env.app, &movie, "emby-v1-020", 1, "/mnt/nas/SSIS-020/v1_base/a.strm")
	item := &subscription.Item{
		SubscriptionID: sub.ID, ItemKey: "movie:" + movie.ID, MovieID: movie.ID,
		Code: movie.NormalizedCode, State: subscription.ItemCompleted,
		CurrentTier: 1, EmbyItemIDs: []string{"emby-v1-020"},
	}
	if err := env.app.Store.UpsertSubscriptionItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	fourK := seedUpgradeResource(t, env.app, &movie, "SSIS-020 4K 2160p", "")
	if err := env.app.OnResourcesIngested(ctx, []string{movie.ID}, []string{fourK.ID}); err != nil {
		t.Fatal(err)
	}
	if got := upgradeItems(t, env.app, sub.ID, movie.ID); got.State != subscription.ItemCompleted || got.CurrentTier != 1 {
		t.Fatalf("4K-only ingest changed item: state=%q tier=%d", got.State, got.CurrentTier)
	}
	if count, err := env.app.Store.HasActiveUpgradeForMovie(ctx, movie.ID); err != nil || count {
		t.Fatalf("4K-only ingest created an upgrade: active=%v err=%v", count, err)
	}
	if len(env.cd2.addedPaths()) != 0 {
		t.Fatalf("4K-only ingest delivered %v", env.cd2.addedPaths())
	}

	// An owned tier-4 copy must not be "upgraded" by a plain 4K release either.
	seedUpgradeEmbyItem(t, env.app, &movie, "emby-v1-020", 4, "/mnt/nas/SSIS-020/v4_uncensored_zh_sub/a.strm")
	item.CurrentTier = 4
	item.EmbyItemIDs = []string{"emby-v1-020"}
	if err := env.app.Store.UpsertSubscriptionItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	fourK2 := seedUpgradeResource(t, env.app, &movie, "SSIS-020 4K 2160p 高码", "")
	if err := env.app.OnResourcesIngested(ctx, []string{movie.ID}, []string{fourK2.ID}); err != nil {
		t.Fatal(err)
	}
	if got := upgradeItems(t, env.app, sub.ID, movie.ID); got.State != subscription.ItemCompleted || got.CurrentTier != 4 {
		t.Fatalf("tier-4 item regressed: state=%q tier=%d", got.State, got.CurrentTier)
	}
}

// advanceUpgradeToPendingConfirm drives the real delivery → Emby arrival → new
// resource → verification pipeline and returns the cleanup row after
// verification (completed already in auto/keep mode).
func advanceUpgradeToPendingConfirm(t *testing.T, env *upgradeTestEnv, code string, mutate func(*subscription.Subscription)) (*domain.Movie, *domain.UpgradeCleanup) {
	t.Helper()
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, code)
	seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	sub := createUpgradeSubscription(t, env.app, code, mutate)
	if _, err := env.app.RunSubscription(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	movie, err := env.app.Store.MovieByCode(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	item := upgradeItems(t, env.app, sub.ID, movie.ID)
	if item.State != subscription.ItemPushed {
		t.Fatalf("first delivery state = %q, want pushed", item.State)
	}
	job, err := env.app.Store.DeliveryJobByID(ctx, item.DeliveryJobID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(job.SavePath, "/v1_base") {
		t.Fatalf("first delivery path = %q, want a /v1_base folder", job.SavePath)
	}
	v1 := seedUpgradeEmbyItem(t, env.app, movie, "emby-v1-"+code, 1, "/mnt/nas/"+code+"/v1_base/a.strm")
	env.app.handleEmbyArrivalForSubscriptions(ctx, v1)
	item = upgradeItems(t, env.app, sub.ID, movie.ID)
	if item.State != subscription.ItemCompleted || item.CurrentTier != 1 {
		t.Fatalf("V1 arrival state=%q tier=%d", item.State, item.CurrentTier)
	}

	v2Resource := seedUpgradeResource(t, env.app, movie, code+" 中文字幕 1080p", "103")
	if err := env.app.OnResourcesIngested(ctx, []string{movie.ID}, []string{v2Resource.ID}); err != nil {
		t.Fatal(err)
	}
	item = upgradeItems(t, env.app, sub.ID, movie.ID)
	if item.State != subscription.ItemUpgrading {
		t.Fatalf("V2 ingest state = %q, want upgrading", item.State)
	}
	pending, err := env.app.Store.ListUpgradeCleanups(ctx, domain.UpgradeWaitingEmby, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("waiting_emby cleanups = %d, want 1", len(pending))
	}
	cleanup := pending[0]
	if !strings.HasSuffix(cleanup.OldCD2Path, "/v1_base") || !strings.HasSuffix(cleanup.NewCD2Path, "/v2_zh_sub") {
		t.Fatalf("upgrade paths old=%q new=%q", cleanup.OldCD2Path, cleanup.NewCD2Path)
	}
	if strings.Contains(strings.Join(env.cd2.deletedPaths(), ","), "v1_base") {
		t.Fatal("starting an upgrade must never delete the old version")
	}

	v2 := seedUpgradeEmbyItem(t, env.app, movie, "emby-v2-"+code, 2, "/mnt/nas/"+code+"/v2_zh_sub/a.strm")
	env.app.VerifyPendingUpgradesOnEmbyArrival(ctx, v2)
	cleanupPtr, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	return movie, cleanupPtr
}

func TestUpgradeConfirmLoopCleansOnlyOldVersion(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie, cleanup := advanceUpgradeToPendingConfirm(t, env, "SSIS-030", nil)
	if cleanup.Status != domain.UpgradePendingConfirm {
		t.Fatalf("verified status = %q, want pending_confirm", cleanup.Status)
	}
	if got := upgradeItems(t, env.app, cleanup.SubscriptionID, movie.ID); got.State != subscription.ItemPendingCleanup {
		t.Fatalf("item state after verification = %q, want pending_cleanup", got.State)
	}

	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	deleted := env.cd2.deletedPaths()
	if len(deleted) != 1 || !strings.HasSuffix(deleted[0], "/v1_base") {
		t.Fatalf("CD2 deletes = %v, want exactly the v1_base folder", deleted)
	}
	if strings.Contains(strings.Join(deleted, ","), "v2_zh_sub") {
		t.Fatalf("CD2 deleted the new version: %v", deleted)
	}
	embyDeleted := env.emby.deleteCalls()
	if len(embyDeleted) != 1 || embyDeleted[0] != "emby-v1-SSIS-030" {
		t.Fatalf("Emby deletes = %v", embyDeleted)
	}
	old, err := env.app.Store.EmbyItemByEmbyID(ctx, "emby-v1-SSIS-030")
	if err != nil {
		t.Fatal(err)
	}
	if old.Status != "removed" || old.RemovalCause != "upgrade_cleanup" {
		t.Fatalf("old Emby row status=%q cause=%q", old.Status, old.RemovalCause)
	}
	events, err := env.app.Store.ListEmbyEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	sawUpgradeCleanup := false
	for _, event := range events {
		if event.Cause == "user_deleted" {
			t.Fatalf("upgrade cleanup was recorded as a user deletion: %#v", event)
		}
		if event.EventType == "removed" && event.Cause == "upgrade_cleanup" {
			sawUpgradeCleanup = true
		}
	}
	if !sawUpgradeCleanup {
		t.Fatal("no removed/upgrade_cleanup event recorded")
	}
	subID, _ := env.app.Store.SubscriptionItemByKey(ctx, cleanup.SubscriptionID, cleanup.SubscriptionItemKey)
	if subID.State != subscription.ItemCompleted || subID.CurrentTier != 2 || subID.DeliveryJobID != cleanup.NewDeliveryJobID {
		t.Fatalf("subscription item after cleanup = %#v", subID)
	}
}

func TestUpgradeAutoModeCleansImmediately(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	autoMode := "auto"
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		AutoSync:                  true,
		UpgradeCleanupDefaultMode: &autoMode,
	}); err != nil {
		t.Fatal(err)
	}
	_, cleanup := advanceUpgradeToPendingConfirm(t, env, "SSIS-031", func(sub *subscription.Subscription) {
		sub.UpgradeCleanupMode = "default"
	})
	if cleanup.Status != domain.UpgradeCompleted {
		t.Fatalf("auto-mode cleanup status = %q, want completed", cleanup.Status)
	}
	deleted := env.cd2.deletedPaths()
	if len(deleted) != 1 || !strings.HasSuffix(deleted[0], "/v1_base") {
		t.Fatalf("auto-mode CD2 deletes = %v", deleted)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 1 {
		t.Fatalf("auto-mode Emby deletes = %v", calls)
	}
}

func refusedCleanup(t *testing.T, application *App, cleanup *domain.UpgradeCleanup) *domain.UpgradeCleanup {
	t.Helper()
	if err := application.Store.CreateUpgradeCleanup(context.Background(), cleanup); err != nil {
		t.Fatal(err)
	}
	return cleanup
}

func TestUpgradeProtectionMergedEmbyVersion(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-040")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-merged-040", 2,
		"/mnt/nas/SSIS-040/v1_base/a.strm", "/mnt/nas/SSIS-040/v2_zh_sub/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-merged-040"}, NewEmbyIDs: []string{"emby-merged-040"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-040/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-040/v2_zh_sub/a.strm"},
		Mode:         "confirm", Status: domain.UpgradePendingConfirm,
	})
	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("merged cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("merged version was deleted: %v", calls)
	}
	if got := result.CleanupReport["emby"]; got != "skipped_merged_version" {
		t.Fatalf("merged report emby = %v", got)
	}
}

func TestUpgradeProtectionRefusesWithoutActiveNewVersion(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-041")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-only-old", 1, "/mnt/nas/SSIS-041/v1_base/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-only-old"}, NewEmbyIDs: []string{"emby-missing-new"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-041/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-041/v2_zh_sub/a.strm"},
		OldCD2Path:   "/AV/2026/SSIS-041/v1_base", Mode: "confirm", Status: domain.UpgradePendingConfirm,
	})
	if _, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID); err == nil || !strings.Contains(err.Error(), "new version not active") {
		t.Fatalf("expected a refusal, got %v", err)
	}
	reloaded, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != domain.UpgradePendingConfirm {
		t.Fatalf("refused cleanup changed status to %q", reloaded.Status)
	}
	if len(env.cd2.deletedPaths()) != 0 {
		t.Fatal("refused cleanup still deleted a CloudDrive2 folder")
	}
}

func TestUpgradeProtectionRefusesUnsafeCD2Path(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	allowDelete := false
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		AutoSync:        true,
		EmbyAllowDelete: &allowDelete,
	}); err != nil {
		t.Fatal(err)
	}
	movie := seedUpgradeMovie(t, env.app, "SSIS-050")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-050", 2, "/mnt/nas/SSIS-050/v2_zh_sub/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-050"}, NewEmbyIDs: []string{"emby-new-050"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-050/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-050/v2_zh_sub/a.strm"},
		// A shared parent directory from a legacy delivery: never deletable.
		OldCD2Path: "/AV/2026/SSIS-050", Mode: "confirm", Status: domain.UpgradePendingConfirm,
	})
	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := result.CleanupReport["cd2"]; got != "skipped_unsafe_path" {
		t.Fatalf("unsafe path report = %v", got)
	}
	if len(env.cd2.deletedPaths()) != 0 {
		t.Fatalf("unsafe CloudDrive2 path was deleted: %v", env.cd2.deletedPaths())
	}
}

func TestUpgradeDelayWaitsThenSkipsForHighTier(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-060"
	sub := createUpgradeSubscription(t, env.app, code, func(sub *subscription.Subscription) {
		sub.DelayHours = 24
	})
	movie := seedUpgradeMovie(t, env.app, code)
	seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	if _, err := env.app.RunSubscription(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	item := upgradeItems(t, env.app, sub.ID, movie.ID)
	if item.State != subscription.ItemWaitingDelay {
		t.Fatalf("state = %q, want waiting_delay", item.State)
	}
	if item.EligibleAt == nil || !item.EligibleAt.After(time.Now()) {
		t.Fatalf("eligible_at = %v, want a future time", item.EligibleAt)
	}
	if len(env.cd2.addedPaths()) != 0 {
		t.Fatal("delayed first delivery was pushed early")
	}

	high := seedUpgradeResource(t, env.app, movie, code+" 无码破解 中文字幕 1080p", "103")
	if err := env.app.OnResourcesIngested(ctx, []string{movie.ID}, []string{high.ID}); err != nil {
		t.Fatal(err)
	}
	item = upgradeItems(t, env.app, sub.ID, movie.ID)
	if item.State != subscription.ItemPushed || item.CurrentTier != 4 {
		t.Fatalf("high-tier resource did not skip the delay: state=%q tier=%d", item.State, item.CurrentTier)
	}
}

func TestUpgradeDelayDueItemsAreReleased(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-061"
	sub := createUpgradeSubscription(t, env.app, code, func(sub *subscription.Subscription) {
		sub.DelayHours = 24
	})
	movie := seedUpgradeMovie(t, env.app, code)
	seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	if _, err := env.app.RunSubscription(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	item := upgradeItems(t, env.app, sub.ID, movie.ID)
	if item.State != subscription.ItemWaitingDelay {
		t.Fatalf("state = %q, want waiting_delay", item.State)
	}
	past := time.Now().UTC().Add(-time.Minute)
	item.EligibleAt = &past
	if err := env.app.Store.UpsertSubscriptionItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := env.app.ProcessDueDelayedSubscriptionItems(ctx); err != nil {
		t.Fatal(err)
	}
	item = upgradeItems(t, env.app, sub.ID, movie.ID)
	if item.State != subscription.ItemPushed || item.CurrentTier != 1 {
		t.Fatalf("due item not released: state=%q tier=%d", item.State, item.CurrentTier)
	}
	if len(env.cd2.addedPaths()) == 0 {
		t.Fatal("due item released without a delivery")
	}
}

func TestUpgradeDismissKeepsBothVersions(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-070")
	sub := createUpgradeSubscription(t, env.app, "SSIS-070", nil)
	item := &subscription.Item{
		SubscriptionID: sub.ID, ItemKey: "movie:" + movie.ID, MovieID: movie.ID,
		Code: movie.NormalizedCode, State: subscription.ItemPendingCleanup, CurrentTier: 1,
	}
	if err := env.app.Store.UpsertSubscriptionItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		SubscriptionID: sub.ID, SubscriptionItemKey: item.ItemKey,
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old"}, NewEmbyIDs: []string{"emby-new"},
		OldEmbyPaths: []string{"/mnt/v1_base/a.strm"}, NewEmbyPaths: []string{"/mnt/v2_zh_sub/a.strm"},
		OldCD2Path: "/AV/2026/SSIS-070/v1_base", Mode: "confirm", Status: domain.UpgradePendingConfirm,
	})
	result, err := env.app.DismissUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeDismissed {
		t.Fatalf("dismiss status = %q", result.Status)
	}
	if len(env.cd2.deletedPaths()) != 0 {
		t.Fatal("dismiss deleted the old version")
	}
	updated := upgradeItems(t, env.app, sub.ID, movie.ID)
	if updated.State != subscription.ItemCompleted || updated.CurrentTier != 2 {
		t.Fatalf("dismiss item state=%q tier=%d", updated.State, updated.CurrentTier)
	}
}
