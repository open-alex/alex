package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// ErrPairingTokenInvalid is returned when a pairing or bootstrap token is unknown,
// already consumed, or expired.
var ErrPairingTokenInvalid = errors.New("pairing token invalid, expired, or already used")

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
		`INSERT INTO pairing_tokens(token_hash, bootstrap_token_hash, node_name, node_id_hint, expires_at, consumed_at, consumed_node_id, created_at)
		 VALUES(?, ?, ?, ?, ?, '', '', ?)`,
		rec.TokenHash,
		bootHash,
		rec.NodeName,
		rec.NodeIDHint,
		rec.ExpiresAt.UTC().Format(time.RFC3339Nano),
		rec.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

// ConsumePairingToken atomically marks the pairing token consumed (invalidating its
// paired bootstrap token too) and creates or rotates the target node's revocable credential.
func (s *Store) ConsumePairingToken(ctx context.Context, tokenHash, nodeID, nodeName, nodeTokenHash string, now time.Time) (domain.Node, error) {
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

	var storedName, storedHint, expStr, consumedAt string
	err = tx.QueryRowContext(ctx,
		`SELECT node_name, node_id_hint, expires_at, consumed_at FROM pairing_tokens WHERE token_hash=?`,
		tokenHash,
	).Scan(&storedName, &storedHint, &expStr, &consumedAt)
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

	resolvedName := strings.TrimSpace(nodeName)
	if resolvedName == "" {
		resolvedName = strings.TrimSpace(storedName)
	}
	resolvedID := strings.TrimSpace(nodeID)
	if resolvedID == "" {
		resolvedID = strings.TrimSpace(storedHint)
	}
	if resolvedID == "" {
		resolvedID = domain.NewID("nod")
	}
	if resolvedName == "" {
		resolvedName = resolvedID
	}

	nowStr := now.UTC().Format(time.RFC3339Nano)

	// Locate existing node by ID first, then by unique name.
	var existingID string
	var labelsJSON string
	err = tx.QueryRowContext(ctx, `SELECT id, labels_json FROM nodes WHERE id=?`, resolvedID).Scan(&existingID, &labelsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, `SELECT id, labels_json FROM nodes WHERE name=?`, resolvedName).Scan(&existingID, &labelsJSON)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return domain.Node{}, err
	}

	var savedID string
	if existingID != "" {
		savedID = existingID
		// Ensure updating name won't collide with another distinct node row.
		var clashID string
		clashErr := tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE name=? AND id!=?`, resolvedName, savedID).Scan(&clashID)
		if clashErr == nil {
			resolvedName = fmt.Sprintf("%s-%s", resolvedName, savedID[max(0, len(savedID)-4):])
		} else if !errors.Is(clashErr, sql.ErrNoRows) {
			return domain.Node{}, clashErr
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE nodes SET name=?, auth_token_hash=?, status=?, last_seen_at=? WHERE id=?`,
			resolvedName, nodeTokenHash, string(domain.NodeOffline), nowStr, savedID,
		); err != nil {
			return domain.Node{}, err
		}
	} else {
		savedID = resolvedID
		labelsJSON = "{}"
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO nodes(id, name, labels_json, auth_token_hash, status, last_seen_at, last_hub_event_seq, created_at)
			 VALUES(?, ?, ?, ?, ?, ?, 0, ?)`,
			savedID, resolvedName, labelsJSON, nodeTokenHash, string(domain.NodeOffline), nowStr, nowStr,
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
		Name:          resolvedName,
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
