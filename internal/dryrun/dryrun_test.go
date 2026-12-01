package dryrun

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
	"mgb-light/internal/store"
	"mgb-light/internal/store/storetest"
)

func setupDryRunStore(t *testing.T) (*store.Store, domain.Movie, domain.Resource) {
	t.Helper()
	st, _ := storetest.New(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{
		NormalizedCode: "EBWH-361",
		Title:          "acceptance title",
		ReleaseDate:    "2026-09-11",
	}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI: "magnet-demo-local", Infohash: "0123456789abcdef",
		Name: "[EBWH-361] acceptance title 1080p",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	return st, movie, resource
}

func TestDryRunIdempotentWithoutJobSideEffects(t *testing.T) {
	st, movie, resource := setupDryRunStore(t)
	ctx := context.Background()
	service := Service{Store: st, AutoThreshold: 95}
	before, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		plan, err := service.Plan(ctx, movie, []domain.Resource{resource})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Candidates) != 1 {
			t.Fatalf("candidates = %#v", plan.Candidates)
		}
		candidate := plan.Candidates[0]
		if candidate.Score != 100 || candidate.Target != "qbittorrent" ||
			candidate.SavePath != "/downloads/sehuatang/2026/EBWH-361" ||
			candidate.WouldDuplicate || plan.WouldCreateJobs != 1 {
			t.Fatalf("candidate = %#v jobs=%d", candidate, plan.WouldCreateJobs)
		}
	}
	stats, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.TableCounts, stats.TableCounts) {
		t.Fatalf("dry-run changed table counts: before=%#v after=%#v", before.TableCounts, stats.TableCounts)
	}
	if stats.TableCounts["delivery_jobs"] != 0 {
		t.Fatalf("dry-run created %d delivery jobs", stats.TableCounts["delivery_jobs"])
	}
}

func TestDryRunUsesConfiguredSaveRoot(t *testing.T) {
	st, movie, resource := setupDryRunStore(t)
	service := Service{Store: st, AutoThreshold: 95, SaveRoot: "/mnt/delivery"}
	plan, err := service.Plan(context.Background(), movie, []domain.Resource{resource})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Candidates) != 1 {
		t.Fatalf("candidates = %#v", plan.Candidates)
	}
	if plan.Candidates[0].SavePath != "/mnt/delivery/sehuatang/2026/EBWH-361" {
		t.Fatalf("save path = %q", plan.Candidates[0].SavePath)
	}
}

func TestWouldDuplicateUsesDeliveryKey(t *testing.T) {
	st, movie, resource := setupDryRunStore(t)
	ctx := context.Background()
	if err := st.InsertDeliveryTarget(ctx, "qb", "qbittorrent", "qB", true); err != nil {
		t.Fatal(err)
	}
	key := "qbittorrent:magnet:0123456789abcdef"
	if err := st.InsertDeliveryJob(ctx, "job", movie.ID, resource.ID, "qb", "/downloads/a", key, "queued"); err != nil {
		t.Fatal(err)
	}
	spaced := resource
	spaced.AssetType = " Magnet "
	spaced.Infohash = " 0123456789ABCDEF "
	plan, err := (&Service{Store: st}).Plan(ctx, movie, []domain.Resource{spaced})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Candidates) != 1 || !plan.Candidates[0].WouldDuplicate || plan.WouldCreateJobs != 0 {
		t.Fatalf("plan = %#v", plan)
	}
}

func TestPlanByCodeReturnsNotFoundWithoutFixtureFallback(t *testing.T) {
	st, _ := storetest.New(t)
	plan, err := (&Service{Store: st}).PlanByCode(context.Background(), "EBWH-361")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("PlanByCode error = %v, plan = %#v", err, plan)
	}
	if plan != nil {
		t.Fatalf("PlanByCode returned demo data for a missing code: %#v", plan)
	}
}

func TestPlansExcludeResourcesLinkedToAnotherMovie(t *testing.T) {
	st, _, _ := setupDryRunStore(t)
	ctx := context.Background()
	target := domain.Movie{
		NormalizedCode: "TARG-777",
		Title:          "target movie",
		ReleaseDate:    "2026-02-03",
	}
	other := domain.Movie{
		NormalizedCode: "OTHR-999",
		Title:          "other movie",
	}
	if err := st.UpsertMovie(ctx, &other); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMovie(ctx, &target); err != nil {
		t.Fatal(err)
	}
	crossMovieResource := domain.Resource{
		SourceID: "sehuatang", MovieID: other.ID, AssetType: "magnet",
		URI: "mgb-demo://cross-movie/TARG-777", Infohash: "abcdef0123456789",
		Name: "[TARG-777] resource attached to another movie",
	}
	if err := st.UpsertResource(ctx, &crossMovieResource); err != nil {
		t.Fatal(err)
	}

	service := &Service{Store: st, AutoThreshold: 95}
	planByCode, err := service.PlanByCode(ctx, target.NormalizedCode)
	if err != nil {
		t.Fatal(err)
	}
	if len(planByCode.Candidates) != 0 || planByCode.WouldCreateJobs != 0 {
		t.Fatalf("cross-movie resource entered PlanByCode: %#v", planByCode)
	}

	directPlan, err := service.Plan(ctx, target, []domain.Resource{crossMovieResource})
	if err != nil {
		t.Fatal(err)
	}
	if len(directPlan.Candidates) != 0 || directPlan.WouldCreateJobs != 0 {
		t.Fatalf("cross-movie resource entered Plan: %#v", directPlan)
	}
}

func TestED2KCandidateRoutesToCloudDrive2(t *testing.T) {
	st, movie, resource := setupDryRunStore(t)
	ctx := context.Background()
	ed2k := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|EBWH-361.mp4|1|ABCDEF0123456789ABCDEF0123456789|/",
		ED2KHash: "abcdef0123456789abcdef0123456789",
		Name:     "[EBWH-361] acceptance title 1080p ED2K",
	}
	if err := st.UpsertResource(ctx, &ed2k); err != nil {
		t.Fatal(err)
	}
	plan, err := (&Service{Store: st, AutoThreshold: 95}).Plan(ctx, movie, []domain.Resource{resource, ed2k})
	if err != nil {
		t.Fatal(err)
	}
	var ed2kCandidate *domain.DryRunCandidate
	for index := range plan.Candidates {
		if plan.Candidates[index].AssetType == "ed2k" {
			ed2kCandidate = &plan.Candidates[index]
		}
	}
	if ed2kCandidate == nil {
		t.Fatalf("ED2K candidate missing: %#v", plan.Candidates)
	}
	if !ed2kCandidate.Capability.Supported {
		t.Fatalf("ED2K capability = %#v", ed2kCandidate.Capability)
	}
	if ed2kCandidate.Target != delivery.TargetCloudDrive2 ||
		ed2kCandidate.SavePath != "/AV/2026/EBWH-361" || ed2kCandidate.WouldDuplicate {
		t.Fatalf("ED2K route metadata = %#v", ed2kCandidate)
	}
	if plan.WouldCreateJobs != 2 {
		t.Fatalf("would create jobs = %d, want magnet and ED2K jobs", plan.WouldCreateJobs)
	}
}

func TestDryRunRetainsUnsupportedUnknownSource(t *testing.T) {
	st, movie, _ := setupDryRunStore(t)
	ctx := context.Background()
	if err := st.EnsureSource(ctx, "agaghhz", "content", "agaghhz", ""); err != nil {
		t.Fatal(err)
	}
	resources := []domain.Resource{
		{
			SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
			URI: "magnet:?xt=urn:btih:" + strings.Repeat("1", 40), Infohash: strings.Repeat("1", 40),
			Name: "[EBWH-361] sehuatang magnet",
		},
		{
			SourceID: "agaghhz", MovieID: movie.ID, AssetType: "magnet",
			URI: "magnet:?xt=urn:btih:" + strings.Repeat("2", 40), Infohash: strings.Repeat("2", 40),
			Name: "[EBWH-361] agaghhz magnet",
		},
	}
	for index := range resources {
		if err := st.UpsertResource(ctx, &resources[index]); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := (&Service{Store: st, AutoThreshold: 95, SaveRoot: "/root"}).Plan(ctx, movie, resources)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{}
	for _, candidate := range plan.Candidates {
		paths[candidate.Source] = candidate.SavePath
	}
	if got := paths["sehuatang"]; got != "/root/sehuatang/2026/EBWH-361" {
		t.Fatalf("sehuatang save path = %q", got)
	}
	if got := paths["agaghhz"]; got != "" {
		t.Fatalf("unknown source save path = %q, want empty", got)
	}
	for _, candidate := range plan.Candidates {
		if candidate.Source != "agaghhz" {
			continue
		}
		if candidate.Target != "" || candidate.Capability.Supported ||
			candidate.Capability.Reason == "" || candidate.WouldDuplicate {
			t.Fatalf("unknown source candidate = %#v", candidate)
		}
	}
	if plan.WouldCreateJobs != 1 {
		t.Fatalf("would create jobs = %d, want only sehuatang", plan.WouldCreateJobs)
	}
}

func TestDryRunAGAGHHHMagnetUsesCD2RemotePath(t *testing.T) {
	st, movie, _ := setupDryRunStore(t)
	ctx := context.Background()
	if err := st.EnsureSource(ctx, "agaghhh", "content", "agaghhh", ""); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + strings.Repeat("a", 40),
		Infohash: strings.Repeat("a", 40),
		Name:     "[EBWH-361] agaghhh magnet",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	service := &Service{Store: st, AutoThreshold: 95, SaveRoot: "/downloads"}
	before, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.Plan(ctx, movie, []domain.Resource{resource})
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Plan(ctx, movie, []domain.Resource{resource})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Candidates) != 1 {
		t.Fatalf("candidates = %#v", first.Candidates)
	}
	candidate := first.Candidates[0]
	if candidate.Target != delivery.TargetCloudDrive2 ||
		candidate.SavePath != "/AV/2026/EBWH-361" ||
		!candidate.Capability.Supported || candidate.WouldDuplicate ||
		first.WouldCreateJobs != 1 {
		t.Fatalf("agaghhh candidate = %#v jobs=%d", candidate, first.WouldCreateJobs)
	}
	if !reflect.DeepEqual(first.Candidates, second.Candidates) ||
		first.WouldCreateJobs != second.WouldCreateJobs {
		t.Fatalf("repeat dry-run changed candidates: first=%#v second=%#v", first.Candidates, second.Candidates)
	}
	after, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.TableCounts, after.TableCounts) {
		t.Fatalf("agaghhh dry-run changed table counts: before=%#v after=%#v", before.TableCounts, after.TableCounts)
	}
}

func TestDryRunRetainsUnsupportedSubtitleTorrentAndUnknownSource(t *testing.T) {
	st, movie, _ := setupDryRunStore(t)
	ctx := context.Background()
	for _, source := range []string{"agaghhh", "unknown-source"} {
		if err := st.EnsureSource(ctx, source, "content", source, ""); err != nil {
			t.Fatal(err)
		}
	}
	resources := []domain.Resource{
		{
			SourceID: "agaghhh", MovieID: movie.ID, AssetType: "subtitle_file",
			URI: "https://agaghhh.invalid/resources/subtitle", URIHash: "subtitle-hash",
			Name: "[EBWH-361] subtitle archive", Attachment: "EBWH-361.zip",
		},
		{
			SourceID: "agaghhh", MovieID: movie.ID, AssetType: "torrent_file",
			URI: "https://agaghhh.invalid/files/torrent", TorrentSHA1: strings.Repeat("b", 40),
			Name: "[EBWH-361] torrent attachment",
		},
		{
			SourceID: "unknown-source", MovieID: movie.ID, AssetType: "magnet",
			URI:      "magnet:?xt=urn:btih:" + strings.Repeat("c", 40),
			Infohash: strings.Repeat("c", 40),
			Name:     "[EBWH-361] unknown source magnet",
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
	plan, err := (&Service{Store: st, AutoThreshold: 95}).Plan(ctx, movie, resources)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Candidates) != len(resources) {
		t.Fatalf("unsupported candidates were dropped: %#v", plan.Candidates)
	}
	for _, candidate := range plan.Candidates {
		if candidate.Target != "" || candidate.SavePath != "" ||
			candidate.Capability.Supported || candidate.Capability.Reason == "" ||
			candidate.WouldDuplicate {
			t.Fatalf("unsupported candidate = %#v", candidate)
		}
	}
	if plan.WouldCreateJobs != 0 {
		t.Fatalf("unsupported candidates would create %d jobs", plan.WouldCreateJobs)
	}
	after, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.TableCounts, after.TableCounts) {
		t.Fatalf("unsupported dry-run changed table counts: before=%#v after=%#v", before.TableCounts, after.TableCounts)
	}
}
