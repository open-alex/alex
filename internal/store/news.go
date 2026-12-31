package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// NewsSender marks what Alex says in a conversation by itself, because the owner
// asked there to be told.
const NewsSender = "hub-news"

// CompactedSender marks the line where an executor summed up what was said before.
const CompactedSender = "hub-compacted"

// Compactions returns how often a session has done that.
func (s *Store) Compactions(ctx context.Context, id domain.SessionID) (n int, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT count(*) FROM messages WHERE thread_id=(SELECT thread_id FROM sessions WHERE id=?1) AND session_id=?1 AND sender_id=?2`, id, CompactedSender).Scan(&n)
	return n, err
}

// TellNews puts news into a conversation, once for each message ID, and marks the
// conversation as unread. With a notice, the payload of its row, it also gets in line
// for Feishu. f is the time that is used up for it, if any: whenever the Hub goes
// away, either both are on record or neither.
func (s *Store) TellNews(ctx context.Context, f *Firing, m domain.Message, notice string, completedRun bool) (fresh bool, err error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var known bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=?)`, m.ID).Scan(&known); err != nil || known {
		return false, err
	}
	if err = f.save(ctx, tx); err != nil {
		return false, err
	}
	m.SenderType, m.SenderID, m.Direction = "system", NewsSender, "internal"
	if err = tx.QueryRowContext(ctx, `SELECT chat_id FROM threads WHERE id=?`, m.ThreadID).Scan(&m.ChatID); err != nil {
		return false, err
	}
	if m, err = appendMessage(ctx, tx, m); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE threads SET unread=1, updated_at=? WHERE id=?`, dueTime(m.CreatedAt), m.ThreadID); err != nil {
		return false, err
	}
	// Reminders and failure notices keep only their existing notification.
	if completedRun {
		if err = recordScheduledReply(ctx, tx, m.ThreadID, m.ID); err != nil {
			return false, err
		}
	}
	if notice != "" {
		now := dueTime(m.CreatedAt)
		if _, err = tx.ExecContext(ctx, `INSERT INTO outbox(id,channel,chat_id,thread_id,idempotency_key,payload_json,status,retry_count,created_at,updated_at)
 VALUES(?,'feishu','','','notice-'||?,?,'pending',0,?,?) ON CONFLICT(idempotency_key) DO NOTHING`, domain.NewID("obx"), m.ID, notice, now, now); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// News is something Feishu has not got yet: what Alex said by itself, or an answer
// the owner wanted to hear of.
type News struct {
	ID     string // of its row, without the prefix
	Notice string // the payload of that row, which names the message to say
	Thread domain.ThreadID
	Title  string // of the conversation, for an answer
	Text   string
	At     time.Time
	Missed int // of the same schedule, since Feishu got something of it last
}

// UnsentNews lists it, the oldest first.
func (s *Store) UnsentNews(ctx context.Context) (out []News, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT substr(o.idempotency_key,8),o.payload_json,m.thread_id,CASE WHEN m.sender_id=? THEN '' ELSE t.title END,m.content,o.created_at,
 CASE WHEN json_extract(o.payload_json,'$.schedule')<>'' THEN (SELECT COUNT(*) FROM outbox p WHERE p.rowid<o.rowid AND p.rowid>
   COALESCE((SELECT q.rowid FROM outbox q WHERE q.rowid<o.rowid AND q.status='sent' AND json_extract(q.payload_json,'$.schedule')=json_extract(o.payload_json,'$.schedule') ORDER BY q.rowid DESC LIMIT 1),0)
   AND json_extract(p.payload_json,'$.schedule')=json_extract(o.payload_json,'$.schedule')) ELSE 0 END
 FROM outbox o JOIN messages m ON m.id=json_extract(o.payload_json,'$.say') AND m.recalled=0 JOIN threads t ON t.id=m.thread_id
 WHERE o.status='pending' AND o.idempotency_key GLOB 'notice-*' ORDER BY o.rowid`, NewsSender)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var n News
		var at string
		if err := rows.Scan(&n.ID, &n.Notice, &n.Thread, &n.Title, &n.Text, &at, &n.Missed); err != nil {
			return nil, err
		}
		n.At, n.Title = parseTime(at), publicMessageText(n.Title)
		out = append(out, n)
	}
	return out, rows.Err()
}

// NewsBefore is what Alex told the owner in a conversation between his last words
// there and these. The model has heard none of it.
func (s *Store) NewsBefore(ctx context.Context, tid domain.ThreadID, words domain.MessageID) (out []string, err error) {
	rows, err := s.reader.QueryContext(ctx, `WITH me AS (SELECT COALESCE((SELECT rowid FROM messages WHERE id=?2),(SELECT MAX(rowid)+1 FROM messages)) AS n)
 SELECT content FROM messages, me WHERE thread_id=?1 AND sender_type='system' AND sender_id=?3 AND rowid<me.n
 AND rowid>COALESCE((SELECT MAX(rowid) FROM messages WHERE thread_id=?1 AND sender_type='user' AND sender_id<>'handoff' AND rowid<me.n),0)
 ORDER BY rowid DESC LIMIT 5`, tid, words, NewsSender)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	slices.Reverse(out)
	return out, rows.Err()
}

// HeldUp is what the work in a conversation has been waiting for the owner to approve
// since then, if anything.
func (s *Store) HeldUp(ctx context.Context, tid domain.ThreadID, since time.Time) (id domain.ApprovalID, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COALESCE((SELECT id FROM approvals WHERE thread_id=? AND status='pending' AND julianday(created_at)<=julianday(?) ORDER BY rowid LIMIT 1),'')`, tid, dueTime(since)).Scan(&id)
	return id, err
}

// HeardOf tells which of these runs the owner need not hear of any more, because he
// has or, see KeepQuiet, because it was the same trouble again.
func (s *Store) HeardOf(ctx context.Context, runs []domain.MessageID) (map[domain.MessageID]bool, error) {
	raw, err := json.Marshal(runs)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT r.value FROM json_each(?) r WHERE EXISTS(SELECT 1 FROM messages WHERE id='news-'||r.value) OR EXISTS(SELECT 1 FROM system_state WHERE key='news-quiet:'||r.value)`, string(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MessageID]bool{}
	for rows.Next() {
		var id domain.MessageID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// KeepQuiet is for a run that failed like the one before it. It stays so when he
// changes the task, which makes the next failure worth telling again.
func (s *Store) KeepQuiet(ctx context.Context, run domain.MessageID) error {
	return s.SetSystemState(ctx, "news-quiet:"+string(run), "1")
}

// SetUnread says whether something in a conversation waits to be seen, and tells
// whether that is new.
func (s *Store) SetUnread(ctx context.Context, tid domain.ThreadID, unread bool) (bool, error) {
	res, err := s.writer.ExecContext(ctx, `UPDATE threads SET unread=?1 WHERE id=?2 AND unread<>?1`, unread, tid)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// UnreadThreads counts the conversations in which something waits to be seen.
func (s *Store) UnreadThreads(ctx context.Context) (n int, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM threads WHERE unread=1`).Scan(&n)
	return n, err
}

// OwnerWord tells through which entry the owner said a sentence, or nothing if
// nobody proved that it was him.
func (s *Store) OwnerWord(ctx context.Context, id domain.MessageID) (string, error) {
	entry, _, err := s.OwnerWordSource(ctx, id)
	return entry, err
}

// OwnerWordSource includes the original account, so a queued delivery
// cannot be addressed to an account bound after the owner spoke.
func (s *Store) OwnerWordSource(ctx context.Context, id domain.MessageID) (string, string, error) {
	entry, err := s.GetSystemState(ctx, ownerWordKey(id))
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	entry, account, _ := strings.Cut(entry, " ")
	return entry, account, err
}
