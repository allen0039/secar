package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"mgb-light/internal/covermeta"
	"mgb-light/internal/domain"
	"mgb-light/internal/secret"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

//go:embed migrations/*.sql
var migrations embed.FS

var (
	ErrConflict     = errors.New("conflict")
	ErrNotFound     = errors.New("not found")
	ErrInvalidState = errors.New("invalid delivery state transition")
	ErrAttemptLimit = errors.New("delivery attempt limit reached")
)

const MaxTorrentPayloadBytes int64 = 5 << 20

type Store struct {
	db      *sql.DB
	dsn     string
	display string
	box     *secret.Box
	// collectionVersion advances whenever content_posts or resources change.
	// Read caches use it to drop stale collection summaries without polling.
	collectionVersion atomic.Uint64
}

// CollectionVersion is a process-local monotonic counter for pool writes. A
// cached read that remembers the version can invalidate itself exactly when a
// write path bumps it.
func (s *Store) CollectionVersion() uint64 {
	if s == nil {
		return 0
	}
	return s.collectionVersion.Load()
}

func (s *Store) bumpCollectionVersion() {
	if s != nil {
		s.collectionVersion.Add(1)
	}
}

// Open connects to PostgreSQL. The DSN is kept only for the migration
// connection and redacted display; it is never logged.
func Open(ctx context.Context, dsn string, box *secret.Box) (*Store, error) {
	connConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database dsn: %w", err)
	}
	if connConfig.RuntimeParams == nil {
		connConfig.RuntimeParams = map[string]string{}
	}
	if _, ok := connConfig.RuntimeParams["timezone"]; !ok {
		connConfig.RuntimeParams["timezone"] = "UTC"
	}
	db := stdlib.OpenDB(*connConfig)
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(time.Minute)
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping postgresql: %w", err)
	}
	return &Store{db: db, dsn: dsn, display: RedactDSN(dsn), box: box}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) DB() *sql.DB { return s.db }

// migrateLockKey derives the advisory lock key for the current database and
// schema so that concurrent migrations of one schema serialize while separate
// test schemas progress in parallel.
const migrateLockSQL = `
SELECT pg_advisory_xact_lock(
	hashtextextended(
		current_database() || ':' || coalesce(current_schema(), 'public') || ':mgb-migrate',
		0
	)
)`

// Migrate applies embedded migration files inside a single transaction guarded
// by a schema-scoped advisory lock. Migration files are executed with the
// simple protocol because they contain multiple statements.
func (s *Store) Migrate(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, s.dsn)
	if err != nil {
		return fmt.Errorf("connect for migration: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))

	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin migration transaction: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))

	if _, err := tx.Exec(ctx, migrateLockSQL); err != nil {
		return fmt.Errorf("acquire migration lock: %w", err)
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY,
		checksum TEXT NOT NULL,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("create migrations table: %w", err)
	}
	entries, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		version := strings.TrimSuffix(entry.Name(), ".sql")
		data, err := migrations.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return fmt.Errorf("read migration %s: %w", version, err)
		}
		checksum := migrationChecksum(data)
		var applied string
		err = tx.QueryRow(ctx, `SELECT checksum FROM schema_migrations WHERE version = $1`, version).Scan(&applied)
		switch {
		case err == nil:
			if applied != checksum {
				return fmt.Errorf("migration %s checksum mismatch: applied=%s current=%s", version, applied, checksum)
			}
			continue
		case errors.Is(err, pgx.ErrNoRows):
		default:
			return fmt.Errorf("check migration %s: %w", version, err)
		}
		if _, err := tx.Exec(ctx, string(data), pgx.QueryExecModeSimpleProtocol); err != nil {
			return fmt.Errorf("apply migration %s: %w", version, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO schema_migrations(version, checksum) VALUES($1, $2)`, version, checksum,
		); err != nil {
			return fmt.Errorf("record migration %s: %w", version, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit migration: %w", err)
	}
	return nil
}

func migrationChecksum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// EmbeddedMigrations returns the sorted migration versions shipped in the
// binary. Tests use it to assert the applied count without hard-coding the
// latest version every time a feature migration is added.
func EmbeddedMigrations() []string {
	entries, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		return nil
	}
	versions := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		versions = append(versions, strings.TrimSuffix(entry.Name(), ".sql"))
	}
	sort.Strings(versions)
	return versions
}

func LatestMigrationVersion() string {
	versions := EmbeddedMigrations()
	if len(versions) == 0 {
		return ""
	}
	return versions[len(versions)-1]
}

func (s *Store) MigrationVersion(ctx context.Context) (string, error) {
	var relation sql.NullString
	if err := s.db.QueryRowContext(ctx,
		`SELECT to_regclass('schema_migrations')::text`).Scan(&relation); err != nil {
		if IsMissingRelation(err) {
			return "", nil
		}
		return "", err
	}
	if !relation.Valid || relation.String == "" {
		return "", nil
	}
	var version string
	err := s.db.QueryRowContext(ctx, `SELECT version FROM schema_migrations ORDER BY version DESC LIMIT 1`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		// Undefined table (42P01) is a second safety net for TOCTOU races.
		if IsMissingRelation(err) {
			return "", nil
		}
		return "", err
	}
	return version, nil
}

type Stats struct {
	Path            string           `json:"path"`
	Migration       string           `json:"migration"`
	JournalMode     string           `json:"journal_mode"`
	ForeignKeys     bool             `json:"foreign_keys"`
	BusyTimeoutMS   int              `json:"busy_timeout_ms"`
	TableCounts     map[string]int64 `json:"table_counts"`
	DatabaseBytes   int64            `json:"database_bytes"`
	WALBytes        int64            `json:"wal_bytes"`
	IntegrityResult string           `json:"integrity_result"`
	ServerVersion   string           `json:"server_version"`
}

// Stats reports PostgreSQL connection metadata and per-table row counts. The
// Path field carries the redacted DSN display, never the password.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	stats := Stats{
		Path:        s.display,
		TableCounts: map[string]int64{},
		JournalMode: "postgresql",
		ForeignKeys: true,
	}
	var err error
	if stats.Migration, err = s.MigrationVersion(ctx); err != nil {
		return stats, err
	}
	if err := s.db.QueryRowContext(ctx, `SHOW server_version`).Scan(&stats.ServerVersion); err != nil {
		return stats, err
	}
	for _, table := range []string{
		"sources", "movies", "external_refs", "ranking_snapshots", "ranking_entries",
		"content_posts", "resources", "resource_posts", "resource_payloads",
		"resource_matches", "delivery_targets", "delivery_jobs", "delivery_attempts", "settings",
		"import_jobs", "import_items", "push_rules", "push_rule_runs",
		"emby_items", "emby_sync_runs", "subscriptions", "subscription_runs",
		"subscription_items", "watch_events", "archive_rules", "archive_runs",
		"archive_processed", "collection_plans", "collection_plan_runs",
	} {
		var count int64
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&count); err == nil {
			stats.TableCounts[table] = count
		}
	}
	if err := s.db.QueryRowContext(ctx,
		`SELECT pg_database_size(current_database())`).Scan(&stats.DatabaseBytes); err != nil {
		return stats, err
	}
	var ok int
	if err := s.db.QueryRowContext(ctx, `SELECT 1`).Scan(&ok); err != nil || ok != 1 {
		stats.IntegrityResult = "unavailable"
	} else {
		stats.IntegrityResult = "ok"
	}
	return stats, nil
}

// DashboardCounts returns the five counts the console dashboard renders using a
// single query, instead of the per-table scan Stats() performs for diagnostics.
func (s *Store) DashboardCounts(ctx context.Context) (map[string]int64, error) {
	var movies, resources, posts, rankings, deliveries int64
	err := s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT count(*) FROM movies),
			(SELECT count(*) FROM resources),
			(SELECT count(*) FROM content_posts),
			(SELECT count(*) FROM ranking_snapshots),
			(SELECT count(*) FROM delivery_jobs)`,
	).Scan(&movies, &resources, &posts, &rankings, &deliveries)
	if err != nil {
		return nil, mapError(err)
	}
	return map[string]int64{
		"movies":            movies,
		"resources":         resources,
		"content_posts":     posts,
		"ranking_snapshots": rankings,
		"delivery_jobs":     deliveries,
	}, nil
}

func now() time.Time { return time.Now().UTC() }

func (s *Store) EnsureSource(ctx context.Context, id, kind, name, baseURL string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sources(id, kind, name, base_url, enabled, created_at, updated_at)
		VALUES($1, $2, $3, $4, TRUE, $5, $6)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, base_url=excluded.base_url, updated_at=excluded.updated_at
	`, id, kind, name, baseURL, now(), now())
	if err != nil {
		return mapError(err)
	}
	return nil
}

// CreateSourceIfMissing inserts a source only when it does not exist. Imports
// use it instead of EnsureSource so a CSV can never rewrite the configured
// name or base URL of an existing source, including one seen only on rows the
// import decides to skip.
func (s *Store) CreateSourceIfMissing(ctx context.Context, id, kind, name, baseURL string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sources(id, kind, name, base_url, enabled, created_at, updated_at)
		VALUES($1, $2, $3, $4, TRUE, $5, $6)
		ON CONFLICT(id) DO NOTHING
	`, id, kind, name, baseURL, now(), now())
	if err != nil {
		return mapError(err)
	}
	return nil
}

func (s *Store) UpsertMovie(ctx context.Context, movie *domain.Movie) error {
	if movie.ID == "" {
		movie.ID = stableMovieID(*movie)
	}
	t := now()
	// The pre-read and the candidate registration belong to the same unit as the
	// value replacement: a failed write must not leave a preserved candidate for
	// a cover that was never overwritten, and a failed registration must not
	// commit the loss of the old image.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, _, err := upsertMovieQuery(ctx, tx, movie, t); err != nil {
		return mapError(err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	movie.CreatedAt = t
	movie.UpdatedAt = t
	return nil
}

// upsertMovieSQL only overwrites columns with a non-empty incoming value, so a
// sparse listing record cannot erase details already collected from a detail
// page. A known secondary source (import, JavDB, collection) may only fill an
// empty field: it never replaces a value that a primary AVFan record already
// supplied. Primary and untagged writes keep the original update semantics.
const secondaryAuthoritySQL = "('momo','sehuatang','agaghhh','x1080','javdb','javdbapi','import','collection')"

var upsertMovieSQL = `
	INSERT INTO movies(
		id, normalized_code, title, description, release_date, duration_minutes,
		rating, rating_count, cover_url, maker, publisher, series, metadata_json,
		created_at, updated_at
	) VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb, $14, $15)
	ON CONFLICT(id) DO UPDATE SET
		normalized_code=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'normalized_code','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(btrim(movies.normalized_code),''), NULLIF(btrim(excluded.normalized_code),''), movies.normalized_code)
			ELSE COALESCE(NULLIF(btrim(excluded.normalized_code),''), movies.normalized_code) END,
		title=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'title','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(btrim(movies.title),''), NULLIF(btrim(excluded.title),''), movies.title)
			ELSE COALESCE(NULLIF(btrim(excluded.title),''), movies.title) END,
		description=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'description','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(movies.description,''), NULLIF(excluded.description,''), movies.description)
			ELSE COALESCE(NULLIF(excluded.description,''), movies.description) END,
		release_date=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'release_date','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(movies.release_date,''), NULLIF(excluded.release_date,''), movies.release_date)
			ELSE COALESCE(NULLIF(excluded.release_date,''), movies.release_date) END,
		duration_minutes=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'duration_minutes','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(movies.duration_minutes,0), NULLIF(excluded.duration_minutes,0), movies.duration_minutes)
			ELSE COALESCE(NULLIF(excluded.duration_minutes,0), movies.duration_minutes) END,
		rating=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'rating','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(movies.rating,0), NULLIF(excluded.rating,0), movies.rating)
			ELSE COALESCE(NULLIF(excluded.rating,0), movies.rating) END,
		rating_count=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'rating_count','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(movies.rating_count,0), NULLIF(excluded.rating_count,0), movies.rating_count)
			ELSE COALESCE(NULLIF(excluded.rating_count,0), movies.rating_count) END,
		cover_url=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'cover_url','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(movies.cover_url,''), NULLIF(excluded.cover_url,''), movies.cover_url)
			ELSE COALESCE(NULLIF(excluded.cover_url,''), movies.cover_url) END,
		maker=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'maker','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(movies.maker,''), NULLIF(excluded.maker,''), movies.maker)
			ELSE COALESCE(NULLIF(excluded.maker,''), movies.maker) END,
		publisher=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'publisher','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(movies.publisher,''), NULLIF(excluded.publisher,''), movies.publisher)
			ELSE COALESCE(NULLIF(excluded.publisher,''), movies.publisher) END,
		series=CASE WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'series','') IN ` + secondaryAuthoritySQL + `
			THEN COALESCE(NULLIF(movies.series,''), NULLIF(excluded.series,''), movies.series)
			ELSE COALESCE(NULLIF(excluded.series,''), movies.series) END,
		metadata_json=(
			movies.metadata_json || (
				SELECT COALESCE(jsonb_object_agg(entry.key, entry.value), '{}'::jsonb)
				FROM jsonb_each(excluded.metadata_json) AS entry
				WHERE entry.key NOT IN ('field_authorship','tags','performers','directors')
					AND CASE WHEN jsonb_typeof(entry.value) = 'array'
						THEN jsonb_array_length(entry.value) > 0
						ELSE jsonb_typeof(entry.value) <> 'null' END
			)
		) || jsonb_build_object(
			'tags', CASE
				WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'tags','') IN ` + secondaryAuthoritySQL + `
					THEN (
						SELECT COALESCE(jsonb_agg(DISTINCT entry.value), '[]'::jsonb)
						FROM jsonb_array_elements(
							(CASE WHEN jsonb_typeof(movies.metadata_json->'tags') = 'array'
								THEN movies.metadata_json->'tags' ELSE '[]'::jsonb END)
							|| (CASE WHEN jsonb_typeof(excluded.metadata_json->'tags') = 'array'
								THEN excluded.metadata_json->'tags' ELSE '[]'::jsonb END)
						) AS entry(value)
					)
				WHEN jsonb_typeof(excluded.metadata_json->'tags') = 'array'
					AND jsonb_array_length(excluded.metadata_json->'tags') > 0
					THEN excluded.metadata_json->'tags'
				ELSE (
					SELECT COALESCE(jsonb_agg(DISTINCT entry.value), '[]'::jsonb)
					FROM jsonb_array_elements(
						(CASE WHEN jsonb_typeof(movies.metadata_json->'tags') = 'array'
							THEN movies.metadata_json->'tags' ELSE '[]'::jsonb END)
						|| (CASE WHEN jsonb_typeof(excluded.metadata_json->'tags') = 'array'
							THEN excluded.metadata_json->'tags' ELSE '[]'::jsonb END)
					) AS entry(value)
				)
			END,
			'performers', CASE
				WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'performers','') NOT IN ` + secondaryAuthoritySQL + `
					AND jsonb_typeof(excluded.metadata_json->'performers') = 'array'
					AND jsonb_array_length(excluded.metadata_json->'performers') > 0
					THEN excluded.metadata_json->'performers'
				WHEN jsonb_typeof(movies.metadata_json->'performers') = 'array'
					AND jsonb_array_length(movies.metadata_json->'performers') > 0
					THEN movies.metadata_json->'performers'
				ELSE COALESCE(CASE WHEN jsonb_typeof(excluded.metadata_json->'performers') = 'array'
						THEN excluded.metadata_json->'performers' ELSE '[]'::jsonb END, '[]'::jsonb)
			END,
			'directors', CASE
				WHEN COALESCE(excluded.metadata_json->'field_authorship'->>'directors','') NOT IN ` + secondaryAuthoritySQL + `
					AND jsonb_typeof(excluded.metadata_json->'directors') = 'array'
					AND jsonb_array_length(excluded.metadata_json->'directors') > 0
					THEN excluded.metadata_json->'directors'
				WHEN jsonb_typeof(movies.metadata_json->'directors') = 'array'
					AND jsonb_array_length(movies.metadata_json->'directors') > 0
					THEN movies.metadata_json->'directors'
				ELSE COALESCE(CASE WHEN jsonb_typeof(excluded.metadata_json->'directors') = 'array'
						THEN excluded.metadata_json->'directors' ELSE '[]'::jsonb END, '[]'::jsonb)
			END,
			'field_authorship', ` + movieAuthorshipSQL + `
		),
		updated_at=excluded.updated_at
	RETURNING (xmax = 0)`

// movieAuthorshipSQL rebuilds field_authorship from the values the upsert
// actually adopted. The previous blanket merge overwrote the attribution even
// when a secondary provider was only allowed to fill an empty field (or when
// its value was empty), so the next detail merge or legacy candidate rebuild
// read a source that no longer matched the stored value.
var movieAuthorshipSQL = buildMovieAuthorshipSQL()

func buildMovieAuthorshipSQL() string {
	type field struct{ key, incoming, existing string }
	text := func(alias, column string) string {
		return "NULLIF(btrim(" + alias + "." + column + "),'') IS NOT NULL"
	}
	number := func(alias, column string) string {
		return "COALESCE(" + alias + "." + column + ",0) <> 0"
	}
	values := func(alias, key string) string {
		value := alias + ".metadata_json->'" + key + "'"
		return "COALESCE(jsonb_typeof(" + value + "),'') = 'array' AND jsonb_array_length(" + value + ") > 0"
	}
	fields := []field{
		{"normalized_code", text("excluded", "normalized_code"), text("movies", "normalized_code")},
		{"title", text("excluded", "title"), text("movies", "title")},
		{"description", text("excluded", "description"), text("movies", "description")},
		{"release_date", text("excluded", "release_date"), text("movies", "release_date")},
		{"duration_minutes", number("excluded", "duration_minutes"), number("movies", "duration_minutes")},
		{"rating", number("excluded", "rating"), number("movies", "rating")},
		{"rating_count", number("excluded", "rating_count"), number("movies", "rating_count")},
		{"cover_url", text("excluded", "cover_url"), text("movies", "cover_url")},
		{"maker", text("excluded", "maker"), text("movies", "maker")},
		{"publisher", text("excluded", "publisher"), text("movies", "publisher")},
		{"series", text("excluded", "series"), text("movies", "series")},
		{"tags", values("excluded", "tags"), values("movies", "tags")},
		{"performers", values("excluded", "performers"), values("movies", "performers")},
		{"directors", values("excluded", "directors"), values("movies", "directors")},
	}
	entries := make([]string, 0, len(fields))
	keys := make([]string, 0, len(fields))
	for _, item := range fields {
		authority := "COALESCE(excluded.metadata_json->'field_authorship'->>'" + item.key + "','')"
		adopted := "(" + item.incoming + " AND (NOT (" + authority + " IN " +
			secondaryAuthoritySQL + ") OR NOT (" + item.existing + ")))"
		entries = append(entries, "'"+item.key+"', CASE WHEN "+adopted+
			" THEN CASE WHEN "+authority+" = '' THEN NULL ELSE to_jsonb("+authority+
			") END ELSE movies.metadata_json->'field_authorship'->'"+item.key+"' END")
		keys = append(keys, "'"+item.key+"'")
	}
	// Keys outside the known catalogue fields are carried through untouched;
	// known keys are rebuilt so a fill-only or empty incoming value keeps the
	// attribution of the value that was actually stored. jsonb_strip_nulls
	// removes an adopted value whose provider is untraceable instead of leaving
	// a stale label behind.
	return `(
		(
			SELECT COALESCE(jsonb_object_agg(existing.key, existing.value), '{}'::jsonb)
			FROM jsonb_each(
				CASE WHEN jsonb_typeof(movies.metadata_json->'field_authorship') = 'object'
					THEN movies.metadata_json->'field_authorship'
					ELSE '{}'::jsonb END
			) AS existing(key, value)
			WHERE existing.key NOT IN (` + strings.Join(keys, ", ") + `)
		)
		|| jsonb_strip_nulls(jsonb_build_object(
			` + strings.Join(entries, ",\n\t\t\t") + `
		))
	)`
}

func movieUpsertArgs(movie *domain.Movie, t time.Time) []any {
	return []any{
		movie.ID, nullable(movie.NormalizedCode), movie.Title, nullable(movie.Description),
		nullable(movie.ReleaseDate), nullableInt(movie.DurationMinutes), nullableFloat(movie.Rating),
		nullableInt(movie.RatingCount), nullable(movie.CoverURL), nullable(movie.Maker),
		nullable(movie.Publisher), nullable(movie.Series), movieMetadataJSON(movie), t, t,
	}
}

func movieMetadataJSON(movie *domain.Movie) string {
	tags := movie.Tags
	if tags == nil {
		tags = []string{}
	}
	directors := movie.Directors
	if directors == nil {
		directors = []string{}
	}
	performers := movie.Performers
	if performers == nil {
		performers = []domain.Performer{}
	}
	metadata := map[string]any{
		"directors":      directors,
		"performers":     performers,
		"tags":           tags,
		"parse_warnings": movie.ParseWarnings,
	}
	for key, value := range movie.Metadata {
		if strings.TrimSpace(key) != "" {
			metadata[key] = value
		}
	}
	// Record who supplied each non-empty catalogue field. This lets the upsert
	// treat a later import as fill-only without losing the original primary
	// attribution, even for callers that only set SourceID. Values are
	// canonicalised first so an alias such as sehuatang.cc is recognised by the
	// SQL authority check, and an untraceable provider is written as empty so
	// the database does not keep a stale label on a replaced value.
	authority := normalizeCoverSource(movie.SourceID)
	rawAuthorship := stringAuthorship(movie.Metadata["field_authorship"])
	authorship := make(map[string]string, len(rawAuthorship))
	for field, provider := range rawAuthorship {
		if normalized := normalizeCoverSource(provider); normalized != "unknown" {
			authorship[field] = normalized
		} else {
			authorship[field] = ""
		}
	}
	// The cover field is special: the importer that delivered a row (momo) is
	// not the site that hosted the image. Store the resolved image source so a
	// later read does not label a sehuatang cover as MOMO and skip its headers.
	if strings.TrimSpace(movie.CoverURL) != "" {
		authorship["cover_url"] = covermeta.ResolveImageSource(
			authorship["cover_url"],
			movie.SourceID,
			metadataString(movie.Metadata, "import", "source_site"),
			metadataString(movie.Metadata, "import_source_site"),
		)
		if authorship["cover_url"] == "unknown" {
			authorship["cover_url"] = ""
		}
	}
	if authority != "unknown" {
		for field, value := range map[string]string{
			"normalized_code": movie.NormalizedCode, "title": movie.Title,
			"description": movie.Description, "release_date": movie.ReleaseDate,
			"cover_url": movie.CoverURL, "maker": movie.Maker,
			"publisher": movie.Publisher, "series": movie.Series,
		} {
			if strings.TrimSpace(value) != "" && strings.TrimSpace(authorship[field]) == "" {
				authorship[field] = authority
			}
		}
		if len(movie.Directors) > 0 && strings.TrimSpace(authorship["directors"]) == "" {
			authorship["directors"] = authority
		}
		if len(movie.Performers) > 0 && strings.TrimSpace(authorship["performers"]) == "" {
			authorship["performers"] = authority
		}
		if len(movie.Tags) > 0 && strings.TrimSpace(authorship["tags"]) == "" {
			authorship["tags"] = authority
		}
		if movie.Rating > 0 && strings.TrimSpace(authorship["rating"]) == "" {
			authorship["rating"] = authority
		}
		if movie.DurationMinutes > 0 && strings.TrimSpace(authorship["duration_minutes"]) == "" {
			authorship["duration_minutes"] = authority
		}
	}
	if len(authorship) > 0 {
		metadata["field_authorship"] = authorship
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func stringAuthorship(value any) map[string]string {
	out := map[string]string{}
	switch typed := value.(type) {
	case map[string]string:
		for key, item := range typed {
			out[key] = item
		}
	case map[string]any:
		for key, item := range typed {
			if text, ok := item.(string); ok {
				out[key] = text
			}
		}
	}
	return out
}

func (s *Store) UpsertExternalRef(ctx context.Context, sourceID, entityType, externalID, rawURL, movieID string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO external_refs(source_id, entity_type, external_id, url, movie_id)
		VALUES($1, $2, $3, $4, $5)
		ON CONFLICT(source_id, entity_type, external_id) DO UPDATE SET url=excluded.url, movie_id=excluded.movie_id
	`, sourceID, entityType, externalID, rawURL, movieID)
	if err != nil {
		return mapError(err)
	}
	return nil
}

func (s *Store) ExternalRefByMovie(ctx context.Context, sourceID, entityType, movieID string) (string, string, error) {
	var externalID, rawURL string
	err := s.db.QueryRowContext(ctx, `
		SELECT external_id, coalesce(url, '')
		FROM external_refs
		WHERE source_id = $1 AND entity_type = $2 AND movie_id = $3
		LIMIT 1
	`, sourceID, entityType, movieID).Scan(&externalID, &rawURL)
	if err != nil {
		return "", "", mapError(err)
	}
	return externalID, rawURL, nil
}

func (s *Store) MovieByCode(ctx context.Context, code string) (*domain.Movie, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, normalized_code, title, description, release_date, duration_minutes,
			rating, rating_count, cover_url, maker, publisher, series, metadata_json::text,
			created_at, updated_at
		FROM movies WHERE upper(btrim(normalized_code)) = upper(btrim($1))`, code)
	return scanMovie(row)
}

func (s *Store) MovieByID(ctx context.Context, id string) (*domain.Movie, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, normalized_code, title, description, release_date, duration_minutes,
			rating, rating_count, cover_url, maker, publisher, series, metadata_json::text,
			created_at, updated_at
		FROM movies WHERE id = $1`, id)
	return scanMovie(row)
}

// MoviesByIDs loads a page's movies in one round trip. Missing ids are simply
// absent from the map so callers can render an unmatched post.
func (s *Store) MoviesByIDs(ctx context.Context, ids []string) (map[string]*domain.Movie, error) {
	out := map[string]*domain.Movie{}
	unique := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(unique))
	args := make([]any, len(unique))
	for index, id := range unique {
		placeholders[index] = "$" + strconv.Itoa(index+1)
		args[index] = id
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, normalized_code, title, description, release_date, duration_minutes,
			rating, rating_count, cover_url, maker, publisher, series, metadata_json::text,
			created_at, updated_at
		FROM movies WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		movie, err := scanMovie(rows)
		if err != nil {
			return nil, err
		}
		out[movie.ID] = movie
	}
	return out, rows.Err()
}

func (s *Store) SearchMovies(ctx context.Context, query string, limit int) ([]domain.Movie, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	query = strings.TrimSpace(query)
	pattern := "%" + strings.ToLower(query) + "%"
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, normalized_code, title, description, release_date, duration_minutes,
			rating, rating_count, cover_url, maker, publisher, series, coalesce(metadata_json::text, '{}'),
			created_at, updated_at
		FROM movies
		WHERE $1 = ''
			OR lower(coalesce(normalized_code,'')) LIKE $2
			OR lower(title) LIKE $3
			OR lower(coalesce(maker,'')) LIKE $4
			OR lower(coalesce(series,'')) LIKE $5
			OR lower(coalesce(metadata_json::text, '')) LIKE $6
		ORDER BY coalesce(rating, 0) DESC, coalesce(release_date, '') DESC, updated_at DESC
		LIMIT $7`, query, pattern, pattern, pattern, pattern, pattern, limit)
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

type rowScanner interface {
	Scan(dest ...any) error
}

func scanMovie(row rowScanner) (*domain.Movie, error) {
	var movie domain.Movie
	var code, desc, release, cover, maker, publisher, series sql.NullString
	var duration, ratingCount sql.NullInt64
	var rating sql.NullFloat64
	var metadata sql.NullString
	var created, updated time.Time
	if err := row.Scan(&movie.ID, &code, &movie.Title, &desc, &release, &duration,
		&rating, &ratingCount, &cover, &maker, &publisher, &series, &metadata, &created, &updated); err != nil {
		return nil, mapError(err)
	}
	movie.NormalizedCode = code.String
	movie.Description = desc.String
	movie.ReleaseDate = release.String
	movie.CoverURL = cover.String
	movie.Maker = maker.String
	movie.Publisher = publisher.String
	movie.Series = series.String
	movie.DurationMinutes = int(duration.Int64)
	movie.Rating = rating.Float64
	movie.RatingCount = int(ratingCount.Int64)
	if metadata.String != "" {
		var raw map[string]json.RawMessage
		if json.Unmarshal([]byte(metadata.String), &raw) == nil {
			_ = json.Unmarshal(raw["directors"], &movie.Directors)
			_ = json.Unmarshal(raw["performers"], &movie.Performers)
			_ = json.Unmarshal(raw["tags"], &movie.Tags)
			_ = json.Unmarshal(raw["parse_warnings"], &movie.ParseWarnings)
			movie.Metadata = make(map[string]any, len(raw))
			for key, value := range raw {
				var decoded any
				if json.Unmarshal(value, &decoded) == nil {
					movie.Metadata[key] = decoded
				}
			}
		}
	}
	movie.CreatedAt = created
	movie.UpdatedAt = updated
	return &movie, nil
}

func (s *Store) SaveRanking(ctx context.Context, ranking *domain.Ranking) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	captured := ranking.CapturedAt.UTC()
	if captured.IsZero() {
		captured = time.Now().UTC()
	}
	if ranking.ID == "" {
		ranking.ID = stableID("ranking", ranking.SourceID, ranking.Kind, captured.Format(time.RFC3339Nano), strconv.Itoa(ranking.Page), ranking.RawHash)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO ranking_snapshots(id, source_id, kind, captured_at, page, raw_hash)
		VALUES($1, $2, $3, $4, $5, $6)
		ON CONFLICT(id) DO NOTHING
	`, ranking.ID, ranking.SourceID, ranking.Kind, captured, ranking.Page, ranking.RawHash)
	if err != nil {
		return mapError(err)
	}
	for _, entry := range ranking.Entries {
		movie := entry.Movie
		if _, err := upsertMovieTx(ctx, tx, &movie); err != nil {
			return err
		}
		if movie.ExternalID != "" {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO external_refs(source_id, entity_type, external_id, url, movie_id)
				VALUES($1, 'movie', $2, $3, $4)
				ON CONFLICT(source_id, entity_type, external_id) DO UPDATE SET url=excluded.url, movie_id=excluded.movie_id
			`, ranking.SourceID, movie.ExternalID, movie.URL, movie.ID); err != nil {
				return mapError(err)
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ranking_entries(snapshot_id, movie_id, rank, score)
			VALUES($1, $2, $3, $4)
			ON CONFLICT(snapshot_id, movie_id) DO UPDATE SET rank=excluded.rank, score=excluded.score
		`, ranking.ID, movie.ID, entry.Rank, nullableFloat(entry.Score)); err != nil {
			return mapError(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for i := range ranking.Entries {
		if ranking.Entries[i].Movie.ID == "" {
			ranking.Entries[i].Movie.ID = stableMovieID(ranking.Entries[i].Movie)
		}
	}
	return nil
}

func upsertMovieTx(ctx context.Context, tx *sql.Tx, movie *domain.Movie) (bool, error) {
	t := now()
	_, created, err := upsertMovieQuery(ctx, tx, movie, t)
	return created, mapError(err)
}

type movieQueryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func upsertMovieQuery(ctx context.Context, execer movieQueryRower, movie *domain.Movie, t time.Time) (string, bool, error) {
	if movie.ID == "" {
		movie.ID = stableMovieID(*movie)
	}
	// Rows created before the candidate table existed can carry a crawled
	// cover_url with no provenance row at all. The upsert below may replace that
	// value, after which the original image can never be reconstructed. Read the
	// pre-update value through the same execer (a transaction when the caller
	// owns one) and keep it as a bounded candidate under its real source.
	previous, err := existingMovieCoverCandidate(ctx, execer, movie.ID)
	if err != nil {
		return movie.ID, false, err
	}
	var created bool
	if err := execer.QueryRowContext(ctx, upsertMovieSQL, movieUpsertArgs(movie, t)...).Scan(&created); err != nil {
		return movie.ID, false, err
	}
	if previous != nil {
		replaced := true
		if incoming, ok := movieCoverCandidate(*movie); ok && strings.EqualFold(incoming.URL, previous.URL) {
			replaced = false
		}
		if replaced {
			if _, err := registerMovieCoverCandidateExec(ctx, execer, movie.ID, *previous); err != nil {
				return movie.ID, created, err
			}
		}
	}
	if candidate, ok := movieCoverCandidate(*movie); ok {
		if _, err := registerMovieCoverCandidateExec(ctx, execer, movie.ID, candidate); err != nil {
			return movie.ID, created, err
		}
	}
	return movie.ID, created, nil
}

// existingMovieCoverCandidate reconstructs the provenance of the cover value an
// upsert is about to overwrite. Older records have no field_authorship and no
// source id, so attribution falls back to the image host; a local /covers
// mirror is not a remote candidate and is skipped.
func existingMovieCoverCandidate(ctx context.Context, execer movieQueryRower, movieID string) (*domain.CoverCandidate, error) {
	var rawURL string
	var metadataRaw []byte
	err := execer.QueryRowContext(ctx, `
		SELECT COALESCE(cover_url,''), COALESCE(metadata_json,'{}'::jsonb)
		FROM movies WHERE id=$1`, movieID).Scan(&rawURL, &metadataRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || covermeta.ValidateCoverURL(rawURL) != nil {
		return nil, nil
	}
	metadata := map[string]any{}
	if len(metadataRaw) > 0 {
		// Malformed metadata only costs the most precise attribution; the URL
		// host is still a usable source.
		_ = json.Unmarshal(metadataRaw, &metadata)
	}
	source := covermeta.ResolveImageSource(
		metadataString(metadata, "field_authorship", "cover_url"),
		metadataString(metadata, "import", "source_site"),
		metadataString(metadata, "import_source_site"),
		covermeta.SourceFromURL(rawURL),
	)
	referer := ""
	if parsed, err := url.Parse(metadataString(metadata, "import", "url")); err == nil &&
		(parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
		referer = parsed.Scheme + "://" + parsed.Host + "/"
	}
	return &domain.CoverCandidate{Source: source, URL: rawURL, Referer: referer, Origin: "auto"}, nil
}

// movieCoverCandidate turns the cover value that a discovery, detail, search or
// import record carries into a provenance candidate. Local /covers paths are
// legacy mirrors rather than original sources and are never registered as
// remote candidates.
func movieCoverCandidate(movie domain.Movie) (domain.CoverCandidate, bool) {
	rawURL := strings.TrimSpace(movie.CoverURL)
	if covermeta.ValidateCoverURL(rawURL) != nil {
		return domain.CoverCandidate{}, false
	}
	source := movieCoverSource(movie)
	referer := ""
	if parsed, err := url.Parse(strings.TrimSpace(movie.URL)); err == nil &&
		(parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
		referer = parsed.Scheme + "://" + parsed.Host + "/"
	}
	return domain.CoverCandidate{
		Source: source, URL: rawURL, Referer: referer, Origin: "auto",
	}, true
}

func movieCoverSource(movie domain.Movie) string {
	// The per-field attribution is the most precise answer for the current
	// cover value: a merged record keeps the primary SourceID while a secondary
	// provider may have filled an empty cover field. Import pipelines such as
	// momo are skipped in favour of the row's actual source_site, and the title
	// attribution is never used: a title source says nothing about the image.
	return covermeta.ResolveImageSource(
		metadataString(movie.Metadata, "field_authorship", "cover_url"),
		movie.SourceID,
		metadataString(movie.Metadata, "import", "source_site"),
		metadataString(movie.Metadata, "import_source_site"),
		// An upgraded record may have neither authorship nor a loaded source id
		// on read paths; the image host is then the only surviving attribution.
		covermeta.SourceFromURL(movie.CoverURL),
	)
}

func metadataString(metadata map[string]any, path ...string) string {
	var current any = metadata
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = object[key]
	}
	if text, ok := current.(string); ok {
		return text
	}
	return ""
}

func (s *Store) Rankings(ctx context.Context, sourceID, kind string, limit int) ([]domain.Ranking, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, source_id, kind, captured_at, page, raw_hash
		FROM ranking_snapshots
		WHERE source_id = $1 AND kind = $2
		ORDER BY captured_at DESC, page ASC LIMIT $3`, sourceID, kind, limit)
	if err != nil {
		return nil, err
	}
	// Drain and close the outer cursor before issuing per-snapshot queries.
	// Holding it open while querying would pin two connections per call and
	// deadlock the pool once MaxOpenConns callers run concurrently.
	snapshots := []domain.Ranking{}
	for rows.Next() {
		var ranking domain.Ranking
		var captured time.Time
		if err := rows.Scan(&ranking.ID, &ranking.SourceID, &ranking.Kind, &captured, &ranking.Page, &ranking.RawHash); err != nil {
			rows.Close()
			return nil, err
		}
		ranking.CapturedAt = captured
		ranking.Entries = []domain.RankingEntry{}
		snapshots = append(snapshots, ranking)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for index := range snapshots {
		ranking := &snapshots[index]
		entryRows, err := s.db.QueryContext(ctx, `
			SELECT e.rank, e.score, m.id, m.normalized_code, m.title, m.release_date, m.cover_url
			FROM ranking_entries e JOIN movies m ON m.id = e.movie_id
			WHERE e.snapshot_id = $1 ORDER BY e.rank`, ranking.ID)
		if err != nil {
			return nil, err
		}
		for entryRows.Next() {
			var entry domain.RankingEntry
			var score sql.NullFloat64
			var code, release, cover sql.NullString
			if err := entryRows.Scan(&entry.Rank, &score, &entry.Movie.ID, &code, &entry.Movie.Title, &release, &cover); err != nil {
				entryRows.Close()
				return nil, err
			}
			entry.Score = score.Float64
			entry.Movie.NormalizedCode = code.String
			entry.Movie.ReleaseDate = release.String
			entry.Movie.CoverURL = cover.String
			ranking.Entries = append(ranking.Entries, entry)
		}
		if err := entryRows.Err(); err != nil {
			entryRows.Close()
			return nil, err
		}
		entryRows.Close()
	}
	return snapshots, nil
}

func (s *Store) LatestRanking(ctx context.Context, sourceID, kind string) (*domain.Ranking, error) {
	rankings, err := s.Rankings(ctx, sourceID, kind, 1)
	if err != nil {
		return nil, err
	}
	if len(rankings) == 0 {
		return nil, ErrNotFound
	}
	ranking := &rankings[0]
	for index := range ranking.Entries {
		movie, err := s.MovieByID(ctx, ranking.Entries[index].Movie.ID)
		if err != nil {
			continue
		}
		ranking.Entries[index].Movie = *movie
	}
	return ranking, nil
}

// LatestRankingPages returns every page stored under the newest captured_at,
// which is the batch timestamp written by one ranking sync run. Pages are
// ordered by page number and entries by rank, and a movie that appears on
// several pages is kept once at its best rank.
func (s *Store) LatestRankingPages(ctx context.Context, sourceID, kind string, pages int) (*domain.Ranking, error) {
	if pages <= 0 {
		pages = 1
	}
	newest, err := s.LatestRanking(ctx, sourceID, kind)
	if err != nil {
		return nil, err
	}
	snapshotIDs, err := s.latestRankingSnapshotIDs(ctx, sourceID, kind, newest.CapturedAt, pages)
	if err != nil {
		return nil, err
	}
	merged := &domain.Ranking{
		ID:         newest.ID,
		SourceID:   newest.SourceID,
		Kind:       newest.Kind,
		CapturedAt: newest.CapturedAt,
		Page:       newest.Page,
		Pages:      len(snapshotIDs),
		RawHash:    newest.RawHash,
		Entries:    []domain.RankingEntry{},
	}
	seen := map[string]int{}
	for _, snapshotID := range snapshotIDs {
		var page int
		if err := s.db.QueryRowContext(ctx, `SELECT page FROM ranking_snapshots WHERE id = $1`, snapshotID).Scan(&page); err != nil {
			return nil, mapError(err)
		}
		entries, err := s.rankingEntries(ctx, snapshotID, page)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if index, ok := seen[entry.Movie.ID]; ok {
				if entry.Rank < merged.Entries[index].Rank {
					merged.Entries[index] = entry
				}
				continue
			}
			seen[entry.Movie.ID] = len(merged.Entries)
			merged.Entries = append(merged.Entries, entry)
		}
	}
	sort.SliceStable(merged.Entries, func(i, j int) bool {
		if merged.Entries[i].Page != merged.Entries[j].Page {
			return merged.Entries[i].Page < merged.Entries[j].Page
		}
		return merged.Entries[i].Rank < merged.Entries[j].Rank
	})
	return merged, nil
}

func (s *Store) latestRankingSnapshotIDs(ctx context.Context, sourceID, kind string, newest time.Time, pages int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, page FROM ranking_snapshots
		WHERE source_id = $1 AND kind = $2 AND captured_at = $3
		ORDER BY page DESC`,
		sourceID, kind, newest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byPage := map[int]string{}
	for rows.Next() {
		var id string
		var page int
		if err := rows.Scan(&id, &page); err != nil {
			return nil, err
		}
		if _, ok := byPage[page]; !ok {
			byPage[page] = id
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	pageNumbers := make([]int, 0, len(byPage))
	for page := range byPage {
		pageNumbers = append(pageNumbers, page)
	}
	sort.Ints(pageNumbers)
	if len(pageNumbers) > pages {
		pageNumbers = pageNumbers[:pages]
	}
	ids := make([]string, 0, len(pageNumbers))
	for _, page := range pageNumbers {
		ids = append(ids, byPage[page])
	}
	return ids, nil
}

func (s *Store) rankingEntries(ctx context.Context, snapshotID string, page int) ([]domain.RankingEntry, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.rank, e.score, m.id, m.normalized_code, m.title, m.release_date, m.cover_url
		FROM ranking_entries e JOIN movies m ON m.id = e.movie_id
		WHERE e.snapshot_id = $1 ORDER BY e.rank`, snapshotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.RankingEntry{}
	for rows.Next() {
		var entry domain.RankingEntry
		var score sql.NullFloat64
		var code, release, cover sql.NullString
		if err := rows.Scan(&entry.Rank, &score, &entry.Movie.ID, &code, &entry.Movie.Title, &release, &cover); err != nil {
			return nil, err
		}
		entry.Page = page
		entry.Score = score.Float64
		entry.Movie.NormalizedCode = code.String
		entry.Movie.ReleaseDate = release.String
		entry.Movie.CoverURL = cover.String
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for index := range out {
		movie, err := s.MovieByID(ctx, out[index].Movie.ID)
		if err != nil {
			continue
		}
		out[index].Movie = *movie
	}
	return out, nil
}

func (s *Store) UpsertResource(ctx context.Context, resource *domain.Resource) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := s.upsertResourceTx(ctx, tx, resource, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) upsertResourceTx(ctx context.Context, tx *sql.Tx, resource *domain.Resource, jobID string) (bool, error) {
	incomingPostID := strings.TrimSpace(resource.PostID)
	requestedAssetType := strings.ToLower(strings.TrimSpace(resource.AssetType))
	resource.SourceID = strings.TrimSpace(resource.SourceID)
	resource.AssetType = requestedAssetType
	resource.Infohash = lower(resource.Infohash)
	resource.ED2KHash = lower(resource.ED2KHash)
	resource.TorrentSHA1 = lower(resource.TorrentSHA1)
	resource.URI = strings.TrimSpace(resource.URI)
	if resource.SourceID == "" || resource.AssetType == "" {
		return false, errors.New("resource source and asset type are required")
	}
	if resource.URI == "" {
		return false, errors.New("resource URI is required")
	}
	if resource.URIHash == "" {
		resource.URIHash = domain.HashName(resource.URI)
	}
	if resource.ID == "" {
		resource.ID = stableID("resource", resource.SourceID, resource.AssetType, resource.DedupHash())
	}
	encrypted, err := s.box.Encrypt("resource.uri", []byte(resource.URI))
	if err != nil {
		return false, fmt.Errorf("encrypt resource URI: %w", err)
	}
	quality, _ := json.Marshal(resource.Quality)
	subtitles, _ := json.Marshal(resource.Subtitles)
	metadata, _ := json.Marshal(nonNilMetadata(resource.Metadata))
	t := now()
	result, err := tx.ExecContext(ctx, `
		INSERT INTO resources(id, source_id, post_id, movie_id, asset_type, uri_encrypted, uri_hash,
			infohash, ed2k_hash, torrent_sha1, name, size_bytes, quality_json, subtitle_json,
			published_at, metadata_json, created_at, import_job_id)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb, $14::jsonb, $15, $16::jsonb, $17, $18)
		ON CONFLICT DO NOTHING
	`, resource.ID, resource.SourceID, nullable(resource.PostID), nullable(resource.MovieID),
		resource.AssetType, encrypted, resource.URIHash, nullable(resource.Infohash),
		nullable(resource.ED2KHash), nullable(resource.TorrentSHA1),
		resource.Name, nullableInt64(resource.SizeBytes), string(quality), string(subtitles),
		nullable(resource.PublishedAt), string(metadata), t, nullable(jobID))
	if err != nil {
		return false, mapError(err)
	}
	created := false
	if inserted, err := result.RowsAffected(); err != nil {
		return false, err
	} else if inserted == 0 {
		existing, err := findResourceByIdentityTx(ctx, tx, resource)
		if err != nil {
			return false, err
		}
		resource.ID = existing.ID
		resource.AssetType = existing.AssetType
		resource.Infohash = prefer(existing.Infohash, resource.Infohash)
		resource.ED2KHash = prefer(existing.ED2KHash, resource.ED2KHash)
		resource.TorrentSHA1 = prefer(existing.TorrentSHA1, resource.TorrentSHA1)
		resource.PostID = prefer(existing.PostID, incomingPostID)
		resource.MovieID = prefer(existing.MovieID, resource.MovieID)
		resource.Name = preferQuality(existing.Name, resource.Name)
		if resource.SizeBytes == 0 {
			resource.SizeBytes = existing.SizeBytes
		}
		resource.PublishedAt = prefer(existing.PublishedAt, resource.PublishedAt)
		resource.URIHash = existing.URIHash
		if _, err := tx.ExecContext(ctx, `
			UPDATE resources SET movie_id=$1, infohash=$2, ed2k_hash=$3, torrent_sha1=$4,
				name=$5, size_bytes=$6, quality_json=$7::jsonb, subtitle_json=$8::jsonb,
				published_at=$9, metadata_json=metadata_json || $10::jsonb
			WHERE id=$11`,
			nullable(resource.MovieID), nullable(resource.Infohash), nullable(resource.ED2KHash),
			nullable(resource.TorrentSHA1), resource.Name, nullableInt64(resource.SizeBytes),
			string(quality), string(subtitles), nullable(resource.PublishedAt), string(metadata), resource.ID,
		); err != nil {
			return false, mapError(err)
		}
	} else {
		created = true
	}
	if incomingPostID != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO resource_posts(resource_id, post_id, created_at, import_job_id)
			VALUES($1, $2, $3, $4)
			ON CONFLICT (resource_id, post_id) DO UPDATE SET import_job_id=NULL
			WHERE resource_posts.import_job_id IS NOT NULL
				AND resource_posts.import_job_id IS DISTINCT FROM excluded.import_job_id`, resource.ID, incomingPostID, t, nullable(jobID)); err != nil {
			return false, mapError(err)
		}
	}
	if resource.Payload != nil {
		if err := s.upsertResourcePayloadTx(ctx, tx, resource.ID, resource.Payload); err != nil {
			return false, err
		}
	}
	return created, nil
}

type resourceIdentityRow struct {
	ID          string
	AssetType   string
	URIHash     string
	Infohash    string
	ED2KHash    string
	TorrentSHA1 string
	PostID      string
	MovieID     string
	Name        string
	SizeBytes   int64
	PublishedAt string
}

func findResourceByIdentityTx(ctx context.Context, tx *sql.Tx, resource *domain.Resource) (resourceIdentityRow, error) {
	type lookup struct {
		clause string
		args   []any
	}
	var lookups []lookup
	addHash := func(column, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		lookups = append(lookups, lookup{
			clause: fmt.Sprintf(`lower(btrim(%s)) = $1 AND btrim(%s) <> ''`, column, column),
			args:   []any{strings.ToLower(value)},
		})
	}
	addHash("infohash", resource.Infohash)
	addHash("ed2k_hash", resource.ED2KHash)
	addHash("torrent_sha1", resource.TorrentSHA1)
	if resource.URIHash != "" {
		lookups = append(lookups, lookup{
			clause: `source_id = $1 AND asset_type = $2 AND uri_hash = $3`,
			args:   []any{resource.SourceID, resource.AssetType, resource.URIHash},
		})
	}
	if len(lookups) == 0 {
		return resourceIdentityRow{}, fmt.Errorf("%w: resource identity missing", ErrConflict)
	}
	// Run each identity lookup separately so PostgreSQL can use the matching
	// functional/composite unique index. A single OR predicate over all
	// identities degenerates into a full table scan during a large re-import.
	for _, candidate := range lookups {
		query := `
			SELECT id, asset_type, uri_hash, coalesce(infohash,''), coalesce(ed2k_hash,''),
				coalesce(torrent_sha1,''), coalesce(post_id,''), coalesce(movie_id,''),
				coalesce(name,''), coalesce(size_bytes,0), coalesce(published_at,'')
			FROM resources WHERE ` + candidate.clause + `
			ORDER BY created_at, id LIMIT 1`
		var row resourceIdentityRow
		err := tx.QueryRowContext(ctx, query, candidate.args...).Scan(
			&row.ID, &row.AssetType, &row.URIHash, &row.Infohash, &row.ED2KHash,
			&row.TorrentSHA1, &row.PostID, &row.MovieID, &row.Name, &row.SizeBytes, &row.PublishedAt,
		)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return row, mapError(err)
		}
		return row, nil
	}
	return resourceIdentityRow{}, fmt.Errorf("%w: resource identity conflict", ErrConflict)
}

func prefer(existing, candidate string) string {
	if strings.TrimSpace(existing) != "" {
		return existing
	}
	return candidate
}

func preferQuality(existing, candidate string) string {
	existing = strings.TrimSpace(existing)
	candidate = strings.TrimSpace(candidate)
	if existing == "" {
		return candidate
	}
	if candidate == "" {
		return existing
	}
	if len(candidate) > len(existing) {
		return candidate
	}
	return existing
}

func (s *Store) SaveResourcePayload(ctx context.Context, resourceID string, payload domain.TorrentPayload) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.upsertResourcePayloadTx(ctx, tx, resourceID, &payload); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) upsertResourcePayloadTx(ctx context.Context, tx *sql.Tx, resourceID string, payload *domain.TorrentPayload) error {
	if payload == nil {
		return nil
	}
	if resourceID == "" {
		return errors.New("payload resource id is required")
	}
	if int64(len(payload.Data)) > MaxTorrentPayloadBytes {
		return fmt.Errorf("torrent payload exceeds %d bytes", MaxTorrentPayloadBytes)
	}
	if int64(len(payload.Data)) == 0 {
		return errors.New("torrent payload is empty")
	}
	if strings.TrimSpace(payload.FileName) == "" {
		return errors.New("torrent payload filename is required")
	}
	if payload.Size == 0 {
		payload.Size = int64(len(payload.Data))
	}
	if payload.MIMEType == "" {
		payload.MIMEType = "application/x-bittorrent"
	}
	if payload.SHA256 == "" {
		payload.SHA256 = domain.HashName(string(payload.Data))
	}
	encrypted, err := s.box.Encrypt("resource.payload:"+resourceID, payload.Data)
	if err != nil {
		return fmt.Errorf("encrypt torrent payload: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO resource_payloads(resource_id, payload_encrypted, file_name, mime_type,
			size_bytes, sha256, created_at)
		VALUES($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT(resource_id) DO UPDATE SET payload_encrypted=excluded.payload_encrypted,
			file_name=excluded.file_name, mime_type=excluded.mime_type,
			size_bytes=excluded.size_bytes, sha256=excluded.sha256, created_at=excluded.created_at
	`, resourceID, encrypted, payload.FileName, payload.MIMEType, payload.Size,
		strings.ToLower(payload.SHA256), now()); err != nil {
		return mapError(err)
	}
	return nil
}

func (s *Store) LoadResourcePayload(ctx context.Context, resourceID string) (*domain.TorrentPayload, error) {
	var payload domain.TorrentPayload
	var encrypted []byte
	err := s.db.QueryRowContext(ctx, `
		SELECT payload_encrypted, file_name, mime_type, size_bytes, sha256
		FROM resource_payloads WHERE resource_id = $1`, resourceID,
	).Scan(&encrypted, &payload.FileName, &payload.MIMEType, &payload.Size, &payload.SHA256)
	if err != nil {
		return nil, mapError(err)
	}
	plaintext, err := s.box.Decrypt("resource.payload:"+resourceID, encrypted)
	if err != nil {
		return nil, fmt.Errorf("decrypt torrent payload: %w", err)
	}
	if int64(len(plaintext)) > MaxTorrentPayloadBytes {
		return nil, errors.New("stored torrent payload exceeds limit")
	}
	payload.Data = plaintext
	return &payload, nil
}

func (s *Store) ResourceURI(ctx context.Context, resourceID string) (string, error) {
	var encrypted []byte
	err := s.db.QueryRowContext(ctx, `SELECT uri_encrypted FROM resources WHERE id = $1`, resourceID).Scan(&encrypted)
	if err != nil {
		return "", mapError(err)
	}
	plaintext, err := s.box.Decrypt("resource.uri", encrypted)
	if err != nil {
		return "", fmt.Errorf("decrypt resource URI: %w", err)
	}
	return string(plaintext), nil
}

func (s *Store) UpsertContentPostRecord(ctx context.Context, post *domain.ContentPost) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := upsertContentPostTx(ctx, tx, post, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func upsertContentPostTx(ctx context.Context, tx *sql.Tx, post *domain.ContentPost, jobID string) (bool, error) {
	post.SourceID = strings.TrimSpace(post.SourceID)
	post.ExternalID = strings.TrimSpace(post.ExternalID)
	if post.SourceID == "" || post.ExternalID == "" {
		return false, errors.New("content post source and external id are required")
	}
	if post.ID == "" {
		post.ID = stableID("post", post.SourceID, post.ExternalID)
	}
	if post.ContentHash == "" {
		post.ContentHash = domain.HashName(strings.Join([]string{
			strings.TrimSpace(post.Title), strings.TrimSpace(post.BodyText),
		}, "\x00"))
	}
	warnings := post.ParseWarnings
	if warnings == nil {
		warnings = []string{}
	}
	warningsJSON, _ := json.Marshal(warnings)
	metadataJSON := contentPostMetadataJSON(post)
	degraded := contentPostIsDegraded(post)
	t := now()
	var created bool
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO content_posts(id, source_id, external_id, forum_id, title, url, author,
			published_at, body_text, content_hash, parse_warnings_json, metadata_json, fetched_at, import_job_id)
	VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12::jsonb, $13, $14)
		ON CONFLICT(source_id, external_id) DO UPDATE SET
			-- A placeholder for a thread that could not be fetched only fills an
			-- empty/placeholder row. A row that was actually parsed keeps every
			-- valid field and its linked resources, even when the parse produced
			-- only attachments, links or images and no body text.
			forum_id=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.forum_id ELSE excluded.forum_id END,
			title=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.title ELSE excluded.title END,
			url=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.url ELSE excluded.url END,
			author=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.author ELSE excluded.author END,
			published_at=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.published_at ELSE excluded.published_at END,
			body_text=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.body_text ELSE excluded.body_text END,
			content_hash=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.content_hash ELSE excluded.content_hash END,
			parse_warnings_json=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.parse_warnings_json ELSE excluded.parse_warnings_json END,
			metadata_json=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.metadata_json
				ELSE content_posts.metadata_json || excluded.metadata_json END,
			import_job_id=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.import_job_id
				WHEN content_posts.import_job_id = excluded.import_job_id
				THEN content_posts.import_job_id END,
			fetched_at=CASE WHEN $15 AND NOT (
					content_posts.parse_warnings_json @> '["thread_unavailable"]'::jsonb OR
					content_posts.parse_warnings_json @> '["thread_permission_denied"]'::jsonb)
				THEN content_posts.fetched_at ELSE excluded.fetched_at END
		RETURNING id, (xmax = 0)
	`, post.ID, post.SourceID, post.ExternalID, nullable(post.ForumID), post.Title,
		post.URL, nullable(post.Author), nullable(post.PublishedAt), nullable(post.BodyText),
		post.ContentHash, string(warningsJSON), metadataJSON, t, nullable(jobID), degraded).Scan(&post.ID, &created); err != nil {
		return false, mapError(err)
	}
	post.FetchedAt = t
	return created, nil
}

// contentPostIsDegraded reports whether the incoming row stands in for a thread
// that could not be parsed. Only these rows are barred from overwriting an
// existing parsed body.
func contentPostIsDegraded(post *domain.ContentPost) bool {
	for _, warning := range post.ParseWarnings {
		switch warning {
		case "thread_unavailable", "thread_permission_denied":
			return true
		}
	}
	return false
}

func contentPostMetadataJSON(post *domain.ContentPost) string {
	metadata := make(map[string]any, len(post.Metadata)+1)
	for key, value := range post.Metadata {
		if strings.TrimSpace(key) != "" {
			metadata[key] = value
		}
	}
	if len(post.Images) > 0 {
		metadata["images"] = post.Images
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func decodeContentPostMetadata(raw string, post *domain.ContentPost) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	if json.Unmarshal([]byte(raw), &post.Metadata) != nil {
		return
	}
	if value, ok := post.Metadata["images"]; ok {
		encoded, _ := json.Marshal(value)
		_ = json.Unmarshal(encoded, &post.Images)
	}
}

// ContentBundleSaveResult reports what a bundle write actually changed, so a
// capture can distinguish extracted resources from newly inserted ones.
type ContentBundleSaveResult struct {
	PostCreated       bool
	ResourcesCreated  int
	ResourcesExisting int
}

func (s *Store) SaveContentBundle(ctx context.Context, post *domain.ContentPost, resources []domain.Resource) error {
	_, err := s.SaveContentBundleWithResult(ctx, post, resources)
	return err
}

func (s *Store) SaveContentBundleWithResult(ctx context.Context, post *domain.ContentPost, resources []domain.Resource) (ContentBundleSaveResult, error) {
	var result ContentBundleSaveResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	created, err := upsertContentPostTx(ctx, tx, post, "")
	if err != nil {
		return result, err
	}
	result.PostCreated = created
	for i := range resources {
		if resources[i].SourceID == "" {
			resources[i].SourceID = post.SourceID
		}
		if resources[i].PostID == "" {
			resources[i].PostID = post.ID
		}
		createdResource, err := s.upsertResourceTx(ctx, tx, &resources[i], "")
		if err != nil {
			return result, err
		}
		if createdResource {
			result.ResourcesCreated++
		} else {
			result.ResourcesExisting++
		}
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	s.bumpCollectionVersion()
	return result, nil
}

// ContentPostByID loads one full post for the authenticated detail view. The
// list endpoint returns only excerpts in lightweight mode; this is the explicit
// on-demand read that restores the complete body, warnings and metadata.
func (s *Store) ContentPostByID(ctx context.Context, id string) (*domain.ContentPost, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrNotFound
	}
	var post domain.ContentPost
	var forumID, author, published, body, warningsJSON, metadataJSON string
	var fetched time.Time
	err := s.db.QueryRowContext(ctx, `
		SELECT id, source_id, external_id, coalesce(forum_id,''), title, url,
			coalesce(author,''), coalesce(published_at,''), coalesce(body_text,''),
			content_hash, coalesce(parse_warnings_json,'[]'::jsonb)::text,
			coalesce(metadata_json,'{}'::jsonb)::text, fetched_at
		FROM content_posts WHERE id = $1`, id,
	).Scan(&post.ID, &post.SourceID, &post.ExternalID, &forumID, &post.Title, &post.URL,
		&author, &published, &body, &post.ContentHash, &warningsJSON, &metadataJSON, &fetched)
	if err != nil {
		return nil, mapError(err)
	}
	post.ForumID = forumID
	post.Author = author
	post.PublishedAt = published
	post.BodyText = body
	post.FetchedAt = fetched
	_ = json.Unmarshal([]byte(warningsJSON), &post.ParseWarnings)
	decodeContentPostMetadata(metadataJSON, &post)
	return &post, nil
}

func (s *Store) ContentPostByExternalID(ctx context.Context, sourceID, externalID string) (*domain.ContentPost, error) {
	var post domain.ContentPost
	var forumID, author, published, body, warningsJSON, metadataJSON string
	var fetched time.Time
	err := s.db.QueryRowContext(ctx, `
		SELECT id, source_id, external_id, coalesce(forum_id,''), title, url,
			coalesce(author,''), coalesce(published_at,''), coalesce(body_text,''),
			content_hash, coalesce(parse_warnings_json,'[]'::jsonb)::text,
			coalesce(metadata_json,'{}'::jsonb)::text, fetched_at
		FROM content_posts WHERE source_id = $1 AND external_id = $2`,
		sourceID, externalID,
	).Scan(&post.ID, &post.SourceID, &post.ExternalID, &forumID, &post.Title, &post.URL,
		&author, &published, &body, &post.ContentHash, &warningsJSON, &metadataJSON, &fetched)
	if err != nil {
		return nil, mapError(err)
	}
	post.ForumID = forumID
	post.Author = author
	post.PublishedAt = published
	post.BodyText = body
	post.FetchedAt = fetched
	_ = json.Unmarshal([]byte(warningsJSON), &post.ParseWarnings)
	decodeContentPostMetadata(metadataJSON, &post)
	return &post, nil
}

func scanResourceRow(row rowScanner, resource *domain.Resource) error {
	var qualityJSON, subtitleJSON, metadataJSON, body string
	var created time.Time
	if err := row.Scan(&resource.ID, &resource.SourceID, &resource.PostID, &resource.MovieID,
		&resource.AssetType, &resource.URIHash, &resource.Infohash, &resource.ED2KHash,
		&resource.TorrentSHA1, &resource.Name, &resource.SizeBytes, &qualityJSON,
		&subtitleJSON, &resource.PublishedAt, &metadataJSON, &created, &body); err != nil {
		return err
	}
	resource.BodyText = body
	resource.Attachment = resource.Name
	_ = json.Unmarshal([]byte(qualityJSON), &resource.Quality)
	_ = json.Unmarshal([]byte(subtitleJSON), &resource.Subtitles)
	if metadataJSON != "" {
		_ = json.Unmarshal([]byte(metadataJSON), &resource.Metadata)
	}
	resource.CreatedAt = created
	return nil
}

func (s *Store) ResourcesForMovie(ctx context.Context, movieID string) ([]domain.Resource, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.source_id, coalesce(r.post_id,''), coalesce(r.movie_id,''), r.asset_type,
			r.uri_hash, coalesce(r.infohash,''), coalesce(r.ed2k_hash,''), coalesce(r.torrent_sha1,''),
			coalesce(r.name,''), coalesce(r.size_bytes,0), coalesce(r.quality_json,'[]'::jsonb)::text,
			coalesce(r.subtitle_json,'[]'::jsonb)::text, coalesce(r.published_at,''),
			coalesce(r.metadata_json,'{}'::jsonb)::text, r.created_at,
			coalesce(p.body_text,'')
		FROM resources r LEFT JOIN content_posts p ON p.id = r.post_id
		WHERE r.movie_id = $1 ORDER BY r.created_at, r.id`, movieID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Resource
	for rows.Next() {
		var resource domain.Resource
		if err := scanResourceRow(rows, &resource); err != nil {
			return nil, err
		}
		out = append(out, resource)
	}
	return out, rows.Err()
}

func (s *Store) ResourceByID(ctx context.Context, resourceID string) (*domain.Resource, error) {
	var resource domain.Resource
	row := s.db.QueryRowContext(ctx, `
		SELECT r.id, r.source_id, coalesce(r.post_id,''), coalesce(r.movie_id,''), r.asset_type,
			r.uri_hash, coalesce(r.infohash,''), coalesce(r.ed2k_hash,''), coalesce(r.torrent_sha1,''),
			coalesce(r.name,''), coalesce(r.size_bytes,0), coalesce(r.quality_json,'[]'::jsonb)::text,
			coalesce(r.subtitle_json,'[]'::jsonb)::text, coalesce(r.published_at,''),
			coalesce(r.metadata_json,'{}'::jsonb)::text, r.created_at,
			coalesce(p.body_text,'')
		FROM resources r LEFT JOIN content_posts p ON p.id = r.post_id
		WHERE r.id = $1`, resourceID,
	)
	if err := scanResourceRow(row, &resource); err != nil {
		return nil, mapError(err)
	}
	return &resource, nil
}

func (s *Store) AllResources(ctx context.Context, limit int) ([]domain.Resource, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.source_id, coalesce(r.post_id,''), coalesce(r.movie_id,''), r.asset_type,
			r.uri_hash, coalesce(r.infohash,''), coalesce(r.ed2k_hash,''), coalesce(r.torrent_sha1,''),
			coalesce(r.name,''), coalesce(r.size_bytes,0), coalesce(r.quality_json,'[]'::jsonb)::text,
			coalesce(r.subtitle_json,'[]'::jsonb)::text, coalesce(r.published_at,''),
			coalesce(r.metadata_json,'{}'::jsonb)::text, r.created_at,
			coalesce(p.body_text,'')
		FROM resources r LEFT JOIN content_posts p ON p.id = r.post_id
		ORDER BY r.created_at DESC, r.id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Resource
	for rows.Next() {
		var resource domain.Resource
		if err := scanResourceRow(rows, &resource); err != nil {
			return nil, err
		}
		out = append(out, resource)
	}
	return out, rows.Err()
}

func (s *Store) ResourceDedupExists(ctx context.Context, resource domain.Resource) (bool, error) {
	var count int
	queries := []struct {
		sql  string
		args []any
	}{
		{`SELECT count(*) FROM resources WHERE lower(btrim(infohash)) = $1 AND btrim(infohash) <> ''`, []any{lower(resource.Infohash)}},
		{`SELECT count(*) FROM resources WHERE lower(btrim(ed2k_hash)) = $1 AND btrim(ed2k_hash) <> ''`, []any{lower(resource.ED2KHash)}},
		{`SELECT count(*) FROM resources WHERE lower(btrim(torrent_sha1)) = $1 AND btrim(torrent_sha1) <> ''`, []any{lower(resource.TorrentSHA1)}},
		{`SELECT count(*) FROM resources WHERE source_id = $1 AND asset_type = $2 AND uri_hash = $3`, []any{resource.SourceID, resource.AssetType, resource.URIHash}},
	}
	for _, q := range queries {
		arg := q.args[0]
		if str, ok := arg.(string); ok && str == "" {
			continue
		}
		if err := s.db.QueryRowContext(ctx, q.sql, q.args...).Scan(&count); err != nil {
			return false, err
		}
		if count > 0 {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) SaveSetting(ctx context.Context, key string, value []byte, isSecret bool) error {
	encrypted, err := s.box.Encrypt("setting:"+key, value)
	if err != nil {
		return fmt.Errorf("encrypt setting: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO settings(key, value_encrypted, is_secret, updated_at)
		VALUES($1, $2, $3, $4)
		ON CONFLICT(key) DO UPDATE SET value_encrypted=excluded.value_encrypted,
			is_secret=excluded.is_secret, updated_at=excluded.updated_at
	`, key, encrypted, isSecret, now())
	return mapError(err)
}

func (s *Store) LoadSetting(ctx context.Context, key string) ([]byte, bool, error) {
	var encrypted []byte
	var secretFlag bool
	err := s.db.QueryRowContext(ctx, `SELECT value_encrypted, is_secret FROM settings WHERE key = $1`, key).Scan(&encrypted, &secretFlag)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, ErrNotFound
	}
	if err != nil {
		return nil, false, err
	}
	plaintext, err := s.box.Decrypt("setting:"+key, encrypted)
	if err != nil {
		return nil, secretFlag, err
	}
	return plaintext, secretFlag, nil
}

func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM settings WHERE key = $1`, key)
	return err
}

func (s *Store) RawSettingBytes(ctx context.Context, key string) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT value_encrypted FROM settings WHERE key = $1`, key).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return data, err
}

func (s *Store) InsertDeliveryTarget(ctx context.Context, id, kind, name string, enabled bool) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO delivery_targets(id, kind, name, enabled) VALUES($1, $2, $3, $4)
		ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, name=excluded.name, enabled=excluded.enabled
	`, id, kind, name, enabled)
	return mapError(err)
}

func (s *Store) InsertDeliveryJob(ctx context.Context, id, movieID, resourceID, targetID, savePath, deliveryKey, state string) error {
	t := now()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO delivery_jobs(id, movie_id, resource_id, target_id, save_path, delivery_key, state, created_at, updated_at)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, id, movieID, resourceID, targetID, savePath, deliveryKey, state, t, t)
	return mapError(err)
}

func (s *Store) CreateOrGetDeliveryJob(ctx context.Context, job domain.DeliveryJob) (*domain.DeliveryJob, bool, error) {
	job.TargetID = strings.TrimSpace(job.TargetID)
	job.DeliveryKey = strings.ToLower(strings.TrimSpace(job.DeliveryKey))
	job.State = domain.DeliveryState(strings.ToLower(strings.TrimSpace(string(job.State))))
	if job.State == "" {
		job.State = domain.DeliveryPending
	}
	if job.State != domain.DeliveryPending {
		return nil, false, fmt.Errorf("%w: new delivery jobs must start pending", ErrInvalidState)
	}
	if job.TargetID == "" || job.DeliveryKey == "" || job.MovieID == "" || job.ResourceID == "" {
		return nil, false, errors.New("delivery job target, key, movie, and resource are required")
	}
	if job.ID == "" {
		job.ID = stableID("job", job.TargetID, job.DeliveryKey)
	}
	t := now()
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO delivery_jobs(id, movie_id, resource_id, target_id, save_path, delivery_key,
			state, created_at, updated_at)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT DO NOTHING
	`, job.ID, job.MovieID, job.ResourceID, job.TargetID, job.SavePath, job.DeliveryKey,
		string(job.State), t, t)
	if err != nil {
		return nil, false, mapError(err)
	}
	if inserted, err := result.RowsAffected(); err != nil {
		return nil, false, err
	} else if inserted == 1 {
		job.CreatedAt = t
		job.UpdatedAt = t
		return &job, true, nil
	}
	existing, err := s.deliveryJobByKey(ctx, job.DeliveryKey)
	if err != nil {
		return nil, false, err
	}
	return existing, false, nil
}

func (s *Store) DeliveryJobByKey(ctx context.Context, deliveryKey string) (*domain.DeliveryJob, error) {
	return s.deliveryJobByKey(ctx, strings.ToLower(strings.TrimSpace(deliveryKey)))
}

func (s *Store) DeliveryJobByID(ctx context.Context, id string) (*domain.DeliveryJob, error) {
	return scanDeliveryJob(s.db.QueryRowContext(ctx, `
		SELECT id, movie_id, resource_id, target_id, save_path, delivery_key, state,
			retry_round, coalesce(external_id,''), created_at, updated_at
		FROM delivery_jobs WHERE id = $1`, id))
}

func (s *Store) deliveryJobByKey(ctx context.Context, deliveryKey string) (*domain.DeliveryJob, error) {
	return scanDeliveryJob(s.db.QueryRowContext(ctx, `
		SELECT id, movie_id, resource_id, target_id, save_path, delivery_key, state,
			retry_round, coalesce(external_id,''), created_at, updated_at
		FROM delivery_jobs WHERE lower(btrim(delivery_key)) = $1`, deliveryKey))
}

func scanDeliveryJob(row rowScanner) (*domain.DeliveryJob, error) {
	var job domain.DeliveryJob
	var state string
	var created, updated time.Time
	if err := row.Scan(&job.ID, &job.MovieID, &job.ResourceID, &job.TargetID, &job.SavePath,
		&job.DeliveryKey, &state, &job.RetryRound, &job.ExternalID, &created, &updated); err != nil {
		return nil, mapError(err)
	}
	job.State = domain.DeliveryState(state)
	job.CreatedAt = created
	job.UpdatedAt = updated
	return &job, nil
}

func (s *Store) TransitionDeliveryJob(ctx context.Context, id string, to domain.DeliveryState, externalID string) error {
	to = domain.DeliveryState(strings.ToLower(strings.TrimSpace(string(to))))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var currentRaw string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM delivery_jobs WHERE id = $1 FOR UPDATE`, id).Scan(&currentRaw); err != nil {
		return mapError(err)
	}
	current := domain.DeliveryState(strings.ToLower(strings.TrimSpace(currentRaw)))
	if current != to && !deliveryTransitionAllowed(current, to) {
		return fmt.Errorf("%w: %s to %s", ErrInvalidState, current, to)
	}
	if current == to {
		if externalID != "" {
			if _, err := tx.ExecContext(ctx,
				`UPDATE delivery_jobs SET external_id=$1, updated_at=$2 WHERE id=$3`,
				externalID, now(), id,
			); err != nil {
				return mapError(err)
			}
		}
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE delivery_jobs SET state=$1, external_id=coalesce(nullif($2,''), external_id),
			updated_at=$3 WHERE id=$4`,
		string(to), externalID, now(), id,
	); err != nil {
		return mapError(err)
	}
	return tx.Commit()
}

func deliveryTransitionAllowed(from, to domain.DeliveryState) bool {
	switch from {
	case domain.DeliveryPending:
		return to == domain.DeliverySubmitted || to == domain.DeliverySkippedDuplicate || to == domain.DeliveryFailed
	case domain.DeliverySubmitted:
		// A submitted task can still fail remotely (offline task reports
		// OFFLINE_ERROR), so submitted -> failed must be legal. Otherwise the
		// refresh path returns ErrInvalidState and the job is stuck forever.
		return to == domain.DeliveryDownloading || to == domain.DeliveryCompleted || to == domain.DeliveryFailed
	case domain.DeliveryDownloading:
		return to == domain.DeliveryCompleted || to == domain.DeliveryFailed
	case domain.DeliveryFailed:
		return to == domain.DeliveryPending
	default:
		return false
	}
}

func (s *Store) RetryFailedDeliveryJob(ctx context.Context, id string) error {
	_, err := s.PrepareDeliveryRetry(ctx, id)
	return err
}

// PrepareDeliveryRetry moves a failed job back to pending and opens a new
// attempt round. It is idempotent for a job that is already pending because a
// concurrent caller may have prepared it first.
func (s *Store) PrepareDeliveryRetry(ctx context.Context, id string) (*domain.DeliveryJob, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var currentRaw string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM delivery_jobs WHERE id = $1 FOR UPDATE`, id).Scan(&currentRaw); err != nil {
		return nil, mapError(err)
	}
	current := domain.DeliveryState(strings.ToLower(strings.TrimSpace(currentRaw)))
	switch current {
	case domain.DeliveryFailed:
		if _, err := tx.ExecContext(ctx, `
			UPDATE delivery_jobs SET state=$1, retry_round=retry_round+1, updated_at=$2
			WHERE id=$3`, string(domain.DeliveryPending), now(), id,
		); err != nil {
			return nil, mapError(err)
		}
	case domain.DeliveryPending:
	default:
		return nil, fmt.Errorf("%w: %s to pending", ErrInvalidState, current)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.DeliveryJobByID(ctx, id)
}

// RevertDeliveryRetry undoes PrepareDeliveryRetry when the resubmission could
// not even start. It only acts on a job that is still pending and has not
// recorded an attempt in its current round, so a concurrent retry that already
// left pending is never reset.
func (s *Store) RevertDeliveryRetry(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var stateRaw string
	var round int
	if err := tx.QueryRowContext(ctx,
		`SELECT state, retry_round FROM delivery_jobs WHERE id = $1 FOR UPDATE`, id,
	).Scan(&stateRaw, &round); err != nil {
		return mapError(err)
	}
	state := domain.DeliveryState(strings.ToLower(strings.TrimSpace(stateRaw)))
	if state != domain.DeliveryPending || round <= 0 {
		return nil
	}
	var attempts int
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM delivery_attempts WHERE job_id = $1 AND retry_round = $2`, id, round,
	).Scan(&attempts); err != nil {
		return mapError(err)
	}
	if attempts > 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE delivery_jobs SET state=$1, retry_round=retry_round-1, updated_at=$2
		WHERE id=$3`, string(domain.DeliveryFailed), now(), id,
	); err != nil {
		return mapError(err)
	}
	return tx.Commit()
}

func (s *Store) AppendDeliveryAttempt(ctx context.Context, jobID, status, errorKind, errorText string, startedAt, finishedAt time.Time) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// Lock the job row first so concurrent attempts cannot both observe a
	// count below the limit.
	var round int
	if err := tx.QueryRowContext(ctx,
		`SELECT retry_round FROM delivery_jobs WHERE id = $1 FOR UPDATE`, jobID).Scan(&round); err != nil {
		return 0, mapError(err)
	}
	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM delivery_attempts WHERE job_id = $1 AND retry_round = $2`, jobID, round,
	).Scan(&count); err != nil {
		return 0, err
	}
	if count >= 3 {
		return count, ErrAttemptLimit
	}
	attemptNo := count + 1
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	finished := sql.NullTime{}
	if !finishedAt.IsZero() {
		finished = sql.NullTime{Time: finishedAt.UTC(), Valid: true}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO delivery_attempts(id, job_id, attempt_no, retry_round, status, error_kind,
			error_text_redacted, started_at, finished_at)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, stableID("attempt", jobID, strconv.Itoa(round), strconv.Itoa(attemptNo)), jobID, attemptNo, round,
		strings.TrimSpace(status), nullable(strings.TrimSpace(errorKind)),
		nullable(safeAttemptError(errorText)), startedAt.UTC(), finished,
	); err != nil {
		return 0, mapError(err)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return attemptNo, nil
}

func (s *Store) DeliveryAttemptCount(ctx context.Context, jobID string) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM delivery_attempts a
		JOIN delivery_jobs j ON j.id = a.job_id AND j.retry_round = a.retry_round
		WHERE a.job_id = $1`, jobID).Scan(&count)
	return count, err
}

// DeliveryAttemptHistory returns the total, all-round attempt count used for
// reporting; DeliveryAttemptCount is the current round's budget usage.
func (s *Store) DeliveryAttemptHistory(ctx context.Context, jobID string) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM delivery_attempts WHERE job_id = $1`, jobID).Scan(&count)
	return count, err
}

func safeAttemptError(value string) string {
	value = strings.TrimSpace(value)
	lowerValue := strings.ToLower(value)
	for _, marker := range []string{"magnet:", "ed2k:", "://", "cookie", "pass" + "word", "token"} {
		if strings.Contains(lowerValue, marker) {
			return "redacted delivery error"
		}
	}
	if len(value) > 240 {
		value = value[:240]
	}
	return value
}

func (s *Store) DeliveryJobsByCodeTarget(ctx context.Context, code, target string) ([]domain.DeliveryJobView, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT j.id, j.movie_id, j.resource_id, j.target_id, j.save_path, j.delivery_key,
			j.state, j.retry_round, coalesce(j.external_id,''), j.created_at, j.updated_at,
			r.asset_type, coalesce(r.name,''), coalesce(m.normalized_code,''), m.title
		FROM delivery_jobs j
		JOIN movies m ON m.id = j.movie_id
		JOIN resources r ON r.id = j.resource_id
		WHERE upper(btrim(m.normalized_code)) = upper(btrim($1))
			AND lower(btrim(j.target_id)) = lower(btrim($2))
		ORDER BY j.created_at, j.id`, code, target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.DeliveryJobView{}
	for rows.Next() {
		var view domain.DeliveryJobView
		var state string
		var created, updated time.Time
		if err := rows.Scan(&view.ID, &view.MovieID, &view.ResourceID, &view.TargetID,
			&view.SavePath, &view.DeliveryKey, &state, &view.RetryRound, &view.ExternalID, &created, &updated,
			&view.AssetType, &view.Name, &view.MovieCode, &view.MovieTitle); err != nil {
			return nil, err
		}
		view.State = domain.DeliveryState(state)
		view.CreatedAt = created
		view.UpdatedAt = updated
		out = append(out, view)
	}
	return out, rows.Err()
}

func (s *Store) DeliveryJobs(ctx context.Context, limit int) ([]domain.DeliveryJobView, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT j.id, j.movie_id, j.resource_id, j.target_id, j.save_path, j.delivery_key,
			j.state, j.retry_round, coalesce(j.external_id,''), j.created_at, j.updated_at,
			r.asset_type, coalesce(r.name,''), coalesce(m.normalized_code,''), m.title
		FROM delivery_jobs j
		JOIN movies m ON m.id = j.movie_id
		JOIN resources r ON r.id = j.resource_id
		ORDER BY j.updated_at DESC, j.id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.DeliveryJobView{}
	for rows.Next() {
		var view domain.DeliveryJobView
		var state string
		var created, updated time.Time
		if err := rows.Scan(&view.ID, &view.MovieID, &view.ResourceID, &view.TargetID,
			&view.SavePath, &view.DeliveryKey, &state, &view.RetryRound, &view.ExternalID, &created, &updated,
			&view.AssetType, &view.Name, &view.MovieCode, &view.MovieTitle); err != nil {
			return nil, err
		}
		view.State = domain.DeliveryState(state)
		view.CreatedAt = created
		view.UpdatedAt = updated
		out = append(out, view)
	}
	return out, rows.Err()
}

func (s *Store) ActiveDeliveryJobs(ctx context.Context, limit int) ([]domain.DeliveryJobView, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT j.id, j.movie_id, j.resource_id, j.target_id, j.save_path, j.delivery_key,
			j.state, j.retry_round, coalesce(j.external_id,''), j.created_at, j.updated_at,
			r.asset_type, coalesce(r.name,''), coalesce(m.normalized_code,''), m.title
		FROM delivery_jobs j
		JOIN movies m ON m.id = j.movie_id
		JOIN resources r ON r.id = j.resource_id
		WHERE j.state IN ('submitted', 'downloading')
		ORDER BY j.updated_at, j.id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.DeliveryJobView{}
	for rows.Next() {
		var view domain.DeliveryJobView
		var state string
		var created, updated time.Time
		if err := rows.Scan(&view.ID, &view.MovieID, &view.ResourceID, &view.TargetID,
			&view.SavePath, &view.DeliveryKey, &state, &view.RetryRound,
			&view.ExternalID, &created, &updated, &view.AssetType, &view.Name,
			&view.MovieCode, &view.MovieTitle); err != nil {
			return nil, err
		}
		view.State = domain.DeliveryState(state)
		view.CreatedAt = created
		view.UpdatedAt = updated
		out = append(out, view)
	}
	return out, rows.Err()
}

func (s *Store) DeliveryJobExists(ctx context.Context, deliveryKey string) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM delivery_jobs
		WHERE lower(btrim(delivery_key)) = lower(btrim($1))`, deliveryKey).Scan(&count)
	return count > 0, err
}

func (s *Store) ListSources(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, name, coalesce(base_url,''), enabled FROM sources ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, kind, name, base string
		var enabled bool
		if err := rows.Scan(&id, &kind, &name, &base, &enabled); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "kind": kind, "name": name, "base_url": base, "enabled": enabled})
	}
	return out, rows.Err()
}

func (s *Store) SeedSources(ctx context.Context) error {
	for _, spec := range []struct{ id, kind, name, base string }{
		{"avfan", "discovery", "AVFan", "https://avfan.com"},
		{"javdb", "discovery", "JavDB", "https://javdb.com"},
		{"javdbapi", "discovery", "JavDB App API", ""},
		{"sehuatang", "content", "SeHuaTang", ""},
		{"agaghhh", "content", "x1080", ""},
		{"emby", "library", "Emby", ""},
		{"telegram", "notification", "Telegram", ""},
		{"qbittorrent", "delivery", "qBittorrent", ""},
		{"clouddrive2", "delivery", "CloudDrive2", ""},
	} {
		if err := s.EnsureSource(ctx, spec.id, spec.kind, spec.name, spec.base); err != nil {
			return err
		}
	}
	return nil
}

func mapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if IsConflict(err) {
		return fmt.Errorf("%w: %v", ErrConflict, err)
	}
	return err
}

// Conflict SQLSTATE classes: 23505 unique_violation, 23503 foreign_key_violation,
// 23514 check_violation, 23502 not_null_violation, 23P01 exclusion_violation.
func IsConflict(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	switch pgErr.Code {
	case "23505", "23503", "23514", "23502", "23P01":
		return true
	}
	return false
}

// missingRelationText is the driver-independent fallback for IsMissingRelation.
// It deliberately matches only relation/schema/table wording: messages such as
// `column "foo" does not exist`, `role "mgb" does not exist` or
// `database "mgb" does not exist` share the phrase "does not exist" but do not
// mean the database is unmigrated. Surrounding decoration (for example
// `ERROR: relation "settings" does not exist (SQLSTATE 42P01)`) is tolerated
// because the match is not anchored to the whole string.
var missingRelationText = regexp.MustCompile(`(?i)\b(relation|schema|table) "[^"]*" does not exist`)

// IsMissingRelation reports whether err signals an undefined table/schema, e.g.
// a database that has not been migrated yet.
//
// SQLSTATE wins: only 42P01 (undefined_table) and 3F000 (invalid_schema_name)
// return true. Any other *pgconn.PgError - including 42703 undefined_column -
// returns false immediately, because those messages also contain the text
// "does not exist" and must never be mistaken for a missing relation.
func IsMissingRelation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "42P01", "3F000":
			return true
		}
		return false
	}
	return missingRelationText.MatchString(strings.TrimSpace(err.Error()))
}

// RedactDSN masks the password in a PostgreSQL URL for logging and display.
func RedactDSN(dsn string) string {
	parsed, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil || parsed.Host == "" {
		return "postgresql://<invalid>"
	}
	switch strings.ToLower(parsed.Scheme) {
	case "postgres", "postgresql":
	default:
		return "postgresql://<invalid>"
	}
	user := ""
	if parsed.User != nil {
		user = parsed.User.Username()
	}
	parsed.User = url.UserPassword(user, "xxxxx")
	query := parsed.Query()
	if query.Get("sslmode") == "" {
		query.Set("sslmode", "disable")
	}
	parsed.RawQuery = query.Encode()
	parsed.Scheme = "postgresql"
	return parsed.String()
}

func stableID(prefix string, parts ...string) string {
	sum := domain.HashName(strings.Join(parts, "\x00"))
	return prefix + "_" + sum[:20]
}

func stableMovieID(movie domain.Movie) string {
	if code := strings.TrimSpace(movie.NormalizedCode); code != "" {
		return stableID("movie", code)
	}
	sourceID := strings.TrimSpace(movie.SourceID)
	externalID := strings.TrimSpace(movie.ExternalID)
	if sourceID != "" && externalID != "" {
		return stableID("movie", sourceID+":"+externalID)
	}
	if externalID != "" {
		return stableID("movie", externalID)
	}
	return stableID("movie", movie.Title)
}

func nullable(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func nullableInt(value int) any {
	if value == 0 {
		return nil
	}
	return value
}

func nullableInt64(value int64) any {
	if value == 0 {
		return nil
	}
	return value
}

func nullableFloat(value float64) any {
	if value == 0 {
		return nil
	}
	return value
}

func lower(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

func SafeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	return u.String()
}
