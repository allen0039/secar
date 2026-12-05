package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mgb-light/internal/domain"
)

func TestResourcePayloadEncryptedAndCrossAssetIdentity(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	magnet := domain.Resource{
		SourceID: "sehuatang", AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Infohash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Name:     "fixture title",
	}
	if err := st.UpsertResource(ctx, &magnet); err != nil {
		t.Fatal(err)
	}
	payloadData := []byte("d4:infod4:name7:x.torrentee")
	torrent := domain.Resource{
		SourceID: "sehuatang", AssetType: "torrent_file",
		URI:         "forum.php?mod=attachment&aid=fixture",
		Infohash:    "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		TorrentSHA1: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Name:        "x.torrent",
		Attachment:  "x.torrent",
		Payload: &domain.TorrentPayload{
			FileName: "x.torrent", Data: payloadData,
		},
	}
	if err := st.UpsertResource(ctx, &torrent); err != nil {
		t.Fatal(err)
	}
	if torrent.ID != magnet.ID {
		t.Fatalf("same infohash produced two resources: %q vs %q", magnet.ID, torrent.ID)
	}
	var count int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM resources WHERE lower(btrim(infohash)) = $1`,
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("resource count = %d", count)
	}
	var raw []byte
	if err := st.DB().QueryRowContext(ctx,
		`SELECT payload_encrypted FROM resource_payloads WHERE resource_id = $1`,
		magnet.ID,
	).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, payloadData) {
		t.Fatal("torrent payload plaintext was stored")
	}
	loaded, err := st.LoadResourcePayload(ctx, magnet.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(loaded.Data, payloadData) || loaded.FileName != "x.torrent" {
		t.Fatalf("payload round trip mismatch: %#v", loaded)
	}
	var encryptedURI []byte
	if err := st.DB().QueryRowContext(ctx,
		`SELECT uri_encrypted FROM resources WHERE id = $1`, magnet.ID,
	).Scan(&encryptedURI); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encryptedURI, []byte("magnet:")) {
		t.Fatal("resource URI plaintext was stored")
	}
}

func TestResourceSharedAcrossPostsKeepsSingleCanonicalRecord(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	firstPost := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "fixture-post-1", Title: "first fixture post",
		URL: "https://sehuatang.invalid/thread-1-1-1.html", ContentHash: "first",
	}
	firstResource := domain.Resource{
		SourceID: "sehuatang", AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:7777777777777777777777777777777777777777&dn=first",
		Infohash: "7777777777777777777777777777777777777777", Name: "fixture resource",
	}
	firstResources := []domain.Resource{firstResource}
	if err := st.SaveContentBundle(ctx, &firstPost, firstResources); err != nil {
		t.Fatal(err)
	}
	firstResource = firstResources[0]
	firstURI, err := st.ResourceURI(ctx, firstResource.ID)
	if err != nil {
		t.Fatal(err)
	}
	var firstURIHash string
	if err := st.DB().QueryRowContext(ctx,
		`SELECT uri_hash FROM resources WHERE id = $1`, firstResource.ID,
	).Scan(&firstURIHash); err != nil {
		t.Fatal(err)
	}

	secondPost := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "fixture-post-2", Title: "second fixture post",
		URL: "https://sehuatang.invalid/thread-2-1-1.html", ContentHash: "second",
	}
	secondResource := domain.Resource{
		SourceID: "sehuatang", AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:7777777777777777777777777777777777777777&dn=second",
		Infohash: "7777777777777777777777777777777777777777", Name: "fixture resource",
	}
	if err := st.SaveContentBundle(ctx, &secondPost, []domain.Resource{secondResource}); err != nil {
		t.Fatal(err)
	}

	var resources, links int
	if err := st.DB().QueryRowContext(ctx, `SELECT count(*) FROM resources`).Scan(&resources); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRowContext(ctx, `SELECT count(*) FROM resource_posts`).Scan(&links); err != nil {
		t.Fatal(err)
	}
	if resources != 1 || links != 2 {
		t.Fatalf("resources=%d resource_post_links=%d", resources, links)
	}
	var canonicalPostID string
	if err := st.DB().QueryRowContext(ctx, `SELECT coalesce(post_id, '') FROM resources`).Scan(&canonicalPostID); err != nil {
		t.Fatal(err)
	}
	if canonicalPostID != firstPost.ID {
		t.Fatalf("canonical post changed: got %q want %q", canonicalPostID, firstPost.ID)
	}
	canonicalURI, err := st.ResourceURI(ctx, firstResource.ID)
	if err != nil {
		t.Fatal(err)
	}
	if canonicalURI != firstURI {
		t.Fatal("canonical resource URI changed after a second post")
	}
	var canonicalURIHash string
	if err := st.DB().QueryRowContext(ctx,
		`SELECT uri_hash FROM resources WHERE id = $1`, firstResource.ID,
	).Scan(&canonicalURIHash); err != nil {
		t.Fatal(err)
	}
	if canonicalURIHash != firstURIHash {
		t.Fatal("canonical resource URI hash changed after a second post")
	}
}

func TestSaveContentBundleRollback(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	post := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "fixture-rollback",
		Title: "EBWH-361 rollback fixture", URL: "https://sehuatang.invalid/thread-1-1-1.html",
		BodyText: "fixture body", ContentHash: "fixture-hash",
	}
	resources := []domain.Resource{
		{
			SourceID: "sehuatang", AssetType: "magnet", Name: "fixture valid",
			URI:      "magnet:?xt=urn:btih:cccccccccccccccccccccccccccccccccccccccc",
			Infohash: "cccccccccccccccccccccccccccccccccccccccc",
		},
		{
			SourceID: "sehuatang", AssetType: "torrent_file", Name: "large.torrent",
			URI:         "forum.php?mod=attachment&aid=large",
			TorrentSHA1: "dddddddddddddddddddddddddddddddddddddddd",
			Payload: &domain.TorrentPayload{
				FileName: "large.torrent",
				Data:     make([]byte, MaxTorrentPayloadBytes+1),
			},
		},
	}
	if err := st.SaveContentBundle(ctx, &post, resources); err == nil {
		t.Fatal("expected oversized payload failure")
	}
	for _, table := range []string{"content_posts", "resources", "resource_posts", "resource_payloads"} {
		var count int
		if err := st.DB().QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s retained %d rollback row(s)", table, count)
		}
	}
}

func TestContentPostWarningsAndStableID(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	post := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "100001", Title: "fixture",
		URL: "https://sehuatang.invalid/thread-100001-1-1.html", ContentHash: "hash-one",
		ParseWarnings: []string{"missing_author", "ambiguous_codes"},
	}
	if err := st.UpsertContentPostRecord(ctx, &post); err != nil {
		t.Fatal(err)
	}
	firstID := post.ID
	post.Title = "fixture updated"
	post.ParseWarnings = []string{"missing_author"}
	if err := st.UpsertContentPostRecord(ctx, &post); err != nil {
		t.Fatal(err)
	}
	if post.ID != firstID {
		t.Fatalf("post id changed: %q vs %q", firstID, post.ID)
	}
	loaded, err := st.ContentPostByExternalID(ctx, "sehuatang", "100001")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Title != "fixture updated" || len(loaded.ParseWarnings) != 1 {
		t.Fatalf("loaded post = %#v", loaded)
	}
}

func TestConcurrentCreateOrGetDeliveryJob(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movie, resource := deliveryFixture(t, st)
	const workers = 16
	var created atomic.Int64
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			job, wasCreated, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
				ID: fmt.Sprintf("concurrent-%d", index), MovieID: movie.ID,
				ResourceID: resource.ID, TargetID: "qb", SavePath: "/downloads/fixture",
				DeliveryKey: "  QB:fixture:key  ", State: domain.DeliveryPending,
			})
			if err != nil {
				errs <- err
				return
			}
			if wasCreated {
				created.Add(1)
			}
			if job.DeliveryKey != "qb:fixture:key" {
				errs <- fmt.Errorf("normalized job key = %q", job.DeliveryKey)
			}
		}(index)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if created.Load() != 1 {
		t.Fatalf("created jobs = %d", created.Load())
	}
	var count int
	if err := st.DB().QueryRowContext(ctx, `SELECT count(*) FROM delivery_jobs`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("delivery job count = %d", count)
	}
}

func TestDeliveryStateMachineAndAttemptLimit(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movie, resource := deliveryFixture(t, st)
	job, _, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qb",
		SavePath: "/downloads/fixture", DeliveryKey: "qb:magnet:fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryCompleted, ""); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expected invalid transition, got %v", err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, "fixturehash"); err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryDownloading, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryCompleted, ""); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 3; index++ {
		if _, err := st.AppendDeliveryAttempt(ctx, job.ID, "failed", "timeout", "safe timeout", time.Time{}, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.AppendDeliveryAttempt(ctx, job.ID, "failed", "timeout", "safe timeout", time.Time{}, time.Time{}); !errors.Is(err, ErrAttemptLimit) {
		t.Fatalf("expected attempt limit, got %v", err)
	}
	if _, err := st.AppendDeliveryAttempt(ctx, job.ID, "failed", "network", "magnet:?xt=fixture", time.Time{}, time.Time{}); !errors.Is(err, ErrAttemptLimit) {
		t.Fatalf("expected limit before sanitization assertion, got %v", err)
	}
}

func deliveryFixture(t *testing.T, st *Store) (domain.Movie, domain.Resource) {
	t.Helper()
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryTarget(ctx, "qb", "qbittorrent", "qB", true); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "EBWH-361", Title: "fixture movie"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		Infohash: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		Name:     "EBWH-361 fixture",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	return movie, resource
}

func TestDegradedPostDoesNotOverwriteParsedBody(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	full := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "fixture-preserve-1",
		ForumID: "103", Title: "parsed title", URL: "https://sehuatang.invalid/thread-preserve-1.html",
		BodyText: "full parsed body with links and magnet details", ContentHash: "parsed-hash",
		Metadata: map[string]any{"forum_group": "hd", "parsed": true},
	}
	if err := st.SaveContentBundle(ctx, &full, nil); err != nil {
		t.Fatal(err)
	}
	degraded := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "fixture-preserve-1",
		ForumID: "103", Title: "parsed title", URL: "https://sehuatang.invalid/thread-preserve-1.html",
		BodyText: "", ParseWarnings: []string{"thread_unavailable"},
		Metadata: map[string]any{"forum_group": "hd"},
	}
	if _, err := st.SaveContentBundleWithResult(ctx, &degraded, nil); err != nil {
		t.Fatal(err)
	}
	stored, err := st.ContentPostByExternalID(ctx, "sehuatang", "fixture-preserve-1")
	if err != nil {
		t.Fatal(err)
	}
	if stored.BodyText != full.BodyText || stored.ContentHash != "parsed-hash" || stored.Title != full.Title {
		t.Fatalf("degraded placeholder overwrote parsed content: %#v", stored)
	}
	if parsed, _ := stored.Metadata["parsed"].(bool); !parsed {
		t.Fatalf("degraded placeholder dropped parsed metadata: %#v", stored.Metadata)
	}
	for _, warning := range stored.ParseWarnings {
		if warning == "thread_unavailable" {
			t.Fatalf("degraded warning replaced the parsed state: %#v", stored.ParseWarnings)
		}
	}

	// A later successful parse with a new body must still update the row.
	reparsed := domain.ContentPost{
		SourceID: "sehuatang", ExternalID: "fixture-preserve-1",
		ForumID: "103", Title: "parsed title", URL: "https://sehuatang.invalid/thread-preserve-1.html",
		BodyText: "refreshed body", ContentHash: "refreshed-hash",
		Metadata: map[string]any{"forum_group": "hd", "parsed": true},
	}
	if _, err := st.SaveContentBundleWithResult(ctx, &reparsed, nil); err != nil {
		t.Fatal(err)
	}
	stored, err = st.ContentPostByExternalID(ctx, "sehuatang", "fixture-preserve-1")
	if err != nil {
		t.Fatal(err)
	}
	if stored.BodyText != "refreshed body" || stored.ContentHash != "refreshed-hash" {
		t.Fatalf("successful reparse did not update the row: %#v", stored)
	}
}
