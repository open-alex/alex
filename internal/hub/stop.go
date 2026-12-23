package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

const (
	// A Feishu button must be answered within three seconds.
	stopReply  = 2 * time.Second
	steerReply = 5 * time.Second
)

// InterruptThread stops whatever the conversation has queued or running, on
// the device that runs it, and returns what to tell the owner. Nothing is
// called stopped before its device reports the end.
func (h *Hub) InterruptThread(ctx context.Context, tid domain.ThreadID, reason string) (string, error) {
	// A page that closes right after the button must not stop the stop.
	ctx = context.WithoutCancel(ctx)
	if _, err := h.store.GetThread(ctx, tid); err != nil {
		return "", err
	}
	stopped, asked := false, map[string]bool{}
	for {
		turns, err := h.store.LiveTurns(ctx, tid)
		if err != nil {
			return "", err
		}
		// Another executor may have taken the turn over since the last look.
		next := slices.IndexFunc(turns, func(d store.Delivery) bool { return !asked[d.Item.ID] })
		if next < 0 && !stopped {
			return say.T("这条对话现在没有在跑的任务。"), nil
		}
		if next < 0 {
			h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
			return cmp.Or(stopStands(ctx, h, turns), say.T("已停止。")), nil
		}
		asked[turns[next].Item.ID] = true
		reached, err := stopTurn(ctx, h, turns[next], reason)
		if err != nil {
			return "", err
		}
		stopped = stopped || reached
	}
}

// stopTurn reports false when the turn had ended by itself.
func stopTurn(ctx context.Context, h *Hub, d store.Delivery, reason string) (bool, error) {
	it := d.Item
	h.decisions.mu.Lock() // an answer goes out before the stop or not at all
	unsent, err := h.store.RequestStop(ctx, it.ID, h.now())
	h.decisions.mu.Unlock()
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	case unsent:
		return true, endStopped(ctx, h, d, true)
	}
	_, err = h.nodes.callRPC(ctx, it.NodeID, protocol.MethodInterruptTurn, protocol.InterruptTurnParams{
		CommandID: domain.NewID("cmd"), SessionID: it.SessionID, Reason: reason,
	}, stopReply)
	var refused *protocol.WireError
	if errors.As(err, &refused) && refused.Code != protocol.CodeNotRunning {
		if e := h.store.ClearStop(ctx, it.ID); e != nil {
			return false, e
		}
		return false, say.Errorf("没停下来：%s", refused.Message)
	}
	// Offline, silent or just ended. The request stays on the turn, and
	// reconcileStops repeats it at the device's next report.
	retireApprovals(ctx, h, it.SessionID, domain.SessionInterrupted)
	return true, nil
}

// endStopped closes a turn no device will report on.
func endStopped(ctx context.Context, h *Hub, d store.Delivery, unsent bool) error {
	p := map[string]any{"command_id": d.Item.ID, "stopped": true, "unsent": unsent}
	if d.Source == "mission" {
		p["mission_item_id"] = d.Item.ID
	}
	raw, _ := json.Marshal(p)
	return h.processNodeEvent(ctx, protocol.NodeEventParams{SessionID: d.Item.SessionID, EventType: protocol.EventSessionError, Payload: raw})
}

// reconcileStops runs on every device report, before anything else decides
// about its turns: what the owner stopped is neither continued nor unknown.
func reconcileStops(ctx context.Context, h *Hub, node domain.NodeID, active []domain.SessionID) {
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
			_ = endStopped(ctx, h, d, false)
		}
	}
}

// stopStands says how the latest requested stop stands, or nothing if there is none.
func stopStands(ctx context.Context, h *Hub, turns []store.Delivery) string {
	note := ""
	for _, d := range turns {
		if d.Item.StopAt == nil {
			continue
		}
		note = say.T("正在停止。")
		if away := offline(ctx, h, d.Item.NodeID); away != "" {
			note = say.T("%s，等设备回来再停。", away)
		}
	}
	return note
}

func stopNote(ctx context.Context, h *Hub, tid domain.ThreadID) string {
	turns, _ := currentTurns(ctx, h, tid)
	return stopStands(ctx, h, turns)
}

// currentTurns leaves out what the owner has moved on from. That still gets
// stopped, but it neither holds up the next sentence nor speaks for the
// conversation.
func currentTurns(ctx context.Context, h *Hub, tid domain.ThreadID) ([]store.Delivery, error) {
	turns, err := h.store.LiveTurns(ctx, tid)
	if err != nil || len(turns) == 0 {
		return nil, err
	}
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	return slices.DeleteFunc(turns, func(d store.Delivery) bool { return d.Item.SessionID != last.ID }), err
}

// leavesBehind tells whether a sentence names another device while the one its
// conversation is on is away with a turn. Nobody knows when it comes back, so
// the conversation goes on without it.
func leavesBehind(ctx context.Context, h *Hub, last domain.Session, name string) bool {
	if name == "" || strings.EqualFold(name, "auto") || atRest(h, last) || h.nodes.IsOnline(last.NodeID) {
		return false
	}
	if n, err := h.store.GetNodeByName(ctx, name); err == nil {
		name = string(n.ID)
	}
	return name != string(last.NodeID)
}

// clearTheWay waits until a conversation can take the next sentence, unless that
// one starts a new session anyway. It returns why it does.
func clearTheWay(ctx context.Context, h *Hub, req SendRequest, fresh string) (string, error) {
	if fresh != "" {
		return fresh, nil
	}
	if last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID); err == nil && leavesBehind(ctx, h, last, req.NodeName) {
		return say.T("换了设备"), nil
	}
	return "", afterStop(ctx, h, req.ThreadID)
}

// letGo has a device that is away end its turn once it is back. The
// conversation went on without it, and two of them would do the same work.
func letGo(ctx context.Context, h *Hub, old *domain.Session, now domain.SessionID) {
	if old == nil || old.ID == now || h.nodes.IsOnline(old.NodeID) {
		return
	}
	turns, _ := h.store.LiveTurns(ctx, old.ThreadID)
	for _, d := range turns {
		if d.Item.SessionID == old.ID && d.Item.StopAt == nil {
			_, _ = stopTurn(ctx, h, d, "moved on")
		}
	}
}

// wayOut is for who cannot wait until a device is back.
func wayOut(ctx context.Context, h *Hub, tid domain.ThreadID) string {
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	nodes, e := h.store.ListNodes(ctx)
	if err != nil || e != nil || h.nodes.IsOnline(last.NodeID) || !slices.ContainsFunc(nodes, func(n domain.Node) bool { return h.nodes.IsOnline(n.ID) }) {
		return ""
	}
	return say.T("急用的话，在网页上换一台在线的设备再发。")
}

func offline(ctx context.Context, h *Hub, node domain.NodeID) string {
	if h.nodes.IsOnline(node) {
		return ""
	}
	name := string(node)
	if n, err := h.store.GetNode(ctx, node); err == nil && n.Name != "" {
		name = n.Name
	}
	return say.T("设备 %s 不在线", name)
}

// stopCommand carries out "/stop". In a conversation it means that one.
// Elsewhere it means the one task that is running; if there are more, none is
// stopped and the owner picks. What a sentence means is not for this to guess.
func stopCommand(ctx context.Context, h *Hub, req SendRequest) (res SendResult, handled bool, err error) {
	if !strings.EqualFold(strings.TrimSpace(req.Prompt), "/stop") || len(req.AssetIDs) != 0 {
		return res, false, nil
	}
	running, err := h.store.LiveTurns(ctx, req.ThreadID)
	if err != nil {
		return res, true, err
	}
	var threads []domain.ThreadID
	for _, d := range running {
		if !slices.Contains(threads, d.Item.ThreadID) {
			threads = append(threads, d.Item.ThreadID)
		}
	}
	others := 0
	if route := req.feishuRoute; route != nil {
		here, err := h.store.ListFeishuBotThreads(ctx, route.ChatID, route.ChatType, route.FeishuThreadID, route.OwnerScope, route.BotScope, 20)
		if err != nil {
			return res, true, err
		}
		local := slices.DeleteFunc(slices.Clone(threads), func(id domain.ThreadID) bool {
			return !slices.ContainsFunc(here, func(th domain.Thread) bool { return th.ID == id })
		})
		// In a chat it is about what was started there, if anything was.
		if len(local) == 1 || !h.verifiedOwner(ctx, req.ownerBinding) {
			others = len(threads) - len(local)
			threads = local
		}
	}
	if len(threads) == 1 {
		res, err = stopNamed(ctx, h, req, threads[0], others)
		return res, true, err
	}
	answer := say.T("现在没有在跑的任务。")
	if req.ThreadID != "" {
		res, err = h.receipt(ctx, req, "", answer)
		res.RouteAction = "status_reply"
		return res, true, err
	}
	if len(threads) > 1 {
		if answer, err = askWhichToStop(ctx, h, threads); err != nil {
			return res, true, err
		}
	}
	if req.feishuRoute != nil { // the chat itself keeps both sentences
		return SendResult{RouteAction: "status_reply", StatusText: answer}, true, nil
	}
	if req.ThreadID, err = dailyThread(ctx, h, req, h.verifiedOwner(ctx, req.ownerBinding)); err == nil {
		res, err = h.receipt(ctx, req, "", answer)
	}
	res.RouteAction = "status_reply"
	return res, true, err
}

// stopNamed keeps the command in the conversation it stops.
func stopNamed(ctx context.Context, h *Hub, req SendRequest, tid domain.ThreadID, others int) (SendResult, error) {
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return SendResult{}, err
	}
	if _, err = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: tid, SenderType: "user", SenderID: req.Channel, Direction: "inbound", Content: req.Prompt, ExternalMsgID: req.ExternalMsgID}); err != nil {
		return SendResult{}, err
	}
	res := SendResult{ChatID: th.ChatID, ThreadID: tid, RouteAction: "stopped"}
	res.StatusText, err = h.InterruptThread(ctx, tid, "said")
	if err != nil {
		res.StatusText = ""
		return res, err
	}
	if req.ThreadID == "" {
		res.StatusText = say.T("停的是「%s」。%s", plainLabel(cleanThreadTitle(th.Title), 48), res.StatusText)
	}
	if others > 0 {
		res.StatusText += say.T("另外还有 %d 件在跑，没有动。", others)
	}
	return res, nil
}

func askWhichToStop(ctx context.Context, h *Hub, threads []domain.ThreadID) (string, error) {
	var text strings.Builder
	text.WriteString(say.T("有 %d 件在跑，不知道要停哪一件，都没有停。点开要停的那件，再点停止：\n", len(threads)))
	for _, id := range threads {
		th, err := h.store.GetThread(ctx, id)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&text, "\n- [%s](%s/c/%s)", plainLabel(cleanThreadTitle(th.Title), 48), webBase(h), id)
	}
	return text.String(), nil
}

// settleStop reads whether the owner stopped the turn that is ending, what to
// say about it, and whether this ending was handled before.
func settleStop(ctx context.Context, h *Hub, sess domain.Session, meta turnMeta, ev protocol.NodeEventParams) (notice string, settled bool, err error) {
	var p struct {
		Stopped bool `json:"stopped"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	requested, settled, err := h.store.StopState(ctx, sess.ID, commandID(meta.ID, meta.Command))
	if err != nil || settled || !p.Stopped && !requested {
		return "", settled, err
	}
	notice = howItStopped(ev)
	if last, err := h.store.GetLatestSessionByThread(ctx, sess.ThreadID); err != nil || last.ID == sess.ID {
		return notice, false, err
	}
	// The conversation is at something else by now.
	device := nameOfDevice(ctx, h, sess.NodeID)
	if ev.EventType == protocol.EventSessionCompleted {
		return say.T("上面这条回答来自之前在 %s 上的那一轮，它已经做完。", device), false, nil
	}
	return say.T("之前在 %s 上的那一轮%s", device, notice), false, nil
}

// howItStopped is what to say of a stopped turn right under its own work.
func howItStopped(ev protocol.NodeEventParams) string {
	var p struct {
		Unsent bool `json:"unsent"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	switch {
	case ev.EventType == protocol.EventSessionCompleted:
		return say.T("点停止时这一轮已经做完，结果在上面。")
	case p.Unsent:
		return say.T("已停止，还没开始做。")
	}
	return say.T("已停止。")
}

// stoppedBefore returns store.ErrStopped if the owner stopped a session's turn
// that Alex is about to carry on, itself or with another executor.
func stoppedBefore(ctx context.Context, h *Hub, from domain.SessionID) error {
	if from == "" {
		return nil
	}
	requested, _, err := h.store.StopState(ctx, from, "")
	if err == nil && requested {
		return store.ErrStopped
	}
	return err
}

// stoppedAtLimit ends a turn the owner stopped after it hit its limit and before
// another executor had it. It returns what to say about it.
func stoppedAtLimit(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, ev protocol.NodeEventParams) (string, error) {
	err := stoppedBefore(ctx, h, sess.ID)
	if !errors.Is(err, store.ErrStopped) {
		return "", err
	}
	notice := howItStopped(ev)
	_ = h.store.UpdateSessionStatus(ctx, sess.ID, domain.SessionInterrupted, "", "", "")
	_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotReleased, "interrupted")
	if last, err := h.store.GetLatestSessionByThread(ctx, th.ID); err != nil || last.ID != sess.ID {
		return notice, err // the one that was to take over has said so
	}
	_, err = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: notice})
	return notice, err
}

// holdAfterStop keeps the rest of a mission's queue from starting by itself.
// The next sentence in the conversation releases it.
func holdAfterStop(ctx context.Context, h *Hub, mid domain.MissionID) error {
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
	c.Detail = say.T("你停止了这一轮，后面还排着 %d 条。在原对话里回一句，就接着做。", waiting)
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

func (r refusal) Error() string { return say.T(string(r)) }

var errCannotHear = refusal(say.Later("它正在干活，中途听不到补充；等它做完再说，或先点停止"))

// afterStop holds the words that follow the stop button until the stopped turn
// is gone. Handed over any earlier they would be lost with it.
func afterStop(ctx context.Context, h *Hub, tid domain.ThreadID) error {
	var note string
	for range 20 {
		if note = stopNote(ctx, h, tid); note == "" {
			return afterCut(ctx, h, tid)
		}
		if ctx.Value(nodeReadLoopKey{}) != nil {
			break // the end we wait for arrives on this very loop
		}
		time.Sleep(100 * time.Millisecond)
	}
	return refusal(say.T("上一轮还没停下，停好后再发。%s%s", note, wayOut(ctx, h, tid)))
}

// notTakenIn settles what becomes of a sentence that a running turn did not take
// in. If the turn has ended meanwhile, it starts the next one in the session
// returned. Otherwise the conversation has to say so, for it stands there as if
// it were being worked on.
func notTakenIn(ctx context.Context, h *Hub, sess domain.Session, cause error) (domain.Session, error) {
	var refused *protocol.WireError
	text := say.T("不确定上面这句有没有送到，设备没有回应。看它接下来的回答提没提到，没有就再发一次。")
	switch {
	case errors.As(cause, &refused):
		if over, ok := turnOver(ctx, h, sess.ID); ok {
			return over, nil
		}
		text = say.T("上面这句没有送到，设备没有接。等它停下来再发一次。")
	case errors.Is(cause, errNodeOffline):
		text = say.T("上面这句没有送到，%s。等设备回来再发一次。", offline(ctx, h, sess.NodeID))
	}
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return sess, err
	}
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
	return sess, refusal(text)
}

// turnOver waits for the end of a turn that no longer takes anything in. Its
// delivery is settled last: what starts any earlier would be cleared away with it.
func turnOver(ctx context.Context, h *Hub, sid domain.SessionID) (domain.Session, bool) {
	for range 20 {
		sess, err := h.store.GetSession(ctx, sid)
		open, e := h.store.OpenDeliveries(ctx)
		if err == nil && e == nil && atRest(h, sess) && !slices.ContainsFunc(open, func(d store.Delivery) bool { return d.Item.SessionID == sid }) {
			return sess, true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return domain.Session{}, false
}

func steerThread(h *Hub, w http.ResponseWriter, r *http.Request, tid domain.ThreadID) {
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
	err = afterStop(r.Context(), h, tid)
	switch {
	case err != nil:
		http.Error(w, err.Error(), http.StatusConflict)
	case sess.Status != domain.SessionRunning:
		http.Error(w, say.T("这条对话现在没有在跑的任务"), http.StatusConflict)
	case !hearsMidTurn(sess.Harness):
		http.Error(w, errCannotHear.Error(), http.StatusConflict)
	default:
		err = h.nodes.SendSteer(r.Context(), sess.NodeID, protocol.SteerTurnParams{CommandID: domain.NewID("cmd"), SessionID: sess.ID, Prompt: body.Prompt})
		var refused *protocol.WireError
		if errors.As(err, &refused) {
			http.Error(w, say.T("这句没有送到，这一轮已经不接收补充；直接在对话里发"), http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, say.T("不确定这句有没有送到：%s", err.Error()), http.StatusBadGateway)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "steered"})
	}
}

func interruptThread(h *Hub, w http.ResponseWriter, r *http.Request, tid domain.ThreadID) {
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
