package hub

import (
	"context"

	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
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
		if h.reconcileSingleOrphan(ctx, sess, orphanOnReturn) {
			reconciled++
		}
	}
	return reconciled, nil
}

// Why a turn ended without an ending, for logs and events.
const (
	orphanOnReturn = "node reconnected without this active session"
	orphanLost     = "node did not come back"
)

// ReconcileOfflineOrphans gives up the turns of devices nothing was heard from
// for longer than minAge. What never left the Hub waits on: it can still be done
// once the device is back, and a result that arrives late still counts.
func (h *Hub) ReconcileOfflineOrphans(ctx context.Context, minAge time.Duration) (int, error) {
	if minAge <= 0 {
		minAge = defaultOrphanGraceAge
	}
	open, err := h.store.OpenDeliveries(ctx)
	if err != nil {
		return 0, err
	}
	turns := map[domain.SessionID]store.Delivery{}
	for _, d := range open {
		turns[d.Item.SessionID] = d
	}
	reconciled := 0
	for _, status := range []domain.SessionStatus{domain.SessionStarting, domain.SessionRunning, domain.SessionWaitingApproval} {
		sessions, err := h.store.ListSessionsByStatus(ctx, status)
		if err != nil {
			return reconciled, err
		}
		for _, sess := range sessions {
			d, tracked := turns[sess.ID]
			if d.State == "queued" || !lost(ctx, h, sess.NodeID, sess.UpdatedAt, minAge) {
				continue
			}
			if tracked && d.Source == "mission" {
				_ = h.store.MarkMissionUnknown(ctx, d.Item.MissionID, d.Item.ID)
			}
			if !h.reconcileSingleOrphan(ctx, sess, orphanLost) {
				continue
			}
			reconciled++
			if tracked {
				_ = h.finishDelivery(ctx, sess.ID, d.Item.ID, "needs_review")
			}
		}
	}
	return reconciled, nil
}

func (h *Hub) reconcileSingleOrphan(ctx context.Context, sess domain.Session, reason string) bool {
	content := say.T("会话因%s中断，槽位已释放；可直接继续追问或新建会话。", say.T("设备重连后原执行已退出"))
	if reason == orphanLost {
		content = say.T("设备一天没有回来，不再等它了，还不知道这一轮做到哪了。可以接着说，或者换一台设备做。它回来后要是有结果，会补在这里。")
	}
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
			Content:    content,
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
