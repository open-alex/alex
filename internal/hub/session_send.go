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
// Tasks may join ongoing work. Notifications wait for a turn of their own. Where
// Alex looks after the project, that session writes, and nothing but his own
// words may begin a turn of it, see workplaceFor.
func carryWords(ctx context.Context, h *Hub, from domain.Session, to domain.SessionID, message string, notification bool) (map[string]any, error) {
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
	if notification {
		if !onlyHis(ctx, h, target.ThreadID) {
			return nil, say.Errorf("没有带过去：没有这条对话，或者那里不只本人能看到。thread_id 用 %s 查", recapTool)
		}
		req.message = domain.MessageID(domain.NewID("msg"))
		req.notification = &store.Notification{From: from.ThreadID}
		req.controlNotice = say.T("《%s》带来的通知，无需执行任务。", plainLabel(title, 60))
		req.Prompt = req.controlNotice + "\n\n" + message
	}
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
		if notification {
			recordUnsent(context.WithoutCancel(ctx), h, req)
		}
		return nil, err
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": res.ThreadID})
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

// recordUnsent also covers a refusal before a command or even a message exists.
func recordUnsent(ctx context.Context, h *Hub, req SendRequest) {
	it := store.MissionMailboxItem{Notification: req.notification, ThreadID: req.ThreadID, InputID: req.message}
	if err := missedNotice(ctx, h, it, req.Prompt); err != nil {
		deviceLog.Printf("notification receipt: %v", err)
	}
}

func missedNotice(ctx context.Context, h *Hub, it store.MissionMailboxItem, text string) error {
	if err := h.store.MissNotification(ctx, it, text); err != nil {
		return err
	}
	for _, tid := range []domain.ThreadID{it.ThreadID, it.Notification.From} {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	}
	return nil
}

// A failed notification releases the same resources as any other turn, without
// registering a work failure, a new goal outcome or a quota retry.
func failNotification(ctx context.Context, h *Hub, sid domain.SessionID, id string) (bool, error) {
	it, err := h.store.NotificationTurn(ctx, sid, id)
	if err != nil || it.Notification == nil {
		return false, err
	}
	if it.Status != "in_flight" && it.Status != "needs_review" {
		return true, nil
	}
	if err = missedNotice(ctx, h, it, ""); err != nil {
		return true, err
	}
	_ = h.store.ForgetTurn(ctx, sid)
	_, _ = h.store.FinalizeRunningToolRuns(ctx, sid, "failed", h.now())
	retireApprovals(ctx, h, sid, domain.SessionFailed)
	h.releaseWorkdir(sid)
	h.mu.Lock()
	delete(h.turnPrompt, sid)
	delete(h.recoveries, id)
	h.mu.Unlock()
	for _, next := range h.slots.Complete(it.NodeID, sid) {
		h.dispatchPromoted(ctx, next)
	}
	return true, h.noteTurnEnded(ctx, sid, false)
}
