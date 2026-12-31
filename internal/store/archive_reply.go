package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// ArchiveReply pins the final answer to its instruction and revision. Never
// substitute the latest message in a conversation (which may have moved on).
// An existing archive is checked against its original reply, not a newer one.
func (s *Store) ArchiveReply(ctx context.Context, agent domain.AgentID, mid domain.MissionID, rid string, reply domain.MessageID) (MissionMailboxItem, error) {
	var raw, created, content string
	var rev int
	err := s.reader.QueryRowContext(ctx, `SELECT i.item,r.created_at,a.content,r.revision_no
 FROM missions m JOIN mission_revisions r ON r.mission_id=m.id AND r.id=?3
 JOIN instructions i ON i.rowid=(SELECT max(x.rowid) FROM instructions x WHERE x.mission_id=m.id AND x.source IN ('mission','chat')
   AND (?4='' OR json_extract(x.item,'$.reply_message_id')=?4))
 JOIN threads t ON t.id=json_extract(i.item,'$.thread_id') AND t.agent_id=m.agent_id
 JOIN messages a ON a.id=json_extract(i.item,'$.reply_message_id') AND a.thread_id=t.id AND a.session_id=i.session_id
 WHERE m.id=?2 AND m.agent_id=?1 AND r.author_id='owner'
 AND (?4<>'' OR m.status='completed' AND r.id=m.current_revision_id)
 AND i.id=json_extract(i.item,'$.command_id') AND i.id=json_extract(i.item,'$.id') AND i.session_id<>'' AND i.status='done' AND i.delivery='done'
 AND a.sender_type='assistant' AND a.recalled=0 AND a.unfinished=0 AND a.truncated=0
 AND NOT EXISTS(SELECT 1 FROM messages q WHERE q.id=json_extract(i.item,'$.input_message_id') AND q.recalled<>0)`,
		agent, mid, rid, reply).Scan(&raw, &created, &content, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return MissionMailboxItem{}, nil
	}
	if err != nil {
		return MissionMailboxItem{}, err
	}
	var item MissionMailboxItem
	if err = json.Unmarshal([]byte(raw), &item); err != nil {
		return MissionMailboxItem{}, err
	}
	if item.Others || !item.Proved || item.MissionID != mid || item.Advance != nil && item.Advance.Phase != "work" {
		return MissionMailboxItem{}, nil
	}
	if !item.currentFor(rev, parseTime(created)) {
		return MissionMailboxItem{}, nil
	}
	item.Result = RedactAndBoundPreview(item.Closing(content), 1200)
	return item, nil
}

// Closing is the answer that a turn ended with, without what was said on the way.
func (it MissionMailboxItem) Closing(content string) string {
	content = strings.TrimSpace(content)
	if n := it.LastAnswer; n > 0 && n < len(content) && content[len(content)-n-1] == '\n' {
		content = content[len(content)-n:]
	}
	return content
}

// Capture only identifiers at the transition. The archive must recheck the
// author's access to the pinned evidence, even after a revision or a restart.
// Restoring an archived goal does not constitute new acceptance.
func (s *Store) migrateCompletions(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS knowledge_completions(
 revision TEXT PRIMARY KEY, finished TEXT NOT NULL,reply TEXT NOT NULL,attempt INTEGER NOT NULL DEFAULT 0);
 CREATE TRIGGER IF NOT EXISTS remember_completion AFTER UPDATE OF status ON missions
 WHEN new.status='completed' AND old.status NOT IN ('completed','archived') AND new.current_revision_id<>''
 BEGIN
 INSERT OR IGNORE INTO knowledge_completions(revision,finished,reply)
 SELECT new.current_revision_id,new.updated_at,coalesce((SELECT json_extract(item,'$.reply_message_id')
 FROM instructions WHERE mission_id=new.id AND source IN ('mission','chat') AND json_valid(item)
 ORDER BY rowid DESC LIMIT 1),'') WHERE EXISTS(SELECT 1 FROM mission_revisions WHERE id=new.current_revision_id AND author_id='owner');
 END;
 INSERT OR IGNORE INTO knowledge_completions(revision,finished,reply)
 SELECT m.current_revision_id,m.updated_at,coalesce((SELECT json_extract(item,'$.reply_message_id')
 FROM instructions WHERE mission_id=m.id AND source IN ('mission','chat') AND json_valid(item)
 ORDER BY rowid DESC LIMIT 1),'') FROM missions m WHERE m.status='completed'
 AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='knowledge-completions-installed');
 INSERT OR IGNORE INTO system_state(key,value)VALUES('knowledge-completions-installed','1');`)
	if err != nil {
		return err
	}
	// The note is the entry that a model has written, until it is filed. What was filed
	// before that were copies of an order and an answer. They are written again.
	return s.ensureColumn(ctx, "knowledge_completions", "note", `
 ALTER TABLE knowledge_completions ADD COLUMN note TEXT NOT NULL DEFAULT '';
 ALTER TABLE knowledge_completions ADD COLUMN retry INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE knowledge_completions ADD COLUMN copied INTEGER NOT NULL DEFAULT 0;
 UPDATE knowledge_completions SET copied=1 WHERE EXISTS(SELECT 1 FROM system_state WHERE key='knowledge-archived:'||revision);`)
}

// ArchiveWords is what was said in some conversations up to an answer, or up to a time:
// his own words, and the last answers.
func (s *Store) ArchiveWords(ctx context.Context, owner string, threads []domain.ThreadID, reply domain.MessageID, until string) (said []Saying, answers []string, err error) {
	in, _ := json.Marshal(threads)
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id,m.sender_type,m.content FROM messages m JOIN json_each(?1) t ON t.value=m.thread_id
 WHERE m.recalled=0 AND m.unfinished=0 AND m.truncated=0 AND m.replaced_by=''
 AND CASE WHEN ?2<>'' THEN m.rowid<=(SELECT rowid FROM messages WHERE id=?2) ELSE rtrim(m.created_at,'Z')<=rtrim(?3,'Z') END
 AND (m.sender_type='user' OR m.sender_type='assistant' AND m.sender_id NOT GLOB 'hub-*') ORDER BY m.rowid`, string(in), reply, until)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	before := map[domain.MessageID]bool{}
	for rows.Next() {
		var id domain.MessageID
		var who, text string
		if err = rows.Scan(&id, &who, &text); err != nil {
			return nil, nil, err
		}
		if who == "user" {
			before[id] = true
		} else if strings.TrimSpace(text) != "" {
			answers = append(answers, text)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	after := map[domain.ThreadID]domain.MessageID{}
	for _, id := range threads {
		after[id] = ""
	}
	said, err = s.OwnersWords(ctx, owner, after)
	return slices.DeleteFunc(said, func(w Saying) bool { return !before[w.ID] }), answers, err
}
