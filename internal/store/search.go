package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// MessageHit is one message found by its own words.
type MessageHit struct {
	domain.Message
	ThreadTitle string
	External    bool // said in an external group
}

// searchable leaves out what was taken back and what somebody outside said, which
// is data, not a memory.
const searchable = `recalled=0 AND NOT (sender_type='user' AND (sender_id='handoff' OR sender_id='feishu' AND instr(content,'<external_data nonce=')>0))`

// anywhere is the LIKE pattern of a word with any text around it.
func anywhere(word string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(word) + "%"
}

// SearchMessages looks for the words as written. Reading the text itself keeps two-character
// Chinese words, versions, paths and file names findable, which a word index splits or joins.
// asking is the conversation whose current question, with lines added since, must not find itself.
func (s *Store) SearchMessages(ctx context.Context, query string, limit int, asking domain.ThreadID) ([]MessageHit, error) {
	words := strings.Fields(query)
	if len(words) == 0 {
		return nil, nil
	}
	if len(words) > 8 {
		// Longer words say more about what is wanted than "what" or "the".
		slices.SortStableFunc(words, func(a, b string) int { return len(b) - len(a) })
		words = words[:8]
	}
	args := []any{}
	for _, w := range words {
		args = append(args, anywhere(w))
	}
	// Two lines per conversation come first, so one long conversation cannot hide the others.
	// A schedule opens a conversation for every run, so all of its runs count as one.
	rows, err := s.reader.QueryContext(ctx, `WITH hit AS (
  SELECT rowid AS id,thread_id,rtrim(created_at,'Z') AS at,`+strings.Repeat(`(content LIKE ? ESCAPE '\')+`, len(words))+`0 AS score FROM messages
  WHERE score>0 AND `+searchable+`
  AND NOT (thread_id=@asking AND sender_type='user' AND rowid>COALESCE((SELECT max(rowid) FROM messages WHERE thread_id=@asking AND sender_type<>'user'
   AND rowid<(SELECT max(rowid) FROM messages WHERE thread_id=@asking AND sender_type='user')),0))
 ), ranked AS (SELECT *,row_number() OVER (PARTITION BY COALESCE((SELECT c.id FROM threads t JOIN chats c ON c.id=t.chat_id WHERE t.id=thread_id AND c.channel='trigger'),thread_id)
  ORDER BY score DESC,at DESC,id DESC)>2 AS more FROM hit)
 SELECT m.id,m.chat_id,m.thread_id,m.session_id,m.sender_type,m.sender_id,m.direction,m.content,m.external_msg_id,m.truncated,m.transcript_ref,m.token_estimate,m.created_at,
  COALESCE(t.title,''),COALESCE(c.trust_domain,'') LIKE 'ext:%'
 FROM ranked r JOIN messages m ON m.rowid=r.id LEFT JOIN threads t ON t.id=m.thread_id LEFT JOIN chats c ON c.id=t.chat_id
 ORDER BY r.score DESC,r.more,r.at DESC,r.id DESC LIMIT ?`, append(args, sql.Named("asking", asking), limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []MessageHit
	for rows.Next() {
		var h MessageHit
		var at string
		if err := rows.Scan(&h.ID, &h.ChatID, &h.ThreadID, &h.SessionID, &h.SenderType, &h.SenderID, &h.Direction, &h.Content, &h.ExternalMsgID,
			&h.Truncated, &h.TranscriptRef, &h.TokenEstimate, &at, &h.ThreadTitle, &h.External); err != nil {
			return nil, err
		}
		h.CreatedAt = parseTime(at)
		out = append(out, h)
	}
	return out, rows.Err()
}

// FindThreads returns the conversations with these words in the title as they are,
// or with all of them in one message, latest first.
func (s *Store) FindThreads(ctx context.Context, query string, limit int) ([]domain.Thread, error) {
	words := strings.Fields(query)
	words = words[:min(len(words), 50)]
	args := []any{anywhere(strings.TrimSpace(query))}
	for _, w := range words {
		args = append(args, anywhere(w))
	}
	return s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads WHERE title LIKE ? ESCAPE '\'
		OR id IN (SELECT thread_id FROM messages WHERE `+searchable+strings.Repeat(` AND content LIKE ? ESCAPE '\'`, len(words))+`)
		ORDER BY rtrim(updated_at,'Z') DESC,rowid DESC LIMIT ?`, append(args, limit)...)
}

// ThreadTexts returns the beginning of every message of some conversations, by conversation.
func (s *Store) ThreadTexts(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]string, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT thread_id,group_concat(substr(content,1,1000),char(10)) FROM messages
 WHERE sender_type IN ('user','assistant') AND thread_id IN (SELECT value FROM json_each(?)) GROUP BY thread_id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.ThreadID]string{}
	for rows.Next() {
		var id domain.ThreadID
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, err
		}
		out[id] = text
	}
	return out, rows.Err()
}
