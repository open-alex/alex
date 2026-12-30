package hub

import (
	"context"
	"time"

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
	go func() { //nolint:contextcheck // the sentence is kept; this outlives the request that brought it
		within, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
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
