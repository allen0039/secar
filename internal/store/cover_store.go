package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"mgb-light/internal/domain"
)

func (s *Store) SetMovieCover(ctx context.Context, movieID, coverURL string, metadata map[string]any) error {
	if strings.TrimSpace(movieID) == "" || strings.TrimSpace(coverURL) == "" {
		return errors.New("movie id and cover URL are required")
	}
	encoded, _ := json.Marshal(nonNilMetadata(metadata))
	result, err := s.db.ExecContext(ctx, `
		UPDATE movies SET cover_url=$2, metadata_json=metadata_json || $3::jsonb, updated_at=$4
		WHERE id=$1`, movieID, coverURL, string(encoded), now())
	if err != nil {
		return mapError(err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// MoviesNeedingCover includes missing covers and legacy remote covers that have
// not yet been mirrored locally.
func (s *Store) MoviesNeedingCover(ctx context.Context, limit int) ([]domain.Movie, error) {
	if limit <= 0 || limit > 5000 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, coalesce(normalized_code,''), title, coalesce(release_date,''), coalesce(cover_url,'')
		FROM movies
		WHERE coalesce(btrim(cover_url),'') = '' OR cover_url LIKE 'http%'
		ORDER BY updated_at DESC, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Movie{}
	for rows.Next() {
		var movie domain.Movie
		if err := rows.Scan(&movie.ID, &movie.NormalizedCode, &movie.Title,
			&movie.ReleaseDate, &movie.CoverURL); err != nil {
			return nil, err
		}
		out = append(out, movie)
	}
	return out, rows.Err()
}
