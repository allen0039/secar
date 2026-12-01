package dryrun

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"mgb-light/internal/delivery"
	"mgb-light/internal/discovery/sehuatang"
	"mgb-light/internal/domain"
	"mgb-light/internal/store/storetest"
)

func TestSehuatang4KTorrentRoutesToQbittorrent(t *testing.T) {
	fixturePath := "../../testdata/sehuatang/manifest.json"
	fixture, err := sehuatang.LoadFixture(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	result, err := sehuatang.NewFromFixture(fixture).SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var post sehuatang.ParsedPost
	for _, candidate := range result.Posts {
		if candidate.Post.ExternalID == "100003" {
			post = candidate
			break
		}
	}
	if post.Post.ExternalID != "100003" || len(post.Resources) != 1 {
		t.Fatalf("4K torrent post = %#v", post)
	}
	resource := post.Resources[0]
	if resource.AssetType != "torrent_file" || resource.Payload == nil ||
		resource.Attachment != "EBWH-362-fixture.torrent" {
		t.Fatalf("4K torrent resource = %#v", resource)
	}
	target, err := delivery.RouteForSource("sehuatang", "torrent_file")
	if err != nil || target != delivery.TargetQBittorrent {
		t.Fatalf("sehuatang 4K torrent route = %q err=%v", target, err)
	}
	if post.Post.Title != "EBWH-362 合成种子样本" {
		t.Fatalf("4K torrent post = %#v", post)
	}
}

func TestSehuatang4KMagnetDryRunPlansQbittorrent(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{
		NormalizedCode: "EBWH-362",
		Title:          "sehuatang 4K original title",
		ReleaseDate:    "2026-01-01",
	}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + strings.Repeat("0", 40),
		Infohash: strings.Repeat("0", 40), Name: "[EBWH-362] sehuatang 4K original magnet",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	before, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{Store: st, AutoThreshold: 95, SaveRoot: "/downloads"}
	plan, err := service.Plan(ctx, movie, []domain.Resource{resource})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Candidates) != 1 {
		t.Fatalf("candidates = %#v", plan.Candidates)
	}
	candidate := plan.Candidates[0]
	if candidate.Target != delivery.TargetQBittorrent ||
		candidate.SavePath != "/downloads/sehuatang/2026/EBWH-362" ||
		!candidate.Capability.Supported || candidate.WouldDuplicate {
		t.Fatalf("4K magnet candidate = %#v", candidate)
	}
	if plan.WouldCreateJobs != 1 {
		t.Fatalf("WouldCreateJobs = %d", plan.WouldCreateJobs)
	}
	after, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.TableCounts, after.TableCounts) {
		t.Fatalf("dry-run changed table counts")
	}
}

func TestFourKLabelDoesNotCreateSpecialRouting(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	if err := st.EnsureSource(ctx, "agaghhh", "content", "agaghhh", ""); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "SNOS-482", Title: "1080 4K-labelled resource", ReleaseDate: "2026-11-01"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resources := []domain.Resource{
		{
			SourceID: "agaghhh", MovieID: movie.ID, AssetType: "magnet",
			URI:      "magnet:?xt=urn:btih:" + strings.Repeat("4", 40),
			Infohash: strings.Repeat("4", 40), Name: "[4K] SNOS-482 BT magnet",
		},
		{
			SourceID: "agaghhh", MovieID: movie.ID, AssetType: "ed2k",
			URI:      "ed2k://|file|4K-sample.bin|1024|" + strings.Repeat("4", 32) + "|/",
			ED2KHash: strings.Repeat("4", 32), Name: "[4K] SNOS-482 pseudo ED2K",
		},
	}
	plan, err := (&Service{Store: st, AutoThreshold: 95}).Plan(ctx, movie, resources)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Candidates) != 2 {
		t.Fatalf("candidates = %#v", plan.Candidates)
	}
	byType := map[string]domain.DryRunCandidate{}
	for _, candidate := range plan.Candidates {
		byType[candidate.AssetType] = candidate
	}
	magnet := byType["magnet"]
	if magnet.Target != delivery.TargetCloudDrive2 || magnet.SavePath != "/AV/2026/SNOS-482" {
		t.Fatalf("4K-labelled BT magnet got special routing: %#v", magnet)
	}
	ed2k := byType["ed2k"]
	if ed2k.Target != delivery.TargetCloudDrive2 || ed2k.SavePath != "/AV/2026/SNOS-482" ||
		!ed2k.Capability.Supported {
		t.Fatalf("ED2K routing = %#v", ed2k)
	}
	if plan.WouldCreateJobs != 2 {
		t.Fatalf("WouldCreateJobs = %d", plan.WouldCreateJobs)
	}
}
