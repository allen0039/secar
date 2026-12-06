package app

import (
	"testing"

	"mgb-light/internal/config"
)

func TestImportSourceInfoUsesKnownDefaultsAndConfiguredBaseURL(t *testing.T) {
	cfg := config.Defaults()
	name, base := ImportSourceInfo(cfg, "sehuatang")
	if name != "色花堂" {
		t.Fatalf("sehuatang name=%q", name)
	}
	if want := cfg.Sources["sehuatang"].BaseURL; base != want {
		t.Fatalf("sehuatang base=%q want %q", base, want)
	}

	name, base = ImportSourceInfo(cfg, "unknownsite")
	if name != "unknownsite" || base != "" {
		t.Fatalf("unknown source name=%q base=%q", name, base)
	}
	cfg.Sources["unknownsite"] = config.Source{BaseURL: "https://unknown.example"}
	name, base = ImportSourceInfo(cfg, "unknownsite")
	if name != "unknownsite" || base != "https://unknown.example" {
		t.Fatalf("configured source name=%q base=%q", name, base)
	}
}
