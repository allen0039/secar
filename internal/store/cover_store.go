package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"mgb-light/internal/covermeta"
	"mgb-light/internal/domain"
)

// SetMovieCover updates the display value and compatibility metadata. New code
// records provenance through RegisterMovieCoverCandidate and a manual choice
// through SetMovieCoverManual; this method remains for legacy callers and for
// the explicit repair compatibility path.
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
	// Keep the compatibility path usable by the same candidate resolver: a
	// value written here must not be visible as cover_url while being absent
	// from the provenance table.
	source := covermeta.ResolveImageSource(
		metadataString(metadata, "field_authorship", "cover_url"),
		metadataString(metadata, "import", "source_site"),
	)
	if _, err := registerMovieCoverCandidateExec(ctx, s.db, movieID, domain.CoverCandidate{
		Source: source, URL: coverURL, Origin: "auto",
	}); err != nil {
		return err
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

type coverExecer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// maxMovieCoverCandidates bounds the automatic history one movie may keep.
// Daily collection and JavDB refreshes can see a new URL for an already known
// movie; without a ceiling the candidate table and every later ordering pass
// would grow with each generation. Explicit screenshot choices and the saved
// manual candidate are never pruned.
const maxMovieCoverCandidates = 16

// RegisterMovieCoverCandidate records one original cover URL. Registering the
// same source+URL twice is idempotent; a different URL for the same source is a
// different candidate, so a cache built for the old image is never reused.
func (s *Store) RegisterMovieCoverCandidate(ctx context.Context, movieID string, candidate domain.CoverCandidate) (bool, error) {
	return registerMovieCoverCandidateExec(ctx, s.db, movieID, candidate)
}

func registerMovieCoverCandidateExec(ctx context.Context, execer coverExecer, movieID string, candidate domain.CoverCandidate) (bool, error) {
	movieID = strings.TrimSpace(movieID)
	candidate.URL = strings.TrimSpace(candidate.URL)
	if movieID == "" || candidate.URL == "" {
		return false, nil
	}
	if covermeta.ValidateCoverURL(candidate.URL) != nil {
		return false, nil
	}
	source := covermeta.NormalizeSource(candidate.Source)
	candidate.ID = strings.TrimSpace(candidate.ID)
	if candidate.ID == "" {
		candidate.ID = covermeta.CandidateID(source, candidate.URL)
	}
	origin := strings.TrimSpace(candidate.Origin)
	if origin == "" {
		origin = "auto"
	}
	var created bool
	err := execer.QueryRowContext(ctx, `
		INSERT INTO movie_cover_candidates(
			movie_id, candidate_id, source, url, referer, width, height,
			origin, manual_only, created_at, updated_at
		) VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
		ON CONFLICT(movie_id, candidate_id) DO UPDATE SET
			source=excluded.source,
			url=excluded.url,
			referer=COALESCE(NULLIF(excluded.referer, ''), movie_cover_candidates.referer),
			width=CASE WHEN excluded.width > 0 THEN excluded.width ELSE movie_cover_candidates.width END,
			height=CASE WHEN excluded.height > 0 THEN excluded.height ELSE movie_cover_candidates.height END,
			origin=excluded.origin,
			manual_only=movie_cover_candidates.manual_only OR excluded.manual_only,
			updated_at=excluded.updated_at
		RETURNING (xmax = 0)`,
		movieID, candidate.ID, source, candidate.URL, strings.TrimSpace(candidate.Referer),
		candidate.Width, candidate.Height, origin, candidate.ManualOnly, now()).Scan(&created)
	if err != nil {
		return false, mapError(err)
	}
	if _, err := execer.ExecContext(ctx, `
		DELETE FROM movie_cover_candidates
		WHERE movie_id = $1
			AND manual_only = false
			AND candidate_id <> COALESCE(
				(SELECT manual_candidate_id FROM movie_cover_state WHERE movie_id = $1), ''
			)
			AND candidate_id NOT IN (
				-- Keep the newest history overall...
				(SELECT candidate_id FROM movie_cover_candidates
				 WHERE movie_id = $1 AND manual_only = false
				 ORDER BY created_at DESC, candidate_id DESC
				 LIMIT $2)
				UNION
				-- ...and one fallback for every source, so a burst of one
				-- source's generations can never evict another source's last
				-- usable image (the manual choice is excluded above).
				(SELECT DISTINCT ON (source) candidate_id FROM movie_cover_candidates
				 WHERE movie_id = $1 AND manual_only = false
				 ORDER BY source ASC, created_at DESC, candidate_id DESC)
			)`, movieID, maxMovieCoverCandidates); err != nil {
		return created, mapError(err)
	}
	return created, nil
}

// MovieCoverCandidates returns every registered candidate for one movie. The
// list is small (one per source and a bounded screenshot set).
func (s *Store) MovieCoverCandidates(ctx context.Context, movieID string) ([]domain.CoverCandidate, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT candidate_id, movie_id, source, url, referer, width, height,
			origin, manual_only, created_at
		FROM movie_cover_candidates
		WHERE movie_id = $1
		ORDER BY created_at ASC, candidate_id ASC`, movieID)
	if err != nil {
		return nil, mapError(err)
	}
	defer rows.Close()
	out := []domain.CoverCandidate{}
	for rows.Next() {
		var candidate domain.CoverCandidate
		if err := rows.Scan(&candidate.ID, &candidate.MovieID, &candidate.Source,
			&candidate.URL, &candidate.Referer, &candidate.Width, &candidate.Height,
			&candidate.Origin, &candidate.ManualOnly, &candidate.CreatedAt); err != nil {
			return nil, mapError(err)
		}
		out = append(out, candidate)
	}
	return out, rows.Err()
}

// MovieCoverCandidate returns exactly one registered candidate, or ErrNotFound.
func (s *Store) MovieCoverCandidate(ctx context.Context, movieID, candidateID string) (*domain.CoverCandidate, error) {
	var candidate domain.CoverCandidate
	err := s.db.QueryRowContext(ctx, `
		SELECT candidate_id, movie_id, source, url, referer, width, height,
			origin, manual_only, created_at
		FROM movie_cover_candidates
		WHERE movie_id = $1 AND candidate_id = $2`, movieID, candidateID).
		Scan(&candidate.ID, &candidate.MovieID, &candidate.Source, &candidate.URL,
			&candidate.Referer, &candidate.Width, &candidate.Height, &candidate.Origin,
			&candidate.ManualOnly, &candidate.CreatedAt)
	if err != nil {
		return nil, mapError(err)
	}
	return &candidate, nil
}

// MovieCoverState returns the saved selection. A missing row is an automatic
// selection with version zero rather than an error.
func (s *Store) MovieCoverState(ctx context.Context, movieID string) (domain.CoverState, error) {
	var state domain.CoverState
	var manual sql.NullString
	var updated time.Time
	var manualAt sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT movie_id, manual_candidate_id, version, updated_at, manual_updated_at
		FROM movie_cover_state WHERE movie_id = $1`, movieID).
		Scan(&state.MovieID, &manual, &state.Version, &updated, &manualAt)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.CoverState{MovieID: movieID}, nil
	}
	if err != nil {
		return domain.CoverState{}, mapError(err)
	}
	state.MovieID = movieID
	state.ManualCandidateID = manual.String
	state.UpdatedAt = updated
	if manualAt.Valid {
		value := manualAt.Time
		state.ManualUpdatedAt = &value
	}
	return state, nil
}

// SetMovieCoverManual pins one registered candidate. The candidate must belong
// to the same movie, which is what stops a client from naming an arbitrary URL
// or another movie's cover.
func (s *Store) SetMovieCoverManual(ctx context.Context, movieID, candidateID string) (int64, error) {
	if _, err := s.MovieCoverCandidate(ctx, movieID, candidateID); err != nil {
		return 0, err
	}
	var version int64
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO movie_cover_state(movie_id, manual_candidate_id, version, updated_at, manual_updated_at)
		VALUES($1, $2, 1, $3, $3)
		ON CONFLICT(movie_id) DO UPDATE SET
			manual_candidate_id=excluded.manual_candidate_id,
			version=movie_cover_state.version + 1,
			updated_at=excluded.updated_at,
			manual_updated_at=excluded.manual_updated_at
		RETURNING version`, movieID, candidateID, now()).Scan(&version)
	if err != nil {
		return 0, mapError(err)
	}
	return version, nil
}

// ClearMovieCoverManual restores automatic precedence while bumping the
// version so the console reloads the chosen image immediately.
func (s *Store) ClearMovieCoverManual(ctx context.Context, movieID string) (int64, error) {
	var version int64
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO movie_cover_state(movie_id, manual_candidate_id, version, updated_at)
		VALUES($1, NULL, 1, $2)
		ON CONFLICT(movie_id) DO UPDATE SET
			manual_candidate_id=NULL,
			version=movie_cover_state.version + 1,
			updated_at=excluded.updated_at
		RETURNING version`, movieID, now()).Scan(&version)
	if err != nil {
		return 0, mapError(err)
	}
	return version, nil
}

// SetMovieCoverManualIfVersion pins one candidate only when the console saw
// the same version it is replacing. A stale dialog therefore cannot overwrite
// a newer manual choice made in another tab, and the caller can reload the
// current view instead of reporting a false success. A nil expected keeps the
// unconditional behaviour for older API clients.
func (s *Store) SetMovieCoverManualIfVersion(ctx context.Context, movieID, candidateID string, expected *int64) (int64, error) {
	if expected == nil {
		return s.SetMovieCoverManual(ctx, movieID, candidateID)
	}
	if _, err := s.MovieCoverCandidate(ctx, movieID, candidateID); err != nil {
		return 0, err
	}
	return s.updateCoverState(ctx, movieID, &candidateID, expected)
}

// ClearMovieCoverManualIfVersion restores automatic precedence under the same
// optimistic version check as an explicit selection.
func (s *Store) ClearMovieCoverManualIfVersion(ctx context.Context, movieID string, expected *int64) (int64, error) {
	if expected == nil {
		return s.ClearMovieCoverManual(ctx, movieID)
	}
	return s.updateCoverState(ctx, movieID, nil, expected)
}

// updateCoverState serialises one state change so a read-then-write race
// cannot apply an outdated selection. The advisory lock is keyed by the movie
// and released with the transaction.
func (s *Store) updateCoverState(ctx context.Context, movieID string, candidateID *string, expected *int64) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, mapError(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "movie-cover:"+movieID); err != nil {
		return 0, mapError(err)
	}
	var current int64
	err = tx.QueryRowContext(ctx, `SELECT version FROM movie_cover_state WHERE movie_id = $1`, movieID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		current = 0
	} else if err != nil {
		return 0, mapError(err)
	}
	if expected != nil && *expected != current {
		return 0, ErrConflict
	}
	var version int64
	if candidateID != nil {
		err = tx.QueryRowContext(ctx, `
			INSERT INTO movie_cover_state(movie_id, manual_candidate_id, version, updated_at, manual_updated_at)
			VALUES($1, $2, 1, $3, $3)
			ON CONFLICT(movie_id) DO UPDATE SET
				manual_candidate_id=excluded.manual_candidate_id,
				version=movie_cover_state.version + 1,
				updated_at=excluded.updated_at,
				manual_updated_at=excluded.manual_updated_at
			RETURNING version`, movieID, *candidateID, now()).Scan(&version)
	} else {
		err = tx.QueryRowContext(ctx, `
			INSERT INTO movie_cover_state(movie_id, manual_candidate_id, version, updated_at)
			VALUES($1, NULL, 1, $2)
			ON CONFLICT(movie_id) DO UPDATE SET
				manual_candidate_id=NULL,
				version=movie_cover_state.version + 1,
				updated_at=excluded.updated_at
			RETURNING version`, movieID, now()).Scan(&version)
	}
	if err != nil {
		return 0, mapError(err)
	}
	if err := tx.Commit(); err != nil {
		return 0, mapError(err)
	}
	return version, nil
}

// BumpMovieCoverVersion invalidates the console's cached current cover after a
// candidate refresh without changing the saved manual choice.
func (s *Store) BumpMovieCoverVersion(ctx context.Context, movieID string) (int64, error) {
	var version int64
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO movie_cover_state(movie_id, version, updated_at)
		VALUES($1, 2, $2)
		ON CONFLICT(movie_id) DO UPDATE SET
			version=movie_cover_state.version + 1,
			updated_at=excluded.updated_at
		RETURNING version`, movieID, now()).Scan(&version)
	if err != nil {
		return 0, mapError(err)
	}
	return version, nil
}

// normalizeCoverSource is kept for call sites in this package that predate the
// shared covermeta rules.
func normalizeCoverSource(source string) string { return covermeta.NormalizeSource(source) }
