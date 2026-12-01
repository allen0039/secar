package agaghhh

import (
	"context"
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/torrentmeta"
)

type b1Fetcher struct {
	mu        sync.Mutex
	responses map[string]*fetch.Response
	errs      map[string]error
	calls     []string
}

func (f *b1Fetcher) Get(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, request.URL)
	if err := f.errs[request.URL]; err != nil {
		return nil, err
	}
	response := f.responses[request.URL]
	if response == nil {
		return nil, &fetch.Error{Kind: fetch.NotFound, Status: http.StatusNotFound, Message: "test response missing"}
	}
	return response, nil
}

func (f *b1Fetcher) callCount(url string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, call := range f.calls {
		if call == url {
			count++
		}
	}
	return count
}

func b1OKResponse(body []byte, contentType string) *fetch.Response {
	header := make(http.Header)
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	return &fetch.Response{Status: http.StatusOK, Header: header, Body: body, Kind: fetch.OK}
}

func loadB1Fixture(t *testing.T) *Fixture {
	t.Helper()
	manifestPath := filepath.Join("..", "..", "..", "testdata", "agaghhh", "manifest.json")
	fixture, err := LoadFixtureFor(manifestPath, b1FixtureRoles...)
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func b1BTDetailHTML(title, body string) string {
	return fmt.Sprintf(`<html><body>
<header><a href="/login">登入</a></header>
<main>
<h1>%s</h1>
<div class="post-list">
<article class="post">
  <div class="author-name"><b><a href="#">user</a></b></div>
  <div class="post-content">
    <div class="post-info"><span>發表於 2026-11-13 21:53</span><time datetime="2026-11-13T13:53:14.953Z">2026-11-13 21:53</time></div>
    <div class="post-text"><div class="protected-text discuz-body"><span>%s</span></div></div>
  </div>
</article>
</div>
</main>
</body></html>`, html.EscapeString(title), html.EscapeString(body))
}

func b1TopicCard(id, title, returning string) string {
	return fmt.Sprintf(`<article class="topic-card">
<div class="topic-cover-box"><a class="topic-cover" href="/resources/%s?return=%s"></a></div>
<div class="topic-card-body"><h3><a class="resource-title" href="/resources/%s?return=%s">%s</a></h3>
<p class="topic-card-meta"><a href="#">user</a><time>2026-11-17</time></p></div>
</article>`, id, returning, id, returning, html.EscapeString(title))
}

func TestBTParseRealList(t *testing.T) {
	fixture := loadB1Fixture(t)
	listURL, err := fixture.RoleURL("bt-list")
	if err != nil {
		t.Fatal(err)
	}
	response, err := fixture.Fetcher().Get(context.Background(), fetch.Request{URL: listURL})
	if err != nil {
		t.Fatal(err)
	}
	page, err := ParseBTList(response.Body, fixture.BaseURL(), listURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Threads) != 20 {
		t.Fatalf("BT threads = %d, want 20", len(page.Threads))
	}
	seen := make(map[string]bool)
	for _, thread := range page.Threads {
		if thread.ExternalID == "" || seen[thread.ExternalID] {
			t.Fatalf("duplicate or empty BT resource ID: %#v", thread)
		}
		seen[thread.ExternalID] = true
		if strings.Contains(thread.URL, "?") || !strings.HasPrefix(thread.URL, fixture.BaseURL()+"resources/") {
			t.Fatalf("non-canonical BT resource URL: %q", thread.URL)
		}
	}
	first := page.Threads[0]
	if !strings.HasPrefix(first.Title, "START-669 ") || first.Author != "user" || first.PublishedAt != "2026-11-17" {
		t.Fatalf("unexpected first BT thread: %#v", first)
	}
	wantNext := fixture.BaseURL() + "boards/7RHPO2w4jFUYiDhDsxz0wE?page=2"
	if page.NextURL != wantNext {
		t.Fatalf("next URL = %q, want %q", page.NextURL, wantNext)
	}
}

func TestBTParseRealDetailMagnet(t *testing.T) {
	fixture := loadB1Fixture(t)
	detailURL, err := fixture.RoleURL("bt-detail")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := NewBTFromFixture(fixture).FetchPostURL(context.Background(), detailURL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(parsed.Post.Title, "[HD/4.30G]SSIS-260 ") ||
		parsed.Post.Author != "user" || parsed.Post.PublishedAt != "2026-11-13 21:53" {
		t.Fatalf("BT detail metadata = %#v", parsed.Post)
	}
	if len(parsed.Resources) != 1 || parsed.Resources[0].AssetType != "magnet" ||
		parsed.Resources[0].Infohash != "73ea5cb0d2e4e04a4b8459bb33bd9d21276d0713" {
		t.Fatalf("BT detail resources = %#v", parsed.Resources)
	}
	if strings.Contains(parsed.Post.BodyText, "magnet:") || strings.Contains(parsed.Post.BodyText, "73EA5CB0") {
		t.Fatalf("BT body was not redacted: %q", parsed.Post.BodyText)
	}
}

func TestBTListDeduplicatesHrefAndDerivesNextPage(t *testing.T) {
	body := []byte(`<html><body><div class="topic-grid">
` + b1TopicCard("resourceA", "ABC-001 first", "%2Fboards%2Fone") + `
` + b1TopicCard("resourceA", "duplicate", "%2Fother") + `
` + b1TopicCard("resourceB", "ABC-002 second", "%2Fboards%2Fone") + `
</div><div class="pg"><button class="pg-n">2</button><button class="pg-n">3</button></div></body></html>`)
	current := "https://agaghhh.invalid/boards/one?category_id=abc"
	page, err := ParseBTList(body, "https://agaghhh.invalid/", current)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Threads) != 2 {
		t.Fatalf("BT threads = %d, want 2", len(page.Threads))
	}
	if page.Threads[0].Title != "ABC-001 first" {
		t.Fatalf("duplicate merge replaced the first title: %#v", page.Threads[0])
	}
	if page.NextURL != "https://agaghhh.invalid/boards/one?category_id=abc&page=2" {
		t.Fatalf("next URL = %q", page.NextURL)
	}
}

func TestBTSyncDeduplicatesCrossPageResources(t *testing.T) {
	baseURL := "https://agaghhh.invalid/"
	pageOneURL := baseURL + "boards/test"
	pageTwoURL := pageOneURL + "?page=2"
	pageOne := `<html><body>` +
		b1TopicCard("resourceA", "ABC-001 first", "%2Fboards%2Ftest") +
		b1TopicCard("resourceB", "ABC-002 second", "%2Fboards%2Ftest") +
		`<div class="pg"><button class="pg-n">2</button></div></body></html>`
	pageTwo := `<html><body>` +
		b1TopicCard("resourceB", "duplicate B", "%2Fboards%2Ftest%3Fpage%3D2") +
		b1TopicCard("resourceC", "ABC-003 third", "%2Fboards%2Ftest%3Fpage%3D2") +
		`</body></html>`
	hashes := []string{
		strings.Repeat("1", 40),
		strings.Repeat("2", 40),
		strings.Repeat("3", 40),
	}
	fetcher := &b1Fetcher{
		responses: map[string]*fetch.Response{
			pageOneURL:                      b1OKResponse([]byte(pageOne), "text/html; charset=utf-8"),
			pageTwoURL:                      b1OKResponse([]byte(pageTwo), "text/html; charset=utf-8"),
			baseURL + "resources/resourceA": b1OKResponse([]byte(b1BTDetailHTML("ABC-001 first", "magnet:?xt=urn:btih:"+hashes[0])), "text/html"),
			baseURL + "resources/resourceB": b1OKResponse([]byte(b1BTDetailHTML("ABC-002 second", "magnet:?xt=urn:btih:"+hashes[1])), "text/html"),
			baseURL + "resources/resourceC": b1OKResponse([]byte(b1BTDetailHTML("ABC-003 third", "magnet:?xt=urn:btih:"+hashes[2])), "text/html"),
		},
		errs: make(map[string]error),
	}
	client := NewBTClient(fetcher, baseURL, "").WithListURL(pageOneURL)
	result, err := client.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Page.Threads) != 3 || len(result.Posts) != 3 {
		t.Fatalf("cross-page dedupe threads=%d posts=%d", len(result.Page.Threads), len(result.Posts))
	}
	for index, post := range result.Posts {
		if len(post.Resources) != 1 || post.Resources[0].Infohash != hashes[index] {
			t.Fatalf("post %d resources = %#v", index, post.Resources)
		}
	}
	if fetcher.callCount(baseURL+"resources/resourceB") != 1 {
		t.Fatalf("duplicate cross-page post fetched %d times", fetcher.callCount(baseURL+"resources/resourceB"))
	}
}

func TestBTMagnetHexAndBase32(t *testing.T) {
	infohash := "73ea5cb0d2e4e04a4b8459bb33bd9d21276d0713"
	raw, err := hex.DecodeString(infohash)
	if err != nil {
		t.Fatal(err)
	}
	base32Hash := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	cases := map[string]string{
		"40 hex":    strings.ToUpper(infohash),
		"32 base32": base32Hash,
	}
	for name, encoded := range cases {
		t.Run(name, func(t *testing.T) {
			body := []byte(b1BTDetailHTML("SSIS-260 title", "magnet:?xt=urn:btih:"+encoded+"&dn=SSIS-260&tr=http://tracker.invalid/announce"))
			parsed, err := ParseBTDetail(body, "https://agaghhh.invalid/resources/detail", "https://agaghhh.invalid/")
			if err != nil {
				t.Fatal(err)
			}
			if len(parsed.Resources) != 1 {
				t.Fatalf("resources = %d", len(parsed.Resources))
			}
			resource := parsed.Resources[0]
			if resource.AssetType != "magnet" || resource.Infohash != infohash {
				t.Fatalf("magnet resource = %#v", resource)
			}
			if strings.Contains(parsed.Post.BodyText, "magnet:") || strings.Contains(parsed.Post.BodyText, "tracker.invalid") {
				t.Fatalf("body was not redacted: %q", parsed.Post.BodyText)
			}
			data, err := json.Marshal(parsed)
			if err != nil {
				t.Fatal(err)
			}
			serialized := string(data)
			for _, forbidden := range []string{"magnet:?", "tracker.invalid", "&dn="} {
				if strings.Contains(serialized, forbidden) {
					t.Fatalf("serialized BT result contains %q: %s", forbidden, serialized)
				}
			}
		})
	}
}

func TestBTRejectsInvalidMagnetButKeepsPost(t *testing.T) {
	for name, raw := range map[string]string{
		"wrong scheme": "magnet:?xt=urn:sha1:73EA5CB0D2E4E04A4B8459BB33BD9D21276D0713",
		"bad hex":      "magnet:?xt=urn:btih:not-a-valid-hash",
		"two xt":       "magnet:?xt=urn:btih:73EA5CB0D2E4E04A4B8459BB33BD9D21276D0713&xt=urn:btih:73EA5CB0D2E4E04A4B8459BB33BD9D21276D0714",
	} {
		t.Run(name, func(t *testing.T) {
			parsed, err := ParseBTDetail([]byte(b1BTDetailHTML("BAD-001", raw)),
				"https://agaghhh.invalid/resources/bad", "https://agaghhh.invalid/")
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Post.ExternalID != "bad" || parsed.Post.Title != "BAD-001" {
				t.Fatalf("post was not preserved: %#v", parsed.Post)
			}
			if len(parsed.Resources) != 0 {
				t.Fatalf("invalid magnet produced resources: %#v", parsed.Resources)
			}
			for _, warning := range []string{"unparsable_magnet", "missing_resource"} {
				if !containsString(parsed.ParseWarnings, warning) {
					t.Fatalf("warnings %v do not contain %s", parsed.ParseWarnings, warning)
				}
			}
		})
	}
}

func TestBTContentHashStableAcrossTrackerChanges(t *testing.T) {
	hash := strings.Repeat("a", 40)
	first := b1BTDetailHTML("ABC-001", "magnet:?xt=urn:btih:"+hash+"&dn=ABC-001&tr=http://one.invalid/a")
	second := b1BTDetailHTML("ABC-001", "magnet:?xt=urn:btih:"+hash+"&dn=ABC-001&tr=http://two.invalid/b")
	parsedOne, err := ParseBTDetail([]byte(first), "https://agaghhh.invalid/resources/stable", "https://agaghhh.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	parsedTwo, err := ParseBTDetail([]byte(second), "https://agaghhh.invalid/resources/stable", "https://agaghhh.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	if parsedOne.Post.ContentHash == "" || parsedOne.Post.ContentHash != parsedTwo.Post.ContentHash {
		t.Fatalf("content hashes differ: %q %q", parsedOne.Post.ContentHash, parsedTwo.Post.ContentHash)
	}
}

func TestBTTorrentAttachmentHashAndPayload(t *testing.T) {
	const torrent = "d4:infod4:name8:test.bin12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaaee"
	baseURL := "https://agaghhh.invalid/"
	detailURL := baseURL + "resources/torrent-post"
	attachmentURL := baseURL + "files/movie.torrent"
	detail := b1BTDetailHTML("ABC-123 torrent", "torrent attachment metadata")
	detail = strings.Replace(detail, "</article>", `</article><section class="attachments-section">
<article class="attachment"><span class="file-name" title="movie.torrent">movie.torrent</span>
<div class="file-meta"><span>1.2 MB</span></div><div class="file-get"><a href="/files/movie.torrent">下載</a></div></article>
</section>`, 1)
	fetcher := &b1Fetcher{
		responses: map[string]*fetch.Response{
			detailURL:     b1OKResponse([]byte(detail), "text/html; charset=utf-8"),
			attachmentURL: b1OKResponse([]byte(torrent), "application/x-bittorrent"),
		},
		errs: make(map[string]error),
	}
	client := NewBTClient(fetcher, baseURL, "")
	parsed, err := client.FetchPostURL(context.Background(), detailURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Resources) != 1 || parsed.Resources[0].AssetType != "torrent_file" {
		t.Fatalf("torrent resources = %#v", parsed.Resources)
	}
	resource := parsed.Resources[0]
	wantInfoHash, err := torrentmeta.InfoHash([]byte(torrent))
	if err != nil {
		t.Fatal(err)
	}
	wantSHA1 := sha1.Sum([]byte(torrent))
	if resource.Infohash != wantInfoHash || resource.TorrentSHA1 != hex.EncodeToString(wantSHA1[:]) {
		t.Fatalf("torrent hashes = infohash %q sha1 %q", resource.Infohash, resource.TorrentSHA1)
	}
	if resource.Payload == nil || string(resource.Payload.Data) != torrent ||
		resource.Payload.SHA256 != domain.HashName(torrent) {
		t.Fatalf("torrent payload = %#v", resource.Payload)
	}
	data, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), torrent) || strings.Contains(string(data), "tracker") {
		t.Fatalf("serialized result exposes torrent internals: %s", data)
	}
}

func TestBTTorrentAttachmentWarnings(t *testing.T) {
	baseURL := "https://agaghhh.invalid/"
	ref := BTTorrentAttachment{Name: "movie.torrent", URL: baseURL + "files/movie.torrent"}
	post := domain.ContentPost{SourceID: SourceID, ExternalID: "post", Title: "ABC-001"}
	for name, tc := range map[string]struct {
		body []byte
		ref  BTTorrentAttachment
		want string
	}{
		"invalid": {
			body: []byte("not bencode"),
			want: "attachment_invalid_torrent",
		},
		"too large": {
			body: make([]byte, maxTorrentBytes+1),
			want: "attachment_too_large",
		},
		"login": {
			ref:  BTTorrentAttachment{Name: "movie.torrent", URL: ref.URL, RequiresLogin: true},
			want: "attachment_requires_login",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.ref.URL == "" {
				tc.ref = ref
			}
			fetcher := &b1Fetcher{
				responses: map[string]*fetch.Response{
					ref.URL: b1OKResponse(tc.body, "application/x-bittorrent"),
				},
				errs: make(map[string]error),
			}
			client := NewBTClient(fetcher, baseURL, "")
			resource, warnings, err := client.fetchTorrentAttachment(context.Background(), tc.ref, post)
			if err != nil {
				t.Fatal(err)
			}
			if resource != nil || !containsString(warnings, tc.want) {
				t.Fatalf("resource=%#v warnings=%v, want %s", resource, warnings, tc.want)
			}
		})
	}
}

func TestBTAndSubtitleFailClosedOnLoginAndChallenge(t *testing.T) {
	fixture := loadB1Fixture(t)
	loginURL, err := fixture.RoleURL("login-expired")
	if err != nil {
		t.Fatal(err)
	}
	challengeURL, err := fixture.RoleURL("challenge")
	if err != nil {
		t.Fatal(err)
	}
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
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
