package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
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
func validVerifier(s string) bool { _, err := hex.DecodeString(s); return len(s) == 64 && err == nil }

// ImportWebAccess copies only live, unrestricted interactive owner verifiers.
// It never copies bridge, node, API tool, external agent or task credentials.
func ImportWebAccess(ctx context.Context, src *sql.DB, home string) (int, int, error) {
	tmp, err := os.MkdirTemp(home, ".auth-")
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	path := filepath.Join(tmp, webAccessFile)
	if err = os.WriteFile(path, nil, 0600); err != nil {
		return 0, 0, err
	}
	access, err := openWebAccess(tmp)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = access.Close() }()
	now := time.Now().UnixNano()
	srcTx, err := src.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = srcTx.Rollback() }()
	var owners int
	if err = srcTx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE role='owner'`).Scan(&owners); err != nil || owners != 1 {
		return 0, 0, errors.New("expected a single-owner source")
	}
	tx, err := access.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `CREATE TABLE owner_tokens(id TEXT PRIMARY KEY, hash TEXT UNIQUE NOT NULL, expires_at INTEGER NOT NULL);
 CREATE TABLE owner_sessions(hash TEXT PRIMARY KEY, token_id TEXT NOT NULL REFERENCES owner_tokens(id) ON DELETE CASCADE, expires_at INTEGER NOT NULL);`)
	if err != nil {
		return 0, 0, err
	}
	rows, err := srcTx.QueryContext(ctx, `SELECT a.id,a.token_hash,a.scopes_json,coalesce(a.expires_at,0)
 FROM access_tokens a JOIN users u ON u.id=a.user_id AND u.tenant_id=a.tenant_id
 WHERE u.role='owner' AND a.revoked_at IS NULL AND (a.expires_at IS NULL OR a.expires_at>?)
 AND coalesce(a.run_id,'')='' AND coalesce(a.matter_id,'')='' AND coalesce(a.thread_id,'')=''
 AND coalesce(a.turn_id,'')='' AND coalesce(a.agent_id,'')='' AND coalesce(a.space_id,'')=''
 AND a.name NOT LIKE 'run-mcp:%'`, now)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = rows.Close() }()
	eligible := map[string]bool{}
	for rows.Next() {
		var id, hash, scopes string
		var expires int64
		if err = rows.Scan(&id, &hash, &scopes, &expires); err != nil {
			return 0, 0, err
		}
		var grants []string
		if json.Unmarshal([]byte(scopes), &grants) != nil || (!slices.Contains(grants, "api:full") && !slices.Contains(grants, "*")) {
			continue
		}
		if !validVerifier(hash) {
			return 0, 0, errors.New("invalid token verifier")
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO owner_tokens VALUES(?,?,?)", id, hash, expires); err != nil {
			return 0, 0, err
		}
		eligible[id] = true
	}
	if err = rows.Err(); err != nil {
		return 0, 0, err
	}
	if len(eligible) == 0 {
		return 0, 0, errors.New("no unrestricted active owner web credential")
	}
	sessions, err := srcTx.QueryContext(ctx, `SELECT s.session_hash,s.access_token_id,s.expires_at FROM sessions s
 JOIN access_tokens a ON s.access_token_id=a.id AND a.tenant_id=s.tenant_id AND a.user_id=s.user_id
 WHERE s.revoked_at IS NULL AND s.expires_at>?`, now)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = sessions.Close() }()
	n := 0
	for sessions.Next() {
		var hash, id string
		var expires int64
		if err = sessions.Scan(&hash, &id, &expires); err != nil {
			return 0, 0, err
		}
		if !eligible[id] {
			continue
		}
		if !validVerifier(hash) {
			return 0, 0, errors.New("invalid session verifier")
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO owner_sessions VALUES(?,?,?)", hash, id, expires); err != nil {
			return 0, 0, err
		}
		n++
	}
	if err = sessions.Err(); err != nil {
		return 0, 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, 0, err
	}
	if err = access.Close(); err != nil {
		return 0, 0, err
	}
	// Never overwrite a newer session or silently re-enable a revoked token.
	if err = os.Link(path, filepath.Join(home, webAccessFile)); err != nil {
		return 0, 0, fmt.Errorf("install web access: %w", err)
	}
	return len(eligible), n, nil
}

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
