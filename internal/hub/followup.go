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

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// A conversation does one thing at a time. What is said while a turn is queued,
// running or waiting for an approval is kept first, one request per turn.
// A manual steer and an independent transfer claim the same durable record.

// keptWords is what a request leaves out when it is stored, and the request.
type keptWords struct {
	Notification *store.Notification `json:"notification,omitempty"`

	CopyFrom      domain.NodeID  `json:"copy_from,omitempty"`
	Request       SendRequest    `json:"request"`
	ModelPrompt   string         `json:"model_prompt,omitempty"`
	Feishu        *OutboxPayload `json:"feishu,omitempty"`
	Owner         string         `json:"owner,omitempty"`
	By            speaker        `json:"by"`
	Placed        bool           `json:"placed,omitempty"`
	Small         bool           `json:"small,omitempty"`
	Firing        *store.Firing  `json:"firing,omitempty"`
	Said          string         `json:"said,omitempty"`
	Notice        string         `json:"notice,omitempty"`
	OnlyTool      string         `json:"only_tool,omitempty"`
	Chose         bool           `json:"chose,omitempty"`
	Asked         string         `json:"asked,omitempty"`
	Picks         string         `json:"picks,omitempty"`
	DirectoryAuto bool           `json:"directory_auto,omitempty"`
}

func pack(req SendRequest) string {
	raw, _ := json.Marshal(keptWords{req.notification, req.copyFrom, req, req.modelPrompt, req.feishuRoute, req.ownerBinding, req.by, req.placed, req.small, req.firing, req.saidAt, req.controlNotice, req.onlyTool, req.chose, req.asked, req.picks, req.directoryAuto})
	return string(raw)
}

func unpack(f store.Followup) SendRequest {
	var k keptWords
	_ = json.Unmarshal([]byte(f.Request), &k)
	req := k.Request
	req.notification = k.Notification
	req.copyFrom = k.CopyFrom
	req.modelPrompt, req.feishuRoute, req.ownerBinding, req.by, req.placed, req.small = k.ModelPrompt, k.Feishu, k.Owner, k.By, k.Placed, k.Small
	if req.firing = k.Firing; req.firing != nil {
		req.firing.Saved = true // the task counted this run when it was kept
	}
	req.saidAt, req.controlNotice, req.onlyTool, req.chose, req.asked = k.Said, k.Notice, k.OnlyTool, k.Chose, k.Asked
	req.picks, req.directoryAuto = k.Picks, k.DirectoryAuto
	req.followup, req.message = f.ID, f.Message
	return req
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
	ctx = timed(ctx)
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
	if req.Replaces != "" {
		return sayAnew(ctx, h, req)
	}
	if req.ThreadID == "" {
		if err := branchOff(ctx, h, &req); err != nil {
			return SendResult{}, err
		}
		if err := widens(ctx, h, req); err != nil {
			return SendResult{}, err
		}
		res, err := start(ctx, h, req)
		if err == nil {
			pastDesk(ctx, h, req, res)
		}
		return res, err
	}
	held, release := hold(ctx, h, req.ThreadID)
	took, done, err := atDesk(held, h, &req)
	if done || err != nil {
		release()
		return SendResult{ThreadID: req.ThreadID}, err
	}
	res, err := sendInto(held, h, req)
	took(res, err)
	release()
	return res, err
}

// sendInto is for a conversation that the caller holds.
func sendInto(ctx context.Context, h *Hub, req SendRequest) (SendResult, error) {
	if err := cmp.Or(widens(ctx, h, req), nameAgain(ctx, h, req)); err != nil {
		return SendResult{}, err
	}
	last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		return start(ctx, h, req)
	}
	turns, _, e := underWay(ctx, h, req.ThreadID)
	waiting, e2 := h.store.Followups(ctx, req.ThreadID)
	if err = cmp.Or(err, e, e2); err != nil {
		return SendResult{}, err
	}
	if err := checkContinuation(ctx, h, req, last); err != nil {
		return SendResult{}, err
	}
	defer givesWay(ctx, h, req.ThreadID)() // whoever says something decides what is done there
	waiting = slices.DeleteFunc(waiting, func(f store.Followup) bool { return f.Status == store.FollowupUnsent })
	turns, busy, waiting := ahead(ctx, h, req, req.ThreadID, turns, waiting)
	if leavesBehind(ctx, h, last, turns, req) {
		return start(ctx, h, req)
	}
	own, err := goesOnIn(ctx, h, req, last)
	if err = cmp.Or(err, inATerminal(ctx, h, req, own)); err != nil {
		return SendResult{}, err
	}
	if res, done, err := answerAsked(ctx, h, &req, last, busy); done || err != nil {
		return res, err
	}
	// A question waits for as long as it takes, and so does what he picks.
	holds := req.chose && awaits(ctx, h, store.Followup{ThreadID: req.ThreadID, Request: pack(req)}) != ""
	switch {
	case !busy && len(waiting) == 0 && !holds:
		return start(ctx, h, req)
	case req.missionItemID != "":
		return SendResult{}, say.Errorf("关联对话仍在执行")
	}
	// Keep an unresolved environment choice in the composer. An accepted
	// change waits for the running turn and is checked again when it starts.
	if req.FromChatPage && ownWords(ctx, h, req) && (req.PickedNode || len(req.Nodes) > 0 || req.Harness != "" && req.Harness != own.Harness) {
		if !req.PickedNode && len(req.Nodes) == 1 {
			req.NodeName = string(req.Nodes[0])
		}
		check := req
		check.PermissionMode = tierOf(ctx, h, check)
		if err := whereItRuns(ctx, h, &check, own); err != nil {
			return SendResult{}, err
		}
		if _, err := mappedDirectory(ctx, h, &check, own); err != nil {
			return SendResult{}, err
		}
	}
	// Cap relayed words before saving them. A later grant or a change of
	// device must not let them join a wider turn when the queue drains.
	if req.placed && req.PermissionMode == domain.PermBypass && !req.by.PickedFull {
		node, err := h.store.GetNode(ctx, own.NodeID)
		if err != nil {
			return SendResult{}, err
		}
		if !h.acceptsFull(node, own.Harness, vouched(whoSays(ctx, h, req))) {
			if err := notThere(node, own.Harness, domain.PermAuto); err != nil {
				return SendResult{}, err
			}
			req.PermissionMode, req.directoryAuto = domain.PermAuto, true
		}
	}
	return keepWords(ctx, h, req, last, turns, busy, waiting)
}

// underWay lists what a sentence has to wait for. A turn that is just ending
// is not on the list any more, but busy all the same.
func underWay(ctx context.Context, h *Hub, tid domain.ThreadID) (turns []store.Delivery, busy bool, err error) {
	turns, err = currentTurns(ctx, h, tid)
	h.mu.Lock()
	defer h.mu.Unlock()
	return turns, len(turns) > 0 || h.ending.now[tid] > 0, err
}

type endings struct {
	now   map[domain.ThreadID]int
	begun uint64 // in any conversation
}

// isEnding tells whether the end of a turn is being recorded right now.
func isEnding(h *Hub, tid domain.ThreadID) bool {
	now, _ := endingsIn(h, tid)
	return now
}

// endingsIn also tells how many ever began to be recorded. What was read while
// neither changed is whole.
func endingsIn(h *Hub, tid domain.ThreadID) (now bool, begun uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ending.now[tid] > 0, h.ending.begun
}

// windingUp counts what still goes on in a conversation after a turn of it. What is
// said meanwhile waits.
func windingUp(h *Hub, tid domain.ThreadID, n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n > 0 {
		h.ending.begun++
	}
	if h.ending.now[tid] += n; h.ending.now[tid] == 0 {
		delete(h.ending.now, tid)
	}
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
	saidInstead(ctx, h, &req)
	tier := tierOf(ctx, h, req) // as things stand. What it goes out with is decided then
	res := SendResult{ChatID: th.ChatID, ThreadID: th.ID, Held: true}
	f := store.Followup{ID: domain.NewID("flw"), ThreadID: th.ID, Key: req.ExternalMsgID, Text: req.Prompt, Status: store.FollowupHeld,
		At: h.now(), Ceiling: tier, Message: cmp.Or(req.message, domain.MessageID(domain.NewID("msg"))), Again: req.again, Request: pack(asBefore(ctx, h, req, last))}
	var cur store.MissionMailboxItem
	if len(turns) > 0 {
		cur = turns[len(turns)-1].Item
		f.Narrower = cur.StopAt == nil && req.controlNotice == "" && (!req.placed || req.again != "") && h.verifiedOwner(ctx, req.ownerBinding) && narrower(tier, last.PermissionMode) &&
			(req.PermissionMode != "" || !ownTerms(ctx, h, last, cur)) // full access he gave one sentence is not taken back by the next
		if f.Narrower || cur.StopAt != nil || cutOff(h, cur) {
			f.Past = cur.ID // said knowing that this turn is as good as over
		}
	} else if over, status, _ := h.store.LastTurn(ctx, th.ID); !busy || over.Item.StopAt != nil || !domain.SessionStatus(status).UnderWay() {
		f.Past = over.Item.ID // also while its stop is still being recorded, or its copy looked into
	}
	if req.PermissionMode != "" && req.ownerBinding == webOwner && h.localProfileAllowed(ctx, th) {
		if err = keepTier(ctx, h, req, req.PermissionMode, th.ID); err != nil {
			return SendResult{}, err
		}
	}
	if err = h.store.AddFollowup(ctx, f); err != nil {
		return SendResult{}, err
	}
	// It is kept, so nobody has to wait for the rest.
	ctx = context.WithValue(context.WithoutCancel(ctx), answering{}, f.ID)
	defer h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	if f.Narrower {
		if _, err = h.InterruptThread(ctx, th.ID, "narrower"); err != nil && f.Again != "" {
			f.Status, f.Message = store.FollowupDropped, "" // it goes on as it is, and once is enough
			_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld)
			return SendResult{}, err
		} else if err != nil {
			f.Narrower, f.Past = false, ""
			_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld)
			res.StatusText = err.Error() + "\n" + followupNote(ctx, h, f, turns)
			return res, nil
		}
	}
	// A notification has its own outcome. Never fold a work request into it or vice versa.
	f.Instead = cur.Notification == nil && changedMind(ctx, h, req, f, last)
	// Only an explicit urgent selection or a trusted control can bypass FIFO.
	urgent := req.Urgent && req.ownerBinding == webOwner && isDesk(ctx, h, th.ID) && ordinary(f, req)
	control := len(waiting) == 0 && (req.Channel == sessionSend && req.by.Helps || req.chose || req.answers)
	canJoin := req.notification == nil && cur.Notification == nil && (urgent || control) && f.Past == "" && cur.ID != "" && last.Status == domain.SessionRunning &&
		hearsMidTurn(last.Harness) && (len(req.AssetIDs) == 0 || h.nodes.steersFiles(last.NodeID)) && !req.ForceNewSession &&
		req.onlyTool == "" && !heldToOne(h, last.ID) && joins(ctx, h, req, last)
	if f.Instead || canJoin {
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
	if f.Status == store.FollowupSent {
		return SendResult{ChatID: th.ChatID, ThreadID: th.ID}, nil
	}
	turns, _, _ = underWay(ctx, h, th.ID)
	res.heldID = f.ID
	res.StatusText = followupNote(ctx, h, f, turns)
	if f.Status == store.FollowupHeld && !f.Instead && cur.ID != "" && !req.Urgent && !req.answers {
		considerFollowup(ctx, h, req, th, last, cur, waiting, f)
	}
	return res, nil
}

// heldToOne tells whether the running turn has a single tool. What the owner says
// meanwhile could not be done in it.
func heldToOne(h *Hub, id domain.SessionID) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.turnPrompt[id].onlyTool != ""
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
	next.Model, next.CWD = pick(req.Model, last.Model), cmp.Or(req.CWD, last.CWD)
	if name := pick(req.NodeName, ""); name != "" {
		next.NodeID = deviceCalled(ctx, h, name)
	}
	on, _ := h.store.GetNode(ctx, next.NodeID)
	next.Model = nameOn(on, next.Harness, next.Model)
	next.Effort = effortOn(on, next.Harness, next.Model, pick(req.Effort, last.Effort))
	if !req.PickedNode && req.Tier == "" && len(req.Labels) == 0 && !req.ForceNewSession && whyOther(last, next) == "" {
		req.NodeName, req.Harness, req.Model, req.Effort, req.CWD = "", "", "", "", ""
	}
	return req
}

// ownTerms tells whether a turn has a tier of its own and not the conversation's.
// So has the one that a conversation began with, until he allows less there.
func ownTerms(ctx context.Context, h *Hub, sess domain.Session, turn store.MissionMailboxItem) bool {
	h.mu.Lock()
	placed := h.turnPrompt[sess.ID].placed
	h.mu.Unlock()
	return placed || beganWith(ctx, h, sess.ThreadID, turn.InputID) && !narrowedSince(ctx, h, sess.ThreadID, time.Time{})
}

// cutOff tells whether contact with a turn is lost, and nobody knows yet how far
// it got.
func cutOff(h *Hub, turn store.MissionMailboxItem) bool {
	h.mu.Lock()
	_, cut := h.recoveries[turn.ID]
	h.mu.Unlock()
	return cut || !h.nodes.IsOnline(turn.NodeID)
}

// stoppedToNarrow is what to say of a turn that ends because of words that take
// rights away. The owner did not press stop, and it goes on right after.
func stoppedToNarrow(ctx context.Context, h *Hub, tid domain.ThreadID, turn string, ev protocol.NodeEventParams) string {
	list, _ := h.store.Followups(ctx, tid)
	i := slices.IndexFunc(list, func(f store.Followup) bool { return f.Narrower && f.Past == turn })
	now := slices.ContainsFunc(list, func(f store.Followup) bool { return f.Now && f.Past == turn })
	switch {
	case i < 0 && now && ev.EventType != protocol.EventSessionCompleted:
		return say.T("已停下手头这一步，先办你刚说的这句。")
	case i < 0:
		return ""
	case ev.EventType == protocol.EventSessionCompleted && list[i].Again != "":
		f := list[i]
		f.Status, f.Turn = store.FollowupSent, turn // those very words
		_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld)
		return say.T("上一轮刚好做完，没有再做一遍。")
	case ev.EventType == protocol.EventSessionCompleted:
		return say.T("上一轮刚好做完，接下来按新的权限继续。")
	case unpack(list[i]).PermissionMode == domain.PermPlan:
		return say.T("已停下，改成只读继续。")
	}
	return say.T("已停下，按新的权限继续。")
}

// errNextTurn is for words the running turn cannot take in. They wait.
var errNextTurn = errors.New("for the next turn")

// errFilesStay is for words that wait because their files did not get to the device.
var errFilesStay = say.Errorf("附件没有传到设备上，这句仍会按原顺序发")

// addToTurn hands words to the running turn and waits for the device to say
// whether it took them in.
func addToTurn(ctx context.Context, h *Hub, req SendRequest, chat domain.ChatID, sess domain.Session, owner ownerContext) (SendResult, error) {
	f := *req.adding
	words := req.modelPrompt
	if owner.render() != "" {
		if err := h.store.SetSystemState(ctx, "personalized:"+string(sess.ID), "1"); err != nil {
			return SendResult{}, err
		}
	}
	if owner.render() != "" || owner.Named != "" || owner.Whose != "" || owner.Sends {
		if extra, _ := h.turnDelta(ctx, sess, true, owner, domain.WorkingStateLedger{}, ""); extra != "" {
			words += "\n\n" + extra
		}
	}
	d, err := h.store.OpenDraft(ctx, sess.ThreadID, sess.ID)
	if err != nil {
		return SendResult{}, err
	}
	broken := seamOf(strings.TrimSpace(d.Text))
	if said := halfWritten(broken, "你正在写的回答到这里停下了，先回应本人刚说的。原来那篇要是还得写，"); said != "" {
		words += "\n\n" + said
		if err := expectAgain(ctx, h, sess.ID, domain.MessageID("msg_"+strings.TrimPrefix(d.ID, "part_"))); err != nil {
			return SendResult{}, err
		}
	}
	f.Status = store.FollowupSending
	if ok, err := h.store.MoveFollowup(ctx, f, store.FollowupHeld); err != nil || !ok {
		return SendResult{}, cmp.Or(err, errNextTurn)
	}
	if f, err = handOverWords(ctx, h, f, sess.ID, sess.NodeID, words); f.Status != store.FollowupSent {
		return SendResult{}, cmp.Or(err, errNextTurn)
	}
	return SendResult{ChatID: chat, ThreadID: sess.ThreadID, SessionID: sess.ID, NodeID: sess.NodeID, NodeName: nameOfDevice(ctx, h, sess.NodeID), Tier: sess.Tier,
		Harness: sess.Harness, Model: sess.Model, Effort: sess.Effort, Steered: true, WorktreeMode: "none", PrefixHash: sess.PrefixHash}, nil
}

// handOverWords returns the sentence as it stands after the device was asked.
// Without an answer it stays "sending". Asked again under the same number, the
// device says what became of it and does not take it in twice. The error is there
// if its files are why it still waits.
func handOverWords(ctx context.Context, h *Hub, f store.Followup, sid domain.SessionID, node domain.NodeID, words string) (store.Followup, error) {
	asked := time.Now().UTC() // the answer may be here before the device says that it took them in
	desk, event := intoDesk(ctx, h, f)
	words += desk
	req := unpack(f)
	var why error
	shown, files, err := attachments(ctx, h, req.AssetIDs)
	if err != nil { // the file is gone, and its next turn says so
		err = feishu.RefusalError(err.Error())
	} else {
		err = h.nodes.SendSteer(ctx, node, protocol.SteerTurnParams{CommandID: f.ID, SessionID: sid, Prompt: words, Attachments: files})
	}
	var refused *protocol.WireError
	switch {
	case err == nil:
		th, e := h.store.GetThread(ctx, f.ThreadID)
		if _, e2 := sayWords(ctx, h, req, asNotice(domain.Message{ChatID: th.ChatID, ThreadID: f.ThreadID, SenderType: "user", SenderID: req.Channel, Direction: "inbound", Content: f.Text, Attachments: shown, ExternalMsgID: f.Key, CreatedAt: asked}, req)); cmp.Or(e, e2) != nil {
			return f, nil // asked about again
		}
		f.Status = store.FollowupSent
		if event != "" {
			_ = h.store.CarryDeskEvents(ctx, f.Turn, []string{event}, false)
		}
		// Another executor that takes the turn over has to know them too.
		h.mu.Lock()
		turn := h.turnPrompt[sid]
		inTime := turn.text != ""
		if inTime {
			turn.text += "\n\n" + req.Prompt
			turn.modelPrompt += "\n\n" + req.modelPrompt
			turn.assets = slices.Concat(turn.assets, req.AssetIDs)
			h.turnPrompt[sid] = turn
		}
		h.mu.Unlock()
		if !inTime {
			if recorded(ctx, h, f.ThreadID); isEnding(h, f.ThreadID) {
				return f, nil // asked about again
			}
			switch missed, acted := tookOverWithout(ctx, h, f, sid); {
			case missed && acted:
				giveBack(ctx, h, f, say.Later("换成别的执行器了，不确定之前那个有没有照做"))
				f.Status = store.FollowupUnsent
				return f, nil
			case missed:
				f.Status, f.Turn, f.Instead = store.FollowupHeld, "", false
			}
		}
		if f.Instead {
			defer giveUpSteps(ctx, h, sid) // once the words are known to be there
		}
	case errors.As(err, &refused) || errors.As(err, new(feishu.RefusalError)) || errors.Is(err, errNodeOffline) || errors.Is(err, errOldDevice):
		f.Status, f.Turn, f.Instead = store.FollowupHeld, "", false
		if refused != nil && refused.Code == protocol.CodeNoFiles {
			why = errFilesStay
		}
	default:
		return f, nil
	}
	_, _ = h.store.MoveFollowup(ctx, f, store.FollowupSending)
	return f, why
}

// tookOverWithout tells whether somebody took a turn over without the words that
// the device says it took in, and whether the first executor did anything after
// they were said, so that they may be done already.
func tookOverWithout(ctx context.Context, h *Hub, f store.Followup, sid domain.SessionID) (missed, acted bool) {
	last, _, err := h.store.LastTurn(ctx, f.ThreadID)
	if err != nil || last.Item.SessionID == sid {
		return false, false
	}
	acts, err := h.store.ActsAfter(ctx, sid, 0)
	return true, err != nil || slices.ContainsFunc(acts, func(run domain.ToolRun) bool { return run.StartedAt.After(f.At) })
}

// recorded waits until the end of a turn is written down in full. Before that,
// half of it reads like a turn that broke off.
func recorded(ctx context.Context, h *Hub, tid domain.ThreadID) {
	for i := 0; i < 250 && ctx.Err() == nil && isEnding(h, tid); i++ {
		time.Sleep(20 * time.Millisecond)
	}
}

// sendHeld makes the next turn of what waits in a conversation, once its last
// one is over. It returns whose words went out. tried are those that could not be sent
// just now and hold up nobody. The caller holds the conversation.
func sendHeld(ctx context.Context, h *Hub, tid domain.ThreadID, tried ...string) (SendResult, []string) {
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
		gone := formerly(ctx, h, unpack(f).ownerBinding)
		if gone && f.Status == store.FollowupHeld {
			giveBack(ctx, h, f, accountGone)
			list[i].Status = store.FollowupUnsent
		}
		if f.Status != store.FollowupSending {
			continue
		}
		if f.Turn == last.Item.ID && h.nodes.IsOnline(last.Item.NodeID) && !gone {
			list[i], _ = handOverWords(ctx, h, f, last.Item.SessionID, last.Item.NodeID, unpack(f).modelPrompt)
		}
		if list[i].Status == store.FollowupSending && !slices.ContainsFunc(turns, func(d store.Delivery) bool { return d.Item.ID == f.Turn }) {
			giveBack(ctx, h, f, say.Later("不确定设备有没有收到"))
		}
	}
	held := slices.DeleteFunc(list, func(f store.Followup) bool {
		return f.Status != store.FollowupHeld || slices.Contains(tried, f.ID)
	})
	if now, err := h.store.GetLatestSessionByThread(ctx, tid); err == nil && now.Status == domain.SessionDetachedExternal {
		held = slices.DeleteFunc(held, func(f store.Followup) bool {
			anew := unpack(f).ForceNewSession
			if !anew && f.Past != last.Item.ID { // what it was to follow is not coming
				giveBack(ctx, h, f, badEnd(last, domain.SessionDetachedExternal))
			}
			return !anew
		})
	}
	if busy {
		for _, f := range held {
			if len(turns) > 0 && f.Again == "" && f.Past == last.Item.ID && last.Item.StopAt == nil && !cutOff(h, last.Item) {
				f.Past = "" // the device is back and still at it
				_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld)
			}
		}
		held = slices.DeleteFunc(held, func(f store.Followup) bool {
			_, waits, _ := ahead(ctx, h, unpack(f), tid, turns, nil)
			return waits
		})
	} else {
		well := last.State == "done" || status == string(domain.SessionCompleted)
		held = slices.DeleteFunc(held, func(f store.Followup) bool {
			done := well && f.Again != "" && (f.Again == last.Item.ID || f.Message == last.Item.InputID)
			if done {
				f.Status, f.Turn = store.FollowupSent, last.Item.ID
				_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld)
			}
			return done
		})
		if !never && (last.Item.StopAt != nil || !well && !onlyWaited(ctx, h, last, status)) {
			w, waits, _ := limitWaitIn(ctx, h, tid)
			after := waits && !w.Over && !slices.ContainsFunc(held, w.overtakenBy) // they come after that
			why := badEnd(last, domain.SessionStatus(status))
			stopped := last.Item.StopAt != nil && status != string(domain.SessionDetachedExternal)
			if slices.ContainsFunc(held, func(f store.Followup) bool { return f.Narrower && f.Past == last.Item.ID }) {
				stopped = false
				why = say.Later("你收窄了权限，上一轮先停下了")
			}
			held = slices.DeleteFunc(held, func(f store.Followup) bool {
				// How it went with what others asked is nothing to the owner.
				// A task does not go by what came before it.
				if req := unpack(f); f.Past == last.Item.ID || req.firing != nil || last.Item.Others && !byOthers(ctx, h, req) {
					return false
				}
				if !after {
					f.OwnerStopped = stopped
					giveBack(ctx, h, f, why)
				}
				return true
			})
		}
	}
	slices.SortStableFunc(held, func(a, b store.Followup) int { // what he did not want to wait goes first
		switch {
		case a.Now == b.Now:
			return 0
		case a.Now:
			return -1
		}
		return 1
	})
	for len(held) > 0 {
		req := due(ctx, h, held[0])
		if awaits(ctx, h, held[0]) == "" {
			if release, ok := itsTurn(ctx, h, held[0]); ok {
				res, ids, err := sendWaitingWord(ctx, h, held[0], req)
				if release(); err != nil {
					return sendHeld(ctx, h, tid, append(tried, held[0].ID)...)
				}
				return res, ids
			}
		}
		if ordinary(held[0], req) {
			break // Never let an available device reorder two ordinary requests.
		}
		held = held[1:]
	}
	return SendResult{}, nil
}

// due is a sentence as it goes out now. The owner may allow less by now than
// when he said it.
func due(ctx context.Context, h *Hub, f store.Followup) SendRequest {
	req := unpack(f)
	req.PermissionMode = turnTier(ctx, h, req, f.At)
	if f.AutoApart {
		req.PermissionMode = domain.PermPlan
	}
	return req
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

// Each ordinary followup owns its own delivery and reply, even with identical settings.
func sendWaitingWord(ctx context.Context, h *Hub, f store.Followup, req SendRequest) (SendResult, []string, error) {
	req.together = []store.Followup{f}
	card := h.feishuLive.cardOf(replyRow(ctx, h, req))
	var res SendResult
	err := inDefaultProject(ctx, h, &req) // the look back that it waited for is over
	if err == nil {
		res, err = start(ctx, h, req)
	}
	switch {
	case errors.Is(err, store.ErrStopped): // it stands in the conversation as any other turn that was stopped
		res = SendResult{ThreadID: req.ThreadID, RouteAction: "status_reply", StatusText: err.Error()}
	case err != nil:
		why := failureReason(ctx, h, err)
		if req.firing != nil {
			why = whyNot(domain.Trigger{ID: req.firing.Trigger, LastError: f.Why}, err)
		}
		giveBack(ctx, h, f, why)
		return res, nil, err
	default:
		res.RouteAction = "append_warm"
		if req.feishuRoute != nil && card == nil {
			noLonger(ctx, h, f, say.T("这句已发出。"))
		}
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": req.ThreadID})
	if card != nil && res.RouteAction != "status_reply" {
		joinTurn(ctx, h, card.outboxID, res)
		h.feishuLive.showAgain(ctx, card, res)
	} else {
		answerLater(ctx, h, req, res)
	}
	return res, []string{f.ID}, nil
}

// giveBack leaves it to whoever said it whether it is sent after all.
func giveBack(ctx context.Context, h *Hub, f store.Followup, why string) {
	req := unpack(f)
	if req.notification != nil {
		recordUnsent(ctx, h, req)
		return
	}
	if req.firing != nil { // nobody is there to say it again
		if f.Status == store.FollowupHeld { // or its turn is on record and tells how that went
			f.Why = why
			_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld) // tried again until stopWaiting
		}
		return
	}
	f.Status, f.Why, f.Turn = store.FollowupUnsent, why, ""
	if ok, err := h.store.MoveFollowup(ctx, f, store.FollowupHeld, store.FollowupSending, store.FollowupSent); err != nil || !ok {
		return
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
	if req := unpack(f); former(ctx, h, req.feishuRoute) { // or its card would follow what he does with it on the page
		endWait(ctx, h, req, say.T("没发出去：%s", say.T(accountGone)), feishu.TurnStateUnsent)
	} else if req.feishuRoute != nil {
		noLonger(ctx, h, f, followupNote(ctx, h, f, nil))
	}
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
func endWait(ctx context.Context, h *Hub, req SendRequest, words string, state feishu.TurnState) bool {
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
	open, _ := h.store.PatchOutbox(ctx, row, OutboxPayload{Text: words, Shown: feishu.Shown{State: state}})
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
	if req.feishuRoute == nil || former(ctx, h, req.feishuRoute) || ctx.Value(answering{}) == req.followup {
		return
	}
	if res.RouteAction == "status_reply" && endWait(ctx, h, req, res.StatusText, feishu.TurnStateUnsent) {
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
		feishu.Log("消息 %s 接不上原来的回复: %v", req.feishuRoute.ReplyTo, err)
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
	case status == domain.SessionDetachedExternal:
		return say.Later("这条对话已经转到终端里继续")
	case last.Item.StopAt != nil || last.State == "interrupted":
		return say.Later("你停止了上一轮")
	case status == domain.SessionPausedQuota:
		return say.Later("上一轮碰到限流或额度用完了")
	case status == domain.SessionOutcomeUnknown:
		return say.Later("上一轮中途断了，不确定做到哪了")
	}
	return say.Later("上一轮没有做完")
}

// awaits names the device a sentence has to go to if that one is away. A scheduled task
// goes to whichever can do it, unless the owner has picked one.
func awaits(ctx context.Context, h *Hub, f store.Followup) string {
	req := unpack(f)
	if name := strings.TrimSpace(req.NodeName); name != "" && !strings.EqualFold(name, "auto") {
		return offline(ctx, h, deviceCalled(ctx, h, name))
	}
	if req.ThreadID = ""; req.firing != nil && canBegin(ctx, h, req) { // in a new conversation
		return ""
	}
	last, err := h.store.GetLatestSessionByThread(ctx, f.ThreadID)
	if err == nil {
		last, err = goesOnIn(ctx, h, req, last)
	}
	if err != nil || len(req.Nodes) == 0 && movesOn(ctx, h, last) {
		return ""
	}
	return offline(ctx, h, last.NodeID)
}

// followupNote says how a sentence stands that has not gone out.
func followupNote(ctx context.Context, h *Hub, f store.Followup, turns []store.Delivery) string {
	if f.Status == store.FollowupHeld && !f.Now && unpack(f).Urgent {
		return say.T(noCutIn)
	}
	if f.Status == store.FollowupApart {
		return say.T("已另开")
	}
	if f.Status == store.FollowupUnsent {
		if carriedAuto(f) {
			f.Why = carriedRefusal
		}
		return say.T("没有送到：%s。", strings.TrimRight(say.T(f.Why), "。."))
	}
	if last, err := h.store.GetLatestSessionByThread(ctx, f.ThreadID); err == nil && last.Status == domain.SessionDetachedExternal && !unpack(f).ForceNewSession {
		return say.T(untilHandedBack)
	}
	var cur store.MissionMailboxItem
	if len(turns) > 0 && !goesPast(ctx, h, unpack(f), turns) {
		cur = turns[len(turns)-1].Item
		if away := offline(ctx, h, cur.NodeID); away != "" {
			way := ""
			if mayStop(ctx, h, unpack(f), f.ThreadID, turns) {
				way = wayOut(ctx, h, f.ThreadID)
			}
			return say.T("%s，等它回来再发。%s", away, way)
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
	case f.Now && cur.StopAt != nil && f.Past == cur.ID:
		return say.T("正在停下手头这一步，停好就办这句")
	case cur.StopAt != nil && f.Past == cur.ID:
		return say.T("等它停下就发")
	case cur.ID == "" && unpack(f).firing != nil:
		_, _, words := whatFor(ctx, h, f)
		return words
	}
	if len(stepsAsked(ctx, h, cur.SessionID)) > 0 {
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
		h.drainMission(ctx, mid, tid)
		settleAnswered(ctx, h, tid, mid)
	}
}

// settleAnswered looks again whether what waited its turn is over, which could not be told
// while the turn was still being wound up.
func settleAnswered(ctx context.Context, h *Hub, tid domain.ThreadID, mid domain.MissionID) {
	if c, err := h.store.Control(ctx, mid); err == nil && c.PutOff && c.Thread == tid {
		h.settleIdleTurn(ctx, mid, c)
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
	goOnAfterLimits(ctx, h)
}

// endTurn settles a turn and goes on with what waited for it.
func (h *Hub) endTurn(ctx context.Context, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, meta turnMeta) error {
	var did struct {
		Files []protocol.TurnFile `json:"files"`
	}
	_ = json.Unmarshal(ev.Payload, &did)
	if err := h.store.NoteFiles(ctx, commandID(meta.ID, meta.Command), sess.ID, did.Files); err != nil {
		return err
	}
	// Some executors report changed files only with their final event.
	if len(did.Files) > 0 && meta.Command != "" {
		if err := leaveForWork(ctx, h, th.ID, sess.ID, meta.Command, true); err != nil {
			return err
		}
	}
	ctx = turnEnded(ctx)
	windingUp(h, th.ID, 1)
	err := h.finishTurn(ctx, ev, th, sess, meta)
	windingUp(h, th.ID, -1)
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
	if err != nil {
		return err
	}
	after := context.WithValue(context.WithoutCancel(ctx), nodeReadLoopKey{}, nil)
	turn, wrote := commandID(meta.ID, meta.Command), len(did.Files) > 0
	if back, asked := backAsked(ctx, h, th.ID); asked {
		go func() {
			back.happen(after, h, th, ev.EventType == protocol.EventSessionCompleted)
			lookAfter(after, h, th, turn, wrote)
			tendDesk(after, h)
		}()
		return nil
	}
	go func() {
		lookAfter(after, h, th, turn, wrote)
		tendDesk(after, h)
	}()
	goOn(ctx, h, th.ID, th.MissionID)
	go watchMeeting(context.WithoutCancel(ctx), h)
	go advanceParallel(context.WithoutCancel(ctx), h)
	return nil
}

// turnedAway keeps the words of a turn that a device was too busy to begin, or
// that reached it while it was shutting down. sendWaiting tries again.
func turnedAway(ctx context.Context, h *Hub, id string, refused *protocol.WireError) {
	if refused == nil || refused.Code != protocol.CodeBusy || backInLine(ctx, h, id, refused, nil) {
		return
	}
	turns, _ := h.store.LiveTurns(ctx, "")
	if i := slices.IndexFunc(turns, func(d store.Delivery) bool { return d.Item.ID == id }); i >= 0 {
		freeBehind(ctx, h, turns[i].Item)
		_ = endHere(ctx, h, turns[i], map[string]any{"message": say.T("设备正忙或正在重启，没能开始")})
	}
}

// backInLine has the words of a turn that has not begun wait again. That does not
// work for Alex's own steps, nor if the turn cannot be put together again. req is as for
// begunWith.
func backInLine(ctx context.Context, h *Hub, id string, why error, req *SendRequest) bool {
	turns, _ := h.store.LiveTurns(ctx, "")
	i := slices.IndexFunc(turns, func(d store.Delivery) bool { return d.Item.ID == id })
	if i < 0 {
		return true // over already
	}
	it := turns[i].Item
	ctx, release := hold(ctx, h, it.ThreadID)
	defer release()
	// A turn that never began failed nobody, the words behind it included.
	if offSince(ctx, h, it.Firing) {
		freeBehind(ctx, h, it)
		_ = endStopped(ctx, h, turns[i], true)
		sendHeld(ctx, h, it.ThreadID)
		return true
	}
	words, err := begunWith(ctx, h, it, req)
	if err != nil {
		return false
	}
	gone := waitAgain(ctx, h, it, words)
	closeUnsent(ctx, h, QueuedTurn{ThreadID: it.ThreadID, SessionID: it.SessionID, NodeID: it.NodeID, Dispatch: protocol.DispatchCommandParams{CommandID: id}}, why)
	if last, _, err := h.store.LastTurn(ctx, it.ThreadID); err == nil && last.Item.ID == id && last.Item.StopAt != nil {
		keepBack(ctx, h, it.ThreadID) // the owner stopped it while it was on its way
	}
	for _, f := range gone {
		goneBefore(ctx, h, f)
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": it.ThreadID})
	return true
}

// begunWith lists the sentences a turn was begun with. There are none if it is
// Alex's own step or cannot be put together again. req is what asked for it, if
// the caller still has that. Record Past on insertion: reconciliation can
// already see a held sentence before waitAgain moves it out of the transcript.
func begunWith(ctx context.Context, h *Hub, it store.MissionMailboxItem, req *SendRequest) ([]store.Followup, error) {
	words, err := h.store.FollowupsOf(ctx, it.ID)
	if err != nil || len(words) > 0 && (it.Firing == nil || unpack(words[0]).firing != nil) {
		return words, err
	}
	if req == nil || it.Firing != nil { // what the owner has said into the run of a task did not begin it
		f, err := asFollowup(ctx, h, it, it.ID)
		return append([]store.Followup{f}, words...), err
	}
	sess, err := h.store.GetSession(ctx, it.SessionID)
	if req.switchedFrom != "" || req.missionItemID != "" {
		err = errFollowupGone
	}
	if err != nil {
		return nil, err
	}
	again := *req
	again.ThreadID = it.ThreadID // it may have begun the conversation
	f := store.Followup{ID: domain.NewID("flw"), ThreadID: it.ThreadID, Key: req.ExternalMsgID, Text: req.Prompt, Status: store.FollowupHeld, At: it.EnqueuedAt, Message: it.InputID, Past: it.ID, AutoApart: it.AutoApart, Request: pack(asBefore(ctx, h, again, sess))}
	return []store.Followup{f}, h.store.AddFollowup(ctx, f)
}

// waitAgain puts the words of a turn that never began back among those that wait.
// It failed nobody, the words behind it included. A task may say something else by
// now. It returns those that were taken back while they were on their way.
func waitAgain(ctx context.Context, h *Hub, it store.MissionMailboxItem, words []store.Followup) (gone []store.Followup) {
	freeBehind(ctx, h, it)
	for _, f := range words {
		if run := unpack(f).firing; run != nil {
			if tr, err := h.store.GetTrigger(ctx, run.Trigger); err == nil {
				f = reworded(ctx, h, tr, f)
			}
		}
		recalled := isRecalled(ctx, h, f.Message)
		if f.Status, f.Turn, f.Past, f.Why = store.FollowupHeld, "", it.ID, ""; recalled {
			f.Status = store.FollowupDropped
		}
		if _, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld, store.FollowupSent); recalled {
			h.feishuLive.endRecalled(ctx, f.Key)
			gone = append(gone, f)
		}
	}
	return gone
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

// freeBehind lets the words behind a turn go out however that ends.
func freeBehind(ctx context.Context, h *Hub, it store.MissionMailboxItem) {
	behind, _ := h.store.Followups(ctx, it.ThreadID)
	for _, f := range behind {
		if f.Status == store.FollowupHeld && f.Message != it.InputID {
			f.Past = it.ID
			_, _ = h.store.MoveFollowup(ctx, f, store.FollowupHeld)
		}
	}
}

// toBegin returns the last turn of a conversation, and the sentence that Alex sends
// there by itself: the one it was begun with if a device had no room for it, or else
// the first that waits for a device to come back.
func toBegin(ctx context.Context, h *Hub, tid domain.ThreadID) (last store.Delivery, f store.Followup, err error) {
	last, _, err = h.store.LastTurn(ctx, tid)
	if errors.Is(err, sql.ErrNoRows) {
		return last, f, nil
	}
	waiting, e := h.store.Followups(ctx, tid)
	i := slices.IndexFunc(waiting, func(f store.Followup) bool { return f.Status == store.FollowupHeld && f.Message == last.Item.InputID })
	if i < 0 {
		i = slices.IndexFunc(waiting, func(f store.Followup) bool { return f.Status == store.FollowupHeld && awaits(ctx, h, f) != "" })
	}
	if i >= 0 {
		f = waiting[i]
	}
	return last, f, cmp.Or(err, e)
}

// yetToBegin lists the last turns of conversations where Alex sends something by
// itself, see toBegin. Without a conversation it lists all of them.
func yetToBegin(ctx context.Context, h *Hub, tid domain.ThreadID) (list []store.Delivery, err error) {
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

// keepBack keeps what is still to begin from going out, and reports whether there
// was anything. As after any stop, only the owner sends what waited there. The caller
// holds the conversation.
func keepBack(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	last, begins, _ := toBegin(ctx, h, tid)
	if begins.ID == "" {
		return false
	}
	it, stopped := last.Item, say.T("已停止，还没开始做。")
	refused := begins.Message == it.InputID // or its device is away, and that turn is another matter
	if refused {
		notFailed(ctx, h, it)
	}
	waiting, _ := h.store.Followups(ctx, tid)
	for _, f := range waiting {
		switch {
		case f.Status != store.FollowupHeld:
		case unpack(f).firing != nil && begins.ID == f.ID:
			_, _ = dropKept(ctx, h, f, say.T("你让它停了")) // it comes round again
		case refused && f.Message != it.InputID:
			f.OwnerStopped = true
			giveBack(ctx, h, f, say.Later("你停止了上一轮"))
		default:
			// First, or its card finds no turn and says that it failed.
			if refused {
				h.feishuLive.OnSessionTerminal(ctx, tid, it.SessionID, feishu.TurnStateCanceled, stopped)
			}
			endWait(ctx, h, unpack(f), stopped, feishu.TurnStateCanceled) // a restart may have left no card to say so
			noLonger(ctx, h, f, say.T("已停止，这句不会再发。"))
			f.Status, f.Why, f.OwnerStopped = store.FollowupUnsent, say.Later("你让它停了"), true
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
	if last, session, err := h.store.LastTurn(ctx, f.ThreadID); err == nil && last.Item.InputID == f.Message && session != string(domain.SessionDetachedExternal) {
		notFailed(ctx, h, last.Item)
	}
}

// asFollowup stores the sentence a turn was begun with as one that waits.
func asFollowup(ctx context.Context, h *Hub, it store.MissionMailboxItem, past string) (store.Followup, error) {
	if it.Firing != nil {
		f, err := keptRun(ctx, h, it)
		if err == nil {
			f.Past = past
			err = h.store.AddFollowup(ctx, f)
		}
		return f, err
	}
	sess, err := h.store.GetSession(ctx, it.SessionID)
	msgs, e := h.store.ListMessages(ctx, it.ThreadID, 40)
	if err = cmp.Or(err, e); err != nil {
		return store.Followup{}, err
	}
	h.mu.Lock()
	turn := h.turnPrompt[it.SessionID]
	h.mu.Unlock()
	i := slices.IndexFunc(msgs, func(m domain.Message) bool { return m.ID == it.InputID })
	for i >= 0 && turn.controlNotice == "" && (msgs[i].SenderType != "user" || msgs[i].SenderID == "handoff") {
		i-- // another executor was asked with a copy of what the owner said
	}
	if i < 0 || msgs[i].SenderID == "mission" || turn.text == "" && !msgs[i].Recalled || turn.goesOn {
		return store.Followup{}, errFollowupGone
	}
	m := msgs[i]
	// Without a tier of its own it goes by the conversation, whose tier may change until it goes out.
	req := SendRequest{Channel: m.SenderID, ThreadID: it.ThreadID, NodeName: string(sess.NodeID), Tier: sess.Tier, Harness: sess.Harness, Model: cmp.Or(sess.Model, "default"),
		Effort: cmp.Or(sess.Effort, "default"), PermissionMode: turn.picked, directoryAuto: turn.directoryAuto, CWD: sess.CWD, Labels: turn.labels, Prompt: turn.text, ExternalMsgID: m.ExternalMsgID,
		modelPrompt: turn.modelPrompt, by: turn.by, ownerBinding: turn.ownerBinding, placed: turn.placed, small: turn.small, saidAt: turn.saidAt, controlNotice: turn.controlNotice, onlyTool: turn.onlyTool}
	if !slices.Equal(sess.ScopeRoots, []string{sess.CWD}) {
		req.ScopeRoots = sess.ScopeRoots
	}
	for _, a := range m.Attachments {
		req.AssetIDs = append(req.AssetIDs, a.ID)
	}
	if err = answersInFeishu(ctx, h, &req, m); err != nil {
		return store.Followup{}, err
	}
	f := store.Followup{ID: domain.NewID("flw"), ThreadID: it.ThreadID, Key: m.ExternalMsgID, Text: turn.text, Status: store.FollowupHeld, At: turn.asked, Message: m.ID, Past: past, AutoApart: it.AutoApart, Request: pack(req)}
	_, _ = h.store.PatchOutbox(ctx, replyRow(ctx, h, req), OutboxPayload{Shown: feishu.Shown{Turn: m.ID}}) // not the copy, which is gone for good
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
	var p OutboxPayload
	if err = cmp.Or(err, e, json.Unmarshal([]byte(row.PayloadJSON), &p)); err != nil {
		return err
	}
	to := p.address()
	to.Inbound = p.Inbound
	req.ExternalChatID, req.feishuRoute = chat.ExternalChatID, &to
	return nil
}

// returnWords takes the words back whose turn never left before the Hub went
// away. Called before anything looks at the turns.
func returnWords(ctx context.Context, h *Hub) error {
	sessions, err := h.store.ReturnFollowups(ctx)
	for _, sid := range sessions {
		letSessionGo(ctx, h, sid)
		if s, err := h.store.GetSession(ctx, sid); err == nil {
			skipBack(ctx, h, s.ThreadID)
		}
	}
	return err
}

// skipBack is for the words that were said behind a turn that is no more. The one before
// it was over by then, and how it ended does not hold them back.
func skipBack(ctx context.Context, h *Hub, tid domain.ThreadID) {
	if last, _, err := h.store.LastTurn(ctx, tid); err == nil {
		freeBehind(ctx, h, last.Item)
	}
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
	if res, done, err := splitReceipt(ctx, h, *req); done || err != nil {
		return res, done, err
	}
	// Anybody who reads the conversation sees the number, so it does not prove who
	// said it. Feishu sends its own messages again itself.
	again := func(it thing) error {
		if req.feishuRoute == nil && may(ctx, h, whoSays(ctx, h, *req), it) != changes {
			return errHisWords
		}
		return nil
	}
	same := func(tid domain.ThreadID, text string) bool {
		bounded, _, _ := domain.BoundTaskReport(req.Prompt, "")
		return (req.ThreadID == "" || req.ThreadID == tid) && (text == req.Prompt || text == bounded)
	}
	f, err := h.store.FollowupBy(ctx, "", req.ExternalMsgID)
	if err == nil && same(f.ThreadID, f.Text) && f.Status == store.FollowupDropped && f.Withdrawn {
		return SendResult{ThreadID: f.ThreadID, RouteAction: "dropped"}, true, nil
	}
	if err == nil && same(f.ThreadID, f.Text) && f.Status == store.FollowupApart {
		return SendResult{ThreadID: f.ThreadID, RouteAction: "moved", StatusText: say.T("已另开")}, true, nil
	}
	if err == nil && same(f.ThreadID, f.Text) && f.Status != store.FollowupDropped {
		if res, done, err := sayNarrower(ctx, h, *req, f.ThreadID, f.Message); done || err != nil {
			return res, done, err
		}
		if f.Status == store.FollowupUnsent {
			if err = again(thing{"words", f.ID}); err != nil {
				return SendResult{}, true, err
			}
			if err = resend(ctx, h, f.ID, req.ownerBinding); err == nil {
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
			if req.PermissionMode != "" && narrower(req.PermissionMode, tierOf(ctx, h, w.Request)) {
				if err = askNarrower(ctx, h, log.ID, req.PermissionMode); err != nil {
					return SendResult{}, false, err
				}
			}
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
	if res, done, err := sayNarrower(ctx, h, *req, m.ThreadID, m.ID); done || err != nil {
		return res, done, err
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
	fromOutside(ctx, h, req)
	return SendResult{}, false, again(thing{"message", string(m.ID)})
}

// sayNarrower is for a sentence of the owner's that comes once more under its
// number, now with less room than it has. It is no second one. If it has not gone
// out, it does so with what is picked now. If a turn is at it, that is stopped and
// goes on with less. done tells whether there was anything to change.
func sayNarrower(ctx context.Context, h *Hub, req SendRequest, tid domain.ThreadID, message domain.MessageID) (res SendResult, done bool, err error) {
	if req.PermissionMode == "" || req.ownerBinding != webOwner {
		return res, false, nil
	}
	th, err := h.store.GetThread(ctx, tid)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return res, false, err
	}
	log, err := h.store.RouteFor(ctx, req.ExternalMsgID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return res, false, err
	}
	// Alex found this conversation for it, which was there before.
	req.placed = req.ThreadID == "" && foundByAlex(th, log)
	ctx, release := hold(ctx, h, tid)
	defer release()
	req.ThreadID = tid
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if errors.Is(err, sql.ErrNoRows) { // Alex answered it by itself
		return res, false, nil
	}
	turns, busy, e := underWay(ctx, h, tid)
	waiting, e2 := h.store.Followups(ctx, tid)
	if err = cmp.Or(err, e, e2); err != nil {
		return res, false, err
	}
	has := cmp.Or(log.Permission, last.PermissionMode)
	k := slices.IndexFunc(waiting, func(f store.Followup) bool { return f.Key == req.ExternalMsgID })
	if k >= 0 {
		has = tierOf(ctx, h, due(ctx, h, waiting[k]))
	}
	if !narrower(req.PermissionMode, has) {
		return res, false, nil
	}
	if log.Permission = req.PermissionMode; log.ID != "" { // moved, it takes that along
		if err = h.store.SaveRoute(ctx, log); err != nil {
			return res, false, err
		}
	}
	if k >= 0 {
		f := waiting[k]
		less := unpack(f)
		less.PermissionMode, less.followup, less.message = req.PermissionMode, "", ""
		f.Status = store.FollowupDropped // for the same one with less room
		if _, err = h.store.MoveFollowup(ctx, f, store.FollowupHeld, store.FollowupSending, store.FollowupUnsent); err == nil {
			res, err = sendInto(ctx, h, less)
		}
		return res, true, err
	}
	if len(turns) > 0 && narrower(req.PermissionMode, last.PermissionMode) {
		cur := turns[len(turns)-1].Item
		heard, err := h.store.FollowupsOf(ctx, cur.ID)
		if err != nil {
			return res, false, err
		}
		if cur.InputID == message || slices.ContainsFunc(heard, func(f store.Followup) bool { return f.Message == message }) {
			req.message, req.again = message, cur.ID
			if req.placed {
				err = asItWas(ctx, h, &req)
			}
			if err == nil {
				res, err = keepWords(ctx, h, req, last, turns, busy, waiting)
			}
			return res, true, err
		}
	}
	if !req.placed && narrower(req.PermissionMode, tierOf(ctx, h, SendRequest{ThreadID: tid})) {
		err = keepTier(ctx, h, req, req.PermissionMode, tid) // it is over, and this is what he wants from now on
	}
	return res, false, err
}

// askNarrower does the same for a sentence whose place Alex has asked about.
func askNarrower(ctx context.Context, h *Hub, id string, tier domain.PermissionMode) error {
	release, err := holdRoute(h, id)
	if err != nil {
		return err
	}
	defer release()
	log, w, err := waitingFor(ctx, h, id)
	if err != nil {
		return err
	}
	w.Request.PermissionMode, log.Permission = tier, tier
	raw, err := json.Marshal(w)
	if err != nil {
		return err
	}
	log.Waiting = string(raw)
	return h.store.SaveRoute(ctx, log)
}

// sayWords puts what a turn is asked into its conversation. What waited stands
// there sentence by sentence, although it is one turn.
func sayWords(ctx context.Context, h *Hub, req SendRequest, m domain.Message) ([]domain.Message, error) {
	turnTo(ctx, tookSave)
	if req.taken != nil {
		return req.taken.words, nil
	}
	if len(req.together) == 0 {
		m.ID = req.message
		m, err := h.store.SayMessage(ctx, m)
		if err == nil {
			noteSpeaker(ctx, h, req, m.ID)
		}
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
		put, err := h.store.SayMessage(ctx, asNotice(m, one))
		if err != nil {
			return nil, err
		}
		noteSpeaker(ctx, h, one, put.ID)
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
	MovedTitle  string                     `json:"moved_title,omitempty"`
	Message     domain.MessageID           `json:"message_id,omitempty"`
	MovedTo     domain.ThreadID            `json:"moved_to,omitempty"`
	Decision    string                     `json:"decision,omitempty"`
	ID          string                     `json:"id"`
	Text        string                     `json:"text"`
	Status      string                     `json:"status"`
	Note        string                     `json:"note"`
	Attachments []domain.MessageAttachment `json:"attachments,omitempty"`
	At          time.Time                  `json:"at"`
	StopNext    string                     `json:"stop_next,omitempty"`
	Now         bool                       `json:"now,omitempty"` // it can be heard before the turn is over, see sayNow
	Auto        bool                       `json:"auto,omitempty"`
	Apart       bool                       `json:"apart,omitempty"` // it can begin a conversation of its own, see beginApart
}

func followupsIn(ctx context.Context, h *Hub, tid domain.ThreadID) []followupView {
	list, _ := h.store.VisibleFollowups(ctx, tid)
	return followupViews(ctx, h, tid, list)
}

// The timeline must use the same snapshot for the queue state and the link.
func followupViews(ctx context.Context, h *Hub, tid domain.ThreadID, list []store.Followup) []followupView {
	views := []followupView{}
	if len(list) == 0 {
		return views
	}
	turns, _, _ := underWay(ctx, h, tid)
	th, _ := h.store.GetThread(ctx, tid)
	last, _ := h.store.GetLatestSessionByThread(ctx, tid)
	for _, f := range list {
		if f.Again != "" && f.Status == store.FollowupHeld {
			continue // it stands in the conversation
		}
		if f.Status == store.FollowupApart {
			views = append(views, followupView{ID: f.ID, Message: f.Message, Status: f.Status, At: f.At, MovedTo: f.MovedTo, Decision: f.Decision})
			continue
		}
		files, _, _ := attachments(ctx, h, unpack(f).AssetIDs)
		views = append(views, followupView{
			Message: f.Message, Decision: f.Decision, ID: f.ID, Text: f.Text, Status: f.Status, Note: followupNote(ctx, h, f, turns), Attachments: files, At: f.At,
			Now: hearsMidTurn(last.Harness) && canCutIn(ctx, h, f, last, turns), StopNext: stopNextTurn(ctx, h, f, last, turns),
			Auto: carriedAuto(f), Apart: canBeginApart(ctx, h, f, th),
		})
	}
	return views
}

var errFollowupGone = feishu.RefusalError(say.Later("这句已经发出去了，或者已经删掉了"))

// changeFollowup does to a sentence that has not gone out what the owner tapped.
func changeFollowup(ctx context.Context, h *Hub, id string, from []string, change func(*store.Followup) error) error {
	f, err := h.store.FollowupBy(ctx, id, "")
	if errors.Is(err, sql.ErrNoRows) {
		return errFollowupGone
	}
	if err != nil {
		return err
	}
	if err := change(&f); err != nil {
		return err
	}
	ok, err := h.store.MoveFollowup(ctx, f, from...)
	if err == nil && !ok {
		err = errFollowupGone
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
	return err
}

// resend sends what was given back. How the last turn ended does not matter now.
// The owner may do so on the page with what an account said that he had before.
// That makes it his word, for the page alone to answer. Whoever else does so gets
// no more for it than for words of his own.
func resend(ctx context.Context, h *Hub, id, by string) error {
	return resendAs(ctx, h, id, by, false)
}

func resendAs(ctx context.Context, h *Hub, id, by string, auto bool) error {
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
	defer givesWay(ctx, h, f.ThreadID)()
	if err = changeFollowup(ctx, h, id, []string{store.FollowupUnsent}, func(f *store.Followup) error {
		if f.Status != store.FollowupUnsent {
			return errFollowupGone
		}
		if auto != carriedAuto(*f) {
			return say.Errorf("这句话的发送方式已变，请刷新对话后再试")
		}
		if auto && by != webOwner {
			return errHisWords
		}
		f.Status, f.Why, f.Past, f.Narrower = store.FollowupHeld, "", "", false
		f.OwnerStopped = false
		if req := unpack(*f); auto {
			// Keep the sender and hops. This click permits just this turn.
			req.PermissionMode, req.by.Proved = domain.PermAuto, false
			f.Request = pack(req)
		} else if !h.verifiedOwner(ctx, by) {
			req.placed, req.PermissionMode = true, stepTier(ctx, h, store.MissionMailboxItem{ThreadID: f.ThreadID, Permission: least(req.PermissionMode, h.defaultTier(ctx))})
			f.Request = pack(req)
		} else if by == webOwner && formerly(ctx, h, req.ownerBinding) {
			req.Channel, req.by, req.ownerBinding, req.feishuRoute = "web", speaker{Name: theOwner, Proved: req.by.Proved}, by, nil
			f.Request = pack(req)
			_ = h.store.MarkOwnerWord(ctx, f.Message, "", "") // a turn it began before may have left that account's
		}
		if !busy {
			f.Past = last.Item.ID
		}
		return nil
	}); err == nil {
		sendHeld(ctx, h, f.ThreadID)
	}
	return err
}

// drop takes a sentence back that has not gone out. A conversation it leaves empty says so.
func drop(ctx context.Context, h *Hub, id, _ string) error {
	f, err := h.store.FollowupBy(ctx, id, "")
	if errors.Is(err, sql.ErrNoRows) {
		return errFollowupGone
	}
	if err != nil {
		return err
	}
	ctx, release := hold(context.WithoutCancel(ctx), h, f.ThreadID)
	defer release()
	return dropHere(ctx, h, id, say.T("这句已经在网页上删掉，不会再发。"), say.T("你删掉了这句话"))
}

// dropHere has a sentence not go out here. told is for where it was said, why for a
// conversation that is empty without it. The caller holds the conversation.
func dropHere(ctx context.Context, h *Hub, id, told, why string) error {
	f, err := h.store.FollowupBy(ctx, id, "")
	if err == nil && (f.Status == store.FollowupHeld || f.Status == store.FollowupUnsent) {
		// First, or its card finds no turn and says that it failed.
		endWait(ctx, h, unpack(f), told, feishu.TurnStateUnsent)
		noLonger(ctx, h, f, told)
	}
	if err = changeFollowup(ctx, h, id, []string{store.FollowupHeld, store.FollowupUnsent}, func(f *store.Followup) error {
		f.Status, f.Withdrawn = store.FollowupDropped, true
		return nil
	}); err == nil {
		goneBefore(ctx, h, f)
	}
	if err != nil {
		return err
	}
	if empty, e := saysNothing(ctx, h, f.ThreadID, ""); unpack(f).firing != nil || e == nil && empty {
		neverBegan(ctx, h, f, why)
	}
	return nil
}

// whereSaid is for a page that lost its connection while it was sending, and has
// only the number of the sentence. The conversation is empty while Alex still
// asks where the sentence belongs.
func whereSaid(ctx context.Context, h *Hub, number string) (domain.ThreadID, error) {
	if log, err := h.store.RouteFor(ctx, number); err == nil && log.Picked == decide.Split {
		return log.ThreadID, nil
	}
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
	limitWaitRoutes(h, mux)
	answer := func(do func(ctx context.Context, h *Hub, id, by string) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var who SendRequest
			h.identifyWebRequest(r, &who)
			if err := do(r.Context(), h, r.PathValue("id"), who.ownerBinding); err != nil {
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
	mux.HandleFunc("POST /api/v1/followups/{id}/resend", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("mode") != "auto" {
			answer(resend)(w, r)
			return
		}
		if !h.ownerBrowserRequest(r) || !byHisHand(h, r) {
			http.Error(w, say.T(wordsAreHis), http.StatusForbidden)
			return
		}
		if err := resendAs(r.Context(), h, r.PathValue("id"), webOwner, true); err != nil {
			http.Error(w, failureReason(r.Context(), h, err), http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/v1/followups/{id}/now", answer(sayNow))
	mux.HandleFunc("POST /api/v1/followups/{id}/stop-next/{turn}", func(w http.ResponseWriter, r *http.Request) {
		answer(func(ctx context.Context, h *Hub, id, by string) error {
			return cutIn(ctx, h, id, by, r.PathValue("turn"))
		})(w, r)
	})
	mux.HandleFunc("POST /api/v1/followups/{id}/apart", func(w http.ResponseWriter, r *http.Request) {
		var who SendRequest
		h.identifyWebRequest(r, &who)
		res, err := beginApart(context.WithoutCancel(r.Context()), h, r.PathValue("id"), who)
		if err != nil {
			http.Error(w, failureReason(r.Context(), h, err), http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("DELETE /api/v1/followups/{id}", answer(drop))
}
