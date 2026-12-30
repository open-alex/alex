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
	// Imported tells that what was said, as of Updated, is here. Note is what is missing, or why.
	Imported bool   `json:"imported,omitempty"`
	Note     string `json:"note,omitempty"`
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
// question, Sources, Suggested and Imported everything of the device.
type DeviceSessionPage struct {
	Sessions  []RegisteredSession      `json:"sessions"`
	Sources   []protocol.SessionSource `json:"sources"`
	Total     int                      `json:"total"`
	Suggested int                      `json:"suggested"`
	Imported  int                      `json:"imported"`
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
 );
 CREATE TABLE IF NOT EXISTS device_session_words(
   node_id TEXT NOT NULL, source TEXT NOT NULL, session_id TEXT NOT NULL, n INTEGER NOT NULL,
   mine INTEGER NOT NULL, at TEXT NOT NULL DEFAULT '', text TEXT NOT NULL,
   PRIMARY KEY(node_id, source, session_id, n)
 );`)
	if err != nil {
		return fmt.Errorf("create device sessions: %w", err)
	}
	for _, column := range []string{"repo", "repo_id", "project_id", "project_by"} {
		if err = s.ensureColumn(ctx, "device_sessions", column, `ALTER TABLE device_sessions ADD COLUMN `+column+` TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// The updated_at of what was imported, which is none at first.
	if err = s.ensureColumn(ctx, "device_sessions", "words_of", `ALTER TABLE device_sessions ADD COLUMN words_of TEXT NOT NULL DEFAULT '-';
 ALTER TABLE device_sessions ADD COLUMN words_note TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	// What he had filed before this was noted counts as filed now.
	if err = s.ensureColumn(ctx, "device_sessions", "filed_at", `ALTER TABLE device_sessions ADD COLUMN filed_at TEXT NOT NULL DEFAULT '';
 UPDATE device_sessions SET filed_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE project_by='owner' AND project_id<>''`); err != nil {
		return err
	}
	// What was imported before thoughts and tool notices were left out is read once
	// more. What is here stays until the device answers with something to replace it.
	_, err = s.writer.ExecContext(ctx, `
 UPDATE device_sessions SET words_of='-' WHERE NOT EXISTS(SELECT 1 FROM system_state WHERE key='device_words_reread');
 INSERT OR IGNORE INTO system_state(key,value) VALUES('device_words_reread','1')`)
	return err
}

// SaveDeviceSessions registers what a scan found. What a tool no longer has goes,
// unless its records could not be read in full or what was said in it is here. What
// stays keeps its project, and what could not be imported gets another try. A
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
				if _, err = tx.ExecContext(ctx, `DELETE FROM device_sessions WHERE node_id=? AND source=? AND session_id NOT IN (SELECT value FROM json_each(?))
 AND NOT EXISTS(SELECT 1 FROM device_session_words w WHERE w.node_id=device_sessions.node_id AND w.source=device_sessions.source AND w.session_id=device_sessions.session_id)`, node, source.Source, string(left)); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO device_session_scans(node_id,source,problem,at) VALUES(?,?,?,?)`, node, source.Source, source.Problem, timeText(at)); err != nil {
				return err
			}
		}
		for _, table := range []string{"device_sessions", "device_session_words"} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE node_id=? AND session_id IN (SELECT cli_session_ref FROM sessions WHERE cli_session_ref<>'')`, node); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE device_sessions SET words_of='-' WHERE node_id=? AND words_note<>''`, node)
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
	rows, err := s.reader.QueryContext(ctx, `SELECT node_id,source,session_id,title,started_at,updated_at,repo,repo_id,project_id,project_by,filed_at,words_of=updated_at,words_note`+fits+` ORDER BY updated_at DESC,session_id LIMIT ?6`, append(args, q.Limit)...)
	if err != nil {
		return page, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var one RegisteredSession
		var started, updated, filed string
		if err = rows.Scan(&one.Node, &one.Source, &one.ID, &one.Title, &started, &updated, &one.Repo, &one.RepoID, &one.Project, &one.By, &filed, &one.Imported, &one.Note); err != nil {
			return page, err
		}
		one.Started, one.Updated, one.Filed = parseTime(started), parseTime(updated), parseTime(filed)
		page.Sessions = append(page.Sessions, one)
	}
	return page, rows.Err()
}

func (s *Store) scansOf(ctx context.Context, node domain.NodeID, page *DeviceSessionPage) error {
	if err := s.reader.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE project_by='suggested'),count(*) FILTER (WHERE words_of=updated_at) FROM device_sessions WHERE node_id=?`, node).Scan(&page.Suggested, &page.Imported); err != nil {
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
