// Package recommend turns persisted delivery history, light browse signals and
// ranking exposure into a deterministic recommendation list. It never calls an
// external model or service.
//
// The primary preference signal is the delivery history: movies a delivery
// target actually accepted. Browse (detail views and searches) is only a light
// auxiliary signal, and popularity (ranking position, rating, release recency)
// only orders movies that carry no delivery affinity.
package recommend

import (
	"sort"
	"strings"
	"time"

	"mgb-light/internal/domain"
)

// Scoring weights.
//
// The popularity block is the previous formula unchanged: ranking position plus
// 5 x rating plus a release bonus, i.e. at most 100 + 25 + 12 = 137. With no
// accepted delivery history that block alone decides the order, so the fallback
// list is the same hot ordering as before.
//
// A confirmed delivery match adds deliveryMatchBase on top before any detail
// weight, and the base alone already exceeds the whole popularity ceiling. A
// related movie therefore always outranks an unmatched hot movie, while actor >
// series > maker > tag inside the block orders matched movies among themselves.
//
// Browse affinity is single-digit and only nudges the order, so opening the same
// movie again can never become a dominant preference.
const (
	deliveryMatchBase    = 200.0
	deliveryActorWeight  = 34.0
	deliverySeriesWeight = 28.0
	deliveryMakerWeight  = 22.0
	deliveryTagWeight    = 12.0
	deliveryTagShare     = 0.5

	browseActorWeight  = 3.5
	browseSeriesWeight = 3.0
	browseMakerWeight  = 2.5
	browseTagWeight    = 1.5
	browseTagShare     = 0.5

	rankingWeight  = 1.0
	rankingCeiling = 100.0
	ratingWeight   = 5.0
	ratingCeiling  = 5.0

	releaseFreshDays   = 90
	releaseRecentDays  = 365
	releaseFreshBonus  = 12.0
	releaseRecentBonus = 5.0

	// Recently seen penalties keep the previous magnitudes so a repeatedly opened
	// movie still sinks instead of climbing.
	viewPenalty7Days  = 60.0
	viewPenalty30Days = 25.0
	viewPenalty90Days = 8.0

	deliveryHalfLifeDays = 180
	browseHalfLifeDays   = 90

	// browseEventsPerSignal caps how many plain browse events one movie may
	// contribute before they are folded together, so repeatedly opening the same
	// detail page does not amplify its weight.
	browseEventsPerSignal = 2
	// browseEventWeight is the score of a single counted browse event.
	browseEventWeight = 0.25
)

// DeliverySignal is one movie a delivery target accepted, with the verifiable
// time of that acceptance. Callers dedupe by movie; BuildProfile dedupes again
// so several resources, several targets or repeated retries of the same film
// only ever contribute once.
type DeliverySignal struct {
	Movie     domain.Movie
	SuccessAt time.Time
}

// BrowseSignal is one movie the user looked at or searched for, folded into a
// single row per movie.
type BrowseSignal struct {
	Movie  domain.Movie
	Events int
	LastAt time.Time
}

// Affinity holds the squashed 0..1 preference weight per attribute.
type Affinity struct {
	Actors map[string]float64
	Series map[string]float64
	Makers map[string]float64
	Tags   map[string]float64
}

// Profile is the preference profile a candidate is scored against.
type Profile struct {
	// Delivery is built from movies a target accepted.
	Delivery Affinity
	// Browse is built from detail views and searches only.
	Browse Affinity
	// Delivered maps a movie id to its newest verified acceptance time.
	Delivered map[string]time.Time
	// Viewed maps a movie id to its newest browse time.
	Viewed map[string]time.Time
	// DeliveryMovies counts the distinct movies with a verified acceptance.
	DeliveryMovies int
}

func newAffinity() Affinity {
	return Affinity{
		Actors: map[string]float64{}, Series: map[string]float64{},
		Makers: map[string]float64{}, Tags: map[string]float64{},
	}
}

// NewProfile returns an empty profile.
func NewProfile() Profile {
	return Profile{
		Delivery: newAffinity(), Browse: newAffinity(),
		Delivered: map[string]time.Time{}, Viewed: map[string]time.Time{},
	}
}

// HasDeliveryHistory reports whether any delivery was accepted. Without it the
// scorer falls back to the previous popularity ordering.
func (p Profile) HasDeliveryHistory() bool { return p.DeliveryMovies > 0 }

// AffinityKeys is the bounded set of attribute values used to preselect
// candidates. It only ever carries delivery-derived attributes: browse history
// reorders candidates but never widens the candidate pool.
type AffinityKeys struct {
	Actors []string
	Series []string
	Makers []string
	Tags   []string
}

// Empty reports whether no affinity attribute is available.
func (k AffinityKeys) Empty() bool {
	return len(k.Actors)+len(k.Series)+len(k.Makers)+len(k.Tags) == 0
}

// DeliveryKeys returns the strongest delivery attributes, bounded per kind. The
// order is deterministic (weight desc, then value) so candidate selection does
// not depend on map iteration.
func (p Profile) DeliveryKeys(maxActors, maxSeries, maxMakers, maxTags int) AffinityKeys {
	return AffinityKeys{
		Actors: topKeys(p.Delivery.Actors, maxActors),
		Series: topKeys(p.Delivery.Series, maxSeries),
		Makers: topKeys(p.Delivery.Makers, maxMakers),
		Tags:   topKeys(p.Delivery.Tags, maxTags),
	}
}

// BuildProfile folds delivery history and browse signals into a profile.
//
// Delivery history is the dominant term and decays slowly (180 day half-life);
// browse signals carry a fraction of the weight and are capped per movie.
func BuildProfile(deliveries []DeliverySignal, browse []BrowseSignal, now time.Time) Profile {
	profile := NewProfile()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	seen := make(map[string]int, len(deliveries))
	unique := make([]DeliverySignal, 0, len(deliveries))
	for _, signal := range deliveries {
		movieID := strings.TrimSpace(signal.Movie.ID)
		if movieID == "" {
			continue
		}
		if index, ok := seen[movieID]; ok {
			if signal.SuccessAt.After(unique[index].SuccessAt) {
				unique[index].SuccessAt = signal.SuccessAt
			}
			continue
		}
		seen[movieID] = len(unique)
		unique = append(unique, signal)
	}
	for _, signal := range unique {
		weight := decay(nonNegative(now.Sub(signal.SuccessAt)), deliveryHalfLifeDays)
		addAffinity(profile.Delivery, signal.Movie, weight, deliveryTagShare)
		if last, ok := profile.Delivered[signal.Movie.ID]; !ok || signal.SuccessAt.After(last) {
			profile.Delivered[signal.Movie.ID] = signal.SuccessAt
		}
		profile.DeliveryMovies++
	}
	for _, signal := range browse {
		movieID := strings.TrimSpace(signal.Movie.ID)
		if movieID == "" {
			continue
		}
		events := signal.Events
		if events <= 0 {
			events = 1
		}
		if events > browseEventsPerSignal {
			events = browseEventsPerSignal
		}
		weight := float64(events) * browseEventWeight *
			decay(nonNegative(now.Sub(signal.LastAt)), browseHalfLifeDays)
		if weight <= 0 {
			continue
		}
		addAffinity(profile.Browse, signal.Movie, weight, browseTagShare)
		if last, ok := profile.Viewed[movieID]; !ok || signal.LastAt.After(last) {
			profile.Viewed[movieID] = signal.LastAt
		}
	}
	squash(profile.Delivery.Actors)
	squash(profile.Delivery.Series)
	squash(profile.Delivery.Makers)
	squash(profile.Delivery.Tags)
	squash(profile.Browse.Actors)
	squash(profile.Browse.Series)
	squash(profile.Browse.Makers)
	squash(profile.Browse.Tags)
	return profile
}

// Candidate is one movie the scorer may rank. Deliverable reports whether the
// local library holds a resource an existing delivery target accepts; it is
// never inferred from a link.
type Candidate struct {
	Movie        domain.Movie
	RankingScore float64
	LastRankedAt time.Time
	Deliverable  bool
}

// Score ranks candidates and returns at most limit recommendations.
//
// With accepted delivery history the list is tiered before it is scored, so the
// product rule holds even for a very strong match:
//
//  0. not pushed yet, local deliverable resource
//  1. not pushed yet, no local deliverable resource
//  2. already pushed, local deliverable resource
//  3. already pushed, no local deliverable resource
//
// Without accepted history there is no push signal to demote anything, so the
// tiers collapse and the previous popularity ordering decides.
//
// Inside a tier the weighted score decides, then the movie's update time, then
// the id so the output is deterministic.
func Score(candidates []Candidate, profile Profile, now time.Time, limit int) []domain.Recommendation {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	mergeCandidates := func(candidates []Candidate) []Candidate {
		merged := make([]Candidate, 0, len(candidates))
		index := make(map[string]int, len(candidates))
		for _, candidate := range candidates {
			movieID := strings.TrimSpace(candidate.Movie.ID)
			if movieID == "" {
				continue
			}
			if position, ok := index[movieID]; ok {
				// The same movie can arrive from two candidate pools. Merge the
				// facts before scoring instead of scoring it twice.
				if candidate.Deliverable {
					merged[position].Deliverable = true
				}
				if candidate.RankingScore > merged[position].RankingScore {
					merged[position].RankingScore = candidate.RankingScore
				}
				if candidate.LastRankedAt.After(merged[position].LastRankedAt) {
					merged[position].LastRankedAt = candidate.LastRankedAt
				}
				continue
			}
			index[movieID] = len(merged)
			merged = append(merged, candidate)
		}
		return merged
	}
	merged := mergeCandidates(candidates)
	scored := make([]scoredCandidate, 0, len(merged))
	for _, candidate := range merged {
		scored = append(scored, evaluate(candidate, profile, now))
	}
	if !profile.HasDeliveryHistory() {
		// No push history: keep the previous popularity order. The deliverability
		// tier would otherwise reorder the fallback list, and nothing has been
		// pushed, so every movie already sits in the "not pushed" tier.
		for index := range scored {
			scored[index].tier = 0
		}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].tier != scored[j].tier {
			return scored[i].tier < scored[j].tier
		}
		left, right := scored[i].recommendation, scored[j].recommendation
		if left.Score != right.Score {
			return left.Score > right.Score
		}
		if !left.Movie.UpdatedAt.Equal(right.Movie.UpdatedAt) {
			return left.Movie.UpdatedAt.After(right.Movie.UpdatedAt)
		}
		return left.Movie.ID < right.Movie.ID
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]domain.Recommendation, 0, len(scored))
	for _, item := range scored {
		out = append(out, item.recommendation)
	}
	return out
}

type scoredCandidate struct {
	recommendation domain.Recommendation
	tier           int
}

// candidateTier maps the delivery/resource state onto the documented fill order.
func candidateTier(delivered, deliverable bool) int {
	tier := 0
	if delivered {
		// Already pushed movies only fill remaining slots.
		tier += 2
	}
	if !deliverable {
		tier++
	}
	return tier
}

func evaluate(candidate Candidate, profile Profile, now time.Time) scoredCandidate {
	movie := candidate.Movie
	tokens := make([]string, 0, 6)
	score := 0.0

	ranked := candidate.RankingScore > 0
	if ranked {
		score += clamp(candidate.RankingScore, 0, rankingCeiling) * rankingWeight
		tokens = append(tokens, "ranking")
	}
	rated := movie.Rating > 0
	if rated {
		score += clamp(movie.Rating, 0, ratingCeiling) * ratingWeight
		tokens = append(tokens, "rating")
	}
	releaseScore, fresh := releaseContribution(movie.ReleaseDate, now)
	score += releaseScore
	if fresh {
		tokens = append(tokens, "recent_release")
	}

	// Delivery affinity: the primary signal. The block base alone is above the
	// whole popularity ceiling, so one confirmed match outranks any hot movie.
	delivery := map[string]float64{}
	if value := maxPerformerAffinity(movie, profile.Delivery.Actors); value > 0 {
		addContribution(delivery, "actor", value*deliveryActorWeight)
		tokens = append(tokens, "delivery_actor")
	}
	if value := affinityValue(profile.Delivery.Series, movie.Series); value > 0 {
		addContribution(delivery, "series", value*deliverySeriesWeight)
		tokens = append(tokens, "delivery_series")
	}
	if value := affinityValue(profile.Delivery.Makers, movie.Maker); value > 0 {
		addContribution(delivery, "maker", value*deliveryMakerWeight)
		tokens = append(tokens, "delivery_maker")
	}
	if value := maxTagAffinity(movie, profile.Delivery.Tags); value > 0 {
		addContribution(delivery, "tag", value*deliveryTagWeight)
		tokens = append(tokens, "delivery_tag")
	}
	if len(delivery) > 0 {
		score += deliveryMatchBase
	}
	for _, value := range delivery {
		score += value
	}

	// Browse affinity: a light auxiliary signal.
	browse := map[string]float64{}
	if value := maxPerformerAffinity(movie, profile.Browse.Actors); value > 0 {
		addContribution(browse, "actor", value*browseActorWeight)
	}
	if value := affinityValue(profile.Browse.Series, movie.Series); value > 0 {
		addContribution(browse, "series", value*browseSeriesWeight)
	}
	if value := affinityValue(profile.Browse.Makers, movie.Maker); value > 0 {
		addContribution(browse, "maker", value*browseMakerWeight)
	}
	if value := maxTagAffinity(movie, profile.Browse.Tags); value > 0 {
		addContribution(browse, "tag", value*browseTagWeight)
	}
	if len(browse) > 0 {
		tokens = append(tokens, "browse_affinity")
	}
	for _, value := range browse {
		score += value
	}

	_, delivered := profile.Delivered[movie.ID]
	if delivered {
		tokens = append(tokens, "already_delivered")
	} else if seenAt, ok := profile.Viewed[movie.ID]; ok {
		if penalty := viewPenalty(nonNegative(now.Sub(seenAt))); penalty > 0 {
			score -= penalty
			tokens = append(tokens, "seen_recently")
		}
	}
	if score < 0 {
		score = 0
	}

	lastRanked := ""
	if !candidate.LastRankedAt.IsZero() {
		lastRanked = candidate.LastRankedAt.UTC().Format(time.RFC3339)
	}
	recommendation := domain.Recommendation{
		Movie: movie, Score: score, Reasons: tokens,
		Reason:                 describeReason(delivered, delivery, browse, ranked, fresh, rated),
		RankingScore:           candidate.RankingScore,
		LastRankedAt:           lastRanked,
		HasDeliverableResource: candidate.Deliverable,
	}
	return scoredCandidate{
		recommendation: recommendation,
		tier:           candidateTier(delivered, candidate.Deliverable),
	}
}

// describeReason returns exactly one human readable reason. It only mentions
// delivery history when a delivery attribute actually matched, and never claims
// a resource the caller did not confirm.
func describeReason(delivered bool, delivery, browse map[string]float64,
	ranked, fresh, rated bool) string {
	if delivered {
		return "已经推送过"
	}
	if kind, ok := strongestContribution(delivery); ok {
		switch kind {
		case "series":
			return "和已推送影片同系列"
		case "actor":
			return "和已推送影片同演员"
		case "maker":
			return "和已推送影片同片商"
		case "tag":
			return "与已推送影片标签相近"
		}
	}
	if _, ok := strongestContribution(browse); ok {
		return "和你浏览过的影片相近"
	}
	if ranked {
		return "近期热门"
	}
	if fresh {
		return "近期新片"
	}
	if rated {
		return "评分较高"
	}
	return "片库补充"
}

// contributionOrder keeps ties between equally weighted matches deterministic.
var contributionOrder = map[string]int{"series": 0, "actor": 1, "maker": 2, "tag": 3}

func addContribution(values map[string]float64, kind string, weight float64) {
	values[kind] += weight
}

func strongestContribution(values map[string]float64) (string, bool) {
	best := ""
	bestValue := 0.0
	for kind, value := range values {
		if value <= 0 {
			continue
		}
		if value > bestValue || (value == bestValue && contributionOrder[kind] < contributionOrder[best]) {
			best, bestValue = kind, value
		}
	}
	return best, best != ""
}

func addAffinity(affinity Affinity, movie domain.Movie, weight, tagShare float64) {
	for _, performer := range movie.Performers {
		if name := strings.TrimSpace(performer.Name); name != "" {
			affinity.Actors[name] += weight
		}
	}
	if value := strings.TrimSpace(movie.Maker); value != "" {
		affinity.Makers[value] += weight
	}
	if value := strings.TrimSpace(movie.Series); value != "" {
		affinity.Series[value] += weight
	}
	for _, tag := range movie.Tags {
		if value := strings.TrimSpace(tag); value != "" {
			affinity.Tags[value] += weight * tagShare
		}
	}
}

func affinityValue(values map[string]float64, key string) float64 {
	key = strings.TrimSpace(key)
	if key == "" {
		return 0
	}
	return values[key]
}

func maxPerformerAffinity(movie domain.Movie, values map[string]float64) float64 {
	best := 0.0
	for _, performer := range movie.Performers {
		if value := affinityValue(values, performer.Name); value > best {
			best = value
		}
	}
	return best
}

func maxTagAffinity(movie domain.Movie, values map[string]float64) float64 {
	best := 0.0
	for _, tag := range movie.Tags {
		if value := affinityValue(values, tag); value > best {
			best = value
		}
	}
	return best
}

// squash keeps relative strength instead of flattening every match to 1: an
// attribute fed by many recent deliveries stays clearly ahead of one fed by a
// single old delivery, which max-normalisation used to erase.
func squash(values map[string]float64) {
	for key, value := range values {
		if value <= 0 {
			delete(values, key)
			continue
		}
		values[key] = value / (1 + value)
	}
}

func topKeys(values map[string]float64, limit int) []string {
	if limit <= 0 || len(values) == 0 {
		return nil
	}
	type entry struct {
		key   string
		value float64
	}
	entries := make([]entry, 0, len(values))
	for key, value := range values {
		if value > 0 && strings.TrimSpace(key) != "" {
			entries = append(entries, entry{key: key, value: value})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].value == entries[j].value {
			return entries[i].key < entries[j].key
		}
		return entries[i].value > entries[j].value
	})
	if len(entries) > limit {
		entries = entries[:limit]
	}
	out := make([]string, 0, len(entries))
	for _, item := range entries {
		out = append(out, item.key)
	}
	return out
}

func decay(age time.Duration, halfLifeDays float64) float64 {
	if age <= 0 || halfLifeDays <= 0 {
		return 1
	}
	return 1.0 / (1.0 + age.Hours()/(24*halfLifeDays))
}

func nonNegative(value time.Duration) time.Duration {
	if value < 0 {
		return 0
	}
	return value
}

func releaseContribution(releaseDate string, now time.Time) (float64, bool) {
	release, err := time.Parse("2006-01-02", strings.TrimSpace(releaseDate))
	if err != nil {
		return 0, false
	}
	ageDays := now.Sub(release).Hours() / 24
	switch {
	case ageDays >= 0 && ageDays <= releaseFreshDays:
		return releaseFreshBonus, true
	case ageDays > releaseFreshDays && ageDays <= releaseRecentDays:
		return releaseRecentBonus, false
	}
	return 0, false
}

func viewPenalty(age time.Duration) float64 {
	switch {
	case age < 7*24*time.Hour:
		return viewPenalty7Days
	case age < 30*24*time.Hour:
		return viewPenalty30Days
	case age < 90*24*time.Hour:
		return viewPenalty90Days
	}
	return 0
}

func clamp(value, low, high float64) float64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}
