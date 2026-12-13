// Package testdb prepares isolated SQLite databases for application tests.
package testdb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/open-alex/alex/internal/store/sqlite"
)

// Migrate once per test binary. Cache bytes only after the last WAL connection
// closes, so no test shares open handles, mutable tables or a live journal.
var blank = sync.OnceValues(func() (image []byte, err error) {
	dir, err := os.MkdirTemp("", "alex-test-schema-*")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	db, err := sqlite.Open(context.Background(), filepath.Join(dir, "schema.db"), nil)
	if err != nil {
		return nil, err
	}
	if err = db.Close(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	return root.ReadFile("schema.db")
})

// Path returns a fresh database that can be closed and reopened by this test.
func Path(t *testing.T) string {
	t.Helper()
	image, err := blank()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(root.WriteFile("alex.db", image, 0o600), root.Close()); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "alex.db")
}
