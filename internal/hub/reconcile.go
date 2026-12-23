package hub

import (
	"context"

	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const defaultOrphanGraceAge = 5 * time.Second

// ReconcileOrphanSessions marks any DB session on nodeID still in `running` state
// that is NOT present in activeIDs (and was updated more than minAge ago) as
// `outcome_unknown`, updates its thread state, releases its slot, and appends a
// calm system notice to the thread.
func (h *Hub) ReconcileOrphanSessions(ctx context.Context, nodeID domain.NodeID, activeIDs []domain.SessionID, minAge time.Duration) (int, error) {
	if minAge <= 0 {
		minAge = defaultOrphanGraceAge
	}
	activeSet := make(map[domain.SessionID]struct{}, len(activeIDs))
	for _, id := range activeIDs {
		activeSet[id] = struct{}{}
	}
	running, err := h.store.ListSessionsByStatus(ctx, domain.SessionRunning)
	if err != nil {
		return 0, err
	}
	cutoff := h.now().Add(-minAge)
	reconciled := 0
	for _, sess := range running {
		if sess.NodeID != nodeID {
			continue
		}
		if _, alive := activeSet[sess.ID]; alive {
			continue
		}
		if !sess.UpdatedAt.IsZero() && sess.UpdatedAt.After(cutoff) {
			continue
		}
		if h.reconcileSingleOrphan(ctx, sess, "node reconnected without this active session") {
			reconciled++
		}
	}
	return reconciled, nil
}

// ReconcileOfflineOrphans runs on Hub startup to clean up stale `running` sessions
// belonging to offline/unknown nodes (older than minAge).
func (h *Hub) ReconcileOfflineOrphans(ctx context.Context, minAge time.Duration) (int, error) {
	if minAge <= 0 {
		minAge = defaultOrphanGraceAge
	}
	running, err := h.store.ListSessionsByStatus(ctx, domain.SessionRunning)
	if err != nil {
		return 0, err
	}
	cutoff := h.now().Add(-minAge)
	reconciled := 0
	for _, sess := range running {
		if h.nodes != nil && h.nodes.IsOnline(sess.NodeID) {
			continue
		}
		if !sess.UpdatedAt.IsZero() && sess.UpdatedAt.After(cutoff) {
			continue
		}
		if h.reconcileSingleOrphan(ctx, sess, "hub restarted while node was offline") {
			reconciled++
		}
	}
	return reconciled, nil
}

func humanizeReconcileReason(reason string) string {
	switch reason {
	case "hub restarted while node was offline":
		return say.T("服务重启时设备离线")
	case "node reconnected without this active session":
		return say.T("设备重连后原执行已退出")
	default:
		return say.T("服务重启或断连")
	}
}

func (h *Hub) reconcileSingleOrphan(ctx context.Context, sess domain.Session, reason string) bool {
	if err := h.store.UpdateSessionStatus(ctx, sess.ID, domain.SessionOutcomeUnknown, "", "", ""); err != nil {
		return false
	}
	_, _ = h.store.FinalizeRunningToolRuns(ctx, sess.ID, "interrupted", h.now())
	h.releaseWorkdir(sess.ID)
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err == nil {
		_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotReleased, "outcome_unknown")
		for _, next := range h.slots.Complete(sess.NodeID, sess.ID) {
			h.dispatchPromoted(ctx, next)
		}
		_, _ = h.store.AppendMessage(ctx, domain.Message{
			ChatID:     th.ChatID,
			ThreadID:   th.ID,
			SessionID:  sess.ID,
			SenderType: "system",
			SenderID:   "hub-interrupted",
			Direction:  "internal",
			Content:    say.T("会话因%s中断，槽位已释放；可直接继续追问或新建会话。", humanizeReconcileReason(reason)),
		})
		closeFeishuTurn(ctx, h, th.ID, sess.ID, "", say.T(feishuResultUnknown), say.T(feishuGroupResultUnknown))
	}
	retireApprovals(ctx, h, sess.ID, domain.SessionOutcomeUnknown)
	h.bus.Publish("session.reconciled", map[string]any{
		"session_id": sess.ID,
		"thread_id":  sess.ThreadID,
		"node_id":    sess.NodeID,
		"status":     domain.SessionOutcomeUnknown,
		"reason":     reason,
	})
	return true
}
