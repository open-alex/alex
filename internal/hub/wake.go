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

// whereItGoesOn has a wake follow its conversation, which the owner may have
// taken to another device or executor since he asked.
func whereItGoesOn(ctx context.Context, h *Hub, c *store.MissionControl) {
	last, err := h.store.GetLatestSessionByThread(ctx, c.Thread)
	if err != nil {
		return
	}
	if c.Node == "" {
		c.Node, c.CWD = last.NodeID, last.CWD
	}
	if c.Node == last.NodeID {
		c.Harness = last.Harness
	}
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
		if c, err := h.store.Control(ctx, it.MissionID); err == nil && c.Phase == "working" {
			c.Phase, c.Detail = "queued", say.T("条件已满足，继续执行")
			_, _ = h.store.ChangeControl(ctx, it.MissionID, store.ControlChange{State: c, Now: h.now()})
		}
	}
	return nil
}

// online tells whether a session's program was started with access to the network.
func online(ctx context.Context, h *Hub, id domain.SessionID) (bool, error) {
	v, err := h.store.GetSystemState(ctx, "chat-network:"+string(id))
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return v == "1", err
}

// sameTalk looks at a turn that may do other things than the last one. A program
// keeps the rights it was started with, so there has to be a new one. It goes on
// with the executor's own conversation if the owner is behind both turns and the
// new one gets less, or what he had there before. Otherwise why says what keeps
// it from going on.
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
	left := asLeft(ctx, h, *last)
	like := *last
	like.PermissionMode = next.PermissionMode
	broken, err := h.store.GetSystemState(ctx, noResumeKey(last.ID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, "", err
	}
	woken := req.controlNotice != ""
	fits := next.PermissionMode == last.PermissionMode || next.PermissionMode == left || woken && narrower(next.PermissionMode, last.PermissionMode)
	if !his || !fits || why == "" && next.PermissionMode == last.PermissionMode ||
		last.CLISessionRef == "" || last.WorktreePath != "" || broken != "" || whyOther(like, next) != "" || !atRest(h, *last) || !canTakeOver(h, next) {
		return false, why, nil
	}
	if network && !had {
		if had, err = wasOnline(ctx, h, *last); err != nil || !had {
			return false, why, err
		}
	}
	return true, "", nil
}

// goesOn returns the session whose native conversation a new one takes over, or
// what keeps the turn from staying in the last one.
func goesOn(h *Hub, last *domain.Session, next domain.Session, reopen bool, fresh string) (domain.Session, string) {
	if reopen && fresh == "" {
		return *last, ""
	}
	return domain.Session{}, cmp.Or(fresh, whyMoved(h, last, next))
}

// canTakeOver tells whether a new session on this device can go on with the
// executor's conversation of an earlier one. A device program from before leaves
// Codex holding on to it, and where Alex manages the executors it looks for it in
// the wrong home.
func canTakeOver(h *Hub, next domain.Session) bool {
	h.nodes.mu.RLock()
	defer h.nodes.mu.RUnlock()
	nc := h.nodes.conns[next.NodeID]
	return nc != nil && (nc.takeover || !nc.managedCodex && next.Harness != domain.HarnessCodex)
}

// wasOnline tells whether the executor's own conversation had access to the
// network before.
func wasOnline(ctx context.Context, h *Hub, last domain.Session) (was bool, err error) {
	err = h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions s JOIN system_state n ON n.key='chat-network:'||s.id
 WHERE s.thread_id=? AND s.node_id=? AND s.cli_session_ref=?)`, last.ThreadID, last.NodeID, last.CLISessionRef).Scan(&was)
	return was, err
}

func leftKey(id domain.SessionID) string { return "left-permission:" + string(id) }

// asLeft is the permission the owner left a conversation with. What Alex did
// there by itself since may have had less.
func asLeft(ctx context.Context, h *Hub, last domain.Session) domain.PermissionMode {
	left, _ := h.store.GetSystemState(ctx, leftKey(last.ID))
	return cmp.Or(domain.PermissionMode(left), last.PermissionMode)
}

// noteRights keeps with what rights a session was started, and what the owner had
// left there until he says something himself.
func noteRights(ctx context.Context, h *Hub, req SendRequest, prior *domain.Session, now domain.Session, network bool) error {
	if was, err := online(ctx, h, now.ID); err != nil {
		return err
	} else if network && !was {
		if err := h.store.SetSystemState(ctx, "chat-network:"+string(now.ID), "1"); err != nil {
			return err
		}
	}
	left := now.PermissionMode
	if req.controlNotice != "" && prior != nil {
		left = asLeft(ctx, h, *prior)
	}
	if left == asLeft(ctx, h, now) {
		return nil
	}
	return h.store.SetSystemState(ctx, leftKey(now.ID), string(left))
}
