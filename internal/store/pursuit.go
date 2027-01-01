package store

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// TurnRecord is what Alex has on record of a turn by itself.
type TurnRecord struct {
	Files      []protocol.TurnFile
	OK, Failed int      // commands
	Marks      []string // tell one command that went well, with what came of it, from another
}

func (s *Store) TurnDid(ctx context.Context, it MissionMailboxItem) (did TurnRecord, err error) {
	var files string
	if err = s.reader.QueryRowContext(ctx, `SELECT coalesce(files,'') FROM instructions WHERE id=?`, it.ID).Scan(&files); err != nil {
		return did, err
	}
	if files != "" {
		if err = json.Unmarshal([]byte(files), &did.Files); err != nil {
			return did, err
		}
	}
	if it.ReplyID == "" {
		return did, nil
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT status,tool,target,input_preview,output_preview FROM tool_runs WHERE thread_id=? AND message_id=? AND kind='command' ORDER BY id`, it.ThreadID, it.ReplyID)
	if err != nil {
		return did, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var status, tool, target, in, out string
		if err = rows.Scan(&status, &tool, &target, &in, &out); err != nil {
			return did, err
		}
		if status != "ok" {
			did.Failed++
			continue
		}
		did.OK++
		did.Marks = append(did.Marks, domain.ComputeHash(tool, target, in, out))
	}
	return did, rows.Err()
}

// MadeFor tells the things that were made for a goal apart, each in the form it has now.
func (s *Store) MadeFor(ctx context.Context, mid domain.MissionID) (marks []string, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT p.id||' '||p.commit_id||' '||p.url||' '||p.asset_id||' '||p.version||' '||p.state FROM products p JOIN results r ON r.id=p.result_id
 WHERE r.mission_id=? AND p.state NOT IN ('replaced','dropped')`, mid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var mark string
		if err = rows.Scan(&mark); err != nil {
			return nil, err
		}
		marks = append(marks, mark)
	}
	return marks, rows.Err()
}

// WrapOf is what a turn has put down at its end as still to be done, and as left for the owner.
func (s *Store) WrapOf(ctx context.Context, turn string) (wrapped bool, pending, asks int, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM system_state WHERE key=?1||?2),
 (SELECT count(*) FROM desk_remainders WHERE turn=?2 AND kind='pending'),(SELECT count(*) FROM desk_remainders WHERE turn=?2 AND kind='need_owner')`, wrapKey, turn).Scan(&wrapped, &pending, &asks)
	return wrapped, pending, asks, err
}

// TokensFor is what the conversations of a goal have used since then, whoever executed them.
func (s *Store) TokensFor(ctx context.Context, mid domain.MissionID, since time.Time) (n int64, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COALESCE(SUM(input_tokens+output_tokens),0) FROM `+turnUsage+`
 WHERE thread_id IN (SELECT id FROM threads WHERE mission_id=?) AND created_at>=?`, mid, since.UTC().Format(time.RFC3339Nano)).Scan(&n)
	return n, err
}

// SaidFor is what he has said in a conversation from the sentence on that set a goal.
func (s *Store) SaidFor(ctx context.Context, tid domain.ThreadID, from domain.MessageID) (said []string, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT content FROM messages WHERE thread_id=?1 AND sender_type='user' AND sender_id<>'handoff' AND recalled=0 AND content<>''
 AND rowid>=coalesce((SELECT rowid FROM messages WHERE id=?2),0) ORDER BY rowid DESC LIMIT 30`, tid, from)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var text string
		if err = rows.Scan(&text); err != nil {
			return nil, err
		}
		said = append(said, publicMessageText(text))
	}
	slices.Reverse(said)
	return said, rows.Err()
}

// ProductsFor lists what was made for a goal and still counts.
func (s *Store) ProductsFor(ctx context.Context, mid domain.MissionID) ([]Product, error) {
	return s.products(ctx, productFields, `WHERE mission_id=? AND state NOT IN ('replaced','dropped')`, mid)
}
