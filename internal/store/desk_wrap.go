package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"strconv"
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
	Picked                                          bool   // with one of its options, and not by leaving it
	Own                                             bool   // its latest wording is of what the conversation does itself, also where he was asked for something before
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

// namedSame marks what the executor itself put down as the latest of an earlier one, by its
// number or in the same words. Nobody had to find that out by comparing them.
const namedSame = 3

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
			if _, err = tx.ExecContext(ctx, `INSERT INTO desk_groups(item,root,reviewed) VALUES(?,?,?)`, id, root, namedSame); err != nil {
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
// wording. A pending one that was only found to be like a request to the owner cannot downgrade
// it. One that the executor put down for it does, as it is told to, and so does his decision to
// leave it. Only the latest wording counts for that. A turn is not
// unaccounted for where its sentence was recalled, or moved or handed to another conversation.
func (s *Store) DeskRemainders(ctx context.Context, tid domain.ThreadID) ([]DeskRemainder, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT d.id,d.thread_id,d.input,d.turn,CASE WHEN d.kind='pending' AND l.rests=1 THEN '`+RemainderLeft+`' ELSE d.kind END,d.title,d.created_at,t.title,
 `+rootOf+`,coalesce(g.reviewed,0)>=?2,coalesce(a.id,''),coalesce(v.choice,''),
 d.input<>'' AND EXISTS(SELECT 1 FROM products p WHERE p.message_id=d.input),d.kind='pending' AND l.item IS NULL,`+answeredBy+`,
 EXISTS(SELECT 1 FROM owner_choices c WHERE c.id=`+answeredBy+` AND c.state='picked'),coalesce(g.reviewed,0)>=`+strconv.Itoa(namedSame)+`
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
		var named bool
		if err = rows.Scan(&d.Version, &d.Thread, &d.Input, &d.Turn, &d.Kind, &d.Title, &at, &d.Source, &d.ID, &d.Reviewed, &d.Reply, &d.Verdict, &d.Made, &d.Unread, &d.Answer, &d.Picked, &named); err != nil {
			return nil, err
		}
		d.At = parseTime(at)
		d.Last, d.Own = d.At, d.Kind == "pending"
		if k, ok := positions[d.ID]; ok {
			old := items[k]
			d.At = old.At
			if old.Kind == "need_owner" && d.Kind == "pending" && !named {
				d.Kind = old.Kind
			}
			d.History = old.History
			if old.Title != d.Title && old.Kind != "missing" { // that one is his own sentence, and no wording of this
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

// DeskSource is one note as he saw it, in the conversation that it is from.
type DeskSource struct {
	Thread  domain.ThreadID `json:"thread_id"`
	ID      string          `json:"remainder_id"`
	Version string          `json:"remainder_version"`
}

func (s *Store) SettleRemainder(ctx context.Context, tid domain.ThreadID, id, action, version string) error {
	return s.SettleRemainders(ctx, action, DeskSource{tid, id, version})
}

// SettleRemainders settles what several conversations wait for with one word of his, all of it
// or nothing: where one of them has moved on, he has not seen what he would close. Splitting
// several takes them apart for good, and each stays open.
func (s *Store) SettleRemainders(ctx context.Context, action string, sources ...DeskSource) error {
	if action != "complete" && action != "shelve" && action != "split" {
		return ErrStaleControl
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, d := range sources {
		if len(sources) > 1 && d.Version == "" {
			return ErrStaleControl
		}
		if err = settleRemainder(ctx, tx, d, action, len(sources) > 1); err != nil {
			return err
		}
		if action == "split" {
			for _, other := range sources {
				if other.ID == d.ID {
					continue
				}
				if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO desk_covers(wide,narrow,wide_version,narrow_version,verdict) VALUES(?,?,?,?,?)`,
					d.ID, other.ID, d.Version, other.Version, coverApart); err != nil {
					return err
				}
			}
		} else if _, err = tx.ExecContext(ctx, `DELETE FROM desk_covers WHERE wide=?1 OR narrow=?1`, d.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// settleRemainder is one of them. Among several, a split leaves its own earlier wordings alone.
func settleRemainder(ctx context.Context, tx *sql.Tx, d DeskSource, action string, among bool) error {
	const members = `SELECT d.id FROM desk_remainders d JOIN threads t ON t.id=d.thread_id LEFT JOIN desk_groups g ON g.item=d.id
 WHERE d.thread_id=? AND ` + rootOf + `=? AND d.closed='' AND t.archived_at='' AND ` + hisOwn
	var last string
	err := tx.QueryRowContext(ctx, members+" ORDER BY d.rowid DESC LIMIT 1", d.Thread, d.ID).Scan(&last)
	switch {
	case err != nil || d.Version != "" && d.Version != last:
		return ErrStaleControl
	case action != "split":
		_, err = tx.ExecContext(ctx, `UPDATE desk_remainders SET closed=? WHERE id IN (`+members+`)`, action, d.Thread, d.ID)
	case among:
	case last == d.ID || d.Version == "":
		return ErrStaleControl
	default:
		// A manual split is final for automatic reconciliation, even after restart.
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO desk_groups(item,root,reviewed)
 SELECT id,first_value(id) OVER(PARTITION BY title ORDER BY rowid),? FROM desk_remainders WHERE id IN (`+members+`)`, comparedNow, d.Thread, d.ID)
	}
	return err
}

const (
	coverYes   = "covers"
	coverNo    = "open"
	coverApart = "apart" // his own word, which no later wording changes
)

// DeskCovers are the answers to whether doing one thing settles another one, which is asked
// for in another conversation. An answer holds for the wordings it was given on.
type DeskCovers map[[2]string]deskCover
type deskCover struct{ wide, narrow, verdict string }

func (s *Store) DeskCovers(ctx context.Context) (DeskCovers, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT wide,narrow,wide_version,narrow_version,verdict FROM desk_covers`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := DeskCovers{}
	for rows.Next() {
		var pair [2]string
		var c deskCover
		if err = rows.Scan(&pair[0], &pair[1], &c.wide, &c.narrow, &c.verdict); err != nil {
			return nil, err
		}
		out[pair] = c
	}
	return out, rows.Err()
}

// Of tells whether doing the first settles the second, and whether that is known at all.
func (c DeskCovers) Of(wide, narrow DeskRemainder) (covers, known bool) {
	v, ok := c[[2]string{wide.ID, narrow.ID}]
	known = ok && (v.verdict == coverApart || v.wide == wide.Version && v.narrow == narrow.Version)
	return known && v.verdict == coverYes, known
}

// KeepDeskCover keeps an answer, unless he has taken the two apart while it was being found.
func (s *Store) KeepDeskCover(ctx context.Context, wide, narrow DeskRemainder, covers bool) error {
	verdict := coverNo
	if covers {
		verdict = coverYes
	}
	_, err := s.writer.ExecContext(ctx, `INSERT INTO desk_covers(wide,narrow,wide_version,narrow_version,verdict) VALUES(?,?,?,?,?)
 ON CONFLICT(wide,narrow) DO UPDATE SET wide_version=excluded.wide_version,narrow_version=excluded.narrow_version,verdict=excluded.verdict
 WHERE desk_covers.verdict<>?`, wide.ID, narrow.ID, wide.Version, narrow.Version, verdict, coverApart)
	return err
}
