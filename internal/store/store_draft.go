package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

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
	Said     []Said
}

// Said is one paragraph of the running turn. Step is the one it was put in front
// of; what the draft itself holds has none.
type Said struct{ Step, Text string }

func (s *Store) migrateDrafts(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS said (
	session_id TEXT NOT NULL,
	step TEXT NOT NULL,
	text TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS said_by_session ON said(session_id);
CREATE TABLE IF NOT EXISTS drafts (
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
// in the conversation, and what it said before in the same turn.
func (s *Store) OpenDraft(ctx context.Context, th domain.ThreadID, sess domain.SessionID) (Draft, error) {
	return openDraft(ctx, s.reader, th, sess)
}

func openDraft(ctx context.Context, db instructionReader, th domain.ThreadID, sess domain.SessionID) (d Draft, err error) {
	rows, err := db.QueryContext(ctx, `WITH me AS (SELECT coalesce(nullif(?2,''),(SELECT session_id FROM drafts WHERE thread_id=?1 ORDER BY created_at DESC LIMIT 1)) AS id)
 SELECT 0,rowid,session_id,step,'','',text,'' FROM said WHERE session_id=(SELECT id FROM me)
 UNION ALL SELECT 1,revision,session_id,'',id,part,text,created_at FROM drafts WHERE thread_id=?1 AND session_id=(SELECT id FROM me) ORDER BY 1,2`, th, sess)
	if err != nil {
		return d, err
	}
	defer func() { _ = rows.Close() }()
	var text []byte
	before, from := "", 0
	for rows.Next() {
		var open bool
		var n int
		var step, id, part, piece, at string
		if err := rows.Scan(&open, &n, &d.Session, &step, &id, &part, &piece, &at); err != nil {
			return d, err
		}
		if !open {
			d.Said = append(d.Said, Said{step, piece})
			continue
		}
		if d.ID, d.Revision = id, n; d.Began.IsZero() {
			d.Began = parseTime(at)
		} else if part != before {
			d.Said, from = append(d.Said, Said{Text: string(text[from:])}), len(text)
		}
		text, before = append(text, piece...), part
	}
	if d.ID != "" {
		d.Said = append(d.Said, Said{Text: string(text[from:])})
	}
	d.Text = string(text)
	return d, rows.Err()
}

// StartStep records a step with what was said before it in front of it. Two of them
// can start at once, and only one gets the words. A step told of twice has its own.
func (s *Store) StartStep(ctx context.Context, run domain.ToolRun) (domain.ToolRun, error) {
	if run.ID == "" { // the words are kept under it
		run.ID = domain.NewID("trn")
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return run, err
	}
	defer func() { _ = tx.Rollback() }()
	var known bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tool_runs WHERE id=?)`, run.ID).Scan(&known); err != nil {
		return run, err
	}
	if !known && run.Kind != "thinking" && (run.Scope.Agent == "" || run.Scope.Agent == run.ID && run.Scope.Parent == "") {
		d, err := openDraft(ctx, tx, run.ThreadID, run.SessionID)
		if err != nil {
			return run, err
		}
		for _, p := range d.Said {
			if p.Step == "" {
				if _, err = tx.ExecContext(ctx, `INSERT INTO said(session_id,step,text) VALUES(?,?,?)`, run.SessionID, run.ID, p.Text); err != nil {
					return run, err
				}
			}
		}
		if run.ProgressBefore = d.Text; d.ID != "" {
			if _, err = tx.ExecContext(ctx, `UPDATE draft_cuts SET part=? WHERE part=?`, run.ID, d.ID); err != nil {
				return run, err
			}
			if err = dropDraft(ctx, tx, run.ThreadID, d); err != nil {
				return run, err
			}
		}
	}
	if run, err = upsertToolRun(ctx, tx, run); err != nil {
		return run, err
	}
	return run, tx.Commit()
}

// appendDraft stores a message made of a draft, and has what cut the draft cut the
// message. One that broke off is as old as its first word, so that it stands above
// what was asked next. Cut by what the owner added meanwhile, it ends below that:
// the words up to there are shown above it anyway, and the last ones came after.
func appendDraft(ctx context.Context, tx *sql.Tx, m domain.Message, d Draft) (_ domain.Message, err error) {
	if d.ID == "" {
		return appendMessage(ctx, tx, m)
	}
	if !m.CreatedAt.IsZero() {
		_, last, err := cutAround(ctx, tx, d.ID, strings.TrimRight(d.Text, " \n"))
		if err != nil {
			return m, err
		}
		if last.After(m.CreatedAt) {
			m.CreatedAt = last.Add(time.Microsecond)
		}
	}
	if m, err = appendMessage(ctx, tx, m); err != nil {
		return m, err
	}
	if said := strings.TrimSpace(d.Text); strings.HasPrefix(m.Content, said) || m.Unfinished && strings.HasPrefix(said, m.Content) { // without why it failed
		_, err = tx.ExecContext(ctx, `UPDATE draft_cuts SET part=? WHERE part=?`, m.ID, d.ID)
	}
	return m, err
}

// cutAround is when the owner first spoke while a text was written, and when he last did
// with some of it still to come. Without that there is none.
func cutAround(ctx context.Context, tx *sql.Tx, part, text string) (first, last time.Time, err error) {
	var a, b string
	err = tx.QueryRowContext(ctx, `SELECT coalesce(min(at),''),coalesce(max(CASE WHEN letters<?2 THEN at END),'') FROM (
 SELECT c.letters,rtrim(json_extract(i.item,'$.enqueued_at'),'Z') AS at FROM draft_cuts c
 JOIN instructions i ON i.source='followup' AND json_extract(i.item,'$.message')=c.message WHERE c.part=?1)`, part, utf8.RuneCountInString(text)).Scan(&a, &b)
	return parseTime(a + "Z"), parseTime(b + "Z"), err
}

// SettleDraft puts a message in the place of what a session was saying. rest is
// what the message does not hold; it stays open. front is what the steps keep in
// front of them of which the message has taken a part. A device that was given up on
// may still come back with the whole answer: what was kept of it until then goes, and
// is returned.
func (s *Store) SettleDraft(ctx context.Context, m domain.Message, d Draft, rest string, front map[string]string) (_ domain.Message, half string, err error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return m, "", err
	}
	defer func() { _ = tx.Rollback() }()
	if m, err = appendDraft(ctx, tx, m, d); err != nil {
		return m, "", err
	}
	if !m.Unfinished {
		const told = ` FROM messages WHERE thread_id=?1 AND session_id=?2 AND unfinished=1 AND instr(?3,content)>0
 AND rowid>coalesce((SELECT max(rowid) FROM messages WHERE thread_id=?1 AND sender_type='user'),0)`
		if err = tx.QueryRowContext(ctx, `SELECT coalesce(group_concat(content,char(10)||char(10)),'')`+told, m.ThreadID, m.SessionID, m.Content).Scan(&half); err != nil {
			return m, "", err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE tool_runs SET message_id=?4 WHERE message_id IN (SELECT id`+told+`)`, m.ThreadID, m.SessionID, m.Content, m.ID); err != nil {
			return m, "", err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE id IN (SELECT id`+told+`)`, m.ThreadID, m.SessionID, m.Content); err != nil {
			return m, "", err
		}
	}
	for step, words := range front {
		if _, err = tx.ExecContext(ctx, `UPDATE tool_runs SET progress_before=? WHERE id=?`, RedactAndBoundPreview(words, domain.MaxMessageBytes), step); err != nil {
			return m, "", err
		}
	}
	if err = dropDraft(ctx, tx, m.ThreadID, d); err != nil {
		return m, "", err
	}
	if rest != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO drafts(thread_id,session_id,revision,id,seq,part,size,text,created_at) VALUES(?,?,?,?,0,'',?,?,?)`,
			m.ThreadID, m.SessionID, d.Revision, d.ID, len(rest), rest, nowRFC3339()); err != nil { // it comes after the message
			return m, "", err
		}
	}
	return m, half, tx.Commit()
}

// ForgetTurn is for a turn that is over: its answer has what it said.
func (s *Store) ForgetTurn(ctx context.Context, sess domain.SessionID) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM said WHERE session_id=?1; DELETE FROM system_state WHERE key IN(?2||?1,'seam:'||?1)`, sess, signKey)
	return err
}

// DropDraft is for words that say nothing.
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
