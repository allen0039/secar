package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/pgtest"
	"mgb-light/internal/secret"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func openTestStore(t *testing.T, dsn string) *Store {
	t.Helper()
	box, err := secret.NewFromEnvironment(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(context.Background(), dsn, box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestMigrateTwice(t *testing.T) {
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), pgtest.NewSchema(t))
	st := openTestStore(t, dsn)
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	version, err := st.MigrationVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := LatestMigrationVersion(); version != want {
		t.Fatalf("version = %q want %q", version, want)
	}
	var rows int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM schema_migrations`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if want := len(EmbeddedMigrations()); rows != want {
		t.Fatalf("schema_migrations rows = %d want %d", rows, want)
	}
}

func TestConcurrentMigrate(t *testing.T) {
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), pgtest.NewSchema(t))
	ctx := context.Background()
	const workers = 8
	stores := make([]*Store, 0, workers)
	for i := 0; i < workers; i++ {
		stores = append(stores, openTestStore(t, dsn))
	}
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(st *Store) {
			defer wg.Done()
			if err := st.Migrate(ctx); err != nil {
				errs <- err
			}
		}(stores[i])
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent migrate: %v", err)
	}
	var rows int
	if err := stores[0].DB().QueryRowContext(ctx,
		`SELECT count(*) FROM schema_migrations`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if want := len(EmbeddedMigrations()); rows != want {
		t.Fatalf("schema_migrations rows = %d after concurrent migrate, want %d", rows, want)
	}
}

func TestMigrationChecksumMismatch(t *testing.T) {
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), pgtest.NewSchema(t))
	st := openTestStore(t, dsn)
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx,
		`UPDATE schema_migrations SET checksum = 'deadbeef' WHERE version = '001_pg_baseline'`); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err == nil {
		t.Fatal("expected checksum mismatch error")
	}
}

func TestMigrationVersionOnUnmigratedSchema(t *testing.T) {
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), pgtest.NewSchema(t))
	st := openTestStore(t, dsn)
	version, err := st.MigrationVersion(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if version != "" {
		t.Fatalf("version = %q, want empty", version)
	}
}

func TestMigrationFileAppliedOnce(t *testing.T) {
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), pgtest.NewSchema(t))
	st := openTestStore(t, dsn)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := migrations.ReadFile("migrations/001_pg_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	if got := migrationChecksum(data); len(got) != 64 {
		t.Fatalf("checksum = %q", got)
	}
}

func TestMigrationUpgradesExistingBaselineWithoutRewritingIt(t *testing.T) {
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), pgtest.NewSchema(t))
	st := openTestStore(t, dsn)
	ctx := context.Background()
	baseline, err := migrations.ReadFile("migrations/001_pg_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	baselineChecksum := migrationChecksum(baseline)

	application, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := application.Exec(ctx, string(baseline), pgx.QueryExecModeSimpleProtocol); err != nil {
		application.Close(context.Background())
		t.Fatal(err)
	}
	if _, err := application.Exec(ctx, `CREATE TABLE schema_migrations (
		version TEXT PRIMARY KEY,
		checksum TEXT NOT NULL,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`); err != nil {
		application.Close(context.Background())
		t.Fatal(err)
	}
	if _, err := application.Exec(ctx,
		`INSERT INTO schema_migrations(version, checksum) VALUES($1, $2)`,
		"001_pg_baseline", baselineChecksum); err != nil {
		application.Close(context.Background())
		t.Fatal(err)
	}
	application.Close(context.Background())

	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("upgrade existing baseline: %v", err)
	}
	var checksum string
	if err := st.DB().QueryRowContext(ctx,
		`SELECT checksum FROM schema_migrations WHERE version = '001_pg_baseline'`).Scan(&checksum); err != nil {
		t.Fatal(err)
	}
	if checksum != baselineChecksum {
		t.Fatalf("001 checksum changed: %q != %q", checksum, baselineChecksum)
	}
	version, err := st.MigrationVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := LatestMigrationVersion(); version != want {
		t.Fatalf("version after upgrade = %q want %q", version, want)
	}
	var retryRound int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT retry_round FROM delivery_jobs LIMIT 1`).Scan(&retryRound); err != nil && err != sql.ErrNoRows {
		t.Fatalf("delivery_jobs.retry_round missing: %v", err)
	}
}

func TestConcurrentUpsertResource(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	ids := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			resource := domain.Resource{
				SourceID: "sehuatang", AssetType: "magnet",
				URI:      fmt.Sprintf("magnet:?xt=urn:btih:ffffffffffffffffffffffffffffffffffffffff&dn=%d", index),
				Infohash: "FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF",
				Name:     "concurrent fixture",
			}
			if err := st.UpsertResource(ctx, &resource); err != nil {
				errs <- err
				return
			}
			ids <- resource.ID
		}(i)
	}
	wg.Wait()
	close(errs)
	close(ids)
	for err := range errs {
		t.Fatalf("concurrent upsert: %v", err)
	}
	seen := map[string]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 {
		t.Fatalf("concurrent upsert produced %d distinct resource ids: %v", len(seen), seen)
	}
	var count int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM resources WHERE lower(btrim(infohash)) = 'ffffffffffffffffffffffffffffffffffffffff'`,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("resources with shared infohash = %d", count)
	}
}

func TestUndefinedRelation(t *testing.T) {
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), pgtest.NewSchema(t))
	st := openTestStore(t, dsn)
	_, err := st.DB().ExecContext(context.Background(), `SELECT count(*) FROM missing_table_fixture`)
	if err == nil {
		t.Fatal("expected undefined table error")
	}
	if !IsMissingRelation(err) {
		t.Fatalf("IsMissingRelation(%v) = false, want true", err)
	}
	version, versionErr := st.MigrationVersion(context.Background())
	if versionErr != nil || version != "" {
		t.Fatalf("unmigrated version = %q err = %v", version, versionErr)
	}
}

// TestIsMissingRelation pins the classification contract relied on by
// `mgbd proxy reset`, integrations.isMissingTableOrSetting and
// proxy.isSettingsTableMissing: only a missing relation/schema counts, so a
// column, function, role, database or permission error is never swallowed.
func TestIsMissingRelation(t *testing.T) {
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), pgtest.NewSchema(t))
	st := openTestStore(t, dsn)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	_, err := st.DB().ExecContext(context.Background(), `SELECT count(*) FROM missing_table_fixture`)
	if err == nil {
		t.Fatal("expected undefined table error from PostgreSQL")
	}
	var missingTableErr *pgconn.PgError
	if !errors.As(err, &missingTableErr) || missingTableErr.Code != "42P01" {
		t.Fatalf("expected SQLSTATE 42P01, got %v", err)
	}

	_, err = st.DB().ExecContext(context.Background(), `SELECT missing_column FROM sources`)
	if err == nil {
		t.Fatal("expected undefined column error from PostgreSQL")
	}
	var missingColumnErr *pgconn.PgError
	if !errors.As(err, &missingColumnErr) || missingColumnErr.Code != "42703" {
		t.Fatalf("expected SQLSTATE 42703, got %v", err)
	}

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"undefined_table_sqlstate", &pgconn.PgError{Code: "42P01", Message: `relation "users" does not exist`}, true},
		{"invalid_schema_sqlstate", &pgconn.PgError{Code: "3F000", Message: `schema "gone" does not exist`}, true},
		{"undefined_column_sqlstate", &pgconn.PgError{Code: "42703", Message: `column "foo" does not exist`}, false},
		{"undefined_function_sqlstate", &pgconn.PgError{Code: "42883", Message: `function lower(integer) does not exist`}, false},
		{"undefined_object_sqlstate", &pgconn.PgError{Code: "42704", Message: `role "mgb" does not exist`}, false},
		{"invalid_catalog_sqlstate", &pgconn.PgError{Code: "3D000", Message: `database "mgb" does not exist`}, false},
		{"insufficient_privilege_sqlstate", &pgconn.PgError{Code: "42501", Message: `permission denied for table settings`}, false},
		{"wrapped_undefined_table", fmt.Errorf("load settings: %w", &pgconn.PgError{Code: "42P01", Message: `relation "settings" does not exist`}), true},
		{"plain_relation_text", errors.New(`relation "settings" does not exist`), true},
		{"decorated_relation_text", errors.New(`ERROR: relation "settings" does not exist (SQLSTATE 42P01)`), true},
		{"plain_table_text", errors.New(`table "settings" does not exist`), true},
		{"plain_schema_text", errors.New(`schema "mgb" does not exist`), true},
		{"column_text", errors.New(`column "foo" does not exist`), false},
		{"function_text", errors.New(`function lower(integer) does not exist`), false},
		{"role_text", errors.New(`role "mgb" does not exist`), false},
		{"database_text", errors.New(`database "mgb" does not exist`), false},
		{"permission_text", errors.New(`permission denied for table settings`), false},
		{"unrelated_text", errors.New(`unrelated application failure`), false},
	}
	for _, tc := range cases {
		if got := IsMissingRelation(tc.err); got != tc.want {
			t.Errorf("IsMissingRelation(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}

	// End-to-end: the real driver errors, not just hand-built PgErrors.
	if !IsMissingRelation(missingTableErr) {
		t.Errorf("real 42P01 driver error not recognised")
	}
	if IsMissingRelation(missingColumnErr) {
		t.Errorf("real 42703 driver error misclassified as a missing relation")
	}
}
