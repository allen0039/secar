package integrations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/store"
)

const DBKey = "integrations.runtime"

type Settings struct {
	AVFanBaseURL           string `json:"avfan_base_url"`
	AVFanCookie            string `json:"avfan_cookie,omitempty"`
	SehuatangBaseURL       string `json:"sehuatang_base_url"`
	SehuatangCookie        string `json:"sehuatang_cookie,omitempty"`
	SehuatangForumID       string `json:"sehuatang_forum_id,omitempty"`
	QBittorrentURL         string `json:"qbittorrent_url"`
	QBittorrentUser        string `json:"qbittorrent_user,omitempty"`
	QBittorrentPass        string `json:"qbittorrent_password,omitempty"`
	QBittorrentSaveDir     string `json:"qbittorrent_save_dir"`
	CD2URL                 string `json:"cd2_url"`
	CD2AuthMode            string `json:"cd2_auth_mode,omitempty"`
	CD2Token               string `json:"cd2_token,omitempty"`
	CD2Username            string `json:"cd2_username,omitempty"`
	CD2Password            string `json:"cd2_password,omitempty"`
	CD2SaveDir             string `json:"cd2_save_dir"`
	AutoSync               bool   `json:"auto_sync"`
	SyncIntervalMin        int    `json:"sync_interval_minutes"`
	JavDBEnabled           bool   `json:"javdb_enabled"`
	JavDBMetadata          bool   `json:"javdb_metadata"`
	JavDBSearch            bool   `json:"javdb_search"`
	JavDBRanking           bool   `json:"javdb_ranking"`
	JavDBBaseURL           string `json:"javdb_base_url,omitempty"`
	JavDBCookie            string `json:"javdb_cookie,omitempty"`
	JavDBAppBaseURL        string `json:"javdb_app_base_url,omitempty"`
	JavDBAppKey            string `json:"javdb_app_key,omitempty"`
	JavDBAppUsername       string `json:"javdb_app_username,omitempty"`
	JavDBAppPassword       string `json:"javdb_app_password,omitempty"`
	JavDBDeviceID          string `json:"javdb_device_id,omitempty"`
	JavDBAppToken          string `json:"javdb_app_token,omitempty"`
	JavDBAppTokenExpiresAt string `json:"javdb_app_token_expires_at,omitempty"`
	JavDBMinIntervalSec    int    `json:"javdb_min_interval_seconds,omitempty"`
	JavDBHourlyLimit       int    `json:"javdb_hourly_limit,omitempty"`
	// FlareSolverr is an optional Cloudflare challenge solver. Empty Endpoint
	// means the feature is off; the endpoint may point at any deployed service.
	FlareSolverrEnabled  bool   `json:"flaresolverr_enabled"`
	FlareSolverrEndpoint string `json:"flaresolverr_endpoint,omitempty"`
	// Emby runtime configuration. Secrets (API key, webhook token) are stored
	// encrypted by the settings store and never echoed by the View.
	EmbyEnabled         bool              `json:"emby_enabled"`
	EmbyURL             string            `json:"emby_url,omitempty"`
	EmbyAPIKey          string            `json:"emby_api_key,omitempty"`
	EmbyUserID          string            `json:"emby_user_id,omitempty"`
	EmbyWebhookToken    string            `json:"emby_webhook_token,omitempty"`
	EmbyAutoSync        bool              `json:"emby_auto_sync"`
	EmbySyncIntervalMin int               `json:"emby_sync_interval_minutes,omitempty"`
	EmbyLibraryIDs      []string          `json:"emby_library_ids,omitempty"`
	EmbyLibraryNames    map[string]string `json:"emby_library_names,omitempty"`
	EmbyAllowDelete     bool              `json:"emby_allow_delete"`
	// EmbyConfigGeneration identifies one continuous operational Emby
	// configuration period (enabled, connection and library scope). It is bumped
	// whenever any of those change so a scan from an earlier period can never
	// serve as a baseline after switching away and back.
	EmbyConfigGeneration int64 `json:"emby_config_generation,omitempty"`
	// EmbyWebhookVerifiedFor is a fingerprint of the URL and inbound token that
	// a real callback was last accepted for. It is cleared when either changes,
	// so a rotated token or a different server starts over as awaiting_callback.
	EmbyWebhookVerifiedFor string `json:"emby_webhook_verified_for,omitempty"`
	EmbyWebhookVerifiedAt  string `json:"emby_webhook_verified_at,omitempty"`
	// UpgradeCleanupDefaultMode is the global default for upgrading a title:
	// "confirm" (notify + one-click delete), "auto" (delete after verification)
	// or "keep" (keep both versions).
	UpgradeCleanupDefaultMode string `json:"upgrade_cleanup_default_mode,omitempty"`
	// Telegram runtime configuration. TelegramConfigured records that an
	// operator saved the Telegram card; until then every Telegram field is
	// refreshed from the deployment bootstrap on load, so an env/YAML change
	// still applies to a database that was saved by an unrelated card.
	// The Telegram fields deliberately omit "omitempty": an explicit false,
	// an empty chat id and a cleared token must survive a reload instead of
	// falling back to the bootstrap value.
	TelegramConfigured           bool     `json:"telegram_configured"`
	TelegramNotificationsEnabled bool     `json:"telegram_notifications_enabled"`
	TelegramCommandsEnabled      bool     `json:"telegram_commands_enabled"`
	TelegramBotToken             string   `json:"telegram_bot_token"`
	TelegramChatID               string   `json:"telegram_chat_id"`
	TelegramAllowedUserIDs       []string `json:"telegram_allowed_user_ids"`
	TelegramAllowedChatIDs       []string `json:"telegram_allowed_chat_ids"`
	TelegramImportEnabled        bool     `json:"telegram_import_enabled"`
	TelegramAutoImport           bool     `json:"telegram_auto_import"`
}

type View struct {
	AVFanBaseURL            string            `json:"avfan_base_url"`
	AVFanCookiePresent      bool              `json:"avfan_cookie_present"`
	SehuatangBaseURL        string            `json:"sehuatang_base_url"`
	SehuatangCookiePresent  bool              `json:"sehuatang_cookie_present"`
	SehuatangForumID        string            `json:"sehuatang_forum_id"`
	QBittorrentURL          string            `json:"qbittorrent_url"`
	QBittorrentUser         string            `json:"qbittorrent_user"`
	QBittorrentPassPresent  bool              `json:"qbittorrent_password_present"`
	QBittorrentSaveDir      string            `json:"qbittorrent_save_dir"`
	CD2URL                  string            `json:"cd2_url"`
	CD2AuthMode             string            `json:"cd2_auth_mode"`
	CD2TokenPresent         bool              `json:"cd2_token_present"`
	CD2Username             string            `json:"cd2_username"`
	CD2PasswordPresent      bool              `json:"cd2_password_present"`
	CD2SaveDir              string            `json:"cd2_save_dir"`
	AutoSync                bool              `json:"auto_sync"`
	SyncIntervalMin         int               `json:"sync_interval_minutes"`
	IntegratedSourcesReady  bool              `json:"integrated_sources_ready"`
	QBittorrentReady        bool              `json:"qbittorrent_ready"`
	CD2Ready                bool              `json:"cd2_ready"`
	JavDBEnabled            bool              `json:"javdb_enabled"`
	JavDBMetadata           bool              `json:"javdb_metadata"`
	JavDBSearch             bool              `json:"javdb_search"`
	JavDBRanking            bool              `json:"javdb_ranking"`
	JavDBBaseURL            string            `json:"javdb_base_url"`
	JavDBAppBaseURL         string            `json:"javdb_app_base_url"`
	JavDBCookiePresent      bool              `json:"javdb_cookie_present"`
	JavDBAppKeyPresent      bool              `json:"javdb_app_key_present"`
	JavDBAppUsernamePresent bool              `json:"javdb_app_username_present"`
	JavDBAppPasswordPresent bool              `json:"javdb_app_password_present"`
	JavDBAppReady           bool              `json:"javdb_app_ready"`
	JavDBHasLogin           bool              `json:"javdb_has_login"`
	JavDBActiveChannel      string            `json:"javdb_active_channel"`
	JavDBConfigured         bool              `json:"javdb_configured"`
	JavDBMinIntervalSec     int               `json:"javdb_min_interval_seconds"`
	JavDBHourlyLimit        int               `json:"javdb_hourly_limit"`
	JavDBGuardState         string            `json:"javdb_guard_state,omitempty"`
	JavDBGuardReason        string            `json:"javdb_guard_reason,omitempty"`
	JavDBCooldownUntil      string            `json:"javdb_cooldown_until,omitempty"`
	JavDBMinuteUsed         int               `json:"javdb_minute_used"`
	JavDBMinuteLimit        int               `json:"javdb_minute_limit"`
	JavDBHourUsed           int               `json:"javdb_hour_used"`
	JavDBHourLimit          int               `json:"javdb_hour_limit"`
	FlareSolverrEnabled     bool              `json:"flaresolverr_enabled"`
	FlareSolverrEndpoint    string            `json:"flaresolverr_endpoint"`
	FlareSolverrConfigured  bool              `json:"flaresolverr_configured"`
	EmbyEnabled             bool              `json:"emby_enabled"`
	EmbyURL                 string            `json:"emby_url"`
	EmbyAPIKeyPresent       bool              `json:"emby_api_key_present"`
	EmbyUserID              string            `json:"emby_user_id"`
	EmbyWebhookTokenPresent bool              `json:"emby_webhook_token_present"`
	EmbyAutoSync            bool              `json:"emby_auto_sync"`
	EmbySyncIntervalMin     int               `json:"emby_sync_interval_minutes"`
	EmbyLibraryIDs          []string          `json:"emby_library_ids"`
	EmbyLibraryNames        map[string]string `json:"emby_library_names,omitempty"`
	EmbyAllowDelete         bool              `json:"emby_allow_delete"`
	EmbyReady               bool              `json:"emby_ready"`
	// EmbyStatus is derived at read time from the saved connection and the
	// verification recorded for the current URL/token: unconfigured,
	// awaiting_callback or active.
	EmbyStatus                string     `json:"emby_status"`
	EmbyLastEventAt           *time.Time `json:"emby_last_event_at,omitempty"`
	UpgradeCleanupDefaultMode string     `json:"upgrade_cleanup_default_mode"`
	LoadWarning               string     `json:"load_warning,omitempty"`
	// Telegram view. The bot token is never included: callers only learn
	// whether one is present. The base URL and file-size limit are deployment
	// configuration surfaced read-only for the advanced settings hint.
	TelegramConfigured           bool     `json:"telegram_configured"`
	TelegramNotificationsEnabled bool     `json:"telegram_notifications_enabled"`
	TelegramCommandsEnabled      bool     `json:"telegram_commands_enabled"`
	TelegramBotTokenPresent      bool     `json:"telegram_bot_token_present"`
	TelegramChatID               string   `json:"telegram_chat_id"`
	TelegramAllowedUserIDs       []string `json:"telegram_allowed_user_ids"`
	TelegramAllowedChatIDs       []string `json:"telegram_allowed_chat_ids"`
	TelegramImportEnabled        bool     `json:"telegram_import_enabled"`
	TelegramAutoImport           bool     `json:"telegram_auto_import"`
	TelegramReady                bool     `json:"telegram_ready"`
	TelegramNotificationsReady   bool     `json:"telegram_notifications_ready"`
	TelegramCommandsReady        bool     `json:"telegram_commands_ready"`
	TelegramBaseURL              string   `json:"telegram_base_url"`
	TelegramImportMaxBytes       int64    `json:"telegram_import_max_bytes"`
}

type Update struct {
	AVFanBaseURL        string `json:"avfan_base_url"`
	AVFanCookie         string `json:"avfan_cookie"`
	SehuatangBaseURL    string `json:"sehuatang_base_url"`
	SehuatangCookie     string `json:"sehuatang_cookie"`
	SehuatangForumID    string `json:"sehuatang_forum_id"`
	QBittorrentURL      string `json:"qbittorrent_url"`
	QBittorrentUser     string `json:"qbittorrent_user"`
	QBittorrentPass     string `json:"qbittorrent_password"`
	QBittorrentSaveDir  string `json:"qbittorrent_save_dir"`
	CD2URL              string `json:"cd2_url"`
	CD2AuthMode         string `json:"cd2_auth_mode"`
	CD2Token            string `json:"cd2_token"`
	CD2Username         string `json:"cd2_username"`
	CD2Password         string `json:"cd2_password"`
	CD2SaveDir          string `json:"cd2_save_dir"`
	AutoSync            bool   `json:"auto_sync"`
	SyncIntervalMin     int    `json:"sync_interval_minutes"`
	JavDBEnabled        *bool  `json:"javdb_enabled,omitempty"`
	JavDBMetadata       *bool  `json:"javdb_metadata,omitempty"`
	JavDBSearch         *bool  `json:"javdb_search,omitempty"`
	JavDBRanking        *bool  `json:"javdb_ranking,omitempty"`
	JavDBBaseURL        string `json:"javdb_base_url"`
	JavDBCookie         string `json:"javdb_cookie"`
	JavDBAppBaseURL     string `json:"javdb_app_base_url"`
	JavDBAppKey         string `json:"javdb_app_key"`
	JavDBAppUsername    string `json:"javdb_app_username"`
	JavDBAppPassword    string `json:"javdb_app_password"`
	JavDBMinIntervalSec *int   `json:"javdb_min_interval_seconds,omitempty"`
	JavDBHourlyLimit    *int   `json:"javdb_hourly_limit,omitempty"`
	// FlareSolverr is a pointer pair so "test connection" can probe an unsaved
	// draft: a nil Enabled leaves the saved value untouched.
	FlareSolverrEnabled  *bool   `json:"flaresolverr_enabled,omitempty"`
	FlareSolverrEndpoint *string `json:"flaresolverr_endpoint,omitempty"`
	// Emby fields use pointers for booleans so a partial save from another card
	// never silently flips the monitoring switches.
	EmbyEnabled               *bool             `json:"emby_enabled,omitempty"`
	EmbyURL                   string            `json:"emby_url"`
	EmbyAPIKey                string            `json:"emby_api_key,omitempty"`
	EmbyUserID                string            `json:"emby_user_id"`
	EmbyWebhookToken          string            `json:"emby_webhook_token,omitempty"`
	EmbyAutoSync              *bool             `json:"emby_auto_sync,omitempty"`
	EmbySyncIntervalMin       *int              `json:"emby_sync_interval_minutes,omitempty"`
	EmbyLibraryIDs            []string          `json:"emby_library_ids,omitempty"`
	EmbyLibraryNames          map[string]string `json:"emby_library_names,omitempty"`
	EmbyAllowDelete           *bool             `json:"emby_allow_delete,omitempty"`
	UpgradeCleanupDefaultMode *string           `json:"upgrade_cleanup_default_mode,omitempty"`
	// Telegram fields are pointers so a save from another card leaves the
	// Telegram card untouched. A non-nil pointer is an explicit choice,
	// including false, an empty list and an empty token/chat id (clear).
	TelegramNotificationsEnabled *bool     `json:"telegram_notifications_enabled,omitempty"`
	TelegramCommandsEnabled      *bool     `json:"telegram_commands_enabled,omitempty"`
	TelegramBotToken             *string   `json:"telegram_bot_token,omitempty"`
	TelegramChatID               *string   `json:"telegram_chat_id,omitempty"`
	TelegramAllowedUserIDs       *[]string `json:"telegram_allowed_user_ids,omitempty"`
	TelegramAllowedChatIDs       *[]string `json:"telegram_allowed_chat_ids,omitempty"`
	TelegramImportEnabled        *bool     `json:"telegram_import_enabled,omitempty"`
	TelegramAutoImport           *bool     `json:"telegram_auto_import,omitempty"`
}

type SettingStore interface {
	LoadSetting(ctx context.Context, key string) ([]byte, bool, error)
	SaveSetting(ctx context.Context, key string, value []byte, isSecret bool) error
	DeleteSetting(ctx context.Context, key string) error
}

type Manager struct {
	mu          sync.RWMutex
	store       SettingStore
	current     Settings
	bootstrap   Settings
	loadWarning string
	// change is closed and replaced after a settings write that changes the
	// Telegram configuration. Consumers such as the Telegram supervisor read
	// it before taking a snapshot; a save between those two steps still
	// produces a signal that makes them rebuild the snapshot instead of
	// keeping stale credentials.
	change chan struct{}
}

func Bootstrap(cfg config.Config) Settings {
	avfanURL := cfg.Sources["avfan"].BaseURL
	if strings.TrimSpace(avfanURL) == "" {
		avfanURL = "https://avfan.com"
	}
	sehuatangURL := cfg.Sources["sehuatang"].BaseURL
	if strings.TrimSpace(sehuatangURL) == "" {
		sehuatangURL = "https://sehuatang.net"
	}
	qbRoot := cfg.Qbittorrent.SaveRoot
	if strings.TrimSpace(qbRoot) == "" {
		qbRoot = "/downloads"
	}
	javdbBaseURL := firstNonEmpty(cfg.JavDB.BaseURL, cfg.Sources["javdb"].BaseURL)
	if javdbBaseURL == "" {
		javdbBaseURL = "https://javdb.com"
	}
	javdbAppBaseURL := firstNonEmpty(cfg.JavDB.AppBaseURL, cfg.Sources["javdbapi"].BaseURL)
	if javdbAppBaseURL == "" {
		javdbAppBaseURL = "https://jdforrepam.com/api"
	}
	javdbEnabled := cfg.JavDB.Enabled || cfg.JavDB.AppEnabled
	javdbMetadata := cfg.JavDB.Metadata
	javdbSearch := cfg.JavDB.Discovery
	if !javdbEnabled && !javdbMetadata && !javdbSearch {
		javdbMetadata = true
		javdbSearch = true
	}
	javdbInterval := cfg.JavDB.MinIntervalSec
	if javdbInterval <= 0 {
		if d := cfg.JavDB.MinInterval.Duration(); d >= 3*time.Second {
			javdbInterval = int(d / time.Second)
		} else {
			javdbInterval = 5
		}
	}
	javdbInterval = clampInt(javdbInterval, 3, 60)
	javdbHourly := cfg.JavDB.HourlyLimit
	if javdbHourly <= 0 {
		javdbHourly = 60
	}
	javdbHourly = clampInt(javdbHourly, 10, 120)
	embyInterval := cfg.Emby.SyncIntervalMin
	if embyInterval < 5 {
		embyInterval = 60
	}
	embyInterval = clampInt(embyInterval, 5, 1440)
	return Settings{
		AVFanBaseURL:              strings.TrimRight(avfanURL, "/"),
		AVFanCookie:               strings.TrimSpace(cfg.AVFanCookie),
		SehuatangBaseURL:          strings.TrimRight(sehuatangURL, "/"),
		SehuatangCookie:           cfg.SehuatangCookie,
		SehuatangForumID:          "103",
		QBittorrentURL:            strings.TrimRight(cfg.Qbittorrent.URL, "/"),
		QBittorrentUser:           cfg.Qbittorrent.Username,
		QBittorrentPass:           cfg.Qbittorrent.Password,
		QBittorrentSaveDir:        strings.TrimRight(qbRoot, "/"),
		CD2URL:                    strings.TrimRight(strings.TrimSpace(os.Getenv("MGB_CD2_URL")), "/"),
		CD2AuthMode:               strings.ToLower(strings.TrimSpace(os.Getenv("MGB_CD2_AUTH_MODE"))),
		CD2Token:                  strings.TrimSpace(os.Getenv("MGB_CD2_TOKEN")),
		CD2Username:               strings.TrimSpace(os.Getenv("MGB_CD2_USERNAME")),
		CD2Password:               os.Getenv("MGB_CD2_PASSWORD"),
		CD2SaveDir:                strings.TrimRight(strings.TrimSpace(os.Getenv("MGB_CD2_SAVE_DIR")), "/"),
		AutoSync:                  envBool("MGB_AVFAN_AUTO_SYNC", true),
		SyncIntervalMin:           envInt("MGB_AVFAN_SYNC_INTERVAL_MINUTES", 30),
		JavDBEnabled:              javdbEnabled,
		JavDBMetadata:             javdbMetadata,
		JavDBSearch:               javdbSearch,
		JavDBRanking:              cfg.JavDB.Ranking,
		JavDBBaseURL:              strings.TrimRight(javdbBaseURL, "/"),
		JavDBCookie:               strings.TrimSpace(cfg.JavDB.Cookie),
		JavDBAppBaseURL:           strings.TrimRight(javdbAppBaseURL, "/"),
		JavDBAppKey:               strings.TrimSpace(cfg.JavDB.AppKey),
		JavDBAppUsername:          strings.TrimSpace(cfg.JavDB.AppUsername),
		JavDBAppPassword:          strings.TrimSpace(cfg.JavDB.AppPassword),
		JavDBMinIntervalSec:       javdbInterval,
		JavDBHourlyLimit:          javdbHourly,
		FlareSolverrEnabled:       cfg.FlareSolverr.Enabled,
		FlareSolverrEndpoint:      strings.TrimRight(strings.TrimSpace(cfg.FlareSolverr.Endpoint), "/"),
		EmbyEnabled:               cfg.Emby.Enabled,
		EmbyURL:                   strings.TrimRight(strings.TrimSpace(cfg.Emby.BaseURL), "/"),
		EmbyAPIKey:                strings.TrimSpace(cfg.Emby.APIKey),
		EmbyUserID:                strings.TrimSpace(cfg.Emby.UserID),
		EmbyWebhookToken:          strings.TrimSpace(cfg.Emby.WebhookToken),
		EmbyAutoSync:              cfg.Emby.AutoSync,
		EmbySyncIntervalMin:       embyInterval,
		EmbyLibraryIDs:            []string{},
		EmbyAllowDelete:           false,
		UpgradeCleanupDefaultMode: "confirm",
		// Notifications are on when the deployment already has a token and a
		// notification chat, matching the legacy Notify behaviour. The polling
		// bot stays tied to MGB_TELEGRAM_ENABLED so an existing deployment
		// keeps receiving commands exactly as before.
		TelegramNotificationsEnabled: strings.TrimSpace(cfg.Telegram.BotToken) != "" &&
			strings.TrimSpace(cfg.Telegram.ChatID) != "",
		TelegramCommandsEnabled: cfg.Telegram.Enabled,
		TelegramBotToken:        strings.TrimSpace(cfg.Telegram.BotToken),
		TelegramChatID:          strings.TrimSpace(cfg.Telegram.ChatID),
		TelegramAllowedUserIDs:  normalizeIDs(cfg.Telegram.AllowedUserIDs),
		TelegramAllowedChatIDs:  normalizeIDs(cfg.Telegram.AllowedChatIDs),
		// CSV delivery needs the receive loop. Without it the switch could
		// display "accepts CSV" while no message can ever arrive.
		TelegramImportEnabled: cfg.Telegram.Enabled && cfg.Telegram.ImportEnabled,
		TelegramAutoImport:    cfg.Telegram.Enabled && cfg.Telegram.ImportEnabled && cfg.Telegram.AutoImport,
	}
}

func NewManager(ctx context.Context, settingStore SettingStore, cfg config.Config) *Manager {
	manager := &Manager{store: settingStore, current: Bootstrap(cfg), change: make(chan struct{})}
	manager.bootstrap = manager.current
	data, _, err := settingStore.LoadSetting(ctx, DBKey)
	if err != nil {
		if !isMissingTableOrSetting(err) {
			manager.loadWarning = "stored integration settings could not be loaded; environment defaults are active"
		}
		return manager
	}
	var settings Settings
	if err := json.Unmarshal(data, &settings); err != nil {
		manager.loadWarning = "stored integration settings are corrupt; environment defaults are active"
		return manager
	}
	applyJavDBDefaults(&settings, manager.bootstrap)
	if strings.TrimSpace(settings.UpgradeCleanupDefaultMode) == "" {
		settings.UpgradeCleanupDefaultMode = manager.bootstrap.UpgradeCleanupDefaultMode
	}
	if strings.TrimSpace(settings.UpgradeCleanupDefaultMode) == "" {
		settings.UpgradeCleanupDefaultMode = "confirm"
	}
	if !jsonHasFlareSolverr(data) {
		applyFlareSolverrDefaults(&settings, manager.bootstrap)
	}
	if !jsonHasEmby(data) {
		settings.EmbyEnabled = manager.bootstrap.EmbyEnabled
		settings.EmbyURL = manager.bootstrap.EmbyURL
		settings.EmbyAPIKey = manager.bootstrap.EmbyAPIKey
		settings.EmbyUserID = manager.bootstrap.EmbyUserID
		settings.EmbyWebhookToken = manager.bootstrap.EmbyWebhookToken
		settings.EmbyAutoSync = manager.bootstrap.EmbyAutoSync
		settings.EmbySyncIntervalMin = manager.bootstrap.EmbySyncIntervalMin
		settings.EmbyLibraryIDs = append([]string(nil), manager.bootstrap.EmbyLibraryIDs...)
		settings.EmbyAllowDelete = manager.bootstrap.EmbyAllowDelete
	}
	// Telegram predates the database-backed card. A document written by any
	// other card before the operator saved Telegram still carries the
	// bootstrap snapshot, so refresh it until the Telegram card is explicitly
	// saved. Once TelegramConfigured is true the stored values win, including
	// explicit false switches, empty allow-lists and a cleared token.
	if !settings.TelegramConfigured {
		applyTelegramDefaults(&settings, manager.bootstrap)
	}
	// A UI-managed document written by an older build could enable receive
	// while the user allow-list is empty; Client.Authorized treats an empty list
	// as "allow all". Fail closed for Telegram only: the bot stops receiving
	// while notifications and every other integration keep their saved values.
	// Unmanaged documents above keep following the deployment bootstrap.
	if settings.TelegramConfigured && settings.TelegramCommandsEnabled &&
		len(normalizeIDs(settings.TelegramAllowedUserIDs)) == 0 {
		settings.TelegramCommandsEnabled = false
	}
	// CSV delivery runs through the long-poll receive loop. A document written
	// by an older build can carry import=true while commands are off; fail
	// closed on load so the card never advertises files no poller can receive.
	if !settings.TelegramCommandsEnabled {
		settings.TelegramImportEnabled = false
		settings.TelegramAutoImport = false
	}
	if err := Validate(settings); err != nil {
		manager.loadWarning = "stored integration settings failed validation; environment defaults are active"
		return manager
	}
	manager.current = settings
	return manager
}

// jsonHasFlareSolverr reports whether a stored document already knows about the
// FlareSolverr fields. A legacy document predating the feature lacks both keys,
// so it can inherit the bootstrap endpoint; a document that saved an empty
// endpoint keeps that explicit "disabled" state across restarts.
func jsonHasFlareSolverr(data []byte) bool {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return false
	}
	_, enabled := probe["flaresolverr_enabled"]
	_, endpoint := probe["flaresolverr_endpoint"]
	return enabled || endpoint
}

// applyFlareSolverrDefaults lets a stored document that predates the feature
// inherit the environment bootstrap endpoint. An explicitly stored endpoint
// always wins; an operator who saved an empty endpoint stays disabled.
func applyFlareSolverrDefaults(settings *Settings, bootstrap Settings) {
	if settings.FlareSolverrEndpoint == "" && !settings.FlareSolverrEnabled {
		settings.FlareSolverrEndpoint = bootstrap.FlareSolverrEndpoint
		settings.FlareSolverrEnabled = bootstrap.FlareSolverrEnabled
	}
}

// jsonHasEmby reports whether a stored document already knows about the Emby
// runtime fields. A legacy document predating the feature lacks both keys and
// can inherit the environment bootstrap; once saved from the console, the
// database values win even when they are empty.
func jsonHasEmby(data []byte) bool {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return false
	}
	_, enabled := probe["emby_enabled"]
	_, url := probe["emby_url"]
	return enabled || url
}

// telegramConfigChanged reports whether a save changed anything the notifier
// or the polling supervisor reads. Unrelated card saves must not restart the
// bot or invalidate pending CSV confirmations.
func telegramConfigChanged(previous, next Settings) bool {
	return previous.TelegramConfigured != next.TelegramConfigured ||
		previous.TelegramNotificationsEnabled != next.TelegramNotificationsEnabled ||
		previous.TelegramCommandsEnabled != next.TelegramCommandsEnabled ||
		previous.TelegramBotToken != next.TelegramBotToken ||
		previous.TelegramChatID != next.TelegramChatID ||
		previous.TelegramImportEnabled != next.TelegramImportEnabled ||
		previous.TelegramAutoImport != next.TelegramAutoImport ||
		!sameLibraryIDs(previous.TelegramAllowedUserIDs, next.TelegramAllowedUserIDs) ||
		!sameLibraryIDs(previous.TelegramAllowedChatIDs, next.TelegramAllowedChatIDs)
}

// applyTelegramDefaults refreshes the Telegram runtime fields from the
// deployment bootstrap. It only runs while the operator has never saved the
// Telegram card, so environment and YAML configuration remain the startup
// fallback for existing deployments.
func applyTelegramDefaults(settings *Settings, bootstrap Settings) {
	settings.TelegramConfigured = false
	settings.TelegramNotificationsEnabled = bootstrap.TelegramNotificationsEnabled
	settings.TelegramCommandsEnabled = bootstrap.TelegramCommandsEnabled
	settings.TelegramBotToken = bootstrap.TelegramBotToken
	settings.TelegramChatID = bootstrap.TelegramChatID
	settings.TelegramAllowedUserIDs = append([]string(nil), bootstrap.TelegramAllowedUserIDs...)
	settings.TelegramAllowedChatIDs = append([]string(nil), bootstrap.TelegramAllowedChatIDs...)
	settings.TelegramImportEnabled = bootstrap.TelegramImportEnabled
	settings.TelegramAutoImport = bootstrap.TelegramAutoImport
}

func applyJavDBDefaults(settings *Settings, bootstrap Settings) {
	legacyUnset := strings.TrimSpace(settings.JavDBBaseURL) == "" &&
		strings.TrimSpace(settings.JavDBAppBaseURL) == "" &&
		settings.JavDBMinIntervalSec == 0 &&
		settings.JavDBHourlyLimit == 0 &&
		!settings.JavDBEnabled &&
		!settings.JavDBMetadata &&
		!settings.JavDBSearch &&
		!settings.JavDBRanking &&
		strings.TrimSpace(settings.JavDBCookie) == "" &&
		strings.TrimSpace(settings.JavDBAppKey) == "" &&
		strings.TrimSpace(settings.JavDBAppUsername) == "" &&
		strings.TrimSpace(settings.JavDBAppPassword) == ""
	if legacyUnset {
		settings.JavDBEnabled = bootstrap.JavDBEnabled
		settings.JavDBMetadata = bootstrap.JavDBMetadata
		settings.JavDBSearch = bootstrap.JavDBSearch
		settings.JavDBRanking = bootstrap.JavDBRanking
		settings.JavDBBaseURL = bootstrap.JavDBBaseURL
		settings.JavDBCookie = bootstrap.JavDBCookie
		settings.JavDBAppBaseURL = bootstrap.JavDBAppBaseURL
		settings.JavDBAppKey = bootstrap.JavDBAppKey
		settings.JavDBAppUsername = bootstrap.JavDBAppUsername
		settings.JavDBAppPassword = bootstrap.JavDBAppPassword
		settings.JavDBMinIntervalSec = bootstrap.JavDBMinIntervalSec
		settings.JavDBHourlyLimit = bootstrap.JavDBHourlyLimit
		return
	}
	if strings.TrimSpace(settings.JavDBBaseURL) == "" {
		settings.JavDBBaseURL = firstNonEmpty(bootstrap.JavDBBaseURL, "https://javdb.com")
	}
	if strings.TrimSpace(settings.JavDBAppBaseURL) == "" {
		settings.JavDBAppBaseURL = firstNonEmpty(bootstrap.JavDBAppBaseURL, "https://jdforrepam.com/api")
	}
	if settings.JavDBMinIntervalSec == 0 {
		settings.JavDBMinIntervalSec = clampInt(bootstrap.JavDBMinIntervalSec, 3, 60)
	}
	if settings.JavDBHourlyLimit == 0 {
		settings.JavDBHourlyLimit = clampInt(bootstrap.JavDBHourlyLimit, 10, 120)
	}
}

func (m *Manager) Settings() Settings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current
}

// Changes returns a channel that is closed after the next settings write that
// changes the Telegram configuration. Callers read the channel before taking a
// Settings snapshot so a save racing with the snapshot is still observed.
func (m *Manager) Changes() <-chan struct{} {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.change
}

// Snapshot returns the live settings together with the change signal for the
// same configuration generation. Both are read under one lock, so a caller can
// treat the pair as an atomic read transaction: the channel closes and is
// replaced whenever a Telegram-relevant setting changes, and channel identity
// therefore stays a strict generation even across A→B→A saves.
func (m *Manager) Snapshot() (Settings, <-chan struct{}) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current, m.change
}

// notifyChangedLocked wakes every observer. It must run with m.mu held after
// m.current has been replaced.
func (m *Manager) notifyChangedLocked() {
	if m.change == nil {
		return
	}
	close(m.change)
	m.change = make(chan struct{})
}

// EmbyWebhookFingerprint identifies the configuration a webhook verification
// applies to. Only the outbound URL and the inbound token matter: rotating
// either invalidates the old proof.
func EmbyWebhookFingerprint(baseURL, token string) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	token = strings.TrimSpace(token)
	if baseURL == "" || token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(baseURL + "\x00" + token))
	return hex.EncodeToString(sum[:])
}

// EmbyWebhookVerification returns the stored proof and when it was recorded.
func (m *Manager) EmbyWebhookVerification() (string, time.Time) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.current.EmbyWebhookVerifiedFor == "" {
		return "", time.Time{}
	}
	at, err := time.Parse(time.RFC3339Nano, m.current.EmbyWebhookVerifiedAt)
	if err != nil {
		return "", time.Time{}
	}
	return m.current.EmbyWebhookVerifiedFor, at
}

// MarkEmbyWebhookVerified persists the last accepted callback for a
// configuration. The fingerprint proves which URL/token the callback used; the
// timestamp lets the console show the most recent real callback.
func (m *Manager) MarkEmbyWebhookVerified(ctx context.Context, fingerprint string, at time.Time) error {
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Reject a callback authenticated for a configuration that has already
	// been rotated: the request's proof must apply to the live URL/token.
	if live := EmbyWebhookFingerprint(m.current.EmbyURL, m.current.EmbyWebhookToken); live != "" && live != fingerprint {
		return nil
	}
	at = at.UTC()
	encodedAt := at.Format(time.RFC3339Nano)
	if m.current.EmbyWebhookVerifiedFor == fingerprint {
		// Concurrent callbacks can finish out of order. The stored time is the
		// most recent real callback, so an older timestamp never rewinds it.
		if existing, err := time.Parse(time.RFC3339Nano, m.current.EmbyWebhookVerifiedAt); err == nil && !at.After(existing) {
			return nil
		}
	}
	next := m.current
	next.EmbyWebhookVerifiedFor = fingerprint
	next.EmbyWebhookVerifiedAt = encodedAt
	encoded, err := json.Marshal(next)
	if err != nil {
		return errors.New("encode integration settings")
	}
	if err := m.store.SaveSetting(ctx, DBKey, encoded, true); err != nil {
		return fmt.Errorf("save integration settings: %w", err)
	}
	m.current = next
	return nil
}

func (m *Manager) View() View {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return makeView(m.current, m.loadWarning)
}

func makeView(settings Settings, loadWarning string) View {
	cookiePresent := strings.TrimSpace(settings.JavDBCookie) != ""
	keyPresent := strings.TrimSpace(settings.JavDBAppKey) != ""
	userPresent := strings.TrimSpace(settings.JavDBAppUsername) != ""
	passPresent := strings.TrimSpace(settings.JavDBAppPassword) != ""
	appReady := keyPresent
	hasLogin := cookiePresent || (keyPresent && userPresent && passPresent)
	activeChannel := ""
	if settings.JavDBEnabled {
		if keyPresent {
			activeChannel = "app"
		} else {
			activeChannel = "web"
		}
	}
	configured := settings.JavDBEnabled || cookiePresent || keyPresent || userPresent || passPresent
	intervalSec := settings.JavDBMinIntervalSec
	if intervalSec <= 0 {
		intervalSec = 5
	}
	hourlyLimit := settings.JavDBHourlyLimit
	if hourlyLimit <= 0 {
		hourlyLimit = 60
	}
	minuteLimit := 5
	if hourlyLimit < minuteLimit {
		minuteLimit = hourlyLimit
	}
	return View{
		AVFanBaseURL:           settings.AVFanBaseURL,
		AVFanCookiePresent:     strings.TrimSpace(settings.AVFanCookie) != "",
		SehuatangBaseURL:       settings.SehuatangBaseURL,
		SehuatangCookiePresent: strings.TrimSpace(settings.SehuatangCookie) != "",
		SehuatangForumID:       settings.SehuatangForumID,
		QBittorrentURL:         settings.QBittorrentURL,
		QBittorrentUser:        settings.QBittorrentUser,
		QBittorrentPassPresent: strings.TrimSpace(settings.QBittorrentPass) != "",
		QBittorrentSaveDir:     settings.QBittorrentSaveDir,
		CD2URL:                 settings.CD2URL,
		CD2AuthMode:            cd2AuthMode(settings),
		CD2TokenPresent:        strings.TrimSpace(settings.CD2Token) != "",
		CD2Username:            settings.CD2Username,
		CD2PasswordPresent:     strings.TrimSpace(settings.CD2Password) != "",
		CD2SaveDir:             settings.CD2SaveDir,
		AutoSync:               settings.AutoSync,
		SyncIntervalMin:        settings.SyncIntervalMin,
		IntegratedSourcesReady: strings.TrimSpace(settings.SehuatangBaseURL) != "" &&
			strings.TrimSpace(settings.SehuatangCookie) != "",
		QBittorrentReady: strings.TrimSpace(settings.QBittorrentURL) != "" &&
			strings.TrimSpace(settings.QBittorrentUser) != "" &&
			strings.TrimSpace(settings.QBittorrentPass) != "",
		CD2Ready:                  strings.TrimSpace(settings.CD2URL) != "" && cd2CredentialsPresent(settings),
		JavDBEnabled:              settings.JavDBEnabled,
		JavDBMetadata:             settings.JavDBMetadata,
		JavDBSearch:               settings.JavDBSearch,
		JavDBRanking:              settings.JavDBRanking,
		JavDBBaseURL:              firstNonEmpty(settings.JavDBBaseURL, "https://javdb.com"),
		JavDBAppBaseURL:           firstNonEmpty(settings.JavDBAppBaseURL, "https://jdforrepam.com/api"),
		JavDBCookiePresent:        cookiePresent,
		JavDBAppKeyPresent:        keyPresent,
		JavDBAppUsernamePresent:   userPresent,
		JavDBAppPasswordPresent:   passPresent,
		JavDBAppReady:             appReady,
		JavDBHasLogin:             hasLogin,
		JavDBActiveChannel:        activeChannel,
		JavDBConfigured:           configured,
		JavDBMinIntervalSec:       intervalSec,
		JavDBHourlyLimit:          hourlyLimit,
		JavDBMinuteLimit:          minuteLimit,
		JavDBHourLimit:            hourlyLimit,
		FlareSolverrEnabled:       settings.FlareSolverrEnabled,
		FlareSolverrEndpoint:      strings.TrimSpace(settings.FlareSolverrEndpoint),
		FlareSolverrConfigured:    strings.TrimSpace(settings.FlareSolverrEndpoint) != "",
		EmbyEnabled:               settings.EmbyEnabled,
		EmbyURL:                   settings.EmbyURL,
		EmbyAPIKeyPresent:         strings.TrimSpace(settings.EmbyAPIKey) != "",
		EmbyUserID:                settings.EmbyUserID,
		EmbyWebhookTokenPresent:   strings.TrimSpace(settings.EmbyWebhookToken) != "",
		EmbyAutoSync:              settings.EmbyAutoSync,
		EmbySyncIntervalMin:       embyInterval(settings),
		EmbyLibraryIDs:            append([]string(nil), settings.EmbyLibraryIDs...),
		EmbyLibraryNames:          settings.EmbyLibraryNames,
		EmbyAllowDelete:           settings.EmbyAllowDelete,
		UpgradeCleanupDefaultMode: UpgradeCleanupDefaultMode(settings),
		EmbyReady: strings.TrimSpace(settings.EmbyURL) != "" &&
			strings.TrimSpace(settings.EmbyAPIKey) != "",
		TelegramConfigured:           settings.TelegramConfigured,
		TelegramNotificationsEnabled: settings.TelegramNotificationsEnabled,
		TelegramCommandsEnabled:      settings.TelegramCommandsEnabled,
		TelegramBotTokenPresent:      strings.TrimSpace(settings.TelegramBotToken) != "",
		TelegramChatID:               strings.TrimSpace(settings.TelegramChatID),
		TelegramAllowedUserIDs:       append([]string(nil), settings.TelegramAllowedUserIDs...),
		TelegramAllowedChatIDs:       append([]string(nil), settings.TelegramAllowedChatIDs...),
		TelegramImportEnabled:        settings.TelegramImportEnabled,
		TelegramAutoImport:           settings.TelegramAutoImport,
		TelegramReady:                strings.TrimSpace(settings.TelegramBotToken) != "",
		TelegramNotificationsReady: strings.TrimSpace(settings.TelegramBotToken) != "" &&
			strings.TrimSpace(settings.TelegramChatID) != "" && settings.TelegramNotificationsEnabled,
		TelegramCommandsReady: strings.TrimSpace(settings.TelegramBotToken) != "" &&
			settings.TelegramCommandsEnabled,
		LoadWarning: loadWarning,
	}
}

// embyInterval returns the effective Emby sync interval, defaulting to 60
// minutes so a zero-valued legacy document cannot disable the scheduler.
func embyInterval(settings Settings) int {
	minutes := settings.EmbySyncIntervalMin
	if minutes < 5 {
		return 60
	}
	if minutes > 1440 {
		return 1440
	}
	return minutes
}

// UpgradeCleanupDefaultMode returns the effective global cleanup mode, falling
// back to "confirm" for legacy settings rows that predate the field.
func UpgradeCleanupDefaultMode(settings Settings) string {
	switch strings.ToLower(strings.TrimSpace(settings.UpgradeCleanupDefaultMode)) {
	case "auto":
		return "auto"
	case "keep":
		return "keep"
	case "confirm":
		return "confirm"
	default:
		return "confirm"
	}
}

func (m *Manager) Update(ctx context.Context, update Update) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.current
	next.AVFanBaseURL = firstNonEmpty(update.AVFanBaseURL, next.AVFanBaseURL)
	next.AVFanCookie = firstNonEmpty(update.AVFanCookie, next.AVFanCookie)
	next.SehuatangBaseURL = firstNonEmpty(update.SehuatangBaseURL, next.SehuatangBaseURL)
	next.SehuatangCookie = firstNonEmpty(update.SehuatangCookie, next.SehuatangCookie)
	next.SehuatangForumID = firstNonEmpty(update.SehuatangForumID, next.SehuatangForumID)
	next.QBittorrentURL = firstNonEmpty(update.QBittorrentURL, next.QBittorrentURL)
	next.QBittorrentUser = firstNonEmpty(update.QBittorrentUser, next.QBittorrentUser)
	next.QBittorrentPass = firstNonEmpty(update.QBittorrentPass, next.QBittorrentPass)
	next.QBittorrentSaveDir = firstNonEmpty(update.QBittorrentSaveDir, next.QBittorrentSaveDir)
	next.CD2URL = firstNonEmpty(update.CD2URL, next.CD2URL)
	next.CD2AuthMode = firstNonEmpty(strings.ToLower(strings.TrimSpace(update.CD2AuthMode)), next.CD2AuthMode)
	next.CD2Token = firstNonEmpty(update.CD2Token, next.CD2Token)
	next.CD2Username = firstNonEmpty(update.CD2Username, next.CD2Username)
	next.CD2Password = firstNonEmpty(update.CD2Password, next.CD2Password)
	next.CD2SaveDir = firstNonEmpty(update.CD2SaveDir, next.CD2SaveDir)
	next.AutoSync = update.AutoSync
	if update.SyncIntervalMin > 0 {
		next.SyncIntervalMin = update.SyncIntervalMin
	}
	if update.JavDBEnabled != nil {
		next.JavDBEnabled = *update.JavDBEnabled
	}
	if update.JavDBMetadata != nil {
		next.JavDBMetadata = *update.JavDBMetadata
	}
	if update.JavDBSearch != nil {
		next.JavDBSearch = *update.JavDBSearch
	}
	if update.JavDBRanking != nil {
		next.JavDBRanking = *update.JavDBRanking
	}
	next.JavDBBaseURL = strings.TrimRight(firstNonEmpty(update.JavDBBaseURL, next.JavDBBaseURL), "/")
	next.JavDBCookie = firstNonEmpty(update.JavDBCookie, next.JavDBCookie)
	next.JavDBAppBaseURL = strings.TrimRight(firstNonEmpty(update.JavDBAppBaseURL, next.JavDBAppBaseURL), "/")
	next.JavDBAppKey = firstNonEmpty(update.JavDBAppKey, next.JavDBAppKey)
	next.JavDBAppUsername = firstNonEmpty(update.JavDBAppUsername, next.JavDBAppUsername)
	next.JavDBAppPassword = firstNonEmpty(update.JavDBAppPassword, next.JavDBAppPassword)
	if update.JavDBMinIntervalSec != nil && *update.JavDBMinIntervalSec > 0 {
		next.JavDBMinIntervalSec = *update.JavDBMinIntervalSec
	}
	if update.JavDBHourlyLimit != nil && *update.JavDBHourlyLimit > 0 {
		next.JavDBHourlyLimit = *update.JavDBHourlyLimit
	}
	if update.FlareSolverrEnabled != nil {
		next.FlareSolverrEnabled = *update.FlareSolverrEnabled
	}
	if update.FlareSolverrEndpoint != nil {
		next.FlareSolverrEndpoint = strings.TrimRight(strings.TrimSpace(*update.FlareSolverrEndpoint), "/")
	}
	// Do not leave the UI in a "enabled but unsolvable" state: an empty endpoint
	// can never serve a challenge, so the effective flag drops to false.
	if strings.TrimSpace(next.FlareSolverrEndpoint) == "" {
		next.FlareSolverrEnabled = false
	}
	if update.EmbyEnabled != nil {
		next.EmbyEnabled = *update.EmbyEnabled
	}
	next.EmbyURL = strings.TrimRight(firstNonEmpty(update.EmbyURL, next.EmbyURL), "/")
	next.EmbyAPIKey = firstNonEmpty(update.EmbyAPIKey, next.EmbyAPIKey)
	next.EmbyUserID = firstNonEmpty(update.EmbyUserID, next.EmbyUserID)
	next.EmbyWebhookToken = firstNonEmpty(update.EmbyWebhookToken, next.EmbyWebhookToken)
	if update.EmbyAutoSync != nil {
		next.EmbyAutoSync = *update.EmbyAutoSync
	}
	if update.EmbySyncIntervalMin != nil && *update.EmbySyncIntervalMin > 0 {
		next.EmbySyncIntervalMin = clampInt(*update.EmbySyncIntervalMin, 5, 1440)
	}
	if update.EmbyLibraryIDs != nil {
		next.EmbyLibraryIDs = normalizeIDs(update.EmbyLibraryIDs)
	}
	if update.EmbyLibraryNames != nil {
		next.EmbyLibraryNames = update.EmbyLibraryNames
	}
	if update.EmbyAllowDelete != nil {
		next.EmbyAllowDelete = *update.EmbyAllowDelete
	}
	if update.UpgradeCleanupDefaultMode != nil {
		next.UpgradeCleanupDefaultMode = strings.ToLower(strings.TrimSpace(*update.UpgradeCleanupDefaultMode))
	}
	telegramTouched := false
	if update.TelegramNotificationsEnabled != nil {
		next.TelegramNotificationsEnabled = *update.TelegramNotificationsEnabled
		telegramTouched = true
	}
	if update.TelegramCommandsEnabled != nil {
		next.TelegramCommandsEnabled = *update.TelegramCommandsEnabled
		telegramTouched = true
	}
	if update.TelegramBotToken != nil {
		next.TelegramBotToken = strings.TrimSpace(*update.TelegramBotToken)
		telegramTouched = true
	}
	if update.TelegramChatID != nil {
		next.TelegramChatID = strings.TrimSpace(*update.TelegramChatID)
		telegramTouched = true
	}
	if update.TelegramAllowedUserIDs != nil {
		next.TelegramAllowedUserIDs = normalizeIDs(*update.TelegramAllowedUserIDs)
		telegramTouched = true
	}
	if update.TelegramAllowedChatIDs != nil {
		next.TelegramAllowedChatIDs = normalizeIDs(*update.TelegramAllowedChatIDs)
		telegramTouched = true
	}
	if update.TelegramImportEnabled != nil {
		next.TelegramImportEnabled = *update.TelegramImportEnabled
		telegramTouched = true
	}
	if update.TelegramAutoImport != nil {
		next.TelegramAutoImport = *update.TelegramAutoImport
		telegramTouched = true
	}
	if telegramTouched {
		// Saving the card makes the database values authoritative, including
		// explicit false switches and empty lists. Before this point a load
		// keeps refreshing them from the deployment bootstrap, so legacy
		// documents that no operator has saved keep working as before.
		next.TelegramConfigured = true
		// CSV import is delivered by the long-poll receive loop. Disabling
		// receive therefore clears the import switches instead of leaving a
		// saved "accepts CSV" state that can never receive a file.
		if !next.TelegramCommandsEnabled {
			next.TelegramImportEnabled = false
			next.TelegramAutoImport = false
		}
		// A UI-managed configuration that receives commands must carry an
		// explicit user allow-list. An empty list would otherwise authorize
		// every Telegram user (Client.Authorized treats it as "allow all" for
		// legacy deployments).
		if next.TelegramCommandsEnabled && len(next.TelegramAllowedUserIDs) == 0 {
			return View{}, errors.New("enable Telegram commands only with at least one allowed user ID")
		}
	}
	// An Emby card without a URL cannot monitor anything, so keep the effective
	// switch off instead of silently saving a half-configured integration.
	if strings.TrimSpace(next.EmbyURL) == "" {
		next.EmbyEnabled = false
	}
	if next.EmbyURL != m.current.EmbyURL || next.EmbyWebhookToken != m.current.EmbyWebhookToken {
		// A different server or a rotated token invalidates the previous proof.
		next.EmbyWebhookVerifiedFor = ""
		next.EmbyWebhookVerifiedAt = ""
	}
	// Any change to what the Emby connection actually monitors starts a new
	// configuration period. Old scans may still describe the library, but they
	// were taken under a different configuration and must not be trusted until
	// the current period has its own complete scan.
	if next.EmbyEnabled != m.current.EmbyEnabled ||
		next.EmbyURL != m.current.EmbyURL ||
		next.EmbyAPIKey != m.current.EmbyAPIKey ||
		next.EmbyUserID != m.current.EmbyUserID ||
		!sameLibraryIDs(next.EmbyLibraryIDs, m.current.EmbyLibraryIDs) {
		next.EmbyConfigGeneration = m.current.EmbyConfigGeneration + 1
	}
	if next.JavDBAppBaseURL != m.current.JavDBAppBaseURL ||
		next.JavDBAppKey != m.current.JavDBAppKey ||
		next.JavDBAppUsername != m.current.JavDBAppUsername ||
		next.JavDBAppPassword != m.current.JavDBAppPassword {
		next.JavDBAppToken = ""
		next.JavDBAppTokenExpiresAt = ""
	}
	if next.JavDBDeviceID == "" && (next.JavDBAppKey != "" || next.JavDBAppUsername != "") {
		next.JavDBDeviceID = newUUIDv4()
	}
	if err := Validate(next); err != nil {
		return View{}, err
	}
	// Only a Telegram-relevant save restarts the poller and drops pending CSV
	// confirmations; saving another card must not interrupt a running bot.
	telegramChanged := telegramConfigChanged(m.current, next)
	encoded, err := json.Marshal(next)
	if err != nil {
		return View{}, errors.New("encode integration settings")
	}
	if err := m.store.SaveSetting(ctx, DBKey, encoded, true); err != nil {
		return View{}, fmt.Errorf("save integration settings: %w", err)
	}
	m.current = next
	m.loadWarning = ""
	if telegramChanged {
		m.notifyChangedLocked()
	}
	return makeView(next, ""), nil
}

func (m *Manager) ClearJavDB(ctx context.Context) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.current
	next.JavDBEnabled = false
	next.JavDBMetadata = true
	next.JavDBSearch = true
	next.JavDBRanking = false
	next.JavDBBaseURL = "https://javdb.com"
	next.JavDBCookie = ""
	next.JavDBAppBaseURL = "https://jdforrepam.com/api"
	next.JavDBAppKey = ""
	next.JavDBAppUsername = ""
	next.JavDBAppPassword = ""
	next.JavDBDeviceID = ""
	next.JavDBAppToken = ""
	next.JavDBAppTokenExpiresAt = ""
	next.JavDBMinIntervalSec = 5
	next.JavDBHourlyLimit = 60
	if err := Validate(next); err != nil {
		return View{}, err
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return View{}, errors.New("encode integration settings")
	}
	if err := m.store.SaveSetting(ctx, DBKey, encoded, true); err != nil {
		return View{}, fmt.Errorf("clear JavDB integration settings: %w", err)
	}
	m.current = next
	m.loadWarning = ""
	return makeView(next, ""), nil
}

func (m *Manager) SaveJavDBSession(ctx context.Context, deviceID, token string, expiresAt time.Time) error {
	deviceID = strings.TrimSpace(deviceID)
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.current
	if next.JavDBAppKey == "" {
		return nil
	}
	if deviceID != "" {
		next.JavDBDeviceID = deviceID
	}
	next.JavDBAppToken = token
	if !expiresAt.IsZero() {
		next.JavDBAppTokenExpiresAt = expiresAt.UTC().Format(time.RFC3339)
	} else {
		next.JavDBAppTokenExpiresAt = ""
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return errors.New("encode JavDB session")
	}
	if err := m.store.SaveSetting(ctx, DBKey, encoded, true); err != nil {
		return fmt.Errorf("save JavDB session: %w", err)
	}
	m.current = next
	return nil
}

func (m *Manager) SetAVFanCookie(ctx context.Context, cookie string) (View, error) {
	cookie = strings.TrimSpace(cookie)
	if len(cookie) > 16<<10 || strings.ContainsAny(cookie, "\r\n") {
		return View{}, errors.New("invalid AVFan session cookie")
	}
	current := m.Settings()
	return m.Update(ctx, Update{
		AVFanCookie:     cookie,
		AutoSync:        current.AutoSync,
		SyncIntervalMin: current.SyncIntervalMin,
	})
}

func (m *Manager) Reset(ctx context.Context) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.bootstrap
	// Returning to bootstrap settings is still a configuration change: scans
	// from the period that was just discarded must not become trusted again.
	// The bumped generation is persisted together with the bootstrap defaults;
	// deleting the row alone would leave a restart on the bootstrap generation
	// and silently re-trust the discarded period's scans.
	next.EmbyConfigGeneration = m.current.EmbyConfigGeneration + 1
	encoded, err := json.Marshal(next)
	if err != nil {
		return View{}, errors.New("encode integration settings")
	}
	if err := m.store.SaveSetting(ctx, DBKey, encoded, true); err != nil {
		return View{}, fmt.Errorf("reset integration settings: %w", err)
	}
	m.current = next
	m.loadWarning = ""
	m.notifyChangedLocked()
	return makeView(m.current, ""), nil
}

func (m *Manager) Interval() time.Duration {
	m.mu.RLock()
	defer m.mu.RUnlock()
	minutes := m.current.SyncIntervalMin
	if minutes < 5 {
		minutes = 30
	}
	return time.Duration(minutes) * time.Minute
}

func Validate(settings Settings) error {
	if len(settings.AVFanCookie) > 16<<10 || strings.ContainsAny(settings.AVFanCookie, "\r\n") {
		return errors.New("AVFan session cookie is invalid")
	}
	for label, raw := range map[string]string{
		"AVFan base URL":       settings.AVFanBaseURL,
		"SeHuaTang base URL":   settings.SehuatangBaseURL,
		"JavDB base URL":       settings.JavDBBaseURL,
		"JavDB App base URL":   settings.JavDBAppBaseURL,
		"qBittorrent URL":      settings.QBittorrentURL,
		"CloudDrive2 endpoint": settings.CD2URL,
	} {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return fmt.Errorf("%s must be an http:// or https:// URL", label)
		}
	}
	for label, path := range map[string]string{
		"qBittorrent save directory": settings.QBittorrentSaveDir,
		"CloudDrive2 save directory": settings.CD2SaveDir,
	} {
		if path != "" && !strings.HasPrefix(path, "/") {
			return fmt.Errorf("%s must start with /", label)
		}
	}
	switch settings.CD2AuthMode {
	case "", "token", "password":
	default:
		return errors.New(`CloudDrive2 auth mode must be "token" or "password"`)
	}
	if strings.ContainsAny(settings.CD2Username, "\r\n") || len(settings.CD2Username) > 320 {
		return errors.New("CloudDrive2 username is invalid")
	}
	if len(strings.TrimSpace(settings.CD2Password)) > 1024 {
		return errors.New("CloudDrive2 password is too long")
	}
	if settings.SyncIntervalMin != 0 && (settings.SyncIntervalMin < 5 || settings.SyncIntervalMin > 1440) {
		return errors.New("sync interval must be between 5 and 1440 minutes")
	}
	if settings.SehuatangForumID != "" {
		forumID, err := strconv.Atoi(strings.TrimSpace(settings.SehuatangForumID))
		if err != nil || forumID < 1 || forumID > 99999 {
			return errors.New("SeHuaTang forum id must be a positive integer")
		}
	}
	if len(settings.JavDBCookie) > 16<<10 || strings.ContainsAny(settings.JavDBCookie, "\r\n") {
		return errors.New("JavDB cookie is invalid")
	}
	if strings.ContainsAny(settings.JavDBAppUsername, "\r\n") || len(settings.JavDBAppUsername) > 320 {
		return errors.New("JavDB username is invalid")
	}
	if strings.ContainsAny(settings.JavDBAppKey, "\r\n") || len(settings.JavDBAppKey) > 512 {
		return errors.New("JavDB API key is invalid")
	}
	if strings.ContainsAny(settings.JavDBAppPassword, "\r\n") || len(settings.JavDBAppPassword) > 1024 {
		return errors.New("JavDB password is invalid")
	}
	if settings.JavDBMinIntervalSec != 0 && (settings.JavDBMinIntervalSec < 3 || settings.JavDBMinIntervalSec > 60) {
		return errors.New("JavDB min interval must be between 3 and 60 seconds")
	}
	if settings.JavDBHourlyLimit != 0 && (settings.JavDBHourlyLimit < 10 || settings.JavDBHourlyLimit > 120) {
		return errors.New("JavDB hourly limit must be between 10 and 120 requests")
	}
	if endpoint := strings.TrimSpace(settings.FlareSolverrEndpoint); endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return errors.New("FlareSolverr endpoint must be an http:// or https:// URL")
		}
	}
	if endpoint := strings.TrimSpace(settings.EmbyURL); endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return errors.New("Emby URL must be an http:// or https:// URL")
		}
	}
	if settings.EmbySyncIntervalMin != 0 &&
		(settings.EmbySyncIntervalMin < 5 || settings.EmbySyncIntervalMin > 1440) {
		return errors.New("Emby sync interval must be between 5 and 1440 minutes")
	}
	if len(settings.EmbyAPIKey) > 4096 || strings.ContainsAny(settings.EmbyAPIKey, "\r\n") {
		return errors.New("Emby API key is invalid")
	}
	if len(settings.EmbyWebhookToken) > 512 || strings.ContainsAny(settings.EmbyWebhookToken, "\r\n") {
		return errors.New("Emby webhook token is invalid")
	}
	for _, id := range settings.EmbyLibraryIDs {
		if len(id) > 256 || strings.ContainsAny(id, "\r\n") {
			return errors.New("Emby library id is invalid")
		}
	}
	switch strings.ToLower(strings.TrimSpace(settings.UpgradeCleanupDefaultMode)) {
	case "", "confirm", "auto", "keep":
	default:
		return errors.New("upgrade cleanup default mode must be confirm, auto, or keep")
	}
	// The token value itself never appears in an error or log line. Only its
	// shape is checked; an empty token is valid and simply disables the bot.
	if len(settings.TelegramBotToken) > 1024 || strings.ContainsAny(settings.TelegramBotToken, "\r\n") {
		return errors.New("Telegram Bot Token is invalid")
	}
	if len(settings.TelegramChatID) > 128 || strings.ContainsAny(settings.TelegramChatID, "\r\n") {
		return errors.New("Telegram notification Chat ID is invalid")
	}
	for _, id := range settings.TelegramAllowedUserIDs {
		if len(id) > 64 || strings.ContainsAny(id, "\r\n") {
			return errors.New("Telegram allowed user ID is invalid")
		}
	}
	for _, id := range settings.TelegramAllowedChatIDs {
		if len(id) > 64 || strings.ContainsAny(id, "\r\n") {
			return errors.New("Telegram allowed chat ID is invalid")
		}
	}
	return nil
}

// cd2AuthMode reports the effective CloudDrive2 auth mode. Configurations
// saved before password login existed have no mode and use the API token.
// ResolveCD2AuthMode reports the effective CloudDrive2 auth mode for settings
// that may predate the explicit mode field.
func ResolveCD2AuthMode(settings Settings) string {
	return cd2AuthMode(settings)
}

func cd2AuthMode(settings Settings) string {
	switch strings.ToLower(strings.TrimSpace(settings.CD2AuthMode)) {
	case "password":
		return "password"
	case "token":
		return "token"
	default:
		if strings.TrimSpace(settings.CD2Token) == "" && strings.TrimSpace(settings.CD2Username) != "" {
			return "password"
		}
		return "token"
	}
}

func cd2CredentialsPresent(settings Settings) bool {
	if cd2AuthMode(settings) == "password" {
		return strings.TrimSpace(settings.CD2Username) != "" && strings.TrimSpace(settings.CD2Password) != ""
	}
	return strings.TrimSpace(settings.CD2Token) != ""
}

func firstNonEmpty(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}

// normalizeIDs trims and de-duplicates Emby library ids while preserving order.
func normalizeIDs(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// sameLibraryIDs compares two already-normalized library scopes as sets, so a
// console save that only reorders the same ids is not a configuration change.
func sameLibraryIDs(left, right []string) bool {
	leftSet := map[string]bool{}
	for _, id := range left {
		if id = strings.TrimSpace(id); id != "" {
			leftSet[id] = true
		}
	}
	rightSet := map[string]bool{}
	for _, id := range right {
		if id = strings.TrimSpace(id); id != "" {
			rightSet[id] = true
		}
	}
	if len(leftSet) != len(rightSet) {
		return false
	}
	for id := range leftSet {
		if !rightSet[id] {
			return false
		}
	}
	return true
}

func isMissingTableOrSetting(err error) bool {
	return errors.Is(err, store.ErrNotFound) || store.IsMissingRelation(err)
}

func envBool(name string, fallback bool) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	if value == "" {
		return fallback
	}
	return value == "1" || value == "true" || value == "yes" || value == "on"
}

func envInt(name string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func clampInt(value, minValue, maxValue int) int {
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

func newUUIDv4() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("secar-%d", time.Now().UnixNano())
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}

// NewWebhookToken returns a high-entropy inbound token. It is generated on the
// server so the browser never has to be the source of an auth secret.
func NewWebhookToken() (string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", errors.New("generate webhook token")
	}
	return hex.EncodeToString(raw[:]), nil
}
