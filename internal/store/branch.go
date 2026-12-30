package store

import (
	"context"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
)

// SaidUpTo reads what stood in a conversation when a certain answer was given, that
// answer last. What the owner has said anew since still stood there then, see ReplaceFrom.
func (s *Store) SaidUpTo(ctx context.Context, thread domain.ThreadID, answer domain.MessageID) ([]domain.Message, error) {
	rows, err := s.reader.QueryContext(ctx, `WITH here AS (SELECT rowid AS n FROM messages WHERE id=?2 AND thread_id=?1)
 SELECT id,session_id,sender_type,sender_id,content,coalesce(attachments_json,'[]'),external_msg_id,recalled AND (replaced_by='' OR replaced_by LIKE '%/recalled'),truncated,unfinished,transcript_ref,created_at
 FROM messages m,here WHERE thread_id=?1 AND m.rowid<=n AND NOT (sender_type='user' AND sender_id='handoff')
 AND (replaced_by='' OR coalesce((SELECT rowid FROM messages WHERE id=replace(m.replaced_by,'/recalled','')),n+1)>n)
 ORDER BY rtrim(created_at,'Z'),m.rowid`, thread, answer)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Message
	for rows.Next() {
		m := domain.Message{ThreadID: thread}
		var files, at string
		if err = rows.Scan(&m.ID, &m.SessionID, &m.SenderType, &m.SenderID, &m.Content, &files, &m.ExternalMsgID, &m.Recalled, &m.Truncated, &m.Unfinished, &m.TranscriptRef, &at); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(files), &m.Attachments)
		if m.CreatedAt = parseTime(at); m.Recalled {
			m.Content, m.Attachments = "", nil
		} else if m.SenderType == "user" {
			m.Content = publicMessageText(m.Content)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
