package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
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
			if item["movie_status"] != "incomplete" {
				t.Fatalf("matched movie status = %#v", item["movie_status"])
			}
			missing, _ := item["movie_missing_fields"].([]any)
			if len(missing) == 0 {
				t.Fatalf("matched movie missing fields = %#v", item["movie_missing_fields"])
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
		"/api/sehuatang/results?page=1&page_size=10&q=IMPT-001&type=magnet&status=incomplete", nil, "")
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
