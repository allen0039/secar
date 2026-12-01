// Package pgtest provisions throwaway PostgreSQL schemas for tests.
//
// Every test gets its own schema so tests can run in parallel without sharing
// data. The package deliberately does not import internal/store.
package pgtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// DefaultDSN is the compose.test.yaml instance. It is only ever a throwaway
// local test database.
const DefaultDSN = "postgres://mgb:mgb@127.0.0.1:55432/mgb_test?sslmode=disable"

// BaseDSN returns MGB_TEST_DATABASE_URL or the local default.
func BaseDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("MGB_TEST_DATABASE_URL")); dsn != "" {
		return dsn
	}
	return DefaultDSN
}

// NewSchema creates a uniquely named schema and registers cleanup to drop it.
func NewSchema(t testing.TB) string {
	t.Helper()
	schema := uniqueSchemaName()
	conn, err := pgx.Connect(context.Background(), BaseDSN())
	if err != nil {
		t.Fatalf("connect to test PostgreSQL: %v\nhint: docker compose -f compose.test.yaml up -d --wait", err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(context.Background(), `CREATE SCHEMA `+quoteIdent(schema)); err != nil {
		if _, checkErr := conn.Exec(context.Background(), `CREATE SCHEMA IF NOT EXISTS `+quoteIdent(schema)); checkErr != nil {
			t.Fatalf("create test schema %s: %v", schema, err)
		}
	}
	t.Cleanup(func() {
		cleanupConn, err := pgx.Connect(context.Background(), BaseDSN())
		if err != nil {
			return
		}
		defer cleanupConn.Close(context.Background())
		_, _ = cleanupConn.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+quoteIdent(schema)+` CASCADE`)
	})
	return schema
}

// SchemaDSN returns a DSN for baseDSN restricted to schema via search_path.
//
// The base DSN is parsed with net/url and the extra parameters are added with
// url.Values, so an existing query string is preserved and the user/password,
// which may contain reserved characters, are escaped by the URL encoder rather
// than by string concatenation.
func SchemaDSN(t testing.TB, baseDSN, schema string) string {
	t.Helper()
	parsed, err := url.Parse(strings.TrimSpace(baseDSN))
	if err != nil {
		t.Fatalf("parse test dsn: %v", err)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "postgres", "postgresql":
	default:
		t.Fatalf("test dsn must be a postgres:// URL, got %q", parsed.Scheme)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	query.Set("timezone", "UTC")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func uniqueSchemaName() string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("test_%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("test_%d_%s", time.Now().UnixNano(), hex.EncodeToString(buf))
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
