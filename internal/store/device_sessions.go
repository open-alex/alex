package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// DeviceSessionPage is a part of what is registered of a device. Total counts what
// fits the question, Sources everything there is.
type DeviceSessionPage struct {
	Sessions []protocol.DeviceSession `json:"sessions"`
	Sources  []protocol.SessionSource `json:"sources"`
	Total    int                      `json:"total"`
	Scanned  time.Time                `json:"scanned,omitzero"`
}

func (s *Store) migrateDeviceSessions(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS device_sessions(
   node_id TEXT NOT NULL, source TEXT NOT NULL, session_id TEXT NOT NULL, title TEXT NOT NULL DEFAULT '',
   started_at TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL DEFAULT '',
   PRIMARY KEY(node_id, source, session_id)
 );
 CREATE TABLE IF NOT EXISTS device_session_scans(
   node_id TEXT NOT NULL, source TEXT NOT NULL, problem TEXT NOT NULL DEFAULT '', at TEXT NOT NULL,
   PRIMARY KEY(node_id, source)
 );`)
	if err != nil {
		return fmt.Errorf("create device sessions: %w", err)
	}
	return nil
}

// SaveDeviceSessions registers what a scan found. What a tool no longer has goes,
// unless its records could not be read in full. A conversation of Alex's own is
// here already and is not registered twice.
func (s *Store) SaveDeviceSessions(ctx context.Context, node domain.NodeID, found protocol.DeviceSessions, at time.Time) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, source := range found.Sources {
		if source.Problem == "" {
			if _, err = tx.ExecContext(ctx, `DELETE FROM device_sessions WHERE node_id=? AND source=?`, node, source.Source); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO device_session_scans(node_id,source,problem,at) VALUES(?,?,?,?)`, node, source.Source, source.Problem, timeText(at)); err != nil {
			return err
		}
	}
	add, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO device_sessions(node_id,source,session_id,title,started_at,updated_at) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer func() { _ = add.Close() }()
	for _, one := range found.Sessions {
		if _, err = add.ExecContext(ctx, node, one.Source, one.ID, one.Title, timeText(one.Started), timeText(one.Updated)); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM device_sessions WHERE node_id=? AND session_id IN (SELECT cli_session_ref FROM sessions WHERE cli_session_ref<>'')`, node); err != nil {
		return err
	}
	return tx.Commit()
}

// DeviceSessions lists what is registered of a device, the latest first.
func (s *Store) DeviceSessions(ctx context.Context, node domain.NodeID, source, words string, limit int) (page DeviceSessionPage, err error) {
	page.Sessions, page.Sources = []protocol.DeviceSession{}, []protocol.SessionSource{}
	scans, err := s.reader.QueryContext(ctx, `SELECT source,problem,at,(SELECT count(*) FROM device_sessions d WHERE d.node_id=s.node_id AND d.source=s.source) AS n
 FROM device_session_scans s WHERE node_id=? ORDER BY n DESC,source`, node)
	if err != nil {
		return page, err
	}
	defer func() { _ = scans.Close() }()
	for scans.Next() {
		var one protocol.SessionSource
		var at string
		if err = scans.Scan(&one.Source, &one.Problem, &at, &one.Count); err != nil {
			return page, err
		}
		if t := parseTime(at); t.After(page.Scanned) {
			page.Scanned = t
		}
		page.Sources = append(page.Sources, one)
	}
	if err = scans.Err(); err != nil {
		return page, err
	}
	const fits = ` FROM device_sessions WHERE node_id=?1 AND (?2='' OR source=?2) AND (?3='' OR instr(lower(title),?3)>0 OR lower(session_id)=?3)`
	words = strings.ToLower(strings.TrimSpace(words))
	if err = s.reader.QueryRowContext(ctx, `SELECT count(*)`+fits, node, source, words).Scan(&page.Total); err != nil {
		return page, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT source,session_id,title,started_at,updated_at`+fits+` ORDER BY updated_at DESC,session_id LIMIT ?4`, node, source, words, limit)
	if err != nil {
		return page, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var one protocol.DeviceSession
		var started, updated string
		if err = rows.Scan(&one.Source, &one.ID, &one.Title, &started, &updated); err != nil {
			return page, err
		}
		one.Started, one.Updated = parseTime(started), parseTime(updated)
		page.Sessions = append(page.Sessions, one)
	}
	return page, rows.Err()
}
