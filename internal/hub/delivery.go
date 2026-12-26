package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// Queue every turn before exposing it to the slot manager. Never persist
// the generated personal profile, memory delta or previous answer. An unsent
// chat reloads its user message by ID, only if it is still available.
func (h *Hub) queueTurn(ctx context.Context, turn QueuedTurn, mid domain.MissionID, input domain.Message, req SendRequest, hasPrivate bool) error {
	p := turn.Dispatch
	d := store.Delivery{Source: "chat", ProjectID: req.observedProject.ID, ExclusiveKey: turn.ExclusiveKey, CoalesceKey: req.firing.Holds(), Firing: req.firing, From: req.switchedFrom,

		Item: store.MissionMailboxItem{ID: p.CommandID, CommandID: p.CommandID, ThreadID: turn.ThreadID, SessionID: turn.SessionID, NodeID: turn.NodeID, InputID: input.ID, MissionID: mid, Others: byOthers(ctx, h, req), Proved: whoSays(ctx, h, req).Proved}}
	for _, f := range req.together {
		d.Followups = append(d.Followups, f.ID)
	}
	if req.missionItemID != "" {
		d.Source = "mission"
	}
	if d.ProjectID != "" {
		d.Item.ProjectScope = h.projectScope(ctx, req.observedProject, mid)
		if d.Item.ProjectScope == "" {
			return store.ErrStaleControl
		}
	}
	p.LedgerBlock = ""
	p.PrefixBlock = ""
	if d.Source == "chat" {
		// A translated external prompt must not silently become raw user text.
		if p.UserPrompt != input.Content+req.quoted.words() {
			hasPrivate = true
		}
		p.UserPrompt = ""
	}
	if !hasPrivate {
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		d.Payload = string(raw)
	}
	if err := h.store.QueueDelivery(ctx, d); err != nil {
		return err
	}
	// From here on a stop finds this turn. One that came earlier did not.
	err := stoppedBefore(ctx, h, req.switchedFrom)
	if errors.Is(err, store.ErrStopped) {
		_, _ = stopTurn(ctx, h, d, "stopped before")
	}
	return err
}

func (h *Hub) sendQueued(ctx context.Context, node domain.NodeID, p protocol.DispatchCommandParams) error {
	afterLooks(ctx, h, node, p)
	if err := stillHis(ctx, h, p.CommandID); err != nil {
		return err
	}
	revision, err := h.knowledgeGeneration(ctx)
	if err != nil {
		return err
	}
	sess, err := h.store.GetSession(ctx, p.SessionID)
	if err != nil {
		return err
	}
	if forget, e := mustForget(ctx, h, sess, revision); e != nil || forget {
		_ = h.store.SettleDelivery(context.WithoutCancel(ctx), p.CommandID, p.SessionID, "needs_review")
		return say.Errorf("等的时候有记忆或个人档案被删掉，这句没有发出去，请重新发送")
	}
	if len(p.Skills) > 0 {
		if now, e := h.selectSkills(ctx, node, p.Harness, p.By, true, p.SkillScope); e != nil || now.digest != p.SkillDigest {
			_ = h.store.SettleDelivery(context.WithoutCancel(ctx), p.CommandID, p.SessionID, "needs_review")
			return say.Errorf("排队期间技能授权已更改，请核对后再发送")
		}
	}
	if off, err := calledOff(ctx, h, p); err != nil || off {
		return cmp.Or(err, store.ErrStopped)
	}
	p.OnlyTool, p.HistoryDays = readersLimit(ctx, h, p)
	if err := h.store.ClaimDelivery(ctx, p.CommandID); err != nil {
		return err
	}
	p.UserPrompt += alreadyTold(ctx, h, p.CommandID) + revisedInLine(ctx, h, p)
	if err := h.nodes.SendDispatch(ctx, node, p); err != nil {
		_ = h.store.SettleDelivery(context.WithoutCancel(ctx), p.CommandID, p.SessionID, "needs_review")
		return err
	}
	return nil
}

// revisedInLine is what the owner put right while a turn that knows about him waited for
// its device.
func revisedInLine(ctx context.Context, h *Hub, p protocol.DispatchCommandParams) string {
	if known, err := h.store.GetSystemState(ctx, "personalized:"+string(p.SessionID)); err != nil || known == "" {
		return ""
	}
	th, err := h.store.GetThread(ctx, p.ThreadID)
	turns, e := h.store.LiveTurns(ctx, p.ThreadID)
	i := slices.IndexFunc(turns, func(d store.Delivery) bool { return d.Item.ID == p.CommandID })
	if err != nil || e != nil || i < 0 {
		return ""
	}
	if said := revisedSince(ctx, h, th.AgentID, turns[i].Item.EnqueuedAt); said != "" {
		return "\n\n" + said
	}
	return ""
}

// closedGoal gives the title of a goal if it is closed.
func closedGoal(ctx context.Context, h *Hub, id domain.MissionID) (title string, closed bool) {
	if id == "" {
		return "", false
	}
	m, _, err := h.store.GetMission(ctx, id)
	return m.Title, err == nil && (m.Status == domain.MissionCompleted || m.Status == domain.MissionArchived)
}

// runsFor refuses a run of a scheduled task whose goal is closed.
func runsFor(ctx context.Context, h *Hub, req SendRequest, of domain.MissionID) error {
	if title, closed := closedGoal(ctx, h, cmp.Or(req.MissionID, of)); closed && req.Channel == "trigger" {
		return say.Errorf("「%s」已经结束，它的定时任务不再执行。重新打开这件事项，或者停用任务", title)
	}
	return nil
}

// calledOff ends a turn that waited until its goal was closed. What the owner says
// around a closed goal is not for it any more and goes out all the same.
func calledOff(ctx context.Context, h *Hub, p protocol.DispatchCommandParams) (bool, error) {
	th, err := h.store.GetThread(ctx, p.ThreadID)
	if err != nil {
		return false, err
	}
	title, closed := closedGoal(ctx, h, th.MissionID)
	if !closed {
		return false, nil
	}
	turns, err := h.store.LiveTurns(ctx, p.ThreadID)
	i := slices.IndexFunc(turns, func(d store.Delivery) bool { return d.Item.ID == p.CommandID })
	if err != nil || i < 0 {
		return false, err
	}
	d, talk := turns[i], false
	if d.Source == "chat" {
		if err := h.store.Reader().QueryRowContext(ctx, `SELECT sender_id<>'trigger' FROM messages WHERE id=?`, d.Item.InputID).Scan(&talk); err != nil || talk {
			return false, err
		}
	}
	if unsent, err := h.store.RequestStop(ctx, d.Item.ID, h.now()); err != nil || !unsent {
		return false, err
	}
	return true, endHere(ctx, h, d, map[string]any{"stopped": true, "unsent": true, "closed_goal": title})
}

func (h *Hub) rehydrateQueue(ctx context.Context, d store.Delivery, th domain.Thread, ag domain.Agent, sess domain.Session) (QueuedTurn, error) {
	it := d.Item
	var p protocol.DispatchCommandParams
	if d.Payload == "" || json.Unmarshal([]byte(d.Payload), &p) != nil || p.ThreadID != it.ThreadID || p.SessionID != it.SessionID || p.CommandID != it.ID {
		return QueuedTurn{}, say.Errorf("无法核实原指令的上下文")
	}
	var content string
	if err := h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE id=? AND thread_id=? AND recalled=0 AND (sender_type='user' OR (? AND sender_type='system' AND sender_id='hub-control'))`, it.InputID, it.ThreadID, d.Source == "mission" && it.ControlRevision > 0).Scan(&content); err != nil {
		return QueuedTurn{}, err
	}
	if d.Source == "chat" {
		p.UserPrompt = content + quotedWith(ctx, h, it.InputID)
	}
	per, err := h.store.GetPersona(ctx, th.PersonaID)
	if err != nil {
		return QueuedTurn{}, err
	}
	if p.SkillDigest != "" && p.SkillDigest == protocol.SkillDigest(nil) {
		ag.SystemPrompt += "\n\n[Alex 托管技能版本] " + p.SkillDigest
	}
	if !sameInstructions(p.PrefixHash, p.ToolsHash, ag.SystemPrompt, per) {
		return QueuedTurn{}, say.Errorf("排队期间执行范围已变化")
	}
	p.PrefixBlock = prefixText(ag.SystemPrompt, personaStyle(per))
	if th.MissionID != "" {
		m, _, err := h.store.GetMission(ctx, th.MissionID)
		_, closed := closedGoal(ctx, h, th.MissionID) // then sendQueued knows what still goes out
		if !closed && (err != nil || m.Status != domain.MissionActive || it.Advance != nil && (it.Advance.State == "paused" || m.CurrentRevisionNo != it.Advance.Revision)) {
			return QueuedTurn{}, say.Errorf("目标已暂停或更改")
		}
		if !closed {
			p.LedgerBlock, _ = h.turnDelta(ctx, sess, p.ResumeRef != "", ownerContext{}, m.Ledger, "")
		}
	}
	if !h.restoreObservation(ctx, d, th, &p) {
		return QueuedTurn{}, say.Errorf("排队期间项目范围已变化，请核对")
	}
	return QueuedTurn{Background: d.Source == "mission" || it.Firing != nil, AgentID: ag.ID, NodeID: it.NodeID, ThreadID: it.ThreadID, SessionID: it.SessionID, ExclusiveKey: d.ExclusiveKey, Dispatch: p}, nil
}

func (h *Hub) restoreObservation(ctx context.Context, d store.Delivery, th domain.Thread, p *protocol.DispatchCommandParams) bool {
	if d.ProjectID == "" {
		return p.ObserveRepo == ""
	}
	if th.MissionID != d.Item.MissionID || d.Item.ProjectScope == "" {
		return false
	}
	bound := h.observeProject(ctx, SendRequest{coordinator: true}, th, p, d.Item.NodeID)
	return bound.ID == d.ProjectID && d.Item.ProjectScope == h.projectScope(ctx, bound, th.MissionID)
}

// Called once, before listeners are opened. Reserve the old slots, but do
// not decide that a node or a model died just because the Hub restarted.
func (h *Hub) prepareDeliveries(ctx context.Context) (map[string]bool, error) {
	h.slots.SetCaps(deviceTurns(ctx, h))
	keepLeftDrafts(ctx, h, "", nil)
	deliveries, err := h.store.OpenDeliveries(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, d := range deliveries {
		it := d.Item
		if it.Restored {
			continue
		}
		sess, err := h.store.GetSession(ctx, it.SessionID)
		if err != nil {
			return nil, err
		}
		known[it.ID] = true
		h.mu.Lock()
		h.recoveries[it.ID] = d
		if d.Source == "mission" {
			h.missionInFlight[it.SessionID] = missionFlightRef{MissionID: it.MissionID, ItemID: it.ID}
		}
		if d.ExclusiveKey != "" {
			if h.activeWorkdirs[d.ExclusiveKey] == nil {
				h.activeWorkdirs[d.ExclusiveKey] = map[domain.SessionID]struct{}{}
			}
			h.activeWorkdirs[d.ExclusiveKey][it.SessionID] = struct{}{}
		}
		h.mu.Unlock()
		if d.State == "sent" {
			h.slots.restore(it.NodeID, it.SessionID, d.ExclusiveKey, sess.Status == domain.SessionWaitingApproval)
		}
	}
	return known, nil
}

// Registration is authoritative only after journal replay. Process active
// deliveries before putting unsent turns back into the local FIFO.
func (h *Hub) reconcileDeliveries(ctx context.Context, nodeID domain.NodeID, active []domain.SessionID) {
	alive := map[domain.SessionID]bool{}
	for _, sid := range active {
		alive[sid] = true
	}
	h.mu.Lock()
	if len(h.recoveries) == 0 {
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	list, err := h.store.OpenDeliveries(ctx)
	if err != nil {
		return
	}
	for _, d := range list {
		it := d.Item
		if it.NodeID != nodeID {
			continue
		}
		h.mu.Lock()
		_, recovering := h.recoveries[it.ID]
		h.mu.Unlock()
		if !recovering {
			continue
		}
		if !alive[it.SessionID] {
			recoverTurn(ctx, h, d)
		}
		// Last, because afterCut goes by what became of the turn once this is gone.
		h.mu.Lock()
		delete(h.recoveries, it.ID)
		h.mu.Unlock()
	}
}

func recoverTurn(ctx context.Context, h *Hub, d store.Delivery) {
	it := d.Item
	th, err := h.store.GetThread(ctx, it.ThreadID)
	if err != nil {
		return
	}
	sess, err := h.store.GetSession(ctx, it.SessionID)
	if err != nil {
		return
	}
	if d.State == "queued" {
		ag, err := h.store.GetAgent(ctx, th.AgentID)
		paused, _ := h.IsBudgetPaused(ctx)
		if err == nil && !paused {
			turn, err := h.rehydrateQueue(ctx, d, th, ag, sess)
			if err == nil {
				if ok, _ := h.slots.TryAcquire(turn); ok {
					h.dispatchPromoted(ctx, turn)
				}
				return
			}
			if it.Firing != nil && saidAnew(ctx, h, it) {
				return
			}
		}
	}
	if d.State == "sent" && h.continueInterrupted(ctx, d, th, sess) {
		return
	}
	if errors.Is(stoppedBefore(ctx, h, it.SessionID), store.ErrStopped) {
		_ = endStopped(ctx, h, d, false)
		return
	}
	giveUp(ctx, h, sess, d, orphanOnReturn)
}

func (h *Hub) finishDelivery(ctx context.Context, sid domain.SessionID, id, status string) error {
	if id == "" {
		return nil
	}
	h.mu.Lock()
	delete(h.recoveries, id)
	h.mu.Unlock()
	return h.store.SettleDelivery(ctx, id, sid, status)
}

func commandID(mission, wire string) string {
	if strings.HasPrefix(mission, "mbx_") {
		return mission
	}
	return wire
}

// A broken socket is not proof of process failure. Remember the in-flight
// IDs, then wait for the node's active set and its journal high-water mark.
func (h *Hub) rememberDisconnect(ctx context.Context, node domain.NodeID) {
	list, err := h.store.OpenDeliveries(ctx)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, d := range list {
		if d.Item.NodeID == node && d.State == "sent" {
			h.recoveries[d.Item.ID] = d
		}
	}
}

func (h *Hub) continueInterrupted(ctx context.Context, d store.Delivery, th domain.Thread, sess domain.Session) bool {
	if !d.Reversible || d.PriorID != "" || d.Item.ReplyID != "" || sess.CLISessionRef == "" || sess.Status != domain.SessionRunning || sess.PermissionMode == domain.PermBypass {
		return false
	}
	revision, err := h.knowledgeGeneration(ctx)
	if err != nil {
		return false
	}
	if forget, e := mustForget(ctx, h, sess, revision); e != nil || forget {
		return false
	}
	if paused, _ := h.IsBudgetPaused(ctx); paused {
		return false
	}
	if sess.Harness != domain.HarnessCC && sess.Harness != domain.HarnessCodex {
		return false
	}
	ag, err := h.store.GetAgent(ctx, th.AgentID)
	if err != nil {
		return false
	}
	per, err := h.store.GetPersona(ctx, th.PersonaID)
	if err != nil {
		return false
	}
	// Recreate only the empty managed profile. A turn with private skills or
	// custom instructions cannot be automatically replayed after a crash.
	by := "" // and in the home that was set up for it, if there was one
	if !managed(ctx, h, sess.ID) {
		by = vouched(worksFor(ctx, h, sess), false)
	}
	skills, err := h.selectSkills(ctx, sess.NodeID, sess.Harness, by, false, "")
	if err != nil {
		return false
	}
	if skills.digest != "" {
		ag.SystemPrompt += "\n\n[Alex 托管技能版本] " + skills.digest
	}
	if !sameInstructions(sess.PrefixHash, sess.ToolsHash, ag.SystemPrompt, per) {
		return false
	}
	prefix := FreezePrefix(sess.ID, ag.SystemPrompt, per)
	tag := "cmd"
	if d.Source == "mission" {
		tag = "mbx"
	}
	next := domain.NewID(tag)
	p := protocol.DispatchCommandParams{By: by, SkillDigest: skills.digest, CommandID: next, PriorCommandID: d.Item.ID, SessionID: sess.ID, ThreadID: th.ID,
		Harness: sess.Harness, Model: sess.Model, Effort: sess.Effort, PermissionMode: sess.PermissionMode, CWD: sess.CWD,
		ScopeRoots: sess.ScopeRoots, ResumeRef: sess.CLISessionRef, PrefixBlock: prefix.SystemText, ToolsHash: prefix.ToolsHash, PrefixHash: prefix.PrefixHash,
		UserPrompt: "这台设备重启过，已重新接入原会话。先核对上次进度，只续做同一目标中尚未完成的部分。不得重复已发生的操作，结果不确定就停下说明。"}
	p.CopyGoesBack = goesBack(ctx, h, th.ID)
	p.OnlyTool = singleTool(ctx, h, th.ID, sess.ID)
	p.OnlyTool, p.HistoryDays = readersLimit(ctx, h, p)
	if !h.restoreObservation(ctx, d, th, &p) {
		return false
	}
	if err = keepDraft(ctx, h, th, sess, true, ""); err != nil {
		return false
	}
	if err = h.store.ContinueDelivery(ctx, d, next); err != nil {
		return false
	}
	if d.Source == "mission" {
		h.mu.Lock()
		h.missionInFlight[sess.ID] = missionFlightRef{MissionID: th.MissionID, ItemID: next}
		if h.missionDispatching[th.MissionID] == d.Item.ID {
			h.missionDispatching[th.MissionID] = next
		}
		h.mu.Unlock()
	}
	if err = h.nodes.SendDispatch(ctx, sess.NodeID, p); err != nil {
		_ = h.store.SettleDelivery(ctx, next, sess.ID, "needs_review")
		if d.Source == "mission" {
			_ = h.store.MarkMissionUnknown(ctx, th.MissionID, next)
		}
		return false
	}
	_ = h.store.UpdateSessionStatusOnly(ctx, sess.ID, domain.SessionRunning)
	h.bus.Publish("session.reconciled", map[string]any{"session_id": sess.ID, "thread_id": th.ID, "status": "resuming"})
	return true
}
