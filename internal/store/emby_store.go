package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"mgb-light/internal/domain"
)

func (s *Store) UpsertEmbyItem(ctx context.Context, item *domain.EmbyItem) error {
	if item == nil || strings.TrimSpace(item.EmbyID) == "" {
		return errors.New("Emby item id is required")
	}
	if item.ID == "" {
		item.ID = stableID("embyitem", item.EmbyID)
	}
	providers, _ := json.Marshal(nonNilStringMap(item.ProviderIDs))
	t := now()
	item.LastSeenAt = t
	item.UpdatedAt = t
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO emby_items(id, emby_id, name, path, code, movie_id,
			provider_ids_json, production_year, premiere_date, date_created,
			last_seen_at, updated_at)
		VALUES($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, $10, $11, $12)
		ON CONFLICT(emby_id) DO UPDATE SET name=excluded.name, path=excluded.path,
			code=COALESCE(NULLIF(excluded.code,''), emby_items.code),
			movie_id=COALESCE(NULLIF(excluded.movie_id,''), emby_items.movie_id),
			provider_ids_json=excluded.provider_ids_json,
			production_year=excluded.production_year, premiere_date=excluded.premiere_date,
			date_created=excluded.date_created, last_seen_at=excluded.last_seen_at,
			updated_at=excluded.updated_at
	`, item.ID, item.EmbyID, item.Name, nullable(item.Path), nullable(item.Code),
		nullable(item.MovieID), string(providers), nullableInt(item.ProductionYear),
		nullable(item.PremiereDate), nullable(item.DateCreated), t, t)
	return mapError(err)
}

func (s *Store) EmbyItemByEmbyID(ctx context.Context, embyID string) (*domain.EmbyItem, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, emby_id, name, coalesce(path,''), coalesce(code,''),
			coalesce(movie_id,''), provider_ids_json::text, coalesce(production_year,0),
			coalesce(premiere_date,''), coalesce(date_created,''), last_seen_at, updated_at
		FROM emby_items WHERE emby_id = $1`, embyID)
	return scanEmbyItem(row)
}

func (s *Store) EmbyInLibrary(ctx context.Context, movieID string) (bool, error) {
	var inLibrary bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM emby_items WHERE movie_id = $1)`, movieID).Scan(&inLibrary)
	if err != nil {
		return false, mapError(err)
	}
	return inLibrary, nil
}

func (s *Store) EmbyItemsForMovie(ctx context.Context, movieID string) ([]domain.EmbyItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, emby_id, name, coalesce(path,''), coalesce(code,''),
			coalesce(movie_id,''), provider_ids_json::text, coalesce(production_year,0),
			coalesce(premiere_date,''), coalesce(date_created,''), last_seen_at, updated_at
		FROM emby_items WHERE movie_id = $1 ORDER BY name, emby_id`, movieID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.EmbyItem{}
	for rows.Next() {
		item, err := scanEmbyItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (s *Store) ListEmbyItems(ctx context.Context, limit int) ([]domain.EmbyItem, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, emby_id, name, coalesce(path,''), coalesce(code,''),
			coalesce(movie_id,''), provider_ids_json::text, coalesce(production_year,0),
			coalesce(premiere_date,''), coalesce(date_created,''), last_seen_at, updated_at
		FROM emby_items ORDER BY updated_at DESC, emby_id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.EmbyItem{}
	for rows.Next() {
		item, err := scanEmbyItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func scanEmbyItem(row rowScanner) (*domain.EmbyItem, error) {
	var item domain.EmbyItem
	var providers string
	if err := row.Scan(&item.ID, &item.EmbyID, &item.Name, &item.Path, &item.Code,
		&item.MovieID, &providers, &item.ProductionYear, &item.PremiereDate,
		&item.DateCreated, &item.LastSeenAt, &item.UpdatedAt); err != nil {
		return nil, mapError(err)
	}
	_ = json.Unmarshal([]byte(providers), &item.ProviderIDs)
	return &item, nil
}

type EmbySyncRun struct {
	ID            string     `json:"id"`
	Status        string     `json:"status"`
	Scanned       int        `json:"scanned"`
	Matched       int        `json:"matched"`
	CreatedMovies int        `json:"created_movies"`
	Error         string     `json:"error,omitempty"`
	StartedAt     time.Time  `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
}

func (s *Store) CreateEmbySyncRun(ctx context.Context, run *EmbySyncRun) error {
	if run.ID == "" {
		run.ID = stableID("embysync", time.Now().UTC().Format(time.RFC3339Nano))
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = now()
	}
	if run.Status == "" {
		run.Status = "running"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO emby_sync_runs(id, status, scanned, matched, created_movies,
			error_text, started_at, finished_at)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8)
	`, run.ID, run.Status, run.Scanned, run.Matched, run.CreatedMovies,
		nullable(run.Error), run.StartedAt.UTC(), run.FinishedAt)
	return mapError(err)
}

func (s *Store) FinishEmbySyncRun(ctx context.Context, run *EmbySyncRun) error {
	var finished any
	if run.FinishedAt != nil {
		finished = run.FinishedAt.UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE emby_sync_runs SET status=$2, scanned=$3, matched=$4,
			created_movies=$5, error_text=$6, finished_at=$7 WHERE id=$1
	`, run.ID, run.Status, run.Scanned, run.Matched, run.CreatedMovies,
		nullable(run.Error), finished)
	return mapError(err)
}

func (s *Store) LatestEmbySync(ctx context.Context) (*EmbySyncRun, error) {
	var run EmbySyncRun
	var errorText sql.NullString
	var finished sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT id, status, scanned, matched, created_movies, error_text, started_at, finished_at
		FROM emby_sync_runs ORDER BY started_at DESC LIMIT 1`,
	).Scan(&run.ID, &run.Status, &run.Scanned, &run.Matched, &run.CreatedMovies,
		&errorText, &run.StartedAt, &finished)
	if err != nil {
		return nil, mapError(err)
	}
	run.Error = errorText.String
	if finished.Valid {
		value := finished.Time
		run.FinishedAt = &value
	}
	return &run, nil
}

func (s *Store) EmbyStats(ctx context.Context) (domain.EmbyStats, error) {
	var stats domain.EmbyStats
	err := s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT count(*) FROM emby_items),
			(SELECT count(DISTINCT movie_id) FROM emby_items WHERE movie_id IS NOT NULL),
			(SELECT count(*) FROM movies),
			(SELECT count(*) FROM movies m WHERE NOT EXISTS (
				SELECT 1 FROM emby_items e WHERE e.movie_id = m.id)),
			(SELECT count(*) FROM emby_items WHERE movie_id IS NULL),
			(SELECT count(*) FROM emby_items WHERE provider_ids_json = '{}'::jsonb),
			(SELECT count(*) FROM emby_items WHERE coalesce(btrim(code),'') = '')
	`).Scan(&stats.Items, &stats.LinkedMovies, &stats.Movies,
		&stats.MoviesWithoutEmby, &stats.ItemsWithoutMovie,
		&stats.ItemsWithoutMetadata, &stats.ItemsWithoutCode)
	if err != nil {
		return stats, err
	}
	if stats.Movies > 0 {
		stats.CoveragePercent = float64(stats.LinkedMovies) * 100 / float64(stats.Movies)
	}
	if latest, err := s.LatestEmbySync(ctx); err == nil && latest.FinishedAt != nil {
		stats.LastSyncAt = latest.FinishedAt
	}
	return stats, nil
}

func nonNilStringMap(values map[string]string) map[string]string {
	if values == nil {
		return map[string]string{}
	}
	return values
}
