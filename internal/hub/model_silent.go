package hub

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// An executor that cannot reach its model asks again for hours and never reports a
// failure, so nobody would take the turn over. After this long without an answer
// another one does, if there is one. If there is none it goes on asking, since the
// connection may come back and the work done so far is still there. The owner is told
// so once, and what he can do.
const unansweredMost = 90 * time.Second

// waitsForModel is a turn whose model does not answer.
type waitsForModel struct {
	text  string // what the owner reads meanwhile
	times string
	since time.Time // the first time it was asked again. Starts anew when its device comes back
	told  bool      // that nobody else goes on
}

// leaveUnanswered hands on the turns that have waited long enough.
func leaveUnanswered(ctx context.Context, h *Hub) {
	now := h.now()
	due := map[domain.SessionID]waitsForModel{}
	h.mu.Lock()
	for id, w := range h.askedAgain {
		if now.Sub(w.since) >= unansweredMost {
			due[id] = w
		}
	}
	h.mu.Unlock()
	for id, w := range due {
		if err := leaveModel(ctx, h, id, w); err != nil {
			deviceLog.Printf("hand on %s, whose model does not answer: %v", id, err)
		}
	}
}

func leaveModel(ctx context.Context, h *Hub, id domain.SessionID, w waitsForModel) error {
	sess, err := h.store.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if sess.Status != domain.SessionRunning {
		return nil
	}
	anew := func() {
		now := h.now()
		h.mu.Lock()
		defer h.mu.Unlock()
		if still, ok := h.askedAgain[id]; ok {
			still.since = now
			h.askedAgain[id] = still
		}
	}
	if !h.nodes.IsOnline(sess.NodeID) { // it may only have been asleep
		anew()
		return nil
	}
	h.mu.Lock()
	input := h.turnPrompt[id]
	h.mu.Unlock()
	ok, why, err := canLeave(ctx, h, sess, input)
	if err != nil {
		return err
	}
	if !ok {
		return stillAsking(ctx, h, sess, input, w, why)
	}
	mark := func(report string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if turn, ok := h.turnPrompt[id]; ok {
			turn.unanswered = report
			h.turnPrompt[id] = turn
		}
	}
	// The mark comes first: the end of the turn may be here before the reply.
	mark(say.T("重试了 %s 次，模型一直没有回应", w.times))
	anew() // if this gets lost it is sent again, but not right away
	_, err = h.nodes.callRPC(ctx, sess.NodeID, protocol.MethodInterruptTurn, protocol.InterruptTurnParams{
		CommandID: domain.NewID("cmd"), SessionID: id, Reason: "model unreachable",
	}, stopReply)
	// Without a reply it may still have stopped. Only a refusal says that it has not.
	var refused *protocol.WireError
	if errors.As(err, &refused) {
		mark("")
	}
	return err
}

// stillAsking tells the owner once why nobody else goes on.
func stillAsking(ctx context.Context, h *Hub, sess domain.Session, input turnInput, w waitsForModel, why string) error {
	if why == "" || w.told || !h.verifiedOwner(ctx, input.ownerBinding) {
		return nil
	}
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	still, waits := h.askedAgain[sess.ID]
	if waits {
		still.told = true
		h.askedAgain[sess.ID] = still
	}
	h.mu.Unlock()
	if !waits {
		return nil // it has just been heard
	}
	aside(ctx, h, th, sess, say.T("%s（%s）重试了 %s 次，一直连不上模型，还在继续重连。%s。",
		feishu.FriendlyHarnessName(string(sess.Harness)), nameOfDevice(ctx, h, sess.NodeID), w.times, why))
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	return nil
}

// canLeave tells whether somebody goes on with a turn if it is broken off now, and
// if not, why, as far as that is for the owner to know.
func canLeave(ctx context.Context, h *Hub, sess domain.Session, input turnInput) (ok bool, why string, err error) {
	if input.onlyTool == protocol.HistoryTool {
		return true, "", nil // whoever began it asks the next one, or says that there is none, see lookAt
	}
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil || input.onlyTool != "" {
		return false, "", err
	}
	last, _, err := h.store.LastTurn(ctx, th.ID)
	if err != nil || last.Item.SessionID != sess.ID || !mayHandOn(ctx, h, th, sess, input, last.Item.ID) {
		return false, "", err
	}
	if input.missionItemID != "" && !mayRelayMission(ctx, h, th, sess, input.missionItemID, input) {
		return false, "", nil
	}
	// Breaking off half a step would leave nobody knowing whether it was done.
	if open, err := h.store.OpenToolRuns(ctx, sess.ID); err != nil || len(open) > 0 {
		return false, "", err
	}
	nobody := say.T("现在没有别的执行器能接手。可以检查那台设备的网络，或者停下来换一台设备")
	if sess.Tier == "" {
		if other := couldTakeOver(ctx, h, th, sess, input); other != "" {
			return false, say.T("这条对话指定了它，所以没有自动换。%s 现在能接着做，停下来换成它，再说「继续」", other), nil
		}
		return false, nobody, nil
	}
	_, _, _, why, err = successor(ctx, h, th, asNarrowed(ctx, h, sess, input), input)
	switch {
	case err != nil: // that is how it says that nobody fits
		return false, nobody, nil
	case why != "":
		return false, say.T("没有自动换执行器：%s", why), nil
	}
	return true, "", nil
}

// couldTakeOver names who would go on with a turn if the owner had not named its executor
// himself. That choice is his, so nobody takes over without being asked.
func couldTakeOver(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, input turnInput) string {
	if held, _ := h.store.GetSystemState(ctx, historyThread(th.ID)); held != "" {
		return "" // not everyone can be held to reading the history, see readersLimit
	}
	sess.Tier = "default"
	_, other, _, why, err := successor(ctx, h, th, asNarrowed(ctx, h, sess, input), input)
	if err != nil || why != "" {
		return ""
	}
	return feishu.FriendlyHarnessName(string(other.Harness))
}

// endedUnanswered turns the end of a turn that Alex itself broke off into the failure
// that it was. The device only knows that it was told to stop. If the owner stopped it
// as well, that counts.
func endedUnanswered(ctx context.Context, h *Hub, ev protocol.NodeEventParams, sess domain.Session, command string) protocol.NodeEventParams {
	h.mu.Lock()
	report := h.turnPrompt[sess.ID].unanswered
	h.mu.Unlock()
	if report == "" || ev.EventType != protocol.EventSessionError {
		return ev
	}
	if his, _, err := h.store.StopState(ctx, sess.ID, command); err != nil || his {
		return ev
	}
	p := map[string]any{}
	if json.Unmarshal(ev.Payload, &p) != nil {
		return ev
	}
	delete(p, "stopped")
	p["error_class"], p["message"] = domain.ErrUnreachable, report
	ev.Payload, _ = json.Marshal(p)
	return ev
}

// whoElse tells the owner who could go on after a failure where he named the executor.
func whoElse(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, input turnInput, command string) string {
	if input.onlyTool != "" || input.missionItemID != "" || !h.verifiedOwner(ctx, input.ownerBinding) || !mayHandOn(ctx, h, th, sess, input, command) {
		return ""
	}
	other := couldTakeOver(ctx, h, th, sess, input)
	if other == "" {
		return ""
	}
	return aside(ctx, h, th, sess, say.T("没有自动换执行器：这条对话指定了 %s。%s 现在能接着做，换成它再说「继续」。",
		feishu.FriendlyHarnessName(string(sess.Harness)), other))
}
