package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
)

// TopicDraft holds enough to ask about filing a conversation, not enough to
// send work to it. Neither the question nor the text is stored in a review.
type TopicDraft struct {
	ID   domain.ThreadID
	Chat domain.ChatID
	Last domain.MessageID
	decide.Matter
}

// Only take words actually verified at the time, and from one private chat.
// A shared, revoked, unverified or mixed conversation is never a candidate.
// A coverage request hands over many tasks that have nothing to do with one another.
var topicSource = aMatter + `
 AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.thread_id=t.id AND s.status='detached_external')
 AND t.begun_by='owner' AND t.archived_at='' AND t.topic_id=t.id
 AND t.chat_id IN (SELECT id FROM chats WHERE channel IN ('web','feishu'))
 AND NOT EXISTS (SELECT 1 FROM system_state WHERE key='` + coverageKey("") + `'||t.id)
 AND NOT EXISTS (SELECT 1 FROM messages m LEFT JOIN system_state o ON o.key='owner-word:'||m.id
   WHERE m.thread_id=t.id AND m.replaced_by='' AND (m.recalled OR (m.sender_type='user' AND coalesce(o.value,'') NOT IN ('web',?2))))
 AND NOT EXISTS (SELECT 1 FROM topic_reviews r WHERE r.thread_id=t.id AND r.dismissed)`

// Never move the head of an existing topic, or a conversation it was once
// the owner's decision to move, even if they then took the change back.
const canSuggest = `t.topic_by='' AND t.came_from=''
 AND NOT EXISTS (SELECT 1 FROM threads x WHERE x.topic_id=t.id AND x.id<>t.id)
 AND NOT EXISTS (SELECT 1 FROM topic_moves m WHERE m.thread_id=t.id)`

var topicSummary = `SELECT t.id,t.chat_id,a.id,t.title,substr(f.content,1,500),substr(a.content,1,1500)
 FROM threads t
 JOIN messages f ON f.rowid=(SELECT min(rowid) FROM messages WHERE thread_id=t.id AND sender_type='user')
 JOIN messages a ON a.rowid=(SELECT max(rowid) FROM messages WHERE thread_id=t.id AND sender_type IN ('user','assistant'))
 WHERE a.sender_type='assistant' AND NOT a.unfinished AND a.sender_id NOT GLOB 'hub-*' AND ` + topicSource

func readDraft(row interface{ Scan(...any) error }) (d TopicDraft, err error) {
	err = row.Scan(&d.ID, &d.Chat, &d.Last, &d.Title, &d.First, &d.Answer)
	return d, err
}

// TopicDrafts returns this conversation and older heads. No model gets this
// list: the caller first selects a small number of relevant candidates.
func (s *Store) TopicDrafts(ctx context.Context, id domain.ThreadID, binding string) (TopicDraft, []TopicDraft, error) {
	him := "feishu " + binding
	d, err := readDraft(s.reader.QueryRowContext(ctx, topicSummary+`
 AND t.id=?1 AND `+canSuggest+`
 AND NOT EXISTS (SELECT 1 FROM topic_reviews r WHERE r.thread_id=t.id AND (r.answer_id=a.id OR r.attempts>=3 OR r.proposed<>''))`, id, him))
	if err != nil {
		return d, nil, err
	}
	rows, err := s.reader.QueryContext(ctx, topicSummary+`
 AND t.rowid<(SELECT rowid FROM threads WHERE id=?1) AND t.chat_id=?3 AND t.topic_by<>'owner'
 ORDER BY t.updated_at DESC LIMIT 200`, id, him, d.Chat)
	if err != nil {
		return d, nil, err
	}
	defer func() { _ = rows.Close() }()
	var earlier []TopicDraft
	for rows.Next() {
		one, err := readDraft(rows)
		if err != nil {
			return d, nil, err
		}
		earlier = append(earlier, one)
	}
	return d, earlier, rows.Err()
}

// BeginTopicReview ensures repeated completion events and a restart never
// cause a second question about the same answer.
func (s *Store) BeginTopicReview(ctx context.Context, d TopicDraft) (bool, error) {
	r, err := s.writer.ExecContext(ctx, `INSERT INTO topic_reviews(thread_id,answer_id,attempts)
 VALUES(?,?,1) ON CONFLICT(thread_id) DO UPDATE SET answer_id=excluded.answer_id,attempts=attempts+1
 WHERE attempts<3 AND answer_id<>excluded.answer_id AND proposed='' AND NOT dismissed`, d.ID, d.Last)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// Correcting three of the last twenty automatically filed conversations
// suspends further automatic changes. Undoing a correction counts in his favour.
func (s *Store) TopicPaused(ctx context.Context) (bool, error) {
	return topicPaused(ctx, s.reader)
}

func topicPaused(ctx context.Context, db topicWriter) (bool, error) {
	var paused bool
	err := db.QueryRowContext(ctx, `SELECT count(*)>=3 FROM
 (SELECT * FROM topic_moves WHERE to_by='auto' AND from_by='' ORDER BY rowid DESC LIMIT 20) a
 JOIN threads t ON t.id=a.thread_id WHERE a.undone_at<>'' OR t.topic_id<>a.to_topic OR t.topic_by<>'auto'`).Scan(&paused)
	return paused, err
}

// FinishTopicReview compares both snapshots inside the writing transaction.
// An intervening recall, answer, move, archive or rename wins over a slow model.
func (s *Store) FinishTopicReview(ctx context.Context, d, target TopicDraft, binding string, among []domain.ThreadID, sure float64, auto bool) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		for _, one := range []TopicDraft{d, target} {
			check := topicSummary + " AND t.id=?1"
			if one.ID == d.ID {
				check += " AND " + canSuggest
			}
			fresh, err := readDraft(tx.QueryRowContext(ctx, check, one.ID, "feishu "+binding))
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if fresh != one || d.Chat != target.Chat || d.ID == target.ID {
				return ErrChangedSince
			}
		}
		change := ""
		if auto {
			paused, err := topicPaused(ctx, tx)
			if err != nil {
				return err
			}
			if !paused {
				change = domain.NewID("top")
				if err := move(ctx, tx, change, []domain.ThreadID{d.ID}, target.ID, "auto"); err != nil {
					return err
				}
				raw, err := json.Marshal(among)
				if err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "UPDATE topic_moves SET sure=?, among=? WHERE change=?", sure, string(raw), change); err != nil {
					return err
				}
			}
		}
		r, err := tx.ExecContext(ctx, `UPDATE topic_reviews SET proposed=?,applied=? WHERE thread_id=? AND answer_id=? AND proposed='' AND NOT dismissed`, target.ID, change, d.ID, d.Last)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err == nil && n != 1 {
			return ErrChangedSince
		}
		return err
	})
}

type TopicAdvice struct {
	ID     domain.ThreadID `json:"id"`
	Title  string          `json:"title"`
	Change string          `json:"change,omitempty"`
}

// TopicAdviceFor shows one small action by the answer that prompted it.
// A proposal is retired by a manual move or an undo, even after a restart.
func (s *Store) TopicAdviceFor(ctx context.Context, ids []domain.ThreadID) (map[domain.MessageID]TopicAdvice, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT r.answer_id,p.id,p.title,r.applied FROM topic_reviews r
 JOIN threads t ON t.id=r.thread_id JOIN threads p ON p.id=r.proposed AND p.topic_id=p.id AND p.chat_id=t.chat_id
 WHERE r.thread_id IN (SELECT value FROM json_each(?)) AND NOT r.dismissed AND p.archived_at=''
 AND ((r.applied='' AND `+canSuggest+`) OR
 (r.applied<>'' AND t.topic_id=p.id AND t.topic_by='auto' AND EXISTS(SELECT 1 FROM topic_moves WHERE change=r.applied AND undone_at='')))`, string(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MessageID]TopicAdvice{}
	for rows.Next() {
		var id domain.MessageID
		var one TopicAdvice
		if err := rows.Scan(&id, &one.ID, &one.Title, &one.Change); err != nil {
			return nil, err
		}
		out[id] = one
	}
	return out, rows.Err()
}

func (s *Store) DismissTopicAdvice(ctx context.Context, id, with domain.ThreadID) error {
	r, err := s.writer.ExecContext(ctx, `UPDATE topic_reviews SET dismissed=1 WHERE thread_id=? AND proposed=? AND applied='' AND proposed<>''`, id, with)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
