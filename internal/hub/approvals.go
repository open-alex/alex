package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func (h *Hub) ResolveApproval(ctx context.Context, id domain.ApprovalID, approved bool, resolver, note string) error {
	return h.resolveApprovalWithSource(ctx, id, approved, resolver, "web", note, false)
}

func (h *Hub) resolveApprovalWithSource(ctx context.Context, id domain.ApprovalID, approved bool, resolver, via, note string, skipFeishuPatch bool) error {
	target, err := h.lookupApproval(ctx, id)
	if err != nil {
		return err
	}
	st := domain.ApprovalDenied
	if approved {
		st = domain.ApprovalApproved
	}
	if target.Kind == ApprovalKindRSIProposal {
		var proposal RSIProposal
		if err := json.Unmarshal([]byte(target.Payload), &proposal); err != nil {
			return err
		}
		_, err := h.ResolveRSIProposal(ctx, proposal.ID, approved, resolver, note)
		return err
	}
	if target.Status == domain.ApprovalExpired {
		return store.ErrApprovalExpired
	}
	decisionErr := h.store.ResolveApprovalAt(ctx, id, st, resolver, h.now())
	if errors.Is(decisionErr, store.ErrApprovalExpired) {
		approved = false
		resolver = "timeout"
	} else if decisionErr != nil {
		return decisionErr
	}
	resolution := protocol.ResolveApprovalParams{ApprovalID: id, SessionID: target.SessionID, Approved: approved, Resolver: resolver, Note: note}
	queued := false
	if approved {
		sess, err := h.store.GetSession(ctx, target.SessionID)
		if err == nil && sess.Status == domain.SessionWaitingApproval {
			th, err := h.store.GetThread(ctx, sess.ThreadID)
			if err != nil {
				return err
			}
			ag, err := h.store.GetAgent(ctx, th.AgentID)
			if err != nil {
				return err
			}
			// Publish the queued state before making the turn eligible for promotion.
			_ = h.store.UpdateThreadState(ctx, th.ID, domain.SlotQueued, "queued")
			acquired, _ := h.slots.ResumeAfterApproval(ag.ID, ag.SlotCap, QueuedTurn{
				AgentID: ag.ID, ThreadID: th.ID, SessionID: sess.ID, NodeID: sess.NodeID,
				Dispatch: protocol.DispatchCommandParams{CWD: sess.CWD}, Approval: &resolution,
			})
			queued = !acquired
			if acquired {
				_ = h.store.UpdateSessionStatus(ctx, sess.ID, domain.SessionRunning, "", "", "")
				_ = h.store.UpdateThreadState(ctx, th.ID, domain.SlotActive, "running")
			}
		}
	}
	if decisionErr != nil {
		announceRetired(ctx, h, target, "等你批准的「%s」过了有效期，没有执行。要继续就直接说。")
	} else {
		h.bus.Publish("approval.resolved", map[string]any{"approval_id": id, "approved": approved, "session_id": target.SessionID})
		if h.feishuLive != nil {
			h.feishuLive.OnApprovalResolved(ctx, target, approved, via, resolver, note, skipFeishuPatch)
		}
	}
	if queued {
		return nil
	}
	sendErr := h.nodes.SendResolveApproval(ctx, target.NodeID, resolution)
	if decisionErr != nil {
		return decisionErr
	}
	return sendErr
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
			_ = h.resolveApprovalWithSource(ctx, a.ID, false, "timeout", "timeout", "", false)
		} else if sess, err := h.store.GetSession(ctx, a.SessionID); err == nil {
			retireApprovals(ctx, h, sess, sess.Status)
		}
	}
}

// retireApprovals voids what a turn was still asking for when it stopped early.
// A turn that finished keeps its requests: built-in tools ask, end their turn,
// and the owner answers afterwards.
func retireApprovals(ctx context.Context, h *Hub, sess domain.Session, ended domain.SessionStatus) {
	text := "任务已停下，等你批准的「%s」没有执行。要继续就直接说。"
	switch ended {
	case domain.SessionFailed, domain.SessionInterrupted, domain.SessionPausedQuota, domain.SessionOutcomeUnknown:
	case domain.SessionDetachedExternal:
		text = "对话已转到终端，等你批准的「%s」在这里没有执行。"
	default:
		return
	}
	list, err := h.store.SessionApprovals(ctx, sess.ID)
	if err != nil {
		return
	}
	for _, a := range list {
		if a.Status != domain.ApprovalPending {
			continue
		}
		if ok, err := h.store.ExpireApproval(ctx, a.ID, a.Status, "session_ended", h.now()); err == nil && ok {
			announceRetired(ctx, h, a, text)
		}
	}
}

// announceRetired tells every place that showed the request that it is void.
func announceRetired(ctx context.Context, h *Hub, a domain.Approval, text string) {
	a.Status = domain.ApprovalExpired
	noteApproval(ctx, h, a, text)
	h.bus.Publish("approval.resolved", map[string]any{"approval_id": a.ID, "approved": false, "session_id": a.SessionID})
	if h.feishuLive != nil {
		h.feishuLive.OnApprovalResolved(ctx, a, false, "", "", "", false)
	}
}

// noteApproval writes one line about a request into its conversation. The %s in
// text stands for the requested step.
func noteApproval(ctx context.Context, h *Hub, a domain.Approval, text string) {
	th, err := h.store.GetThread(ctx, a.ThreadID)
	if err != nil {
		return
	}
	p := humanizeFeishuApproval(a, "", "")
	step := strings.Join(strings.Fields(store.RedactAndBoundPreview(cmp.Or(p.Command, p.Title), 1200)), " ")
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: a.SessionID, SenderType: "system", SenderID: "hub", Direction: "internal",
		Content: fmt.Sprintf(text, shorten(step, 80))})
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
