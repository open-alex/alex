package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Execution timestamps are still needed to attribute answers and tool runs.
// Only the two reading views use the earlier arrival time of a queued input.
const shownAt = "coalesce(received_at,created_at)"
const shownKey = "rtrim(" + shownAt + ",'Z')"

func (s *Store) migrateTimeline(ctx context.Context) error {
	if err := s.ensureColumn(ctx, "messages", "compaction", "ALTER TABLE messages ADD COLUMN compaction TEXT"); err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "messages", "received_at", "ALTER TABLE messages ADD COLUMN received_at TEXT"); err != nil {
		return err
	}
	_, err := s.writer.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_message_shown ON messages(`+shownKey+`);
 CREATE TABLE IF NOT EXISTS draft_cuts(
   message TEXT PRIMARY KEY, thread TEXT NOT NULL, part TEXT NOT NULL, letters INTEGER NOT NULL);
 CREATE INDEX IF NOT EXISTS idx_cut_thread ON draft_cuts(thread);
 CREATE INDEX IF NOT EXISTS idx_cut_part ON draft_cuts(part);
 CREATE TRIGGER IF NOT EXISTS remember_visible_draft AFTER INSERT ON instructions
 WHEN new.source='followup' AND new.status='held' AND json_extract(new.item,'$.again') IS NULL
 BEGIN
   INSERT OR IGNORE INTO draft_cuts(message,thread,part,letters)
   SELECT json_extract(new.item,'$.message'),thread_id,id,sum(length(text)) FROM drafts
   WHERE thread_id=json_extract(new.item,'$.thread_id')
   GROUP BY thread_id,id ORDER BY max(created_at) DESC LIMIT 1;
 END;
 CREATE INDEX IF NOT EXISTS idx_followup_message ON instructions(json_extract(item,'$.message')) WHERE source='followup';
 UPDATE messages SET received_at=json_extract(i.item,'$.enqueued_at')
 FROM instructions i WHERE i.source='followup' AND i.status='sent' AND messages.id=json_extract(i.item,'$.message')
 AND messages.thread_id=json_extract(i.item,'$.thread_id') AND messages.received_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='timeline-arrivals');
 INSERT OR IGNORE INTO system_state(key,value) VALUES('timeline-arrivals','1');`)
	return err
}

// Spot is a stable cursor. Row breaks ties at the same display time.
type Spot struct {
	Row      int64
	ID       domain.MessageID
	ThreadID domain.ThreadID
	At       time.Time
}

// shownKinds are the senders whose messages the timeline may show. What an
// executor was told, and what it did in between, are not among them.
const shownKinds = `(m.sender_type='user' AND m.sender_id<>'handoff' OR m.sender_type='assistant'
 OR m.sender_type='system' AND (m.sender_id IN ('hub-receipt','hub-news','` + CompactedSender + `','` + ResultSender + `','hub-interrupted') OR m.content LIKE '[error%'))`

// SpotsBefore goes back from one message to the ones that came before it, the latest
// first, in all conversations or only in some. Zero stands for the end. Those of other
// people are left out.
func (s *Store) SpotsBefore(ctx context.Context, row int64, limit int, only []domain.ThreadID, desk domain.ThreadID) ([]Spot, error) {
	key := "~"
	if row != 0 {
		if err := s.reader.QueryRowContext(ctx, `SELECT coalesce((SELECT `+shownKey+` FROM messages WHERE rowid>=? ORDER BY rowid LIMIT 1),'~')`, row).Scan(&key); err != nil {
			return nil, err
		}
	}
	list, err := json.Marshal(only)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT m.rowid,m.id,m.thread_id,coalesce(m.received_at,m.created_at) FROM messages m CROSS JOIN threads t ON t.id=m.thread_id CROSS JOIN chats c ON c.id=t.chat_id
 WHERE (rtrim(coalesce(m.received_at,m.created_at),'Z'),m.rowid)<(?5,?1) AND (?2='null' OR m.thread_id IN (SELECT value FROM json_each(?2))) AND m.recalled=0 AND (`+shownKinds+` OR m.thread_id=?4 AND m.sender_id IN ('hub-control','`+UndeliveredSender+`')) AND c.trust_domain NOT LIKE 'ext:%' ORDER BY rtrim(coalesce(m.received_at,m.created_at),'Z') DESC,m.rowid DESC LIMIT ?3`, row, string(list), limit, desk, key)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Spot
	for rows.Next() {
		var one Spot
		var at string
		if err = rows.Scan(&one.Row, &one.ID, &one.ThreadID, &at); err != nil {
			return nil, err
		}
		one.At = parseTime(at)
		out = append(out, one)
	}
	return out, rows.Err()
}

// Talk is a conversation as the timeline goes through it.
type Talk struct {
	domain.Thread
	// Known conversation-page inputs, including followups heard mid-turn.
	// Missing provenance on older messages leaves them on the home page.
	ChatPage map[domain.MessageID]bool
	Lines    []TalkLine
	Turns    []TalkTurn
}

// TalkLine is a message without its text.
type TalkLine struct {
	Spot
	Session     domain.SessionID
	Kind, By    string
	Key         string // what its sender calls it
	Half        bool   // the answer broke off
	Broke       bool   // it tells what went wrong
	Gone        bool   // taken back, taken elsewhere by the owner, or shown in another conversation
	Word        string // the entry, if the owner is proved to have said it
	Who         string // said it, see noteSpeaker
	Scheduled   bool   // a settled result, or the report in the original conversation
	Transferred bool   // shown at the original queue position
	AtDesk      bool   // said to a main conversation, which may since have been archived
	Domain      bool   // on the page he opens from outside
	Told        string // what Alex answered that is no message of the conversation
}

// TalkTurn is one time an executor was asked, the earliest first.
type TalkTurn struct {
	DeskWork bool // this turn left the front desk to work on the owner's request
	Quiet    bool // Alex began it at the desk, and nothing was new, see FoundNothing
	ID       string
	Session  domain.SessionID
	Input    domain.MessageID // the sentence that began it
	Reply    domain.MessageID
	Last     int // see LinkChatReply
	Delivery string
	Began    time.Time          // zero if nobody noted it
	Ended    time.Time          // unless it still goes on
	Files    []byte             // what it changed, see NoteFiles
	Heard    []domain.MessageID // what else it was told
}

// Some messages (such as a stop and its receipt) have no instruction
// carrying FromChatPage. Record their origin independently of the turn.
const fromChatPageKey = "from-chat-page:"

func (s *Store) MarkFromChatPage(ctx context.Context, id domain.MessageID) error {
	return s.SetSystemState(ctx, fromChatPageKey+string(id), "1")
}

const fromDomainKey = "from-domain:"

// MarkFromDomain keeps that a sentence came from the owner's page opened from outside.
func (s *Store) MarkFromDomain(ctx context.Context, id domain.MessageID) error {
	return s.SetSystemState(ctx, fromDomainKey+string(id), "1")
}

const toldKey = "told:"

// MarkTold keeps what the owner was told about a sentence, where his conversation
// says it in another way: that it stopped something, or that he took its turn over
// in a terminal.
func (s *Store) MarkTold(ctx context.Context, id domain.MessageID, text string) error {
	return s.SetSystemState(ctx, toldKey+string(id), text)
}

const repeatedKey = "repeats:"

// MarkRepeated is for a sentence that stands in several conversations because it
// was about all of them. The timeline shows it once, with the one answer it got.
// What came of a change is marked the same way, see ChangeControl.
func (s *Store) MarkRepeated(ctx context.Context, id domain.MessageID) error {
	if id == "" {
		return nil
	}
	return s.SetSystemState(ctx, repeatedKey+string(id), "1")
}

// Repeated tells whether a sentence is shown elsewhere than where it stands.
func (s *Store) Repeated(ctx context.Context, id domain.MessageID) bool {
	v, err := s.GetSystemState(ctx, repeatedKey+string(id))
	return err == nil && v != ""
}

// Talks reads the conversations a page of the timeline touches. A run of a schedule
// appears once it has a result to show, or if the owner spoke there.
func (s *Store) Talks(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]*Talk, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	threads, err := s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads WHERE id IN (SELECT value FROM json_each(?))
 AND (chat_id NOT IN (SELECT id FROM chats WHERE channel='trigger') OR EXISTS(SELECT 1 FROM messages WHERE thread_id=threads.id AND sender_type='user' AND sender_id IN ('web','feishu'))
 OR EXISTS(SELECT 1 FROM messages m JOIN system_state r ON r.key='`+ScheduledReplyKey+`'||m.id AND r.value='shown' WHERE m.thread_id=threads.id))`, string(list))
	if err != nil {
		return nil, err
	}
	out := make(map[domain.ThreadID]*Talk, len(threads))
	ids = ids[:0:0]
	for _, th := range threads {
		out[th.ID], ids = &Talk{Thread: th, ChatPage: map[domain.MessageID]bool{}}, append(ids, th.ID)
	}
	if list, err = json.Marshal(ids); err != nil || len(ids) == 0 {
		return out, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT m.rowid,m.id,m.thread_id,m.created_at,m.session_id,m.sender_type,m.sender_id,m.external_msg_id,m.unfinished,m.sender_type='system' AND m.content LIKE '[error%',
 m.recalled OR m.sender_type='user' AND m.external_msg_id<>'' AND EXISTS(SELECT 1 FROM routes r WHERE r.message_key=m.external_msg_id AND r.moved_to<>'')
  OR m.sender_type IN ('user','system') AND EXISTS(SELECT 1 FROM system_state WHERE key='`+repeatedKey+`'||m.id),
 CASE m.sender_type WHEN 'user' THEN coalesce((SELECT value FROM system_state WHERE key='owner-word:'||m.id),'') ELSE '' END,
 CASE m.sender_type WHEN 'user' THEN coalesce((SELECT value FROM system_state WHERE key='said-by:'||m.id),'') ELSE '' END,
 m.sender_type='user' AND EXISTS(SELECT 1 FROM system_state WHERE key='`+fromDomainKey+`'||m.id),
 m.sender_type='user' AND EXISTS(SELECT 1 FROM system_state WHERE key='`+fromChatPageKey+`'||m.id),
 m.sender_type='user' AND m.external_msg_id<>'' AND EXISTS(SELECT 1 FROM desk_events WHERE key='said:'||m.external_msg_id),
 m.sender_type='user' AND m.external_msg_id LIKE 'apart:%' AND EXISTS(SELECT 1 FROM instructions i WHERE i.id=substr(m.external_msg_id,7) AND i.source='followup' AND i.status='apart' AND json_extract(i.item,'$.moved_to')=m.thread_id),
 (m.sender_type='assistant' OR m.sender_id='hub-news') AND EXISTS(SELECT 1 FROM system_state WHERE key='`+ScheduledReplyKey+`'||m.id AND value='shown'),
 CASE m.sender_type WHEN 'user' THEN coalesce((SELECT value FROM system_state WHERE key='`+toldKey+`'||m.id),'') ELSE '' END
 FROM messages m WHERE m.thread_id IN (SELECT value FROM json_each(?)) AND (`+shownKinds+` OR m.sender_id IN ('hub-control','`+UndeliveredSender+`')) ORDER BY m.rowid`, string(list))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var l TalkLine
		var chatPage bool
		var at string
		if err = rows.Scan(&l.Row, &l.ID, &l.ThreadID, &at, &l.Session, &l.Kind, &l.By, &l.Key, &l.Half, &l.Broke, &l.Gone, &l.Word, &l.Who, &l.Domain, &chatPage, &l.AtDesk, &l.Transferred, &l.Scheduled, &l.Told); err != nil {
			return nil, err
		}
		l.At = parseTime(at)
		l.Word, _, _ = strings.Cut(l.Word, " ") // his account goes with it
		talk := out[l.ThreadID]
		if chatPage {
			talk.ChatPage[l.ID] = true
		}
		talk.Lines = append(talk.Lines, l)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, s.talkTurns(ctx, string(list), out)
}

// cameOf is, in SQL, the message that a turn came of, given the one it was asked with.
// A turn that goes on at another device is asked there with the same words once more,
// as "handoff". Nobody is shown those, so all that is told of it goes by the first.
func cameOf(input string) string {
	return `coalesce((SELECT f.id FROM messages again JOIN messages f ON f.thread_id=again.thread_id AND f.rowid<again.rowid AND f.sender_id<>'handoff' AND f.sender_type<>'assistant'
 WHERE again.id=` + input + ` AND again.sender_type='user' AND again.sender_id='handoff'
 AND EXISTS(SELECT 1 FROM sessions own JOIN instructions o ON o.session_id=own.id WHERE own.thread_id=again.thread_id AND json_extract(o.item,'$.input_message_id')=f.id)
 ORDER BY f.rowid DESC LIMIT 1),` + input + `)`
}

// CameOf is the message that a turn came of, given the one it was asked with.
func (s *Store) CameOf(ctx context.Context, input domain.MessageID) domain.MessageID {
	_ = s.reader.QueryRowContext(ctx, `SELECT `+cameOf("?1"), input).Scan(&input)
	return input
}

func (s *Store) talkTurns(ctx context.Context, list string, out map[domain.ThreadID]*Talk) error {
	rows, err := s.reader.QueryContext(ctx, `SELECT i.id,i.session_id,s.thread_id,coalesce(`+cameOf("json_extract(i.item,'$.input_message_id')")+`,''),coalesce(json_extract(i.item,'$.reply_message_id'),''),coalesce(json_extract(i.item,'$.last_answer'),0),i.delivery,i.updated_at,coalesce(json_extract(i.item,'$.started_at'),''),i.files,coalesce(json_extract(i.item,'$.from_chat_page'),0),
 EXISTS(SELECT 1 FROM system_state WHERE key='`+deskWorkKey+`'||i.id),EXISTS(SELECT 1 FROM desk_checks WHERE turn=i.id AND quiet<>'')
 FROM sessions s JOIN instructions i ON i.session_id=s.id WHERE s.thread_id IN (SELECT value FROM json_each(?)) ORDER BY i.rowid`, list)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	at := map[string]*TalkTurn{}
	for rows.Next() {
		var t TalkTurn
		var tid domain.ThreadID
		var began, ended string
		var chatPage bool
		if err = rows.Scan(&t.ID, &t.Session, &tid, &t.Input, &t.Reply, &t.Last, &t.Delivery, &ended, &began, &t.Files, &chatPage, &t.DeskWork, &t.Quiet); err != nil {
			return err
		}
		if t.Ended = parseTime(ended); began != "" {
			t.Began = parseTime(began)
		}
		talk := out[tid]
		if chatPage {
			talk.ChatPage[t.Input] = true
		}
		talk.Turns = append(talk.Turns, t)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, talk := range out {
		for i := range talk.Turns {
			at[talk.Turns[i].ID] = &talk.Turns[i]
		}
	}
	heard, err := s.reader.QueryContext(ctx, `SELECT json_extract(item,'$.turn'),json_extract(item,'$.message'),json_extract(item,'$.thread_id'),CASE WHEN json_valid(queue_json) THEN coalesce(json_extract(queue_json,'$.request.from_chat_page'),0) ELSE 0 END FROM instructions
 WHERE mission_id='' AND source='followup' AND status='sent' AND json_extract(item,'$.thread_id') IN (SELECT value FROM json_each(?)) ORDER BY rowid`, list)
	if err != nil {
		return err
	}
	defer func() { _ = heard.Close() }()
	for heard.Next() {
		var turn string
		var msg domain.MessageID
		var tid domain.ThreadID
		var chatPage bool
		if err = heard.Scan(&turn, &msg, &tid, &chatPage); err != nil {
			return err
		}
		if chatPage && out[tid] != nil {
			out[tid].ChatPage[msg] = true
		}
		if t := at[turn]; t != nil && t.Input != msg {
			t.Heard = append(t.Heard, msg)
		}
	}
	return heard.Err()
}

// NoteFiles keeps which files a turn has changed.
func (s *Store) NoteFiles(ctx context.Context, turn string, sid domain.SessionID, files []protocol.TurnFile) error {
	if len(files) == 0 {
		return nil
	}
	raw, err := json.Marshal(files)
	if err == nil {
		_, err = s.writer.ExecContext(ctx, `UPDATE instructions SET files=? WHERE id=? AND session_id=?`, string(raw), turn, sid)
	}
	return err
}

// TimeOfRow is when the message at a place of the timeline came.
func (s *Store) TimeOfRow(ctx context.Context, row int64) (time.Time, error) {
	var at string
	err := s.reader.QueryRowContext(ctx, `SELECT coalesce((SELECT `+shownAt+` FROM messages WHERE rowid>=? ORDER BY rowid LIMIT 1),'')`, row).Scan(&at)
	return parseTime(at), err
}

// Words reads what messages say, of each up to so many letters. Zero is all of it.
func (s *Store) Words(ctx context.Context, ids []domain.MessageID, most int) (map[domain.MessageID]domain.Message, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT id,thread_id,session_id,sender_type,CASE ?2 WHEN 0 THEN content ELSE substr(content,1,?2) END,coalesce(attachments_json,'[]'),recalled,truncated,unfinished,transcript_ref,created_at,compaction IS NOT NULL,CASE WHEN ?2=0 THEN compaction END
 FROM messages WHERE id IN (SELECT value FROM json_each(?1))`, string(list), most)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[domain.MessageID]domain.Message, len(ids))
	for rows.Next() {
		var m domain.Message
		var files, at string
		var detail []byte
		if err = rows.Scan(&m.ID, &m.ThreadID, &m.SessionID, &m.SenderType, &m.Content, &files, &m.Recalled, &m.Truncated, &m.Unfinished, &m.TranscriptRef, &at, &m.HasCompaction, &detail); err != nil {
			return nil, err
		}
		if detail != nil {
			if err := json.Unmarshal(detail, &m.Compaction); err != nil {
				return nil, err
			}
		}
		_ = json.Unmarshal([]byte(files), &m.Attachments)
		if m.CreatedAt = parseTime(at); m.SenderType == "user" {
			m.Content = publicMessageText(m.Content)
		}
		out[m.ID] = m
	}
	return out, rows.Err()
}

// BotsOf tells which bot took in the sentences of these numbers, if it was not
// Alex itself.
func (s *Store) BotsOf(ctx context.Context, keys []string) (map[string]string, error) {
	list, err := json.Marshal(keys)
	if err != nil || len(keys) == 0 {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT k.value,json_extract(o.payload_json,'$.bot_scope') FROM json_each(?) k JOIN outbox o ON o.idempotency_key='feishu-reply-'||k.value
 WHERE json_extract(o.payload_json,'$.bot_scope')<>''`, string(list))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var key, scope string
		if err = rows.Scan(&key, &scope); err != nil {
			return nil, err
		}
		out[key] = scope
	}
	return out, rows.Err()
}

// Stretch is when something was done for an answer in a conversation.
type Stretch struct {
	Answer domain.MessageID `json:"answer"`
	Thread domain.ThreadID  `json:"thread"`
	From   string           `json:"from"`
	To     string           `json:"to"`
}

func NewStretch(answer domain.MessageID, thread domain.ThreadID, from, to time.Time) Stretch {
	return Stretch{answer, thread, strings.TrimSuffix(dueTime(from), "Z"), strings.TrimSuffix(dueTime(to), "Z")}
}

// startedWithin compares times that are written with more or fewer digits, and
// lets the index do most of it.
const startedWithin = `(started_at>=%[1]s AND started_at<=%[2]s||'~' AND rtrim(started_at,'Z')>=%[1]s AND rtrim(started_at,'Z')<=%[2]s)`

// StepCounts describes the process button without sending summary text in
// the list. Only tool calls contribute to the number of steps.
type StepCounts struct {
	Tools      int
	HasSummary bool
}

// The reasoning tool's output is the public summary provided by the
// adapter. An activity marker, input preview or other tool is not one.
// Use the whitespace recognized by JavaScript trim() in both the count
// and the expanded view. SQLite trim() alone only removes ASCII spaces.
const visibleTimelineStep = `(kind<>'thinking' OR
 (tool='reasoning' AND trim(output_preview,char(
   9,10,11,12,13,32,160,5760,8192,8193,8194,8195,8196,8197,8198,8199,8200,8201,8202,
   8232,8233,8239,8287,12288,65279))<>''))`

// Each lookup uses its own index. A single OR on time and message ID
// would scan a long conversation once for each answer. IN counts a row
// only once even when it appears in both lookups.
const timelineStepIDs = `(SELECT rowid FROM tool_runs WHERE thread_id=%[3]s AND ` + startedWithin + `
 UNION ALL SELECT rowid FROM tool_runs WHERE thread_id=%[3]s AND message_id<>'' AND message_id=%[4]s)`

// StepsIn includes helpers whose results were attached after the answer,
// just like StepsFor. An empty stretch has the zero value.
func (s *Store) StepsIn(ctx context.Context, list []Stretch) (map[domain.MessageID]StepCounts, error) {
	raw, err := json.Marshal(list)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT k.value->>'$.answer',count(*) FILTER (WHERE kind<>'thinking'),max(kind='thinking')
 FROM json_each(?) k CROSS JOIN tool_runs WHERE tool_runs.rowid IN `+
		fmt.Sprintf(timelineStepIDs, `(k.value->>'$.from')`, `(k.value->>'$.to')`, `(k.value->>'$.thread')`, `(k.value->>'$.answer')`)+`
 AND `+visibleTimelineStep+` GROUP BY k.key`, string(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MessageID]StepCounts{}
	for rows.Next() {
		var id domain.MessageID
		var n StepCounts
		if err = rows.Scan(&id, &n.Tools, &n.HasSummary); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// StepsFor lists what was done in a stretch, and what helpers still did for the
// answer after that.
func (s *Store) StepsFor(ctx context.Context, in Stretch, most int) ([]domain.ToolRun, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id,session_id,thread_id,message_id,kind,tool,target,input_preview,output_preview,status,duration_ms,started_at,completed_at,COALESCE(progress_before,''),progress_before IS NULL,pictures,scope
 FROM (SELECT rowid AS ordinal,* FROM tool_runs WHERE rowid IN `+fmt.Sprintf(timelineStepIDs, "?1", "?2", "?3", "?4")+`
 AND `+visibleTimelineStep+` ORDER BY rtrim(started_at,'Z') DESC,rowid DESC LIMIT ?5) ORDER BY rtrim(started_at,'Z'),ordinal`,
		in.From, in.To, in.Thread, in.Answer, most)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	runs, err := scanToolRuns(rows)
	for i := range runs {
		if runs[i].Kind == "thinking" {
			// No preview fallback or progress text belongs to a summary.
			runs[i].InputPreview, runs[i].Target, runs[i].ProgressBefore = "", "", ""
		}
	}
	return runs, err
}

// begunTurn is when an executor set out on a sentence.
type begunTurn struct {
	session domain.SessionID
	input   domain.MessageID
	at      time.Time
}

// begunTurns are those of a conversation, the latest first.
type begunTurns []begunTurn

// of is the sentence a step was done for: that of the last turn its session had begun
// by then. Neither a reply nor what else was said meanwhile has a say in it.
func (list begunTurns) of(run domain.ToolRun) domain.MessageID {
	for _, t := range list {
		if t.session == run.SessionID && !t.at.After(run.StartedAt) {
			return t.input
		}
	}
	return ""
}

func attributeReplies(ctx context.Context, db instructionReader, tid domain.ThreadID, w *ThreadWindow) (turns begunTurns, err error) {
	rows, err := db.QueryContext(ctx, `SELECT `+cameOf("json_extract(i.item,'$.input_message_id')")+`,coalesce(json_extract(i.item,'$.reply_message_id'),''),i.session_id,coalesce(json_extract(i.item,'$.started_at'),'')
 FROM sessions s JOIN instructions i ON i.session_id=s.id
 WHERE s.thread_id=? AND i.delivery<>'' AND json_extract(i.item,'$.input_message_id')<>'' ORDER BY i.rowid DESC`, tid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	w.ReplyInputs = map[domain.MessageID]domain.MessageID{}
	present := map[domain.MessageID]bool{}
	for _, m := range w.Messages {
		present[m.ID] = true
	}
	for rows.Next() {
		var reply, input domain.MessageID
		var session domain.SessionID
		var began string
		if err = rows.Scan(&input, &reply, &session, &began); err != nil {
			return nil, err
		}
		if began != "" {
			turns = append(turns, begunTurn{session, input, parseTime(began)})
		}
		if w.CurrentInput == "" {
			w.CurrentInput = input
		}
		if present[reply] && w.ReplyInputs[reply] == "" {
			w.ReplyInputs[reply] = input
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(turns, func(a, b begunTurn) int { return b.at.Compare(a.at) })
	// What was said before a turn was over, or broke off, is not its reply. It
	// belongs to the turn that had begun last when it was stored.
	var parts []domain.MessageID
	for _, m := range w.Messages {
		if m.SenderType == "assistant" && w.ReplyInputs[m.ID] == "" {
			parts = append(parts, m.ID)
		}
	}
	if len(parts) == 0 {
		return turns, nil
	}
	list, err := json.Marshal(parts)
	if err != nil {
		return nil, err
	}
	said, err := db.QueryContext(ctx, `WITH asked AS MATERIALIZED (SELECT DISTINCT q.rowid AS at,`+cameOf("q.id")+` AS id FROM sessions s JOIN instructions i ON i.session_id=s.id
 JOIN messages q ON q.id=json_extract(i.item,'$.input_message_id') WHERE s.thread_id=?1 AND q.thread_id=?1 AND i.delivery<>'')
 SELECT m.id,(SELECT id FROM asked WHERE at<m.rowid ORDER BY at DESC LIMIT 1) AS input FROM messages m
 WHERE m.id IN (SELECT value FROM json_each(?2)) AND input IS NOT NULL`, tid, string(list))
	if err != nil {
		return nil, err
	}
	defer func() { _ = said.Close() }()
	for said.Next() {
		var part, input domain.MessageID
		if err = said.Scan(&part, &input); err != nil {
			return nil, err
		}
		w.ReplyInputs[part] = input
	}
	return turns, said.Err()
}

// DraftCut records only how many Unicode code points had been shown at the
// arrival of a followup. The pointer follows the draft into a tool or reply.
type DraftCut struct {
	Part    string `json:"part"`
	Letters int    `json:"letters"`
}

func (s *Store) DraftCuts(ctx context.Context, tid domain.ThreadID) (map[domain.MessageID]DraftCut, error) {
	return draftCuts(ctx, s.reader, tid)
}

func draftCuts(ctx context.Context, db instructionReader, tid domain.ThreadID) (map[domain.MessageID]DraftCut, error) {
	rows, err := db.QueryContext(ctx, `SELECT message,part,letters FROM draft_cuts WHERE thread=?`, tid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MessageID]DraftCut{}
	for rows.Next() {
		var id domain.MessageID
		var cut DraftCut
		if err = rows.Scan(&id, &cut.Part, &cut.Letters); err != nil {
			return nil, err
		}
		out[id] = cut
	}
	return out, rows.Err()
}
