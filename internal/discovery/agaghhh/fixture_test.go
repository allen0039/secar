package agaghhh

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mgb-light/internal/fetch"
)

const fixtureBaseURL = "https://agaghhh.invalid/"

func TestLoadFullFixtureAndFetcher(t *testing.T) {
	pages, bodies := completeFixturePages()
	fixture := loadFixtureFromPages(t, pages)

	if fixture.BaseURL() != fixtureBaseURL {
		t.Fatalf("base URL = %q", fixture.BaseURL())
	}
	if len(pages) != 10 {
		t.Fatalf("fixture page count = %d", len(pages))
	}

	fetcher := fixture.Fetcher()
	for _, page := range pages {
		loaded, body, err := fixture.Page(page.Role)
		if err != nil {
			t.Fatalf("page %s: %v", page.Role, err)
		}
		if loaded.Role != page.Role || string(body) != string(bodies[page.Role]) {
			t.Fatalf("page %s loaded=%#v body=%q", page.Role, loaded, body)
		}
		digest, err := fixture.Digest(page.Role)
		if err != nil || len(digest) != 64 {
			t.Fatalf("digest %s = %q err=%v", page.Role, digest, err)
		}
		roleURL, err := fixture.RoleURL(page.Role)
		if err != nil {
			t.Fatalf("role URL %s: %v", page.Role, err)
		}
		response, fetchErr := fetcher.Get(context.Background(), fetch.Request{URL: roleURL})
		if response == nil {
			t.Fatalf("fetch %s returned no response: %v", page.Role, fetchErr)
		}
		if response.Status != page.Status {
			t.Fatalf("fetch %s status = %d, want %d", page.Role, response.Status, page.Status)
		}
		if string(response.Body) != string(bodies[page.Role]) {
			t.Fatalf("fetch %s body = %q", page.Role, response.Body)
		}
		if got := response.Header.Get("Content-Type"); got != page.ContentType {
			t.Fatalf("fetch %s content type = %q, want %q", page.Role, got, page.ContentType)
		}
		switch page.Role {
		case "challenge":
			var fetchError *fetch.Error
			if !errors.As(fetchErr, &fetchError) || fetchError.Kind != fetch.Challenge {
				t.Fatalf("challenge fetch error = %v", fetchErr)
			}
		case "login-expired":
			var fetchError *fetch.Error
			if !errors.As(fetchErr, &fetchError) || fetchError.Kind != fetch.Unauthorized {
				t.Fatalf("login fetch error = %v", fetchErr)
			}
		default:
			if fetchErr != nil || response.Kind != fetch.OK {
				t.Fatalf("fetch %s error = %v kind=%s", page.Role, fetchErr, response.Kind)
			}
		}
	}
}

func TestFetcherRejectsOKChallengePage(t *testing.T) {
	pages, _ := completeFixturePages()
	for index := range pages {
		if pages[index].Role == "challenge" {
			pages[index].Status = http.StatusOK
		}
	}
	fixture := loadFixtureFromPages(t, pages)
	fetcher := fixture.Fetcher()

	challengeURL, err := fixture.RoleURL("challenge")
	if err != nil {
		t.Fatal(err)
	}
	response, err := fetcher.Get(context.Background(), fetch.Request{URL: challengeURL})
	var fetchErr *fetch.Error
	if response == nil || response.Kind != fetch.Challenge {
		t.Fatalf("200 challenge response = %#v err=%v", response, err)
	}
	if !errors.As(err, &fetchErr) || fetchErr.Kind != fetch.Challenge {
		t.Fatalf("200 challenge error = %v", err)
	}

	normalURL, err := fixture.RoleURL("bt-list")
	if err != nil {
		t.Fatal(err)
	}
	response, err = fetcher.Get(context.Background(), fetch.Request{URL: normalURL})
	if err != nil || response == nil || response.Kind != fetch.OK {
		t.Fatalf("normal 200 response = %#v err=%v", response, err)
	}
}

func TestLoadFixtureDefaultsZeroStatusToOK(t *testing.T) {
	pages, _ := completeFixturePages()
	for index := range pages {
		if pages[index].Role == "bt-list" {
			pages[index].Status = 0
		}
	}
	fixture := loadFixtureFromPages(t, pages)
	page, _, err := fixture.Page("bt-list")
	if err != nil {
		t.Fatal(err)
	}
	if page.Status != http.StatusOK {
		t.Fatalf("default status = %d", page.Status)
	}
}

func TestLoadFixtureReportsAllMissingRequiredRoles(t *testing.T) {
	pages, _ := completeFixturePages()
	manifestPath := writeFixturePages(t, pages, map[string]bool{
		"bt-list":   true,
		"challenge": true,
	})
	_, err := LoadFixture(manifestPath)
	if err == nil {
		t.Fatal("fixture with missing roles was accepted")
	}
	for _, role := range []string{"bt-list", "challenge"} {
		if !strings.Contains(err.Error(), role) {
			t.Fatalf("missing-role error %q does not name %s", err, role)
		}
	}
}

func TestFixtureValidationRejectsInvalidEntries(t *testing.T) {
	t.Run("path traversal", func(t *testing.T) {
		manifest := Manifest{BaseURL: fixtureBaseURL, Pages: []ManifestPage{{
			Role: "bt-list", File: "../escape.html", RequestURL: "/escape",
		}}}
		_, err := LoadFixture(writeManifest(t, t.TempDir(), manifest))
		assertFixtureError(t, err, "escapes manifest directory")
	})

	t.Run("absolute file path", func(t *testing.T) {
		manifest := Manifest{BaseURL: fixtureBaseURL, Pages: []ManifestPage{{
			Role: "bt-list", File: "/tmp/escape.html", RequestURL: "/escape",
		}}}
		_, err := LoadFixture(writeManifest(t, t.TempDir(), manifest))
		assertFixtureError(t, err, "must be relative")
	})

	t.Run("absolute request URL", func(t *testing.T) {
		dir := t.TempDir()
		writeFixtureFile(t, dir, "bt-list.html", "fixture")
		manifest := Manifest{BaseURL: fixtureBaseURL, Pages: []ManifestPage{{
			Role: "bt-list", File: "bt-list.html", RequestURL: "https://escape.invalid/page",
		}}}
		_, err := LoadFixture(writeManifest(t, dir, manifest))
		assertFixtureError(t, err, "must be relative")
	})

	t.Run("missing request URL", func(t *testing.T) {
		dir := t.TempDir()
		writeFixtureFile(t, dir, "bt-list.html", "fixture")
		manifest := Manifest{BaseURL: fixtureBaseURL, Pages: []ManifestPage{{
			Role: "bt-list", File: "bt-list.html",
		}}}
		_, err := LoadFixture(writeManifest(t, dir, manifest))
		assertFixtureError(t, err, "must be relative")
	})

	t.Run("duplicate role", func(t *testing.T) {
		dir := t.TempDir()
		writeFixtureFile(t, dir, "one.html", "one")
		writeFixtureFile(t, dir, "two.html", "two")
		manifest := Manifest{BaseURL: fixtureBaseURL, Pages: []ManifestPage{
			{Role: "bt-list", File: "one.html", RequestURL: "/one"},
			{Role: "bt-list", File: "two.html", RequestURL: "/two"},
		}}
		_, err := LoadFixture(writeManifest(t, dir, manifest))
		assertFixtureError(t, err, "is duplicated")
	})

	t.Run("duplicate request URL", func(t *testing.T) {
		dir := t.TempDir()
		writeFixtureFile(t, dir, "shared.html", "shared")
		manifest := Manifest{BaseURL: fixtureBaseURL, Pages: []ManifestPage{
			{Role: "bt-list", File: "shared.html", RequestURL: "/shared"},
			{Role: "bt-detail", File: "shared.html", RequestURL: "/shared#detail"},
		}}
		_, err := LoadFixture(writeManifest(t, dir, manifest))
		assertFixtureError(t, err, "is duplicated")
	})

	t.Run("missing file", func(t *testing.T) {
		manifest := Manifest{BaseURL: fixtureBaseURL, Pages: []ManifestPage{{
			Role: "bt-list", File: "missing.html", RequestURL: "/missing",
		}}}
		_, err := LoadFixture(writeManifest(t, t.TempDir(), manifest))
		assertFixtureError(t, err, "is unavailable")
	})

	t.Run("invalid base URL", func(t *testing.T) {
		dir := t.TempDir()
		writeFixtureFile(t, dir, "bt-list.html", "fixture")
		manifest := Manifest{BaseURL: "/relative", Pages: []ManifestPage{{
			Role: "bt-list", File: "bt-list.html", RequestURL: "/list",
		}}}
		_, err := LoadFixture(writeManifest(t, dir, manifest))
		assertFixtureError(t, err, "base_url is invalid")
	})
}

func TestGate0ReportsEveryMissingRoleForUnavailableFixture(t *testing.T) {
	for name, fixtureDir := range map[string]string{
		"missing directory": filepath.Join(t.TempDir(), "absent"),
		"missing manifest":  t.TempDir(),
	} {
		t.Run(name, func(t *testing.T) {
			err := Gate0(fixtureDir)
			if err == nil {
				t.Fatal("Gate0 accepted an unavailable fixture")
			}
			for _, role := range requiredRoles {
				if !strings.Contains(err.Error(), role) {
					t.Fatalf("Gate0 error %q does not name %s", err, role)
				}
			}
		})
	}
}

func TestGate0AcceptsCompleteFixture(t *testing.T) {
	pages, _ := completeFixturePages()
	manifestPath := writeFixturePages(t, pages, nil)
	if err := Gate0(filepath.Dir(manifestPath)); err != nil {
		t.Fatalf("Gate0 rejected complete fixture: %v", err)
	}
}

func completeFixturePages() ([]ManifestPage, map[string][]byte) {
	roles := []string{
		"bt-list",
		"bt-detail",
		"4k-list",
		"4k-detail",
		"subtitle-list",
		"subtitle-detail",
		"login-expired",
		"challenge",
		"bt-attachment",
		"subtitle-attachment",
	}
	pages := make([]ManifestPage, 0, len(roles))
	bodies := make(map[string][]byte, len(roles))
	for _, role := range roles {
		status := http.StatusOK
		contentType := "text/html; charset=utf-8"
		body := []byte("<html><body>fixture " + role + "</body></html>")
		switch role {
		case "login-expired":
			status = http.StatusUnauthorized
		case "challenge":
			status = http.StatusForbidden
			body = []byte("<html><body>Just a moment...</body></html>")
		case "bt-attachment":
			contentType = "application/x-bittorrent"
			body = []byte("d4:infod4:name7:fixtureee")
		case "subtitle-attachment":
			contentType = "application/octet-stream"
			body = []byte("fixture subtitle attachment")
		}
		fileName := strings.ReplaceAll(role, "-", "_") + ".fixture"
		pages = append(pages, ManifestPage{
			Role: role, File: fileName, RequestURL: "/fixtures/" + role,
			Status: status, ContentType: contentType,
		})
		bodies[role] = body
	}
	return pages, bodies
}

func loadFixtureFromPages(t *testing.T, pages []ManifestPage) *Fixture {
	t.Helper()
	manifestPath := writeFixturePages(t, pages, nil)
	fixture, err := LoadFixture(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func writeFixturePages(t *testing.T, pages []ManifestPage, omit map[string]bool) string {
	t.Helper()
	dir := t.TempDir()
	_, bodies := completeFixturePages()
	manifestPages := make([]ManifestPage, 0, len(pages))
	for _, page := range pages {
		if omit[page.Role] {
			continue
		}
		body := bodies[page.Role]
		if body == nil {
			body = []byte("fixture " + page.Role)
		}
		writeFixtureFile(t, dir, page.File, string(body))
		manifestPages = append(manifestPages, page)
	}
	return writeManifest(t, dir, Manifest{BaseURL: fixtureBaseURL, Pages: manifestPages})
}

func writeManifest(t *testing.T, dir string, manifest Manifest) string {
	t.Helper()
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFixtureFile(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertFixtureError(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil {
		t.Fatalf("fixture validation accepted input; want error containing %q", contains)
	}
	if !strings.Contains(err.Error(), contains) {
		t.Fatalf("fixture error %q does not contain %q", err, contains)
	}
}
