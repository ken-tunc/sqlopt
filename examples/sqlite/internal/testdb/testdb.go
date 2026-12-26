// Package testdb creates throwaway databases for tests. It is the only
// hand-written package that may import database/sql (see "allow_dirs").
package testdb

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
)

// New returns the DSN of a fresh database with the schema.
func New(t testing.TB, schema string) string {
	dsn := "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "app.db")) + "?_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ddl, err := os.ReadFile(schema)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(ddl)); err != nil {
		t.Fatal(err)
	}
	return dsn
}
