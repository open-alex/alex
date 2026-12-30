package hub

import (
	"context"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// The classifier may describe intent. Only structured settings can name
// the checkout, and no answer can turn a write request into a read.
func requiresQueue(req SendRequest) bool {
	return req.WriteIntent || len(req.AssetIDs)+len(req.Labels)+len(req.Mentions) != 0 ||
		req.Quote != "" || req.Fork != "" || req.quoted != nil || req.Side || req.ForceNewSession ||
		req.MissionID != "" || req.AgentName != "" || req.PersonaName != ""
}

type followupPlan struct {
	current string // do not apply a decision to a turn changed by a manual steer
	kind    decide.FollowupKind
	repo    *checkedRepository
}

func considerFollowup(ctx context.Context, h *Hub, req SendRequest, th domain.Thread, last domain.Session, cur store.MissionMailboxItem, waiting []store.Followup, f store.Followup) {
	if req.ownerBinding != webOwner || req.Channel != "web" || req.program || req.feishuRoute != nil || req.transfer != nil ||
		f.Past != "" || !ordinary(f, req) || !canBeginApart(ctx, h, f, th) || cur.Others || th.MissionID != "" ||
		last.Status != domain.SessionRunning || cur.SessionID != last.ID || heldToOne(h, last.ID) || len(stepsAsked(ctx, h, last.ID)) > 0 {
		return
	}
	work, err := workChoices(req)
	bound := err != nil || requiresQueue(req) || requiresQueue(work) || req.modelPrompt != req.Prompt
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
			finishDecision(h, f, cur.ID, followupPlan{}, "涉及指定资源、上下文或执行设置")
			return
		}
		kind, reason := judgeFollowup(within, h, active.text, earlier, f.Text)
		plan := followupPlan{kind: kind, current: active.text}
		switch kind {
		case decide.TextOnly:
			if work.ProjectID != "" || work.Repository != nil || given(work.CWD) != "" || len(work.ScopeRoots) > 0 {
				plan.kind = decide.KeepQueued
				reason += "，指定资源与纯文字判断不符"
			}
		case decide.RepositoryRead:
			var evidence string
			plan.repo, evidence = verifyRepositoryRead(within, h, work, f, cur.ID)
			reason += "，" + evidence
			if plan.repo == nil {
				plan.kind = decide.KeepQueued
			}
		}
		if within.Err() != nil {
			plan = followupPlan{}
			reason = "分类或资源核验超时"
		}
		finishDecision(h, f, cur.ID, plan, reason)
	}()
}

func finishDecision(h *Hub, initial store.Followup, parent string, plan followupPlan, reason string) {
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
	h.mu.Lock()
	current := h.turnPrompt[sess.ID].text
	h.mu.Unlock()
	if plan.current != "" && plan.current != current {
		reason += "，当前轮已收到其他消息"
	} else if plan.kind == decide.TextOnly || plan.kind == decide.RepositoryRead && plan.repo != nil {
		if _, err := transferFollowup(ctx, h, f, unpack(f), parent, reason, plan.repo); err == nil {
			return
		} else if errors.Is(err, errApartRights) {
			reason += "，设备或执行器无法保证只读"
		} else if errors.Is(err, store.ErrStaleControl) {
			reason += "，占用或授权已变化"
		} else {
			reason += "，另开未成功"
		}
	}
	f.Decision = reason + "，按原顺序发"
	if changed, _ := h.store.MoveFollowup(ctx, f, store.FollowupHeld); changed {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
	}
}

// A queued child may have to be put back in line after a restart.
func (req SendRequest) automaticApart() bool {
	return req.transfer != nil && req.transfer.Parent != "" || len(req.together) == 1 && req.together[0].AutoApart
}

var errApartRights = errors.New("cannot enforce read-only followup")

// Check the selected executor, not the one running the original conversation.
// Managed Claude exposes only Read/Glob/Grep in plan mode. A native Claude
// with user settings has no such tool allowlist. Codex needs per-turn rights.
// The caller holds NodeHub.mu.
func (nc *nodeConn) canReadApart(kind domain.HarnessKind, isolated bool) bool {
	if nc == nil || !nc.registered {
		return false
	}
	switch kind {
	case domain.HarnessCodex:
		return nc.turnRights
	case domain.HarnessCC:
		return isolated && nc.managedCodex && nc.managedVersion >= 2
	case domain.HarnessFake:
		return true
	}
	return false
}

// The home timeline already shows the child's answer. On the conversation
// page show the same receipt under the link, without adding a second message
// to the transcript or picking up later replies from the child.
func apartResults(ctx context.Context, h *Hub, views []followupView) {
	for i, v := range views {
		if v.Status != store.FollowupApart || v.MovedTo == "" {
			continue
		}
		input, err := h.store.GetMessageByExternalID(ctx, "apart:"+v.ID)
		if err != nil || input.ThreadID != v.MovedTo || input.Recalled {
			continue
		}
		d, _, err := h.store.TurnFor(ctx, takenOverAs(ctx, h, input.ID))
		if err != nil || !d.Item.AutoApart || d.Item.ThreadID != v.MovedTo || d.Item.Others || d.State != "done" {
			continue
		}
		if child, err := h.store.GetThread(ctx, v.MovedTo); err == nil && h.localProfileAllowed(ctx, child) {
			views[i].Result = h.store.MissionReply(ctx, d.Item)
		}
	}
}
