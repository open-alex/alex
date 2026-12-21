package store

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// Interactive credentials are kept outside the portable workspace. Restoring
// a backup must not grant a new host the right to serve existing sessions.
type WebAccess struct{ db *sql.DB }

const webAccessFile = "owner-access.db"

func openWebAccess(home string) (*WebAccess, error) {
	file := filepath.Join(home, webAccessFile)
	st, e := os.Lstat(file)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("owner-access.db must be a private regular file")
	}
	u := url.URL{Scheme: "file", Path: file, RawQuery: "mode=rw&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"}
	d, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	return &WebAccess{d}, nil
}
func OpenWebAccess(ctx context.Context, home string) (*WebAccess, error) {
	a, err := openWebAccess(home)
	if err != nil {
		return nil, err
	}
	var n int
	if err = a.db.QueryRowContext(ctx, "SELECT count(*) FROM owner_tokens WHERE expires_at=0 OR expires_at>?", time.Now().UnixNano()).Scan(&n); err != nil || n == 0 {
		_ = a.Close()
		return nil, errors.New("private web needs an active owner access token")
	}
	return a, nil
}
func (a *WebAccess) Close() error { return a.db.Close() }
func (a *WebAccess) Token(ctx context.Context, raw string, now time.Time) string {
	if raw == "" || len(raw) > 4096 {
		return ""
	}
	var id string
	if a.db.QueryRowContext(ctx, "SELECT id FROM owner_tokens WHERE hash=? AND (expires_at=0 OR expires_at>?)", HashToken(raw), now.UnixNano()).Scan(&id) != nil {
		return ""
	}
	return id
}
func (a *WebAccess) Session(ctx context.Context, raw string, now time.Time) bool {
	if raw == "" || len(raw) > 4096 {
		return false
	}
	var n int
	err := a.db.QueryRowContext(ctx, `SELECT 1 FROM owner_sessions s JOIN owner_tokens a ON s.token_id=a.id
  WHERE s.hash=? AND s.expires_at>? AND (a.expires_at=0 OR a.expires_at>?)`, HashToken(raw), now.UnixNano(), now.UnixNano()).Scan(&n)
	return err == nil && n == 1
}
func (a *WebAccess) Start(ctx context.Context, id, raw string, until time.Time) error {
	_, err := a.db.ExecContext(ctx, "INSERT INTO owner_sessions(hash,token_id,expires_at) VALUES(?,?,?)", HashToken(raw), id, until.UnixNano())
	return err
}
func (a *WebAccess) End(ctx context.Context, raw string) error {
	_, err := a.db.ExecContext(ctx, "DELETE FROM owner_sessions WHERE hash=?", HashToken(raw))
	return err
}
