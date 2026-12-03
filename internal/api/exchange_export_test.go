package api_test

import (
	"context"
	"net/http"
	"testing"

	"mgb-light/internal/domain"
)

func TestExchangeSourceExportIncludesUnmatchedAndImageOnlyPosts(t *testing.T) {
	env := newEnvironment(t, nil)
	post := domain.ContentPost{
		SourceID: "agaghhh", ExternalID: "momo:source-export", ForumID: "5206",
		Title: "x1080 source export", URL: "https://1080xin.invalid/resources/source-export",
		Images: []string{"https://images.invalid/source-export.jpg"},
		Metadata: map[string]any{
			"forum_name": "有码HD",
		},
	}
	resource := domain.Resource{
		SourceID: "agaghhh", AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Infohash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Name:     "x1080 source export",
	}
	if err := env.app.Store.SaveContentBundle(context.Background(), &post, []domain.Resource{resource}); err != nil {
		t.Fatal(err)
	}
	imageOnly := domain.ContentPost{
		SourceID: "agaghhh", ExternalID: "momo:image-only-export", ForumID: "5206",
		Title: "x1080 image-only", URL: "https://1080xin.invalid/resources/image-only",
		Images: []string{"https://images.invalid/image-only.jpg"},
	}
	if err := env.app.Store.SaveContentBundle(context.Background(), &imageOnly, nil); err != nil {
		t.Fatal(err)
	}

	status, body, headers := env.request(t, http.MethodGet,
		"/api/exchange/export?source=x1080&format=json", nil, "")
	if status != http.StatusOK {
		t.Fatalf("source export status=%d body=%#v", status, body)
	}
	if got := headers.Get("Content-Disposition"); got != `attachment; filename="x1080-exchange.json"` {
		t.Fatalf("content disposition = %q", got)
	}
	posts, _ := body["posts"].([]any)
	resources, _ := body["resources"].([]any)
	if len(posts) != 2 || len(resources) != 1 {
		t.Fatalf("source export posts=%d resources=%d", len(posts), len(resources))
	}
	var imageCount int
	for _, raw := range posts {
		post := raw.(map[string]any)
		images, _ := post["images"].([]any)
		imageCount += len(images)
		if post["metadata"] == nil {
			t.Fatalf("post metadata was not exported: %#v", post)
		}
	}
	if imageCount != 2 {
		t.Fatalf("exported image count = %d", imageCount)
	}
	exportedResource := resources[0].(map[string]any)
	if exportedResource["movie_id"] != nil && exportedResource["movie_id"] != "" {
		t.Fatalf("unmatched resource exported with movie: %#v", exportedResource)
	}
}
