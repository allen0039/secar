package config

import (
	"testing"
)

func TestArchiveDefaults(t *testing.T) {
	clearProxyEnv(t)
	for _, name := range []string{
		"MGB_ARCHIVE_AUTO_EXTRACT", "MGB_ARCHIVE_EXTRACT_INTERVAL_MINUTES",
		"MGB_ARCHIVE_EXTRACT_MIN_AGE_SECONDS", "MGB_ARCHIVE_EXTRACT_MAX_TOTAL_BYTES",
		"MGB_ARCHIVE_EXTRACT_PASSWORDS",
	} {
		t.Setenv(name, "")
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Automation.ArchiveIntervalMin != 5 || cfg.Automation.ArchiveMinAgeSeconds != 120 {
		t.Fatalf("archive defaults = %#v", cfg.Automation)
	}
	if cfg.Automation.ArchiveMaxTotalBytes != 32<<30 {
		t.Fatalf("archive max total = %d", cfg.Automation.ArchiveMaxTotalBytes)
	}
	if cfg.Automation.ArchiveAutoExtract {
		t.Fatal("archive auto extract must be opt-in")
	}
	if cfg.JavDB.AppEnabled {
		t.Fatal("JavDB App API must be disabled without a signing key")
	}
}

func TestArchiveEnvironmentOverrides(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("MGB_ARCHIVE_AUTO_EXTRACT", "1")
	t.Setenv("MGB_ARCHIVE_EXTRACT_INTERVAL_MINUTES", "15")
	t.Setenv("MGB_ARCHIVE_EXTRACT_MIN_AGE_SECONDS", "30")
	t.Setenv("MGB_ARCHIVE_EXTRACT_MAX_TOTAL_BYTES", "1073741824")
	t.Setenv("MGB_ARCHIVE_EXTRACT_PASSWORDS", "pw1, pw2")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Automation.ArchiveAutoExtract || cfg.Automation.ArchiveIntervalMin != 15 ||
		cfg.Automation.ArchiveMinAgeSeconds != 30 ||
		cfg.Automation.ArchiveMaxTotalBytes != 1<<30 {
		t.Fatalf("archive config = %#v", cfg.Automation)
	}
	if len(cfg.Automation.ArchivePasswords) != 2 || cfg.Automation.ArchivePasswords[1] != "pw2" {
		t.Fatalf("passwords = %#v", cfg.Automation.ArchivePasswords)
	}
}

func TestJavDBAppRequiresKey(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("MGB_JAVDB_APP_ENABLED", "true")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.JavDB.AppEnabled {
		t.Fatal("App API must stay disabled when MGB_JAVDB_API_KEY is empty")
	}
	if cfg.Sources["javdbapi"].BaseURL != "https://jdforrepam.com/api" {
		t.Fatalf("app base url = %q", cfg.Sources["javdbapi"].BaseURL)
	}

	t.Setenv("MGB_JAVDB_API_KEY", "test-key")
	t.Setenv("MGB_JAVDB_ENABLED", "true")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.JavDB.AppEnabled || !cfg.JavDB.Enabled {
		t.Fatalf("App API should be enabled with a key: %#v", cfg.JavDB)
	}
}
