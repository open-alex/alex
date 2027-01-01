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

// Only current links count. A historical instruction can refer to a conversation
// that has since moved to a different goal. No links means no archive signal.
// Reading the links also covers archives made before the desk existed.
const missionState = `CASE WHEN m.status NOT IN ('completed','archived')
 AND EXISTS(SELECT 1 FROM threads a WHERE a.mission_id=m.id)
 AND NOT EXISTS(SELECT 1 FROM threads a WHERE a.mission_id=m.id AND a.archived_at='')
 THEN 'archived' ELSE m.status END`

const deskClosed = "desk-closed:"

// DeskThread is the last request and whether a reply actually followed it.
// A completed session with no assistant message is still unanswered.
type DeskThread struct {
	ID                          domain.ThreadID
	Mission                     domain.MissionID
	Title, Status               string
	Input, Reply                domain.MessageID
	Verdict                     string
	InputRow                    int64
	At, Asked                   time.Time
	Said                        time.Time        // when the owner himself last spoke there
	Picked                      domain.MessageID // the last request is what he picked in the turn that began with this one
	Answered, Settled, Recorded bool
	Dropped                     bool // settled by putting it aside, not as done

	Part  bool // one of the questions a conversation was split into, which reports to that one
	Begun string
}

// movedAway tells of a sentence x that the owner moved to another conversation.
const movedAway = `x.external_msg_id<>'' AND EXISTS(SELECT 1 FROM routes r WHERE r.message_key=x.external_msg_id AND r.moved_to<>'')`

// passedOn tells of a sentence x that was handed to another conversation and is answered there.
const passedOn = `EXISTS(SELECT 1 FROM system_state p WHERE p.key='` + repeatedKey + `'||x.id)`

// hisWords are what the owner said in a conversation himself, the latest first. What an
// agent, a schedule or the desk said there on his behalf is no sign that he has looked.
const hisWords = `SELECT x.created_at FROM messages x JOIN system_state o ON o.key='owner-word:'||x.id AND o.value<>''
 WHERE x.thread_id=t.id AND x.sender_type='user' AND x.recalled=0 AND x.replaced_by='' AND NOT (` + movedAway + `) ORDER BY x.rowid DESC LIMIT 1`

// onlyPart tells of a conversation that answers one of several questions for another one,
// unless the owner has gone on in it. Its answer is for that conversation.
const onlyPart = `(EXISTS(SELECT 1 FROM messages x WHERE x.thread_id=t.id AND x.sender_type='system' AND x.sender_id='hub-control'
 AND x.external_msg_id GLOB 'parallel:*:[0-3]') AND NOT EXISTS(` + hisWords + `))`

const lastRequest = `SELECT x.rowid FROM messages x WHERE x.thread_id=t.id AND x.recalled=0 AND x.replaced_by='' AND NOT (` + movedAway + `)
 AND (x.sender_type='user' AND x.sender_id NOT IN ('handoff','trigger')
 OR x.sender_type='system' AND x.sender_id='hub-control' AND x.external_msg_id LIKE 'desk:%')
 ORDER BY x.rowid DESC LIMIT 1`

// lastAsked falls back to what a schedule or Alex itself said, where the owner
// said nothing. In his own conversations their words never stand for his.
const lastAsked = `coalesce((` + lastRequest + `),(SELECT x.rowid FROM messages x WHERE x.thread_id=t.id
 AND x.recalled=0 AND x.replaced_by='' AND x.sender_type IN ('user','system') ORDER BY x.rowid DESC LIMIT 1))`

// DeskOthers has the last request of conversations that DeskThreads leaves out.
func (s *Store) DeskOthers(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]DeskThread, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT t.id,q.id,EXISTS(SELECT 1 FROM system_state WHERE key='desk-answer:'||q.id),`+onlyPart+`,t.begun_by
 FROM threads t JOIN messages q ON q.rowid=`+lastAsked+` WHERE t.id IN (SELECT value FROM json_each(?)) AND `+hisOwn, string(list))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.ThreadID]DeskThread{}
	for rows.Next() {
		var t DeskThread
		if err := rows.Scan(&t.ID, &t.Input, &t.Settled, &t.Part, &t.Begun); err != nil {
			return nil, err
		}
		out[t.ID] = t
	}
	return out, rows.Err()
}

func (s *Store) DeskThreads(ctx context.Context) ([]DeskThread, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT t.id,t.mission_id,t.title,t.status,t.updated_at,coalesce(q.id,''),coalesce(q.rowid,0),coalesce(q.created_at,''),
 EXISTS(SELECT 1 FROM messages a WHERE a.thread_id=t.id AND a.rowid>q.rowid AND a.sender_type='assistant' AND a.unfinished=0 AND a.recalled=0 AND a.replaced_by='' AND (trim(a.content)<>'' OR a.attachments_json NOT IN ('','[]','null'))),
 EXISTS(SELECT 1 FROM system_state WHERE key='desk-answer:'||q.id)
 OR EXISTS(SELECT 1 FROM results r WHERE r.thread_id=t.id AND r.closed<>''
 AND (r.message_id=q.id OR EXISTS(SELECT 1 FROM products p WHERE p.result_id=r.id AND p.message_id=q.id))),
 EXISTS(SELECT 1 FROM system_state WHERE key='desk-answer:'||q.id AND value='shelve')
 OR EXISTS(SELECT 1 FROM results r WHERE r.thread_id=t.id AND r.closed='dropped'
 AND (r.message_id=q.id OR EXISTS(SELECT 1 FROM products p WHERE p.result_id=r.id AND p.message_id=q.id))),
 EXISTS(SELECT 1 FROM desk_remainders d WHERE d.input=q.id AND d.thread_id=t.id AND (d.kind<>'missing' OR d.closed<>'')),coalesce(v.choice,''),coalesce(v.reply,''),
 coalesce((`+hisWords+`),''),
 CASE WHEN q.external_msg_id LIKE 'pick\_%' ESCAPE '\' THEN coalesce((SELECT c.message_id FROM owner_choices c WHERE c.thread_id=t.id AND c.state='picked' ORDER BY c.ended_at DESC LIMIT 1),'') ELSE '' END
 FROM threads t LEFT JOIN messages q ON q.rowid=(`+lastRequest+`)
 LEFT JOIN desk_verdicts v ON v.input=q.id AND EXISTS(SELECT 1 FROM messages a WHERE a.id=v.reply AND a.thread_id=t.id AND a.recalled=0 AND a.replaced_by='')
 WHERE t.archived_at='' AND `+hisOwn+` AND (t.mission_id<>'' OR q.id IS NOT NULL AND
 (t.begun_by='owner' OR EXISTS(SELECT 1 FROM desk_tasks d WHERE d.thread_id=t.id) OR EXISTS(SELECT 1 FROM system_state WHERE key='owner-word:'||q.id))
 AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='history-thread:'||t.id))
 ORDER BY rtrim(t.updated_at,'Z') DESC,t.rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []DeskThread
	for rows.Next() {
		var t DeskThread
		var at, asked, said string
		if err := rows.Scan(&t.ID, &t.Mission, &t.Title, &t.Status, &at, &t.Input, &t.InputRow, &asked, &t.Answered, &t.Settled, &t.Dropped, &t.Recorded, &t.Verdict, &t.Reply, &said, &t.Picked); err != nil {
			return nil, err
		}
		t.At, t.Asked, t.Said = parseTime(at), parseTime(asked), parseTime(said)
		out = append(out, t)
	}
	return out, rows.Err()
}

// SettleThread binds the owner's decision to the request on screen. A new
// message needs no cleanup and an old tab cannot settle the new request.
func (s *Store) SettleThread(ctx context.Context, id domain.ThreadID, input domain.MessageID, action string) error {
	if input == "" || action != "complete" && action != "shelve" {
		return ErrStaleControl
	}
	res, err := s.writer.ExecContext(ctx, `INSERT INTO system_state(key,value)
 SELECT 'desk-answer:'||q.id,? FROM threads t JOIN messages q ON q.rowid=`+lastAsked+`
 WHERE t.id=? AND q.id=? AND t.archived_at='' AND t.mission_id='' AND `+hisOwn+`
 AND t.slot_state IN ('idle','released') AND t.status NOT IN ('running','starting','queued','waiting_approval')
 AND NOT EXISTS(SELECT 1 FROM approvals WHERE thread_id=t.id AND status='pending')
 ON CONFLICT(key) DO UPDATE SET value=excluded.value`, action, id, input)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return say.Errorf("事项已变更，请刷新页面")
	}
	return nil
}

// A closure awaiting a new message holds its timestamp alone. Once reopened,
// qualify that timestamp with the revision it was accepted for. Another
// close replaces the marker, and a revised goal never inherits acceptance.
func (s *Store) CompletedBeforeResume(ctx context.Context, m domain.Mission) (time.Time, error) {
	marker, err := s.GetSystemState(ctx, deskClosed+string(m.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	at, ok := strings.CutPrefix(marker, string(m.CurrentRevisionID)+":")
	if !ok {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, at)
}

// Only an explicit desk closure can be undone this way. In particular, a
// deleted mission and an automatically retired helper goal stay closed.
func (s *Store) ResumeDeskMission(ctx context.Context, mid domain.MissionID, tid domain.ThreadID, msg domain.MessageID) (bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var rev int
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT m.current_revision_no,coalesce(w.control_json,'') FROM missions m
 JOIN system_state d ON d.key=?||m.id AND d.value=m.updated_at
 JOIN threads t ON t.mission_id=m.id JOIN messages q ON q.thread_id=t.id
 LEFT JOIN mission_workspace w ON w.mission_id=m.id
 WHERE m.id=? AND t.id=? AND q.id=? AND m.status IN ('archived','completed')
 AND rtrim(q.created_at,'Z')>rtrim(m.updated_at,'Z')`, deskClosed, mid, tid, msg).Scan(&rev, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	state, err := ParseControl(raw)
	if err != nil {
		return false, err
	}
	// Only "complete" is an acceptance. Setting work aside also reopens
	// on new words but must never be reported as a previous completion.
	if _, err = tx.ExecContext(ctx, `UPDATE system_state SET value=m.current_revision_id||':'||value
 FROM missions m WHERE key=? AND m.id=? AND m.status='completed'`, deskClosed+string(mid), mid); err != nil {
		return false, err
	}
	now := time.Now()
	if _, err = tx.ExecContext(ctx, `UPDATE mission_workspace SET control_json=? WHERE mission_id=?`, state.Resumed(rev, now, now.Add(StallAfter)), mid); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE missions SET status='active', updated_at=? WHERE id=?`, nowRFC3339(), mid); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
