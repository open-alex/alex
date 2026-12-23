package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// decisions tracks the owner's answers on their way to a device.
type decisions struct {
	mu sync.Mutex // held while an answer is recorded and sent, or sent again
	// unheard maps a session to the connection its answer went out on, until
	// the session shows a sign of life. A sleeping laptop leaves a socket that
	// accepts writes for minutes, so a successful send alone proves nothing.
	unheard sync.Map
}

// toolAsk numbers requests by Alex's own tools apart from a device's: the tool
// has already returned, so no turn waits for the answer.
const toolAsk = "ask"

func isToolAsk(id domain.ApprovalID) bool { return strings.HasPrefix(string(id), toolAsk+"_") }

func (h *Hub) ResolveApproval(ctx context.Context, id domain.ApprovalID, approved bool, resolver, note string) error {
	_, err := h.resolveApprovalWithSource(ctx, id, approved, resolver, "web", note, false)
	return err
}

// The returned text is what to tell the owner when the device is away and the
// answer has to wait for it.
func (h *Hub) resolveApprovalWithSource(ctx context.Context, id domain.ApprovalID, approved bool, resolver, via, note string, skipFeishuPatch bool) (saved string, err error) {
	target, err := h.lookupApproval(ctx, id)
	if err != nil {
		return "", err
	}
	if target.Kind == ApprovalKindRSIProposal {
		var proposal RSIProposal
		if err := json.Unmarshal([]byte(target.Payload), &proposal); err != nil {
			return "", err
		}
		_, err := h.ResolveRSIProposal(ctx, proposal.ID, approved, resolver, note)
		return "", err
	}
	if target.Status == domain.ApprovalExpired {
		return "", store.ErrApprovalExpired
	}
	target.Status, target.Resolver, saved = domain.ApprovalDenied, resolver, say.T("已记下，设备回来后跳过")
	line := say.T("已记下，设备回来后跳过「%s」。")
	if approved {
		target.Status, saved = domain.ApprovalApproved, say.T("已记下，设备回来后执行")
		line = say.T("已记下，设备回来后执行「%s」。")
	}
	// Once recorded the answer must go out, even if the browser has hung up.
	ctx = context.WithoutCancel(ctx)
	h.decisions.mu.Lock()
	defer h.decisions.mu.Unlock()
	err = h.store.ResolveApprovalAt(ctx, id, target.Status, resolver, h.now())
	if errors.Is(err, store.ErrApprovalExpired) {
		target.Status = domain.ApprovalExpired
		deliverDecision(ctx, h, target)
		announceRetired(ctx, h, target, say.T("等你批准的「%s」过了有效期，没有执行。要继续就直接说。"), "")
	}
	if err != nil {
		return "", err
	}
	if deliverDecision(ctx, h, target) {
		saved = ""
	} else {
		noteApproval(ctx, h, target, line)
	}
	h.bus.Publish("approval.resolved", map[string]any{"approval_id": id, "approved": approved, "session_id": target.SessionID})
	if h.feishuLive != nil {
		h.feishuLive.OnApprovalResolved(ctx, target, approved, via, resolver, cmp.Or(note, saved), skipFeishuPatch)
	}
	return saved, nil
}

// deliverDecision passes a recorded answer to the executor waiting for it and
// reports false when it has to wait for the device.
func deliverDecision(ctx context.Context, h *Hub, a domain.Approval) bool {
	sess, err := h.store.GetSession(ctx, a.SessionID)
	if err != nil || isToolAsk(a.ID) || sess.Status != domain.SessionWaitingApproval && sess.Status != domain.SessionRunning {
		return true // nothing is blocked on it; built-in tools read the answer from the store
	}
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return false
	}
	ag, err := h.store.GetAgent(ctx, th.AgentID)
	if err != nil {
		return false
	}
	turn := QueuedTurn{AgentID: ag.ID, ThreadID: th.ID, SessionID: sess.ID, NodeID: sess.NodeID, Approval: &a}
	if sess.Status == domain.SessionWaitingApproval && h.nodes.IsOnline(sess.NodeID) {
		// Publish the queued state before making the turn eligible for promotion.
		_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotQueued, "queued")
		if acquired, _ := h.slots.ResumeAfterApproval(ag.ID, ag.SlotCap, turn); !acquired {
			return true
		}
	}
	return sendDecision(ctx, h, turn)
}

// resumeTurn runs once a slot is free. The turn may have stopped at several
// steps, and it needs every answer that came in meanwhile to get anywhere.
func resumeTurn(ctx context.Context, h *Hub, turn QueuedTurn) {
	first := *turn.Approval
	sess, err := h.store.GetSession(ctx, turn.SessionID)
	if err != nil {
		return
	}
	rest := undelivered(ctx, h, sess)
	if !sendDecision(ctx, h, turn) {
		return
	}
	for _, a := range rest {
		if turn.Approval = &a; a.ID != first.ID && !sendDecision(ctx, h, turn) {
			return
		}
	}
}

func sendDecision(ctx context.Context, h *Hub, turn QueuedTurn) bool {
	a := turn.Approval
	if conn := h.nodes.conn(turn.NodeID); conn != nil {
		// Written before the send: a quick executor may finish the turn first.
		_ = h.store.UpdateSessionStatus(ctx, turn.SessionID, domain.SessionRunning, "", "", "")
		_ = h.store.UpdateThreadState(ctx, turn.SessionID, domain.SlotActive, "running")
		h.decisions.unheard.Store(turn.SessionID, conn)
		if h.nodes.SendResolveApproval(ctx, turn.NodeID, protocol.ResolveApprovalParams{
			ApprovalID: a.ID, SessionID: turn.SessionID, Resolver: a.Resolver,
			Approved: a.Status == domain.ApprovalApproved && h.now().Before(a.ExpiresAt),
		}) == nil {
			return true
		}
		h.decisions.unheard.Delete(turn.SessionID)
	}
	parkDecision(ctx, h, turn)
	return false
}

// parkDecision puts a session back to waiting because its answer did not reach
// the device. The conversation shows as queued: the owner has nothing left to do.
func parkDecision(ctx context.Context, h *Hub, turn QueuedTurn) {
	_ = h.store.UpdateSessionStatus(ctx, turn.SessionID, domain.SessionWaitingApproval, "", "", "")
	_ = h.store.UpdateThreadState(ctx, turn.SessionID, domain.SlotWaitingApproval, "queued")
	if next := h.slots.ReleaseForApproval(turn.AgentID, turn.SessionID); next != nil {
		h.dispatchPromoted(ctx, *next)
	}
}

// resendDecisions runs when a device drops off, and with its live sessions
// whenever it reports in.
func resendDecisions(ctx context.Context, h *Hub, node domain.NodeID, active []domain.SessionID) {
	h.decisions.mu.Lock()
	defer h.decisions.mu.Unlock()
	conn := h.nodes.conn(node)
	h.decisions.unheard.Range(func(key, sentOn any) bool {
		if c := sentOn.(*nodeConn); c.nodeID != node || c == conn {
			return true
		}
		h.decisions.unheard.Delete(key)
		sess, err := h.store.GetSession(ctx, key.(domain.SessionID))
		if err != nil || sess.Status != domain.SessionRunning {
			return true
		}
		if th, err := h.store.GetThread(ctx, sess.ThreadID); err == nil {
			parkDecision(ctx, h, QueuedTurn{AgentID: th.AgentID, ThreadID: th.ID, SessionID: sess.ID})
		}
		return true
	})
	for _, sid := range active {
		sess, err := h.store.GetSession(ctx, sid)
		if err != nil || sess.NodeID != node {
			continue
		}
		for _, a := range undelivered(ctx, h, sess) {
			if deliverDecision(ctx, h, a) {
				h.bus.Publish("thread.updated", map[string]any{"thread_id": sess.ThreadID})
			}
		}
	}
}

// undelivered lists the answers a waiting session has not received: sending one
// moves the session on, and a newer request outdates earlier answers. Approvals
// that outlived their deadline on the way are voided and come back as refusals.
func undelivered(ctx context.Context, h *Hub, sess domain.Session) (out []domain.Approval) {
	if sess.Status != domain.SessionWaitingApproval {
		return nil
	}
	list, err := h.store.SessionApprovals(ctx, sess.ID)
	if err != nil {
		return nil
	}
	var asked time.Time
	for _, a := range list {
		if a.CreatedAt.After(asked) {
			asked = a.CreatedAt
		}
	}
	for _, a := range list {
		if a.ResolvedAt == nil || a.ResolvedAt.Before(asked) {
			continue
		}
		if a.Status == domain.ApprovalApproved && !h.now().Before(a.ExpiresAt) {
			if ok, err := h.store.ExpireApproval(ctx, a.ID, a.Status, "timeout", h.now()); err != nil || !ok {
				continue
			}
			a.Status = domain.ApprovalExpired
			announceRetired(ctx, h, a, say.T("你批准的「%s」没等到设备确认就过期了，已作废。要继续就直接说。"), say.T("没等到设备确认就过期了"))
			if noticesOn(h.GetFeishuConfig(ctx)) { // the owner believes it ran
				recordNotice(ctx, h, voidPrefix+string(a.ID), "pending", "")
			}
		}
		out = append(out, a)
	}
	return out
}

// Expiry also releases adapters waiting for a decision when no UI is open.
// Requests left behind by a turn that stopped elsewhere are swept here too.
func (h *Hub) expireApprovals(ctx context.Context) {
	pending, err := h.store.ListApprovals(ctx, string(domain.ApprovalPending))
	if err != nil {
		return
	}
	now := h.now()
	for _, a := range pending {
		if !now.Before(a.ExpiresAt) {
			_, _ = h.resolveApprovalWithSource(ctx, a.ID, false, "timeout", "timeout", "", false)
		} else if sess, err := h.store.GetSession(ctx, a.SessionID); err == nil {
			retireApprovals(ctx, h, sess, sess.Status)
		}
	}
	waiting, err := h.store.ListSessionsByStatus(ctx, domain.SessionWaitingApproval)
	if err != nil {
		return
	}
	h.decisions.mu.Lock()
	defer h.decisions.mu.Unlock()
	for _, sess := range waiting {
		undelivered(ctx, h, sess)
	}
}

// retireApprovals voids what a turn was still asking for when it stopped early.
// A turn that finished keeps its requests: built-in tools ask, end their turn,
// and the owner answers afterwards.
func retireApprovals(ctx context.Context, h *Hub, sess domain.Session, ended domain.SessionStatus) {
	text := say.T("任务已停下，等你批准的「%s」没有执行。要继续就直接说。")
	switch ended {
	case domain.SessionFailed, domain.SessionInterrupted, domain.SessionPausedQuota, domain.SessionOutcomeUnknown:
	case domain.SessionDetachedExternal:
		text = say.T("对话已转到终端，等你批准的「%s」在这里没有执行。")
	default:
		return
	}
	list, err := h.store.SessionApprovals(ctx, sess.ID)
	if err != nil {
		return
	}
	retire := func(a domain.Approval, text, note string) {
		if ok, err := h.store.ExpireApproval(ctx, a.ID, a.Status, "session_ended", h.now()); err == nil && ok {
			announceRetired(ctx, h, a, text, note)
		}
	}
	for _, a := range list {
		if a.Status == domain.ApprovalPending {
			retire(a, text, "")
		}
	}
	for _, a := range undelivered(ctx, h, sess) {
		if a.Status == domain.ApprovalApproved {
			retire(a, say.T("任务已停下，设备没有确认收到你的批准，「%s」可能没有执行，请先核对。"), say.T("设备没有确认收到，请先核对"))
		}
	}
}

// announceRetired tells every place that showed the request that it is void.
func announceRetired(ctx context.Context, h *Hub, a domain.Approval, text, note string) {
	a.Status = domain.ApprovalExpired
	noteApproval(ctx, h, a, text)
	h.bus.Publish("approval.resolved", map[string]any{"approval_id": a.ID, "approved": false, "session_id": a.SessionID})
	if h.feishuLive != nil {
		h.feishuLive.OnApprovalResolved(ctx, a, false, "", "", note, false)
	}
}

// noteApproval writes one line about a request into its conversation. The %s in
// text stands for the requested step.
func noteApproval(ctx context.Context, h *Hub, a domain.Approval, text string) {
	th, err := h.store.GetThread(ctx, a.ThreadID)
	if err != nil {
		return
	}
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: a.SessionID, SenderType: "system", SenderID: "hub", Direction: "internal",
		Content: fmt.Sprintf(text, shorten(approvalStep(a), 80))})
}

func approvalStep(a domain.Approval) string {
	p := humanizeFeishuApproval(a, "", "")
	return strings.Join(strings.Fields(store.RedactAndBoundPreview(cmp.Or(p.Command, p.Title), 1200)), " ")
}

type approvalView struct {
	domain.Approval
	Behind int `json:",omitempty"` // tasks held up in the same directory
}

// approvalViews lists requests for display, for one conversation unless tid is empty.
func approvalViews(h *Hub, list []domain.Approval, tid domain.ThreadID) (out []approvalView) {
	for _, a := range list {
		if tid != "" && a.ThreadID != tid {
			continue
		}
		v := approvalView{Approval: a}
		if a.Status == domain.ApprovalPending {
			v.Behind = h.slots.behind(a.SessionID)
		}
		out = append(out, v)
	}
	return out
}
