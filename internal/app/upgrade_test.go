package app

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	"mgb-light/internal/delivery"
	"mgb-light/internal/delivery/cd2pb"
	"mgb-light/internal/domain"
	"mgb-light/internal/integrations"
	"mgb-light/internal/quality"
	"mgb-light/internal/store"
	"mgb-light/internal/subscription"
)

// upgradeCD2Fake records the offline submissions and delete calls made by the
// three-layer cleanup so a test can assert exactly which path was removed.
type upgradeCD2Fake struct {
	cd2pb.UnimplementedCloudDriveFileSrvServer
	mu              sync.Mutex
	added           []string
	deleted         []string
	onDelete        func()
	failDelete      bool
	failAfterDelete bool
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
	hook := f.onDelete
	fail := f.failDelete
	failAfter := f.failAfterDelete
	if !fail {
		f.deleted = append(f.deleted, request.GetPath())
	}
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if fail || failAfter {
		return nil, context.DeadlineExceeded
	}
	return &cd2pb.FileOperationResult{Success: true}, nil
}

func (f *upgradeCD2Fake) setOnDelete(hook func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onDelete = hook
}

func (f *upgradeCD2Fake) setDeleteFailure(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failDelete = fail
}

// setDeleteTookEffectWithTimeout makes the next delete record the path (as if
// CloudDrive2 applied it) and still return a deadline error.
func (f *upgradeCD2Fake) setDeleteTookEffectWithTimeout(effect bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failAfterDelete = effect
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

// upgradeEmbyFake serves both the live GET endpoints used by the cleanup's
// pre-delete verification and the DELETE endpoint used by the Emby layer. The
// live inventory is deliberately separate from the PostgreSQL rows so a test
// can reproduce a stale snapshot.
type upgradeEmbyFake struct {
	mu         sync.Mutex
	deleted    []string
	failDelete bool
	onDelete   func()
	items      map[string][]string
}

// upgradeEmbyFakes maps an App to the fake configured for it, so DB seeding
// helpers can mirror rows into the live inventory.
var upgradeEmbyFakes sync.Map

func (f *upgradeEmbyFake) deleteCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.deleted...)
}

func (f *upgradeEmbyFake) setDeleteFailure(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failDelete = fail
}

func (f *upgradeEmbyFake) setOnDelete(hook func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onDelete = hook
}

func (f *upgradeEmbyFake) setLiveItem(id string, paths ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.items == nil {
		f.items = map[string][]string{}
	}
	f.items[id] = append([]string{}, paths...)
}

func (f *upgradeEmbyFake) removeLiveItem(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.items, id)
}

func (f *upgradeEmbyFake) liveItemPaths(id string) ([]string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	paths, ok := f.items[id]
	return append([]string{}, paths...), ok
}

type upgradeTestEnv struct {
	app     *App
	cd2     *upgradeCD2Fake
	emby    *upgradeEmbyFake
	embyURL string
}

// upgradeQBFake answers the qB endpoints used by the cleanup delete and by an
// upgrade delivery. failAfterDelete records the delete hash but answers 500, so
// the caller sees an ambiguous result after the request took effect.
type upgradeQBFake struct {
	mu              sync.Mutex
	deletes         []string
	adds            []string
	failAfterDelete bool
}

func (f *upgradeQBFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/v2/auth/login":
		_, _ = w.Write([]byte("Ok."))
	case "/api/v2/torrents/info":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	case "/api/v2/torrents/add":
		_ = r.ParseForm()
		f.mu.Lock()
		f.adds = append(f.adds, r.PostForm.Get("savepath"))
		f.mu.Unlock()
		_, _ = w.Write([]byte("Ok."))
	case "/api/v2/torrents/delete":
		_ = r.ParseForm()
		f.mu.Lock()
		f.deletes = append(f.deletes, strings.ToLower(strings.TrimSpace(r.PostForm.Get("hashes"))))
		fail := f.failAfterDelete
		f.mu.Unlock()
		if fail {
			http.Error(w, "timeout after applying the delete", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *upgradeQBFake) deleteHashes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.deletes...)
}

func (f *upgradeQBFake) addedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.adds...)
}

func (e *upgradeTestEnv) configureQB(t *testing.T, failAfterDelete bool) *upgradeQBFake {
	t.Helper()
	fake := &upgradeQBFake{failAfterDelete: failAfterDelete}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	if _, err := e.app.Integrations.Update(context.Background(), integrations.Update{
		QBittorrentURL:     server.URL,
		QBittorrentUser:    "qb-test-user",
		QBittorrentPass:    "qb-test-secret",
		QBittorrentSaveDir: "/downloads",
	}); err != nil {
		t.Fatal(err)
	}
	return fake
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
		id := strings.TrimPrefix(r.URL.Path, "/Items/")
		if r.Method == http.MethodDelete {
			fakeEmby.mu.Lock()
			fail := fakeEmby.failDelete
			hook := fakeEmby.onDelete
			fakeEmby.mu.Unlock()
			if hook != nil {
				hook()
			}
			if fail {
				http.Error(w, "temporary delete failure", http.StatusInternalServerError)
				return
			}
			fakeEmby.mu.Lock()
			fakeEmby.deleted = append(fakeEmby.deleted, id)
			delete(fakeEmby.items, id)
			fakeEmby.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		paths, ok := fakeEmby.liveItemPaths(id)
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		payload := map[string]any{"Id": id, "Name": id}
		sources := make([]map[string]any, 0, len(paths))
		for _, candidate := range paths {
			sources = append(sources, map[string]any{"Path": candidate})
		}
		if len(paths) > 0 {
			payload["Path"] = paths[0]
		}
		payload["MediaSources"] = sources
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(embyServer.Close)
	upgradeEmbyFakes.Store(application, fakeEmby)
	t.Cleanup(func() { upgradeEmbyFakes.Delete(application) })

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
	// Model an established connection: an upgrade decision is only allowed to
	// rely on Emby after one trusted completed scan. Tests that need the
	// pre-baseline behavior use newJavDBTestApp and configure Emby directly.
	baselineAt := time.Now().UTC()
	if err := application.Store.CreateEmbySyncRun(context.Background(), &store.EmbySyncRun{
		Status: "completed", ScopeKnown: true, TrustedBaseline: true,
		ConnectionFingerprint: application.EmbyConnectionFingerprint(),
		ConfigGeneration:      application.EmbyConfigGeneration(),
		StartedAt:             baselineAt, FinishedAt: &baselineAt,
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
		MediaSources:          sources,
		ConnectionFingerprint: application.EmbyConnectionFingerprint(),
	}
	if len(paths) > 0 {
		item.Path = paths[0]
	}
	if err := application.Store.UpsertEmbyItem(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	if value, ok := upgradeEmbyFakes.Load(application); ok {
		value.(*upgradeEmbyFake).setLiveItem(embyID, paths...)
	}
	return item
}

// upgradeEmbyPath maps a recorded CloudDrive2 delivery folder to the local Emby
// mount used by fixtures. The code-anchored suffix is what the cleanup matches,
// so any consistent prefix mapping is sufficient.
func upgradeEmbyPath(deliveryPath string) string {
	return "/mnt/nas/" + strings.TrimPrefix(strings.TrimSpace(deliveryPath), "/AV") + "/a.strm"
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
	if !strings.HasSuffix(cleanup.OldCD2Path, "/v1_base") ||
		cleanup.NewPathToken == "" ||
		!strings.HasSuffix(cleanup.NewCD2Path, "/v2_zh_sub_"+cleanup.NewPathToken) {
		t.Fatalf("upgrade paths old=%q new=%q token=%q", cleanup.OldCD2Path, cleanup.NewCD2Path, cleanup.NewPathToken)
	}
	if strings.Contains(strings.Join(env.cd2.deletedPaths(), ","), "v1_base") {
		t.Fatal("starting an upgrade must never delete the old version")
	}

	v2 := seedUpgradeEmbyItem(t, env.app, movie, "emby-v2-"+code, 2, upgradeEmbyPath(cleanup.NewCD2Path))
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
	if cleanup.ConnectionFingerprint == "" {
		snapshot := application.embyScopeSnapshot()
		if snapshot.fingerprint == "" {
			t.Fatal("upgrade fixture needs an enabled Emby connection")
		}
		// Fixtures model a cleanup created by the current code, which always
		// binds the connection and scope that observed the old version.
		cleanup.ConnectionFingerprint = snapshot.fingerprint
		cleanup.LibraryIDs = append([]string(nil), snapshot.libraryIDs...)
	}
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
		"/mnt/nas/SSIS-040/v1_base/a.strm", "/mnt/nas/SSIS-040/v2_zh_sub_tok040/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-merged-040"}, NewEmbyIDs: []string{"emby-merged-040"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-040/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-040/v2_zh_sub_tok040/a.strm"},
		NewCD2Path:   "/AV/2026/SSIS-040/v2_zh_sub_tok040",
		NewPathToken: "tok040",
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
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-050", 2, "/mnt/nas/SSIS-050/v2_zh_sub_tok050/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-050"}, NewEmbyIDs: []string{"emby-new-050"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-050/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-050/v2_zh_sub_tok050/a.strm"},
		NewCD2Path:   "/AV/2026/SSIS-050/v2_zh_sub_tok050",
		NewPathToken: "tok050",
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
	verifiedAt := time.Now().UTC()
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		SubscriptionID: sub.ID, SubscriptionItemKey: item.ItemKey,
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old"}, NewEmbyIDs: []string{"emby-new"},
		OldEmbyPaths: []string{"/mnt/v1_base/a.strm"}, NewEmbyPaths: []string{"/mnt/v2_zh_sub/a.strm"},
		OldCD2Path: "/AV/2026/SSIS-070/v1_base", Mode: "confirm", Status: domain.UpgradePendingConfirm,
		VerifiedAt: &verifiedAt,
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

func TestUpgradeCleanupRetrySkipsAlreadyDeletedCD2(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie, cleanup := advanceUpgradeToPendingConfirm(t, env, "SSIS-080", nil)

	env.emby.setDeleteFailure(true)
	failed, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failed.Status != domain.UpgradePartialFailed {
		t.Fatalf("first cleanup status = %q report=%v", failed.Status, failed.CleanupReport)
	}
	if got := failed.CleanupReport["cd2"]; got != "deleted" {
		t.Fatalf("first cleanup cd2 report = %v", got)
	}
	if got := failed.CleanupReport["emby"]; got != "failed" {
		t.Fatalf("first cleanup emby report = %v", got)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 1 || !strings.HasSuffix(deleted[0], "/v1_base") {
		t.Fatalf("first cleanup CD2 deletes = %v", deleted)
	}

	env.emby.setDeleteFailure(false)
	retried, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if retried.Status != domain.UpgradeCompleted {
		t.Fatalf("retry status = %q report=%v", retried.Status, retried.CleanupReport)
	}
	if got := retried.CleanupReport["cd2"]; got != "deleted" {
		t.Fatalf("retry changed successful cd2 layer to %v", got)
	}
	if _, exists := retried.CleanupReport["cd2_error"]; exists {
		t.Fatalf("retry left stale cd2_error: %v", retried.CleanupReport["cd2_error"])
	}
	if _, exists := retried.CleanupReport["emby_error"]; exists {
		t.Fatalf("successful emby retry left stale emby_error: %v", retried.CleanupReport["emby_error"])
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 1 {
		t.Fatalf("retry re-deleted the old CD2 folder: %v", deleted)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 1 || calls[0] != "emby-v1-SSIS-080" {
		t.Fatalf("retry Emby deletes = %v", calls)
	}
	if item := upgradeItems(t, env.app, cleanup.SubscriptionID, movie.ID); item.State != subscription.ItemCompleted {
		t.Fatalf("item after retry = %#v", item)
	}
}

func TestUpgradeCleanupRetryPreservesAllDeletedLayers(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-081")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-081", 2,
		"/mnt/nas/SSIS-081/v2_zh_sub_tok081/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-081"}, NewEmbyIDs: []string{"emby-new-081"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-081/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-081/v2_zh_sub_tok081/a.strm"},
		OldCD2Path:   "/AV/2026/SSIS-081/v1_base",
		NewCD2Path:   "/AV/2026/SSIS-081/v2_zh_sub_tok081",
		NewPathToken: "tok081",
		OldQBHash:    "0123456789abcdef",
		Mode:         "confirm", Status: domain.UpgradePartialFailed,
		CleanupReport: map[string]any{
			"cd2": "deleted", "cd2_error": "stale",
			"emby": "deleted", "emby_error": "stale",
			"qb": "deleted", "qb_error": "stale",
		},
	})

	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	for _, layer := range []string{"cd2", "emby", "qb"} {
		if got := result.CleanupReport[layer]; got != "deleted" {
			t.Fatalf("%s report = %v, want deleted", layer, got)
		}
		if _, exists := result.CleanupReport[layer+"_error"]; exists {
			t.Fatalf("%s_error was not cleared: %v", layer, result.CleanupReport[layer+"_error"])
		}
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("completed CD2 layer was deleted again: %v", deleted)
	}
	if deleted := env.emby.deleteCalls(); len(deleted) != 0 {
		t.Fatalf("completed Emby layer was deleted again: %v", deleted)
	}
}

func TestUpgradeCustomSavePathUnderRootCleans(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	customBase := "/AV/custom/2026/SSIS-082"
	movie, cleanup := advanceUpgradeToPendingConfirm(t, env, "SSIS-082", func(sub *subscription.Subscription) {
		sub.SavePath = customBase
	})
	if cleanup.OldCD2Path != customBase+"/v1_base" {
		t.Fatalf("custom old CD2 path = %q", cleanup.OldCD2Path)
	}
	if cleanup.NewCD2Path != customBase+"/v2_zh_sub_"+cleanup.NewPathToken {
		t.Fatalf("custom new CD2 path = %q token=%q", cleanup.NewCD2Path, cleanup.NewPathToken)
	}

	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("custom-path cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	deleted := env.cd2.deletedPaths()
	if len(deleted) != 1 || deleted[0] != customBase+"/v1_base" {
		t.Fatalf("custom-path CD2 deletes = %v", deleted)
	}
	if item := upgradeItems(t, env.app, cleanup.SubscriptionID, movie.ID); item.CurrentTier != 2 {
		t.Fatalf("custom-path item = %#v", item)
	}
}

func TestUpgradeRejectsVersionedSavePathOutsideRoot(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-083"
	movie := seedUpgradeMovie(t, env.app, code)
	seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	sub := createUpgradeSubscription(t, env.app, code, func(sub *subscription.Subscription) {
		sub.SavePath = "/outside/2026/" + code
	})

	if err := env.app.OnResourcesIngested(ctx, []string{movie.ID}, nil); err != nil {
		t.Fatal(err)
	}
	item := upgradeItems(t, env.app, sub.ID, movie.ID)
	if item.State != subscription.ItemPendingReview {
		t.Fatalf("outside-root item state = %q", item.State)
	}
	pushError, _ := item.Metadata["push_error"].(string)
	if !strings.Contains(pushError, "beneath the configured save directory") {
		t.Fatalf("outside-root push_error = %q", pushError)
	}
	if added := env.cd2.addedPaths(); len(added) != 0 {
		t.Fatalf("outside-root path was delivered: %v", added)
	}
}

func TestUpgradeDismissWaitingEmbyKeepsOldOwnership(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-084"
	movie := seedUpgradeMovie(t, env.app, code)
	sub := createUpgradeSubscription(t, env.app, code, nil)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	oldJob, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		ID: "old-job-084", MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetCloudDrive2,
		SavePath: "/AV/2026/SSIS-084/v1_base", DeliveryKey: "test-old-job-084",
	})
	if err != nil {
		t.Fatal(err)
	}
	newJob, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		ID: "new-job-084", MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetCloudDrive2,
		SavePath: "/AV/2026/SSIS-084/v2_zh_sub", DeliveryKey: "test-new-job-084",
	})
	if err != nil {
		t.Fatal(err)
	}
	item := &subscription.Item{
		SubscriptionID: sub.ID, ItemKey: "movie:" + movie.ID, MovieID: movie.ID,
		Code: movie.NormalizedCode, State: subscription.ItemUpgrading,
		CurrentTier: 1, DesiredTier: 2, DeliveryJobID: oldJob.ID,
		EmbyItemIDs: []string{"emby-old-084"},
	}
	if err := env.app.Store.UpsertSubscriptionItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		SubscriptionID: sub.ID, SubscriptionItemKey: item.ItemKey,
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldDeliveryJobID: oldJob.ID, NewDeliveryJobID: newJob.ID,
		OldEmbyIDs: []string{"emby-old-084"}, NewEmbyIDs: []string{"emby-new-084"},
		OldCD2Path: "/AV/2026/SSIS-084/v1_base", NewCD2Path: "/AV/2026/SSIS-084/v2_zh_sub",
		Mode: "confirm", Status: domain.UpgradeWaitingEmby,
	})

	result, err := env.app.DismissUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeDismissed || result.VerifiedAt != nil {
		t.Fatalf("dismissed waiting cleanup = %#v", result)
	}
	updated := upgradeItems(t, env.app, sub.ID, movie.ID)
	if updated.State != subscription.ItemCompleted {
		t.Fatalf("dismissed waiting item state = %q", updated.State)
	}
	if updated.CurrentTier != 1 || updated.DesiredTier != 1 {
		t.Fatalf("dismissed waiting tiers current=%d desired=%d", updated.CurrentTier, updated.DesiredTier)
	}
	if updated.DeliveryJobID != oldJob.ID {
		t.Fatalf("dismissed waiting job = %q", updated.DeliveryJobID)
	}
	if len(updated.EmbyItemIDs) != 1 || updated.EmbyItemIDs[0] != "emby-old-084" {
		t.Fatalf("dismissed waiting Emby ids = %v", updated.EmbyItemIDs)
	}
}

func TestUpgradeDismissRefusesCleaningState(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-085")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		Mode: "confirm", Status: domain.UpgradeCleaning,
	})
	if _, err := env.app.DismissUpgradeCleanup(ctx, cleanup.ID); err == nil {
		t.Fatal("dismiss accepted a cleanup that is currently running")
	}
	reloaded, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != domain.UpgradeCleaning {
		t.Fatalf("refused dismissal changed status to %q", reloaded.Status)
	}
}

func TestUpgradeVerificationCannotResurrectDismissedJob(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-087"
	movie := seedUpgradeMovie(t, env.app, code)
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-old-087"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-087/v1_base/a.strm"},
		Mode:         "confirm", Status: domain.UpgradeWaitingEmby,
	})
	if _, err := env.app.DismissUpgradeCleanup(ctx, cleanup.ID); err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-087", 2,
		"/mnt/nas/SSIS-087/v2_zh_sub/a.strm")
	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	reloaded, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != domain.UpgradeDismissed || reloaded.VerifiedAt != nil {
		t.Fatalf("verification resurrected a dismissed job: status=%q verified=%v",
			reloaded.Status, reloaded.VerifiedAt)
	}
}

func TestUpgradeVerificationRequiresDeliveryPathEvidence(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-086"
	movie := seedUpgradeMovie(t, env.app, code)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetCloudDrive2,
		SavePath: "/AV/2026/SSIS-086/v2_zh_sub_tok086", DeliveryKey: delivery.DeliveryKey(delivery.TargetCloudDrive2, *resource),
	})
	if err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-low-leftover-086", 1,
		"/mnt/nas/SSIS-086/v1_base/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-086"}, NewDeliveryJobID: job.ID,
		OldEmbyPaths: []string{"/mnt/nas/SSIS-086/v1_base/a.strm"},
		NewPathToken: "tok086",
		Mode:         "confirm", Status: domain.UpgradeWaitingEmby,
	})

	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	pending, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pending.VerifiedAt != nil || pending.Status != domain.UpgradeWaitingEmby {
		t.Fatalf("pending delivery verified prematurely: status=%q verified=%v", pending.Status, pending.VerifiedAt)
	}

	// Submitting the delivery is a precondition, not evidence: the leftover
	// low-tier item lives in the old version folder and must not verify.
	if err := env.app.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, "infohash-086"); err != nil {
		t.Fatal(err)
	}
	env.app.verifyUpgradeCleanup(ctx, *pending)
	stillPending, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stillPending.VerifiedAt != nil || stillPending.Status != domain.UpgradeWaitingEmby {
		t.Fatalf("submitted delivery alone verified an unrelated item: status=%q verified=%v ids=%v",
			stillPending.Status, stillPending.VerifiedAt, stillPending.NewEmbyIDs)
	}

	// Only an item delivered into this upgrade's identity-bearing target folder
	// counts.
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-086", 2,
		"/mnt/nas/SSIS-086/v2_zh_sub_tok086/a.strm")
	env.app.verifyUpgradeCleanup(ctx, *stillPending)
	verified, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.VerifiedAt == nil || verified.Status != domain.UpgradePendingConfirm {
		t.Fatalf("delivery-path item did not verify: status=%q verified=%v", verified.Status, verified.VerifiedAt)
	}
	if got := verified.CleanupReport["verify_signal"]; got != "emby_tier_verified" {
		t.Fatalf("verify signal = %v", got)
	}
	if len(verified.NewEmbyIDs) != 1 || verified.NewEmbyIDs[0] != "emby-new-086" {
		t.Fatalf("verified Emby ids = %v, want only the delivered item", verified.NewEmbyIDs)
	}
	if len(verified.NewEmbyPaths) != 1 || verified.NewEmbyPaths[0] != "/mnt/nas/SSIS-086/v2_zh_sub_tok086/a.strm" {
		t.Fatalf("verified Emby paths = %v", verified.NewEmbyPaths)
	}
}

func TestUpgradeVerificationIgnoresOtherVersionsWithoutDeliveryEvidence(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-090"
	movie := seedUpgradeMovie(t, env.app, code)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetCloudDrive2,
		SavePath: "/AV/2026/SSIS-090/v2_zh_sub_tok090", DeliveryKey: delivery.DeliveryKey(delivery.TargetCloudDrive2, *resource),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, "infohash-090"); err != nil {
		t.Fatal(err)
	}
	// The old version plus an unrelated higher-tier item are both present, but
	// neither lives in the delivery's v2_zh_sub target folder.
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-090", 1, "/mnt/nas/SSIS-090/v1_base/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-other-090", 3, "/mnt/nas/SSIS-090/v3_uncensored/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-090"}, NewDeliveryJobID: job.ID,
		OldEmbyPaths: []string{"/mnt/nas/SSIS-090/v1_base/a.strm"},
		NewPathToken: "tok090",
		Mode:         "confirm", Status: domain.UpgradeWaitingEmby,
	})

	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	pending, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pending.VerifiedAt != nil || pending.Status != domain.UpgradeWaitingEmby {
		t.Fatalf("an unrelated version verified the upgrade: status=%q verified=%v ids=%v paths=%v",
			pending.Status, pending.VerifiedAt, pending.NewEmbyIDs, pending.NewEmbyPaths)
	}
}

func TestUpgradeVerificationAcceptsMergedSameIdMediaSource(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-097"
	movie := seedUpgradeMovie(t, env.app, code)
	// Emby merged both versions under the old item id: the same item exposes the
	// old and the new media source.
	seedUpgradeEmbyItem(t, env.app, movie, "emby-merged-097", 2,
		"/mnt/nas/SSIS-097/v1_base/a.strm", "/mnt/nas/SSIS-097/v2_zh_sub_tok097/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-merged-097"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-097/v1_base/a.strm"},
		NewCD2Path:   "/AV/2026/SSIS-097/v2_zh_sub_tok097",
		NewPathToken: "tok097",
		Mode:         "confirm", Status: domain.UpgradeWaitingEmby,
	})

	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	verified, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Status != domain.UpgradePendingConfirm || verified.VerifiedAt == nil {
		t.Fatalf("merged media source did not verify: status=%q verified=%v", verified.Status, verified.VerifiedAt)
	}
	if len(verified.NewEmbyIDs) != 1 || verified.NewEmbyIDs[0] != "emby-merged-097" {
		t.Fatalf("merged ids = %v", verified.NewEmbyIDs)
	}
	if len(verified.NewEmbyPaths) != 1 || verified.NewEmbyPaths[0] != "/mnt/nas/SSIS-097/v2_zh_sub_tok097/a.strm" {
		t.Fatalf("merged paths = %v", verified.NewEmbyPaths)
	}
}

func TestUpgradeExecuteSkipsOldCD2FolderHoldingMergedFiles(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-098")
	// The new delivery was placed inside the old folder (same-tier reuse), so
	// removing the old folder would also remove the merged new media source.
	seedUpgradeEmbyItem(t, env.app, movie, "emby-merged-098", 2,
		"/mnt/nas/SSIS-098/v1_base/a.strm",
		"/mnt/nas/SSIS-098/v1_base/v2_zh_sub_tok098/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-merged-098"},
		NewEmbyIDs:   []string{"emby-merged-098"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-098/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-098/v1_base/v2_zh_sub_tok098/a.strm"},
		OldCD2Path:   "/AV/2026/SSIS-098/v1_base",
		NewCD2Path:   "/AV/2026/SSIS-098/v1_base/v2_zh_sub_tok098",
		NewPathToken: "tok098",
		Mode:         "confirm", Status: domain.UpgradePendingConfirm,
	})

	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("merged-file cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("old folder holding merged files was deleted: %v", deleted)
	}
	if got := result.CleanupReport["cd2"]; got != "skipped_merged_version" {
		t.Fatalf("merged-file cd2 report = %v", got)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("merged Emby item was deleted: %v", calls)
	}
}

func TestUpgradeExecuteRefusesAfterVerifiedNewVersionDisappears(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	_, cleanup := advanceUpgradeToPendingConfirm(t, env, "SSIS-091", nil)

	// The verified new item vanishes and only an unrelated higher tier remains.
	if _, err := env.app.Store.MarkEmbyItemRemoved(ctx, "emby-v2-SSIS-091", "test_removal", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	env.emby.removeLiveItem("emby-v2-SSIS-091")
	movie, err := env.app.Store.MovieByID(ctx, cleanup.MovieID)
	if err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-v3-SSIS-091", 3,
		"/mnt/nas/SSIS-091/v3_uncensored/a.strm")

	if _, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID); err == nil ||
		!strings.Contains(err.Error(), "new version not active") {
		t.Fatalf("expected a refusal after the new version disappeared, got %v", err)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("refused cleanup deleted %v", deleted)
	}
	reloaded, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != domain.UpgradePendingConfirm {
		t.Fatalf("refused cleanup changed status to %q", reloaded.Status)
	}
}

func TestUpgradeExecuteProtectsLateMergedOldItem(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	_, cleanup := advanceUpgradeToPendingConfirm(t, env, "SSIS-092", nil)

	// Emby merges after verification: the old item now exposes both sources and
	// the standalone new item disappears.
	old, err := env.app.Store.EmbyItemByEmbyID(ctx, "emby-v1-SSIS-092")
	if err != nil {
		t.Fatal(err)
	}
	old.MediaSources = []domain.EmbyMediaSource{
		{Path: "/mnt/nas/SSIS-092/v1_base/a.strm"},
		{Path: upgradeEmbyPath(cleanup.NewCD2Path)},
	}
	old.VersionTier = 2
	if err := env.app.Store.UpsertEmbyItem(ctx, old); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.Store.MarkEmbyItemRemoved(ctx, "emby-v2-SSIS-092", "test_merge", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	env.emby.setLiveItem("emby-v1-SSIS-092",
		"/mnt/nas/SSIS-092/v1_base/a.strm", upgradeEmbyPath(cleanup.NewCD2Path))
	env.emby.removeLiveItem("emby-v2-SSIS-092")

	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("merged cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("a late-merged old item was deleted: %v", calls)
	}
	if got := result.CleanupReport["emby"]; got != "skipped_merged_version" {
		t.Fatalf("merged report emby = %v", got)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 1 || !strings.HasSuffix(deleted[0], "/v1_base") {
		t.Fatalf("CD2 deletes = %v, want only the old version folder", deleted)
	}
}

func TestRecoverUpgradeCleanupsResetsInterruptedCleaning(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-093")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-093", 1, "/mnt/nas/SSIS-093/v1_base/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-093", 2, "/mnt/nas/SSIS-093/v2_zh_sub_tok093/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-093"}, NewEmbyIDs: []string{"emby-new-093"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-093/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-093/v2_zh_sub_tok093/a.strm"},
		OldCD2Path:   "/AV/2026/SSIS-093/v1_base",
		NewCD2Path:   "/AV/2026/SSIS-093/v2_zh_sub_tok093",
		NewPathToken: "tok093",
		Mode:         "confirm", Status: domain.UpgradeCleaning,
		CleanupReport: map[string]any{"cd2": "deleted"},
	})

	recovered, err := env.app.RecoverUpgradeCleanups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}
	stale, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stale.Status != domain.UpgradePartialFailed {
		t.Fatalf("recovered status = %q, want partial_failed", stale.Status)
	}
	if got := stale.CleanupReport["cd2"]; got != "deleted" {
		t.Fatalf("recovery lost the finished layer: %v", got)
	}

	// Retrying must resume from the persisted layer instead of deleting again.
	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("retry status = %q report=%v", result.Status, result.CleanupReport)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("retry re-deleted the finished CD2 layer: %v", deleted)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 1 || calls[0] != "emby-old-093" {
		t.Fatalf("retry Emby deletes = %v", calls)
	}
}

func TestRecoverUpgradeCleanupsFinalizesResolvedLayers(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-094"
	movie := seedUpgradeMovie(t, env.app, code)
	sub := createUpgradeSubscription(t, env.app, code, nil)
	item := &subscription.Item{
		SubscriptionID: sub.ID, ItemKey: "movie:" + movie.ID, MovieID: movie.ID,
		Code: movie.NormalizedCode, State: subscription.ItemPendingCleanup,
		CurrentTier: 1, DesiredTier: 2,
		EmbyItemIDs: []string{"emby-old-094"},
	}
	if err := env.app.Store.UpsertSubscriptionItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		SubscriptionID: sub.ID, SubscriptionItemKey: item.ItemKey,
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-094"}, NewEmbyIDs: []string{"emby-new-094"},
		OldCD2Path: "/AV/2026/SSIS-094/v1_base",
		NewCD2Path: "/AV/2026/SSIS-094/v2_zh_sub",
		Mode:       "confirm", Status: domain.UpgradeCleaning,
		CleanupReport: map[string]any{
			"cd2": "deleted", "emby": "deleted", "qb": "skipped_no_hash",
		},
	})

	recovered, err := env.app.RecoverUpgradeCleanups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}
	result, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted || result.ExecutedAt == nil {
		t.Fatalf("recovered cleanup = %#v", result)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("finalizing recovery deleted %v", deleted)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("finalizing recovery deleted Emby items: %v", calls)
	}
	updated := upgradeItems(t, env.app, sub.ID, movie.ID)
	if updated.State != subscription.ItemCompleted || updated.CurrentTier != 2 {
		t.Fatalf("recovered subscription item = %#v", updated)
	}
}

func TestUpgradeExecutePersistsProgressWhenRequestCanceled(t *testing.T) {
	env := newUpgradeTestEnv(t)
	movie, cleanup := advanceUpgradeToPendingConfirm(t, env, "SSIS-095", nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Cancel the request while the Emby layer is being deleted. The CD2 layer has
	// already run, and its result must still be persisted.
	env.emby.setOnDelete(cancel)
	env.emby.setDeleteFailure(true)
	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradePartialFailed {
		t.Fatalf("cancelled cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	if got := result.CleanupReport["cd2"]; got != "deleted" {
		t.Fatalf("cancelled cleanup cd2 report = %v", got)
	}

	fresh := context.Background()
	stored, err := env.app.Store.UpgradeCleanupByID(fresh, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != domain.UpgradePartialFailed {
		t.Fatalf("cancelled cleanup was not persisted: status=%q", stored.Status)
	}
	if got := stored.CleanupReport["cd2"]; got != "deleted" {
		t.Fatalf("persisted report lost the CD2 layer: %v", stored.CleanupReport)
	}

	// A retry finishes without repeating the CD2 deletion.
	env.emby.setOnDelete(nil)
	env.emby.setDeleteFailure(false)
	retried, err := env.app.ExecuteUpgradeCleanup(fresh, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if retried.Status != domain.UpgradeCompleted {
		t.Fatalf("retry status = %q report=%v", retried.Status, retried.CleanupReport)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 1 {
		t.Fatalf("retry re-deleted the CD2 folder: %v", deleted)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 1 || calls[0] != "emby-v1-SSIS-095" {
		t.Fatalf("retry Emby deletes = %v", calls)
	}
	if item := upgradeItems(t, env.app, cleanup.SubscriptionID, movie.ID); item.State != subscription.ItemCompleted {
		t.Fatalf("retried item = %#v", item)
	}
}

func TestUpgradeExecuteConcurrentRetriesDeleteOnce(t *testing.T) {
	env := newUpgradeTestEnv(t)
	_, cleanup := advanceUpgradeToPendingConfirm(t, env, "SSIS-096", nil)

	const workers = 8
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := env.app.ExecuteUpgradeCleanup(context.Background(), cleanup.ID)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	succeeded := 0
	for err := range errs {
		if err == nil {
			succeeded++
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful concurrent executions = %d, want exactly 1", succeeded)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 1 {
		t.Fatalf("concurrent CD2 deletes = %v, want exactly one", deleted)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 1 || calls[0] != "emby-v1-SSIS-096" {
		t.Fatalf("concurrent Emby deletes = %v", calls)
	}
	final, err := env.app.Store.UpgradeCleanupByID(context.Background(), cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != domain.UpgradeCompleted {
		t.Fatalf("final status = %q", final.Status)
	}
}

// TestUpgradeExecuteRefusesStaleDbWhenLiveEmbyLostNewVersion keeps the database
// snapshot claiming an active new version while live Emby no longer has it. The
// stale row must not authorise any delete.
func TestUpgradeExecuteRefusesStaleDbWhenLiveEmbyLostNewVersion(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-100")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-100", 1, "/mnt/nas/SSIS-100/v1_base/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-100", 2, "/mnt/nas/SSIS-100/v2_zh_sub_tok100/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-old-100"},
		NewEmbyIDs:   []string{"emby-new-100"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-100/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-100/v2_zh_sub_tok100/a.strm"},
		OldCD2Path:   "/AV/2026/SSIS-100/v1_base",
		NewCD2Path:   "/AV/2026/SSIS-100/v2_zh_sub_tok100",
		NewPathToken: "tok100",
		Mode:         "confirm", Status: domain.UpgradePendingConfirm,
	})
	// Only the live inventory loses the item; the PostgreSQL row stays active.
	env.emby.removeLiveItem("emby-new-100")

	if _, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID); err == nil ||
		!strings.Contains(err.Error(), "live Emby") {
		t.Fatalf("expected a live-Emby refusal, got %v", err)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("stale-row refusal deleted CD2 paths: %v", deleted)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("stale-row refusal deleted Emby items: %v", calls)
	}
	reloaded, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != domain.UpgradePendingConfirm {
		t.Fatalf("refused cleanup changed status to %q", reloaded.Status)
	}
}

// TestUpgradeExecuteStopsWhenNewVersionVanishesBetweenLayers removes the live
// new version while the first layer is running: the Emby layer must not delete
// anything and the finished CD2 layer must survive as a partial result.
func TestUpgradeExecuteStopsWhenNewVersionVanishesBetweenLayers(t *testing.T) {
	env := newUpgradeTestEnv(t)
	_, cleanup := advanceUpgradeToPendingConfirm(t, env, "SSIS-102", nil)
	env.cd2.setOnDelete(func() { env.emby.removeLiveItem("emby-v2-SSIS-102") })

	result, err := env.app.ExecuteUpgradeCleanup(context.Background(), cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradePartialFailed {
		t.Fatalf("cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	if got := result.CleanupReport["cd2"]; got != "deleted" {
		t.Fatalf("finished CD2 layer was lost: %v", got)
	}
	if got := result.CleanupReport["result"]; got != "halted" {
		t.Fatalf("halt result = %v", got)
	}
	if got := result.CleanupReport["halted_layer"]; got != "Emby" {
		t.Fatalf("halted layer = %v", got)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("Emby layer ran without a live new version: %v", calls)
	}
	reloaded, err := env.app.Store.UpgradeCleanupByID(context.Background(), cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != domain.UpgradePartialFailed {
		t.Fatalf("halted cleanup status = %q", reloaded.Status)
	}
}

// TestUpgradeExecuteWaitsWithoutDeliveryBoundEvidence proves that stored new
// ids and paths from an older verification, or a cleanup with no delivery path,
// are never enough to start deleting an old version.
func TestUpgradeExecuteWaitsWithoutDeliveryBoundEvidence(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-101")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-101", 1, "/mnt/nas/SSIS-101/v1_base/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-101", 2, "/mnt/nas/SSIS-101/v2_zh_sub/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-old-101"},
		NewEmbyIDs:   []string{"emby-new-101"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-101/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-101/v2_zh_sub/a.strm"},
		OldCD2Path:   "/AV/2026/SSIS-101/v1_base",
		// No NewCD2Path and no NewDeliveryJobID: nothing binds the stored ids and
		// paths to this delivery, so the cleanup must wait.
		Mode: "confirm", Status: domain.UpgradePendingConfirm,
	})
	if _, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID); err == nil ||
		!strings.Contains(err.Error(), "new version not active") {
		t.Fatalf("expected a refusal without delivery evidence, got %v", err)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("cleanup without delivery evidence deleted %v", deleted)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("cleanup without delivery evidence deleted Emby items: %v", calls)
	}
}

// TestUpgradeVerificationRejectsBareTierFolderResidue covers the old defect
// where any item in a generic v2_zh_sub folder was accepted as the new version.
func TestUpgradeVerificationRejectsBareTierFolderResidue(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-103"
	movie := seedUpgradeMovie(t, env.app, code)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	// The recorded path has no movie-code anchor: it is a generic tier folder.
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetCloudDrive2,
		SavePath: "/AV/2026/v2_zh_sub", DeliveryKey: delivery.DeliveryKey(delivery.TargetCloudDrive2, *resource),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, "infohash-103"); err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-103", 1, "/mnt/nas/SSIS-103/v1_base/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-residue-103", 2, "/mnt/nas/SSIS-103/v2_zh_sub/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-103"}, NewDeliveryJobID: job.ID,
		OldEmbyPaths: []string{"/mnt/nas/SSIS-103/v1_base/a.strm"},
		Mode:         "confirm", Status: domain.UpgradeWaitingEmby,
	})

	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	reloaded, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != domain.UpgradeWaitingEmby || reloaded.VerifiedAt != nil {
		t.Fatalf("bare tier folder verified: status=%q ids=%v paths=%v",
			reloaded.Status, reloaded.NewEmbyIDs, reloaded.NewEmbyPaths)
	}
}

// TestUpgradeVerificationRejectsStoredIdsWithoutDeliveryEvidence covers a row
// whose stored new ids came from the old, flawed acceptance logic.
func TestUpgradeVerificationRejectsStoredIdsWithoutDeliveryEvidence(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-104"
	movie := seedUpgradeMovie(t, env.app, code)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetCloudDrive2,
		SavePath: "/AV/2026/SSIS-104/v2_zh_sub", DeliveryKey: delivery.DeliveryKey(delivery.TargetCloudDrive2, *resource),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, "infohash-104"); err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-other-104", 3, "/mnt/nas/SSIS-104/v3_uncensored/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:       []string{"emby-old-104"},
		NewEmbyIDs:       []string{"emby-other-104"},
		OldEmbyPaths:     []string{"/mnt/nas/SSIS-104/v1_base/a.strm"},
		NewEmbyPaths:     []string{"/mnt/nas/SSIS-104/v3_uncensored/a.strm"},
		NewDeliveryJobID: job.ID,
		Mode:             "confirm", Status: domain.UpgradeWaitingEmby,
	})

	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	reloaded, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != domain.UpgradeWaitingEmby || reloaded.VerifiedAt != nil {
		t.Fatalf("stored ids verified without delivery evidence: status=%q ids=%v",
			reloaded.Status, reloaded.NewEmbyIDs)
	}
}

// TestUpgradeExecuteWritesDeletionMarkerBeforeDeleting asserts the durable
// marker exists in the database while the external delete is in flight, so a
// crash in that window is recoverable.
func TestUpgradeExecuteWritesDeletionMarkerBeforeDeleting(t *testing.T) {
	env := newUpgradeTestEnv(t)
	_, cleanup := advanceUpgradeToPendingConfirm(t, env, "SSIS-105", nil)

	var mu sync.Mutex
	observed := map[string]string{}
	record := func(layer string) {
		stored, err := env.app.Store.UpgradeCleanupByID(context.Background(), cleanup.ID)
		if err != nil {
			return
		}
		value, _ := stored.CleanupReport[layer].(string)
		mu.Lock()
		observed[layer] = value
		mu.Unlock()
	}
	env.cd2.setOnDelete(func() { record("cd2") })
	env.emby.setOnDelete(func() { record("emby") })

	result, err := env.app.ExecuteUpgradeCleanup(context.Background(), cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	mu.Lock()
	defer mu.Unlock()
	if observed["cd2"] != "deleting" {
		t.Fatalf("CD2 marker before delete = %q, want deleting", observed["cd2"])
	}
	if observed["emby"] != "deleting" {
		t.Fatalf("Emby marker before delete = %q, want deleting", observed["emby"])
	}
}

// TestRecoverUpgradeCleanupsReconcilesDeletionMarker proves a crash between the
// external delete and its result write becomes an unconfirmed layer, and the
// retry re-checks live Emby instead of blindly re-sending the delete.
func TestRecoverUpgradeCleanupsReconcilesDeletionMarker(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-106")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-106", 1, "/mnt/nas/SSIS-106/v1_base/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-106", 2, "/mnt/nas/SSIS-106/v2_zh_sub/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-old-106"},
		NewEmbyIDs:   []string{"emby-new-106"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-106/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-106/v2_zh_sub/a.strm"},
		OldCD2Path:   "/AV/2026/SSIS-106/v1_base",
		NewCD2Path:   "/AV/2026/SSIS-106/v2_zh_sub",
		Mode:         "confirm", Status: domain.UpgradeCleaning,
		CleanupReport: map[string]any{"cd2": "deleted", "emby": "deleting"},
	})
	// The delete reached Emby before the crash: the item is already gone live.
	env.emby.removeLiveItem("emby-old-106")

	recovered, err := env.app.RecoverUpgradeCleanups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}
	stale, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stale.Status != domain.UpgradeCompleted || stale.ExecutedAt == nil {
		t.Fatalf("reconciled cleanup = %#v", stale)
	}
	if got := stale.CleanupReport["emby"]; got != "deleted" {
		t.Fatalf("reconciled emby result = %v", got)
	}
	if got := stale.CleanupReport["result"]; got != "recovered_completed" {
		t.Fatalf("recovery result = %v", got)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("reconciled Emby delete was resent: %v", calls)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("finished CD2 layer was deleted again: %v", deleted)
	}
}

// TestRecoverUpgradeCleanupsDefersUnconfirmedDeletion keeps the old item live,
// so recovery cannot resolve the marker read-only. It must mark the layer
// unconfirmed, and only an explicit retry may delete the provably old item.
func TestRecoverUpgradeCleanupsDefersUnconfirmedDeletion(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-113")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-113", 1, "/mnt/nas/SSIS-113/v1_base/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-113", 2, "/mnt/nas/SSIS-113/v2_zh_sub_tok113/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-old-113"},
		NewEmbyIDs:   []string{"emby-new-113"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-113/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-113/v2_zh_sub_tok113/a.strm"},
		OldCD2Path:   "/AV/2026/SSIS-113/v1_base",
		NewCD2Path:   "/AV/2026/SSIS-113/v2_zh_sub_tok113",
		NewPathToken: "tok113",
		Mode:         "confirm", Status: domain.UpgradeCleaning,
		CleanupReport: map[string]any{"cd2": "deleted", "emby": "deleting"},
	})

	recovered, err := env.app.RecoverUpgradeCleanups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}
	stale, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stale.Status != domain.UpgradePartialFailed {
		t.Fatalf("recovered status = %q", stale.Status)
	}
	if got := stale.CleanupReport["emby"]; got != "unconfirmed" {
		t.Fatalf("deleting marker became %v, want unconfirmed", got)
	}
	if got := stale.CleanupReport["result"]; got != "recovered_unconfirmed" {
		t.Fatalf("recovery result = %v", got)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("recovery deleted an Emby item: %v", calls)
	}

	// The explicit retry reconciles live Emby and deletes the provably old item.
	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("retry status = %q report=%v", result.Status, result.CleanupReport)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 1 || calls[0] != "emby-old-113" {
		t.Fatalf("retry Emby deletes = %v", calls)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("finished CD2 layer was deleted again: %v", deleted)
	}
}

// TestUpgradeExecuteProtectsItemMergedAfterSnapshot simulates Emby merging the
// new version into the old item after the database snapshot was written. The
// per-item live check must protect it.
func TestUpgradeExecuteProtectsItemMergedAfterSnapshot(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-112")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-112", 1, "/mnt/nas/SSIS-112/v1_base/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-112", 2, "/mnt/nas/SSIS-112/v2_zh_sub_tok112/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-old-112"},
		NewEmbyIDs:   []string{"emby-new-112"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-112/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-112/v2_zh_sub_tok112/a.strm"},
		NewCD2Path:   "/AV/2026/SSIS-112/v2_zh_sub_tok112",
		NewPathToken: "tok112",
		Mode:         "confirm", Status: domain.UpgradePartialFailed,
		CleanupReport: map[string]any{"emby": "unconfirmed"},
	})
	// Live Emby merged the new source into the old item and released the new id.
	env.emby.setLiveItem("emby-old-112",
		"/mnt/nas/SSIS-112/v1_base/a.strm", "/mnt/nas/SSIS-112/v2_zh_sub_tok112/a.strm")
	env.emby.removeLiveItem("emby-new-112")

	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("late-merged old item was deleted: %v", calls)
	}
	if got := result.CleanupReport["emby"]; got != "skipped_merged_version" {
		t.Fatalf("emby report = %v", got)
	}
	protected, _ := result.CleanupReport["emby_protected_ids"].([]string)
	if len(protected) != 1 {
		t.Fatalf("protected ids = %v", result.CleanupReport["emby_protected_ids"])
	}
}

// TestUpgradeExecuteDoesNotDeleteUnknownEmbyTarget refuses to delete an item
// whose live files match neither the recorded old paths nor the new delivery.
func TestUpgradeExecuteDoesNotDeleteUnknownEmbyTarget(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-108")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-108", 1, "/mnt/nas/SSIS-108/v1_base/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-108", 2, "/mnt/nas/SSIS-108/v2_zh_sub_tok108/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-old-108"},
		NewEmbyIDs:   []string{"emby-new-108"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-108/v1_base/a.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-108/v2_zh_sub_tok108/a.strm"},
		NewCD2Path:   "/AV/2026/SSIS-108/v2_zh_sub_tok108",
		NewPathToken: "tok108",
		Mode:         "confirm", Status: domain.UpgradePendingConfirm,
	})
	// The id still exists live, but its files no longer match the old snapshot.
	env.emby.setLiveItem("emby-old-108", "/mnt/nas/SSIS-108/v9_unknown/a.strm")

	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradePartialFailed {
		t.Fatalf("cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("unverifiable old item was deleted: %v", calls)
	}
	if got := result.CleanupReport["emby"]; got != "deferred_no_evidence" {
		t.Fatalf("emby report = %v", got)
	}
}

// TestUpgradeExecuteSkipsQBSameHash protects the single-hash case: the new
// delivery is the same torrent, so deleting it would remove the new version.
func TestUpgradeExecuteSkipsQBSameHash(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-109"
	movie := seedUpgradeMovie(t, env.app, code)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetQBittorrent,
		SavePath: "/downloads/2026/SSIS-109/v2_zh_sub_tok109", ExternalID: "abcdef109",
		DeliveryKey: "upgrade-qb-same-hash-109",
	})
	if err != nil {
		t.Fatal(err)
	}
	// CreateOrGetDeliveryJob does not persist ExternalID, so record the hash.
	if err := env.app.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryPending, "abcdef109"); err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-109", 2, "/mnt/nas/SSIS-109/v2_zh_sub_tok109/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		NewEmbyIDs: []string{"emby-new-109"}, NewDeliveryJobID: job.ID,
		NewEmbyPaths: []string{"/mnt/nas/SSIS-109/v2_zh_sub_tok109/a.strm"},
		NewPathToken: "tok109",
		OldQBHash:    "ABCDEF109",
		Mode:         "confirm", Status: domain.UpgradePendingConfirm,
	})
	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	if got := result.CleanupReport["qb"]; got != "skipped_same_hash" {
		t.Fatalf("qb report = %v", got)
	}
}

// TestUpgradeExecuteSkipsQBSharedPath protects overlapping qB save directories.
func TestUpgradeExecuteSkipsQBSharedPath(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-110"
	movie := seedUpgradeMovie(t, env.app, code)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	oldJob, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetQBittorrent,
		SavePath: "/downloads/2026/SSIS-110/v2_zh_sub_tok110/old", ExternalID: "oldhash110",
		DeliveryKey: "upgrade-qb-old-110",
	})
	if err != nil {
		t.Fatal(err)
	}
	newJob, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetQBittorrent,
		SavePath: "/downloads/2026/SSIS-110/v2_zh_sub_tok110", ExternalID: "newhash110",
		DeliveryKey: "upgrade-qb-new-110",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-110", 2, "/mnt/nas/SSIS-110/v2_zh_sub_tok110/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldDeliveryJobID: oldJob.ID, NewDeliveryJobID: newJob.ID,
		NewEmbyIDs:   []string{"emby-new-110"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-110/v2_zh_sub_tok110/a.strm"},
		NewPathToken: "tok110",
		OldQBHash:    "oldhash110",
		Mode:         "confirm", Status: domain.UpgradePendingConfirm,
	})
	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradeCompleted {
		t.Fatalf("cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	if got := result.CleanupReport["qb"]; got != "skipped_shared_path" {
		t.Fatalf("qb report = %v", got)
	}
}

// TestUpgradeExecuteDefersQBWithUnknownPath refuses to delete a qB torrent when
// the new save path is unknown and file overlap cannot be ruled out.
func TestUpgradeExecuteDefersQBWithUnknownPath(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-111"
	movie := seedUpgradeMovie(t, env.app, code)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetQBittorrent,
		ExternalID: "newhash111", DeliveryKey: "upgrade-qb-unknown-111",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-111", 2, "/mnt/nas/SSIS-111/v2_zh_sub_tok111/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		NewEmbyIDs: []string{"emby-new-111"}, NewDeliveryJobID: job.ID,
		NewEmbyPaths: []string{"/mnt/nas/SSIS-111/v2_zh_sub_tok111/a.strm"},
		NewCD2Path:   "/AV/2026/SSIS-111/v2_zh_sub_tok111",
		NewPathToken: "tok111",
		OldQBHash:    "oldhash111",
		Mode:         "confirm", Status: domain.UpgradePendingConfirm,
	})
	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradePartialFailed {
		t.Fatalf("cleanup status = %q report=%v", result.Status, result.CleanupReport)
	}
	if got := result.CleanupReport["qb"]; got != "deferred_no_evidence" {
		t.Fatalf("qb report = %v", got)
	}
}

// TestUpgradeExecuteDoesNotResendAmbiguousCD2Delete covers a CloudDrive2 delete
// whose request took effect but whose response timed out. Neither a direct
// retry from the persisted marker nor a retry after recovery may send it again.
func TestUpgradeExecuteDoesNotResendAmbiguousCD2Delete(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-120")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-120", 2, "/mnt/nas/SSIS-120/v2_zh_sub_tok120/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		NewEmbyIDs:   []string{"emby-new-120"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-120/v2_zh_sub_tok120/a.strm"},
		OldCD2Path:   "/AV/2026/SSIS-120/v1_base",
		NewCD2Path:   "/AV/2026/SSIS-120/v2_zh_sub_tok120",
		NewPathToken: "tok120",
		Mode:         "confirm", Status: domain.UpgradePendingConfirm,
	})
	env.cd2.setDeleteTookEffectWithTimeout(true)

	first, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != domain.UpgradePartialFailed {
		t.Fatalf("first status = %q report=%v", first.Status, first.CleanupReport)
	}
	if got := first.CleanupReport["cd2"]; got != "unconfirmed" {
		t.Fatalf("ambiguous CD2 delete reported as %v", got)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 1 {
		t.Fatalf("CD2 deletes = %v, want the one effective request", deleted)
	}

	// A direct retry from the persisted "attempted but unknown" marker must not
	// resend the delete.
	second, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if second.Status != domain.UpgradePartialFailed {
		t.Fatalf("direct retry status = %q report=%v", second.Status, second.CleanupReport)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 1 {
		t.Fatalf("direct retry re-sent the CD2 delete: %v", deleted)
	}

	// Simulate an interruption after the attempt and run recovery, then retry.
	second.Status = domain.UpgradeCleaning
	if err := env.app.Store.UpdateUpgradeCleanup(ctx, second); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.RecoverUpgradeCleanups(ctx); err != nil {
		t.Fatal(err)
	}
	recovered, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := recovered.CleanupReport["result"]; got != "recovered_unconfirmed" {
		t.Fatalf("recovery result = %v report=%v", got, recovered.CleanupReport)
	}
	third, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if third.Status != domain.UpgradePartialFailed {
		t.Fatalf("post-recovery retry status = %q report=%v", third.Status, third.CleanupReport)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 1 {
		t.Fatalf("post-recovery retry re-sent the CD2 delete: %v", deleted)
	}

	// A bare "deleting" marker left by a crash is equally non-resendable, even
	// when Execute is called directly without running recovery first.
	third.Status = domain.UpgradeCleaning
	third.CleanupReport["cd2"] = "deleting"
	if err := env.app.Store.UpdateUpgradeCleanup(ctx, third); err != nil {
		t.Fatal(err)
	}
	fourth, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := fourth.CleanupReport["cd2"]; got != "unconfirmed" {
		t.Fatalf("deleting marker became %v", got)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 1 {
		t.Fatalf("deleting marker was resent: %v", deleted)
	}
}

// TestUpgradeExecuteDoesNotResendAmbiguousQBDelete mirrors the CloudDrive2
// timeout case for the qB torrent layer.
func TestUpgradeExecuteDoesNotResendAmbiguousQBDelete(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	qb := env.configureQB(t, true)
	code := "SSIS-121"
	movie := seedUpgradeMovie(t, env.app, code)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	oldJob, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetQBittorrent,
		SavePath: "/downloads/2026/SSIS-121/v1_base", ExternalID: "oldhash121",
		DeliveryKey: "upgrade-qb-old-121",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, oldJob.ID, domain.DeliveryPending, "oldhash121"); err != nil {
		t.Fatal(err)
	}
	newJob, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetQBittorrent,
		SavePath: "/downloads/2026/SSIS-121/v2_zh_sub_tok121", ExternalID: "newhash121",
		DeliveryKey: "upgrade-qb-new-121",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, newJob.ID, domain.DeliveryPending, "newhash121"); err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-121", 2, "/mnt/nas/SSIS-121/v2_zh_sub_tok121/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldDeliveryJobID: oldJob.ID, NewDeliveryJobID: newJob.ID,
		NewEmbyIDs:   []string{"emby-new-121"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-121/v2_zh_sub_tok121/a.strm"},
		NewCD2Path:   "/AV/2026/SSIS-121/v2_zh_sub_tok121",
		NewPathToken: "tok121",
		OldQBHash:    "oldhash121",
		Mode:         "confirm", Status: domain.UpgradePendingConfirm,
	})

	first, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != domain.UpgradePartialFailed {
		t.Fatalf("first status = %q report=%v", first.Status, first.CleanupReport)
	}
	if got := first.CleanupReport["qb"]; got != "unconfirmed" {
		t.Fatalf("ambiguous qB delete reported as %v", got)
	}
	if hashes := qb.deleteHashes(); len(hashes) != 1 || hashes[0] != "oldhash121" {
		t.Fatalf("qB deletes = %v", hashes)
	}

	if _, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID); err != nil {
		t.Fatal(err)
	}
	if hashes := qb.deleteHashes(); len(hashes) != 1 {
		t.Fatalf("direct retry re-sent the qB delete: %v", hashes)
	}

	stored, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.Status = domain.UpgradeCleaning
	if err := env.app.Store.UpdateUpgradeCleanup(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.RecoverUpgradeCleanups(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID); err != nil {
		t.Fatal(err)
	}
	if hashes := qb.deleteHashes(); len(hashes) != 1 {
		t.Fatalf("post-recovery retry re-sent the qB delete: %v", hashes)
	}
}

// TestUpgradeExecuteStopsBetweenOldEmbyDeletes removes the live new version
// after the first old Emby item is deleted. The second delete must be halted.
func TestUpgradeExecuteStopsBetweenOldEmbyDeletes(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	movie := seedUpgradeMovie(t, env.app, "SSIS-122")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-a-122", 1, "/mnt/nas/SSIS-122/v1_base/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-b-122", 1, "/mnt/nas/SSIS-122/v1_base/b.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-122", 2, "/mnt/nas/SSIS-122/v2_zh_sub_tok122/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-old-a-122", "emby-old-b-122"},
		NewEmbyIDs:   []string{"emby-new-122"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-122/v1_base/a.strm", "/mnt/nas/SSIS-122/v1_base/b.strm"},
		NewEmbyPaths: []string{"/mnt/nas/SSIS-122/v2_zh_sub_tok122/a.strm"},
		NewCD2Path:   "/AV/2026/SSIS-122/v2_zh_sub_tok122",
		NewPathToken: "tok122",
		Mode:         "confirm", Status: domain.UpgradePendingConfirm,
	})
	env.emby.setOnDelete(func() { env.emby.removeLiveItem("emby-new-122") })

	result, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != domain.UpgradePartialFailed {
		t.Fatalf("status = %q report=%v", result.Status, result.CleanupReport)
	}
	if got := result.CleanupReport["halted_layer"]; got != "Emby" {
		t.Fatalf("halted layer = %v", got)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 1 || calls[0] != "emby-old-a-122" {
		t.Fatalf("Emby deletes = %v, want only the first old item", calls)
	}
}

// TestUpgradeVerificationIgnoresSameTierResidue proves a leftover item at the
// bare v2_zh_sub folder is not accepted when the delivery landed in a folder
// carrying this upgrade's token.
func TestUpgradeVerificationIgnoresSameTierResidue(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-123"
	movie := seedUpgradeMovie(t, env.app, code)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetCloudDrive2,
		SavePath: "/AV/2026/SSIS-123/v2_zh_sub_tok123", DeliveryKey: delivery.DeliveryKey(delivery.TargetCloudDrive2, *resource),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, "infohash-123"); err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-residue-123", 2, "/mnt/nas/SSIS-123/v2_zh_sub/a.strm")
	seedUpgradeEmbyItem(t, env.app, movie, "emby-delivered-123", 2, "/mnt/nas/SSIS-123/v2_zh_sub_tok123/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-123"}, NewDeliveryJobID: job.ID,
		OldEmbyPaths: []string{"/mnt/nas/SSIS-123/v1_base/a.strm"},
		NewPathToken: "tok123",
		Mode:         "confirm", Status: domain.UpgradeWaitingEmby,
	})

	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	verified, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Status != domain.UpgradePendingConfirm || verified.VerifiedAt == nil {
		t.Fatalf("delivered suffixed path did not verify: %#v", verified)
	}
	if len(verified.NewEmbyIDs) != 1 || verified.NewEmbyIDs[0] != "emby-delivered-123" {
		t.Fatalf("verified ids = %v, want only the delivered item", verified.NewEmbyIDs)
	}
	if len(verified.NewEmbyPaths) != 1 || verified.NewEmbyPaths[0] != "/mnt/nas/SSIS-123/v2_zh_sub_tok123/a.strm" {
		t.Fatalf("verified paths = %v", verified.NewEmbyPaths)
	}
}

// TestUpgradeVerificationIgnoresGenericPathInDeliverySet puts one
// identity-bearing path and one generic path in the same cleanup. An item under
// the generic path's prefix must not be accepted.
func TestUpgradeVerificationIgnoresGenericPathInDeliverySet(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-124"
	movie := seedUpgradeMovie(t, env.app, code)
	resource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	job, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: delivery.TargetCloudDrive2,
		SavePath: "/mnt/nas/SSIS-124/legacy", DeliveryKey: delivery.DeliveryKey(delivery.TargetCloudDrive2, *resource),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, "infohash-124"); err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "emby-generic-124", 2, "/mnt/nas/SSIS-124/legacy/v2_zh_sub/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs: []string{"emby-old-124"}, NewDeliveryJobID: job.ID,
		OldEmbyPaths: []string{"/mnt/nas/SSIS-124/v1_base/a.strm"},
		NewCD2Path:   "/AV/2026/SSIS-124/v2_zh_sub_tok124",
		NewPathToken: "tok124",
		Mode:         "confirm", Status: domain.UpgradeWaitingEmby,
	})

	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	reloaded, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != domain.UpgradeWaitingEmby || reloaded.VerifiedAt != nil {
		t.Fatalf("generic path in the delivery set verified an item: #%v", reloaded)
	}
}

// TestUpgradeVerificationAcceptsLegacySuffixedDeliveryPath keeps pre-token rows
// operable when their recorded delivery folder already carries a suffix.
func TestUpgradeVerificationAcceptsLegacySuffixedDeliveryPath(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-125"
	movie := seedUpgradeMovie(t, env.app, code)
	seedUpgradeEmbyItem(t, env.app, movie, "emby-new-125", 2, "/mnt/nas/SSIS-125/v2_zh_sub_legacy1/a.strm")
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"emby-old-125"},
		OldEmbyPaths: []string{"/mnt/nas/SSIS-125/v1_base/a.strm"},
		NewCD2Path:   "/AV/2026/SSIS-125/v2_zh_sub_legacy1",
		Mode:         "confirm", Status: domain.UpgradeWaitingEmby,
	})

	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	verified, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Status != domain.UpgradePendingConfirm || verified.VerifiedAt == nil {
		t.Fatalf("legacy suffixed path did not verify: status=%q verified=%v",
			verified.Status, verified.VerifiedAt)
	}
}

// TestUpgradeStartQBRecordsDeliveryPathToken proves the real qB upgrade
// delivery writes the token into its save path and persists it on the cleanup.
func TestUpgradeStartQBRecordsDeliveryPathToken(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	qb := env.configureQB(t, false)
	code := "SSIS-126"
	movie := seedUpgradeMovie(t, env.app, code)
	oldResource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	newResource := seedUpgradeResource(t, env.app, movie, code+" 中文字幕 1080p", "103")
	sub := createUpgradeSubscription(t, env.app, code, func(sub *subscription.Subscription) {
		sub.DeliveryTarget = subscription.DeliveryQB
		sub.SavePath = "/downloads/2026/" + code
	})
	oldJob, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: oldResource.ID, TargetID: delivery.TargetQBittorrent,
		SavePath: "/downloads/2026/SSIS-126/v1_base", ExternalID: "oldhash126",
		DeliveryKey: "upgrade-qb-old-126",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, oldJob.ID, domain.DeliveryPending, "oldhash126"); err != nil {
		t.Fatal(err)
	}
	existing := &subscription.Item{
		SubscriptionID: sub.ID, ItemKey: "movie:" + movie.ID, MovieID: movie.ID,
		Code: movie.NormalizedCode, State: subscription.ItemCompleted,
		CurrentTier: 1, ResourceID: oldResource.ID, DeliveryJobID: oldJob.ID,
	}
	if err := env.app.Store.UpsertSubscriptionItem(ctx, existing); err != nil {
		t.Fatal(err)
	}
	embyScope := env.app.embyEvaluationSnapshot(ctx)
	cleanup, err := env.app.startMovieUpgrade(ctx, *sub, existing, *movie, *newResource,
		quality.Profile{Tier: quality.TierZhSub, HasZhSub: true},
		[]domain.EmbyItem{{EmbyID: "emby-old-126", VersionTier: 1,
			ConnectionFingerprint: embyScope.scope.fingerprint,
			Path:                  "/mnt/nas/SSIS-126/v1_base/a.strm"}}, embyScope)
	if err != nil {
		t.Fatal(err)
	}
	if cleanup.NewPathToken == "" {
		t.Fatalf("cleanup did not persist a qB path token: %#v", cleanup)
	}
	newJob, err := env.app.Store.DeliveryJobByID(ctx, cleanup.NewDeliveryJobID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(newJob.SavePath, "/v2_zh_sub_"+cleanup.NewPathToken) {
		t.Fatalf("qB save path = %q token=%q", newJob.SavePath, cleanup.NewPathToken)
	}
	if added := qb.addedPaths(); len(added) != 1 || added[0] != newJob.SavePath {
		t.Fatalf("qB adds = %v, want %q", added, newJob.SavePath)
	}
}

// TestUpgradeStartWithReusedDeliveryJobWaitsWithoutIdentity reuses a qB
// delivery job whose suffixed save path does not carry this upgrade's expected
// token. The cleanup must persist the expected token, but verification must
// still wait because the actual job path carries a different identity. No old
// version may be deleted while that identity is unproven.
func TestUpgradeStartWithReusedDeliveryJobWaitsWithoutIdentity(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	qb := env.configureQB(t, false)
	code := "SSIS-127"
	movie := seedUpgradeMovie(t, env.app, code)
	oldResource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	newResource := seedUpgradeResource(t, env.app, movie, code+" 中文字幕 1080p", "103")
	sub := createUpgradeSubscription(t, env.app, code, func(sub *subscription.Subscription) {
		sub.DeliveryTarget = subscription.DeliveryQB
		sub.SavePath = "/downloads/2026/" + code
	})
	// Pre-deliver the new resource into a suffixed folder from an earlier
	// delivery. ApplyTo reuses this submitted job and ignores the new suffix.
	reused, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: newResource.ID, TargetID: delivery.TargetQBittorrent,
		SavePath: "/downloads/2026/SSIS-127/v2_zh_sub_legacy9", ExternalID: "reusedhash127",
		DeliveryKey: delivery.DeliveryKey(delivery.TargetQBittorrent, *newResource),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, reused.ID, domain.DeliverySubmitted, "reusedhash127"); err != nil {
		t.Fatal(err)
	}
	oldJob, _, err := env.app.Store.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: oldResource.ID, TargetID: delivery.TargetQBittorrent,
		SavePath: "/downloads/2026/SSIS-127/v1_base", ExternalID: "oldhash127",
		DeliveryKey: "upgrade-qb-old-127",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.Store.TransitionDeliveryJob(ctx, oldJob.ID, domain.DeliveryPending, "oldhash127"); err != nil {
		t.Fatal(err)
	}
	oldItem := seedUpgradeEmbyItem(t, env.app, movie, "emby-old-127", 1, "/mnt/nas/SSIS-127/v1_base/a.strm")
	// The reused delivery path is already visible in Emby under its old suffix.
	seedUpgradeEmbyItem(t, env.app, movie, "emby-reused-127", 2, "/mnt/nas/SSIS-127/v2_zh_sub_legacy9/a.strm")
	existing := &subscription.Item{
		SubscriptionID: sub.ID, ItemKey: "movie:" + movie.ID, MovieID: movie.ID,
		Code: movie.NormalizedCode, State: subscription.ItemCompleted,
		CurrentTier: 1, ResourceID: oldResource.ID, DeliveryJobID: oldJob.ID,
	}
	if err := env.app.Store.UpsertSubscriptionItem(ctx, existing); err != nil {
		t.Fatal(err)
	}
	cleanup, err := env.app.startMovieUpgrade(ctx, *sub, existing, *movie, *newResource,
		quality.Profile{Tier: quality.TierZhSub, HasZhSub: true}, []domain.EmbyItem{*oldItem},
		env.app.embyEvaluationSnapshot(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if cleanup.NewPathToken == "" {
		t.Fatal("new cleanup did not persist the expected delivery path token")
	}
	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	pending, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pending.Status != domain.UpgradeWaitingEmby || pending.VerifiedAt != nil {
		t.Fatalf("reused job path verified without this delivery's identity: status=%q verified=%v ids=%v",
			pending.Status, pending.VerifiedAt, pending.NewEmbyIDs)
	}
	if len(pending.NewEmbyIDs) != 0 {
		t.Fatalf("reused suffix was accepted as the new version: %v", pending.NewEmbyIDs)
	}
	// A waiting row cannot be executed at all.
	if _, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID); err == nil {
		t.Fatal("waiting cleanup was executable")
	}
	// Even if an operator forces the row into an executable status, the missing
	// identity must stop the cleanup before any delete.
	pending.Status = domain.UpgradePendingConfirm
	if err := env.app.Store.UpdateUpgradeCleanup(ctx, pending); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID); err == nil ||
		!strings.Contains(err.Error(), "new version not active") {
		t.Fatalf("expected refusal while the identity is unproven, got %v", err)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("refused cleanup deleted CD2 paths: %v", deleted)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("refused cleanup deleted Emby items: %v", calls)
	}
	if hashes := qb.deleteHashes(); len(hashes) != 0 {
		t.Fatalf("refused cleanup deleted qB torrents: %v", hashes)
	}
}

func TestEffectiveCD2SaveRootMatchesServiceDefaults(t *testing.T) {
	cases := map[string]string{
		"":             "/",
		"   ":          "/",
		"/":            "/",
		"///":          "/",
		"/AV":          "/AV",
		"/AV/":         "/AV",
		"/AV/library/": "/AV/library",
	}
	for input, want := range cases {
		if got := effectiveCD2SaveRoot(input); got != want {
			t.Fatalf("effectiveCD2SaveRoot(%q) = %q, want %q", input, got, want)
		}
	}
}

// An upgrade must bind the old-version evidence with the snapshot that produced
// it. If the live connection changed between the scoped read and the upgrade
// start, starting must fail before pushing or persisting a cleanup: A's old ids
// and paths must never be rewritten as belonging to B.
func TestUpgradeStartRefusesEvidenceFromAnotherConnection(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	qb := env.configureQB(t, false)
	code := "SSIS-128"
	movie := seedUpgradeMovie(t, env.app, code)
	oldResource := seedUpgradeResource(t, env.app, movie, code+" 1080p", "")
	newResource := seedUpgradeResource(t, env.app, movie, code+" 中文字幕 1080p", "103")
	sub := createUpgradeSubscription(t, env.app, code, func(sub *subscription.Subscription) {
		sub.DeliveryTarget = subscription.DeliveryQB
		sub.SavePath = "/downloads/2026/" + code
	})
	seedUpgradeEmbyItem(t, env.app, movie, "emby-old-128", 1, "/mnt/nas/"+code+"/v1_base/a.strm")
	// Capture the evidence exactly as a subscription evaluation does: one
	// snapshot, one scoped read.
	embyScope := env.app.embyEvaluationSnapshot(ctx)
	activeEmby, err := env.app.activeEmbyItemsForMovie(ctx, movie.ID, embyScope.scope)
	if err != nil || len(activeEmby) == 0 {
		t.Fatalf("old-version evidence = %#v err=%v", activeEmby, err)
	}
	existing := &subscription.Item{
		SubscriptionID: sub.ID, ItemKey: "movie:" + movie.ID, MovieID: movie.ID,
		Code: movie.NormalizedCode, State: subscription.ItemCompleted,
		CurrentTier: 1, ResourceID: oldResource.ID,
	}
	if err := env.app.Store.UpsertSubscriptionItem(ctx, existing); err != nil {
		t.Fatal(err)
	}
	// The operator switches to connection B before the upgrade starts.
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		EmbyAPIKey: "{{SECRET_k3m9x2b7}}",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.startMovieUpgrade(ctx, *sub, existing, *movie, *newResource,
		quality.Profile{Tier: quality.TierZhSub, HasZhSub: true}, activeEmby, embyScope); err == nil {
		t.Fatal("upgrade started with old-connection evidence under a new connection")
	}
	if cleanups, err := env.app.Store.ListUpgradeCleanups(ctx, "", 100); err != nil || len(cleanups) != 0 {
		t.Fatalf("cleanup rows after refused start = %d err=%v", len(cleanups), err)
	}
	if added := qb.addedPaths(); len(added) != 0 {
		t.Fatalf("refused upgrade still pushed new versions: %v", added)
	}
	reloaded, err := env.app.Store.SubscriptionItemByKey(ctx, sub.ID, "movie:"+movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.State != subscription.ItemCompleted {
		t.Fatalf("refused upgrade changed the item state to %q", reloaded.State)
	}
}

// A cleanup snapshot is bound to the Emby connection that produced it. After an
// A→B switch, even when B reports the same item id and media paths (including a
// delivery-attributable new version), neither verification nor execution may
// touch B using A's snapshot.
func TestUpgradeCleanupNeverActsOnAnotherConnection(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-210"
	movie := seedUpgradeMovie(t, env.app, code)
	oldPath := "/mnt/nas/" + code + "/v1_base/a.strm"
	token := "tok210"
	newPath := "/mnt/nas/" + code + "/v2_zh_sub_" + token + "/a.strm"
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"shared-210"},
		OldEmbyPaths: []string{oldPath},
		NewCD2Path:   "/AV/2026/" + code + "/v2_zh_sub_" + token,
		NewPathToken: token,
		Mode:         "confirm", Status: domain.UpgradeWaitingEmby,
	})
	if cleanup.ConnectionFingerprint == "" {
		t.Fatal("new cleanup did not bind the Emby connection")
	}

	// Switch to connection B. A different key changes the connection identity
	// while the fixture still serves the same item ids and media paths.
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		EmbyAPIKey: "{{SECRET_connectionB1}}",
	}); err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "shared-210", 2, oldPath, newPath)

	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	verified, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Status != domain.UpgradePendingConfirm {
		t.Fatalf("verification under another connection status = %q", verified.Status)
	}
	if verified.CleanupReport["connection_verification"] != "needs_reverify" {
		t.Fatalf("connection verification = %#v", verified.CleanupReport["connection_verification"])
	}
	if verified.Error == "" {
		t.Fatal("connection mismatch was not surfaced to the operator")
	}
	if _, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID); err == nil {
		t.Fatal("cleanup executed against a different Emby connection")
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("cross-connection cleanup deleted Emby items: %v", calls)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("cross-connection cleanup deleted CD2 paths: %v", deleted)
	}
	stored, err := env.app.Store.EmbyItemByEmbyID(ctx, "shared-210")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != "active" || stored.ConnectionFingerprint != env.app.EmbyConnectionFingerprint() {
		t.Fatalf("connection B item was changed: %#v", stored)
	}
}

// A cleanup row created before connection binding existed can never prove which
// server its old snapshot came from. It stays visible for manual re-verification
// and is never auto-deleted, even when the current connection can see a
// qualified new version.
func TestLegacyUnattributedUpgradeCleanupIsNeverAutoDeleted(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-211"
	movie := seedUpgradeMovie(t, env.app, code)
	token := "tok211"
	cleanup := &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"legacy-old-211"},
		OldEmbyPaths: []string{"/mnt/nas/" + code + "/v1_base/a.strm"},
		NewCD2Path:   "/AV/2026/" + code + "/v2_zh_sub_" + token,
		NewPathToken: token,
		Mode:         "confirm", Status: domain.UpgradeWaitingEmby,
	}
	if err := env.app.Store.CreateUpgradeCleanup(ctx, cleanup); err != nil {
		t.Fatal(err)
	}
	seedUpgradeEmbyItem(t, env.app, movie, "legacy-new-211", 2,
		"/mnt/nas/"+code+"/v2_zh_sub_"+token+"/a.strm")

	env.app.verifyUpgradeCleanup(ctx, *cleanup)
	verified, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Status != domain.UpgradePendingConfirm {
		t.Fatalf("legacy verification status = %q", verified.Status)
	}
	if verified.CleanupReport["connection_verification"] != "unattributed_legacy" {
		t.Fatalf("legacy connection verification = %#v", verified.CleanupReport["connection_verification"])
	}
	if _, err := env.app.ExecuteUpgradeCleanup(ctx, cleanup.ID); err == nil {
		t.Fatal("legacy unattributed cleanup was executed")
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("legacy cleanup deleted Emby items: %v", calls)
	}
	if deleted := env.cd2.deletedPaths(); len(deleted) != 0 {
		t.Fatalf("legacy cleanup deleted CD2 paths: %v", deleted)
	}
}

// Recovery after a crash must not let a 404 from the wrong connection finalize
// a layer that may never have been deleted on the bound connection.
func TestUpgradeRecoveryDoesNotTrustAnotherConnections404(t *testing.T) {
	env := newUpgradeTestEnv(t)
	ctx := context.Background()
	code := "SSIS-212"
	movie := seedUpgradeMovie(t, env.app, code)
	cleanup := refusedCleanup(t, env.app, &domain.UpgradeCleanup{
		MovieID: movie.ID, Code: movie.NormalizedCode, OldTier: 1, NewTier: 2,
		OldEmbyIDs:   []string{"gone-on-b-212"},
		OldEmbyPaths: []string{"/mnt/nas/" + code + "/v1_base/a.strm"},
		Mode:         "confirm", Status: domain.UpgradeCleaning,
		CleanupReport: map[string]any{
			"emby": "deleting",
		},
	})
	// A different key is a different connection identity. B does not know the
	// old item, so a lookup against B returns 404.
	if _, err := env.app.Integrations.Update(ctx, integrations.Update{
		EmbyAPIKey: "{{SECRET_connectionB2}}",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.RecoverUpgradeCleanups(ctx); err != nil {
		t.Fatal(err)
	}
	recovered, err := env.app.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Status == domain.UpgradeCompleted {
		t.Fatalf("wrong-connection 404 finalized the cleanup: %#v", recovered)
	}
	if recovered.Status != domain.UpgradePartialFailed {
		t.Fatalf("recovered status = %q", recovered.Status)
	}
	if calls := env.emby.deleteCalls(); len(calls) != 0 {
		t.Fatalf("recovery deleted Emby items: %v", calls)
	}
}
