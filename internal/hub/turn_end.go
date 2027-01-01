package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/feishu"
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

// A journal sequence is local to its device. A replay may come from an older
// agent with no command ID. The original wire ID still matters for patrol:
// processNodeEvent has already resolved a quota handoff to its mailbox ID.
func failureReceipt(ev protocol.NodeEventParams, sess domain.Session, meta, wire turnMeta) (domain.MessageID, store.FailureCommand) {
	instruction := commandID(meta.ID, meta.Command)
	old := domain.MessageID(recordID("msg_", instruction, ev))
	if ev.NodeID == "" || ev.NodeID != sess.NodeID || ev.SessionID != sess.ID || ev.Seq <= 0 {
		return old, store.FailureCommand{}
	}
	id := "msg_" + domain.ComputeHash("device-error", string(ev.NodeID), string(sess.ID), fmt.Sprint(ev.Seq))[:26]
	return domain.MessageID(id), store.FailureCommand{
		Instruction: instruction, Wire: cmp.Or(wire.Command, wire.ID), PreviousID: old,
	}
}

// finishTurn settles everything a terminal event touches.
func (h *Hub) finishTurn(ctx context.Context, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, meta turnMeta) error {
	ev = endedUnanswered(ctx, h, ev, sess, commandID(meta.ID, meta.Command))
	stopNotice, stopped, settled, err := settleStop(ctx, h, sess, meta, ev)
	if err != nil {
		return err
	}
	if settled {
		if err := endLeft(ctx, h, ev, commandID(meta.ID, meta.Command)); err != nil {
			return err
		}
		if goal, err := openGoal(ctx, h, th.MissionID); err != nil || goal.ID != "" { // or the device was asked about it since
			return err
		}
		return noteChange(ctx, h, th, sess, commandID(meta.ID, meta.Command), "interrupted", ev.Payload)
	}
	if stopped && ev.EventType != protocol.EventSessionCompleted {
		if handled, err := failNotification(ctx, h, sess.ID, commandID(meta.ID, meta.Command)); handled || err != nil {
			return err
		}
	}
	st := domain.SessionCompleted
	thStatus := "completed"
	outcome, toolFinal, cardState := "done", "ok", feishu.TurnStateCompleted
	var missionErrMsg string
	var broke trouble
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
		outcome, toolFinal, cardState = "interrupted", "interrupted", feishu.TurnStateCanceled
	case ev.EventType == protocol.EventSessionError:
		outcome, toolFinal, cardState = "failed", "failed", feishu.TurnStateFailed
		var p struct {
			turnMeta
			ErrorClass domain.ErrorClass `json:"error_class"`
			Message    string            `json:"message"`
			ResetsAt   int64             `json:"resets_at"`
			ResetsFor  string            `json:"resets_for"` // the models that this is for, if not all
		}
		_ = json.Unmarshal(ev.Payload, &p)
		// Do not reopen a native session which will send the rejected image again.
		if rejectedImage(p.ErrorClass, p.Message) {
			p.ErrorClass = domain.ErrImageTooLarge
		}
		p.ResetsAt = believable(p.ResetsAt, h.now())
		p.Message = fitToShow(p.ErrorClass, p.Message) // an older device sends it as it is
		missionErrMsg, broke = p.Message, trouble{class: p.ErrorClass, resets: p.ResetsAt, report: p.Message}
		broke.copyPending = pendingCopy(ctx, h, sess.ID, commandID(meta.ID, meta.Command))
		h.circuit.RecordFailure(sess.NodeID, sess.Harness, broke.class, p.Message)
		if p.ResetsFor == "" {
			h.circuit.RestsUntil(sess.NodeID, sess.Harness, time.Unix(p.ResetsAt, 0))
		}
		if broke.class == domain.ErrModel {
			noteModel(ctx, h, sess, true)
		}
		h.bus.Publish("node.updated", map[string]any{"node_id": sess.NodeID})
		if handled, err := failNotification(ctx, h, sess.ID, commandID(meta.ID, meta.Command)); handled || err != nil {
			return err
		}
		if broke.class.Limited() {
			st = domain.SessionPausedQuota
			thStatus = "paused_quota"
		} else {
			st = domain.SessionFailed
			thStatus = "failed"
		}
		errContent, _, _ := domain.BoundTaskReport(broke.String(), "") // it can be all a program ever printed
		// A local dispatch failure has no authenticated device event.
		class := p.ErrorClass
		if ev.NodeID == "" || ev.NodeID != sess.NodeID || ev.SessionID != sess.ID || ev.Seq <= 0 {
			class = ""
		}
		messageID, origin := failureReceipt(ev, sess, meta, p.turnMeta)
		if _, err := h.store.AppendCommandFailure(ctx, domain.Message{
			ID:         messageID,
			ChatID:     th.ChatID,
			ThreadID:   th.ID,
			SessionID:  sess.ID,
			SenderType: "system",
			SenderID:   string(sess.Harness),
			Direction:  "outbound",
			Content:    errContent,
		}, class, origin); err != nil {
			return err
		}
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
	limitedTrial := st == domain.SessionPausedQuota && trialTurn(ctx, h, th.MissionID, commandID(meta.ID, meta.Command))
	if h.cfg.ContinueTrial != "" && (limitedTrial || broke.class == domain.ErrNotRun || broke.class == domain.ErrPolicyBlocked) {
		if r := trialOf(ctx, h, th.MissionID); r.active() && r.Thread == th.ID {
			r.finish(ctx, h, trialStopped, say.T("这台设备不能继续执行，请核对执行记录。"))
		}
	}
	// Checkpoint only successful deliveries, before a subsequent Send
	// can see this session as reusable. Never persist the prompt body here.
	h.mu.Lock()
	turn := h.turnPrompt[sess.ID]
	h.mu.Unlock()
	if st == domain.SessionCompleted {
		if err := checkWrap(ctx, h, th, sess, turn, commandID(meta.ID, meta.Command)); err != nil {
			deviceLog.Printf("record turn wrap: %v", err)
		}
	}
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
		cutOff = feishu.Unclear
	}
	_, _ = h.store.FinalizeRunningToolRuns(ctx, sess.ID, cutOff, h.now())
	if st == domain.SessionCompleted {
		_ = h.store.AttachLaterToolRuns(ctx, commandID(meta.ID, meta.Command))
	}
	h.releaseWorkdir(sess.ID)
	h.mu.Lock()
	savedPrompt := h.turnPrompt[sess.ID]
	delete(h.turnPrompt, sess.ID)
	h.mu.Unlock()
	// If somebody else may go on with it, the conversation has not come to an end yet.
	elsewhere := broke.class.Elsewhere() && !broke.copyPending && !trialTurn(ctx, h, th.MissionID, commandID(meta.ID, meta.Command))
	open := elsewhere && sess.Tier != "" && meta.ID == savedPrompt.missionItemID && (meta.ID == "" || mayRelayMission(ctx, h, th, sess, meta.ID, savedPrompt))
	if !open {
		_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotReleased, thStatus)
	}
	if st == domain.SessionCompleted && savedPrompt.extensionOwner && savedPrompt.recognition != nil {
		// A structured answer without a draft already explains why in the conversation.
		if savedPrompt.proposalKey != "" || sess.Harness != domain.HarnessCC || !savedPrompt.hasAnswer {
			go h.finishRecognition(context.WithoutCancel(ctx), th, *savedPrompt.recognition, savedPrompt.proposalKey, savedPrompt.hasAnswer)
		}
	}
	if savedPrompt.extensionOwner {
		_ = h.hooks(ctx, "Stop", toolFinal)
	}
	for _, next := range h.slots.Complete(sess.NodeID, sess.ID) {
		h.dispatchPromoted(ctx, next)
	}
	// G27: automatic cross-candidate handoff when a tiered session hits rate limit / quota exhaustion.
	// Keep an unfinished copy request until this failure is durable. A
	// replay after a restart must not take it for an ordinary quota pause.
	takenOver := !broke.copyPending && goesElsewhere(ctx, h, ev, th, sess, commandID(meta.ID, meta.Command), savedPrompt)
	// An explicit move has already synchronized before requesting the switch.
	// Let it bind the new device before starting any asynchronous RPC to the old one.
	if list := spareWorks(ctx, h, func(w spareWork) bool { return w.Thread == sess.ThreadID && w.Node == sess.NodeID }); len(list) > 0 {
		go commitsHome(context.WithoutCancel(ctx), h, sess.ID, list) // its device answers only once this event is dealt with
	}
	var alone string
	if open {
		if takenOver, alone = h.attemptQuotaHandoff(ctx, th, sess, savedPrompt, commandID(meta.ID, meta.Command), broke.class); !takenOver {
			_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotReleased, thStatus)
		}
	}
	if elsewhere && !broke.class.Limited() && sess.Tier == "" {
		alone = whoElse(ctx, h, th, sess, savedPrompt, commandID(meta.ID, meta.Command))
	}
	ended, waits := strings.TrimSpace(stopLine(thStatus, broke.String())+"\n\n"+alone), false
	if st == domain.SessionPausedQuota && !takenOver {
		if stopNotice, err = stoppedAtLimit(ctx, h, th, sess, ev); err != nil {
			return err
		}
		if stopNotice != "" {
			outcome, missionErrMsg, cardState = "interrupted", "", feishu.TurnStateCanceled
		} else if limitedTrial || broke.copyPending {
			waits = false
		} else if ended, waits, err = waitForQuota(ctx, h, th, sess, commandID(meta.ID, meta.Command), broke, savedPrompt, alone); err != nil {
			return err
		}
	}
	if err := h.noteTurnEnded(ctx, sess.ID, ev.EventType == protocol.EventSessionCompleted); err != nil {
		return err
	}
	relayed := open && takenOver
	if relayed && meta.ID != "" {
		// The same mailbox instruction is now in flight in its new session.
		h.mu.Lock()
		delete(h.missionInFlight, sess.ID)
		if h.missionDispatching[th.MissionID] == meta.ID {
			delete(h.missionDispatching, th.MissionID)
		}
		h.mu.Unlock()
	} else if th.MissionID != "" {
		if err := h.finishMission(ctx, th.MissionID, sess.ID, meta.ID, outcome, missionErrMsg); err != nil {
			return err
		}
	}
	command, how := commandID(meta.ID, meta.Command), outcome
	switch {
	case takenOver:
		how = "handed on"
	case stopped: // it was done by then, but a stop holds back what comes next
		how = "interrupted"
	case waits:
		how = "waits"
	}
	if err := noteChange(ctx, h, th, sess, command, how, ev.Payload); err != nil {
		return err
	}
	nothingLeft(ctx, h, th.ID, how)
	if st == domain.SessionCompleted && h.verifiedOwner(ctx, savedPrompt.ownerBinding) { // what was opened for the change goes by the same name
		go nameThread(context.WithoutCancel(ctx), h, th.ID)
		if how == "done" && command != "" {
			go sortDeskReply(context.WithoutCancel(ctx), h, th, command)
		}
	} else if st == domain.SessionCompleted {
		go considerProject(context.WithoutCancel(ctx), h, th.ID)
	}
	if err := h.finishDelivery(ctx, sess.ID, command, outcome, how == "done" && meta.ID == "", tookToEnd(ctx, ev)); err != nil {
		return err
	}
	if th.MissionID != "" && !relayed {
		if c, err := h.store.Control(ctx, th.MissionID); err == nil && c.Thread == th.ID {
			h.settleIdleTurn(ctx, th.MissionID, c)
		}
		if err := closeOnWord(ctx, h, th, sess, command, outcome); err != nil {
			return err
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
		closeFeishuTurn(ctx, h, th.ID, sess.ID, commandID(meta.ID, meta.Command), words)
	default:
		closeFeishuTurn(ctx, h, th.ID, sess.ID, commandID(meta.ID, meta.Command), ended)
	}
	return nil
}

// mayHandOn tells whether a turn can be given to somebody else at all.
func mayHandOn(ctx context.Context, h *Hub, th domain.Thread, from domain.Session, input turnInput, command string) bool {
	if last, err := h.store.GetLatestSessionByThread(ctx, th.ID); err != nil || last.ID != from.ID {
		return false // the owner went past it, and one more turn would run beside his
	}
	if input.text == "" || len(input.words) == 0 || stoppedBefore(ctx, h, from.ID) != nil {
		return false // the Hub restarted since, and nobody can say what to ask the other one
	}
	choices, err := h.store.ChoicesIn(ctx, th.ID)
	return err == nil && !slices.ContainsFunc(choices, func(c store.Choice) bool {
		return c.State == store.ChoiceOpen || c.State == store.ChoiceDismissed && c.Turn == command
	})
}

// attemptQuotaHandoff reports whether another executor goes on with the turn,
// or else what it told the owner about that.
func (h *Hub) attemptQuotaHandoff(ctx context.Context, th domain.Thread, oldSess domain.Session, input turnInput, command string, class domain.ErrorClass) (taken bool, alone string) {
	if !mayHandOn(ctx, h, th, oldSess, input, command) {
		return false, ""
	}
	oldSess = asNarrowed(ctx, h, oldSess, input)
	node, cand, dir, why, err := successor(ctx, h, th, oldSess, input)
	if why != "" {
		return false, aside(ctx, h, th, oldSess, say.T("没有自动换执行器：%s。", why))
	}
	if err != nil {
		return false, ""
	}
	to := going{Node: node.Name, Dir: cmp.Or(dir, oldSess.CWD), ModelCandidate: cand, Why: limitReason(ctx, h, oldSess, node, cand.Harness, class)}
	err = handOn(ctx, h, th, oldSess, input, to, true)
	if input.missionItemID != "" && (errors.Is(err, errMissionSendUncertain) || errors.Is(err, store.ErrStopped)) {
		// If the new attempt already owns the item, only it may settle it.
		if last, _, e := h.store.LastTurn(ctx, th.ID); e == nil && last.Item.ID == input.missionItemID && last.Item.SessionID != oldSess.ID {
			return true, ""
		}
	}
	if errors.Is(err, store.ErrStopped) {
		return false, ""
	}
	if err != nil {
		return false, aside(ctx, h, th, oldSess, say.T("想换成 %s（%s）接着做，没有换成：%s", feishu.FriendlyHarnessName(string(cand.Harness)), node.Name, failureReason(ctx, h, err)))
	}
	return true, ""
}

// asNarrowed is a session as somebody else may go on with its turn: with no more
// than the owner allows by now, though the turn could not be stopped when he said so.
func asNarrowed(ctx context.Context, h *Hub, from domain.Session, input turnInput) domain.Session {
	if len(input.words) > 0 && narrowedSince(ctx, h, from.ThreadID, input.words[0].CreatedAt) {
		from.PermissionMode = lesser(from.PermissionMode, tierOf(ctx, h, SendRequest{ThreadID: from.ThreadID}))
	}
	return from
}

// handOn has another executor or device go on with what a turn was asked to do.
// If the turn broke off, that one takes over what was done so far as well.
func handOn(ctx context.Context, h *Hub, th domain.Thread, from domain.Session, input turnInput, to going, brokeOff bool) error {
	persona, _ := h.store.GetPersona(ctx, th.PersonaID)
	req := SendRequest{
		Channel:              "handoff",
		ExternalChatID:       "main",
		ThreadID:             th.ID,
		MissionID:            th.MissionID,
		NodeName:             to.Node,
		Nodes:                input.nodes,
		Tier:                 from.Tier,
		Harness:              to.Harness,
		Model:                to.Model,
		Effort:               to.Effort,
		PermissionMode:       from.PermissionMode,
		CWD:                  to.Dir,
		Prompt:               input.text,
		PersonaName:          persona.Name,
		AssetIDs:             input.assets,
		Labels:               input.labels,
		modelPrompt:          input.modelPrompt,
		by:                   input.by,
		controlNotice:        input.controlNotice,
		onlyTool:             input.onlyTool,
		ownerBinding:         input.ownerBinding,
		saidAt:               input.saidAt,
		placed:               input.placed,
		executorSwitchReason: to.Why,
		switchedFrom:         from.ID,
	}
	if brokeOff && input.missionItemID != "" {
		req.Channel, req.ExternalChatID = "mission", "mission-"+string(th.MissionID)
		req.missionItemID, req.ownerEntry, req.coordinator = input.missionItemID, input.ownerEntry, input.coordinator
	}
	if to.Copy != nil {
		req.WriteIntent, req.copyInfo = true, to.Copy
	}
	if brokeOff || to.Copy != nil {
		req.taken, req.Recognition = &input, input.recognition
		if !slices.Equal(from.ScopeRoots, []string{from.CWD}) { // what Send adds by itself; given explicitly it means a narrower task
			req.ScopeRoots = from.ScopeRoots
		}
	}
	res, err := h.Send(ctx, req)
	if err != nil {
		return err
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
	return nil
}

// DetachSession leaves a conversation to a terminal. A turn that runs is stopped,
// and what is said about it tells the owner when the terminal can begin. If its
// device cannot stop it, the conversation stays with Alex. It is his own session
// also where somebody else was answered in another one since.
func (h *Hub) DetachSession(ctx context.Context, sessionID domain.SessionID, reason string) (domain.Session, error) {
	ctx = context.WithoutCancel(ctx) // a page that closes right after the button
	his, err := h.store.AsideFrom(ctx, sessionID)
	if err != nil {
		return domain.Session{}, err
	}
	sess, err := h.store.GetSession(ctx, cmp.Or(his, sessionID))
	if err != nil {
		return domain.Session{}, err
	}
	last, err := h.store.GetLatestSessionByThread(ctx, sess.ThreadID)
	if err == nil {
		his, err = h.store.AsideFrom(ctx, last.ID)
	}
	if err == nil && his == sess.ID {
		err = h.store.TakeUp(ctx, his)
	}
	if err != nil {
		return domain.Session{}, err
	}
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return domain.Session{}, err
	}
	turns, err := h.store.TakeOver(ctx, sess)
	if errors.Is(err, sql.ErrNoRows) {
		return h.store.GetSession(ctx, sess.ID)
	}
	if err != nil {
		return domain.Session{}, err
	}
	_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotReleased, "detached_external")
	runs := false
	for _, d := range turns {
		if d.State != "sent" {
			continue
		}
		if runs, err = stopTurn(ctx, h, d, "taken over"); err != nil {
			return sess, cmp.Or(endTakeover(ctx, h, sess, sess.Status, th.SlotState, th.Status), say.Errorf("%w。没有转到终端，等这一轮结束再试", err))
		}
	}
	for _, d := range turns {
		_ = h.store.MarkTold(ctx, d.Item.InputID, say.T("已转交终端"))
	}
	for _, turn := range h.slots.withdraw(sess.NodeID, sess.ID) {
		notBegun(ctx, h, turn, store.ErrTakenOver)
	}
	if !runs { // else its end does all this
		leaveSession(ctx, h, sess)
		if err = keepDraft(ctx, h, th, sess, true, ""); err != nil {
			return domain.Session{}, err
		}
		h.releaseWorkdir(sess.ID)
		for _, next := range h.slots.Complete(sess.NodeID, sess.ID) {
			h.dispatchPromoted(ctx, next)
		}
		_, _ = h.store.AppendMessage(ctx, domain.Message{
			ChatID:     th.ChatID,
			ThreadID:   th.ID,
			SessionID:  sess.ID,
			SenderType: "system",
			SenderID:   "hub",
			Direction:  "outbound",
			Content:    say.T("这条对话转到终端里继续了，Alex 不再往里写。"),
		})
	}
	retireApprovals(ctx, h, sess.ID, domain.SessionDetachedExternal)
	goOn(ctx, h, th.ID, "")
	sess.Status = domain.SessionDetachedExternal
	h.bus.Publish("session.detached", map[string]any{
		"session_id": sess.ID,
		"thread_id":  th.ID,
		"reason":     strings.TrimSpace(reason),
	})
	return sess, nil
}

func (h *Hub) dispatchPromoted(ctx context.Context, next QueuedTurn) {
	if next.Approval != nil {
		resumeTurn(ctx, h, next)
		return
	}
	if !recheckTier(ctx, h, next) {
		h.sendPromoted(ctx, next)
	}
}

func (h *Hub) sendPromoted(ctx context.Context, next QueuedTurn) {
	_ = h.store.UpdateThreadState(ctx, next.SessionID, domain.SlotActive, "running")
	_ = h.store.UpdateSessionStatus(ctx, next.SessionID, domain.SessionRunning, "", "", "")
	if err := h.sendQueued(ctx, next.NodeID, next.Dispatch); err != nil {
		notBegun(ctx, h, next, err)
	}
}

// notBegun is for a turn that waited for its place and does not get to a device.
func notBegun(ctx context.Context, h *Hub, turn QueuedTurn, why error) {
	if errors.Is(why, store.ErrTakenOver) {
		why = setAside(ctx, h, turn.ThreadID, turn.Dispatch.CommandID, nil)
	}
	if !errors.Is(why, store.ErrStopped) {
		closeFeishuTurn(ctx, h, turn.ThreadID, turn.SessionID, turn.Dispatch.CommandID, say.T("没发出去：%s", failureReason(ctx, h, why)))
	}
	closeUnsent(ctx, h, turn, why)
}

// closeUnsent releases what a turn held after its dispatch did not go out.
func closeUnsent(ctx context.Context, h *Hub, turn QueuedTurn, cause error) {
	if handled, err := failNotification(ctx, h, turn.SessionID, turn.Dispatch.CommandID); handled {
		if err != nil {
			deviceLog.Printf("notification: %v", err)
		}
		goOn(ctx, h, turn.ThreadID, "")
		return
	}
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
