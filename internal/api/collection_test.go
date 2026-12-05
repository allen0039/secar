package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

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
