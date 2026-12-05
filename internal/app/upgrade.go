package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
	"mgb-light/internal/emby"
	"mgb-light/internal/fetch"
	"mgb-light/internal/integrations"
	"mgb-light/internal/proxy"
	"mgb-light/internal/quality"
	"mgb-light/internal/store"
	"mgb-light/internal/subscription"
)

// upgradeCleanupLocks serialises execution per cleanup id so a double click on
// "确认删除旧版" cannot run two deletion passes against the same snapshot.
var upgradeCleanupLocks sync.Map

func upgradeCleanupLock(id string) *sync.Mutex {
	value, _ := upgradeCleanupLocks.LoadOrStore(id, &sync.Mutex{})
	return value.(*sync.Mutex)
}

// UpgradeCleanupDefaultMode is the effective global cleanup mode.
func (a *App) UpgradeCleanupDefaultMode() string {
	if a.Integrations == nil {
		return "confirm"
	}
	return integrations.UpgradeCleanupDefaultMode(a.Integrations.Settings())
}

// resolveUpgradeCleanupMode follows the global default when the subscription
// stored "default" (or nothing), and otherwise honors the explicit choice.
func (a *App) resolveUpgradeCleanupMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "confirm", "auto", "keep":
		return strings.ToLower(strings.TrimSpace(mode))
	default:
		return a.UpgradeCleanupDefaultMode()
	}
}

// effectiveCD2SaveRoot mirrors cd2.NewService: an empty configured root becomes
// "/" there, so cleanup must validate against the same effective boundary or a
// valid delivery would be permanently blocked from cleanup.
func effectiveCD2SaveRoot(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return "/"
	}
	root = strings.TrimRight(root, "/")
	if root == "" {
		return "/"
	}
	return root
}

// startMovieUpgrade snapshots the old version, delivers the new one into an
// isolated tier folder and records a waiting_emby cleanup. The old version is
// never touched here.
func (a *App) startMovieUpgrade(ctx context.Context, sub subscription.Subscription, existing *subscription.Item, movie domain.Movie, resource domain.Resource, profile quality.Profile, activeEmby []domain.EmbyItem, evidence embyEvaluationScope) (*domain.UpgradeCleanup, error) {
	if existing == nil {
		return nil, errors.New("upgrade requires an existing subscription item")
	}
	// Bind the old-version snapshot to the exact Emby connection and library
	// scope that observed it. The snapshot must be the one that produced
	// activeEmby, never a fresh read: otherwise old evidence from connection A
	// could be persisted as belonging to B and every later check would trust
	// the wrong binding.
	scope := evidence.scope
	if !scope.configured || scope.fingerprint == "" {
		return nil, errors.New("升级清理需要已启用且可识别的 Emby 连接")
	}
	if !a.embyScopeStillCurrent(scope) {
		// The settings changed after the evidence was read. Do not push the new
		// version or persist a cleanup whose old snapshot belongs to another
		// live configuration; the next run can re-evaluate from scratch.
		return nil, errUpgradeCleanupChanged
	}
	for _, item := range activeEmby {
		if item.ConnectionFingerprint != scope.fingerprint {
			return nil, errors.New("升级旧版证据与当前 Emby 连接不一致")
		}
		if len(scope.libraryIDs) > 0 && !scope.libraryAllowed(item.LibraryID) {
			return nil, errors.New("升级旧版证据不在当前 Emby 媒体库范围内")
		}
	}
	oldTier := existing.CurrentTier
	if oldTier <= 0 {
		oldTier = maxEmbyTier(activeEmby)
	}
	cleanup := &domain.UpgradeCleanup{
		SubscriptionID:        sub.ID,
		SubscriptionItemKey:   existing.ItemKey,
		MovieID:               movie.ID,
		Code:                  movie.NormalizedCode,
		OldTier:               oldTier,
		NewTier:               int(profile.Tier),
		OldResourceID:         existing.ResourceID,
		NewResourceID:         resource.ID,
		OldDeliveryJobID:      existing.DeliveryJobID,
		OldEmbyIDs:            embyItemIDs(activeEmby),
		OldEmbyPaths:          embyItemPaths(activeEmby),
		ConnectionFingerprint: scope.fingerprint,
		LibraryIDs:            append([]string(nil), scope.libraryIDs...),
		Mode:                  strings.ToLower(strings.TrimSpace(sub.UpgradeCleanupMode)),
		Status:                domain.UpgradeWaitingEmby,
	}
	if cleanup.Mode == "" {
		cleanup.Mode = "default"
	}
	if existing.DeliveryJobID != "" {
		if job, err := a.Store.DeliveryJobByID(ctx, existing.DeliveryJobID); err == nil && job != nil {
			cleanup.OldDeliveryJobID = job.ID
			switch job.TargetID {
			case delivery.TargetCloudDrive2:
				cleanup.OldCD2Path = strings.TrimSpace(job.SavePath)
			case delivery.TargetQBittorrent:
				cleanup.OldQBHash = strings.TrimSpace(job.ExternalID)
			}
		}
	}

	// Every upgrade delivery carries a per-delivery path token. The token is
	// written into the versioned folder for both CloudDrive2 and qB and is
	// always persisted as the identity this delivery expects. Verification
	// additionally requires the actual delivery job's save path to carry it, so
	// a push-rule or reused-job delivery that ignored the suffix waits safely
	// instead of accepting an older same-tier folder. Only rows created before
	// this column existed have an empty token and use the legacy suffix
	// compatibility.
	pathToken := newUpgradePathToken()
	newJobID, target, err := a.deliverForSubscription(ctx, sub, movie, resource, "", pathToken)
	if err != nil {
		return nil, err
	}
	cleanup.NewDeliveryJobID = newJobID
	cleanup.NewPathToken = pathToken
	if newJobID != "" {
		if job, jobErr := a.Store.DeliveryJobByID(ctx, newJobID); jobErr == nil && job != nil {
			switch job.TargetID {
			case delivery.TargetCloudDrive2:
				cleanup.NewCD2Path = strings.TrimSpace(job.SavePath)
			case delivery.TargetQBittorrent:
				// The upgrade cleanup only removes an old qB torrent; the new one
				// is intentionally kept.
			}
		}
	}
	if err := a.Store.CreateUpgradeCleanup(ctx, cleanup); err != nil {
		return nil, err
	}

	existing.State = subscription.ItemUpgrading
	existing.DesiredTier = int(profile.Tier)
	existing.CurrentTier = oldTier
	existing.ResourceID = resource.ID
	existing.DeliveryJobID = newJobID
	if existing.Metadata == nil {
		existing.Metadata = map[string]any{}
	}
	existing.Metadata["upgrade_id"] = cleanup.ID
	existing.Metadata["upgrade_old_tier"] = oldTier
	existing.Metadata["upgrade_new_tier"] = int(profile.Tier)
	existing.Metadata["delivery_target"] = target
	if err := a.Store.UpsertSubscriptionItem(ctx, existing); err != nil {
		return nil, err
	}
	if sub.Notify {
		a.Notify(ctx, fmt.Sprintf("开始洗版：%s（%s → %s），待新版入 Emby 后清理旧版",
			movie.NormalizedCode, quality.TierLabel(quality.Tier(oldTier)),
			quality.TierLabel(profile.Tier)))
	}
	return cleanup, nil
}

func shortUpgradeSuffix(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "r"
	}
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:6]
}

// newUpgradePathToken returns a fresh identity for one upgrade delivery. A
// retry of the same resource must not share it: only a path minted for this
// delivery may authorise cleanup.
func newUpgradePathToken() string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return shortUpgradeSuffix(time.Now().UTC().Format(time.RFC3339Nano))
	}
	return hex.EncodeToString(buf)
}

// VerifyPendingUpgradesOnEmbyArrival checks every in-flight upgrade for the
// arrived movie. A cleanup only proceeds once the new version is demonstrably
// active in Emby.
func (a *App) VerifyPendingUpgradesOnEmbyArrival(ctx context.Context, arrivedItem *domain.EmbyItem) {
	if a == nil || a.Store == nil || arrivedItem == nil {
		return
	}
	pending, err := a.Store.PendingUpgradesForMovie(ctx, arrivedItem.MovieID, arrivedItem.Code)
	if err != nil {
		a.Logger.Warn("upgrade verification lookup failed", "error", proxy.RedactText(err.Error()))
		return
	}
	for index := range pending {
		a.verifyUpgradeCleanup(ctx, pending[index])
	}
}

func (a *App) verifyUpgradeCleanup(ctx context.Context, cleanup domain.UpgradeCleanup) {
	lock := upgradeCleanupLock(strings.TrimSpace(cleanup.ID))
	lock.Lock()
	latest, err := a.Store.UpgradeCleanupByID(ctx, cleanup.ID)
	if err != nil {
		lock.Unlock()
		a.Logger.Warn("upgrade verification could not reload cleanup",
			"upgrade_id", cleanup.ID, "error", proxy.RedactText(err.Error()))
		return
	}
	if latest.Status != domain.UpgradeWaitingEmby {
		lock.Unlock()
		return
	}
	auto := a.verifyUpgradeCleanupLocked(ctx, latest)
	lock.Unlock()
	if auto {
		if _, err := a.ExecuteUpgradeCleanup(ctx, cleanup.ID); err != nil {
			a.Logger.Warn("automatic upgrade cleanup failed", "upgrade_id", cleanup.ID, "error", proxy.RedactText(err.Error()))
		}
	}
}

// verifyUpgradeCleanupLocked evaluates and persists verification while holding
// the per-cleanup lock. It returns true when the caller should run auto cleanup
// after releasing the lock (ExecuteUpgradeCleanup takes the same lock).
func (a *App) verifyUpgradeCleanupLocked(ctx context.Context, cleanup *domain.UpgradeCleanup) bool {
	scope, scopeErr := a.upgradeCleanupScope(*cleanup)
	if scopeErr != nil {
		a.markUpgradeCleanupNeedsReverify(ctx, cleanup, scopeErr)
		return false
	}
	active, err := a.activeEmbyItemsForUpgrade(ctx, *cleanup, scope)
	if err != nil {
		a.Logger.Warn("upgrade verification could not read Emby items",
			"upgrade_id", cleanup.ID, "error", proxy.RedactText(err.Error()))
		return false
	}
	// A recorded delivery must at least have left the queue, but that fact alone
	// never proves an Emby item is the new version.
	if strings.TrimSpace(cleanup.NewDeliveryJobID) != "" &&
		!a.upgradeDeliverySubmitted(ctx, cleanup.NewDeliveryJobID) {
		return false
	}
	target := a.upgradeVersionTarget(ctx, *cleanup)
	if !target.ok {
		// Without a delivery-bound path we cannot tell the delivered version
		// from any other copy. Wait instead of guessing.
		return false
	}
	oldIDs := stringSet(cleanup.OldEmbyIDs)
	oldPaths := upgradePathSet(cleanup.OldEmbyPaths)
	newIDs := []string{}
	mergedIDs := []string{}
	newPaths := []string{}
	tierVerified := false
	for _, item := range active {
		itemNewPaths := []string{}
		for _, candidate := range embyItemVersionPaths(item) {
			if upgradePathAttributable(candidate, target, oldPaths) {
				itemNewPaths = appendUniqueString(itemNewPaths, candidate)
			}
		}
		if len(itemNewPaths) == 0 {
			// No path in this item can be attributed to this delivery. A merely
			// different Emby id (an old or leftover version) is not evidence.
			continue
		}
		if oldIDs[item.EmbyID] {
			// Emby merged the new media source into the old item. Its id must be
			// protected because deleting it would delete the new version too.
			mergedIDs = appendUniqueString(mergedIDs, item.EmbyID)
		} else {
			newIDs = appendUniqueString(newIDs, item.EmbyID)
		}
		for _, candidate := range itemNewPaths {
			newPaths = appendUniqueString(newPaths, candidate)
		}
		if item.VersionTier >= cleanup.NewTier {
			tierVerified = true
		}
	}
	if len(newIDs) == 0 && len(newPaths) == 0 {
		// The delivered version has not reached Emby yet; keep waiting rather
		// than accepting an unrelated version as the new one.
		return false
	}
	if !a.embyScopeStillCurrent(scope) {
		// The connection or scope changed while this verification read the
		// database. Do not persist evidence from a snapshot that is no longer
		// current; park the row for manual re-verification instead.
		a.markUpgradeCleanupNeedsReverify(ctx, cleanup, errUpgradeCleanupChanged)
		return false
	}

	signal := "emby_new_item_with_delivery"
	if len(newIDs) == 0 {
		signal = "emby_merged_item_with_delivery"
	}
	if tierVerified {
		signal = "emby_tier_verified"
	}

	cleanup.NewEmbyIDs = append([]string{}, newIDs...)
	cleanup.NewEmbyIDs = append(cleanup.NewEmbyIDs, mergedIDs...)
	cleanup.NewEmbyPaths = newPaths
	now := time.Now().UTC()
	cleanup.VerifiedAt = &now
	if cleanup.CleanupReport == nil {
		cleanup.CleanupReport = map[string]any{}
	}
	cleanup.CleanupReport["verify_signal"] = signal
	mode := a.resolveUpgradeCleanupMode(cleanup.Mode)
	cleanup.Mode = mode
	cleanup.CleanupReport["verify_mode"] = mode

	switch mode {
	case "keep":
		cleanup.Status = domain.UpgradeCompleted
		cleanup.CleanupReport["result"] = "skipped_keep_mode"
		if err := a.Store.UpdateUpgradeCleanup(ctx, cleanup); err != nil {
			a.Logger.Warn("upgrade keep update failed", "upgrade_id", cleanup.ID, "error", proxy.RedactText(err.Error()))
			return false
		}
		a.completeUpgradeSubscriptionItem(ctx, cleanup)
		return false
	case "auto":
		cleanup.Status = domain.UpgradePendingConfirm
		if err := a.Store.UpdateUpgradeCleanup(ctx, cleanup); err != nil {
			a.Logger.Warn("upgrade auto verification update failed", "upgrade_id", cleanup.ID, "error", proxy.RedactText(err.Error()))
			return false
		}
		return true
	default: // confirm
		cleanup.Status = domain.UpgradePendingConfirm
		if err := a.Store.UpdateUpgradeCleanup(ctx, cleanup); err != nil {
			a.Logger.Warn("upgrade confirm update failed", "upgrade_id", cleanup.ID, "error", proxy.RedactText(err.Error()))
			return false
		}
		a.markUpgradeSubscriptionItem(ctx, cleanup, subscription.ItemPendingCleanup)
		a.notifyUpgrade(ctx, *cleanup, fmt.Sprintf(
			"洗版新版已入 Emby，待确认删旧：%s（%s → %s），请在控制台「洗版队列」确认清理",
			cleanup.Code, quality.TierLabel(quality.Tier(cleanup.OldTier)),
			quality.TierLabel(quality.Tier(cleanup.NewTier))))
		return false
	}
}

func (a *App) upgradeDeliverySubmitted(ctx context.Context, jobID string) bool {
	if strings.TrimSpace(jobID) == "" {
		return false
	}
	job, err := a.Store.DeliveryJobByID(ctx, jobID)
	if err != nil || job == nil {
		return false
	}
	switch job.State {
	case domain.DeliverySubmitted, domain.DeliveryDownloading,
		domain.DeliveryCompleted, domain.DeliverySkippedDuplicate:
		return true
	default:
		return false
	}
}

// ExecuteUpgradeCleanup runs the three cleanup layers. The PostgreSQL snapshot
// is never trusted on its own: the new version is re-read from live Emby before
// any destructive step, so a stale active row cannot authorise deleting the old
// version after the new one vanished or was merged. Each destructive layer
// writes a durable "deleting" marker first; an interrupted attempt is
// reconciled against live evidence instead of being blindly re-sent.
func (a *App) ExecuteUpgradeCleanup(ctx context.Context, cleanupID string) (*domain.UpgradeCleanup, error) {
	lock := upgradeCleanupLock(strings.TrimSpace(cleanupID))
	lock.Lock()
	defer lock.Unlock()

	cleanup, err := a.Store.UpgradeCleanupByID(ctx, cleanupID)
	if err != nil {
		return nil, err
	}
	switch cleanup.Status {
	case domain.UpgradePendingConfirm, domain.UpgradePartialFailed,
		domain.UpgradeFailed, domain.UpgradeCleaning:
	default:
		return nil, fmt.Errorf("升级清理 %s 当前状态 %s 不可执行", cleanupID, cleanup.Status)
	}

	// Every verification request, live lookup and write below uses this one
	// snapshot. A cleanup whose snapshot was not bound (legacy row) or whose
	// connection/scope no longer matches is never executed; it becomes a visible
	// pending-confirm row for manual re-verification instead.
	scope, scopeErr := a.upgradeCleanupScope(*cleanup)
	if scopeErr != nil {
		a.markUpgradeCleanupNeedsReverify(ctx, cleanup, scopeErr)
		return cleanup, fmt.Errorf("refusing cleanup: %w", scopeErr)
	}

	state, safetyErr := a.upgradeNewVersionState(ctx, *cleanup, scope)
	if safetyErr != nil {
		return nil, safetyErr
	}
	if !state.Active {
		return nil, errors.New("refusing cleanup: new version not active in Emby")
	}
	// Refuse before changing any persisted state when the database still claims
	// an active new version but live Emby no longer has it.
	if _, liveErr := a.liveUpgradeNewVersionPaths(ctx, *cleanup, state, scope); liveErr != nil {
		return nil, fmt.Errorf("refusing cleanup: %w", liveErr)
	}
	// Emby can merge the new media source into an old item after verification.
	// Refresh the protection set from the live inventory before computing what
	// is deletable so a late merge is never removed.
	cleanup.NewEmbyIDs = mergeUpgradeIDs(cleanup.NewEmbyIDs, state.NewEmbyIDs, state.ProtectedIDs)
	cleanup.NewEmbyPaths = mergeUpgradeIDs(cleanup.NewEmbyPaths, state.NewEmbyPaths)

	cleanup.Status = domain.UpgradeCleaning
	cleanup.Error = ""
	if cleanup.CleanupReport == nil {
		cleanup.CleanupReport = map[string]any{}
	}
	if err := a.Store.UpdateUpgradeCleanup(ctx, cleanup); err != nil {
		return nil, err
	}
	report := cleanup.CleanupReport
	settings := a.Integrations.Settings()
	cd2Root := effectiveCD2SaveRoot(settings.CD2SaveDir)
	failed := false

	// persistProgress stores each finished layer immediately. If the request is
	// cancelled or the process dies, recovery and retries see the real partial
	// result instead of re-running dangerous deletes. A failed write aborts
	// before the next layer so no deletion can happen untracked.
	persistProgress := func() error {
		cleanup.CleanupReport = report
		return a.Store.UpdateUpgradeCleanup(context.WithoutCancel(ctx), cleanup)
	}
	// ensureLive re-reads the new version from Emby immediately before a
	// destructive step. A 404, an unverifiable item, or any lookup error stops
	// the run with a retryable status instead of trusting the database snapshot.
	ensureLive := func(layer string) ([]string, bool) {
		livePaths, liveErr := a.liveUpgradeNewVersionPaths(ctx, *cleanup, state, scope)
		if liveErr == nil {
			return livePaths, true
		}
		report["halted_layer"] = layer
		a.haltUpgradeCleanup(ctx, cleanup, report, fmt.Sprintf(
			"%s 层删除前无法在 Emby 实时确认新版仍存在：%v", layer, proxy.RedactText(liveErr.Error())))
		return nil, false
	}
	// scopeStillCurrent re-reads the live connection immediately before each
	// destructive call. A save that lands between layers must stop the run; the
	// already-captured scope is never used to write against a replacement
	// configuration.
	scopeStillCurrent := func(layer string) bool {
		live := a.embyScopeSnapshot()
		if live.configured == scope.configured &&
			live.fingerprint == scope.fingerprint &&
			sameStringSet(live.libraryIDs, scope.libraryIDs) {
			return true
		}
		report["halted_layer"] = layer
		a.haltUpgradeCleanup(ctx, cleanup, report,
			fmt.Sprintf("%s 层删除前检测到 Emby 连接或媒体库范围已变更，已中止", layer))
		return false
	}

	// Layer 1: the isolated CloudDrive2 folder of the old version.
	oldCD2 := normalizeUpgradePath(cleanup.OldCD2Path)
	switch {
	case cleanupLayerDeleted(report, "cd2"):
		// A previous partial failure may already have removed the old folder.
		// Retrying must not send a second delete for a path that is now gone.
		// Success also supersedes any error recorded by an earlier attempt.
		delete(report, "cd2_error")
	case upgradeLayerDeletionAttempted(report, "cd2"):
		// A prior execute or recovery may have sent the CloudDrive2 delete but
		// never persisted its result. CD2 has no read-only stat, so resending
		// merely because the new version is still live could delete twice.
		// Keep it for manual reconciliation instead.
		failed = true
		setUpgradeLayerResult(report, "cd2", "unconfirmed")
		report["cd2_error"] = "上一次 CloudDrive2 删除请求可能已生效但结果未确认；为避免误删不会自动重试，请人工核对"
	case oldCD2 == "":
		setUpgradeLayerResult(report, "cd2", "skipped_no_path")
	case sameUpgradePath(oldCD2, cleanup.NewCD2Path):
		setUpgradeLayerResult(report, "cd2", "skipped_same_path")
	case !delivery.IsSafeVersionedCD2Path(oldCD2, cd2Root):
		setUpgradeLayerResult(report, "cd2", "skipped_unsafe_path")
	case upgradeNewVersionInsideOldCD2(*cleanup, mergeUpgradeIDs(state.NewEmbyPaths, state.Target.paths)):
		// A merged media source lives inside the old folder. Removing the folder
		// would remove the new version too.
		setUpgradeLayerResult(report, "cd2", "skipped_merged_version")
	default:
		livePaths, liveOK := ensureLive("CloudDrive2")
		if !liveOK {
			return cleanup, nil
		}
		if upgradeNewVersionInsideOldCD2(*cleanup, mergeUpgradeIDs(state.NewEmbyPaths, state.Target.paths, livePaths)) {
			// A path may have been merged into the old folder since entry. Never
			// resend the delete in that case, even when a previous attempt was
			// interrupted after the marker was written.
			setUpgradeLayerResult(report, "cd2", "skipped_merged_version")
			break
		}
		service, serviceErr := a.CD2Service(ctx)
		if serviceErr != nil {
			failed = true
			setUpgradeLayerResult(report, "cd2", "failed")
			report["cd2_error"] = proxy.RedactText(serviceErr.Error())
			break
		}
		// Recheck the connection at the closest point before the actual delete,
		// after the client is built. The durable marker is written only once the
		// check has passed, so an abort here never looks like a sent delete.
		if !scopeStillCurrent("CloudDrive2") {
			_ = service.Close()
			return cleanup, nil
		}
		// The marker is durable before the external delete: a crash between the
		// call and the result write leaves a state recovery can reconcile.
		setUpgradeLayerResult(report, "cd2", "deleting")
		if err := persistProgress(); err != nil {
			_ = service.Close()
			return nil, fmt.Errorf("persist upgrade cleanup progress: %w", err)
		}
		deleteErr := service.DeleteFile(ctx, oldCD2)
		_ = service.Close()
		if deleteErr != nil {
			// A timeout, cancellation or server error may still mean the delete
			// took effect. Record it as an attempted-but-unknown delete so a
			// retry never resends it automatically.
			failed = true
			setUpgradeLayerResult(report, "cd2", "unconfirmed")
			report["cd2_error"] = "CloudDrive2 删除请求未返回明确结果，请人工核对（不会自动重发）：" +
				proxy.RedactText(deleteErr.Error())
		} else {
			setUpgradeLayerResult(report, "cd2", "deleted")
		}
	}
	if err := persistProgress(); err != nil {
		return nil, fmt.Errorf("persist upgrade cleanup progress: %w", err)
	}

	// Layer 2: Emby old items. An id still present in new_emby_ids means Emby
	// merged both versions under one ItemId; deleting it would kill the new
	// version, so it is skipped and left to the CloudDrive2 cleanup. Every
	// candidate is also re-read from live Emby: an id that was already removed
	// is not sent again, an item that now exposes a delivery-attributable path
	// is protected, and an item whose content cannot be proven old is left for
	// manual review instead of being deleted.
	protectedIDs := mergeUpgradeIDs(cleanup.NewEmbyIDs, state.ProtectedIDs)
	deletable := stringDifference(cleanup.OldEmbyIDs, mergeUpgradeIDs(protectedIDs, state.NewEmbyIDs))
	switch {
	case cleanupLayerDeleted(report, "emby"):
		// Keep the successful layer as-is on retry, but drop a stale error.
		delete(report, "emby_error")
	case len(cleanup.OldEmbyIDs) > 0 && len(deletable) == 0:
		setUpgradeLayerResult(report, "emby", "skipped_merged_version")
	case len(deletable) == 0:
		setUpgradeLayerResult(report, "emby", "skipped_no_ids")
	case !settings.EmbyAllowDelete:
		setUpgradeLayerResult(report, "emby", "skipped_delete_disabled")
	default:
		if _, liveOK := ensureLive("Emby"); !liveOK {
			return cleanup, nil
		}
		client := scope.client(a.Fetcher)
		setUpgradeLayerResult(report, "emby", "deleting")
		report["emby_deleting_ids"] = deletable
		if err := persistProgress(); err != nil {
			return nil, fmt.Errorf("persist upgrade cleanup progress: %w", err)
		}
		oldPaths := upgradePathSet(cleanup.OldEmbyPaths)
		deleted := []string{}
		alreadyRemoved := []string{}
		protected := []string{}
		unverified := []string{}
		layerFailed := false
		for _, oldID := range deletable {
			item, lookupErr := client.ItemByID(ctx, oldID)
			if lookupErr != nil {
				if embyItemNotFound(lookupErr) {
					// The earlier attempt removed it, or Emby no longer reports it.
					// Never send a second delete for it.
					alreadyRemoved = appendUniqueString(alreadyRemoved, oldID)
					continue
				}
				// A network or server error means the live state is unknown: stop
				// the layer instead of deleting on the stale snapshot.
				layerFailed = true
				report["emby_error"] = proxy.RedactText(lookupErr.Error())
				break
			}
			if item == nil {
				unverified = appendUniqueString(unverified, oldID)
				continue
			}
			liveItemPaths := embyLiveItemPaths(*item)
			attributable := false
			allOld := len(liveItemPaths) > 0
			for _, candidate := range liveItemPaths {
				switch {
				case upgradePathAttributable(candidate, state.Target, oldPaths):
					attributable = true
				case oldPaths[candidate]:
				default:
					allOld = false
				}
			}
			if attributable {
				// Emby merged the new version into this old item after the last
				// snapshot. Its id and files must be protected.
				protected = appendUniqueString(protected, oldID)
				continue
			}
			if !allOld {
				// The item still exists but its files do not match the recorded old
				// paths. Deleting it could remove an unknown (possibly new) version.
				unverified = appendUniqueString(unverified, oldID)
				continue
			}
			// The new version can vanish between two old-item deletes. Re-read it
			// immediately before every actual DeleteItem, not only before the
			// layer starts.
			if _, liveOK := ensureLive("Emby"); !liveOK {
				return cleanup, nil
			}
			if !scopeStillCurrent("Emby") {
				return cleanup, nil
			}
			a.RegisterEmbyDeleteExpectation(oldID)
			if err := client.DeleteItem(ctx, oldID); err != nil {
				layerFailed = true
				report["emby_error"] = proxy.RedactText(err.Error())
				break
			}
			deleted = append(deleted, oldID)
			removed, err := a.Store.MarkEmbyItemRemovedForConnection(ctx, oldID,
				scope.fingerprint, "upgrade_cleanup", time.Now().UTC())
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				layerFailed = true
				report["emby_error"] = proxy.RedactText(err.Error())
				break
			}
			if removed != nil {
				a.recordEmbyEvent(ctx, &domain.EmbyEvent{
					EmbyID: removed.EmbyID, MovieID: removed.MovieID, Code: removed.Code,
					EventType: "removed", Source: "upgrade_cleanup", Cause: "upgrade_cleanup",
					Path: removed.Path, OldTier: removed.VersionTier,
					CreatedAt: time.Now().UTC(),
				})
			}
		}
		if len(deleted) > 0 {
			report["emby_deleted"] = deleted
		}
		if len(alreadyRemoved) > 0 {
			report["emby_already_removed"] = alreadyRemoved
		}
		if len(protected) > 0 {
			report["emby_protected_ids"] = protected
		}
		if len(unverified) > 0 {
			report["emby_unverified_ids"] = unverified
		} else {
			delete(report, "emby_unverified_ids")
		}
		switch {
		case layerFailed:
			failed = true
			setUpgradeLayerResult(report, "emby", "failed")
		case len(unverified) > 0:
			failed = true
			// No delete was attempted for these items; their evidence is
			// missing. A retry re-reads them live before doing anything.
			setUpgradeLayerResult(report, "emby", "deferred_no_evidence")
			report["emby_error"] = "无法在 Emby 实时确认旧条目内容，已跳过以免误删，请人工核对"
		case len(protected) > 0 && len(deleted) == 0 && len(alreadyRemoved) == 0:
			setUpgradeLayerResult(report, "emby", "skipped_merged_version")
		default:
			setUpgradeLayerResult(report, "emby", "deleted")
		}
	}
	if err := persistProgress(); err != nil {
		return nil, fmt.Errorf("persist upgrade cleanup progress: %w", err)
	}

	// Layer 3: the old qBittorrent torrent, when the old version came from qB. The old
	// hash must differ from the new delivery and the two save paths must not
	// overlap, otherwise deleting the torrent with its files could remove the
	// new version. When that cannot be proven, no delete is sent.
	oldHash := strings.ToLower(strings.TrimSpace(cleanup.OldQBHash))
	newJob := a.upgradeDeliveryJob(ctx, cleanup.NewDeliveryJobID)
	oldJob := a.upgradeDeliveryJob(ctx, cleanup.OldDeliveryJobID)
	newHash := ""
	newQBPath := ""
	if newJob != nil {
		newHash = strings.ToLower(strings.TrimSpace(newJob.ExternalID))
		if newJob.TargetID == delivery.TargetQBittorrent {
			newQBPath = normalizeUpgradePath(newJob.SavePath)
		}
	}
	oldQBPath := ""
	if oldJob != nil && oldJob.TargetID == delivery.TargetQBittorrent {
		oldQBPath = normalizeUpgradePath(oldJob.SavePath)
	}
	sharedQBPath := newQBPath != "" && oldQBPath != "" &&
		(upgradePathWithin(newQBPath, oldQBPath) || upgradePathWithin(oldQBPath, newQBPath))
	qbResolved := false
	switch {
	case cleanupLayerDeleted(report, "qb"):
		qbResolved = true
		delete(report, "qb_error")
	case upgradeLayerDeletionAttempted(report, "qb"):
		// A prior execute or recovery may have sent the torrent delete but never
		// persisted its result. Never resend it merely because the new version
		// still exists.
		failed = true
		setUpgradeLayerResult(report, "qb", "unconfirmed")
		report["qb_error"] = "上一次种子删除请求可能已生效但结果未确认；为避免误删不会自动重试，请人工核对"
		qbResolved = true
	case oldHash == "":
		setUpgradeLayerResult(report, "qb", "skipped_no_hash")
		qbResolved = true
	case newHash != "" && newHash == oldHash:
		setUpgradeLayerResult(report, "qb", "skipped_same_hash")
		qbResolved = true
	case sharedQBPath:
		setUpgradeLayerResult(report, "qb", "skipped_shared_path")
		qbResolved = true
	}
	if !qbResolved {
		unverifiable := ""
		switch {
		case strings.TrimSpace(cleanup.NewDeliveryJobID) == "" || newJob == nil:
			unverifiable = "无法加载新版投递任务，不能确认新旧 hash 或保存目录是否重叠"
		case newJob.TargetID == delivery.TargetQBittorrent && newQBPath == "":
			unverifiable = "新版 qB 保存路径缺失，不能确认与旧种子是否共享文件"
		case newJob.TargetID == delivery.TargetQBittorrent && oldQBPath == "":
			unverifiable = "旧版 qB 保存路径缺失，不能确认与新种子是否共享文件"
		}
		if unverifiable != "" {
			failed = true
			// No delete has been attempted: the evidence needed to authorise
			// one is missing. A retry may reevaluate it, but this state never
			// authorises a DELETE on its own.
			setUpgradeLayerResult(report, "qb", "deferred_no_evidence")
			report["qb_error"] = unverifiable
		} else {
			if _, liveOK := ensureLive("qB"); !liveOK {
				return cleanup, nil
			}
			service, serviceErr := a.QBittorrentService()
			if serviceErr != nil {
				failed = true
				setUpgradeLayerResult(report, "qb", "failed")
				report["qb_error"] = proxy.RedactText(serviceErr.Error())
			} else {
				// Recheck immediately before the actual torrent delete, after the
				// client is built and before the durable "deleting" marker, so an
				// abort here is never mistaken for an attempted delete.
				if !scopeStillCurrent("qB") {
					return cleanup, nil
				}
				setUpgradeLayerResult(report, "qb", "deleting")
				if err := persistProgress(); err != nil {
					return nil, fmt.Errorf("persist upgrade cleanup progress: %w", err)
				}
				if deleteErr := service.DeleteTorrent(ctx, oldHash, true); deleteErr != nil {
					// The request may have taken effect even though the client
					// saw an error. Keep it as attempted-but-unknown so a retry
					// never deletes the torrent twice.
					failed = true
					setUpgradeLayerResult(report, "qb", "unconfirmed")
					report["qb_error"] = "种子删除请求未返回明确结果，请人工核对（不会自动重发）：" +
						proxy.RedactText(deleteErr.Error())
				} else {
					setUpgradeLayerResult(report, "qb", "deleted")
				}
			}
		}
	}
	if err := persistProgress(); err != nil {
		return nil, fmt.Errorf("persist upgrade cleanup progress: %w", err)
	}

	cleanup.CleanupReport = report
	finalCtx := context.WithoutCancel(ctx)
	now := time.Now().UTC()
	if failed {
		cleanup.Status = domain.UpgradePartialFailed
		if upgradeReportHasValue(report, "unconfirmed") || upgradeReportHasValue(report, "deferred_no_evidence") {
			cleanup.Error = "部分清理层结果无法确认或缺少删除依据，请人工核对，避免重复删除"
		} else {
			cleanup.Error = "部分清理层执行失败，请在洗版队列重试"
		}
		if err := a.Store.UpdateUpgradeCleanup(finalCtx, cleanup); err != nil {
			return nil, err
		}
		a.notifyUpgrade(finalCtx, *cleanup, fmt.Sprintf(
			"洗版清理部分失败：%s（%s → %s），请在控制台「洗版队列」重试",
			cleanup.Code, quality.TierLabel(quality.Tier(cleanup.OldTier)),
			quality.TierLabel(quality.Tier(cleanup.NewTier))))
		return cleanup, nil
	}
	cleanup.Status = domain.UpgradeCompleted
	cleanup.ExecutedAt = &now
	cleanup.Mode = a.resolveUpgradeCleanupMode(cleanup.Mode)
	if err := a.Store.UpdateUpgradeCleanup(finalCtx, cleanup); err != nil {
		return nil, err
	}
	a.completeUpgradeSubscriptionItem(finalCtx, cleanup)
	a.notifyUpgrade(finalCtx, *cleanup, fmt.Sprintf("洗版清理完成：%s（%s → %s）",
		cleanup.Code, quality.TierLabel(quality.Tier(cleanup.OldTier)),
		quality.TierLabel(quality.Tier(cleanup.NewTier))))
	return cleanup, nil
}

// setUpgradeLayerResult records a layer outcome and clears the stale error from
// a previous attempt unless the layer is still failed or unconfirmed.
func setUpgradeLayerResult(report map[string]any, layer, value string) {
	report[layer] = value
	if value != "failed" && value != "unconfirmed" {
		delete(report, layer+"_error")
	}
}

func upgradeReportHasValue(report map[string]any, value string) bool {
	for _, layer := range []string{"cd2", "emby", "qb"} {
		if current, ok := report[layer].(string); ok && current == value {
			return true
		}
	}
	return false
}

// upgradeLayerDeletionAttempted distinguishes a destructive request that was
// sent (or may have been sent) from a layer that stopped before attempting one.
// Only this state forbids an automatic retry for layers without a read-only
// reconciliation path.
func upgradeLayerDeletionAttempted(report map[string]any, layer string) bool {
	value, ok := report[layer].(string)
	return ok && (value == "deleting" || value == "unconfirmed")
}

// upgradeDeliveryJob loads a delivery job, treating a missing row as no
// evidence rather than an error so cleanup can decide conservatively.
func (a *App) upgradeDeliveryJob(ctx context.Context, jobID string) *domain.DeliveryJob {
	if strings.TrimSpace(jobID) == "" {
		return nil
	}
	job, err := a.Store.DeliveryJobByID(ctx, jobID)
	if err != nil {
		return nil
	}
	return job
}

// cleanupLayerDeleted reports whether a previous cleanup attempt completed the
// layer. Retries must treat that as durable idempotency, not as work to redo.
func cleanupLayerDeleted(report map[string]any, layer string) bool {
	value, ok := report[layer].(string)
	return ok && value == "deleted"
}

// cleanupLayerResolved also accepts the safe skip results, so recovery can tell
// a finished layer from one that never ran.
func cleanupLayerResolved(report map[string]any, layer string) bool {
	value, ok := report[layer].(string)
	if !ok {
		return false
	}
	return value == "deleted" || strings.HasPrefix(value, "skipped_")
}

// upgradeCleanupDeletionMarkers returns the layers whose durable marker shows
// an external delete may have been sent without a persisted result. "deleting"
// is written immediately before the call; "unconfirmed" means the call returned
// an ambiguous result. Both must be reconciled instead of treated as resolved.
func upgradeCleanupDeletionMarkers(cleanup domain.UpgradeCleanup) []string {
	out := []string{}
	for _, layer := range []string{"cd2", "emby", "qb"} {
		value, ok := cleanup.CleanupReport[layer].(string)
		if ok && (value == "deleting" || value == "unconfirmed") {
			out = append(out, layer)
		}
	}
	return out
}

// upgradeCleanupLayersResolved reports whether every layer that had work to do
// has a recorded terminal result. Used by recovery to finalize a row whose
// last status write was lost after all deletions had already succeeded.
func upgradeCleanupLayersResolved(cleanup domain.UpgradeCleanup) bool {
	report := cleanup.CleanupReport
	if normalizeUpgradePath(cleanup.OldCD2Path) != "" && !cleanupLayerResolved(report, "cd2") {
		return false
	}
	if len(cleanup.OldEmbyIDs) > 0 && !cleanupLayerResolved(report, "emby") {
		return false
	}
	if strings.TrimSpace(cleanup.OldQBHash) != "" && !cleanupLayerResolved(report, "qb") {
		return false
	}
	return true
}

// RecoverUpgradeCleanups repairs rows left in the cleaning state by a process
// restart or a request that was cancelled before the final status write. Layer
// results are persisted as they complete, so a row whose layers all resolved is
// finalized without deleting anything again; any other row becomes retryable.
// The per-cleanup lock plus the status reload keep recovery safe even when it
// races a live execution or another recovery pass.
func (a *App) RecoverUpgradeCleanups(ctx context.Context) (int, error) {
	if a == nil || a.Store == nil {
		return 0, nil
	}
	rows, err := a.Store.ListUpgradeCleanups(ctx, domain.UpgradeCleaning, 500)
	if err != nil {
		return 0, err
	}
	recovered := 0
	for index := range rows {
		id := rows[index].ID
		lock := upgradeCleanupLock(strings.TrimSpace(id))
		lock.Lock()
		latest, loadErr := a.Store.UpgradeCleanupByID(ctx, id)
		if loadErr != nil {
			lock.Unlock()
			a.Logger.Warn("upgrade recovery could not reload cleanup",
				"upgrade_id", id, "error", proxy.RedactText(loadErr.Error()))
			continue
		}
		if latest.Status != domain.UpgradeCleaning {
			lock.Unlock()
			continue
		}
		recoverErr := a.recoverUpgradeCleanupLocked(ctx, latest)
		lock.Unlock()
		if recoverErr != nil {
			a.Logger.Warn("upgrade recovery failed",
				"upgrade_id", id, "error", proxy.RedactText(recoverErr.Error()))
			continue
		}
		recovered++
	}
	return recovered, nil
}

func (a *App) recoverUpgradeCleanupLocked(ctx context.Context, cleanup *domain.UpgradeCleanup) error {
	finalCtx := context.WithoutCancel(ctx)
	if cleanup.CleanupReport == nil {
		cleanup.CleanupReport = map[string]any{}
	}
	// A durable "deleting" marker means the process died after the external call
	// may have run but before its result was persisted. The target may or may not
	// still exist, so the layers are not resolved: mark them unconfirmed and let
	// the retry reconcile against live evidence before any further delete.
	if markers := upgradeCleanupDeletionMarkers(*cleanup); len(markers) > 0 {
		unresolved := []string{}
		for _, layer := range markers {
			if layer == "emby" {
				// Emby is the only layer that can be reconciled read-only: a 404
				// proves the item is gone, and a delivery-attributable path proves
				// it must be protected. Resolve both without deleting anything.
				resolved, reconcileErr := a.reconcileUpgradeEmbyDeletionMarker(ctx, *cleanup, cleanup.CleanupReport)
				if reconcileErr == nil && resolved {
					delete(cleanup.CleanupReport, "emby_error")
					continue
				}
			}
			unresolved = append(unresolved, layer)
		}
		if len(unresolved) > 0 {
			cleanup.Status = domain.UpgradePartialFailed
			cleanup.Error = "清理在删除后未确认结果，已标记为待人工核对；不会自动重发删除请求"
			for _, layer := range unresolved {
				cleanup.CleanupReport[layer] = "unconfirmed"
				if layer == "emby" {
					cleanup.CleanupReport[layer+"_error"] = "删除请求已发出但结果未持久化，重试前会实时核验"
				} else {
					cleanup.CleanupReport[layer+"_error"] = "删除请求已发出但结果未确认，为避免误删不会自动重发，请人工核对"
				}
			}
			cleanup.CleanupReport["result"] = "recovered_unconfirmed"
			return a.Store.UpdateUpgradeCleanup(finalCtx, cleanup)
		}
		// Every marked layer was reconciled read-only; fall through so a row whose
		// remaining layers are resolved can still be finalized.
	}
	if upgradeCleanupLayersResolved(*cleanup) {
		now := time.Now().UTC()
		cleanup.Status = domain.UpgradeCompleted
		cleanup.ExecutedAt = &now
		cleanup.Error = ""
		cleanup.Mode = a.resolveUpgradeCleanupMode(cleanup.Mode)
		if cleanup.CleanupReport == nil {
			cleanup.CleanupReport = map[string]any{}
		}
		cleanup.CleanupReport["result"] = "recovered_completed"
		if err := a.Store.UpdateUpgradeCleanup(finalCtx, cleanup); err != nil {
			return err
		}
		a.completeUpgradeSubscriptionItem(finalCtx, cleanup)
		return nil
	}
	cleanup.Status = domain.UpgradePartialFailed
	cleanup.Error = "清理执行被中断，已恢复为可重试状态"
	if cleanup.CleanupReport == nil {
		cleanup.CleanupReport = map[string]any{}
	}
	cleanup.CleanupReport["result"] = "recovered_interrupted"
	return a.Store.UpdateUpgradeCleanup(finalCtx, cleanup)
}

// reconcileUpgradeEmbyDeletionMarker performs the read-only half of the Emby
// layer reconciliation: an id that is gone live is already removed, and an id
// that now exposes a delivery-attributable path must stay protected. It reports
// resolved only when no old id still needs a delete; an item that cannot be
// proven old leaves the layer unconfirmed for the retry to re-check.
func (a *App) reconcileUpgradeEmbyDeletionMarker(ctx context.Context, cleanup domain.UpgradeCleanup, report map[string]any) (bool, error) {
	if len(cleanup.OldEmbyIDs) == 0 {
		return true, nil
	}
	scope, scopeErr := a.upgradeCleanupScope(cleanup)
	if scopeErr != nil {
		// A 404 from a different connection proves nothing about the items this
		// cleanup deleted; leave the layer unconfirmed for manual review.
		return false, scopeErr
	}
	client := scope.client(a.Fetcher)
	state, stateErr := a.upgradeNewVersionState(ctx, cleanup, scope)
	if stateErr != nil {
		return false, stateErr
	}
	oldPaths := upgradePathSet(cleanup.OldEmbyPaths)
	deletable := stringDifference(cleanup.OldEmbyIDs,
		mergeUpgradeIDs(cleanup.NewEmbyIDs, state.NewEmbyIDs, state.ProtectedIDs))
	removed := []string{}
	protected := []string{}
	pending := []string{}
	for _, oldID := range deletable {
		item, lookupErr := client.ItemByID(ctx, oldID)
		if lookupErr != nil {
			if embyItemNotFound(lookupErr) {
				removed = appendUniqueString(removed, oldID)
				continue
			}
			return false, lookupErr
		}
		if item == nil {
			pending = appendUniqueString(pending, oldID)
			continue
		}
		liveItemPaths := embyLiveItemPaths(*item)
		attributable := false
		allOld := len(liveItemPaths) > 0
		for _, candidate := range liveItemPaths {
			switch {
			case state.Target.ok && upgradePathAttributable(candidate, state.Target, oldPaths):
				attributable = true
			case oldPaths[candidate]:
			default:
				allOld = false
			}
		}
		switch {
		case attributable:
			// A merged item exposes a new-version file: protect it.
			protected = appendUniqueString(protected, oldID)
		case allOld:
			pending = appendUniqueString(pending, oldID)
		default:
			// Neither provably old nor attributable: the retry must look again.
			pending = appendUniqueString(pending, oldID)
		}
	}
	if len(pending) > 0 {
		return false, nil
	}
	if len(removed) > 0 {
		report["emby_already_removed"] = removed
	}
	if len(protected) > 0 {
		report["emby_protected_ids"] = protected
	}
	if len(removed) > 0 {
		report["emby"] = "deleted"
	} else {
		report["emby"] = "skipped_merged_version"
	}
	return true, nil
}

// DismissUpgradeCleanup keeps both versions. A new tier is recorded only when
// it was actually verified in Emby; dismissing in waiting_emby must preserve
// the old ownership snapshot instead of claiming an unarrived version.
func (a *App) DismissUpgradeCleanup(ctx context.Context, cleanupID string) (*domain.UpgradeCleanup, error) {
	lock := upgradeCleanupLock(strings.TrimSpace(cleanupID))
	lock.Lock()
	defer lock.Unlock()

	cleanup, err := a.Store.UpgradeCleanupByID(ctx, cleanupID)
	if err != nil {
		return nil, err
	}
	if cleanup.Status == domain.UpgradeCompleted || cleanup.Status == domain.UpgradeDismissed {
		return cleanup, nil
	}
	switch cleanup.Status {
	case domain.UpgradeWaitingEmby, domain.UpgradePendingConfirm,
		domain.UpgradePartialFailed, domain.UpgradeFailed:
	default:
		return nil, fmt.Errorf("升级清理 %s 当前状态 %s 不可保留", cleanupID, cleanup.Status)
	}
	cleanup.Status = domain.UpgradeDismissed
	if cleanup.CleanupReport == nil {
		cleanup.CleanupReport = map[string]any{}
	}
	cleanup.CleanupReport["result"] = "dismissed_keep_both"
	if err := a.Store.UpdateUpgradeCleanup(ctx, cleanup); err != nil {
		return nil, err
	}
	a.dismissUpgradeSubscriptionItem(ctx, cleanup)
	return cleanup, nil
}

var (
	errUpgradeCleanupUnattributed = errors.New("该历史升级清理记录未绑定 Emby 连接")
	errUpgradeCleanupUnavailable  = errors.New("当前 Emby 连接不可用")
	errUpgradeCleanupChanged      = errors.New("当前 Emby 连接已变更")
	errUpgradeCleanupScopeChanged = errors.New("当前 Emby 媒体库范围已变更")
)

// upgradeCleanupScope returns the live scope only when it is exactly the
// connection and library scope bound to the cleanup. An empty fingerprint is a
// legacy row and can never prove which server its old-version snapshot came
// from; a mismatch means the old ids/paths may describe another server.
func (a *App) upgradeCleanupScope(cleanup domain.UpgradeCleanup) (embyScopeSnapshot, error) {
	if strings.TrimSpace(cleanup.ConnectionFingerprint) == "" {
		return embyScopeSnapshot{}, errUpgradeCleanupUnattributed
	}
	live := a.embyScopeSnapshot()
	if !live.configured || live.fingerprint == "" {
		return embyScopeSnapshot{}, errUpgradeCleanupUnavailable
	}
	if live.fingerprint != cleanup.ConnectionFingerprint {
		return embyScopeSnapshot{}, errUpgradeCleanupChanged
	}
	if !sameStringSet(live.libraryIDs, cleanup.LibraryIDs) {
		return embyScopeSnapshot{}, errUpgradeCleanupScopeChanged
	}
	return live, nil
}

// markUpgradeCleanupNeedsReverify parks an unverifiable cleanup in a visible
// pending-confirm state with the reason. It never deletes anything, so a human
// can re-check the connection/scope and dismiss or execute it later.
func (a *App) markUpgradeCleanupNeedsReverify(ctx context.Context, cleanup *domain.UpgradeCleanup, cause error) {
	finalCtx := context.WithoutCancel(ctx)
	if cleanup.CleanupReport == nil {
		cleanup.CleanupReport = map[string]any{}
	}
	status := "needs_reverify"
	if errors.Is(cause, errUpgradeCleanupUnattributed) {
		status = "unattributed_legacy"
	}
	cleanup.CleanupReport["connection_verification"] = status
	cleanup.CleanupReport["connection_error"] = proxy.RedactText(cause.Error())
	cleanup.CleanupReport["result"] = "needs_reverify"
	cleanup.Status = domain.UpgradePendingConfirm
	cleanup.Error = "未执行清理：" + proxy.RedactText(cause.Error()) + "；请重新核验当前 Emby 连接与媒体库范围后再确认"
	if err := a.Store.UpdateUpgradeCleanup(finalCtx, cleanup); err != nil {
		a.Logger.Warn("upgrade reverify marker failed", "upgrade_id", cleanup.ID,
			"error", proxy.RedactText(err.Error()))
	}
}

func (a *App) activeEmbyItemsForUpgrade(ctx context.Context, cleanup domain.UpgradeCleanup, scope embyScopeSnapshot) ([]domain.EmbyItem, error) {
	// Only evidence observed by the bound connection inside the bound scope may
	// authorize a cleanup. The scope the caller captured is used for every read
	// in this decision, never a fresh settings read.
	if strings.TrimSpace(cleanup.ConnectionFingerprint) == "" ||
		scope.fingerprint != cleanup.ConnectionFingerprint {
		return nil, errUpgradeCleanupUnattributed
	}
	if cleanup.MovieID != "" {
		return a.Store.EmbyItemsForMovieInScope(ctx, cleanup.MovieID,
			cleanup.ConnectionFingerprint, cleanup.LibraryIDs)
	}
	code := strings.TrimSpace(cleanup.Code)
	if code == "" {
		return nil, nil
	}
	items, err := a.Store.ListEmbyItemsInScope(ctx, cleanup.ConnectionFingerprint, cleanup.LibraryIDs, 1000)
	if err != nil {
		return nil, err
	}
	out := []domain.EmbyItem{}
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.Code), code) {
			out = append(out, item)
		}
	}
	return out, nil
}

// upgradeNewVersionState is the pre-delete hard guard. It re-derives which
// active Emby items belong to this cleanup's delivery, so a new version that
// disappeared cannot be replaced by an unrelated version with a different id.
// It also returns the old item ids that now carry the new version, which must
// never be deleted.
type upgradeNewVersionState struct {
	Active       bool
	NewEmbyIDs   []string
	NewEmbyPaths []string
	ProtectedIDs []string
	Target       upgradeVersionTarget
}

func (a *App) upgradeNewVersionState(ctx context.Context, cleanup domain.UpgradeCleanup, scope embyScopeSnapshot) (upgradeNewVersionState, error) {
	active, err := a.activeEmbyItemsForUpgrade(ctx, cleanup, scope)
	if err != nil {
		return upgradeNewVersionState{}, err
	}
	target := a.upgradeVersionTarget(ctx, cleanup)
	state := upgradeNewVersionState{Target: target}
	if !target.ok {
		// No delivery-bound evidence was recorded. Stored new ids/paths from an
		// older verification are not trusted on their own: wait for evidence
		// rather than risk deleting the old version on a guess.
		return state, nil
	}
	oldIDs := stringSet(cleanup.OldEmbyIDs)
	oldPaths := upgradePathSet(cleanup.OldEmbyPaths)
	for _, item := range active {
		itemNewPaths := []string{}
		for _, candidate := range embyItemVersionPaths(item) {
			if upgradePathAttributable(candidate, target, oldPaths) {
				itemNewPaths = appendUniqueString(itemNewPaths, candidate)
			}
		}
		if len(itemNewPaths) == 0 {
			continue
		}
		if oldIDs[item.EmbyID] {
			state.ProtectedIDs = appendUniqueString(state.ProtectedIDs, item.EmbyID)
		} else {
			state.NewEmbyIDs = appendUniqueString(state.NewEmbyIDs, item.EmbyID)
		}
		for _, candidate := range itemNewPaths {
			state.NewEmbyPaths = appendUniqueString(state.NewEmbyPaths, candidate)
		}
	}
	state.Active = len(state.NewEmbyIDs) > 0 || len(state.ProtectedIDs) > 0
	return state, nil
}

// mergeUpgradeIDs appends only values not already present across all groups.
func mergeUpgradeIDs(groups ...[]string) []string {
	out := []string{}
	for _, values := range groups {
		for _, value := range values {
			out = appendUniqueString(out, value)
		}
	}
	return out
}

var errUpgradeNewVersionNotLive = errors.New("new version is not present in live Emby")

// liveUpgradeNewVersionPaths re-reads every known candidate directly from Emby
// before a destructive step, including the old item ids because Emby may have
// merged the new media source into one of them. A 404, a moved item, or any
// lookup error means the new version cannot be proven live; the PostgreSQL
// snapshot is never accepted as a substitute.
func (a *App) liveUpgradeNewVersionPaths(ctx context.Context, cleanup domain.UpgradeCleanup, state upgradeNewVersionState, scope embyScopeSnapshot) ([]string, error) {
	if !state.Target.ok {
		return nil, fmt.Errorf("cannot confirm the new version in live Emby: %w", errUpgradeNewVersionNotLive)
	}
	candidates := mergeUpgradeIDs(state.NewEmbyIDs, state.ProtectedIDs, cleanup.OldEmbyIDs)
	if len(candidates) == 0 {
		return nil, errUpgradeNewVersionNotLive
	}
	if !scope.configured || scope.fingerprint == "" || scope.fingerprint != cleanup.ConnectionFingerprint {
		return nil, fmt.Errorf("cannot confirm the new version in live Emby: %w", errUpgradeCleanupUnattributed)
	}
	client := scope.client(a.Fetcher)
	oldPaths := upgradePathSet(cleanup.OldEmbyPaths)
	livePaths := []string{}
	for _, id := range candidates {
		item, lookupErr := client.ItemByID(ctx, id)
		if lookupErr != nil {
			if embyItemNotFound(lookupErr) {
				continue
			}
			return nil, fmt.Errorf("cannot confirm the new version in live Emby: %w", lookupErr)
		}
		if item == nil {
			continue
		}
		for _, candidate := range embyLiveItemPaths(*item) {
			if upgradePathAttributable(candidate, state.Target, oldPaths) {
				livePaths = appendUniqueString(livePaths, candidate)
			}
		}
	}
	if len(livePaths) == 0 {
		return nil, errUpgradeNewVersionNotLive
	}
	return livePaths, nil
}

func embyItemNotFound(err error) bool {
	var fetchErr *fetch.Error
	return errors.As(err, &fetchErr) && fetchErr.Status == http.StatusNotFound
}

func embyLiveItemPaths(item emby.Item) []string {
	out := []string{}
	if candidate := normalizeUpgradePath(item.Path); candidate != "" {
		out = appendUniqueString(out, candidate)
	}
	for _, source := range item.MediaSources {
		if candidate := normalizeUpgradePath(source.Path); candidate != "" {
			out = appendUniqueString(out, candidate)
		}
	}
	return out
}

// haltUpgradeCleanup records a mid-run stop as a retryable partial failure,
// preserving the layer results that were already persisted.
func (a *App) haltUpgradeCleanup(ctx context.Context, cleanup *domain.UpgradeCleanup, report map[string]any, reason string) *domain.UpgradeCleanup {
	finalCtx := context.WithoutCancel(ctx)
	cleanup.Status = domain.UpgradePartialFailed
	cleanup.Error = reason
	cleanup.CleanupReport = report
	report["result"] = "halted"
	if err := a.Store.UpdateUpgradeCleanup(finalCtx, cleanup); err != nil {
		a.Logger.Warn("upgrade halt update failed", "upgrade_id", cleanup.ID,
			"error", proxy.RedactText(err.Error()))
	}
	a.notifyUpgrade(finalCtx, *cleanup, fmt.Sprintf("洗版清理已中止：%s（%s）", cleanup.Code, reason))
	return cleanup
}

// normalizeUpgradePath converts a recorded Emby/CD2 path into a clean absolute
// form. Anything that cannot be a path is ignored rather than guessed at.
func normalizeUpgradePath(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, `\`, "/"))
	if value == "" || !strings.HasPrefix(value, "/") {
		return ""
	}
	cleaned := path.Clean(value)
	if cleaned == "/" || cleaned == "." {
		return ""
	}
	return cleaned
}

func upgradePathSet(values []string) map[string]bool {
	out := map[string]bool{}
	for _, value := range values {
		if normalized := normalizeUpgradePath(value); normalized != "" {
			out[normalized] = true
		}
	}
	return out
}

func sameUpgradePath(left, right string) bool {
	normalizedLeft := normalizeUpgradePath(left)
	return normalizedLeft != "" && normalizedLeft == normalizeUpgradePath(right)
}

// upgradePathWithin reports whether candidate is parent or a descendant of
// parent, using path-boundary matching so /a/b never matches /a/bc.
func upgradePathWithin(candidate, parent string) bool {
	value := normalizeUpgradePath(candidate)
	prefix := normalizeUpgradePath(parent)
	if value == "" || prefix == "" {
		return false
	}
	return value == prefix || strings.HasPrefix(value, prefix+"/")
}

// upgradeVersionTarget is the delivery destination that makes an Emby item
// attributable to this specific upgrade. Emby may see a path-mapped local root,
// so a contiguous suffix anchored on the movie code and an identity-bearing
// version folder is matched.
//
// Only destinations whose version folder carries this delivery's identity are
// used: the recorded NewPathToken when present, or a suffixed version folder
// for legacy rows. A bare tier folder (for example "v2_zh_sub") is never
// evidence, and a generic path in the same delivery set never contributes a
// prefix match. A cleanup with no identity-bearing destination has no target at
// all, so verification waits and the old version is kept.
type upgradeVersionTarget struct {
	paths    []string
	suffixes [][]string
	ok       bool
}

func (a *App) upgradeVersionTarget(ctx context.Context, cleanup domain.UpgradeCleanup) upgradeVersionTarget {
	target := upgradeVersionTarget{}
	deliveryPaths := []string{}
	if normalized := normalizeUpgradePath(cleanup.NewCD2Path); normalized != "" {
		deliveryPaths = appendUniqueString(deliveryPaths, normalized)
	}
	if strings.TrimSpace(cleanup.NewDeliveryJobID) != "" {
		if job, err := a.Store.DeliveryJobByID(ctx, cleanup.NewDeliveryJobID); err == nil && job != nil {
			if normalized := normalizeUpgradePath(job.SavePath); normalized != "" {
				deliveryPaths = appendUniqueString(deliveryPaths, normalized)
			}
		}
	}
	token := strings.ToLower(strings.TrimSpace(cleanup.NewPathToken))
	code := strings.TrimSpace(cleanup.Code)
	for _, deliveryPath := range deliveryPaths {
		suffix, ok := upgradeIdentitySuffix(deliveryPath, code, cleanup.NewTier, token)
		if !ok {
			// This destination either lacks a delivery identity or cannot be
			// anchored on the movie code. It must not broaden matching for the
			// identity-bearing destinations that remain.
			continue
		}
		target.paths = appendUniqueString(target.paths, deliveryPath)
		target.suffixes = append(target.suffixes, suffix)
	}
	target.ok = len(target.paths) > 0 && len(target.suffixes) > 0
	return target
}

// upgradeIdentitySuffix validates that deliveryPath ends in an identity-bearing
// version folder and returns the contiguous movie-code-anchored suffix used for
// path-mapped Emby comparisons. When token is set it must match the folder
// suffix exactly; without a token (legacy row) any non-empty suffix is accepted
// because the suffixed folder itself is the delivery identity.
func upgradeIdentitySuffix(deliveryPath, code string, tier int, token string) ([]string, bool) {
	normalized := normalizeUpgradePath(deliveryPath)
	if normalized == "" || strings.TrimSpace(code) == "" {
		return nil, false
	}
	components := strings.Split(strings.Trim(normalized, "/"), "/")
	if len(components) == 0 || !upgradeVersionFolderCarriesIdentity(components[len(components)-1], tier, token) {
		return nil, false
	}
	for index := len(components) - 1; index >= 0; index-- {
		if strings.EqualFold(components[index], code) {
			return append([]string{}, components[index:]...), true
		}
	}
	return nil, false
}

func upgradeVersionFolderCarriesIdentity(component string, tier int, token string) bool {
	base := strings.ToLower(delivery.TierFolderSegment(tier))
	value := strings.ToLower(strings.TrimSpace(component))
	if !strings.HasPrefix(value, base+"_") {
		return false
	}
	suffix := strings.TrimPrefix(value, base+"_")
	if suffix == "" {
		return false
	}
	if token != "" {
		return suffix == token
	}
	return true
}

func upgradeVersionFolderMatches(component, tierSegment string) bool {
	if component == "" || tierSegment == "" {
		return false
	}
	return component == tierSegment || strings.HasPrefix(component, tierSegment+"_")
}

// upgradePathAttributable reports whether candidate belongs to the destination
// of this cleanup's delivery. exclude holds paths already known to be old.
func upgradePathAttributable(candidate string, target upgradeVersionTarget, exclude map[string]bool) bool {
	if !target.ok {
		return false
	}
	normalized := normalizeUpgradePath(candidate)
	if normalized == "" || exclude[normalized] {
		return false
	}
	for _, prefix := range target.paths {
		if normalized == prefix || strings.HasPrefix(normalized, prefix+"/") {
			return true
		}
	}
	components := strings.Split(strings.Trim(normalized, "/"), "/")
	for _, suffix := range target.suffixes {
		if len(suffix) == 0 || len(components) < len(suffix) {
			continue
		}
		for start := 0; start+len(suffix) <= len(components); start++ {
			matched := true
			for offset := range suffix {
				if !strings.EqualFold(components[start+offset], suffix[offset]) {
					matched = false
					break
				}
			}
			if matched {
				return true
			}
		}
	}
	return false
}

// upgradeNewVersionInsideOldCD2 reports whether deleting the old CloudDrive2
// folder would also remove media that belongs to the new version. newPaths is
// the union of the recorded new paths, the delivery destination and the live
// Emby paths checked immediately before the delete.
func upgradeNewVersionInsideOldCD2(cleanup domain.UpgradeCleanup, newPaths []string) bool {
	if upgradePathWithin(cleanup.NewCD2Path, cleanup.OldCD2Path) {
		return true
	}
	oldPath := normalizeUpgradePath(cleanup.OldCD2Path)
	if oldPath == "" {
		return false
	}
	for _, candidate := range newPaths {
		if upgradePathWithin(candidate, oldPath) {
			return true
		}
	}
	// A local Emby mount can hide the shared folder behind a different root.
	// When the old path is a versioned tier directory (including a suffixed
	// same-tier folder), any live new-version file inside a folder with the same
	// name is a merged source in that directory.
	oldSegment := path.Base(oldPath)
	if oldSegment == "" || !upgradeVersionFolderMatches(oldSegment, delivery.TierFolderSegment(cleanup.OldTier)) {
		return false
	}
	for _, candidate := range newPaths {
		for _, component := range strings.Split(normalizeUpgradePath(candidate), "/") {
			if component == oldSegment {
				return true
			}
		}
	}
	return false
}

// embyItemVersionPaths returns every path an active Emby item exposes, whether
// as its main path or as an additional media source.
func embyItemVersionPaths(item domain.EmbyItem) []string {
	out := []string{}
	if candidate := normalizeUpgradePath(item.Path); candidate != "" {
		out = appendUniqueString(out, candidate)
	}
	for _, source := range item.MediaSources {
		if candidate := normalizeUpgradePath(source.Path); candidate != "" {
			out = appendUniqueString(out, candidate)
		}
	}
	return out
}

func (a *App) markUpgradeSubscriptionItem(ctx context.Context, cleanup *domain.UpgradeCleanup, state string) {
	if cleanup.SubscriptionID == "" || cleanup.SubscriptionItemKey == "" {
		return
	}
	item, err := a.Store.SubscriptionItemByKey(ctx, cleanup.SubscriptionID, cleanup.SubscriptionItemKey)
	if err != nil {
		return
	}
	item.State = state
	item.DesiredTier = cleanup.NewTier
	if item.Metadata == nil {
		item.Metadata = map[string]any{}
	}
	item.Metadata["upgrade_id"] = cleanup.ID
	if err := a.Store.UpsertSubscriptionItem(ctx, item); err != nil {
		a.Logger.Warn("upgrade subscription item update failed",
			"upgrade_id", cleanup.ID, "error", proxy.RedactText(err.Error()))
	}
}

func (a *App) completeUpgradeSubscriptionItem(ctx context.Context, cleanup *domain.UpgradeCleanup) {
	if cleanup.SubscriptionID == "" || cleanup.SubscriptionItemKey == "" {
		return
	}
	item, err := a.Store.SubscriptionItemByKey(ctx, cleanup.SubscriptionID, cleanup.SubscriptionItemKey)
	if err != nil {
		return
	}
	item.State = subscription.ItemCompleted
	item.CurrentTier = cleanup.NewTier
	item.DesiredTier = cleanup.NewTier
	if len(cleanup.NewEmbyIDs) > 0 {
		item.EmbyItemIDs = append([]string{}, cleanup.NewEmbyIDs...)
	}
	if cleanup.NewDeliveryJobID != "" {
		item.DeliveryJobID = cleanup.NewDeliveryJobID
	}
	if item.Metadata == nil {
		item.Metadata = map[string]any{}
	}
	item.Metadata["upgrade_id"] = cleanup.ID
	item.Metadata["upgrade_completed_at"] = time.Now().UTC().Format(time.RFC3339)
	if err := a.Store.UpsertSubscriptionItem(ctx, item); err != nil {
		a.Logger.Warn("upgrade subscription item completion failed",
			"upgrade_id", cleanup.ID, "error", proxy.RedactText(err.Error()))
	}
}

func (a *App) dismissUpgradeSubscriptionItem(ctx context.Context, cleanup *domain.UpgradeCleanup) {
	if cleanup.SubscriptionID == "" || cleanup.SubscriptionItemKey == "" {
		return
	}
	item, err := a.Store.SubscriptionItemByKey(ctx, cleanup.SubscriptionID, cleanup.SubscriptionItemKey)
	if err != nil {
		return
	}
	verified := cleanup.VerifiedAt != nil
	targetTier := cleanup.OldTier
	if verified {
		targetTier = cleanup.NewTier
		if cleanup.OldTier > targetTier {
			targetTier = cleanup.OldTier
		}
		if item.CurrentTier > targetTier {
			targetTier = item.CurrentTier
		}
		if cleanup.NewDeliveryJobID != "" {
			item.DeliveryJobID = cleanup.NewDeliveryJobID
		}
		if len(cleanup.NewEmbyIDs) > 0 {
			item.EmbyItemIDs = append([]string{}, cleanup.NewEmbyIDs...)
		}
	} else {
		if targetTier <= 0 {
			targetTier = item.CurrentTier
		}
		item.DeliveryJobID = cleanup.OldDeliveryJobID
		item.EmbyItemIDs = append([]string{}, cleanup.OldEmbyIDs...)
	}
	item.State = subscription.ItemCompleted
	item.CurrentTier = targetTier
	item.DesiredTier = targetTier
	if item.Metadata == nil {
		item.Metadata = map[string]any{}
	}
	item.Metadata["upgrade_id"] = cleanup.ID
	item.Metadata["upgrade_dismissed_at"] = time.Now().UTC().Format(time.RFC3339)
	item.Metadata["upgrade_verified"] = verified
	if err := a.Store.UpsertSubscriptionItem(ctx, item); err != nil {
		a.Logger.Warn("upgrade subscription item dismissal failed",
			"upgrade_id", cleanup.ID, "error", proxy.RedactText(err.Error()))
	}
}

func (a *App) notifyUpgrade(ctx context.Context, cleanup domain.UpgradeCleanup, text string) {
	if cleanup.SubscriptionID == "" {
		return
	}
	sub, err := a.Store.SubscriptionByID(ctx, cleanup.SubscriptionID)
	if err != nil || sub == nil || !sub.Notify {
		return
	}
	a.Notify(ctx, text)
}

func embyItemPaths(items []domain.EmbyItem) []string {
	out := []string{}
	for _, item := range items {
		if path := strings.TrimSpace(item.Path); path != "" {
			out = appendUniqueString(out, path)
		}
		for _, source := range item.MediaSources {
			if path := strings.TrimSpace(source.Path); path != "" {
				out = appendUniqueString(out, path)
			}
		}
	}
	return out
}

func stringSet(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out[value] = true
		}
	}
	return out
}

func stringDifference(values, exclude []string) []string {
	excluded := stringSet(exclude)
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || excluded[value] {
			continue
		}
		out = appendUniqueString(out, value)
	}
	return out
}
