package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// Draft is what an executor has said and no message or step holds yet.
type Draft struct {
	Session  domain.SessionID
	ID       string
	Revision int
	Text     string
	Began    time.Time
}

func (s *Store) migrateDrafts(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS drafts (
	thread_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	revision INTEGER NOT NULL,
	id TEXT NOT NULL,
	seq INTEGER NOT NULL,
	part TEXT NOT NULL,
	size INTEGER NOT NULL,
	text TEXT NOT NULL,
	created_at TEXT NOT NULL,
	PRIMARY KEY (thread_id, session_id, revision)
) WITHOUT ROWID`)
	return err
}

// AppendDraft adds words to what a session is saying. Words of another part
// begin a new paragraph. seq is the device's own count: it sends again what it
// does not know to have arrived. added is empty for words that were there.
func (s *Store) AppendDraft(ctx context.Context, th domain.ThreadID, sess domain.SessionID, seq int64, part, text string) (id string, revision int, added string, err error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, "", err
	}
	defer func() { _ = tx.Rollback() }()
	var last int64
	var before string
	var size int
	switch err = tx.QueryRowContext(ctx, `SELECT id,revision,seq,part,size FROM drafts WHERE thread_id=? AND session_id=? ORDER BY revision DESC LIMIT 1`, th, sess).Scan(&id, &revision, &last, &before, &size); {
	case errors.Is(err, sql.ErrNoRows):
		id = domain.NewID("part")
	case err != nil:
		return "", 0, "", err
	case seq != 0 && seq <= last || size > domain.MaxSpokenBytes:
		return id, revision, "", nil
	case part != before:
		text = "\n\n" + text
	}
	if size+len(text) > domain.MaxSpokenBytes {
		text = say.T("\n\n……（后面太长，没有再存）")
		size = domain.MaxSpokenBytes
	}
	revision++
	if _, err = tx.ExecContext(ctx, `INSERT INTO drafts(thread_id,session_id,revision,id,seq,part,size,text,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		th, sess, revision, id, seq, part, size+len(text), text, nowRFC3339()); err != nil {
		return "", 0, "", err
	}
	return id, revision, text, tx.Commit()
}

// OpenDraft reads what a session is saying or, without one, whoever spoke last
// in the conversation.
func (s *Store) OpenDraft(ctx context.Context, th domain.ThreadID, sess domain.SessionID) (d Draft, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT session_id,id,revision,text,created_at FROM drafts WHERE thread_id=?1 AND session_id=
 coalesce(nullif(?2,''),(SELECT session_id FROM drafts WHERE thread_id=?1 ORDER BY created_at DESC LIMIT 1)) ORDER BY revision`, th, sess)
	if err != nil {
		return d, err
	}
	defer func() { _ = rows.Close() }()
	var text []byte
	for rows.Next() {
		var piece, at string
		if err := rows.Scan(&d.Session, &d.ID, &d.Revision, &piece, &at); err != nil {
			return d, err
		}
		if text = append(text, piece...); d.Began.IsZero() {
			d.Began = parseTime(at)
		}
	}
	d.Text = string(text)
	return d, rows.Err()
}

// SettleDraft puts a message in the place of what a session was saying. rest is
// what the message does not hold; it stays open. A device that was given up on may
// still come back with the whole answer: what was kept of it until then goes.
func (s *Store) SettleDraft(ctx context.Context, m domain.Message, d Draft, rest string) (domain.Message, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return m, err
	}
	defer func() { _ = tx.Rollback() }()
	if m, err = appendMessage(ctx, tx, m); err != nil {
		return m, err
	}
	if !m.Unfinished {
		const told = `SELECT id FROM messages WHERE thread_id=?1 AND session_id=?2 AND unfinished=1 AND instr(?3,content)>0
 AND rowid>coalesce((SELECT max(rowid) FROM messages WHERE thread_id=?1 AND sender_type='user'),0)`
		if _, err = tx.ExecContext(ctx, `UPDATE tool_runs SET message_id=?4 WHERE message_id IN (`+told+`)`, m.ThreadID, m.SessionID, m.Content, m.ID); err != nil {
			return m, err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE id IN (`+told+`)`, m.ThreadID, m.SessionID, m.Content); err != nil {
			return m, err
		}
		if err = sayOnce(ctx, tx, m); err != nil {
			return m, err
		}
	}
	if err = dropDraft(ctx, tx, m.ThreadID, d); err != nil {
		return m, err
	}
	if rest != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO drafts(thread_id,session_id,revision,id,seq,part,size,text,created_at) VALUES(?,?,?,?,0,'',?,?,?)`,
			m.ThreadID, m.SessionID, d.Revision, d.ID, len(rest), rest, nowRFC3339()); err != nil { // it comes after the message
			return m, err
		}
	}
	return m, tx.Commit()
}

// sayOnce takes from in front of a turn's steps what its answer begins with. Claude
// may answer, look at the output of a command it had left running, answer again,
// and then give both answers as one.
func sayOnce(ctx context.Context, tx *sql.Tx, m domain.Message) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,progress_before FROM tool_runs WHERE session_id=?1 AND message_id IN ('',?2) AND progress_before<>''
 AND started_at>coalesce((SELECT max(json_extract(item,'$.enqueued_at')) FROM instructions WHERE session_id=?1 AND delivery<>''),'')
 ORDER BY rtrim(started_at,'Z'),rowid`, m.SessionID, m.ID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	type words struct{ step, text string }
	var before []words
	for rows.Next() {
		var w words
		if err := rows.Scan(&w.step, &w.text); err != nil {
			return err
		}
		before = append(before, w)
	}
	if err := rows.Err(); err != nil || len(before) == 0 {
		return err
	}
	// Secrets are masked in front of a step.
	answer := strings.Split(RedactAndBoundPreview(m.Content, 2*len(m.Content)), "\n\n")
	for _, w := range before {
		said := strings.Split(w.text, "\n\n")
		from, to := 0, 0
		for i := 0; i+to-from < len(said); i++ {
			n := 0
			for n < len(answer) && i+n < len(said) && strings.TrimSpace(said[i+n]) == strings.TrimSpace(answer[n]) {
				n++
			}
			if n > to-from {
				from, to = i, i+n
			}
		}
		if from == to {
			continue
		}
		answer = answer[to-from:]
		if _, err := tx.ExecContext(ctx, `UPDATE tool_runs SET progress_before=? WHERE id=?`, strings.Join(slices.Delete(said, from, to), "\n\n"), w.step); err != nil {
			return err
		}
	}
	return nil
}

// DropDraft is for words that a step has taken with it.
func (s *Store) DropDraft(ctx context.Context, th domain.ThreadID, d Draft) error {
	return dropDraft(ctx, s.writer, th, d)
}

// What was said since the draft was read stays.
func dropDraft(ctx context.Context, db messageWriter, th domain.ThreadID, d Draft) error {
	_, err := db.ExecContext(ctx, `DELETE FROM drafts WHERE thread_id=? AND session_id=? AND revision<=?`, th, d.Session, d.Revision)
	return err
}

// LeftDrafts lists the sessions of a device, or of all, that ended without their
// last words having been kept.
func (s *Store) LeftDrafts(ctx context.Context, node domain.NodeID) (left []domain.SessionID, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT DISTINCT d.session_id FROM drafts d JOIN sessions s ON s.id=d.session_id
 WHERE (?1='' OR s.node_id=?1) AND s.status NOT IN ('starting','running','waiting_approval')`, node)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id domain.SessionID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		left = append(left, id)
	}
	return left, rows.Err()
}
