package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"MGB_CONFIG", "MGB_DATA_DIR", "MGB_LISTEN", "MGB_LOG_LEVEL",
		"MGB_MASTER_KEY", "MGB_PROXY_URL", "MGB_NO_PROXY",
		"MGB_PROXY_CONNECT_TIMEOUT", "MGB_PROXY_REQUEST_TIMEOUT", "MGB_PROXY_LOCK",
		"MGB_FLARESOLVERR_URL", "MGB_FLARESOLVERR_ENABLED", "MGB_FLARESOLVERR_TIMEOUT",
		"MGB_COVER_PROXY_DNS",
		"MGB_DATABASE_URL", "MGB_DB_HOST", "MGB_DB_PORT", "MGB_DB_NAME",
		"MGB_DB_USER", "MGB_DB_PASSWORD", "MGB_DB_SSLMODE",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	} {
		t.Setenv(name, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearProxyEnv(t)
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.App.Listen != "127.0.0.1:8080" {
		t.Fatalf("listen = %q", cfg.App.Listen)
	}
	if cfg.Proxy.DefaultURL != "" {
		t.Fatalf("unexpected proxy %q", cfg.Proxy.DefaultURL)
	}
	if cfg.Sources["avfan"].Proxy != "direct" {
		t.Fatalf("avfan proxy mode = %q", cfg.Sources["avfan"].Proxy)
	}
	if cfg.Delivery["qbittorrent"].Proxy != "direct" {
		t.Fatalf("qB proxy mode = %q", cfg.Delivery["qbittorrent"].Proxy)
	}
	if !cfg.IsLoopback() {
		t.Fatal("default listener should be loopback")
	}
}

func TestFlareSolverrEnvironment(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("MGB_FLARESOLVERR_URL", "http://192.168.1.20:18191/v1")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.FlareSolverr.Enabled || cfg.FlareSolverr.Endpoint != "http://192.168.1.20:18191/v1" {
		t.Fatalf("FlareSolverr env not applied: %#v", cfg.FlareSolverr)
	}

	t.Setenv("MGB_FLARESOLVERR_ENABLED", "false")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FlareSolverr.Enabled {
		t.Fatalf("explicit false must win over URL auto-enable: %#v", cfg.FlareSolverr)
	}
}

func TestEnvironmentOverridesYAML(t *testing.T) {
	clearProxyEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	yaml := `
app:
  listen: "127.0.0.1:9000"
  data_dir: "` + filepath.Join(dir, "yaml-data") + `"
proxy:
  enabled: true
  default_url: "http://yaml-proxy.example:8080"
  no_proxy: ["localhost"]
  connect_timeout: "4s"
  request_timeout: "9s"
sources:
  avfan:
    base_url: "https://fixture.invalid"
    proxy: direct
delivery:
  qbittorrent:
    proxy: direct
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MGB_LISTEN", "127.0.0.1:9100")
	t.Setenv("MGB_PROXY_URL", "http://env-proxy.example:9090")
	t.Setenv("MGB_NO_PROXY", "localhost,10.0.0.0/8")
	t.Setenv("MGB_PROXY_REQUEST_TIMEOUT", "12s")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.App.Listen != "127.0.0.1:9100" {
		t.Fatalf("listen = %q", cfg.App.Listen)
	}
	if cfg.Proxy.DefaultURL != "http://env-proxy.example:9090" {
		t.Fatalf("proxy = %q", cfg.Proxy.DefaultURL)
	}
	if cfg.Proxy.Source != "environment" {
		t.Fatalf("proxy source = %q", cfg.Proxy.Source)
	}
	if cfg.Proxy.RequestTimeout.Duration() != 12*time.Second {
		t.Fatalf("timeout = %s", cfg.Proxy.RequestTimeout)
	}
	if strings.Join(cfg.Proxy.NoProxy, ",") != "localhost,10.0.0.0/8" {
		t.Fatalf("no_proxy = %#v", cfg.Proxy.NoProxy)
	}
	if cfg.Sources["avfan"].Proxy != "direct" {
		t.Fatal("source proxy mode lost")
	}
}

func TestM1EnvironmentOverrides(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("MGB_SEHUATANG_BASE_URL", "https://fixture.invalid")
	t.Setenv("MGB_SEHUATANG_COOKIE", "fixture-cookie-value")
	t.Setenv("MGB_QB_URL", "http://127.0.0.1:18080")
	t.Setenv("MGB_QB_USERNAME", "fixture-user")
	t.Setenv("MGB_QB_PASSWORD", "fixture-credential")
	t.Setenv("MGB_QB_SAVE_ROOT", "/downloads/fixture")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sources["sehuatang"].BaseURL != "https://fixture.invalid" {
		t.Fatalf("SeHuaTang base URL = %q", cfg.Sources["sehuatang"].BaseURL)
	}
	if cfg.SehuatangCookie != "fixture-cookie-value" {
		t.Fatal("SeHuaTang cookie environment override was not applied")
	}
	if cfg.Qbittorrent.URL != "http://127.0.0.1:18080" ||
		cfg.Qbittorrent.Username != "fixture-user" ||
		cfg.Qbittorrent.Password != "fixture-credential" ||
		cfg.Qbittorrent.SaveRoot != "/downloads/fixture" {
		t.Fatalf("qBittorrent environment override = %#v", cfg.Qbittorrent)
	}
}

func TestStandardProxyEnvironmentCompatibility(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("HTTPS_PROXY", "http://standard-proxy.example:8888")
	t.Setenv("NO_PROXY", "localhost,.internal.example")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Proxy.DefaultURL != "http://standard-proxy.example:8888" {
		t.Fatalf("proxy = %q", cfg.Proxy.DefaultURL)
	}
	if strings.Join(cfg.Proxy.NoProxy, ",") != "localhost,.internal.example" {
		t.Fatalf("no_proxy = %#v", cfg.Proxy.NoProxy)
	}
	if cfg.Proxy.Source != "environment" {
		t.Fatalf("source = %q", cfg.Proxy.Source)
	}
}

func TestMGBTimeoutDoesNotDisableStandardProxyEnvironment(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("HTTPS_PROXY", "http://standard-proxy.example:8888")
	t.Setenv("MGB_PROXY_REQUEST_TIMEOUT", "12s")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Proxy.DefaultURL != "http://standard-proxy.example:8888" {
		t.Fatalf("standard proxy was not applied: %q", cfg.Proxy.DefaultURL)
	}
	if cfg.Proxy.RequestTimeout.Duration() != 12*time.Second {
		t.Fatalf("request timeout = %s", cfg.Proxy.RequestTimeout)
	}
	if cfg.Proxy.Source != "environment" {
		t.Fatalf("source = %q", cfg.Proxy.Source)
	}
}

func TestInvalidEnvironmentDuration(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("MGB_PROXY_CONNECT_TIMEOUT", "not-a-duration")
	if _, err := Load(""); err == nil {
		t.Fatal("expected invalid duration error")
	}
}

func TestProxyLockEnvironment(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("MGB_PROXY_LOCK", "1")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Proxy.Lock {
		t.Fatal("MGB_PROXY_LOCK=1 was not applied")
	}
}

func TestProxyLockEnvironmentTrimsWhitespace(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("MGB_PROXY_LOCK", " true ")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Proxy.Lock {
		t.Fatal("MGB_PROXY_LOCK whitespace was not applied")
	}
}

func TestMissingExplicitConfig(t *testing.T) {
	clearProxyEnv(t)
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("expected missing config error")
	}
}

func TestInvalidProxyMode(t *testing.T) {
	clearProxyEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("sources:\n  avfan:\n    proxy: mystery\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected invalid proxy mode error")
	}
}

func TestNonLoopbackRequiresBasicAuth(t *testing.T) {
	clearProxyEnv(t)
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.App.Listen = "0.0.0.0:8080"
	if cfg.IsLoopback() {
		t.Fatal("0.0.0.0 must not be treated as loopback")
	}
	cfg.App.BasicAuthUsername = ""
	if cfg.BasicAuthConfigured() {
		t.Fatal("basic auth should not be configured")
	}
}

func TestExplicitFalseDisablesIntegrationEvenWithCredentials(t *testing.T) {
	t.Setenv("MGB_EMBY_ENABLED", "false")
	t.Setenv("MGB_EMBY_URL", "http://emby.example.test")
	t.Setenv("MGB_EMBY_API_KEY", "emby-test-key")
	t.Setenv("MGB_TELEGRAM_ENABLED", "false")
	t.Setenv("MGB_TELEGRAM_BOT_TOKEN", "telegram-test-token")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Emby.Enabled {
		t.Fatal("MGB_EMBY_ENABLED=false was overridden by the configured URL")
	}
	if cfg.Telegram.Enabled {
		t.Fatal("MGB_TELEGRAM_ENABLED=false was overridden by the configured token")
	}
	if !cfg.Emby.EnabledSet || !cfg.Telegram.EnabledSet {
		t.Fatalf("explicit flags not recorded: emby=%v telegram=%v", cfg.Emby.EnabledSet, cfg.Telegram.EnabledSet)
	}
}

func TestTelegramImportDefaultsAndEnvironment(t *testing.T) {
	clearProxyEnv(t)
	for _, name := range []string{
		"MGB_TELEGRAM_ALLOWED_USER_IDS", "MGB_TELEGRAM_ALLOWED_CHAT_IDS",
		"MGB_TELEGRAM_IMPORT_ENABLED", "MGB_TELEGRAM_AUTO_IMPORT",
		"MGB_TELEGRAM_IMPORT_MAX_BYTES",
	} {
		t.Setenv(name, "")
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Telegram.ImportEnabled {
		t.Fatal("CSV import should be enabled by default")
	}
	if cfg.Telegram.AutoImport {
		t.Fatal("auto import should be disabled by default")
	}
	if cfg.Telegram.ImportMaxBytes != 20<<20 {
		t.Fatalf("default import limit = %d", cfg.Telegram.ImportMaxBytes)
	}
	if len(cfg.Telegram.AllowedChatIDs) != 0 {
		t.Fatalf("unexpected chat allow-list: %#v", cfg.Telegram.AllowedChatIDs)
	}

	t.Setenv("MGB_TELEGRAM_IMPORT_ENABLED", "false")
	t.Setenv("MGB_TELEGRAM_AUTO_IMPORT", "true")
	t.Setenv("MGB_TELEGRAM_IMPORT_MAX_BYTES", "1048576")
	t.Setenv("MGB_TELEGRAM_ALLOWED_CHAT_IDS", "-100123, -100456")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Telegram.ImportEnabled {
		t.Fatal("MGB_TELEGRAM_IMPORT_ENABLED=false was not applied")
	}
	if !cfg.Telegram.AutoImport {
		t.Fatal("MGB_TELEGRAM_AUTO_IMPORT=true was not applied")
	}
	if cfg.Telegram.ImportMaxBytes != 1048576 {
		t.Fatalf("import limit = %d", cfg.Telegram.ImportMaxBytes)
	}
	if strings.Join(cfg.Telegram.AllowedChatIDs, ",") != "-100123,-100456" {
		t.Fatalf("chat allow-list = %#v", cfg.Telegram.AllowedChatIDs)
	}
}

func TestCoverProxyDNSEnvironment(t *testing.T) {
	clearProxyEnv(t)
	if cfg, err := Load(""); err != nil || cfg.Cover.ProxyDNS != "" {
		t.Fatalf("default cover proxy DNS = %q, %v", cfg.Cover.ProxyDNS, err)
	}
	t.Setenv("MGB_COVER_PROXY_DNS", "Google")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Cover.ProxyDNS != "google" {
		t.Fatalf("cover proxy DNS = %q", cfg.Cover.ProxyDNS)
	}
	t.Setenv("MGB_COVER_PROXY_DNS", "https://resolver.example/dns-query")
	if _, err := Load(""); err == nil || !strings.Contains(err.Error(), "cover.proxy_dns") {
		t.Fatalf("expected a fixed-provider validation error, got %v", err)
	}
}

func TestTelegramImportMaxBytesCeiling(t *testing.T) {
	clearProxyEnv(t)
	for _, name := range []string{
		"MGB_TELEGRAM_ALLOWED_USER_IDS", "MGB_TELEGRAM_ALLOWED_CHAT_IDS",
		"MGB_TELEGRAM_IMPORT_ENABLED", "MGB_TELEGRAM_AUTO_IMPORT",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("MGB_TELEGRAM_IMPORT_MAX_BYTES", strconv.FormatInt(MaxRequestBodyBytes, 10))
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Telegram.ImportMaxBytes != MaxRequestBodyBytes {
		t.Fatalf("import limit = %d, want %d", cfg.Telegram.ImportMaxBytes, MaxRequestBodyBytes)
	}

	t.Setenv("MGB_TELEGRAM_IMPORT_MAX_BYTES", strconv.FormatInt(MaxRequestBodyBytes+1, 10))
	if _, err := Load(""); err == nil || !strings.Contains(err.Error(), "import_max_bytes") {
		t.Fatalf("expected import_max_bytes ceiling error, got %v", err)
	}
}
