package hub

import (
	"context"
	"fmt"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const sessionSend = "session_send"

// tellConversation goes on with a conversation although nobody typed anything.
// The page shows notice, the model gets words. It is still the owner's
// conversation, so the executor keeps what it knows, but these are not his words,
// and nothing he alone may ask for comes of them. With only, the turn has that one
// tool and no other.
func tellConversation(ctx context.Context, h *Hub, tid domain.ThreadID, channel, notice, words, only string) (SendResult, error) {
	req := SendRequest{ThreadID: tid, Channel: channel, Prompt: notice, controlNotice: notice, modelPrompt: words, onlyTool: only}
	req.ownerBinding, req.saidAt = ownersSeat(ctx, h, tid)
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if err == nil {
		req.PermissionMode = last.PermissionMode
	}
	if only != "" && (!holdsToOne(last.Harness) || !h.nodes.oneTool(last.NodeID)) {
		if on, who, err := whoHolds(ctx, h, last.NodeID, ""); err == nil {
			req.NodeName, req.Harness, req.Model, req.Effort = string(on.ID), who.Harness, who.Model, who.Effort
		}
	}
	return h.Send(ctx, req)
}

// ownersSeat is where the owner himself last spoke in a conversation, if he did.
func ownersSeat(ctx context.Context, h *Hub, tid domain.ThreadID) (binding, said string) {
	var entry string
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT s.value FROM messages m JOIN system_state s ON s.key='owner-word:'||m.id
 WHERE m.thread_id=? ORDER BY m.rowid DESC LIMIT 1`, tid).Scan(&entry)
	switch entry {
	case "":
		return "", ""
	case entryFeishu:
		return feishuOwnerBinding(h.GetFeishuConfig(ctx)), "feishu"
	}
	return webOwner, "web"
}

// asNotice is how a message looks that nobody typed.
func asNotice(m domain.Message, req SendRequest) domain.Message {
	if req.controlNotice != "" {
		m.SenderType, m.SenderID, m.Direction, m.Content = "system", "hub-control", "internal", req.controlNotice
		if req.Channel == sessionSend {
			m.SenderID = sessionSend
		}
	}
	return m
}

// carryWords takes what the model of one conversation wants another one to know.
func carryWords(ctx context.Context, h *Hub, from domain.Session, to domain.SessionID, message string) (map[string]any, error) {
	target, err := h.store.GetSession(ctx, to)
	if err != nil {
		return nil, fmt.Errorf("target session %q not found: %w", to, err)
	}
	title := string(from.ThreadID)
	if th, err := h.store.GetThread(ctx, from.ThreadID); err == nil && th.Title != "" {
		title = th.Title
	}
	words := say.T("《%s》带来的话，不是本人说的：", plainLabel(title, 60)) + "\n\n" + message
	res, err := tellConversation(ctx, h, target.ThreadID, sessionSend, words, words, "")
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"target_session_id": res.SessionID,
		"thread_id":         res.ThreadID,
		"steered":           res.Steered,
		"waits":             res.StatusText,
		"queued":            res.Queued,
		"queue_pos":         res.QueuePos,
	}, nil
}
