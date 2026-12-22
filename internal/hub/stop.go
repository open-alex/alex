package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// A Feishu button must be answered within three seconds.
const stopReply = 2 * time.Second

// InterruptThread stops whatever the conversation has queued or running, on
// the device that runs it, and returns what to tell the owner. Nothing is
// called stopped before its device reports the end.
func (h *Hub) InterruptThread(ctx context.Context, tid domain.ThreadID, reason string) (string, error) {
	// A page that closes right after the button must not stop the stop.
	ctx = context.WithoutCancel(ctx)
	if _, err := h.store.GetThread(ctx, tid); err != nil {
		return "", err
	}
	turns, err := h.store.LiveTurns(ctx, tid)
	if err != nil {
		return "", err
	}
	stopped := false
	for _, d := range turns {
		reached, err := h.stopTurn(ctx, d, reason)
		if err != nil {
			return "", err
		}
		stopped = stopped || reached
	}
	if !stopped {
		return "这条对话现在没有在跑的任务。", nil
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	if note := h.stopNote(ctx, tid); note != "" {
		return note, nil
	}
	return "已停止。", nil
}

// stopTurn reports false when the turn had ended by itself.
func (h *Hub) stopTurn(ctx context.Context, d store.Delivery, reason string) (bool, error) {
	it := d.Item
	unsent, err := h.store.RequestStop(ctx, it.ID, h.now())
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	case unsent:
		return true, h.endStopped(ctx, d, true)
	}
	_, err = h.nodes.callRPC(ctx, it.NodeID, protocol.MethodInterruptTurn, protocol.InterruptTurnParams{
		CommandID: domain.NewID("cmd"), SessionID: it.SessionID, Reason: reason,
	}, stopReply)
	var refused *protocol.WireError
	if errors.As(err, &refused) && refused.Code != protocol.CodeNotRunning {
		if e := h.store.ClearStop(ctx, it.ID); e != nil {
			return false, e
		}
		return false, fmt.Errorf("没停下来：%s", refused.Message)
	}
	// Offline, silent or just ended. The request stays on the turn, and
	// reconcileStops repeats it at the device's next report.
	return true, nil
}

// endStopped closes a turn no device will report on.
func (h *Hub) endStopped(ctx context.Context, d store.Delivery, unsent bool) error {
	p := map[string]any{"command_id": d.Item.ID, "stopped": true, "unsent": unsent}
	if d.Source == "mission" {
		p["mission_item_id"] = d.Item.ID
	}
	raw, _ := json.Marshal(p)
	return h.processNodeEvent(ctx, protocol.NodeEventParams{SessionID: d.Item.SessionID, EventType: protocol.EventSessionError, Payload: raw})
}

// reconcileStops runs on every device report, before anything else decides
// about its turns: what the owner stopped is neither continued nor unknown.
func (h *Hub) reconcileStops(ctx context.Context, node domain.NodeID, active []domain.SessionID) {
	list, err := h.store.OpenDeliveries(ctx)
	if err != nil {
		return
	}
	for _, d := range list {
		it := d.Item
		if it.NodeID != node || it.StopAt == nil || d.State != "sent" {
			continue
		}
		if slices.Contains(active, it.SessionID) {
			_ = h.nodes.SendInterrupt(ctx, node, protocol.InterruptTurnParams{CommandID: domain.NewID("cmd"), SessionID: it.SessionID, Reason: "repeat"})
			continue
		}
		h.mu.Lock()
		_, cut := h.recoveries[it.ID]
		h.mu.Unlock()
		// Without a broken connection its end may be a moment behind this report.
		if cut || h.now().Sub(*it.StopAt) > defaultOrphanGraceAge {
			_ = h.endStopped(ctx, d, false)
		}
	}
}

// stopNote says how a requested stop stands, or nothing if there is none.
func (h *Hub) stopNote(ctx context.Context, tid domain.ThreadID) string {
	turns, err := h.store.LiveTurns(ctx, tid)
	if err != nil {
		return ""
	}
	note := ""
	for _, d := range turns {
		if d.Item.StopAt == nil {
			continue
		}
		if !h.nodes.IsOnline(d.Item.NodeID) {
			name := string(d.Item.NodeID)
			if n, e := h.store.GetNode(ctx, d.Item.NodeID); e == nil && n.Name != "" {
				name = n.Name
			}
			return "设备 " + name + " 不在线，等设备回来再停。"
		}
		note = "正在停止。"
	}
	return note
}

// settleStop reads whether the owner stopped the turn that is ending, and
// whether this ending was handled before.
func (h *Hub) settleStop(ctx context.Context, sess domain.Session, meta turnMeta, payload json.RawMessage) (notice string, settled bool, err error) {
	var p struct {
		Stopped bool `json:"stopped"`
		Unsent  bool `json:"unsent"`
	}
	_ = json.Unmarshal(payload, &p)
	requested, settled, err := h.store.StopState(ctx, sess.ID, commandID(meta.ID, meta.Command))
	switch {
	case p.Unsent:
		notice = "已停止，还没开始做。"
	case p.Stopped || requested:
		notice = "已停止。"
	}
	return notice, settled, err
}

// holdAfterStop keeps the rest of a mission's queue from starting by itself.
// The next sentence in the conversation releases it.
func (h *Hub) holdAfterStop(ctx context.Context, mid domain.MissionID) error {
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if err != nil {
		return err
	}
	waiting := 0
	for _, it := range items {
		if it.Status == "pending" {
			waiting++
		}
	}
	c, err := h.store.Control(ctx, mid)
	if err != nil || waiting == 0 || c.WaitID != "" {
		return err
	}
	m, _, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return err
	}
	c.Revision, c.Phase, c.Asked, c.AskAt = m.CurrentRevisionNo, "review", true, time.Time{}
	c.Detail = fmt.Sprintf("你停止了这一轮，后面还排着 %d 条。在原对话里回一句，就接着做。", waiting)
	if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()}); err == nil {
		h.publishControl(mid)
	}
	return err
}

// hearsMidTurn tells whether an executor takes words while it works. The
// others run one process per turn and read nothing after it has started.
func hearsMidTurn(kind domain.HarnessKind) bool {
	return kind == domain.HarnessCodex || kind == domain.HarnessFake
}

// refusal is a sentence that was not taken in, in words meant for the owner.
type refusal string

func (r refusal) Error() string { return string(r) }

const errCannotHear = refusal("它正在干活，中途听不到补充；等它做完再说，或先点停止")

// afterStop holds the words that follow the stop button until the stopped turn
// is gone. Handed over any earlier they would be lost with it.
func (h *Hub) afterStop(ctx context.Context, tid domain.ThreadID) error {
	var note string
	for range 20 {
		if note = h.stopNote(ctx, tid); note == "" {
			return nil
		}
		if ctx.Value(nodeReadLoopKey{}) != nil {
			break // the end we wait for arrives on this very loop
		}
		time.Sleep(100 * time.Millisecond)
	}
	return refusal("上一轮还没停下，停好后再发。" + note)
}

// takesGoal refuses a new goal for a conversation whose running turn cannot
// hear it. A mission's own turn is fine, its queue keeps the goal.
func (h *Hub) takesGoal(ctx context.Context, tid domain.ThreadID) error {
	if tid == "" {
		return nil
	}
	if err := h.afterStop(ctx, tid); err != nil {
		return err
	}
	sess, err := h.store.GetLatestSessionByThread(ctx, tid)
	if err != nil || sess.Status != domain.SessionRunning || hearsMidTurn(sess.Harness) {
		return nil
	}
	h.mu.Lock()
	_, queues := h.missionInFlight[sess.ID]
	h.mu.Unlock()
	if queues {
		return nil
	}
	return errCannotHear
}

func (h *Hub) steerThread(w http.ResponseWriter, r *http.Request, tid domain.ThreadID) {
	var body struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Prompt == "" {
		http.Error(w, "prompt required", http.StatusBadRequest)
		return
	}
	sess, err := h.store.GetLatestSessionByThread(r.Context(), tid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	err = h.afterStop(r.Context(), tid)
	switch {
	case err != nil:
		http.Error(w, err.Error(), http.StatusConflict)
	case sess.Status != domain.SessionRunning:
		http.Error(w, "这条对话现在没有在跑的任务", http.StatusConflict)
	case !hearsMidTurn(sess.Harness):
		http.Error(w, errCannotHear.Error(), http.StatusConflict)
	default:
		if err = h.nodes.SendSteer(r.Context(), sess.NodeID, protocol.SteerTurnParams{CommandID: domain.NewID("cmd"), SessionID: sess.ID, Prompt: body.Prompt}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "steered"})
	}
}

func (h *Hub) interruptThread(w http.ResponseWriter, r *http.Request, tid domain.ThreadID) {
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	note, err := h.InterruptThread(r.Context(), tid, body.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": note})
}
