package app

import (
	"context"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/recommend"
)

func (a *App) Recommendations(ctx context.Context, limit int) ([]domain.Recommendation, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	signals, err := a.Store.RecommendationSignals(ctx, 365, 500)
	if err != nil {
		return nil, err
	}
	profile := recommend.BuildProfile(signals, time.Now().UTC())
	candidates, err := a.Store.RecommendationCandidates(ctx, 600)
	if err != nil {
		return nil, err
	}
	return recommend.Score(candidates, profile, time.Now().UTC(), limit), nil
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
