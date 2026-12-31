package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// ThreadFilter narrows the list of conversations. Without any of it the list
// starts at the latest one and leaves out what the owner put away, and what
// others asked in groups.
type ThreadFilter struct {
	Exclude           domain.ThreadID // the active desk already occupies the home page
	KeepUnreadReplies bool            // only for the owner looking at the conversation list
	KeepRecent        bool            // include recently spoken-in conversations on the first page as well
	KeepPinned        bool            // the same: what he pinned is on the first page however old it is, and if it is of a group
	Words             string          // these, in the title as they are, or all of them in one message
	Node              domain.NodeID
	Archived          bool
	Unfiled           bool   // skip explicit choices, including an owner choice of no project
	Groups            string // GroupsToo or GroupsOnly
	Before            string // the Next of the page before
	Limit             int
}

const (
	GroupsToo  = "too"
	GroupsOnly = "only"
)

// ErrNoSuchPlace is for a Before no page has ever given as its Next.
var ErrNoSuchPlace = errors.New("before: not a place in this list")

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
		OR unread=1 OR id IN (SELECT thread_id FROM approvals WHERE status='pending')
		OR id IN (SELECT json_extract(w.control_json,'$.thread_id') FROM mission_workspace w JOIN missions m ON m.id=w.mission_id
			WHERE w.control_json<>'' AND m.status NOT IN ('completed','archived')
			AND json_extract(w.control_json,'$.revision')=m.current_revision_no))`
)

// The Hub marks messages actually spoken by the owner. A reply, a handoff
// and an automatic wake must never change the order of the recent list.
const ownerTime = `(SELECT m.created_at FROM messages m
 JOIN system_state w ON w.key='owner-word:'||m.id AND w.value<>''
 WHERE m.thread_id=threads.id AND m.sender_type='user' AND m.sender_id<>'handoff' AND m.recalled=0
 ORDER BY m.created_at DESC,m.rowid DESC LIMIT 1)`

// LastOwnerTimes reads only timestamps, in one query for the whole page.
func (s *Store) LastOwnerTimes(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]string, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT id,coalesce(`+ownerTime+`,'') FROM threads WHERE id IN (SELECT value FROM json_each(?))`, string(list))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[domain.ThreadID]string, len(ids))
	for rows.Next() {
		var id domain.ThreadID
		var stamp string
		if err := rows.Scan(&id, &stamp); err != nil {
			return nil, err
		}
		out[id] = stamp
	}
	return out, rows.Err()
}

// ListThreadPage returns one page of conversations, latest first. The first
// page also holds the open ones that are older than its last.
func (s *Store) ListThreadPage(ctx context.Context, f ThreadFilter) (p ThreadPage, err error) {
	where, args := ` WHERE archived_at=''`, []any{}
	if f.Archived {
		where = ` WHERE archived_at<>''`
	}
	if f.Unfiled {
		where += " AND project_by=''"
	}
	if f.Exclude != "" && strings.TrimSpace(f.Words) == "" {
		where += " AND id<>?"
		args = append(args, f.Exclude)
	}
	switch f.Groups {
	case GroupsToo:
	case GroupsOnly:
		where += ` AND ` + ofAGroup
	default:
		if f.KeepPinned {
			where += ` AND (pinned_at<>'' OR NOT ` + ofAGroup + `)`
		} else {
			where += ` AND NOT ` + ofAGroup
		}
	}
	if words := strings.Fields(f.Words); len(words) > 0 {
		words = words[:min(len(words), 50)]
		where += ` AND (title LIKE ? ESCAPE '\' OR id IN (SELECT thread_id FROM messages WHERE ` + searchable + strings.Repeat(` AND content LIKE ? ESCAPE '\'`, len(words)) + `))`
		args = append(args, anywhere(strings.TrimSpace(f.Words)))
		for _, w := range words {
			args = append(args, anywhere(w))
		}
	}
	if f.Node != "" {
		where += ` AND (SELECT node_id FROM sessions WHERE thread_id=threads.id` + lastBegun + `)=?`
		args = append(args, string(f.Node))
	}
	if err = s.reader.QueryRowContext(ctx, `SELECT count(*) FROM threads`+where, args...).Scan(&p.Total); err != nil {
		return p, err
	}
	keep := ` OR ` + openThread
	if f.KeepUnreadReplies {
		keep += ` OR EXISTS(SELECT 1 FROM system_state s JOIN messages m ON m.id=s.value
			WHERE s.key='` + unreadReply + `'||threads.id AND m.thread_id=threads.id AND NOT m.recalled)`
	}
	if f.KeepPinned {
		keep += ` OR pinned_at<>''`
	}
	if f.Unfiled {
		keep = "" // the background scan uses strict pages
	}
	if f.Before != "" {
		at, row, _ := strings.Cut(f.Before, "~")
		n, err := strconv.ParseInt(row, 10, 64)
		if err != nil {
			return p, ErrNoSuchPlace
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
	queryArgs := append(append(slices.Clone(args), args...), f.Limit)
	// Supplement the first page without changing the updated_at cursor for
	// history. The same visibility constraints apply inside the recent window.
	if f.KeepRecent && f.Before == "" && p.Total > f.Limit {
		keep += ` OR id IN (SELECT id FROM (SELECT id,` + ownerTime + ` AS spoken FROM threads` + where + `
            ORDER BY rtrim(spoken,'Z') DESC,id LIMIT ?) WHERE spoken IS NOT NULL)`
		queryArgs = append(append(queryArgs, args...), f.Limit)
	}
	p.Threads, err = s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads`+where+` AND (id IN (SELECT id FROM threads`+where+latestThread+` LIMIT ?)`+keep+`)`+latestThread,
		queryArgs...)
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
		x.PermissionMode = domain.NormalizePermissionMode(x.PermissionMode)
		out[x.ThreadID] = x
	}
	return out, rows.Err()
}

// Archived tells whether the owner has put a conversation away.
func (s *Store) Archived(ctx context.Context, id domain.ThreadID) (away bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT archived_at<>'' FROM threads WHERE id=?`, id).Scan(&away)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return away, err
}

// ChangeThread gives a conversation another name, unless that is empty, and
// puts it away or brings it back. It keeps its place in the list. One that got
// busy meanwhile is not put away nor renamed, and sql.ErrNoRows says so.
func (s *Store) ChangeThread(ctx context.Context, id domain.ThreadID, title string, away *bool) error {
	put := away != nil && *away
	res, err := s.writer.ExecContext(ctx, `UPDATE threads SET title=CASE WHEN ?1='' THEN title ELSE ?1 END, archived_at=CASE WHEN ?2 THEN ?3 WHEN ?4 THEN '' ELSE archived_at END
		WHERE id=?5 AND NOT (?2 AND (status IN ('running','starting','queued','waiting_approval') OR id IN (SELECT thread_id FROM approvals WHERE status='pending')))`,
		title, put, nowRFC3339(), away != nil, string(id))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, sql.ErrNoRows)
	}
	return nil
}

// PinThread keeps a conversation at the top of the owner's list, or lets it go
// back to where it was. Nothing else about it changes, not even when somebody
// last spoke in it. Pinned once more it keeps its place among the pinned.
func (s *Store) PinThread(ctx context.Context, id domain.ThreadID, on bool) error {
	at := ""
	if on {
		at = nowRFC3339()
	}
	res, err := s.writer.ExecContext(ctx, `UPDATE threads SET pinned_at=CASE WHEN ?1<>'' AND pinned_at<>'' THEN pinned_at ELSE ?1 END WHERE id=?2`, at, string(id))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, sql.ErrNoRows)
	}
	return nil
}

// PinnedThreads tells which of these conversations he pinned, and when.
func (s *Store) PinnedThreads(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]string, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT id,pinned_at FROM threads WHERE pinned_at<>'' AND id IN (SELECT value FROM json_each(?))`, string(list))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.ThreadID]string{}
	for rows.Next() {
		var id domain.ThreadID
		var at string
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}
