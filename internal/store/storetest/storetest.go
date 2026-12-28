// Package storetest opens empty databases for tests.
package storetest

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sync"
)

// NewOpener builds a blank database once per test process. Passing store.Open
// in lets the store package's own tests use the same fixture without a cycle.
// Migration tests still open new and historical files directly.
func NewOpener[S interface {
	Writer() *sql.DB
	Close() error
}](open func(context.Context, string) (S, error)) func(context.Context, string) (S, error) {
	empty := sync.OnceValues(func() ([]byte, error) {
		dir, err := os.MkdirTemp("", "alex-empty-")
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		path := filepath.Join(dir, "alex.db")
		st, err := open(context.Background(), path)
		if err != nil {
			return nil, err
		}
		// Every copy gets its own identity when the real opener runs again.
		_, err = st.Writer().Exec(`DELETE FROM system_state WHERE key='hub_instance_id'`)
		if closed := st.Close(); err == nil {
			err = closed
		}
		if err != nil {
			return nil, err
		}
		return os.ReadFile(path)
	})
	return func(ctx context.Context, path string) (S, error) {
		var zero S
		raw, err := empty()
		if err != nil {
			return zero, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
		if err != nil {
			return zero, err
		}
		_, err = f.Write(raw)
		if closed := f.Close(); err == nil {
			err = closed
		}
		if err != nil {
			return zero, err
		}
		return open(ctx, path)
	}
}
