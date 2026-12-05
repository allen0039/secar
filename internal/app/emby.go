package app

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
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
	return a.effectiveEmbySettings(a.Integrations.Settings())
}

// effectiveEmbySettings merges one already-read settings snapshot over the
// bootstrap config. Callers that must not splice two different manager reads
// together use this instead of calling EffectiveEmbySettings repeatedly.
func (a *App) effectiveEmbySettings(settings integrations.Settings) config.Emby {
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

// embyScopeSnapshot is a consistent view of the Emby connection and monitored
// library scope. A sync captures it once so every page, scope check and removal
// candidate is evaluated against the same connection even if the settings are
// edited while the run is in progress.
type embyScopeSnapshot struct {
	settings    config.Emby
	fingerprint string
	libraryIDs  []string
	// configGeneration is the operational settings period the snapshot was
	// taken in. Baseline readiness requires a trusted scan from this exact
	// period, so switching connection or scope and back does not reuse an old
	// scan.
	configGeneration int64
	configured       bool
}

func (a *App) embyScopeSnapshot() embyScopeSnapshot {
	snapshot := embyScopeSnapshot{}
	if a == nil {
		return snapshot
	}
	if a.Integrations == nil {
		snapshot.settings = a.Config.Emby
	} else {
		// Read the manager exactly once. Reading EffectiveEmbySettings and the
		// library list separately could splice two different settings versions
		// (URL from one save, scope from the next) into one snapshot.
		settings := a.Integrations.Settings()
		snapshot.settings = a.effectiveEmbySettings(settings)
		snapshot.libraryIDs = append([]string(nil), settings.EmbyLibraryIDs...)
		snapshot.configGeneration = settings.EmbyConfigGeneration
	}
	snapshot.fingerprint = embyConnectionFingerprint(snapshot.settings)
	snapshot.configured = snapshot.settings.Enabled &&
		strings.TrimSpace(snapshot.settings.BaseURL) != "" &&
		strings.TrimSpace(snapshot.settings.APIKey) != ""
	return snapshot
}

// embyConnectionFingerprint hashes the connection identity (URL, API key and
// user) so a baseline or item observed by one server/account is never trusted
// for another. The hash is not reversible and never stores the URL or key.
func embyConnectionFingerprint(settings config.Emby) string {
	baseURL := strings.TrimRight(strings.TrimSpace(settings.BaseURL), "/")
	apiKey := strings.TrimSpace(settings.APIKey)
	if baseURL == "" || apiKey == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(baseURL + "\x00" + apiKey + "\x00" + strings.TrimSpace(settings.UserID)))
	return hex.EncodeToString(sum[:])
}

func (s embyScopeSnapshot) client(fetcher emby.Fetcher) *emby.Client {
	return emby.New(fetcher, s.settings.BaseURL, s.settings.APIKey, s.settings.UserID)
}

func (s embyScopeSnapshot) libraryAllowed(libraryID string) bool {
	if len(s.libraryIDs) == 0 {
		return true
	}
	libraryID = strings.TrimSpace(libraryID)
	return libraryID != "" && containsString(s.libraryIDs, libraryID)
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

// markEmbyWebhookVerified records that a callback authenticated for the given
// fingerprint was accepted. The fingerprint is captured while the request token
// is validated, so a rotation in the middle of the business effects cannot mark
// the newly issued token as already verified. The fingerprint is re-checked
// against the live settings and the settings write is bounded.
func (a *App) markEmbyWebhookVerified(ctx context.Context, fingerprint string) {
	if a == nil || a.Integrations == nil {
		return
	}
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" || a.embyWebhookFingerprint() != fingerprint {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := a.Integrations.MarkEmbyWebhookVerified(writeCtx, fingerprint, time.Now().UTC()); err != nil {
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

// EmbyConnectionFingerprint returns the opaque identity of the currently
// effective Emby connection. Tests and diagnostics use it to attribute stored
// items without knowing the URL or API key.
func (a *App) EmbyConnectionFingerprint() string {
	return a.embyScopeSnapshot().fingerprint
}

// EmbyLibraryScope returns a copy of the currently monitored library ids. It is
// exported so API-level fixtures can bind cleanup snapshots the same way the
// app does, without reading settings twice.
func (a *App) EmbyLibraryScope() []string {
	return append([]string(nil), a.embyScopeSnapshot().libraryIDs...)
}

// EmbyConfigGeneration returns the current operational Emby configuration
// period. Fixtures and diagnostics use it to attribute a trusted baseline.
func (a *App) EmbyConfigGeneration() int64 {
	return a.embyScopeSnapshot().configGeneration
}

// ActiveEmbyItemsForMovie returns the active Emby snapshots that belong to the
// current connection and monitored scope. Operational decisions (subscriptions,
// upgrade cleanup) must use this instead of the historical, unfiltered store
// read: after an A→B switch, A's active rows are retained for history but say
// nothing about what B's library contains. A disabled or unconfigured
// integration has no operational evidence at all.
func (a *App) ActiveEmbyItemsForMovie(ctx context.Context, movieID string) ([]domain.EmbyItem, error) {
	return a.activeEmbyItemsForMovie(ctx, movieID, a.embyScopeSnapshot())
}

func (a *App) activeEmbyItemsForMovie(ctx context.Context, movieID string, scope embyScopeSnapshot) ([]domain.EmbyItem, error) {
	if !scope.configured || scope.fingerprint == "" {
		return nil, nil
	}
	return a.Store.EmbyItemsForMovieInScope(ctx, movieID, scope.fingerprint, scope.libraryIDs)
}

// embyEvaluationScope couples one settings snapshot with the baseline readiness
// computed from that same snapshot. A subscription batch captures it once so an
// active-item read and the "confirmed absent" decision can never be stitched
// together from two different configurations.
type embyEvaluationScope struct {
	scope          embyScopeSnapshot
	baselineReady  bool
	baselineReason string
}

func (a *App) embyEvaluationSnapshot(ctx context.Context) embyEvaluationScope {
	scope := a.embyScopeSnapshot()
	ready, reason := a.embyBaselineReady(ctx, scope)
	return embyEvaluationScope{scope: scope, baselineReady: ready, baselineReason: reason}
}

// EmbyScopeBaselineReady reports whether the enabled Emby connection has a
// trusted complete scan for exactly its current configuration period and
// library scope. Until one exists, an empty scoped lookup only means "not
// observed yet": subscriptions must not treat it as proof that the movie is
// absent. A disabled integration is always ready because it imposes no
// Emby-based decision.
func (a *App) EmbyScopeBaselineReady(ctx context.Context) (bool, string) {
	return a.embyBaselineReady(ctx, a.embyScopeSnapshot())
}

func (a *App) embyBaselineReady(ctx context.Context, snapshot embyScopeSnapshot) (bool, string) {
	if a == nil {
		return true, ""
	}
	if !snapshot.configured {
		return true, ""
	}
	if snapshot.fingerprint == "" {
		return false, "emby_baseline_pending"
	}
	ready, err := a.Store.HasTrustedEmbyBaseline(ctx, snapshot.fingerprint,
		snapshot.libraryIDs, snapshot.configGeneration)
	if err != nil {
		// A failed check is not proof of absence; hold the automatic action.
		a.Logger.Warn("Emby baseline check failed", "error", proxy.RedactText(err.Error()))
		return false, "emby_baseline_check_failed"
	}
	if !ready {
		return false, "emby_baseline_pending"
	}
	return true, ""
}

// EmbyMovieInLibrary reports whether the current connection has an active item
// for the movie inside the monitored scope.
func (a *App) EmbyMovieInLibrary(ctx context.Context, movieID string) (bool, error) {
	snapshot := a.embyScopeSnapshot()
	if !snapshot.configured || snapshot.fingerprint == "" {
		return false, nil
	}
	return a.Store.EmbyInLibraryInScope(ctx, movieID, snapshot.fingerprint, snapshot.libraryIDs)
}

// ActiveEmbyItemsByCode is the code-based counterpart used when a snapshot has
// no movie link yet.
func (a *App) ActiveEmbyItemsByCode(ctx context.Context, code string) ([]domain.EmbyItem, error) {
	if strings.TrimSpace(code) == "" {
		return nil, nil
	}
	snapshot := a.embyScopeSnapshot()
	if !snapshot.configured || snapshot.fingerprint == "" {
		return nil, nil
	}
	items, err := a.Store.ListEmbyItemsInScope(ctx, snapshot.fingerprint, snapshot.libraryIDs, 1000)
	if err != nil {
		return nil, err
	}
	out := []domain.EmbyItem{}
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.Code), strings.TrimSpace(code)) {
			out = append(out, item)
		}
	}
	return out, nil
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

// errEmbyScopeChangedDuringScan aborts a library scan whose captured
// configuration period stopped being current between pages. The page belongs to
// the old period, so it must neither persist items nor count as a baseline.
var errEmbyScopeChangedDuringScan = errors.New("Emby configuration changed during scan")

func (a *App) SyncEmby(ctx context.Context) (*EmbySyncResult, error) {
	// Capture the connection and scope once. Every page, item write and removal
	// decision below uses this snapshot, so an edit during the run cannot make
	// a scan of one server reconcile rows from another.
	snapshot := a.embyScopeSnapshot()
	if !snapshot.configured {
		return nil, errors.New("Emby URL and API key are not configured")
	}
	client := snapshot.client(a.Fetcher)
	run := &store.EmbySyncRun{
		Status: "running", StartedAt: time.Now().UTC(),
		ConnectionFingerprint: snapshot.fingerprint,
		ConfigGeneration:      snapshot.configGeneration,
	}
	if err := a.Store.CreateEmbySyncRun(ctx, run); err != nil {
		return nil, err
	}
	// A scan whose result looks implausible (empty while the scope has known
	// items, or a mass disappearance) may still finish as "completed", but it
	// must never become the trusted baseline that turns an empty read into
	// "confirmed absent".
	baselineUnreliable := false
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
		run.TrustedBaseline = cause == nil && run.Status == "completed" && !baselineUnreliable
		_ = a.Store.FinishEmbySyncRun(context.WithoutCancel(ctx), run)
		stats, _ := a.Store.EmbyStats(context.WithoutCancel(ctx))
		return &EmbySyncResult{Run: *run, Stats: stats}, cause
	}

	libraryIDs := append([]string(nil), snapshot.libraryIDs...)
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
		// The page was produced under the captured configuration period. If the
		// settings changed while the run is in flight — even A→B→A, where the
		// fingerprint and scope look the same again — this stale page must not
		// keep writing rows for the current period.
		if !a.embyScopeStillCurrent(snapshot) {
			return errEmbyScopeChangedDuringScan
		}
		if strings.TrimSpace(item.ID) == "" {
			// ScanLibraryStream already rejects this, but keep the persistence
			// path defensive: a row without an id cannot be attributed or
			// reconciled and must not be counted as scanned.
			return errors.New("Emby library returned an item without an id")
		}
		unlock := a.lockEmbyItem(item.ID)
		defer unlock()
		linked, recordErr := a.recordEmbyItem(ctx, item, embyRecordOptions{
			Source: "sync", SyncRunID: run.ID, EmitEvents: true,
			ConnectionFingerprint: snapshot.fingerprint, ScanStartedAt: run.StartedAt,
		})
		if recordErr != nil {
			// A persistence failure aborts the whole run; it must never be
			// mistaken for one library failing to scan.
			ingestErr = recordErr
			return recordErr
		}
		run.Scanned++
		if linked.Stale {
			// A webhook changed this row after the scan started; the page is an
			// old snapshot and must not resurrect it or repeat its effects.
			return nil
		}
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
				if errors.Is(scanErr, errEmbyScopeChangedDuringScan) {
					run.Status = "partial"
					return finish(errors.New("Emby configuration changed during sync; the run is not a baseline"))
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
			if errors.Is(scanErr, errEmbyScopeChangedDuringScan) {
				run.Status = "partial"
				return finish(errors.New("Emby configuration changed during sync; the run is not a baseline"))
			}
			return finish(scanErr)
		}
	}
	// A partial scan is never a baseline: it records only completed libraries
	// and its status keeps the next run from trusting it.
	run.LibraryIDs = append([]string(nil), successfulLibraries...)

	breaker := false
	var finalErr error
	configChanged := !a.embyScopeStillCurrent(snapshot)
	switch {
	case scanErrors > 0:
		run.Status = "partial"
		finalErr = fmt.Errorf("%d/%d Emby libraries failed to scan; removal detection skipped",
			scanErrors, len(libraryIDs))
	case configChanged:
		// The operator disabled the integration or changed URL/account/scope
		// while the scan ran. Items written before the change belong to the old
		// snapshot, so this run cannot become a trusted baseline.
		run.Status = "partial"
		finalErr = errors.New("Emby configuration changed during sync; removal detection skipped and the run is not a baseline")
	case ctx.Err() != nil:
		// Cancellation is explicit even when it happens after the final page:
		// the scan was not allowed to finish, so it must not be recorded as a
		// completed baseline.
		run.Status = "partial"
		finalErr = fmt.Errorf("Emby sync canceled before removal detection: %w", ctx.Err())
	default:
		// Full-diff removal detection. Only a complete, error-free scan of the
		// same connection may mark anything removed; a partial scan would look
		// like the whole library vanished.
		activeBefore, countErr := a.Store.ActiveEmbyItemCountForConnection(
			ctx, snapshot.fingerprint, successfulLibraries)
		if countErr != nil {
			return finish(countErr)
		}
		previousRun, hasPrevious, scopeErr := a.Store.PreviousCompletedEmbySyncRun(ctx, run.ID)
		if scopeErr != nil {
			return finish(scopeErr)
		}
		previousScope := []string(nil)
		previousScopeKnown := false
		previousFingerprint := ""
		if previousRun != nil {
			previousScope = previousRun.LibraryIDs
			previousScopeKnown = previousRun.ScopeKnown
			previousFingerprint = previousRun.ConnectionFingerprint
		}
		candidates, candidateErr := a.Store.CountEmbyItemsNotInRunForConnection(ctx, run.ID,
			successfulLibraries, snapshot.fingerprint, run.StartedAt)
		if candidateErr != nil {
			return finish(candidateErr)
		}
		if reason := embyRemovalDeferralReason(run.Scanned, activeBefore, candidates,
			previousScope, previousScopeKnown, hasPrevious, previousFingerprint,
			snapshot.fingerprint, successfulLibraries); reason != "" {
			// Never delete history because Emby returned nothing, because the
			// scanned library scope or connection is unknown/changed, or because
			// an implausibly large share of the scanned scope vanished at once.
			breaker = true
			if reason == "empty_scan" || reason == "anomalous_decrease" {
				// The run itself is untrustworthy as a first baseline: an abnormal
				// empty page or mass disappearance cannot prove the library is
				// empty. A complete first scan of a new connection/scope is still a
				// valid baseline, so the other deferral reasons do not apply here.
				baselineUnreliable = true
			}
			a.Logger.Warn("Emby sync deferred removal detection",
				"reason", reason, "active_items", activeBefore,
				"candidates", candidates, "run", run.ID)
		} else {
			// The count queries above can run long enough for a settings save to
			// land. Confirm one last time immediately before the batch mutation so
			// rows are never marked removed under a configuration period that no
			// longer exists — including A→B→A, where the fingerprint and scope
			// match again but the generation does not.
			if !a.embyScopeStillCurrent(snapshot) {
				run.Status = "partial"
				finalErr = errors.New("Emby configuration changed during sync; removal detection skipped and the run is not a baseline")
				break
			}
			removed, removeErr := a.Store.MarkEmbyItemsRemovedExceptForConnection(ctx, run.ID,
				successfulLibraries, snapshot.fingerprint, run.StartedAt,
				time.Now().UTC(), "user_deleted")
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
// deferred and "" when the pass is trustworthy. The checks run in two layers:
// first whether the scan data itself is plausible (an empty scan or a mass
// disappearance), then whether this run has a comparable previous baseline to
// reconcile against. A first scan of a new connection/scope legitimately has no
// previous baseline and can still become one, but it must not be trusted when
// the scan itself looks like it lost most of a known library: the earlier
// baseline checks must never mask that anomaly.
func embyRemovalDeferralReason(scanned, activeBefore, candidates int, previousScope []string, previousScopeKnown, hasPrevious bool, previousFingerprint, currentFingerprint string, currentScope []string) string {
	if embyEmptyScanShouldTrip(scanned, activeBefore) {
		return "empty_scan"
	}
	// Defer when more than a quarter of a sizeable library would be removed at
	// once; a real user deletion of that scale can still be reconciled by hand.
	// This is about the scan's own evidence, so it is evaluated before the
	// previous-run comparisons below.
	if activeBefore >= 20 && candidates*4 > activeBefore {
		return "anomalous_decrease"
	}
	if !hasPrevious {
		return "no_baseline"
	}
	if !previousScopeKnown {
		// Rows written before the scope column existed recorded no scope. An
		// empty list there cannot be read as "scanned every library".
		return "unknown_baseline_scope"
	}
	if previousFingerprint == "" || currentFingerprint == "" || previousFingerprint != currentFingerprint {
		// The previous baseline was produced by another server/account (or an
		// older build that did not record one). Its inventory says nothing
		// about what the current connection should still see.
		return "connection_changed"
	}
	if !sameStringSet(previousScope, currentScope) {
		return "library_scope_changed"
	}
	return ""
}

// embyScopeStillCurrent reports whether the live settings still describe the
// captured connection, library scope and configuration period. Callback
// handlers use it again after any outbound lookup and immediately before
// persisting effects. The generation comparison matters even when the
// fingerprint and scope look identical: an A→B→A round trip returns to the same
// server but the scan/evidence captured in the old period must not keep writing.
func (a *App) embyScopeStillCurrent(snapshot embyScopeSnapshot) bool {
	live := a.embyScopeSnapshot()
	return live.configured == snapshot.configured &&
		live.fingerprint == snapshot.fingerprint &&
		live.configGeneration == snapshot.configGeneration &&
		sameStringSet(live.libraryIDs, snapshot.libraryIDs)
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
	return a.ingestEmbyWebhook(ctx, event, a.EmbyWebhookAuthSnapshot())
}

// EmbyWebhookAuth is the connection, scope and token material captured while an
// inbound callback's token was validated. Ingest uses this exact snapshot, so a
// settings save between authentication and the business effects can neither
// redirect them to another server nor splice in a newly read library scope.
type EmbyWebhookAuth struct {
	scope       embyScopeSnapshot
	token       string
	fingerprint string
}

// EmbyWebhookAuthSnapshot reads the runtime settings once and returns the
// authentication material for the webhook endpoint.
func (a *App) EmbyWebhookAuthSnapshot() EmbyWebhookAuth {
	auth := EmbyWebhookAuth{}
	if a == nil {
		return auth
	}
	auth.scope = a.embyScopeSnapshot()
	auth.token = strings.TrimSpace(auth.scope.settings.WebhookToken)
	auth.fingerprint = integrations.EmbyWebhookFingerprint(auth.scope.settings.BaseURL, auth.token)
	return auth
}

// Ready reports whether a callback can be accepted at all.
func (auth EmbyWebhookAuth) Ready() bool {
	return auth.scope.configured && auth.token != ""
}

// TokenMatches compares the supplied token in constant time.
func (auth EmbyWebhookAuth) TokenMatches(provided string) bool {
	if auth.token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(provided)), []byte(auth.token)) == 1
}

// IngestEmbyWebhookAuthenticated handles a callback authenticated with a
// specific snapshot. The snapshot is the one from the request that matched the
// token, not a later read of settings, so rotating the token or URL mid-request
// cannot mark the new configuration verified or apply effects to it.
func (a *App) IngestEmbyWebhookAuthenticated(ctx context.Context, event *emby.WebhookEvent, auth EmbyWebhookAuth) (*domain.EmbyItem, error) {
	return a.ingestEmbyWebhook(ctx, event, auth)
}

func (a *App) ingestEmbyWebhook(ctx context.Context, event *emby.WebhookEvent, auth EmbyWebhookAuth) (*domain.EmbyItem, error) {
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
	// Re-confirm immediately before any effect that the live configuration is
	// still the one this callback authenticated against. A changed connection
	// or scope means the event belongs to a configuration that is already gone;
	// acknowledging it is safer than applying it to the replacement. The check is
	// repeated after outbound enrichment and after the item stripe below,
	// because either can take long enough for an operator to save new settings.
	if !a.embyScopeStillCurrent(auth.scope) {
		return nil, fmt.Errorf("%w: Emby configuration changed during the callback", ErrEmbyWebhookIgnored)
	}
	snapshot := auth.scope
	authFingerprint := auth.fingerprint
	// Duplicate callbacks for one item can arrive concurrently. recordEmbyItem
	// reads the previous snapshot before it upserts, so without this stripe two
	// requests could both observe the pre-update state and repeat the real
	// business effects (subscription follow-up, upgrade verification, push).
	unlock := a.lockEmbyItem(item.ID)
	defer unlock()
	switch event.Kind() {
	case "removed":
		return a.handleEmbyItemRemoved(ctx, event, item, snapshot, authFingerprint)
	case "added", "updated":
		return a.handleEmbyItemArrived(ctx, event, item, snapshot, authFingerprint)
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

func (a *App) handleEmbyItemRemoved(ctx context.Context, event *emby.WebhookEvent, item emby.Item, snapshot embyScopeSnapshot, authFingerprint string) (*domain.EmbyItem, error) {
	claimed := strings.TrimSpace(firstNonEmptyValue(item.LibraryID, event.Library.ID))
	libraryID := claimed
	stored, storedErr := a.Store.EmbyItemByEmbyID(ctx, item.ID)
	if storedErr == nil && stored != nil {
		storedLibrary := strings.TrimSpace(stored.LibraryID)
		if claimed != "" && storedLibrary != "" && claimed != storedLibrary {
			// The callback and the saved row disagree about the library. A
			// removal claim cannot widen the known scope just because the
			// self-reported value is monitored.
			return nil, fmt.Errorf("%w: library claim %q conflicts with saved library %q",
				ErrEmbyWebhookIgnored, claimed, storedLibrary)
		}
		libraryID = firstNonEmptyValue(storedLibrary, claimed)
		// A removal callback from the current connection cannot delete a row
		// that was observed by a different server/account, even when the
		// library id happens to match. The row must first be re-observed by
		// the current connection (which refreshes its fingerprint).
		if stored.ConnectionFingerprint != "" && snapshot.fingerprint != "" &&
			stored.ConnectionFingerprint != snapshot.fingerprint {
			return nil, fmt.Errorf("%w: item belongs to a different Emby connection",
				ErrEmbyWebhookIgnored)
		}
	} else if storedErr != nil && !errors.Is(storedErr, store.ErrNotFound) {
		return nil, storedErr
	}
	if !snapshot.libraryAllowed(libraryID) {
		return nil, fmt.Errorf("%w: library %q is not monitored or unknown", ErrEmbyWebhookIgnored, libraryID)
	}
	// The stripe wait above can outlast a settings save. Re-check at the point of
	// preparation so a callback authenticated by the old connection never marks
	// a row under the replacement configuration.
	if !a.embyScopeStillCurrent(snapshot) {
		return nil, fmt.Errorf("%w: Emby configuration changed during the callback", ErrEmbyWebhookIgnored)
	}
	cause := "user_deleted"
	if a.ConsumeEmbyDeleteExpectation(item.ID) {
		cause = "upgrade_cleanup"
	}
	removed, err := a.Store.MarkEmbyItemRemoved(ctx, item.ID, cause, time.Now().UTC())
	if errors.Is(err, store.ErrNotFound) {
		// Emby already forgot the item; nothing to mark and nothing to audit,
		// but the callback itself was authentic and in scope.
		a.markEmbyWebhookVerified(ctx, authFingerprint)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a.markEmbyWebhookVerified(ctx, authFingerprint)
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

// resolveEmbyArrivalLibrary verifies which library actually contains an item.
// With a configured scope, proof must come from the documented ancestors
// endpoint: neither the item payload's LibraryId (not part of BaseItemDto) nor
// its ParentId nor the callback's self-reported Library.Id may admit an item.
// A failed lookup is returned as an error rather than silently treated as
// out-of-scope, so a transient connection or rate-limit failure produces an
// observable 5xx and Emby can retry instead of the event being dropped.
func (a *App) resolveEmbyArrivalLibrary(ctx context.Context, item emby.Item, snapshot embyScopeSnapshot) (string, bool, error) {
	if len(snapshot.libraryIDs) == 0 {
		return strings.TrimSpace(item.LibraryID), true, nil
	}
	if !snapshot.configured {
		return "", false, errors.New("Emby is not configured; cannot verify the item library scope")
	}
	ancestors, err := snapshot.client(a.Fetcher).AncestorIDs(ctx, item.ID)
	if err != nil {
		return "", false, fmt.Errorf("verify Emby item library scope: %w", err)
	}
	for _, ancestor := range ancestors {
		if containsString(snapshot.libraryIDs, ancestor) {
			return ancestor, true, nil
		}
	}
	return "", false, nil
}

func (a *App) handleEmbyItemArrived(ctx context.Context, event *emby.WebhookEvent, item emby.Item, snapshot embyScopeSnapshot, authFingerprint string) (*domain.EmbyItem, error) {
	// A webhook payload is intentionally thin. When the API is configured, pull
	// the full item so MediaSources/Tags/Genres participate in classification;
	// on failure the webhook payload remains a safe degraded fallback.
	if snapshot.configured {
		client := snapshot.client(a.Fetcher)
		if full, fetchErr := client.ItemByID(ctx, item.ID); fetchErr == nil && full != nil {
			// The detail endpoint does not provide a trustworthy library id;
			// LibraryID is populated only by the verified ancestor lookup below.
			item = *full
		} else if fetchErr != nil {
			a.Logger.Warn("Emby webhook item enrichment failed",
				"emby_id", item.ID, "error", proxy.RedactText(fetchErr.Error()))
		}
	}
	// Scope is decided from server-side ancestors, never from the request body.
	// A transient lookup failure aborts the callback instead of acknowledging
	// and dropping a real library event.
	libraryID, allowed, scopeErr := a.resolveEmbyArrivalLibrary(ctx, item, snapshot)
	if scopeErr != nil {
		return nil, scopeErr
	}
	if !allowed {
		return nil, fmt.Errorf("%w: library could not be verified against the monitored scope", ErrEmbyWebhookIgnored)
	}
	// The detail and ancestor requests above are outbound calls; a settings save
	// can land while they run. Re-check before the write and its side effects.
	if !a.embyScopeStillCurrent(snapshot) {
		return nil, fmt.Errorf("%w: Emby configuration changed during the callback", ErrEmbyWebhookIgnored)
	}
	item.LibraryID = libraryID
	linked, err := a.recordEmbyItem(ctx, item, embyRecordOptions{
		Source: "webhook", EmitEvents: true,
		ConnectionFingerprint: snapshot.fingerprint,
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
	a.markEmbyWebhookVerified(ctx, authFingerprint)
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
	// Stale reports that a scan snapshot lost a race with a newer webhook
	// update and was not persisted; the caller must not repeat its effects.
	Stale bool
}

type embyRecordOptions struct {
	Source                string
	SyncRunID             string
	EmitEvents            bool
	ConnectionFingerprint string
	// ScanStartedAt guards a scan snapshot against a webhook that changed the
	// same row after the scan began.
	ScanStartedAt time.Time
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
	if !options.ScanStartedAt.IsZero() && previous != nil &&
		!previous.UpdatedAt.Before(options.ScanStartedAt) {
		// A webhook changed this row after the scan started (for example a
		// removal). Do not create a movie or upsert an older snapshot; the
		// webhook state is newer and must win.
		result.Stale = true
		return result, nil
	}
	// A row previously observed by another Emby connection (or by a legacy build
	// that recorded no fingerprint) is not an earlier state of this observation.
	// It must not contribute a movie link, media sources, tier or changelog
	// comparison; the upsert replaces those actionable fields instead of
	// merging the other server's data into this connection.
	sameConnection := previous != nil && (options.ConnectionFingerprint == "" ||
		previous.ConnectionFingerprint == options.ConnectionFingerprint)
	if !sameConnection {
		previous = nil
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

		ConnectionFingerprint: options.ConnectionFingerprint,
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
	if !options.ScanStartedAt.IsZero() {
		applied, upsertErr := a.Store.UpsertEmbyItemScanned(ctx, record, options.ScanStartedAt)
		if upsertErr != nil {
			return result, upsertErr
		}
		if !applied {
			result.Stale = true
			return result, nil
		}
	} else if err := a.Store.UpsertEmbyItem(ctx, record); err != nil {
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
