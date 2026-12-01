package integrations

import (
	"context"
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
	AVFanBaseURL       string `json:"avfan_base_url"`
	AVFanCookie        string `json:"avfan_cookie,omitempty"`
	SehuatangBaseURL   string `json:"sehuatang_base_url"`
	SehuatangCookie    string `json:"sehuatang_cookie,omitempty"`
	SehuatangForumID   string `json:"sehuatang_forum_id,omitempty"`
	QBittorrentURL     string `json:"qbittorrent_url"`
	QBittorrentUser    string `json:"qbittorrent_user,omitempty"`
	QBittorrentPass    string `json:"qbittorrent_password,omitempty"`
	QBittorrentSaveDir string `json:"qbittorrent_save_dir"`
	CD2URL             string `json:"cd2_url"`
	CD2AuthMode        string `json:"cd2_auth_mode,omitempty"`
	CD2Token           string `json:"cd2_token,omitempty"`
	CD2Username        string `json:"cd2_username,omitempty"`
	CD2Password        string `json:"cd2_password,omitempty"`
	CD2SaveDir         string `json:"cd2_save_dir"`
	AutoSync           bool   `json:"auto_sync"`
	SyncIntervalMin    int    `json:"sync_interval_minutes"`
}

type View struct {
	AVFanBaseURL           string `json:"avfan_base_url"`
	AVFanCookiePresent     bool   `json:"avfan_cookie_present"`
	SehuatangBaseURL       string `json:"sehuatang_base_url"`
	SehuatangCookiePresent bool   `json:"sehuatang_cookie_present"`
	SehuatangForumID       string `json:"sehuatang_forum_id"`
	QBittorrentURL         string `json:"qbittorrent_url"`
	QBittorrentUser        string `json:"qbittorrent_user"`
	QBittorrentPassPresent bool   `json:"qbittorrent_password_present"`
	QBittorrentSaveDir     string `json:"qbittorrent_save_dir"`
	CD2URL                 string `json:"cd2_url"`
	CD2AuthMode            string `json:"cd2_auth_mode"`
	CD2TokenPresent        bool   `json:"cd2_token_present"`
	CD2Username            string `json:"cd2_username"`
	CD2PasswordPresent     bool   `json:"cd2_password_present"`
	CD2SaveDir             string `json:"cd2_save_dir"`
	AutoSync               bool   `json:"auto_sync"`
	SyncIntervalMin        int    `json:"sync_interval_minutes"`
	IntegratedSourcesReady bool   `json:"integrated_sources_ready"`
	QBittorrentReady       bool   `json:"qbittorrent_ready"`
	CD2Ready               bool   `json:"cd2_ready"`
	LoadWarning            string `json:"load_warning,omitempty"`
}

type Update struct {
	AVFanBaseURL       string `json:"avfan_base_url"`
	AVFanCookie        string `json:"avfan_cookie"`
	SehuatangBaseURL   string `json:"sehuatang_base_url"`
	SehuatangCookie    string `json:"sehuatang_cookie"`
	SehuatangForumID   string `json:"sehuatang_forum_id"`
	QBittorrentURL     string `json:"qbittorrent_url"`
	QBittorrentUser    string `json:"qbittorrent_user"`
	QBittorrentPass    string `json:"qbittorrent_password"`
	QBittorrentSaveDir string `json:"qbittorrent_save_dir"`
	CD2URL             string `json:"cd2_url"`
	CD2AuthMode        string `json:"cd2_auth_mode"`
	CD2Token           string `json:"cd2_token"`
	CD2Username        string `json:"cd2_username"`
	CD2Password        string `json:"cd2_password"`
	CD2SaveDir         string `json:"cd2_save_dir"`
	AutoSync           bool   `json:"auto_sync"`
	SyncIntervalMin    int    `json:"sync_interval_minutes"`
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
	return Settings{
		AVFanBaseURL:       strings.TrimRight(avfanURL, "/"),
		AVFanCookie:        strings.TrimSpace(cfg.AVFanCookie),
		SehuatangBaseURL:   strings.TrimRight(sehuatangURL, "/"),
		SehuatangCookie:    cfg.SehuatangCookie,
		SehuatangForumID:   "103",
		QBittorrentURL:     strings.TrimRight(cfg.Qbittorrent.URL, "/"),
		QBittorrentUser:    cfg.Qbittorrent.Username,
		QBittorrentPass:    cfg.Qbittorrent.Password,
		QBittorrentSaveDir: strings.TrimRight(qbRoot, "/"),
		CD2URL:             strings.TrimRight(strings.TrimSpace(os.Getenv("MGB_CD2_URL")), "/"),
		CD2AuthMode:        strings.ToLower(strings.TrimSpace(os.Getenv("MGB_CD2_AUTH_MODE"))),
		CD2Token:           strings.TrimSpace(os.Getenv("MGB_CD2_TOKEN")),
		CD2Username:        strings.TrimSpace(os.Getenv("MGB_CD2_USERNAME")),
		CD2Password:        os.Getenv("MGB_CD2_PASSWORD"),
		CD2SaveDir:         strings.TrimRight(strings.TrimSpace(os.Getenv("MGB_CD2_SAVE_DIR")), "/"),
		AutoSync:           envBool("MGB_AVFAN_AUTO_SYNC", true),
		SyncIntervalMin:    envInt("MGB_AVFAN_SYNC_INTERVAL_MINUTES", 30),
	}
}

func NewManager(ctx context.Context, settingStore SettingStore, cfg config.Config) *Manager {
	if settings := Bootstrap(cfg); settings.QBittorrentSaveDir == "" {
		settings.QBittorrentSaveDir = "/downloads"
	}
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
	if err := Validate(settings); err != nil {
		manager.loadWarning = "stored integration settings failed validation; environment defaults are active"
		return manager
	}
	manager.current = settings
	return manager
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
		CD2Ready:    strings.TrimSpace(settings.CD2URL) != "" && cd2CredentialsPresent(settings),
		LoadWarning: loadWarning,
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
