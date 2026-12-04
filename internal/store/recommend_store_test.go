package store

import (
	"context"
	"testing"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/recommend"
)

func seedRecommendationMovie(t *testing.T, st *Store, code string, tune func(*domain.Movie)) domain.Movie {
	t.Helper()
	movie := domain.Movie{NormalizedCode: code, Title: code + " title"}
	if tune != nil {
		tune(&movie)
	}
	if err := st.UpsertMovie(context.Background(), &movie); err != nil {
		t.Fatalf("upsert movie %s: %v", code, err)
	}
	return movie
}

func seedRecommendationResource(t *testing.T, st *Store, movie domain.Movie, assetType, uri, infohash, ed2k string) domain.Resource {
	t.Helper()
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: assetType,
		URI: uri, Infohash: infohash, ED2KHash: ed2k, Name: movie.NormalizedCode + " " + assetType,
	}
	if err := st.UpsertResource(context.Background(), &resource); err != nil {
		t.Fatalf("upsert resource: %v", err)
	}
	return resource
}

// seedDeliveryJob creates a job plus one attempt with the given status and
// returns the job id. finished_at is the recorded attempt completion time.
func seedDeliveryJob(t *testing.T, st *Store, movie domain.Movie, resource domain.Resource,
	target, deliveryKey, attemptStatus string, finished time.Time) string {
	t.Helper()
	ctx := context.Background()
	job, _, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: target,
		SavePath: "/downloads", DeliveryKey: deliveryKey,
	})
	if err != nil {
		t.Fatalf("create delivery job: %v", err)
	}
	if attemptStatus != "" {
		if _, err := st.AppendDeliveryAttempt(ctx, job.ID, attemptStatus, "", "",
			finished.Add(-time.Second), finished); err != nil {
			t.Fatalf("append attempt: %v", err)
		}
	}
	return job.ID
}

func TestRecommendationDeliveryHistoryOnlyTrustsSuccessAttempts(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryTarget(ctx, "qbittorrent", "qbittorrent", "qBittorrent", true); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(-time.Hour)

	accepted := seedRecommendationMovie(t, st, "ACC-001", nil)
	acceptedResource := seedRecommendationResource(t, st, accepted, "magnet",
		"magnet:?xt=urn:btih:"+hexString('a'), hexString('a'), "")
	seedDeliveryJob(t, st, accepted, acceptedResource, "qbittorrent",
		"qbittorrent:magnet:"+hexString('a'), "success", now)

	// Rejected submission: a failed attempt and a failed job.
	failed := seedRecommendationMovie(t, st, "FAIL-001", nil)
	failedResource := seedRecommendationResource(t, st, failed, "magnet",
		"magnet:?xt=urn:btih:"+hexString('b'), hexString('b'), "")
	seedDeliveryJob(t, st, failed, failedResource, "qbittorrent",
		"qbittorrent:magnet:"+hexString('b'), "failed", now)

	// Remote already held the hash; only a skipped_duplicate attempt exists.
	duplicate := seedRecommendationMovie(t, st, "DUP-001", nil)
	duplicateResource := seedRecommendationResource(t, st, duplicate, "magnet",
		"magnet:?xt=urn:btih:"+hexString('c'), hexString('c'), "")
	seedDeliveryJob(t, st, duplicate, duplicateResource, "qbittorrent",
		"qbittorrent:magnet:"+hexString('c'), "skipped_duplicate", now)

	// Queued only: a pending job without any attempt (a preview or a submit that
	// never ran).
	pending := seedRecommendationMovie(t, st, "PEND-001", nil)
	pendingResource := seedRecommendationResource(t, st, pending, "magnet",
		"magnet:?xt=urn:btih:"+hexString('d'), hexString('d'), "")
	seedDeliveryJob(t, st, pending, pendingResource, "qbittorrent",
		"qbittorrent:magnet:"+hexString('d'), "", now)

	signals, err := st.RecommendationDeliveryHistory(ctx, 365, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 1 {
		t.Fatalf("signals = %d, want 1: %#v", len(signals), signals)
	}
	if signals[0].Movie.NormalizedCode != "ACC-001" {
		t.Fatalf("signal movie = %q, want ACC-001", signals[0].Movie.NormalizedCode)
	}
}

func TestRecommendationDeliveryHistoryDedupesAcrossResourcesTargetsAndRetries(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"qbittorrent", "cd2"} {
		if err := st.InsertDeliveryTarget(ctx, target, target, target, true); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	older := now.Add(-20 * 24 * time.Hour)
	newer := now.Add(-2 * 24 * time.Hour)

	movie := seedRecommendationMovie(t, st, "MULTI-001", nil)
	// Two different resources at the same target.
	first := seedRecommendationResource(t, st, movie, "magnet",
		"magnet:?xt=urn:btih:"+hexString('1'), hexString('1'), "")
	second := seedRecommendationResource(t, st, movie, "magnet",
		"magnet:?xt=urn:btih:"+hexString('2'), hexString('2'), "")
	// And one at another target.
	third := seedRecommendationResource(t, st, movie, "magnet",
		"magnet:?xt=urn:btih:"+hexString('3'), hexString('3'), "")
	seedDeliveryJob(t, st, movie, first, "qbittorrent",
		"qbittorrent:magnet:"+hexString('1'), "success", older)
	seedDeliveryJob(t, st, movie, second, "qbittorrent",
		"qbittorrent:magnet:"+hexString('2'), "success", newer)
	seedDeliveryJob(t, st, movie, third, "cd2",
		"cd2:magnet:"+hexString('3'), "success", older)

	signals, err := st.RecommendationDeliveryHistory(ctx, 365, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 1 {
		t.Fatalf("signals = %d, want one row per movie", len(signals))
	}
	if diff := signals[0].SuccessAt.Sub(newer); diff > time.Millisecond || diff < -time.Millisecond {
		t.Fatalf("success time = %s, want the newest acceptance %s", signals[0].SuccessAt, newer)
	}
}

func TestRecommendationDeliveryHistoryKeepsSignalAfterLaterFailure(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryTarget(ctx, "qbittorrent", "qbittorrent", "qBittorrent", true); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	movie := seedRecommendationMovie(t, st, "LATER-001", nil)
	resource := seedRecommendationResource(t, st, movie, "magnet",
		"magnet:?xt=urn:btih:"+hexString('e'), hexString('e'), "")
	jobID := seedDeliveryJob(t, st, movie, resource, "qbittorrent",
		"qbittorrent:magnet:"+hexString('e'), "success", now.Add(-48*time.Hour))
	// The download later fails remotely.
	if _, err := st.AppendDeliveryAttempt(ctx, jobID, "failed", "remote", "offline error",
		now.Add(-time.Hour), now); err != nil {
		t.Fatal(err)
	}
	signals, err := st.RecommendationDeliveryHistory(ctx, 365, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 1 {
		t.Fatalf("signals = %d, want the accepted push to remain", len(signals))
	}
	if signals[0].SuccessAt.After(now.Add(-24 * time.Hour)) {
		t.Fatal("failure attempt moved the success time")
	}
}

func TestRecommendationDeliveryHistoryIgnoresStaleJobs(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryTarget(ctx, "qbittorrent", "qbittorrent", "qBittorrent", true); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	movie := seedRecommendationMovie(t, st, "OLD-001", nil)
	resource := seedRecommendationResource(t, st, movie, "magnet",
		"magnet:?xt=urn:btih:"+hexString('f'), hexString('f'), "")
	seedDeliveryJob(t, st, movie, resource, "qbittorrent",
		"qbittorrent:magnet:"+hexString('f'), "success", now.Add(-800*24*time.Hour))
	signals, err := st.RecommendationDeliveryHistory(ctx, 365, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 0 {
		t.Fatalf("stale acceptance leaked into history: %#v", signals)
	}
}

func TestRecommendationBrowseSignalsFoldPerMovieAndIgnorePushEvents(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movie := seedRecommendationMovie(t, st, "VIEW-001", nil)
	for _, eventType := range []string{"view", "view", "detail", "search"} {
		if err := st.RecordWatchEvent(ctx, &domain.WatchEvent{
			MovieID: movie.ID, EventType: eventType, CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RecordWatchEvent(ctx, &domain.WatchEvent{
		MovieID: movie.ID, EventType: "delivery", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	signals, err := st.RecommendationBrowseSignals(ctx, 180, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 1 {
		t.Fatalf("signals = %d, want one row per movie", len(signals))
	}
	if signals[0].Events != 4 {
		t.Fatalf("events = %d, want the four browse events only", signals[0].Events)
	}
}

func TestRecommendationCandidatesSurfaceLowHeatMatchAndDeliverable(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}

	// A hot movie with no affinity and no local resource.
	seedRecommendationMovie(t, st, "HOT-001", func(m *domain.Movie) {
		m.Rating = 4.9
	})
	ranking := &domain.Ranking{
		SourceID: "avfan", Kind: "hot_24h", CapturedAt: time.Now().UTC(),
		Page: 1, RawHash: "hot-1",
		Entries: []domain.RankingEntry{
			{Rank: 1, Movie: domain.Movie{NormalizedCode: "HOT-001", Title: "hot"}},
		},
	}
	if err := st.SaveRanking(ctx, ranking); err != nil {
		t.Fatal(err)
	}

	// A low-heat movie matching a series, with a deliverable magnet resource.
	matched := seedRecommendationMovie(t, st, "MATCH-001", func(m *domain.Movie) {
		m.Series = "HIT Series"
		m.Rating = 0.5
	})
	seedRecommendationResource(t, st, matched, "magnet",
		"magnet:?xt=urn:btih:"+hexString('9'), hexString('9'), "")

	// A movie with the same series but only an external link: affinity yes,
	// deliverable no.
	externalOnly := seedRecommendationMovie(t, st, "EXT-001", func(m *domain.Movie) {
		m.Series = "HIT Series"
	})
	seedRecommendationResource(t, st, externalOnly, "external_link",
		"https://example.invalid/page", "", "")

	keys := recommend.AffinityKeys{Series: []string{"HIT Series"}}
	// Popular and deliverable pools are both tiny/none here, so the affinity
	// query is the only reason the low-heat match can be scored at all.
	budget := RecommendationCandidateBudget{Affinity: 50, Popular: 1, Deliverable: 0}
	candidates, err := st.RecommendationCandidates(ctx, keys, budget)
	if err != nil {
		t.Fatal(err)
	}
	byCode := map[string]recommend.Candidate{}
	for _, candidate := range candidates {
		byCode[candidate.Movie.NormalizedCode] = candidate
	}
	if _, ok := byCode["MATCH-001"]; !ok {
		t.Fatalf("low-heat affinity match was cut by the popularity limit: %#v", candidates)
	}
	if !byCode["MATCH-001"].Deliverable {
		t.Fatal("magnet resource was not marked deliverable")
	}
	if byCode["EXT-001"].Deliverable {
		t.Fatal("external link was marked deliverable")
	}
	if byCode["HOT-001"].Deliverable {
		t.Fatal("hot movie without a resource was marked deliverable")
	}
}

// A movie outside both the popularity window and the affinity matches must still
// reach scoring when it holds a locally deliverable resource, otherwise the
// primary "not pushed yet, can be delivered" list would be empty on a library
// whose hottest entries all lack resources.
func TestRecommendationCandidatesAddUnpopularDeliverableMovie(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	// Twenty hot movies without any resource fill the popularity window.
	entries := make([]domain.RankingEntry, 0, 20)
	for index := 0; index < 20; index++ {
		code := "HOT-" + twoDigits(index)
		seedRecommendationMovie(t, st, code, func(m *domain.Movie) { m.Rating = 4.5 })
		entries = append(entries, domain.RankingEntry{
			Rank: index + 1, Movie: domain.Movie{NormalizedCode: code, Title: code},
		})
	}
	if err := st.SaveRanking(ctx, &domain.Ranking{
		SourceID: "avfan", Kind: "hot_24h", Page: 1,
		CapturedAt: time.Now().UTC(), RawHash: "hot-bulk", Entries: entries,
	}); err != nil {
		t.Fatal(err)
	}
	// One cold movie that nobody ranked but which has a deliverable resource.
	cold := seedRecommendationMovie(t, st, "COLD-001", nil)
	seedRecommendationResource(t, st, cold, "magnet",
		"magnet:?xt=urn:btih:"+hexString('z'), hexString('z'), "")

	budget := RecommendationCandidateBudget{Affinity: 0, Popular: 5, Deliverable: 20}
	candidates, err := st.RecommendationCandidates(ctx, recommend.AffinityKeys{}, budget)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, candidate := range candidates {
		if candidate.Movie.NormalizedCode == "COLD-001" {
			found = true
			if !candidate.Deliverable {
				t.Fatal("cold movie lost its deliverable flag")
			}
		}
	}
	if !found {
		t.Fatalf("unpopular deliverable movie never entered the pool: %#v", candidates)
	}
}

func TestRecommendationCandidatesSkipPushedMoviesInDeliverablePool(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryTarget(ctx, "qbittorrent", "qbittorrent", "qBittorrent", true); err != nil {
		t.Fatal(err)
	}
	pushed := seedRecommendationMovie(t, st, "PUSHED-001", nil)
	pushedResource := seedRecommendationResource(t, st, pushed, "magnet",
		"magnet:?xt=urn:btih:"+hexString('7'), hexString('7'), "")
	seedDeliveryJob(t, st, pushed, pushedResource, "qbittorrent",
		"qbittorrent:magnet:"+hexString('7'), "success", time.Now().UTC())

	ready := seedRecommendationMovie(t, st, "READY-001", nil)
	seedRecommendationResource(t, st, ready, "magnet",
		"magnet:?xt=urn:btih:"+hexString('8'), hexString('8'), "")

	ids, err := st.recommendationUnpushedDeliverableMovieIDs(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, id := range ids {
		found[id] = true
	}
	if found[pushed.ID] {
		t.Fatal("already pushed movie was offered by the deliverable pool")
	}
	if !found[ready.ID] {
		t.Fatal("unpushed deliverable movie is missing from its pool")
	}
}

func TestDeliverableMovieIDsReuseRoutingRules(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	magnetMovie := seedRecommendationMovie(t, st, "MAG-001", nil)
	seedRecommendationResource(t, st, magnetMovie, "magnet",
		"magnet:?xt=urn:btih:"+hexString('4'), hexString('4'), "")
	noHashMovie := seedRecommendationMovie(t, st, "NOHASH-001", nil)
	seedRecommendationResource(t, st, noHashMovie, "magnet",
		"magnet:?xt=urn:btih:"+hexString('5'), "", "")
	ed2kMovie := seedRecommendationMovie(t, st, "ED2K-001", nil)
	seedRecommendationResource(t, st, ed2kMovie, "ed2k",
		"ed2k://|file|x.bin|1024|"+hexString('6')+"|/", "", hexString('6'))

	deliverable, err := st.deliverableMovieIDs(ctx, []string{
		magnetMovie.ID, noHashMovie.ID, ed2kMovie.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !deliverable[magnetMovie.ID] {
		t.Fatal("magnet with infohash was not deliverable")
	}
	if deliverable[noHashMovie.ID] {
		t.Fatal("magnet without infohash was marked deliverable")
	}
	if !deliverable[ed2kMovie.ID] {
		t.Fatal("well-formed ED2K resource was not deliverable")
	}
}

func TestRecommendationCandidatesStayWithinTheConfiguredBudget(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 12; index++ {
		movie := seedRecommendationMovie(t, st, "BULK-"+twoDigits(index), func(m *domain.Movie) {
			if index%2 == 0 {
				m.Series = "Series"
			}
		})
		seedRecommendationResource(t, st, movie, "magnet",
			"magnet:?xt=urn:btih:"+hexString(byte('a'+index)), hexString(byte('a'+index)), "")
	}
	keys := recommend.AffinityKeys{Series: []string{"Series"}}
	budget := RecommendationCandidateBudget{Affinity: 3, Popular: 2, Deliverable: 4}
	candidates, err := st.RecommendationCandidates(ctx, keys, budget)
	if err != nil {
		t.Fatal(err)
	}
	// The union of three bounded queries plus de-duplication can never exceed the
	// sum of the budgets, regardless of how large the library is.
	if len(candidates) > budget.Affinity+budget.Popular+budget.Deliverable {
		t.Fatalf("candidates = %d, above the %d-row budget",
			len(candidates), budget.Affinity+budget.Popular+budget.Deliverable)
	}
	if len(candidates) == 0 {
		t.Fatal("bounded pool returned nothing")
	}
	seen := map[string]bool{}
	for _, candidate := range candidates {
		if seen[candidate.Movie.ID] {
			t.Fatalf("movie %s was returned twice", candidate.Movie.ID)
		}
		seen[candidate.Movie.ID] = true
	}
}

func twoDigits(value int) string {
	digits := "0123456789"
	return string([]byte{digits[value/10], digits[value%10]})
}

// hexString returns a deterministic 32-character hex infohash derived from seed.
// The first two characters encode the seed, so different seeds can never collide
// (a plain rolling offset would repeat every 16 seeds) and the value stays long
// enough to also serve as an ED2K hash.
func hexString(seed byte) string {
	table := "0123456789abcdef"
	out := make([]byte, 32)
	out[0] = table[int(seed)/16%len(table)]
	out[1] = table[int(seed)%len(table)]
	for index := 2; index < len(out); index++ {
		out[index] = table[int(seed+byte(index*7))%len(table)]
	}
	return string(out)
}
