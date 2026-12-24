package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// A conversation does one thing at a time. What is said while a turn is queued,
// running or waiting for an approval is kept first. Then the running turn takes
// it in, if it can, or it becomes the next turn. Nothing is handed over that is
// not kept, so a restart, a refusal or a lost connection does not lose it.

// keptWords is what a request leaves out when it is stored, and the request.
type keptWords struct {
	Request     SendRequest    `json:"request"`
	ModelPrompt string         `json:"model_prompt,omitempty"`
	Feishu      *OutboxPayload `json:"feishu,omitempty"`
	Owner       string         `json:"owner,omitempty"`
	Remote      bool           `json:"remote,omitempty"`
	Coalesce    string         `json:"coalesce,omitempty"`
}

func pack(req SendRequest) string {
	raw, _ := json.Marshal(keptWords{req, req.modelPrompt, req.feishuRoute, req.ownerBinding, req.remoteWebOwner, req.coalesceKey})
	return string(raw)
}

func unpack(f store.Followup) SendRequest {
	var k keptWords
	_ = json.Unmarshal([]byte(f.Request), &k)
	req := k.Request
	req.modelPrompt, req.feishuRoute, req.ownerBinding, req.remoteWebOwner, req.coalesceKey = k.ModelPrompt, k.Feishu, k.Owner, k.Remote, k.Coalesce
	req.followup, req.message = f.ID, f.Message
	return req
}

// alike tells whether two sentences can be one turn: only the words, the files
// and which message they came in differ.
func alike(a, b SendRequest) bool {
	bare := func(r SendRequest) string {
		r.Prompt, r.modelPrompt, r.AssetIDs, r.ExternalMsgID = "", "", nil, ""
		if r.feishuRoute != nil {
			route := *r.feishuRoute
			route.ReplyTo = ""
			r.feishuRoute = &route
		}
		return pack(r)
	}
	return bare(a) == bare(b)
}

type (
	holding   struct{} // context key: whose conversation the caller holds
	answering struct{} // context key: the sentence whose sender waits for the result of this very call
	hearing   struct{} // context key: the sentence, by its own number, that the caller takes in
	heard     string   // key in Hub.lines for a sentence's own number
)

// once makes a sentence that arrives twice at a time wait for itself.
func once(ctx context.Context, h *Hub, number string) (context.Context, func()) {
	key := heard(number)
	if ctx.Value(hearing{}) == key {
		return ctx, func() {}
	}
	for {
		line, _ := h.lines.LoadOrStore(key, &sync.Mutex{})
		line.(*sync.Mutex).Lock()
		if now, _ := h.lines.Load(key); now == line {
			return context.WithValue(ctx, hearing{}, key), func() {
				h.lines.Delete(key)
				line.(*sync.Mutex).Unlock()
			}
		}
		line.(*sync.Mutex).Unlock() // whoever had it is done with it, and it is gone
	}
}

// hold lets one sentence at a time into a conversation. Whatever ends a turn
// under the context it returns leaves going on to the holder.
func hold(ctx context.Context, h *Hub, tid domain.ThreadID) (context.Context, func()) {
	line, _ := h.lines.LoadOrStore(tid, &sync.Mutex{})
	line.(*sync.Mutex).Lock()
	return context.WithValue(ctx, holding{}, tid), line.(*sync.Mutex).Unlock
}

// Send takes a sentence for a conversation, or for a new one.
func (h *Hub) Send(ctx context.Context, req SendRequest) (SendResult, error) {
	if req.switchedFrom != "" { // the ending of that turn goes on with it right here
		return h.startTurn(ctx, req)
	}
	if req.ExternalMsgID != "" {
		var release func()
		ctx, release = once(ctx, h, req.ExternalMsgID)
		defer release()
		if res, done, err := saidBefore(ctx, h, &req); done || err != nil {
			return res, err
		}
	}
	if req.ThreadID == "" {
		return h.startTurn(ctx, req)
	}
	ctx, release := hold(ctx, h, req.ThreadID)
	defer release()
	if err := nameAgain(ctx, h, req); err != nil {
		return SendResult{}, err
	}
	last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && leavesBehind(ctx, h, last, req.NodeName) {
		return h.startTurn(ctx, req)
	}
	turns, busy, e := underWay(ctx, h, req.ThreadID)
	waiting, e2 := h.store.Followups(ctx, req.ThreadID)
	if err = cmp.Or(err, e, e2); err != nil {
		return SendResult{}, err
	}
	waiting = slices.DeleteFunc(waiting, func(f store.Followup) bool { return f.Status == store.FollowupUnsent })
	switch {
	case !busy && len(waiting) == 0:
		if req.modelPrompt, err = withUnheard(ctx, h, req); err != nil {
			return SendResult{}, err
		}
		return h.startTurn(ctx, req)
	case req.missionItemID != "":
		return SendResult{}, say.Errorf("关联对话仍在执行")
	}
	return keepWords(ctx, h, req, last, turns, busy, waiting)
}

// underWay lists what a sentence has to wait for. A turn that is just ending
// is not on the list any more, but busy all the same.
func underWay(ctx context.Context, h *Hub, tid domain.ThreadID) (turns []store.Delivery, busy bool, err error) {
	turns, err = currentTurns(ctx, h, tid)
	h.mu.Lock()
	defer h.mu.Unlock()
	return turns, len(turns) > 0 || h.ending[tid] > 0, err
}

// isEnding tells whether the end of a turn is being recorded right now.
func isEnding(h *Hub, tid domain.ThreadID) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ending[tid] > 0
}

// AtRest tells whether nothing is under way in a conversation. Its status says
// so a moment before the last turn is wound up, and what is said in between waits.
func (h *Hub) AtRest(ctx context.Context, tid domain.ThreadID) bool {
	_, busy, err := underWay(ctx, h, tid)
	return err == nil && !busy
}

// keepWords stores a sentence and does with it what can be done now. waiting is
// what was said before it and has not gone out either.
func keepWords(ctx context.Context, h *Hub, req SendRequest, last domain.Session, turns []store.Delivery, busy bool, waiting []store.Followup) (SendResult, error) {
	if _, _, err := attachments(ctx, h, req.AssetIDs); err != nil {
		return SendResult{}, err
	}
	th, err := h.store.GetThread(ctx, req.ThreadID)
	if err != nil {
		return SendResult{}, err
	}
	req.modelPrompt = cmp.Or(req.modelPrompt, req.Prompt)
	req.PermissionMode = cmp.Or(req.PermissionMode, asLeft(ctx, h, last))
	res := SendResult{ChatID: th.ChatID, ThreadID: th.ID, Held: true}
	if req.Channel == "trigger" && slices.ContainsFunc(waiting, func(f store.Followup) bool { return alike(unpack(f), req) && f.Text == req.Prompt }) {
		return res, nil // a schedule that comes round faster than its work gets done
	}
	f := store.Followup{ID: domain.NewID("flw"), ThreadID: th.ID, Key: req.ExternalMsgID, Text: req.Prompt, Status: store.FollowupHeld,
		At: h.now(), Message: domain.MessageID(domain.NewID("msg")), Request: pack(asBefore(ctx, h, req, last))}
	var cur store.MissionMailboxItem
	if len(turns) > 0 {
		cur = turns[len(turns)-1].Item
		f.Narrower = cur.StopAt == nil && h.verifiedOwner(ctx, req.ownerBinding) && narrower(req.PermissionMode, last.PermissionMode)
		if f.Narrower || cur.StopAt != nil || cutOff(h, cur) {
			f.Past = cur.ID // said knowing that this turn is as good as over
		}
	} else if over, _, _ := h.store.LastTurn(ctx, th.ID); !busy || over.Item.StopAt != nil { // the end of a stopped one may still be being recorded
		f.Past = over.Item.ID
	}
	if err = h.store.AddFollowup(ctx, f); err != nil {
		return SendResult{}, err
	}
	// It is kept, so nobody has to wait for the rest.
	ctx = context.WithValue(context.WithoutCancel(ctx), answering{}, f.ID)
	defer h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	if f.Narrower {
		if _, err = h.InterruptThread(ctx, th.ID, "narrower"); err != nil {
			f.Narrower, f.Past = false, ""
			_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld)
			res.StatusText = err.Error() + "\n" + followupNote(ctx, h, f, turns)
			return res, nil
		}
	}
	if len(waiting) == 0 && f.Past == "" && cur.ID != "" && last.Status == domain.SessionRunning && hearsMidTurn(last.Harness) && len(req.AssetIDs) == 0 && !req.ForceNewSession && req.Channel != "trigger" {
		f.Turn = cur.ID
		req.adding, req.followup, req.message = &f, f.ID, f.Message
		if into, err := h.startTurn(ctx, req); err == nil {
			return into, nil
		}
	} else if out, went := sendHeld(ctx, h, th.ID); slices.Contains(went, f.ID) {
		return out, nil
	}
	if f, err = h.store.FollowupBy(ctx, f.ID, ""); err != nil {
		return SendResult{}, err
	}
	turns, _, _ = underWay(ctx, h, th.ID)
	res.StatusText = followupNote(ctx, h, f, turns)
	return res, nil
}

// asBefore leaves out settings that only repeat how the conversation is run.
// Another executor may have taken it over by the time the words go out.
func asBefore(ctx context.Context, h *Hub, req SendRequest, last domain.Session) SendRequest {
	pick := func(chosen, was string) string {
		switch strings.ToLower(strings.TrimSpace(chosen)) {
		case "":
			return was
		case "default", "auto":
			return ""
		}
		return chosen
	}
	next := last
	next.Harness = cmp.Or(req.Harness, last.Harness)
	next.Model, next.Effort, next.CWD = pick(req.Model, last.Model), canonicalEffort(pick(req.Effort, last.Effort)), cmp.Or(req.CWD, last.CWD)
	if name := pick(req.NodeName, ""); name != "" {
		next.NodeID = deviceCalled(ctx, h, name)
	}
	if req.Tier == "" && len(req.Labels) == 0 && !req.ForceNewSession && whyOther(last, next) == "" {
		req.NodeName, req.Harness, req.Model, req.Effort, req.CWD = "", "", "", "", ""
	}
	return req
}

// cutOff tells whether contact with a turn is lost, and nobody knows yet how far
// it got.
func cutOff(h *Hub, turn store.MissionMailboxItem) bool {
	h.mu.Lock()
	_, cut := h.recoveries[turn.ID]
	h.mu.Unlock()
	return cut || !h.nodes.IsOnline(turn.NodeID)
}

// narrower tells whether a permission allows less than another one.
func narrower(a, b domain.PermissionMode) bool {
	order := []domain.PermissionMode{domain.PermPlan, domain.PermDefault, domain.PermAcceptEdits, domain.PermBypass}
	return slices.Index(order, domain.NormalizePermissionMode(a)) < slices.Index(order, domain.NormalizePermissionMode(b))
}

// stoppedToNarrow is what to say of a turn that ends because of words that take
// rights away. The owner did not press stop, and it goes on right after.
func stoppedToNarrow(ctx context.Context, h *Hub, tid domain.ThreadID, turn string, ev protocol.NodeEventParams) string {
	list, _ := h.store.Followups(ctx, tid)
	i := slices.IndexFunc(list, func(f store.Followup) bool { return f.Narrower && f.Past == turn })
	switch {
	case i < 0:
		return ""
	case ev.EventType == protocol.EventSessionCompleted:
		return say.T("上一轮刚好做完，接下来按新的权限继续。")
	case unpack(list[i]).PermissionMode == domain.PermPlan:
		return say.T("已停下，改成只读继续。")
	}
	return say.T("已停下，按新的权限继续。")
}

// errNextTurn is for words the running turn cannot take in. They wait.
var errNextTurn = errors.New("for the next turn")

// addToTurn hands words to the running turn and waits for the device to say
// whether it took them in.
func addToTurn(ctx context.Context, h *Hub, req SendRequest, chat domain.ChatID, sess domain.Session, owner ownerContext) (SendResult, error) {
	f := *req.adding
	words := req.modelPrompt
	if owner.render() != "" {
		if err := h.store.SetSystemState(ctx, "personalized:"+string(sess.ID), "1"); err != nil {
			return SendResult{}, err
		}
		if extra, _ := h.turnDelta(ctx, sess, true, owner, domain.WorkingStateLedger{}, ""); extra != "" {
			words += "\n\n" + extra
		}
	}
	d, err := h.store.OpenDraft(ctx, sess.ThreadID, sess.ID)
	if err != nil {
		return SendResult{}, err
	}
	if said := halfWritten(d.Text, "你正在写的回答到这里停下了，先回应本人刚说的。原来那篇要是还得写，"); said != "" {
		words += "\n\n" + said
	}
	f.Status = store.FollowupSending
	if ok, err := h.store.MoveFollowup(ctx, f, store.FollowupHeld); err != nil || !ok {
		return SendResult{}, cmp.Or(err, errNextTurn)
	}
	if f = handOverWords(ctx, h, f, sess.ID, sess.NodeID, words); f.Status != store.FollowupSent {
		return SendResult{}, errNextTurn
	}
	return SendResult{ChatID: chat, ThreadID: sess.ThreadID, SessionID: sess.ID, NodeID: sess.NodeID, NodeName: nameOfDevice(ctx, h, sess.NodeID), Tier: sess.Tier,
		Harness: sess.Harness, Model: sess.Model, Effort: sess.Effort, Steered: true, WorktreeMode: "none", PrefixHash: sess.PrefixHash}, nil
}

// handOverWords returns the sentence as it stands after the device was asked.
// Without an answer it stays "sending". Asked again under the same number, the
// device says what became of it and does not take it in twice.
func handOverWords(ctx context.Context, h *Hub, f store.Followup, sid domain.SessionID, node domain.NodeID, words string) store.Followup {
	asked := time.Now().UTC() // the answer may be here before the device says that it took them in
	err := h.nodes.SendSteer(ctx, node, protocol.SteerTurnParams{CommandID: f.ID, SessionID: sid, Prompt: words})
	var refused *protocol.WireError
	switch {
	case err == nil:
		req := unpack(f)
		th, e := h.store.GetThread(ctx, f.ThreadID)
		if _, e2 := sayWords(ctx, h, req, domain.Message{ChatID: th.ChatID, ThreadID: f.ThreadID, SenderType: "user", SenderID: req.Channel, Direction: "inbound", Content: f.Text, ExternalMsgID: f.Key, CreatedAt: asked}); cmp.Or(e, e2) != nil {
			return f // asked about again
		}
		f.Status = store.FollowupSent
		// Another executor that takes the turn over has to know them too.
		h.mu.Lock()
		if turn := h.turnPrompt[sid]; turn.text != "" {
			turn.text += "\n\n" + req.Prompt
			turn.modelPrompt += "\n\n" + req.modelPrompt
			h.turnPrompt[sid] = turn
		}
		h.mu.Unlock()
	case errors.As(err, &refused) || errors.Is(err, errNodeOffline) || errors.Is(err, errOldDevice):
		f.Status, f.Turn = store.FollowupHeld, ""
	default:
		return f
	}
	_, _ = h.store.MoveFollowup(ctx, f, store.FollowupSending)
	return f
}

// sendHeld makes the next turn of what waits in a conversation, once its last
// one is over. It returns whose words went out. The caller holds the conversation.
func sendHeld(ctx context.Context, h *Hub, tid domain.ThreadID) (SendResult, []string) {
	list, err := h.store.Followups(ctx, tid)
	turns, busy, e := underWay(ctx, h, tid)
	last, status, e2 := h.store.LastTurn(ctx, tid)
	never := errors.Is(e2, sql.ErrNoRows)
	if never {
		e2 = nil
	}
	if cmp.Or(err, e, e2) != nil {
		return SendResult{}, nil
	}
	for i, f := range list {
		if f.Status != store.FollowupSending {
			continue
		}
		if f.Turn == last.Item.ID && h.nodes.IsOnline(last.Item.NodeID) {
			list[i] = handOverWords(ctx, h, f, last.Item.SessionID, last.Item.NodeID, unpack(f).modelPrompt)
		}
		if list[i].Status == store.FollowupSending && !slices.ContainsFunc(turns, func(d store.Delivery) bool { return d.Item.ID == f.Turn }) {
			giveBack(ctx, h, f, say.Later("不确定设备有没有收到"))
		}
	}
	held := slices.DeleteFunc(list, func(f store.Followup) bool { return f.Status != store.FollowupHeld })
	if busy {
		for _, f := range held {
			if f.Past == last.Item.ID && last.Item.StopAt == nil && !cutOff(h, last.Item) {
				f.Past = "" // the device is back and still at it
				_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld)
			}
		}
		return SendResult{}, nil
	}
	if !never && (last.Item.StopAt != nil || last.State != "done" && status != string(domain.SessionCompleted) && !onlyWaited(ctx, h, last, status)) {
		held = slices.DeleteFunc(held, func(f store.Followup) bool {
			if f.Past == last.Item.ID {
				return false
			}
			giveBack(ctx, h, f, badEnd(last, domain.SessionStatus(status)))
			return true
		})
	}
	for len(held) > 0 {
		n := 1
		for n < len(held) && alike(unpack(held[0]), unpack(held[n])) {
			n++
		}
		if awaits(ctx, h, held[0]) == "" {
			if paused, _ := h.IsBudgetPaused(ctx); !paused || unpack(held[0]).Channel != "trigger" {
				res, ids, err := sendTogether(ctx, h, held[:n])
				if err != nil {
					return sendHeld(ctx, h, tid)
				}
				return res, ids
			}
		}
		held = held[n:]
	}
	return SendResult{}, nil
}

// onlyWaited tells whether a turn broke off while it did nothing but wait for a
// yes. Nothing is unsure about it then, and what was said meanwhile was meant to
// go on from there.
func onlyWaited(ctx context.Context, h *Hub, last store.Delivery, status string) bool {
	if status != string(domain.SessionOutcomeUnknown) {
		return false
	}
	list, err := h.store.SessionApprovals(ctx, last.Item.SessionID)
	if err != nil || len(list) == 0 {
		return false
	}
	latest := slices.MaxFunc(list, func(a, b domain.Approval) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return latest.Resolver == voidWaited && !latest.CreatedAt.Before(last.Item.EnqueuedAt)
}

// sendTogether makes one turn of what was said one after the other.
func sendTogether(ctx context.Context, h *Hub, list []store.Followup) (SendResult, []string, error) {
	var req SendRequest
	var ids, words, prompts []string
	var assets []string
	for _, f := range list {
		req = unpack(f)
		ids, words, prompts, assets = append(ids, f.ID), append(words, req.Prompt), append(prompts, req.modelPrompt), append(assets, req.AssetIDs...)
	}
	req.together = list
	req.Prompt, req.modelPrompt, req.AssetIDs = strings.Join(words, "\n\n"), strings.Join(prompts, "\n\n"), assets
	// Cards are open already if the device turned these away before. The last one
	// gets the answer.
	card, before := h.feishuLive.cardOf(replyRow(ctx, h, req)), list[:len(list)-1]
	for _, f := range before {
		h.feishuLive.letGo(replyRow(ctx, h, unpack(f)))
	}
	res, err := h.startTurn(ctx, req)
	switch {
	case errors.Is(err, store.ErrStopped): // it stands in the conversation as any other turn that was stopped
		res = SendResult{ThreadID: req.ThreadID, RouteAction: "status_reply", StatusText: err.Error()}
	case err != nil:
		for _, f := range list {
			giveBack(ctx, h, f, failureReason(ctx, h, err))
		}
		return res, nil, err
	default:
		res.RouteAction = "append_warm"
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": req.ThreadID})
	for _, f := range before {
		endWait(ctx, h, unpack(f), say.T(feishuMerged), FeishuTurnStateMerged)
		noLonger(ctx, h, f, say.T(feishuMerged))
	}
	if card != nil && res.RouteAction != "status_reply" {
		joinTurn(ctx, h, card.outboxID, res)
		h.feishuLive.showAgain(ctx, card, res)
	} else {
		answerLater(ctx, h, req, res)
	}
	return res, ids, nil
}

// giveBack leaves it to whoever said it whether it is sent after all.
func giveBack(ctx context.Context, h *Hub, f store.Followup, why string) {
	f.Status, f.Why, f.Turn = store.FollowupUnsent, why, ""
	if ok, err := h.store.MoveFollowup(ctx, f, store.FollowupHeld, store.FollowupSending, store.FollowupSent); err != nil || !ok {
		return
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
	answerLater(ctx, h, unpack(f), SendResult{RouteAction: "status_reply", ThreadID: f.ThreadID,
		StatusText: say.T("「%s」%s 还要它做，就再说一次。", shorten(f.Text, 60), followupNote(ctx, h, f, nil))})
}

// replyRow is the row that answers a sentence from Feishu.
func replyRow(ctx context.Context, h *Hub, req SendRequest) domain.OutboxID {
	if req.feishuRoute == nil {
		return ""
	}
	row, _ := h.store.OutboxByKey(ctx, "feishu-reply-"+req.ExternalMsgID)
	return row.ID
}

// endWait ends the wait of a sentence from Feishu where it shows, and reports
// whether it was still waiting for its answer. One that was only told to wait is not.
func endWait(ctx context.Context, h *Hub, req SendRequest, words string, state FeishuTurnState) bool {
	row := replyRow(ctx, h, req)
	if row == "" {
		return false
	}
	if card := h.feishuLive.cardOf(row); card != nil {
		card.end(words, state)
		card.wake(true)
		return true
	}
	if h.feishuLive.holds(row) {
		return true // its own last words are on their way
	}
	open, _ := h.store.PatchOutbox(ctx, row, OutboxPayload{Text: words, Shown: feishuShown{State: state}})
	return open
}

// noLonger takes back that a sentence from Feishu waits, where that was said.
func noLonger(ctx context.Context, h *Hub, f store.Followup, words string) {
	if row, err := h.store.OutboxByKey(ctx, "feishu-reply-"+f.Key); err == nil && f.Key != "" {
		correct(ctx, h, row, words)
	}
}

// answerLater goes on answering a Feishu message that was first told to wait.
func answerLater(ctx context.Context, h *Hub, req SendRequest, res SendResult) {
	if req.feishuRoute == nil || ctx.Value(answering{}) == req.followup {
		return
	}
	if res.RouteAction == "status_reply" && endWait(ctx, h, req, res.StatusText, FeishuTurnStateUnsent) {
		return
	}
	key := "feishu-reply-" + req.ExternalMsgID
	again := 0
	row, err := h.store.OutboxByKey(ctx, key)
	if errors.Is(err, sql.ErrNoRows) { // the "retry" button of a card has no message of its own
		payload, _ := json.Marshal(req.feishuRoute)
		row, err = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: key, PayloadJSON: string(payload)})
	} else if err == nil {
		again, err = h.store.ReopenOutbox(ctx, row.ID)
	}
	cfg, e := readFeishuConfig(ctx, h)
	if err = cmp.Or(err, e); err != nil {
		feishuLog("消息 %s 接不上原来的回复: %v", req.feishuRoute.ReplyTo, err)
		return
	}
	r := replyTo(ctx, h, *req.feishuRoute)
	// That it waits went out under the plain key, and Feishu sends each key once.
	r.id, r.key, r.route.Shown.Again = row.ID, key+":"+string(domain.NewID("later")), again
	r.answer(ctx, cfg, res)
}

// badEnd says why the last turn does not lead on to the next.
func badEnd(last store.Delivery, status domain.SessionStatus) string {
	switch {
	case last.Item.StopAt != nil || last.State == "interrupted":
		return say.Later("你停止了上一轮")
	case status == domain.SessionDetachedExternal:
		return say.Later("这条对话已经转到终端里继续")
	case status == domain.SessionPausedQuota:
		return say.Later("上一轮碰到限流或额度用完了")
	case status == domain.SessionOutcomeUnknown:
		return say.Later("上一轮中途断了，不确定做到哪了")
	}
	return say.Later("上一轮没有做完")
}

// awaits names the device a sentence has to go to if that one is away.
func awaits(ctx context.Context, h *Hub, f store.Followup) string {
	req := unpack(f)
	if name := strings.TrimSpace(req.NodeName); name != "" && !strings.EqualFold(name, "auto") {
		return offline(ctx, h, deviceCalled(ctx, h, name))
	}
	last, err := h.store.GetLatestSessionByThread(ctx, f.ThreadID)
	if err != nil {
		return ""
	}
	return offline(ctx, h, last.NodeID)
}

// followupNote says how a sentence stands that has not gone out.
func followupNote(ctx context.Context, h *Hub, f store.Followup, turns []store.Delivery) string {
	if f.Status == store.FollowupUnsent {
		return say.T("没有送到：%s。", strings.TrimRight(say.T(f.Why), "。."))
	}
	var cur store.MissionMailboxItem
	if len(turns) > 0 {
		cur = turns[len(turns)-1].Item
		if away := offline(ctx, h, cur.NodeID); away != "" {
			return say.T("%s，等它回来再发。%s", away, wayOut(ctx, h, f.ThreadID))
		}
	} else if away := awaits(ctx, h, f); away != "" {
		return say.T("%s，等它回来再发。%s", away, wayOut(ctx, h, f.ThreadID))
	}
	switch {
	case f.Status == store.FollowupSending:
		return say.T("正在交给它")
	case f.Narrower && unpack(f).PermissionMode == domain.PermPlan:
		return say.T("正在停下这一轮，停好后改成只读继续")
	case f.Narrower:
		return say.T("正在停下这一轮，停好后按新的权限继续")
	case cur.StopAt != nil && f.Past == cur.ID:
		return say.T("等它停下就发")
	}
	if sess, err := h.store.GetSession(ctx, cur.SessionID); err == nil && sess.Status == domain.SessionWaitingApproval {
		return say.T("它在等你批准，请先点那张批准卡片，这句随后送到")
	}
	return say.T("等它做完就发")
}

// goOn sends what waited for a turn that has ended.
func goOn(ctx context.Context, h *Hub, tid domain.ThreadID, mid domain.MissionID) {
	if ctx.Value(holding{}) != nil {
		return // the holder goes on itself
	}
	if ctx.Value(nodeReadLoopKey{}) != nil { // what comes next asks that very device
		go goOn(context.WithValue(context.WithoutCancel(ctx), nodeReadLoopKey{}, nil), h, tid, mid)
		return
	}
	func() {
		ctx, release := hold(ctx, h, tid)
		defer release()
		sendHeld(ctx, h, tid)
	}()
	if mid != "" {
		_, _, _ = h.DispatchNextMissionItem(ctx, mid)
	}
}

// sendWaiting goes through all conversations with words that go out by themselves.
func sendWaiting(ctx context.Context, h *Hub) {
	if _, busy := h.placing.LoadOrStore(holding{}, true); busy {
		return
	}
	defer h.placing.Delete(holding{})
	list, _ := h.store.WaitingThreads(ctx)
	for _, tid := range list {
		goOn(ctx, h, tid, "")
	}
}

// endTurn settles a turn and goes on with what waited for it.
func (h *Hub) endTurn(ctx context.Context, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, meta turnMeta) error {
	ending := func(n int) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.ending[th.ID] += n; h.ending[th.ID] == 0 {
			delete(h.ending, th.ID)
		}
	}
	ending(1)
	err := h.finishTurn(ctx, ev, th, sess, meta)
	ending(-1)
	if err == nil && ev.EventType != protocol.EventSessionCompleted {
		id := commandID(meta.ID, meta.Command)
		heard, _ := h.store.FollowupsOf(ctx, id)
		for _, f := range heard {
			if f.Past == id { // see leave
				f.Status, f.Turn = store.FollowupHeld, ""
				_, _ = h.store.MoveFollowup(ctx, f, store.FollowupSent)
			}
		}
	}
	if err == nil {
		goOn(ctx, h, th.ID, th.MissionID)
	}
	return err
}

// turnedAway keeps the words of a turn that a device was too busy to begin, or
// that reached it while it was shutting down. sendWaiting tries again.
func turnedAway(ctx context.Context, h *Hub, id string, refused *protocol.WireError) {
	if refused == nil || refused.Code != protocol.CodeBusy {
		return
	}
	turns, _ := h.store.LiveTurns(ctx, "")
	i := slices.IndexFunc(turns, func(d store.Delivery) bool { return d.Item.ID == id })
	if i < 0 {
		return
	}
	it := turns[i].Item
	ctx, release := hold(ctx, h, it.ThreadID)
	defer release()
	// A turn that never began failed nobody, the words behind it included.
	behind, _ := h.store.Followups(ctx, it.ThreadID)
	words, _ := h.store.FollowupsOf(ctx, id)
	if len(words) == 0 {
		f, err := asFollowup(ctx, h, it)
		if err != nil { // Alex's own step, or it cannot be put together again
			_ = endHere(ctx, h, turns[i], map[string]any{"message": say.T("设备正忙或正在重启，没能开始")})
			return
		}
		words = append(words, f)
	}
	var gone []store.Followup
	for i, f := range append(words, behind...) {
		if f.Status == store.FollowupUnsent {
			continue
		}
		if i < len(words) {
			f.Again = id
		}
		var recalled bool // while it was on its way
		_ = h.store.Reader().QueryRowContext(ctx, `SELECT recalled FROM messages WHERE id=?`, f.Message).Scan(&recalled)
		if f.Status, f.Turn, f.Past = store.FollowupHeld, "", id; recalled {
			f.Status = store.FollowupDropped
		}
		if _, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld, store.FollowupSent); recalled {
			h.feishuLive.endRecalled(ctx, f.Key)
			gone = append(gone, f)
		}
	}
	closeUnsent(ctx, h, QueuedTurn{ThreadID: it.ThreadID, SessionID: it.SessionID, NodeID: it.NodeID, Dispatch: protocol.DispatchCommandParams{CommandID: id}}, refused)
	if last, _, err := h.store.LastTurn(ctx, it.ThreadID); err == nil && last.Item.ID == id && last.Item.StopAt != nil {
		keepBack(ctx, h, it.ThreadID) // the owner stopped it while it was on its way
	}
	for _, f := range gone {
		goneBefore(ctx, h, f)
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": it.ThreadID})
}

// unheard returns the last turn of a conversation and what it was made of, if a
// device had no room for it and no executor has heard it so far.
func unheard(ctx context.Context, h *Hub, tid domain.ThreadID) (last store.Delivery, words []store.Followup, err error) {
	if last, _, err = h.store.LastTurn(ctx, tid); err == nil {
		words, err = h.store.FollowupsAgain(ctx, last.Item.ID)
	} else if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return last, words, err
}

// withUnheard adds to a sentence what the owner said before it, if he stopped that
// before an executor heard it. "Go on" would mean nothing without it.
func withUnheard(ctx context.Context, h *Hub, req SendRequest) (string, error) {
	last, words, err := unheard(ctx, h, req.ThreadID)
	var said []string
	for _, f := range words {
		if f.Status == store.FollowupUnsent {
			said = append(said, f.Text)
		}
	}
	if err == nil && last.Item.Unqueued && last.Item.StopAt != nil {
		var list []domain.Message
		list, err = saidFor(ctx, h, domain.Message{ID: last.Item.InputID, ThreadID: req.ThreadID})
		for _, m := range list {
			said = append(said, m.Content)
		}
	}
	if err != nil || len(said) == 0 {
		return req.modelPrompt, err
	}
	for i, one := range said {
		said[i] = "「" + clip(strings.Join(strings.Fields(one), " "), 300) + "」"
	}
	return cmp.Or(req.modelPrompt, req.Prompt) + "\n\n[还没开始] 在这之前本人说了" + strings.Join(said, "、") + "，还没交给你就被他停下了。他现在要是让你继续，指的就是这个；说的是别的事，就不用管它。", nil
}

// toBegin finds the sentence with which Alex begins that turn again by itself.
func toBegin(ctx context.Context, h *Hub, tid domain.ThreadID) (last store.Delivery, f store.Followup, err error) {
	last, words, err := unheard(ctx, h, tid)
	for _, one := range words {
		if one.Status == store.FollowupHeld {
			f = one // the last one gets the answer
		}
	}
	return last, f, err
}

// notBegun lists the turns a device had no room for, which Alex begins again by
// itself. Without a conversation it lists all of them.
func notBegun(ctx context.Context, h *Hub, tid domain.ThreadID) (list []store.Delivery, err error) {
	threads, err := h.store.WaitingThreads(ctx)
	for _, id := range threads {
		if tid != "" && id != tid {
			continue
		}
		last, f, e := toBegin(ctx, h, id)
		if err = cmp.Or(err, e); f.ID != "" {
			list = append(list, last)
		}
	}
	return list, err
}

// keepBack stops a turn that is still to begin again, and reports whether there
// was one. As after any stop, only the owner sends what waited there. The caller
// holds the conversation.
func keepBack(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	last, begins, _ := toBegin(ctx, h, tid)
	if begins.ID == "" {
		return false
	}
	it, stopped := last.Item, say.T("已停止，还没开始做。")
	notFailed(ctx, h, it)
	waiting, _ := h.store.Followups(ctx, tid)
	for _, f := range waiting {
		switch {
		case f.Status != store.FollowupHeld:
		case f.ID != begins.ID:
			giveBack(ctx, h, f, say.Later("你停止了上一轮"))
		default:
			// First, or its card finds no turn and says that it failed.
			h.feishuLive.OnSessionTerminal(ctx, tid, it.SessionID, FeishuTurnStateCanceled, stopped)
			endWait(ctx, h, unpack(f), stopped, FeishuTurnStateCanceled) // a restart may have left no card to say so
			f.Status, f.Why = store.FollowupUnsent, say.Later("你让它停了")
			_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld)
		}
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	return true
}

// notFailed closes a turn no device had room for and that Alex will not begin again.
func notFailed(ctx context.Context, h *Hub, it store.MissionMailboxItem) {
	_ = h.store.UpdateSessionStatus(ctx, it.SessionID, domain.SessionInterrupted, "", "", "")
	_ = h.store.UpdateThreadState(ctx, it.SessionID, domain.SlotReleased, "interrupted")
}

// goneBefore closes the turn of a sentence that was taken back before a device had
// room for it.
func goneBefore(ctx context.Context, h *Hub, f store.Followup) {
	if last, _, err := h.store.LastTurn(ctx, f.ThreadID); err == nil && last.Item.ID == f.Again {
		notFailed(ctx, h, last.Item)
	}
}

// waitsAgain tells whether the message that began a turn waits because the turn did
// not get to a device. It returns the session the message is for.
func waitsAgain(ctx context.Context, h *Hub, tid domain.ThreadID, m domain.MessageID) (domain.SessionID, error) {
	list, err := h.store.Followups(ctx, tid)
	if !slices.ContainsFunc(list, func(f store.Followup) bool { return f.Message == m && f.Status != store.FollowupUnsent }) {
		return "", err
	}
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	return last.ID, err
}

// asFollowup stores the sentence a turn was begun with as one that waits.
func asFollowup(ctx context.Context, h *Hub, it store.MissionMailboxItem) (store.Followup, error) {
	sess, err := h.store.GetSession(ctx, it.SessionID)
	msgs, e := h.store.ListMessages(ctx, it.ThreadID, 40)
	if err = cmp.Or(err, e); err != nil {
		return store.Followup{}, err
	}
	h.mu.Lock()
	turn := h.turnPrompt[it.SessionID]
	h.mu.Unlock()
	i := slices.IndexFunc(msgs, func(m domain.Message) bool { return m.ID == it.InputID })
	for i >= 0 && (msgs[i].SenderType != "user" || msgs[i].SenderID == "handoff") {
		i-- // another executor was asked with a copy of what the owner said
	}
	if i < 0 || msgs[i].SenderID == "mission" || turn.text == "" && !msgs[i].Recalled {
		return store.Followup{}, errFollowupGone
	}
	m := msgs[i]
	req := SendRequest{Channel: m.SenderID, ThreadID: it.ThreadID, NodeName: string(sess.NodeID), Tier: sess.Tier, Harness: sess.Harness, Model: cmp.Or(sess.Model, "default"),
		Effort: cmp.Or(sess.Effort, "default"), PermissionMode: sess.PermissionMode, CWD: sess.CWD, Labels: turn.labels, Prompt: turn.text, ExternalMsgID: m.ExternalMsgID,
		modelPrompt: turn.modelPrompt, ownerBinding: turn.ownerBinding, remoteWebOwner: turn.remoteWebOwner}
	if !slices.Equal(sess.ScopeRoots, []string{sess.CWD}) {
		req.ScopeRoots = sess.ScopeRoots
	}
	for _, a := range m.Attachments {
		req.AssetIDs = append(req.AssetIDs, a.ID)
	}
	if err = answersInFeishu(ctx, h, &req, m); err != nil {
		return store.Followup{}, err
	}
	f := store.Followup{ID: domain.NewID("flw"), ThreadID: it.ThreadID, Key: m.ExternalMsgID, Text: turn.text, Status: store.FollowupHeld, At: m.CreatedAt, Message: m.ID, Request: pack(req)}
	_, _ = h.store.PatchOutbox(ctx, replyRow(ctx, h, req), OutboxPayload{Shown: feishuShown{Turn: m.ID}}) // not the copy, which is gone for good
	return f, h.store.AddFollowup(ctx, f)
}

// answersInFeishu notes where a sentence from Feishu came from, so that what
// becomes of it is told there.
func answersInFeishu(ctx context.Context, h *Hub, req *SendRequest, m domain.Message) error {
	row, err := h.store.OutboxByKey(ctx, "feishu-reply-"+m.ExternalMsgID)
	if m.SenderID != "feishu" || errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	chat, e := h.store.GetChat(ctx, m.ChatID)
	if err = cmp.Or(err, e, json.Unmarshal([]byte(row.PayloadJSON), &req.feishuRoute)); err != nil {
		return err
	}
	req.ExternalChatID, req.feishuRoute.Text, req.feishuRoute.Shown = chat.ExternalChatID, "", feishuShown{}
	return nil
}

// returnWords takes the words back whose turn never left before the Hub went
// away. Called before anything looks at the turns.
func returnWords(ctx context.Context, h *Hub) error {
	sessions, err := h.store.ReturnFollowups(ctx)
	for _, sid := range sessions {
		letSessionGo(ctx, h, sid)
	}
	return err
}

// letSessionGo frees a session whose turn was taken back unsent.
func letSessionGo(ctx context.Context, h *Hub, sid domain.SessionID) {
	if s, e := h.store.GetSession(ctx, sid); e == nil && s.Status == domain.SessionStarting {
		_ = h.store.UpdateSessionStatusOnly(ctx, sid, domain.SessionInterrupted)
	}
	_ = h.store.UpdateThreadState(ctx, sid, domain.SlotReleased, "completed")
}

// saidBefore finds out what became of a sentence that comes again under the
// same number, because whoever sent it never heard back. If it never went out,
// it goes on under its old name and in its old conversation.
func saidBefore(ctx context.Context, h *Hub, req *SendRequest) (SendResult, bool, error) {
	same := func(tid domain.ThreadID, text string) bool {
		bounded, _, _ := domain.BoundTaskReport(req.Prompt, "")
		return (req.ThreadID == "" || req.ThreadID == tid) && (text == req.Prompt || text == bounded)
	}
	f, err := h.store.FollowupBy(ctx, "", req.ExternalMsgID)
	if err == nil && same(f.ThreadID, f.Text) && f.Status != store.FollowupDropped {
		if f.Status == store.FollowupUnsent {
			if err = resend(ctx, h, f.ID); err == nil {
				f, err = h.store.FollowupBy(ctx, f.ID, "")
			}
		}
		turns, _, _ := underWay(ctx, h, f.ThreadID)
		res := SendResult{ThreadID: f.ThreadID, Held: f.Status != store.FollowupSent}
		if res.Held {
			res.StatusText = followupNote(ctx, h, f, turns)
		}
		return res, true, err
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SendResult{}, false, err
	}
	asked, err := h.store.WaitingRoutes(ctx)
	if err != nil {
		return SendResult{}, false, err
	}
	for _, log := range asked {
		var w waiting
		if log.Message == req.ExternalMsgID && log.Picked == "" && json.Unmarshal([]byte(log.Waiting), &w) == nil && same("", w.Question.Said) {
			return SendResult{RouteAction: "ask", RouteBackend: log.By, RouteConfidence: log.Sure, StatusText: w.Question.Text, Asking: &w.Question}, true, nil
		}
	}
	m, err := h.store.GetMessageByExternalID(ctx, req.ExternalMsgID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (m.Recalled || m.SenderType != "user" || !same(m.ThreadID, m.Content)) {
		return SendResult{}, false, nil
	}
	if err != nil {
		return SendResult{}, false, err
	}
	if _, err = h.store.GetSystemState(ctx, saidToStop+req.ExternalMsgID); err == nil { // by now it might stop something else
		turns, err := h.store.LiveTurns(ctx, m.ThreadID)
		return SendResult{ChatID: m.ChatID, ThreadID: m.ThreadID, RouteAction: "stopped", StatusText: cmp.Or(stopStands(ctx, h, turns), say.T("已停止。"))}, true, err
	}
	d, status, err := h.store.TurnFor(ctx, m.ID)
	if err == nil && (d.State != "needs_review" || status != string(domain.SessionFailed)) {
		return SendResult{ChatID: m.ChatID, ThreadID: m.ThreadID, SessionID: d.Item.SessionID, NodeID: d.Item.NodeID, Queued: d.State == "queued"}, true, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SendResult{}, false, err
	}
	var own string // Alex answered it without an executor
	err = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE sender_id='Alex' AND rowid=(SELECT MIN(n.rowid) FROM messages n JOIN messages m ON m.id=? WHERE n.thread_id=m.thread_id AND n.rowid>m.rowid)`, m.ID).Scan(&own)
	if err == nil {
		return SendResult{ChatID: m.ChatID, ThreadID: m.ThreadID, RouteAction: "receipt", StatusText: own}, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return SendResult{}, false, err
	}
	req.ThreadID, req.message = m.ThreadID, m.ID
	return SendResult{}, false, nil
}

// sayWords puts what a turn is asked into its conversation. What waited stands
// there sentence by sentence, although it is one turn.
func sayWords(ctx context.Context, h *Hub, req SendRequest, m domain.Message) ([]domain.Message, error) {
	if len(req.together) == 0 {
		m.ID = req.message
		m, err := h.store.SayMessage(ctx, m)
		return []domain.Message{m}, err
	}
	var said []domain.Message
	for _, f := range req.together {
		one := unpack(f)
		files, _, err := attachments(ctx, h, one.AssetIDs)
		if err != nil {
			return nil, err
		}
		m.ID, m.Content, m.ExternalMsgID, m.Attachments = f.Message, f.Text, f.Key, files
		put, err := h.store.SayMessage(ctx, m)
		if err != nil {
			return nil, err
		}
		said = append(said, put)
	}
	return said, nil
}

// attachments looks up files for the conversation and for the executor.
func attachments(ctx context.Context, h *Hub, ids []string) (shown []domain.MessageAttachment, sent []protocol.AttachmentRef, err error) {
	if h.assets == nil {
		return nil, nil, nil
	}
	seen := map[string]bool{"": true}
	for _, id := range ids {
		if id = strings.TrimSpace(id); seen[id] {
			continue
		}
		seen[id] = true
		a, err := h.store.GetAsset(ctx, id)
		if err != nil {
			return nil, nil, say.Errorf("找不到附件 %s：%w", id, err)
		}
		shown = append(shown, domain.MessageAttachment{ID: a.ID, Name: a.Name, ContentType: a.ContentType, SizeBytes: a.SizeBytes, URL: "/api/v1/assets/" + a.ID})
		sent = append(sent, protocol.AttachmentRef{ID: a.ID, Name: a.Name, ContentType: a.ContentType, SizeBytes: a.SizeBytes})
	}
	return shown, sent, nil
}

// followupView is a waiting sentence as the page shows it under the conversation.
type followupView struct {
	ID          string                     `json:"id"`
	Text        string                     `json:"text"`
	Status      string                     `json:"status"`
	Note        string                     `json:"note"`
	Attachments []domain.MessageAttachment `json:"attachments,omitempty"`
	At          time.Time                  `json:"at"`
}

func followupsIn(ctx context.Context, h *Hub, tid domain.ThreadID) []followupView {
	list, _ := h.store.Followups(ctx, tid)
	views := []followupView{}
	if len(list) == 0 {
		return views
	}
	turns, _, _ := underWay(ctx, h, tid)
	for _, f := range list {
		files, _, _ := attachments(ctx, h, unpack(f).AssetIDs)
		views = append(views, followupView{f.ID, f.Text, f.Status, followupNote(ctx, h, f, turns), files, f.At})
	}
	return views
}

var errFollowupGone = refusal(say.Later("这句已经发出去了，或者已经删掉了"))

// changeFollowup does to a sentence that has not gone out what the owner tapped.
func changeFollowup(ctx context.Context, h *Hub, id string, from []string, change func(*store.Followup)) (store.Followup, error) {
	f, err := h.store.FollowupBy(ctx, id, "")
	if errors.Is(err, sql.ErrNoRows) {
		return f, errFollowupGone
	}
	if err != nil {
		return f, err
	}
	change(&f)
	ok, err := h.store.MoveFollowup(ctx, f, from...)
	if err == nil && !ok {
		err = errFollowupGone
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
	return f, err
}

// resend sends what was given back. How the last turn ended does not matter now.
func resend(ctx context.Context, h *Hub, id string) error {
	f, err := h.store.FollowupBy(ctx, id, "")
	if errors.Is(err, sql.ErrNoRows) {
		return errFollowupGone
	}
	if err != nil {
		return err
	}
	ctx, release := hold(context.WithoutCancel(ctx), h, f.ThreadID)
	defer release()
	_, busy, err := underWay(ctx, h, f.ThreadID)
	if err != nil {
		return err
	}
	last, _, err := h.store.LastTurn(ctx, f.ThreadID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err = changeFollowup(ctx, h, id, []string{store.FollowupUnsent}, func(f *store.Followup) {
		f.Status, f.Why, f.Past, f.Narrower = store.FollowupHeld, "", "", false
		if !busy {
			f.Past = last.Item.ID
		}
	}); err == nil {
		sendHeld(ctx, h, f.ThreadID)
	}
	return err
}

// drop takes a sentence back that has not gone out.
func drop(ctx context.Context, h *Hub, id string) error {
	f, err := h.store.FollowupBy(ctx, id, "")
	if err == nil {
		var release func()
		ctx, release = hold(context.WithoutCancel(ctx), h, f.ThreadID)
		defer release()
		if f, err = h.store.FollowupBy(ctx, id, ""); err == nil && (f.Status == store.FollowupHeld || f.Status == store.FollowupUnsent) {
			// First, or its card finds no turn and says that it failed.
			endWait(ctx, h, unpack(f), say.T("这句已经在网页上删掉，不会再发。"), FeishuTurnStateUnsent)
			noLonger(ctx, h, f, say.T("这句已经在网页上删掉，不会再发。"))
		}
	}
	if _, err = changeFollowup(ctx, h, id, []string{store.FollowupHeld, store.FollowupUnsent}, func(f *store.Followup) { f.Status = store.FollowupDropped }); err == nil {
		goneBefore(ctx, h, f)
	}
	return err
}

// whereSaid is for a page that lost its connection while it was sending, and has
// only the number of the sentence. The conversation is empty while Alex still
// asks where the sentence belongs.
func whereSaid(ctx context.Context, h *Hub, number string) (domain.ThreadID, error) {
	if f, err := h.store.FollowupBy(ctx, "", number); err == nil && f.Status != store.FollowupDropped {
		return f.ThreadID, nil
	}
	asked, err := h.store.WaitingRoutes(ctx)
	if err == nil && slices.ContainsFunc(asked, func(log store.Route) bool { return log.Message == number && log.Picked == "" }) {
		return "", nil
	}
	m, err := h.store.GetMessageByExternalID(ctx, number)
	if err == nil && (m.Recalled || m.SenderType != "user") {
		err = sql.ErrNoRows
	}
	return m.ThreadID, err
}

func followupHandlers(h *Hub, mux *http.ServeMux) {
	answer := func(do func(context.Context, *Hub, string) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if err := do(r.Context(), h, r.PathValue("id")); err != nil {
				http.Error(w, failureReason(r.Context(), h, err), http.StatusConflict)
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		}
	}
	mux.HandleFunc("GET /api/v1/chat/said/{number}", func(w http.ResponseWriter, r *http.Request) {
		number := r.PathValue("number")
		ctx, release := once(r.Context(), h, number) // it may be on its way through right now
		defer release()
		tid, err := whereSaid(ctx, h, number)
		if err != nil {
			http.Error(w, "not received", http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"thread_id": tid})
	})
	mux.HandleFunc("POST /api/v1/followups/{id}/resend", answer(resend))
	mux.HandleFunc("DELETE /api/v1/followups/{id}", answer(drop))
}
