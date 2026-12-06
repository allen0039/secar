package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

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

func TestCollectionPostsCursorPaginationMatchesOffsetOrder(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	const total = 9
	ids := make([]string, 0, total)
	for index := 0; index < total; index++ {
		post := domain.ContentPost{
			SourceID: "sehuatang", ExternalID: "cursor-" + strconv.Itoa(index),
			Title: "cursor", URL: "https://fixture.invalid/cursor-" + strconv.Itoa(index),
		}
		if err := st.SaveContentBundle(ctx, &post, nil); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, post.ID)
	}
	// Three groups of three identical fetched_at values exercise the id
	// tie-breaker that a row-value tuple comparison would get wrong.
	base := time.Now().UTC().Truncate(time.Second)
	for index, id := range ids {
		at := base.Add(-time.Duration(index/3) * time.Minute)
		if _, err := st.DB().ExecContext(ctx,
			`UPDATE content_posts SET fetched_at = $1 WHERE id = $2`, at, id); err != nil {
			t.Fatal(err)
		}
	}

	var offsetIDs []string
	for page := 1; ; page++ {
		data, err := st.CollectionPostsPage(ctx, CollectionPostQuery{
			SourceIDs: []string{"sehuatang"}, Page: page, PageSize: 2, SkipCount: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, post := range data.Posts {
			offsetIDs = append(offsetIDs, post.ID)
		}
		if !data.HasMore {
			break
		}
		if page > total {
			t.Fatal("offset pagination did not terminate")
		}
	}

	var cursorIDs []string
	query := CollectionPostQuery{SourceIDs: []string{"sehuatang"}, Page: 1, PageSize: 2, SkipCount: true}
	for step := 0; step <= total; step++ {
		data, err := st.CollectionPostsPage(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		for _, post := range data.Posts {
			cursorIDs = append(cursorIDs, post.ID)
		}
		if !data.HasMore {
			break
		}
		if data.NextCursorFetchedAt == nil || data.NextCursorID == "" {
			t.Fatalf("page at step %d did not publish a cursor: %#v", step, data)
		}
		query.Page++
		query.CursorFetchedAt = data.NextCursorFetchedAt
		query.CursorID = data.NextCursorID
	}
	if len(cursorIDs) != total {
		t.Fatalf("cursor pagination returned %d posts, want %d: %v", len(cursorIDs), total, cursorIDs)
	}
	seen := map[string]bool{}
	for _, id := range cursorIDs {
		if seen[id] {
			t.Fatalf("cursor pagination returned duplicate %s", id)
		}
		seen[id] = true
	}
	if !reflect.DeepEqual(cursorIDs, offsetIDs) {
		t.Fatalf("cursor order %v != offset order %v", cursorIDs, offsetIDs)
	}

	// Non-default sorts and exact-count callers keep OFFSET semantics.
	exact, err := st.CollectionPostsPage(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang"}, Page: 2, PageSize: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if exact.Total != total || len(exact.Posts) != 2 || !reflect.DeepEqual(exact.Posts[0].ID, offsetIDs[2]) {
		t.Fatalf("exact page 2 = %#v", exact)
	}
	at := exact.Posts[0].FetchedAt
	if _, err := st.CollectionPostsPage(ctx, CollectionPostQuery{
		SourceIDs: []string{"sehuatang"}, Page: 1, PageSize: 2, SkipCount: true,
		Sort: "title", CursorFetchedAt: &at, CursorID: exact.Posts[0].ID,
	}); err != nil {
		t.Fatalf("non-default sort with a cursor should fall back to offset: %v", err)
	}
}

func TestCollectionSearchMatchesIndexedFieldsOnly(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	post := domain.ContentPost{
		SourceID: "agaghhh", ExternalID: "search-fields", Title: "AlphaTitle",
		Author: "BetaAuthor", URL: "https://fixture.invalid/search-fields",
		BodyText: "UniqueBodyTerm should not be searchable",
		Metadata: map[string]any{
			"forum_name":  "GammaForum",
			"forum_type":  "DeltaType",
			"thread_type": "EpsilonThread",
		},
	}
	movie := domain.Movie{NormalizedCode: "SRCH-777", Title: "code search fixture"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:dddddddddddddddddddddddddddddddddddddddd",
		Infohash: "dddddddddddddddddddddddddddddddddddddddd",
	}
	if err := st.SaveContentBundle(ctx, &post, []domain.Resource{resource}); err != nil {
		t.Fatal(err)
	}
	matches := func(term string) int {
		t.Helper()
		data, err := st.CollectionPostsPage(ctx, CollectionPostQuery{
			SourceIDs: []string{"agaghhh"}, Search: term, Page: 1, PageSize: 10, SkipCount: true,
		})
		if err != nil {
			t.Fatalf("search %q: %v", term, err)
		}
		return len(data.Posts)
	}
	for _, term := range []string{
		"AlphaTitle", "BetaAuthor", "GammaForum", "DeltaType", "EpsilonThread", "x1080", "SRCH-777",
	} {
		if got := matches(term); got != 1 {
			t.Fatalf("search %q matched %d posts, want 1", term, got)
		}
	}
	if got := matches("UniqueBodyTerm"); got != 0 {
		t.Fatalf("body-only term matched %d posts, want 0", got)
	}
}

func TestCollectionPoolPerfIndexesApplied(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	rows, err := st.DB().QueryContext(ctx, `
		SELECT indexname, indexdef FROM pg_indexes
		WHERE schemaname = current_schema() AND tablename IN ('content_posts', 'import_items')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	defs := map[string]string{}
	for rows.Next() {
		var name, def string
		if err := rows.Scan(&name, &def); err != nil {
			t.Fatal(err)
		}
		defs[name] = def
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"content_posts_pool_fetched_idx",
		"content_posts_fetched_idx",
		"content_posts_forum_fetched_idx",
		"content_posts_pool_published_idx",
		"content_posts_pool_images_fetched_idx",
		"content_posts_search_trgm_idx",
		"import_items_no_usable_links_idx",
	} {
		if _, ok := defs[want]; !ok {
			t.Fatalf("index %s is missing; have %v", want, defs)
		}
	}
	if _, ok := defs["content_posts_published_idx"]; ok {
		t.Fatal("dead content_posts_published_idx still exists")
	}
	searchDef := defs["content_posts_search_trgm_idx"]
	if strings.Contains(searchDef, "body_text") {
		t.Fatalf("trigram index still includes body_text: %s", searchDef)
	}
	if !strings.Contains(searchDef, "x1080") {
		t.Fatalf("trigram index lost the source alias: %s", searchDef)
	}
	var cacheTables int
	if err := st.DB().QueryRowContext(ctx, `
		SELECT count(*) FROM pg_class
		WHERE relname = 'collection_summary_cache' AND relnamespace = current_schema()::regnamespace`).
		Scan(&cacheTables); err != nil {
		t.Fatal(err)
	}
	if cacheTables != 1 {
		t.Fatal("collection_summary_cache table is missing")
	}
}

func TestCollectionSummaryCacheRoundTripAndOverwrite(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, _, ok, err := st.LoadCollectionSummaryCache(ctx, "unit-summary"); err != nil || ok {
		t.Fatalf("missing snapshot = ok=%v err=%v", ok, err)
	}
	first := []byte(`{"stats":{"posts":1}}`)
	if err := st.SaveCollectionSummaryCache(ctx, "unit-summary", first); err != nil {
		t.Fatal(err)
	}
	payload, at, ok, err := st.LoadCollectionSummaryCache(ctx, "unit-summary")
	if err != nil || !ok || !sameJSON(payload, first) || at.IsZero() {
		t.Fatalf("snapshot round-trip = %q ok=%v at=%v err=%v", payload, ok, at, err)
	}
	second := []byte(`{"stats":{"posts":2}}`)
	if err := st.SaveCollectionSummaryCache(ctx, "unit-summary", second); err != nil {
		t.Fatal(err)
	}
	payload, _, ok, err = st.LoadCollectionSummaryCache(ctx, "unit-summary")
	if err != nil || !ok || !sameJSON(payload, second) {
		t.Fatalf("snapshot overwrite = %q ok=%v err=%v", payload, ok, err)
	}
}

// sameJSON compares two JSON documents semantically: jsonb normalizes key
// order and spacing, so the bytes stored by Postgres differ from the input.
func sameJSON(left, right []byte) bool {
	var leftValue, rightValue any
	if json.Unmarshal(left, &leftValue) != nil || json.Unmarshal(right, &rightValue) != nil {
		return false
	}
	return reflect.DeepEqual(leftValue, rightValue)
}

func TestCollectionStatsForSourcesPoolMembership(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movieA := domain.Movie{NormalizedCode: "STAT-001", Title: "stats a"}
	movieB := domain.Movie{NormalizedCode: "STAT-002", Title: "stats b"}
	for _, movie := range []*domain.Movie{&movieA, &movieB} {
		if err := st.UpsertMovie(ctx, movie); err != nil {
			t.Fatal(err)
		}
	}
	postA := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "stats-a", Title: "stats a",
		URL: "https://fixture.invalid/stats-a", Images: []string{"https://images.invalid/stats-a.jpg"},
	}
	resourceA := domain.Resource{
		SourceID: "sehuatang", MovieID: movieA.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + strings.Repeat("a", 40),
		Infohash: strings.Repeat("a", 40),
	}
	if err := st.SaveContentBundle(ctx, &postA, []domain.Resource{resourceA}); err != nil {
		t.Fatal(err)
	}
	postB := domain.ContentPost{
		SourceID: "agaghhh", ExternalID: "stats-b", Title: "stats b",
		URL: "https://fixture.invalid/stats-b",
	}
	resourceB := domain.Resource{
		SourceID: "agaghhh", AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + strings.Repeat("b", 40),
		Infohash: strings.Repeat("b", 40),
	}
	if err := st.SaveContentBundle(ctx, &postB, []domain.Resource{resourceB}); err != nil {
		t.Fatal(err)
	}
	// A resource owned by an out-of-pool post but shared into post A counts.
	owner := domain.ContentPost{
		SourceID: "avfan", ExternalID: "stats-owner", Title: "owner",
		URL: "https://fixture.invalid/stats-owner",
	}
	shared := domain.Resource{
		SourceID: "avfan", MovieID: movieB.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + strings.Repeat("c", 40),
		Infohash: strings.Repeat("c", 40),
	}
	if err := st.SaveContentBundle(ctx, &owner, []domain.Resource{shared}); err != nil {
		t.Fatal(err)
	}
	ownerResources, err := st.ResourcesForPost(ctx, owner.ID)
	if err != nil || len(ownerResources) != 1 {
		t.Fatalf("owner resources = %#v err=%v", ownerResources, err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO resource_posts(resource_id, post_id, created_at) VALUES($1, $2, now())`,
		ownerResources[0].ID, postA.ID); err != nil {
		t.Fatal(err)
	}
	// Orphan retained resource (post_id NULL, no link) must stay excluded.
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO resources(id, source_id, post_id, movie_id, asset_type, uri_encrypted, uri_hash, created_at)
		VALUES($1, 'sehuatang', NULL, NULL, 'magnet', $2, $3, now())`,
		"orphan-resource", []byte{0}, "orphan-uri-hash"); err != nil {
		t.Fatal(err)
	}

	all, err := st.CollectionStatsForSources(ctx, []string{"sehuatang", "agaghhh"})
	if err != nil {
		t.Fatal(err)
	}
	if all.Posts != 2 || all.ImagePosts != 1 || all.Resources != 3 || all.Movies != 2 {
		t.Fatalf("pool stats = %#v", all)
	}
	if all.LastCapturedAt == nil {
		t.Fatal("pool stats lost last_captured_at")
	}
	single, err := st.CollectionStatsForSources(ctx, []string{"sehuatang"})
	if err != nil {
		t.Fatal(err)
	}
	if single.Posts != 1 || single.Resources != 2 || single.Movies != 2 {
		t.Fatalf("single-source stats = %#v", single)
	}
	other, err := st.CollectionStatsForSources(ctx, []string{"agaghhh"})
	if err != nil {
		t.Fatal(err)
	}
	if other.Posts != 1 || other.Resources != 1 || other.Movies != 0 {
		t.Fatalf("second-source stats = %#v", other)
	}
}

// TestCollectionPoolQueriesUsePartialIndexes pins the exact SQL shape the
// console list sends: a parameterized pool predicate IN ($1, $2) whose bound
// values are the two pool sources. Postgres can only use a partial index when
// the query's WHERE clause implies the index predicate, so this guards both
// the query builder and the migration's partial predicates together.
func TestCollectionPoolQueriesUsePartialIndexes(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	// Seed enough rows for the planner to weigh index paths, with both pool
	// sources plus out-of-pool rows so the partial predicates demonstrably
	// narrow the indexes.
	for index := 0; index < 30; index++ {
		for _, sourceID := range []string{"sehuatang", "agaghhh", "avfan"} {
			post := domain.ContentPost{
				SourceID:    sourceID,
				ExternalID:  fmt.Sprintf("plan-%s-%02d", sourceID, index),
				Title:       fmt.Sprintf("plan %s %02d", sourceID, index),
				URL:         fmt.Sprintf("https://fixture.invalid/plan/%s/%02d", sourceID, index),
				PublishedAt: fmt.Sprintf("2025-02-%02dT00:00:00Z", index%28+1),
			}
			if index%2 == 0 {
				post.Images = []string{fmt.Sprintf("https://images.invalid/plan/%s/%02d.jpg", sourceID, index)}
			}
			if err := st.SaveContentBundle(ctx, &post, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := st.DB().ExecContext(ctx, `ANALYZE content_posts`); err != nil {
		t.Fatal(err)
	}
	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	const imagesPredicate = `(CASE WHEN jsonb_typeof(p.metadata_json->'images') = 'array'
		THEN jsonb_array_length(p.metadata_json->'images') > 0 ELSE false END)`
	for _, testCase := range []struct {
		name  string
		query string
		index string
	}{
		{
			name: "default order",
			query: `SELECT p.id FROM content_posts p
				WHERE p.source_id IN ($1, $2)
				ORDER BY p.fetched_at DESC, p.id LIMIT 20`,
			index: "content_posts_pool_fetched_idx",
		},
		{
			name: "image order",
			query: `SELECT p.id FROM content_posts p
				WHERE p.source_id IN ($1, $2) AND ` + imagesPredicate + `
				ORDER BY p.fetched_at DESC, p.id LIMIT 20`,
			index: "content_posts_pool_images_fetched_idx",
		},
		{
			name: "published order",
			query: `SELECT p.id FROM content_posts p
				WHERE p.source_id IN ($1, $2)
				ORDER BY nullif(btrim(p.published_at), '') DESC NULLS LAST, p.id LIMIT 20`,
			index: "content_posts_pool_published_idx",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var plan []byte
			if err := tx.QueryRowContext(ctx,
				"EXPLAIN (FORMAT JSON) "+testCase.query, "sehuatang", "agaghhh").Scan(&plan); err != nil {
				t.Fatalf("explain: %v", err)
			}
			if !strings.Contains(string(plan), testCase.index) {
				t.Fatalf("plan does not use %s:\n%s", testCase.index, plan)
			}
		})
	}
}
