package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const (
	defaultToolPreviewMaxBytes = 4096
)

// RedactAndBoundPreview scrubs common secret tokens and truncates safely on a UTF-8 rune boundary.
func RedactAndBoundPreview(s string, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = defaultToolPreviewMaxBytes
	}
	return protocol.MaskText(s, maxBytes)
}

// migrateV5 applies idempotent v5 schema additions:
// - tool_runs: durable execution trace for commands, files, MCP, search, and thinking steps
// - consumed_grants: restart-safe one-shot approval grant tracking
func (s *Store) migrateV5(ctx context.Context) error {
	if _, err := s.writer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS tool_runs (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	thread_id TEXT NOT NULL,
	message_id TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'mcp',
	tool TEXT NOT NULL,
	target TEXT NOT NULL DEFAULT '',
	input_preview TEXT NOT NULL DEFAULT '',
	output_preview TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'running',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	started_at TEXT NOT NULL,
	completed_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_tool_runs_session ON tool_runs(session_id, started_at);
CREATE INDEX IF NOT EXISTS idx_tool_runs_thread ON tool_runs(thread_id, started_at);
CREATE INDEX IF NOT EXISTS idx_tool_runs_reply ON tool_runs(thread_id, message_id) WHERE message_id<>'';
CREATE INDEX IF NOT EXISTS idx_tool_runs_open ON tool_runs(session_id, started_at) WHERE status IN ('running','pending','started');

CREATE TABLE IF NOT EXISTS consumed_grants (
	approval_id TEXT PRIMARY KEY,
	consumed_at TEXT NOT NULL
);
`); err != nil {
		return err
	}
	// NULL distinguishes a legacy row from a command following another
	// command without an intervening assistant message.
	if err := s.ensureColumn(ctx, "tool_runs", "progress_before", `ALTER TABLE tool_runs ADD COLUMN progress_before TEXT`); err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "tool_runs", "scope", `ALTER TABLE tool_runs ADD COLUMN scope TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "tool_runs", "pictures", `ALTER TABLE tool_runs ADD COLUMN pictures TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT OR REPLACE INTO system_state(key, value) VALUES ('schema_version', '5')`,
	)
	return err
}

// UpsertToolRun inserts or merges a bounded, redacted tool execution record.
func (s *Store) UpsertToolRun(ctx context.Context, tr domain.ToolRun) (domain.ToolRun, error) {
	return upsertToolRun(ctx, s.writer, tr)
}

func upsertToolRun(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, tr domain.ToolRun) (domain.ToolRun, error) {
	if tr.ID == "" {
		tr.ID = domain.NewID("trn")
	}
	hasKind := tr.Kind != ""
	if !hasKind {
		tr.Kind = "mcp"
	}
	if tr.Status == "" {
		tr.Status = "running"
	}
	if tr.StartedAt.IsZero() {
		tr.StartedAt = time.Now().UTC()
	}
	tr.InputPreview = RedactAndBoundPreview(tr.InputPreview, defaultToolPreviewMaxBytes)
	tr.OutputPreview = RedactAndBoundPreview(tr.OutputPreview, defaultToolPreviewMaxBytes)
	tr.Target = RedactAndBoundPreview(tr.Target, 512)
	tr.ProgressBefore = RedactAndBoundPreview(tr.ProgressBefore, domain.MaxMessageBytes)
	completedStr := ""
	if tr.CompletedAt != nil && !tr.CompletedAt.IsZero() {
		completedStr = tr.CompletedAt.UTC().Format(time.RFC3339Nano)
	}
	pictures := ""
	if len(tr.Pictures) > 0 {
		b, _ := json.Marshal(tr.Pictures)
		pictures = string(b)
	}
	scope := ""
	if tr.Scope != (domain.StepScope{}) {
		b, _ := json.Marshal(protocol.MaskScope(tr.Scope))
		scope = string(b)
	}
	var started string
	err := db.QueryRowContext(ctx,
		`INSERT INTO tool_runs(
			id, session_id, thread_id, message_id, kind, tool, target,
			input_preview, output_preview, status, duration_ms, started_at, completed_at, progress_before, pictures, scope
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			message_id = CASE WHEN excluded.message_id != '' THEN excluded.message_id ELSE tool_runs.message_id END,
			kind = CASE WHEN ? THEN excluded.kind ELSE tool_runs.kind END,
			tool = CASE WHEN excluded.tool != '' THEN excluded.tool ELSE tool_runs.tool END,
			target = CASE WHEN excluded.target != '' THEN excluded.target ELSE tool_runs.target END,
			input_preview = CASE WHEN excluded.input_preview != '' THEN excluded.input_preview ELSE tool_runs.input_preview END,
			output_preview = CASE WHEN excluded.output_preview != '' THEN excluded.output_preview ELSE tool_runs.output_preview END,
			scope = CASE WHEN excluded.scope != '' THEN excluded.scope ELSE tool_runs.scope END,
			pictures = CASE WHEN excluded.pictures != '' THEN excluded.pictures ELSE tool_runs.pictures END,
			status = excluded.status,
			duration_ms = CASE WHEN excluded.duration_ms > 0 THEN excluded.duration_ms ELSE tool_runs.duration_ms END,
			completed_at = CASE WHEN excluded.completed_at != '' THEN excluded.completed_at ELSE tool_runs.completed_at END
			WHERE tool_runs.session_id = excluded.session_id AND tool_runs.thread_id = excluded.thread_id
			RETURNING kind,tool,target,started_at,scope`,
		tr.ID, string(tr.SessionID), string(tr.ThreadID), string(tr.MessageID),
		tr.Kind, tr.Tool, tr.Target, tr.InputPreview, tr.OutputPreview,
		tr.Status, tr.DurationMS, tr.StartedAt.UTC().Format(time.RFC3339Nano), completedStr, tr.ProgressBefore, pictures, scope, hasKind,
	).Scan(&tr.Kind, &tr.Tool, &tr.Target, &started, &scope)
	if err == nil {
		tr.StartedAt = parseTime(started)
		if scope != "" {
			_ = json.Unmarshal([]byte(scope), &tr.Scope)
		}
	}
	return tr, err
}

// AttachToolRunsToMessage binds the current turn's tool runs to its reply. Runs from
// before it began belong to a turn that ended without one. What Alex says while it goes
// on, like a receipt, does not end it. Those from before the owner cut in stay above his
// words, where they were when he said them.
func (s *Store) AttachToolRunsToMessage(ctx context.Context, sessionID domain.SessionID, messageID domain.MessageID) error {
	return attachToolRuns(ctx, s.writer, sessionID, messageID)
}

func attachToolRuns(ctx context.Context, db messageWriter, sessionID domain.SessionID, messageID domain.MessageID) error {
	if sessionID == "" || messageID == "" {
		return nil
	}
	_, err := db.ExecContext(ctx,
		`UPDATE tool_runs SET message_id=?1 WHERE session_id=?2 AND message_id='' AND rtrim(started_at,'Z') >= coalesce((
			SELECT max(rtrim(json_extract(item,'$.started_at'),'Z')) FROM instructions
			WHERE session_id=?2 AND delivery<>'' AND rtrim(json_extract(item,'$.started_at'),'Z') <= (SELECT rtrim(created_at,'Z') FROM messages WHERE id=?1)),'')
		 AND rtrim(started_at,'Z') > coalesce((SELECT max(rtrim(created_at,'Z')) FROM messages
			WHERE thread_id=tool_runs.thread_id AND sender_type='user'
			AND rtrim(created_at,'Z') < (SELECT rtrim(created_at,'Z') FROM messages WHERE id=?1)),'')`,
		string(messageID), string(sessionID),
	)
	return err
}

// AttachLaterToolRuns binds what helpers still did after the reply of a turn to
// that reply. The next one would take it for its own.
func (s *Store) AttachLaterToolRuns(ctx context.Context, commandID string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE tool_runs SET message_id=r.id FROM instructions i JOIN messages r ON r.id=json_extract(i.item,'$.reply_message_id')
 WHERE i.id=? AND tool_runs.session_id=r.session_id AND tool_runs.message_id='' AND tool_runs.started_at>=r.created_at`, commandID)
	return err
}

func (s *Store) ListToolRunsBySession(ctx context.Context, sessionID domain.SessionID, limit int) ([]domain.ToolRun, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, session_id, thread_id, message_id, kind, tool, target,
		        input_preview, output_preview, status, duration_ms, started_at, completed_at,COALESCE(progress_before,''),progress_before IS NULL,pictures,scope
		 FROM tool_runs WHERE session_id=? ORDER BY rtrim(started_at,'Z'),rowid LIMIT ?`,
		string(sessionID), limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanToolRuns(rows)
}

// OpenToolRuns lists the steps of a session that have not ended.
func (s *Store) OpenToolRuns(ctx context.Context, sessionID domain.SessionID) ([]domain.ToolRun, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, session_id, thread_id, message_id, kind, tool, target,
		        input_preview, output_preview, status, duration_ms, started_at, completed_at,COALESCE(progress_before,''),progress_before IS NULL,pictures,scope
		 FROM tool_runs WHERE session_id=? AND status IN ('running','pending','started')`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanToolRuns(rows)
}

// TurnBegan is when the sentence was said that a turn carries out. Another executor
// that takes the turn over goes on with the same one.
func (s *Store) TurnBegan(ctx context.Context, turn MissionMailboxItem) (time.Time, error) {
	var at string
	err := s.reader.QueryRowContext(ctx, `SELECT created_at FROM messages WHERE id=?`, turn.InputID).Scan(&at)
	return parseTime(at), err
}

// StepsSince lists what was done in a conversation from then on.
func (s *Store) StepsSince(ctx context.Context, threadID domain.ThreadID, from time.Time) ([]domain.ToolRun, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, session_id, thread_id, message_id, kind, tool, target,
		        input_preview, '', status, duration_ms, started_at, completed_at,'',progress_before IS NULL,pictures,scope
		 FROM tool_runs WHERE thread_id=? AND rtrim(started_at,'Z')>=rtrim(?,'Z') ORDER BY rtrim(started_at,'Z'),rowid`,
		threadID, from.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanToolRuns(rows)
}

// WhoWorksIn is the conversation that a worktree is of: the one Alex made it for, or the first
// that added it with a command of its own, which no session names. Having looked in there says
// nothing, so of any other worktree nobody knows.
func (s *Store) WhoWorksIn(ctx context.Context, node domain.NodeID, dir string, since time.Time) (id domain.ThreadID, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT thread_id FROM sessions WHERE node_id=?1 AND worktree_path=?2 ORDER BY rowid DESC LIMIT 1`, node, dir).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	name := filepath.Join(filepath.Base(filepath.Dir(dir)), filepath.Base(dir))                        // it may be given from the home directory on
	adds, err := regexp.Compile(`worktree add [^&;|\\\n]*` + regexp.QuoteMeta(name) + `(?:[^-\w.]|$)`) // and not what the same command does next
	if err != nil {
		return "", err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT r.thread_id,r.target,r.input_preview FROM tool_runs r JOIN sessions s ON s.id=r.session_id
 WHERE s.node_id=?1 AND r.kind<>'mcp' AND rtrim(r.started_at,'Z')>=rtrim(?3,'Z') AND instr(r.target||' '||r.input_preview,?2)>0 AND instr(r.target||' '||r.input_preview,'worktree add ')>0
 ORDER BY rtrim(r.started_at,'Z'),r.rowid`, node, name, since.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var target, input string
		if err = rows.Scan(&id, &target, &input); err != nil {
			return "", err
		}
		if adds.MatchString(target) || adds.MatchString(input) {
			return id, nil
		}
	}
	return "", cmp.Or(rows.Err(), sql.ErrNoRows)
}

func (s *Store) ListToolRunsByThread(ctx context.Context, threadID domain.ThreadID, limit int) ([]domain.ToolRun, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, session_id, thread_id, message_id, kind, tool, target,
		        input_preview, output_preview, status, duration_ms, started_at, completed_at,
		        COALESCE(progress_before,''),progress_before IS NULL,pictures,scope
		 FROM (SELECT rowid AS ordinal,* FROM tool_runs WHERE thread_id=?1
		       AND message_id NOT IN (SELECT id FROM messages WHERE thread_id=?1 AND replaced_by<>'')
		       ORDER BY rtrim(started_at,'Z') DESC,rowid DESC LIMIT ?)
		 ORDER BY rtrim(started_at,'Z'),ordinal`,
		string(threadID), limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanToolRuns(rows)
}

// ThreadWindow is a single view of the conversation. A reply must not acquire
// the tools of a draft while the page is still reading that draft.
type ThreadWindow struct {
	Messages     []domain.Message
	Older, Newer bool
	Draft        Draft
	ToolRuns     []domain.ToolRun
	AllowMemory  bool
	Cuts         map[domain.MessageID]DraftCut
	CurrentInput domain.MessageID
	ReplyInputs  map[domain.MessageID]domain.MessageID
}

func (s *Store) ThreadWindow(ctx context.Context, threadID domain.ThreadID, limit int, target string) (ThreadWindow, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ThreadWindow{}, err
	}
	defer func() { _ = tx.Rollback() }()
	w, err := readThreadWindow(ctx, tx, threadID, limit, target)
	if err != nil {
		return ThreadWindow{}, err
	}
	return w, tx.Commit()
}

// ThreadSnapshot reads the header and the body at the same database version.
// In particular a reconnect can settle the turn while the owner opens it.
type ThreadSnapshot struct {
	Thread  domain.Thread
	Session *domain.Session
	Window  ThreadWindow
}

func (s *Store) ThreadSnapshot(ctx context.Context, threadID domain.ThreadID, limit int, target string) (ThreadSnapshot, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ThreadSnapshot{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var view ThreadSnapshot
	if view.Thread, err = readThread(ctx, tx, threadID); err != nil {
		return ThreadSnapshot{}, err
	}
	if session, err := latestSession(ctx, tx, threadID); err == nil {
		view.Session = &session
	} else if err != sql.ErrNoRows {
		return ThreadSnapshot{}, err
	}
	if view.Window, err = readThreadWindow(ctx, tx, threadID, limit, target); err != nil {
		return ThreadSnapshot{}, err
	}
	return view, tx.Commit()
}

func readThreadWindow(ctx context.Context, tx *sql.Tx, threadID domain.ThreadID, limit int, target string) (ThreadWindow, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	var err error
	var w ThreadWindow
	w.Messages, w.Older, w.Newer, err = messageWindow(ctx, tx, threadID, limit, target, true)
	if err != nil {
		return ThreadWindow{}, err
	}
	// A queued question may precede the answer to an earlier question.
	// Use actual turn membership instead of the nearest preceding sentence.
	turns, err := attributeReplies(ctx, tx, threadID, &w)
	if err != nil {
		return ThreadWindow{}, err
	}
	if w.Cuts, err = draftCuts(ctx, tx, threadID); err != nil {
		return ThreadWindow{}, err
	}
	// A link can point into the last page. Keep its current turn live, but
	// never append the live tail to an earlier page.
	if !w.Newer {
		w.Draft, err = openDraft(ctx, tx, threadID, "")
		if err != nil {
			return ThreadWindow{}, err
		}
	}
	w.ToolRuns, err = windowRuns(ctx, tx, threadID, w, target)
	if err != nil {
		return ThreadWindow{}, err
	}
	for i := range w.ToolRuns {
		r := &w.ToolRuns[i]
		if r.InputID = cmp.Or(turns.of(*r), w.ReplyInputs[r.MessageID]); r.InputID != "" {
			continue
		}
		// Until 2026-12-24 not every turn had a note of when it began. What was asked last stands for it.
		for _, m := range w.Messages {
			if m.SenderType == "user" && m.SenderID != "handoff" && !m.CreatedAt.After(r.StartedAt) {
				r.InputID = m.ID
			}
		}
	}
	if !w.Newer && len(w.ToolRuns) == 0 {
		// An empty filtered window must not bring back an invisible reply
		// through a copy kept in memory.
		err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM tool_runs WHERE thread_id=?)`, threadID).Scan(&w.AllowMemory)
		if err != nil {
			return ThreadWindow{}, err
		}
	}
	return w, nil
}

// Only replies read in the same transaction can authorize attached tools.
// Select at most 200 row ids before fetching previews, giving the requested
// reply first claim on that budget. Return them in their original order.
func windowRuns(ctx context.Context, db instructionReader, threadID domain.ThreadID, w ThreadWindow, target string) ([]domain.ToolRun, error) {
	replies := make(map[domain.MessageID]domain.SessionID)
	for _, m := range w.Messages {
		if m.SenderType == "assistant" && m.SessionID != "" && !m.Recalled {
			replies[m.ID] = m.SessionID
		}
	}
	ids, err := json.Marshal(replies)
	if err != nil {
		return nil, err
	}
	// An interrupted turn can have tools without a reply. Keep those between
	// the messages of this page, and on the last page also what came after
	// them. Seek to the whole second first (indexed), then compare fractional
	// timestamps without the Z.
	var since, until string
	if w.Older && len(w.Messages) > 0 {
		since = w.Messages[0].CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	if w.Newer && len(w.Messages) > 0 {
		until = w.Messages[len(w.Messages)-1].CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	rows, err := db.QueryContext(ctx, `WITH candidates AS (
 SELECT r.rowid AS rid,r.started_at AS started,r.message_id=?3 AS chosen
 FROM json_each(?2) v CROSS JOIN tool_runs r
 WHERE r.thread_id=?1 AND r.message_id<>'' AND r.message_id=v.key AND r.session_id=v.value
 UNION ALL
 SELECT rowid,started_at,0 FROM tool_runs
 WHERE thread_id=?1 AND message_id='' AND started_at>=substr(?4,1,19) AND rtrim(started_at,'Z')>=rtrim(?4,'Z') AND (?5='' OR rtrim(started_at,'Z')<rtrim(?5,'Z'))
)
SELECT id,session_id,thread_id,message_id,kind,tool,target,input_preview,output_preview,status,duration_ms,started_at,completed_at,
 COALESCE(progress_before,''),progress_before IS NULL,pictures,scope
 FROM tool_runs WHERE rowid IN (
 SELECT rid FROM candidates ORDER BY chosen DESC,rtrim(started,'Z') DESC,rid DESC LIMIT 200)
 ORDER BY rtrim(started_at,'Z'),rowid`, threadID, string(ids), target, since, until)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanToolRuns(rows)
}

// ShownToolRun is one step, unless the answer it belongs to is no longer shown, as in windowRuns.
func (s *Store) ShownToolRun(ctx context.Context, id string) (domain.ToolRun, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id,session_id,thread_id,message_id,kind,tool,target,input_preview,output_preview,status,duration_ms,started_at,completed_at,
 COALESCE(progress_before,''),progress_before IS NULL,pictures,scope
 FROM tool_runs r WHERE id=? AND (message_id='' OR EXISTS(SELECT 1 FROM messages m WHERE m.id=r.message_id AND m.thread_id=r.thread_id
 AND m.session_id=r.session_id AND m.sender_type='assistant' AND NOT m.recalled AND m.replaced_by=''))`, id)
	if err != nil {
		return domain.ToolRun{}, err
	}
	defer func() { _ = rows.Close() }()
	runs, err := scanToolRuns(rows)
	if err == nil && len(runs) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return domain.ToolRun{}, err
	}
	return runs[0], nil
}

// onlyLooks picks the steps that leave everything as it was, by the kind of tool
// the executor named. One that is not in here may have done anything.
const onlyLooks = `(kind='thinking' OR kind='file' AND tool IN ('Read','Glob','view_image')
 OR kind='search' AND tool IN ('Grep','WebSearch','WebFetch','web_search','grep_search','search_web'))`

// LastStep marks how far the record of a session's steps goes.
func (s *Store) LastStep(ctx context.Context, id domain.SessionID) (mark int64, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COALESCE(MAX(rowid),0) FROM tool_runs WHERE session_id=?`, id).Scan(&mark)
	return mark, err
}

// ActsAfter lists what a session did after a mark, except for what only looked.
func (s *Store) ActsAfter(ctx context.Context, id domain.SessionID, mark int64) ([]domain.ToolRun, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, session_id, thread_id, message_id, kind, tool, target,
		        input_preview, output_preview, status, duration_ms, started_at, completed_at,COALESCE(progress_before,''),progress_before IS NULL,pictures,scope
		 FROM tool_runs WHERE session_id=? AND rowid>? AND NOT `+onlyLooks+` ORDER BY rowid`, id, mark)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanToolRuns(rows)
}

func scanToolRuns(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}) ([]domain.ToolRun, error) {
	var out []domain.ToolRun
	for rows.Next() {
		var tr domain.ToolRun
		var sid, tid, mid, sAt, cAt, pictures, scope string
		if err := rows.Scan(
			&tr.ID, &sid, &tid, &mid, &tr.Kind, &tr.Tool, &tr.Target,
			&tr.InputPreview, &tr.OutputPreview, &tr.Status, &tr.DurationMS, &sAt, &cAt, &tr.ProgressBefore, &tr.LegacyProgress, &pictures, &scope,
		); err != nil {
			return nil, err
		}
		if scope != "" {
			_ = json.Unmarshal([]byte(scope), &tr.Scope)
		}
		if pictures != "" {
			_ = json.Unmarshal([]byte(pictures), &tr.Pictures)
		}
		tr.SessionID = domain.SessionID(sid)
		tr.ThreadID = domain.ThreadID(tid)
		tr.MessageID = domain.MessageID(mid)
		tr.StartedAt = parseTime(sAt)
		if cAt != "" {
			if t := parseTime(cAt); !t.IsZero() {
				tr.CompletedAt = &t
			}
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

// TryConsumeGrant atomically marks an approval_id consumed across restarts.
// Returns true iff this caller consumed the grant for the first time.
func (s *Store) TryConsumeGrant(ctx context.Context, approvalID domain.ApprovalID) (bool, error) {
	if approvalID == "" {
		return false, nil
	}
	res, err := s.writer.ExecContext(ctx,
		`INSERT OR IGNORE INTO consumed_grants(approval_id, consumed_at) VALUES(?, ?)`,
		string(approvalID), nowRFC3339(),
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// ListSessionsByStatus returns all sessions currently matching status.
func (s *Store) ListSessionsByStatus(ctx context.Context, status domain.SessionStatus) ([]domain.Session, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id FROM sessions WHERE status=? ORDER BY updated_at ASC`,
		string(status),
	)
	if err != nil {
		return nil, err
	}
	return loadByID(ctx, rows, s.GetSession)
}

// FinalizeRunningToolRuns transitions any still-running tool runs for sessionID
// to finalStatus with a computed duration_ms and completed_at timestamp.
func (s *Store) FinalizeRunningToolRuns(ctx context.Context, sessionID domain.SessionID, finalStatus string, completedAt time.Time) (int64, error) {
	return finalizeRunningToolRuns(ctx, s.reader, s.writer, sessionID, finalStatus, completedAt)
}

func finalizeRunningToolRuns(ctx context.Context, reader instructionReader, writer messageWriter, sessionID domain.SessionID, finalStatus string, completedAt time.Time) (int64, error) {
	if sessionID == "" {
		return 0, nil
	}
	if finalStatus == "" {
		finalStatus = "interrupted"
	}
	if completedAt.IsZero() {
		completedAt = time.Now().UTC()
	}
	rows, err := reader.QueryContext(ctx,
		`SELECT id, started_at, duration_ms, ?
		 FROM tool_runs
		 WHERE session_id = ? AND status IN ('running', 'pending', 'started')`,
		finalStatus, string(sessionID),
	)
	if err != nil {
		return 0, err
	}
	return finishToolRuns(ctx, writer, rows, completedAt, `UPDATE tool_runs SET status = ?, completed_at = ?, duration_ms = ? WHERE id = ? AND status IN ('running','pending','started')`)
}

// FinalizeOrphanedToolRuns cleans up tool runs left in running/pending/started
// whose parent session is already in a terminal or missing state.
func (s *Store) FinalizeOrphanedToolRuns(ctx context.Context, completedAt time.Time) (int64, error) {
	if completedAt.IsZero() {
		completedAt = time.Now().UTC()
	}
	rows, err := s.reader.QueryContext(ctx,
		`SELECT t.id, t.started_at, t.duration_ms, CASE WHEN s.status=? THEN 'ok' ELSE 'interrupted' END
		 FROM tool_runs t
		 LEFT JOIN sessions s ON s.id = t.session_id
		 WHERE t.status IN ('running', 'pending', 'started')
		   AND COALESCE(s.status, '') NOT IN ('starting', 'running', 'waiting_approval')`, domain.SessionCompleted,
	)
	if err != nil {
		return 0, err
	}
	return finishToolRuns(ctx, s.writer, rows, completedAt, `UPDATE tool_runs SET status = ?, completed_at = ?, duration_ms = ? WHERE id = ?`)
}

// Read and close the whole result before writing. Only the per-session update
// rechecks the running status, since it may race with a tool finishing.
func finishToolRuns(ctx context.Context, writer messageWriter, rows *sql.Rows, completedAt time.Time, update string) (int64, error) {
	type pending struct {
		id          string
		startedAt   string
		durationMS  int64
		finalStatus string
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.startedAt, &p.durationMS, &p.finalStatus); err != nil {
			_ = rows.Close()
			return 0, err
		}
		list = append(list, p)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(list) == 0 {
		return 0, nil
	}
	doneStr := completedAt.UTC().Format(time.RFC3339Nano)
	var updated int64
	for _, p := range list {
		dur := p.durationMS
		if dur <= 0 {
			if t := parseTime(p.startedAt); !t.IsZero() {
				if d := completedAt.Sub(t).Milliseconds(); d > 0 {
					dur = d
				}
			}
		}
		res, err := writer.ExecContext(ctx, update, p.finalStatus, doneStr, dur, p.id)
		if err != nil {
			return updated, err
		}
		if n, err := res.RowsAffected(); err == nil {
			updated += n
		}
	}
	return updated, nil
}
