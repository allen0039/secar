package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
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
func (a *App) startMovieUpgrade(ctx context.Context, sub subscription.Subscription, existing *subscription.Item, movie domain.Movie, resource domain.Resource, profile quality.Profile, activeEmby []domain.EmbyItem) (*domain.UpgradeCleanup, error) {
	if existing == nil {
		return nil, errors.New("upgrade requires an existing subscription item")
	}
	oldTier := existing.CurrentTier
	if oldTier <= 0 {
		oldTier = maxEmbyTier(activeEmby)
	}
	cleanup := &domain.UpgradeCleanup{
		SubscriptionID:      sub.ID,
		SubscriptionItemKey: existing.ItemKey,
		MovieID:             movie.ID,
		Code:                movie.NormalizedCode,
		OldTier:             oldTier,
		NewTier:             int(profile.Tier),
		OldResourceID:       existing.ResourceID,
		NewResourceID:       resource.ID,
		OldDeliveryJobID:    existing.DeliveryJobID,
		OldEmbyIDs:          embyItemIDs(activeEmby),
		OldEmbyPaths:        embyItemPaths(activeEmby),
		Mode:                strings.ToLower(strings.TrimSpace(sub.UpgradeCleanupMode)),
		Status:              domain.UpgradeWaitingEmby,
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

	// Two deliveries of the same tier would otherwise resolve to the same
	// folder. Add a short suffix so the new path can never equal the old one.
	suffix := ""
	if cleanup.OldCD2Path != "" {
		base := strings.TrimSpace(sub.SavePath)
		if base == "" {
			settings := a.Integrations.Settings()
			if resolved, err := delivery.RemotePath(strings.TrimSpace(settings.CD2SaveDir), movie.ReleaseDate, movie.NormalizedCode); err == nil {
				base = resolved
			}
		}
		if base != "" {
			if prospective, err := delivery.VersionedCD2Path(base, int(profile.Tier), ""); err == nil && prospective == cleanup.OldCD2Path {
				suffix = shortUpgradeSuffix(resource.ID)
			}
		}
	}

	newJobID, target, err := a.deliverForSubscription(ctx, sub, movie, resource, "", suffix)
	if err != nil {
		return nil, err
	}
	cleanup.NewDeliveryJobID = newJobID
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
	active, err := a.activeEmbyItemsForUpgrade(ctx, *cleanup)
	if err != nil {
		a.Logger.Warn("upgrade verification could not read Emby items",
			"upgrade_id", cleanup.ID, "error", proxy.RedactText(err.Error()))
		return false
	}
	oldIDs := stringSet(cleanup.OldEmbyIDs)
	oldPaths := stringSet(cleanup.OldEmbyPaths)
	newIDs := []string{}
	mergedIDs := []string{}
	newPaths := []string{}
	tierVerified := false
	for _, item := range active {
		merged := false
		for _, source := range item.MediaSources {
			candidate := strings.TrimSpace(source.Path)
			if candidate == "" {
				continue
			}
			if _, isOld := oldIDs[item.EmbyID]; isOld {
				if !oldPaths[candidate] {
					merged = true
					newPaths = appendUniqueString(newPaths, candidate)
				}
				continue
			}
			newPaths = appendUniqueString(newPaths, candidate)
		}
		if item.Path != "" {
			if _, isOld := oldIDs[item.EmbyID]; !isOld {
				newPaths = appendUniqueString(newPaths, item.Path)
			} else if !oldPaths[item.Path] {
				merged = true
				newPaths = appendUniqueString(newPaths, item.Path)
			}
		}
		if _, isOld := oldIDs[item.EmbyID]; !isOld {
			newIDs = appendUniqueString(newIDs, item.EmbyID)
		} else if merged {
			mergedIDs = appendUniqueString(mergedIDs, item.EmbyID)
		}
		if (merged || !oldIDs[item.EmbyID]) && item.VersionTier >= cleanup.NewTier {
			tierVerified = true
		}
	}
	if len(newIDs) == 0 && len(newPaths) == 0 {
		// The new version has not reached Emby yet; keep waiting.
		return false
	}
	// A non-empty job id is the proof that this upgrade actually submitted a
	// delivery. Without it, an unrelated low-tier/leftover item must not satisfy
	// verification merely because it has a different Emby id.
	if !tierVerified && cleanup.NewDeliveryJobID != "" &&
		!a.upgradeDeliverySubmitted(ctx, cleanup.NewDeliveryJobID) {
		return false
	}

	signal := ""
	switch {
	case tierVerified:
		signal = "emby_tier_verified"
	case len(newIDs) > 0:
		signal = "emby_new_item_with_delivery"
	case len(newPaths) > 0:
		signal = "emby_new_item_with_delivery"
	default:
		return false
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
	case domain.DeliverySubmitted, domain.DeliveryCompleted:
		return true
	default:
		return false
	}
}

// ExecuteUpgradeCleanup runs the three cleanup layers. It refuses to delete
// anything unless the new version is still active in Emby.
func (a *App) ExecuteUpgradeCleanup(ctx context.Context, cleanupID string) (*domain.UpgradeCleanup, error) {
	lock := upgradeCleanupLock(strings.TrimSpace(cleanupID))
	lock.Lock()
	defer lock.Unlock()

	cleanup, err := a.Store.UpgradeCleanupByID(ctx, cleanupID)
	if err != nil {
		return nil, err
	}
	switch cleanup.Status {
	case domain.UpgradePendingConfirm, domain.UpgradePartialFailed, domain.UpgradeFailed:
	default:
		return nil, fmt.Errorf("升级清理 %s 当前状态 %s 不可执行", cleanupID, cleanup.Status)
	}

	active, safetyErr := a.upgradeNewVersionActive(ctx, *cleanup)
	if safetyErr != nil {
		return nil, safetyErr
	}
	if !active {
		return nil, errors.New("refusing cleanup: new version not active in Emby")
	}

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

	// Layer 1: the isolated CloudDrive2 folder of the old version.
	switch {
	case cleanupLayerDeleted(report, "cd2"):
		// A previous partial failure may already have removed the old folder.
		// Retrying must not send a second delete for a path that is now gone.
	case strings.TrimSpace(cleanup.OldCD2Path) == "":
		report["cd2"] = "skipped_no_path"
	case cleanup.OldCD2Path == cleanup.NewCD2Path:
		report["cd2"] = "skipped_same_path"
	case !delivery.IsSafeVersionedCD2Path(cleanup.OldCD2Path, cd2Root):
		report["cd2"] = "skipped_unsafe_path"
	default:
		service, serviceErr := a.CD2Service(ctx)
		if serviceErr != nil {
			failed = true
			report["cd2"] = "failed"
			report["cd2_error"] = proxy.RedactText(serviceErr.Error())
			break
		}
		deleteErr := service.DeleteFile(ctx, cleanup.OldCD2Path)
		_ = service.Close()
		if deleteErr != nil {
			failed = true
			report["cd2"] = "failed"
			report["cd2_error"] = proxy.RedactText(deleteErr.Error())
		} else {
			report["cd2"] = "deleted"
		}
	}
	// A retry may resolve a layer that failed on a previous attempt; never keep
	// the stale error alongside a successful (or safely skipped) result.
	if report["cd2"] != "failed" {
		delete(report, "cd2_error")
	}

	// Layer 2: Emby old items. An id still present in new_emby_ids means Emby
	// merged both versions under one ItemId; deleting it would kill the new
	// version, so it is skipped and left to the CloudDrive2 cleanup.
	deletable := stringDifference(cleanup.OldEmbyIDs, cleanup.NewEmbyIDs)
	switch {
	case cleanupLayerDeleted(report, "emby"):
		// Keep the successful layer as-is on retry.
	case len(cleanup.OldEmbyIDs) > 0 && len(deletable) == 0:
		report["emby"] = "skipped_merged_version"
	case len(deletable) == 0:
		report["emby"] = "skipped_no_ids"
	case !settings.EmbyAllowDelete:
		report["emby"] = "skipped_delete_disabled"
	default:
		client, clientErr := a.EmbyClient()
		if clientErr != nil {
			failed = true
			report["emby"] = "failed"
			report["emby_error"] = proxy.RedactText(clientErr.Error())
			break
		}
		deleted := []string{}
		layerFailed := false
		for _, oldID := range deletable {
			a.RegisterEmbyDeleteExpectation(oldID)
			if err := client.DeleteItem(ctx, oldID); err != nil {
				layerFailed = true
				report["emby_error"] = proxy.RedactText(err.Error())
				continue
			}
			deleted = append(deleted, oldID)
			removed, err := a.Store.MarkEmbyItemRemoved(ctx, oldID, "upgrade_cleanup", time.Now().UTC())
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				layerFailed = true
				report["emby_error"] = proxy.RedactText(err.Error())
				continue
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
		report["emby_deleted"] = deleted
		if layerFailed {
			failed = true
			report["emby"] = "failed"
		} else {
			report["emby"] = "deleted"
		}
	}
	if report["emby"] != "failed" {
		delete(report, "emby_error")
	}

	// Layer 3: the old qBittorrent torrent, when the old version came from qB.
	if cleanupLayerDeleted(report, "qb") {
		// Keep the successful layer as-is on retry.
	} else if strings.TrimSpace(cleanup.OldQBHash) == "" {
		report["qb"] = "skipped_no_hash"
	} else if service, serviceErr := a.QBittorrentService(); serviceErr != nil {
		failed = true
		report["qb"] = "failed"
		report["qb_error"] = proxy.RedactText(serviceErr.Error())
	} else if deleteErr := service.DeleteTorrent(ctx, cleanup.OldQBHash, true); deleteErr != nil {
		failed = true
		report["qb"] = "failed"
		report["qb_error"] = proxy.RedactText(deleteErr.Error())
	} else {
		report["qb"] = "deleted"
	}
	if report["qb"] != "failed" {
		delete(report, "qb_error")
	}

	cleanup.CleanupReport = report
	now := time.Now().UTC()
	if failed {
		cleanup.Status = domain.UpgradePartialFailed
		cleanup.Error = "部分清理层执行失败，请在洗版队列重试"
		if err := a.Store.UpdateUpgradeCleanup(ctx, cleanup); err != nil {
			return nil, err
		}
		a.notifyUpgrade(ctx, *cleanup, fmt.Sprintf(
			"洗版清理部分失败：%s（%s → %s），请在控制台「洗版队列」重试",
			cleanup.Code, quality.TierLabel(quality.Tier(cleanup.OldTier)),
			quality.TierLabel(quality.Tier(cleanup.NewTier))))
		return cleanup, nil
	}
	cleanup.Status = domain.UpgradeCompleted
	cleanup.ExecutedAt = &now
	cleanup.Mode = a.resolveUpgradeCleanupMode(cleanup.Mode)
	if err := a.Store.UpdateUpgradeCleanup(ctx, cleanup); err != nil {
		return nil, err
	}
	a.completeUpgradeSubscriptionItem(ctx, cleanup)
	a.notifyUpgrade(ctx, *cleanup, fmt.Sprintf("洗版清理完成：%s（%s → %s）",
		cleanup.Code, quality.TierLabel(quality.Tier(cleanup.OldTier)),
		quality.TierLabel(quality.Tier(cleanup.NewTier))))
	return cleanup, nil
}

// cleanupLayerDeleted reports whether a previous cleanup attempt completed the
// layer. Retries must treat that as durable idempotency, not as work to redo.
func cleanupLayerDeleted(report map[string]any, layer string) bool {
	value, ok := report[layer].(string)
	return ok && value == "deleted"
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

func (a *App) activeEmbyItemsForUpgrade(ctx context.Context, cleanup domain.UpgradeCleanup) ([]domain.EmbyItem, error) {
	if cleanup.MovieID != "" {
		return a.Store.EmbyItemsForMovie(ctx, cleanup.MovieID)
	}
	all, err := a.Store.ListEmbyItems(ctx, 1000)
	if err != nil {
		return nil, err
	}
	out := []domain.EmbyItem{}
	for _, item := range all {
		if strings.EqualFold(strings.TrimSpace(item.Code), strings.TrimSpace(cleanup.Code)) {
			out = append(out, item)
		}
	}
	return out, nil
}

// upgradeNewVersionActive is the pre-delete hard guard: at least one active
// Emby item must be either a new item id or expose a new path.
func (a *App) upgradeNewVersionActive(ctx context.Context, cleanup domain.UpgradeCleanup) (bool, error) {
	active, err := a.activeEmbyItemsForUpgrade(ctx, cleanup)
	if err != nil {
		return false, err
	}
	oldIDs := stringSet(cleanup.OldEmbyIDs)
	oldPaths := stringSet(cleanup.OldEmbyPaths)
	newPaths := stringSet(cleanup.NewEmbyPaths)
	for _, item := range active {
		if !oldIDs[item.EmbyID] {
			return true, nil
		}
		if item.Path != "" && newPaths[item.Path] && !oldPaths[item.Path] {
			return true, nil
		}
		for _, source := range item.MediaSources {
			candidate := strings.TrimSpace(source.Path)
			if candidate != "" && newPaths[candidate] && !oldPaths[candidate] {
				return true, nil
			}
		}
	}
	return false, nil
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
