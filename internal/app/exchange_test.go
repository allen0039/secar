package app

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"testing"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/exchange"
	"mgb-light/internal/store/storetest"
)

func TestExchangeZIPRoundTripWithNonSeedSourcesAndAttachment(t *testing.T) {
	ctx := context.Background()
	source, _ := storetest.New(t)
	if err := source.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	for _, sourceID := range []string{"momo", "exchange"} {
		if err := source.EnsureSource(ctx, sourceID, "import", sourceID, ""); err != nil {
			t.Fatal(err)
		}
	}
	movie := domain.Movie{NormalizedCode: "XCHG-001", Title: "exchange round trip"}
	if err := source.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	payload := &domain.TorrentPayload{
		FileName: "XCHG-001.torrent", MIMEType: "application/x-bittorrent",
		Size: 8, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Data: []byte("d4:infod4:name4:teste"),
	}
	resources := []domain.Resource{
		{
			SourceID: "momo", MovieID: movie.ID, AssetType: "magnet",
			URI:      "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
			Infohash: "0123456789ABCDEF0123456789ABCDEF01234567",
			Name:     "momo magnet", Payload: payload,
		},
		{
			SourceID: "exchange", MovieID: movie.ID, AssetType: "ed2k",
			URI:      "ed2k://|file|XCHG-001.mp4|8|00112233445566778899AABBCCDDEEFF|/",
			ED2KHash: "00112233445566778899aabbccddeeff",
			Name:     "exchange ed2k",
		},
	}
	for index := range resources {
		if err := source.UpsertResource(ctx, &resources[index]); err != nil {
			t.Fatal(err)
		}
	}

	exporting := &App{
		Config: config.Defaults(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: source,
	}
	bundle, err := exporting.ExportExchange(ctx, movie.ID, "", 100, true)
	if err != nil {
		t.Fatal(err)
	}
	attachments, err := exchange.AttachmentsFromBundle(bundle)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := exchange.EncodeArchive(&archive, bundle, attachments); err != nil {
		t.Fatal(err)
	}
	reader := bytes.NewReader(archive.Bytes())
	parsed, err := exchange.ReadArchive(reader, int64(reader.Len()))
	if err != nil {
		t.Fatalf("export produced a ZIP that cannot be read back: %v", err)
	}
	if err := exchange.MergeAttachments(parsed.Bundle, parsed.Attachments); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Attachments) != 1 {
		t.Fatalf("attachments = %d", len(parsed.Attachments))
	}

	target, _ := storetest.New(t)
	importing := &App{
		Config: config.Defaults(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: target,
	}
	stats, err := importing.ImportExchange(ctx, parsed.Bundle, domain.ExchangeImportOptions{BatchSize: 50, ImportPosts: true})
	if err != nil {
		t.Fatalf("import failed (missing source FK?): %v", err)
	}
	if stats.MoviesCreated != 1 || stats.ResourcesCreated != 2 || stats.Attachments != 1 {
		t.Fatalf("stats = %#v", stats)
	}
	imported, err := target.MovieByCode(ctx, "XCHG-001")
	if err != nil {
		t.Fatal(err)
	}
	importedResources, err := target.ResourcesForMovie(ctx, imported.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(importedResources) != 2 {
		t.Fatalf("imported resources = %#v", importedResources)
	}
	var restored *domain.TorrentPayload
	for index := range importedResources {
		if importedResources[index].SourceID != "momo" {
			continue
		}
		restored, err = target.LoadResourcePayload(ctx, importedResources[index].ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	if restored == nil || !bytes.Equal(restored.Data, payload.Data) {
		t.Fatalf("attachment payload not restored: %#v", restored)
	}
}

func TestExchangeSourceExportRoundTripPreservesPostsWithoutResources(t *testing.T) {
	ctx := context.Background()
	source, _ := storetest.New(t)
	if err := source.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	resourcePost := domain.ContentPost{
		SourceID: "agaghhh", ExternalID: "momo:resource-post", ForumID: "5206",
		Title: "unmatched resource post", URL: "https://1080xin.invalid/resources/one",
		Images: []string{"https://images.invalid/one.jpg"},
		Metadata: map[string]any{
			"forum_name": "有码HD",
			"images":     []string{"https://images.invalid/one.jpg"},
		},
	}
	resource := domain.Resource{
		SourceID: "agaghhh", AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Infohash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Name:     "unmatched resource",
	}
	if err := source.SaveContentBundle(ctx, &resourcePost, []domain.Resource{resource}); err != nil {
		t.Fatal(err)
	}
	imageOnlyPost := domain.ContentPost{
		SourceID: "agaghhh", ExternalID: "momo:image-only", ForumID: "5206",
		Title: "image-only post", URL: "https://1080xin.invalid/resources/two",
		Images: []string{"https://images.invalid/two.jpg"},
		Metadata: map[string]any{
			"forum_name": "有码HD",
			"forum_kind": "media",
		},
	}
	if err := source.SaveContentBundle(ctx, &imageOnlyPost, nil); err != nil {
		t.Fatal(err)
	}

	exporting := &App{
		Config: config.Defaults(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: source,
	}
	bundle, err := exporting.ExportExchange(ctx, "", "agaghhh", 100, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Posts) != 2 || len(bundle.Resources) != 1 {
		t.Fatalf("source export posts=%d resources=%d", len(bundle.Posts), len(bundle.Resources))
	}
	if bundle.Resources[0].MovieID != "" {
		t.Fatalf("unmatched resource gained a movie: %#v", bundle.Resources[0])
	}
	if len(bundle.Posts[0].Images) == 0 || bundle.Posts[0].Metadata["forum_name"] != "有码HD" {
		t.Fatalf("post media was not exported: %#v", bundle.Posts[0])
	}

	target, _ := storetest.New(t)
	importing := &App{
		Config: config.Defaults(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: target,
	}
	stats, err := importing.ImportExchange(ctx, bundle, domain.ExchangeImportOptions{BatchSize: 50, ImportPosts: true})
	if err != nil {
		t.Fatal(err)
	}
	if stats.PostsCreated != 2 || stats.ResourcesCreated != 1 {
		t.Fatalf("round-trip stats = %#v", stats)
	}
	restored, err := target.ContentPostByExternalID(ctx, "agaghhh", "momo:image-only")
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Images) != 1 || restored.Images[0] != "https://images.invalid/two.jpg" {
		t.Fatalf("restored images = %#v", restored.Images)
	}
	if restored.Metadata["forum_name"] != "有码HD" {
		t.Fatalf("restored metadata = %#v", restored.Metadata)
	}
	jobs, err := target.ListImportJobs(ctx, 10)
	if err != nil || len(jobs) != 1 || jobs[0].Kind != "exchange" || jobs[0].Status != "completed" || !jobs[0].TracksPoolData {
		t.Fatalf("exchange jobs = %#v, error = %v", jobs, err)
	}
	removed, err := target.CleanResourcePool(ctx, []string{"agaghhh"}, jobs[0].ID)
	if err != nil || removed.PostsDeleted != 2 || removed.ResourcesDeleted != 1 {
		t.Fatalf("exchange cleanup = %#v, error = %v", removed, err)
	}
}
