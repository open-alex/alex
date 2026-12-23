package hub

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// atRest reports whether a session's last turn is over, so that the next one
// can go on in the executor's own conversation. How it ended does not matter,
// only that its program is gone: two of them must never write one conversation.
func atRest(h *Hub, last domain.Session) bool {
	switch last.Status {
	case domain.SessionCompleted, domain.SessionInterrupted, domain.SessionFailed, domain.SessionPausedQuota:
		return true
	case domain.SessionOutcomeUnknown:
		return h.nodes.confirmsIdle(last.NodeID, last.ID)
	}
	return false
}

// saidAt names the entry whose owner rights a turn has. They shape what a session
// starts with, so a turn handed to another executor needs the ones it was said
// with, or the owner's next word there would have to start yet another session.
func saidAt(req SendRequest) string {
	if req.saidAt == "" && (req.Channel == "web" || req.feishuRoute != nil && req.feishuRoute.ChatType == "p2p") {
		return req.Channel
	}
	return req.saidAt
}

// openedNot marks a session whose program did not get as far as opening the
// conversation it was handed. Any other value under the key is the reason why
// the session is never used again.
const openedNot = "1"

func noResumeKey(id domain.SessionID) string { return "no-resume:" + string(id) }

func givenUp(ctx context.Context, h *Hub, id domain.SessionID) (string, error) {
	why, err := h.store.GetSystemState(ctx, noResumeKey(id))
	if errors.Is(err, sql.ErrNoRows) || why == openedNot {
		return "", nil
	}
	return say.T(why), err
}

func noteOpened(h *Hub, id domain.SessionID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if turn := h.turnPrompt[id]; turn.unopened {
		turn.unopened = false
		h.turnPrompt[id] = turn
	}
}

// noteOpening gives a session up once it failed to open twice in a row, so that
// the next sentence starts a new one. Otherwise a lost or damaged conversation
// file would fail every "continue" for good. A limit, a refused login, a program
// that is not installed or the owner's stop say nothing about the file.
func noteOpening(ctx context.Context, h *Hub, id domain.SessionID, opened bool, class domain.ErrorClass) error {
	was, err := h.store.GetSystemState(ctx, noResumeKey(id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	now := openedNot
	switch {
	case opened:
		now = ""
	case class != domain.ErrProtocol:
		return nil
	case was != "":
		now = say.Later("原会话连着两次打不开")
	}
	if now == was {
		return nil
	}
	return h.store.SetSystemState(ctx, noResumeKey(id), now)
}

// afterCut waits for the device to say how far a turn got that a restart or a
// lost connection cut off. Until then the turn only looks as if it were still
// running, and words meant for it would go nowhere.
func afterCut(ctx context.Context, h *Hub, tid domain.ThreadID) error {
	if ctx.Value(nodeReadLoopKey{}) != nil {
		return nil // the report we wait for arrives on this very loop
	}
	// A device needs a moment longer when the whole service has just started.
	limit := h.startedAt.Add(10 * time.Second)
	if soon := time.Now().Add(2 * time.Second); soon.After(limit) {
		limit = soon
	}
	for {
		device, err := cutOn(ctx, h, tid)
		if err != nil {
			return err
		}
		if device == "" {
			return nil
		}
		if time.Now().After(limit) {
			if away := offline(ctx, h, device); away != "" {
				return refusal(say.T("%s，还不知道上一轮做到哪了，等设备回来再发。%s", away, wayOut(ctx, h, tid)))
			}
			return refusal(say.T("正在和设备核对上一轮做到哪了，过几秒再发。"))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// cutOn names the device a conversation's running turn lost contact with.
func cutOn(ctx context.Context, h *Hub, tid domain.ThreadID) (domain.NodeID, error) {
	turns, err := currentTurns(ctx, h, tid)
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, d := range turns {
		if _, cut := h.recoveries[d.Item.ID]; cut && d.State == "sent" {
			return d.Item.NodeID, nil
		}
	}
	return "", err
}

// pageConversation tells whether a conversation the owner began on the page is
// going on in the owner's private chat. Stopping it there brought it along.
func pageConversation(ctx context.Context, h *Hub, req SendRequest, th domain.Thread) bool {
	if req.feishuRoute == nil || req.feishuRoute.ChatType != "p2p" || !h.verifiedOwner(ctx, req.ownerBinding) || !h.localProfileAllowed(ctx, th) {
		return false
	}
	chat, err := h.store.GetChat(ctx, th.ChatID)
	return err == nil && chat.Channel != "feishu"
}

// asItWas goes on with the device, program and permission a conversation has on
// the page. The home page and Feishu send their own defaults along with every
// sentence. Those would start a new session without its memory, and give a
// conversation that may only read the right to write. What the owner set on the
// home page for this very sentence stays.
func asItWas(ctx context.Context, h *Hub, req *SendRequest) error {
	th, err := h.store.GetThread(ctx, req.ThreadID)
	home := req.feishuRoute == nil && req.ownerBinding == webOwner
	if err != nil || !home && !pageConversation(ctx, h, *req, th) {
		return err
	}
	last, err := h.store.GetLatestSessionByThread(ctx, th.ID)
	if home && errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !home || slices.ContainsFunc(h.GetModelTiers(ctx), func(t domain.ModelTier) bool { return t.IsDefault && t.ID == req.Tier }) {
		req.Tier = ""
	}
	if home && req.PermissionMode != "" && req.PermissionMode != domain.PermDefault {
		return nil
	}
	if last.PermissionMode == domain.PermBypass {
		return refusal(say.T("「%s」设成了不用审批，请在网页上打开它再说", plainLabel(cleanThreadTitle(th.Title), 48)))
	}
	req.PermissionMode = last.PermissionMode
	return nil
}
