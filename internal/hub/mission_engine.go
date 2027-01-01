package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

const (
	// MissionPausedStatus marks a Mission halted automatically after consecutive failures (G06).
	MissionPausedStatus = domain.MissionStatus("paused")
	// MissionMaxConsecutiveFailures is the G06 auto-pause threshold.
	MissionMaxConsecutiveFailures = 3
)

// ErrMissionPaused is returned when instructing a paused Mission without resume=true.
var ErrMissionPaused = errors.New("mission is paused after consecutive failures")

// MissionInstructRequest represents POST /api/v1/missions/{id}/instruct.
type MissionInstructRequest struct {
	goalRound   int                   // see pursue.go
	tier        domain.PermissionMode // the most it may do, if nobody is there to say so
	RetryOf     string                `json:"retry_of,omitempty"`
	Revision    int                   `json:"revision,omitempty"`
	ResultID    domain.MessageID      `json:"result_id,omitempty"`
	Failed      reviewSelection       `json:"failed,omitempty"`
	RequestID   string                `json:"request_id,omitempty"`
	ownerEntry  string                // where the owner said it, if they did
	proved      bool                  // see speaker
	others      bool                  // somebody else says it under a goal of the owner's
	afterCut    bool                  // the last turn broke off with its device
	Instruction string                `json:"instruction"`
	Goal        string                `json:"goal,omitempty"`
	Constraints []string              `json:"constraints,omitempty"`
	Milestones  []string              `json:"milestones,omitempty"`
	AuthorID    string                `json:"-"`
	Reason      string                `json:"reason,omitempty"`
	ThreadID    domain.ThreadID       `json:"thread_id,omitempty"`
	NodeName    string                `json:"node,omitempty"`
	Tier        string                `json:"tier,omitempty"`
	Harness     domain.HarnessKind    `json:"harness,omitempty"`
	Model       string                `json:"model,omitempty"`
	Effort      string                `json:"effort,omitempty"`
	CWD         string                `json:"cwd,omitempty"`
	Resume      bool                  `json:"resume,omitempty"`
}

// MissionInstructResult reports the persisted mailbox entry and whether it was dispatched immediately.
type MissionInstructResult struct {
	Mission    domain.Mission           `json:"mission"`
	Revision   *domain.MissionRevision  `json:"revision,omitempty"`
	Item       store.MissionMailboxItem `json:"item"`
	Dispatched bool                     `json:"dispatched"`
	SendResult *SendResult              `json:"send_result,omitempty"`
	QueueDepth int                      `json:"queue_depth"`
}

type missionFlightRef struct {
	MissionID domain.MissionID
	ItemID    string
}

// InstructMission is the single-writer entrypoint for advancing a Mission via its FIFO Mailbox.
// If the Mission is paused after 3 consecutive failures, callers must set Resume=true to reset and continue.
func (h *Hub) InstructMission(ctx context.Context, missionID domain.MissionID, req MissionInstructRequest) (MissionInstructResult, error) {
	instruction := strings.TrimSpace(req.Instruction)
	review := req.review()
	if review {
		if req.ownerEntry != "web" || req.others || req.Revision < 1 || req.ResultID == "" || len(req.Failed) == 0 ||
			req.ThreadID == "" || strings.TrimSpace(req.RequestID) == "" || req.Resume || req.Goal != "" ||
			req.NodeName != "" || req.CWD != "" || req.Harness != "" || req.Model != "" || req.Effort != "" || req.Tier != "" ||
			len(req.Milestones)+len(req.Constraints) > 0 || req.Reason != "" {
			return MissionInstructResult{}, say.Errorf("请从当前结果中选择未通过的验收条件")
		}
	} else if instruction == "" {
		return MissionInstructResult{}, fmt.Errorf("instruction required")
	}

	h.missionMu.Lock()
	m, _, err := h.store.GetMission(ctx, missionID)
	if err != nil {
		h.missionMu.Unlock()
		return MissionInstructResult{}, err
	}
	if len(req.RequestID) > 128 {
		h.missionMu.Unlock()
		return MissionInstructResult{}, say.Errorf("request_id 太长")
	}
	raw, _ := json.Marshal(req)
	hash := domain.ComputeHash(string(raw))
	items, err := h.store.ListMissionMailbox(ctx, missionID)
	if err != nil {
		h.missionMu.Unlock()
		return MissionInstructResult{}, err
	}
	// A lost response may concern a later queued item. Return its original
	// receipt even if an earlier command now requires review.
	needsReview := false
	for _, old := range items {
		if req.RequestID != "" && old.RequestID == req.RequestID {
			h.missionMu.Unlock()
			if old.RequestHash != hash {
				return MissionInstructResult{}, say.Errorf("request_id 已用于不同指令")
			}
			return MissionInstructResult{Mission: m, Item: old}, nil
		}
		needsReview = needsReview || old.InDoubt()
	}
	if review && (m.CurrentRevisionNo != req.Revision || m.Status != domain.MissionActive) {
		h.missionMu.Unlock()
		return MissionInstructResult{}, store.ErrStaleControl
	}
	if needsReview {
		h.missionMu.Unlock()
		return MissionInstructResult{}, store.ErrMissionReview
	}
	// Reject before resuming, revising or enqueueing. A completion on an
	// unrelated thread cannot close this mission's in-flight instruction.
	if req.ThreadID != "" {
		th, err := h.store.GetThread(ctx, req.ThreadID)
		if err != nil || th.MissionID != m.ID || th.AgentID != m.AgentID || !h.localProfileAllowed(ctx, th) {
			h.missionMu.Unlock()
			return MissionInstructResult{}, say.Errorf("请先将本人对话关联到当前事项")
		}
	}
	if m.Status == domain.MissionArchived || m.Status == domain.MissionCompleted {
		h.missionMu.Unlock()
		return MissionInstructResult{}, say.Errorf("事项已结束，请先重新打开")
	}
	if m.Status == MissionPausedStatus {
		if !req.Resume {
			h.missionMu.Unlock()
			return MissionInstructResult{}, fmt.Errorf("%w: %s (pass resume=true to continue)", ErrMissionPaused, missionID)
		}
		if err := h.store.ResetMissionFailures(ctx, missionID); err != nil {
			h.missionMu.Unlock()
			return MissionInstructResult{}, err
		}
		if err := h.store.UpdateMissionStatus(ctx, missionID, domain.MissionActive); err != nil {
			h.missionMu.Unlock()
			return MissionInstructResult{}, err
		}
		m.Status = domain.MissionActive
		h.bus.Publish("mission.updated", map[string]any{
			"mission_id": missionID,
			"status":     m.Status,
			"resumed":    true,
		})
	}

	var revPtr *domain.MissionRevision
	if strings.TrimSpace(req.Goal) != "" {
		updated, rev, err := h.store.ReviseMission(ctx, missionID, req.Goal, req.Constraints, req.Milestones, req.AuthorID, req.Reason)
		if err != nil {
			h.missionMu.Unlock()
			return MissionInstructResult{}, err
		}
		m = updated
		revPtr = &rev
		h.bus.Publish("mission.updated", map[string]any{
			"mission_id":  m.ID,
			"revision_no": rev.RevisionNo,
		})
	}

	item := store.MissionMailboxItem{
		GoalRound:  req.goalRound,
		Permission: req.tier,
		ResultID:   req.ResultID, Failed: req.Failed, RetryOf: req.RetryOf,
		ThreadID: req.ThreadID, RequestID: req.RequestID, RequestHash: hash,
		Instruction: instruction,
		Goal:        req.Goal,
		Constraints: req.Constraints,
		Milestones:  req.Milestones,
		AuthorID:    req.AuthorID,
		Reason:      req.Reason,
		NodeName:    req.NodeName,
		Tier:        req.Tier,
		Harness:     string(req.Harness),
		Model:       req.Model,
		Effort:      req.Effort,
		CWD:         req.CWD,
		Status:      "pending",
		OwnerEntry:  req.ownerEntry,
		Proved:      req.proved,
		Others:      req.others,
	}
	var queueDepth int
	c, err := h.store.Control(ctx, missionID)
	if err != nil {
		h.missionMu.Unlock()
		return MissionInstructResult{}, err
	}
	if review && c.Revision == 0 {
		c.Revision = m.CurrentRevisionNo
	}
	if req.goalRound > 0 {
		if !pursuitOf(ctx, h, missionID).due(req.RequestID) {
			h.missionMu.Unlock()
			return MissionInstructResult{}, store.ErrStaleControl
		}
		c.Revision = m.CurrentRevisionNo
	}
	if review || req.goalRound > 0 || (req.ownerEntry != "" || req.AuthorID == handoverAuthor && brokeOff(c, req.afterCut)) && controlHeld(h, c) {
		// An explicit owner instruction supersedes a wait or a stalled
		// attempt, and what he handed over goes on where it broke off. Cancel the old condition and queue its replacement in
		// one transaction, retaining the caller's idempotency key.
		if c.Revision != m.CurrentRevisionNo {
			h.missionMu.Unlock()
			return MissionInstructResult{}, store.ErrStaleControl
		}
		thread := item.ThreadID
		if item.ThreadID == "" && item.NodeName == "" && item.CWD == "" {
			own := controlItem(c, "")
			thread, item.ThreadID, item.NodeName, item.CWD = c.Thread, own.ThreadID, own.NodeName, own.CWD
		}
		if req.ownerEntry != "" {
			item.AuthorID = "owner"
		}
		now := h.now()
		resumeState(&c, thread, now, false)
		_, err = h.store.ChangeControl(ctx, missionID, store.ControlChange{State: c, FinishWait: c.WaitID, Enqueue: &item, Override: !review && req.goalRound == 0, Now: now})
		if err == nil {
			h.publishControl(missionID)
			outstanding, _ := h.store.ListMissionMailbox(ctx, missionID)
			for _, it := range outstanding {
				if it.Status == "pending" || it.Status == "in_flight" {
					queueDepth++
				}
			}
		}
	} else {
		if c.Reminder { // from now on it is not over once he has been told
			c.Reminder = false
			_, err = h.store.ChangeControl(ctx, missionID, store.ControlChange{State: c, Now: h.now()})
		}
		if err == nil {
			item, queueDepth, err = h.store.EnqueueMissionMailbox(ctx, missionID, item)
		}
	}
	if err != nil {
		h.missionMu.Unlock()
		return MissionInstructResult{}, err
	}

	// Once durable, the intent survives a lost HTTP response.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	res := MissionInstructResult{
		Mission:    m,
		Revision:   revPtr,
		Item:       item,
		QueueDepth: queueDepth,
	}

	var webItem string
	if req.ownerEntry != "" {
		webItem = item.ID
	}
	// Keep enqueue and claim under the same lock. Otherwise a finishing
	// turn can claim this request before the submitter sees its receipt and
	// accidentally discard its verified Web authority.
	dispatchedItem, sendRes, dispErr := h.dispatchNextMissionItemLocked(ctx, missionID, webItem, nil)
	if dispErr != nil {
		// Refresh mission state in case the dispatch error caused an auto-pause (3rd failure).
		if latest, _, lErr := h.store.GetMission(ctx, missionID); lErr == nil {
			res.Mission = latest
		}
		if dispatchedItem != nil && dispatchedItem.ID == item.ID {
			res.Item = *dispatchedItem
		}
		return res, nil
	}
	if dispatchedItem != nil && sendRes != nil {
		if dispatchedItem.ID == item.ID {
			res.Item = *dispatchedItem
			res.Dispatched = true
			res.SendResult = sendRes
		}
	}
	return res, nil
}

// DispatchNextMissionItem attempts to claim and dispatch the oldest pending mailbox item
// if the mission is active and has no item currently in flight.
// missionMu is released before invoking h.Send so concurrent calls never block behind slow dispatch.
func (h *Hub) DispatchNextMissionItem(ctx context.Context, missionID domain.MissionID) (*store.MissionMailboxItem, *SendResult, error) {
	h.missionMu.Lock()
	return h.dispatchNextMissionItemLocked(ctx, missionID, "", nil)
}

// unfit are instructions no device can take now.
// Called with missionMu held. Releases it on all paths before any network I/O.
func (h *Hub) dispatchNextMissionItemLocked(ctx context.Context, missionID domain.MissionID, webItem string, unfit []string) (*store.MissionMailboxItem, *SendResult, error) {
	if paused, reason := h.IsBudgetPaused(ctx); paused {
		h.missionMu.Unlock()
		return nil, nil, errBudgetPaused(reason)
	}

	m, revs, err := h.store.GetMission(ctx, missionID)
	if err != nil {
		h.missionMu.Unlock()
		return nil, nil, err
	}
	if h.held(ctx, missionID) || m.Status == MissionPausedStatus || m.Status == domain.MissionArchived || m.Status == domain.MissionCompleted {
		h.missionMu.Unlock()
		return nil, nil, nil
	}
	if err := dropStep(ctx, h, missionID); err != nil {
		h.missionMu.Unlock()
		return nil, nil, err
	}
	// Claiming marks the item 'in_flight' atomically in SQLite, preserving single-flight
	// even after missionMu is released around h.Send.
	claimed, err := h.store.ClaimNextMissionMailboxItem(ctx, missionID, append(occupied(ctx, h, missionID), unfit...)...)
	if err != nil || claimed == nil {
		h.missionMu.Unlock()
		if claimed != nil && claimed.Status == "cancelled" {
			h.publishControl(missionID)
		}
		return claimed, nil, err
	}
	h.mu.Lock()
	h.missionDispatching[missionID] = claimed.ID
	h.mu.Unlock()
	dispatch := h.missionDispatchFn
	dispatchOverride := dispatch != nil
	if dispatch == nil {
		dispatch = h.Send
	}
	h.missionMu.Unlock()

	// The claim is durable. Navigating away from a web reply must not
	// strand it between claiming the FIFO item and recording the dispatch.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	prompt := claimed.Instruction
	var mode domain.PermissionMode // what the owner says himself goes by the conversation
	if claimed.OwnerEntry == "" {
		mode = stepTier(ctx, h, *claimed)
	}
	timed, apart, begins := false, false, ""
	if m.Ledger.Objective != "" && claimed.ResultID == "" { // the title may be what he once asked for, which reads like asking again
		prompt = fmt.Sprintf("[Mission %s rev.%d] %s\n\n%s", m.ID, m.CurrentRevisionNo, shorten(m.Ledger.Objective, 48), claimed.Instruction)
	}
	if claimed.AuthorID == "condition" && claimed.ControlRevision > 0 {
		prompt = resumeText(claimed.Instruction)
		wait, _ := waitSpec(ctx, h, claimed.WaitID)
		if timed = wait.Kind == "time"; timed {
			told := !rang(ctx, h, wait.id).IsZero()
			prompt = dueText(h.now(), wait, told)
			if spoke, _ := h.store.SpokeSince(ctx, claimed.ThreadID, wait.At); spoke && wait.AnswerOnly && !told {
				prompt += "到点以后你在这条对话里说过话。那时要是已经照这件事告诉过他，就不要再说一遍，简短接一句就行；还没有就照常做。"
			}
		}
		var rev domain.MissionRevision
		if n := len(revs); n > 0 {
			rev = revs[n-1]
		}
		if wait.AnswerOnly && rev.RevisionNo == claimed.ControlRevision {
			// The native permission also prevents this turn from opening
			// a project delivery job, even on the default hosted repo.
			mode = domain.PermPlan
			if goal := "事项目标为「" + plainLabel(rev.Goal, 300) + "」。"; !timed {
				prompt += "\n本轮只读。核对后回答问题并说明依据，不改文件，不提交或部署。" + goal
			} else if rev.Goal != wait.Instruction {
				prompt += goal + inTier(mode)
			} else {
				prompt += inTier(mode)
			}
		} else {
			prompt += inTier(mode)
		}
		apart = wait.InCopy && !wait.AnswerOnly
		if wait.forWork() {
			if first, e := workOf(ctx, h, wait); e == nil {
				begins = startNotice(first)
				prompt += "\n" + checkFirst(first)
			}
			if !apart && !wait.AnswerOnly {
				bringBack(ctx, h, claimed.ThreadID, wait.Entry)
			}
		}
		if claimed.Reason != "" && !timed && (begins == "" || wait.Released) {
			prompt += "\nHub 已核验以下条件。回执仅供参考，无需去设备私有目录查日志。\n" + claimed.Reason
		}
	}
	if claimed.OwnerEntry != "" && claimed.WaitID != "" {
		prompt += answeredWait(ctx, h, claimed.WaitID)
	}
	sendReq := SendRequest{
		missionItemID:  claimed.ID,
		Channel:        "mission",
		ExternalChatID: "mission-" + string(m.ID),
		ThreadID:       claimed.ThreadID,
		MissionID:      m.ID,
		NodeName:       claimed.NodeName,
		Tier:           claimed.Tier,
		Harness:        domain.HarnessKind(claimed.Harness),
		Model:          claimed.Model,
		Effort:         claimed.Effort,
		PermissionMode: mode,
		CWD:            claimed.CWD,
		Prompt:         claimed.Instruction,
		modelPrompt:    prompt,
		title:          m.Title, // "do it as described above" says nothing in a list
		WriteIntent:    apart,   // nobody may have been in his directory when he said so
	}

	sendReq.by = ofStep(*claimed)
	if c, e := h.store.Control(ctx, missionID); e == nil && (sendReq.by.Name == theOwner || sendReq.by.Name == itself) && controlItem(c, "").ThreadID == claimed.ThreadID && c.Revision == m.CurrentRevisionNo && (c.Phase == "repairing" || c.Phase == "queued" || claimed.AuthorID == "condition") {
		sendReq.coordinator = true
		sendReq.controlNotice = controlNotice(*claimed)
		if timed {
			sendReq.controlNotice = say.T("到点了。")
		}
		if begins != "" {
			sendReq.controlNotice = begins
		}
		if claimed.AuthorID == "condition" {
			inHisName(ctx, h, &sendReq, claimed.WaitID)
		}
	}
	if claimed.AuthorID == handoverAuthor || claimed.AuthorID == goalAuthor {
		sendReq.coordinator, sendReq.controlNotice = true, controlNotice(*claimed)
	}
	if claimed.AuthorID == handoverAuthor {
		sendReq.begun.From, _, _ = goingOn(ctx, h)
	}
	sendReq.ownerEntry = claimed.OwnerEntry
	switch {
	case webItem == claimed.ID:
		sendReq.ownerBinding, sendReq.saidAt = webOwner, "web"
	case claimed.AuthorID == "condition": // see inHisName
	case claimed.OwnerEntry != "" || sendReq.by.Name == itself && claimed.Advance == nil:
		sendReq.ownerBinding, sendReq.saidAt = whoseConversation(ctx, h, claimed.ThreadID)
	}
	var sendRes SendResult
	var sendErr error
	if a := claimed.Advance; a != nil {
		if a.Phase != "work" {
			sendReq.PermissionMode, sendReq.settles = domain.PermPlan, true
		}
		items, e := h.store.ListMissionMailbox(ctx, missionID)
		if e != nil {
			sendErr = e
		} else if len(revs) == 0 || revs[len(revs)-1].RevisionNo != a.Revision {
			sendErr = say.Errorf("目标已变化，请核对")
		} else {
			sendReq.modelPrompt = advancePrompt(revs[len(revs)-1], *claimed, items)
		}
	}
	if sendErr == nil {
		sendRes, sendErr = dispatch(ctx, sendReq)
	}
	if sendErr != nil {
		h.mu.Lock()
		delete(h.missionDispatching, missionID)
		h.mu.Unlock()
		h.missionMu.Lock()
		if errors.Is(sendErr, errMissionSendUncertain) {
			_ = h.store.MarkMissionUnknown(ctx, missionID, claimed.ID)
			claimed.Status = "needs_review"
			claimed.Error = sendErr.Error()
			h.missionMu.Unlock()
			h.bus.Publish("mission.updated", map[string]any{"mission_id": missionID})
			return claimed, nil, sendErr
		}
		claimed.Status = "failed"
		claimed.Error = inWords(sendErr)
		consecutive, paused, settleErr := h.store.SettleMissionRun(ctx, missionID, claimed.ID, "failed", claimed.Error, MissionMaxConsecutiveFailures)
		h.missionMu.Unlock()
		if settleErr != nil {
			return claimed, nil, settleErr
		}
		if claimed.ResultID != "" {
			if c, e := h.store.Control(ctx, missionID); e == nil {
				h.settleIdleTurn(ctx, missionID, c)
			}
		}
		h.publishMissionOutcome(missionID, claimed.ID, true, consecutive, paused, claimed.Error)
		notDone(ctx, h, *claimed)
		return claimed, nil, sendErr
	}

	h.mu.Lock()
	// Check whether finishMission already claimed & completed this item while dispatch was returning.
	stillPending := h.missionDispatching[missionID] == claimed.ID
	if stillPending {
		delete(h.missionDispatching, missionID)
		h.missionInFlight[sendRes.SessionID] = missionFlightRef{
			MissionID: missionID,
			ItemID:    claimed.ID,
		}
	}
	h.mu.Unlock()

	h.missionMu.Lock()
	if dispatchOverride {
		_ = h.store.AttachMissionMailboxSession(ctx, missionID, claimed.ID, sendRes.ThreadID, sendRes.SessionID)
	}
	claimed.ThreadID = sendRes.ThreadID
	claimed.SessionID = sendRes.SessionID
	h.missionMu.Unlock()
	h.bus.Publish("mission.mailbox.dispatched", map[string]any{
		"mission_id": missionID,
		"item_id":    claimed.ID,
		"session_id": sendRes.SessionID,
		"thread_id":  sendRes.ThreadID,
	})
	return claimed, &sendRes, nil
}

// inTier tells the model how far a step goes that the owner did not just ask for.
func inTier(mode domain.PermissionMode) string {
	if mode == domain.PermPlan {
		return "这一轮只读，可以查看，不改文件，不提交或部署。"
	}
	return "这一轮按「" + tierName(mode) + "」执行。"
}

// occupied lists the steps of a goal that cannot get on now: their conversation is
// still at something that was said there, or goes on with that once the quota is back, or
// they are what others asked on a device that is away. The rest is for
// ClaimNextMissionMailboxItem.
func occupied(ctx context.Context, h *Hub, mid domain.MissionID) (stuck []string) {
	items, _ := h.store.ListMissionMailbox(ctx, mid)
	away := false
	for _, it := range items {
		if it.Status == "in_flight" && it.Others && it.NodeID != "" && cutOff(h, it) {
			away, stuck = true, append(stuck, it.ID)
		}
		if it.Status != "pending" {
			continue
		}
		var turns []store.Delivery
		var waiting []store.Followup
		if it.ThreadID != "" {
			turns, _, _ = underWay(ctx, h, it.ThreadID)
			waiting, _ = h.store.Followups(ctx, it.ThreadID)
			waiting = slices.DeleteFunc(waiting, func(f store.Followup) bool { return f.Status == store.FollowupUnsent })
		}
		step := SendRequest{ThreadID: it.ThreadID, NodeName: it.NodeName, by: ofStep(it)}
		_, busy, waiting := ahead(ctx, h, step, it.ThreadID, turns, waiting)
		// It would wait for the same device. To go out now would only count as a failure.
		if busy || len(waiting) > 0 || comesAfterLimit(ctx, h, it) || away && awaits(ctx, h, store.Followup{ThreadID: it.ThreadID, Request: pack(step)}) != "" {
			stuck = append(stuck, it.ID)
		}
	}
	return stuck
}

// finishMission completes the in-flight mailbox item, tracks consecutive failures
// (auto-pausing on the 3rd failure per G06). The next item goes out in goOn.
// Non-mailbox / manual turns on a mission thread do NOT affect consecutive_failures or auto-pause.
func (h *Hub) finishMission(ctx context.Context, mid domain.MissionID, sid domain.SessionID, id, status, reason string) error {
	if mid == "" {
		return nil
	}
	h.mu.Lock()
	ref, ok := h.missionInFlight[sid]
	if ok && ref.MissionID == mid && (id == "" || ref.ItemID == id) {
		id = ref.ItemID
		delete(h.missionInFlight, sid)
		if h.missionDispatching[mid] == id {
			delete(h.missionDispatching, mid)
		}
	}
	h.mu.Unlock()
	if id == "" {
		return nil
	}
	stopped, _, err := h.store.StopState(ctx, sid, id)
	if err != nil {
		return err
	}
	if stopped || status == "interrupted" {
		if err := holdAfterStop(ctx, h, mid, id); err != nil {
			return err
		}
	}
	h.missionMu.Lock()
	count, paused, err := h.store.SettleMissionRun(ctx, mid, id, status, reason, MissionMaxConsecutiveFailures)
	h.missionMu.Unlock()
	if err != nil {
		return err
	}
	if status == "done" {
		markForOwner(ctx, h, mid, id)
	}
	h.publishMissionOutcome(mid, id, status == "failed", count, paused, reason)
	return nil
}

func (h *Hub) publishMissionOutcome(missionID domain.MissionID, itemID string, failed bool, consecutive int, paused bool, errMsg string) {
	payload := map[string]any{
		"mission_id":           missionID,
		"item_id":              itemID,
		"failed":               failed,
		"consecutive_failures": consecutive,
		"paused":               paused,
	}
	if errMsg != "" {
		payload["error"] = errMsg
	}
	if paused {
		h.bus.Publish("mission.paused", payload)
	}
	h.bus.Publish("mission.updated", payload)
}

var errMissionSendUncertain = say.Errorf("设备可能已收到指令，请核对执行结果")

// Called before accepting any requests. Pending items are known unsent.
// An in-flight command may already have produced side effects. Do not replay
// it. An exact node receipt may still settle it after reconnect.
func (h *Hub) RecoverMissionMailboxes(ctx context.Context) (int, error) {
	if err := h.store.RecoverTriggerSlots(ctx); err != nil {
		return 0, err
	}
	if err := returnWords(ctx, h); err != nil {
		return 0, err
	}
	if err := returnSteps(ctx, h); err != nil {
		return 0, err
	}
	if err := dropProposals(ctx, h); err != nil {
		return 0, err
	}
	known, err := h.prepareDeliveries(ctx)
	if err != nil {
		return 0, err
	}
	ids, err := h.store.MailboxMissions(ctx)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, mid := range ids {
		items, err := h.store.ListMissionMailbox(ctx, mid)
		if err != nil {
			return count, err
		}
		for _, it := range items {
			if it.Status != "in_flight" || known[it.ID] {
				continue
			}
			if err := h.store.MarkMissionUnknown(ctx, mid, it.ID); err != nil {
				return count, err
			}
			count++
		}
	}
	return count, nil
}

// canTake tells why no device can take a step of a goal right now.
func canTake(ctx context.Context, h *Hub, it store.MissionMailboxItem) error {
	req := SendRequest{MissionID: it.MissionID, ThreadID: it.ThreadID, NodeName: it.NodeName, Tier: it.Tier, Harness: domain.HarnessKind(it.Harness), Model: it.Model, CWD: it.CWD, by: ofStep(it)}
	if it.NodeName == "" && it.Tier == "" { // it goes on wherever its conversation is by now
		if last, err := h.store.GetLatestSessionByThread(ctx, it.ThreadID); err == nil {
			if last, err = goesOnIn(ctx, h, req, last); err == nil {
				req.Harness = cmp.Or(req.Harness, last.Harness)
			}
		}
	}
	mode := domain.PermPlan
	if it.OwnerEntry != "" {
		mode = tierOf(ctx, h, req)
	} else if it.Advance == nil || it.Advance.Phase == "work" {
		mode = stepTier(ctx, h, it)
	}
	return firstFit(ctx, h, &req, func() error {
		among, err := placeTurn(ctx, h, &req)
		switch {
		case errors.Is(err, ErrNoCapable):
		case it.Tier != "":
			if _, _, _, err = h.resolveTierModel(ctx, it.Tier, req.NodeName, req.Harness, modelPick{strings.TrimSpace(req.Model), req.Effort}, nil, domain.Session{PermissionMode: mode}, among); nobodyWouldAsk(ctx, h, it, mode, err) {
				err = nil // it has to go out to say so
			}
		default:
			_, err = h.nodes.SelectNode(ctx, domain.NodeID(req.NodeName), req.Harness, nil, among)
		}
		return err
	})
}

// Scan only unfinished mailboxes. Wait for a capable node instead of charging
// a missing node during startup against the mission failure limit.
func (h *Hub) drainPendingMissions(ctx context.Context) {
	ids, err := h.store.MailboxMissions(ctx)
	if err != nil {
		return
	}
	for _, mid := range ids {
		h.drainMission(ctx, mid, "")
	}
}

// Both the periodic sweep and a delayed end-of-turn callback can find a new
// pending item after its device has disconnected. Check readiness before
// claiming it. A direct instruction still receives its immediate error.
func (h *Hub) drainMission(ctx context.Context, mid domain.MissionID, ended domain.ThreadID) {
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if err != nil {
		return
	}
	var unfit []string
	ready := false
	for _, it := range items {
		if it.Status == "in_flight" && !it.Others || it.InDoubt() {
			break
		}
		if it.Status != "pending" {
			continue
		}
		// A direct owner instruction sent to this very conversation while it
		// was busy has had to wait for that turn to finish. Try it once now,
		// so a lost device is reported to the owner instead of remaining
		// "working". A scheduler wake or an unbound project queue must wait.
		direct := ended != "" && it.ThreadID == ended && it.OwnerEntry != "" && !it.Others && it.WaitID == ""
		if !direct && canTake(ctx, h, it) != nil {
			unfit = append(unfit, it.ID)
		} else {
			ready = true
		}
		if !it.Others { // his go out in order
			break
		}
	}
	if ready {
		h.missionMu.Lock()
		_, _, _ = h.dispatchNextMissionItemLocked(ctx, mid, "", unfit)
	}
}

func (h *Hub) reviewRun(ctx context.Context, mid domain.MissionID, id string) error {
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.ID != id || it.Status != "needs_review" {
			continue
		}
		if err := surelyOver(ctx, h, it); err != nil {
			return err
		}
		return h.store.ReviewMissionRun(ctx, mid, id)
	}
	return say.Errorf("该执行已处理或不需要核对")
}

// surelyOver tells why a run nobody knows the outcome of may still be going on.
func surelyOver(ctx context.Context, h *Hub, it store.MissionMailboxItem) error {
	if it.Restored || it.NodeID == "" || it.SessionID == "" {
		return nil
	}
	if !h.nodes.confirmsIdle(it.NodeID, it.SessionID) && !lost(ctx, h, it.NodeID, time.Time{}, deviceGone) {
		return say.Errorf("设备仍在执行或尚未重连，请等待设备对账")
	}
	sess, err := h.store.GetSession(ctx, it.SessionID)
	if err != nil {
		return err
	}
	if sess.Status.UnderWay() {
		if !h.reconcileSingleOrphan(ctx, sess, orphanOnReturn) {
			return say.Errorf("无法释放原会话")
		}
	}
	return nil
}

// The user owns the instruction once. Later wakeups and automatic repairs
// belong to the Hub. Only internally enqueued control items carry a revision.
func controlNotice(item store.MissionMailboxItem) string {
	if item.AuthorID == goalAuthor {
		if item.Reason != "" {
			return say.T("接着推目标，第 %d 轮。还差：%s", item.GoalRound, plainLabel(item.Reason, 300))
		}
		return say.T("接着推目标，第 %d 轮。", item.GoalRound)
	}
	if item.AuthorID == handoverAuthor {
		return say.T("Alex 接着做这一件，只做一轮，做完等你看。")
	}
	if item.ControlRevision <= 0 {
		return ""
	}
	switch item.AuthorID {
	case "condition":
		if item.Reason != "" {
			return say.T("条件已满足，继续执行。%s", plainLabel(item.Reason, 150))
		}
		return say.T("条件已满足，继续执行原指令。")
	case "coordinator":
		return say.T("独立检查未通过，已将失败证据送回原会话返修。")
	}
	return ""
}

// Older releases stored the control input as another user message. Display
// the correct origin, without rewriting history or guessing from its text.
func (h *Hub) labelPriorControlMessages(ctx context.Context, th domain.Thread, messages []domain.Message) {
	if th.MissionID == "" {
		return
	}
	pending := map[domain.MessageID]int{}
	for i, msg := range messages {
		if msg.SenderType == "user" && msg.SenderID == "mission" && !msg.Recalled {
			pending[msg.ID] = i
		}
	}
	if len(pending) == 0 {
		return
	}
	items, err := h.store.ListMissionMailbox(ctx, th.MissionID)
	if err != nil {
		return
	}
	for _, it := range items {
		i, ok := pending[it.InputID]
		if !ok || it.ThreadID != th.ID {
			continue
		}
		note := controlNotice(it)
		if note == "" && messages[i].Content == it.Instruction {
			note = h.legacyWaitNotice(ctx, it)
		}
		if note != "" {
			m := &messages[i]
			m.SenderType, m.SenderID, m.Direction, m.Content = "system", "hub-control", "internal", note
		}
	}
}
