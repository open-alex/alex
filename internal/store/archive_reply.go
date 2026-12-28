package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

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
	item.Result = RedactAndBoundPreview(content, 1200)
	return item, nil
}
