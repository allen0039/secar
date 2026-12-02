package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

func TestSehuatangCollectionResults(t *testing.T) {
	env := newEnvironment(t, nil)
	manifest := filepath.Join("..", "..", "testdata", "sehuatang", "manifest.json")
	if _, err := env.app.SyncSehuatangPages(context.Background(), manifest, 1); err != nil {
		t.Fatal(err)
	}

	status, body, _ := env.request(t, http.MethodGet, "/api/sehuatang/results?limit=10", nil, "")
	if status != http.StatusOK {
		t.Fatalf("collection results status=%d body=%#v", status, body)
	}
	stats, _ := body["stats"].(map[string]any)
	if stats["posts"] != float64(3) || stats["resources"] != float64(3) || stats["movies"] != float64(3) {
		t.Fatalf("collection stats = %#v", stats)
	}
	items, _ := body["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("collection items = %#v", items)
	}

	var matched map[string]any
	for _, raw := range items {
		item := raw.(map[string]any)
		post, _ := item["post"].(map[string]any)
		movie, _ := item["movie"].(map[string]any)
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
}
