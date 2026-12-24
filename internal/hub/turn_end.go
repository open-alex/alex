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
	var broke trouble
	draft, err := h.store.OpenDraft(ctx, th.ID, sess.ID)
	if err != nil {
		return err
	}
	if err := keepDraft(ctx, h, th, sess, ev.EventType != protocol.EventSessionCompleted, whyFailed(ev)); err != nil {
		return err
	}
	if err := h.store.ForgetTurn(ctx, sess.ID); err != nil {
		return err
	}
	if stopNotice != "" {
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
			ErrorClass domain.ErrorClass `json:"error_class"`
			Message    string            `json:"message"`
			ResetsAt   int64             `json:"resets_at"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		p.Message = fitToShow(p.ErrorClass, p.Message)          // an older device sends it as it is
		p.Message, _, _ = domain.BoundTaskReport(p.Message, "") // it can be all a program ever printed
		missionErrMsg, broke = p.Message, trouble{p.ErrorClass, p.ResetsAt, p.Message}
		h.circuit.RecordFailure(sess.NodeID, sess.Harness, broke.class, p.Message)
		h.bus.Publish("node.updated", map[string]any{"node_id": sess.NodeID})
		if broke.class.Limited() {
			st = domain.SessionPausedQuota
			thStatus = "paused_quota"
		} else {
			st = domain.SessionFailed
			thStatus = "failed"
		}
		_, _ = h.store.AppendMessage(ctx, domain.Message{
			ID:         domain.MessageID(recordID("msg_", commandID(meta.ID, meta.Command), ev)),
			ChatID:     th.ChatID,
			ThreadID:   th.ID,
			SessionID:  sess.ID,
			SenderType: "system",
			SenderID:   string(sess.Harness),
			Direction:  "outbound",
			Content:    broke.String(),
		})
		h.mu.Lock()
		h.alerts = append(h.alerts, fmt.Sprintf("%s (%s): %s", sess.ID, p.ErrorClass, p.Message))
		if len(h.alerts) > 5 {
			h.alerts = h.alerts[len(h.alerts)-5:]
		}
		h.mu.Unlock()
	default:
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
	if err := noteOpening(ctx, h, sess.ID, !turn.unopened || st == domain.SessionCompleted, broke.class); err != nil {
		return err
	}
	_ = h.store.UpdateSessionStatus(ctx, sess.ID, st, "", "", "")
	retireApprovals(ctx, h, sess.ID, st)
	cutOff := toolFinal
	if outcome == "failed" {
		cutOff = unclear
	}
	_, _ = h.store.FinalizeRunningToolRuns(ctx, sess.ID, cutOff, h.now())
	h.releaseWorkdir(sess.ID)
	h.mu.Lock()
	savedPrompt := h.turnPrompt[sess.ID]
	delete(h.turnPrompt, sess.ID)
	depth := h.handoffDepth[sess.ID]
	h.mu.Unlock()
	savedPrompt.lastWords = draft.Text
	// If somebody else may go on with it, the conversation has not come to an end yet.
	open := st == domain.SessionPausedQuota && depth == 0 && sess.Tier != "" && meta.ID == ""
	if !open {
		_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotReleased, thStatus)
	}
	if st == domain.SessionCompleted && savedPrompt.extensionOwner && savedPrompt.recognition != nil {
		go h.finishRecognition(context.WithoutCancel(ctx), th, *savedPrompt.recognition, savedPrompt.proposalKey)
	}
	if savedPrompt.extensionOwner {
		_ = h.hooks(ctx, "Stop", toolFinal)
	}
	for _, next := range h.slots.Complete(sess.NodeID, sess.ID) {
		h.dispatchPromoted(ctx, next)
	}
	// G27: automatic cross-candidate handoff when a tiered session hits rate limit / quota exhaustion.
	var takenOver bool
	var alone string
	if open {
		if takenOver, alone = h.attemptQuotaHandoff(ctx, th, sess, savedPrompt); !takenOver {
			_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotReleased, thStatus)
		}
	}
	if st == domain.SessionPausedQuota && !takenOver {
		if stopNotice, err = stoppedAtLimit(ctx, h, th, sess, ev); err != nil {
			return err
		}
		if stopNotice != "" {
			outcome, missionErrMsg, cardState = "interrupted", "", FeishuTurnStateCanceled
		}
	}
	if err := h.noteTurnEnded(ctx, sess.ID, ev.EventType == protocol.EventSessionCompleted); err != nil {
		return err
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
	var words string
	if outcome == "interrupted" {
		words = howItStopped(ctx, h, sess, ev)
	}
	switch {
	case h.feishuLive == nil || takenOver:
	case st == domain.SessionCompleted || outcome == "interrupted" && h.feishuLive.findTurn(th.ID, sess.ID) != nil:
		h.feishuLive.OnSessionTerminal(ctx, th.ID, sess.ID, cardState, words)
	case outcome == "interrupted":
		closeFeishuTurn(ctx, h, th.ID, sess.ID, commandID(meta.ID, meta.Command), words, words)
	default:
		words = strings.TrimSpace(stopLine(thStatus, broke.String()) + "\n\n" + alone)
		closeFeishuTurn(ctx, h, th.ID, sess.ID, commandID(meta.ID, meta.Command), words, say.T("这条没有做完，请稍后再试。"))
	}
	return nil
}

// attemptQuotaHandoff reports whether another executor goes on with the turn,
// or else what it told the owner about that.
func (h *Hub) attemptQuotaHandoff(ctx context.Context, th domain.Thread, oldSess domain.Session, input turnInput) (taken bool, alone string) {
	if input.text == "" || len(input.words) == 0 || stoppedBefore(ctx, h, oldSess.ID) != nil {
		return false, "" // the Hub restarted since, and nobody can say what to ask the other one
	}
	if narrowedSince(ctx, h, th.ID, input.words[0].CreatedAt) { // though this turn could not be stopped then
		oldSess.PermissionMode = lesser(oldSess.PermissionMode, tierOf(ctx, h, SendRequest{ThreadID: th.ID}))
	}
	node, cand, dir, why, err := successor(ctx, h, th, oldSess, input)
	if why != "" {
		return false, aside(ctx, h, th, oldSess, say.T("没有自动换执行器：%s。", why))
	}
	if err != nil {
		return false, ""
	}
	persona, _ := h.store.GetPersona(ctx, th.PersonaID)
	scopes := oldSess.ScopeRoots
	if slices.Equal(scopes, []string{oldSess.CWD}) {
		scopes = nil // what Send adds by itself; given explicitly it means a narrower task
	}
	res, sendErr := h.Send(ctx, SendRequest{
		Channel:              "handoff",
		ExternalChatID:       "main",
		ThreadID:             th.ID,
		MissionID:            th.MissionID,
		NodeName:             node.Name,
		Tier:                 oldSess.Tier,
		Harness:              cand.Harness,
		Model:                cand.Model,
		Effort:               cand.Effort,
		PermissionMode:       oldSess.PermissionMode,
		CWD:                  cmp.Or(dir, oldSess.CWD),
		ScopeRoots:           scopes,
		Prompt:               input.text,
		PersonaName:          persona.Name,
		AssetIDs:             input.assets,
		Recognition:          input.recognition,
		taken:                &input,
		Labels:               input.labels,
		modelPrompt:          input.modelPrompt,
		ownerBinding:         input.ownerBinding,
		remoteWebOwner:       input.remoteWebOwner,
		saidAt:               input.saidAt,
		placed:               input.placed,
		executorSwitchReason: limitReason(ctx, h, oldSess, node, cand.Harness),
		switchedFrom:         oldSess.ID,
	})
	if errors.Is(sendErr, store.ErrStopped) {
		return false, ""
	}
	if sendErr != nil {
		return false, aside(ctx, h, th, oldSess, say.T("想换成 %s（%s）接着做，没有换成：%s", feishuFriendlyHarnessName(string(cand.Harness)), node.Name, failureReason(ctx, h, sendErr)))
	}
	if h.feishuLive != nil {
		h.feishuLive.carryOn(oldSess.ID, res)
	}
	h.bus.Publish("session.handoff", map[string]any{
		"thread_id":       th.ID,
		"from_session_id": oldSess.ID,
		"to_session_id":   res.SessionID,
		"from_harness":    oldSess.Harness,
		"to_harness":      res.Harness,
		"tier":            oldSess.Tier,
	})
	return true, ""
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
	if d, tier := lessNow(ctx, h, next); tier != "" {
		go startLess(ctx, h, next, d, tier)
		return
	}
	h.sendPromoted(ctx, next)
}

func (h *Hub) sendPromoted(ctx context.Context, next QueuedTurn) {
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
