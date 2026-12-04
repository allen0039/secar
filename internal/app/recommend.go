package app

import (
	"context"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/recommend"
	"mgb-light/internal/store"
)

// Recommendation history windows. Delivery history is the primary signal, so it
// keeps a longer window than browse history. Both are bounded.
const (
	recommendationDeliveryDays = 730
	recommendationBrowseDays   = 180
	recommendationDeliveryMax  = 1000
	recommendationBrowseMax    = 300

	// How many delivery-derived attribute values may drive candidate
	// preselection. Keep this small: it bounds the affinity SQL predicate.
	recommendationActorKeys  = 24
	recommendationSeriesKeys = 16
	recommendationMakerKeys  = 12
	recommendationTagKeys    = 24
)

// Recommendations ranks the local library for the home and discover pages.
//
// The primary signal is accepted delivery history, read from the existing
// delivery_attempts log. Browse events are only a light auxiliary signal and
// popularity (ranking, rating, release recency) only orders movies without a
// delivery affinity. With no accepted history the previous hot ordering is
// preserved.
func (a *App) Recommendations(ctx context.Context, limit int) ([]domain.Recommendation, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	now := time.Now().UTC()
	deliveries, err := a.Store.RecommendationDeliveryHistory(
		ctx, recommendationDeliveryDays, recommendationDeliveryMax)
	if err != nil {
		return nil, err
	}
	browse, err := a.Store.RecommendationBrowseSignals(
		ctx, recommendationBrowseDays, recommendationBrowseMax)
	if err != nil {
		return nil, err
	}
	profile := recommend.BuildProfile(deliveries, browse, now)

	budget := a.recommendationCandidateBudget(profile)
	candidates, err := a.Store.RecommendationCandidates(
		ctx, profile.DeliveryKeys(recommendationActorKeys, recommendationSeriesKeys,
			recommendationMakerKeys, recommendationTagKeys), budget)
	if err != nil {
		return nil, err
	}
	return recommend.Score(candidates, profile, now, limit), nil
}

// recommendationCandidateBudget keeps the previous pool size when there is no
// delivery history, so the fallback hot list is exactly what it was before. With
// history it adds the affinity pool and the unpushed-deliverable pool.
func (a *App) recommendationCandidateBudget(profile recommend.Profile) store.RecommendationCandidateBudget {
	budget := store.RecommendationCandidateBudget{Popular: 600, Affinity: 0, Deliverable: 0}
	if profile.HasDeliveryHistory() {
		budget.Affinity = 500
		budget.Deliverable = 800
	}
	return budget
}

func (a *App) RecordMovieEvent(ctx context.Context, movieID, eventType, source string, weight float64) (*domain.WatchEvent, error) {
	event := &domain.WatchEvent{
		MovieID: movieID, EventType: eventType, Source: source, Weight: weight,
		CreatedAt: time.Now().UTC(),
	}
	if err := a.Store.RecordWatchEvent(ctx, event); err != nil {
		return nil, err
	}
	return event, nil
}
