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
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	// A Feishu button must be answered within three seconds.
	stopReply  = 2 * time.Second
	steerReply = 5 * time.Second
	// The device gets the files first, and gives up on them before this is over.
	steerFilesReply = 30 * time.Second
)

// InterruptThread stops whatever the conversation has queued or running, on
// the device that runs it, and returns what to tell the owner. Nothing is
// called stopped before its device reports the end.
func (h *Hub) InterruptThread(ctx context.Context, tid domain.ThreadID, reason string) (string, error) {
	text, rest, err := interrupt(ctx, h, tid, reason)
	return andThen(text, rest), err
}

// onlyTheTurn tells whether a stop makes room for something the owner said, and leaves
// alone whatever else is going on in the conversation.
func onlyTheTurn(reason string) bool { return reason == "narrower" || reason == "now" }

// interrupt keeps apart what is to be said of the turn and what of the work that was
// handed over there, of a check of earlier work and of the reminders that come after it.
func interrupt(ctx context.Context, h *Hub, tid domain.ThreadID, reason string) (text, rest string, err error) {
	// A page that closes right after the button must not stop the stop.
	ctx = context.WithoutCancel(ctx)
	if _, err := h.store.GetThread(ctx, tid); err != nil {
		return "", "", err
	}
	off := ""
	if !onlyTheTurn(reason) {
		if off, err = callOffHandover(ctx, h, tid); err != nil {
			return "", "", err
		}
		if stopped, e := stopParallel(ctx, h, tid, ""); e != nil {
			return "", "", e
		} else if stopped {
			off += say.T("已请求停止分工，不再汇总")
		}
		if stopPursuitIn(ctx, h, tid) {
			off += say.T("目标也暂停了，要接着推就点「继续」，或者说一声。")
		}
		if asked, err := endChoice(ctx, h, tid, store.ChoiceStopped); err != nil {
			return "", "", err
		} else if asked {
			off += say.T("问你的那个问题收起了。")
		}
	}
	type attempt struct {
		id      string
		session domain.SessionID
	}
	stopped, waited, asked := false, false, map[attempt]bool{}
	for {
		turns, err := h.store.LiveTurns(ctx, tid)
		if err != nil {
			return "", "", err
		}
		// Another executor may have taken the turn over since the last look.
		next := slices.IndexFunc(turns, func(d store.Delivery) bool { return !asked[attempt{d.Item.ID, d.Item.SessionID}] })
		if next < 0 && !waited && ctx.Value(holding{}) == nil {
			waited = true
			if asked, err := callOffLimitWait(ctx, h, tid, ""); err != nil || asked != "" && !stopped {
				return say.T(waitCalledOff), off, err
			}
			if again, _ := yetToBegin(ctx, h, tid); len(again) > 0 {
				held, release := hold(ctx, h, tid)
				back := keepBack(held, h, tid)
				if release(); back && !stopped {
					return say.T("已停止，还没开始做。"), off, nil
				}
				continue // it went out in the meantime
			}
		}
		if next < 0 && !stopped {
			if left, err := endLeftover(ctx, h, tid, reason); err != nil || left {
				return say.T("已停止。"), off, err
			}
			note := ""
			if !onlyTheTurn(reason) {
				note, err = stopCheck(ctx, h, tid)
			}
			if off == "" {
				note = cmp.Or(note, say.T("这条对话现在没有在跑的任务。"))
			}
			return note, off, err
		}
		if next < 0 {
			h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
			if _, c, err := beingChecked(ctx, h, tid); err == nil && c.Job != nil {
				rest = say.T("之前的改动还在检查，要停的话再停一次。") + rest
			}
			return cmp.Or(stopStands(ctx, h, turns), say.T("已停止。")), off + rest, nil
		}
		it := turns[next].Item
		asked[attempt{it.ID, it.SessionID}] = true
		reached, err := stopTurn(ctx, h, turns[next], reason)
		if err != nil {
			return "", "", err
		}
		if reached {
			stopped, rest = true, cmp.Or(afterStop(ctx, h, tid, it.SessionID, it.ID), rest)
		}
	}
}

// stopTurn reports false when the turn had ended by itself.
func stopTurn(ctx context.Context, h *Hub, d store.Delivery, reason string) (bool, error) {
	it := d.Item
	h.decisions.mu.Lock() // an answer goes out before the stop or not at all
	unsent, err := h.store.RequestStopIn(ctx, it.ID, it.SessionID, h.now())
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
	ended := domain.SessionInterrupted
	if sess, err := h.store.GetSession(ctx, it.SessionID); err == nil && sess.Status == domain.SessionDetachedExternal {
		ended = sess.Status
	}
	retireApprovals(ctx, h, it.SessionID, ended)
	return true, nil
}

// stopOnItsWay stops a turn that has just gone out if he stopped it before its device had
// it. The turn counted as sent by then, so the device was asked, and knew of none. Without
// this it would work on until the device reports the next time.
func stopOnItsWay(ctx context.Context, h *Hub, node domain.NodeID, p protocol.DispatchCommandParams, id string) {
	ctx = context.WithoutCancel(ctx)
	turns, _ := h.store.LiveTurns(ctx, p.ThreadID)
	if slices.ContainsFunc(turns, func(d store.Delivery) bool { return d.Item.ID == id && d.Item.StopAt != nil }) {
		_ = h.nodes.SendInterrupt(ctx, node, protocol.InterruptTurnParams{CommandID: domain.NewID("cmd"), SessionID: p.SessionID, Reason: "repeat"})
	}
}

// endLeftover ends a turn that shows as running although Alex has closed its
// books on it, and reports whether there was one. Its device may be back with it
// after Alex gave it up. Otherwise nothing but this ends it.
func endLeftover(ctx context.Context, h *Hub, tid domain.ThreadID, reason string) (bool, error) {
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || last.Status != domain.SessionRunning && last.Status != domain.SessionWaitingApproval {
		return false, err
	}
	if !h.nodes.confirmsIdle(last.NodeID, last.ID) {
		if _, err = h.nodes.callRPC(ctx, last.NodeID, protocol.MethodInterruptTurn, protocol.InterruptTurnParams{
			CommandID: domain.NewID("cmd"), SessionID: last.ID, Reason: reason,
		}, stopReply); err == nil {
			return true, nil // it reports the end
		}
	}
	return true, endStopped(ctx, h, store.Delivery{Item: store.MissionMailboxItem{SessionID: last.ID}}, false)
}

// endStopped closes a turn no device will report on.
func endStopped(ctx context.Context, h *Hub, d store.Delivery, unsent bool) error {
	return endHere(ctx, h, d, map[string]any{"stopped": true, "unsent": unsent})
}

// endHere is an ending the Hub knows of by itself.
func endHere(ctx context.Context, h *Hub, d store.Delivery, p map[string]any) error {
	p["command_id"] = d.Item.ID
	if d.Source == "mission" {
		p["mission_item_id"] = cmp.Or(d.Item.QuotaCommand, d.Item.ID)
		p["command_id"] = p["mission_item_id"]
	}
	if p["unsent"] == true {
		_ = h.store.UncountTriggerRun(ctx, d.Item.ID, d.Item.InputID)
	}
	raw, _ := json.Marshal(p)
	return h.processNodeEvent(ctx, protocol.NodeEventParams{SessionID: d.Item.SessionID, EventType: protocol.EventSessionError, Payload: raw})
}

// reconcileStops runs on every device report, before anything else decides
// about its turns: what the owner stopped is neither continued nor unknown, and
// what another device does by now is not done twice.
func reconcileStops(ctx context.Context, h *Hub, node domain.NodeID, active []domain.SessionID) {
	stop := func(id domain.SessionID) {
		_ = h.nodes.SendInterrupt(ctx, node, protocol.InterruptTurnParams{CommandID: domain.NewID("cmd"), SessionID: id, Reason: "repeat"})
	}
	for _, id := range active {
		if _, err := h.store.LeftTurn(ctx, id); err == nil {
			stop(id)
		}
	}
	left, _ := h.store.LeftTurns(ctx, node)
	for _, it := range left {
		if !slices.Contains(active, it.SessionID) {
			_ = closeLeft(ctx, h, it)
		}
	}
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
			stop(it.SessionID)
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
func leavesBehind(ctx context.Context, h *Hub, last domain.Session, turns []store.Delivery, req SendRequest) bool {
	name := req.NodeName
	if name == "" || strings.EqualFold(name, "auto") || atRest(h, last) || h.nodes.IsOnline(last.NodeID) {
		return false
	}
	return deviceCalled(ctx, h, name) != last.NodeID && mayStop(ctx, h, req, last.ThreadID, turns)
}

// deviceCalled finds a device by its name or its ID.
func deviceCalled(ctx context.Context, h *Hub, name string) domain.NodeID {
	if n, err := h.store.GetNodeByName(ctx, name); err == nil {
		return n.ID
	}
	return domain.NodeID(name)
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
	again, e := goesOnByItself(ctx, h, req.ThreadID)
	if err = cmp.Or(err, e); err != nil {
		return res, true, err
	}
	running = append(running, again...)
	var threads []domain.ThreadID
	for _, d := range running {
		if !slices.Contains(threads, d.Item.ThreadID) {
			threads = append(threads, d.Item.ThreadID)
		}
	}
	if at, _, _ := goingOn(ctx, h); req.ThreadID == "" || req.ThreadID == at {
		threads = inHand(ctx, h, threads)
	}
	var others []domain.ThreadID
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
			others = slices.DeleteFunc(slices.Clone(threads), func(id domain.ThreadID) bool { return slices.Contains(local, id) })
			threads = local
		}
	}
	if len(threads) == 1 {
		res, err = stopNamed(ctx, h, req, threads[0], others)
		return res, true, err
	}
	answer := say.T("现在没有在跑的任务。")
	if req.ThreadID != "" {
		if ownWords(ctx, h, req) {
			note, err := stopCheck(ctx, h, req.ThreadID)
			if err != nil {
				return res, true, err
			}
			answer = cmp.Or(note, answer)
		}
		res, err = h.receipt(ctx, req, "", answer)
		res.RouteAction = "status_reply"
		return res, true, err
	}
	if len(threads) > 1 {
		if answer, err = askWhichToStop(ctx, h, threads); err != nil {
			return res, true, err
		}
	}
	res, err = answerAside(ctx, h, req, answer)
	return res, true, err
}

// answerAside keeps what the owner said about no conversation of its own, and
// what Alex answered, with his questions about how things stand.
func answerAside(ctx context.Context, h *Hub, req SendRequest, answer string) (res SendResult, err error) {
	if req.ThreadID, err = progressThread(ctx, h, req, h.verifiedOwner(ctx, req.ownerBinding)); err == nil {
		res, err = h.receipt(ctx, req, "", answer)
	}
	res.RouteAction, res.StatusText = "status_reply", answer
	return res, err
}

// saidToStop marks the number of a sentence that has stopped something. Its
// sender may not have heard so and send it again.
const saidToStop = "stop:"

// stopSoon is how long a receipt waits to say that it has stopped. Nothing
// changes the receipt afterwards, and most programs end within two seconds.
var stopSoon = 3 * time.Second

// stopsSoon tells whether what was told to stop did so in that time.
func stopsSoon(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	for until := time.Now().Add(stopSoon); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		turns, err := h.store.LiveTurns(ctx, tid)
		if err != nil || ctx.Err() != nil || slices.ContainsFunc(turns, func(d store.Delivery) bool { return !h.nodes.IsOnline(d.Item.NodeID) }) {
			return false
		}
		if len(turns) == 0 {
			return true
		}
	}
	return false
}

// leftAlone says what else goes on. What waits for the owner does not run.
func leftAlone(ctx context.Context, h *Hub, others []domain.ThreadID) string {
	waits := 0
	for _, id := range others {
		if th, err := h.store.GetThread(ctx, id); err == nil && th.Status == "waiting_approval" {
			waits++
		}
	}
	switch runs := len(others) - waits; {
	case runs > 0 && waits > 0:
		return say.T("另外还有 %d 件在跑、%d 件在等你批准，没有动。", runs, waits)
	case runs > 0:
		return say.T("另外还有 %d 件在跑，没有动。", runs)
	case waits > 0:
		return say.T("另外还有 %d 件在等你批准，没有动。", waits)
	}
	return ""
}

// stopNamed keeps the command in the conversation it stops.
func stopNamed(ctx context.Context, h *Hub, req SendRequest, tid domain.ThreadID, others []domain.ThreadID) (SendResult, error) {
	res, words, err := stopOne(ctx, h, req, tid, others)
	if err == nil {
		res.StatusText += schedulesStand(ctx, h, tid)
		err = h.store.MarkTold(ctx, words, res.StatusText)
	}
	return res, err
}

func stopOne(ctx context.Context, h *Hub, req SendRequest, tid domain.ThreadID, others []domain.ThreadID) (SendResult, domain.MessageID, error) {
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return SendResult{}, "", err
	}
	name := nameOfWork(ctx, h, th)
	said, err := h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: tid, SenderType: "user", SenderID: req.Channel, Direction: "inbound", Content: req.Prompt, ExternalMsgID: req.ExternalMsgID})
	if err != nil {
		return SendResult{}, "", err
	}
	noteSpeaker(ctx, h, req, said.ID)
	res := SendResult{ChatID: th.ChatID, ThreadID: tid, RouteAction: "stopped"}
	if req.feishuRoute != nil {
		h.feishuLive.stopSaid(tid)
	}
	text, rest, err := interrupt(ctx, h, tid, "said")
	if err != nil {
		return res, said.ID, err
	}
	if req.ExternalMsgID != "" {
		if err = h.store.SetSystemState(ctx, saidToStop+req.ExternalMsgID, "1"); err != nil {
			return res, said.ID, err
		}
	}
	// The page of the conversation shows by itself how it stands. The end may have
	// come since the answer was put together.
	if (req.ThreadID == "" || req.feishuRoute != nil) && text != "" && text != say.T("这条对话现在没有在跑的任务。") && stopsSoon(ctx, h, tid) {
		text = say.T("已停止。")
	}
	res.StatusText = andThen(text, rest)
	if req.ThreadID == "" {
		res.StatusText = say.T("停的是「%s」。%s", name, res.StatusText)
	}
	alone := leftAlone(ctx, h, others)
	res.StatusText += alone
	if req.feishuRoute != nil && req.ThreadID == "" {
		req.feishuRoute.Stops = append(req.feishuRoute.Stops, feishu.Stop{Thread: tid, Name: name, Rest: rest, Alone: alone, Idle: text == ""})
	}
	return res, said.ID, nil
}

func askWhichToStop(ctx context.Context, h *Hub, threads []domain.ThreadID) (string, error) {
	var text strings.Builder
	text.WriteString(say.T("有 %d 件在跑，不知道要停哪一件，都没有停。点开要停的那件，再点停止：\n", len(threads)))
	for _, id := range threads {
		th, err := h.store.GetThread(ctx, id)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&text, "\n- [%s](%s/c/%s)", nameOfWork(ctx, h, th), webBase(h), id)
	}
	return text.String(), nil
}

// settleStop reads whether the owner stopped the turn that is ending, what to
// say about it, and whether this ending was handled before. A turn that was
// done by then is a finished one, which needs no words.
func settleStop(ctx context.Context, h *Hub, sess domain.Session, meta turnMeta, ev protocol.NodeEventParams) (notice string, stopped, settled bool, err error) {
	var p struct {
		Stopped bool `json:"stopped"`
		Unsent  bool `json:"unsent"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	requested, settled, err := h.store.StopState(ctx, sess.ID, commandID(meta.ID, meta.Command))
	if err != nil || settled || !p.Stopped && !requested {
		return "", false, settled, err
	}
	done := ev.EventType == protocol.EventSessionCompleted
	if notice = stoppedToNarrow(ctx, h, sess.ThreadID, commandID(meta.ID, meta.Command), ev); notice == "" {
		notice = howItStopped(ctx, h, sess, ev)
	}
	if last, err := h.store.GetLatestSessionByThread(ctx, sess.ThreadID); err != nil || last.ID == sess.ID {
		if last.Status == domain.SessionDetachedExternal && !p.Unsent {
			notice = terminalMayBegin(ev)
		}
		return notice, true, false, err
	}
	// The conversation is at something else by now.
	device := nameOfDevice(ctx, h, sess.NodeID)
	if done {
		return say.T("上面这条回答来自之前在 %s 上的那一轮，它已经做完。", device), true, false, nil
	}
	return say.T("之前在 %s 上的那一轮%s", device, notice), true, false, nil
}

// howItStopped is what to say of a stopped turn right under its own work. One that
// was done by then has said enough itself.
func howItStopped(ctx context.Context, h *Hub, sess domain.Session, ev protocol.NodeEventParams) string {
	var p struct {
		turnMeta
		Unsent bool                `json:"unsent"`
		Closed string              `json:"closed_goal"` // see calledOff
		Cut    []protocol.CutShort `json:"cut"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	text := say.T("已停止。") + cutShort(p.Cut)
	switch {
	case p.Closed != "":
		text = say.T("「%s」已经结束，这一轮没有做。", p.Closed)
	case p.Unsent:
		text = say.T("已停止，还没开始做。")
	}
	if ev.EventType == protocol.EventSessionCompleted {
		text = ""
	}
	return andThen(text, afterStop(ctx, h, sess.ThreadID, sess.ID, commandID(p.ID, p.Command)))
}

// stoppedAsking begins the number of a line that says a turn was stopped and
// what it was still asking for.
const stoppedAsking = "msg_stopped_"

// saysStopped reports whether the conversation ends with that line. "Stopped"
// once more tells nothing new.
func saysStopped(ctx context.Context, h *Hub, tid domain.ThreadID, notice string) bool {
	var last string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT id FROM messages WHERE thread_id=? ORDER BY rowid DESC LIMIT 1`, tid).Scan(&last)
	return err == nil && strings.HasPrefix(last, stoppedAsking) && notice == say.T("已停止。")
}

// stepEnded is how a step came to its end. One the owner cut off has not failed.
func stepEnded(ctx context.Context, h *Hub, sid domain.SessionID, status string) string {
	if status == "error" && errors.Is(stoppedBefore(ctx, h, sid), store.ErrStopped) {
		return "interrupted"
	}
	return cmp.Or(status, "ok")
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
	notice := howItStopped(ctx, h, sess, ev)
	_ = h.store.UpdateSessionStatus(ctx, sess.ID, domain.SessionInterrupted, "", "", "")
	_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotReleased, "interrupted")
	if last, err := h.store.GetLatestSessionByThread(ctx, th.ID); err != nil || last.ID != sess.ID {
		return notice, err // the one that was to take over has said so
	}
	_, err = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: notice})
	return notice, err
}

// holdAfterStop keeps the rest of a mission's queue from starting by itself.
// The next sentence in the conversation releases it. Whether what somebody else
// asked was stopped makes no difference to it.
func holdAfterStop(ctx context.Context, h *Hub, mid domain.MissionID, stopped string) error {
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if err != nil {
		return err
	}
	waiting := 0
	for _, it := range items {
		if it.ID == stopped && it.Others {
			return nil
		}
		if it.Status == "pending" && !it.Others {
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

func interruptThread(h *Hub, w http.ResponseWriter, r *http.Request, tid domain.ThreadID) {
	if r.URL.Query().Has("flow") {
		interruptFlow(h, w, r, tid, r.URL.Query().Get("flow"))
		return
	}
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
