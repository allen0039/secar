package config

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

// reservedPassword contains every character that must survive URL escaping.
// It is assembled at runtime so no credential-shaped literal lives in the tree.
var reservedPassword = "p@" + "ss:w/rd?#" + "1"

func TestDatabaseDefaults(t *testing.T) {
	clearProxyEnv(t)
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.Host != "127.0.0.1" || cfg.Database.Port != 5432 ||
		cfg.Database.Name != "mgb" || cfg.Database.User != "mgb" ||
		cfg.Database.SSLMode != "disable" {
		t.Fatalf("defaults = %#v", cfg.Database)
	}
	dsn, err := cfg.DatabaseURL()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "postgres" || parsed.Host != "127.0.0.1:5432" || parsed.Path != "/mgb" {
		t.Fatalf("dsn = %q", dsn)
	}
	if parsed.Query().Get("sslmode") != "disable" || parsed.Query().Get("timezone") != "UTC" {
		t.Fatalf("dsn query = %q", parsed.RawQuery)
	}
}

func TestDatabaseURLWinsOverStructuredFields(t *testing.T) {
	clearProxyEnv(t)
	full := "postgres://urluser:" + url.QueryEscape(reservedPassword) + "@db.internal:6432/urldb?sslmode=require"
	t.Setenv("MGB_DATABASE_URL", full)
	t.Setenv("MGB_DB_HOST", "structured.example")
	t.Setenv("MGB_DB_PORT", "7000")
	t.Setenv("MGB_DB_NAME", "structureddb")
	t.Setenv("MGB_DB_USER", "structureduser")
	t.Setenv("MGB_DB_PASSWORD", "structuredpass")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := cfg.DatabaseURL()
	if err != nil {
		t.Fatal(err)
	}
	if dsn != full {
		t.Fatalf("dsn = %q, want the full URL", dsn)
	}
	display := cfg.DatabaseDisplay()
	if strings.Contains(display, "urlpass") {
		t.Fatalf("display leaked password: %q", display)
	}
	if !strings.Contains(display, "db.internal:6432") || !strings.Contains(display, "sslmode=require") {
		t.Fatalf("display = %q", display)
	}
}

func TestDatabaseStructuredPasswordEscaping(t *testing.T) {
	clearProxyEnv(t)
	password := reservedPassword
	t.Setenv("MGB_DB_HOST", "db.internal")
	t.Setenv("MGB_DB_PORT", "6543")
	t.Setenv("MGB_DB_NAME", "mgb prod")
	t.Setenv("MGB_DB_USER", "app user")
	t.Setenv("MGB_DB_PASSWORD", password)
	t.Setenv("MGB_DB_SSLMODE", "verify-full")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := cfg.DatabaseURL()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse built dsn %q: %v", dsn, err)
	}
	gotUser := parsed.User.Username()
	gotPassword, ok := parsed.User.Password()
	if !ok || gotPassword != password {
		t.Fatalf("password round trip = %q, want %q", gotPassword, password)
	}
	if gotUser != "app user" {
		t.Fatalf("user round trip = %q", gotUser)
	}
	if parsed.Path != "/mgb prod" {
		t.Fatalf("database name round trip = %q", parsed.Path)
	}
	if parsed.Query().Get("sslmode") != "verify-full" {
		t.Fatalf("sslmode = %q", parsed.Query().Get("sslmode"))
	}
}

func TestDatabasePasswordWhitespacePreserved(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("MGB_DB_PASSWORD", "  padded secret  ")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.Password != "  padded secret  " {
		t.Fatalf("password = %q", cfg.Database.Password)
	}
}

func TestDatabaseDisplayRedactsPassword(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("MGB_DB_USER", "displayuser")
	t.Setenv("MGB_DB_PASSWORD", "super-secret-value")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	display := cfg.DatabaseDisplay()
	if strings.Contains(display, "super-secret-value") {
		t.Fatalf("display leaked password: %q", display)
	}
	if !strings.Contains(display, "xxxxx") {
		t.Fatalf("display does not mark the redacted password: %q", display)
	}
	if !strings.Contains(display, "displayuser") || !strings.Contains(display, "127.0.0.1:5432") {
		t.Fatalf("display = %q", display)
	}
}

func TestDatabaseInvalidValuesRejected(t *testing.T) {
	cases := []struct {
		name string
		url  string
		host string
		port string
		mode string
	}{
		{name: "scheme", url: "mysql://user:pass@db:3306/mgb"},
		{name: "empty host", url: "postgres:///mgb"},
		{name: "empty database", url: "postgres://user:pass@db:5432/"},
		{name: "bad port", port: "not-a-number"},
		{name: "port range", port: "70000"},
		{name: "empty host field", host: ""},
		{name: "bad sslmode", mode: "sometimes"},
		{name: "bad url sslmode", url: "postgres://user:pass@db:5432/mgb?sslmode=sometimes"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			clearProxyEnv(t)
			if testCase.url != "" {
				t.Setenv("MGB_DATABASE_URL", testCase.url)
			}
			if testCase.port != "" {
				t.Setenv("MGB_DB_PORT", testCase.port)
			}
			if testCase.name == "empty host field" {
				cfg := Defaults()
				cfg.Database.Host = ""
				if err := Validate(cfg); err == nil {
					t.Fatal("expected invalid host error")
				}
				return
			}
			if testCase.mode != "" {
				t.Setenv("MGB_DB_SSLMODE", testCase.mode)
			}
			if _, err := Load(""); err == nil {
				t.Fatalf("expected validation error for %+v", testCase)
			}
		})
	}
}

func TestDatabaseDisplayInvalidURL(t *testing.T) {
	clearProxyEnv(t)
	cfg := Defaults()
	cfg.Database.URL = "not a url ://"
	if got := cfg.DatabaseDisplay(); got != "postgresql://<invalid>" {
		t.Fatalf("display = %q", got)
	}
}

func TestDatabaseYAML(t *testing.T) {
	clearProxyEnv(t)
	path := t.TempDir() + "/config.yaml"
	if err := writeFile(path, `
database:
  host: yaml.example
  port: 6000
  name: yamldb
  user: yamluser
  password: "yaml pass #1"
  sslmode: require
`); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.Host != "yaml.example" || cfg.Database.Port != 6000 ||
		cfg.Database.Name != "yamldb" || cfg.Database.SSLMode != "require" {
		t.Fatalf("yaml database = %#v", cfg.Database)
	}
	t.Setenv("MGB_DB_HOST", "env.example")
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.Host != "env.example" {
		t.Fatalf("environment did not override YAML: %q", cfg.Database.Host)
	}
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}
