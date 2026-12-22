package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func (h *Hub) ResolveApproval(ctx context.Context, id domain.ApprovalID, approved bool, resolver, note string) error {
	return h.resolveApprovalWithSource(ctx, id, approved, resolver, "web", note, false)
}

func (h *Hub) resolveApprovalWithSource(ctx context.Context, id domain.ApprovalID, approved bool, resolver, via, note string, skipFeishuPatch bool) error {
	aprs, err := h.store.ListApprovals(ctx, "")
	if err != nil {
		return err
	}
	var target *domain.Approval
	for i := range aprs {
		if aprs[i].ID == id {
			target = &aprs[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("approval %q not found", id)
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
	decisionErr := h.store.ResolveApprovalAt(ctx, id, st, resolver, h.now())
	if errors.Is(decisionErr, store.ErrApprovalExpired) {
		approved = false
		resolver = "timeout"
		note = "审批已过期"
		skipFeishuPatch = false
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
	h.bus.Publish("approval.resolved", map[string]any{"approval_id": id, "approved": approved, "session_id": target.SessionID})
	if h.feishuLive != nil {
		h.feishuLive.OnApprovalResolved(ctx, *target, approved, via, resolver, note, skipFeishuPatch)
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
func (h *Hub) expireApprovals(ctx context.Context) {
	pending, err := h.store.ListApprovals(ctx, string(domain.ApprovalPending))
	if err != nil {
		return
	}
	now := h.now()
	for _, a := range pending {
		if !now.Before(a.ExpiresAt) {
			_ = h.resolveApprovalWithSource(ctx, a.ID, false, "timeout", "timeout", "审批已过期", false)
		}
	}
}
