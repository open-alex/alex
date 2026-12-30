package hub

import (
	"context"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// A positive model answer cannot override a structured dependency. In
// particular the desk keeps work settings separately from its own choices.
func resourceBound(req SendRequest) bool {
	return req.WriteIntent || req.ProjectID != "" || req.Repository != nil || given(req.CWD) != "" ||
		len(req.ScopeRoots)+len(req.AssetIDs)+len(req.Labels)+len(req.Mentions) != 0 ||
		req.Quote != "" || req.Fork != "" || req.quoted != nil || req.Side || req.ForceNewSession ||
		req.MissionID != "" || req.AgentName != "" || req.PersonaName != ""
}

func considerFollowup(ctx context.Context, h *Hub, req SendRequest, th domain.Thread, last domain.Session, cur store.MissionMailboxItem, waiting []store.Followup, f store.Followup) {
	if req.ownerBinding != webOwner || req.Channel != "web" || req.program || req.feishuRoute != nil || req.transfer != nil ||
		f.Past != "" || !ordinary(f, req) || !canBeginApart(ctx, h, f, th) || cur.Others || th.MissionID != "" ||
		last.Status != domain.SessionRunning || cur.SessionID != last.ID || heldToOne(h, last.ID) || len(stepsAsked(ctx, h, last.ID)) > 0 {
		return
	}
	work, err := workChoices(req)
	bound := err != nil || resourceBound(req) || resourceBound(work) || req.modelPrompt != req.Prompt
	var earlier []string
	for _, w := range waiting {
		if other := unpack(w); other.ownerBinding != webOwner || !ordinary(w, other) {
			return
		}
		earlier = append(earlier, w.Text)
	}
	// Only classify the words that actually reached this turn, without its
	// private system prompt, ledger, attachments or internal receipts.
	h.mu.Lock()
	active := h.turnPrompt[last.ID]
	h.mu.Unlock()
	if active.controlNotice != "" || active.text == "" || active.ownerBinding != webOwner {
		return
	}
	if req.review != nil {
		req.review.started = true
	}
	go func() {
		within, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if reviewControl(within, h, req, f, cur.ID) {
			return
		}
		if bound {
			finishDecision(h, f, cur.ID, false, "涉及指定资源、上下文或执行设置")
			return
		}
		ok, reason := judgeFollowup(within, h, active.text, earlier, f.Text)
		finishDecision(h, f, cur.ID, ok, reason)
	}()
}

func finishDecision(h *Hub, initial store.Followup, parent string, ok bool, reason string) {
	ctx, release := hold(context.Background(), h, initial.ThreadID)
	defer release()
	f, err := h.store.FollowupBy(ctx, initial.ID, "")
	if err != nil || f != initial || f.Status != store.FollowupHeld {
		return
	}
	turns, _, err := underWay(ctx, h, f.ThreadID)
	if err != nil || len(turns) != 1 || turns[0].Item.ID != parent || turns[0].Item.StopAt != nil || cutOff(h, turns[0].Item) || isEnding(h, f.ThreadID) {
		return
	}
	sess, err := h.store.GetLatestSessionByThread(ctx, f.ThreadID)
	if err != nil || sess.Status != domain.SessionRunning || sess.ID != turns[0].Item.SessionID || len(stepsAsked(ctx, h, sess.ID)) != 0 {
		return
	}
	if ok {
		if _, err := transferFollowup(ctx, h, f, unpack(f), parent, reason); err == nil {
			return
		}
		reason += "，另开未成功"
	}
	f.Decision = reason + "，按原顺序发"
	if changed, _ := h.store.MoveFollowup(ctx, f, store.FollowupHeld); changed {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
	}
}

// The explicit stop button, /stop, approvals and changes of permission have
// their original paths. Natural-language checks run on a durable queue entry.
type busyReview struct {
	places  []place
	reply   chan SendResult
	started bool
}

func deferBusyCheck(ctx context.Context, h *Hub, req *SendRequest, tid domain.ThreadID, places []place) bool {
	if tid == "" || req.ownerBinding != webOwner || req.quoted != nil || req.Recognition != nil || req.MissionID != "" || !ownWords(ctx, h, *req) {
		return false
	}
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if err != nil || last.Status != domain.SessionRunning || !h.nodes.IsOnline(last.NodeID) || heldToOne(h, last.ID) {
		return false
	}
	if th, e := h.store.GetThread(ctx, tid); e != nil || th.MissionID != "" || !h.localProfileAllowed(ctx, th) {
		return false
	}
	h.mu.Lock()
	active := h.turnPrompt[last.ID]
	h.mu.Unlock()
	if active.controlNotice != "" || active.ownerBinding != webOwner || active.text == "" {
		return false
	}
	req.review = &busyReview{places: places, reply: make(chan SendResult, 1)}
	return true
}

func reviewControl(ctx context.Context, h *Hub, req SendRequest, initial store.Followup, parent string) bool {
	r := req.review
	if r == nil {
		return false
	}
	var response SendResult
	defer func() { r.reply <- response }()
	var stop, named, all bool
	target := initial.ThreadID
	if r.places != nil {
		to, verb, _ := deskShortcut(ctx, h, req, r.places)
		stop, all = verb == decide.Stop, verb == decide.StopAll
		if stop {
			target = to.ID
		}
		if verb == decide.Say {
			finishDecision(h, initial, parent, false, "已有对话的续问")
			return true
		}
	} else {
		stop, named = haltIntent(ctx, h, &req, target)
		if !stop && !named {
			hearPlace(ctx, h, &req, target)
		}
	}
	if ctx.Err() != nil {
		return false
	}
	if !stop && !all && !named && pack(req) == initial.Request {
		return false
	}
	held, release := hold(context.Background(), h, initial.ThreadID)
	defer release()
	f, err := h.store.FollowupBy(held, initial.ID, "")
	turns, _, e := underWay(held, h, initial.ThreadID)
	if err != nil || e != nil || f != initial || len(turns) != 1 || turns[0].Item.ID != parent || turns[0].Item.StopAt != nil {
		return true
	}
	last, err := h.store.GetLatestSessionByThread(held, initial.ThreadID)
	if err != nil || last.Status != domain.SessionRunning {
		return true
	}
	if named && stop && req.Harness != last.Harness {
		f.Past = parent
		f.Request = pack(asBefore(held, h, req, last))
		f.Decision = "按指定执行器接续"
		if ok, _ := h.store.MoveFollowup(held, f, store.FollowupHeld); ok {
			_, _ = h.InterruptThread(held, target, "said")
		}
		return true
	}
	if !stop && !all {
		if next := pack(asBefore(held, h, req, last)); next != initial.Request {
			f.Request, f.Decision = next, "按指定执行设置排队"
			_, _ = h.store.MoveFollowup(held, f, store.FollowupHeld)
			return true
		}
		return false
	}
	// Never make a late stop apply to a newer turn of another conversation.
	var targets []domain.ThreadID
	for _, p := range r.places {
		if !p.running || !all && p.ID != target {
			continue
		}
		now, err := currentTurns(held, h, p.ID)
		if err != nil || len(now) != 1 || !slices.Contains(p.turns, now[0].Item.ID) {
			return true
		}
		targets = append(targets, p.ID)
	}
	if r.places != nil && len(targets) == 0 {
		return true
	}
	f.Status, f.Decision = store.FollowupDropped, "停止指令"
	if ok, _ := h.store.MoveFollowup(held, f, store.FollowupHeld); !ok {
		return true
	}
	if all {
		response, err = stopEach(held, h, req, targets)
	} else {
		response, err = stopNamed(held, h, req, target, nil)
		response = offerOther(held, h, req, response)
	}
	if err != nil {
		f.Status, f.Why = store.FollowupUnsent, failureReason(held, h, err)
		_, _ = h.store.MoveFollowup(held, f, store.FollowupDropped)
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": initial.ThreadID})
	return true
}
