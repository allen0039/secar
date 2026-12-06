package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/api"
	"mgb-light/internal/domain"
)

func TestSehuatangCollectionResults(t *testing.T) {
	env := newEnvironment(t, nil)
	manifest := filepath.Join("..", "..", "testdata", "sehuatang", "manifest.json")
	if _, err := env.app.SyncSehuatangPages(context.Background(), manifest, 1); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "IMPT-001", Title: "imported 1080 fixture"}
	if err := env.app.Store.UpsertMovie(context.Background(), &movie); err != nil {
		t.Fatal(err)
	}
	importedPost := domain.ContentPost{
		SourceID: "agaghhh", ExternalID: "momo:1080-result", ForumID: "5206",
		Title: "IMPT-001 imported 1080 result", URL: "https://1080xin.invalid/resources/imported",
		Images: []string{"https://images.invalid/imported.jpg"},
		Metadata: map[string]any{
			"forum_name": "有码HD",
			"forum_type": "有码HD",
			"forum_kind": "media",
		},
	}
	importedResource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:ffffffffffffffffffffffffffffffffffffffff",
		Infohash: "ffffffffffffffffffffffffffffffffffffffff",
		Name:     "IMPT-001",
	}
	if err := env.app.Store.SaveContentBundle(context.Background(), &importedPost,
		[]domain.Resource{importedResource}); err != nil {
		t.Fatal(err)
	}

	status, body, _ := env.request(t, http.MethodGet, "/api/sehuatang/results?limit=10", nil, "")
	if status != http.StatusOK {
		t.Fatalf("collection results status=%d body=%#v", status, body)
	}
	stats, _ := body["stats"].(map[string]any)
	if stats["posts"] != float64(4) || stats["resources"] != float64(4) || stats["movies"] != float64(4) {
		t.Fatalf("collection stats = %#v", stats)
	}
	items, _ := body["items"].([]any)
	if len(items) != 4 {
		t.Fatalf("collection items = %#v", items)
	}

	var matched map[string]any
	var imported map[string]any
	for _, raw := range items {
		item := raw.(map[string]any)
		post, _ := item["post"].(map[string]any)
		movie, _ := item["movie"].(map[string]any)
		if post["external_id"] == "momo:1080-result" {
			imported = item
		}
		if movie["normalized_code"] == "EBWH-361" {
			matched = item
			if post["title"] == "" || item["forum_name"] != "高清中文字幕" {
				t.Fatalf("matched collection item = %#v", item)
			}
			if item["forum_group"] != "原创BT电影" || item["forum_kind"] != "media" {
				t.Fatalf("matched forum metadata = %#v", item)
			}
			if item["movie_status"] != "matched" {
				t.Fatalf("matched movie status = %#v", item["movie_status"])
			}
			break
		}
	}
	if matched == nil {
		t.Fatal("matched collection item was not returned")
	}
	if imported == nil {
		t.Fatal("imported 1080 item was not returned")
	}
	if imported["source_id"] != "agaghhh" || imported["source_name"] != "x1080" ||
		imported["forum_name"] != "有码HD" || imported["image_count"] != float64(1) {
		t.Fatalf("imported collection metadata = %#v", imported)
	}
	resources, _ := matched["resources"].([]any)
	if len(resources) != 1 {
		t.Fatalf("matched resources = %#v", resources)
	}
	resource := resources[0].(map[string]any)
	if resource["asset_type"] != "magnet" {
		t.Fatalf("matched resource = %#v", resource)
	}
	serialized, _ := json.Marshal(body)
	if bytes.Contains(serialized, []byte("magnet:?")) {
		t.Fatalf("collection response leaked a resource URI: %s", serialized)
	}

	status, body, _ = env.request(t, http.MethodGet,
		"/api/sehuatang/results?page=1&page_size=1&source=agaghhh", nil, "")
	if status != http.StatusOK {
		t.Fatalf("paged collection status=%d body=%#v", status, body)
	}
	pagedItems, _ := body["items"].([]any)
	if body["total"] != float64(1) || body["pages"] != float64(1) ||
		body["page_size"] != float64(1) || len(pagedItems) != 1 {
		t.Fatalf("paged collection body = %#v", body)
	}
	facets, _ := body["facets"].(map[string]any)
	forumFacets, _ := facets["forums"].([]any)
	if len(forumFacets) == 0 {
		t.Fatalf("paged collection facets = %#v", facets)
	}

	status, body, _ = env.request(t, http.MethodGet,
		"/api/sehuatang/results?page=1&page_size=10&q=IMPT-001&type=magnet&status=matched", nil, "")
	if status != http.StatusOK {
		t.Fatalf("filtered collection status=%d body=%#v", status, body)
	}
	filteredItems, _ := body["items"].([]any)
	if body["total"] != float64(1) || len(filteredItems) != 1 {
		t.Fatalf("filtered collection body = %#v", body)
	}
	status, body, _ = env.request(t, http.MethodGet,
		"/api/sehuatang/results?page=1&page_size=1&source=agaghhh&summary=0", nil, "")
	if status != http.StatusOK || body["total"] != float64(1) || body["stats"] != nil || body["facets"] != nil {
		t.Fatalf("page-only collection status=%d body=%#v", status, body)
	}
	pageItems, _ := body["items"].([]any)
	if len(pageItems) != 1 {
		t.Fatalf("page-only items = %#v", pageItems)
	}
	status, body, _ = env.request(t, http.MethodGet, "/api/sehuatang/summary", nil, "")
	stats, _ = body["stats"].(map[string]any)
	facets, _ = body["facets"].(map[string]any)
	forumFacets, _ = facets["forums"].([]any)
	if status != http.StatusOK || stats["posts"] != float64(4) || stats["resources"] != float64(4) ||
		len(forumFacets) == 0 || body["items"] != nil {
		t.Fatalf("collection summary status=%d body=%#v", status, body)
	}
}

func TestCollectionLightweightListAndAuthenticatedDetail(t *testing.T) {
	env := newEnvironment(t, nil)
	ctx := context.Background()
	longBody := strings.Repeat("正文摘要素材 ", 120) + "FULL-BODY-END"
	for index := 0; index < 2; index++ {
		post := domain.ContentPost{
			SourceID: "sehuatang", ExternalID: "light-" + strconv.Itoa(index),
			ForumID: "103", Title: "lightweight " + strconv.Itoa(index),
			URL:      "https://sehuatang.invalid/thread-light-" + strconv.Itoa(index),
			BodyText: longBody,
		}
		if err := env.app.Store.SaveContentBundle(ctx, &post, nil); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := env.app.Store.ContentPostByExternalID(ctx, "sehuatang", "light-0")
	if err != nil {
		t.Fatal(err)
	}

	status, body, _ := env.request(t, http.MethodGet,
		"/api/sehuatang/results?page=1&page_size=1&source=sehuatang", nil, "")
	if status != http.StatusOK {
		t.Fatalf("legacy list status=%d body=%#v", status, body)
	}
	legacyItems, _ := body["items"].([]any)
	if len(legacyItems) != 1 {
		t.Fatalf("legacy items = %#v", legacyItems)
	}
	legacyItem, _ := legacyItems[0].(map[string]any)
	if legacyItem["body_text"] != nil {
		t.Fatalf("list response exposed the full post body: %#v", legacyItem["body_text"])
	}
	legacyExcerpt := fmt.Sprint(legacyItem["excerpt"])
	if !strings.HasPrefix(strings.Join(strings.Fields(longBody), " "), strings.TrimSuffix(legacyExcerpt, "…")) {
		t.Fatalf("legacy excerpt = %q", legacyExcerpt)
	}
	if len([]rune(legacyExcerpt)) > 281 {
		t.Fatalf("legacy excerpt = %d runes, want the historical 280-rune summary", len([]rune(legacyExcerpt)))
	}
	if body["has_more"] != true {
		t.Fatalf("exact-count has_more = %#v, want true", body["has_more"])
	}

	status, body, _ = env.request(t, http.MethodGet,
		"/api/sehuatang/results?page=1&page_size=1&source=sehuatang&count=0", nil, "")
	if status != http.StatusOK {
		t.Fatalf("lightweight list status=%d body=%#v", status, body)
	}
	lightItems, _ := body["items"].([]any)
	if len(lightItems) != 1 {
		t.Fatalf("lightweight items = %#v", lightItems)
	}
	lightItem, _ := lightItems[0].(map[string]any)
	if lightItem["body_text"] != nil {
		t.Fatalf("lightweight list returned the complete body: %#v", lightItem["body_text"])
	}
	lightExcerpt := fmt.Sprint(lightItem["excerpt"])
	if strings.Contains(lightExcerpt, "FULL-BODY-END") || len([]rune(lightExcerpt)) > 281 {
		t.Fatalf("lightweight excerpt = %q", lightExcerpt)
	}
	if body["has_more"] != true {
		t.Fatalf("lightweight has_more = %#v, want true", body["has_more"])
	}

	status, detail, _ := env.request(t, http.MethodGet,
		"/api/sehuatang/results/"+stored.ID, nil, "")
	if status != http.StatusOK {
		t.Fatalf("detail status=%d body=%#v", status, detail)
	}
	item, _ := detail["item"].(map[string]any)
	if !strings.Contains(fmt.Sprint(item["body_text"]), "FULL-BODY-END") {
		t.Fatal("authenticated detail did not return the full stored body")
	}
}

func TestCollectionResultsCursorPagination(t *testing.T) {
	env := newEnvironment(t, nil)
	ctx := context.Background()
	for index := 0; index < 5; index++ {
		post := domain.ContentPost{
			SourceID: "sehuatang", ExternalID: "cursor-http-" + strconv.Itoa(index),
			Title: "cursor http", URL: "https://fixture.invalid/cursor-http-" + strconv.Itoa(index),
		}
		if err := env.app.Store.SaveContentBundle(ctx, &post, nil); err != nil {
			t.Fatal(err)
		}
	}
	status, body, _ := env.request(t, http.MethodGet,
		"/api/sehuatang/results?page=1&page_size=2&count=0&summary=0", nil, "")
	if status != http.StatusOK {
		t.Fatalf("first cursor page status=%d body=%#v", status, body)
	}
	if body["next_cursor"] == nil || body["has_more"] != true {
		t.Fatalf("first cursor page = %#v", body)
	}
	seen := map[string]bool{}
	collect := func(payload map[string]any) {
		items, _ := payload["items"].([]any)
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			post, _ := item["post"].(map[string]any)
			id, _ := post["id"].(string)
			if id == "" {
				t.Fatalf("cursor item has no post id: %#v", item)
			}
			if seen[id] {
				t.Fatalf("cursor page repeated post %s", id)
			}
			seen[id] = true
		}
	}
	collect(body)
	cursor, _ := body["next_cursor"].(string)
	for page := 2; page <= 3; page++ {
		status, body, _ = env.request(t, http.MethodGet,
			"/api/sehuatang/results?page=1&page_size=2&count=0&summary=0&cursor="+url.QueryEscape(cursor), nil, "")
		if status != http.StatusOK {
			t.Fatalf("cursor page %d status=%d body=%#v", page, status, body)
		}
		collect(body)
		next, _ := body["next_cursor"].(string)
		if page < 3 && next == "" {
			t.Fatalf("cursor page %d did not return next_cursor: %#v", page, body)
		}
		cursor = next
	}
	if len(seen) != 5 {
		t.Fatalf("cursor pages saw %d posts, want 5", len(seen))
	}

	status, body, _ = env.request(t, http.MethodGet,
		"/api/sehuatang/results?count=0&summary=0&cursor="+url.QueryEscape("not-a-cursor"), nil, "")
	if status != http.StatusBadRequest {
		t.Fatalf("invalid cursor status=%d body=%#v", status, body)
	}
	envelope, _ := body["error"].(map[string]any)
	if envelope["code"] != "invalid_cursor" {
		t.Fatalf("invalid cursor error = %#v", body["error"])
	}
}

func TestCollectionSummaryPersistedSnapshotAcrossRestart(t *testing.T) {
	env := newEnvironment(t, nil)
	ctx := context.Background()
	save := func(externalID string) {
		t.Helper()
		post := domain.ContentPost{
			SourceID: "sehuatang", ExternalID: externalID, Title: externalID,
			URL: "https://fixture.invalid/" + externalID,
		}
		if err := env.app.Store.SaveContentBundle(ctx, &post, nil); err != nil {
			t.Fatal(err)
		}
	}
	save("summary-first")
	status, body, _ := env.request(t, http.MethodGet, "/api/sehuatang/summary", nil, "")
	stats, _ := body["stats"].(map[string]any)
	if status != http.StatusOK || stats["posts"] != float64(1) {
		t.Fatalf("initial summary status=%d body=%#v", status, body)
	}
	snapshot, _, ok, err := env.app.Store.LoadCollectionSummaryCache(ctx, "pool_summary_v1")
	if err != nil || !ok || len(snapshot) == 0 {
		t.Fatalf("summary snapshot not persisted: ok=%v err=%v", ok, err)
	}

	save("summary-second")
	// A second Server over the same store simulates a fresh process: its
	// in-memory cache is empty, so the first answer must come from the snapshot
	// written above (a recompute would report two posts).
	restarted := api.NewServer(env.app, slog.New(slog.NewTextHandler(io.Discard, nil)))
	restartedHTTP := httptest.NewServer(restarted.Router())
	t.Cleanup(restartedHTTP.Close)

	fetch := func(path string) map[string]any {
		t.Helper()
		response, err := http.Get(restartedHTTP.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, _ := io.ReadAll(response.Body)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, response.StatusCode, raw)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	hydrated := fetch("/api/sehuatang/summary")
	stats, _ = hydrated["stats"].(map[string]any)
	if stats["posts"] != float64(1) {
		t.Fatalf("restarted server did not serve the persisted snapshot: %#v", hydrated["stats"])
	}

	// An explicit refresh recomputes synchronously and repersists.
	fresh := fetch("/api/sehuatang/summary?refresh=1")
	stats, _ = fresh["stats"].(map[string]any)
	if stats["posts"] != float64(2) {
		t.Fatalf("refresh summary = %#v", fresh["stats"])
	}
	snapshot, _, ok, err = env.app.Store.LoadCollectionSummaryCache(ctx, "pool_summary_v1")
	if err != nil || !ok || snapshotPosts(snapshot) != 2 {
		t.Fatalf("refreshed snapshot = %s ok=%v err=%v", snapshot, ok, err)
	}
}

// snapshotPosts reads the posts count out of a stored summary snapshot. jsonb
// normalizes key order and spacing, so callers must decode rather than compare
// raw bytes.
func snapshotPosts(payload []byte) float64 {
	var decoded struct {
		Stats struct {
			Posts float64 `json:"posts"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return -1
	}
	return decoded.Stats.Posts
}

func TestCollectionSummaryStaleWhileRevalidate(t *testing.T) {
	env := newEnvironment(t, nil)
	ctx := context.Background()
	post := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "swr-first", Title: "swr first",
		URL: "https://fixture.invalid/swr-first",
	}
	if err := env.app.Store.SaveContentBundle(ctx, &post, nil); err != nil {
		t.Fatal(err)
	}
	status, body, _ := env.request(t, http.MethodGet, "/api/sehuatang/summary", nil, "")
	stats, _ := body["stats"].(map[string]any)
	if status != http.StatusOK || stats["posts"] != float64(1) {
		t.Fatalf("initial summary status=%d body=%#v", status, body)
	}
	second := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "swr-second", Title: "swr second",
		URL: "https://fixture.invalid/swr-second",
	}
	if err := env.app.Store.SaveContentBundle(ctx, &second, nil); err != nil {
		t.Fatal(err)
	}
	// A write bumped the version: the next read answers with the stale value
	// immediately and schedules a debounced background rebuild.
	status, body, _ = env.request(t, http.MethodGet, "/api/sehuatang/summary", nil, "")
	stats, _ = body["stats"].(map[string]any)
	if status != http.StatusOK || stats["posts"] != float64(1) {
		t.Fatalf("stale-while-revalidate summary status=%d body=%#v", status, body)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		snapshot, _, ok, err := env.app.Store.LoadCollectionSummaryCache(ctx, "pool_summary_v1")
		if err == nil && ok && snapshotPosts(snapshot) == 2 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	_, body, _ = env.request(t, http.MethodGet, "/api/sehuatang/summary", nil, "")
	stats, _ = body["stats"].(map[string]any)
	if stats["posts"] != float64(2) {
		t.Fatalf("background refresh did not update the summary: %#v", body["stats"])
	}
}
