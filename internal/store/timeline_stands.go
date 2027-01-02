package store

import (
	"context"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// TurnNotes is what a turn put down when it ended.
type TurnNotes struct {
	Wrapped bool // it said what is left, be it nothing
	Left    bool // and something was, which the owner has not settled as done since
}

// NotesOf reads what these turns put down.
func (s *Store) NotesOf(ctx context.Context, turns []string) (map[string]TurnNotes, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT j.value,EXISTS(SELECT 1 FROM system_state WHERE key='`+wrapKey+`'||j.value),
 EXISTS(SELECT 1 FROM desk_remainders d WHERE d.turn=j.value AND d.kind<>'review' AND d.closed<>'complete') FROM json_each(?) j`, jsonList(turns))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]TurnNotes{}
	for rows.Next() {
		var turn string
		var n TurnNotes
		if err = rows.Scan(&turn, &n.Wrapped, &n.Left); err != nil {
			return nil, err
		}
		out[turn] = n
	}
	return out, rows.Err()
}

// ThreadWait is what a conversation waits for, or has waited for.
// Request is the record of who put it off, see ownerRequestKey.
type ThreadWait struct {
	Thread                       domain.ThreadID
	Kind, Commit, Board, Request string // release for what comes of one
	Ended                        bool
}

// SetBy tells whether a turn that began with one of these sentences put it off.
func (w ThreadWait) SetBy(turn string, began ...domain.MessageID) bool {
	for _, id := range began {
		if w.Request == ownerRequestKey(id, "wait") {
			return true
		}
	}
	return strings.HasSuffix(w.Request, ":wait."+turn)
}

// ThreadWaits lists them from the first on.
func (s *Store) ThreadWaits(ctx context.Context, threads []domain.ThreadID) ([]ThreadWait, error) {
	rows, err := s.reader.QueryContext(ctx, `WITH w AS (SELECT id,`+waitThread+` AS thread,`+waitKind+` AS kind,schedule_expr AS q,`+waitEnded+` AS ended FROM triggers
 WHERE kind='condition' AND `+waitThread+` IN (SELECT value FROM json_each(?)))
 SELECT w.thread,w.kind,coalesce(json_extract(w.q,'$.commit'),''),coalesce(json_extract(w.q,'$.board'),''),w.ended,coalesce(r.key,'') FROM w
 LEFT JOIN system_state r ON r.key GLOB 'owner-request:*' AND json_extract(CASE WHEN json_valid(r.value) THEN r.value END,'$.wait_id')=w.id ORDER BY w.id`, jsonList(threads))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ThreadWait
	for rows.Next() {
		var w ThreadWait
		if err = rows.Scan(&w.Thread, &w.Kind, &w.Commit, &w.Board, &w.Ended, &w.Request); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// MadeIn reads how far what these conversations made is, the latest first, without the long texts.
func (s *Store) MadeIn(ctx context.Context, threads []domain.ThreadID) (map[domain.ThreadID][]Product, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT thread_id,kind,commit_id,state,known,asset_id,checked,unchecked,created_at FROM products
 WHERE thread_id IN (SELECT value FROM json_each(?)) AND state NOT IN ('replaced','dropped') ORDER BY rowid DESC`, jsonList(threads))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.ThreadID][]Product{}
	for rows.Next() {
		var p Product
		var at string
		if err = rows.Scan(&p.Thread, &p.Kind, &p.Commit, &p.State, &p.Known, &p.Asset, &p.Checked, &p.Unchecked, &at); err != nil {
			return nil, err
		}
		p.At = parseTime(at)
		out[p.Thread] = append(out[p.Thread], p)
	}
	return out, rows.Err()
}

// SaidThere is when the owner himself last spoke in a conversation.
func (t *Talk) SaidThere() (at time.Time) {
	for _, l := range t.Lines {
		if l.Kind == "user" && l.Word != "" && !l.Gone && l.At.After(at) {
			at = l.At
		}
	}
	return at
}
