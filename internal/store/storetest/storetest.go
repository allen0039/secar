// Package storetest opens a migrated store on a throwaway PostgreSQL schema.
package storetest

import (
	"context"
	"testing"

	"mgb-light/internal/pgtest"
	"mgb-light/internal/secret"
	"mgb-light/internal/store"
)

// DSN creates a schema only; callers open and migrate the store themselves.
func DSN(t testing.TB) string {
	t.Helper()
	schema := pgtest.NewSchema(t)
	return pgtest.SchemaDSN(t, pgtest.BaseDSN(), schema)
}

// Open creates a schema, opens a store, and applies migrations. The returned
// DSN can be used to reopen the same database (same schema) in one test.
func Open(t testing.TB, box *secret.Box) (*store.Store, string) {
	t.Helper()
	dsn := DSN(t)
	st, err := store.Open(context.Background(), dsn, box)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate store: %v", err)
	}
	return st, dsn
}

// New creates a temporary data dir, a throwaway master.key, and a migrated
// store.
func New(t testing.TB) (*store.Store, string) {
	t.Helper()
	box := Box(t)
	return Open(t, box)
}

// Box creates a throwaway encryption box in a temp dir.
func Box(t testing.TB) *secret.Box {
	t.Helper()
	t.Setenv("MGB_MASTER_KEY", "storetest-master-key-material")
	box, err := secret.NewFromEnvironment(t.TempDir())
	if err != nil {
		t.Fatalf("create test secret box: %v", err)
	}
	return box
}
