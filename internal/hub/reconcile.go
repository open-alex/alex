package hub

import (
	"context"
	"slices"
	"strings"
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
	turns, err := openTurns(ctx, h)
	if err != nil {
		return 0, err
	}
	cutoff := h.now().Add(-minAge)
	reconciled := 0
	for _, sess := range running {
		if sess.NodeID != nodeID {
			continue
		}
		if _, alive := activeSet[sess.ID]; alive || turns[sess.ID].State == "queued" { // or it is about to go out
			continue
		}
		if !sess.UpdatedAt.IsZero() && sess.UpdatedAt.After(cutoff) {
			continue
		}
		if giveUp(ctx, h, sess, turns[sess.ID], orphanOnReturn) {
			reconciled++
		}
	}
	return reconciled, nil
}

// Why a turn ended without an ending, for logs and events.
const (
	orphanOnReturn = "node reconnected without this active session"
	orphanLost     = "node did not come back"
	orphanGaveWay  = "node did not come back before the task was due again"
	orphanUnsaved  = "the ending could not be stored"
	orphanChanged  = "what it began with has changed"
	orphanCopy     = "interrupted before switching to a copy"
	orphanSpoken   = "the owner has said something since"
	orphanStuck    = "it went on several times and got nothing done"
)

// ReconcileOfflineOrphans gives up the turns of devices nothing was heard from
// for longer than minAge, or than a device needs to return if the task that began
// the turn is due again. What never left the Hub waits on: it can still be done
// once the device is back, and a result that arrives late still counts.
func (h *Hub) ReconcileOfflineOrphans(ctx context.Context, minAge time.Duration) (int, error) {
	if minAge <= 0 {
		minAge = defaultOrphanGraceAge
	}
	turns, err := openTurns(ctx, h)
	if err != nil {
		return 0, err
	}
	reconciled := 0
	for _, status := range []domain.SessionStatus{domain.SessionStarting, domain.SessionRunning, domain.SessionWaitingApproval} {
		sessions, err := h.store.ListSessionsByStatus(ctx, status)
		if err != nil {
			return reconciled, err
		}
		for _, sess := range sessions {
			d, age, reason := turns[sess.ID], minAge, orphanLost
			if isDueAgain(ctx, h, d.Item) {
				age, reason = timeToReturn, orphanGaveWay
			}
			if d.State != "queued" && lost(ctx, h, sess.NodeID, sess.UpdatedAt, age) && giveUp(ctx, h, sess, d, reason) {
				reconciled++
			}
		}
	}
	return reconciled, nil
}

func openTurns(ctx context.Context, h *Hub) (map[domain.SessionID]store.Delivery, error) {
	open, err := h.store.OpenDeliveries(ctx)
	turns := map[domain.SessionID]store.Delivery{}
	for _, d := range open {
		turns[d.Item.SessionID] = d
	}
	return turns, err
}

// giveUp settles a turn whose ending Alex will not get, with its delivery if it
// has one.
func giveUp(ctx context.Context, h *Hub, sess domain.Session, d store.Delivery, reason string) bool {
	// A restarting card must not infer the result between the session
	// leaving LiveTurns and the specific reason reaching the reply row.
	windingUp(h, sess.ThreadID, 1)
	defer windingUp(h, sess.ThreadID, -1)
	if d.Item.Notification != nil {
		handled, err := failNotification(ctx, h, sess.ID, d.Item.ID)
		return handled && err == nil
	}
	if !h.reconcileTurn(ctx, sess, d, reason) {
		return false
	}
	if th, err := h.store.GetThread(ctx, sess.ThreadID); err == nil && reason != orphanGaveWay {
		_ = noteHalfInLine(ctx, h, th.MissionID, sess, d.Item.ID, "failed")
		brokeInCopy(ctx, h, th.ID)
	}
	if c, err := h.store.Control(ctx, d.Item.MissionID); err == nil && c.Reminder {
		h.settleIdleTurn(ctx, d.Item.MissionID, c) // or it would keep the owner from talking
	}
	return true
}

func (h *Hub) reconcileSingleOrphan(ctx context.Context, sess domain.Session, reason string) bool {
	return h.reconcileTurn(ctx, sess, store.Delivery{}, reason)
}

func (h *Hub) reconcileTurn(ctx context.Context, sess domain.Session, d store.Delivery, reason string) bool {
	content := say.T("设备重新连上时，这一轮已经中断。执行结果未确认，不会自动重做。先核对进度，再决定是否继续。")
	switch reason {
	case orphanCopy:
		content = say.T("%s。", here(copyRecovery()))
	case orphanChanged:
		content = say.T("设备重新连上时，这一轮已经中断。你的全局指令、角色、技能或外部服务和它开始时对不上了，所以没有自动接着做。先核对做到了哪一步，要接着做就说「继续」，会按现在的来。")
	case orphanSpoken:
		content = say.T("设备重新连上时，这一轮已经中断。你后来又说了新的，按新的来，这一轮不再自动接着做。")
	case orphanStuck:
		content = say.T("设备接连重启，这一轮自动接着做了 %d 次，每次都没有进展就又断了，先停在这里。先看看设备为什么重启，要接着做就说「继续」。", goesOnIdle)
	case orphanUnsaved:
		content = say.T("这一轮在设备上已经结束，但它的收尾没能存下来，所以结果标成未确认。核对后可以接着说。")
	case orphanGaveWay:
		content = say.T("%s，这一轮已中断，还不知道做到哪了。又到点了，不再等它。它回来后要是有结果，会补在这里。", offline(ctx, h, sess.NodeID))
	case orphanLost:
		content = say.T("设备一天没有回来，不再等它了，还不知道这一轮做到哪了。可以接着说，或者换一台设备做。它回来后要是有结果，会补在这里。")
	}
	// Once the turn reads as over, a Feishu card may be closed with what is there.
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return false
	}
	draft, err := h.store.OpenDraft(ctx, th.ID, sess.ID)
	if err != nil {
		return false
	}
	last := draftMessage(ctx, h, th, sess, draft, true, "")
	void := voidUnasked
	if onlyWaits(ctx, h, sess) {
		void = voidWaited
	}
	changed, err := h.store.InterruptOrphan(ctx, store.Interruption{
		Session: sess, Thread: th, Delivery: d, Notice: content, At: h.now(),
		Left: reason == orphanGaveWay, Draft: draft, Unfinished: last,
	})
	if err != nil {
		deviceLog.Printf("the interruption of %s was not stored: %v", sess.ID, err)
	}
	if !changed {
		return false
	}
	if last.ID != "" {
		if h.feishuLive != nil {
			h.feishuLive.OnAssistantMessage(sess.ID, last.ID, last.Content, "")
		}
		if err := mend(ctx, h, th.ID, sess.ID, last.ID, allSaid(draft.Said), false); err != nil {
			deviceLog.Printf("the last words of %s could not be joined: %v", sess.ID, err)
		}
	}
	h.releaseWorkdir(sess.ID)
	h.mu.Lock()
	delete(h.missionInFlight, sess.ID) // the next turn there is another one, and must not end in its name
	h.mu.Unlock()
	for _, next := range h.slots.Complete(sess.NodeID, sess.ID) {
		h.dispatchPromoted(ctx, next)
	}
	closeFeishuTurn(ctx, h, th.ID, sess.ID, "", content)
	noteLost(ctx, h, th, sess)
	voidApprovals(ctx, h, sess.ID, domain.SessionOutcomeUnknown, void)
	h.bus.Publish("session.reconciled", map[string]any{
		"session_id": sess.ID,
		"thread_id":  sess.ThreadID,
		"node_id":    sess.NodeID,
		"status":     domain.SessionOutcomeUnknown,
		"reason":     reason,
	})
	return true
}

// onlyWaits tells whether a turn that is still open does nothing but wait for a
// yes, so that nothing is unsure about it if it breaks off now. A request does
// not name its step, so a step that is not recognized counts as running.
func onlyWaits(ctx context.Context, h *Hub, sess domain.Session) bool {
	if sess.Status != domain.SessionWaitingApproval {
		return false
	}
	list, err := h.store.SessionApprovals(ctx, sess.ID)
	if err != nil {
		return false
	}
	var asked []string
	for _, a := range list {
		switch {
		case isToolAsk(a.ID):
		case a.Status == domain.ApprovalApproved && !a.Heard:
			return false
		case a.Status == domain.ApprovalPending:
			asked = append(asked, approvalStep(a)+" "+a.Payload)
		}
	}
	steps, err := h.store.OpenToolRuns(ctx, sess.ID)
	return err == nil && len(asked) > 0 && !slices.ContainsFunc(steps, func(s domain.ToolRun) bool {
		what := []rune(strings.Join(strings.Fields(s.Target), " "))
		return s.Kind != "thinking" && (len(what) == 0 || !slices.ContainsFunc(asked, func(step string) bool {
			return strings.Contains(step, string(what[:min(80, len(what))]))
		}))
	})
}
