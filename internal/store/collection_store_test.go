package store

import (
	"context"
	"strings"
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

func TestCollectionPostsPageLightweightHasMoreAndExactModes(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	for index, externalID := range []string{"light-1", "light-2", "light-3"} {
		post := domain.ContentPost{
			SourceID: "sehuatang", ExternalID: externalID, ForumID: "103",
			Title: externalID, URL: "https://fixture.invalid/" + externalID,
			BodyText: "fixture body",
		}
		resource := domain.Resource{
			AssetType: "magnet", URI: "magnet:?xt=urn:btih:" + strings.Repeat(string(rune('a'+index)), 40),
		}
		if _, err := st.SaveContentBundleWithResult(ctx, &post, []domain.Resource{resource}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := st.CollectionPostsPage(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang"}, Page: 1, PageSize: 2, SkipCount: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.Total != -1 || len(first.Posts) != 2 || !first.HasMore {
		t.Fatalf("lightweight first page = %#v", first)
	}
	last, err := st.CollectionPostsPage(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang"}, Page: 2, PageSize: 2, SkipCount: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if last.Total != -1 || len(last.Posts) != 1 || last.HasMore {
		t.Fatalf("lightweight last page = %#v", last)
	}
	exact, err := st.CollectionPostsPage(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang"}, Page: 1, PageSize: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if exact.Total != 3 || len(exact.Posts) != 2 || !exact.HasMore {
		t.Fatalf("exact page = %#v", exact)
	}

	// List queries only read an excerpt: the default keeps the historical
	// 1200-rune cap, lightweight trims to 280, and neither is the full body.
	longBody := strings.Repeat("正文摘要素材 ", 300) + "FULL-BODY-END"
	longPost := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "light-long", ForumID: "777",
		Title: "long body", URL: "https://fixture.invalid/light-long", BodyText: longBody,
	}
	if _, err := st.SaveContentBundleWithResult(ctx, &longPost, nil); err != nil {
		t.Fatal(err)
	}
	full, err := st.CollectionPostsPage(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang"}, ForumID: "777", Page: 1, PageSize: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Posts) != 1 {
		t.Fatalf("default page = %#v", full)
	}
	if body := full.Posts[0].BodyText; len([]rune(body)) > 1200 || strings.Contains(body, "FULL-BODY-END") {
		t.Fatalf("default list body = %d runes, want the 1200-rune legacy excerpt", len([]rune(body)))
	}
	light, err := st.CollectionPostsPage(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang"}, ForumID: "777", Page: 1, PageSize: 10, Lightweight: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(light.Posts) != 1 {
		t.Fatalf("lightweight page = %#v", light)
	}
	lightBody := light.Posts[0].BodyText
	if strings.Contains(lightBody, "FULL-BODY-END") || len([]rune(lightBody)) > 280 {
		t.Fatalf("lightweight body = %d runes, want a summary", len([]rune(lightBody)))
	}
}

func TestResourcesForPostsAndMoviesByIDsBatch(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "BATCH-001", Title: "batch fixture"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	first := domain.ContentPost{SourceID: "sehuatang", ExternalID: "batch-1", Title: "batch one"}
	second := domain.ContentPost{SourceID: "sehuatang", ExternalID: "batch-2", Title: "batch two"}
	shared := domain.Resource{
		AssetType: "magnet", MovieID: movie.ID,
		URI: "magnet:?xt=urn:btih:" + strings.Repeat("d", 40),
	}
	if _, err := st.SaveContentBundleWithResult(ctx, &first, []domain.Resource{shared}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveContentBundleWithResult(ctx, &second, []domain.Resource{shared}); err != nil {
		t.Fatal(err)
	}
	resources, err := st.ResourcesForPosts(ctx, []string{first.ID, second.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(resources[first.ID]) != 1 || len(resources[second.ID]) != 1 {
		t.Fatalf("batched resources = %#v", resources)
	}
	if resources[first.ID][0].ID != resources[second.ID][0].ID {
		t.Fatal("shared resource was not de-duplicated per post")
	}
	movies, err := st.MoviesByIDs(ctx, []string{movie.ID, "missing-movie"})
	if err != nil {
		t.Fatal(err)
	}
	if movies[movie.ID] == nil || movies[movie.ID].NormalizedCode != "BATCH-001" {
		t.Fatalf("batched movies = %#v", movies)
	}
	if _, ok := movies["missing-movie"]; ok {
		t.Fatal("missing movie id was returned")
	}
}

func TestCollectionVersionAdvancesAfterBundleWrite(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	before := st.CollectionVersion()
	post := domain.ContentPost{SourceID: "sehuatang", ExternalID: "version-1", Title: "version"}
	if _, err := st.SaveContentBundleWithResult(ctx, &post, nil); err != nil {
		t.Fatal(err)
	}
	if after := st.CollectionVersion(); after <= before {
		t.Fatalf("collection version did not advance: %d -> %d", before, after)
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
		ForumID: "5206", Search: "imported", ResourceType: "magnet", Status: "matched",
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

func TestResourcesForPostsDoesNotReloadPostBody(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	post := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "no-body-batch", Title: "batch",
		URL: "https://fixture.invalid/no-body-batch", BodyText: "large original body",
	}
	resource := domain.Resource{
		AssetType: "magnet", URI: "magnet:?xt=urn:btih:cccccccccccccccccccccccccccccccccccccccc",
		Infohash: "cccccccccccccccccccccccccccccccccccccccc",
	}
	if err := st.SaveContentBundle(ctx, &post, []domain.Resource{resource}); err != nil {
		t.Fatal(err)
	}
	byPost, err := st.ResourcesForPosts(ctx, []string{post.ID})
	if err != nil {
		t.Fatal(err)
	}
	resources := byPost[post.ID]
	if len(resources) != 1 {
		t.Fatalf("batch resources = %#v", resources)
	}
	if resources[0].BodyText != "" {
		t.Fatal("batch resource read still loads the original post body")
	}
}
