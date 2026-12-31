package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/open-alex/alex/internal/domain"
)

// saidByKey marks a message with who said it, as the Hub made out when it came
// in. Earlier versions did not write that down.
func saidByKey(id domain.MessageID) string { return "said-by:" + string(id) }

func (s *Store) MarkSaidBy(ctx context.Context, id domain.MessageID, name string) error {
	if name == "" {
		return nil
	}
	return s.SetSystemState(ctx, saidByKey(id), name)
}

// SaidBy is who said something. It is empty where that is not on record.
func (s *Store) SaidBy(ctx context.Context, id domain.MessageID) (string, error) {
	name, err := s.GetSystemState(ctx, saidByKey(id))
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return name, err
}

func hopsKey(id domain.MessageID) string { return "hops:" + string(id) }

// MarkHops keeps with a message how often models have passed on what it comes from.
// Nothing is kept for what somebody said himself.
func (s *Store) MarkHops(ctx context.Context, id domain.MessageID, hops int) error {
	if hops == 0 {
		return nil
	}
	return s.SetSystemState(ctx, hopsKey(id), strconv.Itoa(hops))
}

// TurnHops is how far what a session works on has come from the owner: the furthest of
// what was said to its latest turn, counted anew from where he last spoke himself.
func (s *Store) TurnHops(ctx context.Context, session domain.SessionID, owner string) (hops int, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT coalesce(k.value,'')=?2, coalesce(CAST(h.value AS INTEGER),0)
 FROM (SELECT rowid AS at, json_extract(item,'$.input_message_id') AS input FROM instructions
   WHERE session_id=?1 AND delivery NOT IN ('','queued') ORDER BY rowid DESC LIMIT 1) i
 JOIN messages b ON b.id=i.input
 JOIN messages m ON m.thread_id=b.thread_id AND m.rowid>=b.rowid AND (m.id=b.id OR m.sender_type='user')
  AND NOT EXISTS(SELECT 1 FROM instructions n WHERE n.rowid>i.at AND json_extract(n.item,'$.input_message_id')=m.id)
 LEFT JOIN system_state k ON k.key='said-by:'||m.id
 LEFT JOIN system_state h ON h.key='hops:'||m.id ORDER BY m.rowid`, string(session), owner)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var his bool
		var n int
		if err := rows.Scan(&his, &n); err != nil {
			return 0, err
		}
		if hops = max(hops, n); his {
			hops = 0
		}
	}
	return hops, rows.Err()
}

// Asked is what the latest turn of a conversation is about.
type Asked struct {
	Message  domain.MessageID
	By       string // empty where that is not on record
	Unproved bool   // it is on record that the turn may not come of the owner's own doing, see MissionMailboxItem
	Older    bool   // an earlier version began it, and put neither on record
}

// LastAsked finds that. sql.ErrNoRows means that nothing was asked there yet.
func (s *Store) LastAsked(ctx context.Context, id domain.ThreadID) (a Asked, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT coalesce(json_extract(i.item,'$.input_message_id'),''), coalesce(k.value,''), coalesce(json_extract(i.item,'$.proved')=0,0),
  k.value IS NULL AND json_type(i.item,'$.proved') IS NULL
 FROM sessions s JOIN instructions i ON i.session_id=s.id
 LEFT JOIN system_state k ON k.key='said-by:'||json_extract(i.item,'$.input_message_id')
 WHERE s.thread_id=? AND i.delivery<>'undelivered' ORDER BY i.rowid DESC LIMIT 1`, string(id)).Scan(&a.Message, &a.By, &a.Unproved, &a.Older)
	return a, err
}

// TurnSaidBy lists who began a turn and who said something to it since. An empty
// name stands for somebody who is not known.
func (s *Store) TurnSaidBy(ctx context.Context, turn string) ([]string, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT DISTINCT coalesce(k.value,'')
 FROM messages b JOIN messages m ON m.thread_id=b.thread_id AND m.rowid>=b.rowid AND (m.id=b.id OR m.sender_type='user')
 LEFT JOIN system_state k ON k.key='said-by:'||m.id
 WHERE b.id=(SELECT json_extract(item,'$.input_message_id') FROM instructions WHERE id=?)`, turn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// SaidByOthers lists what somebody other than the ones named here said in a
// conversation. What is not on record is left out.
func (s *Store) SaidByOthers(ctx context.Context, id domain.ThreadID, owner, alex string) (map[domain.MessageID]bool, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id FROM messages m JOIN system_state k ON k.key='said-by:'||m.id
 WHERE m.thread_id=? AND k.value NOT IN (?,?)`, string(id), owner, alex)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MessageID]bool{}
	for rows.Next() {
		var mid domain.MessageID
		if err := rows.Scan(&mid); err != nil {
			return nil, err
		}
		out[mid] = true
	}
	return out, rows.Err()
}

// ThreadBegunBy is who began a conversation that only others ever spoke in. It is
// empty for the owner's: he or Alex said something there, or it is not known who
// did.
func (s *Store) ThreadBegunBy(ctx context.Context, id domain.ThreadID, owner, alex string) (string, error) {
	var name string
	err := s.reader.QueryRowContext(ctx, `WITH said AS (
  SELECT m.rowid AS at, coalesce(k.value,'') AS name FROM messages m LEFT JOIN system_state k ON k.key='said-by:'||m.id
  WHERE m.thread_id=? AND (m.sender_type='user' OR k.value IS NOT NULL))
 SELECT CASE WHEN EXISTS(SELECT 1 FROM said WHERE name IN ('',?,?)) THEN '' ELSE coalesce((SELECT name FROM said ORDER BY at LIMIT 1),'') END`,
		string(id), owner, alex).Scan(&name)
	return name, err
}

// TaskMission is the goal a task belongs to.
func (s *Store) TaskMission(ctx context.Context, id domain.TaskID) (domain.MissionID, error) {
	var mid string
	err := s.reader.QueryRowContext(ctx, `SELECT mission_id FROM tasks WHERE id=?`, string(id)).Scan(&mid)
	return domain.MissionID(mid), err
}

// ApprovalThread is the conversation an approval was asked for in.
func (s *Store) ApprovalThread(ctx context.Context, id domain.ApprovalID) (domain.ThreadID, error) {
	var tid string
	err := s.reader.QueryRowContext(ctx, `SELECT thread_id FROM approvals WHERE id=?`, string(id)).Scan(&tid)
	return domain.ThreadID(tid), err
}
