package recommend

import (
	"testing"
	"time"

	"mgb-light/internal/domain"
)

const day = 24 * time.Hour

func movie(id, code string) domain.Movie {
	return domain.Movie{ID: id, NormalizedCode: code, Title: code + " title"}
}

func delivered(id, code string, at time.Time, attrs func(*domain.Movie)) DeliverySignal {
	m := movie(id, code)
	if attrs != nil {
		attrs(&m)
	}
	return DeliverySignal{Movie: m, SuccessAt: at}
}

func TestDeliveryHistoryDrivesAffinity(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	base := now.Add(-10 * day)
	profile := BuildProfile([]DeliverySignal{
		delivered("pushed", "PUSH-001", base, func(m *domain.Movie) {
			m.Series = "S1"
			m.Performers = []domain.Performer{{Name: "Alice"}}
			m.Maker = "Maker A"
			m.Tags = []string{"tag-one"}
		}),
	}, nil, now)
	if !profile.HasDeliveryHistory() {
		t.Fatal("accepted delivery did not create history")
	}
	for _, key := range []string{"Alice"} {
		if profile.Delivery.Actors[key] <= 0 {
			t.Fatalf("actor %q missing from delivery profile: %#v", key, profile.Delivery.Actors)
		}
	}
	if profile.Delivery.Series["S1"] <= 0 || profile.Delivery.Makers["Maker A"] <= 0 {
		t.Fatalf("series/maker missing: %#v %#v", profile.Delivery.Series, profile.Delivery.Makers)
	}
}

func TestBuildProfileDedupesSameMovieAcrossResourcesTargetsAndRetries(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	// Three signals for one movie: two resources/targets plus a retry. The newest
	// acceptance wins and the movie contributes once.
	profile := BuildProfile([]DeliverySignal{
		delivered("same", "SAME-001", now.Add(-30*day), func(m *domain.Movie) {
			m.Performers = []domain.Performer{{Name: "Alice"}}
		}),
		delivered("same", "SAME-001", now.Add(-5*day), func(m *domain.Movie) {
			m.Performers = []domain.Performer{{Name: "Alice"}}
		}),
		delivered("same", "SAME-001", now.Add(-2*day), func(m *domain.Movie) {
			m.Performers = []domain.Performer{{Name: "Alice"}}
		}),
	}, nil, now)
	if profile.DeliveryMovies != 1 {
		t.Fatalf("delivery movies = %d, want 1", profile.DeliveryMovies)
	}
	// One movie, single actor: squashed to 0.5. Three separate contributions
	// would have produced a different value.
	if got := profile.Delivery.Actors["Alice"]; got < 0.49 || got > 0.51 {
		t.Fatalf("deduped actor weight = %v, want ~0.5", got)
	}
	if !profile.Delivered["same"].Equal(now.Add(-2 * day)) {
		t.Fatalf("delivery time = %s, want the newest acceptance", profile.Delivered["same"])
	}
}

func TestBuildProfileIgnoresEmptyDeliveryTimesAsFresh(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	fresh := BuildProfile([]DeliverySignal{
		delivered("fresh", "F-001", now.Add(-1*day), func(m *domain.Movie) { m.Series = "S1" }),
	}, nil, now)
	old := BuildProfile([]DeliverySignal{
		delivered("old", "O-001", now.Add(-700*day), func(m *domain.Movie) { m.Series = "S1" }),
	}, nil, now)
	if fresh.Delivery.Series["S1"] <= old.Delivery.Series["S1"] {
		t.Fatalf("decay did not favour the newer delivery: fresh=%v old=%v",
			fresh.Delivery.Series["S1"], old.Delivery.Series["S1"])
	}
}

func TestBrowseIsAuxiliaryAndDoesNotRepeatAmplify(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	viewed := func() domain.Movie {
		m := movie("b1", "B-001")
		m.Series = "S1"
		m.Performers = []domain.Performer{{Name: "Alice"}}
		return m
	}
	browseOnce := BuildProfile(nil, []BrowseSignal{
		{Movie: viewed(), Events: 1, LastAt: now.Add(-1 * day)},
	}, now)
	browseMany := BuildProfile(nil, []BrowseSignal{
		{Movie: viewed(), Events: 50, LastAt: now.Add(-1 * day)},
	}, now)
	if browseMany.DeliveryMovies != 0 {
		t.Fatal("browse produced delivery history")
	}
	if len(browseOnce.Delivery.Actors) != 0 || len(browseOnce.Delivery.Series) != 0 {
		t.Fatal("browse leaked into the delivery affinity")
	}
	single := totalWeight(browseOnce.Browse)
	many := totalWeight(browseMany.Browse)
	// Opening the same movie twice is worth at most twice a single open; the
	// per-movie cap keeps 50 opens from becoming a 50x preference.
	if many > single*2.01 {
		t.Fatalf("repeated views amplified the profile: once=%v many=%v", single, many)
	}
	if many <= single {
		t.Fatalf("second view was discarded entirely: once=%v many=%v", single, many)
	}
}

func totalWeight(affinity Affinity) float64 {
	total := 0.0
	for _, value := range affinity.Actors {
		total += value
	}
	for _, value := range affinity.Series {
		total += value
	}
	for _, value := range affinity.Makers {
		total += value
	}
	for _, value := range affinity.Tags {
		total += value
	}
	return total
}

func TestLowHeatDeliveryMatchOutranksHotUnmatchedMovie(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	profile := BuildProfile([]DeliverySignal{
		delivered("pushed", "PUSH-001", now.Add(-10*day), func(m *domain.Movie) {
			m.Series = "S1"
			m.Performers = []domain.Performer{{Name: "Alice"}}
		}),
	}, nil, now)
	matched := Candidate{
		Movie: func() domain.Movie {
			m := movie("matched", "MATCH-001")
			m.Series = "S1"
			m.Performers = []domain.Performer{{Name: "Alice"}}
			return m
		}(),
		RankingScore: 0,
		Deliverable:  true,
	}
	hot := Candidate{
		Movie:        movie("hot", "HOT-001"),
		RankingScore: 101,
		Deliverable:  true,
	}
	hot.Movie.Rating = 5
	results := Score([]Candidate{hot, matched}, profile, now, 2)
	if len(results) != 2 {
		t.Fatalf("results = %d", len(results))
	}
	if results[0].Movie.ID != "matched" {
		t.Fatalf("top recommendation = %q, want the matched movie", results[0].Movie.ID)
	}
	if results[0].Reason != "和已推送影片同系列" && results[0].Reason != "和已推送影片同演员" {
		t.Fatalf("matched reason = %q", results[0].Reason)
	}
	if results[1].Reason != "近期热门" {
		t.Fatalf("hot reason = %q, want 近期热门", results[1].Reason)
	}
}

func TestNoHistoryFallsBackToPopularity(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	profile := BuildProfile(nil, nil, now)
	if profile.HasDeliveryHistory() {
		t.Fatal("empty profile reported delivery history")
	}
	candidates := []Candidate{
		{Movie: movie("low", "LOW-001"), RankingScore: 10, Deliverable: true},
		{Movie: movie("high", "HIGH-001"), RankingScore: 90, Deliverable: true},
	}
	results := Score(candidates, profile, now, 2)
	if len(results) != 2 || results[0].Movie.ID != "high" {
		t.Fatalf("fallback order = %#v", results)
	}
	if results[0].Reason != "近期热门" {
		t.Fatalf("reason = %q, want 近期热门", results[0].Reason)
	}
}

func TestDeliveredMovieIsDemotedAndDeliverableFirst(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	profile := BuildProfile([]DeliverySignal{
		delivered("pushed", "PUSH-001", now.Add(-3*day), func(m *domain.Movie) { m.Series = "S1" }),
	}, nil, now)
	candidates := []Candidate{
		// Already pushed, still the strongest match, but must not top the list.
		{Movie: func() domain.Movie { m := movie("pushed", "PUSH-001"); m.Series = "S1"; return m }(),
			RankingScore: 101, Deliverable: true},
		// Fresh match without a local resource.
		{Movie: func() domain.Movie { m := movie("nores", "NORES-001"); m.Series = "S1"; return m }(),
			RankingScore: 0, Deliverable: false},
		// Fresh match with a local deliverable resource.
		{Movie: func() domain.Movie { m := movie("ready", "READY-001"); m.Series = "S1"; return m }(),
			RankingScore: 0, Deliverable: true},
	}
	results := Score(candidates, profile, now, 3)
	if len(results) != 3 {
		t.Fatalf("results = %d", len(results))
	}
	order := []string{results[0].Movie.ID, results[1].Movie.ID, results[2].Movie.ID}
	want := []string{"ready", "nores", "pushed"}
	for index := range want {
		if order[index] != want[index] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
	if !results[0].HasDeliverableResource || results[1].HasDeliverableResource {
		t.Fatalf("deliverable flags = %v %v", results[0].HasDeliverableResource, results[1].HasDeliverableResource)
	}
	if results[2].Reason != "已经推送过" {
		t.Fatalf("delivered reason = %q", results[2].Reason)
	}
}

func TestReasonNeverClaimsDeliveryHistoryWithoutAMatch(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	profile := BuildProfile([]DeliverySignal{
		delivered("pushed", "PUSH-001", now.Add(-3*day), func(m *domain.Movie) { m.Series = "S1" }),
	}, []BrowseSignal{
		{Movie: func() domain.Movie { m := movie("viewed", "VIEW-001"); m.Series = "S2"; return m }(),
			Events: 1, LastAt: now.Add(-2 * day)},
	}, now)
	unrelated := Candidate{Movie: movie("other", "OTHER-001"), RankingScore: 40, Deliverable: true}
	results := Score([]Candidate{unrelated}, profile, now, 1)
	if len(results) != 1 {
		t.Fatalf("results = %d", len(results))
	}
	if results[0].Reason != "近期热门" {
		t.Fatalf("unrelated reason = %q, want 近期热门", results[0].Reason)
	}
	for _, token := range results[0].Reasons {
		if token == "delivery_actor" || token == "delivery_series" ||
			token == "delivery_maker" || token == "delivery_tag" {
			t.Fatalf("unrelated movie carries delivery token %q", token)
		}
	}
}

func TestSquashKeepsRelativeStrength(t *testing.T) {
	strong := map[string]float64{"a": 30, "b": 1}
	squash(strong)
	if strong["a"] <= strong["b"] {
		t.Fatalf("squash flattened strength: %#v", strong)
	}
	if strong["a"] >= 1 {
		t.Fatalf("squash did not bound the weight: %#v", strong)
	}
	// The strong attribute must stay clearly ahead instead of collapsing to the
	// same 0..1 bucket the max-normalisation used to produce.
	if strong["a"] < 0.9 || strong["b"] > 0.6 {
		t.Fatalf("squash distorted the weights: %#v", strong)
	}
}

func TestDeliveryKeysAreBoundedAndDeterministic(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	signals := []DeliverySignal{}
	for index := 0; index < 10; index++ {
		signals = append(signals, delivered(
			"m"+string(rune('a'+index)), "CODE-00"+string(rune('0'+index)), now.Add(-time.Duration(index)*day),
			func(m *domain.Movie) {
				m.Series = "S" + string(rune('0'+index))
			}))
	}
	profile := BuildProfile(signals, nil, now)
	keys := profile.DeliveryKeys(3, 2, 2, 2)
	if len(keys.Series) > 2 {
		t.Fatalf("series keys = %d, want <= 2", len(keys.Series))
	}
	again := profile.DeliveryKeys(3, 2, 2, 2)
	for index := range keys.Series {
		if keys.Series[index] != again.Series[index] {
			t.Fatalf("keys are not deterministic: %v vs %v", keys.Series, again.Series)
		}
	}
}

func TestScoreIsDeterministicAndDeduplicated(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	profile := NewProfile()
	candidates := []Candidate{
		{Movie: movie("a", "A-001"), RankingScore: 50},
		{Movie: movie("a", "A-001"), RankingScore: 50},
		{Movie: movie("b", "B-001"), RankingScore: 50},
	}
	first := Score(candidates, profile, now, 10)
	second := Score(candidates, profile, now, 10)
	if len(first) != 2 {
		t.Fatalf("duplicate movie was scored twice: %d", len(first))
	}
	for index := range first {
		if first[index].Movie.ID != second[index].Movie.ID {
			t.Fatalf("unstable order at %d", index)
		}
	}
}
