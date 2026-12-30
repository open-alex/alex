package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Choice is a question that the owner answers by picking one of a few ways to go on.
// It has a table of its own: whoever reads approvals must never take it for one.
type Choice struct {
	ID          string
	Thread      domain.ThreadID
	Session     domain.SessionID
	Turn        string           // the instruction that asked, as in instructions.id
	Message     domain.MessageID // what began that turn
	Question    string
	Options     []ChoiceOption
	Recommended int // -1 if none is
	State       ChoiceState
	Picked      int // -1 unless he picked one
	Via         string
	Request     string // his answer until it has been sent
	At, Ended   time.Time

	Title   string // of its conversation
	Mission domain.MissionID
}

type ChoiceOption struct {
	Name   string `json:"name"`
	Result string `json:"result"`

	// Stops lists what the Hub stops when he picks this one, as conversation:turn. No
	// model can set it, see readChoice.
	Stops string `json:"stops,omitempty"`
}

type ChoiceState string

const (
	ChoiceOpen      ChoiceState = "open"
	ChoicePicked    ChoiceState = "picked"
	ChoiceTyped     ChoiceState = "typed"     // he said something in the conversation instead
	ChoiceDismissed ChoiceState = "dismissed" // he wants to leave it
	ChoiceReplaced  ChoiceState = "replaced"  // by the next question
	ChoiceStopped   ChoiceState = "stopped"   // he stopped what it was about
	ChoiceClosed    ChoiceState = "closed"    // the conversation was put away, or its goal is over
)

func (s *Store) migrateChoices(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS owner_choices(
   id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, session_id TEXT NOT NULL, turn TEXT NOT NULL, message_id TEXT NOT NULL DEFAULT '',
   question TEXT NOT NULL, options_json TEXT NOT NULL, recommended INTEGER NOT NULL DEFAULT -1,
   state TEXT NOT NULL DEFAULT 'open', picked INTEGER NOT NULL DEFAULT -1, via TEXT NOT NULL DEFAULT '', request TEXT NOT NULL DEFAULT '',
   shown INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, ended_at TEXT NOT NULL DEFAULT ''
 );
 CREATE INDEX IF NOT EXISTS idx_owner_choices_thread ON owner_choices(thread_id, created_at);
 CREATE INDEX IF NOT EXISTS idx_owner_choices_turn ON owner_choices(turn);
 CREATE UNIQUE INDEX IF NOT EXISTS idx_owner_choices_open ON owner_choices(thread_id) WHERE state='open';
 CREATE TRIGGER IF NOT EXISTS threads_back_on_choice AFTER INSERT ON owner_choices BEGIN
  UPDATE threads SET archived_at='' WHERE id=NEW.thread_id AND archived_at<>'';
 END;
 CREATE TRIGGER IF NOT EXISTS choices_end_with_thread AFTER UPDATE OF archived_at ON threads WHEN NEW.archived_at<>'' BEGIN
  UPDATE owner_choices SET state='closed', ended_at=strftime('%Y-%m-%dT%H:%M:%f000000Z','now') WHERE thread_id=NEW.id AND state='open';
 END;`)
	if err != nil {
		return fmt.Errorf("create choices: %w", err)
	}
	// Earlier versions called a goal by what he had picked. It goes by its conversation.
	if _, err = s.writer.ExecContext(ctx, `UPDATE missions SET title=picked.name FROM (
  SELECT w.mission_id id, m.content said, t.title name FROM messages m JOIN threads t ON t.id=m.thread_id
  JOIN mission_workspace w ON w.mission_id=t.mission_id OR iif(json_valid(w.control_json),json_extract(w.control_json,'$.thread_id'),'')=t.id
  WHERE m.external_msg_id<>'' AND m.external_msg_id LIKE 'pick\_%' ESCAPE '\' AND m.sender_type='user' AND t.title NOT IN ('',m.content)
 ) picked WHERE missions.id=picked.id AND missions.title=picked.said`); err != nil {
		return fmt.Errorf("name goals that go by a picked option: %w", err)
	}
	return nil
}

func (s *Store) readChoices(ctx context.Context, where string, args ...any) ([]Choice, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT c.id,c.thread_id,c.session_id,c.turn,c.message_id,c.question,c.options_json,c.recommended,c.state,c.picked,c.via,c.request,c.created_at,c.ended_at,t.title,t.mission_id
 FROM owner_choices c JOIN threads t ON t.id=c.thread_id `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Choice
	for rows.Next() {
		var c Choice
		var options, at, ended string
		if err = rows.Scan(&c.ID, &c.Thread, &c.Session, &c.Turn, &c.Message, &c.Question, &options, &c.Recommended, &c.State, &c.Picked, &c.Via, &c.Request, &at, &ended, &c.Title, &c.Mission); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(options), &c.Options); err != nil {
			return nil, err
		}
		c.At, c.Ended = parseTime(at), parseTime(ended)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetChoice(ctx context.Context, id string) (Choice, error) {
	list, err := s.readChoices(ctx, `WHERE c.id=?`, id)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return Choice{}, err
	}
	return list[0], nil
}

// OpenChoices lists the questions that wait for the owner, or the one of a conversation.
func (s *Store) OpenChoices(ctx context.Context, only domain.ThreadID) ([]Choice, error) {
	return s.readChoices(ctx, `WHERE c.state='open' AND (?1='' OR c.thread_id=?1) ORDER BY c.created_at`, only)
}

// ChoicesIn lists all that was ever asked in some conversations.
func (s *Store) ChoicesIn(ctx context.Context, ids ...domain.ThreadID) ([]Choice, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return s.readChoices(ctx, `WHERE c.thread_id IN (SELECT value FROM json_each(?))
 AND NOT EXISTS (SELECT 1 FROM instructions i JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id') WHERE i.id=c.turn AND m.replaced_by<>'') ORDER BY c.created_at`, string(list))
}

// UnsentChoices lists the answers that were given before then and have not gone out.
func (s *Store) UnsentChoices(ctx context.Context, before time.Time) ([]Choice, error) {
	return s.readChoices(ctx, `WHERE c.state='picked' AND c.request<>'' AND c.ended_at<? ORDER BY c.ended_at`, timeText(before))
}

// AskChoice puts a question, in the place of the one that its conversation still had.
// The very same one in the same turn is the one that is there.
func (s *Store) AskChoice(ctx context.Context, c Choice) (Choice, error) {
	before, err := s.OpenChoices(ctx, c.Thread)
	if err != nil {
		return c, err
	}
	for _, b := range before {
		if b.Turn == c.Turn && b.Question == c.Question && b.Recommended == c.Recommended && slices.Equal(b.Options, c.Options) {
			return b, nil
		}
	}
	options, err := json.Marshal(c.Options)
	if err != nil {
		return c, err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return c, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `UPDATE owner_choices SET state='replaced', ended_at=? WHERE thread_id=? AND state='open'`, timeText(c.At), c.Thread); err != nil {
		return c, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO owner_choices(id,thread_id,session_id,turn,message_id,question,options_json,recommended,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		c.ID, c.Thread, c.Session, c.Turn, c.Message, c.Question, string(options), c.Recommended, timeText(c.At)); err != nil {
		return c, err
	}
	if err = tx.Commit(); err != nil {
		return c, err
	}
	return s.GetChoice(ctx, c.ID)
}

// PickChoice keeps what the owner picked, with the answer that is to be sent. It reports
// false for whoever comes second.
func (s *Store) PickChoice(ctx context.Context, id string, option int, via, request string, at time.Time) (bool, error) {
	return changed(s.writer.ExecContext(ctx, `UPDATE owner_choices SET state='picked', picked=?, via=?, request=?, ended_at=? WHERE id=? AND state='open'`, option, via, request, timeText(at), id))
}

// ChoiceSent is for an answer that is in its conversation.
func (s *Store) ChoiceSent(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE owner_choices SET request='' WHERE id=?`, id)
	return err
}

// ReopenChoice asks again, as his answer could not be sent. If there is another question
// by now, that one stands.
func (s *Store) ReopenChoice(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE OR IGNORE owner_choices SET state='open', picked=-1, via='', request='', ended_at='', shown=0 WHERE id=? AND state='picked' AND request<>''`, id)
	return err
}

// EndChoiceByID puts one question away. Its conversation may have another one by then.
func (s *Store) EndChoiceByID(ctx context.Context, id string, state ChoiceState, at time.Time) (bool, error) {
	return changed(s.writer.ExecContext(ctx, `UPDATE owner_choices SET state=?, ended_at=? WHERE id=? AND state='open'`, state, timeText(at), id))
}

// EndChoice puts the question of a conversation away without an answer. It returns none
// if there was none.
func (s *Store) EndChoice(ctx context.Context, tid domain.ThreadID, state ChoiceState, at time.Time) (string, error) {
	var id string
	err := s.writer.QueryRowContext(ctx, `UPDATE owner_choices SET state=?, ended_at=? WHERE thread_id=? AND state='open' RETURNING id`, state, timeText(at), tid).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return id, err
}

// ChoiceCard is a card in Feishu that still asks what has been settled.
type ChoiceCard struct {
	Choice
	Payload string // of its row in the outbox
}

// StaleChoiceCards lists them. A card about several things has no buttons and stays as
// it is.
func (s *Store) StaleChoiceCards(ctx context.Context) ([]ChoiceCard, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT c.id,o.payload_json FROM owner_choices c JOIN outbox o ON o.idempotency_key='notice-'||c.id
 WHERE c.state<>'open' AND c.request='' AND c.shown=0 AND o.status='sent' AND json_extract(o.payload_json,'$.asks')`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ChoiceCard
	for rows.Next() {
		var c ChoiceCard
		if err = rows.Scan(&c.ID, &c.Payload); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Choice, err = s.GetChoice(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ChoiceShown is for a card that says how it ended.
func (s *Store) ChoiceShown(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE owner_choices SET shown=1 WHERE id=? AND state<>'open'`, id)
	return err
}

// EndGoalChoices does the same as EndChoice for all conversations of a goal.
func (s *Store) EndGoalChoices(ctx context.Context, mid domain.MissionID, state ChoiceState, at time.Time) (bool, error) {
	return changed(s.writer.ExecContext(ctx, `UPDATE owner_choices SET state=?, ended_at=? WHERE state='open' AND thread_id IN (SELECT id FROM threads WHERE mission_id=?)`, state, timeText(at), mid))
}
