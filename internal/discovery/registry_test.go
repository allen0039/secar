package discovery

import (
	"testing"

	"mgb-light/internal/config"
)

func TestJavDBIsOptionalSecondary(t *testing.T) {
	cfg := config.Defaults()
	provider, ok := ProviderByID(cfg, "javdb")
	if !ok || provider.Enabled || provider.Role != RoleSecondary {
		t.Fatalf("default javdb=%#v ok=%v", provider, ok)
	}
	cfg.JavDB.Enabled = true
	cfg.JavDB.Metadata = true
	provider, _ = ProviderByID(cfg, "javdb")
	if !provider.Enabled || !provider.Metadata || provider.Role != RoleSecondary {
		t.Fatalf("enabled javdb=%#v", provider)
	}
}
