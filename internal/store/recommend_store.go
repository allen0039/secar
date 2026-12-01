package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/recommend"
)

func (s *Store) RecordWatchEvent(ctx context.Context, event *domain.WatchEvent) error {
	if event == nil || event.MovieID == "" {
		return ErrNotFound
	}
	if event.EventType == "" {
		event.EventType = "view"
	}
	if event.Weight <= 0 {
		event.Weight = 1
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = now()
	}
	if event.ID == "" {
		event.ID = stableID("watch", event.MovieID, event.EventType,
			event.CreatedAt.Format(time.RFC3339Nano))
	}
	metadata, _ := json.Marshal(nonNilMetadata(event.Metadata))
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO watch_events(id, movie_id, event_type, source, weight, metadata_json, created_at)
		VALUES($1,$2,$3,$4,$5,$6::jsonb,$7)
		ON CONFLICT(id) DO NOTHING
	`, event.ID, event.MovieID, event.EventType, event.Source, event.Weight,
		string(metadata), event.CreatedAt.UTC())
	return mapError(err)
}

func (s *Store) RecommendationSignals(ctx context.Context, days, limit int) ([]recommend.Signal, error) {
	if days <= 0 || days > 730 {
		days = 365
	}
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT movie_id, event_type, weight, created_at
		FROM watch_events
		WHERE created_at >= now() - ($1::int * interval '1 day')
		ORDER BY created_at DESC LIMIT $2`, days, limit)
	if err != nil {
		return nil, err
	}
	// Drain the cursor before looking up movies: MovieByID uses the same pool,
	// so an open cursor plus a per-row query deadlocks at MaxOpenConns.
	type watchEvent struct {
		movieID   string
		eventType string
		weight    float64
		createdAt time.Time
	}
	events := []watchEvent{}
	for rows.Next() {
		var event watchEvent
		if err := rows.Scan(&event.movieID, &event.eventType, &event.weight, &event.createdAt); err != nil {
			rows.Close()
			return nil, err
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	signals := []recommend.Signal{}
	for _, event := range events {
		movie, err := s.MovieByID(ctx, event.movieID)
		if err != nil {
			continue
		}
		signals = append(signals, recommend.Signal{
			Movie: *movie, EventType: event.eventType, Weight: event.weight, CreatedAt: event.createdAt,
		})
	}
	return signals, nil
}

func (s *Store) RecommendationCandidates(ctx context.Context, limit int) ([]recommend.Candidate, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.id, coalesce(m.normalized_code,''), m.title, coalesce(m.description,''),
			coalesce(m.release_date,''), coalesce(m.duration_minutes,0), coalesce(m.rating,0),
			coalesce(m.rating_count,0), coalesce(m.cover_url,''), coalesce(m.maker,''),
			coalesce(m.publisher,''), coalesce(m.series,''), m.metadata_json::text,
			m.created_at, m.updated_at,
			coalesce((
				SELECT max(case when rs.captured_at >= now() - interval '60 days'
					then greatest(0, 101 - re.rank)::double precision else 0 end)
				FROM ranking_entries re
				JOIN ranking_snapshots rs ON rs.id = re.snapshot_id
				WHERE re.movie_id = m.id
			), 0),
			(
				SELECT max(rs.captured_at)
				FROM ranking_entries re
				JOIN ranking_snapshots rs ON rs.id = re.snapshot_id
				WHERE re.movie_id = m.id
			)
		FROM movies m
		ORDER BY coalesce((
			SELECT max(case when rs.captured_at >= now() - interval '60 days'
				then greatest(0, 101 - re.rank)::double precision else 0 end)
			FROM ranking_entries re
			JOIN ranking_snapshots rs ON rs.id = re.snapshot_id
			WHERE re.movie_id = m.id
		), 0) DESC, coalesce(m.rating,0) DESC, m.updated_at DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []recommend.Candidate{}
	for rows.Next() {
		var candidate recommend.Candidate
		movie := &candidate.Movie
		var code, description, release, cover, maker, publisher, series, metadata string
		var duration, ratingCount int
		var rating float64
		var lastRanked sql.NullTime
		if err := rows.Scan(&movie.ID, &code, &movie.Title, &description, &release,
			&duration, &rating, &ratingCount, &cover, &maker, &publisher, &series,
			&metadata, &movie.CreatedAt, &movie.UpdatedAt, &candidate.RankingScore,
			&lastRanked); err != nil {
			return nil, err
		}
		movie.NormalizedCode = code
		movie.Description = description
		movie.ReleaseDate = release
		movie.DurationMinutes = duration
		movie.Rating = rating
		movie.RatingCount = ratingCount
		movie.CoverURL = cover
		movie.Maker = maker
		movie.Publisher = publisher
		movie.Series = series
		decodeMovieMetadata(metadata, movie)
		if lastRanked.Valid {
			candidate.LastRankedAt = lastRanked.Time
		}
		out = append(out, candidate)
	}
	return out, rows.Err()
}

func decodeMovieMetadata(raw string, movie *domain.Movie) {
	if raw == "" {
		return
	}
	var values map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &values) != nil {
		return
	}
	_ = json.Unmarshal(values["directors"], &movie.Directors)
	_ = json.Unmarshal(values["performers"], &movie.Performers)
	_ = json.Unmarshal(values["tags"], &movie.Tags)
	_ = json.Unmarshal(values["parse_warnings"], &movie.ParseWarnings)
	movie.Metadata = make(map[string]any, len(values))
	for key, value := range values {
		var decoded any
		if json.Unmarshal(value, &decoded) == nil {
			movie.Metadata[key] = decoded
		}
	}
}
