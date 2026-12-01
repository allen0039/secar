package dryrun

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
	"mgb-light/internal/store/storetest"
)

func TestAuditB2DryRunRoutingIsReadOnlyAndFailsClosed(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	for _, source := range []string{"agaghhh", "sehuatang", "unknown-b2"} {
		if err := st.EnsureSource(ctx, source, "content", source, ""); err != nil {
			t.Fatal(err)
		}
	}
	movie := domain.Movie{
		NormalizedCode: "EBWH-361",
		Title:          "audit acceptance title",
		ReleaseDate:    "2026-09-11",
	}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resources := []domain.Resource{
		{
			SourceID: "agaghhh", MovieID: movie.ID, AssetType: "magnet",
			URI:      "magnet:?xt=urn:btih:" + strings.Repeat("a", 40),
			Infohash: strings.Repeat("a", 40), Name: "[EBWH-361] audit acceptance title magnet",
		},
		{
			SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
			URI:      "magnet:?xt=urn:btih:" + strings.Repeat("b", 40),
			Infohash: strings.Repeat("b", 40), Name: "[EBWH-361] audit acceptance title magnet",
		},
		{
			SourceID: "agaghhh", MovieID: movie.ID, AssetType: "ed2k",
			URI:      "ed2k://|file|audit.bin|1024|" + strings.Repeat("c", 32) + "|/",
			ED2KHash: strings.Repeat("c", 32), Name: "[EBWH-361] audit acceptance title ED2K",
		},
		{
			SourceID: "agaghhh", MovieID: movie.ID, AssetType: "subtitle_file",
			URI: "https://inert.invalid/subtitle", URIHash: "subtitle-hash",
			Name: "[EBWH-361] audit acceptance title subtitle", Attachment: "audit.zip",
		},
		{
			SourceID: "agaghhh", MovieID: movie.ID, AssetType: "torrent_file",
			URI: "https://inert.invalid/torrent", TorrentSHA1: strings.Repeat("d", 40),
			Name: "[EBWH-361] audit acceptance title torrent",
		},
		{
			SourceID: "unknown-b2", MovieID: movie.ID, AssetType: "magnet",
			URI:      "magnet:?xt=urn:btih:" + strings.Repeat("e", 40),
			Infohash: strings.Repeat("e", 40), Name: "[EBWH-361] audit acceptance title unknown",
		},
	}
	for index := range resources {
		if err := st.UpsertResource(ctx, &resources[index]); err != nil {
			t.Fatal(err)
		}
	}

	before, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{Store: st, AutoThreshold: 95, SaveRoot: "/downloads", RemoteRoot: "/AV"}
	first, err := service.Plan(ctx, movie, resources)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Plan(ctx, movie, resources)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Candidates) != len(resources) {
		t.Fatalf("candidate count = %d, want %d: %#v", len(first.Candidates), len(resources), first.Candidates)
	}

	byKey := make(map[string]domain.DryRunCandidate, len(first.Candidates))
	for _, candidate := range first.Candidates {
		byKey[candidate.Source+"/"+candidate.AssetType] = candidate
	}

	agaghhhMagnet := byKey["agaghhh/magnet"]
	if agaghhhMagnet.Target != delivery.TargetCloudDrive2 ||
		agaghhhMagnet.SavePath != "/AV/2026/EBWH-361" ||
		!agaghhhMagnet.Capability.Supported || agaghhhMagnet.WouldDuplicate {
		t.Fatalf("agaghhh magnet candidate = %#v", agaghhhMagnet)
	}
	sehuatangMagnet := byKey["sehuatang/magnet"]
	if sehuatangMagnet.Target != delivery.TargetQBittorrent ||
		sehuatangMagnet.SavePath != "/downloads/sehuatang/2026/EBWH-361" ||
		!sehuatangMagnet.Capability.Supported {
		t.Fatalf("sehuatang magnet candidate = %#v", sehuatangMagnet)
	}
	agaghhhED2K := byKey["agaghhh/ed2k"]
	if agaghhhED2K.Target != delivery.TargetCloudDrive2 ||
		agaghhhED2K.SavePath != "/AV/2026/EBWH-361" ||
		!agaghhhED2K.Capability.Supported {
		t.Fatalf("agaghhh ED2K candidate = %#v", agaghhhED2K)
	}
	for _, key := range []string{
		"agaghhh/subtitle_file",
		"agaghhh/torrent_file",
		"unknown-b2/magnet",
	} {
		candidate := byKey[key]
		if candidate.Target != "" || candidate.SavePath != "" ||
			candidate.Capability.Supported || candidate.Capability.Reason == "" {
			t.Fatalf("%s candidate = %#v", key, candidate)
		}
	}
	if first.WouldCreateJobs != 3 {
		t.Fatalf("WouldCreateJobs = %d, want 3", first.WouldCreateJobs)
	}
	if !reflect.DeepEqual(first.Candidates, second.Candidates) ||
		first.WouldCreateJobs != second.WouldCreateJobs {
		t.Fatalf("repeat dry-run changed candidates")
	}
	after, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.TableCounts, after.TableCounts) {
		t.Fatalf("dry-run changed table counts: before=%v after=%v", before.TableCounts, after.TableCounts)
	}
	if after.TableCounts["delivery_jobs"] != 0 {
		t.Fatalf("dry-run created %d delivery jobs", after.TableCounts["delivery_jobs"])
	}

	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	serialized := string(encoded)
	for _, secret := range []string{
		resources[0].URI,
		resources[1].URI,
		resources[2].URI,
		resources[3].URI,
		resources[4].URI,
		resources[5].URI,
	} {
		if strings.Contains(serialized, secret) {
			t.Fatalf("dry-run JSON contains a complete resource URI")
		}
	}
}

func TestAuditB2DryRunRejectsInvalidRemoteRoot(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	if err := st.EnsureSource(ctx, "agaghhh", "content", "agaghhh", ""); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "EBWH-361", Title: "audit title", ReleaseDate: "2026-09-11"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + strings.Repeat("f", 40),
		Infohash: strings.Repeat("f", 40), Name: "[EBWH-361] audit title",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	if plan, err := (&Service{Store: st, RemoteRoot: "//AV"}).Plan(
		ctx, movie, []domain.Resource{resource},
	); err == nil {
		t.Fatalf("invalid remote root produced a plan: %#v", plan)
	}
}
