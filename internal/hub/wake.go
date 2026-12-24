package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// What the owner asked for later is done in his name once the time is up: in the
// same conversation, knowing what he said, and never with more rights than he had.

// inHisName names the owner as the one a wake speaks for, if he asked for the
// wait. What anybody else set off gets neither his conversation nor his profile.
func inHisName(ctx context.Context, h *Hub, req *SendRequest, wait domain.TriggerID) {
	_, entry, err := h.store.WaitAsked(ctx, wait)
	if err != nil || entry == "" {
		return
	}
	th, err := h.store.GetThread(ctx, req.ThreadID)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return
	}
	switch entry, _, _ = strings.Cut(entry, " "); entry {
	case entryWeb, entryRemote:
		req.ownerBinding, req.saidAt, req.remoteWebOwner = webOwner, "web", entry == entryRemote
	case entryFeishu:
		req.ownerBinding, req.saidAt = feishuOwnerBinding(h.GetFeishuConfig(ctx)), "feishu"
	}
}

// askedOnPage keeps that the owner registered a mission's wait on the page.
func askedOnPage(ctx context.Context, h *Hub, mid domain.MissionID, remote bool) error {
	c, err := h.store.Control(ctx, mid)
	if err != nil {
		return err
	}
	entry := entryWeb
	if remote {
		entry = entryRemote
	}
	press := domain.MessageID("page-" + c.WaitID)
	if err = h.store.MarkOwnerWord(ctx, press, entry); err != nil {
		return err
	}
	return h.store.FinishOwnerRequest(ctx, press, "wait", store.OwnerRequest{Mission: mid, Wait: c.WaitID})
}

// notDone tells the owner in his conversation that nobody could begin with what he
// had put off. A reminder is said all the same, see settleReminder.
func notDone(ctx context.Context, h *Hub, item store.MissionMailboxItem) {
	th, err := h.store.GetThread(ctx, item.ThreadID)
	c, e := h.store.Control(ctx, item.MissionID)
	if err != nil || e != nil || c.Reminder || item.AuthorID != "condition" {
		return
	}
	text := say.T("该接着做「%s」了，但是没能开始：%s\n\n在这里回一句，就接着做。", inFull(item.Instruction), item.Error)
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SenderType: "system", SenderID: receiptSender, Direction: "internal", Content: text})
	followUpInFeishu(ctx, h, th.ID, "undone-"+item.ID, text)
}

// returnWakes takes back the wakes that never left before the Hub went away. What
// the owner's own turn is told is not kept with it, so they start over.
func returnWakes(ctx context.Context, h *Hub) error {
	open, err := h.store.OpenDeliveries(ctx)
	if err != nil {
		return err
	}
	for _, d := range open {
		it := d.Item
		if d.State != "queued" || d.Source != "mission" || it.AuthorID != "condition" || d.Payload != "" || it.Restored {
			continue
		}
		if err = h.store.ReturnRun(ctx, it.ID); err != nil {
			return err
		}
		letSessionGo(ctx, h, it.SessionID)
	}
	return nil
}

// online tells whether a session has had access to the network.
func online(ctx context.Context, h *Hub, id domain.SessionID) (bool, error) {
	v, err := h.store.GetSystemState(ctx, "chat-network:"+string(id))
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return v == "1", err
}

// onlyChat tells whether a turn is part of an ordinary conversation, which may use
// the network. That the owner has something put off there does not change it. A goal
// or a project does.
func onlyChat(ctx context.Context, h *Hub, req SendRequest, th domain.Thread) bool {
	if th.MissionID == "" {
		return req.missionItemID == "" && !req.coordinator
	}
	c, err := h.store.Control(ctx, th.MissionID)
	return err == nil && c.PutOff
}

// sameTalk tells whether a turn stays in the session of the last one although it
// may do other things. The owner has to be behind it, and it gets less, or what he
// had there before. Otherwise why says what is different.
func sameTalk(ctx context.Context, h *Hub, req SendRequest, last *domain.Session, next domain.Session, network, his bool) (same bool, why string, err error) {
	if last == nil {
		return false, "", nil
	}
	had := network
	if last.Harness == domain.HarnessCodex && next.Harness == last.Harness {
		if had, err = online(ctx, h, last.ID); err != nil {
			return false, "", err
		}
	}
	if had != network {
		why = say.T("联网权限变了")
	}
	less := next.PermissionMode == last.PermissionMode || next.PermissionMode == asLeft(ctx, h, *last) ||
		req.controlNotice != "" && narrower(next.PermissionMode, last.PermissionMode)
	like := *last
	like.PermissionMode = next.PermissionMode
	if !his || !less || network && !had || !setsRights(h, next, had == network) || whyMoved(h, &like, next) != "" {
		return false, why, nil
	}
	return true, "", nil
}

// setsRights tells whether a device can give a turn other rights than the last one
// had. Codex keeps those it has, and an older device program does not tell it
// otherwise. Where it is confined to a workspace, only a new program gets another
// network, and the commands that the old one has running would end with it.
func setsRights(h *Hub, next domain.Session, sameNetwork bool) bool {
	if next.Harness != domain.HarnessCodex {
		return true
	}
	h.nodes.mu.RLock()
	defer h.nodes.mu.RUnlock()
	nc := h.nodes.conns[next.NodeID]
	return nc != nil && nc.turnRights && (sameNetwork || !nc.managedCodex || next.PermissionMode == domain.PermPlan)
}

func leftKey(id domain.SessionID) string { return "left-permission:" + string(id) }

// asLeft is the permission the owner left a conversation with. What Alex did
// there by itself since may have had less.
func asLeft(ctx context.Context, h *Hub, last domain.Session) domain.PermissionMode {
	left, _ := h.store.GetSystemState(ctx, leftKey(last.ID))
	return cmp.Or(domain.PermissionMode(left), last.PermissionMode)
}

// noteRights keeps with a session how far its next turn may go, and what the owner
// had left there until he says something himself.
func noteRights(ctx context.Context, h *Hub, req SendRequest, prior *domain.Session, now domain.Session, network bool) error {
	left := req.PermissionMode
	if req.controlNotice != "" && prior != nil {
		left = asLeft(ctx, h, *prior)
	}
	if network {
		if err := h.store.SetSystemState(ctx, "chat-network:"+string(now.ID), "1"); err != nil {
			return err
		}
	}
	if now.PermissionMode != req.PermissionMode {
		if err := h.store.SetPermission(ctx, now.ID, req.PermissionMode); err != nil {
			return err
		}
		now.PermissionMode = req.PermissionMode
	}
	if left == asLeft(ctx, h, now) {
		return nil
	}
	return h.store.SetSystemState(ctx, leftKey(now.ID), string(left))
}
