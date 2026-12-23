package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// ThreadFilter narrows the list of conversations. Without any of it the list
// starts at the latest one and leaves out what the owner put away.
type ThreadFilter struct {
	Title    string // these words, in the title
	Node     domain.NodeID
	Archived bool
	Before   string // the Next of the page before
	Limit    int
}

type ThreadPage struct {
	Threads []domain.Thread
	Total   int
	Next    string
}

const (
	latestThread = ` ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC`
	// These stay within reach however many conversations are more recent: what
	// runs, what waits and what has not gone well.
	openThread = `(status IN ('running','starting','queued','waiting_approval','outcome_unknown','paused_quota')
		OR status='failed' AND updated_at>=strftime('%Y-%m-%dT%H:%M:%S','now','-7 days')
		OR id IN (SELECT thread_id FROM approvals WHERE status='pending')
		OR id IN (SELECT json_extract(w.control_json,'$.thread_id') FROM mission_workspace w JOIN missions m ON m.id=w.mission_id
			WHERE w.control_json<>'' AND m.status NOT IN ('completed','archived')
			AND json_extract(w.control_json,'$.revision')=m.current_revision_no))`
)

// ListThreadPage returns one page of conversations, latest first. The first
// page also holds the open ones that are older than its last.
func (s *Store) ListThreadPage(ctx context.Context, f ThreadFilter) (p ThreadPage, err error) {
	where, args := ` WHERE archived_at=''`, []any{}
	if f.Archived {
		where = ` WHERE archived_at<>''`
	}
	if f.Title != "" {
		where += ` AND title LIKE ? ESCAPE '\'`
		args = append(args, "%"+strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Title)+"%")
	}
	if f.Node != "" {
		where += ` AND (SELECT node_id FROM sessions WHERE thread_id=threads.id` + lastBegun + `)=?`
		args = append(args, string(f.Node))
	}
	if err = s.reader.QueryRowContext(ctx, `SELECT count(*) FROM threads`+where, args...).Scan(&p.Total); err != nil {
		return p, err
	}
	keep := ` OR ` + openThread
	if f.Before != "" {
		at, row, _ := strings.Cut(f.Before, "~")
		n, err := strconv.ParseInt(row, 10, 64)
		if err != nil {
			return p, errors.New("before: not a place in this list")
		}
		where += ` AND (rtrim(updated_at,'Z'),rowid)<(?,?)`
		args = append(args, at, n)
		keep = ""
	}
	// The place to go on from is the last of the page, if anything follows it.
	err = s.reader.QueryRowContext(ctx, `SELECT place FROM (SELECT rtrim(updated_at,'Z')||'~'||rowid AS place, lead(id) OVER (`+latestThread+`) AS follows
		FROM threads`+where+latestThread+` LIMIT 1 OFFSET ?) WHERE follows IS NOT NULL`, append(args, f.Limit-1)...).Scan(&p.Next)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	p.Threads, err = s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads`+where+` AND (id IN (SELECT id FROM threads`+where+latestThread+` LIMIT ?)`+keep+`)`+latestThread,
		append(append(args, args...), f.Limit)...)
	return p, err
}

// LatestSessions reads where each conversation last ran, all in one go.
func (s *Store) LatestSessions(ctx context.Context, threads []domain.Thread) (map[domain.ThreadID]domain.Session, error) {
	ids := make([]domain.ThreadID, len(threads))
	for i, th := range threads {
		ids[i] = th.ID
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT thread_id,id,node_id,harness,model,effort,permission_mode,cwd,worktree_path,status FROM sessions
		WHERE id IN (SELECT (SELECT id FROM sessions WHERE thread_id=j.value`+lastBegun+`) FROM json_each(?) j)`, string(list))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[domain.ThreadID]domain.Session, len(threads))
	for rows.Next() {
		var x domain.Session
		if err := rows.Scan(&x.ThreadID, &x.ID, &x.NodeID, &x.Harness, &x.Model, &x.Effort, &x.PermissionMode, &x.CWD, &x.WorktreePath, &x.Status); err != nil {
			return nil, err
		}
		out[x.ThreadID] = x
	}
	return out, rows.Err()
}

// RenameThread leaves the conversation at its place in the list.
func (s *Store) RenameThread(ctx context.Context, id domain.ThreadID, title string) error {
	return s.changeThread(ctx, `UPDATE threads SET title=? WHERE id=?`, title, string(id))
}

// ArchiveThread puts a conversation away or brings it back. One that got busy
// meanwhile stays, and sql.ErrNoRows says so.
func (s *Store) ArchiveThread(ctx context.Context, id domain.ThreadID, away bool) error {
	if !away {
		return s.changeThread(ctx, `UPDATE threads SET archived_at='' WHERE id=?`, string(id))
	}
	return s.changeThread(ctx, `UPDATE threads SET archived_at=? WHERE id=? AND status NOT IN ('running','starting','queued','waiting_approval')
		AND id NOT IN (SELECT thread_id FROM approvals WHERE status='pending')`, nowRFC3339(), string(id))
}

func (s *Store) changeThread(ctx context.Context, query string, args ...any) error {
	res, err := s.writer.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, sql.ErrNoRows)
	}
	return nil
}
