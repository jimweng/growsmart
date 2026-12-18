// Package testdb connects tests to the throwaway database from `make test-db`.
package testdb

import (
	"os"
	"testing"

	"github.com/jimweng/growsmart/internal/db"
)

// Open returns a migrated test database, or skips the test if none is running.
// The database name is fixed so tests can never reach real data.
func Open(t *testing.T) *db.DB {
	t.Helper()
	port := os.Getenv("GROWSMART_TEST_DB_PORT")
	if port == "" {
		t.Skip("GROWSMART_TEST_DB_PORT not set; run `make test`")
	}
	t.Setenv("DATABASE_URL", "") // it would override the settings below
	t.Setenv("DB_HOST", "127.0.0.1")
	t.Setenv("DB_PORT", port)
	t.Setenv("DB_USER", "growsmart")
	t.Setenv("DB_PASSWORD", "growsmart")
	t.Setenv("DB_NAME", "growsmart_test")
	d, err := db.Connect()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.SQL().Close() })
	return d
}
