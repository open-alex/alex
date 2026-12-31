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

// ErrAskTaken is for a question from a group that was taken in before.
var ErrAskTaken = errors.New("this question was taken in before")

func (s *Store) migrateGroups(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS feishu_groups(
   bot TEXT NOT NULL, chat_id TEXT NOT NULL, profile_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '', added_by TEXT NOT NULL DEFAULT '',
   joined_at TEXT NOT NULL DEFAULT '', greeted_at TEXT NOT NULL DEFAULT '', closed_at TEXT NOT NULL DEFAULT '', left_at TEXT NOT NULL DEFAULT '',
   PRIMARY KEY(bot, chat_id)
 );
 CREATE TABLE IF NOT EXISTS group_asks(
   id TEXT PRIMARY KEY, ask_key TEXT NOT NULL UNIQUE, bot TEXT NOT NULL, chat_id TEXT NOT NULL, topic TEXT NOT NULL,
   message_id TEXT NOT NULL, in_topic INTEGER NOT NULL DEFAULT 0, quoted_id TEXT NOT NULL DEFAULT '', asker TEXT NOT NULL DEFAULT '', question TEXT NOT NULL,
   thread_id TEXT NOT NULL DEFAULT '', session_id TEXT NOT NULL DEFAULT '', try INTEGER NOT NULL DEFAULT 0,
   state TEXT NOT NULL, why TEXT NOT NULL DEFAULT '', draft TEXT NOT NULL DEFAULT '', found_json TEXT NOT NULL DEFAULT '[]',
   posted TEXT NOT NULL DEFAULT '', mark TEXT NOT NULL DEFAULT '', tokens INTEGER NOT NULL DEFAULT 0,
   created_at TEXT NOT NULL, started_at TEXT NOT NULL DEFAULT '', ended_at TEXT NOT NULL DEFAULT ''
 );
 CREATE INDEX IF NOT EXISTS idx_group_asks_chat ON group_asks(chat_id, created_at);
 CREATE INDEX IF NOT EXISTS idx_group_asks_state ON group_asks(state, created_at);
 CREATE TABLE IF NOT EXISTS egress_checks(
   id INTEGER PRIMARY KEY, ask_id TEXT NOT NULL, look INTEGER NOT NULL, hash TEXT NOT NULL, sure_json TEXT NOT NULL,
   found_json TEXT NOT NULL, problem TEXT NOT NULL DEFAULT '', took_ms INTEGER NOT NULL, came_to TEXT NOT NULL, at TEXT NOT NULL
 );
 CREATE INDEX IF NOT EXISTS idx_egress_checks_ask ON egress_checks(ask_id);
 INSERT OR IGNORE INTO feishu_groups(bot,chat_id,joined_at) SELECT '', substr(external_chat_id,5), created_at FROM chats
  WHERE channel='feishu' AND external_chat_id LIKE 'ext:%' AND external_chat_id NOT LIKE 'ext:bot:%' AND external_chat_id NOT LIKE 'ext:dm:%'
  AND id NOT IN (SELECT t.chat_id FROM outbox o JOIN threads t ON t.id=o.thread_id
   WHERE o.channel='feishu' AND json_extract(o.payload_json,'$.chat_type')='p2p');`)
	if err != nil {
		return fmt.Errorf("create groups: %w", err)
	}
	if err = s.ensureColumn(ctx, "group_asks", "shared", "ALTER TABLE group_asks ADD COLUMN shared TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if _, err = s.writer.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS idx_group_shared ON group_asks(shared) WHERE shared!=''"); err != nil {
		return err
	}
	if err = s.ensureColumn(ctx, "group_asks", "voice", "ALTER TABLE group_asks ADD COLUMN voice TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	for _, table := range []string{"feishu_groups", "group_asks"} {
		if err = s.ensureColumn(ctx, table, "unasked", `ALTER TABLE `+table+` ADD COLUMN unasked INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return nil
}

func timeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z") // always as long, so that it can be compared
}

const groupRow = `SELECT bot,chat_id,profile_id,name,added_by,joined_at,greeted_at,closed_at,left_at,unasked FROM feishu_groups `

func (s *Store) readGroups(ctx context.Context, where string, args ...any) ([]domain.Group, error) {
	rows, err := s.reader.QueryContext(ctx, groupRow+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := []domain.Group{}
	for rows.Next() {
		var g domain.Group
		var joined, greeted, closed, left string
		if err = rows.Scan(&g.Bot, &g.ChatID, &g.ProfileID, &g.Name, &g.AddedBy, &joined, &greeted, &closed, &left, &g.Unasked); err != nil {
			return nil, err
		}
		g.JoinedAt, g.GreetedAt, g.ClosedAt, g.LeftAt = parseTime(joined), parseTime(greeted), parseTime(closed), parseTime(left)
		list = append(list, g)
	}
	return list, rows.Err()
}

func (s *Store) ListGroups(ctx context.Context) ([]domain.Group, error) {
	return s.readGroups(ctx, `ORDER BY joined_at DESC, rowid DESC`)
}

func (s *Store) GetGroup(ctx context.Context, bot, chat string) (domain.Group, error) {
	list, err := s.readGroups(ctx, `WHERE bot=? AND chat_id=?`, bot, chat)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return domain.Group{}, err
	}
	return list[0], nil
}

// JoinGroup keeps that a bot is in a group. It may have been in it before, and
// what the owner decided about the group then still holds. Whoever sees that the
// bot is there without having been told calls it as well.
func (s *Store) JoinGroup(ctx context.Context, g domain.Group) (domain.Group, error) {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO feishu_groups(bot,chat_id,profile_id,name,added_by,joined_at) VALUES(?,?,?,?,?,?)
 ON CONFLICT(bot,chat_id) DO UPDATE SET profile_id=excluded.profile_id, name=coalesce(nullif(excluded.name,''),name),
  added_by=CASE WHEN left_at<>'' OR added_by='' THEN excluded.added_by ELSE added_by END,
  joined_at=CASE WHEN left_at<>'' THEN excluded.joined_at ELSE joined_at END,
  greeted_at=CASE WHEN left_at<>'' THEN '' ELSE greeted_at END, left_at=''`,
		g.Bot, g.ChatID, g.ProfileID, g.Name, g.AddedBy, timeText(g.JoinedAt))
	if err != nil {
		return domain.Group{}, err
	}
	return s.GetGroup(ctx, g.Bot, g.ChatID)
}

// NameGroups keeps what groups are called now, and reports whether any of it is
// new.
func (s *Store) NameGroups(ctx context.Context, bot string, names map[string]string) (news bool, err error) {
	for chat, name := range names {
		one, err := changed(s.writer.ExecContext(ctx, `UPDATE feishu_groups SET name=?1 WHERE bot=?2 AND chat_id=?3 AND name<>?1 AND ?1<>''`, name, bot, chat))
		if err != nil {
			return news, err
		}
		news = news || one
	}
	return news, nil
}

// GreetGroup reports false if the group has been greeted already.
func (s *Store) GreetGroup(ctx context.Context, bot, chat string, at time.Time) (bool, error) {
	return changed(s.writer.ExecContext(ctx, `UPDATE feishu_groups SET greeted_at=? WHERE bot=? AND chat_id=? AND greeted_at=''`, timeText(at), bot, chat))
}

// LeaveGroup keeps that a bot is out of a group.
func (s *Store) LeaveGroup(ctx context.Context, bot, chat string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE feishu_groups SET left_at=? WHERE bot=? AND chat_id=? AND left_at=''`, timeText(at), bot, chat)
	return err
}

// SwitchGroup is the owner's word whether a bot answers in a group. The zero
// time opens it.
func (s *Store) SwitchGroup(ctx context.Context, bot, chat string, closed time.Time) error {
	done, err := changed(s.writer.ExecContext(ctx, `UPDATE feishu_groups SET closed_at=? WHERE bot=? AND chat_id=?`, timeText(closed), bot, chat))
	if err == nil && !done {
		err = sql.ErrNoRows
	}
	return err
}

// SwitchUnasked is the owner's word whether a bot answers in a group without a
// mention, too. The group may be one that nobody has mentioned the bot in yet.
func (s *Store) SwitchUnasked(ctx context.Context, g domain.Group) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO feishu_groups(bot,chat_id,profile_id,joined_at,unasked) VALUES(?,?,?,?,?)
 ON CONFLICT(bot,chat_id) DO UPDATE SET unasked=excluded.unasked`, g.Bot, g.ChatID, g.ProfileID, timeText(g.JoinedAt), g.Unasked)
	return err
}

func changed(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

const askRow = `SELECT id,ask_key,bot,chat_id,topic,message_id,in_topic,quoted_id,asker,question,thread_id,session_id,try,state,why,draft,found_json,posted,mark,tokens,created_at,started_at,ended_at,unasked,voice,shared FROM group_asks `

func (s *Store) readAsks(ctx context.Context, where string, args ...any) ([]domain.GroupAsk, error) {
	rows, err := s.reader.QueryContext(ctx, askRow+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := []domain.GroupAsk{}
	for rows.Next() {
		var a domain.GroupAsk
		var found, created, started, ended string
		if err = rows.Scan(&a.ID, &a.Key, &a.Bot, &a.ChatID, &a.Topic, &a.MessageID, &a.InTopic, &a.QuotedID, &a.Asker, &a.Question, &a.ThreadID, &a.SessionID, &a.Try,
			&a.State, &a.Why, &a.Draft, &found, &a.Posted, &a.Mark, &a.Tokens, &created, &started, &ended, &a.Unasked, &a.Voice, &a.Shared); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(found), &a.Found); err != nil {
			return nil, err
		}
		a.CreatedAt, a.StartedAt, a.EndedAt = parseTime(created), parseTime(started), parseTime(ended)
		list = append(list, a)
	}
	return list, rows.Err()
}

// TakeAsk keeps a question before anything else is done about it. One that was only
// heard so far, and has got a mention since, is a question like any other from
// then on.
func (s *Store) TakeAsk(ctx context.Context, a domain.GroupAsk) (domain.GroupAsk, error) {
	if a.ID == "" {
		a.ID = domain.NewID("ask")
	}
	took, err := changed(s.writer.ExecContext(ctx, `INSERT INTO group_asks(id,ask_key,bot,chat_id,topic,message_id,in_topic,quoted_id,asker,question,state,created_at,ended_at,unasked,voice,shared)
 SELECT ?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16
 WHERE ?16='' OR NOT EXISTS(SELECT 1 FROM group_asks WHERE shared!='' AND shared=?16 AND state NOT IN ('heard','passed'))
 ON CONFLICT(ask_key) DO NOTHING`,
		a.ID, a.Key, a.Bot, a.ChatID, a.Topic, a.MessageID, a.InTopic, a.QuotedID, a.Asker, a.Question, a.State, timeText(a.CreatedAt), timeText(a.EndedAt), a.Unasked, a.Voice, a.Shared))
	if err != nil || took {
		return a, err
	}
	if a.Unasked {
		return a, ErrAskTaken
	}
	took, err = changed(s.writer.ExecContext(ctx, `UPDATE group_asks SET unasked=0,question=?,state=?,session_id='',created_at=?,ended_at=? WHERE ask_key=? AND state IN ('heard','passed') AND voice=? AND NOT EXISTS
 (SELECT 1 FROM group_asks other WHERE other.shared!='' AND other.shared=group_asks.shared AND other.state NOT IN ('heard','passed'))`,
		a.Question, a.State, timeText(a.CreatedAt), timeText(a.EndedAt), a.Key, a.Voice))
	if err == nil && !took {
		err = ErrAskTaken
	}
	if err != nil {
		return a, err
	}
	return s.AskByKey(ctx, a.Key)
}

func (s *Store) GetAsk(ctx context.Context, id string) (domain.GroupAsk, error) {
	return s.oneAsk(ctx, `WHERE id=?`, id)
}

func (s *Store) AskByKey(ctx context.Context, key string) (domain.GroupAsk, error) {
	return s.oneAsk(ctx, `WHERE ask_key=?`, key)
}

func (s *Store) oneAsk(ctx context.Context, where string, args ...any) (domain.GroupAsk, error) {
	list, err := s.readAsks(ctx, where, args...)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return domain.GroupAsk{}, err
	}
	return list[0], nil
}

// OpenAsks lists what waits to be answered or was being answered when Alex
// stopped, the oldest first.
func (s *Store) OpenAsks(ctx context.Context) ([]domain.GroupAsk, error) {
	return s.readAsks(ctx, `WHERE state IN ('waiting','working') ORDER BY created_at, rowid`)
}

// HeardAsks lists what was said without a mention and nobody has looked at yet,
// the oldest first.
func (s *Store) HeardAsks(ctx context.Context) ([]domain.GroupAsk, error) {
	return s.readAsks(ctx, `WHERE state='heard' ORDER BY created_at, rowid`)
}

// PassAsk forgets the words of what was said without a mention, for the bot keeps
// out of it. That it was heard is kept for a day, since Feishu may deliver it again.
func (s *Store) PassAsk(ctx context.Context, id string, at time.Time) error {
	return s.passAsks(ctx, at, `id=? AND state IN ('heard','waiting','working')`, id)
}

// PassHeard does it for all that waits in a group.
func (s *Store) PassHeard(ctx context.Context, bot, chat string, at time.Time) error {
	return s.passAsks(ctx, at, `bot=? AND chat_id=? AND state='heard'`, bot, chat)
}

func (s *Store) passAsks(ctx context.Context, at time.Time, which string, args ...any) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE group_asks SET state='passed',question='',ended_at=? WHERE unasked=1 AND `+which, append([]any{timeText(at)}, args...)...)
	if err == nil {
		_, err = s.writer.ExecContext(ctx, `DELETE FROM group_asks WHERE state='passed' AND thread_id='' AND ended_at<?`, timeText(at.Add(-24*time.Hour)))
	}
	return err
}

// SpokeUnasked tells whether the bot has spoken up in a topic by itself before.
func (s *Store) SpokeUnasked(ctx context.Context, bot, chat, topic string) (spoke bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM group_asks WHERE bot=? AND chat_id=? AND topic=? AND unasked=1 AND state IN ('waiting','working','answered','unsure','settled'))`, bot, chat, topic).Scan(&spoke)
	return spoke, err
}

// AsksForOwner lists what he has to see to since a time, the newest first.
func (s *Store) AsksForOwner(ctx context.Context, since time.Time) ([]domain.GroupAsk, error) {
	return s.readAsks(ctx, `WHERE state IN ('unsure','failed') AND ended_at>=? ORDER BY ended_at DESC, rowid DESC`, timeText(since))
}

// HeldBack tells whether a session knows of an answer that the group did not get
// as it was written, or of a question that was taken back.
func (s *Store) HeldBack(ctx context.Context, session domain.SessionID) (held bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM group_asks a WHERE a.session_id=? AND a.state NOT IN ('waiting','working')
 AND (a.state<>'answered' OR EXISTS(SELECT 1 FROM egress_checks c WHERE c.ask_id=a.id AND c.came_to<>'cleared')))`, session).Scan(&held)
	return held, err
}

// AsksIn lists what was asked in a group last, the newest first.
func (s *Store) AsksIn(ctx context.Context, bot, chat string, limit int) ([]domain.GroupAsk, error) {
	return s.readAsks(ctx, `WHERE bot=? AND chat_id=? ORDER BY created_at DESC, rowid DESC LIMIT ?`, bot, chat, limit)
}

// AskedSince counts the questions of a group, and whether asker was told since
// that there are too many.
func (s *Store) AskedSince(ctx context.Context, chat, asker string, since time.Time) (n int, told bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT coalesce(sum(state NOT IN ('too_many','heard','passed')),0), coalesce(sum(state='too_many' AND asker=?),0)>0 FROM group_asks WHERE chat_id=? AND created_at>?`,
		asker, chat, timeText(since)).Scan(&n, &told)
	return n, told, err
}

// TopicOf finds the topic that a message goes on in by what it goes back to: the
// topic itself, a question in it, or an answer that somebody opened a topic of
// Feishu on. It is empty if nobody asked there before.
func (s *Store) TopicOf(ctx context.Context, bot, chat string, under ...string) (topic string, err error) {
	among, err := json.Marshal(slices.DeleteFunc(under, func(id string) bool { return id == "" }))
	if err != nil {
		return "", err
	}
	err = s.reader.QueryRowContext(ctx, `WITH u AS (SELECT value AS id FROM json_each(?3))
 SELECT topic FROM group_asks WHERE bot=?1 AND chat_id=?2 AND (topic IN u OR message_id IN u OR posted IN u) ORDER BY created_at DESC, rowid DESC LIMIT 1`, bot, chat, string(among)).Scan(&topic)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return topic, err
}

// AnswerPosted is what the bot said in a message of a group.
func (s *Store) AnswerPosted(ctx context.Context, bot, message string) (text string, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT m.content FROM group_asks a JOIN messages q ON q.external_msg_id=a.ask_key JOIN messages m ON m.thread_id=a.thread_id AND m.sender_type='assistant' AND m.rowid>q.rowid
 WHERE a.bot=? AND a.posted=? AND a.state='answered' AND m.recalled=0 ORDER BY m.rowid LIMIT 1`, bot, message).Scan(&text)
	return text, err
}

// GroupLine is a question from a group, or without an asker what the bot said.
type GroupLine struct {
	Asker, MessageID, Text string
	At                     time.Time
	Stands                 domain.AskState // of a question
	Unasked                bool
}

// SaidInGroup lists what a bot was asked in a group last and what it said to
// that, the newest first, but for one conversation. What was put away when the
// bot left does not count.
func (s *Store) SaidInGroup(ctx context.Context, bot, chat string, but domain.ThreadID, since time.Time, limit int) ([]GroupLine, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT coalesce(a.asker,''),coalesce(a.message_id,''),coalesce(a.state,''),coalesce(a.unasked,0),m.content,m.created_at FROM messages m LEFT JOIN group_asks a ON a.ask_key=m.external_msg_id
 WHERE m.thread_id IN (SELECT thread_id FROM group_asks WHERE bot=?1 AND chat_id=?2 AND thread_id NOT IN ('',?3) AND created_at>=coalesce((SELECT joined_at FROM feishu_groups WHERE bot=?1 AND chat_id=?2),''))
  AND m.sender_type IN ('user','assistant') AND m.recalled=0 AND rtrim(m.created_at,'Z')>=rtrim(?4,'Z') ORDER BY m.rowid DESC LIMIT ?5`, bot, chat, but, timeText(since), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var said []GroupLine
	for rows.Next() {
		var l GroupLine
		var at string
		if err = rows.Scan(&l.Asker, &l.MessageID, &l.Stands, &l.Unasked, &l.Text, &at); err != nil {
			return nil, err
		}
		l.At = parseTime(at)
		said = append(said, l)
	}
	return said, rows.Err()
}

// TopicThread is the conversation a topic of a group has, unless it was put away
// when the bot left.
func (s *Store) TopicThread(ctx context.Context, bot, chat, topic string) (id domain.ThreadID, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT t.id FROM group_asks a JOIN threads t ON t.id=a.thread_id
 WHERE a.bot=? AND a.chat_id=? AND a.topic=? AND a.created_at>=coalesce((SELECT joined_at FROM feishu_groups g WHERE g.bot=a.bot AND g.chat_id=a.chat_id),'')
 ORDER BY a.created_at DESC, a.rowid DESC LIMIT 1`, bot, chat, topic).Scan(&id)
	return id, err
}

// GroupThreads lists the conversations with a group.
func (s *Store) GroupThreads(ctx context.Context, bot, chat string) (ids []domain.ThreadID, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT DISTINCT thread_id FROM group_asks WHERE bot=? AND chat_id=? AND thread_id<>''`, bot, chat)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id domain.ThreadID
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// MoveAsk keeps how a question goes on, if it still stands as one of from, and
// reports whether it did. Whoever withdrew or stopped it meanwhile has the last
// word.
func (s *Store) MoveAsk(ctx context.Context, a domain.GroupAsk, from ...domain.AskState) (bool, error) {
	if a.Found == nil {
		a.Found = []domain.AskFinding{}
	}
	found, err := json.Marshal(a.Found)
	if err != nil {
		return false, err
	}
	among, err := json.Marshal(from)
	if err != nil {
		return false, err
	}
	return changed(s.writer.ExecContext(ctx, `UPDATE group_asks SET thread_id=?,session_id=?,try=?,state=?,why=?,draft=?,found_json=?,posted=?,tokens=?,started_at=?,ended_at=?
 WHERE id=? AND state IN (SELECT value FROM json_each(?))
 AND (state!='heard' OR ?4!='waiting' OR NOT EXISTS(SELECT 1 FROM group_asks other WHERE other.shared!='' AND other.shared=group_asks.shared AND other.state NOT IN ('heard','passed')))`,
		a.ThreadID, a.SessionID, a.Try, a.State, a.Why, a.Draft, string(found), a.Posted, a.Tokens, timeText(a.StartedAt), timeText(a.EndedAt), a.ID, string(among)))
}

// WithdrawAsk forgets the words of a question that was taken back, and what was
// drafted for it. It reports whether nobody has answered it yet.
func (s *Store) WithdrawAsk(ctx context.Context, id string, at time.Time) (open bool, err error) {
	if open, err = changed(s.writer.ExecContext(ctx, `UPDATE group_asks SET state='withdrawn', ended_at=? WHERE id=? AND state IN ('heard','waiting','working','unsure','failed')`, timeText(at), id)); err != nil {
		return false, err
	}
	_, err = s.writer.ExecContext(ctx, `UPDATE group_asks SET question='', draft='', found_json='[]' WHERE id=?`, id)
	return open, err
}

// MarkAsk keeps the number of the emoji under a question.
func (s *Store) MarkAsk(ctx context.Context, id, mark string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE group_asks SET mark=? WHERE id=?`, mark, id)
	return err
}

// StopAsks ends the questions of a group, or with an empty chat all of a bot,
// that stand as one of from, and lists what it was.
func (s *Store) StopAsks(ctx context.Context, bot, chat, why string, at time.Time, from ...domain.AskState) ([]domain.GroupAsk, error) {
	among, err := json.Marshal(from)
	if err != nil {
		return nil, err
	}
	open, err := s.readAsks(ctx, `WHERE bot=?1 AND (?2='' OR chat_id=?2) AND state IN (SELECT value FROM json_each(?3))`, bot, chat, string(among))
	stopped := []domain.GroupAsk{}
	for _, a := range open {
		a.State, a.Why, a.Draft, a.Found, a.EndedAt = domain.AskStopped, why, "", nil, at
		moved, e := s.MoveAsk(ctx, a, from...)
		if err = errors.Join(err, e); moved {
			stopped = append(stopped, a)
		}
	}
	return stopped, err
}

// GroupUse is how much a group made of a bot since a time.
type GroupUse struct {
	Answered int   `json:"answered"`
	Tokens   int64 `json:"tokens"`
}

// GroupUsesSince counts by bot and group.
func (s *Store) GroupUsesSince(ctx context.Context, since time.Time) (map[[2]string]GroupUse, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT bot,chat_id,sum(state='answered'),sum(tokens) FROM group_asks WHERE created_at>=? GROUP BY bot,chat_id`, timeText(since))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	uses := map[[2]string]GroupUse{}
	for rows.Next() {
		var key [2]string
		var use GroupUse
		if err = rows.Scan(&key[0], &key[1], &use.Answered, &use.Tokens); err != nil {
			return nil, err
		}
		uses[key] = use
	}
	return uses, rows.Err()
}

// EgressCheck is one look at a draft for a group. No word of the draft is kept.
type EgressCheck struct {
	AskID   string
	Look    int
	Hash    string
	Sure    map[string]float64
	Found   []string
	Problem string
	Took    time.Duration
	CameTo  string // cleared, rewrite, owner
	At      time.Time
}

const keepChecks = 30 * 24 * time.Hour

// AddEgressChecks keeps how the drafts for one question were looked at, and
// drops what is older than keepChecks.
func (s *Store) AddEgressChecks(ctx context.Context, checks []EgressCheck) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range checks {
		sure, _ := json.Marshal(c.Sure)
		found, _ := json.Marshal(c.Found)
		if _, err = tx.ExecContext(ctx, `INSERT INTO egress_checks(ask_id,look,hash,sure_json,found_json,problem,took_ms,came_to,at) VALUES(?,?,?,?,?,?,?,?,?)`,
			c.AskID, c.Look, c.Hash, string(sure), string(found), c.Problem, c.Took.Milliseconds(), c.CameTo, timeText(c.At)); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM egress_checks WHERE at<?`, timeText(c.At.Add(-keepChecks))); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) EgressChecks(ctx context.Context, ask string) ([]EgressCheck, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT ask_id,look,hash,sure_json,found_json,problem,took_ms,came_to,at FROM egress_checks WHERE ask_id=? ORDER BY id`, ask)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := []EgressCheck{}
	for rows.Next() {
		var c EgressCheck
		var sure, found, at string
		var took int64
		if err = rows.Scan(&c.AskID, &c.Look, &c.Hash, &sure, &found, &c.Problem, &took, &c.CameTo, &at); err != nil {
			return nil, err
		}
		if err = errors.Join(json.Unmarshal([]byte(sure), &c.Sure), json.Unmarshal([]byte(found), &c.Found)); err != nil {
			return nil, err
		}
		c.Took, c.At = time.Duration(took)*time.Millisecond, parseTime(at)
		list = append(list, c)
	}
	return list, rows.Err()
}
