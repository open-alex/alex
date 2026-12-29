package hub

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// decisions tracks the owner's answers on their way to a device.
type decisions struct {
	mu sync.Mutex // held while an answer is recorded and sent, or sent again
	// sent maps an answer to the connection it went out on until the device
	// confirms it. A sleeping laptop leaves a socket that accepts writes for
	// minutes, so a successful send alone proves nothing. While it is in here
	// the answer does not go out on that connection again.
	sent sync.Map
}

// toolAsk numbers requests by Alex's own tools apart from a device's: the tool
// has already returned, so no turn waits for the answer.
const toolAsk = "ask"

func isToolAsk(id domain.ApprovalID) bool { return strings.HasPrefix(string(id), toolAsk+"_") }

func (h *Hub) ResolveApproval(ctx context.Context, id domain.ApprovalID, approved bool, resolver, note string) error {
	_, err := h.resolveApprovalWithSource(ctx, id, approved, resolver, "web", note, false)
	return err
}

// The returned text is what to tell the owner when the device is away and the
// answer has to wait for it.
func (h *Hub) resolveApprovalWithSource(ctx context.Context, id domain.ApprovalID, approved bool, resolver, via, note string, skipFeishuPatch bool) (saved string, err error) {
	target, err := h.lookupApproval(ctx, id)
	if err != nil {
		return "", err
	}
	if target.Status == domain.ApprovalExpired {
		return "", whyVoid(target)
	}
	target.Status, target.Resolver, saved = domain.ApprovalDenied, resolver, say.T("已记下，设备回来后跳过")
	line := say.T("已记下，设备回来后跳过「%s」。")
	if approved {
		if presentApproval(target, "", "").truncated() {
			return "", say.Errorf("内容太长，Alex 只留了前面这些，看不全，不能在这里批准。可以拒绝，让它分几次来。")
		}
		target.Status, saved = domain.ApprovalApproved, say.T("已记下，设备回来后执行")
		line = say.T("已记下，设备回来后执行「%s」。")
	}
	// Once recorded the answer must go out, even if the browser has hung up.
	ctx = context.WithoutCancel(ctx)
	refusal := !approved && via != "timeout"
	if refusal && ctx.Value(holding{}) == nil {
		var release func()
		ctx, release = hold(ctx, h, target.ThreadID)
		defer release()
	}
	h.decisions.mu.Lock()
	defer h.decisions.mu.Unlock()
	if errors.Is(stoppedBefore(ctx, h, target.SessionID), store.ErrStopped) {
		return "", store.ErrApprovalStopped
	}
	err = h.store.ResolveApprovalAt(ctx, id, target.Status, resolver, h.now())
	if errors.Is(err, store.ErrApprovalExpired) {
		target.Status = domain.ApprovalExpired
		deliverDecision(ctx, h, target)
		announceRetired(ctx, h, target, say.T("等你批准的「%s」过了有效期，没有执行。要继续就直接说。"), "")
	}
	if err != nil {
		return "", err
	}
	if refusal && ctx.Value(holding{}) == target.ThreadID {
		h.decisions.mu.Unlock() // the executor takes its time, and a stop has to get past it
		takeAlong(ctx, h, target)
		h.decisions.mu.Lock()
		if errors.Is(stoppedBefore(ctx, h, target.SessionID), store.ErrStopped) {
			return "", store.ErrApprovalStopped
		}
	}
	if deliverDecision(ctx, h, target) {
		saved = ""
	} else {
		noteApproval(ctx, h, target, line)
	}
	h.bus.Publish("approval.resolved", map[string]any{"approval_id": id, "approved": approved, "session_id": target.SessionID})
	if h.feishuLive != nil {
		h.feishuLive.OnApprovalResolved(ctx, target, approved, via, resolver, cmp.Or(note, saved), skipFeishuPatch)
	}
	return saved, nil
}

// deliverDecision passes a recorded answer to the executor waiting for it and
// reports false when it has to wait for the device.
func deliverDecision(ctx context.Context, h *Hub, a domain.Approval) bool {
	sess, err := h.store.GetSession(ctx, a.SessionID)
	if err != nil || isToolAsk(a.ID) || sess.Status != domain.SessionWaitingApproval && sess.Status != domain.SessionRunning {
		return true // nothing is blocked on it; built-in tools read the answer from the store
	}
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return false
	}
	turn := QueuedTurn{AgentID: th.AgentID, ThreadID: th.ID, SessionID: sess.ID, NodeID: sess.NodeID, Approval: &a}
	if sess.Status == domain.SessionWaitingApproval && h.nodes.IsOnline(sess.NodeID) {
		// Publish the queued state before making the turn eligible for promotion.
		if moveTurn(ctx, h, turn, domain.SessionWaitingApproval, domain.SlotQueued, "queued") && h.slots.ResumeAfterApproval(turn) {
			return true
		}
	}
	return sendDecision(ctx, h, turn)
}

// resumeTurn runs once a slot is free. The turn may have stopped at several
// steps, and it needs every answer that came in meanwhile to get anywhere.
func resumeTurn(ctx context.Context, h *Hub, turn QueuedTurn) {
	list := owed(ctx, h, turn.SessionID)
	if len(list) == 0 { // stopped while it waited for the slot
		parkDecision(ctx, h, turn)
	}
	for _, a := range list {
		if turn.Approval = &a; !sendDecision(ctx, h, turn) {
			return
		}
	}
}

func sendDecision(ctx context.Context, h *Hub, turn QueuedTurn) bool {
	if h.nodes.IsOnline(turn.NodeID) {
		// Written before the send: a quick executor may finish the turn first.
		goesOn := moveTurn(ctx, h, turn, domain.SessionRunning, domain.SlotActive, "running")
		if sendAnswer(ctx, h, turn.NodeID, *turn.Approval) || !goesOn {
			return true
		}
	}
	parkDecision(ctx, h, turn)
	return false
}

// moveTurn reports false for a turn that has ended since the caller looked, for
// one because its device dropped off and came back with the end. The outcome
// stands. Its end has let go of its slot, and one that the session has now is
// that of the next turn.
func moveTurn(ctx context.Context, h *Hub, turn QueuedTurn, to domain.SessionStatus, slot domain.SlotState, status string) bool {
	ok, err := h.store.MoveTurn(ctx, turn.SessionID, to, slot, status, domain.SessionRunning, domain.SessionWaitingApproval)
	return ok || err != nil
}

func sendAnswer(ctx context.Context, h *Hub, node domain.NodeID, a domain.Approval) bool {
	conn := h.nodes.conn(node)
	if conn == nil {
		return false
	}
	h.decisions.sent.Store(a.ID, conn)
	if h.nodes.SendResolveApproval(ctx, node, protocol.ResolveApprovalParams{
		ApprovalID: a.ID, SessionID: a.SessionID, Resolver: a.Resolver,
		Approved: a.Status == domain.ApprovalApproved && h.now().Before(a.ExpiresAt),
	}) == nil {
		return true
	}
	h.decisions.sent.CompareAndDelete(a.ID, conn)
	return false
}

var notWaiting = say.Later("设备那边已经不在等这一步")

// answerHeard settles an answer once its device has replied to it. A device that
// turned an approval down did not carry the step out, and the owner believes it
// did. It runs on the device's read loop.
func answerHeard(ctx context.Context, h *Hub, conn *nodeConn, id domain.ApprovalID, refused *protocol.WireError) {
	if !h.decisions.sent.CompareAndDelete(id, conn) || h.store.MarkHeard(ctx, id, h.now()) != nil {
		return
	}
	h.bus.Publish("approval.resolved", map[string]any{"approval_id": id}) // the page waits for the device no longer
	if refused == nil {
		return
	}
	a, err := h.lookupApproval(ctx, id)
	if err != nil || a.Status != domain.ApprovalApproved {
		return
	}
	stopped := errors.Is(stoppedBefore(ctx, h, a.SessionID), store.ErrStopped)
	resolver, why := "device", say.T(notWaiting)
	if stopped {
		resolver, why = "stopped", say.T("这一轮已经停止")
	}
	if ok, err := h.store.ExpireApproval(ctx, id, a.Status, resolver, h.now()); err != nil || !ok {
		return
	}
	a.Resolver = resolver
	announceRetired(ctx, h, a, say.T("你批准的「%s」没有执行，%s。要继续就直接说。", "%s", why), say.T("没有执行，%s", why))
	h.bus.Publish("thread.updated", map[string]any{"thread_id": a.ThreadID})
	if !stopped && noticesOn(h.GetFeishuConfig(ctx)) {
		recordNotice(ctx, h, voidPrefix+string(id), "pending", "")
	}
}

// parkDecision puts a session back to waiting because its answer did not reach
// the device. The conversation shows as queued: the owner has nothing left to do.
func parkDecision(ctx context.Context, h *Hub, turn QueuedTurn) {
	if !moveTurn(ctx, h, turn, domain.SessionWaitingApproval, domain.SlotWaitingApproval, "queued") {
		return
	}
	for _, next := range h.slots.ReleaseForApproval(turn.NodeID, turn.SessionID) {
		h.dispatchPromoted(ctx, next)
	}
}

// resendDecisions runs when a device drops off, and with its live sessions
// whenever it reports in.
func resendDecisions(ctx context.Context, h *Hub, node domain.NodeID, active []domain.SessionID) {
	h.decisions.mu.Lock()
	defer h.decisions.mu.Unlock()
	conn := h.nodes.conn(node)
	h.decisions.sent.Range(func(key, sentOn any) bool {
		if c := sentOn.(*nodeConn); c.nodeID != node || c == conn {
			return true
		}
		h.decisions.sent.Delete(key)
		a, err := h.lookupApproval(ctx, key.(domain.ApprovalID))
		if err != nil {
			return true
		}
		sess, err := h.store.GetSession(ctx, a.SessionID)
		if err != nil || sess.Status != domain.SessionRunning {
			return true
		}
		if th, err := h.store.GetThread(ctx, sess.ThreadID); err == nil {
			parkDecision(ctx, h, QueuedTurn{AgentID: th.AgentID, ThreadID: th.ID, SessionID: sess.ID, NodeID: sess.NodeID})
		}
		return true
	})
	if conn == nil {
		return
	}
	for _, a := range owed(ctx, h, "") {
		if _, out := h.decisions.sent.Load(a.ID); out || a.NodeID != node {
			continue
		}
		sess, err := h.store.GetSession(ctx, a.SessionID)
		switch {
		case err != nil:
		case sess.Status == domain.SessionCompleted || sess.Status == domain.SessionDetachedExternal:
			sendAnswer(ctx, h, node, a)
		case slices.Contains(active, sess.ID) && deliverDecision(ctx, h, a):
			h.bus.Publish("thread.updated", map[string]any{"thread_id": sess.ThreadID})
		}
	}
}

// owed lists the answers no device has confirmed, of every session if sid is
// empty. Approvals that outlived their deadline on the way are voided and come
// back as refusals.
func owed(ctx context.Context, h *Hub, sid domain.SessionID) []domain.Approval {
	list, err := h.store.OwedAnswers(ctx, sid)
	if err != nil {
		return nil
	}
	out := list[:0]
	for _, a := range list {
		if a.Status == domain.ApprovalApproved && !h.now().Before(a.ExpiresAt) {
			if ok, err := h.store.ExpireApproval(ctx, a.ID, a.Status, "timeout", h.now()); err != nil || !ok {
				continue
			}
			a.Status, a.Resolver = domain.ApprovalExpired, "timeout"
			announceRetired(ctx, h, a, say.T("你批准的「%s」没等到设备确认就过期了，已作废。要继续就直接说。"), say.T("没等到设备确认就过期了"))
			if noticesOn(h.GetFeishuConfig(ctx)) { // the owner believes it ran
				recordNotice(ctx, h, voidPrefix+string(a.ID), "pending", "")
			}
		}
		out = append(out, a)
	}
	return out
}

// dropProposals withdraws what an older version put up for approval though nothing
// would have happened after it. Nobody makes these any more.
func dropProposals(ctx context.Context, h *Hub) error {
	pending, err := h.store.ListApprovals(ctx, string(domain.ApprovalPending))
	for _, a := range pending {
		if a.Kind == ApprovalKindRSIProposal && err == nil {
			_, err = h.store.ExpireApproval(ctx, a.ID, a.Status, "timeout", h.now())
		}
	}
	return err
}

// Expiry also releases adapters waiting for a decision when no UI is open.
// Requests left behind by a turn that stopped elsewhere are swept here too.
func (h *Hub) expireApprovals(ctx context.Context) {
	pending, err := h.store.ListApprovals(ctx, string(domain.ApprovalPending))
	if err != nil {
		return
	}
	now := h.now()
	for _, a := range pending {
		sess, err := h.store.GetSession(ctx, a.SessionID)
		switch {
		case err == nil && errors.Is(stoppedBefore(ctx, h, sess.ID), store.ErrStopped):
			retireApprovals(ctx, h, sess.ID, domain.SessionInterrupted)
		case !now.Before(a.ExpiresAt):
			_, _ = h.resolveApprovalWithSource(ctx, a.ID, false, "timeout", "timeout", "", false)
		case err == nil:
			retireApprovals(ctx, h, sess.ID, sess.Status)
		}
	}
	h.decisions.mu.Lock()
	defer h.decisions.mu.Unlock()
	owed(ctx, h, "")
}

const (
	voidUnasked = "session_ended" // a request that was still open when its turn ended
	voidWaited  = "only_waited"   // the same, and the turn did nothing but wait for the answer
)

// asksInVain shows that a turn waits for the owner, unless a request is not for
// him to answer any more: he may go on in a terminal, the turn may have been
// stopped before it got here, or it is over and a helper it left behind asks. Then
// it settles the request and reports so. The device hears no, and the conversation
// stays as it is: nothing would ever end it again.
func asksInVain(ctx context.Context, h *Hub, sess domain.Session, a domain.Approval) bool {
	if now, err := h.store.GetSession(ctx, sess.ID); err == nil && now.Status == domain.SessionDetachedExternal {
		retireApprovals(ctx, h, now.ID, now.Status)
		return true
	}
	if errors.Is(stoppedBefore(ctx, h, sess.ID), store.ErrStopped) {
		_, _ = h.store.ExpireApproval(ctx, a.ID, a.Status, "stopped", h.now())
		return true // its device ends the turn without an answer
	}
	open := []domain.SessionStatus{domain.SessionStarting, domain.SessionRunning, domain.SessionWaitingApproval}
	if !h.nodes.confirmsIdle(sess.NodeID, sess.ID) {
		open = append(open, domain.SessionOutcomeUnknown) // Alex gave it up, but the device may be back with it
	}
	waits, err := h.store.MoveTurn(ctx, sess.ID, domain.SessionWaitingApproval, domain.SlotWaitingApproval, "waiting_approval", open...)
	if waits || err != nil {
		return false
	}
	if now, err := h.store.GetSession(ctx, sess.ID); err == nil {
		sess = now // it may have ended just now
	}
	retireApprovals(ctx, h, sess.ID, sess.Status)
	a.Status, a.Resolver = domain.ApprovalExpired, voidUnasked
	sendAnswer(ctx, h, sess.NodeID, a)
	return true
}

// retireApprovals voids what a turn was still asking for when it ended or was
// told to stop. One that finished keeps what Alex's own tools asked: they end
// their turn, and the owner answers afterwards. An approval no device confirmed
// is voided too, except after a finished turn: its device can still say.
func retireApprovals(ctx context.Context, h *Hub, sid domain.SessionID, ended domain.SessionStatus) {
	voidApprovals(ctx, h, sid, ended, voidUnasked)
}

func voidApprovals(ctx context.Context, h *Hub, sid domain.SessionID, ended domain.SessionStatus, resolver string) {
	how, finished, goesOn := say.T("任务已停下"), false, ended == domain.SessionRunning
	switch ended {
	case domain.SessionInterrupted:
		how, resolver = say.T("已叫停"), "stopped"
	case domain.SessionFailed, domain.SessionPausedQuota, domain.SessionOutcomeUnknown:
	case domain.SessionDetachedExternal:
		how = say.T("对话已转到终端")
	case domain.SessionCompleted:
		how, finished = say.T("这一轮已经结束"), true
	case domain.SessionRunning: // it goes on after its device was restarted, and the program asks again
		how = say.T("设备重启过")
	default:
		return
	}
	list, err := h.store.SessionApprovals(ctx, sid)
	if err != nil {
		return
	}
	for _, a := range list {
		text, note, by := say.T("%s，等你批准的「%s」没有执行。要继续就直接说。", how, "%s"), "", resolver
		if goesOn {
			text = say.T("%s，等你批准的「%s」没有执行。接着做时还要用到，会再问你。", how, "%s")
		}
		switch {
		case a.Status == domain.ApprovalPending && (!finished && !goesOn || !isToolAsk(a.ID)):
		case a.Status == domain.ApprovalApproved && !a.Heard && !finished && !isToolAsk(a.ID):
			text, note, by = say.T("%s，设备没有确认收到你的批准，「%s」可能没有执行，请先核对。", how, "%s"), say.T("设备没有确认收到，请先核对"), "unconfirmed"
		default:
			continue
		}
		if ok, err := h.store.ExpireApproval(ctx, a.ID, a.Status, by, h.now()); err == nil && ok {
			a.Status, a.Resolver = domain.ApprovalExpired, by
			if ended == domain.SessionDetachedExternal && !isToolAsk(a.ID) {
				sendAnswer(ctx, h, a.NodeID, a) // resendDecisions repeats it to a device that is away
			}
			announceRetired(ctx, h, a, text, note)
		}
	}
	if ended != domain.SessionDetachedExternal {
		_ = h.store.DropRefusals(ctx, sid, h.now())
	}
}

// announceRetired tells every place that showed the request that it is void.
func announceRetired(ctx context.Context, h *Hub, a domain.Approval, text, note string) {
	a.Status = domain.ApprovalExpired
	noteApproval(ctx, h, a, text)
	h.bus.Publish("approval.resolved", map[string]any{"approval_id": a.ID, "approved": false, "session_id": a.SessionID})
	if h.feishuLive != nil {
		h.feishuLive.OnApprovalResolved(ctx, a, false, "", "", note, false)
	}
}

// noteApproval writes one line about a request into its conversation. The %s in
// text stands for the requested step.
func noteApproval(ctx context.Context, h *Hub, a domain.Approval, text string) {
	th, err := h.store.GetThread(ctx, a.ThreadID)
	if err != nil {
		return
	}
	var id domain.MessageID
	if a.Resolver == "stopped" {
		id = domain.MessageID(stoppedAsking + a.ID)
	}
	_, _ = h.store.AppendMessage(ctx, domain.Message{ID: id, ChatID: th.ChatID, ThreadID: th.ID, SessionID: a.SessionID, SenderType: "system", SenderID: "hub", Direction: "internal",
		Content: fmt.Sprintf(text, stepInWords(a))})
}

// stepInWords names a step that nobody has to decide on any more. A long command
// is not read then, so what its executor says it is for will do.
func stepInWords(a domain.Approval) string {
	p := presentApproval(a, "", "")
	command := strings.Join(strings.Fields(p.Command), " ")
	switch {
	case command == "" || utf8.RuneCountInString(command) <= 60:
		return shorten(approvalStep(a), 80)
	case p.Says != "":
		return say.T("一条命令（%s）", shorten(p.Says, 80))
	}
	return say.T("一条命令：%s", shorten(command, 40))
}

// whyVoid says why nobody can answer a request any more.
func whyVoid(a domain.Approval) error {
	if a.Resolver == "stopped" {
		return store.ErrApprovalStopped
	}
	return store.ErrApprovalExpired
}

func approvalStep(a domain.Approval) string {
	p := presentApproval(a, "", "")
	return strings.Join(strings.Fields(cmp.Or(p.Command, p.Title)), " ")
}

type approvalView struct {
	domain.Approval
	Behind int                `json:",omitempty"` // tasks held up in the same directory
	Shown  *presentedApproval `json:",omitempty"`
}

// approvalViews lists requests for display, for one conversation unless tid is empty.
func approvalViews(h *Hub, list []domain.Approval, tid domain.ThreadID) (out []approvalView) {
	for _, a := range list {
		if tid != "" && a.ThreadID != tid {
			continue
		}
		a.Payload = protocol.MaskApproval(a.Payload)
		v := approvalView{Approval: a}
		if a.Status == domain.ApprovalPending {
			shown := presentApproval(a, "", "")
			v.Behind, v.Shown = h.slots.behind(a.NodeID, a.SessionID), &shown
		}
		out = append(out, v)
	}
	return out
}
