package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/emby"
	"mgb-light/internal/integrations"
	"mgb-light/internal/proxy"
	"mgb-light/internal/quality"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

// EffectiveEmbySettings merges the runtime integrations settings (editable in
// the console) over the bootstrap config. It is the single source of truth for
// the Emby client, webhook authentication and the sync scheduler, so a saved
// change takes effect without a restart.
func (a *App) EffectiveEmbySettings() config.Emby {
	if a.Integrations == nil {
		return a.Config.Emby
	}
	settings := a.Integrations.Settings()
	effective := a.Config.Emby
	effective.Enabled = settings.EmbyEnabled
	// A stored value wins, but a bootstrap value that appeared after the
	// settings row was first written (for example a newly exported env var or a
	// test that adjusts Config) must still be visible. The manager never allows
	// clearing these fields, so this fallback cannot resurrect a deliberate
	// deletion.
	effective.BaseURL = firstNonEmptyValue(settings.EmbyURL, a.Config.Emby.BaseURL)
	effective.APIKey = firstNonEmptyValue(settings.EmbyAPIKey, a.Config.Emby.APIKey)
	effective.UserID = firstNonEmptyValue(settings.EmbyUserID, a.Config.Emby.UserID)
	effective.WebhookToken = firstNonEmptyValue(settings.EmbyWebhookToken, a.Config.Emby.WebhookToken)
	effective.AutoSync = settings.EmbyAutoSync
	if settings.EmbySyncIntervalMin >= 5 {
		effective.SyncIntervalMin = settings.EmbySyncIntervalMin
	}
	return effective
}

// EmbyWebhookEnabled reports whether the webhook endpoint may bypass the
// console login. The approved contract is "not fully configured = not
// enabled": a token alone is not enough, because the callback path needs the
// outbound connection too for enrichment and scope checks.
func (a *App) EmbyWebhookEnabled() bool {
	if !a.EmbyConfigured() {
		return false
	}
	return strings.TrimSpace(a.EffectiveEmbySettings().WebhookToken) != ""
}

// VerifyEmbyCredentials probes an unsaved Emby URL/API-key pair so the console
// can verify the connection before provisioning an inbound webhook token.
func (a *App) VerifyEmbyCredentials(ctx context.Context, baseURL, apiKey string) (*emby.ServerInfo, error) {
	client := emby.New(a.Fetcher, baseURL, apiKey, "")
	if !client.Configured() {
		return nil, errors.New("Emby URL and API key are not configured")
	}
	return client.TestConnection(ctx)
}

// ProvisionEmbyWebhook verifies the supplied credentials, then keeps or
// rotates the inbound token and enables the integration. It returns the token
// so the caller can build a copyable webhook URL; callers must never log it.
func (a *App) ProvisionEmbyWebhook(ctx context.Context, baseURL, apiKey string, rotate bool) (string, error) {
	baseURL = strings.TrimSpace(baseURL)
	apiKey = strings.TrimSpace(apiKey)
	current := a.EffectiveEmbySettings()
	if baseURL == "" {
		baseURL = current.BaseURL
	}
	if apiKey == "" {
		apiKey = current.APIKey
	}
	if _, err := a.VerifyEmbyCredentials(ctx, baseURL, apiKey); err != nil {
		return "", err
	}
	token := strings.TrimSpace(current.WebhookToken)
	if rotate || token == "" {
		generated, err := integrations.NewWebhookToken()
		if err != nil {
			return "", err
		}
		token = generated
	}
	enabled := true
	if _, err := a.Integrations.Update(ctx, integrations.Update{
		EmbyEnabled: &enabled, EmbyURL: baseURL, EmbyAPIKey: apiKey, EmbyWebhookToken: token,
	}); err != nil {
		return "", err
	}
	return token, nil
}

// EmbyStatus reports the three operator-visible states without exposing the
// inbound token. "active" requires a real callback accepted while the current
// URL and token were in force; the verification is stored with the settings and
// cleared whenever either changes, so a rotated token or a different server
// falls back to awaiting_callback. It never queries the database, so a routine
// settings read costs nothing extra and stays off entirely when Emby is
// disabled.
func (a *App) EmbyStatus() string {
	if !a.EmbyConfigured() {
		return "unconfigured"
	}
	if !a.EmbyWebhookEnabled() {
		// The connection works but the inbound token has not been provisioned
		// yet, so no callback can possibly have verified it.
		return "awaiting_callback"
	}
	if a.Integrations == nil {
		return "awaiting_callback"
	}
	fingerprint, at := a.Integrations.EmbyWebhookVerification()
	if fingerprint != "" && fingerprint == a.embyWebhookFingerprint() && !at.IsZero() {
		return "active"
	}
	return "awaiting_callback"
}

func (a *App) EmbyLastWebhookEventAt() *time.Time {
	if a.Integrations == nil || a.EmbyStatus() != "active" {
		return nil
	}
	_, at := a.Integrations.EmbyWebhookVerification()
	if at.IsZero() {
		return nil
	}
	return &at
}

func (a *App) embyWebhookFingerprint() string {
	if a == nil {
		return ""
	}
	effective := a.EffectiveEmbySettings()
	return integrations.EmbyWebhookFingerprint(effective.BaseURL, effective.WebhookToken)
}

// markEmbyWebhookVerified records that a callback for the current configuration
// was accepted. It runs after the business effects, so a client that disconnects
// mid-response still leaves the console showing a verified callback.
func (a *App) markEmbyWebhookVerified(ctx context.Context) {
	if a == nil || a.Integrations == nil {
		return
	}
	fingerprint := a.embyWebhookFingerprint()
	if fingerprint == "" {
		return
	}
	if err := a.Integrations.MarkEmbyWebhookVerified(context.WithoutCancel(ctx), fingerprint, time.Now().UTC()); err != nil {
		a.Logger.Warn("record Emby webhook verification failed", "error", proxy.RedactText(err.Error()))
	}
}

func (a *App) EmbyClient() (*emby.Client, error) {
	effective := a.EffectiveEmbySettings()
	if !effective.Enabled {
		return nil, errors.New("Emby integration is disabled")
	}
	client := emby.New(a.Fetcher, effective.BaseURL, effective.APIKey, effective.UserID)
	if !client.Configured() {
		return nil, errors.New("Emby URL and API key are not configured")
	}
	return client, nil
}

// EmbyConfigured reports whether Emby sync can run: the optional integration is
// enabled and both the base URL and API key are present. The console uses this
// to keep Emby controls separate from, and hidden unless ready, the local
// SECAR resource-library statistics, which never depend on Emby.
func (a *App) EmbyConfigured() bool {
	if a == nil {
		return false
	}
	effective := a.EffectiveEmbySettings()
	return effective.Enabled && strings.TrimSpace(effective.BaseURL) != "" &&
		strings.TrimSpace(effective.APIKey) != ""
}

type EmbySyncResult struct {
	Run            store.EmbySyncRun `json:"run"`
	Stats          domain.EmbyStats  `json:"stats"`
	AutoPushed     int               `json:"auto_pushed"`
	AutoPushFailed int               `json:"auto_push_failed"`
	BreakerTripped bool              `json:"breaker_tripped,omitempty"`
}

func (a *App) StartEmbySync() (*tasks.Operation, error) {
	return a.Tasks.Start("emby:sync", "emby_sync", "同步 Emby 媒体库", 30*time.Minute,
		func(ctx context.Context, _ func(int, string)) (any, error) {
			return a.SyncEmby(ctx)
		})
}

func (a *App) SyncEmby(ctx context.Context) (*EmbySyncResult, error) {
	client, err := a.EmbyClient()
	if err != nil {
		return nil, err
	}
	run := &store.EmbySyncRun{Status: "running", StartedAt: time.Now().UTC()}
	if err := a.Store.CreateEmbySyncRun(ctx, run); err != nil {
		return nil, err
	}
	finish := func(cause error) (*EmbySyncResult, error) {
		finished := time.Now().UTC()
		run.FinishedAt = &finished
		if cause != nil {
			if run.Status == "" || run.Status == "running" {
				run.Status = "failed"
			}
			run.Error = proxy.RedactText(cause.Error())
		} else if run.Status == "" || run.Status == "running" {
			run.Status = "completed"
		}
		_ = a.Store.FinishEmbySyncRun(context.WithoutCancel(ctx), run)
		stats, _ := a.Store.EmbyStats(context.WithoutCancel(ctx))
		return &EmbySyncResult{Run: *run, Stats: stats}, cause
	}

	libraryIDs := a.embyLibraryIDs()
	run.ScopeKnown = true
	successfulLibraries := []string{}
	scanErrors := 0
	totalHint := 0
	var ingestErr error
	autoPushed := 0
	autoPushFailed := 0
	report := func(read, total int) {
		if total > totalHint {
			totalHint = total
		}
		tasks.Report(ctx, 5+min(35, read*35/max(1, total)), fmt.Sprintf("已读取 Emby 条目 %d/%d", read, total))
	}
	// processItem persists one item as soon as its page is parsed. No slice of
	// the library is retained, so memory stays bounded by the Emby page size
	// instead of the library size.
	processItem := func(item emby.Item) error {
		if strings.TrimSpace(item.ID) == "" {
			return nil
		}
		linked, recordErr := a.recordEmbyItem(ctx, item, embyRecordOptions{
			Source: "sync", SyncRunID: run.ID, EmitEvents: true,
		})
		if recordErr != nil {
			// A persistence failure aborts the whole run; it must never be
			// mistaken for one library failing to scan.
			ingestErr = recordErr
			return recordErr
		}
		run.Scanned++
		if linked.Created {
			run.CreatedMovies++
		}
		if item.Code != "" {
			run.Matched++
		}
		switch linked.Event {
		case "added":
			run.AddedItems++
		case "updated":
			run.UpdatedItems++
		}
		if linked.Linked {
			pushed, failed := a.autoPushEmbyMovie(ctx, linked.MovieID)
			autoPushed += pushed
			autoPushFailed += failed
		}
		if linked.Item != nil && (linked.Event == "added" || linked.Event == "updated") {
			a.handleEmbyArrivalForSubscriptions(ctx, linked.Item)
			a.VerifyPendingUpgradesOnEmbyArrival(ctx, linked.Item)
		}
		if run.Scanned%10 == 0 {
			tasks.Report(ctx, 40+min(50, run.Scanned*50/max(1, totalHint)), fmt.Sprintf("已同步 %d 项，匹配 %d 项",
				run.Scanned, run.Matched))
		}
		return nil
	}
	scanLibrary := func(libraryID string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		tasks.Report(ctx, 6, "正在扫描 Emby 媒体库 "+libraryID)
		return client.ScanLibraryStream(ctx, libraryID, 0, report, func(item emby.Item) error {
			if libraryID != "" {
				item.LibraryID = libraryID
			}
			return processItem(item)
		})
	}
	if len(libraryIDs) > 0 {
		for _, libraryID := range libraryIDs {
			if scanErr := scanLibrary(libraryID); scanErr != nil {
				if ingestErr != nil {
					return finish(ingestErr)
				}
				if ctx.Err() != nil {
					// Cancellation/timeout must stop the run instead of being
					// reported as a partial library scan.
					return finish(scanErr)
				}
				scanErrors++
				a.Logger.Warn("Emby library scan failed", "library_id", libraryID,
					"error", proxy.RedactText(scanErr.Error()))
				continue
			}
			successfulLibraries = append(successfulLibraries, libraryID)
		}
		if scanErrors > 0 && scanErrors == len(libraryIDs) {
			return finish(errors.New("all configured Emby libraries failed to scan"))
		}
	} else {
		tasks.Report(ctx, 5, "正在读取 Emby 媒体库")
		if scanErr := scanLibrary(""); scanErr != nil {
			if ingestErr != nil {
				return finish(ingestErr)
			}
			return finish(scanErr)
		}
	}
	// A partial scan is never a baseline: it records only completed libraries
	// and its status keeps the next run from trusting it.
	run.LibraryIDs = append([]string(nil), successfulLibraries...)

	breaker := false
	var finalErr error
	if scanErrors > 0 {
		run.Status = "partial"
		finalErr = fmt.Errorf("%d/%d Emby libraries failed to scan; removal detection skipped",
			scanErrors, len(libraryIDs))
	} else if ctx.Err() == nil {
		// Full-diff removal detection. Only a complete, error-free scan may mark
		// anything removed; a partial scan would look like the whole library vanished.
		activeBefore, countErr := a.Store.ActiveEmbyItemCount(ctx)
		if countErr != nil {
			return finish(countErr)
		}
		previousScope, previousKnown, hasPrevious, scopeErr := a.Store.PreviousCompletedEmbySyncLibraries(ctx, run.ID)
		if scopeErr != nil {
			return finish(scopeErr)
		}
		currentScope := a.embyLibraryIDs()
		configChanged := !a.EmbyConfigured() || !sameStringSet(currentScope, libraryIDs)
		candidates, candidateErr := a.Store.CountEmbyItemsNotInRun(ctx, run.ID, successfulLibraries, run.StartedAt)
		if candidateErr != nil {
			return finish(candidateErr)
		}
		if reason := embyRemovalDeferralReason(run.Scanned, activeBefore, candidates,
			previousScope, previousKnown, hasPrevious, configChanged, successfulLibraries); reason != "" {
			// Never delete history because Emby returned nothing, because the
			// scanned library scope is unknown or changed, because the
			// configuration changed mid-run, or because an implausibly large
			// share of the library vanished in one pass.
			breaker = true
			a.Logger.Warn("Emby sync deferred removal detection",
				"reason", reason, "active_items", activeBefore,
				"candidates", candidates, "run", run.ID)
		} else {
			removed, removeErr := a.Store.MarkEmbyItemsRemovedExcept(ctx, run.ID,
				successfulLibraries, run.StartedAt, time.Now().UTC(), "user_deleted")
			if removeErr != nil {
				return finish(removeErr)
			}
			run.RemovedItems = len(removed)
			for index := range removed {
				item := removed[index]
				cause := "user_deleted"
				if a.ConsumeEmbyDeleteExpectation(item.EmbyID) {
					cause = "upgrade_cleanup"
					_ = a.Store.SetEmbyItemRemovalCause(ctx, item.EmbyID, cause)
				}
				a.recordEmbyEvent(ctx, &domain.EmbyEvent{
					EmbyID: item.EmbyID, MovieID: item.MovieID, Code: item.Code,
					EventType: "removed", Source: "sync", Cause: cause,
					Path: item.Path, OldTier: item.VersionTier, NewTier: 0,
					CreatedAt: time.Now().UTC(),
				})
				if cause == "user_deleted" {
					a.handleEmbyRemovalForSubscriptions(ctx, &removed[index])
				}
			}
		}
	}

	tasks.Report(ctx, 98, fmt.Sprintf("Emby 同步完成：处理 %d 项，新增 %d 部影片，自动推送失败 %d 项",
		run.Scanned, run.CreatedMovies, autoPushFailed))
	result, finishErr := finish(finalErr)
	if result != nil {
		result.AutoPushed = autoPushed
		result.AutoPushFailed = autoPushFailed
		result.BreakerTripped = breaker
	}
	return result, finishErr
}

func embyEmptyScanShouldTrip(scanned, activeBefore int) bool {
	return scanned == 0 && activeBefore > 0
}

// embyRemovalDeferralReason decides whether a completed reconciliation may mark
// untouched items as removed. It returns a short reason when removal must be
// deferred and "" when the pass is trustworthy. Every uncertain case errs
// toward keeping history: an empty scan, a first run without a baseline, a
// changed library scope, or a mass disappearance that looks like a bad scan.
func embyRemovalDeferralReason(scanned, activeBefore, candidates int, previousScope []string, previousScopeKnown, hasPrevious, configChanged bool, currentScope []string) string {
	if embyEmptyScanShouldTrip(scanned, activeBefore) {
		return "empty_scan"
	}
	if !hasPrevious {
		return "no_baseline"
	}
	if !previousScopeKnown {
		// Rows written before the scope column existed recorded no scope. An
		// empty list there cannot be read as "scanned every library".
		return "unknown_baseline_scope"
	}
	if configChanged {
		return "config_changed"
	}
	if !sameStringSet(previousScope, currentScope) {
		return "library_scope_changed"
	}
	// Defer when more than a quarter of a sizeable library would be removed at
	// once; a real user deletion of that scale can still be reconciled by hand.
	if activeBefore >= 20 && candidates*4 > activeBefore {
		return "anomalous_decrease"
	}
	return ""
}

func sameStringSet(a, b []string) bool {
	left := normalizedStringSet(a)
	right := normalizedStringSet(b)
	if len(left) != len(right) {
		return false
	}
	for value := range left {
		if !right[value] {
			return false
		}
	}
	return true
}

func normalizedStringSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			set[trimmed] = true
		}
	}
	return set
}

func (a *App) embyLibraryIDs() []string {
	if a.Integrations == nil {
		return nil
	}
	return a.Integrations.Settings().EmbyLibraryIDs
}

// ErrEmbyWebhookIgnored marks events the webhook intentionally skips (test
// events and non-movie items). The HTTP layer maps it to 200 + ignored rather
// than a 500, because a test event from the Emby UI is not a server failure.
var ErrEmbyWebhookIgnored = errors.New("Emby webhook event ignored")

func (a *App) IngestEmbyWebhook(ctx context.Context, event *emby.WebhookEvent) (*domain.EmbyItem, error) {
	if event == nil {
		return nil, errors.New("Emby webhook event is required")
	}
	item := event.Item
	if strings.TrimSpace(item.ID) == "" {
		return nil, fmt.Errorf("%w: item has no id (test event)", ErrEmbyWebhookIgnored)
	}
	if !embyWebhookItemSupported(item) {
		return nil, fmt.Errorf("%w: item type is not a movie", ErrEmbyWebhookIgnored)
	}
	// Duplicate callbacks for one item can arrive concurrently. recordEmbyItem
	// reads the previous snapshot before it upserts, so without this stripe two
	// requests could both observe the pre-update state and repeat the real
	// business effects (subscription follow-up, upgrade verification, push).
	unlock := a.lockEmbyItem(item.ID)
	defer unlock()
	switch event.Kind() {
	case "removed":
		return a.handleEmbyItemRemoved(ctx, event, item)
	case "added", "updated":
		return a.handleEmbyItemArrived(ctx, event, item)
	default:
		return nil, fmt.Errorf("%w: event %q is not a library change", ErrEmbyWebhookIgnored, event.Kind())
	}
}

func (a *App) lockEmbyItem(embyID string) func() {
	sum := sha256.Sum256([]byte(strings.TrimSpace(embyID)))
	lock := &a.embyItemLocks[int(sum[0])%len(a.embyItemLocks)]
	lock.Lock()
	return lock.Unlock
}

// embyWebhookLibraryAllowed enforces the configured library scope for an
// inbound event. With no scope configured every library is monitored; with a
// scope configured an event whose library is missing or unknown is ignored
// instead of guessed into a monitored library.
func (a *App) embyWebhookLibraryAllowed(libraryID string) bool {
	scope := a.embyLibraryIDs()
	if len(scope) == 0 {
		return true
	}
	libraryID = strings.TrimSpace(libraryID)
	return libraryID != "" && containsString(scope, libraryID)
}

func (a *App) handleEmbyItemRemoved(ctx context.Context, event *emby.WebhookEvent, item emby.Item) (*domain.EmbyItem, error) {
	libraryID := strings.TrimSpace(firstNonEmptyValue(item.LibraryID, event.Library.ID))
	if len(a.embyLibraryIDs()) > 0 {
		if libraryID == "" {
			// The callback may omit the library. Fall back to the stored
			// snapshot, but never remove an item whose scope cannot be proven.
			if stored, err := a.Store.EmbyItemByEmbyID(ctx, item.ID); err == nil && stored != nil {
				libraryID = strings.TrimSpace(stored.LibraryID)
			}
		}
		if !a.embyWebhookLibraryAllowed(libraryID) {
			return nil, fmt.Errorf("%w: library %q is not monitored", ErrEmbyWebhookIgnored, libraryID)
		}
	}
	cause := "user_deleted"
	if a.ConsumeEmbyDeleteExpectation(item.ID) {
		cause = "upgrade_cleanup"
	}
	removed, err := a.Store.MarkEmbyItemRemoved(ctx, item.ID, cause, time.Now().UTC())
	if errors.Is(err, store.ErrNotFound) {
		// Emby already forgot the item; nothing to mark and nothing to audit,
		// but the callback itself was authentic and in scope.
		a.markEmbyWebhookVerified(ctx)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a.markEmbyWebhookVerified(ctx)
	a.recordEmbyEvent(ctx, &domain.EmbyEvent{
		EmbyID: removed.EmbyID, MovieID: removed.MovieID, Code: removed.Code,
		EventType: "removed", Source: "webhook", Cause: cause,
		Path: removed.Path, OldTier: removed.VersionTier,
		CreatedAt: time.Now().UTC(),
	})
	if a.OnEmbyItemRemoved != nil {
		a.OnEmbyItemRemoved(ctx, removed)
	}
	if cause == "user_deleted" {
		a.handleEmbyRemovalForSubscriptions(ctx, removed)
	}
	return removed, nil
}

func (a *App) handleEmbyItemArrived(ctx context.Context, event *emby.WebhookEvent, item emby.Item) (*domain.EmbyItem, error) {
	if libraryID := strings.TrimSpace(firstNonEmptyValue(item.LibraryID, event.Library.ID)); libraryID != "" {
		item.LibraryID = libraryID
	}
	if !a.embyWebhookLibraryAllowed(item.LibraryID) {
		return nil, fmt.Errorf("%w: library %q is not monitored", ErrEmbyWebhookIgnored, item.LibraryID)
	}
	// A webhook payload is intentionally thin. When the API is configured, pull
	// the full item so MediaSources/Tags/Genres participate in classification;
	// on failure the webhook payload remains a safe degraded fallback.
	if client, err := a.EmbyClient(); err == nil {
		if full, fetchErr := client.ItemByID(ctx, item.ID); fetchErr == nil && full != nil {
			if full.LibraryID == "" {
				full.LibraryID = item.LibraryID
			}
			item = *full
		} else if fetchErr != nil {
			a.Logger.Warn("Emby webhook item enrichment failed",
				"emby_id", item.ID, "error", proxy.RedactText(fetchErr.Error()))
		}
	}
	// The enriched item can come from a different or unknown library than the
	// thin payload. Re-check the scope before any side effect so a detail
	// lookup can never smuggle an unmonitored item into the catalog.
	if !a.embyWebhookLibraryAllowed(item.LibraryID) {
		return nil, fmt.Errorf("%w: library %q is not monitored", ErrEmbyWebhookIgnored, item.LibraryID)
	}
	linked, err := a.recordEmbyItem(ctx, item, embyRecordOptions{
		Source: "webhook", EmitEvents: true,
	})
	if err != nil {
		return nil, err
	}
	if a.OnEmbyItemArrived != nil && linked.Item != nil && (linked.Event != "" || linked.Linked) {
		a.OnEmbyItemArrived(ctx, linked.Item)
	}
	// A repeated webhook for an unchanged item must not re-run subscription or
	// upgrade side effects; only a real add/update or a new movie link may.
	if linked.Item != nil && (linked.Event != "" || linked.Linked) {
		a.handleEmbyArrivalForSubscriptions(ctx, linked.Item)
		a.VerifyPendingUpgradesOnEmbyArrival(ctx, linked.Item)
	}
	if linked.Linked {
		a.autoPushEmbyMovie(ctx, linked.MovieID)
	}
	// A valid callback counts even when the item already existed with identical
	// content and no business effect fired: it still proves the current token
	// and server can reach this instance.
	a.markEmbyWebhookVerified(ctx)
	return linked.Item, nil
}

// embyWebhookItemSupported filters out series/episode/box sets, which carry no
// single movie code and would otherwise create junk catalog rows.
func embyWebhookItemSupported(item emby.Item) bool {
	kind := strings.ToLower(strings.TrimSpace(item.Type))
	switch kind {
	case "", "movie":
		return true
	default:
		return false
	}
}

type embyLinkResult struct {
	MovieID string
	Created bool
	Linked  bool
	Item    *domain.EmbyItem
	Event   string
}

type embyRecordOptions struct {
	Source     string
	SyncRunID  string
	EmitEvents bool
}

// linkEmbyItem keeps the original narrow entry point used by tests and older
// call sites: it links the item to a movie and stores the snapshot.
func (a *App) linkEmbyItem(ctx context.Context, item emby.Item) (embyLinkResult, error) {
	return a.recordEmbyItem(ctx, item, embyRecordOptions{})
}

// recordEmbyItem links an Emby item to a catalog movie, stores its version
// snapshot and emits an added/updated event when the library changed.
func (a *App) recordEmbyItem(ctx context.Context, item emby.Item, options embyRecordOptions) (embyLinkResult, error) {
	result := embyLinkResult{}
	previous, previousErr := a.Store.EmbyItemByEmbyID(ctx, item.ID)
	if previousErr != nil && !errors.Is(previousErr, store.ErrNotFound) {
		return result, previousErr
	}
	code := strings.TrimSpace(item.Code)
	var movie *domain.Movie
	createdMovie := false
	var err error
	if code != "" {
		movie, err = a.Store.MovieByCode(ctx, code)
		if errors.Is(err, store.ErrNotFound) {
			movie = &domain.Movie{
				NormalizedCode: code,
				Title:          fallbackTitle(item.Name, code),
				SourceID:       emby.SourceID,
				ExternalID:     item.ID,
				Metadata: map[string]any{
					"import": map[string]any{"source": "emby", "path": item.Path},
					"field_authorship": map[string]string{
						"title": "emby",
					},
				},
			}
			if err := a.Store.UpsertMovie(ctx, movie); err != nil {
				return result, err
			}
			createdMovie = true
			err = nil
		}
		if err != nil {
			return result, err
		}
	}

	record := &domain.EmbyItem{
		EmbyID:         item.ID,
		Name:           item.Name,
		Path:           item.Path,
		Code:           code,
		LibraryID:      item.LibraryID,
		ProviderIDs:    item.ProviderIDs,
		ProductionYear: item.ProductionYear,
		PremiereDate:   item.PremiereDate,
		DateCreated:    item.DateCreated,
		Tags:           item.Tags,
		Genres:         item.Genres,
		MediaSources:   domainMediaSources(item.MediaSources),
		IsStrm:         strings.HasSuffix(strings.ToLower(strings.TrimSpace(item.Path)), ".strm"),
		Status:         "active",
		LastSyncRunID:  options.SyncRunID,
	}
	profile := quality.ClassifyEmbyItem(*record)
	record.VersionTier = int(profile.Tier)
	record.VersionProfile = profileMap(profile)
	record.IsStrm = profile.IsStrm
	record.FileSize = embyFileSize(item)
	record.ContentFingerprint = embyContentFingerprint(item, int(profile.Tier))
	if movie != nil {
		record.MovieID = movie.ID
	}
	if err := a.Store.UpsertEmbyItem(ctx, record); err != nil {
		return result, err
	}
	// Compare the persisted snapshot, not the incoming payload: an upsert keeps
	// richer data from a previous scan (tier, media sources), so the changelog
	// must reflect what the library actually holds after the merge.
	stored, storeErr := a.Store.EmbyItemByEmbyID(ctx, item.ID)
	if storeErr != nil || stored == nil {
		stored = record
	}

	if options.EmitEvents {
		eventType := ""
		oldTier := 0
		if previous == nil || previous.Status == "removed" || previous.Status == "" {
			eventType = "added"
		} else if previous.ContentFingerprint != stored.ContentFingerprint || previous.VersionTier != stored.VersionTier {
			eventType = "updated"
			oldTier = previous.VersionTier
		}
		if eventType != "" {
			a.recordEmbyEvent(ctx, &domain.EmbyEvent{
				EmbyID: stored.EmbyID, MovieID: stored.MovieID, Code: stored.Code,
				EventType: eventType, Source: options.Source,
				Path: stored.Path, OldTier: oldTier, NewTier: stored.VersionTier,
				Details: map[string]any{
					"version_label": quality.TierLabel(quality.Tier(stored.VersionTier)),
					"is_strm":       stored.IsStrm,
				},
				CreatedAt: time.Now().UTC(),
			})
			result.Event = eventType
		}
	}

	result.Item = stored
	if movie != nil {
		result.MovieID = movie.ID
		result.Created = createdMovie
		result.Linked = previous == nil || previous.MovieID != movie.ID
	} else if previous != nil {
		result.MovieID = previous.MovieID
	}
	return result, nil
}

func (a *App) recordEmbyEvent(ctx context.Context, event *domain.EmbyEvent) {
	if event == nil || a.Store == nil {
		return
	}
	if err := a.Store.InsertEmbyEvent(ctx, event); err != nil {
		if a.Logger != nil {
			a.Logger.Warn("record Emby event failed", "error", proxy.RedactText(err.Error()))
		}
	}
}

func (a *App) autoPushEmbyMovie(ctx context.Context, movieID string) (int, int) {
	if movieID == "" || !a.Config.Automation.PushAutoOnEmby {
		return 0, 0
	}
	plan, err := a.ApplyAutoPush(ctx, movieID)
	if err != nil {
		a.Logger.Warn("automatic Emby push failed", "movie_id", movieID,
			"error", proxy.RedactText(err.Error()))
		return 0, 1
	}
	return plan.Applied, plan.Failed
}

// RegisterEmbyDeleteExpectation remembers an item SECAR is about to delete as
// part of an upgrade. A later deletion webhook (or full-diff pass) then records
// the removal as an expected cleanup instead of a user deletion.
func (a *App) RegisterEmbyDeleteExpectation(embyID string) {
	embyID = strings.TrimSpace(embyID)
	if embyID == "" {
		return
	}
	a.embyExpectMu.Lock()
	defer a.embyExpectMu.Unlock()
	if a.embyExpectations == nil {
		a.embyExpectations = map[string]time.Time{}
	}
	a.embyExpectations[embyID] = time.Now().Add(embyDeleteExpectationTTL)
}

// ConsumeEmbyDeleteExpectation reports whether an expected cleanup covers this
// item and removes the entry so a single expectation cannot hide two events.
func (a *App) ConsumeEmbyDeleteExpectation(embyID string) bool {
	embyID = strings.TrimSpace(embyID)
	if embyID == "" {
		return false
	}
	a.embyExpectMu.Lock()
	defer a.embyExpectMu.Unlock()
	expiresAt, ok := a.embyExpectations[embyID]
	if !ok {
		return false
	}
	delete(a.embyExpectations, embyID)
	return time.Now().Before(expiresAt)
}

const embyDeleteExpectationTTL = 5 * time.Minute

func profileMap(profile quality.Profile) map[string]any {
	signals := profile.Signals
	if signals == nil {
		signals = []string{}
	}
	return map[string]any{
		"tier":          profile.Tier.String(),
		"tier_value":    int(profile.Tier),
		"tier_label":    quality.TierLabel(profile.Tier),
		"has_zh_sub":    profile.HasZhSub,
		"is_uncensored": profile.IsUncensored,
		"is_strm":       profile.IsStrm,
		"resolution":    profile.Resolution,
		"signals":       signals,
	}
}

func domainMediaSources(sources []emby.MediaSource) []domain.EmbyMediaSource {
	if len(sources) == 0 {
		return nil
	}
	out := make([]domain.EmbyMediaSource, 0, len(sources))
	for _, source := range sources {
		streams := make([]domain.EmbyMediaStream, 0, len(source.MediaStreams))
		for _, stream := range source.MediaStreams {
			streams = append(streams, domain.EmbyMediaStream{
				Type: stream.Type, Codec: stream.Codec, Language: stream.Language,
				Title: stream.Title, DisplayTitle: stream.DisplayTitle,
				Width: stream.Width, Height: stream.Height, IsExternal: stream.IsExternal,
			})
		}
		out = append(out, domain.EmbyMediaSource{
			ID: source.ID, Name: source.Name, Path: source.Path, Size: source.Size,
			Container: source.Container, MediaStreams: streams,
		})
	}
	return out
}

func embyFileSize(item emby.Item) int64 {
	var size int64
	for _, source := range item.MediaSources {
		if source.Size > 0 {
			size += source.Size
		}
	}
	return size
}

// embyContentFingerprint hashes the path, size, tier and the sorted media
// source paths/sizes, so a rename, upgrade or replacement is detected even when
// the Emby item id stays the same.
func embyContentFingerprint(item emby.Item, tier int) string {
	sources := make([]string, 0, len(item.MediaSources))
	var size int64
	for _, source := range item.MediaSources {
		sources = append(sources, source.Path+"\x1f"+strconv.FormatInt(source.Size, 10))
		if source.Size > 0 {
			size += source.Size
		}
	}
	sort.Strings(sources)
	builder := strings.Builder{}
	builder.WriteString(item.Path)
	builder.WriteByte(0)
	builder.WriteString(strings.Join(sources, "\n"))
	builder.WriteByte(0)
	builder.WriteString(strconv.FormatInt(size, 10))
	builder.WriteByte(0)
	builder.WriteString(strconv.Itoa(tier))
	sum := sha256.Sum256([]byte(builder.String()))
	return hex.EncodeToString(sum[:])
}

func fallbackTitle(name, code string) string {
	if strings.TrimSpace(name) != "" {
		return name
	}
	if strings.TrimSpace(code) != "" {
		return code
	}
	return "Emby movie"
}

func firstNonEmptyValue(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func containsString(values []string, wanted string) bool {
	wanted = strings.TrimSpace(wanted)
	for _, value := range values {
		if strings.TrimSpace(value) == wanted {
			return true
		}
	}
	return false
}
