package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// ownerWordKey marks a message whose sender the Hub verified as the owner when
// it arrived. Nobody can set it from outside, and it outlives a restart.
func ownerWordKey(id domain.MessageID) string { return "owner-word:" + string(id) }

// MarkOwnerWord records through which entry the owner said a sentence, and which
// Feishu account proved that it was him. A page needs none.
func (s *Store) MarkOwnerWord(ctx context.Context, id domain.MessageID, entry, account string) error {
	return s.SetSystemState(ctx, ownerWordKey(id), strings.TrimSpace(entry+" "+account))
}

// IsOwnerWord tells whether a message has that mark.
func (s *Store) IsOwnerWord(ctx context.Context, id domain.MessageID) (bool, error) {
	v, err := s.GetSystemState(ctx, ownerWordKey(id))
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return v != "", err
}

// LastOwnerWord is where the owner last said something in a conversation, and the
// Feishu account that proved it.
func (s *Store) LastOwnerWord(ctx context.Context, id domain.ThreadID) (entry, account string, err error) {
	var word string
	err = s.reader.QueryRowContext(ctx, `SELECT o.value FROM messages m JOIN system_state o ON o.key='owner-word:'||m.id
 WHERE m.thread_id=? ORDER BY m.rowid DESC LIMIT 1`, string(id)).Scan(&word)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	entry, account, _ = strings.Cut(word, " ")
	return entry, account, err
}

// AskedBy is the Feishu account that proved a turn to be the owner's. It is empty
// for what he says on a page, for others and for what Alex does by itself.
func (s *Store) AskedBy(ctx context.Context, turn string) (string, error) {
	var word string
	err := s.reader.QueryRowContext(ctx, `SELECT value FROM system_state WHERE key='owner-word:'||(SELECT json_extract(item,'$.input_message_id') FROM instructions WHERE id=?)`, turn).Scan(&word)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	_, account, _ := strings.Cut(word, " ")
	return account, err
}

// SpokenTurn is the turn a session is in and the sentence it works for.
type SpokenTurn struct {
	Command   string // the instruction, as in instructions.id
	ProjectID string
	Scope     string
	Message   domain.MessageID
	Text      string
	Picked    bool     // it is one of the ways a model offered him, see Saying
	Entry     string   // where the owner said it; empty unless the owner began the turn and said its latest sentence
	Accounts  []string // the Feishu accounts that proved it was him; one may not be his any more
	Proved    bool     // see MissionMailboxItem
}

// SpokenTurn finds the sentence behind whatever a session does right now. A
// turn another executor took over belongs to the sentence it was begun with, and
// what was said while it runs belongs to it too, unless it was moved to another
// conversation since. sql.ErrNoRows means no turn is running there.
func (s *Store) SpokenTurn(ctx context.Context, session domain.SessionID) (SpokenTurn, error) {
	var t SpokenTurn
	var begun, latest string
	err := s.reader.QueryRowContext(ctx, `SELECT i.id, i.project_id, coalesce(json_extract(i.item,'$.project_scope'),''),
  coalesce(begun.value,''), coalesce(m.id,''), coalesce(m.content,''), coalesce(latest.value,''), coalesce(json_extract(i.item,'$.proved'),0),coalesce(m.external_msg_id LIKE 'pick\_%' ESCAPE '\',0)
 FROM instructions i
 LEFT JOIN system_state begun ON begun.key='owner-word:'||json_extract(i.item,'$.input_message_id')
 LEFT JOIN messages m ON m.recalled=0 AND m.rowid=(SELECT MAX(u.rowid) FROM messages u
   WHERE u.thread_id=json_extract(i.item,'$.thread_id') AND u.sender_type='user' AND u.sender_id<>'handoff'
   AND NOT EXISTS(SELECT 1 FROM instructions n WHERE n.rowid>i.rowid AND json_extract(n.item,'$.input_message_id')=u.id)
   AND NOT EXISTS(SELECT 1 FROM routes r WHERE r.message_key=u.external_msg_id AND u.external_msg_id<>'' AND r.moved_to<>''))
 LEFT JOIN system_state latest ON latest.key='owner-word:'||m.id
 WHERE i.session_id=? AND i.delivery='sent' AND i.status='in_flight' ORDER BY i.rowid DESC LIMIT 1`, string(session)).
		Scan(&t.Command, &t.ProjectID, &t.Scope, &begun, &t.Message, &t.Text, &latest, &t.Proved, &t.Picked)
	if begun != "" {
		t.Entry, _, _ = strings.Cut(latest, " ")
	}
	for _, word := range []string{begun, latest} {
		if _, account, _ := strings.Cut(word, " "); account != "" {
			t.Accounts = append(t.Accounts, account)
		}
	}
	return t, err
}

// TurnProved tells whether the latest turn that a session has begun surely came of the
// owner's own doing.
func (s *Store) TurnProved(ctx context.Context, session domain.SessionID) (yes bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT coalesce(json_extract(item,'$.proved'),0) FROM instructions
 WHERE session_id=? AND delivery NOT IN ('','queued') ORDER BY rowid DESC LIMIT 1`, string(session)).Scan(&yes)
	return yes, err
}

// OwnerRequest is what one sentence of the owner made Alex do, once.
type OwnerRequest struct {
	Receipt   string           `json:"receipt"`
	ReceiptID domain.MessageID `json:"receipt_id,omitempty"` // a wait's receipt, not a copy of the sentence
	Mission   domain.MissionID `json:"mission_id,omitempty"`
	Wait      domain.TriggerID `json:"wait_id,omitempty"`
	Project   string           `json:"project_id,omitempty"`

	Schedule domain.TriggerID `json:"schedule_id,omitempty"`
}

// OwnerSaid tells whether the owner said exactly this in a conversation.
func (s *Store) OwnerSaid(ctx context.Context, tid domain.ThreadID, words string) (said bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages m JOIN system_state o ON o.key='owner-word:'||m.id
 WHERE m.thread_id=? AND m.sender_type='user' AND m.recalled=0 AND instr(m.content,?)>0)`, string(tid), words).Scan(&said)
	return said, err
}

var (
	// ErrOwnerRequestDone comes with the first result.
	ErrOwnerRequestDone = say.Errorf("这句话要办的事已经办过")
	// ErrOwnerRequestOpen means an earlier attempt neither finished nor failed.
	ErrOwnerRequestOpen = say.Errorf("同一句话的同一件事正在办，或者中途断了，结果还没确认")
)

func ownerRequestKey(id domain.MessageID, action string) string {
	return "owner-request:" + string(id) + ":" + action
}

// ClaimOwnerRequest takes an action of a sentence before anything is done for
// it. A repeat, from a retry or from another executor, gets what came of it.
func (s *Store) ClaimOwnerRequest(ctx context.Context, id domain.MessageID, action string) (OwnerRequest, error) {
	var done OwnerRequest
	res, err := s.writer.ExecContext(ctx, `INSERT INTO system_state(key,value) VALUES(?,'') ON CONFLICT(key) DO NOTHING`, ownerRequestKey(id, action))
	if err != nil {
		return done, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return done, nil
	}
	raw, err := s.GetSystemState(ctx, ownerRequestKey(id, action))
	switch {
	case errors.Is(err, sql.ErrNoRows) || err == nil && raw == "":
		return done, ErrOwnerRequestOpen
	case err != nil:
		return done, err
	}
	if err := json.Unmarshal([]byte(raw), &done); err != nil {
		return done, err
	}
	return done, ErrOwnerRequestDone
}

// ReclaimOwnerRequest takes it once more because the schedule that came of it is gone.
func (s *Store) ReclaimOwnerRequest(ctx context.Context, id domain.MessageID, action string, gone domain.TriggerID) error {
	res, err := s.writer.ExecContext(ctx, `UPDATE system_state SET value='' WHERE key=? AND value<>'' AND json_extract(value,'$.schedule_id')=?`, ownerRequestKey(id, action), gone)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrOwnerRequestOpen // somebody was faster
	}
	return nil
}

func (s *Store) FinishOwnerRequest(ctx context.Context, id domain.MessageID, action string, r OwnerRequest) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.SetSystemState(ctx, ownerRequestKey(id, action), string(raw))
}

// WaitAsked finds the sentence in which the owner asked for a wait, where he said it,
// and the Feishu account that proved it if one did. All are empty if nobody can say
// that he did.
func (s *Store) WaitAsked(ctx context.Context, id domain.TriggerID) (msg domain.MessageID, entry, account string, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT substr(w.key,12), w.value FROM system_state r
 JOIN system_state w ON w.key='owner-word:'||substr(r.key,15,instr(substr(r.key,15),':')-1)
 WHERE r.key GLOB 'owner-request:*' AND r.value<>'' AND json_extract(r.value,'$.wait_id')=? LIMIT 1`, string(id)).Scan(&msg, &entry)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	entry, account, _ = strings.Cut(entry, " ")
	return msg, entry, account, err
}

// WaitOrigin links the registered action to the actual message. The text
// is read only for the owner and never copied into the persistent receipt.
type WaitOrigin struct {
	Message  domain.MessageID `json:"message_id"`
	Receipt  domain.MessageID `json:"receipt_id,omitempty"`
	Thread   domain.ThreadID  `json:"-"`
	Account  string           `json:"-"`
	Text     string           `json:"text,omitempty"`
	Recalled bool             `json:"recalled,omitempty"`
	Action   string           `json:"action"`
}

// WaitOrigins reads the same durable links as WaitAsked in one pass. Ignore
// page-created waits (no user message) and never guess from nearby messages.
// Extending an existing wait must not replace its original instruction.
func (s *Store) WaitOrigins(ctx context.Context, of ...domain.TriggerID) (map[domain.TriggerID]*WaitOrigin, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT t.id, m.id, m.thread_id, w.value,
 coalesce(json_extract(r.value,'$.receipt_id'),''), m.recalled,
 CASE WHEN m.recalled=0 THEN m.content ELSE '' END, t.prompt
 FROM system_state r
 JOIN triggers t ON t.id=json_extract(CASE WHEN json_valid(r.value) THEN r.value END,'$.wait_id') AND t.kind='condition'
 JOIN messages m ON m.id=substr(r.key,15,instr(substr(r.key,15),':')-1) AND m.sender_type='user'
  AND m.thread_id=json_extract(CASE WHEN json_valid(t.schedule_expr) THEN t.schedule_expr END,'$.thread_id')
 JOIN system_state w ON w.key='owner-word:'||m.id AND w.value<>''
 WHERE r.key GLOB 'owner-request:*' AND (r.key GLOB '*:wait' OR r.key GLOB '*:wait.*' OR r.key GLOB '*:extend_wait')
 AND t.id IN (SELECT value FROM json_each(?)) ORDER BY r.rowid`, jsonList(of))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	found := make(map[domain.TriggerID]*WaitOrigin)
	for rows.Next() {
		var id domain.TriggerID
		var origin WaitOrigin
		var word string
		if err := rows.Scan(&id, &origin.Message, &origin.Thread, &word, &origin.Receipt, &origin.Recalled, &origin.Text, &origin.Action); err != nil {
			return nil, err
		}
		if found[id] != nil {
			continue
		}
		_, origin.Account, _ = strings.Cut(word, " ")
		found[id] = &origin
	}
	return found, rows.Err()
}

// WaitSetIn tells whether a wait was registered in a turn, for something the owner
// said there or by a wake that puts the same thing off again.
func (s *Store) WaitSetIn(ctx context.Context, id domain.TriggerID, command string) (yes bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM system_state r JOIN instructions i ON i.id=?2
 WHERE r.key GLOB 'owner-request:*' AND r.value<>'' AND json_extract(r.value,'$.wait_id')=?1 AND (r.key GLOB '*:wait.'||?2
  OR (SELECT rowid FROM messages WHERE id=substr(r.key,15,instr(substr(r.key,15),':')-1)) >= (SELECT rowid FROM messages WHERE id=json_extract(i.item,'$.input_message_id'))))`,
		string(id), command).Scan(&yes)
	return yes, err
}

// SpokeSince tells whether an executor has said anything in a conversation since then.
func (s *Store) SpokeSince(ctx context.Context, tid domain.ThreadID, at time.Time) (yes bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE thread_id=? AND sender_type='assistant' AND recalled=0 AND julianday(created_at)>=julianday(?))`,
		string(tid), at.UTC().Format(time.RFC3339Nano)).Scan(&yes)
	return yes, err
}

// WaitBehind names the wait whose end set a turn off, if one did.
func (s *Store) WaitBehind(ctx context.Context, command string) (id domain.TriggerID, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT coalesce(json_extract(item,'$.wait_id'),'') FROM instructions
 WHERE id=? AND source='mission' AND json_extract(item,'$.author_id')='condition'`, command).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return id, err
}

// ReleaseOwnerRequest is for an action that was refused and changed nothing.
func (s *Store) ReleaseOwnerRequest(ctx context.Context, id domain.MessageID, action string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM system_state WHERE key=? AND value=''`, ownerRequestKey(id, action))
	return err
}

// LinkRunningTurn moves a conversation into a mission while a turn runs in it.
// With a command, that turn counts as the mission's own work. scope is the stamp
// its project observation gets, if it has one.
func (s *Store) LinkRunningTurn(ctx context.Context, mid domain.MissionID, tid domain.ThreadID, command, scope string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := linkRunningTurn(ctx, tx, mid, tid, command, scope); err != nil {
		return err
	}
	return tx.Commit()
}

func linkRunningTurn(ctx context.Context, tx *sql.Tx, mid domain.MissionID, tid domain.ThreadID, command, scope string) error {
	was, err := goalOf(ctx, tx, tid)
	if err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, `UPDATE threads SET mission_id=?1 WHERE id=?2 AND (mission_id IN ('',?1) OR EXISTS(SELECT 1 FROM missions WHERE id=threads.mission_id AND status IN ('archived','completed')))
 AND EXISTS(SELECT 1 FROM missions WHERE id=?1 AND agent_id=threads.agent_id AND status NOT IN ('archived','completed'))
 AND EXISTS(SELECT 1 FROM chats WHERE id=threads.chat_id AND trust_domain='owner')`, string(mid), string(tid))
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return say.Errorf("这条对话已经属于另一个事项")
	}
	if err := joinGoal(ctx, tx, was, mid, tid); err != nil {
		return err
	}
	// What this turn has made already was made for it as well.
	if _, err := tx.ExecContext(ctx, `UPDATE results SET mission_id=?1 WHERE thread_id=?2 AND mission_id='' AND closed=''
 AND EXISTS(SELECT 1 FROM products p WHERE p.result_id=results.id AND p.thread_id=?2 AND p.message_id<>'' AND p.message_id=(SELECT id FROM messages WHERE thread_id=?2 AND sender_type='user' AND recalled=0 ORDER BY rowid DESC LIMIT 1))`, string(mid), string(tid)); err != nil {
		return err
	}
	if command == "" {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE instructions SET mission_id=?1, updated_at=?4,
  item=json_set(item,'$.mission_id',?1,'$.project_scope',CASE WHEN coalesce(json_extract(item,'$.project_scope'),'')='' THEN '' ELSE ?5 END)
 WHERE id=?2 AND source='chat' AND delivery='sent' AND json_extract(item,'$.thread_id')=?3`, string(mid), command, string(tid), nowRFC3339(), scope)
	return err
}

// StampTurn notes that a running turn works for its goal as that stands now, unless
// something else has changed that since.
func (s *Store) StampTurn(ctx context.Context, t SpokenTurn, scope string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE instructions SET item=json_set(item,'$.project_scope',?), updated_at=?
 WHERE id=? AND delivery='sent' AND status='in_flight' AND json_extract(item,'$.project_scope')=?`, scope, nowRFC3339(), t.Command, t.Scope)
	return err
}

// SetCoverage makes a conversation the place where the owner handed work over.
func (s *Store) SetCoverage(ctx context.Context, id domain.ThreadID, coverage json.RawMessage) error {
	return s.SetSystemState(ctx, coverageKey(id), string(coverage))
}

// LastWait is the condition a mission waited for most recently. met tells
// whether it came true, as opposed to being cancelled or replaced.
func (s *Store) LastWait(ctx context.Context, mid domain.MissionID) (tr domain.Trigger, met bool, err error) {
	var id string
	if err = s.reader.QueryRowContext(ctx, `SELECT id FROM triggers WHERE mission_id=? AND kind='condition' ORDER BY rowid DESC LIMIT 1`, string(mid)).Scan(&id); err != nil {
		return tr, false, err
	}
	if tr, err = s.GetTrigger(ctx, domain.TriggerID(id)); err != nil {
		return tr, false, err
	}
	replaced, err := s.IntervenedWaits(ctx, tr.ID)
	return tr, tr.RunCount > 0 && !replaced[tr.ID], err
}

// IsWait tells whether a mission's goal is only what a wait of it was to do. Later waits
// there say something else, and the goal is still no more than the first one.
func (s *Store) IsWait(ctx context.Context, mid domain.MissionID, goal string) (yes bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM triggers WHERE mission_id=? AND kind='condition' AND prompt=?)`, string(mid), goal).Scan(&yes)
	return yes, err
}

// StoppedInItsTurn tells whether what a mission waited for has come, and he has stopped what
// began then and nothing has been answered in the conversation since.
func (s *Store) StoppedInItsTurn(ctx context.Context, mid domain.MissionID, tid domain.ThreadID, but string) (yes bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT
 COALESCE((SELECT i.status FROM instructions i WHERE json_extract(i.item,'$.wait_id')=(SELECT id FROM triggers WHERE mission_id=?1 AND kind='condition' ORDER BY rowid DESC LIMIT 1) ORDER BY i.rowid DESC LIMIT 1),'')='interrupted'
 AND COALESCE((SELECT i.status FROM instructions i JOIN sessions s ON s.id=i.session_id WHERE s.thread_id=?2 AND i.delivery<>'' AND i.id<>?3 ORDER BY i.rowid DESC LIMIT 1),'')='interrupted'`,
		string(mid), string(tid), but).Scan(&yes)
	return yes, err
}

// BegunByLastWait tells whether a turn is the one that began when what a mission waited for
// last had come, or came after it.
func (s *Store) BegunByLastWait(ctx context.Context, mid domain.MissionID, turn string) (yes bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COALESCE((SELECT rowid FROM instructions WHERE id=?2)>=(SELECT MIN(rowid) FROM instructions
 WHERE json_extract(item,'$.wait_id')=(SELECT id FROM triggers WHERE mission_id=?1 AND kind='condition' ORDER BY rowid DESC LIMIT 1)),0)`, string(mid), turn).Scan(&yes)
	return yes, err
}
