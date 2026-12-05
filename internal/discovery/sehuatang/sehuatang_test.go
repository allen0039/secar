package sehuatang

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/torrentmeta"
)

func fixturePath(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "testdata", "sehuatang", "manifest.json")
}

func loadTestFixture(t *testing.T) *Fixture {
	t.Helper()
	fixture, err := LoadFixture(fixturePath(t))
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestParseListDeduplicatesAndFindsPagination(t *testing.T) {
	fixture := loadTestFixture(t)
	page, data, err := fixture.Page("list")
	if err != nil {
		t.Fatal(err)
	}
	list, err := ParseList(data, fixture.BaseURL())
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Threads) != 3 {
		t.Fatalf("threads = %d", len(list.Threads))
	}
	if list.Threads[0].ExternalID != "100001" || list.Threads[1].ExternalID != "100003" || list.Threads[2].ExternalID != "100002" {
		t.Fatalf("unstable thread order: %#v", list.Threads)
	}
	if list.Threads[0].Title != "EBWH-361 合成磁力样本" || list.Threads[0].Author != "fixture-author-a" {
		t.Fatalf("first thread fields = %#v", list.Threads[0])
	}
	if !strings.HasSuffix(list.NextURL, "/forum-103-2.html") {
		t.Fatalf("next URL = %q", list.NextURL)
	}
	if page.Role != "list" {
		t.Fatalf("page role = %q", page.Role)
	}
}

func TestParseDetailCollectsSafePostImages(t *testing.T) {
	body := []byte(`<!doctype html><html><body>
	<h1 class="ts"><span id="thread_subject">EBWH-361 image fixture</span></h1>
	<div id="postlist"><div id="post_1">
		<div class="authi"><a class="xw1">author</a><em id="authorposton1"><span title="2026-01-02 03:04:05">date</span></em></div>
		<table><tr><td class="t_f" id="postmessage_1">
			<img src="static/image/smiley/default/smile.gif">
			<img src="static/image/hrline/2.gif">
			<img src="static/image/filetype/image.gif">
			<img src="attachments/day_1/cover.jpg">
			<img file="attachments/day_1/cover-hd.jpg" src="attachments/day_1/thumb.jpg">
			<img zoomfile="attachments/day_1/cover-hd.jpg" file="attachments/day_1/cover-hd.jpg">
			<img file="https://cdn.invalid/cover-cdn.jpg" src="static/image/common/none.gif">
			<img src="javascript:alert(1)">
			<img src="https://user:pass@cdn.invalid/credentialed.jpg">
		</td></tr></table>
	</div></div>
	</body></html>`)
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := parseDetailDocument(
		doc,
		"https://sehuatang.invalid/thread-1-1-1.html",
		"https://sehuatang.invalid/",
	)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"https://sehuatang.invalid/attachments/day_1/cover.jpg",
		"https://sehuatang.invalid/attachments/day_1/cover-hd.jpg",
		"https://cdn.invalid/cover-cdn.jpg",
	}
	if strings.Join(parsed.Post.Images, "|") != strings.Join(want, "|") {
		t.Fatalf("images = %#v, want %#v", parsed.Post.Images, want)
	}
}

func TestMaxPagesStopsPaginationWithoutError(t *testing.T) {
	fixture := loadTestFixture(t)
	client := NewFromFixture(fixture).WithMaxPages(1)
	result, err := client.SyncOnce(context.Background())
	if err != nil {
		t.Fatalf("SyncOnce with max pages 1: %v", err)
	}
	if len(result.Posts) != 3 {
		t.Fatalf("posts = %d", len(result.Posts))
	}
	if result.Page.NextURL != "" {
		t.Fatalf("next URL should be cleared at the page limit: %q", result.Page.NextURL)
	}
}

func TestForumCatalogAndListURL(t *testing.T) {
	if len(Forums()) < 6 {
		t.Fatalf("forum catalog is too small: %#v", Forums())
	}
	if name := ForumName("36"); name != "亚洲无码" {
		t.Fatalf("forum 36 name = %q", name)
	}
	listURL, err := ForumListURL("36")
	if err != nil {
		t.Fatal(err)
	}
	if listURL != "/forum.php?mod=forumdisplay&fid=36&page=1" {
		t.Fatalf("forum list URL = %q", listURL)
	}
	if listURL, err := ForumListURL(""); err != nil || listURL != DefaultListURL {
		t.Fatalf("default forum URL = %q err=%v", listURL, err)
	}
	for _, invalid := range []string{"0", "-1", "abc", "100000"} {
		if _, err := ForumListURL(invalid); err == nil {
			t.Fatalf("invalid forum id %q was accepted", invalid)
		}
	}
}

func TestForumCatalogIncludesComprehensiveBoardTypes(t *testing.T) {
	if len(Forums()) < 40 {
		t.Fatalf("forum catalog = %d, want grouped Sehuatang catalog", len(Forums()))
	}
	forum, ok := ForumByID("95")
	if !ok || forum.Group != "综合讨论区" || forum.Kind != ForumKindDiscussion {
		t.Fatalf("comprehensive board = %#v", forum)
	}
	if forum.DefaultThreadTypeID != "716" || len(forum.ThreadTypes) < 8 {
		t.Fatalf("comprehensive thread types = %#v", forum.ThreadTypes)
	}
	threadType, ok := ForumThreadType("95", "716")
	if !ok || threadType.Name != "情色分享" || !threadType.Recommended {
		t.Fatalf("thread type 716 = %#v", threadType)
	}
	listURL, err := ForumListURLForType("95", "716")
	if err != nil {
		t.Fatal(err)
	}
	if listURL != "/forum.php?mod=forumdisplay&fid=95&filter=typeid&typeid=716&page=1" {
		t.Fatalf("type list URL = %q", listURL)
	}
	if _, err := ForumListURLForType("95", "999999"); err == nil {
		t.Fatal("unknown thread type was accepted")
	}
	if _, err := ForumListURLForType("103", "716"); err == nil {
		t.Fatal("thread type from another board was accepted")
	}
}

func TestCollectionForumsExcludeUnsupportedGroups(t *testing.T) {
	excludedGroups := map[string]bool{
		"在线视频区": true,
		"色花文学":  true,
		"色花图片":  true,
		"原档收藏":  true,
	}
	seen := map[string]string{}
	for _, forum := range CollectionForums() {
		if excludedGroups[forum.Group] {
			t.Fatalf("collection catalog includes excluded group %q forum %#v", forum.Group, forum)
		}
		seen[forum.ID] = forum.Group
	}
	for _, forum := range Forums() {
		if forum.Group == "在线视频区" || forum.Group == "色花文学" ||
			forum.Group == "色花图片" || forum.Group == "原档收藏" {
			if _, ok := seen[forum.ID]; ok {
				t.Fatalf("excluded forum %s (%s) appears in collection catalog", forum.ID, forum.Group)
			}
		}
	}
	if IsCollectionForum("41") || IsCollectionForum("154") ||
		IsCollectionForum("155") || IsCollectionForum("145") {
		t.Fatal("excluded forum was accepted for collection")
	}
	if !IsCollectionForum("103") || !IsCollectionForum("95") {
		t.Fatal("supported forum was rejected for collection")
	}
	if IsCollectionForum("99999") {
		t.Fatal("unknown forum was accepted for collection")
	}
}

func TestParseListCapturesThreadType(t *testing.T) {
	body := []byte(`<!doctype html><html><body><table>
	<tbody id="normalthread_3954600">
		<tr><th>
			<em>[<a href="forum.php?mod=forumdisplay&fid=95&filter=typeid&typeid=713">图文故事</a>]</em>
			<a class="s xst" href="thread-3954600-1-1.html">MIDA-729 fixture</a>
		</th>
		<td class="by"><cite><a>author</a></cite><em><span title="2026-12-02 08:00">date</span></em></td></tr>
	</tbody></table></body></html>`)
	page, err := ParseList(body, "https://sehuatang.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Threads) != 1 {
		t.Fatalf("threads = %#v", page.Threads)
	}
	thread := page.Threads[0]
	if thread.ThreadTypeID != "713" || thread.ThreadTypeName != "图文故事" {
		t.Fatalf("thread type = %#v", thread)
	}
}

func TestThreadKeepsSubtitleArchiveExternalLinkAndImageOnlyPost(t *testing.T) {
	detailURL := "https://sehuatang.invalid/thread-3954600-1-1.html"
	body := []byte(`<!doctype html><html><body>
		<h1 class="ts"><span id="thread_subject">MIDA-729 图文故事</span></h1>
		<div id="postlist"><div id="post_1">
			<div class="authi"><a class="xw1">author</a><em id="authorposton1"><span title="2026-12-02 08:00">date</span></em></div>
			<table><tr><td class="t_f" id="postmessage_1">
				<img src="attachments/cover.jpg">
				<div class="blockcode"><div id="code_1"><ol><li>https://pan.quark.cn/s/fixture-link</li></ol></div></div>
				<dl class="tattl"><dd><p class="attnm"><a id="aid1" href="forum.php?mod=attachment&aid=1">subtitle.ass</a></p><p>文件大小: 12.5 KB</p></dd>
				<dd><p class="attnm"><a id="aid2" href="forum.php?mod=attachment&aid=2">gallery.zip</a></p><p>文件大小: 2.5 MB</p></dd>
				<dd><p class="attnm"><a id="aid3" href="forum.php?mod=attachment&aid=3">preview.jpg</a></p><p>文件大小: 300 KB</p></dd></dl>
			</td></tr></table>
		</div></div></body></html>`)
	fetcher := &scriptedFetcher{responses: map[string]*fetch.Response{
		detailURL: {
			Status: http.StatusOK, Body: body, FinalURL: detailURL,
			Header: http.Header{"Content-Type": []string{"text/html"}}, Kind: fetch.OK,
		},
	}}
	client := New(fetcher, "https://sehuatang.invalid/", "")
	parsed, err := client.fetchThread(context.Background(), ThreadSummary{
		ExternalID: "3954600", URL: detailURL, ForumID: "95",
		ThreadTypeID: "713", ThreadTypeName: "图文故事",
	})
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Post.ForumID != "95" || parsed.Post.Metadata["thread_type"] != "图文故事" {
		t.Fatalf("post metadata = %#v", parsed.Post.Metadata)
	}
	types := map[string]domain.Resource{}
	for _, resource := range parsed.Resources {
		types[resource.AssetType] = resource
	}
	for _, assetType := range []string{"external_link", "subtitle_file", "archive_file", "image_file"} {
		if _, ok := types[assetType]; !ok {
			t.Fatalf("missing %s resource: %#v", assetType, parsed.Resources)
		}
	}
	if types["subtitle_file"].SizeBytes != 12800 || types["archive_file"].SizeBytes != 2621440 {
		t.Fatalf("attachment sizes = %#v", types)
	}

	imageOnlyURL := "https://sehuatang.invalid/thread-3954601-1-1.html"
	imageOnly := []byte(`<!doctype html><html><body>
		<h1 class="ts"><span id="thread_subject">MIDA-730 图片帖</span></h1>
		<div id="postlist"><div id="post_2">
			<div class="authi"><a class="xw1">author</a></div>
			<table><tr><td class="t_f" id="postmessage_2"><img src="attachments/a.jpg"><img src="attachments/b.jpg"></td></tr></table>
		</div></div></body></html>`)
	fetcher.responses[imageOnlyURL] = &fetch.Response{
		Status: http.StatusOK, Body: imageOnly, FinalURL: imageOnlyURL,
		Header: http.Header{"Content-Type": []string{"text/html"}}, Kind: fetch.OK,
	}
	imageParsed, err := client.fetchThread(context.Background(), ThreadSummary{
		ExternalID: "3954601", URL: imageOnlyURL, ForumID: "95",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(imageParsed.Resources) != 0 || !containsString(imageParsed.ParseWarnings, "missing_resource") {
		t.Fatalf("image-only post = %#v", imageParsed)
	}
	if len(imageParsed.Post.Images) != 2 || imageParsed.Post.Metadata["image_count"] != 2 {
		t.Fatalf("image-only images = %#v metadata=%#v", imageParsed.Post.Images, imageParsed.Post.Metadata)
	}
}

func TestSyncProgressReportsListAndThreadCompletion(t *testing.T) {
	fixture := loadTestFixture(t)
	listURL, err := fixture.RoleURL("list")
	if err != nil {
		t.Fatal(err)
	}
	var progress []SyncProgress
	client := New(fixture.Fetcher(), fixture.BaseURL(), "").
		WithProgress(func(value SyncProgress) { progress = append(progress, value) })
	client.listURL = listURL
	if _, err := client.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(progress) == 0 || progress[0].Stage != "list" || progress[0].Page != 1 {
		t.Fatalf("list progress = %#v", progress)
	}
	var final SyncProgress
	for _, value := range progress {
		if value.Stage == "thread" {
			final = value
		}
	}
	if final.ThreadsTotal != 3 || final.ThreadsDone != 3 {
		t.Fatalf("final thread progress = %#v", final)
	}
}

func TestParseListDeduplicatesRepeatedThreadRows(t *testing.T) {
	body := []byte(`<!doctype html><html><body><table>
	<tbody id="normalthread_100001">
		<tr><th><a class="s xst" href="thread-100001-1-1.html">first</a></th>
		<td class="by"><cite><a>fixture-author</a></cite><em><span title="2026-01-02 03:04:05">date</span></em></td></tr>
	</tbody>
	<tbody id="normalthread_100001">
		<tr><th><a class="s xst" href="thread-100001-1-1.html">duplicate</a></th>
		<td class="by"><cite><a>fixture-author</a></cite><em><span title="2026-01-02 03:04:05">date</span></em></td></tr>
	</tbody>
	</table></body></html>`)
	page, err := ParseList(body, "https://sehuatang.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Threads) != 1 || page.Threads[0].ExternalID != "100001" {
		t.Fatalf("deduplicated threads = %#v", page.Threads)
	}
}

func TestSyncFollowsPaginationDeduplicatesThreadsAndStopsAtEnd(t *testing.T) {
	fixture := loadTestFixture(t)
	fetcher := &countingFetcher{base: fixture.Fetcher()}
	client := New(fetcher, fixture.BaseURL(), "")
	listURL, err := fixture.RoleURL("list")
	if err != nil {
		t.Fatal(err)
	}
	client.listURL = listURL
	result, err := client.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Posts) != 3 || len(result.Page.Threads) != 3 {
		t.Fatalf("pagination result posts=%d threads=%d", len(result.Posts), len(result.Page.Threads))
	}
	if result.Page.NextURL != "" {
		t.Fatalf("pagination did not stop: next=%q", result.Page.NextURL)
	}
	if got := fetcher.Count("https://sehuatang.invalid/forum.php?mod=forumdisplay&fid=103&page=1"); got != 1 {
		t.Fatalf("first list page requests = %d", got)
	}
	if got := fetcher.Count("https://sehuatang.invalid/forum-103-2.html"); got != 1 {
		t.Fatalf("second list page requests = %d", got)
	}
	if got := fetcher.Count("https://sehuatang.invalid/thread-100003-1-1.html"); got != 1 {
		t.Fatalf("duplicate thread detail requests = %d", got)
	}
}

func TestForumIDFromPrettyPaginationURL(t *testing.T) {
	cases := map[string]string{
		"https://sehuatang.invalid/forum.php?mod=forumdisplay&fid=103&page=1": "103",
		"https://sehuatang.invalid/forum-103-2.html":                          "103",
		"https://sehuatang.invalid/forum-95-12.html":                          "95",
		"https://sehuatang.invalid/thread-100001-1-1.html":                    "",
	}
	for raw, want := range cases {
		if got := forumIDFromListURL(raw); got != want {
			t.Fatalf("forumIDFromListURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestSyncPagesRangeDoesNotOverfetchAndKeepsForumID(t *testing.T) {
	base := "https://sehuatang.invalid/"
	listPage := func(threadID, next string) []byte {
		nextLink := ""
		if next != "" {
			nextLink = `<div class="pg"><a class="nxt" href="` + next + `">下一页</a></div>`
		}
		return []byte(`<!doctype html><html><body><table>
			<tbody id="normalthread_` + threadID + `"><tr><th>
				<a class="s xst" href="thread-` + threadID + `-1-1.html">EBWH-` + threadID + ` fixture</a>
			</th><td class="by"><cite><a>author</a></cite><em><span title="2026-01-02 03:04:05">d</span></em></td></tr></tbody>
		</table>` + nextLink + `</body></html>`)
	}
	detailPage := func(threadID, hash string) []byte {
		return []byte(`<!doctype html><html><body>
			<h1 class="ts"><span id="thread_subject">EBWH-` + threadID + `</span></h1>
			<div id="postlist"><div id="post_1">
				<div class="authi"><a class="xw1">author</a></div>
				<em id="authorposton1"><span title="2026-01-02 03:04:05">d</span></em>
				<table><tr><td class="t_f" id="postmessage_1">magnet:?xt=urn:btih:` + hash + `</td></tr></table>
			</div></div></body></html>`)
	}
	responses := map[string]*fetch.Response{}
	add := func(path string, body []byte) {
		url := base + strings.TrimPrefix(path, "/")
		responses[url] = &fetch.Response{
			Status: http.StatusOK, Body: body, FinalURL: url,
			Header: http.Header{"Content-Type": []string{"text/html"}}, Kind: fetch.OK,
		}
	}
	add("/forum-103-2.html", listPage("200002", "forum-103-3.html"))
	add("/forum-103-3.html", listPage("200003", "forum-103-4.html"))
	add("/forum-103-4.html", listPage("200004", ""))
	add("/thread-200002-1-1.html", detailPage("200002", strings.Repeat("a", 40)))
	add("/thread-200003-1-1.html", detailPage("200003", strings.Repeat("b", 40)))
	add("/thread-200004-1-1.html", detailPage("200004", strings.Repeat("c", 40)))

	fetcher := &countingFetcher{base: &scriptedFetcher{responses: responses}}
	client := New(fetcher, base, "")
	result, err := client.SyncPages(context.Background(), 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Posts) != 2 {
		t.Fatalf("posts = %d, want the two threads in pages 2-3", len(result.Posts))
	}
	for _, post := range result.Posts {
		if post.Post.ForumID != "103" {
			t.Fatalf("thread %s forum id = %q, want 103", post.Post.ExternalID, post.Post.ForumID)
		}
	}
	if got := fetcher.Count(base + "forum-103-4.html"); got != 0 {
		t.Fatalf("page range 2-3 fetched page 4 %d times", got)
	}
	if got := fetcher.Count(base + "forum-103-2.html"); got != 1 {
		t.Fatalf("page 2 requests = %d", got)
	}
	if got := fetcher.Count(base + "forum-103-3.html"); got != 1 {
		t.Fatalf("page 3 requests = %d", got)
	}
}

func TestSyncPagesStreamEmitsThreadsAsTheyAreParsed(t *testing.T) {
	fixture := loadTestFixture(t)
	var emitted []string
	client := New(fixture.Fetcher(), fixture.BaseURL(), "")
	client.listURL, _ = fixture.RoleURL("list")
	result, err := client.SyncPagesStream(context.Background(), 1, 1, func(parsed ParsedPost) error {
		emitted = append(emitted, parsed.Post.ExternalID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(emitted, ",") != "100001,100003,100002" {
		t.Fatalf("emitted threads = %#v", emitted)
	}
	if result == nil || len(result.Posts) != 0 {
		t.Fatalf("streaming run retained full posts in result: %#v", result)
	}
}

func TestRateLimitedThreadAbortsInsteadOfCreatingPlaceholder(t *testing.T) {
	fixture := loadTestFixture(t)
	threadURL := "https://sehuatang.invalid/thread-100001-1-1.html"
	fetcher := &overrideFetcher{
		base: fixture.Fetcher(), url: threadURL,
		response: &fetch.Response{
			Status: http.StatusTooManyRequests, Body: []byte("rate limited"),
			Kind: fetch.RateLimited,
		},
	}
	client := New(fetcher, fixture.BaseURL(), "")
	client.listURL, _ = fixture.RoleURL("list")
	emitted := 0
	result, err := client.SyncPagesStream(context.Background(), 1, 1, func(ParsedPost) error {
		emitted++
		return nil
	})
	if err == nil {
		t.Fatal("rate-limited thread was silently converted into a placeholder")
	}
	if emitted != 0 {
		t.Fatalf("rate-limited run still emitted %d posts", emitted)
	}
	if result == nil || len(result.Posts) != 0 {
		t.Fatalf("rate-limited result = %#v", result)
	}
}

func TestSyncPagesStartsAtRequestedPage(t *testing.T) {
	fixture := loadTestFixture(t)
	fetcher := &countingFetcher{base: fixture.Fetcher()}
	client := New(fetcher, fixture.BaseURL(), "")
	listURL, err := fixture.RoleURL("list")
	if err != nil {
		t.Fatal(err)
	}
	client.listURL = listURL
	result, err := client.SyncPages(context.Background(), 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Posts) == 0 {
		t.Fatal("second page returned no posts")
	}
	if got := fetcher.Count("https://sehuatang.invalid/forum.php?mod=forumdisplay&fid=103&page=1"); got != 0 {
		t.Fatalf("first page fetched for a page-2 range: %d", got)
	}
	if got := fetcher.Count("https://sehuatang.invalid/forum-103-2.html"); got != 1 {
		t.Fatalf("second page requests = %d", got)
	}
}

func TestFixtureSyncExtractsAllResourceRolesOffline(t *testing.T) {
	fixture := loadTestFixture(t)
	client := NewFromFixture(fixture)
	result, err := client.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Posts) != 3 {
		t.Fatalf("posts = %d", len(result.Posts))
	}
	byID := make(map[string]ParsedPost)
	for _, post := range result.Posts {
		byID[post.Post.ExternalID] = post
	}

	magnet := byID["100001"]
	if magnet.Code != "EBWH-361" || len(magnet.Resources) != 1 {
		t.Fatalf("magnet post = %#v", magnet)
	}
	if magnet.Resources[0].AssetType != "magnet" || magnet.Resources[0].Infohash != strings.Repeat("1", 40) {
		t.Fatalf("magnet resource = %#v", magnet.Resources[0])
	}

	ed2k := byID["100002"]
	if ed2k.Code != "EBWH-363" || len(ed2k.Resources) != 1 {
		t.Fatalf("ED2K post = %#v", ed2k)
	}
	if ed2k.Resources[0].AssetType != "ed2k" || ed2k.Resources[0].ED2KHash != strings.Repeat("2", 32) ||
		ed2k.Resources[0].Infohash != "" || ed2k.Resources[0].SizeBytes != 1024 {
		t.Fatalf("ED2K resource = %#v", ed2k.Resources[0])
	}

	torrent := byID["100003"]
	if torrent.Code != "EBWH-362" || len(torrent.Resources) != 1 {
		t.Fatalf("torrent post = %#v", torrent)
	}
	resource := torrent.Resources[0]
	if resource.AssetType != "torrent_file" || resource.Payload == nil {
		t.Fatalf("torrent resource = %#v", resource)
	}
	_, torrentBytes, err := fixture.Page("attachment-torrent")
	if err != nil {
		t.Fatal(err)
	}
	expectedHash, err := torrentmeta.InfoHash(torrentBytes)
	if err != nil {
		t.Fatal(err)
	}
	if resource.Infohash != expectedHash {
		t.Fatalf("torrent infohash = %q want %q", resource.Infohash, expectedHash)
	}
	if resource.TorrentSHA1 == "" || resource.Payload.FileName != "EBWH-362-fixture.torrent" {
		t.Fatalf("torrent metadata = %#v", resource)
	}

	serialized, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"magnet:", "ed2k://", "fixture-only"} {
		if strings.Contains(string(serialized), forbidden) {
			t.Fatalf("public parser result leaked %q", forbidden)
		}
	}
}

func TestLoginAndChallengeFailClosed(t *testing.T) {
	fixture := loadTestFixture(t)
	loginURL, err := fixture.RoleURL("login-expired")
	if err != nil {
		t.Fatal(err)
	}
	client := New(fixture.Fetcher(), fixture.BaseURL(), "fixture-cookie-value")
	_, err = client.SyncOnceURL(context.Background(), loginURL)
	var fetchErr *fetch.Error
	if !errors.As(err, &fetchErr) || fetchErr.Kind != fetch.Unauthorized {
		t.Fatalf("login page error = %v", err)
	}
	if strings.Contains(err.Error(), "fixture-cookie-value") {
		t.Fatal("cookie leaked into login error")
	}

	challengeURL, err := fixture.RoleURL("challenge")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.SyncOnceURL(context.Background(), challengeURL)
	if !errors.As(err, &fetchErr) || fetchErr.Kind != fetch.Challenge {
		t.Fatalf("challenge page error = %v", err)
	}
}

func TestNormalPageWithHeaderLoginFormIsNotLoginExpired(t *testing.T) {
	body := []byte(`<!doctype html><html><head><title>EBWH-361 fixture thread</title></head><body>
		<form id="loginform_HEADER"><input type="text" name="username"></form>
		<div id="postlist"><div id="post_1"></div></div>
		<div>您需要登录后才可以回帖</div>
	</body></html>`)
	response := &fetch.Response{
		Status: http.StatusOK, Body: body, FinalURL: "https://sehuatang.invalid/thread-1-1-1.html",
		Header: http.Header{"Content-Type": []string{"text/html"}}, Kind: fetch.OK,
	}
	if _, err := validateHTMLResponse(response, nil); err != nil {
		t.Fatalf("normal page rejected as login: %v", err)
	}
}

func TestAttachmentFailureProducesWarningWithoutResource(t *testing.T) {
	fixture := loadTestFixture(t)
	fetcher := &overrideFetcher{
		base: fixture.Fetcher(),
		url:  "https://sehuatang.invalid/forum.php?mod=attachment&aid=fixtureattachment",
		response: &fetch.Response{
			Status: http.StatusOK, Body: []byte("not-bencode"),
			FinalURL: "https://sehuatang.invalid/forum.php?mod=attachment&aid=fixtureattachment",
			Header:   http.Header{"Content-Type": []string{"application/x-bittorrent"}}, Kind: fetch.OK,
		},
	}
	client := New(fetcher, "https://sehuatang.invalid/", "")
	result, err := client.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var torrent ParsedPost
	for _, post := range result.Posts {
		if post.Post.ExternalID == "100003" {
			torrent = post
		}
	}
	if len(torrent.Resources) != 0 {
		t.Fatalf("invalid torrent produced resources: %#v", torrent.Resources)
	}
	if !containsString(torrent.ParseWarnings, "attachment_invalid_torrent") ||
		!containsString(torrent.ParseWarnings, "missing_resource") {
		t.Fatalf("warnings = %#v", torrent.ParseWarnings)
	}
}

func TestEmptyListAndRetryableFetchErrors(t *testing.T) {
	if _, err := ParseList([]byte("<html></html>"), "https://sehuatang.invalid/"); err == nil {
		t.Fatal("empty list was accepted")
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusInternalServerError} {
		fetcher := &scriptedFetcher{responses: map[string]*fetch.Response{
			"https://sehuatang.invalid/forum.php?mod=forumdisplay&fid=103&page=1": {
				Status: status, Body: []byte("fixture error"), Kind: kindForStatus(status),
			},
		}}
		client := New(fetcher, "https://sehuatang.invalid/", "")
		if _, err := client.SyncOnce(context.Background()); err == nil {
			t.Fatalf("status %d was accepted", status)
		}
	}
}

func TestMagnetBase32AndED2KStrictParsing(t *testing.T) {
	hash, err := parseMagnetInfohash("magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	if err != nil || hash != strings.Repeat("0", 40) {
		t.Fatalf("base32 magnet = %q err=%v", hash, err)
	}
	if _, _, _, err := parseED2K("ed2k://|file|fixture.bin|1024|not-a-hash|/"); err == nil {
		t.Fatal("invalid ED2K hash was accepted")
	}
	if _, _, _, err := parseED2K("ed2k://|file|fixture.bin|1024|22222222222222222222222222222222|/extra"); err == nil {
		t.Fatal("ED2K trailing field was accepted")
	}
}

func TestPostCodeWarningsForAmbiguousAndMissingCodes(t *testing.T) {
	cases := []struct {
		name      string
		title     string
		body      string
		warning   string
		ambiguous int
	}{
		{
			name: "ambiguous", title: "[EBWH-361] bundle [OTHER-999]",
			body: "contains EBWH-361 and OTHER-999", warning: "ambiguous_codes", ambiguous: 2,
		},
		{
			name: "missing", title: "fixture release", body: "no production code", warning: "no_code",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			detailURL := "https://sehuatang.invalid/thread-200001-1-1.html"
			page := []byte(`<!doctype html><html><head><title>fixture thread</title></head><body>
				<div id="postlist"><div id="post_200001" class="plhin">
					<h1 id="thread_subject">` + testCase.title + `</h1>
					<div class="authi"><a class="xw1">fixture-author</a></div>
					<em id="authorposton"><span title="2026-01-02 03:04:05">date</span></em>
					<table><tr><td class="t_f" id="postmessage_200001">` + testCase.body + `</td></tr></table>
				</div></div></body></html>`)
			fetcher := &scriptedFetcher{responses: map[string]*fetch.Response{
				detailURL: {
					Status: http.StatusOK, Body: page, FinalURL: detailURL,
					Header: http.Header{"Content-Type": []string{"text/html"}}, Kind: fetch.OK,
				},
			}}
			client := New(fetcher, "https://sehuatang.invalid/", "")
			parsed, err := client.fetchThread(context.Background(), ThreadSummary{
				ExternalID: "200001", URL: detailURL,
			})
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Code != "" || !containsString(parsed.ParseWarnings, testCase.warning) ||
				len(parsed.AmbiguousCodes) != testCase.ambiguous {
				t.Fatalf("parsed code=%q warnings=%#v ambiguous=%#v",
					parsed.Code, parsed.ParseWarnings, parsed.AmbiguousCodes)
			}
		})
	}
}

func TestFixturePathTraversalRejected(t *testing.T) {
	dir := t.TempDir()
	manifest := `{"base_url":"https://sehuatang.invalid/","pages":[{"role":"list","file":"../escape.html","request_url":"/page","status":200,"content_type":"text/html"}]}`
	path := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFixture(path); err == nil {
		t.Fatal("path traversal fixture was accepted")
	}
}

type scriptedFetcher struct {
	responses map[string]*fetch.Response
}

type countingFetcher struct {
	base     Fetcher
	mu       sync.Mutex
	requests map[string]int
}

func (f *countingFetcher) Get(ctx context.Context, request fetch.Request) (*fetch.Response, error) {
	f.mu.Lock()
	if f.requests == nil {
		f.requests = make(map[string]int)
	}
	f.requests[request.URL]++
	f.mu.Unlock()
	return f.base.Get(ctx, request)
}

func (f *countingFetcher) Count(url string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[url]
}

type overrideFetcher struct {
	base     Fetcher
	url      string
	response *fetch.Response
}

func (f *overrideFetcher) Get(ctx context.Context, request fetch.Request) (*fetch.Response, error) {
	if request.URL == f.url {
		return f.response, nil
	}
	return f.base.Get(ctx, request)
}

func (f *scriptedFetcher) Get(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	if response := f.responses[request.URL]; response != nil {
		if response.Status < 200 || response.Status >= 300 {
			return response, &fetch.Error{Kind: kindForStatus(response.Status), Status: response.Status, Message: "fixture error"}
		}
		return response, nil
	}
	return nil, &fetch.Error{Kind: fetch.NotFound, Status: http.StatusNotFound, Message: "fixture page not found"}
}

func kindForStatus(status int) fetch.Kind {
	switch status {
	case http.StatusUnauthorized:
		return fetch.Unauthorized
	case http.StatusForbidden:
		return fetch.Forbidden
	case http.StatusTooManyRequests:
		return fetch.RateLimited
	default:
		if status >= 500 {
			return fetch.NetworkError
		}
		return fetch.ParseError
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
