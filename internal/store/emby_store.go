package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/domain"
)

const embyItemColumns = `id, emby_id, name, coalesce(path,''), coalesce(code,''),
	coalesce(movie_id,''), coalesce(library_id,''), provider_ids_json::text,
	coalesce(production_year,0), coalesce(premiere_date,''), coalesce(date_created,''),
	media_sources_json::text, tags_json::text, genres_json::text, version_tier,
	version_profile_json::text, is_strm, file_size, coalesce(content_fingerprint,''),
	coalesce(status,'active'), removed_at, coalesce(removal_cause,''),
	coalesce(last_sync_run_id,''), last_seen_at, updated_at,
	coalesce(connection_fingerprint,'')`

func (s *Store) UpsertEmbyItem(ctx context.Context, item *domain.EmbyItem) error {
	_, err := s.upsertEmbyItem(ctx, item, nil)
	return err
}

// UpsertEmbyItemScanned persists an item observed by a running scan unless a
// webhook already changed the row after the scan started. The guard prevents a
// stale page from undoing a concurrent removal (or update), and the returned
// bool reports whether the scan snapshot was actually applied.
func (s *Store) UpsertEmbyItemScanned(ctx context.Context, item *domain.EmbyItem, scanStartedAt time.Time) (bool, error) {
	if scanStartedAt.IsZero() {
		return s.upsertEmbyItem(ctx, item, nil)
	}
	return s.upsertEmbyItem(ctx, item, &scanStartedAt)
}

func (s *Store) upsertEmbyItem(ctx context.Context, item *domain.EmbyItem, scanStartedAt *time.Time) (bool, error) {
	if item == nil || strings.TrimSpace(item.EmbyID) == "" {
		return false, errors.New("Emby item id is required")
	}
	if item.ID == "" {
		item.ID = stableID("embyitem", item.EmbyID)
	}
	if strings.TrimSpace(item.Status) == "" {
		item.Status = "active"
	}
	providers, _ := json.Marshal(nonNilStringMap(item.ProviderIDs))
	mediaSources, _ := json.Marshal(nonNilMediaSources(item.MediaSources))
	tags, _ := json.Marshal(nonNilStrings(item.Tags))
	genres, _ := json.Marshal(nonNilStrings(item.Genres))
	profile, _ := json.Marshal(nonNilMap(item.VersionProfile))
	t := now()
	item.LastSeenAt = t
	item.UpdatedAt = t
	var scanStart any
	if scanStartedAt != nil {
		scanStart = scanStartedAt.UTC()
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO emby_items(id, emby_id, name, path, code, movie_id, library_id,
			provider_ids_json, production_year, premiere_date, date_created,
			media_sources_json, tags_json, genres_json, version_tier, version_profile_json,
			is_strm, file_size, content_fingerprint, status, removed_at, removal_cause,
			last_sync_run_id, last_seen_at, updated_at, connection_fingerprint)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, $10, $11, $12::jsonb,
			$13::jsonb, $14::jsonb, $15, $16::jsonb, $17, $18, $19, 'active', NULL, '',
			$20, $21, $22, $23)
		ON CONFLICT(emby_id) DO UPDATE SET name=excluded.name, path=excluded.path,
			-- A row recorded by a different connection must not merge the other
			-- server's actionable data (movie link, library, version, media
			-- sources) into this observation. Overwrite those fields with this
			-- connection's values instead. Rows written by older builds have an
			-- empty connection_fingerprint; they are treated the same way on the
			-- first observation by the current connection, then re-linked from
			-- this payload.
			code=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.code
				ELSE COALESCE(NULLIF(excluded.code,''), emby_items.code) END,
			movie_id=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.movie_id
				ELSE COALESCE(NULLIF(excluded.movie_id,''), emby_items.movie_id) END,
			library_id=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.library_id
				ELSE COALESCE(NULLIF(excluded.library_id,''), emby_items.library_id) END,
			provider_ids_json=excluded.provider_ids_json,
			production_year=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.production_year
				ELSE COALESCE(excluded.production_year, emby_items.production_year) END,
			premiere_date=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.premiere_date
				ELSE COALESCE(NULLIF(excluded.premiere_date,''), emby_items.premiere_date) END,
			date_created=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.date_created
				ELSE COALESCE(NULLIF(excluded.date_created,''), emby_items.date_created) END,
			media_sources_json=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.media_sources_json
				WHEN excluded.media_sources_json = '[]'::jsonb
				THEN emby_items.media_sources_json ELSE excluded.media_sources_json END,
			tags_json=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.tags_json
				WHEN excluded.tags_json = '[]'::jsonb
				THEN emby_items.tags_json ELSE excluded.tags_json END,
			genres_json=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.genres_json
				WHEN excluded.genres_json = '[]'::jsonb
				THEN emby_items.genres_json ELSE excluded.genres_json END,
			version_tier=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.version_tier
				WHEN excluded.version_tier > 0
				THEN excluded.version_tier ELSE emby_items.version_tier END,
			version_profile_json=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.version_profile_json
				WHEN excluded.version_profile_json = '{}'::jsonb
				THEN emby_items.version_profile_json ELSE excluded.version_profile_json END,
			is_strm=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.is_strm
				ELSE excluded.is_strm OR emby_items.is_strm END,
			file_size=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.file_size
				WHEN excluded.file_size > 0
				THEN excluded.file_size ELSE emby_items.file_size END,
			content_fingerprint=CASE WHEN excluded.connection_fingerprint <> ''
					AND excluded.connection_fingerprint IS DISTINCT FROM emby_items.connection_fingerprint
				THEN excluded.content_fingerprint
				ELSE COALESCE(NULLIF(excluded.content_fingerprint,''), emby_items.content_fingerprint) END,
			connection_fingerprint=COALESCE(NULLIF(excluded.connection_fingerprint,''), emby_items.connection_fingerprint),
			status='active', removed_at=NULL, removal_cause='',
			last_sync_run_id=COALESCE(NULLIF(excluded.last_sync_run_id,''), emby_items.last_sync_run_id),
			last_seen_at=excluded.last_seen_at, updated_at=excluded.updated_at
		WHERE $24::timestamptz IS NULL
			OR emby_items.last_sync_run_id = $20
			OR emby_items.updated_at < $24
	`, item.ID, item.EmbyID, item.Name, nullable(item.Path), nullable(item.Code),
		nullable(item.MovieID), item.LibraryID, string(providers), nullableInt(item.ProductionYear),
		nullable(item.PremiereDate), nullable(item.DateCreated), string(mediaSources),
		string(tags), string(genres), item.VersionTier, string(profile), item.IsStrm,
		item.FileSize, item.ContentFingerprint, item.LastSyncRunID, t, t,
		item.ConnectionFingerprint, scanStart)
	if err != nil {
		return false, mapError(err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, mapError(err)
	}
	return affected > 0, nil
}

func (s *Store) EmbyItemByEmbyID(ctx context.Context, embyID string) (*domain.EmbyItem, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+embyItemColumns+` FROM emby_items WHERE emby_id = $1`, embyID)
	return scanEmbyItem(row)
}

// EmbyInLibrary reports whether the movie has an active Emby item. Removed
// items stay in the table as history but never count as library membership.
func (s *Store) EmbyInLibrary(ctx context.Context, movieID string) (bool, error) {
	var inLibrary bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM emby_items WHERE movie_id = $1 AND status = 'active')`, movieID).Scan(&inLibrary)
	if err != nil {
		return false, mapError(err)
	}
	return inLibrary, nil
}

// EmbyItemsForMovie returns every active snapshot for a movie regardless of
// which Emby connection observed it. This is the historical/console view only;
// operational decisions must use EmbyItemsForMovieInScope so a previous
// server's library cannot suppress a download or authorize a cleanup.
func (s *Store) EmbyItemsForMovie(ctx context.Context, movieID string) ([]domain.EmbyItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+embyItemColumns+` FROM emby_items
		WHERE movie_id = $1 AND status = 'active' ORDER BY name, emby_id`, movieID)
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

// EmbyItemsForMovieInScope returns active items linked to the movie that were
// observed by the given connection and live inside the monitored library scope.
// An empty fingerprint returns no rows: rows from a legacy build without a
// fingerprint are not attributable to the current connection until a scan or
// webhook re-observes them. An empty library list means the whole server is in
// scope.
func (s *Store) EmbyItemsForMovieInScope(ctx context.Context, movieID, connectionFingerprint string, libraryIDs []string) ([]domain.EmbyItem, error) {
	connectionFingerprint = strings.TrimSpace(connectionFingerprint)
	if connectionFingerprint == "" {
		return nil, nil
	}
	scope, scopeArgs := embyScopePredicate(libraryIDs, 3)
	args := append([]any{movieID, connectionFingerprint}, scopeArgs...)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+embyItemColumns+` FROM emby_items
		WHERE movie_id = $1 AND status = 'active' AND connection_fingerprint = $2 AND `+scope+`
		ORDER BY name, emby_id`, args...)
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

// EmbyInLibraryInScope is the connection-aware membership check.
func (s *Store) EmbyInLibraryInScope(ctx context.Context, movieID, connectionFingerprint string, libraryIDs []string) (bool, error) {
	connectionFingerprint = strings.TrimSpace(connectionFingerprint)
	if connectionFingerprint == "" {
		return false, nil
	}
	scope, scopeArgs := embyScopePredicate(libraryIDs, 3)
	args := append([]any{movieID, connectionFingerprint}, scopeArgs...)
	var inLibrary bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM emby_items WHERE movie_id = $1 AND status = 'active'
			AND connection_fingerprint = $2 AND `+scope+`)`, args...).Scan(&inLibrary)
	if err != nil {
		return false, mapError(err)
	}
	return inLibrary, nil
}

// ListEmbyItemsInScope lists active items for the given connection and library
// scope. Like the movie reads, an empty fingerprint yields nothing.
func (s *Store) ListEmbyItemsInScope(ctx context.Context, connectionFingerprint string, libraryIDs []string, limit int) ([]domain.EmbyItem, error) {
	connectionFingerprint = strings.TrimSpace(connectionFingerprint)
	if connectionFingerprint == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	scope, scopeArgs := embyScopePredicate(libraryIDs, 2)
	args := append([]any{connectionFingerprint}, scopeArgs...)
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+embyItemColumns+` FROM emby_items
		WHERE status = 'active' AND connection_fingerprint = $1 AND `+scope+`
		ORDER BY updated_at DESC, emby_id LIMIT $`+strconv.Itoa(len(args)), args...)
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
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+embyItemColumns+` FROM emby_items
		WHERE status = 'active' ORDER BY updated_at DESC, emby_id LIMIT $1`, limit)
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
	var providers, mediaSources, tags, genres, profile string
	var removedAt sql.NullTime
	if err := row.Scan(&item.ID, &item.EmbyID, &item.Name, &item.Path, &item.Code,
		&item.MovieID, &item.LibraryID, &providers, &item.ProductionYear, &item.PremiereDate,
		&item.DateCreated, &mediaSources, &tags, &genres, &item.VersionTier, &profile,
		&item.IsStrm, &item.FileSize, &item.ContentFingerprint, &item.Status, &removedAt,
		&item.RemovalCause, &item.LastSyncRunID, &item.LastSeenAt, &item.UpdatedAt,
		&item.ConnectionFingerprint); err != nil {
		return nil, mapError(err)
	}
	if removedAt.Valid {
		value := removedAt.Time
		item.RemovedAt = &value
	}
	_ = json.Unmarshal([]byte(providers), &item.ProviderIDs)
	_ = json.Unmarshal([]byte(mediaSources), &item.MediaSources)
	_ = json.Unmarshal([]byte(tags), &item.Tags)
	_ = json.Unmarshal([]byte(genres), &item.Genres)
	_ = json.Unmarshal([]byte(profile), &item.VersionProfile)
	return &item, nil
}

// MarkEmbyItemsRemovedExcept marks every active item in the scanned library
// scope that was not touched by syncRunID as removed. A partial scan or an
// unknown library scope must never reach this method: it would look like the
// whole library disappeared. Items updated after the scan started are left
// alone so a concurrent webhook arrival is never undone by a stale snapshot.
func (s *Store) MarkEmbyItemsRemovedExcept(ctx context.Context, syncRunID string, libraryIDs []string, startedAt time.Time, at time.Time, defaultCause string) ([]domain.EmbyItem, error) {
	return s.MarkEmbyItemsRemovedExceptForConnection(ctx, syncRunID, libraryIDs, "", startedAt, at, defaultCause)
}

// MarkEmbyItemsRemovedExceptForConnection additionally requires that the
// current Emby connection observed each candidate. Items recorded by an older
// server/account are never deleted just because the new connection did not
// see them.
func (s *Store) MarkEmbyItemsRemovedExceptForConnection(ctx context.Context, syncRunID string, libraryIDs []string, connectionFingerprint string, startedAt time.Time, at time.Time, defaultCause string) ([]domain.EmbyItem, error) {
	if strings.TrimSpace(defaultCause) == "" {
		defaultCause = "user_deleted"
	}
	scope, scopeArgs := embyScopePredicate(libraryIDs, 6)
	args := append([]any{syncRunID, at.UTC(), defaultCause, startedAt.UTC(), strings.TrimSpace(connectionFingerprint)}, scopeArgs...)
	rows, err := s.db.QueryContext(ctx, `
		UPDATE emby_items SET status='removed', removed_at=$2, removal_cause=$3, updated_at=$2
		WHERE status = 'active' AND (last_sync_run_id = '' OR last_sync_run_id <> $1)
			AND updated_at < $4 AND ($5 = '' OR connection_fingerprint = $5) AND `+scope+`
		RETURNING `+embyItemColumns, args...)
	if err != nil {
		return nil, mapError(err)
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

func (s *Store) MarkEmbyItemRemoved(ctx context.Context, embyID, cause string, at time.Time) (*domain.EmbyItem, error) {
	if strings.TrimSpace(cause) == "" {
		cause = "user_deleted"
	}
	row := s.db.QueryRowContext(ctx, `
		UPDATE emby_items SET status='removed', removed_at=$2, removal_cause=$3, updated_at=$2
		WHERE emby_id = $1 AND status = 'active'
		RETURNING `+embyItemColumns, embyID, at.UTC(), cause)
	return scanEmbyItem(row)
}

// MarkEmbyItemRemovedForConnection marks an item removed only when it still
// belongs to the connection that observed it. Callers that operate from a bound
// snapshot (upgrade cleanup) must not be able to affect a same-id row that a
// different server/account has since claimed.
func (s *Store) MarkEmbyItemRemovedForConnection(ctx context.Context, embyID, connectionFingerprint, cause string, at time.Time) (*domain.EmbyItem, error) {
	if strings.TrimSpace(connectionFingerprint) == "" {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(cause) == "" {
		cause = "user_deleted"
	}
	row := s.db.QueryRowContext(ctx, `
		UPDATE emby_items SET status='removed', removed_at=$2, removal_cause=$3, updated_at=$2
		WHERE emby_id = $1 AND status = 'active' AND connection_fingerprint = $4
		RETURNING `+embyItemColumns, embyID, at.UTC(), cause,
		strings.TrimSpace(connectionFingerprint))
	return scanEmbyItem(row)
}

// SetEmbyItemRemovalCause refines the cause recorded by the bulk removal path
// when the caller later recognizes an expected upgrade cleanup.
func (s *Store) SetEmbyItemRemovalCause(ctx context.Context, embyID, cause string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE emby_items SET removal_cause=$2 WHERE emby_id=$1`, embyID, cause)
	return mapError(err)
}

func (s *Store) ActiveEmbyItemCount(ctx context.Context) (int, error) {
	return s.ActiveEmbyItemCountForConnection(ctx, "", nil)
}

// ActiveEmbyItemCountForConnection counts the denominator for the anomalous
// decrease guard. It must use the same connection and library scope as the
// scan; a global count is diluted by unmonitored libraries and hides a real
// loss inside the monitored scope.
func (s *Store) ActiveEmbyItemCountForConnection(ctx context.Context, connectionFingerprint string, libraryIDs []string) (int, error) {
	scope, scopeArgs := embyScopePredicate(libraryIDs, 2)
	args := append([]any{strings.TrimSpace(connectionFingerprint)}, scopeArgs...)
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM emby_items
		WHERE status='active' AND ($1 = '' OR connection_fingerprint = $1) AND `+scope,
		args...).Scan(&count)
	return count, mapError(err)
}

func (s *Store) InsertEmbyEvent(ctx context.Context, event *domain.EmbyEvent) error {
	if event == nil || strings.TrimSpace(event.EventType) == "" {
		return errors.New("Emby event type is required")
	}
	if event.ID == "" {
		event.ID = stableID("embyevent", event.EmbyID, event.EventType,
			event.CreatedAt.UTC().Format(time.RFC3339Nano), event.Cause)
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = now()
	}
	details, _ := json.Marshal(nonNilMap(event.Details))
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO emby_events(id, emby_id, movie_id, code, event_type, source, cause,
			path, old_tier, new_tier, details_json, created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::jsonb,$12)
	`, event.ID, event.EmbyID, nullable(event.MovieID), nullable(event.Code), event.EventType,
		event.Source, event.Cause, nullable(event.Path), event.OldTier, event.NewTier,
		string(details), event.CreatedAt.UTC())
	return mapError(err)
}

func (s *Store) ListEmbyEvents(ctx context.Context, limit int) ([]domain.EmbyEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, emby_id, coalesce(movie_id,''), coalesce(code,''), event_type,
			source, cause, coalesce(path,''), old_tier, new_tier, details_json::text, created_at
		FROM emby_events ORDER BY created_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.EmbyEvent{}
	for rows.Next() {
		var event domain.EmbyEvent
		var details string
		if err := rows.Scan(&event.ID, &event.EmbyID, &event.MovieID, &event.Code,
			&event.EventType, &event.Source, &event.Cause, &event.Path, &event.OldTier,
			&event.NewTier, &details, &event.CreatedAt); err != nil {
			return nil, mapError(err)
		}
		_ = json.Unmarshal([]byte(details), &event.Details)
		out = append(out, event)
	}
	return out, rows.Err()
}

func (s *Store) UpdateEmbyItemTierByCode(ctx context.Context, code string, tier int, profile map[string]any) error {
	encoded, _ := json.Marshal(nonNilMap(profile))
	_, err := s.db.ExecContext(ctx, `
		UPDATE emby_items SET version_tier=$2, version_profile_json=$3::jsonb, updated_at=$4
		WHERE upper(btrim(code)) = upper(btrim($1)) AND status='active'`,
		code, tier, string(encoded), now())
	return mapError(err)
}

func (s *Store) UpdateEmbyItemTierByMovie(ctx context.Context, movieID string, tier int, profile map[string]any) error {
	encoded, _ := json.Marshal(nonNilMap(profile))
	_, err := s.db.ExecContext(ctx, `
		UPDATE emby_items SET version_tier=$2, version_profile_json=$3::jsonb, updated_at=$4
		WHERE movie_id=$1 AND status='active'`, movieID, tier, string(encoded), now())
	return mapError(err)
}

type EmbySyncRun struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	Scanned       int    `json:"scanned"`
	Matched       int    `json:"matched"`
	CreatedMovies int    `json:"created_movies"`
	AddedItems    int    `json:"added_items"`
	UpdatedItems  int    `json:"updated_items"`
	RemovedItems  int    `json:"removed_items"`
	// LibraryIDs is the scope this reconciliation fully scanned. A partial run
	// records only the libraries that completed.
	LibraryIDs []string `json:"library_ids,omitempty"`
	// ScopeKnown separates a run that intentionally scanned all libraries
	// (LibraryIDs empty) from a legacy row whose scope was never recorded.
	ScopeKnown bool `json:"scope_known"`
	// ConnectionFingerprint identifies the Emby connection (URL, credentials
	// and user) this run scanned. An empty value is a legacy run and can never
	// serve as a deletion baseline for a current connection.
	ConnectionFingerprint string `json:"-"`
	// ConfigGeneration is the operational Emby configuration period that
	// produced the run. A scan only proves absence for the exact period it was
	// started in, so switching connection A→B→A cannot reuse A's old scan.
	ConfigGeneration int64 `json:"-"`
	// TrustedBaseline marks a complete, non-anomalous scan: no failed library,
	// no cancellation, no configuration change, and no implausible empty or
	// mass-removal result. Only these rows may make an empty scoped read mean
	// "confirmed absent".
	TrustedBaseline bool       `json:"-"`
	Error           string     `json:"error,omitempty"`
	StartedAt       time.Time  `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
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
	libraryIDs, _ := json.Marshal(nonNilStringSlice(run.LibraryIDs))
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO emby_sync_runs(id, status, scanned, matched, created_movies,
			added_items, updated_items, removed_items, error_text, started_at, finished_at,
			library_ids_json, library_scope_known, connection_fingerprint,
			config_generation, scope_key, trusted_baseline)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb, $13, $14, $15, $16, $17)
	`, run.ID, run.Status, run.Scanned, run.Matched, run.CreatedMovies,
		run.AddedItems, run.UpdatedItems, run.RemovedItems, nullable(run.Error),
		run.StartedAt.UTC(), run.FinishedAt, string(libraryIDs), run.ScopeKnown,
		strings.TrimSpace(run.ConnectionFingerprint), run.ConfigGeneration,
		EmbyScopeKey(run.LibraryIDs), run.TrustedBaseline)
	return mapError(err)
}

func (s *Store) FinishEmbySyncRun(ctx context.Context, run *EmbySyncRun) error {
	var finished any
	if run.FinishedAt != nil {
		finished = run.FinishedAt.UTC()
	}
	libraryIDs, _ := json.Marshal(nonNilStringSlice(run.LibraryIDs))
	_, err := s.db.ExecContext(ctx, `
		UPDATE emby_sync_runs SET status=$2, scanned=$3, matched=$4,
			created_movies=$5, added_items=$6, updated_items=$7, removed_items=$8,
			error_text=$9, finished_at=$10, library_ids_json=$11::jsonb,
			library_scope_known=$12, connection_fingerprint=$13,
			config_generation=$14, scope_key=$15, trusted_baseline=$16 WHERE id=$1
	`, run.ID, run.Status, run.Scanned, run.Matched, run.CreatedMovies,
		run.AddedItems, run.UpdatedItems, run.RemovedItems, nullable(run.Error),
		finished, string(libraryIDs), run.ScopeKnown,
		strings.TrimSpace(run.ConnectionFingerprint), run.ConfigGeneration,
		EmbyScopeKey(run.LibraryIDs), run.TrustedBaseline)
	return mapError(err)
}

// EmbyScopeKey canonicalizes a library scope for storage and indexed lookup. An
// empty scope (scan every library) is distinct from a legacy row whose scope
// was never recorded, because those rows keep the empty key but are not
// trusted baselines.
func EmbyScopeKey(libraryIDs []string) string {
	set := normalizedStringSet(libraryIDs)
	if len(set) == 0 {
		return ""
	}
	values := make([]string, 0, len(set))
	for value := range set {
		values = append(values, value)
	}
	sort.Strings(values)
	return strings.Join(values, "\x1f")
}

// HasTrustedEmbyBaseline reports whether one complete, trustworthy scan exists
// for exactly this connection, configuration generation and library scope.
// Until it does, an empty scoped read means "not yet observed", not "confirmed
// absent". The existence check is a single indexed row lookup so a subscription
// batch never parses historical runs per candidate.
func (s *Store) HasTrustedEmbyBaseline(ctx context.Context, connectionFingerprint string, libraryIDs []string, configGeneration int64) (bool, error) {
	connectionFingerprint = strings.TrimSpace(connectionFingerprint)
	if connectionFingerprint == "" {
		return false, nil
	}
	var exists bool
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM emby_sync_runs
			WHERE trusted_baseline AND status = 'completed'
				AND connection_fingerprint = $1
				AND config_generation = $2
				AND scope_key = $3
		)`, connectionFingerprint, configGeneration, EmbyScopeKey(libraryIDs)).Scan(&exists)
	return exists, mapError(err)
}

func normalizedStringSet(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out[trimmed] = true
		}
	}
	return out
}

// PreviousCompletedEmbySyncRun returns the latest completed run other than
// excludeRunID. scopeKnown is false for rows written before the scope column
// existed; those must never become a deletion baseline.
func (s *Store) PreviousCompletedEmbySyncRun(ctx context.Context, excludeRunID string) (*EmbySyncRun, bool, error) {
	var run EmbySyncRun
	var raw, fingerprint string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, library_ids_json::text, library_scope_known,
			coalesce(connection_fingerprint,''), started_at, finished_at
		FROM emby_sync_runs
		WHERE id <> $1 AND status = 'completed'
		ORDER BY started_at DESC LIMIT 1`, excludeRunID,
	).Scan(&run.ID, &raw, &run.ScopeKnown, &fingerprint, &run.StartedAt, &run.FinishedAt)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, mapError(err)
	}
	var ids []string
	_ = json.Unmarshal([]byte(raw), &ids)
	run.LibraryIDs = ids
	run.ConnectionFingerprint = fingerprint
	return &run, true, nil
}

// PreviousCompletedEmbySyncLibraries keeps the earlier call shape.
func (s *Store) PreviousCompletedEmbySyncLibraries(ctx context.Context, excludeRunID string) ([]string, bool, bool, error) {
	run, found, err := s.PreviousCompletedEmbySyncRun(ctx, excludeRunID)
	if err != nil || run == nil {
		return nil, false, found, err
	}
	return run.LibraryIDs, run.ScopeKnown, found, nil
}

// embyScopePredicate limits a removal pass to libraries the run actually
// covered. An empty scope means the run scanned every library, so every active
// item is in scope; a scoped run only ever considers items whose recorded
// library is one it scanned, and never items with an unknown library.
func embyScopePredicate(libraryIDs []string, firstArg int) (string, []any) {
	if len(libraryIDs) == 0 {
		return "TRUE", nil
	}
	args := make([]any, 0, len(libraryIDs))
	parts := make([]string, 0, len(libraryIDs))
	for index, id := range libraryIDs {
		args = append(args, id)
		parts = append(parts, "$"+strconv.Itoa(firstArg+index))
	}
	return "library_id IN (" + strings.Join(parts, ",") + ")", args
}

// CountEmbyItemsNotInRun counts active rows a removal pass would mark removed.
// Items touched after the run started (for example by a concurrent webhook) are
// never candidates, even when the scan did not observe them.
func (s *Store) CountEmbyItemsNotInRun(ctx context.Context, syncRunID string, libraryIDs []string, startedAt time.Time) (int, error) {
	return s.CountEmbyItemsNotInRunForConnection(ctx, syncRunID, libraryIDs, "", startedAt)
}

// CountEmbyItemsNotInRunForConnection counts the candidates a removal pass
// would mark removed, limited to rows the current Emby connection observed.
func (s *Store) CountEmbyItemsNotInRunForConnection(ctx context.Context, syncRunID string, libraryIDs []string, connectionFingerprint string, startedAt time.Time) (int, error) {
	scope, scopeArgs := embyScopePredicate(libraryIDs, 4)
	args := append([]any{syncRunID, startedAt.UTC(), strings.TrimSpace(connectionFingerprint)}, scopeArgs...)
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM emby_items
		WHERE status = 'active' AND (last_sync_run_id = '' OR last_sync_run_id <> $1)
			AND updated_at < $2 AND ($3 = '' OR connection_fingerprint = $3) AND `+scope, args...).Scan(&count)
	return count, mapError(err)
}

func nonNilStringSlice(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func (s *Store) LatestEmbySync(ctx context.Context) (*EmbySyncRun, error) {
	var run EmbySyncRun
	var errorText sql.NullString
	var finished sql.NullTime
	var libraryIDs string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, status, scanned, matched, created_movies, added_items,
			updated_items, removed_items, error_text, started_at, finished_at,
			library_ids_json::text, library_scope_known,
			coalesce(connection_fingerprint,'')
		FROM emby_sync_runs ORDER BY started_at DESC LIMIT 1`,
	).Scan(&run.ID, &run.Status, &run.Scanned, &run.Matched, &run.CreatedMovies,
		&run.AddedItems, &run.UpdatedItems, &run.RemovedItems, &errorText,
		&run.StartedAt, &finished, &libraryIDs, &run.ScopeKnown,
		&run.ConnectionFingerprint)
	if err != nil {
		return nil, mapError(err)
	}
	_ = json.Unmarshal([]byte(libraryIDs), &run.LibraryIDs)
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
			(SELECT count(*) FROM emby_items WHERE status='active'),
			(SELECT count(DISTINCT movie_id) FROM emby_items WHERE movie_id IS NOT NULL AND status='active'),
			(SELECT count(*) FROM movies),
			(SELECT count(*) FROM movies m WHERE NOT EXISTS (
				SELECT 1 FROM emby_items e WHERE e.movie_id = m.id AND e.status='active')),
			(SELECT count(*) FROM emby_items WHERE movie_id IS NULL AND status='active'),
			(SELECT count(*) FROM emby_items WHERE provider_ids_json = '{}'::jsonb AND status='active'),
			(SELECT count(*) FROM emby_items WHERE coalesce(btrim(code),'') = '' AND status='active')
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

func nonNilMediaSources(values []domain.EmbyMediaSource) []domain.EmbyMediaSource {
	if values == nil {
		return []domain.EmbyMediaSource{}
	}
	return values
}

func nonNilMap(values map[string]any) map[string]any {
	if values == nil {
		return map[string]any{}
	}
	return values
}
