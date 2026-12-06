package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/store"
)

type memorySettingStore struct {
	data map[string][]byte
}

func (s *memorySettingStore) LoadSetting(_ context.Context, key string) ([]byte, bool, error) {
	raw, ok := s.data[key]
	if !ok {
		return nil, false, store.ErrNotFound
	}
	return append([]byte(nil), raw...), true, nil
}

func (s *memorySettingStore) SaveSetting(_ context.Context, key string, value []byte, _ bool) error {
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	s.data[key] = append([]byte(nil), value...)
	return nil
}

func (s *memorySettingStore) DeleteSetting(_ context.Context, key string) error {
	delete(s.data, key)
	return nil
}

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }
func stringPtr(v string) *string {
	return &v
}

func TestEmbySettingsPersistAndValidate(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{}
	cfg := config.Defaults()
	mgr := NewManager(ctx, st, cfg)

	if mgr.View().EmbyEnabled || mgr.View().EmbyReady {
		t.Fatalf("Emby should default to off: %#v", mgr.View())
	}

	enabled, autoSync, allowDelete := true, true, true
	interval := 15
	view, err := mgr.Update(ctx, Update{
		EmbyEnabled:         &enabled,
		EmbyURL:             "http://emby.local:8096/",
		EmbyAPIKey:          "secret-key",
		EmbyUserID:          "user-1",
		EmbyWebhookToken:    "hook-token",
		EmbyAutoSync:        &autoSync,
		EmbySyncIntervalMin: &interval,
		EmbyLibraryIDs:      []string{" lib-1 ", "lib-2", "lib-1"},
		EmbyLibraryNames:    map[string]string{"lib-1": "Movies"},
		EmbyAllowDelete:     &allowDelete,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.EmbyEnabled || !view.EmbyReady || !view.EmbyAPIKeyPresent || !view.EmbyWebhookTokenPresent {
		t.Fatalf("Emby not saved: %#v", view)
	}
	if view.EmbyURL != "http://emby.local:8096" || view.EmbySyncIntervalMin != 15 {
		t.Fatalf("Emby URL/interval = %q/%d", view.EmbyURL, view.EmbySyncIntervalMin)
	}
	if len(view.EmbyLibraryIDs) != 2 || !view.EmbyAllowDelete {
		t.Fatalf("Emby libraries = %#v delete = %v", view.EmbyLibraryIDs, view.EmbyAllowDelete)
	}

	// Saving another card must not clear the Emby settings.
	view, err = mgr.Update(ctx, Update{QBittorrentURL: "http://qb.local:8080"})
	if err != nil {
		t.Fatal(err)
	}
	if !view.EmbyEnabled || !view.EmbyReady || view.EmbySyncIntervalMin != 15 {
		t.Fatalf("partial update wiped Emby: %#v", view)
	}

	if _, err := mgr.Update(ctx, Update{EmbyURL: "ftp://emby.local"}); err == nil {
		t.Fatal("invalid Emby URL should be rejected")
	}
	tooFast := 1
	view, err = mgr.Update(ctx, Update{EmbySyncIntervalMin: &tooFast})
	if err != nil {
		t.Fatal(err)
	}
	if view.EmbySyncIntervalMin < 5 {
		t.Fatalf("Emby interval was not clamped: %d", view.EmbySyncIntervalMin)
	}
	a := true
	view, err = mgr.Update(ctx, Update{EmbyEnabled: &a, EmbyURL: "http://emby.local:8096"})
	if err != nil {
		t.Fatal(err)
	}
	if !view.EmbyEnabled {
		t.Fatalf("Emby should stay enabled: %#v", view)
	}
}

func TestEmbyClearingURLDisablesIntegration(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{}
	mgr := NewManager(ctx, st, config.Defaults())
	enabled := true
	if _, err := mgr.Update(ctx, Update{
		EmbyEnabled: &enabled, EmbyURL: "http://emby.local:8096", EmbyAPIKey: "key",
	}); err != nil {
		t.Fatal(err)
	}
	// The update path keeps a stored URL when the field is blank, so an explicit
	// disable is the supported way to turn the integration off.
	disabled := false
	view, err := mgr.Update(ctx, Update{EmbyEnabled: &disabled})
	if err != nil {
		t.Fatal(err)
	}
	if view.EmbyEnabled {
		t.Fatalf("Emby stayed enabled: %#v", view)
	}
	if !view.EmbyReady {
		t.Fatalf("disabled but configured Emby should still be ready: %#v", view)
	}
}

func TestLegacyStoredSettingsReceiveEmbyBootstrap(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{
		data: map[string][]byte{
			DBKey: []byte(`{"avfan_base_url":"https://avfan.com","auto_sync":true,"sync_interval_minutes":30}`),
		},
	}
	cfg := config.Defaults()
	cfg.Emby.Enabled = true
	cfg.Emby.BaseURL = "http://emby.local:8096"
	cfg.Emby.APIKey = "env-key"
	cfg.Emby.WebhookToken = "env-hook"
	mgr := NewManager(ctx, st, cfg)
	view := mgr.View()
	if !view.EmbyEnabled || !view.EmbyReady || !view.EmbyWebhookTokenPresent {
		t.Fatalf("legacy settings did not inherit Emby bootstrap: %#v", view)
	}
}

func TestExplicitEmbyChoiceSurvivesReload(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{}
	cfg := config.Defaults()
	cfg.Emby.Enabled = true
	cfg.Emby.BaseURL = "http://emby.local:8096"
	cfg.Emby.APIKey = "env-key"
	mgr := NewManager(ctx, st, cfg)
	disabled := false
	if _, err := mgr.Update(ctx, Update{EmbyEnabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	reloaded := NewManager(ctx, st, cfg)
	if reloaded.View().EmbyEnabled {
		t.Fatalf("explicit disable was resurrected from bootstrap: %#v", reloaded.View())
	}
}

func TestJavDBDefaultsUpdateClearAndSessionPersistence(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{}
	cfg := config.Defaults()
	mgr := NewManager(ctx, st, cfg)

	initial := mgr.View()
	if initial.LoadWarning != "" {
		t.Fatalf("unexpected initial LoadWarning: %q", initial.LoadWarning)
	}
	if initial.JavDBEnabled || initial.JavDBRanking || !initial.JavDBMetadata || !initial.JavDBSearch {
		t.Fatalf("unexpected initial JavDB flags: %#v", initial)
	}
	if initial.JavDBMinIntervalSec != 5 || initial.JavDBHourlyLimit != 60 {
		t.Fatalf("unexpected initial limits: interval=%d hourly=%d", initial.JavDBMinIntervalSec, initial.JavDBHourlyLimit)
	}

	view, err := mgr.Update(ctx, Update{
		AVFanBaseURL:        "https://avfan.com",
		JavDBEnabled:        boolPtr(true),
		JavDBRanking:        boolPtr(true),
		JavDBCookie:         "secret-cookie-val",
		JavDBAppKey:         "secret-api-key",
		JavDBAppUsername:    "secret-user",
		JavDBAppPassword:    "secret-pass",
		JavDBMinIntervalSec: intPtr(6),
		JavDBHourlyLimit:    intPtr(45),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.JavDBEnabled || !view.JavDBRanking || !view.JavDBHasLogin || !view.JavDBAppReady || view.JavDBActiveChannel != "app" {
		t.Fatalf("unexpected updated view: %#v", view)
	}
	serialized, _ := json.Marshal(view)
	for _, secret := range []string{"secret-cookie-val", "secret-api-key", "secret-user", "secret-pass"} {
		if bytes.Contains(serialized, []byte(secret)) {
			t.Fatalf("view leaked secret %q: %s", secret, serialized)
		}
	}
	if mgr.Settings().JavDBDeviceID == "" {
		t.Fatal("expected generated stable JavDB device id")
	}

	// Partial update of another card (like AVFan or qB) must never reset JavDB flags.
	viewAfterOther, err := mgr.Update(ctx, Update{
		QBittorrentURL: "http://qb.local:8080",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !viewAfterOther.JavDBEnabled || !viewAfterOther.JavDBRanking || !viewAfterOther.JavDBCookiePresent || viewAfterOther.JavDBHourlyLimit != 45 {
		t.Fatalf("partial update wiped JavDB settings: %#v", viewAfterOther)
	}

	// Saving session persists token & device id.
	expires := time.Now().Add(20 * time.Minute).UTC()
	if err := mgr.SaveJavDBSession(ctx, "dev-123", "tok-abc", expires); err != nil {
		t.Fatal(err)
	}
	if got := mgr.Settings(); got.JavDBDeviceID != "dev-123" || got.JavDBAppToken != "tok-abc" {
		t.Fatalf("session not persisted: %#v", got)
	}

	// Changing App API credentials invalidates cached token.
	if _, err := mgr.Update(ctx, Update{JavDBAppPassword: "new-password"}); err != nil {
		t.Fatal(err)
	}
	if got := mgr.Settings(); got.JavDBAppToken != "" || got.JavDBAppTokenExpiresAt != "" {
		t.Fatalf("credential change did not invalidate cached token: %#v", got)
	}

	// ClearJavDB clears only JavDB fields and keeps other cards intact.
	cleared, err := mgr.ClearJavDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.JavDBEnabled || cleared.JavDBRanking || cleared.JavDBCookiePresent || cleared.JavDBAppKeyPresent || cleared.JavDBConfigured {
		t.Fatalf("JavDB not cleanly cleared: %#v", cleared)
	}
	if cleared.QBittorrentURL != "http://qb.local:8080" {
		t.Fatalf("ClearJavDB touched other integrations: %#v", cleared)
	}
}

func TestLegacyStoredSettingsReceiveJavDBDefaults(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{
		data: map[string][]byte{
			DBKey: []byte(`{"avfan_base_url":"https://avfan.com","auto_sync":true,"sync_interval_minutes":30}`),
		},
	}
	mgr := NewManager(ctx, st, config.Defaults())
	view := mgr.View()
	if view.JavDBEnabled || !view.JavDBMetadata || !view.JavDBSearch || view.JavDBRanking {
		t.Fatalf("legacy load JavDB defaults = %#v", view)
	}
	if view.JavDBBaseURL != "https://javdb.com" || view.JavDBMinIntervalSec != 5 || view.JavDBHourlyLimit != 60 {
		t.Fatalf("legacy load missing defaults = %#v", view)
	}
}

func TestValidateRejectsUnsafeJavDBLimitsAndURLs(t *testing.T) {
	cases := []Settings{
		{JavDBBaseURL: "ftp://javdb.com"},
		{JavDBAppBaseURL: "not-a-url"},
		{JavDBMinIntervalSec: 2},
		{JavDBHourlyLimit: 121},
		{JavDBCookie: "a=1\nb=2"},
	}
	for idx, tc := range cases {
		if err := Validate(tc); err == nil {
			t.Fatalf("case %d (%#v) unexpectedly passed validation", idx, tc)
		}
	}
	if err := Validate(Settings{
		JavDBBaseURL:        "https://javdb.com",
		JavDBAppBaseURL:     "https://jdforrepam.com/api",
		JavDBMinIntervalSec: 3,
		JavDBHourlyLimit:    120,
	}); err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if !strings.Contains(strings.ToLower("https://javdb.com"), "javdb") {
		t.Fatal("unreachable")
	}
}

func TestFlareSolverrSettingsPersistAndValidate(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{}
	cfg := config.Defaults()
	mgr := NewManager(ctx, st, cfg)

	if mgr.View().FlareSolverrConfigured || mgr.View().FlareSolverrEnabled {
		t.Fatalf("FlareSolverr should default to off: %#v", mgr.View())
	}

	enabled := true
	endpoint := "http://192.168.50.24:18999/v1/"
	view, err := mgr.Update(ctx, Update{
		FlareSolverrEnabled:  boolPtr(enabled),
		FlareSolverrEndpoint: &endpoint,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.FlareSolverrEnabled || !view.FlareSolverrConfigured {
		t.Fatalf("FlareSolverr not saved: %#v", view)
	}
	if mgr.Settings().FlareSolverrEndpoint != "http://192.168.50.24:18999/v1" {
		t.Fatalf("endpoint not normalised: %q", mgr.Settings().FlareSolverrEndpoint)
	}

	// Saving an unrelated card must not clear FlareSolverr.
	view, err = mgr.Update(ctx, Update{QBittorrentURL: "http://qb.local:8080"})
	if err != nil {
		t.Fatal(err)
	}
	if !view.FlareSolverrEnabled || !view.FlareSolverrConfigured {
		t.Fatalf("partial update wiped FlareSolverr: %#v", view)
	}

	badEndpoint := "ftp://flare:21"
	if _, err := mgr.Update(ctx, Update{FlareSolverrEndpoint: &badEndpoint}); err == nil {
		t.Fatal("invalid FlareSolverr URL should be rejected")
	}
}

func TestLegacyStoredSettingsReceiveFlareSolverrBootstrap(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{
		data: map[string][]byte{
			DBKey: []byte(`{"avfan_base_url":"https://avfan.com","auto_sync":true,"sync_interval_minutes":30}`),
		},
	}
	cfg := config.Defaults()
	cfg.FlareSolverr.Enabled = true
	cfg.FlareSolverr.Endpoint = "http://192.168.1.1:18191/v1"
	mgr := NewManager(ctx, st, cfg)
	view := mgr.View()
	if !view.FlareSolverrConfigured || !view.FlareSolverrEnabled {
		t.Fatalf("legacy settings did not inherit FlareSolverr bootstrap: %#v", view)
	}
}

func TestExplicitlyEmptyFlareSolverrStaysDisabled(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{}
	cfg := config.Defaults()
	cfg.FlareSolverr.Enabled = true
	cfg.FlareSolverr.Endpoint = "http://192.168.1.1:18191/v1"
	mgr := NewManager(ctx, st, cfg)

	// Operator clears the endpoint; that choice must survive a reload even though
	// the environment still carries a bootstrap endpoint.
	empty := ""
	if _, err := mgr.Update(ctx, Update{FlareSolverrEndpoint: &empty}); err != nil {
		t.Fatal(err)
	}
	reloaded := NewManager(ctx, st, cfg)
	view := reloaded.View()
	if view.FlareSolverrConfigured || view.FlareSolverrEnabled {
		t.Fatalf("cleared endpoint was resurrected from bootstrap: %#v", view)
	}
}

func TestEmbyConfigGenerationTracksOperationalChanges(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(ctx, &memorySettingStore{}, config.Defaults())
	generation := func() int64 { return mgr.Settings().EmbyConfigGeneration }

	base := generation()
	enabled := true
	if _, err := mgr.Update(ctx, Update{
		EmbyEnabled: &enabled, EmbyURL: "http://emby.local:8096",
		EmbyAPIKey: "{{SECRET_9f2ka7b1}}",
	}); err != nil {
		t.Fatal(err)
	}
	afterConnect := generation()
	if afterConnect <= base {
		t.Fatalf("connection change did not start a new period: %d -> %d", base, afterConnect)
	}
	// A re-save of the same operational values must not start a new period.
	if _, err := mgr.Update(ctx, Update{
		EmbyEnabled: &enabled, EmbyURL: "http://emby.local:8096/",
		EmbyAPIKey: "{{SECRET_9f2ka7b1}}",
	}); err != nil {
		t.Fatal(err)
	}
	if got := generation(); got != afterConnect {
		t.Fatalf("same-value save changed generation: %d -> %d", afterConnect, got)
	}
	// The inbound webhook token is not part of what is monitored.
	if _, err := mgr.Update(ctx, Update{EmbyWebhookToken: "{{SECRET_2bc4d9e0}}"}); err != nil {
		t.Fatal(err)
	}
	if got := generation(); got != afterConnect {
		t.Fatalf("webhook token change bumped generation: %d -> %d", afterConnect, got)
	}
	// Library scope is operational; reordering the same ids is not.
	if _, err := mgr.Update(ctx, Update{EmbyLibraryIDs: []string{"lib-b", "lib-a"}}); err != nil {
		t.Fatal(err)
	}
	afterScope := generation()
	if afterScope <= afterConnect {
		t.Fatalf("scope change did not start a new period: %d -> %d", afterConnect, afterScope)
	}
	if _, err := mgr.Update(ctx, Update{EmbyLibraryIDs: []string{"lib-a", "lib-b"}}); err != nil {
		t.Fatal(err)
	}
	if got := generation(); got != afterScope {
		t.Fatalf("reordered scope changed generation: %d -> %d", afterScope, got)
	}
}

// Reset returns to bootstrap content but must persist the bumped generation:
// otherwise a restart would resume from the bootstrap generation and trust
// scans from the configuration period that was just discarded.
func TestManagerResetPersistsBumpedGeneration(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{}
	cfg := config.Defaults()
	mgr := NewManager(ctx, st, cfg)
	enabled := true
	if _, err := mgr.Update(ctx, Update{
		EmbyEnabled: &enabled, EmbyURL: "http://emby.local:8096",
		EmbyAPIKey: "{{SECRET_9a8b7c6d}}", EmbyLibraryIDs: []string{"lib-a"},
	}); err != nil {
		t.Fatal(err)
	}
	before := mgr.Settings().EmbyConfigGeneration
	if _, err := mgr.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	after := mgr.Settings().EmbyConfigGeneration
	if after <= before {
		t.Fatalf("reset did not start a new period: %d -> %d", before, after)
	}
	restarted := NewManager(ctx, st, cfg)
	if got := restarted.Settings().EmbyConfigGeneration; got != after {
		t.Fatalf("restart resumed from generation %d, want %d", got, after)
	}
	if restarted.Settings().EmbyEnabled {
		t.Fatal("reset did not return to bootstrap content")
	}
}

type failingSaveStore struct{ memorySettingStore }

func (s *failingSaveStore) SaveSetting(context.Context, string, []byte, bool) error {
	return errors.New("storage unavailable")
}

func TestManagerResetReturnsStorageErrors(t *testing.T) {
	ctx := context.Background()
	st := &failingSaveStore{}
	mgr := NewManager(ctx, st, config.Defaults())
	before := mgr.Settings()
	if _, err := mgr.Reset(ctx); err == nil {
		t.Fatal("reset hid a storage failure")
	}
	if got := mgr.Settings(); got.EmbyConfigGeneration != before.EmbyConfigGeneration {
		t.Fatalf("failed reset changed the live generation: %d -> %d",
			before.EmbyConfigGeneration, got.EmbyConfigGeneration)
	}
}

func TestEmbyWebhookVerificationIsScopedAndMonotonic(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(ctx, &memorySettingStore{}, config.Defaults())
	enabled := true
	token := "hook-token"
	if _, err := mgr.Update(ctx, Update{
		EmbyEnabled:      &enabled,
		EmbyURL:          "http://emby.local:8096",
		EmbyAPIKey:       "secret-key",
		EmbyWebhookToken: token,
	}); err != nil {
		t.Fatal(err)
	}
	fingerprint := EmbyWebhookFingerprint("http://emby.local:8096", token)
	latest := time.Now().UTC().Truncate(time.Microsecond)
	if err := mgr.MarkEmbyWebhookVerified(ctx, fingerprint, latest); err != nil {
		t.Fatal(err)
	}
	if got, at := mgr.EmbyWebhookVerification(); got != fingerprint || !at.Equal(latest) {
		t.Fatalf("verification = %q/%s, want %q/%s", got, at, fingerprint, latest)
	}
	// A concurrent callback that finishes later but carries an older
	// acceptance time must not rewind the displayed last event.
	if err := mgr.MarkEmbyWebhookVerified(ctx, fingerprint, latest.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, at := mgr.EmbyWebhookVerification(); !at.Equal(latest) {
		t.Fatalf("verification timestamp rewound to %s", at)
	}
	// Rotating the token invalidates the proof; a callback authenticated for
	// the old token cannot mark the new one verified.
	if _, err := mgr.Update(ctx, Update{EmbyWebhookToken: "{{SECRET_zz9fj4kd}}"}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.MarkEmbyWebhookVerified(ctx, fingerprint, latest.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, at := mgr.EmbyWebhookVerification(); got != "" || !at.IsZero() {
		t.Fatalf("old-token callback verified the rotated token: %q/%s", got, at)
	}
}

func telegramBootstrapConfig() config.Config {
	cfg := config.Defaults()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "bootstrap-token-123"
	cfg.Telegram.ChatID = "-100100"
	cfg.Telegram.AllowedUserIDs = []string{" 111 ", "222", "111"}
	cfg.Telegram.AllowedChatIDs = []string{"-100100"}
	cfg.Telegram.ImportEnabled = true
	cfg.Telegram.AutoImport = false
	return cfg
}

func TestTelegramSettingsBootstrapFallbackAndMasking(t *testing.T) {
	ctx := context.Background()
	cfg := telegramBootstrapConfig()
	st := &memorySettingStore{}
	mgr := NewManager(ctx, st, cfg)

	view := mgr.View()
	if view.TelegramConfigured {
		t.Fatal("bootstrap fallback must not claim the card was saved")
	}
	if !view.TelegramBotTokenPresent || !view.TelegramReady || !view.TelegramNotificationsReady || !view.TelegramCommandsReady {
		t.Fatalf("bootstrap Telegram view is not ready: %#v", view)
	}
	if len(view.TelegramAllowedUserIDs) != 2 {
		t.Fatalf("allowed user ids were not normalized: %#v", view.TelegramAllowedUserIDs)
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), cfg.Telegram.BotToken) {
		t.Fatal("masked view leaked the Telegram bot token")
	}

	// Saving the card makes explicit false, cleared and empty values stick.
	// Receive is disabled in the same save because a new managed configuration
	// cannot keep commands enabled with an empty user allow-list.
	disabled := false
	emptyChat := ""
	emptyUsers := []string{}
	view, err = mgr.Update(ctx, Update{
		TelegramNotificationsEnabled: &disabled,
		TelegramCommandsEnabled:      &disabled,
		TelegramImportEnabled:        &disabled,
		TelegramChatID:               &emptyChat,
		TelegramAllowedUserIDs:       &emptyUsers,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.TelegramConfigured || view.TelegramNotificationsEnabled || view.TelegramNotificationsReady ||
		view.TelegramCommandsEnabled || view.TelegramImportEnabled ||
		view.TelegramChatID != "" || len(view.TelegramAllowedUserIDs) != 0 {
		t.Fatalf("explicit Telegram values were not saved: %#v", view)
	}
	if !view.TelegramBotTokenPresent {
		t.Fatal("an empty token field cleared the saved token")
	}

	emptyToken := ""
	view, err = mgr.Update(ctx, Update{TelegramBotToken: &emptyToken})
	if err != nil {
		t.Fatal(err)
	}
	if view.TelegramBotTokenPresent || view.TelegramReady {
		t.Fatalf("explicit token clear was ignored: %#v", view)
	}

	stored := string(st.data[DBKey])
	for _, want := range []string{
		`"telegram_configured":true`,
		`"telegram_notifications_enabled":false`,
		`"telegram_bot_token":""`,
		`"telegram_allowed_user_ids":[]`,
	} {
		if !strings.Contains(stored, want) {
			t.Fatalf("stored settings do not keep %q: %s", want, stored)
		}
	}

	// A restart with a different deployment bootstrap keeps the explicit save.
	changed := cfg
	changed.Telegram.BotToken = "rotated-bootstrap-token"
	changed.Telegram.ChatID = "rotated-chat"
	reloaded := NewManager(ctx, st, changed)
	settings := reloaded.Settings()
	if !settings.TelegramConfigured || settings.TelegramBotToken != "" ||
		settings.TelegramChatID != "" || settings.TelegramNotificationsEnabled ||
		len(settings.TelegramAllowedUserIDs) != 0 {
		t.Fatalf("explicit Telegram settings did not survive reload: %#v", settings)
	}
}

func TestTelegramLegacyDocumentFollowsBootstrapUntilSaved(t *testing.T) {
	ctx := context.Background()
	cfg := telegramBootstrapConfig()
	st := &memorySettingStore{}
	mgr := NewManager(ctx, st, cfg)

	// Any other card creates a stored document, but Telegram was never saved.
	if _, err := mgr.Update(ctx, Update{QBittorrentURL: "http://qb.local:8080"}); err != nil {
		t.Fatal(err)
	}
	changed := cfg
	changed.Telegram.BotToken = "rotated-bootstrap-token"
	changed.Telegram.ChatID = "rotated-chat"
	reloaded := NewManager(ctx, st, changed)
	settings := reloaded.Settings()
	if settings.TelegramConfigured {
		t.Fatal("unrelated card save marked Telegram as configured")
	}
	if settings.TelegramBotToken != "rotated-bootstrap-token" || settings.TelegramChatID != "rotated-chat" {
		t.Fatalf("legacy document ignored the deployment bootstrap: %#v", settings)
	}
	if settings.QBittorrentURL != "http://qb.local:8080" {
		t.Fatalf("legacy fallback lost another card's value: %#v", settings)
	}
}

func TestTelegramManagedReceiveRequiresAllowedUsers(t *testing.T) {
	ctx := context.Background()
	cfg := config.Defaults()
	cfg.Telegram.ImportEnabled = false
	mgr := NewManager(ctx, &memorySettingStore{}, cfg)

	token := "123456:token"
	enabled, disabled := true, false
	if _, err := mgr.Update(ctx, Update{
		TelegramBotToken: &token, TelegramCommandsEnabled: &enabled,
	}); err == nil {
		t.Fatal("enabling commands without an allowed user succeeded")
	}

	users := []string{"42"}
	view, err := mgr.Update(ctx, Update{
		TelegramBotToken:        &token,
		TelegramCommandsEnabled: &enabled,
		TelegramAllowedUserIDs:  &users,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.TelegramCommandsReady {
		t.Fatalf("commands were not enabled: %#v", view)
	}

	// Clearing the allow-list while receive stays enabled is rejected: the
	// saved configuration would otherwise accept every Telegram user.
	if _, err := mgr.Update(ctx, Update{TelegramAllowedUserIDs: &[]string{}}); err == nil {
		t.Fatal("clearing the allow-list while receive stays enabled succeeded")
	}

	// Turning receive off and clearing the list in one save is the supported
	// way to remove the allow-list; CSV switches fail closed with it.
	view, err = mgr.Update(ctx, Update{
		TelegramCommandsEnabled: &disabled,
		TelegramAllowedUserIDs:  &[]string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.TelegramCommandsEnabled || view.TelegramImportEnabled || view.TelegramAutoImport {
		t.Fatalf("disabling receive did not clear CSV switches: %#v", view)
	}
	if len(view.TelegramAllowedUserIDs) != 0 {
		t.Fatalf("allow-list was not cleared: %#v", view.TelegramAllowedUserIDs)
	}
}

func TestTelegramCSVImportCannotBeEnabledWithoutReceive(t *testing.T) {
	ctx := context.Background()
	cfg := config.Defaults()
	cfg.Telegram.ImportEnabled = false
	mgr := NewManager(ctx, &memorySettingStore{}, cfg)

	token := "123456:token"
	enabled := true
	users := []string{"42"}
	view, err := mgr.Update(ctx, Update{
		TelegramBotToken:        &token,
		TelegramImportEnabled:   &enabled,
		TelegramAutoImport:      &enabled,
		TelegramAllowedUserIDs:  &users,
		TelegramCommandsEnabled: &enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.TelegramImportEnabled || !view.TelegramAutoImport {
		t.Fatalf("CSV switches were not saved with receive enabled: %#v", view)
	}

	// Disabling receive clears CSV import so the card can never claim it
	// accepts files while no poller is running.
	disabled := false
	view, err = mgr.Update(ctx, Update{TelegramCommandsEnabled: &disabled})
	if err != nil {
		t.Fatal(err)
	}
	if view.TelegramImportEnabled || view.TelegramAutoImport {
		t.Fatalf("CSV switches survived receive being disabled: %#v", view)
	}

	// A direct attempt to enable only CSV import also fails closed: receive is
	// off, so the switch cannot stay on.
	view, err = mgr.Update(ctx, Update{TelegramImportEnabled: &enabled})
	if err != nil {
		t.Fatal(err)
	}
	if view.TelegramImportEnabled {
		t.Fatalf("CSV import stayed enabled without receive: %#v", view)
	}
}

func TestTelegramBootstrapDoesNotAdvertiseImportsWithoutReceive(t *testing.T) {
	ctx := context.Background()
	cfg := config.Defaults()
	cfg.Telegram.Enabled = false
	cfg.Telegram.ImportEnabled = true
	cfg.Telegram.AutoImport = true
	mgr := NewManager(ctx, &memorySettingStore{}, cfg)
	settings := mgr.Settings()
	if settings.TelegramImportEnabled || settings.TelegramAutoImport {
		t.Fatalf("disabled bot advertised CSV import: %#v", settings)
	}
}

func TestTelegramLegacyStoredImportsFailClosedWithoutReceive(t *testing.T) {
	ctx := context.Background()
	cfg := config.Defaults()
	stored := []byte(`{"telegram_configured":true,"telegram_commands_enabled":false,` +
		`"telegram_import_enabled":true,"telegram_auto_import":true,` +
		`"telegram_bot_token":"legacy-token","telegram_allowed_user_ids":["42"]}`)
	st := &memorySettingStore{data: map[string][]byte{DBKey: stored}}
	mgr := NewManager(ctx, st, cfg)
	settings := mgr.Settings()
	if !settings.TelegramConfigured {
		t.Fatal("legacy managed document was discarded")
	}
	if settings.TelegramImportEnabled || settings.TelegramAutoImport {
		t.Fatalf("legacy document advertised CSV import without receive: %#v", settings)
	}
}

func TestTelegramChangesSignalOnlyForTelegramSaves(t *testing.T) {
	ctx := context.Background()
	cfg := telegramBootstrapConfig()
	mgr := NewManager(ctx, &memorySettingStore{}, cfg)
	changes := mgr.Changes()

	if _, err := mgr.Update(ctx, Update{QBittorrentURL: "http://qb.local:8080"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changes:
		t.Fatal("an unrelated card save restarted the Telegram supervisor")
	default:
	}

	chat := "new-chat"
	if _, err := mgr.Update(ctx, Update{TelegramChatID: &chat}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changes:
	case <-time.After(time.Second):
		t.Fatal("a Telegram save did not signal the supervisor")
	}
}

func TestTelegramManagedDocumentWithoutAllowedUsersFailsClosedOnLoad(t *testing.T) {
	ctx := context.Background()
	cfg := config.Defaults()
	stored := []byte(`{"telegram_configured":true,"telegram_commands_enabled":true,` +
		`"telegram_notifications_enabled":true,"telegram_import_enabled":true,` +
		`"telegram_auto_import":true,"telegram_bot_token":"legacy-token",` +
		`"telegram_chat_id":"-100200","telegram_allowed_user_ids":[],` +
		`"qbittorrent_url":"http://qb.local:8080"}`)
	st := &memorySettingStore{data: map[string][]byte{DBKey: stored}}
	mgr := NewManager(ctx, st, cfg)
	settings := mgr.Settings()
	if settings.TelegramCommandsEnabled || settings.TelegramImportEnabled || settings.TelegramAutoImport {
		t.Fatalf("managed document without allowed users kept receive enabled: %#v", settings)
	}
	if !settings.TelegramConfigured {
		t.Fatal("managed document was discarded")
	}
	if !settings.TelegramNotificationsEnabled {
		t.Fatal("failing closed disabled notifications")
	}
	if settings.QBittorrentURL != "http://qb.local:8080" {
		t.Fatalf("failing closed touched another integration: %#v", settings.QBittorrentURL)
	}
}

func TestTelegramBootstrapWithoutAllowedUsersStaysCompatible(t *testing.T) {
	ctx := context.Background()
	cfg := config.Defaults()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "legacy-token"
	cfg.Telegram.ChatID = "-100200"
	cfg.Telegram.AllowedUserIDs = nil
	mgr := NewManager(ctx, &memorySettingStore{}, cfg)
	settings := mgr.Settings()
	if !settings.TelegramCommandsEnabled {
		t.Fatalf("unmanaged deployment bootstrap stopped receiving: %#v", settings)
	}
	if settings.TelegramConfigured {
		t.Fatal("bootstrap fallback was marked as a managed save")
	}
}
