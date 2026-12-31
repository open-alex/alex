package node

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/open-alex/alex/internal/domain"
)

const journalSchema = `
CREATE TABLE IF NOT EXISTS inbound_commands (
	command_id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	status TEXT NOT NULL,
	result_json TEXT NOT NULL DEFAULT '{}',
	received_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS outbound_events (
	node_event_seq INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT NOT NULL,
	event_type TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	hub_acked INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_outbound_session_seq ON outbound_events(session_id, node_event_seq);
-- The Hub confirms every event. Without this each confirmation reads the whole table.
CREATE INDEX IF NOT EXISTS idx_outbound_unacked ON outbound_events(node_event_seq) WHERE hub_acked=0;

CREATE TABLE IF NOT EXISTS active_worktrees (
	worktree_path TEXT PRIMARY KEY,
	repo_root TEXT NOT NULL,
	session_id TEXT NOT NULL,
	created_at TEXT NOT NULL
);
`

type OutboundEvent struct {
	Seq       int64
	SessionID string
	EventType string
	Payload   string
	HubAcked  bool
}

// Journal persists Node-side command deduplication and strictly ordered outbound events.
type Journal struct {
	db *sql.DB
}

func OpenJournal(ctx context.Context, path string) (*Journal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, journalSchema+changesSchema+dirsSchema+notesSchema+wholeSchema+copySchema+untoldSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Journal{db: db}, nil
}

func (j *Journal) Close() error {
	if j.db == nil {
		return nil
	}
	return j.db.Close()
}

// TryRecordInboundCommand atomically checks & records command_id.
// Returns duplicate=true if this command_id was already recorded.
func (j *Journal) TryRecordInboundCommand(ctx context.Context, commandID, sessionID, kind string) (duplicate bool, err error) {
	res, err := j.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO inbound_commands(command_id, session_id, kind, status, received_at) VALUES(?, ?, ?, 'accepted', ?)`,
		commandID, sessionID, kind, time.Now().UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 0, nil
}

// once carries a request out the first time its ID arrives. The Hub repeats one
// whose reply got lost, and a repeat of what worked is answered the same way. One
// that failed was not carried out, so its ID is free again.
func (j *Journal) once(ctx context.Context, id string, sid domain.SessionID, kind string, do func() error) error {
	dup, err := j.TryRecordInboundCommand(ctx, id, string(sid), kind)
	if err != nil || dup {
		return err
	}
	if err = do(); err != nil {
		if _, e := j.db.ExecContext(context.WithoutCancel(ctx), `DELETE FROM inbound_commands WHERE command_id=?`, id); e != nil {
			return errors.Join(err, e)
		}
	}
	return err
}

func (j *Journal) AppendOutboundEvent(ctx context.Context, sessionID, eventType, payloadJSON string) (int64, error) {
	res, err := j.db.ExecContext(ctx,
		`INSERT INTO outbound_events(session_id, event_type, payload_json, hub_acked, created_at) VALUES(?, ?, ?, 0, ?)`,
		sessionID, eventType, payloadJSON, time.Now().UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (j *Journal) MarkHubAcked(ctx context.Context, upToSeq int64) error {
	_, err := j.db.ExecContext(ctx, `UPDATE outbound_events SET hub_acked=1 WHERE node_event_seq <= ? AND hub_acked=0`, upToSeq)
	return err
}

func (j *Journal) ListUnackedEvents(ctx context.Context, afterSeq int64) ([]OutboundEvent, error) {
	rows, err := j.db.QueryContext(ctx,
		`SELECT node_event_seq, session_id, event_type, payload_json, hub_acked
		 FROM outbound_events WHERE node_event_seq > ? AND hub_acked=0 ORDER BY node_event_seq ASC`,
		afterSeq,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []OutboundEvent
	for rows.Next() {
		var ev OutboundEvent
		var ack int
		if err := rows.Scan(&ev.Seq, &ev.SessionID, &ev.EventType, &ev.Payload, &ack); err != nil {
			return nil, err
		}
		ev.HubAcked = ack != 0
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (j *Journal) LastSeq(ctx context.Context) (int64, error) {
	var seq sql.NullInt64
	if err := j.db.QueryRowContext(ctx, `SELECT MAX(node_event_seq) FROM outbound_events`).Scan(&seq); err != nil {
		return 0, err
	}
	return seq.Int64, nil
}

func (j *Journal) RecordWorktree(ctx context.Context, worktreePath, repoRoot, sessionID string) error {
	_, err := j.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO active_worktrees(worktree_path, repo_root, session_id, created_at) VALUES(?, ?, ?, ?)`,
		worktreePath, repoRoot, sessionID, time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (j *Journal) InboundCommandCount(ctx context.Context) (int64, error) {
	var c int64
	err := j.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbound_commands`).Scan(&c)
	return c, err
}
