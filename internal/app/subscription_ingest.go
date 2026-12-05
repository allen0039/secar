package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
	"mgb-light/internal/proxy"
	"mgb-light/internal/quality"
	"mgb-light/internal/store"
	"mgb-light/internal/subscription"
)

type subscriptionEvaluation struct {
	Matched       bool
	NewItem       bool
	Pushed        bool
	State         string
	ResourceID    string
	DeliveryJobID string
}

// DeliverForSubscription submits one resource for a subscription. It is the
// single delivery entry point shared by the scheduler, the ingestion hook and
// the per-item action API. When the subscription has upgrading enabled and no
// hard override path is supplied, the target path gains an isolated tier folder
// so an upgrade can later clean the old version without touching the new one.
func (a *App) DeliverForSubscription(ctx context.Context, sub subscription.Subscription, movie domain.Movie, resource domain.Resource, overrideSavePath string) (string, string, error) {
	return a.deliverForSubscription(ctx, sub, movie, resource, overrideSavePath, "")
}

func (a *App) deliverForSubscription(ctx context.Context, sub subscription.Subscription, movie domain.Movie, resource domain.Resource, overrideSavePath, uniqueSuffix string) (string, string, error) {
	if sub.DeliveryTarget == subscription.DeliveryPushRules {
		plan, err := a.ApplyAutoPush(ctx, movie.ID)
		if err != nil {
			return "", "push_rules", err
		}
		if plan == nil || plan.Applied == 0 {
			return "", "push_rules", errors.New("推送规则没有产生可用投递（请确认规则已启用自动执行）")
		}
		jobID := ""
		if ids := deliveryJobIDs(plan); len(ids) > 0 {
			jobID = ids[0]
		}
		return jobID, "push_rules", nil
	}
	target := sub.DeliveryTarget
	if target == "" || target == subscription.DeliveryAuto {
		if route, err := delivery.RouteForSource(resource.SourceID, resource.AssetType); err == nil {
			target = route
		} else {
			cd2Ready, qbReady := a.deliveryReadiness()
			switch {
			case cd2Ready:
				target = subscription.DeliveryCD2
			case qbReady:
				target = subscription.DeliveryQB
			default:
				return "", "", errors.New("没有已就绪的投递目标，请先配置 CloudDrive2 或 qBittorrent")
			}
		}
	}
	capability := delivery.Capability(target, resource.AssetType)
	if !capability.Supported {
		return "", target, fmt.Errorf("投递目标 %s 不支持 %s：%s", target, resource.AssetType, capability.Reason)
	}
	versioned := sub.UpgradeEnabled && strings.TrimSpace(overrideSavePath) == ""
	tier := int(quality.ClassifyResource(movie, resource).Tier)
	savePath := strings.TrimSpace(overrideSavePath)
	if savePath == "" {
		savePath = strings.TrimSpace(sub.SavePath)
	}
	settings := a.Integrations.Settings()
	switch target {
	case subscription.DeliveryCD2:
		service, err := a.CD2Service(ctx)
		if err != nil {
			return "", target, err
		}
		defer service.Close()
		if savePath == "" {
			root := strings.TrimSpace(settings.CD2SaveDir)
			if resolved, resolveErr := delivery.RemotePath(root, movie.ReleaseDate, movie.NormalizedCode); resolveErr == nil {
				savePath = resolved
			} else {
				savePath = root
			}
		}
		if versioned && savePath != "" {
			isolated, isolateErr := delivery.VersionedCD2Path(savePath, tier, uniqueSuffix)
			if isolateErr != nil {
				return "", target, isolateErr
			}
			root := effectiveCD2SaveRoot(settings.CD2SaveDir)
			if !delivery.IsSafeVersionedCD2Path(isolated, root) {
				return "", target, fmt.Errorf(
					"CloudDrive2 save path %q must stay beneath the configured save directory %q",
					isolated, root)
			}
			savePath = isolated
		}
		result, err := service.Apply(ctx, movie, resource, savePath)
		if err != nil {
			return "", target, err
		}
		if result != nil && result.Job != nil {
			return result.Job.ID, target, nil
		}
		return "", target, nil
	case subscription.DeliveryQB:
		service, err := a.QBittorrentService()
		if err != nil {
			return "", target, err
		}
		if savePath == "" {
			savePath = delivery.SavePathForResource(resource.SourceID, movie.ReleaseDate,
				movie.NormalizedCode, settings.QBittorrentSaveDir)
		}
		if versioned {
			savePath = delivery.VersionedQBPath(savePath, tier, uniqueSuffix)
		}
		result, err := service.ApplyTo(ctx, movie, resource, savePath)
		if err != nil {
			return "", target, err
		}
		if result != nil && result.Job != nil {
			return result.Job.ID, target, nil
		}
		return "", target, nil
	default:
		return "", target, fmt.Errorf("不支持的投递目标 %q", target)
	}
}

func (a *App) deliveryReadiness() (cd2 bool, qb bool) {
	if a.Integrations == nil {
		return false, false
	}
	settings := a.Integrations.Settings()
	cd2 = strings.TrimSpace(settings.CD2URL) != ""
	qb = strings.TrimSpace(settings.QBittorrentURL) != "" &&
		strings.TrimSpace(settings.QBittorrentUser) != "" &&
		strings.TrimSpace(settings.QBittorrentPass) != ""
	return cd2, qb
}

// OnResourcesIngested is the event-driven core. Every pool write path calls it
// after the transaction commits so subscriptions react to new resources and
// Emby inventory without waiting for the next scheduled run.
func (a *App) OnResourcesIngested(ctx context.Context, movieIDs []string, resourceIDs []string) error {
	if a == nil || a.Store == nil {
		return nil
	}
	movieSet := map[string]bool{}
	addMovie := func(id string) {
		if id = strings.TrimSpace(id); id != "" {
			movieSet[id] = true
		}
	}
	for _, id := range movieIDs {
		addMovie(id)
	}
	for _, resourceID := range resourceIDs {
		resource, err := a.Store.ResourceByID(ctx, strings.TrimSpace(resourceID))
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				a.Logger.Warn("subscription ingest could not read resource", "resource_id", resourceID,
					"error", proxy.RedactText(err.Error()))
			}
			continue
		}
		addMovie(resource.MovieID)
	}
	if len(movieSet) == 0 {
		return nil
	}
	movieIDs = make([]string, 0, len(movieSet))
	for id := range movieSet {
		movieIDs = append(movieIDs, id)
	}
	sort.Strings(movieIDs)

	movies := make([]domain.Movie, 0, len(movieIDs))
	movieByID := map[string]*domain.Movie{}
	movieByCode := map[string]*domain.Movie{}
	codes := make([]string, 0, len(movieIDs))
	for _, id := range movieIDs {
		movie, err := a.Store.MovieByID(ctx, id)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				a.Logger.Warn("subscription ingest could not read movie", "movie_id", id,
					"error", proxy.RedactText(err.Error()))
			}
			continue
		}
		movies = append(movies, *movie)
		movieByID[movie.ID] = movie
		if code := strings.ToUpper(strings.TrimSpace(movie.NormalizedCode)); code != "" {
			movieByCode[code] = movie
			codes = append(codes, code)
		}
	}
	if len(movies) == 0 {
		return nil
	}

	// Resolve the subscriptions and pre-existing items that can possibly react
	// before loading per-movie resources. When no event-driven subscription and
	// no waiting/upgradeable item exists, ingestion has nothing to evaluate.
	active, err := a.Store.ActiveEventDrivenSubscriptions(ctx)
	if err != nil {
		a.Logger.Warn("subscription ingest could not list active subscriptions", "error", proxy.RedactText(err.Error()))
		return nil
	}
	waiting, waitErr := a.Store.WaitingSubscriptionItemsForMovies(ctx, movieIDs, codes)
	if waitErr != nil {
		a.Logger.Warn("subscription ingest could not list waiting items", "error", proxy.RedactText(waitErr.Error()))
	}
	upgradeable, upgradeErr := a.Store.UpgradeableSubscriptionItemsForMovies(ctx, movieIDs, codes)
	if upgradeErr != nil {
		a.Logger.Warn("subscription ingest could not list upgradeable items", "error", proxy.RedactText(upgradeErr.Error()))
	}
	if len(active) == 0 && len(waiting) == 0 && len(upgradeable) == 0 {
		return nil
	}

	// Only the movies that a subscription actually matches (or that already own
	// a waiting/upgradeable item) need their resource and Emby snapshots read.
	needed := map[string]bool{}
	markItemMovie := func(item subscription.Item) {
		if movie := movieByID[item.MovieID]; movie != nil {
			needed[movie.ID] = true
			return
		}
		if movie := movieByCode[strings.ToUpper(strings.TrimSpace(item.Code))]; movie != nil {
			needed[movie.ID] = true
		}
	}
	for _, item := range waiting {
		markItemMovie(item)
	}
	for _, item := range upgradeable {
		markItemMovie(item)
	}
	for _, sub := range active {
		if !sub.Enabled || sub.State == subscription.StatePaused {
			continue
		}
		for index := range movies {
			if matched, _ := sub.MatchMovie(movies[index]); matched {
				needed[movies[index].ID] = true
			}
		}
	}
	if len(needed) == 0 {
		return nil
	}

	resourceMap := map[string][]domain.Resource{}
	embyMap := map[string][]domain.EmbyItem{}
	embyErrMap := map[string]error{}
	emby := a.embyEvaluationSnapshot(ctx)
	for index := range movies {
		movie := movies[index]
		if !needed[movie.ID] {
			continue
		}
		resources, err := a.Store.ResourcesForMovie(ctx, movie.ID)
		if err != nil {
			a.Logger.Warn("subscription ingest could not read resources", "movie_id", movie.ID,
				"error", proxy.RedactText(err.Error()))
			continue
		}
		resourceMap[movie.ID] = resources
		embyItems, embyErr := a.activeEmbyItemsForMovie(ctx, movie.ID, emby.scope)
		if embyErr != nil {
			// Keep the failure alongside the (possibly partial) items so the
			// evaluation can defer instead of reading the empty slice as a miss.
			a.Logger.Warn("subscription ingest could not read Emby items", "movie_id", movie.ID,
				"error", proxy.RedactText(embyErr.Error()))
			embyErrMap[movie.ID] = embyErr
		}
		embyMap[movie.ID] = embyItems
	}

	subscriptionCache := map[string]*subscription.Subscription{}
	loadSubscription := func(id string) *subscription.Subscription {
		if cached, ok := subscriptionCache[id]; ok {
			return cached
		}
		sub, err := a.Store.SubscriptionByID(ctx, id)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				a.Logger.Warn("subscription ingest could not read subscription", "subscription_id", id,
					"error", proxy.RedactText(err.Error()))
			}
			subscriptionCache[id] = nil
			return nil
		}
		subscriptionCache[id] = sub
		return sub
	}

	handled := map[string]bool{}
	evaluate := func(sub *subscription.Subscription, movie domain.Movie) {
		if sub == nil || !sub.Enabled || sub.State == subscription.StatePaused {
			return
		}
		key := sub.ID + "\x00" + movie.ID
		if handled[key] {
			return
		}
		handled[key] = true
		if _, err := a.evaluateSubscriptionMovie(ctx, *sub, movie, resourceMap[movie.ID], embyMap[movie.ID], embyErrMap[movie.ID], emby, false, sub.Notify); err != nil {
			a.Logger.Warn("subscription evaluation failed", "subscription_id", sub.ID,
				"movie_id", movie.ID, "error", proxy.RedactText(err.Error()))
		}
	}

	for _, item := range waiting {
		sub := loadSubscription(item.SubscriptionID)
		if sub == nil {
			continue
		}
		movie := movieByID[item.MovieID]
		if movie == nil {
			movie = movieByCode[strings.ToUpper(strings.TrimSpace(item.Code))]
		}
		if movie == nil {
			continue
		}
		evaluate(sub, *movie)
	}

	// A title already delivered and settled in Emby can still be upgraded when
	// a higher-tier resource enters the pool. Evaluate those items too so the
	// upgrade ladder is driven by ingestion, not only by the scheduler.
	for _, item := range upgradeable {
		sub := loadSubscription(item.SubscriptionID)
		if sub == nil {
			continue
		}
		movie := movieByID[item.MovieID]
		if movie == nil {
			movie = movieByCode[strings.ToUpper(strings.TrimSpace(item.Code))]
		}
		if movie == nil {
			continue
		}
		evaluate(sub, *movie)
	}

	for index := range active {
		sub := &active[index]
		for movieIndex := range movies {
			if !needed[movies[movieIndex].ID] {
				continue
			}
			evaluate(sub, movies[movieIndex])
		}
	}
	return nil
}

// evaluateSubscriptionMovie applies the shared lifecycle rules to one movie for
// one subscription. It returns an error only for persistence failures; delivery
// failures become a pending_review item so the operator can retry.
//
// activeEmbyErr carries the failure of the scoped Emby read that produced
// activeEmby (nil on success). A failed read is not evidence of absence: when a
// rule would otherwise conclude "the library does not hold this movie", the
// item waits in pending review instead of acting on a false negative.
func (a *App) evaluateSubscriptionMovie(ctx context.Context, sub subscription.Subscription, movie domain.Movie, resources []domain.Resource, activeEmby []domain.EmbyItem, activeEmbyErr error, emby embyEvaluationScope, baseline bool, notify bool) (*subscriptionEvaluation, error) {
	matched, matchReasons := sub.MatchMovie(movie)
	evaluation := &subscriptionEvaluation{Matched: matched}
	if !matched {
		return evaluation, nil
	}
	itemKey := "movie:" + movie.ID
	existing, err := a.Store.SubscriptionItemByKey(ctx, sub.ID, itemKey)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return evaluation, err
	}
	previousState := ""
	if existing != nil {
		previousState = existing.State
		switch existing.State {
		case subscription.ItemUserDeleted, subscription.ItemIgnored, subscription.ItemUpgrading,
			subscription.ItemPendingCleanup, subscription.ItemBaseline:
			evaluation.State = existing.State
			evaluation.ResourceID = existing.ResourceID
			evaluation.DeliveryJobID = existing.DeliveryJobID
			return evaluation, nil
		}
	}
	settledStates := map[string]bool{
		subscription.ItemCompleted:   true,
		subscription.ItemPushed:      true,
		subscription.ItemSkippedEmby: true,
	}
	settled := existing != nil && settledStates[existing.State]
	if existing != nil && existing.State == subscription.ItemPendingReview {
		if deferred, _ := existing.Metadata["upgrade_pending"].(bool); deferred {
			// A pending-review row created while waiting for the first trusted
			// Emby baseline still owns the old version and must resume as an
			// upgrade, not fall back to a first delivery.
			settled = true
		}
	}
	evaluation.NewItem = existing == nil

	item := &subscription.Item{
		SubscriptionID: sub.ID,
		ItemKey:        itemKey,
		MovieID:        movie.ID,
		Code:           movie.NormalizedCode,
		Metadata: map[string]any{
			"code":   movie.NormalizedCode,
			"title":  movie.Title,
			"kind":   sub.Kind,
			"source": sub.SourceID,
		},
	}
	if existing != nil {
		item.FirstSeenAt = existing.FirstSeenAt
		item.CurrentTier = existing.CurrentTier
		item.DesiredTier = existing.DesiredTier
		item.EligibleAt = existing.EligibleAt
		item.ResourceID = existing.ResourceID
		item.DeliveryJobID = existing.DeliveryJobID
		item.EmbyItemIDs = append([]string{}, existing.EmbyItemIDs...)
	}
	if len(matchReasons) > 0 {
		item.Metadata["match_reasons"] = matchReasons
	}

	save := func(state string) error {
		item.State = state
		evaluation.State = state
		evaluation.ResourceID = item.ResourceID
		evaluation.DeliveryJobID = item.DeliveryJobID
		if err := a.Store.UpsertSubscriptionItem(ctx, item); err != nil {
			return err
		}
		if notify && previousState != state && state != subscription.ItemBaseline {
			a.Notify(ctx, a.formatSubscriptionNotification(sub, movie, *item))
		}
		return nil
	}

	if baseline {
		return evaluation, save(subscription.ItemBaseline)
	}

	currentTier := maxEmbyTier(activeEmby)
	if existing != nil && existing.CurrentTier > currentTier {
		currentTier = existing.CurrentTier
	}

	// Legacy Emby de-duplication: a non-upgrading subscription simply skips a
	// movie the library already holds on its first pass. A settled item stays
	// settled: re-evaluating an ingest must never demote a completed delivery to
	// skipped_emby just because the movie is visible in Emby.
	if sub.SkipEmbyExisting && len(activeEmby) > 0 && !sub.UpgradeEnabled && !settled {
		item.CurrentTier = maxEmbyTier(activeEmby)
		item.EmbyItemIDs = embyItemIDs(activeEmby)
		item.Metadata["emby_count"] = len(activeEmby)
		return evaluation, save(subscription.ItemSkippedEmby)
	}

	best, profile, reasons := subscription.PickBestResource(sub, movie, resources)
	if best == nil {
		if settled {
			return evaluation, nil
		}
		item.Metadata["waiting_reason"] = "no_matching_resource"
		return evaluation, save(subscription.ItemWaitingResource)
	}
	desiredTier := int(profile.Tier)
	// An empty scoped Emby read is only proof of absence after a trusted
	// complete baseline for this exact connection, configuration period and
	// library scope. Until then, Emby-dependent automatic decisions wait in
	// visible pending review instead of downloading a movie the library may
	// already hold.
	//
	// A positive in-scope hit is reliable evidence on its own: an ordinary
	// de-duplication can skip immediately. An automatic upgrade may not: a
	// single webhook-observed record is not a complete old-version snapshot, so
	// it also waits for the trusted baseline.
	//
	// A failed read is never an empty library. When the subscription depends on
	// Emby evidence, defer instead of treating the nil slice as "not present".
	embyDependent := sub.UpgradeEnabled || sub.SkipEmbyExisting
	embyPendingReason := ""
	switch {
	case activeEmbyErr != nil && embyDependent:
		embyPendingReason = "emby_read_failed"
	case sub.UpgradeEnabled && !emby.baselineReady:
		embyPendingReason = emby.baselineReason
	case sub.SkipEmbyExisting && len(activeEmby) == 0 && !emby.baselineReady:
		embyPendingReason = emby.baselineReason
	}
	// The readiness above was captured at batch start. Before any automatic
	// action that consumes Emby evidence, compare the captured configuration
	// period with the live settings again: a save during the batch — including
	// A→B→A, where fingerprint and scope look unchanged — invalidates both the
	// readiness and the item evidence.
	embyEvidenceStale := func() bool { return embyDependent && !a.embyScopeStillCurrent(emby.scope) }

	if !sub.UpgradeEnabled {
		// The settled item is left untouched: an already completed version is
		// not re-downloaded unless upgrading is explicitly enabled.
		if settled {
			return evaluation, nil
		}
		item.ResourceID = best.ID
		item.DesiredTier = desiredTier
		item.CurrentTier = desiredTier
		item.Metadata["resource_name"] = best.Name
		item.Metadata["tier"] = quality.TierLabel(profile.Tier)
		if len(reasons) > 0 {
			item.Metadata["reasons"] = reasons
		}
		hasDelivery, deliveryErr := a.Store.MovieHasActiveDelivery(ctx, movie.ID)
		if deliveryErr == nil && hasDelivery {
			item.Metadata["delivery_state"] = "existing_delivery"
			return evaluation, save(subscription.ItemPushed)
		}
		if embyPendingReason != "" {
			item.Metadata["waiting_reason"] = embyPendingReason
			item.Metadata["emby_verification"] = "pending"
			return evaluation, save(subscription.ItemPendingReview)
		}
		if !sub.AutoPush {
			return evaluation, save(subscription.ItemPendingReview)
		}
		if embyEvidenceStale() {
			item.Metadata["waiting_reason"] = "emby_config_changed"
			item.Metadata["emby_verification"] = "pending"
			return evaluation, save(subscription.ItemPendingReview)
		}
		jobID, target, deliverErr := a.DeliverForSubscription(ctx, sub, movie, *best, "")
		if deliverErr != nil {
			item.Metadata["push_error"] = proxy.RedactText(deliverErr.Error())
			item.Metadata["delivery_target"] = target
			item.DeliveryJobID = ""
			return evaluation, save(subscription.ItemPendingReview)
		}
		item.DeliveryJobID = jobID
		item.Metadata["delivery_target"] = target
		item.Metadata["delivery_job_id"] = jobID
		evaluation.Pushed = true
		return evaluation, save(subscription.ItemPushed)
	}

	// Upgrading enabled: an item already in Emby still gets an anchor row so the
	// upgrade ladder knows what version is owned.
	if existing == nil && len(activeEmby) > 0 {
		item.CurrentTier = maxEmbyTier(activeEmby)
		item.EmbyItemIDs = embyItemIDs(activeEmby)
		item.Metadata["emby_count"] = len(activeEmby)
		if err := save(subscription.ItemSkippedEmby); err != nil {
			return evaluation, err
		}
		existing = item
		settled = true
		currentTier = item.CurrentTier
	}

	if settled {
		if currentTier >= sub.UpgradeCutoffTier {
			return evaluation, nil
		}
		if desiredTier <= currentTier {
			return evaluation, nil
		}
		if active, activeErr := a.Store.HasActiveUpgradeForMovie(ctx, movie.ID); activeErr == nil && active {
			return evaluation, nil
		}
		item.Metadata["resource_name"] = best.Name
		item.Metadata["tier"] = quality.TierLabel(profile.Tier)
		item.Metadata["upgrade_old_tier"] = currentTier
		item.Metadata["upgrade_new_tier"] = desiredTier
		if len(reasons) > 0 {
			item.Metadata["reasons"] = reasons
		}
		if embyPendingReason != "" {
			item.State = subscription.ItemPendingReview
			item.DesiredTier = desiredTier
			item.ResourceID = best.ID
			item.Metadata["waiting_reason"] = embyPendingReason
			item.Metadata["emby_verification"] = "pending"
			item.Metadata["upgrade_pending"] = true
			item.Metadata["upgrade_old_tier"] = currentTier
			item.Metadata["upgrade_new_tier"] = desiredTier
			return evaluation, save(subscription.ItemPendingReview)
		}
		if !sub.AutoPush {
			item.State = subscription.ItemPendingReview
			item.DesiredTier = desiredTier
			item.ResourceID = best.ID
			item.Metadata["upgrade_pending"] = true
			return evaluation, save(subscription.ItemPendingReview)
		}
		if embyEvidenceStale() {
			item.State = subscription.ItemPendingReview
			item.DesiredTier = desiredTier
			item.ResourceID = best.ID
			item.Metadata["waiting_reason"] = "emby_config_changed"
			item.Metadata["emby_verification"] = "pending"
			item.Metadata["upgrade_pending"] = true
			return evaluation, save(subscription.ItemPendingReview)
		}
		cleanup, upgradeErr := a.startMovieUpgrade(ctx, sub, existing, movie, *best, profile, activeEmby, emby)
		if upgradeErr != nil {
			a.Logger.Warn("subscription upgrade delivery failed", "subscription_id", sub.ID,
				"movie_id", movie.ID, "error", proxy.RedactText(upgradeErr.Error()))
			return evaluation, nil
		}
		evaluation.State = subscription.ItemUpgrading
		evaluation.ResourceID = best.ID
		evaluation.DeliveryJobID = cleanup.NewDeliveryJobID
		return evaluation, nil
	}

	// First delivery. A cooling period holds the version below the cutoff for a
	// short window so a better release can still win without downloading twice.
	if sub.DelayHours > 0 && desiredTier < sub.UpgradeCutoffTier && shouldDelayFirstDelivery(existing) {
		eligibleAt := time.Now().UTC().Add(time.Duration(sub.DelayHours) * time.Hour)
		if existing != nil && existing.EligibleAt != nil {
			eligibleAt = *existing.EligibleAt
		}
		item.EligibleAt = &eligibleAt
		item.ResourceID = best.ID
		item.DesiredTier = desiredTier
		item.Metadata["delay_hours"] = sub.DelayHours
		item.Metadata["tier"] = quality.TierLabel(profile.Tier)
		return evaluation, save(subscription.ItemWaitingDelay)
	}
	item.EligibleAt = nil
	item.ResourceID = best.ID
	item.DesiredTier = desiredTier
	item.CurrentTier = desiredTier
	item.Metadata["resource_name"] = best.Name
	item.Metadata["tier"] = quality.TierLabel(profile.Tier)
	if len(reasons) > 0 {
		item.Metadata["reasons"] = reasons
	}

	hasDelivery, deliveryErr := a.Store.MovieHasActiveDelivery(ctx, movie.ID)
	if deliveryErr == nil && hasDelivery {
		item.Metadata["delivery_state"] = "existing_delivery"
		return evaluation, save(subscription.ItemPushed)
	}
	if embyPendingReason != "" {
		item.Metadata["waiting_reason"] = embyPendingReason
		item.Metadata["emby_verification"] = "pending"
		return evaluation, save(subscription.ItemPendingReview)
	}
	if !sub.AutoPush {
		return evaluation, save(subscription.ItemPendingReview)
	}
	if embyEvidenceStale() {
		item.Metadata["waiting_reason"] = "emby_config_changed"
		item.Metadata["emby_verification"] = "pending"
		return evaluation, save(subscription.ItemPendingReview)
	}
	jobID, target, deliverErr := a.DeliverForSubscription(ctx, sub, movie, *best, "")
	if deliverErr != nil {
		item.Metadata["push_error"] = proxy.RedactText(deliverErr.Error())
		item.Metadata["delivery_target"] = target
		item.DeliveryJobID = ""
		return evaluation, save(subscription.ItemPendingReview)
	}
	item.DeliveryJobID = jobID
	item.Metadata["delivery_target"] = target
	item.Metadata["delivery_job_id"] = jobID
	evaluation.Pushed = true
	return evaluation, save(subscription.ItemPushed)
}

// shouldDelayFirstDelivery reports whether a cooling period still applies. Once
// eligible_at has elapsed the item must be delivered so the scheduler cannot
// stall forever.
func shouldDelayFirstDelivery(existing *subscription.Item) bool {
	if existing == nil {
		return true
	}
	switch existing.State {
	case subscription.ItemWaitingResource, subscription.ItemWaitingDelay:
	default:
		return false
	}
	if existing.EligibleAt == nil {
		return true
	}
	return time.Now().UTC().Before(*existing.EligibleAt)
}

// ProcessDueDelayedSubscriptionItems releases cooling-period items whose window
// elapsed and delivers the best resource available at that moment.
func (a *App) ProcessDueDelayedSubscriptionItems(ctx context.Context) error {
	items, err := a.Store.DueDelayedSubscriptionItems(ctx, time.Now().UTC(), 100)
	if err != nil {
		return err
	}
	emby := a.embyEvaluationSnapshot(ctx)
	for index := range items {
		subItem := items[index]
		sub, subErr := a.Store.SubscriptionByID(ctx, subItem.SubscriptionID)
		if subErr != nil {
			if !errors.Is(subErr, store.ErrNotFound) {
				a.Logger.Warn("due delayed item could not read subscription",
					"subscription_id", subItem.SubscriptionID, "error", proxy.RedactText(subErr.Error()))
			}
			continue
		}
		if !sub.Enabled || sub.State == subscription.StatePaused {
			continue
		}
		movie, movieErr := a.movieForItem(ctx, &subItem)
		if movieErr != nil {
			continue
		}
		resources, resourceErr := a.Store.ResourcesForMovie(ctx, movie.ID)
		if resourceErr != nil {
			continue
		}
		activeEmby, activeEmbyErr := a.activeEmbyItemsForMovie(ctx, movie.ID, emby.scope)
		if _, evalErr := a.evaluateSubscriptionMovie(ctx, *sub, *movie, resources, activeEmby, activeEmbyErr, emby, false, sub.Notify); evalErr != nil {
			a.Logger.Warn("due delayed item evaluation failed", "subscription_id", sub.ID,
				"movie_id", movie.ID, "error", proxy.RedactText(evalErr.Error()))
		}
	}
	return nil
}

// handleEmbyArrivalForSubscriptions converges waiting and pushed items once the
// movie actually reaches the Emby library.
func (a *App) handleEmbyArrivalForSubscriptions(ctx context.Context, item *domain.EmbyItem) {
	if a == nil || a.Store == nil || item == nil {
		return
	}
	items, err := a.Store.SubscriptionItemsByMovieOrCode(ctx, item.MovieID, item.Code)
	if err != nil {
		a.Logger.Warn("Emby arrival subscription lookup failed", "error", proxy.RedactText(err.Error()))
		return
	}
	for index := range items {
		subItem := items[index]
		switch subItem.State {
		case subscription.ItemWaitingResource, subscription.ItemWaitingDelay,
			subscription.ItemPendingReview, subscription.ItemPushed:
		default:
			continue
		}
		sub, err := a.Store.SubscriptionByID(ctx, subItem.SubscriptionID)
		if err != nil {
			continue
		}
		if !sub.Enabled || sub.State == subscription.StatePaused {
			continue
		}
		tier := subItem.CurrentTier
		if item.VersionTier > tier {
			tier = item.VersionTier
		}
		// Converge both non-upgrading and upgrading subscriptions to completed.
		// A V1 below the cutoff still owns the title; the upgrade ladder uses
		// current_tier to decide when a future higher-tier resource wins. Items
		// already in upgrading / pending_cleanup are handled by the upgrade
		// verification hook instead and never reach this switch.
		subItem.CurrentTier = tier
		subItem.State = subscription.ItemCompleted
		subItem.EmbyItemIDs = appendUniqueString(subItem.EmbyItemIDs, item.EmbyID)
		if subItem.Metadata == nil {
			subItem.Metadata = map[string]any{}
		}
		subItem.Metadata["emby_arrived_at"] = time.Now().UTC().Format(time.RFC3339)
		if err := a.Store.UpsertSubscriptionItem(ctx, &subItem); err != nil {
			a.Logger.Warn("Emby arrival subscription update failed", "error", proxy.RedactText(err.Error()))
			continue
		}
		if sub.Notify {
			a.Notify(ctx, fmt.Sprintf("订阅「%s」已入 Emby\n番号：%s\n标题：%s\n版本：%s",
				sub.Name, subItem.Code, truncateTextForTelegram(stringMetadata(subItem.Metadata, "title"), 80),
				quality.TierLabel(quality.Tier(tier))))
		}
	}
}

// handleEmbyRemovalForSubscriptions protects against re-downloading a movie the
// user removed from Emby. It only acts when no other active version remains.
func (a *App) handleEmbyRemovalForSubscriptions(ctx context.Context, item *domain.EmbyItem) {
	if a == nil || a.Store == nil || item == nil {
		return
	}
	if item.MovieID != "" {
		active, err := a.ActiveEmbyItemsForMovie(ctx, item.MovieID)
		if err != nil {
			a.Logger.Warn("Emby removal subscription check failed", "error", proxy.RedactText(err.Error()))
			return
		}
		if len(active) > 0 {
			return
		}
	} else if strings.TrimSpace(item.Code) != "" {
		if active, err := a.ActiveEmbyItemsByCode(ctx, item.Code); err == nil {
			if len(active) > 0 {
				return
			}
		}
	}
	items, err := a.Store.SubscriptionItemsByMovieOrCode(ctx, item.MovieID, item.Code)
	if err != nil {
		a.Logger.Warn("Emby removal subscription lookup failed", "error", proxy.RedactText(err.Error()))
		return
	}
	for index := range items {
		subItem := items[index]
		switch subItem.State {
		case subscription.ItemCompleted, subscription.ItemPushed,
			subscription.ItemSkippedEmby, subscription.ItemWaitingResource:
		default:
			continue
		}
		subItem.State = subscription.ItemUserDeleted
		if subItem.Metadata == nil {
			subItem.Metadata = map[string]any{}
		}
		subItem.Metadata["user_deleted_at"] = time.Now().UTC().Format(time.RFC3339)
		if err := a.Store.UpsertSubscriptionItem(ctx, &subItem); err != nil {
			a.Logger.Warn("Emby removal subscription update failed", "error", proxy.RedactText(err.Error()))
		}
	}
}

// ActOnSubscriptionItem handles the console per-item actions.
func (a *App) ActOnSubscriptionItem(ctx context.Context, subscriptionID, itemKey, action string) (*subscription.Item, error) {
	sub, err := a.Store.SubscriptionByID(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	item, err := a.Store.SubscriptionItemByKey(ctx, subscriptionID, itemKey)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "ignore":
		item.State = subscription.ItemIgnored
		if err := a.Store.UpsertSubscriptionItem(ctx, item); err != nil {
			return nil, err
		}
	case "retry":
		item.State = subscription.ItemWaitingResource
		item.ResourceID = ""
		item.DeliveryJobID = ""
		if item.Metadata == nil {
			item.Metadata = map[string]any{}
		}
		item.Metadata["retried_at"] = time.Now().UTC().Format(time.RFC3339)
		if err := a.Store.UpsertSubscriptionItem(ctx, item); err != nil {
			return nil, err
		}
		movie, err := a.movieForItem(ctx, item)
		if err != nil {
			return nil, err
		}
		resources, err := a.Store.ResourcesForMovie(ctx, movie.ID)
		if err != nil {
			return nil, err
		}
		embyScope := a.embyEvaluationSnapshot(ctx)
		activeEmby, activeEmbyErr := a.activeEmbyItemsForMovie(ctx, movie.ID, embyScope.scope)
		if _, err := a.evaluateSubscriptionMovie(ctx, *sub, *movie, resources, activeEmby,
			activeEmbyErr, embyScope, false, sub.Notify); err != nil {
			return nil, err
		}
		return a.Store.SubscriptionItemByKey(ctx, subscriptionID, itemKey)
	case "push":
		movie, err := a.movieForItem(ctx, item)
		if err != nil {
			return nil, err
		}
		var resource *domain.Resource
		if item.ResourceID != "" {
			if loaded, loadErr := a.Store.ResourceByID(ctx, item.ResourceID); loadErr == nil && loaded.MovieID == movie.ID {
				resource = loaded
			}
		}
		if resource == nil {
			resources, err := a.Store.ResourcesForMovie(ctx, movie.ID)
			if err != nil {
				return nil, err
			}
			best, _, _ := subscription.PickBestResource(*sub, *movie, resources)
			if best == nil {
				return nil, errors.New("没有可投递的资源，请等待资源入池后重试")
			}
			resource = best
		}
		// A console-confirmed upgrade must go through the snapshotted upgrade
		// path, never a plain delivery that would lose the old-version record.
		if upgradePending, _ := item.Metadata["upgrade_pending"].(bool); upgradePending && sub.UpgradeEnabled {
			embyScope := a.embyEvaluationSnapshot(ctx)
			activeEmby, embyErr := a.activeEmbyItemsForMovie(ctx, movie.ID, embyScope.scope)
			if embyErr != nil {
				// A failed read would record an empty old-version snapshot and
				// leave the real files orphaned; surface the error instead.
				return nil, embyErr
			}
			profile := quality.ClassifyResource(*movie, *resource)
			if item.Metadata == nil {
				item.Metadata = map[string]any{}
			}
			item.Metadata["upgrade_pending"] = false
			if _, upgradeErr := a.startMovieUpgrade(ctx, *sub, item, *movie, *resource, profile, activeEmby, embyScope); upgradeErr != nil {
				return nil, upgradeErr
			}
			return a.Store.SubscriptionItemByKey(ctx, subscriptionID, itemKey)
		}
		jobID, target, err := a.DeliverForSubscription(ctx, *sub, *movie, *resource, "")
		if err != nil {
			return nil, err
		}
		profile := quality.ClassifyResource(*movie, *resource)
		item.State = subscription.ItemPushed
		item.ResourceID = resource.ID
		item.DeliveryJobID = jobID
		item.Code = movie.NormalizedCode
		item.CurrentTier = int(profile.Tier)
		item.DesiredTier = int(profile.Tier)
		if item.Metadata == nil {
			item.Metadata = map[string]any{}
		}
		item.Metadata["delivery_target"] = target
		item.Metadata["delivery_job_id"] = jobID
		if err := a.Store.UpsertSubscriptionItem(ctx, item); err != nil {
			return nil, err
		}
		if sub.Notify {
			a.Notify(ctx, a.formatSubscriptionNotification(*sub, *movie, *item))
		}
	default:
		return nil, fmt.Errorf("不支持的订阅项操作 %q", action)
	}
	return a.Store.SubscriptionItemByKey(ctx, subscriptionID, itemKey)
}

func (a *App) movieForItem(ctx context.Context, item *subscription.Item) (*domain.Movie, error) {
	if item == nil {
		return nil, errors.New("subscription item is required")
	}
	if item.MovieID != "" {
		movie, err := a.Store.MovieByID(ctx, item.MovieID)
		if err == nil {
			return movie, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	if strings.TrimSpace(item.Code) != "" {
		movie, err := a.Store.MovieByCode(ctx, item.Code)
		if err == nil {
			return movie, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	return nil, store.ErrNotFound
}

// formatSubscriptionNotification renders the Chinese hit/push message used by
// both Telegram and the console task log.
func (a *App) formatSubscriptionNotification(sub subscription.Subscription, movie domain.Movie, item subscription.Item) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "订阅「%s」\n番号：%s", sub.Name, movie.NormalizedCode)
	if movie.Title != "" {
		fmt.Fprintf(&builder, "\n标题：%s", truncateTextForTelegram(movie.Title, 80))
	}
	tier := item.CurrentTier
	if tier == 0 {
		tier = item.DesiredTier
	}
	if tier > 0 {
		fmt.Fprintf(&builder, "\n版本：%s", quality.TierLabel(quality.Tier(tier)))
	}
	switch item.State {
	case subscription.ItemPushed:
		target := stringMetadata(item.Metadata, "delivery_target")
		if target == "" {
			target = sub.DeliveryTarget
		}
		if target == "" {
			target = subscription.DeliveryAuto
		}
		fmt.Fprintf(&builder, "\n状态：已自动投递\n目标：%s", deliveryTargetLabel(target))
	case subscription.ItemPendingReview:
		fmt.Fprintf(&builder, "\n状态：待确认\n请到订阅明细中确认后投递")
	case subscription.ItemWaitingResource:
		fmt.Fprintf(&builder, "\n状态：等待资源入池")
	case subscription.ItemSkippedEmby:
		fmt.Fprintf(&builder, "\n状态：Emby 已有，已跳过")
	case subscription.ItemCompleted:
		fmt.Fprintf(&builder, "\n状态：已入库 Emby")
	case subscription.ItemUserDeleted:
		fmt.Fprintf(&builder, "\n状态：用户已从 Emby 删除，暂停追片")
	default:
		fmt.Fprintf(&builder, "\n状态：%s", item.State)
	}
	return builder.String()
}

func deliveryTargetLabel(target string) string {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case subscription.DeliveryCD2:
		return "CloudDrive2"
	case subscription.DeliveryQB, "qb":
		return "qBittorrent"
	case subscription.DeliveryPushRules:
		return "全局推送规则"
	case subscription.DeliveryAuto:
		return "自动路由"
	default:
		return target
	}
}

func maxEmbyTier(items []domain.EmbyItem) int {
	max := 0
	for _, item := range items {
		if item.VersionTier > max {
			max = item.VersionTier
		}
	}
	return max
}

func embyItemIDs(items []domain.EmbyItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item.EmbyID != "" {
			out = append(out, item.EmbyID)
		}
	}
	return out
}

func appendUniqueString(values []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func stringMetadata(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}
	if value, ok := metadata[key].(string); ok {
		return value
	}
	return ""
}
