package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

func (s *Store) UpsertChat(ctx context.Context, c domain.Chat) (domain.Chat, error) {
	if c.ID == "" {
		c.ID = domain.ChatID(domain.NewID("cht"))
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO chats(id, channel, external_chat_id, agent_id, persona_id, active_thread_id, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(channel, external_chat_id) DO UPDATE SET agent_id=excluded.agent_id`,
		string(c.ID), c.Channel, c.ExternalChatID, string(c.AgentID), string(c.PersonaID), string(c.ActiveThreadID), c.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return c, err
	}
	var id, aid, pid, act, ts string
	err = s.reader.QueryRowContext(ctx,
		`SELECT id, agent_id, persona_id, active_thread_id, created_at FROM chats WHERE channel=? AND external_chat_id=?`,
		c.Channel, c.ExternalChatID,
	).Scan(&id, &aid, &pid, &act, &ts)
	if err != nil {
		return c, err
	}
	c.ID = domain.ChatID(id)
	c.AgentID = domain.AgentID(aid)
	c.PersonaID = domain.PersonaID(pid)
	c.ActiveThreadID = domain.ThreadID(act)
	c.CreatedAt = parseTime(ts)
	return c, nil
}

func (s *Store) CreateThread(ctx context.Context, th domain.Thread, from Origin) (domain.Thread, error) {
	err := s.inOneGo(ctx, func(tx *sql.Tx) (err error) {
		th, err = createThread(ctx, tx, th, from)
		return err
	})
	return th, err
}

func createThread(ctx context.Context, db topicWriter, th domain.Thread, from Origin) (domain.Thread, error) {
	if from.By == "" {
		return th, errNoOrigin
	}
	if th.ID == "" {
		th.ID = domain.ThreadID(domain.NewID("thr"))
	}
	now := time.Now().UTC()
	if th.CreatedAt.IsZero() {
		th.CreatedAt = now
	}
	if th.UpdatedAt.IsZero() {
		th.UpdatedAt = now
	}
	if th.Status == "" {
		th.Status = "open"
	}
	if th.SlotState == "" {
		th.SlotState = domain.SlotIdle
	}
	topic, by, err := home(ctx, db, th, from.From)
	if err != nil {
		return th, err
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO threads(id, chat_id, agent_id, persona_id, mission_id, target_node_id, workdir_id, title, status, slot_state, queue_rank, created_at, updated_at, begun_by, came_from, forked_at, topic_id, topic_by)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(th.ID), string(th.ChatID), string(th.AgentID), string(th.PersonaID), string(th.MissionID),
		string(th.TargetNodeID), string(th.WorkdirID), th.Title, th.Status, string(th.SlotState), th.QueueRank,
		th.CreatedAt.UTC().Format(time.RFC3339Nano), th.UpdatedAt.UTC().Format(time.RFC3339Nano), from.By, from.From, from.At, topic, by,
	)
	if err == nil && from.At != "" { // he had filed the one, so it goes for the other
		_, err = db.ExecContext(ctx, `UPDATE threads SET (project_id,project_by)=(SELECT project_id,project_by FROM threads WHERE id=?) WHERE id=?`, from.From, th.ID)
	}
	return th, err
}

// DropEmptyThread takes back a conversation in which nothing was ever said.
func (s *Store) DropEmptyThread(ctx context.Context, id domain.ThreadID) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM threads WHERE id=? AND NOT EXISTS(SELECT 1 FROM messages WHERE thread_id=threads.id)
		AND NOT EXISTS(SELECT 1 FROM sessions WHERE thread_id=threads.id)`, string(id))
	return err
}

// AnswersThread reuses the thread of that name its chat has, or creates th. One
// that has since run a task or joined a mission is left to that work.
func (s *Store) AnswersThread(ctx context.Context, th domain.Thread, from Origin) (domain.ThreadID, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var id string
	err = tx.QueryRowContext(ctx, `UPDATE threads SET updated_at=? WHERE id=(
		SELECT id FROM threads t WHERE chat_id=? AND mission_id='' AND title=?
		AND NOT EXISTS(SELECT 1 FROM sessions WHERE thread_id=t.id) ORDER BY rowid DESC LIMIT 1) RETURNING id`,
		th.UpdatedAt.UTC().Format(time.RFC3339Nano), th.ChatID, th.Title).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		th, err = createThread(ctx, tx, th, from)
		id = string(th.ID)
	}
	if err != nil {
		return "", err
	}
	return domain.ThreadID(id), tx.Commit()
}

const setThreadState = `UPDATE threads SET slot_state=?, status=COALESCE(NULLIF(?, ''), status), updated_at=?
		 WHERE id=(SELECT thread_id FROM sessions WHERE id=?4 AND (status<>'detached_external' OR ?2=status)) AND ?4=(SELECT id FROM sessions WHERE thread_id=threads.id` + lastBegun + `)`

// UpdateThreadState shows how a session stands on its conversation. Once that
// has gone on in a newer session, the older one has no say in it any more, and
// one that goes on in a terminal stays there.
func (s *Store) UpdateThreadState(ctx context.Context, id domain.SessionID, slotState domain.SlotState, status string) error {
	_, err := s.writer.ExecContext(ctx, setThreadState, string(slotState), status, nowRFC3339(), string(id))
	return err
}

// MoveTurn shows how a turn goes on, on its session and its conversation, if it
// still stands as one of from. Whoever looked before may be late: a turn that has
// ended meanwhile stays as it ended, and MoveTurn reports false.
func (s *Store) MoveTurn(ctx context.Context, id domain.SessionID, to domain.SessionStatus, slotState domain.SlotState, status string, from ...domain.SessionStatus) (bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	args := []any{string(to), nowRFC3339(), string(id)}
	for _, st := range from {
		args = append(args, string(st))
	}
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET status=?, updated_at=? WHERE id=? AND status IN (NULL`+strings.Repeat(",?", len(from))+`)`, args...)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, setThreadState, string(slotState), status, nowRFC3339(), string(id)); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// Interruption records what was still open when a device returned without a turn.
type Interruption struct {
	Session    domain.Session
	Thread     domain.Thread
	Delivery   Delivery
	Notice     string
	At         time.Time
	Left       bool
	Draft      Draft
	Unfinished domain.Message
}

// InterruptOrphan commits the notice together with the terminal state. A
// concurrent read must not see a finished session without the explanation,
// even if the tool history takes time to finish or a write fails.
func (s *Store) InterruptOrphan(ctx context.Context, stop Interruption) (bool, error) {
	sess, th, d := stop.Session, stop.Thread, stop.Delivery
	if th.ID != sess.ThreadID || stop.Notice == "" {
		return false, errors.New("invalid interruption notice")
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	// Only replace the exact draft read before opening this transaction.
	// A late tool event may have consumed it in the meantime.
	var current string
	var revision int
	err = tx.QueryRowContext(ctx, `SELECT id,revision FROM drafts WHERE thread_id=? AND session_id=? ORDER BY revision DESC LIMIT 1`, th.ID, sess.ID).Scan(&current, &revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if current != stop.Draft.ID || revision != stop.Draft.Revision {
		return false, nil
	}
	if current != "" {
		if m := stop.Unfinished; m.ID != "" {
			if m.ThreadID != th.ID || m.SessionID != sess.ID || !m.Unfinished {
				return false, errors.New("draft does not match interrupted turn")
			}
			if _, err = appendMessage(ctx, tx, m); err != nil {
				return false, err
			}
			if err = attachToolRuns(ctx, tx, sess.ID, m.ID); err != nil {
				return false, err
			}
		}
		if err = dropDraft(ctx, tx, th.ID, stop.Draft); err != nil {
			return false, err
		}
	}
	if _, err = finalizeRunningToolRuns(ctx, tx, tx, sess.ID, "interrupted", stop.At); err != nil {
		return false, err
	}
	if _, err = appendMessage(ctx, tx, domain.Message{
		ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID,
		SenderType: "system", SenderID: "hub-interrupted", Direction: "internal", Content: stop.Notice,
	}); err != nil {
		return false, err
	}
	// SQLite triggers see each statement, even inside a transaction. The
	// draft must already be a message when they observe the final status.
	// Losing the conditional update rolls back all the prepared writes.
	// A terminal report can be saved before its instruction. Repair that
	// gap only for the precise delivery that is still open. Never settle a
	// newer command in the same native session, or take it from a terminal.
	id := d.Item.ID
	result, err := tx.ExecContext(ctx, `UPDATE sessions SET status=?1, updated_at=?2
 WHERE id=?3 AND thread_id=?4 AND node_id=?5 AND status NOT IN ('detached_external','outcome_unknown')
 AND (status IN ('starting','running','waiting_approval') OR EXISTS (
    SELECT 1 FROM instructions WHERE id=?6 AND session_id=?3 AND status='in_flight' AND delivery IN ('sent','queued')))
 AND (?6='' OR NOT EXISTS (
    SELECT 1 FROM instructions WHERE session_id=?3 AND id<>?6 AND status='in_flight' AND delivery IN ('sent','queued')))`,
		domain.SessionOutcomeUnknown, nowRFC3339(), sess.ID, th.ID, sess.NodeID, id)
	if err != nil {
		return false, err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, setThreadState, domain.SlotReleased, domain.SessionOutcomeUnknown, nowRFC3339(), sess.ID); err != nil {
		return false, err
	}
	if id != "" {
		// A failed checkpoint continuation may already have replaced the
		// original command and settled its own delivery.
		if d.Source == "mission" {
			var open bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instructions WHERE id=? AND session_id=? AND status='in_flight')`, id, sess.ID).Scan(&open); err != nil {
				return false, err
			}
			if open {
				if err := editRunTx(ctx, tx, d.Item.MissionID, id, markUnknown); err != nil {
					return false, err
				}
			}
		}
		state := "needs_review"
		if stop.Left {
			state = "left"
		}
		if err := settleTurnTx(ctx, tx, id, sess.ID, state, false); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) SetThreadPersona(ctx context.Context, id domain.ThreadID, persona domain.PersonaID) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE threads SET persona_id=? WHERE id=?`, persona, id)
	return err
}

func (s *Store) GetThread(ctx context.Context, id domain.ThreadID) (domain.Thread, error) {
	return readThread(ctx, s.reader, id)
}

func readThread(ctx context.Context, db reviewReader, id domain.ThreadID) (domain.Thread, error) {
	var th domain.Thread
	var tid, cid, aid, pid, mid, nid, wid, ss, cAt, uAt string
	err := db.QueryRowContext(ctx,
		`SELECT id, chat_id, agent_id, persona_id, mission_id, target_node_id, workdir_id, title, status, slot_state, queue_rank, created_at, updated_at, unread
		 FROM threads WHERE id=?`, string(id),
	).Scan(&tid, &cid, &aid, &pid, &mid, &nid, &wid, &th.Title, &th.Status, &ss, &th.QueueRank, &cAt, &uAt, &th.Unread)
	if err != nil {
		return th, err
	}
	th.Title = publicMessageText(th.Title)
	th.ID = domain.ThreadID(tid)
	th.ChatID = domain.ChatID(cid)
	th.AgentID = domain.AgentID(aid)
	th.PersonaID = domain.PersonaID(pid)
	th.MissionID = domain.MissionID(mid)
	th.TargetNodeID = domain.NodeID(nid)
	th.WorkdirID = domain.WorkdirID(wid)
	th.SlotState = domain.SlotState(ss)
	th.CreatedAt = parseTime(cAt)
	th.UpdatedAt = parseTime(uAt)
	return th, nil
}

const threadColumns = `id, chat_id, agent_id, persona_id, mission_id, target_node_id, workdir_id, title, status, slot_state, queue_rank, created_at, updated_at, unread`

// ofAGroup says of a conversation what domain.InGroup says of its chat.
const ofAGroup = `chat_id IN (SELECT id FROM chats WHERE external_chat_id GLOB 'ext:*' AND external_chat_id NOT GLOB 'ext:dm:*'
	OR trust_domain GLOB 'ext:*' AND trust_domain NOT GLOB 'ext:dm:*')`

// ListThreads returns the latest conversations. Those of groups go on in their
// groups alone, and there may be so many that none of the others would be left.
func (s *Store) ListThreads(ctx context.Context, limit int) ([]domain.Thread, error) {
	if limit <= 0 {
		limit = 50
	}
	return s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads WHERE NOT `+ofAGroup+` ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC LIMIT ?`, limit)
}

// ListPageThreads returns what the owner began outside Feishu, latest first.
// Nobody goes on talking to a step of a goal or to a scheduled task.
func (s *Store) ListPageThreads(ctx context.Context, limit int) ([]domain.Thread, error) {
	return s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads
		WHERE mission_id='' AND chat_id IN (SELECT id FROM chats WHERE channel NOT IN ('feishu','trigger','mission') AND trust_domain NOT LIKE 'ext:%')
		AND id IN (SELECT thread_id FROM sessions)
		ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC LIMIT ?`, limit)
}

// LastSpokenTo picks the conversation the owner said something in last.
func (s *Store) LastSpokenTo(ctx context.Context, threads []domain.ThreadID) (id domain.ThreadID, err error) {
	raw, err := json.Marshal(threads)
	if err != nil {
		return "", err
	}
	err = s.reader.QueryRowContext(ctx, `SELECT id FROM threads WHERE id IN (SELECT value FROM json_each(?))
		ORDER BY (SELECT max(m.rowid) FROM messages m WHERE m.thread_id=threads.id AND m.sender_id IN ('web','feishu','cli')) DESC, rtrim(updated_at,'Z') DESC, rowid DESC LIMIT 1`, string(raw)).Scan(&id)
	return id, err
}

// ListFeishuThreads uses the original reply destinations, including records from
// before this release. Filter before limiting: unrelated CLI turns must not evict
// a warm DM. Don't resume a legacy thread shared between different audiences.
func (s *Store) ListFeishuThreads(ctx context.Context, chatID, chatType, topicID, ownerScope string, limit int) ([]domain.Thread, error) {
	return s.ListFeishuBotThreads(ctx, chatID, chatType, topicID, ownerScope, "", limit)
}
func (s *Store) ListFeishuBotThreads(ctx context.Context, chatID, chatType, topicID, ownerScope, botScope string, limit int) ([]domain.Thread, error) {
	if chatID == "" || chatType == "" {
		return nil, nil
	}
	return s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads
	WHERE (?4<>'' OR chat_id IN (SELECT id FROM chats WHERE channel='feishu')) AND id IN (
		SELECT thread_id FROM outbox
		WHERE channel='feishu' AND thread_id <> ''
		GROUP BY thread_id
		HAVING MIN(CASE WHEN json_valid(payload_json) THEN
			CASE WHEN json_extract(payload_json,'$.chat_id')=?1
			 AND json_extract(payload_json,'$.chat_type')=?2
			 AND COALESCE(json_extract(payload_json,'$.feishu_thread_id'),'')=?3
			 AND COALESCE(json_extract(payload_json,'$.owner_scope'),'') IN ('',?4) AND COALESCE(json_extract(payload_json,'$.bot_scope'),'')=?5
			 THEN 1 ELSE 0 END
			ELSE 0 END)=1
	) ORDER BY rtrim(updated_at,'Z') DESC, rowid DESC LIMIT ?6`, chatID, chatType, topicID, ownerScope, botScope, limit)
}

func (s *Store) queryThreads(ctx context.Context, query string, args ...any) ([]domain.Thread, error) {
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Thread
	for rows.Next() {
		var th domain.Thread
		var tid, cid, aid, pid, mid, nid, wid, ss, cAt, uAt string
		if err := rows.Scan(&tid, &cid, &aid, &pid, &mid, &nid, &wid, &th.Title, &th.Status, &ss, &th.QueueRank, &cAt, &uAt, &th.Unread); err != nil {
			return nil, err
		}
		th.Title = publicMessageText(th.Title)
		th.ID = domain.ThreadID(tid)
		th.ChatID = domain.ChatID(cid)
		th.AgentID = domain.AgentID(aid)
		th.PersonaID = domain.PersonaID(pid)
		th.MissionID = domain.MissionID(mid)
		th.TargetNodeID = domain.NodeID(nid)
		th.WorkdirID = domain.WorkdirID(wid)
		th.SlotState = domain.SlotState(ss)
		th.CreatedAt = parseTime(cAt)
		th.UpdatedAt = parseTime(uAt)
		out = append(out, th)
	}
	return out, rows.Err()
}

// All stored times are UTC. Drop the trailing Z for ordering only: with
// RFC3339Nano's variable precision, .12Z otherwise sorts after .123Z.
// Preserve the exact nanoseconds and break ties by insertion order. A session
// that was taken up again counts from then on, see TakeUp.
const lastBegun = ` ORDER BY MAX(rtrim(created_at,'Z'),COALESCE((SELECT value FROM system_state WHERE key='taken-up:'||sessions.id),'')) DESC, rowid DESC LIMIT 1`

// GetLatestSessionByThread returns the session a conversation goes on in, which
// is the one begun or taken up last. An older one may still report from a device
// that was away, so when it was last updated says nothing.
func (s *Store) GetLatestSessionByThread(ctx context.Context, threadID domain.ThreadID) (domain.Session, error) {
	return latestSession(ctx, s.reader, threadID)
}

func latestSession(ctx context.Context, db reviewReader, threadID domain.ThreadID) (domain.Session, error) {
	var id string
	err := db.QueryRowContext(ctx,
		`SELECT id FROM sessions WHERE thread_id=?`+lastBegun,
		string(threadID),
	).Scan(&id)
	if err != nil {
		return domain.Session{}, err
	}
	return readSession(ctx, db, domain.SessionID(id))
}

// LastSaidSession is the last session of a conversation that the owner had a say in.
// One in which Alex only read something by itself does not count.
func (s *Store) LastSaidSession(ctx context.Context, threadID domain.ThreadID) (domain.Session, error) {
	var id domain.SessionID
	err := s.reader.QueryRowContext(ctx, `SELECT id FROM sessions WHERE thread_id=? AND NOT (permission_mode='plan' AND coalesce((
 SELECT min(i.source='mission' AND coalesce(json_extract(i.item,'$.owner_entry'),'')='') FROM instructions i WHERE i.session_id=sessions.id),0))`+lastBegun, threadID).Scan(&id)
	if err != nil {
		return domain.Session{}, err
	}
	return s.GetSession(ctx, id)
}

// ThreadsWithCopies are the conversations that still have a directory of their own, the
// one he used last first. What he has put away stays away.
func (s *Store) ThreadsWithCopies(ctx context.Context) (out []domain.Thread, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id,title,updated_at FROM threads t WHERE archived_at='' AND EXISTS(SELECT 1 FROM sessions WHERE thread_id=t.id AND worktree_path<>'')
 ORDER BY rtrim(updated_at,'Z') DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var th domain.Thread
		var at string
		if err = rows.Scan(&th.ID, &th.Title, &at); err != nil {
			return nil, err
		}
		th.UpdatedAt, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, th)
	}
	return out, rows.Err()
}

// CopiesOfThread returns, for each directory of its own that a conversation still
// has, the last session that worked there, the latest one first.
func (s *Store) CopiesOfThread(ctx context.Context, threadID domain.ThreadID) (out []domain.Session, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id FROM sessions WHERE thread_id=? AND worktree_path<>'' ORDER BY rtrim(created_at,'Z') DESC, rowid DESC`, string(threadID))
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() && err == nil {
		var id string
		err = rows.Scan(&id)
		ids = append(ids, id)
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	seen := map[[2]string]bool{}
	for _, id := range ids {
		sess, err := s.GetSession(ctx, domain.SessionID(id))
		if err != nil {
			return nil, err
		}
		if where := [2]string{string(sess.NodeID), sess.WorktreePath}; !seen[where] {
			seen[where] = true
			out = append(out, sess)
		}
	}
	return out, nil
}

func (s *Store) CreateSession(ctx context.Context, sess domain.Session) (domain.Session, error) {
	if sess.ID == "" {
		sess.ID = domain.SessionID(domain.NewID("ses"))
	}
	now := time.Now().UTC()
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = now
	}
	if sess.UpdatedAt.IsZero() {
		sess.UpdatedAt = now
	}
	if sess.Status == "" {
		sess.Status = domain.SessionStarting
	}
	scopesBytes, _ := json.Marshal(sess.ScopeRoots)
	ledgerBytes, _ := json.Marshal(sess.Ledger)
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO sessions(id, thread_id, node_id, harness, model, effort, tier, handoff_from_session_id, permission_mode, cwd, worktree_path, scope_roots_json, status, cli_session_ref, cli_resume_cmd, prefix_hash, tools_hash, ledger_json, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(sess.ID), string(sess.ThreadID), string(sess.NodeID), string(sess.Harness), sess.Model, sess.Effort,
		sess.Tier, string(sess.HandoffFromSessionID),
		string(sess.PermissionMode), sess.CWD, sess.WorktreePath, string(scopesBytes), string(sess.Status),
		sess.CLISessionRef, sess.CLIResumeCmd, sess.PrefixHash, sess.ToolsHash, string(ledgerBytes),
		sess.CreatedAt.UTC().Format(time.RFC3339Nano), sess.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	return sess, err
}

// SessionOpened keeps where a device runs a session. The report may come after the
// turn has asked for something, or has ended: then it still stands like that.
func (s *Store) SessionOpened(ctx context.Context, id domain.SessionID, cliRef, resumeCmd, worktreePath string) error {
	_, err := s.writer.ExecContext(ctx,
		`UPDATE sessions SET
			status = CASE WHEN status IN (?, ?) THEN ? ELSE status END,
			cli_session_ref = COALESCE(NULLIF(?, ''), cli_session_ref),
			cli_resume_cmd = COALESCE(NULLIF(?, ''), cli_resume_cmd),
			worktree_path = COALESCE(NULLIF(?, ''), worktree_path),
			updated_at = ?
		 WHERE id = ?`,
		string(domain.SessionStarting), string(domain.SessionOutcomeUnknown), string(domain.SessionRunning),
		cliRef, resumeCmd, worktreePath, nowRFC3339(), string(id),
	)
	return err
}

// SetPermission is for a session whose next turn may do something else.
func (s *Store) SetPermission(ctx context.Context, id domain.SessionID, mode domain.PermissionMode) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE sessions SET permission_mode=? WHERE id=?`, string(mode), string(id))
	return err
}

func (s *Store) UpdateSessionStatusOnly(ctx context.Context, id domain.SessionID, status domain.SessionStatus) error {
	_, err := s.writer.ExecContext(ctx,
		`UPDATE sessions SET status=?, updated_at=? WHERE id=?`,
		string(status), nowRFC3339(), string(id),
	)
	return err
}

// UpdateSessionStatus notes how a turn begins or ends. One that goes on is moved
// with MoveTurn, which leaves an ended turn alone. The owner may have gone on in a
// terminal in the meantime, and no report of the turn takes that back.
func (s *Store) UpdateSessionStatus(ctx context.Context, id domain.SessionID, status domain.SessionStatus, cliRef, resumeCmd, worktreePath string) error {
	_, err := s.writer.ExecContext(ctx,
		`UPDATE sessions SET
			status = CASE status WHEN 'detached_external' THEN status ELSE ? END,
			cli_session_ref = COALESCE(NULLIF(?, ''), cli_session_ref),
			cli_resume_cmd = COALESCE(NULLIF(?, ''), cli_resume_cmd),
			worktree_path = COALESCE(NULLIF(?, ''), worktree_path),
			updated_at = ?
		 WHERE id = ?`,
		string(status), cliRef, resumeCmd, worktreePath, nowRFC3339(), string(id),
	)
	return err
}

// ForgetWorktree is for a directory of a conversation's own that is not there any
// more. Several of its sessions may have worked in it.
func (s *Store) ForgetWorktree(ctx context.Context, sess domain.Session) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE sessions SET worktree_path='' WHERE thread_id=? AND node_id=? AND worktree_path=?`,
		string(sess.ThreadID), string(sess.NodeID), sess.WorktreePath)
	return err
}

func (s *Store) GetSession(ctx context.Context, id domain.SessionID) (domain.Session, error) {
	return readSession(ctx, s.reader, id)
}

func readSession(ctx context.Context, db reviewReader, id domain.SessionID) (domain.Session, error) {
	var sess domain.Session
	var sid, tid, nid, hk, hf, pm, scopesJSON, st, ledgerJSON, cAt, uAt string
	err := db.QueryRowContext(ctx,
		`SELECT id, thread_id, node_id, harness, model, effort, tier, handoff_from_session_id, permission_mode, cwd, worktree_path, scope_roots_json, status, cli_session_ref, cli_resume_cmd, prefix_hash, tools_hash, ledger_json, created_at, updated_at
		 FROM sessions WHERE id=?`, string(id),
	).Scan(&sid, &tid, &nid, &hk, &sess.Model, &sess.Effort, &sess.Tier, &hf, &pm, &sess.CWD, &sess.WorktreePath,
		&scopesJSON, &st, &sess.CLISessionRef, &sess.CLIResumeCmd, &sess.PrefixHash, &sess.ToolsHash, &ledgerJSON, &cAt, &uAt)
	if err != nil {
		return sess, err
	}
	sess.ID = domain.SessionID(sid)
	sess.ThreadID = domain.ThreadID(tid)
	sess.NodeID = domain.NodeID(nid)
	sess.Harness = domain.HarnessKind(hk)
	sess.HandoffFromSessionID = domain.SessionID(hf)
	sess.PermissionMode = domain.NormalizePermissionMode(domain.PermissionMode(pm))
	sess.Status = domain.SessionStatus(st)
	_ = json.Unmarshal([]byte(scopesJSON), &sess.ScopeRoots)
	_ = json.Unmarshal([]byte(ledgerJSON), &sess.Ledger)
	sess.Ledger.ActiveTask = publicMessageText(sess.Ledger.ActiveTask)
	sess.Ledger.Objective = publicMessageText(sess.Ledger.Objective)
	sess.CreatedAt = parseTime(cAt)
	sess.UpdatedAt = parseTime(uAt)
	return sess, nil
}

func (s *Store) ListSessionsByNode(ctx context.Context, nodeID domain.NodeID, limit int) ([]domain.Session, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, thread_id, node_id, harness, model, effort, tier, handoff_from_session_id, permission_mode, cwd, worktree_path, scope_roots_json, status, cli_session_ref, cli_resume_cmd, prefix_hash, tools_hash, ledger_json, created_at, updated_at
		 FROM sessions WHERE node_id=? ORDER BY rtrim(created_at,'Z') DESC, rowid DESC LIMIT ?`, string(nodeID), limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]domain.Session, 0)
	for rows.Next() {
		var sess domain.Session
		var sid, tid, nid, hk, hf, pm, scopesJSON, st, ledgerJSON, cAt, uAt string
		if err := rows.Scan(&sid, &tid, &nid, &hk, &sess.Model, &sess.Effort, &sess.Tier, &hf, &pm, &sess.CWD, &sess.WorktreePath,
			&scopesJSON, &st, &sess.CLISessionRef, &sess.CLIResumeCmd, &sess.PrefixHash, &sess.ToolsHash, &ledgerJSON, &cAt, &uAt); err != nil {
			return nil, err
		}
		sess.ID = domain.SessionID(sid)
		sess.ThreadID = domain.ThreadID(tid)
		sess.NodeID = domain.NodeID(nid)
		sess.Harness = domain.HarnessKind(hk)
		sess.HandoffFromSessionID = domain.SessionID(hf)
		sess.PermissionMode = domain.NormalizePermissionMode(domain.PermissionMode(pm))
		sess.Status = domain.SessionStatus(st)
		_ = json.Unmarshal([]byte(scopesJSON), &sess.ScopeRoots)
		_ = json.Unmarshal([]byte(ledgerJSON), &sess.Ledger)
		sess.Ledger.ActiveTask = publicMessageText(sess.Ledger.ActiveTask)
		sess.Ledger.Objective = publicMessageText(sess.Ledger.Objective)
		sess.CreatedAt = parseTime(cAt)
		sess.UpdatedAt = parseTime(uAt)
		out = append(out, sess)
	}
	return out, rows.Err()
}

type messageWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s *Store) AppendMessage(ctx context.Context, m domain.Message) (domain.Message, error) {
	return appendMessage(ctx, s.writer, m)
}

// DropMessage takes back a line of Alex's own that does not hold any more.
func (s *Store) DropMessage(ctx context.Context, id domain.MessageID) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM messages WHERE id=? AND sender_type='system'`, id)
	return err
}

// AppendReceipt keeps a sentence together with what Alex answered by itself.
func (s *Store) AppendReceipt(ctx context.Context, question domain.Message, answer string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	question.SenderType, question.Direction = "user", "inbound"
	for _, m := range []domain.Message{
		question,
		{ThreadID: question.ThreadID, ChatID: question.ChatID, SenderID: "Alex", SenderType: "assistant", Direction: "outbound", Content: answer},
	} {
		if _, err = appendMessage(ctx, tx, m); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func coverageKey(id domain.ThreadID) string { return "owner_coverage:" + string(id) }
func (s *Store) Coverage(ctx context.Context, id domain.ThreadID) (string, error) {
	return s.GetSystemState(ctx, coverageKey(id))
}

func appendMessage(ctx context.Context, db messageWriter, m domain.Message) (domain.Message, error) {
	return appendMessageWithClass(ctx, db, m, "", FailureCommand{})
}

func appendMessageWithClass(ctx context.Context, db messageWriter, m domain.Message, class domain.ErrorClass, command FailureCommand) (domain.Message, error) {
	if m.ID == "" {
		m.ID = domain.MessageID(domain.NewID("msg"))
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	if m.TokenEstimate == 0 {
		m.TokenEstimate = domain.EstimateTokens(m.Content)
	}
	trInt, recInt := 0, 0
	if m.Truncated {
		trInt = 1
	}
	if m.Recalled {
		recInt = 1
	}
	attBytes := []byte("[]")
	if len(m.Attachments) > 0 {
		if b, err := json.Marshal(m.Attachments); err == nil {
			attBytes = b
		}
	}
	var compacted *string
	if m.Compaction != nil {
		raw, err := json.Marshal(m.Compaction)
		if err != nil {
			return m, err
		}
		compacted = new(string(raw))
		m.HasCompaction = true
	}
	_, err := db.ExecContext(ctx,
		`INSERT INTO messages(id, chat_id, thread_id, session_id, sender_type, sender_id, direction, content, attachments_json, external_msg_id, recalled, truncated, transcript_ref, token_estimate, created_at, unfinished, error_class, error_instruction, error_command, compaction, received_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CASE WHEN ?5='user' THEN (
 SELECT json_extract(item,'$.enqueued_at') FROM instructions WHERE source='followup' AND json_extract(item,'$.message')=?1
 AND json_extract(item,'$.thread_id')=?3 ORDER BY rowid LIMIT 1) END)`,
		string(m.ID), string(m.ChatID), string(m.ThreadID), string(m.SessionID),
		m.SenderType, m.SenderID, m.Direction, m.Content, string(attBytes), m.ExternalMsgID, recInt, trInt, m.TranscriptRef, m.TokenEstimate,
		m.CreatedAt.UTC().Format(time.RFC3339Nano), m.Unfinished, class, command.Instruction, command.Wire, compacted,
	)
	return m, err
}

// Never render connector-only model context as conversation content.
func publicMessageText(s string) string {
	if strings.Contains(s, "<external_data nonce=") {
		return say.T("[外部上下文已隐藏]")
	}
	return s
}
func (s *Store) GetMessageByExternalID(ctx context.Context, externalMsgID string) (domain.Message, error) {
	var m domain.Message
	var mid, cid, tid, sid, attJSON, cAt string
	var trInt, recInt int
	err := s.reader.QueryRowContext(ctx,
		`SELECT id, chat_id, thread_id, session_id, sender_type, sender_id, direction, content, COALESCE(attachments_json, '[]'), external_msg_id, recalled, truncated, transcript_ref, token_estimate, created_at
		 FROM messages WHERE external_msg_id=? LIMIT 1`,
		externalMsgID,
	).Scan(&mid, &cid, &tid, &sid, &m.SenderType, &m.SenderID, &m.Direction, &m.Content, &attJSON, &m.ExternalMsgID, &recInt, &trInt, &m.TranscriptRef, &m.TokenEstimate, &cAt)
	if err != nil {
		return m, err
	}
	m.ID = domain.MessageID(mid)
	m.ChatID = domain.ChatID(cid)
	m.ThreadID = domain.ThreadID(tid)
	m.SessionID = domain.SessionID(sid)
	if attJSON != "" && attJSON != "[]" {
		_ = json.Unmarshal([]byte(attJSON), &m.Attachments)
	}
	m.Recalled = recInt != 0
	m.Truncated = trInt != 0
	if m.Recalled {
		m.Content = ""
	}
	m.CreatedAt = parseTime(cAt)
	if m.SenderType == "user" && (m.SenderID == "feishu" || m.SenderID == "handoff") {
		m.Content = publicMessageText(m.Content)
	}
	return m, nil
}

// RestoreMessage puts back the text of a message that had lost its middle. Without
// one there is nothing left to look into.
func (s *Store) RestoreMessage(ctx context.Context, id domain.MessageID, text string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE messages SET content=coalesce(nullif(?1,''),content),truncated=(?1=''),transcript_ref='' WHERE id=?2 AND recalled=0`, text, id)
	return err
}

// RecallMessageByExternalID hides recalled message content in DB & Web ADE and removes it from FTS5.
func (s *Store) RecallMessageByExternalID(ctx context.Context, externalMsgID string) (domain.Message, error) {
	m, err := s.GetMessageByExternalID(ctx, externalMsgID)
	if err != nil {
		return m, err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return m, err
	}
	defer func() { _ = tx.Rollback() }()
	// When another executor went on with it, that one's copy goes as well. It may
	// repeat several sentences, and nothing but the search reads it.
	const its = `(SELECT o.id FROM messages m JOIN messages o ON o.thread_id=m.thread_id AND (o.id=m.id OR o.sender_type='user' AND o.sender_id='handoff' AND m.content<>'' AND instr(o.content,m.content)>0) WHERE m.id=?)`
	if _, err := tx.ExecContext(ctx, `DELETE FROM messages_fts WHERE message_id IN `+its, string(m.ID)); err != nil {
		return m, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET recalled=1, content='' WHERE id IN `+its, string(m.ID)); err != nil {
		return m, err
	}
	if err := tx.Commit(); err != nil {
		return m, err
	}
	m.Recalled = true
	m.Content = ""
	return m, nil
}

func (s *Store) ListMessages(ctx context.Context, threadID domain.ThreadID, limit int) ([]domain.Message, error) {
	msgs, _, _, err := s.MessageWindow(ctx, threadID, limit, "")
	return msgs, err
}

// MessageWindow keeps long conversations bounded: the messages nearest to target, or the latest ones without it.
// older and newer report messages left out on either side. Until 2026-12-23 a
// change of executor put the owner's sentence down a second time.
func (s *Store) MessageWindow(ctx context.Context, threadID domain.ThreadID, limit int, target string) (out []domain.Message, older, newer bool, err error) {
	return messageWindow(ctx, s.reader, threadID, limit, target, false)
}

func messageWindow(ctx context.Context, db instructionReader, threadID domain.ThreadID, limit int, target string, display bool) (out []domain.Message, older, newer bool, err error) {
	if limit <= 0 {
		limit = 100
	}
	at, position := "created_at", "rowid"
	if display {
		at, position = shownAt, shownKey+",rowid"
	}
	rows, err := db.QueryContext(ctx,
		`WITH t AS (SELECT rowid AS rid,row_number() OVER (ORDER BY `+position+`) AS n,count(*) OVER () AS total FROM messages WHERE thread_id=? AND replaced_by='' AND NOT (sender_type='user' AND sender_id='handoff')),
 w AS (SELECT * FROM t ORDER BY abs(n-COALESCE((SELECT n FROM t WHERE rid=(SELECT rowid FROM messages WHERE id=?)),total)) LIMIT ?)
 SELECT id,chat_id,thread_id,session_id,sender_type,sender_id,direction,content,COALESCE(attachments_json,'[]'),external_msg_id,recalled,truncated,transcript_ref,token_estimate,`+at+`,unfinished,compaction IS NOT NULL,
  (SELECT min(n)>1 FROM w),(SELECT max(n)<total FROM w)
  FROM messages WHERE rowid IN (SELECT rid FROM w)
  ORDER BY rtrim(`+at+`,'Z'),rowid`, threadID, target, limit)
	if err != nil {
		return nil, false, false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var m domain.Message
		var mid, cid, tid, sid, attJSON, cAt string
		var trInt, recInt int
		if err := rows.Scan(&mid, &cid, &tid, &sid, &m.SenderType, &m.SenderID, &m.Direction, &m.Content, &attJSON, &m.ExternalMsgID, &recInt, &trInt, &m.TranscriptRef, &m.TokenEstimate, &cAt, &m.Unfinished, &m.HasCompaction, &older, &newer); err != nil {
			return nil, false, false, err
		}
		m.ID = domain.MessageID(mid)
		m.ChatID = domain.ChatID(cid)
		m.ThreadID = domain.ThreadID(tid)
		m.SessionID = domain.SessionID(sid)
		if attJSON != "" && attJSON != "[]" {
			_ = json.Unmarshal([]byte(attJSON), &m.Attachments)
		}
		m.Recalled = recInt != 0
		m.Truncated = trInt != 0
		if m.Recalled {
			m.Content = ""
		}
		m.CreatedAt = parseTime(cAt)
		if m.SenderType == "user" && (m.SenderID == "feishu" || m.SenderID == "handoff") {
			m.Content = publicMessageText(m.Content)
		}
		out = append(out, m)
	}
	return out, older, newer, rows.Err()
}

// LinkMissionThread changes organization only. Never take a thread from an open
// mission or update its recency (Feishu uses that to select a warm thread).
func (s *Store) LinkMissionThread(ctx context.Context, mid domain.MissionID, tid domain.ThreadID) (ok bool, err error) {
	err = s.inOneGo(ctx, func(tx *sql.Tx) error {
		ok, err = linkMissionThread(ctx, tx, mid, tid)
		return err
	})
	return ok, err
}
func linkMissionThread(ctx context.Context, db topicWriter, mid domain.MissionID, tid domain.ThreadID) (bool, error) {
	was, err := goalOf(ctx, db, tid)
	if err != nil {
		return false, err
	}
	r, err := db.ExecContext(ctx, `UPDATE threads SET mission_id=?
 WHERE id=? AND (mission_id=? OR (slot_state IN ('idle','released') AND (mission_id='' OR EXISTS(SELECT 1 FROM missions WHERE id=threads.mission_id AND status IN ('archived','completed')))))
 AND EXISTS(SELECT 1 FROM missions WHERE id=? AND agent_id=threads.agent_id AND status NOT IN ('archived','completed'))
 AND EXISTS(SELECT 1 FROM chats WHERE id=threads.chat_id AND trust_domain='owner')`, mid, tid, mid, mid)
	if err != nil {
		return false, err
	}
	if n, err := r.RowsAffected(); n != 1 {
		return false, err
	}
	return true, joinGoal(ctx, db, was, mid, tid)
}

// ListMissionThreads includes the conversations that went on to something else
// after the mission was closed.
func (s *Store) ListMissionThreads(ctx context.Context, mid domain.MissionID) ([]domain.Thread, error) {
	return s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads WHERE mission_id=?1
		OR id IN (SELECT json_extract(item,'$.thread_id') FROM instructions WHERE mission_id=?1) ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC`, mid)
}
