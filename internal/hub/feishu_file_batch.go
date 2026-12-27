package hub

import (
	"context"
	"encoding/json"
	"time"

	"github.com/open-alex/alex/internal/say"
)

// File grouping has an absolute limit from the first upload. Files queued
// through an outage cannot become a fresh batch when they arrive together.
const fileWindow = time.Minute

func withinFileWindow(first, next time.Time) bool {
	return !first.IsZero() && !next.Before(first) && next.Sub(first) < fileWindow
}

func (t *feishuTaken) firstFileAt() time.Time {
	if !t.ev.firstPart.IsZero() {
		return t.ev.firstPart
	}
	return t.ev.sentAt
}

func (t *feishuTaken) samePrivateLine(prior *feishuTaken) bool {
	a, b := t.ev, prior.ev
	return a.ChatType == "p2p" && b.ChatType == "p2p" && a.ChatID != "" && a.ChatID == b.ChatID &&
		a.SenderID != "" && a.SenderID == b.SenderID && a.ThreadID == b.ThreadID && a.bot.scopeID() == b.bot.scopeID() &&
		a.ownerBinding != "" && a.ownerBinding == b.ownerBinding &&
		t.reply.route.OwnerScope != "" && t.reply.route.OwnerScope == prior.reply.route.OwnerScope
}

// Persist only timing, never file names, content, URLs or old words. The
// existing inbound row identifies the verified owner, bot, DM and topic.
type fileIssue struct {
	Sent   time.Time `json:"sent"`
	Failed time.Time `json:"failed"`
}

func unreadBatch(ctx context.Context, h *Hub, reply *feishuReply, ev FeishuInboundEvent, cause error) error {
	if reply.route.OwnerScope == "" || !h.verifiedOwner(ctx, reply.route.OwnerScope) {
		return cause
	}
	issue := &fileIssue{Sent: ev.sentAt, Failed: h.now()}
	reply.route.MissingFiles = issue
	_, _ = h.store.PatchOutbox(context.WithoutCancel(ctx), reply.id, OutboxPayload{MissingFiles: issue})
	if len(ev.resources) <= 1 {
		return cause
	}
	images := 0
	origins := map[string]bool{ev.MessageID: true}
	for _, a := range ev.resources {
		if a.Kind == "image" {
			images++
		}
		if origins[a.From] || !isValidFeishuMessageID(a.From) {
			continue
		}
		origins[a.From] = true
		// The last message gets the only explanation. Give the other
		// uploads the same failure mark, with no duplicate replies.
		if client, ok := reply.client.(FeishuRichClient); ok {
			h.feishuLive.background(func() {
				bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				h.feishuLive.reactions.SetState(bg, client, a.From, FeishuReactionFailed)
				h.feishuLive.reactions.Forget(a.From)
			})
		}
	}
	return say.Errorf("%w。这批有 %d 张图片和 %d 份文件，整批都没有交给助手。请把这些附件和问题一起重发，或到网页上传。", cause, images, len(ev.resources)-images)
}

// Only the immediately following private sentence may learn that files
// are missing. It receives neither a previous message nor another file.
func (t *feishuTaken) followsMissingFiles(ctx context.Context, h *Hub) bool {
	r := t.reply.route
	if r.OwnerScope == "" || t.ev.ParentID != "" || len(t.ev.resources) > 0 || (t.ev.MsgType != "text" && t.ev.MsgType != "post") {
		return false
	}
	var prior OutboxPayload
	if t.before != nil {
		if !t.samePrivateLine(t.before) || t.before.isGone() {
			return false
		}
		prior = t.before.reply.route
	} else {
		// After restart, consult just the last inbound row for this chat.
		// The recovery window is bounded even on a very busy Hub.
		var raw string
		err := h.store.Reader().QueryRowContext(ctx, `SELECT p.payload_json FROM outbox AS current JOIN outbox AS p
 ON p.rowid BETWEEN current.rowid-256 AND current.rowid-1
 WHERE current.id=? AND p.channel='feishu' AND p.idempotency_key GLOB 'feishu-reply-*'
 AND json_valid(p.payload_json) AND json_extract(p.payload_json,'$.inbound')=1
 AND json_extract(p.payload_json,'$.chat_id')=? AND coalesce(json_extract(p.payload_json,'$.bot_scope'),'')=?
 ORDER BY p.rowid DESC LIMIT 1`, t.reply.id, r.ChatID, r.BotScope).Scan(&raw)
		if err != nil || json.Unmarshal([]byte(raw), &prior) != nil {
			return false
		}
	}
	bad := prior.MissingFiles
	return bad != nil && prior.OwnerScope == r.OwnerScope && prior.ChatType == "p2p" && prior.FeishuThreadID == r.FeishuThreadID &&
		withinFileWindow(bad.Sent, t.ev.sentAt) && withinFileWindow(bad.Failed, h.now())
}
