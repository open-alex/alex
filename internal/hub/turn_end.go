package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

type turnMeta struct {
	ID      string `json:"mission_item_id"`
	Command string `json:"command_id"`
}

func whyFailed(ev protocol.NodeEventParams) string {
	var p struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	return p.Message
}

// finishTurn settles everything a terminal event touches.
func (h *Hub) finishTurn(ctx context.Context, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, meta turnMeta) error {
	stopNotice, stopped, settled, err := settleStop(ctx, h, sess, meta, ev)
	if err != nil {
		return err
	}
	if settled {
		return nil
	}
	st := domain.SessionCompleted
	thStatus := "completed"
	outcome, toolFinal, cardState := "done", "ok", FeishuTurnStateCompleted
	var missionErrMsg string
	var class domain.ErrorClass
	// The words of the turn come after the line that says it was stopped.
	told := stopNotice == "" || saysStopped(ctx, h, th.ID, stopNotice)
	if err := keepDraft(ctx, h, th, sess, ev.EventType != protocol.EventSessionCompleted, whyFailed(ev)); err != nil {
		return err
	}
	if err := h.store.ForgetTurn(ctx, sess.ID); err != nil {
		return err
	}
	if !told {
		_, _ = h.store.AppendMessage(ctx, domain.Message{
			ID:     domain.MessageID(recordID("msg_", commandID(meta.ID, meta.Command), ev)),
			ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID,
			SenderType: "system", SenderID: "hub", Direction: "internal", Content: stopNotice,
		})
	}
	switch {
	case stopped && ev.EventType != protocol.EventSessionCompleted:
		// The owner's own stop is no fault of the executor or the goal.
		st, thStatus = domain.SessionInterrupted, "interrupted"
		outcome, toolFinal, cardState = "interrupted", "interrupted", FeishuTurnStateCanceled
	case ev.EventType == protocol.EventSessionError:
		outcome, toolFinal, cardState = "failed", "failed", FeishuTurnStateFailed
		var p struct {
			ErrorClass string `json:"error_class"`
			Message    string `json:"message"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		missionErrMsg, class = p.Message, domain.ErrorClass(p.ErrorClass)
		h.circuit.RecordFailure(sess.NodeID, sess.Harness, class, p.Message)
		if class == domain.ErrModel {
			noteModel(ctx, h, sess, true)
		}
		h.bus.Publish("node.updated", map[string]any{"node_id": sess.NodeID})
		if class == domain.ErrRateLimit || class == domain.ErrQuotaExhaust {
			st = domain.SessionPausedQuota
			thStatus = "paused_quota"
		} else {
			st = domain.SessionFailed
			thStatus = "failed"
		}
		errContent := fmt.Sprintf("[error: %s] %s", p.ErrorClass, p.Message)
		if p.ErrorClass == "" {
			errContent = fmt.Sprintf("[error] %s", p.Message)
		}
		errContent, _, _ = domain.BoundTaskReport(errContent, "") // it can be all a program ever printed
		_, _ = h.store.AppendMessage(ctx, domain.Message{
			ID:         domain.MessageID(recordID("msg_", commandID(meta.ID, meta.Command), ev)),
			ChatID:     th.ChatID,
			ThreadID:   th.ID,
			SessionID:  sess.ID,
			SenderType: "system",
			SenderID:   string(sess.Harness),
			Direction:  "outbound",
			Content:    errContent,
		})
		h.mu.Lock()
		h.alerts = append(h.alerts, fmt.Sprintf("%s (%s): %s", sess.ID, p.ErrorClass, p.Message))
		if len(h.alerts) > 5 {
			h.alerts = h.alerts[len(h.alerts)-5:]
		}
		h.mu.Unlock()
	default:
		noteModel(ctx, h, sess, false)
		if h.circuit.RecordSuccess(sess.NodeID, sess.Harness) {
			h.bus.Publish("node.updated", map[string]any{"node_id": sess.NodeID})
		}
	}
	// Checkpoint only successful deliveries, before a subsequent Send
	// can see this session as reusable. Never persist the prompt body here.
	h.mu.Lock()
	turn := h.turnPrompt[sess.ID]
	h.mu.Unlock()
	if st == domain.SessionCompleted && turn.contextStamp != "" && sess.CLISessionRef != "" {
		_ = h.store.SetSystemState(ctx, contextKey(sess), turn.contextStamp)
	}
	if err := noteOpening(ctx, h, sess.ID, !turn.unopened || st == domain.SessionCompleted, class); err != nil {
		return err
	}
	_ = h.store.UpdateSessionStatus(ctx, sess.ID, st, "", "", "")
	retireApprovals(ctx, h, sess.ID, st)
	_, _ = h.store.FinalizeRunningToolRuns(ctx, sess.ID, toolFinal, h.now())
	_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotReleased, thStatus)
	h.releaseWorkdir(sess.ID)
	h.mu.Lock()
	savedPrompt := h.turnPrompt[sess.ID]
	delete(h.turnPrompt, sess.ID)
	depth := h.handoffDepth[sess.ID]
	h.mu.Unlock()
	if st == domain.SessionCompleted && savedPrompt.extensionOwner && savedPrompt.recognition != nil {
		go h.finishRecognition(context.WithoutCancel(ctx), th, *savedPrompt.recognition, savedPrompt.proposalKey)
	}
	if st == domain.SessionCompleted && h.verifiedOwner(ctx, savedPrompt.ownerBinding) {
		go nameThread(context.WithoutCancel(ctx), h, th.ID)
	}
	if savedPrompt.extensionOwner {
		_ = h.hooks(ctx, "Stop", toolFinal)
	}
	for _, next := range h.slots.Complete(sess.NodeID, sess.ID) {
		h.dispatchPromoted(ctx, next)
	}
	// G27: automatic cross-candidate handoff when a tiered session hits rate limit / quota exhaustion.
	takenOver := goesElsewhere(ctx, h, ev, th, sess, commandID(meta.ID, meta.Command), savedPrompt) || st == domain.SessionPausedQuota && depth == 0 && sess.Tier != "" && meta.ID == "" && h.attemptQuotaHandoff(ctx, th, sess, savedPrompt)
	if st == domain.SessionPausedQuota && !takenOver {
		if stopNotice, err = stoppedAtLimit(ctx, h, th, sess, ev); err != nil {
			return err
		}
		if stopNotice != "" {
			outcome, missionErrMsg, cardState = "interrupted", "", FeishuTurnStateCanceled
		}
	}
	sawUsage, turnCost := h.consumeTurnUsage(string(sess.ID))
	if ev.EventType == protocol.EventSessionCompleted {
		h.RecordTurnUsageAccounting(ctx, sawUsage, turnCost)
	} else if sawUsage && turnCost > 0 {
		h.RecordTurnUsageAccounting(ctx, true, turnCost)
	}
	if th.MissionID != "" {
		if err := h.finishMission(ctx, th.MissionID, sess.ID, meta.ID, outcome, missionErrMsg); err != nil {
			return err
		}
	}
	if outcome == "done" && !stopped {
		if err := h.acceptChange(ctx, th, sess, meta.Command, ev.Payload); err != nil && !errors.Is(err, store.ErrStaleControl) {
			return err
		}
	}
	if err := h.finishDelivery(ctx, sess.ID, commandID(meta.ID, meta.Command), outcome); err != nil {
		return err
	}
	if th.MissionID != "" {
		if c, err := h.store.Control(ctx, th.MissionID); err == nil && c.Thread == th.ID {
			h.settleIdleTurn(ctx, th.MissionID, c)
		}
	}
	words := missionErrMsg
	if outcome == "interrupted" {
		words = howItStopped(ctx, h, sess, ev)
	}
	switch {
	case h.feishuLive == nil || takenOver:
	case st == domain.SessionCompleted || h.feishuLive.findTurn(th.ID, sess.ID) != nil:
		h.feishuLive.OnSessionTerminal(ctx, th.ID, sess.ID, cardState, words)
	case outcome == "interrupted":
		closeFeishuTurn(ctx, h, th.ID, sess.ID, commandID(meta.ID, meta.Command), words, words)
	default:
		why, next, _ := stopWords(thStatus, fmt.Sprintf("[error: %s] %s", class, missionErrMsg))
		closeFeishuTurn(ctx, h, th.ID, sess.ID, commandID(meta.ID, meta.Command), say.T("没做完：%s。%s。", why, fmt.Sprintf(next, say.T("打开对话"))), say.T("这条没有做完，请稍后再试。"))
	}
	return nil
}

// attemptQuotaHandoff reports whether another executor goes on with the turn.
func (h *Hub) attemptQuotaHandoff(ctx context.Context, th domain.Thread, oldSess domain.Session, input turnInput) bool {
	if input.text == "" {
		return false // the Hub restarted since, and nobody can say what to ask the other one
	}
	among, err := successors(ctx, h, oldSess)
	if err != nil {
		return false
	}
	node, cand, _, err := h.resolveTierCandidateExcluding(ctx, oldSess.Tier, "", "", input.labels, oldSess.NodeID, oldSess.Harness, domain.Session{}, among)
	if err != nil {
		return false
	}
	scopes := oldSess.ScopeRoots
	if slices.Equal(scopes, []string{oldSess.CWD}) {
		scopes = nil // what Send adds by itself; given explicitly it means a narrower task
	}
	res, err := handOn(ctx, h, th, oldSess, input, scopes, going{Node: node.Name, Dir: cmp.Or(among[node.ID].dir, oldSess.CWD), ModelCandidate: cand, Why: limitReason(ctx, h, oldSess, node, cand.Harness)})
	if err != nil {
		return false
	}
	h.mu.Lock()
	h.handoffDepth[res.SessionID] = 1
	h.mu.Unlock()
	return true
}

// handOn has another executor or device go on with what a turn was asked to do.
func handOn(ctx context.Context, h *Hub, th domain.Thread, from domain.Session, input turnInput, scopes []string, to going) (SendResult, error) {
	res, err := h.Send(ctx, SendRequest{
		Channel:              "handoff",
		ExternalChatID:       "main",
		ThreadID:             th.ID,
		MissionID:            th.MissionID,
		NodeName:             to.Node,
		Tier:                 from.Tier,
		Harness:              to.Harness,
		Model:                to.Model,
		Effort:               to.Effort,
		PermissionMode:       from.PermissionMode,
		CWD:                  to.Dir,
		ScopeRoots:           scopes,
		Prompt:               input.text,
		AssetIDs:             input.assets,
		Labels:               input.labels,
		modelPrompt:          input.modelPrompt,
		ownerBinding:         input.ownerBinding,
		remoteWebOwner:       input.remoteWebOwner,
		saidAt:               input.saidAt,
		executorSwitchReason: to.Why,
		switchedFrom:         from.ID,
	})
	if err != nil {
		return res, err
	}
	if h.feishuLive != nil {
		h.feishuLive.carryOn(from.ID, res)
	}
	h.bus.Publish("session.handoff", map[string]any{
		"thread_id":       th.ID,
		"from_session_id": from.ID,
		"to_session_id":   res.SessionID,
		"from_harness":    from.Harness,
		"to_harness":      res.Harness,
		"tier":            from.Tier,
	})
	return res, nil
}

// DetachSession marks a session as detached_external (owner took over CLI locally)
// so Hub refuses further steering or --resume writes against that CLI session ref (G28).
func (h *Hub) DetachSession(ctx context.Context, sessionID domain.SessionID, reason string) (domain.Session, error) {
	sess, err := h.store.GetSession(ctx, sessionID)
	if err != nil {
		return domain.Session{}, err
	}
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return domain.Session{}, err
	}
	if err := keepDraft(ctx, h, th, sess, true, ""); err != nil {
		return domain.Session{}, err
	}
	if err := h.store.UpdateSessionStatusOnly(ctx, sess.ID, domain.SessionDetachedExternal); err != nil {
		return domain.Session{}, err
	}
	_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotReleased, "detached_external")
	h.releaseWorkdir(sess.ID)
	for _, next := range h.slots.Complete(sess.NodeID, sess.ID) {
		h.dispatchPromoted(ctx, next)
	}
	msg := say.T("会话 %s 已进入 detached_external 接管态（Hub 停止继续写入）。", sess.ID)
	if strings.TrimSpace(reason) != "" {
		msg += say.T(" 原因: %s", strings.TrimSpace(reason))
	}
	_, _ = h.store.AppendMessage(ctx, domain.Message{
		ChatID:     th.ChatID,
		ThreadID:   th.ID,
		SessionID:  sess.ID,
		SenderType: "system",
		SenderID:   "hub",
		Direction:  "outbound",
		Content:    msg,
	})
	retireApprovals(ctx, h, sess.ID, domain.SessionDetachedExternal)
	sess.Status = domain.SessionDetachedExternal
	h.bus.Publish("session.detached", map[string]any{
		"session_id": sess.ID,
		"thread_id":  th.ID,
		"reason":     reason,
	})
	return sess, nil
}

func (h *Hub) dispatchPromoted(ctx context.Context, next QueuedTurn) {
	if next.Approval != nil {
		resumeTurn(ctx, h, next)
		return
	}
	_ = h.store.UpdateThreadState(ctx, next.SessionID, domain.SlotActive, "running")
	_ = h.store.UpdateSessionStatus(ctx, next.SessionID, domain.SessionRunning, "", "", "")
	if err := h.sendQueued(ctx, next.NodeID, next.Dispatch); err != nil {
		if !errors.Is(err, store.ErrStopped) {
			closeFeishuTurn(ctx, h, next.ThreadID, next.SessionID, next.Dispatch.CommandID, say.T("没发出去：%s", failureReason(ctx, h, err)), say.T("这条没有处理成功，请稍后再试。"))
		}
		closeUnsent(ctx, h, next, err)
	}
}

// closeUnsent releases what a turn held after its dispatch did not go out.
func closeUnsent(ctx context.Context, h *Hub, turn QueuedTurn, cause error) {
	st, thStatus := domain.SessionFailed, "failed"
	if errors.Is(cause, store.ErrStopped) {
		st, thStatus = domain.SessionInterrupted, "interrupted"
	}
	_ = h.store.UpdateSessionStatus(ctx, turn.SessionID, st, "", "", "")
	_, _ = h.store.FinalizeRunningToolRuns(ctx, turn.SessionID, thStatus, h.now())
	_ = h.store.UpdateThreadState(ctx, turn.SessionID, domain.SlotReleased, thStatus)
	h.releaseWorkdir(turn.SessionID)
	h.mu.Lock()
	ref := h.missionInFlight[turn.SessionID]
	delete(h.missionInFlight, turn.SessionID)
	delete(h.turnPrompt, turn.SessionID)
	h.mu.Unlock()
	if ref.ItemID != "" && st == domain.SessionFailed {
		_ = h.store.MarkMissionUnknown(ctx, ref.MissionID, ref.ItemID)
	}
	for _, next := range h.slots.Complete(turn.NodeID, turn.SessionID) {
		h.dispatchPromoted(ctx, next)
	}
	if st == domain.SessionInterrupted {
		return // its stop settles the rest
	}
	// Left open, it would hold up the conversation for good.
	_ = h.store.SettleDelivery(ctx, turn.Dispatch.CommandID, turn.SessionID, "needs_review")
	words, _ := h.store.FollowupsOf(ctx, turn.Dispatch.CommandID)
	for _, f := range words {
		giveBack(ctx, h, f, failureReason(ctx, h, cause))
	}
	goOn(ctx, h, turn.ThreadID, "")
}

func (h *Hub) releaseWorkdir(sessionID domain.SessionID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	// The reservation may be a canonical Git root rather than the user's subdirectory.
	for key, set := range h.activeWorkdirs {
		if _, ok := set[sessionID]; !ok {
			continue
		}
		delete(set, sessionID)
		if len(set) == 0 {
			delete(h.activeWorkdirs, key)
		}
	}
}
