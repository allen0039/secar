package store

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/pgtest"
	"mgb-light/internal/secret"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	t.Setenv("MGB_MASTER_KEY", "store-test-master-key-material")
	box, err := secret.NewFromEnvironment(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	schema := pgtest.NewSchema(t)
	dsn := pgtest.SchemaDSN(t, pgtest.BaseDSN(), schema)
	st, err := Open(context.Background(), dsn, box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestMigrateIdempotentAndPostgresStats(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("second migration: %v", err)
	}
	stats, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Migration != LatestMigrationVersion() {
		t.Fatalf("migration = %q", stats.Migration)
	}
	if stats.JournalMode != "postgresql" {
		t.Fatalf("journal mode = %q", stats.JournalMode)
	}
	if !stats.ForeignKeys || stats.BusyTimeoutMS != 0 {
		t.Fatalf("unexpected pragma stats: %#v", stats)
	}
	if stats.IntegrityResult != "ok" {
		t.Fatalf("integrity = %q", stats.IntegrityResult)
	}
	if _, ok := stats.TableCounts["archive_processed"]; !ok {
		t.Fatal("stats omit the archive_processed table")
	}
	if stats.ServerVersion == "" {
		t.Fatal("server version is empty")
	}
	if stats.DatabaseBytes <= 0 {
		t.Fatalf("database bytes = %d", stats.DatabaseBytes)
	}
	if stats.Path == "" || bytes.Contains([]byte(stats.Path), []byte("store-test-master-key-material")) {
		t.Fatalf("stats path is not a redacted display: %q", stats.Path)
	}
}

func TestDashboardCountsScopedToDashboardTables(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{ID: "dash-movie", NormalizedCode: "DASH-001", Title: "dashboard count"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI: "dash-count-resource", Infohash: "dashcountinfohash",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}

	counts, err := st.DashboardCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 5 {
		t.Fatalf("dashboard counts should cover exactly 5 tables, got %#v", counts)
	}
	if counts["movies"] != 1 || counts["resources"] != 1 {
		t.Fatalf("dashboard counts = %#v", counts)
	}
	if counts["content_posts"] != 0 || counts["ranking_snapshots"] != 0 || counts["delivery_jobs"] != 0 {
		t.Fatalf("unexpected non-zero dashboard counts = %#v", counts)
	}
}

func TestMovieCodeUniqueConstraint(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	first := domain.Movie{ID: "movie-a", NormalizedCode: "EBWH-361", Title: "first"}
	if err := st.UpsertMovie(ctx, &first); err != nil {
		t.Fatal(err)
	}
	second := domain.Movie{ID: "movie-b", NormalizedCode: "EBWH-361", Title: "second"}
	err := st.UpsertMovie(ctx, &second)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
}

func TestSeedSourcesIncludesJavDBApp(t *testing.T) {
	st := newTestStore(t)
	if err := st.SeedSources(context.Background()); err != nil {
		t.Fatal(err)
	}
	sources, err := st.ListSources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, source := range sources {
		if id, ok := source["id"].(string); ok {
			found[id] = true
		}
	}
	for _, id := range []string{"javdb", "javdbapi", "emby", "telegram"} {
		if !found[id] {
			t.Fatalf("seeded sources missing %q: %#v", id, found)
		}
	}
}

func TestResourceHashIdentityUpsert(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "EBWH-361", Title: "movie"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	first := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI: "magnet-demo-one", Infohash: "ABCDEF0123456789",
	}
	if err := st.UpsertResource(ctx, &first); err != nil {
		t.Fatal(err)
	}
	duplicate := domain.Resource{
		SourceID: "sehuatang", AssetType: "magnet",
		URI: "magnet-demo-two", Infohash: "abcdef0123456789",
	}
	if err := st.UpsertResource(ctx, &duplicate); err != nil {
		t.Fatalf("same infohash should upsert: %v", err)
	}
	if duplicate.ID != first.ID {
		t.Fatalf("resource identity changed: %q vs %q", first.ID, duplicate.ID)
	}
	var count int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM resources WHERE lower(btrim(infohash)) = 'abcdef0123456789'`,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("infohash variants created %d resources", count)
	}
	ed2kFirst := domain.Resource{
		SourceID: "agaghhh", AssetType: "ed2k",
		URI: "ed2k-demo-one", ED2KHash: "0011223344556677",
	}
	if err := st.UpsertResource(ctx, &ed2kFirst); err != nil {
		t.Fatal(err)
	}
	ed2kDuplicate := domain.Resource{
		SourceID: "agaghhh", AssetType: "ed2k",
		URI: "ed2k-demo-two", ED2KHash: "0011223344556677",
	}
	if err := st.UpsertResource(ctx, &ed2kDuplicate); err != nil {
		t.Fatalf("same ED2K hash should upsert: %v", err)
	}
	if ed2kDuplicate.ID != ed2kFirst.ID {
		t.Fatalf("ED2K resource identity changed: %q vs %q", ed2kFirst.ID, ed2kDuplicate.ID)
	}
}

func TestDeliveryKeyUniqueness(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "EBWH-361", Title: "movie"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI: "magnet-demo", Infohash: "AABBCCDD",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryTarget(ctx, "qb", "qbittorrent", "qB", true); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryJob(ctx, "job-one", movie.ID, resource.ID, "qb", "/downloads/a", "key-one", "queued"); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryJob(ctx, "job-two", movie.ID, resource.ID, "qb", "/downloads/b", "key-one", "queued"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected delivery key conflict, got %v", err)
	}
	exists, err := st.DeliveryJobExists(ctx, "key-one")
	if err != nil || !exists {
		t.Fatalf("delivery job lookup: exists=%v err=%v", exists, err)
	}
	exists, err = st.DeliveryJobExists(ctx, "  KEY-ONE  ")
	if err != nil || !exists {
		t.Fatalf("normalized delivery job lookup: exists=%v err=%v", exists, err)
	}
}

func TestSettingsEncryptedAtRest(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	plaintext := []byte("runtime credential material for test")
	if err := st.SaveSetting(ctx, "proxy.runtime", plaintext, true); err != nil {
		t.Fatal(err)
	}
	raw, err := st.RawSettingBytes(ctx, "proxy.runtime")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, plaintext) {
		t.Fatal("setting plaintext leaked into stored bytes")
	}
	loaded, secretFlag, err := st.LoadSetting(ctx, "proxy.runtime")
	if err != nil {
		t.Fatal(err)
	}
	if !secretFlag || !bytes.Equal(loaded, plaintext) {
		t.Fatalf("loaded=%q secret=%v", loaded, secretFlag)
	}
	if err := st.DeleteSetting(ctx, "proxy.runtime"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.LoadSetting(ctx, "proxy.runtime"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestMultipleMoviesWithoutCodesAreAllowed(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	for _, title := range []string{"first uncoded fixture", "second uncoded fixture"} {
		movie := domain.Movie{Title: title}
		if err := st.UpsertMovie(ctx, &movie); err != nil {
			t.Fatalf("insert %q: %v", title, err)
		}
	}
	var count int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM movies WHERE normalized_code IS NULL`,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("uncoded movies = %d", count)
	}
}

func TestCompositeUniqueConstraintsAndForeignKeys(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "EBWH-361", Title: "constraint fixture"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}

	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO external_refs(source_id, entity_type, external_id, url, movie_id)
		VALUES('avfan', 'movie', 'fixture-ref', 'https://example.invalid/movie', $1)`,
		movie.ID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO external_refs(source_id, entity_type, external_id, url, movie_id)
		VALUES('avfan', 'movie', 'fixture-ref', 'https://example.invalid/duplicate', $1)`,
		movie.ID,
	); err == nil {
		t.Fatal("duplicate external_refs key was accepted")
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO external_refs(source_id, entity_type, external_id, url)
		VALUES('missing-source', 'movie', 'fixture-ref', 'https://example.invalid/movie')`,
	); err == nil {
		t.Fatal("external_refs foreign key was not enforced")
	}

	resource := domain.Resource{
		SourceID: "sehuatang", MovieID: movie.ID, AssetType: "magnet",
		URI: "magnet-demo-constraint", Infohash: "AABBCCDDEEFF",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO resource_matches(id, movie_id, resource_id, score, reason, status, created_at)
		VALUES('match-one', $1, $2, 100, 'fixture', 'automatic', '2026-01-01T00:00:00Z')`,
		movie.ID, resource.ID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO resource_matches(id, movie_id, resource_id, score, reason, status, created_at)
		VALUES('match-two', $1, $2, 100, 'fixture', 'automatic', '2026-01-01T00:00:00Z')`,
		movie.ID, resource.ID,
	); err == nil {
		t.Fatal("duplicate resource_matches key was accepted")
	}

	if err := st.InsertDeliveryTarget(ctx, "qb", "qbittorrent", "qB", true); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryJob(ctx, "job-constraint", movie.ID, resource.ID, "qb", "/downloads/a", "delivery-key", "queued"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO delivery_attempts(id, job_id, attempt_no, status, started_at)
		VALUES('attempt-one', 'job-constraint', 1, 'failed', '2026-01-01T00:00:00Z')`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO delivery_attempts(id, job_id, attempt_no, status, started_at)
		VALUES('attempt-two', 'job-constraint', 1, 'failed', '2026-01-01T00:00:00Z')`,
	); err == nil {
		t.Fatal("duplicate delivery_attempts key was accepted")
	}
}

func TestEmptyHashValuesDoNotCollide(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}
	for index, uri := range []string{"magnet-empty-one", "magnet-empty-two"} {
		resource := domain.Resource{
			SourceID: "sehuatang", AssetType: "magnet", URI: uri,
			Name: "empty hash fixture",
		}
		if err := st.UpsertResource(ctx, &resource); err != nil {
			t.Fatalf("resource %d: %v", index, err)
		}
	}
	var count int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM resources WHERE infohash IS NULL AND ed2k_hash IS NULL`,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("empty-hash resources = %d", count)
	}
}

func TestNormalizedUniqueConstraintsAtDatabaseLayer(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if err := st.SeedSources(ctx); err != nil {
		t.Fatal(err)
	}

	movie := domain.Movie{ID: "movie-upper", NormalizedCode: "EBWH-361", Title: "constraint fixture"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO movies(id, normalized_code, title, created_at, updated_at)
		VALUES('movie-lower', ' ebwh-361 ', 'case variant', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	); err == nil {
		t.Fatal("case/whitespace variant of normalized_code was accepted")
	}

	infohashResource := domain.Resource{
		SourceID: "sehuatang", AssetType: "magnet", URI: "magnet-fixture-infohash",
		Infohash: "AABBCCDDEEFF",
	}
	if err := st.UpsertResource(ctx, &infohashResource); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO resources(id, source_id, asset_type, uri_encrypted, uri_hash, infohash, created_at)
		VALUES('resource-hash-case', 'sehuatang', 'magnet', decode('00','hex'), 'different-uri-hash', ' aabbccddeeff ', '2026-01-01T00:00:00Z')`,
	); err == nil {
		t.Fatal("case/whitespace variant of infohash was accepted")
	}

	ed2kResource := domain.Resource{
		SourceID: "agaghhh", AssetType: "ed2k", URI: "ed2k-fixture-hash",
		ED2KHash: "001122334455",
	}
	if err := st.UpsertResource(ctx, &ed2kResource); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO resources(id, source_id, asset_type, uri_encrypted, uri_hash, ed2k_hash, created_at)
		VALUES('resource-ed2k-case', 'agaghhh', 'ed2k', decode('00','hex'), 'different-ed2k-uri-hash', ' 001122334455 ', '2026-01-01T00:00:00Z')`,
	); err == nil {
		t.Fatal("case/whitespace variant of ed2k_hash was accepted")
	}

	torrentResource := domain.Resource{
		SourceID: "sehuatang", AssetType: "torrent_file", URI: "torrent-fixture-sha1",
		TorrentSHA1: "8899AABBCCDD",
	}
	if err := st.UpsertResource(ctx, &torrentResource); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO resources(id, source_id, asset_type, uri_encrypted, uri_hash, torrent_sha1, created_at)
		VALUES('resource-sha1-case', 'sehuatang', 'torrent_file', decode('00','hex'), 'different-sha1-uri-hash', ' 8899aabbccdd ', '2026-01-01T00:00:00Z')`,
	); err == nil {
		t.Fatal("case/whitespace variant of torrent_sha1 was accepted")
	}

	if err := st.InsertDeliveryTarget(ctx, "qb", "qbittorrent", "qB", true); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryJob(ctx, "job-upper-key", movie.ID, infohashResource.ID, "qb", "/downloads/a", "QBITTORRENT:magnet:aabbccddeeff", "queued"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO delivery_jobs(id, movie_id, resource_id, target_id, save_path, delivery_key, state, created_at, updated_at)
		VALUES('job-case-key', $1, $2, 'qb', '/downloads/b', ' qbittorrent:MAGNET:AABBCCDDEEFF ', 'queued', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		movie.ID, infohashResource.ID,
	); err == nil {
		t.Fatal("case/whitespace variant of delivery_key was accepted")
	}
}
