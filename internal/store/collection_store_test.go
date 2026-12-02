package store

import (
	"context"
	"testing"

	"mgb-light/internal/domain"
)

func TestRecentContentPostsResourcesAndCollectionStats(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "COL-001", Title: "collection fixture"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	post := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "collection-post", ForumID: "37",
		Title: "COL-001 collection fixture", URL: "https://sehuatang.invalid/thread-1-1-1.html",
		PublishedAt: "2026-01-02 03:04:05", BodyText: "fixture body",
		Images: []string{"https://sehuatang.invalid/attachments/cover.jpg"},
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		Infohash: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		Name:     "COL-001", SizeBytes: 2048,
	}
	if err := st.SaveContentBundle(ctx, &post, []domain.Resource{resource}); err != nil {
		t.Fatal(err)
	}

	posts, err := st.RecentContentPosts(ctx, "sehuatang", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 || posts[0].ID != post.ID {
		t.Fatalf("recent posts = %#v", posts)
	}
	if len(posts[0].Images) != 1 || posts[0].Images[0] != post.Images[0] {
		t.Fatalf("post images = %#v", posts[0].Images)
	}
	allowed, err := st.SourceImageCaptured(ctx, "sehuatang", post.Images[0])
	if err != nil {
		t.Fatal(err)
	}
	if !allowed {
		t.Fatal("captured image was not accepted by the image proxy allowlist")
	}
	allowed, err = st.SourceImageCaptured(ctx, "sehuatang", "https://sehuatang.invalid/unknown.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if allowed {
		t.Fatal("uncaptured image was accepted by the image proxy allowlist")
	}

	resources, err := st.ResourcesForPost(ctx, post.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 1 || resources[0].AssetType != "magnet" || resources[0].MovieID != movie.ID {
		t.Fatalf("post resources = %#v", resources)
	}

	stats, err := st.CollectionStats(ctx, "sehuatang")
	if err != nil {
		t.Fatal(err)
	}
	if stats.Posts != 1 || stats.Resources != 1 || stats.Movies != 1 {
		t.Fatalf("collection stats = %#v", stats)
	}
	if stats.LastCapturedAt == nil {
		t.Fatal("collection stats did not expose the latest capture time")
	}
}
