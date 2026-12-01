package agaghhh

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"mgb-light/internal/fetch"
)

// AUDIT B0-F1: a challenge page served with HTTP 200 must fail closed exactly
// like fetch.execute does; it must not be handed to a parser as a normal page.
func TestAuditB0FetcherFailsClosedOnOKChallenge(t *testing.T) {
	dir := t.TempDir()
	roles := map[string]string{
		"bt-list":         "<html><body>bt list</body></html>",
		"bt-detail":       "<html><body>bt detail</body></html>",
		"4k-list":         "<html><body>4k list</body></html>",
		"4k-detail":       "<html><body>4k detail</body></html>",
		"subtitle-list":   "<html><body>subtitle list</body></html>",
		"subtitle-detail": "<html><body>subtitle detail</body></html>",
		"login-expired":   "<html><body>login expired</body></html>",
		"challenge":       "<html><head><title>Just a moment...</title></head><body>challenge</body></html>",
	}
	pages := make([]ManifestPage, 0, len(roles))
	for role, body := range roles {
		name := role + ".html"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		status := http.StatusOK
		if role == "login-expired" {
			status = http.StatusUnauthorized
		}
		pages = append(pages, ManifestPage{
			Role: role, File: name, RequestURL: "/audit/" + role,
			Status: status, ContentType: "text/html; charset=utf-8",
		})
	}
	manifest, err := json.Marshal(Manifest{BaseURL: "https://agaghhh.invalid/", Pages: pages})
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestPath, manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	fixture, err := LoadFixture(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	challengeURL, err := fixture.RoleURL("challenge")
	if err != nil {
		t.Fatal(err)
	}

	response, fetchErr := fixture.Fetcher().Get(context.Background(), fetch.Request{URL: challengeURL})
	if response == nil || response.Status != http.StatusOK {
		t.Fatalf("200 challenge response = %#v", response)
	}
	if response.Kind != fetch.Challenge {
		t.Fatalf("200 challenge kind = %s, want challenge", response.Kind)
	}
	var typed *fetch.Error
	if !errors.As(fetchErr, &typed) || typed.Kind != fetch.Challenge {
		t.Fatalf("200 challenge error = %v", fetchErr)
	}
}

// AUDIT B0-F2: the package and its SourceID must name the same source.
func TestAuditB0SourceIDMatchesPackage(t *testing.T) {
	if SourceID != "agaghhh" {
		t.Fatalf("SourceID = %q, want agaghhh", SourceID)
	}
}
