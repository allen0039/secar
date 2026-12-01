package store

import (
	"context"
	"strings"

	"mgb-light/internal/domain"
)

const unscrapedMoviePredicate = `
	coalesce(btrim(cover_url), '') = ''
	OR coalesce(btrim(description), '') = ''
	OR CASE WHEN jsonb_typeof(metadata_json->'performers') = 'array'
		THEN jsonb_array_length(metadata_json->'performers') ELSE 0 END = 0
	OR coalesce(btrim(maker), '') = ''
`

func (s *Store) ScrapeStats(ctx context.Context) (domain.ScrapeStats, error) {
	var stats domain.ScrapeStats
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*),
			count(*) FILTER (WHERE NOT (`+unscrapedMoviePredicate+`)),
			count(*) FILTER (WHERE `+unscrapedMoviePredicate+`),
			count(*) FILTER (WHERE coalesce(btrim(cover_url), '') = ''),
			count(*) FILTER (WHERE coalesce(btrim(description), '') = ''),
			count(*) FILTER (WHERE CASE WHEN jsonb_typeof(metadata_json->'performers') = 'array'
				THEN jsonb_array_length(metadata_json->'performers') ELSE 0 END = 0),
			count(*) FILTER (WHERE coalesce(btrim(maker), '') = ''),
			count(*) FILTER (WHERE coalesce(btrim(normalized_code), '') = '')
		FROM movies
	`).Scan(
		&stats.Movies, &stats.Complete, &stats.Unscraped, &stats.MissingCover,
		&stats.MissingDescription, &stats.MissingPerformers, &stats.MissingMaker,
		&stats.MissingCode,
	)
	if err != nil {
		return stats, err
	}
	if stats.Movies > 0 {
		stats.ScrapeCompleteRatio = float64(stats.Complete) * 100 / float64(stats.Movies)
	}
	return stats, nil
}

func (s *Store) UnscrapedMovies(ctx context.Context, limit int) ([]domain.Movie, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, normalized_code, title, description, release_date, duration_minutes,
			rating, rating_count, cover_url, maker, publisher, series, metadata_json::text,
			created_at, updated_at
		FROM movies
		WHERE `+unscrapedMoviePredicate+`
		ORDER BY updated_at DESC, id
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Movie{}
	for rows.Next() {
		movie, err := scanMovie(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *movie)
	}
	return out, rows.Err()
}

func IsUnscraped(movie domain.Movie) bool {
	return strings.TrimSpace(movie.CoverURL) == "" ||
		strings.TrimSpace(movie.Description) == "" ||
		len(movie.Performers) == 0 ||
		strings.TrimSpace(movie.Maker) == ""
}
