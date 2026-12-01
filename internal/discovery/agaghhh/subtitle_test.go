package agaghhh

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
)

type b1RecordingFetcher struct {
	base  Fetcher
	mu    sync.Mutex
	calls []string
}

func (f *b1RecordingFetcher) Get(ctx context.Context, request fetch.Request) (*fetch.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, request.URL)
	f.mu.Unlock()
	return f.base.Get(ctx, request)
}

func (f *b1RecordingFetcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func TestSubtitleParseRealList(t *testing.T) {
	fixture := loadB1Fixture(t)
	listURL, err := fixture.RoleURL("subtitle-list")
	if err != nil {
		t.Fatal(err)
	}
	response, err := fixture.Fetcher().Get(context.Background(), fetch.Request{URL: listURL})
	if err != nil {
		t.Fatal(err)
	}
	page, err := ParseSubtitleList(response.Body, fixture.BaseURL(), listURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Threads) != 20 {
		t.Fatalf("subtitle threads = %d, want 20", len(page.Threads))
	}
	seen := make(map[string]bool)
	for _, thread := range page.Threads {
		if thread.ExternalID == "" || seen[thread.ExternalID] {
			t.Fatalf("duplicate or empty subtitle resource ID: %#v", thread)
		}
		seen[thread.ExternalID] = true
	}
	if page.Threads[0].Title != "MFYD-114 [中文外挂字幕](HD1080P_60fps)(溜池ゴロー)(mfyd00114)ニーしたい！！ 七瀬アリスのサディズムボイスで超没入オナサポSpecial 完全主観×バイノーラルA" {
		t.Fatalf("first subtitle title = %q", page.Threads[0].Title)
	}
	wantNext := fixture.BaseURL() + "boards/0YB5HUwgTlLJnll5PR3Sxz?page=2"
	if page.NextURL != wantNext {
		t.Fatalf("next URL = %q, want %q", page.NextURL, wantNext)
	}
}

func TestSubtitleParseRealDetailWithoutDownload(t *testing.T) {
	fixture := loadB1Fixture(t)
	detailURL, err := fixture.RoleURL("subtitle-detail")
	if err != nil {
		t.Fatal(err)
	}
	recorder := &b1RecordingFetcher{base: fixture.Fetcher()}
	client := NewSubtitleClient(recorder, fixture.BaseURL(), "")
	parsed, err := client.FetchPostURL(context.Background(), detailURL)
	if err != nil {
		t.Fatal(err)
	}
	if recorder.callCount() != 1 {
		t.Fatalf("subtitle fetch count = %d, want detail only", recorder.callCount())
	}
	canonicalURL := fixture.BaseURL() + "resources/6VmCexnTS8A8Bql2hnq1SM"
	if parsed.Post.URL != canonicalURL || parsed.Post.ExternalID != "6VmCexnTS8A8Bql2hnq1SM" {
		t.Fatalf("subtitle post identity = URL %q external %q", parsed.Post.URL, parsed.Post.ExternalID)
	}
	if parsed.Post.Author != "user" || parsed.Post.PublishedAt != "2026-10-11 01:40" {
		t.Fatalf("subtitle author/time = %q / %q", parsed.Post.Author, parsed.Post.PublishedAt)
	}
	if len(parsed.Resources) != 1 {
		t.Fatalf("subtitle resources = %#v", parsed.Resources)
	}
	resource := parsed.Resources[0]
	if resource.AssetType != subtitleAssetType || resource.Attachment != "mfyd00114zm.zip" {
		t.Fatalf("subtitle classification = %#v", resource)
	}
	if resource.SizeBytes != 38_700 {
		t.Fatalf("subtitle size = %d, want 38700", resource.SizeBytes)
	}
	if resource.URI != canonicalURL {
		t.Fatalf("subtitle URI = %q, want detail canonical URL", resource.URI)
	}
	wantHash := domain.HashName(canonicalURL + "\x00mfyd00114zm.zip")
	if resource.URIHash != wantHash {
		t.Fatalf("subtitle URI hash = %q, want %q", resource.URIHash, wantHash)
	}
	if !containsString(parsed.ParseWarnings, attachmentRequiresLogin) {
		t.Fatalf("subtitle warnings = %v, want %s", parsed.ParseWarnings, attachmentRequiresLogin)
	}
	if parsed.Code != "MFYD-114" {
		t.Fatalf("subtitle code = %q, want MFYD-114", parsed.Code)
	}
	if len(parsed.AmbiguousCodes) != 0 || containsString(parsed.ParseWarnings, "ambiguous_codes") {
		t.Fatalf("equivalent zero-padded codes were marked ambiguous: codes=%v warnings=%v",
			parsed.AmbiguousCodes, parsed.ParseWarnings)
	}
	if len(parsed.Attachments) != 1 || parsed.Attachments[0].URL != "" {
		t.Fatalf("login-only subtitle attachment kept a link: %#v", parsed.Attachments)
	}
	for _, forbidden := range []string{"magnet", "torrent_file", "ed2k"} {
		if resource.AssetType == forbidden {
			t.Fatalf("subtitle was misclassified as %s", forbidden)
		}
	}

	data, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	serialized := string(data)
	for _, forbidden := range []string{"magnet:", "ed2k://", "torrent_file", "?page=1", "register?return="} {
		if strings.Contains(serialized, forbidden) {
			t.Fatalf("serialized subtitle result contains %q: %s", forbidden, serialized)
		}
	}
}

func TestSubtitleGenuinelyDifferentCodesRemainAmbiguous(t *testing.T) {
	body := b1BTDetailHTML("ABC-001 unrelated title with DEF-002", "plain subtitle body")
	parsed, err := ParseSubtitleDetail([]byte(body), "https://agaghhh.invalid/resources/mixed-codes")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Code != "" {
		t.Fatalf("ambiguous subtitle code = %q, want empty", parsed.Code)
	}
	if len(parsed.AmbiguousCodes) != 2 ||
		!containsString(parsed.AmbiguousCodes, "ABC-001") ||
		!containsString(parsed.AmbiguousCodes, "DEF-002") {
		t.Fatalf("ambiguous codes = %v", parsed.AmbiguousCodes)
	}
	if !containsString(parsed.ParseWarnings, "ambiguous_codes") {
		t.Fatalf("warnings = %v, want ambiguous_codes", parsed.ParseWarnings)
	}
}

func TestSubtitleAttachmentLinksIgnoreAuthRoutes(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<html><body>
<section class="attachments-section">
  <article class="attachment">
    <span class="file-name">auth.zip</span>
    <div class="file-meta"><span>38.7 KB</span><span>需登入</span></div>
    <div class="file-get">
      <a href="/register?return=%2Fresources%2Fauth">註冊</a>
      <a href="/login?return=%2Fresources%2Fauth">登入</a>
    </div>
  </article>
  <article class="attachment">
    <span class="file-name">direct.zip</span>
    <div class="file-meta"><span>1.2 MB</span></div>
    <div class="file-get"><a href="/files/direct.zip">下載</a></div>
  </article>
</section>
</body></html>`))
	if err != nil {
		t.Fatal(err)
	}
	attachments := parseSubtitleAttachments(doc)
	if len(attachments) != 2 {
		t.Fatalf("attachments = %#v", attachments)
	}
	if attachments[0].URL != "" {
		t.Fatalf("auth-only attachment saved link %q", attachments[0].URL)
	}
	if attachments[1].URL != "/files/direct.zip" {
		t.Fatalf("real attachment link = %q", attachments[1].URL)
	}
}

func TestSubtitleDeliveryAlwaysUnsupported(t *testing.T) {
	if _, err := delivery.RouteForSource(SourceID, subtitleAssetType); !errors.Is(err, delivery.ErrUnsupportedRoute) {
		t.Fatalf("subtitle route error = %v", err)
	}
	for _, target := range []string{delivery.TargetQBittorrent, delivery.TargetCloudDrive2} {
		if capability := delivery.Capability(target, subtitleAssetType); capability.Supported {
			t.Fatalf("%s advertises subtitle delivery support: %#v", target, capability)
		}
	}
}

func TestParseDisplayedSizeUsesDecimalUnits(t *testing.T) {
	for raw, want := range map[string]int64{
		"38.7 KB": 38_700,
		"1.2 MB":  1_200_000,
		"2 GB":    2_000_000_000,
		"512 B":   512,
	} {
		got, ok := parseDisplayedSize(raw)
		if !ok || got != want {
			t.Fatalf("parseDisplayedSize(%q) = %d, %v; want %d", raw, got, ok, want)
		}
	}
	if _, ok := parseDisplayedSize("需登入"); ok {
		t.Fatal("non-size attachment metadata was parsed as a size")
	}
}
