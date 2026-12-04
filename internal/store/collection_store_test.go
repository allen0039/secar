package store

import (
	"context"
	"testing"

	"mgb-light/internal/domain"
)

func TestResourcesForPostIncludesSharedWithoutDuplicates(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	first := domain.ContentPost{SourceID: "sehuatang", ExternalID: "first", Title: "first", URL: "https://fixture.invalid/first", BodyText: "original"}
	second := domain.ContentPost{SourceID: "agaghhh", ExternalID: "second", Title: "second", URL: "https://fixture.invalid/second"}
	shared := domain.Resource{AssetType: "magnet", URI: "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Infohash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	unique := domain.Resource{AssetType: "magnet", URI: "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Infohash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}
	if err := st.SaveContentBundle(ctx, &first, []domain.Resource{shared}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContentBundle(ctx, &second, []domain.Resource{shared, unique}); err != nil {
		t.Fatal(err)
	}
	firstResources, err := st.ResourcesForPost(ctx, first.ID)
	if err != nil || len(firstResources) != 1 {
		t.Fatalf("first resources = %#v, error = %v", firstResources, err)
	}
	secondResources, err := st.ResourcesForPost(ctx, second.ID)
	if err != nil || len(secondResources) != 2 {
		t.Fatalf("second resources = %#v, error = %v", secondResources, err)
	}
	matches := 0
	for _, resource := range secondResources {
		if resource.ID == firstResources[0].ID {
			matches++
		}
	}
	if matches != 1 {
		t.Fatalf("shared resource appeared %d times in %#v", matches, secondResources)
	}
	empty, err := st.ResourcesForPost(ctx, "missing-post")
	if err != nil || len(empty) != 0 {
		t.Fatalf("missing post resources = %#v, error = %v", empty, err)
	}
}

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
	importedPost := domain.ContentPost{
		SourceID: "agaghhh", ExternalID: "momo:1080-post", ForumID: "5206",
		Title: "1080 imported fixture", URL: "https://1080xin.invalid/resources/imported",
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
		Name:     "COL-001 imported", SizeBytes: 4096,
	}
	if err := st.SaveContentBundle(ctx, &importedPost, []domain.Resource{importedResource}); err != nil {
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
	if stats.ImagePosts != 1 {
		t.Fatalf("collection image posts = %#v", stats)
	}
	if stats.LastCapturedAt == nil {
		t.Fatal("collection stats did not expose the latest capture time")
	}

	posts, err = st.RecentContentPostsForSources(ctx, []string{"sehuatang", "agaghhh"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 2 {
		t.Fatalf("multi-source recent posts = %#v", posts)
	}
	stats, err = st.CollectionStatsForSources(ctx, []string{"sehuatang", "agaghhh"})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Posts != 2 || stats.Resources != 2 || stats.Movies != 1 {
		t.Fatalf("multi-source collection stats = %#v", stats)
	}
	if stats.ImagePosts != 2 {
		t.Fatalf("multi-source image posts = %#v", stats)
	}
	page, total, err := st.CollectionPosts(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang", "agaghhh"}, Page: 1, PageSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(page) != 1 {
		t.Fatalf("collection page total=%d posts=%#v", total, page)
	}
	page, total, err = st.CollectionPosts(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang", "agaghhh"}, SourceID: "agaghhh",
		ForumID: "5206", Search: "imported", ResourceType: "magnet", Status: "incomplete",
		Page: 1, PageSize: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(page) != 1 || page[0].ID != importedPost.ID {
		t.Fatalf("filtered collection total=%d posts=%#v", total, page)
	}
	page, total, err = st.CollectionPosts(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang", "agaghhh"}, Search: "x1080", Page: 1, PageSize: 10,
	})
	if err != nil || total != 1 || len(page) != 1 || page[0].ID != importedPost.ID {
		t.Fatalf("source alias search total=%d posts=%#v err=%v", total, page, err)
	}
	page, total, err = st.CollectionPosts(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang", "agaghhh"}, ResourceType: "none", Page: 1, PageSize: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 || len(page) != 0 {
		t.Fatalf("resource-less collection total=%d posts=%#v", total, page)
	}
	facets, err := st.CollectionForumFacets(ctx, []string{"sehuatang", "agaghhh"})
	if err != nil {
		t.Fatal(err)
	}
	if len(facets) != 2 {
		t.Fatalf("collection forum facets = %#v", facets)
	}
	owner, allowed, err := st.FindCollectionImage(ctx, []string{"sehuatang", "agaghhh"},
		importedPost.Images[0])
	if err != nil {
		t.Fatal(err)
	}
	if !allowed || owner.SourceID != "agaghhh" || owner.PostURL != importedPost.URL {
		t.Fatalf("imported image owner = %#v allowed=%v", owner, allowed)
	}
}
