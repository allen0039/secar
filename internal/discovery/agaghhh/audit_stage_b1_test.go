package agaghhh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
)

var auditB1Roles = []string{
	"bt-list",
	"bt-detail",
	"subtitle-list",
	"subtitle-detail",
	"login-expired",
	"challenge",
}

type auditB1CountingFetcher struct {
	base  Fetcher
	mu    sync.Mutex
	calls []string
}

func (f *auditB1CountingFetcher) Get(ctx context.Context, request fetch.Request) (*fetch.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, request.URL)
	f.mu.Unlock()
	return f.base.Get(ctx, request)
}

func (f *auditB1CountingFetcher) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func auditB1Fixture(t *testing.T) *Fixture {
	t.Helper()
	manifestPath := filepath.Join("..", "..", "..", "testdata", "agaghhh", "manifest.json")
	fixture, err := LoadFixtureFor(manifestPath, auditB1Roles...)
	if err != nil {
		t.Fatalf("load B1 fixture subset: %v", err)
	}
	return fixture
}

func auditB1FetchRole(t *testing.T, fixture *Fixture, role string) (string, []byte) {
	t.Helper()
	pageURL, err := fixture.RoleURL(role)
	if err != nil {
		t.Fatal(err)
	}
	response, err := fixture.Fetcher().Get(context.Background(), fetch.Request{URL: pageURL})
	if response == nil {
		t.Fatalf("fetch fixture role %s: %v", role, err)
	}
	return pageURL, response.Body
}

func auditB1DetailHTML(title, body string) string {
	return fmt.Sprintf(`<html><body>
<header><a href="/login">登入</a></header>
<main id="main-content"><h1>%s</h1>
<article class="post">
  <div class="author-name"><a href="#">user</a></div>
  <div class="post-content">
    <div class="post-info"><time datetime="2026-11-17T00:00:00Z">2026-11-17 08:00</time></div>
    <div class="post-text"><div class="protected-text discuz-body">%s</div></div>
  </div>
</article></main></body></html>`, html.EscapeString(title), html.EscapeString(body))
}

func auditB1Contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// AUDIT B2 scope correction: Gate0 requires exactly the six B2-Lite roles and
// inactive 4K material cannot block the release.
func TestAuditB1Gate0AcceptsSixRoleRelease(t *testing.T) {
	manifestPath := filepath.Join("..", "..", "..", "testdata", "agaghhh", "manifest.json")
	fixture, err := LoadFixtureFor(manifestPath, auditB1Roles...)
	if err != nil {
		t.Fatalf("LoadFixtureFor(B1): %v", err)
	}
	for _, role := range auditB1Roles {
		if _, err := fixture.RoleURL(role); err != nil {
			t.Fatalf("B1 role %s is unavailable: %v", role, err)
		}
	}

	if err := Gate0(filepath.Dir(manifestPath)); err != nil {
		t.Fatalf("Gate0 rejected the six-role B2-Lite fixture: %v", err)
	}
	if _, err := LoadFixture(manifestPath); err != nil {
		t.Fatalf("LoadFixture rejected the six-role B2-Lite fixture: %v", err)
	}
	if _, _, err := fixture.Page("4k-list"); err == nil {
		t.Fatal("inactive historical 4K fixture was unexpectedly active")
	}
	for _, role := range requiredRoles {
		if role == "4k-list" || role == "4k-detail" {
			t.Fatalf("cancelled 4K role %s remains required", role)
		}
	}
}

// AUDIT B1-2: parse the real BT fixtures independently and prove list
// deduplication, canonical URLs, pagination, magnet normalization, code
// extraction, redaction and content-hash stability.
func TestAuditB1RealBTFixtures(t *testing.T) {
	fixture := auditB1Fixture(t)
	listURL, listBody := auditB1FetchRole(t, fixture, "bt-list")
	page, err := ParseBTList(listBody, fixture.BaseURL(), listURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Threads) != 20 {
		t.Fatalf("BT threads = %d, want 20", len(page.Threads))
	}
	seen := make(map[string]bool, len(page.Threads))
	for _, thread := range page.Threads {
		if thread.ExternalID == "" || seen[thread.ExternalID] {
			t.Fatalf("duplicate/empty BT thread: %#v", thread)
		}
		seen[thread.ExternalID] = true
		if strings.Contains(thread.URL, "?") || !strings.HasPrefix(thread.URL, fixture.BaseURL()+"resources/") {
			t.Fatalf("non-canonical BT URL: %q", thread.URL)
		}
	}
	wantNext := fixture.BaseURL() + "boards/7RHPO2w4jFUYiDhDsxz0wE?page=2"
	if page.NextURL != wantNext {
		t.Fatalf("BT next page = %q, want %q", page.NextURL, wantNext)
	}

	detailURL, detailBody := auditB1FetchRole(t, fixture, "bt-detail")
	parsed, err := ParseBTDetail(detailBody, detailURL, fixture.BaseURL())
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Code != "SSIS-260" || len(parsed.AmbiguousCodes) != 0 {
		t.Fatalf("BT code=%q ambiguous=%v warnings=%v", parsed.Code, parsed.AmbiguousCodes, parsed.ParseWarnings)
	}
	if len(parsed.Resources) != 1 {
		t.Fatalf("BT resources = %d, want 1", len(parsed.Resources))
	}
	resource := parsed.Resources[0]
	if resource.AssetType != "magnet" || resource.Infohash != "73ea5cb0d2e4e04a4b8459bb33bd9d21276d0713" {
		t.Fatalf("BT magnet resource = %#v", resource)
	}
	for _, secret := range []string{"magnet:", "73EA5CB0D2E4E04A4B8459BB33BD9D21276D0713", "tracker"} {
		if strings.Contains(parsed.Post.BodyText, secret) {
			t.Fatalf("BT body retained %q: %q", secret, parsed.Post.BodyText)
		}
	}
	again, err := ParseBTDetail(detailBody, detailURL, fixture.BaseURL())
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Post.ContentHash == "" || parsed.Post.ContentHash != again.Post.ContentHash {
		t.Fatalf("BT content hash is not stable: %q != %q", parsed.Post.ContentHash, again.Post.ContentHash)
	}
	serialized, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"magnet:?", "&dn=", "tracker.invalid"} {
		if strings.Contains(string(serialized), forbidden) {
			t.Fatalf("serialized BT result retained %q: %s", forbidden, serialized)
		}
	}
}

// AUDIT B1-3: the real subtitle fixture must create metadata only, never
// download the attachment, and must canonicalize the code written both as
// MFYD-114 and mfyd00114.
func TestAuditB1RealSubtitleFixture(t *testing.T) {
	fixture := auditB1Fixture(t)
	detailURL, err := fixture.RoleURL("subtitle-detail")
	if err != nil {
		t.Fatal(err)
	}
	counter := &auditB1CountingFetcher{base: fixture.Fetcher()}
	client := NewSubtitleClient(counter, fixture.BaseURL(), "")
	parsed, err := client.FetchPostURL(context.Background(), detailURL)
	if err != nil {
		t.Fatal(err)
	}
	calls := counter.snapshot()
	if len(calls) != 1 || calls[0] != detailURL {
		t.Fatalf("subtitle fetches = %v, want detail page only", calls)
	}
	if parsed.Code != "MFYD-114" || len(parsed.AmbiguousCodes) != 0 ||
		auditB1Contains(parsed.ParseWarnings, "ambiguous_codes") {
		t.Fatalf("subtitle code=%q ambiguous=%v warnings=%v", parsed.Code, parsed.AmbiguousCodes, parsed.ParseWarnings)
	}
	if len(parsed.Resources) != 1 {
		t.Fatalf("subtitle resources = %d, want 1", len(parsed.Resources))
	}
	resource := parsed.Resources[0]
	if resource.AssetType != "subtitle_file" || resource.Attachment != "mfyd00114zm.zip" {
		t.Fatalf("subtitle resource = %#v", resource)
	}
	if resource.SizeBytes != 38_700 {
		t.Fatalf("subtitle size = %d, want 38700", resource.SizeBytes)
	}
	if resource.URI != fixture.BaseURL()+"resources/6VmCexnTS8A8Bql2hnq1SM" {
		t.Fatalf("subtitle URI = %q", resource.URI)
	}
	wantHash := domain.HashName(resource.URI + "\x00" + resource.Attachment)
	if resource.URIHash != wantHash {
		t.Fatalf("subtitle URI hash = %q, want %q", resource.URIHash, wantHash)
	}
	if !auditB1Contains(parsed.ParseWarnings, attachmentRequiresLogin) {
		t.Fatalf("subtitle warnings = %v, want %s", parsed.ParseWarnings, attachmentRequiresLogin)
	}
	if len(parsed.Attachments) != 1 {
		t.Fatalf("subtitle attachments = %#v", parsed.Attachments)
	}
	if attachmentURL := parsed.Attachments[0].URL; attachmentURL != "" {
		lower := strings.ToLower(attachmentURL)
		if strings.Contains(lower, "/login") || strings.Contains(lower, "/register") {
			t.Fatalf("login/register URL was stored as a subtitle attachment: %q", attachmentURL)
		}
	}
	for _, forbiddenType := range []string{"magnet", "torrent_file", "ed2k"} {
		if resource.AssetType == forbiddenType {
			t.Fatalf("subtitle misclassified as %s", forbiddenType)
		}
	}

	serialized, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"magnet:", "ed2k://", "torrent_file", "?page=1", "register?return=", "login?return="} {
		if strings.Contains(string(serialized), forbidden) {
			t.Fatalf("serialized subtitle result retained %q: %s", forbidden, serialized)
		}
	}
}

// AUDIT B1-4: login-expired and challenge fixtures must fail closed for both
// clients, including direct body parsing, while a normal page with a header
// login link must still parse.
func TestAuditB1FailClosedAndNormalLoginHeader(t *testing.T) {
	fixture := auditB1Fixture(t)
	loginURL, loginBody := auditB1FetchRole(t, fixture, "login-expired")
	challengeURL, challengeBody := auditB1FetchRole(t, fixture, "challenge")
	clients := []struct {
		name  string
		login func(context.Context, string) error
	}{
		{
			name: "bt",
			login: func(ctx context.Context, url string) error {
				_, err := NewBTFromFixture(fixture).FetchPostURL(ctx, url)
				return err
			},
		},
		{
			name: "subtitle",
			login: func(ctx context.Context, url string) error {
				_, err := NewSubtitleFromFixture(fixture).FetchPostURL(ctx, url)
				return err
			},
		},
	}
	for _, client := range clients {
		t.Run(client.name+"/login", func(t *testing.T) {
			err := client.login(context.Background(), loginURL)
			var fetchErr *fetch.Error
			if !errors.As(err, &fetchErr) || fetchErr.Kind != fetch.Unauthorized {
				t.Fatalf("login error = %v", err)
			}
		})
		t.Run(client.name+"/challenge", func(t *testing.T) {
			err := client.login(context.Background(), challengeURL)
			var fetchErr *fetch.Error
			if !errors.As(err, &fetchErr) || fetchErr.Kind != fetch.Challenge {
				t.Fatalf("challenge error = %v", err)
			}
		})
	}

	if _, err := ParseBTDetail(loginBody, loginURL, fixture.BaseURL()); err == nil {
		t.Fatal("direct BT login parse did not fail closed")
	} else {
		var fetchErr *fetch.Error
		if !errors.As(err, &fetchErr) || fetchErr.Kind != fetch.Unauthorized {
			t.Fatalf("direct BT login parse error = %v", err)
		}
	}
	if _, err := ParseSubtitleDetail(loginBody, loginURL); err == nil {
		t.Fatal("direct subtitle login parse did not fail closed")
	} else {
		var fetchErr *fetch.Error
		if !errors.As(err, &fetchErr) || fetchErr.Kind != fetch.Unauthorized {
			t.Fatalf("direct subtitle login parse error = %v", err)
		}
	}
	if _, err := ParseBTDetail(challengeBody, challengeURL, fixture.BaseURL()); err == nil {
		t.Fatal("direct BT challenge parse did not fail closed")
	} else {
		var fetchErr *fetch.Error
		if !errors.As(err, &fetchErr) || fetchErr.Kind != fetch.Challenge {
			t.Fatalf("direct BT challenge parse error = %v", err)
		}
	}
	if _, err := ParseSubtitleDetail(challengeBody, challengeURL); err == nil {
		t.Fatal("direct subtitle challenge parse did not fail closed")
	} else {
		var fetchErr *fetch.Error
		if !errors.As(err, &fetchErr) || fetchErr.Kind != fetch.Challenge {
			t.Fatalf("direct subtitle challenge parse error = %v", err)
		}
	}

	normal := auditB1DetailHTML("NORMAL-001", "magnet:?xt=urn:btih:"+strings.Repeat("a", 40))
	parsed, err := ParseBTDetail([]byte(normal), fixture.BaseURL()+"resources/normal", fixture.BaseURL())
	if err != nil {
		t.Fatalf("normal page with header login link was rejected: %v", err)
	}
	if parsed.Code != "NORMAL-001" {
		t.Fatalf("normal page code = %q", parsed.Code)
	}
}

// AUDIT B1-5: genuinely different codes must still be ambiguous.
func TestAuditB1DifferentCodesRemainAmbiguous(t *testing.T) {
	body := auditB1DetailHTML("ABC-001 and XYZ-002", "magnet:?xt=urn:btih:"+strings.Repeat("b", 40))
	parsed, err := ParseBTDetail([]byte(body), "https://agaghhh.invalid/resources/two-codes", "https://agaghhh.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Code != "" || !auditB1Contains(parsed.AmbiguousCodes, "ABC-001") ||
		!auditB1Contains(parsed.AmbiguousCodes, "XYZ-002") ||
		!auditB1Contains(parsed.ParseWarnings, "ambiguous_codes") {
		t.Fatalf("different codes were not ambiguous: code=%q ambiguous=%v warnings=%v",
			parsed.Code, parsed.AmbiguousCodes, parsed.ParseWarnings)
	}
}
