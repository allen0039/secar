package agaghhh

import (
	"path/filepath"
	"strings"
	"testing"
)

var b1FixtureRoles = []string{
	"bt-list",
	"bt-detail",
	"subtitle-list",
	"subtitle-detail",
	"login-expired",
	"challenge",
}

func TestLoadFixtureForLoadsB1Subset(t *testing.T) {
	manifestPath := filepath.Join("..", "..", "..", "testdata", "agaghhh", "manifest.json")
	fixture, err := LoadFixtureFor(manifestPath, b1FixtureRoles...)
	if err != nil {
		t.Fatalf("LoadFixtureFor(B1 roles): %v", err)
	}
	for _, role := range b1FixtureRoles {
		if _, err := fixture.RoleURL(role); err != nil {
			t.Fatalf("required role %s is unavailable: %v", role, err)
		}
	}
	if _, _, err := fixture.Page("4k-list"); err == nil {
		t.Fatal("inactive historical 4K page was unexpectedly loaded from the manifest")
	}

	if err := Gate0(filepath.Dir(manifestPath)); err != nil {
		t.Fatalf("Gate0 rejected the B2-Lite six-role fixture: %v", err)
	}
}

func TestGate0IgnoresInactive4KRoles(t *testing.T) {
	pages, _ := completeFixturePages()
	manifestPath := writeFixturePages(t, pages, map[string]bool{
		"4k-list":   true,
		"4k-detail": true,
	})
	if err := Gate0(filepath.Dir(manifestPath)); err != nil {
		t.Fatalf("Gate0 incorrectly required cancelled 4K roles: %v", err)
	}
	if _, err := LoadFixture(manifestPath); err != nil {
		t.Fatalf("LoadFixture incorrectly required cancelled 4K roles: %v", err)
	}
}

func TestLoadFixtureForReportsMissingRequestedRoles(t *testing.T) {
	pages, _ := completeFixturePages()
	manifestPath := writeFixturePages(t, pages, map[string]bool{
		"bt-list":   true,
		"bt-detail": true,
		"challenge": true,
	})
	_, err := LoadFixtureFor(manifestPath, "bt-list", "challenge", "bt-detail")
	if err == nil {
		t.Fatal("LoadFixtureFor accepted missing requested roles")
	}
	for _, role := range []string{"bt-list", "challenge", "bt-detail"} {
		if !strings.Contains(err.Error(), role) {
			t.Fatalf("missing-role error %q does not name %s", err, role)
		}
	}
}

func TestLoadFixtureForRejectsEmptyAndDuplicateRoles(t *testing.T) {
	pages, _ := completeFixturePages()
	manifestPath := writeFixturePages(t, pages, nil)
	if _, err := LoadFixtureFor(manifestPath); err == nil {
		t.Fatal("LoadFixtureFor accepted an empty role set")
	}
	if _, err := LoadFixtureFor(manifestPath, "bt-list", " bt-list "); err == nil ||
		!strings.Contains(err.Error(), "requested more than once") {
		t.Fatalf("duplicate role error = %v", err)
	}
	if _, err := LoadFixtureFor(manifestPath, ""); err == nil ||
		!strings.Contains(err.Error(), "must be non-empty") {
		t.Fatalf("empty role error = %v", err)
	}
}
