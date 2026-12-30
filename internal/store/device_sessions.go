package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// SuggestedProject is where Alex would put a registered session. The owner decides.
const SuggestedProject = "suggested"

// RegisteredSession is one of those that did not go through Alex, and the project it is
// listed in. By the owner and without a project it is to stay in none.
type RegisteredSession struct {
	protocol.DeviceSession
	Node    domain.NodeID `json:"node_id"`
	Project string        `json:"project_id,omitempty"`
	By      string        `json:"project_by,omitempty"` // the owner, or SuggestedProject
	Filed   time.Time     `json:"filed_at,omitzero"`    // when the owner put it there
}

// SessionInProject names a registered session and a project, which may be none.
type SessionInProject struct {
	Source  string `json:"source"`
	ID      string `json:"id"`
	Project string `json:"project_id"`
}

// DeviceSessionQuery leaves out what it does not ask for. Without a node it is about all.
type DeviceSessionQuery struct {
	Node                   domain.NodeID
	Source, Words, Project string
	Suggested              bool
	Limit                  int
}

// DeviceSessionPage is a part of what is registered. Total counts what fits the
// question, Sources and Suggested everything of the device.
type DeviceSessionPage struct {
	Sessions  []RegisteredSession      `json:"sessions"`
	Sources   []protocol.SessionSource `json:"sources"`
	Total     int                      `json:"total"`
	Suggested int                      `json:"suggested"`
	Scanned   time.Time                `json:"scanned,omitzero"`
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
	for _, column := range []string{"repo", "repo_id", "project_id", "project_by"} {
		if err = s.ensureColumn(ctx, "device_sessions", column, `ALTER TABLE device_sessions ADD COLUMN `+column+` TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// What he had filed before this was noted counts as filed now.
	return s.ensureColumn(ctx, "device_sessions", "filed_at", `ALTER TABLE device_sessions ADD COLUMN filed_at TEXT NOT NULL DEFAULT '';
 UPDATE device_sessions SET filed_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE project_by='owner' AND project_id<>''`)
}

// SaveDeviceSessions registers what a scan found. What a tool no longer has goes,
// unless its records could not be read in full, and what stays keeps its project. A
// conversation of Alex's own is here already and is not registered twice.
func (s *Store) SaveDeviceSessions(ctx context.Context, node domain.NodeID, found protocol.DeviceSessions, at time.Time) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		ids := map[string][]string{}
		for _, one := range found.Sessions {
			ids[one.Source] = append(ids[one.Source], one.ID)
			if _, err := tx.ExecContext(ctx, `INSERT INTO device_sessions(node_id,source,session_id,title,started_at,updated_at,repo,repo_id) VALUES(?,?,?,?,?,?,?,?)
 ON CONFLICT DO UPDATE SET title=excluded.title,started_at=excluded.started_at,updated_at=excluded.updated_at,
 repo=iif(excluded.repo_id='',repo,excluded.repo),repo_id=iif(excluded.repo_id='',repo_id,excluded.repo_id)`,
				node, one.Source, one.ID, one.Title, timeText(one.Started), timeText(one.Updated), one.Repo, one.RepoID); err != nil {
				return err
			}
		}
		for _, source := range found.Sources {
			if source.Problem == "" {
				left, err := json.Marshal(append([]string{}, ids[source.Source]...))
				if err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, `DELETE FROM device_sessions WHERE node_id=? AND source=? AND session_id NOT IN (SELECT value FROM json_each(?))`, node, source.Source, string(left)); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO device_session_scans(node_id,source,problem,at) VALUES(?,?,?,?)`, node, source.Source, source.Problem, timeText(at)); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM device_sessions WHERE node_id=? AND session_id IN (SELECT cli_session_ref FROM sessions WHERE cli_session_ref<>'')`, node)
		return err
	})
}

// FileDeviceSessions lists registered sessions in projects. By the owner it holds. A
// suggestion changes nothing that he chose, and an empty one takes the last back. It
// returns how many there were to change.
func (s *Store) FileDeviceSessions(ctx context.Context, node domain.NodeID, list []SessionInProject, by string) (n int, err error) {
	err = s.inOneGo(ctx, func(tx *sql.Tx) error {
		n = 0
		for _, one := range list {
			mark := by
			if one.Project == "" && by == SuggestedProject {
				mark = ""
			}
			res, err := tx.ExecContext(ctx, `UPDATE device_sessions SET project_id=?1,project_by=?2,
 filed_at=CASE WHEN ?1='' OR ?2<>'owner' THEN '' WHEN project_by='owner' AND project_id=?1 THEN filed_at ELSE ?7 END WHERE node_id=?3 AND source=?4 AND session_id=?5
 AND (?1='' OR EXISTS(SELECT 1 FROM projects WHERE id=?1)) AND (?6<>'suggested' OR project_by IN ('','suggested'))`, one.Project, mark, node, one.Source, one.ID, by, timeText(time.Now()))
			if err != nil {
				return err
			}
			changed, err := res.RowsAffected()
			if err != nil {
				return err
			}
			n += int(changed)
		}
		return nil
	})
	return n, err
}

// DeviceSessions lists what is registered, the latest first.
func (s *Store) DeviceSessions(ctx context.Context, q DeviceSessionQuery) (page DeviceSessionPage, err error) {
	page.Sessions, page.Sources = []RegisteredSession{}, []protocol.SessionSource{}
	if q.Node != "" {
		if err = s.scansOf(ctx, q.Node, &page); err != nil {
			return page, err
		}
	}
	const fits = ` FROM device_sessions WHERE (?1='' OR node_id=?1) AND (?2='' OR source=?2) AND (?3='' OR instr(lower(title),?3)>0 OR lower(session_id)=?3)
 AND (?4='' OR project_id=?4 AND project_by<>'suggested') AND (?5=0 OR project_by='suggested')`
	args := []any{q.Node, q.Source, strings.ToLower(strings.TrimSpace(q.Words)), q.Project, q.Suggested}
	if err = s.reader.QueryRowContext(ctx, `SELECT count(*)`+fits, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT node_id,source,session_id,title,started_at,updated_at,repo,repo_id,project_id,project_by,filed_at`+fits+` ORDER BY updated_at DESC,session_id LIMIT ?6`, append(args, q.Limit)...)
	if err != nil {
		return page, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var one RegisteredSession
		var started, updated, filed string
		if err = rows.Scan(&one.Node, &one.Source, &one.ID, &one.Title, &started, &updated, &one.Repo, &one.RepoID, &one.Project, &one.By, &filed); err != nil {
			return page, err
		}
		one.Started, one.Updated, one.Filed = parseTime(started), parseTime(updated), parseTime(filed)
		page.Sessions = append(page.Sessions, one)
	}
	return page, rows.Err()
}

func (s *Store) scansOf(ctx context.Context, node domain.NodeID, page *DeviceSessionPage) error {
	if err := s.reader.QueryRowContext(ctx, `SELECT count(*) FROM device_sessions WHERE node_id=? AND project_by='suggested'`, node).Scan(&page.Suggested); err != nil {
		return err
	}
	scans, err := s.reader.QueryContext(ctx, `SELECT source,problem,at,(SELECT count(*) FROM device_sessions d WHERE d.node_id=s.node_id AND d.source=s.source) AS n
 FROM device_session_scans s WHERE node_id=? ORDER BY n DESC,source`, node)
	if err != nil {
		return err
	}
	defer func() { _ = scans.Close() }()
	for scans.Next() {
		var one protocol.SessionSource
		var at string
		if err = scans.Scan(&one.Source, &one.Problem, &at, &one.Count); err != nil {
			return err
		}
		if t := parseTime(at); t.After(page.Scanned) {
			page.Scanned = t
		}
		page.Sources = append(page.Sources, one)
	}
	return scans.Err()
}
