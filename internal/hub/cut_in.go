package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A sentence that Alex put behind a running turn does not have to wait there. The
// owner can have it heard now, or have it begin a conversation of its own.

var noCutIn = say.Later("当前轮不支持插话，这句仍会按原顺序发")

// whyNoCutIn is what to tell the owner of a turn that cannot be given the words.
func whyNoCutIn(h *Hub, req SendRequest, last domain.Session, cur store.MissionMailboxItem) string {
	switch {
	case cutOff(h, cur):
		return say.T("设备没有连上，现在插不了话，这句仍会按原顺序发")
	case last.Status == domain.SessionWaitingApproval:
		return say.T("当前轮在等你批准，现在插不了话，这句仍会按原顺序发")
	case hearsMidTurn(last.Harness) && len(req.AssetIDs) != 0 && !h.nodes.steersFiles(last.NodeID):
		return say.T("这台设备上的 Alex 版本太旧，带附件的话插不进去，更新后再试。这句仍会按原顺序发")
	}
	return say.T(noCutIn)
}

// Both actions require a live turn and an ordinary sentence from the owner.
func canCutIn(ctx context.Context, h *Hub, f store.Followup, last domain.Session, turns []store.Delivery) bool {
	req := unpack(f)
	if f.Status != store.FollowupHeld || !ordinary(f, req) || len(turns) == 0 || !h.verifiedOwner(ctx, req.ownerBinding) {
		return false
	}
	cur := turns[len(turns)-1].Item
	return cur.Notification == nil && cur.SessionID == last.ID && cur.StopAt == nil
}

// Bind a destructive click to the exact turn shown on the page. A stale
// page must never interrupt its successor, even in the same native session.
func stopNextTurn(ctx context.Context, h *Hub, f store.Followup, last domain.Session, turns []store.Delivery) string {
	if last.Harness != domain.HarnessCC || hearsMidTurn(last.Harness) || last.CLISessionRef == "" ||
		last.Status != domain.SessionRunning && last.Status != domain.SessionWaitingApproval ||
		len(turns) != 1 || !canCutIn(ctx, h, f, last, turns) || turns[0].Item.Others ||
		cutOff(h, turns[0].Item) || isEnding(h, f.ThreadID) || awaits(ctx, h, f) != "" {
		return ""
	}
	return turns[0].Item.ID
}

// canBeginApart tells whether a waiting sentence can go to a new conversation. What was
// said in a group stays there.
func canBeginApart(ctx context.Context, h *Hub, f store.Followup, th domain.Thread) bool {
	req := unpack(f)
	return (f.Status == store.FollowupHeld || f.Status == store.FollowupUnsent) && ordinary(f, req) &&
		h.verifiedOwner(ctx, req.ownerBinding) && h.localProfileAllowed(ctx, th)
}

func ordinary(f store.Followup, req SendRequest) bool {
	return !f.AutoApart && f.Again == "" && !f.Narrower && !f.Instead && !f.Now && req.firing == nil && req.controlNotice == "" &&
		req.onlyTool == "" && !req.chose && req.asked == "" && req.missionItemID == "" && !req.coordinator &&
		req.by.Name != itself && !req.by.Helps && req.Recognition == nil && req.Replaces == ""
}

// sayNow only attempts a steer. Never convert refusal into interruption.
func sayNow(ctx context.Context, h *Hub, id, by string) error {
	return cutIn(ctx, h, id, by, "")
}

func cutIn(ctx context.Context, h *Hub, id, by, stopID string) error {
	_, err := actOnWaiting(ctx, h, id, SendRequest{ownerBinding: by}, false, stopID, nil)
	return err
}

func beginApart(ctx context.Context, h *Hub, id string, who SendRequest) (SendResult, error) {
	return actOnWaiting(ctx, h, id, who, true, "", nil)
}

// The page and the card serialize with sendHeld, automatic moves and withdrawal.
// Check the card's original turn inside the same lock as the action.
func actOnWaiting(ctx context.Context, h *Hub, id string, who SendRequest, apart bool, stopID string, card *waitingCard) (SendResult, error) {
	if !h.verifiedOwner(ctx, who.ownerBinding) {
		return SendResult{}, feishu.RefusalError(say.T("只有本人能改"))
	}
	f, err := h.store.FollowupBy(ctx, id, "")
	if errors.Is(err, sql.ErrNoRows) {
		return SendResult{}, errFollowupGone
	}
	if err != nil {
		return SendResult{}, err
	}
	ctx, release := hold(context.WithoutCancel(ctx), h, f.ThreadID)
	defer release()
	f, err = h.store.FollowupBy(ctx, id, "")
	if err != nil {
		return SendResult{}, err
	}
	if card != nil {
		if err := card.check(ctx, h, f); err != nil {
			return SendResult{}, err
		}
	}
	if apart {
		return transferFollowup(ctx, h, f, who, "", "手动另开", nil)
	}
	defer h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
	return SendResult{}, cutInHeld(ctx, h, f, who.ownerBinding, stopID)
}

func cutInHeld(ctx context.Context, h *Hub, f store.Followup, by, stopID string) error {
	last, err := h.store.GetLatestSessionByThread(ctx, f.ThreadID)
	turns, _, e := underWay(ctx, h, f.ThreadID)
	if err = cmp.Or(err, e); err != nil {
		return err
	}
	if f.Status != store.FollowupHeld {
		return errFollowupGone
	}
	if stopID != "" {
		if by != webOwner || stopNextTurn(ctx, h, f, last, turns) != stopID {
			return feishu.RefusalError(say.T(noCutIn))
		}
		return stopAndSend(ctx, h, f, turns[0])
	}
	if !canCutIn(ctx, h, f, last, turns) {
		return feishu.RefusalError(say.T(noCutIn))
	}
	// A manual choice supersedes any pending classification, even on refusal.
	f.Decision = "手动插话"
	if ok, err := h.store.MoveFollowup(ctx, f, store.FollowupHeld); !ok || err != nil {
		return cmp.Or(err, error(errFollowupGone))
	}
	cur, req := turns[len(turns)-1].Item, due(ctx, h, f)
	if last.Status != domain.SessionRunning || cutOff(h, cur) || !hearsMidTurn(last.Harness) || len(req.AssetIDs) != 0 && !h.nodes.steersFiles(last.NodeID) ||
		req.ForceNewSession || heldToOne(h, last.ID) || !joins(ctx, h, req, last) || f.Ceiling != "" && narrower(f.Ceiling, last.PermissionMode) {
		return feishu.RefusalError(whyNoCutIn(h, req, last, cur))
	}
	f.Turn = cur.ID
	req.adding = &f
	res, refusal := h.startTurn(ctx, req)
	if refusal == nil {
		if req.feishuRoute != nil {
			if row := replyRow(ctx, h, req); row != "" && !h.feishuLive.holds(row) {
				noLonger(ctx, h, f, say.T("已插话"))
			}
		}
		answerLater(ctx, h, req, res)
		return nil
	}
	f, err = h.store.FollowupBy(ctx, f.ID, "")
	if err != nil {
		return err
	}
	switch f.Status {
	case store.FollowupSent, store.FollowupSending:
		return nil // An uncertain delivery is reconciled with its original command ID.
	case store.FollowupUnsent:
		return feishu.RefusalError(followupNote(ctx, h, f, turns))
	}
	if errors.Is(refusal, errFilesStay) {
		return feishu.RefusalError(refusal.Error())
	}
	return feishu.RefusalError(say.T(noCutIn))
}

// The conversation is held. Mark the selected sentence before requesting
// the stop, since the device may report the end before replying to the RPC.
func stopAndSend(ctx context.Context, h *Hub, f store.Followup, turn store.Delivery) error {
	was := f
	f.Now, f.Past, f.Decision = true, turn.Item.ID, "手动停下当前轮，接着做这句"
	if ok, err := h.store.MoveFollowup(ctx, f, store.FollowupHeld); !ok || err != nil {
		return cmp.Or(err, error(errFollowupGone))
	}
	reached, err := stopTurn(ctx, h, turn, "now")
	if err != nil || !reached {
		was.Decision = "未停下，按原顺序发"
		_, restore := h.store.MoveFollowup(ctx, was, store.FollowupHeld)
		return cmp.Or(err, restore, error(errFollowupGone))
	}
	freeBehind(ctx, h, turn.Item)
	sendHeld(ctx, h, f.ThreadID) // still waits for the terminal event if necessary
	return nil
}

// Work choices are stored separately at the desk. They belong to the child,
// not to the executor that accepted the message at the desk.
func workChoices(said SendRequest) (SendRequest, error) {
	if said.picks == "" {
		return said, nil
	}
	var work SendRequest
	err := json.Unmarshal([]byte(said.picks), &work)
	return work, err
}

// The caller holds the original conversation. Only queueTurn can commit a move.
func transferFollowup(ctx context.Context, h *Hub, f store.Followup, who SendRequest, parent, reason string, repo *checkedRepository) (SendResult, error) {
	th, err := h.store.GetThread(ctx, f.ThreadID)
	if err != nil {
		return SendResult{}, err
	}
	if !canBeginApart(ctx, h, f, th) {
		return SendResult{}, errFollowupGone
	}
	was, err := h.store.GetLatestSessionByThread(ctx, f.ThreadID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SendResult{}, err
	}
	said := due(ctx, h, f)
	work, err := workChoices(said)
	if err != nil {
		return SendResult{}, err
	}
	req := SendRequest{Channel: "web", Prompt: f.Text, modelPrompt: cmp.Or(said.modelPrompt, said.Prompt), AssetIDs: said.AssetIDs,
		ExternalMsgID: "apart:" + f.ID, FromChatPage: said.FromChatPage, NodeName: work.NodeName, Nodes: work.Nodes, Harness: work.Harness,
		Model: work.Model, Effort: work.Effort, CWD: work.CWD, Tier: cmp.Or(work.Tier, was.Tier), ProjectID: work.ProjectID,
		FiledIn: work.FiledIn, Repository: work.Repository, Isolation: work.Isolation, ScopeRoots: work.ScopeRoots, Labels: work.Labels, WriteIntent: work.WriteIntent,
		by: who.by, ownerBinding: who.ownerBinding, moved: true, transfer: &store.FollowupTransfer{ID: f.ID, From: f.Status, Parent: parent, Reason: reason}}
	if iso, e := h.store.GetSystemState(ctx, "isolation:"+string(f.ThreadID)); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return SendResult{}, e
	} else if iso == domain.IsolationL1 {
		req.Isolation = iso
	}
	req.PermissionMode = least(f.Ceiling, tierOf(ctx, h, said), tierOf(ctx, h, req))
	// A delegated desk request cannot inherit rights its desk does not have.
	if said.picks != "" {
		req.PermissionMode = least(req.PermissionMode, was.PermissionMode)
	}
	req.PermissionMode = turnTier(ctx, h, req, f.At)
	if repo != nil {
		// Pin both placement and scope. Never let a fallback select another
		// copy, a wider root or the default project.
		now, e := h.store.ScopeSnapshot(ctx)
		if e != nil || now != repo.snapshot || parent == "" {
			return SendResult{}, store.ErrStaleControl
		}
		req.transfer.ScopeSnapshot = repo.snapshot
		req.home = &placing{checked: repo, named: true}
		req.NodeName, req.Nodes = string(repo.folder.NodeID), []domain.NodeID{repo.folder.NodeID}
		req.ProjectID, req.FiledIn = repo.project, repo.project
		req.CWD, req.ScopeRoots = repo.folder.Path, []string{repo.folder.Path}
		req.PermissionMode = least(req.PermissionMode, domain.PermPlan)
	} else if parent != "" {
		// A self-contained answer has neither project work nor a reason to write.
		req.small, req.PermissionMode = true, domain.PermPlan
	} else {
		before, err := cameBefore(ctx, h, domain.Message{ThreadID: f.ThreadID})
		if err != nil {
			return SendResult{}, err
		}
		req.modelPrompt += before
	}
	_ = mentionedWith(ctx, h, req.ExternalMsgID, f.Key)
	if err := mayBeginIn(ctx, h, &req); err != nil {
		return SendResult{}, err
	}
	if err := widens(ctx, h, req); err != nil {
		return SendResult{}, err
	}
	res, err := start(ctx, h, req)
	if err != nil {
		// QueueDelivery may have committed before a device connection failed.
		// Only the child owns recovery in that case.
		moved, readErr := h.store.FollowupBy(ctx, f.ID, "")
		if readErr != nil || moved.Status != store.FollowupApart {
			return res, err
		}
		res.ThreadID = moved.MovedTo
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
	if said.feishuRoute != nil {
		told := say.T("这句在网页上另开了一条对话，结果在那边。")
		endWait(ctx, h, said, told, feishu.TurnStateUnsent)
		noLonger(ctx, h, f, told)
	}
	res.RouteAction = "moved"
	return res, nil
}
