package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Separate from threads.unread, which is a requested notification, affects
// the app badge, and can be cleared by Feishu. This is just a sidebar dot.
// Keep only the latest unseen answer and never mark historical messages.
const unreadReply = "unread-reply:"

// LongTurn is what he does not sit and wait for.
const LongTurn = 5 * time.Minute

// Mark a single settled chat reply, in the same transaction as completion.
// Interrupted deliveries, partial output and owner actions (including
// tell_when_done and schedules) have their own presentation.
//
// What is said on the front page is answered before his eyes. If it took long he may
// have left by then, so that counts as unseen too until a page has shown it.
func markReply(ctx context.Context, tx *sql.Tx, id string, sid domain.SessionID) error {
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO system_state(key,value)
 SELECT '`+unreadReply+`'||m.thread_id,m.id FROM instructions i
 JOIN messages m ON m.id=json_extract(i.item,'$.reply_message_id') AND m.session_id=i.session_id
 JOIN messages u ON u.id=json_extract(i.item,'$.input_message_id') AND u.thread_id=m.thread_id
 JOIN system_state proof ON proof.key='owner-word:'||u.id AND proof.value='web'
 WHERE i.id=? AND i.session_id=? AND i.source='chat' AND i.delivery='done'
 AND (json_extract(i.item,'$.from_chat_page') OR (julianday(i.updated_at)-julianday((SELECT MIN(COALESCE(json_extract(b.item,'$.started_at'),json_extract(b.item,'$.enqueued_at')))
   FROM instructions b JOIN sessions s ON s.id=b.session_id AND s.thread_id=m.thread_id WHERE b.source='chat' AND json_extract(b.item,'$.input_message_id')=u.id)))*86400>=?)
 AND json_extract(i.item,'$.stop_requested_at') IS NULL
 AND m.sender_type='assistant' AND NOT m.unfinished AND NOT m.recalled AND trim(m.content, char(9,10,13,32))<>''
 AND u.sender_type='user' AND NOT u.recalled
 AND NOT EXISTS(SELECT 1 FROM system_state s WHERE s.key>='owner-request:'||u.id||':' AND s.key<'owner-request:'||u.id||';')`, id, sid, LongTurn.Seconds())
	return err
}

func (s *Store) UnreadReplies(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]domain.MessageID, error) {
	out := map[domain.ThreadID]domain.MessageID{}
	if len(ids) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT m.thread_id,m.id FROM json_each(?) j
 JOIN system_state s ON s.key='`+unreadReply+`'||j.value
 JOIN messages m ON m.id=s.value AND m.thread_id=j.value AND NOT m.recalled`, string(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var tid domain.ThreadID
		var reply domain.MessageID
		if err = rows.Scan(&tid, &reply); err != nil {
			return nil, err
		}
		out[tid] = reply
	}
	return out, rows.Err()
}

// A late receipt from another page cannot clear a more recent answer.
func (s *Store) SawReply(ctx context.Context, tid domain.ThreadID, reply string) (bool, error) {
	return s.TakeSystemState(ctx, unreadReply+string(tid), reply)
}
