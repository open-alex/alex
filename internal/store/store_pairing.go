package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// ErrPairingTokenInvalid is returned when a pairing or bootstrap token is unknown,
// already consumed, or expired.
var ErrPairingTokenInvalid = errors.New("pairing token invalid, expired, or already used")

// PairingConflictError tells the owner why a pairing was turned down. No device lost its
// credentials.
type PairingConflictError struct{ error }

// PairingPlace finds the device that a pairing under this name or ID would take the
// place of. That needs the owner's choice, and a connected device keeps its place.
func (s *Store) PairingPlace(ctx context.Context, name, id string, replace bool, online func(domain.NodeID) bool) (domain.NodeID, error) {
	taken, _, err := pairingPlace(ctx, s.reader, name, id, id, func(string) bool { return replace }, online)
	return domain.NodeID(taken), err
}

func pairingPlace(ctx context.Context, db interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, name, id, otherID string, mayReplace func(id string) bool, online func(domain.NodeID) bool) (taken, labels string, err error) {
	rows, err := db.QueryContext(ctx, `SELECT id, name, labels_json FROM nodes WHERE name=? OR id IN (?,?)`, name, id, otherID)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var known, knownName, knownLabels string
		if err := rows.Scan(&known, &knownName, &knownLabels); err != nil {
			return "", "", err
		}
		if online(domain.NodeID(known)) {
			return "", "", PairingConflictError{say.Errorf("「%s」现在连着，不会被替换。确实要换掉它，先在那台电脑上停掉 Alex", knownName)}
		}
		if taken != "" || !mayReplace(known) {
			return "", "", PairingConflictError{say.Errorf("已经有一台叫「%s」的设备。要让别的电脑接替它，到「设备」页点「配对设备」并勾选「替换」", knownName)}
		}
		taken, labels = known, knownLabels
	}
	return taken, labels, rows.Err()
}

// CreatePairingToken persists a hashed one-time pairing token (and optional read-only
// bootstrap token hash). A NULL bootstrap_token_hash is stored when degraded so SQLite's
// UNIQUE constraint ignores degraded entries.
func (s *Store) CreatePairingToken(ctx context.Context, rec domain.PairingTokenRecord) error {
	if rec.TokenHash == "" {
		return fmt.Errorf("token hash required")
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	var bootHash any
	if rec.BootstrapTokenHash != "" {
		bootHash = rec.BootstrapTokenHash
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO pairing_tokens(token_hash, bootstrap_token_hash, node_name, node_id_hint, expires_at, consumed_at, consumed_node_id, created_at, replaces)
		 VALUES(?, ?, ?, ?, ?, '', '', ?, ?)`,
		rec.TokenHash,
		bootHash,
		rec.NodeName,
		rec.NodeIDHint,
		rec.ExpiresAt.UTC().Format(time.RFC3339Nano),
		rec.CreatedAt.UTC().Format(time.RFC3339Nano),
		string(rec.Replaces),
	)
	return err
}

func (s *Store) DeletePairingToken(ctx context.Context, tokenHash string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM pairing_tokens WHERE token_hash=?`, tokenHash)
	return err
}

// ConsumePairingToken atomically marks the pairing token consumed (invalidating its
// paired bootstrap token too) and creates or rotates the target node's revocable credential.
func (s *Store) ConsumePairingToken(ctx context.Context, tokenHash, nodeID, nodeName, nodeTokenHash string, now time.Time, online func(domain.NodeID) bool) (domain.Node, error) {
	if tokenHash == "" || nodeTokenHash == "" {
		return domain.Node{}, ErrPairingTokenInvalid
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Node{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var name, hint, replaces, expStr, consumedAt string
	err = tx.QueryRowContext(ctx,
		`SELECT node_name, node_id_hint, replaces, expires_at, consumed_at FROM pairing_tokens WHERE token_hash=?`,
		tokenHash,
	).Scan(&name, &hint, &replaces, &expStr, &consumedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Node{}, ErrPairingTokenInvalid
		}
		return domain.Node{}, err
	}
	if consumedAt != "" {
		return domain.Node{}, ErrPairingTokenInvalid
	}
	exp := parseTime(expStr)
	if exp.IsZero() || !now.Before(exp) {
		return domain.Node{}, ErrPairingTokenInvalid
	}
	if given := strings.TrimSpace(nodeName); given != "" && given != name {
		return domain.Node{}, PairingConflictError{say.Errorf("这个配对码是给「%s」生成的，不能用来配对「%s」。运行页面给出的整条命令，名字不要改", name, given)}
	}

	savedID := cmp.Or(replaces, hint, strings.TrimSpace(nodeID), domain.NewID("nod"))
	nowStr := now.UTC().Format(time.RFC3339Nano)
	taken, labelsJSON, err := pairingPlace(ctx, tx, name, savedID, strings.TrimSpace(nodeID), func(id string) bool { return id == replaces }, online)
	if err != nil {
		return domain.Node{}, err
	}
	if taken != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE nodes SET name=?, auth_token_hash=?, status=?, last_seen_at=? WHERE id=?`,
			name, nodeTokenHash, string(domain.NodeOffline), nowStr, taken,
		); err != nil {
			return domain.Node{}, err
		}
	} else {
		labelsJSON = "{}"
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO nodes(id, name, labels_json, auth_token_hash, status, last_seen_at, last_hub_event_seq, created_at)
			 VALUES(?, ?, ?, ?, ?, ?, 0, ?)`,
			savedID, name, labelsJSON, nodeTokenHash, string(domain.NodeOffline), nowStr, nowStr,
		); err != nil {
			return domain.Node{}, err
		}
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE pairing_tokens SET consumed_at=?, consumed_node_id=? WHERE token_hash=? AND consumed_at=''`,
		nowStr, savedID, tokenHash,
	)
	if err != nil {
		return domain.Node{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.Node{}, ErrPairingTokenInvalid
	}

	if err := tx.Commit(); err != nil {
		return domain.Node{}, err
	}

	var labels map[string]string
	_ = json.Unmarshal([]byte(labelsJSON), &labels)
	return domain.Node{
		ID:            domain.NodeID(savedID),
		Name:          name,
		Labels:        labels,
		AuthTokenHash: nodeTokenHash,
		Status:        domain.NodeOffline,
		LastSeenAt:    now.UTC(),
		CreatedAt:     now.UTC(),
	}, nil
}

// VerifyBootstrapToken returns nil iff the read-only bootstrap token exists, has not been
// invalidated by pairing consumption, and has not expired.
func (s *Store) VerifyBootstrapToken(ctx context.Context, bootstrapHash string, now time.Time) error {
	if bootstrapHash == "" {
		return ErrPairingTokenInvalid
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var expStr, consumedAt string
	err := s.reader.QueryRowContext(ctx,
		`SELECT expires_at, consumed_at FROM pairing_tokens WHERE bootstrap_token_hash=?`,
		bootstrapHash,
	).Scan(&expStr, &consumedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPairingTokenInvalid
		}
		return err
	}
	if consumedAt != "" {
		return ErrPairingTokenInvalid
	}
	exp := parseTime(expStr)
	if exp.IsZero() || !now.Before(exp) {
		return ErrPairingTokenInvalid
	}
	return nil
}
