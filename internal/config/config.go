package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var buildVersion = "0.3.28"

// MaxRequestBodyBytes is the hard ceiling for a single fetched response body.
// The fetcher reads response bodies into memory, so a per-request override
// (used for Telegram CSV downloads) may not exceed this value. It is also the
// upper bound accepted for MGB_TELEGRAM_IMPORT_MAX_BYTES.
const MaxRequestBodyBytes int64 = 64 << 20

// validSSLModes mirrors the modes accepted by libpq/pgx.
var validSSLModes = map[string]bool{
	"disable":     true,
	"allow":       true,
	"prefer":      true,
	"require":     true,
	"verify-ca":   true,
	"verify-full": true,
}

// Duration accepts YAML strings such as "10s" and JSON-style integer nanoseconds.
type Duration time.Duration

func (d Duration) Duration() time.Duration { return time.Duration(d) }

func (d Duration) String() string { return time.Duration(d).String() }

func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("duration must be a scalar")
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(value.Value))
	if err != nil {
		return fmt.Errorf("invalid duration %q", value.Value)
	}
	*d = Duration(parsed)
	return nil
}

type App struct {
	Listen            string `yaml:"listen"`
	DataDir           string `yaml:"data_dir"`
	LogLevel          string `yaml:"log_level"`
	BasicAuthUsername string `yaml:"basic_auth_username"`
	BasicAuthPassword string `yaml:"basic_auth_pass"`
	Version           string `yaml:"-"`
}

type Proxy struct {
	Enabled        bool     `yaml:"enabled"`
	DefaultURL     string   `yaml:"default_url"`
	NoProxy        []string `yaml:"no_proxy"`
	ConnectTimeout Duration `yaml:"connect_timeout"`
	RequestTimeout Duration `yaml:"request_timeout"`
	Lock           bool     `yaml:"-"`
	Source         string   `yaml:"-"`
}

type Source struct {
	BaseURL     string   `yaml:"base_url"`
	Proxy       string   `yaml:"proxy"`
	ProxyURL    string   `yaml:"proxy_url"`
	MinInterval Duration `yaml:"min_interval"`
	Timeout     Duration `yaml:"timeout"`
	MaxRetries  int      `yaml:"max_retries"`
	// Concurrency bounds in-flight requests for this source. Zero keeps the
	// historical single-request behaviour.
	Concurrency  int   `yaml:"concurrency"`
	MaxBodyBytes int64 `yaml:"max_body_bytes"`
}

// Cover configures the cover image pipeline. ProxyDNS is intentionally narrow:
// it selects one of the fixed HTTPS DNS-over-HTTPS providers for cover target
// resolution. Deployments normally enable it when the cover route uses a proxy
// and the container's system DNS returns fake-IP answers. It is not a URL and
// cannot redirect the resolver to another endpoint.
type Cover struct {
	ProxyDNS string `yaml:"proxy_dns"`
}

type Qbittorrent struct {
	URL      string `yaml:"-"`
	Username string `yaml:"-"`
	Password string `yaml:"-"`
	SaveRoot string `yaml:"-"`
}

type JavDB struct {
	Enabled        bool     `yaml:"enabled"`
	BaseURL        string   `yaml:"base_url"`
	Cookie         string   `yaml:"-"`
	Discovery      bool     `yaml:"discovery"`
	Metadata       bool     `yaml:"metadata"`
	Ranking        bool     `yaml:"ranking"`
	MinInterval    Duration `yaml:"min_interval"`
	MinIntervalSec int      `yaml:"min_interval_seconds"`
	HourlyLimit    int      `yaml:"hourly_limit"`
	// App API mode talks to the mobile endpoints (jdSignature + JSON) instead
	// of scraping the website. It needs a signing key.
	AppEnabled  bool   `yaml:"app_enabled"`
	AppBaseURL  string `yaml:"app_base_url"`
	AppKey      string `yaml:"-"`
	AppUsername string `yaml:"-"`
	AppPassword string `yaml:"-"`
}

type Emby struct {
	Enabled bool `yaml:"enabled"`
	// EnabledSet records that the operator set MGB_EMBY_ENABLED explicitly, so
	// normalize must not re-enable the integration just because a URL exists.
	EnabledSet      bool     `yaml:"-"`
	BaseURL         string   `yaml:"base_url"`
	APIKey          string   `yaml:"-"`
	UserID          string   `yaml:"user_id"`
	WebhookToken    string   `yaml:"-"`
	AutoSync        bool     `yaml:"auto_sync"`
	SyncIntervalMin int      `yaml:"sync_interval_minutes"`
	Timeout         Duration `yaml:"timeout"`
}

type Telegram struct {
	Enabled bool `yaml:"enabled"`
	// EnabledSet records an explicit MGB_TELEGRAM_ENABLED, including "false".
	EnabledSet     bool     `yaml:"-"`
	BotToken       string   `yaml:"-"`
	ChatID         string   `yaml:"chat_id"`
	AllowedUserIDs []string `yaml:"allowed_user_ids"`
	BaseURL        string   `yaml:"base_url"`
	PollInterval   Duration `yaml:"poll_interval"`
	// AllowedChatIDs restricts group/supergroup imports (and, when non-empty,
	// private chats) to the listed chat ids.
	AllowedChatIDs []string `yaml:"allowed_chat_ids"`
	// ImportEnabled gates CSV imports without disabling the rest of the bot.
	ImportEnabled bool `yaml:"import_enabled"`
	// AutoImport starts the CSV import immediately instead of waiting for
	// /import confirmation.
	AutoImport bool `yaml:"auto_import"`
	// ImportMaxBytes is the hard download limit for Telegram CSV files.
	ImportMaxBytes int64 `yaml:"import_max_bytes"`
}

type Automation struct {
	CoverAutoRepair        bool     `yaml:"cover_auto_repair"`
	CoverRepairIntervalMin int      `yaml:"cover_repair_interval_minutes"`
	CoverRepairLimit       int      `yaml:"cover_repair_limit"`
	PushAutoOnImport       bool     `yaml:"push_auto_on_import"`
	PushAutoOnEmby         bool     `yaml:"push_auto_on_emby"`
	PushAutoImportLimit    int      `yaml:"push_auto_import_limit"`
	ArchiveAutoExtract     bool     `yaml:"archive_auto_extract"`
	ArchiveIntervalMin     int      `yaml:"archive_extract_interval_minutes"`
	ArchiveMinAgeSeconds   int      `yaml:"archive_extract_min_age_seconds"`
	ArchiveMaxTotalBytes   int64    `yaml:"archive_extract_max_total_bytes"`
	ArchivePasswords       []string `yaml:"archive_extract_passwords"`
}

// FlareSolverr configures an optional self-hosted Cloudflare solver service.
// When Enabled is true and Endpoint is set, sources that hit a Cloudflare
// challenge retry once through the service instead of failing outright.
type FlareSolverr struct {
	Enabled  bool     `yaml:"enabled"`
	Endpoint string   `yaml:"endpoint"`
	Timeout  Duration `yaml:"timeout"`
	// EnabledSet records an explicit MGB_FLARESOLVERR_ENABLED so normalize does
	// not re-enable the integration just because an endpoint is present.
	EnabledSet bool `yaml:"-"`
}

// Database holds PostgreSQL connection settings. URL wins over the structured
// fields when non-empty. Password is never rendered by any accessor except
// DatabaseURL.
type Database struct {
	URL      string `yaml:"url"`
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Name     string `yaml:"name"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	SSLMode  string `yaml:"sslmode"`
}

type Config struct {
	App             App               `yaml:"app"`
	Proxy           Proxy             `yaml:"proxy"`
	Cover           Cover             `yaml:"cover"`
	Database        Database          `yaml:"database"`
	Sources         map[string]Source `yaml:"sources"`
	Delivery        map[string]Source `yaml:"delivery"`
	Qbittorrent     Qbittorrent       `yaml:"-"`
	JavDB           JavDB             `yaml:"javdb"`
	Emby            Emby              `yaml:"emby"`
	Telegram        Telegram          `yaml:"telegram"`
	Automation      Automation        `yaml:"automation"`
	FlareSolverr    FlareSolverr      `yaml:"flaresolverr"`
	AVFanCookie     string            `yaml:"-"`
	SehuatangCookie string            `yaml:"-"`

	ConfigPath     string `yaml:"-"`
	ConfigFileUsed bool   `yaml:"-"`
}

func Defaults() Config {
	return Config{
		App: App{
			Listen:   "127.0.0.1:8080",
			DataDir:  "./data",
			LogLevel: "info",
			Version:  buildVersion,
		},
		Proxy: Proxy{
			Enabled:        true,
			NoProxy:        []string{"localhost", "127.0.0.1", "::1"},
			ConnectTimeout: Duration(10 * time.Second),
			RequestTimeout: Duration(30 * time.Second),
			Source:         "default",
		},
		Database: Database{
			Host:    "127.0.0.1",
			Port:    5432,
			Name:    "mgb",
			User:    "mgb",
			SSLMode: "disable",
		},
		Sources: map[string]Source{
			"avfan": {
				BaseURL:      "https://avfan.com",
				Proxy:        "direct",
				MinInterval:  Duration(time.Second),
				Timeout:      Duration(30 * time.Second),
				MaxRetries:   2,
				MaxBodyBytes: 8 << 20,
			},
			"sehuatang": {BaseURL: "https://sehuatang.net", Proxy: "inherit", MinInterval: Duration(2 * time.Second), Timeout: Duration(30 * time.Second), MaxRetries: 2, MaxBodyBytes: 8 << 20},
			"agaghhh":   {Proxy: "inherit", MinInterval: Duration(2 * time.Second), Timeout: Duration(30 * time.Second), MaxRetries: 2, MaxBodyBytes: 8 << 20},
			"javdb":     {BaseURL: "https://javdb.com", Proxy: "inherit", MinInterval: Duration(5 * time.Second), Timeout: Duration(30 * time.Second), MaxRetries: 0, MaxBodyBytes: 8 << 20},
			"javdbapi":  {BaseURL: "https://jdforrepam.com/api", Proxy: "inherit", MinInterval: Duration(5 * time.Second), Timeout: Duration(20 * time.Second), MaxRetries: 0, MaxBodyBytes: 8 << 20},
			"emby":      {Proxy: "direct", MinInterval: Duration(500 * time.Millisecond), Timeout: Duration(30 * time.Second), MaxRetries: 2, MaxBodyBytes: 32 << 20},
			"cover":     {Proxy: "inherit", MinInterval: Duration(200 * time.Millisecond), Timeout: Duration(30 * time.Second), MaxRetries: 2, Concurrency: 3, MaxBodyBytes: 16 << 20},
			"telegram":  {Proxy: "inherit", MinInterval: Duration(200 * time.Millisecond), Timeout: Duration(35 * time.Second), MaxRetries: 1, MaxBodyBytes: 4 << 20},
		},
		Delivery: map[string]Source{
			"qbittorrent": {Proxy: "direct", Timeout: Duration(15 * time.Second), MaxRetries: 1, MaxBodyBytes: 2 << 20},
			"clouddrive2": {Proxy: "direct", Timeout: Duration(15 * time.Second), MaxRetries: 1, MaxBodyBytes: 2 << 20},
		},
		Qbittorrent: Qbittorrent{SaveRoot: "/downloads"},
		JavDB: JavDB{
			BaseURL:        "https://javdb.com",
			MinInterval:    Duration(5 * time.Second),
			MinIntervalSec: 5,
			HourlyLimit:    60,
			AppBaseURL:     "https://jdforrepam.com/api",
		},
		Emby: Emby{
			Timeout:         Duration(30 * time.Second),
			SyncIntervalMin: 60,
		},
		Telegram: Telegram{
			BaseURL:        "https://api.telegram.org",
			PollInterval:   Duration(2 * time.Second),
			ImportEnabled:  true,
			ImportMaxBytes: 20 << 20,
		},
		Automation: Automation{
			CoverRepairIntervalMin: 360,
			CoverRepairLimit:       100,
			PushAutoImportLimit:    500,
			ArchiveIntervalMin:     5,
			ArchiveMinAgeSeconds:   120,
			ArchiveMaxTotalBytes:   32 << 30,
		},
		FlareSolverr: FlareSolverr{
			Timeout: Duration(75 * time.Second),
		},
	}
}

func Load(path string) (Config, error) {
	cfg := Defaults()
	if path == "" {
		path = os.Getenv("MGB_CONFIG")
	}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return Config{}, fmt.Errorf("read config: %w", err)
		}
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse config: %w", err)
		}
		cfg.ConfigPath = path
		cfg.ConfigFileUsed = true
	}
	if err := applyEnvironment(&cfg); err != nil {
		return Config{}, err
	}
	normalize(&cfg)
	if err := Validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func applyEnvironment(cfg *Config) error {
	set := func(key string, dst *string) bool {
		v, ok := os.LookupEnv(key)
		v = strings.TrimSpace(v)
		if ok && v != "" {
			*dst = v
			return true
		}
		return false
	}

	set("MGB_DATA_DIR", &cfg.App.DataDir)
	set("MGB_LISTEN", &cfg.App.Listen)
	set("MGB_LOG_LEVEL", &cfg.App.LogLevel)
	set("MGB_AUTH_USER", &cfg.App.BasicAuthUsername)
	set("MGB_AUTH_PASSWORD", &cfg.App.BasicAuthPassword)
	set("MGB_AVFAN_COOKIE", &cfg.AVFanCookie)
	set("MGB_SEHUATANG_COOKIE", &cfg.SehuatangCookie)
	set("MGB_JAVDB_BASE_URL", &cfg.JavDB.BaseURL)
	set("MGB_JAVDB_COOKIE", &cfg.JavDB.Cookie)
	set("MGB_JAVDB_APP_BASE_URL", &cfg.JavDB.AppBaseURL)
	set("MGB_JAVDB_API_KEY", &cfg.JavDB.AppKey)
	set("MGB_JAVDB_API_USERNAME", &cfg.JavDB.AppUsername)
	set("MGB_JAVDB_API_PASSWORD", &cfg.JavDB.AppPassword)
	if value, ok := os.LookupEnv("MGB_JAVDB_APP_ENABLED"); ok {
		cfg.JavDB.AppEnabled = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_JAVDB_ENABLED"); ok {
		cfg.JavDB.Enabled = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_JAVDB_METADATA"); ok {
		cfg.JavDB.Metadata = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_JAVDB_DISCOVERY"); ok {
		cfg.JavDB.Discovery = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_JAVDB_RANKING"); ok {
		cfg.JavDB.Ranking = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_JAVDB_MIN_INTERVAL_SECONDS"); ok {
		if sec, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && sec > 0 {
			cfg.JavDB.MinIntervalSec = sec
			cfg.JavDB.MinInterval = Duration(time.Duration(sec) * time.Second)
		}
	}
	if value, ok := os.LookupEnv("MGB_JAVDB_HOURLY_LIMIT"); ok {
		if limit, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && limit > 0 {
			cfg.JavDB.HourlyLimit = limit
		}
	}
	set("MGB_EMBY_URL", &cfg.Emby.BaseURL)
	set("MGB_EMBY_API_KEY", &cfg.Emby.APIKey)
	set("MGB_EMBY_USER_ID", &cfg.Emby.UserID)
	set("MGB_EMBY_WEBHOOK_TOKEN", &cfg.Emby.WebhookToken)
	set("MGB_TELEGRAM_BOT_TOKEN", &cfg.Telegram.BotToken)
	set("MGB_TELEGRAM_CHAT_ID", &cfg.Telegram.ChatID)
	set("MGB_TELEGRAM_BASE_URL", &cfg.Telegram.BaseURL)
	if value, ok := os.LookupEnv("MGB_TELEGRAM_ENABLED"); ok {
		cfg.Telegram.Enabled = parseEnvBool(value)
		cfg.Telegram.EnabledSet = true
	}
	if value, ok := os.LookupEnv("MGB_TELEGRAM_ALLOWED_USER_IDS"); ok {
		cfg.Telegram.AllowedUserIDs = splitList(value)
	}
	if value, ok := os.LookupEnv("MGB_TELEGRAM_ALLOWED_CHAT_IDS"); ok {
		cfg.Telegram.AllowedChatIDs = splitList(value)
	}
	// An empty variable must not silently turn the import gate off; only an
	// explicit value overrides the default (true).
	if value, ok := os.LookupEnv("MGB_TELEGRAM_IMPORT_ENABLED"); ok && strings.TrimSpace(value) != "" {
		cfg.Telegram.ImportEnabled = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_TELEGRAM_AUTO_IMPORT"); ok {
		cfg.Telegram.AutoImport = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_TELEGRAM_IMPORT_MAX_BYTES"); ok {
		if limit, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil && limit > 0 {
			cfg.Telegram.ImportMaxBytes = limit
		}
	}
	if value, ok := os.LookupEnv("MGB_COVER_AUTO_REPAIR"); ok {
		cfg.Automation.CoverAutoRepair = parseEnvBool(value)
	}
	set("MGB_COVER_PROXY_DNS", &cfg.Cover.ProxyDNS)
	if value, ok := os.LookupEnv("MGB_COVER_REPAIR_INTERVAL_MINUTES"); ok {
		if minutes, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && minutes >= 5 {
			cfg.Automation.CoverRepairIntervalMin = minutes
		}
	}
	if value, ok := os.LookupEnv("MGB_COVER_REPAIR_LIMIT"); ok {
		if limit, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && limit > 0 {
			cfg.Automation.CoverRepairLimit = limit
		}
	}
	if value, ok := os.LookupEnv("MGB_PUSH_AUTO_ON_IMPORT"); ok {
		cfg.Automation.PushAutoOnImport = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_PUSH_AUTO_ON_EMBY"); ok {
		cfg.Automation.PushAutoOnEmby = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_PUSH_AUTO_IMPORT_LIMIT"); ok {
		if limit, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && limit > 0 {
			cfg.Automation.PushAutoImportLimit = limit
		}
	}
	if value, ok := os.LookupEnv("MGB_ARCHIVE_AUTO_EXTRACT"); ok {
		cfg.Automation.ArchiveAutoExtract = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_ARCHIVE_EXTRACT_INTERVAL_MINUTES"); ok {
		if minutes, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && minutes >= 1 {
			cfg.Automation.ArchiveIntervalMin = minutes
		}
	}
	if value, ok := os.LookupEnv("MGB_ARCHIVE_EXTRACT_MIN_AGE_SECONDS"); ok {
		if seconds, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && seconds >= 0 {
			cfg.Automation.ArchiveMinAgeSeconds = seconds
		}
	}
	if value, ok := os.LookupEnv("MGB_ARCHIVE_EXTRACT_MAX_TOTAL_BYTES"); ok {
		if limit, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil && limit > 0 {
			cfg.Automation.ArchiveMaxTotalBytes = limit
		}
	}
	if value, ok := os.LookupEnv("MGB_ARCHIVE_EXTRACT_PASSWORDS"); ok {
		cfg.Automation.ArchivePasswords = splitList(value)
	}
	set("MGB_FLARESOLVERR_URL", &cfg.FlareSolverr.Endpoint)
	if value, ok := os.LookupEnv("MGB_FLARESOLVERR_ENABLED"); ok {
		// An empty value (the Compose default) must not count as an explicit
		// "false": operators who only set the URL still get auto-enabled.
		if strings.TrimSpace(value) != "" {
			cfg.FlareSolverr.Enabled = parseEnvBool(value)
			cfg.FlareSolverr.EnabledSet = true
		}
	}
	if value, ok := os.LookupEnv("MGB_FLARESOLVERR_TIMEOUT"); ok {
		if strings.TrimSpace(value) != "" {
			d, err := time.ParseDuration(strings.TrimSpace(value))
			if err != nil || d <= 0 {
				return errors.New("invalid MGB_FLARESOLVERR_TIMEOUT")
			}
			cfg.FlareSolverr.Timeout = Duration(d)
		}
	}
	if value, ok := os.LookupEnv("MGB_EMBY_ENABLED"); ok {
		cfg.Emby.Enabled = parseEnvBool(value)
		cfg.Emby.EnabledSet = true
	}
	if value, ok := os.LookupEnv("MGB_EMBY_AUTO_SYNC"); ok {
		cfg.Emby.AutoSync = parseEnvBool(value)
	}
	if value, ok := os.LookupEnv("MGB_EMBY_SYNC_INTERVAL_MINUTES"); ok {
		if minutes, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && minutes > 0 {
			cfg.Emby.SyncIntervalMin = minutes
		}
	}
	sehuatangSource := cfg.Sources["sehuatang"]
	set("MGB_SEHUATANG_BASE_URL", &sehuatangSource.BaseURL)
	cfg.Sources["sehuatang"] = sehuatangSource
	set("MGB_QB_URL", &cfg.Qbittorrent.URL)
	set("MGB_QB_USERNAME", &cfg.Qbittorrent.Username)
	set("MGB_QB_PASSWORD", &cfg.Qbittorrent.Password)
	set("MGB_QB_SAVE_ROOT", &cfg.Qbittorrent.SaveRoot)

	set("MGB_DATABASE_URL", &cfg.Database.URL)
	set("MGB_DB_HOST", &cfg.Database.Host)
	set("MGB_DB_NAME", &cfg.Database.Name)
	set("MGB_DB_USER", &cfg.Database.User)
	set("MGB_DB_SSLMODE", &cfg.Database.SSLMode)
	// Passwords may legitimately contain leading or trailing spaces, so this
	// variable is read without trimming. An empty value leaves the default.
	if v, exists := os.LookupEnv("MGB_DB_PASSWORD"); exists && v != "" {
		cfg.Database.Password = v
	}
	if v, exists := os.LookupEnv("MGB_DB_PORT"); exists {
		raw := strings.TrimSpace(v)
		if raw != "" {
			port, err := strconv.Atoi(raw)
			if err != nil {
				return errors.New("invalid MGB_DB_PORT: expected an integer")
			}
			cfg.Database.Port = port
		}
	}

	proxySource := ""
	proxyURLSet := false
	var ok bool
	if ok = set("MGB_PROXY_URL", &cfg.Proxy.DefaultURL); ok {
		proxySource = "environment"
		proxyURLSet = true
	}
	noProxySet := false
	if v, exists := os.LookupEnv("MGB_NO_PROXY"); exists {
		if strings.TrimSpace(v) != "" {
			cfg.Proxy.NoProxy = splitList(v)
			proxySource = "environment"
			noProxySet = true
		}
	}
	if v, exists := os.LookupEnv("MGB_PROXY_CONNECT_TIMEOUT"); exists {
		if strings.TrimSpace(v) != "" {
			d, err := time.ParseDuration(strings.TrimSpace(v))
			if err != nil || d <= 0 {
				return errors.New("invalid MGB_PROXY_CONNECT_TIMEOUT")
			}
			cfg.Proxy.ConnectTimeout = Duration(d)
			proxySource = "environment"
		}
	}
	if v, exists := os.LookupEnv("MGB_PROXY_REQUEST_TIMEOUT"); exists {
		if strings.TrimSpace(v) != "" {
			d, err := time.ParseDuration(strings.TrimSpace(v))
			if err != nil || d <= 0 {
				return errors.New("invalid MGB_PROXY_REQUEST_TIMEOUT")
			}
			cfg.Proxy.RequestTimeout = Duration(d)
			proxySource = "environment"
		}
	}
	if v, exists := os.LookupEnv("MGB_PROXY_LOCK"); exists {
		lock := strings.TrimSpace(v)
		cfg.Proxy.Lock = lock == "1" || strings.EqualFold(lock, "true")
	}

	// Application variables win over standard variables. Standard proxy
	// variables are only used when no explicit MGB value populated the field.
	if !proxyURLSet {
		standard := ""
		if v := firstEnv("HTTPS_PROXY", "https_proxy"); v != "" {
			standard = v
		} else if v := firstEnv("HTTP_PROXY", "http_proxy"); v != "" {
			standard = v
		}
		if standard != "" {
			cfg.Proxy.DefaultURL = standard
			proxySource = "environment"
		}
	}
	if !noProxySet {
		standard := firstEnv("NO_PROXY", "no_proxy")
		if standard != "" {
			cfg.Proxy.NoProxy = splitList(standard)
			proxySource = "environment"
		}
	}
	if proxySource != "" {
		cfg.Proxy.Source = proxySource
	} else if cfg.Proxy.DefaultURL != "" {
		cfg.Proxy.Source = "config"
	}
	return nil
}

func firstEnv(names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

func normalize(cfg *Config) {
	if strings.TrimSpace(cfg.App.DataDir) == "" {
		cfg.App.DataDir = "./data"
	}
	if strings.TrimSpace(cfg.App.Listen) == "" {
		cfg.App.Listen = "127.0.0.1:8080"
	}
	if cfg.App.Version == "" {
		cfg.App.Version = buildVersion
	}
	if cfg.JavDB.BaseURL == "" {
		cfg.JavDB.BaseURL = "https://javdb.com"
	}
	if cfg.JavDB.MinIntervalSec <= 0 {
		if d := cfg.JavDB.MinInterval.Duration(); d >= 3*time.Second {
			cfg.JavDB.MinIntervalSec = int(d / time.Second)
		} else {
			cfg.JavDB.MinIntervalSec = 5
		}
	}
	if cfg.JavDB.MinIntervalSec < 3 {
		cfg.JavDB.MinIntervalSec = 3
	}
	if cfg.JavDB.MinIntervalSec > 60 {
		cfg.JavDB.MinIntervalSec = 60
	}
	if cfg.JavDB.MinInterval <= 0 || cfg.JavDB.MinInterval.Duration() < 3*time.Second {
		cfg.JavDB.MinInterval = Duration(time.Duration(cfg.JavDB.MinIntervalSec) * time.Second)
	}
	if cfg.JavDB.HourlyLimit <= 0 {
		cfg.JavDB.HourlyLimit = 60
	}
	if cfg.JavDB.HourlyLimit < 10 {
		cfg.JavDB.HourlyLimit = 10
	}
	if cfg.JavDB.HourlyLimit > 120 {
		cfg.JavDB.HourlyLimit = 120
	}
	if cfg.JavDB.Enabled && !cfg.JavDB.Metadata && !cfg.JavDB.Discovery {
		cfg.JavDB.Metadata = true
	}
	if strings.TrimSpace(cfg.JavDB.AppBaseURL) == "" {
		cfg.JavDB.AppBaseURL = "https://jdforrepam.com/api"
	}
	// Without a signing key the App API cannot produce a valid jdSignature, so
	// treat the request as disabled instead of failing at request time.
	if cfg.JavDB.AppKey == "" {
		cfg.JavDB.AppEnabled = false
	}
	if cfg.JavDB.AppEnabled {
		cfg.JavDB.Enabled = true
	}
	javdbSource := cfg.Sources["javdb"]
	javdbSource.BaseURL = cfg.JavDB.BaseURL
	javdbSource.MinInterval = cfg.JavDB.MinInterval
	cfg.Sources["javdb"] = javdbSource
	javdbAPISource := cfg.Sources["javdbapi"]
	javdbAPISource.BaseURL = cfg.JavDB.AppBaseURL
	javdbAPISource.MinInterval = cfg.JavDB.MinInterval
	cfg.Sources["javdbapi"] = javdbAPISource
	if cfg.Emby.BaseURL != "" && !cfg.Emby.EnabledSet {
		cfg.Emby.Enabled = true
	}
	if cfg.Emby.Timeout <= 0 {
		cfg.Emby.Timeout = Duration(30 * time.Second)
	}
	if cfg.Emby.SyncIntervalMin < 5 {
		cfg.Emby.SyncIntervalMin = 60
	}
	if cfg.Telegram.BaseURL == "" {
		cfg.Telegram.BaseURL = "https://api.telegram.org"
	}
	if cfg.Telegram.BotToken != "" && !cfg.Telegram.EnabledSet {
		cfg.Telegram.Enabled = true
	}
	if cfg.Telegram.PollInterval <= 0 {
		cfg.Telegram.PollInterval = Duration(2 * time.Second)
	}
	// Telegram's official Bot API caps getFile downloads at about 20 MiB; a
	// self-hosted Bot API may raise this, but the value is always a hard limit.
	if cfg.Telegram.ImportMaxBytes <= 0 {
		cfg.Telegram.ImportMaxBytes = 20 << 20
	}
	if cfg.Automation.CoverRepairIntervalMin < 5 {
		cfg.Automation.CoverRepairIntervalMin = 360
	}
	cfg.Cover.ProxyDNS = strings.ToLower(strings.TrimSpace(cfg.Cover.ProxyDNS))
	if cfg.Automation.CoverRepairLimit <= 0 || cfg.Automation.CoverRepairLimit > 5000 {
		cfg.Automation.CoverRepairLimit = 100
	}
	if cfg.Automation.PushAutoImportLimit <= 0 || cfg.Automation.PushAutoImportLimit > 50000 {
		cfg.Automation.PushAutoImportLimit = 500
	}
	if cfg.Automation.ArchiveIntervalMin <= 0 {
		cfg.Automation.ArchiveIntervalMin = 5
	}
	if cfg.Automation.ArchiveMinAgeSeconds < 0 {
		cfg.Automation.ArchiveMinAgeSeconds = 0
	}
	if cfg.Automation.ArchiveMaxTotalBytes <= 0 {
		cfg.Automation.ArchiveMaxTotalBytes = 32 << 30
	}
	if strings.TrimSpace(cfg.FlareSolverr.Endpoint) != "" && !cfg.FlareSolverr.EnabledSet {
		cfg.FlareSolverr.Enabled = true
	}
	if cfg.FlareSolverr.Timeout <= 0 {
		cfg.FlareSolverr.Timeout = Duration(75 * time.Second)
	}
	normalizeDatabase(&cfg.Database)
	for name, src := range cfg.Sources {
		if src.Proxy == "" {
			src.Proxy = "inherit"
		}
		if src.Timeout == 0 {
			src.Timeout = cfg.Proxy.RequestTimeout
		}
		if src.MaxRetries == 0 && name != "javdb" && name != "javdbapi" {
			src.MaxRetries = 2
		}
		if name == "javdb" || name == "javdbapi" {
			src.MaxRetries = 0
		}
		if src.MaxBodyBytes == 0 {
			src.MaxBodyBytes = 8 << 20
		}
		cfg.Sources[name] = src
	}
	for name, src := range cfg.Delivery {
		if src.Proxy == "" {
			src.Proxy = "direct"
		}
		if src.Timeout == 0 {
			src.Timeout = Duration(15 * time.Second)
		}
		cfg.Delivery[name] = src
	}
}

func normalizeDatabase(db *Database) {
	db.URL = strings.TrimSpace(db.URL)
	db.Host = strings.TrimSpace(db.Host)
	db.Name = strings.TrimSpace(db.Name)
	db.User = strings.TrimSpace(db.User)
	db.SSLMode = strings.ToLower(strings.TrimSpace(db.SSLMode))
	if db.Host == "" {
		db.Host = "127.0.0.1"
	}
	if db.Port == 0 {
		db.Port = 5432
	}
	if db.Name == "" {
		db.Name = "mgb"
	}
	if db.User == "" {
		db.User = "mgb"
	}
	if db.SSLMode == "" {
		db.SSLMode = "disable"
	}
}

func splitList(value string) []string {
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\n' || r == '\t'
	})
	out := make([]string, 0, len(parts))
	for _, item := range parts {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func parseEnvBool(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func Validate(cfg Config) error {
	if _, _, err := net.SplitHostPort(cfg.App.Listen); err != nil {
		return fmt.Errorf("invalid app.listen: %w", err)
	}
	switch strings.ToLower(cfg.App.LogLevel) {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("invalid app.log_level: expected debug, info, warn, or error")
	}
	if cfg.Proxy.ConnectTimeout <= 0 || cfg.Proxy.RequestTimeout <= 0 {
		return errors.New("proxy timeouts must be positive")
	}
	switch cfg.Cover.ProxyDNS {
	case "", "cloudflare", "google":
	default:
		return errors.New("invalid cover.proxy_dns: expected cloudflare, google, or empty")
	}
	if endpoint := strings.TrimSpace(cfg.FlareSolverr.Endpoint); endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Host == "" ||
			(parsed.Scheme != "http" && parsed.Scheme != "https") {
			return errors.New("flaresolverr.endpoint must be an http:// or https:// URL")
		}
	}
	if cfg.FlareSolverr.Timeout <= 0 {
		return errors.New("flaresolverr.timeout must be positive")
	}
	if cfg.Telegram.ImportMaxBytes > MaxRequestBodyBytes {
		return fmt.Errorf(
			"invalid telegram.import_max_bytes: %d exceeds the maximum request body limit of %d bytes",
			cfg.Telegram.ImportMaxBytes, MaxRequestBodyBytes,
		)
	}
	if err := validateDatabase(cfg.Database); err != nil {
		return err
	}
	for name, src := range cfg.Sources {
		if err := validateMode(name, src.Proxy); err != nil {
			return err
		}
		if src.MinInterval < 0 || src.Timeout <= 0 || src.MaxRetries < 0 ||
			src.Concurrency < 0 || src.MaxBodyBytes <= 0 {
			return fmt.Errorf("invalid source configuration for %s", name)
		}
	}
	for name, src := range cfg.Delivery {
		if err := validateMode(name, src.Proxy); err != nil {
			return err
		}
	}
	return nil
}

func validateMode(name, mode string) error {
	switch mode {
	case "inherit", "direct", "custom":
		return nil
	default:
		return fmt.Errorf("invalid proxy mode for %s: %q", name, mode)
	}
}

func validateDatabase(db Database) error {
	if db.URL != "" {
		parsed, err := url.Parse(db.URL)
		if err != nil {
			return fmt.Errorf("invalid database.url: %w", err)
		}
		switch strings.ToLower(parsed.Scheme) {
		case "postgres", "postgresql":
		default:
			return fmt.Errorf("invalid database.url scheme %q: expected postgres or postgresql", parsed.Scheme)
		}
		if parsed.Host == "" {
			return errors.New("invalid database.url: host is required")
		}
		if strings.Trim(parsed.Path, "/") == "" {
			return errors.New("invalid database.url: database name is required")
		}
		if mode := parsed.Query().Get("sslmode"); mode != "" && !validSSLModes[strings.ToLower(mode)] {
			return fmt.Errorf("invalid database.url sslmode %q", mode)
		}
		return nil
	}
	if strings.TrimSpace(db.Host) == "" {
		return errors.New("invalid database.host: value is required")
	}
	if strings.TrimSpace(db.Name) == "" {
		return errors.New("invalid database.name: value is required")
	}
	if _, err := url.PathUnescape(strings.TrimSpace(db.Name)); err != nil {
		return fmt.Errorf("invalid database.name: %w", err)
	}
	if strings.TrimSpace(db.User) == "" {
		return errors.New("invalid database.user: value is required")
	}
	if db.Port < 1 || db.Port > 65535 {
		return fmt.Errorf("invalid database.port: %d", db.Port)
	}
	if !validSSLModes[strings.ToLower(strings.TrimSpace(db.SSLMode))] {
		return fmt.Errorf("invalid database.sslmode: %q", db.SSLMode)
	}
	return nil
}

// DatabaseURL returns a PostgreSQL connection URL. A non-empty Database.URL is
// returned verbatim; otherwise the structured fields are assembled with
// net/url so that reserved characters in the password are escaped correctly.
// The URL contains the password: never log or print it directly.
func (c Config) DatabaseURL() (string, error) {
	if strings.TrimSpace(c.Database.URL) != "" {
		return strings.TrimSpace(c.Database.URL), nil
	}
	if err := validateDatabase(c.Database); err != nil {
		return "", err
	}
	query := url.Values{}
	query.Set("sslmode", strings.ToLower(c.Database.SSLMode))
	query.Set("timezone", "UTC")
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.Database.User, c.Database.Password),
		Host:     net.JoinHostPort(c.Database.Host, strconv.Itoa(c.Database.Port)),
		Path:     "/" + c.Database.Name,
		RawQuery: query.Encode(),
	}
	return dsn.String(), nil
}

// DatabaseDisplay returns a redacted, human-readable description of the target
// database. The password is always replaced with "xxxxx".
func (c Config) DatabaseDisplay() string {
	raw := strings.TrimSpace(c.Database.URL)
	if raw == "" {
		built, err := c.DatabaseURL()
		if err != nil {
			return "postgresql://<invalid>"
		}
		raw = built
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "postgresql://<invalid>"
	}
	switch strings.ToLower(parsed.Scheme) {
	case "postgres", "postgresql":
	default:
		return "postgresql://<invalid>"
	}
	if parsed.Host == "" {
		return "postgresql://<invalid>"
	}
	user := ""
	if parsed.User != nil {
		user = parsed.User.Username()
	}
	if user == "" {
		user = c.Database.User
	}
	sslMode := parsed.Query().Get("sslmode")
	if sslMode == "" {
		sslMode = strings.ToLower(c.Database.SSLMode)
	}
	display := url.URL{
		Scheme: "postgresql",
		User:   url.UserPassword(user, "xxxxx"),
		Host:   parsed.Host,
		Path:   parsed.Path,
		RawQuery: url.Values{
			"sslmode": []string{sslMode},
		}.Encode(),
	}
	return display.String()
}

func (c Config) MasterKeyPath() string {
	return filepath.Join(c.App.DataDir, "master.key")
}

func (c Config) IsLoopback() bool {
	host, _, err := net.SplitHostPort(c.App.Listen)
	if err != nil {
		return false
	}
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c Config) BasicAuthConfigured() bool {
	return c.App.BasicAuthUsername != "" && c.App.BasicAuthPassword != ""
}

// ParseLogLevel is kept here so CLI and tests share the accepted vocabulary.
func ParseLogLevel(value string) (int, error) {
	switch strings.ToLower(value) {
	case "debug":
		return -4, nil
	case "info":
		return 0, nil
	case "warn":
		return 4, nil
	case "error":
		return 8, nil
	default:
		n, err := strconv.Atoi(value)
		if err != nil {
			return 0, fmt.Errorf("invalid log level %q", value)
		}
		return n, nil
	}
}
