// Package recommend turns ranking exposure and user intent into a deterministic
// recommendation list. It never calls an external model or service.
package recommend

import (
	"sort"
	"strings"
	"time"

	"mgb-light/internal/domain"
)

type Signal struct {
	Movie     domain.Movie
	EventType string
	Weight    float64
	CreatedAt time.Time
}

type Profile struct {
	Actors  map[string]float64
	Makers  map[string]float64
	Series  map[string]float64
	Tags    map[string]float64
	Recent  map[string]time.Time
	Signals int
}

type Candidate struct {
	Movie        domain.Movie
	RankingScore float64
	LastRankedAt time.Time
}

func EmptyProfile() Profile {
	return Profile{
		Actors: map[string]float64{}, Makers: map[string]float64{},
		Series: map[string]float64{}, Tags: map[string]float64{},
		Recent: map[string]time.Time{},
	}
}

func BuildProfile(signals []Signal, now time.Time) Profile {
	profile := EmptyProfile()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	for _, signal := range signals {
		weight := signal.Weight
		if weight <= 0 {
			weight = eventWeight(signal.EventType)
		}
		if weight <= 0 {
			continue
		}
		age := now.Sub(signal.CreatedAt)
		if age < 0 {
			age = 0
		}
		decay := 1.0
		if age > 0 {
			decay = 1.0 / (1.0 + age.Hours()/(24*180))
		}
		score := weight * decay
		for _, performer := range signal.Movie.Performers {
			name := strings.TrimSpace(performer.Name)
			if name != "" {
				profile.Actors[name] += score
			}
		}
		if value := strings.TrimSpace(signal.Movie.Maker); value != "" {
			profile.Makers[value] += score
		}
		if value := strings.TrimSpace(signal.Movie.Series); value != "" {
			profile.Series[value] += score
		}
		for _, tag := range signal.Movie.Tags {
			if value := strings.TrimSpace(tag); value != "" {
				profile.Tags[value] += score * 0.6
			}
		}
		if last, ok := profile.Recent[signal.Movie.ID]; !ok || signal.CreatedAt.After(last) {
			profile.Recent[signal.Movie.ID] = signal.CreatedAt
		}
		profile.Signals++
	}
	normalize(profile.Actors)
	normalize(profile.Makers)
	normalize(profile.Series)
	normalize(profile.Tags)
	return profile
}

func eventWeight(eventType string) float64 {
	switch strings.ToLower(strings.TrimSpace(eventType)) {
	case "view", "detail":
		return 1
	case "search":
		return 0.8
	case "push":
		return 3
	case "delivery", "submitted":
		return 4
	case "completed", "emby":
		return 5
	default:
		return 0.5
	}
}

func normalize(values map[string]float64) {
	maxValue := 0.0
	for _, value := range values {
		if value > maxValue {
			maxValue = value
		}
	}
	if maxValue <= 0 {
		return
	}
	for key, value := range values {
		values[key] = value / maxValue
	}
}

func Score(candidates []Candidate, profile Profile, now time.Time, limit int) []domain.Recommendation {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	out := make([]domain.Recommendation, 0, len(candidates))
	for _, candidate := range candidates {
		movie := candidate.Movie
		score := candidate.RankingScore + movie.Rating*5
		var reasons []string
		if candidate.RankingScore > 0 {
			reasons = append(reasons, "ranking")
		}
		if movie.Rating > 0 {
			reasons = append(reasons, "rating")
		}
		actorAffinity := 0.0
		for _, performer := range movie.Performers {
			if value := profile.Actors[strings.TrimSpace(performer.Name)]; value > actorAffinity {
				actorAffinity = value
			}
		}
		if actorAffinity > 0 {
			score += actorAffinity * 20
			reasons = append(reasons, "actor_affinity")
		}
		if value := profile.Makers[strings.TrimSpace(movie.Maker)]; value > 0 {
			score += value * 12
			reasons = append(reasons, "maker_affinity")
		}
		if value := profile.Series[strings.TrimSpace(movie.Series)]; value > 0 {
			score += value * 10
			reasons = append(reasons, "series_affinity")
		}
		tagAffinity := 0.0
		for _, tag := range movie.Tags {
			if value := profile.Tags[strings.TrimSpace(tag)]; value > tagAffinity {
				tagAffinity = value
			}
		}
		if tagAffinity > 0 {
			score += tagAffinity * 6
			reasons = append(reasons, "tag_affinity")
		}
		if release, err := time.Parse("2006-01-02", strings.TrimSpace(movie.ReleaseDate)); err == nil {
			ageDays := now.Sub(release).Hours() / 24
			switch {
			case ageDays >= 0 && ageDays <= 90:
				score += 12
				reasons = append(reasons, "recent_release")
			case ageDays > 90 && ageDays <= 365:
				score += 5
			}
		}
		if seenAt, seen := profile.Recent[movie.ID]; seen {
			age := now.Sub(seenAt)
			switch {
			case age < 7*24*time.Hour:
				score -= 60
				reasons = append(reasons, "seen_recently")
			case age < 30*24*time.Hour:
				score -= 25
				reasons = append(reasons, "seen_recently")
			case age < 90*24*time.Hour:
				score -= 8
			}
		}
		if score < 0 {
			score = 0
		}
		lastRanked := ""
		if !candidate.LastRankedAt.IsZero() {
			lastRanked = candidate.LastRankedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, domain.Recommendation{
			Movie: movie, Score: score, Reasons: reasons,
			RankingScore: candidate.RankingScore, LastRankedAt: lastRanked,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score == out[j].Score {
			return out[i].Movie.UpdatedAt.After(out[j].Movie.UpdatedAt)
		}
		return out[i].Score > out[j].Score
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
