package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
)

// Topic is a matter that took more than one conversation. It goes by the number
// and the name of the one it began with, or that the owner chose when he put them
// together.
type Topic struct {
	ID    domain.ThreadID `json:"id"`
	Title string          `json:"title"`
	N     int             `json:"n"` // how many there are, with those he has put away
}

// By whose say a conversation is in its topic. Nobody's if it is where it began.
const (
	byOrigin = "from" // it was opened from one of them, or the same schedule ran again
	byGoal   = "goal"
	byHim    = "owner" // no rule touches it again
)

// ProgressChat is where Alex answers how things stand.
const ProgressChat = "progress"

const (
	// What is said in a group, and what others say, is no matter of the owner's.
	ofOthers = `(SELECT id FROM chats WHERE trust_domain LIKE 'ext:%' OR external_chat_id GLOB 'ext:*')`
	hisOwn   = `t.chat_id NOT IN ` + ofOthers
	// Many sentences share the conversations for small talk, for looking back and for
	// how things stand, and have nothing to do with each other.
	aMatter = hisOwn + ` AND t.chat_id NOT IN (SELECT id FROM chats WHERE external_chat_id IN ('` + ProgressChat + `','` + ProgressChat + `:unverified'))
 AND (t.mission_id<>'' OR t.id NOT IN (SELECT thread_id FROM (` + beganWith + `) WHERE choice IN ('` + decide.Chat + `','` + decide.Recap + `')))`
)

var (
	ErrNoMatter     = errors.New("not a conversation about one thing")
	ErrTogether     = errors.New("nothing to change")
	ErrChangedSince = errors.New("changed since")
)

type topicWriter interface {
	messageWriter
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// aRun is how a run of a schedule is called unless the owner has given it a name: by
// that of the schedule and when it was.
const aRun = `* · [0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]`

// Topics returns the topics these conversations belong to. Those that are alone
// have none. All the runs of a schedule are not called by the time of the first.
func (s *Store) Topics(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]*Topic, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT * FROM (SELECT t.id, a.id,
  coalesce((SELECT r.name FROM chats c JOIN triggers r ON c.external_chat_id='trigger:'||r.id WHERE c.id=a.chat_id AND r.name<>'' AND a.title GLOB '`+aRun+`'), a.title),
  (SELECT count(*) FROM threads WHERE topic_id=a.id) AS n
 FROM threads t JOIN threads a ON a.id=t.topic_id WHERE t.id IN (SELECT value FROM json_each(?))) WHERE n>1`, string(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := map[domain.ThreadID]*Topic{}
	for rows.Next() {
		var id domain.ThreadID
		var one Topic
		if err := rows.Scan(&id, &one.ID, &one.Title, &one.N); err != nil {
			return nil, err
		}
		list[id] = &one
	}
	return list, rows.Err()
}

// OfNoMatter tells which of these conversations can be put into no topic.
func (s *Store) OfNoMatter(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]bool, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	loose, err := threadIDs(s.reader.QueryContext(ctx, `SELECT t.id FROM threads t WHERE t.id IN (SELECT value FROM json_each(?)) AND NOT (`+aMatter+`)`, string(raw)))
	out := make(map[domain.ThreadID]bool, len(loose))
	for _, id := range loose {
		out[id] = true
	}
	return out, err
}

// TopicMembers ties the topic timeline and its task filter to the same read.
// Neither the current timeline page nor the sidebar lists every conversation.
type TopicMembers struct {
	Threads  []domain.ThreadID  `json:"threads"`
	Missions []domain.MissionID `json:"missions,omitempty"`
}

// SameTopic returns the conversations of the topic that one belongs to, the
// earliest first. There are none if there is no such conversation.
func (s *Store) SameTopic(ctx context.Context, id domain.ThreadID) (members TopicMembers, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id, coalesce(mission_id,'') FROM threads WHERE topic_id=(SELECT topic_id FROM threads WHERE id=?) ORDER BY rowid`, id)
	if err != nil {
		return members, err
	}
	defer func() { _ = rows.Close() }()
	seen := map[domain.MissionID]bool{}
	for rows.Next() {
		var thread domain.ThreadID
		var mid domain.MissionID
		if err := rows.Scan(&thread, &mid); err != nil {
			return members, err
		}
		members.Threads = append(members.Threads, thread)
		if mid != "" && !seen[mid] {
			seen[mid] = true
			members.Missions = append(members.Missions, mid)
		}
	}
	return members, rows.Err()
}

func threadIDs(rows *sql.Rows, err error) (ids []domain.ThreadID, _ error) {
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id domain.ThreadID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// home is the topic a conversation belongs to that begins now, and by whose say:
// that of the one it was opened from, or of the others about its goal, or of the
// other runs of its schedule. Of those the owner may have taken some apart: it is
// where most of them are. What was handed over in one conversation has only that
// in common.
func home(ctx context.Context, db topicWriter, th domain.Thread, from domain.ThreadID) (topic domain.ThreadID, by string, err error) {
	err = db.QueryRowContext(ctx, `SELECT topic_id, whose FROM (
  SELECT 1 AS rule, topic_id, '`+byOrigin+`' AS whose, 1 AS n, 0 AS his, 0 AS at FROM threads t WHERE id=?4 AND `+aMatter+`
   AND NOT EXISTS (SELECT 1 FROM system_state WHERE key='`+coverageKey("")+`'||t.id)
  UNION ALL
  SELECT 2, topic_id, '`+byGoal+`', count(*), min(topic_by='`+byHim+`'), min(rowid) FROM threads t WHERE ?3<>'' AND mission_id=?3 AND id<>?1 AND `+hisOwn+` GROUP BY topic_id
  UNION ALL
  SELECT 3, topic_id, '`+byOrigin+`', count(*), min(topic_by='`+byHim+`'), min(rowid) FROM threads t WHERE ?3='' AND mission_id='' AND id<>?1
   AND chat_id=(SELECT id FROM chats WHERE id=?2 AND external_chat_id GLOB 'trigger:*') GROUP BY topic_id)
 WHERE topic_id<>'' AND ?2 NOT IN `+ofOthers+` ORDER BY rule, n DESC, his, at LIMIT 1`,
		th.ID, th.ChatID, th.MissionID, from).Scan(&topic, &by)
	if errors.Is(err, sql.ErrNoRows) {
		return th.ID, "", nil
	}
	return topic, by, err
}

// settleTopics finds the topics of the conversations from before there were any, or
// from an older program that ran in between: the earliest first, as if each began now.
func (s *Store) settleTopics(ctx context.Context) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		ids, err := threadIDs(tx.QueryContext(ctx, `SELECT id FROM threads WHERE topic_id='' ORDER BY rowid`))
		if err != nil {
			return err
		}
		for _, id := range ids {
			th, from := domain.Thread{ID: id}, domain.ThreadID("")
			if err := tx.QueryRowContext(ctx, `SELECT chat_id, mission_id, came_from FROM threads WHERE id=?`, id).Scan(&th.ChatID, &th.MissionID, &from); err != nil {
				return err
			}
			topic, by, err := home(ctx, tx, th, from)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE threads SET topic_id=?, topic_by=? WHERE id=?`, topic, by, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) inOneGo(ctx context.Context, do func(*sql.Tx) error) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// TopicChange is one time the owner put conversations together or apart.
type TopicChange struct {
	ID    string            // to take it back, see UndoTopicChange
	Topic domain.ThreadID   // where they are now
	Moved []domain.ThreadID // the ones he meant, the earliest first
}

// FileThread puts a conversation, and what was opened from it, into the topic that
// another one belongs to.
func (s *Store) FileThread(ctx context.Context, id, with domain.ThreadID) (TopicChange, error) {
	return s.regroup(ctx, id, with, false)
}

// SplitThread makes a conversation, with what was opened from it, a matter of its
// own. If all the others were, it goes alone.
func (s *Store) SplitThread(ctx context.Context, id domain.ThreadID) (TopicChange, error) {
	return s.regroup(ctx, id, "", false)
}

// MergeTopics puts the whole topic of one conversation into that of another.
func (s *Store) MergeTopics(ctx context.Context, id, into domain.ThreadID) (TopicChange, error) {
	return s.regroup(ctx, id, into, true)
}

func (s *Store) regroup(ctx context.Context, id, with domain.ThreadID, whole bool) (c TopicChange, err error) {
	err = s.inOneGo(ctx, func(tx *sql.Tx) error {
		topicOf := func(id domain.ThreadID) (topic domain.ThreadID, err error) {
			var ok bool
			if err = tx.QueryRowContext(ctx, `SELECT topic_id, `+aMatter+` FROM threads t WHERE id=?`, id).Scan(&topic, &ok); err == nil && !ok {
				err = ErrNoMatter
			}
			return topic, err
		}
		at, err := topicOf(id)
		if err != nil {
			return err
		}
		if c.Topic = id; with != "" {
			if c.Topic, err = topicOf(with); err != nil {
				return err
			}
		}
		all, err := threadIDs(tx.QueryContext(ctx, `SELECT id FROM threads WHERE topic_id=? ORDER BY rowid`, at))
		if err != nil {
			return err
		}
		if c.Moved = all; !whole {
			c.Moved, err = threadIDs(tx.QueryContext(ctx, `WITH RECURSIVE line(id) AS (SELECT ?1
 UNION SELECT t.id FROM threads t JOIN line ON t.came_from=line.id WHERE t.topic_id=?2) SELECT id FROM threads WHERE id IN line ORDER BY rowid`, id, at))
			if err != nil {
				return err
			}
		}
		if with == "" && len(c.Moved) == len(all) {
			c.Moved = []domain.ThreadID{id}
		}
		if with == "" && len(all) == 1 || with != "" && c.Topic == at {
			return ErrTogether
		}
		c.ID = domain.NewID("top")
		rest := slices.DeleteFunc(slices.Clone(all), func(one domain.ThreadID) bool { return slices.Contains(c.Moved, one) })
		if slices.Contains(c.Moved, at) && len(rest) > 0 { // they go by the next one now
			if err := move(ctx, tx, c.ID, rest, rest[0], ""); err != nil {
				return err
			}
		}
		return move(ctx, tx, c.ID, c.Moved, c.Topic, byHim)
	})
	return c, err
}

// move puts conversations into a topic and keeps where they were. With no by it is
// still by the same say that they are in one.
func move(ctx context.Context, tx topicWriter, change string, ids []domain.ThreadID, to domain.ThreadID, by string) error {
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO topic_moves(change,at,thread_id,from_topic,from_by,to_topic,to_by)
 SELECT ?1,?2,id,topic_id,topic_by,?4,CASE ?5 WHEN '' THEN topic_by ELSE ?5 END FROM threads WHERE id IN (SELECT value FROM json_each(?3))`,
		change, nowRFC3339(), string(raw), to, by); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE threads SET topic_id=m.to_topic, topic_by=m.to_by FROM topic_moves m WHERE m.change=? AND m.thread_id=threads.id`, change)
	return err
}

// UndoTopicChange puts everything back that one change has moved, and returns it. It
// does nothing if any of it was moved again, or if where it was is no more.
func (s *Store) UndoTopicChange(ctx context.Context, change string) (moved []domain.ThreadID, err error) {
	err = s.inOneGo(ctx, func(tx *sql.Tx) error {
		if moved, err = threadIDs(tx.QueryContext(ctx, `SELECT thread_id FROM topic_moves WHERE change=? ORDER BY rowid`, change)); err != nil {
			return err
		}
		if len(moved) == 0 {
			return sql.ErrNoRows
		}
		r, err := tx.ExecContext(ctx, `UPDATE topic_moves SET undone_at=? WHERE change=? AND undone_at=''`, nowRFC3339(), change)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return nil // that click came twice
		}
		r, err = tx.ExecContext(ctx, `UPDATE threads SET topic_id=m.from_topic, topic_by=m.from_by FROM topic_moves m
 WHERE m.change=? AND m.thread_id=threads.id AND threads.topic_id=m.to_topic AND threads.topic_by=m.to_by`, change)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		var astray bool
		err = cmp.Or(err, tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM threads t JOIN threads a ON a.id=t.topic_id WHERE a.topic_id<>a.id)`).Scan(&astray))
		if err == nil && (int(n) != len(moved) || astray) {
			err = ErrChangedSince
		}
		return err
	})
	return moved, err
}

// goalOf is the goal a conversation has, to tell whether it gets another one.
func goalOf(ctx context.Context, tx topicWriter, id domain.ThreadID) (mid domain.MissionID, err error) {
	err = tx.QueryRowContext(ctx, `SELECT coalesce((SELECT mission_id FROM threads WHERE id=?),'')`, id).Scan(&mid)
	return mid, err
}

// joinGoal has a conversation go where the others about its new goal are, with what
// was opened from it. One that has its place already stays there.
func joinGoal(ctx context.Context, tx topicWriter, was, mid domain.MissionID, id domain.ThreadID) error {
	if was == mid {
		return nil
	}
	topic, by, err := home(ctx, tx, domain.Thread{ID: id, MissionID: mid}, "")
	if err != nil || by == "" || topic == id {
		return err
	}
	all, err := threadIDs(tx.QueryContext(ctx, `SELECT id FROM threads WHERE topic_id=?1 AND NOT EXISTS (SELECT 1 FROM threads WHERE topic_id=?1 AND topic_by<>CASE id WHEN ?1 THEN '' ELSE '`+byOrigin+`' END)`, id))
	if err != nil || len(all) == 0 {
		return err
	}
	change := domain.NewID("top")
	if err = move(ctx, tx, change, []domain.ThreadID{id}, topic, byGoal); err != nil {
		return err
	}
	others := slices.DeleteFunc(all, func(one domain.ThreadID) bool { return one == id })
	if len(others) == 0 {
		return nil
	}
	return move(ctx, tx, change, others, topic, "")
}
