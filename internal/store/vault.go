package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// Vault manages AES-256-GCM encrypted secrets stored inside SQLite `vault_secrets`,
// decoupled from prompt/env injection.
type Vault struct {
	store     *Store
	masterKey []byte // 32 bytes AES-256
}

// GenerateRecoveryKey returns a random 32-byte key encoded cleanly as base64.
func GenerateRecoveryKey() (key []byte, encoded string, err error) {
	key = make([]byte, 32)
	if _, err = io.ReadFull(rand.Reader, key); err != nil {
		return nil, "", fmt.Errorf("rand key: %w", err)
	}
	return key, base64.StdEncoding.EncodeToString(key), nil
}

// WriteRecoveryKeyFile saves the encoded recovery key with strict 0600 permissions.
func WriteRecoveryKeyFile(path string, encoded string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.TrimSpace(encoded)+"\n"), 0o600)
}

// LoadRecoveryKeyFile reads and decodes a recovery key file created by WriteRecoveryKeyFile.
func LoadRecoveryKeyFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read recovery key: %w", err)
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, fmt.Errorf("decode recovery key: %w", err)
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("invalid recovery key length %d (want 32)", len(b))
	}
	return b, nil
}

// HashToken returns a deterministic SHA-256 hex digest for node auth tokens.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func NewVault(store *Store, masterKey []byte) (*Vault, error) {
	if len(masterKey) != 32 {
		return nil, fmt.Errorf("masterKey must be 32 bytes, got %d", len(masterKey))
	}
	cp := append([]byte(nil), masterKey...)
	return &Vault{store: store, masterKey: cp}, nil
}

func (v *Vault) SetSecret(ctx context.Context, name, scope, plaintext string) error {
	return v.setSecret(ctx, v.store.writer, name, scope, plaintext)
}

func (v *Vault) setSecret(ctx context.Context, w messageWriter, name, scope, plaintext string) error {
	block, err := aes.NewCipher(v.masterKey)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	ciphertext := gcm.Seal(nil, nonce, []byte(plaintext), []byte(name+"|"+scope))
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = w.ExecContext(ctx,
		`INSERT INTO vault_secrets(name, scope, ciphertext, nonce, updated_at)
		 VALUES(?, ?, ?, ?, ?)
		 ON CONFLICT(name) DO UPDATE SET scope=excluded.scope, ciphertext=excluded.ciphertext, nonce=excluded.nonce, updated_at=excluded.updated_at`,
		name, scope, ciphertext, nonce, now,
	)
	return err
}

// SavePluginSettings commits the library, connector grants and their Vault
// entries together. Only plugin-scoped credentials can be changed here.
func (s *Store) SavePluginSettings(ctx context.Context, v *Vault, states, values map[string]string, drop []string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for key, value := range states {
		if _, err = tx.ExecContext(ctx, `INSERT INTO system_state(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value); err != nil {
			return err
		}
	}
	for _, scope := range drop {
		if _, err = tx.ExecContext(ctx, `DELETE FROM vault_secrets WHERE scope=?`, "plugin:"+scope); err != nil {
			return err
		}
	}
	for scope, value := range values {
		if v == nil || v.store != s {
			return fmt.Errorf("vault unavailable")
		}
		if err = v.setSecret(ctx, tx, "plugin:"+scope, "plugin:"+scope, value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (v *Vault) GetSecret(ctx context.Context, name string) (string, string, error) {
	var scope string
	var ciphertext, nonce []byte
	err := v.store.reader.QueryRowContext(ctx,
		`SELECT scope, ciphertext, nonce FROM vault_secrets WHERE name=?`, name,
	).Scan(&scope, &ciphertext, &nonce)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", "", fmt.Errorf("secret %q not found", name)
		}
		return "", "", err
	}
	block, err := aes.NewCipher(v.masterKey)
	if err != nil {
		return "", "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", err
	}
	pt, err := gcm.Open(nil, nonce, ciphertext, []byte(name+"|"+scope))
	if err != nil {
		return "", "", fmt.Errorf("decrypt secret %q: %w", name, err)
	}
	return string(pt), scope, nil
}

type SecretMeta struct {
	Name      string `json:"name"`
	Scope     string `json:"scope"`
	UpdatedAt string `json:"updated_at"`
}

func (v *Vault) ListSecrets(ctx context.Context) ([]SecretMeta, error) {
	rows, err := v.store.reader.QueryContext(ctx, `SELECT name, scope, updated_at FROM vault_secrets ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SecretMeta
	for rows.Next() {
		var m SecretMeta
		if err := rows.Scan(&m.Name, &m.Scope, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteSecret permanently removes an encrypted secret row from vault_secrets.
func (v *Vault) DeleteSecret(ctx context.Context, name string) error {
	_, err := v.store.writer.ExecContext(ctx, `DELETE FROM vault_secrets WHERE name=?`, name)
	return err
}

// HasSecret reports whether a secret with the given name exists without decrypting it.
func (v *Vault) HasSecret(ctx context.Context, name string) bool {
	var exists int
	err := v.store.reader.QueryRowContext(ctx, `SELECT 1 FROM vault_secrets WHERE name=? LIMIT 1`, name).Scan(&exists)
	return err == nil && exists == 1
}

// Backup creates a consistent SQLite snapshot using VACUUM INTO so WAL changes are included cleanly.
func (s *Store) Backup(ctx context.Context, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return err
	}
	if dst, err := os.Stat(destPath); err == nil {
		if src, err := os.Stat(s.path); err == nil && os.SameFile(src, dst) {
			return fmt.Errorf("cannot overwrite active database")
		}
	}
	tmp, err := os.MkdirTemp(filepath.Dir(destPath), ".sqlite-backup-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	snap := filepath.Join(tmp, "snapshot.db")
	if _, err = s.reader.ExecContext(ctx, "VACUUM INTO ?", snap); err != nil {
		return err
	}
	if err = os.Chmod(snap, 0600); err != nil {
		return err
	}
	return os.Rename(snap, destPath)
}

// Restore copies a snapshot backup into targetDBPath, then applies safe landing invariants:
// 1. All triggers are paused (paused_by_restore=1)
// 2. Unconfirmed outbox entries (`pending`) are marked `needs_review`
// 3. In-flight sessions (`running`/`starting`/`waiting_approval`) are marked `outcome_unknown`
// 4. `system_state.restore_flag` is set to `'1'`.
func Restore(ctx context.Context, backupPath, targetDBPath string) (*Store, error) {
	if err := ValidateSnapshot(ctx, backupPath); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(backupPath)
	if err != nil {
		return nil, fmt.Errorf("read backup: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(targetDBPath), 0o700); err != nil {
		return nil, err
	}
	// Remove stale WAL/SHM files before restoring clean snapshot.
	_ = os.Remove(targetDBPath + "-wal")
	_ = os.Remove(targetDBPath + "-shm")
	if err := os.WriteFile(targetDBPath, data, 0o600); err != nil {
		return nil, fmt.Errorf("write restored db: %w", err)
	}

	s, err := Open(ctx, targetDBPath)
	if err != nil {
		return nil, err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	doneAt := time.Now().UTC().Format(time.RFC3339Nano)
	var config string // no row before the owner chose anything
	_ = tx.QueryRowContext(ctx, `SELECT value FROM system_state WHERE key='runtime_config'`).Scan(&config)
	var chosen domain.RuntimeConfig
	_ = json.Unmarshal([]byte(config), &chosen)
	say.Use(chosen.Language)
	stmts := []struct {
		q    string
		args []any
	}{
		// Old snapshots do not carry revocations which happened since.
		{q: `UPDATE personal_sources SET locked=1`},
		{q: `UPDATE triggers SET paused_by_restore = 1, enabled = 0`},
		{q: `UPDATE projects SET policy_json=''`},
		{q: `UPDATE mission_workspace SET control_json=json_set(control_json,'$.phase','review','$.asked',json('true'),'$.detail',?,'$.wait_id','') WHERE control_json<>''`, args: []any{say.T("从备份恢复，请核对工作位置与执行结果")}},
		{q: `UPDATE mission_workspace SET control_json=json_set(control_json,'$.uncommitted.hold','blocked','$.uncommitted.why',json_extract(control_json,'$.detail'),'$.uncommitted.look',json('true')) WHERE json_extract(nullif(control_json,''),'$.uncommitted.node_id') IS NOT NULL AND coalesce(json_extract(control_json,'$.uncommitted.hold'),'')<>'passed'`},
		{q: `UPDATE outbox SET status = 'needs_review' WHERE status = 'pending'`},
		{q: `DELETE FROM system_state WHERE key='owner_notices_since'`}, // what the backup left behind is not news
		{q: `DELETE FROM system_state WHERE key LIKE 'limit-wait:%'`},   // it may have gone on long ago
		{q: `UPDATE sessions SET status = 'outcome_unknown' WHERE status IN ('starting', 'running', 'waiting_approval')`},
		{q: `UPDATE threads SET status='outcome_unknown',slot_state='released',queue_rank=0 WHERE status IN ('running','starting','waiting_approval','queued')`},
		{q: `UPDATE approvals SET status='expired',resolver='restore',resolved_at=? WHERE status='pending'`, args: []any{doneAt}},
		{q: `UPDATE tool_runs SET status = 'interrupted', completed_at = ? WHERE status IN ('running', 'pending', 'started')`, args: []any{doneAt}},
		{q: `INSERT INTO system_state(key, value) VALUES('restore_flag', '1') ON CONFLICT(key) DO UPDATE SET value='1'`},
	}
	for _, st := range stmts {
		if _, err := tx.ExecContext(ctx, st.q, st.args...); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("restore landing %q: %w", st.q, err)
		}
	}
	if err := quarantineRestoredRuns(ctx, tx); err != nil {
		_ = tx.Rollback()
		_ = s.Close()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// ValidateSnapshot checks the source before any destination changes.
func ValidateSnapshot(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("snapshot integrity check failed")
	}
	return checkSchemaVersion(ctx, db)
}
