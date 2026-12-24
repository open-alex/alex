package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// NewsSender marks what Alex says in a conversation by itself, because the owner
// asked there to be told.
const NewsSender = "hub-news"

// TellNews puts news into a conversation, once for each message ID, and marks the
// conversation as unread. With a notice, the payload of its row, it also gets in line
// for Feishu. f is the time that is used up for it, if any: whenever the Hub goes
// away, either both are on record or neither.
func (s *Store) TellNews(ctx context.Context, f *Firing, m domain.Message, notice string) (fresh bool, err error) {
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

// ToldOfAny tells whether the owner was told what came of one of these runs.
func (s *Store) ToldOfAny(ctx context.Context, runs []domain.MessageID) (told bool, err error) {
	raw, err := json.Marshal(runs)
	if err != nil {
		return false, err
	}
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM json_each(?) r JOIN messages m ON m.id='news-'||r.value)`, string(raw)).Scan(&told)
	return told, err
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
	entry, err := s.GetSystemState(ctx, ownerWordKey(id))
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return entry, err
}

// Awaited is a conversation whose work the owner wanted to hear of once it is over.
type Awaited struct {
	Message domain.MessageID // his words
	Thread  domain.ThreadID
	Mission domain.MissionID
	Reply   domain.MessageID // the last one
	Status  string           // see TriggerRun
}

// AwaitedTurns lists those where the last turn has ended and nobody was told yet.
// action is the request that asked for it.
func (s *Store) AwaitedTurns(ctx context.Context, action string) (out []Awaited, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id,t.id,t.mission_id,COALESCE(json_extract(i.item,'$.reply_message_id'),''),i.status
 FROM system_state r JOIN messages m ON m.id=substr(r.key,15,length(r.key)-15-length(?1)) JOIN threads t ON t.id=m.thread_id
 JOIN instructions i ON i.rowid=(SELECT MAX(x.rowid) FROM sessions s JOIN instructions x ON x.session_id=s.id WHERE s.thread_id=m.thread_id)
 WHERE r.key GLOB 'owner-request:*:'||?1 AND r.value<>'' AND i.status<>'in_flight' AND NOT EXISTS(SELECT 1 FROM outbox o WHERE o.idempotency_key='notice-job-'||m.id)`, action)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var a Awaited
		if err := rows.Scan(&a.Message, &a.Thread, &a.Mission, &a.Reply, &a.Status); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
