package integrations

import (
	"context"
	"crypto/rand"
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
}

type View struct {
	AVFanBaseURL            string `json:"avfan_base_url"`
	AVFanCookiePresent      bool   `json:"avfan_cookie_present"`
	SehuatangBaseURL        string `json:"sehuatang_base_url"`
	SehuatangCookiePresent  bool   `json:"sehuatang_cookie_present"`
	SehuatangForumID        string `json:"sehuatang_forum_id"`
	QBittorrentURL          string `json:"qbittorrent_url"`
	QBittorrentUser         string `json:"qbittorrent_user"`
	QBittorrentPassPresent  bool   `json:"qbittorrent_password_present"`
	QBittorrentSaveDir      string `json:"qbittorrent_save_dir"`
	CD2URL                  string `json:"cd2_url"`
	CD2AuthMode             string `json:"cd2_auth_mode"`
	CD2TokenPresent         bool   `json:"cd2_token_present"`
	CD2Username             string `json:"cd2_username"`
	CD2PasswordPresent      bool   `json:"cd2_password_present"`
	CD2SaveDir              string `json:"cd2_save_dir"`
	AutoSync                bool   `json:"auto_sync"`
	SyncIntervalMin         int    `json:"sync_interval_minutes"`
	IntegratedSourcesReady  bool   `json:"integrated_sources_ready"`
	QBittorrentReady        bool   `json:"qbittorrent_ready"`
	CD2Ready                bool   `json:"cd2_ready"`
	JavDBEnabled            bool   `json:"javdb_enabled"`
	JavDBMetadata           bool   `json:"javdb_metadata"`
	JavDBSearch             bool   `json:"javdb_search"`
	JavDBRanking            bool   `json:"javdb_ranking"`
	JavDBBaseURL            string `json:"javdb_base_url"`
	JavDBAppBaseURL         string `json:"javdb_app_base_url"`
	JavDBCookiePresent      bool   `json:"javdb_cookie_present"`
	JavDBAppKeyPresent      bool   `json:"javdb_app_key_present"`
	JavDBAppUsernamePresent bool   `json:"javdb_app_username_present"`
	JavDBAppPasswordPresent bool   `json:"javdb_app_password_present"`
	JavDBAppReady           bool   `json:"javdb_app_ready"`
	JavDBHasLogin           bool   `json:"javdb_has_login"`
	JavDBActiveChannel      string `json:"javdb_active_channel"`
	JavDBConfigured         bool   `json:"javdb_configured"`
	JavDBMinIntervalSec     int    `json:"javdb_min_interval_seconds"`
	JavDBHourlyLimit        int    `json:"javdb_hourly_limit"`
	JavDBGuardState         string `json:"javdb_guard_state,omitempty"`
	JavDBGuardReason        string `json:"javdb_guard_reason,omitempty"`
	JavDBCooldownUntil      string `json:"javdb_cooldown_until,omitempty"`
	JavDBMinuteUsed         int    `json:"javdb_minute_used"`
	JavDBMinuteLimit        int    `json:"javdb_minute_limit"`
	JavDBHourUsed           int    `json:"javdb_hour_used"`
	JavDBHourLimit          int    `json:"javdb_hour_limit"`
	FlareSolverrEnabled     bool   `json:"flaresolverr_enabled"`
	FlareSolverrEndpoint    string `json:"flaresolverr_endpoint"`
	FlareSolverrConfigured  bool   `json:"flaresolverr_configured"`
	LoadWarning             string `json:"load_warning,omitempty"`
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
	return Settings{
		AVFanBaseURL:         strings.TrimRight(avfanURL, "/"),
		AVFanCookie:          strings.TrimSpace(cfg.AVFanCookie),
		SehuatangBaseURL:     strings.TrimRight(sehuatangURL, "/"),
		SehuatangCookie:      cfg.SehuatangCookie,
		SehuatangForumID:     "103",
		QBittorrentURL:       strings.TrimRight(cfg.Qbittorrent.URL, "/"),
		QBittorrentUser:      cfg.Qbittorrent.Username,
		QBittorrentPass:      cfg.Qbittorrent.Password,
		QBittorrentSaveDir:   strings.TrimRight(qbRoot, "/"),
		CD2URL:               strings.TrimRight(strings.TrimSpace(os.Getenv("MGB_CD2_URL")), "/"),
		CD2AuthMode:          strings.ToLower(strings.TrimSpace(os.Getenv("MGB_CD2_AUTH_MODE"))),
		CD2Token:             strings.TrimSpace(os.Getenv("MGB_CD2_TOKEN")),
		CD2Username:          strings.TrimSpace(os.Getenv("MGB_CD2_USERNAME")),
		CD2Password:          os.Getenv("MGB_CD2_PASSWORD"),
		CD2SaveDir:           strings.TrimRight(strings.TrimSpace(os.Getenv("MGB_CD2_SAVE_DIR")), "/"),
		AutoSync:             envBool("MGB_AVFAN_AUTO_SYNC", true),
		SyncIntervalMin:      envInt("MGB_AVFAN_SYNC_INTERVAL_MINUTES", 30),
		JavDBEnabled:         javdbEnabled,
		JavDBMetadata:        javdbMetadata,
		JavDBSearch:          javdbSearch,
		JavDBRanking:         cfg.JavDB.Ranking,
		JavDBBaseURL:         strings.TrimRight(javdbBaseURL, "/"),
		JavDBCookie:          strings.TrimSpace(cfg.JavDB.Cookie),
		JavDBAppBaseURL:      strings.TrimRight(javdbAppBaseURL, "/"),
		JavDBAppKey:          strings.TrimSpace(cfg.JavDB.AppKey),
		JavDBAppUsername:     strings.TrimSpace(cfg.JavDB.AppUsername),
		JavDBAppPassword:     strings.TrimSpace(cfg.JavDB.AppPassword),
		JavDBMinIntervalSec:  javdbInterval,
		JavDBHourlyLimit:     javdbHourly,
		FlareSolverrEnabled:  cfg.FlareSolverr.Enabled,
		FlareSolverrEndpoint: strings.TrimRight(strings.TrimSpace(cfg.FlareSolverr.Endpoint), "/"),
	}
}

func NewManager(ctx context.Context, settingStore SettingStore, cfg config.Config) *Manager {
	manager := &Manager{store: settingStore, current: Bootstrap(cfg)}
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
	if !jsonHasFlareSolverr(data) {
		applyFlareSolverrDefaults(&settings, manager.bootstrap)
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
		CD2Ready:                strings.TrimSpace(settings.CD2URL) != "" && cd2CredentialsPresent(settings),
		JavDBEnabled:            settings.JavDBEnabled,
		JavDBMetadata:           settings.JavDBMetadata,
		JavDBSearch:             settings.JavDBSearch,
		JavDBRanking:            settings.JavDBRanking,
		JavDBBaseURL:            firstNonEmpty(settings.JavDBBaseURL, "https://javdb.com"),
		JavDBAppBaseURL:         firstNonEmpty(settings.JavDBAppBaseURL, "https://jdforrepam.com/api"),
		JavDBCookiePresent:      cookiePresent,
		JavDBAppKeyPresent:      keyPresent,
		JavDBAppUsernamePresent: userPresent,
		JavDBAppPasswordPresent: passPresent,
		JavDBAppReady:           appReady,
		JavDBHasLogin:           hasLogin,
		JavDBActiveChannel:      activeChannel,
		JavDBConfigured:         configured,
		JavDBMinIntervalSec:     intervalSec,
		JavDBHourlyLimit:        hourlyLimit,
		JavDBMinuteLimit:        minuteLimit,
		JavDBHourLimit:          hourlyLimit,
		FlareSolverrEnabled:     settings.FlareSolverrEnabled,
		FlareSolverrEndpoint:    strings.TrimSpace(settings.FlareSolverrEndpoint),
		FlareSolverrConfigured:  strings.TrimSpace(settings.FlareSolverrEndpoint) != "",
		LoadWarning:             loadWarning,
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
	encoded, err := json.Marshal(next)
	if err != nil {
		return View{}, errors.New("encode integration settings")
	}
	if err := m.store.SaveSetting(ctx, DBKey, encoded, true); err != nil {
		return View{}, fmt.Errorf("save integration settings: %w", err)
	}
	m.current = next
	m.loadWarning = ""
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
	_ = m.store.DeleteSetting(ctx, DBKey)
	m.current = m.bootstrap
	m.loadWarning = ""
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
