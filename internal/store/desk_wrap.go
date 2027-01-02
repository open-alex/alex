package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Each registration stays attached to the turn that made it. Only the
// grouping is mutable, so undoing a match restores the original sources.
type DeskRemainder struct {
	ID, Kind, Title, Turn, Version, Source, Verdict string
	Thread                                          domain.ThreadID
	Input, Reply                                    domain.MessageID
	At, Last                                        time.Time // when it was first put down, and its latest wording
	History                                         []DeskVersion
	Reviewed                                        bool
	Made                                            bool   // the turn of the latest wording made something that he can look at
	Unread                                          bool   // nobody has looked yet whether its latest wording rests because he decided so
	Answer                                          string // the question of its turn that he has answered
}

type DeskVersion struct {
	ID    string           `json:"id"`
	Title string           `json:"title"`
	Reply domain.MessageID `json:"reply,omitempty"`
}

const wrapKey = "desk-wrap:"
const wrapInput = `coalesce(nullif(?,''),(SELECT q.id FROM threads t JOIN messages q ON q.rowid=(` + lastRequest + `) WHERE t.id=?),'')`

func (d DeskRemainder) Ref() string {
	id := strings.TrimPrefix(d.ID, "rem_")
	return "#" + id[:min(len(id), 8)]
}

// Issue only the references actually included in this dispatch. A stale
// executor cannot address a closed item or one in a different conversation.
func (s *Store) IssueDeskRefs(ctx context.Context, tid domain.ThreadID, turn string, items []DeskRemainder) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "DELETE FROM desk_refs WHERE thread_id=?", tid); err != nil {
		return err
	}
	for _, d := range items {
		if _, err = tx.ExecContext(ctx, `INSERT INTO desk_refs(thread_id,turn,ref,root) VALUES(?,?,?,?)`, tid, turn, d.Ref(), d.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const doneMark = "! "

// RemainderLeft is a note of what the owner himself decided to leave as it is. It is on
// record and asks for nothing. The next wording without the mark opens it again.
const RemainderLeft = "left"
const leftMark = "~"

// answeredBy is the question of the turn that made a note, once he has answered it or wants to
// leave it. What was read from a note before that is read again.
const answeredBy = `coalesce((SELECT c.id FROM owner_choices c WHERE c.turn=d.turn AND c.state IN ('picked','dismissed') ORDER BY c.ended_at DESC LIMIT 1),'')`

const rootOf = `coalesce(g.root,d.id)`

// comparedNow marks a row as settled for automatic merging. Rows marked 1
// were compared by a stricter question that missed rewordings, so they are
// compared once more; a manual split or an executor's reference stays final.
const comparedNow = 2

func (s *Store) RecordWrap(ctx context.Context, tid domain.ThreadID, turn SpokenTurn, items []DeskRemainder) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO system_state(key,value) VALUES(?,'1')", wrapKey+turn.Command); err != nil {
		return err
	}
	for _, item := range items {
		var root string
		prefix, title, has := strings.Cut(item.Title, " ")
		if has && strings.HasPrefix(prefix, "#") {
			ref, done := strings.CutSuffix(prefix, "!")
			ref, left := strings.CutSuffix(ref, "~")
			err = tx.QueryRowContext(ctx, `SELECT r.root FROM desk_refs r JOIN desk_remainders d ON d.id=r.root
 LEFT JOIN desk_groups g ON g.item=d.id WHERE r.thread_id=? AND r.turn=? AND r.ref=? AND d.thread_id=r.thread_id AND d.closed='' AND `+rootOf+`=d.id`, tid, turn.Command, ref).Scan(&root)
			if err == nil {
				item.Title = title
				if done {
					item.Kind = "review"
				} else if left {
					item.Kind = RemainderLeft
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if said, left := strings.CutPrefix(item.Title, leftMark); left && strings.TrimSpace(said) != "" && said[0] != '/' { // ~/work is a folder
			item.Kind, item.Title = RemainderLeft, strings.TrimSpace(said)
		}
		if root == "" {
			err = tx.QueryRowContext(ctx, `SELECT `+rootOf+` FROM desk_remainders d LEFT JOIN desk_groups g ON g.item=d.id
 WHERE d.thread_id=? AND d.title=? AND d.closed='' AND d.kind<>'missing' ORDER BY d.rowid DESC LIMIT 1`, tid, item.Title).Scan(&root)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		// The mark for done also counts where a space got before it, on a note that had no number
		// yet, and in the list of what he has to do: there is nothing left of it for him.
		if said, done := strings.CutPrefix(item.Title, doneMark); done && strings.TrimSpace(said) != "" {
			item.Kind, item.Title = "review", strings.TrimSpace(said)
		}
		id := "rem_" + domain.ComputeHash(turn.Command, item.Title)[:26]
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO desk_remainders(id,thread_id,input,turn,kind,title,created_at)
 VALUES(?,?,`+wrapInput+`,?,?,?,?)`, id, tid, turn.Message, tid, turn.Command, item.Kind, item.Title, nowRFC3339())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 1 && root != "" {
			if _, err = tx.ExecContext(ctx, `INSERT INTO desk_groups(item,root,reviewed) VALUES(?,?,?)`, id, root, comparedNow); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// MissingWrap is only called at a live turn boundary. No scan of earlier
// replies, and no second row when a choice or a real wake holds the work.
func (s *Store) MissingWrap(ctx context.Context, tid domain.ThreadID, turn SpokenTurn, title string) error {
	_, err := s.writer.ExecContext(ctx, `INSERT OR IGNORE INTO desk_remainders(id,thread_id,input,turn,kind,title,created_at)
 SELECT ?,?,`+wrapInput+`,?,'missing',?,? WHERE NOT EXISTS (SELECT 1 FROM system_state WHERE key=?)
 AND NOT EXISTS (SELECT 1 FROM owner_choices WHERE turn=?)`,
		"rem_"+domain.ComputeHash(turn.Command)[:26], tid, turn.Message, tid, turn.Command, title, nowRFC3339(), wrapKey+turn.Command, turn.Command)
	return err
}

// DeskRemainders projects the oldest identity and timestamp with the latest
// wording. A pending update cannot downgrade a request to the owner, but his decision to
// leave it does. Only the latest wording counts for that. A turn is not
// unaccounted for where its sentence was recalled, or moved or handed to another conversation.
func (s *Store) DeskRemainders(ctx context.Context, tid domain.ThreadID) ([]DeskRemainder, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT d.id,d.thread_id,d.input,d.turn,CASE WHEN d.kind='pending' AND l.rests=1 THEN '`+RemainderLeft+`' ELSE d.kind END,d.title,d.created_at,t.title,
 `+rootOf+`,coalesce(g.reviewed,0)>=?2,coalesce(a.id,''),coalesce(v.choice,''),
 d.input<>'' AND EXISTS(SELECT 1 FROM products p WHERE p.message_id=d.input),d.kind='pending' AND l.item IS NULL,`+answeredBy+`
 FROM desk_remainders d JOIN threads t ON d.thread_id=t.id LEFT JOIN desk_groups g ON g.item=d.id
 LEFT JOIN desk_left l ON l.item=d.id AND l.answer=`+answeredBy+`
 LEFT JOIN instructions i ON i.id=d.turn
 LEFT JOIN messages a ON a.id=json_extract(i.item,'$.reply_message_id') AND a.thread_id=t.id AND a.recalled=0 AND a.replaced_by=''
 LEFT JOIN desk_verdicts v ON v.input=d.input AND v.reply=a.id
 WHERE d.closed='' AND t.archived_at='' AND (?1='' OR d.thread_id=?1) AND `+hisOwn+` AND NOT `+onlyPart+`
 AND (d.kind<>'missing' OR NOT EXISTS(SELECT 1 FROM products p WHERE p.message_id=d.input AND d.input<>'')
 AND NOT EXISTS(SELECT 1 FROM messages x WHERE x.id=d.input AND (x.recalled=1 OR `+movedAway+` OR `+passedOn+`))) ORDER BY d.rowid`, tid, comparedNow)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []DeskRemainder
	positions := map[string]int{}
	for rows.Next() {
		var d DeskRemainder
		var at string
		if err = rows.Scan(&d.Version, &d.Thread, &d.Input, &d.Turn, &d.Kind, &d.Title, &at, &d.Source, &d.ID, &d.Reviewed, &d.Reply, &d.Verdict, &d.Made, &d.Unread, &d.Answer); err != nil {
			return nil, err
		}
		d.At = parseTime(at)
		d.Last = d.At
		if k, ok := positions[d.ID]; ok {
			old := items[k]
			d.At = old.At
			if old.Kind == "need_owner" && d.Kind == "pending" {
				d.Kind = old.Kind
			}
			d.History = old.History
			if old.Title != d.Title {
				d.History = append(d.History, DeskVersion{old.Version, old.Title, old.Reply})
			}
			items[k] = d
		} else {
			positions[d.ID] = len(items)
			items = append(items, d)
		}
	}
	return items, rows.Err()
}

// SetNoteRests keeps whether that wording of a note rests because he decided so.
func (s *Store) SetNoteRests(ctx context.Context, d DeskRemainder, rests bool) error {
	_, err := s.writer.ExecContext(ctx, `INSERT OR REPLACE INTO desk_left(item,answer,rests) VALUES(?,?,?)`, d.Version, d.Answer, rests)
	return err
}

// PickedWith is the answer that a sentence stands for, if he picked one instead of typing.
func (s *Store) PickedWith(ctx context.Context, id domain.MessageID) (Choice, error) {
	list, err := s.readChoices(ctx, `JOIN messages m ON m.thread_id=c.thread_id WHERE m.id=? AND m.external_msg_id LIKE 'pick\_%' ESCAPE '\'
 AND c.state='picked' AND c.ended_at<=m.created_at ORDER BY c.ended_at DESC LIMIT 1`, id)
	if err != nil || len(list) == 0 {
		return Choice{}, cmp.Or(err, sql.ErrNoRows)
	}
	return list[0], nil
}

// MatchDeskNotes also handles pre-upgrade rows (which have no desk_groups
// entry). Recheck both snapshots after the asynchronous decision.
func (s *Store) MatchDeskNotes(ctx context.Context, item, earlier DeskRemainder) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, d := range []DeskRemainder{item, earlier} {
		if d.ID == "" {
			continue
		}
		var latest string
		err = tx.QueryRowContext(ctx, `SELECT d.id FROM desk_remainders d LEFT JOIN desk_groups g ON g.item=d.id
 JOIN threads t ON t.id=d.thread_id WHERE d.closed='' AND t.archived_at='' AND `+hisOwn+` AND d.thread_id=? AND `+rootOf+`=? ORDER BY d.rowid DESC LIMIT 1`, item.Thread, d.ID).Scan(&latest)
		if err != nil {
			return err
		}
		if latest != d.Version {
			return ErrStaleControl
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO desk_groups(item,root,reviewed)
 SELECT d.id,?1,?4 FROM desk_remainders d LEFT JOIN desk_groups g ON g.item=d.id
 WHERE d.thread_id=?2 AND d.closed='' AND `+rootOf+`=?3 AND coalesce(g.reviewed,0)<?4
 ON CONFLICT(item) DO UPDATE SET root=excluded.root,reviewed=excluded.reviewed`, cmp.Or(earlier.ID, item.ID), item.Thread, item.ID, comparedNow); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SettleRemainder(ctx context.Context, tid domain.ThreadID, id, action, version string) error {
	if action != "complete" && action != "shelve" && action != "split" {
		return ErrStaleControl
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	const members = `SELECT d.id FROM desk_remainders d JOIN threads t ON t.id=d.thread_id LEFT JOIN desk_groups g ON g.item=d.id
 WHERE d.thread_id=? AND ` + rootOf + `=? AND d.closed='' AND t.archived_at='' AND ` + hisOwn
	var last string
	if err = tx.QueryRowContext(ctx, members+" ORDER BY d.rowid DESC LIMIT 1", tid, id).Scan(&last); err != nil || version != "" && version != last {
		return ErrStaleControl
	}
	if action == "split" {
		if last == id || version == "" {
			return ErrStaleControl
		}
		// A manual split is final for automatic reconciliation, even after restart.
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO desk_groups(item,root,reviewed)
 SELECT id,first_value(id) OVER(PARTITION BY title ORDER BY rowid),? FROM desk_remainders WHERE id IN (`+members+`)`, comparedNow, tid, id)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE desk_remainders SET closed=? WHERE id IN (`+members+`)`, action, tid, id)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
