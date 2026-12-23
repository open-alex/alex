package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// feishuShown is what became of a message from Feishu so far.
type feishuShown struct {
	Turn domain.MessageID `json:"turn,omitempty"` // the message that began the turn which answers this one
}

var feishuMerged = say.Later("你又补了一句，结果回在后一句下面。")

// feishuReplyKey names the row that answers m, the sentence a turn was asked
// with. What was said on the page has none.
const feishuReplyKey = `'feishu-reply-'||(SELECT CASE WHEN f.sender_id='feishu' THEN f.external_msg_id END FROM messages f
  WHERE f.thread_id=m.thread_id AND f.sender_type='user' AND f.sender_id<>'handoff' AND f.rowid<=m.rowid ORDER BY f.rowid DESC LIMIT 1)`

// joinTurn notes which turn answers a message. When it was added to a turn that
// was already going on, it takes the answer over from the messages before it.
func joinTurn(ctx context.Context, h *Hub, id domain.OutboxID, res SendResult) {
	ctx = context.WithoutCancel(ctx)
	var turn domain.MessageID
	var key sql.NullString
	err := h.store.Reader().QueryRowContext(ctx, `SELECT m.id, `+feishuReplyKey+` FROM instructions i JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id')
 WHERE i.session_id=? AND (i.delivery<>'queued' OR ?) ORDER BY i.rowid DESC LIMIT 1`, res.SessionID, !res.Steered).Scan(&turn, &key)
	if err == nil && res.Steered {
		for _, row := range waitingReplies(ctx, h, turn, key.String) {
			if row.ID != id {
				_, _ = h.store.UpdateOutboxStatus(ctx, row.ID, "canceled", 0)
			}
		}
	}
	if err == nil {
		_, err = h.store.PatchOutbox(ctx, id, OutboxPayload{Shown: feishuShown{Turn: turn}})
	}
	if err != nil {
		feishuLog("没记下对话 %s 里的这句由哪一轮来回: %v", res.ThreadID, err)
	}
}

// waitingReplies lists the messages from Feishu that a turn has yet to answer,
// oldest first.
func waitingReplies(ctx context.Context, h *Hub, turn domain.MessageID, key string) []domain.OutboxEntry {
	rows, err := h.store.ListOutbox(ctx, "pending")
	if err != nil {
		feishuLog("没能读出等着回的消息: %v", err)
	}
	return slices.DeleteFunc(rows, func(row domain.OutboxEntry) bool {
		var p OutboxPayload
		return row.Channel != "feishu" || json.Unmarshal([]byte(row.PayloadJSON), &p) != nil || strings.TrimSpace(p.Text) != "" || p.Shown.Turn != turn && row.IdempotencyKey != key
	})
}

// endedUnseen tells whether a turn ended before its card was there to hear of
// it. The words are in the row for the outbox worker, or else returned.
func endedUnseen(ctx context.Context, h *Hub, id domain.OutboxID) (told, over bool, words string) {
	var turn domain.Message
	err := h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(json_extract(o.payload_json,'$.text'),'')<>'', m.id, m.thread_id,
  NOT EXISTS(SELECT 1 FROM instructions i WHERE json_extract(i.item,'$.input_message_id')=m.id AND i.status='in_flight')
 FROM outbox o JOIN messages m ON m.id=json_extract(o.payload_json,'$.shown.turn') WHERE o.id=?`, id).Scan(&told, &turn.ID, &turn.ThreadID, &over)
	if err == nil && over && !told {
		_, words, _ = answerTo(ctx, h, turn)
	}
	return told, over, words
}

// attachPendingFeishuReply puts the words that end a turn into the row of the
// message that asked for it. What was asked on the page has no such row.
func (h *Hub) attachPendingFeishuReply(ctx context.Context, threadID domain.ThreadID, session domain.SessionID, command, text string) {
	if threadID == "" {
		return
	}
	var key sql.NullString
	var turn domain.MessageID
	var id, author, done string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT m.id, `+feishuReplyKey+`, i.id, coalesce(json_extract(i.item,'$.author_id'),''),
  coalesce((SELECT group_concat(r.content, char(10)||char(10)) FROM messages r WHERE r.thread_id=m.thread_id AND r.sender_id='`+receiptSender+`' AND r.rowid>(
    SELECT MAX(f.rowid) FROM messages f WHERE f.thread_id=m.thread_id AND f.sender_type='user' AND f.sender_id<>'handoff' AND f.rowid<=m.rowid)),'')
  FROM instructions i JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id')
  WHERE i.id=?1 OR ?1='' AND i.session_id=?2 AND i.delivery<>'queued' ORDER BY i.rowid DESC LIMIT 1`, command, session).Scan(&turn, &key, &id, &author, &done)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			feishuLog("没查到对话 %s 的回答属于哪条消息: %v", threadID, err)
		}
		return
	}
	if author == "condition" {
		followUpInFeishu(ctx, h, threadID, "wake-"+id, text)
		return
	}
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	if done != "" {
		text += "\n\n" + done
	}
	if rows := waitingReplies(ctx, h, turn, key.String); len(rows) > 0 {
		if _, err := h.store.PatchOutbox(ctx, rows[len(rows)-1].ID, OutboxPayload{Text: text}); err != nil {
			feishuLog("没能记下要回的话: %v", err)
		}
	}
}
