package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// A note points to a verified sentence, not a second copy of it. Membership
// is resolved on read so a split cannot leave the note in the former topic.
type TopicNote struct {
	Message   domain.MessageID `json:"message"`
	Thread    domain.ThreadID  `json:"thread"`
	Text      string           `json:"text"`
	Kind      string           `json:"kind,omitempty"`
	Revision  string           `json:"revision,omitempty"`
	Reason    string           `json:"reason,omitempty"`
	Premise   string           `json:"premise,omitempty"`
	Active    bool             `json:"active"`
	ChangedBy domain.MessageID `json:"changedBy,omitempty"`
}

type TopicNoteChange struct {
	Topic    domain.ThreadID  `json:"topic"`
	Message  domain.MessageID `json:"message"`
	Action   string           `json:"action"`
	Revision string           `json:"revision"`
	Kind     string           `json:"kind"`
	Reason   string           `json:"reason"`
	Premise  string           `json:"premise"`
}

// Topic pages and private recall share the eligibility check. A title, a
// project name and a claim in the message are never proof of membership.
var noteThread = `t.agent_id=?2 AND t.begun_by='owner' AND t.archived_at='' AND t.topic_id<>''
 AND c.trust_domain='owner' AND (c.channel='web' OR (c.channel='feishu' AND ?3<>'' AND
   (SELECT count(DISTINCT json_extract(payload_json,'$.chat_id'))=1 AND
     min(CASE WHEN json_extract(payload_json,'$.chat_type')='p2p' AND json_extract(payload_json,'$.chat_id')<>''
       AND json_extract(payload_json,'$.owner_scope')=?3 THEN 1 ELSE 0 END)=1
    FROM outbox WHERE thread_id=t.id AND channel='feishu')))
 AND NOT EXISTS(SELECT 1 FROM sessions s WHERE s.thread_id=t.id AND s.status='detached_external')
 AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='` + coverageKey("") + `'||t.id)
 AND NOT EXISTS(SELECT 1 FROM messages x LEFT JOIN system_state o ON o.key='owner-word:'||x.id
   WHERE x.thread_id=t.id AND x.sender_type='user' AND x.recalled=0
   AND NOT (coalesce(o.value,'')='web' OR (?3<>'' AND coalesce(o.value,'')='feishu '||?3)))
 AND ` + aMatter

var noteTables = ` FROM messages m JOIN threads t ON t.id=m.thread_id JOIN chats c ON c.id=t.chat_id
 JOIN system_state w ON w.key='owner-word:'||m.id
`
var noteEligible = `m.sender_type='user' AND m.recalled=0
 AND (m.external_msg_id='' OR NOT EXISTS(SELECT 1 FROM routes r WHERE r.message_key=m.external_msg_id AND r.moved_to<>''))
 AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='` + repeatedKey + `'||m.id)
 AND (w.value='web' OR (?3<>'' AND w.value='feishu '||?3))
 AND ` + noteThread

var noteSource = noteTables + ` WHERE t.topic_id=?1 AND ` + noteEligible

func noteTopic(ctx context.Context, db topicWriter, tid domain.ThreadID, agent domain.AgentID, binding string) (id domain.ThreadID, err error) {
	err = db.QueryRowContext(ctx, `SELECT t.topic_id FROM threads t JOIN chats c ON c.id=t.chat_id WHERE t.id=?1 AND `+noteThread, tid, agent, binding).Scan(&id)
	return id, err
}

func (s *Store) NoteSources(ctx context.Context, tid domain.ThreadID, agent domain.AgentID, binding, query string) (domain.ThreadID, []TopicNote, error) {
	topic, err := noteTopic(ctx, s.reader, tid, agent, binding)
	if err != nil {
		return "", nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id,t.id,m.content`+noteSource+`
 AND instr(lower(m.content),lower(?4))>0 AND trim(m.content)<>'' AND m.truncated=0
 AND NOT EXISTS(SELECT 1 FROM topic_notes n WHERE n.message_id=m.id)
 ORDER BY m.rowid DESC LIMIT 40`, topic, agent, binding, query)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []TopicNote{}
	for rows.Next() {
		var item TopicNote
		if err = rows.Scan(&item.Message, &item.Thread, &item.Text); err != nil {
			return "", nil, err
		}
		item.Text = RedactAndBoundPreview(item.Text, 500)
		out = append(out, item)
	}
	return topic, out, rows.Err()
}

func (s *Store) TopicNotes(ctx context.Context, tid domain.ThreadID, agent domain.AgentID, binding string, active bool) ([]TopicNote, error) {
	if active {
		var any bool
		if err := s.reader.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM topic_notes WHERE active=1)").Scan(&any); err != nil || !any {
			return nil, err
		}
	}
	topic, err := noteTopic(ctx, s.reader, tid, agent, binding)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Begin with the small set of marked sources even in a long topic.
	rows, err := s.reader.QueryContext(ctx, `SELECT n.message_id,n.thread_id,src.content,n.kind,n.revision,n.reason,n.premise,n.active,n.changed_by
 FROM topic_notes n JOIN (SELECT m.id AS id,m.thread_id AS tid,m.content AS content`+noteSource+`) src ON src.id=n.message_id AND src.tid=n.thread_id
 WHERE (NOT ?4 OR n.active=1) ORDER BY n.rowid DESC LIMIT CASE WHEN ?4 THEN 8 ELSE -1 END`, topic, agent, binding, active)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []TopicNote{}
	for rows.Next() {
		var r TopicNote
		if err = rows.Scan(&r.Message, &r.Thread, &r.Text, &r.Kind, &r.Revision, &r.Reason, &r.Premise, &r.Active, &r.ChangedBy); err != nil {
			return nil, err
		}
		r.Text = RedactAndBoundPreview(r.Text, 500)
		out = append(out, r)
	}
	// An alert must not refer to a newer message that was moved, retired or recalled.
	activeIDs := map[domain.MessageID]bool{}
	for _, n := range out {
		activeIDs[n.Message] = n.Active
	}
	for i, n := range out {
		if !activeIDs[n.ChangedBy] {
			out[i].ChangedBy = ""
		}
	}
	return out, rows.Err()
}

func (s *Store) ChangeTopicNote(ctx context.Context, tid domain.ThreadID, agent domain.AgentID, binding string, in TopicNoteChange) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		topic, err := noteTopic(ctx, tx, tid, agent, binding)
		if err != nil {
			return err
		}
		if topic != in.Topic {
			return ErrChangedSince
		}
		var source domain.ThreadID
		if err = tx.QueryRowContext(ctx, `SELECT t.id`+noteSource+` AND m.id=?4 AND trim(m.content)<>'' AND m.truncated=0`, topic, agent, binding, in.Message).Scan(&source); err != nil {
			return err
		}
		// Invalidate earlier comparisons if their evidence is being changed.
		if in.Action != "acknowledge" {
			if _, err := tx.ExecContext(ctx, `UPDATE topic_notes SET changed_by='',changed_at='' WHERE changed_by=? AND changed_by<>''`, in.Message); err != nil {
				return err
			}
		}
		version := domain.NewID("nt")
		var result sql.Result
		switch in.Action {
		case "save":
			if in.Revision == "" {
				result, err = tx.ExecContext(ctx, `INSERT INTO topic_notes(message_id,thread_id,revision,kind,reason,premise) VALUES(?,?,?,?,?,?) ON CONFLICT(message_id) DO NOTHING`, in.Message, source, version, in.Kind, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Premise))
			} else {
				result, err = tx.ExecContext(ctx, `UPDATE topic_notes SET revision=?,kind=?,reason=?,premise=?,changed_by='' WHERE message_id=? AND thread_id=? AND revision=?`, version, in.Kind, in.Reason, in.Premise, in.Message, source, in.Revision)
			}
		case "retire", "restore":
			result, err = tx.ExecContext(ctx, `UPDATE topic_notes SET revision=?1,active=?2,changed_by='' WHERE message_id=?3 AND thread_id=?4 AND revision=?5 AND active<>?2`, version, in.Action == "restore", in.Message, source, in.Revision)
		case "acknowledge":
			result, err = tx.ExecContext(ctx, `UPDATE topic_notes SET revision=?,changed_by='' WHERE message_id=? AND thread_id=? AND revision=? AND changed_by<>''`, version, in.Message, source, in.Revision)
		case "forget":
			result, err = tx.ExecContext(ctx, `DELETE FROM topic_notes WHERE message_id=? AND thread_id=? AND revision=?`, in.Message, source, in.Revision)
		default:
			return ErrChangedSince
		}
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n != 1 {
			return ErrChangedSince
		}
		return err
	})
}

// FlagPremise records a suggestion, never a change of the owner's decision.
// Accept only an unchanged pair of live notes in the original topic.
func (s *Store) FlagPremise(ctx context.Context, topic domain.ThreadID, old, newer TopicNote, when time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE topic_notes SET revision=?1,changed_by=?2,changed_at=?3
 WHERE message_id=?4 AND revision=?5 AND active=1 AND kind='decision' AND premise<>''
 AND thread_id IN (SELECT id FROM threads WHERE topic_id=?6)
 AND EXISTS(SELECT 1 FROM topic_notes n JOIN threads t ON t.id=n.thread_id
  WHERE n.message_id=?2 AND n.revision=?7 AND n.active=1 AND n.kind='decision' AND t.topic_id=?6 AND n.rowid>topic_notes.rowid)`,
		domain.NewID("nt"), newer.Message, when.UTC().Format(time.RFC3339Nano), old.Message, old.Revision, topic, newer.Revision)
	return err
}
