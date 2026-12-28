package hub

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// queueTurn keeps a turn before it may leave. picked is the tier that was asked for with
// it. What he said and how it was to be done is kept as with any words that wait, see
// waitsAnew: who he is, what he remembered and what was answered before is never written
// down here, but worked out again if it comes to that.
func (h *Hub) queueTurn(ctx context.Context, turn QueuedTurn, mid domain.MissionID, input domain.Message, req SendRequest, picked domain.PermissionMode, external bool) error {
	id := turn.Dispatch.CommandID
	d := store.Delivery{Source: "chat", ProjectID: req.observedProject.ID, ExclusiveKey: turn.ExclusiveKey, CoalesceKey: req.firing.Holds(), Firing: req.firing, From: req.switchedFrom,

		Item: store.MissionMailboxItem{ID: id, CommandID: id, ThreadID: turn.ThreadID, SessionID: turn.SessionID, NodeID: turn.NodeID, InputID: input.ID, MissionID: mid, Others: byOthers(ctx, h, req), Proved: whoSays(ctx, h, req).Proved}}
	d.Item.FromChatPage = req.FromChatPage && req.ownerBinding == webOwner && req.Channel == "web" && !external && !d.Item.Others &&
		req.missionItemID == "" && req.firing == nil && req.controlNotice == "" && req.Recognition == nil && req.onlyTool == ""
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
	if d.Source == "chat" && d.From == "" && d.Firing == nil && len(d.Followups) == 0 && !external {
		sess, err := h.store.GetSession(ctx, turn.SessionID)
		if err != nil {
			return err
		}
		req.ForceNewSession = req.ForceNewSession && req.ThreadID != "" // or there is nothing to leave behind
		req.ThreadID, req.PermissionMode = turn.ThreadID, picked
		req.modelPrompt = strings.Replace(req.modelPrompt, req.quoted.words(), "", 1)
		d.Payload = pack(asBefore(ctx, h, req, sess))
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
	// Recheck after a queue wait: the device can have restarted with an
	// older agent or a narrower grant since this turn was created.
	if p.PermissionMode == domain.PermBypass {
		current, err := h.store.GetNode(ctx, node)
		if err != nil {
			return err
		}
		if !h.acceptsFull(current, p.Harness, p.By) {
			cause := fullAccessRefusal(current)
			if th, e := h.store.GetThread(ctx, p.ThreadID); e == nil {
				_, _ = h.store.AppendMessage(ctx, domain.Message{
					ChatID: th.ChatID, ThreadID: th.ID, SessionID: p.SessionID,
					SenderType: "system", SenderID: "hub", Direction: "internal",
					Content: say.T("没发出去：%s", failureReason(ctx, h, cause)),
				})
			}
			return cause
		}
	}
	if len(p.Skills) > 0 {
		if now, e := h.selectSkills(ctx, node, p.Harness, p.PermissionMode, p.By, true); e != nil || now.digest != p.SkillDigest {
			_ = h.store.SettleDelivery(context.WithoutCancel(ctx), p.CommandID, p.SessionID, "needs_review")
			return say.Errorf("排队期间技能授权已更改，请核对后再发送")
		}
	}
	if off, err := calledOff(ctx, h, p); err != nil || off {
		return cmp.Or(err, store.ErrStopped)
	}
	// A handoff can queue behind another turn that spends the remaining
	// budget. Check it again just before claiming this attempt.
	wire := p.CommandID
	if strings.HasPrefix(p.CommandID, "mbx_") {
		if err := h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(json_extract(item,'$.quota_command'),id)
 FROM instructions WHERE id=? AND session_id=? AND node_id=? AND source='mission'`, p.CommandID, p.SessionID, node).Scan(&wire); err != nil {
			return err
		}
		if wire != p.CommandID {
			if paused, reason := h.IsBudgetPaused(ctx); paused {
				return errBudgetPaused(reason)
			}
		}
	}
	p.OnlyTool, p.HistoryDays = readersLimit(ctx, h, p)
	if err := guardParallel(ctx, h, p); err != nil {
		return err
	}
	if err := h.store.ClaimDelivery(ctx, p.CommandID); err != nil {
		return err
	}
	// Look up the wait and the owner's latest context by the original
	// instruction. A quota handoff only changes the device command ID.
	original := p.CommandID
	if wait, err := h.store.WaitBehind(ctx, original); err == nil && wait != "" {
		p.UserPrompt += alreadyTold(ctx, h, wait)
		addWaitOrigin(ctx, h, &p, wait)
	}
	p.UserPrompt += revisedInLine(ctx, h, p)
	p.CommandID = wire
	if err := h.nodes.sendDispatch(ctx, node, original, p); err != nil {
		_ = h.store.SettleDelivery(context.WithoutCancel(ctx), original, p.SessionID, "needs_review")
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
	if !closed && !p.BoundedWork {
		return false, nil
	}
	turns, err := h.store.LiveTurns(ctx, p.ThreadID)
	i := slices.IndexFunc(turns, func(d store.Delivery) bool { return d.Item.ID == p.CommandID })
	if err != nil || i < 0 {
		return p.BoundedWork, err
	}
	d, talk := turns[i], false
	if p.BoundedWork {
		if !closed && d.Source == "mission" && d.Item.MissionID == th.MissionID && currentStep(ctx, h, d.Item) {
			if d.Item.BoundedRound == 1 {
				return false, nil
			}
			r := trialOf(ctx, h, th.MissionID)
			s, err := h.store.GetSession(ctx, p.SessionID)
			if err == nil && r.active() && r.Thread == p.ThreadID && r.Location == trialLocation(s) {
				return false, nil
			}
		}
		if unsent, e := h.store.RequestStop(ctx, d.Item.ID, h.now()); e != nil || !unsent {
			return true, e
		}
		return true, endHere(ctx, h, d, map[string]any{"stopped": true, "unsent": true})
	}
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

// waitsAnew has a turn that stood in line for its device while Alex was restarted wait
// there again with what he said. Everything else that it takes to send it is worked out
// once it goes out.
func waitsAnew(ctx context.Context, h *Hub, d store.Delivery) bool {
	if d.Item.Firing != nil {
		off, _ := calledOff(ctx, h, protocol.DispatchCommandParams{ThreadID: d.Item.ThreadID, CommandID: d.Item.ID})
		return off || saidAnew(ctx, h, d.Item)
	}
	req := unpack(store.Followup{Request: d.Payload})
	req.modelPrompt += quotedWith(ctx, h, d.Item.InputID)
	return req.ThreadID == d.Item.ThreadID && backInLine(ctx, h, d.Item.ID, errRestarted, &req)
}

var errRestarted = errors.New("alex was restarted")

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
	// Until devices reconnect, keep their last reported capacity visible.
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if since, err := h.store.GetNodeSince(ctx, n.ID); err == nil {
			h.slots.setResources(n.ID, since.Resources)
		}
	}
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
		if !alive[it.SessionID] && !recoverTurn(ctx, h, d) {
			continue // retain the recovery marker if the interruption could not be recorded
		}
		// Last, because afterCut goes by what became of the turn once this is gone.
		h.mu.Lock()
		delete(h.recoveries, it.ID)
		h.mu.Unlock()
	}
}

func recoverTurn(ctx context.Context, h *Hub, d store.Delivery) bool {
	it := d.Item
	th, err := h.store.GetThread(ctx, it.ThreadID)
	if err != nil {
		return false
	}
	sess, err := h.store.GetSession(ctx, it.SessionID)
	if err != nil {
		return false
	}
	if d.State == "queued" && waitsAnew(ctx, h, d) {
		return true
	}
	why := orphanOnReturn
	if d.State == "sent" {
		if why = h.continueInterrupted(ctx, d, th, sess); why == "" {
			return true
		}
	}
	if errors.Is(stoppedBefore(ctx, h, it.SessionID), store.ErrStopped) {
		return endStopped(ctx, h, d, false) == nil
	}
	return giveUp(ctx, h, sess, d, why)
}

func (h *Hub) finishDelivery(ctx context.Context, sid domain.SessionID, id, status string, answered bool) error {
	if id == "" {
		return nil
	}
	h.mu.Lock()
	delete(h.recoveries, id)
	h.mu.Unlock()
	return h.store.SettleTurn(ctx, id, sid, status, answered)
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

// continueInterrupted has a session go on by itself with a turn that its device lost. It
// returns why not, and nothing if it does.
func (h *Hub) continueInterrupted(ctx context.Context, d store.Delivery, th domain.Thread, sess domain.Session) (why string) {
	if pendingCopy(ctx, h, sess.ID, d.Item.ID) {
		return orphanCopy
	}
	if d.Item.BoundedRound != 0 || trialTurn(ctx, h, th.MissionID, d.Item.ID) || !d.Reversible || d.PriorID != "" || d.Item.ReplyID != "" || sess.CLISessionRef == "" || sess.Status != domain.SessionRunning || sess.PermissionMode == domain.PermBypass {
		return orphanOnReturn
	}
	revision, err := h.knowledgeGeneration(ctx)
	if err != nil {
		return orphanOnReturn
	}
	if forget, e := mustForget(ctx, h, sess, revision); e != nil || forget {
		return orphanOnReturn
	}
	if paused, _ := h.IsBudgetPaused(ctx); paused {
		return orphanOnReturn
	}
	if sess.Harness != domain.HarnessCC && sess.Harness != domain.HarnessCodex {
		return orphanOnReturn
	}
	ag, err := h.store.GetAgent(ctx, th.AgentID)
	if err != nil {
		return orphanOnReturn
	}
	per, err := h.store.GetPersona(ctx, th.PersonaID)
	if err != nil {
		return orphanOnReturn
	}
	by := "" // and in the home that was set up for it, if there was one
	if !managed(ctx, h, sess.ID) {
		by = vouched(worksFor(ctx, h, sess), false)
	}
	begins, as := asItBegan(ctx, h, ag, per, sess, by)
	if as < 0 { // then it goes on only when he says so
		return orphanChanged
	}
	prefix := freezePrefix(sess.ID, begins.texts[as], per, begins.style)
	tag := "cmd"
	if d.Source == "mission" {
		tag = "mbx"
	}
	next := domain.NewID(tag)
	// The device saved its checkpoint under the command it received, which
	// can differ from the mailbox ID after an executor switch.
	prior := cmp.Or(d.Item.QuotaCommand, d.Item.ID)
	p := protocol.DispatchCommandParams{By: by, Skills: begins.skills.list, SkillDigest: begins.skills.digest, CommandID: next, PriorCommandID: prior, SessionID: sess.ID, ThreadID: th.ID,
		Harness: sess.Harness, Model: sess.Model, Effort: sess.Effort, PermissionMode: sess.PermissionMode, CWD: sess.CWD,
		ScopeRoots: sess.ScopeRoots, ResumeRef: sess.CLISessionRef, PrefixBlock: prefix.SystemText, ToolsHash: prefix.ToolsHash, PrefixHash: prefix.PrefixHash,
		UserPrompt: "这台设备重启过，已重新接入原会话。先核对上次进度，只续做同一目标中尚未完成的部分。不得重复已发生的操作，结果不确定就停下说明。"}
	p.Copy = sess.WorktreePath
	p.CopyGoesBack = goesBack(ctx, h, th.ID, d.Item.InputID)
	p.OnlyTool = singleTool(ctx, h, th.ID, sess.ID)
	p.OnlyTool, p.HistoryDays = readersLimit(ctx, h, p)
	if err := guardParallel(ctx, h, p); err != nil {
		return orphanOnReturn
	}
	if !h.restoreObservation(ctx, d, th, &p) {
		return orphanOnReturn
	}
	if err = keepDraft(ctx, h, th, sess, true, ""); err != nil {
		return orphanOnReturn
	}
	if err = h.store.ContinueDelivery(ctx, d, next); err != nil {
		return orphanOnReturn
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
		return orphanOnReturn
	}
	_ = h.store.UpdateSessionStatusOnly(ctx, sess.ID, domain.SessionRunning)
	h.bus.Publish("session.reconciled", map[string]any{"session_id": sess.ID, "thread_id": th.ID, "status": "resuming"})
	return ""
}
