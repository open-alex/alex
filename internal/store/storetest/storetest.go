// Package storetest opens empty databases for tests.
package storetest

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"github.com/open-alex/alex/internal/store"
)

// Laying out the tables of a database is most of the work of a test Hub, more so
// with the race detector: ten times what it takes to open one that has them. It
// is done once; every test then opens its own copy.
var empty = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "alex-empty-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "alex.db")
	st, err := store.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	// Every Hub has an identity of its own and gets it when it opens its copy.
	_, err = st.Writer().Exec(`DELETE FROM system_state WHERE key='hub_instance_id'`)
	if closed := st.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

// Open is store.Open for a path where nothing is yet.
func Open(ctx context.Context, path string) (*store.Store, error) {
	raw, err := empty()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return nil, err
	}
	return store.Open(ctx, path)
}
