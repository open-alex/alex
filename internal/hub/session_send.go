package hub

import (
	"context"
	"fmt"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	sessionSend = "session_send" // channel of what one conversation tells another

	// maxHops is how often models may pass on what comes of one sentence. Two
	// conversations that keep answering each other stop there.
	maxHops = 2
)

// tellConversation goes on with a conversation of the owner's although nobody
// typed anything. The page shows notice, the model gets words. The executor keeps
// what it knows, but these are not his words, and nothing he alone may ask for
// comes of them. With only, the turn has that one tool and no other, and leaves
// the permission of the conversation as it is.
func tellConversation(ctx context.Context, h *Hub, tid domain.ThreadID, notice, words, only string) (SendResult, error) {
	req := SendRequest{by: speaker{Name: itself, Proved: true}, ThreadID: tid, Channel: "web", Prompt: notice, controlNotice: notice, modelPrompt: words, onlyTool: only}
	req.ownerBinding, req.saidAt = whoseConversation(ctx, h, tid)
	if only == "" {
		return h.Send(ctx, req)
	}
	req.PermissionMode, req.placed = domain.PermPlan, true
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if err != nil || !holdsToOne(last.Harness) || !h.nodes.oneTool(last.NodeID) {
		if on, who, err := whoHolds(ctx, h, last.NodeID, ""); err == nil {
			req.NodeName, req.Harness, req.Model, req.Effort = string(on.ID), who.Harness, who.Model, who.Effort
		}
	}
	return h.Send(ctx, req)
}

// asNotice is how a message looks that nobody typed.
func asNotice(m domain.Message, req SendRequest) domain.Message {
	if req.controlNotice != "" && req.Channel != sessionSend && req.switchedFrom == "" {
		m.SenderType, m.SenderID, m.Direction, m.Content = "system", "hub-control", "internal", req.controlNotice
	}
	return m
}

// carryWords takes what the model of one conversation wants another one to know.
// While it works for the owner, they go into the session that is there. Where
// Alex looks after the project, that session writes, and nothing but his own
// words may begin a turn of it, see workplaceFor.
func carryWords(ctx context.Context, h *Hub, from domain.Session, to domain.SessionID, message string) (map[string]any, error) {
	target, err := h.store.GetSession(ctx, to)
	if err != nil {
		return nil, fmt.Errorf("target session %q not found: %w", to, err)
	}
	hops, err := h.store.TurnHops(ctx, from.ID, theOwner)
	if err != nil {
		return nil, err
	}
	if hops++; hops > maxHops {
		return nil, say.Errorf("没有带过去：这件事已经在对话之间转了 %d 次，到上限了，不能再往别的对话转。把要说的写在这条对话里就行，还要接着转得由本人来说", maxHops)
	}
	title := string(from.ThreadID)
	if th, err := h.store.GetThread(ctx, from.ThreadID); err == nil && th.Title != "" {
		title = th.Title
	}
	whose := say.T("《%s》带来的话，不是本人说的：", plainLabel(title, 60))
	req := SendRequest{by: aModel(ctx, h, from), ThreadID: target.ThreadID, Channel: sessionSend, controlNotice: whose, Prompt: whose + "\n\n" + message, modelPrompt: message,
		PermissionMode: noWider(ctx, h, from, target.ThreadID), placed: true}
	req.by.Hops = hops
	// A binding selects the destination profile. It cannot vouch for a wake,
	// another model, or a turn held to its own device grant.
	if !req.by.Helps || managed(ctx, h, from.ID) {
		req.by.Proved = false
	}
	if works := worksFor(ctx, h, from); (works.Name == theOwner || works.Name == itself) && !inHostedProject(ctx, h, target.ThreadID) {
		if entry, _, err := h.store.LastOwnerWord(ctx, target.ThreadID); err == nil && entry != "" {
			req.ownerBinding, req.saidAt = whoseConversation(ctx, h, target.ThreadID)
		}
	}
	res, err := h.Send(ctx, req)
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

var carriedRefusal = say.Later("这句话是别的对话带来的，在这台限定了目录的设备上不能按「完全放开」执行")

// Check before either steering or queuing. Store the refusal directly as unsent:
// a concurrent drain or restart must never see it as ready to run.
func checkCarried(ctx context.Context, h *Hub, req SendRequest, to domain.Session) error {
	if req.Channel != sessionSend || req.controlNotice == "" || req.PermissionMode != domain.PermBypass {
		return nil
	}
	node, err := h.store.GetNode(ctx, to.NodeID)
	if err != nil || h.acceptsFull(node, to.Harness, vouched(whoSays(ctx, h, req), false)) {
		return err
	}
	f := store.Followup{ID: domain.NewID("flw"), ThreadID: req.ThreadID, Message: domain.MessageID(domain.NewID("msg")),
		Text: req.Prompt, At: h.now(), Status: store.FollowupUnsent, Why: carriedRefusal, Request: pack(req)}
	if err := h.store.AddFollowup(ctx, f); err != nil {
		return err
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
	return say.Errorf("没有带过去：%s。已留在目标对话里，只有本人点「按自动发」才会执行", say.T(carriedRefusal))
}

// Older Hubs stored the localized device refusal with its name. Check the
// original internal request too: a channel supplied over HTTP is not enough.
func carriedAuto(f store.Followup) bool {
	if f.Status != store.FollowupUnsent {
		return false
	}
	req := unpack(f)
	if req.Channel != sessionSend || req.controlNotice == "" || !req.placed || req.PermissionMode != domain.PermBypass {
		return false
	}
	return say.Is(f.Why, carriedRefusal) || strings.Contains(f.Why, "限定了目录，不能用「完全放开」") ||
		strings.Contains(f.Why, "is limited to certain directories, so Full access cannot be used there")
}

// inHostedProject tells whether a conversation works where Alex checks and commits.
// What cannot be read counts as such.
func inHostedProject(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	projects, e := h.store.HostedProjects(ctx)
	if err != nil || e != nil {
		return true
	}
	_, hosted := store.MatchProject(projects, last.NodeID, append([]string{last.CWD}, last.ScopeRoots...))
	return hosted
}

// showCarried has the page show what another conversation passed on as a note, and
// not as something the owner typed.
func showCarried(msgs []domain.Message) {
	for i := range msgs {
		if msgs[i].SenderID == sessionSend {
			msgs[i].SenderType = "system"
		}
	}
}
