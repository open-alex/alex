package hub

import (
	"context"
	"encoding/json"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A reminder that nobody said this long after its time is said by Alex himself,
// and one that comes later than this owns up to it.
const remindGrace = 2 * time.Minute

// maxRenewals is how often a wake may put the same thing off again before the
// owner has to say so once more. Nothing else ends "every two minutes until I say
// stop" if he forgets about it: each time costs a turn of his quota.
const maxRenewals = 30

// clock writes a moment the way one says it: to the minute, and the day only if
// it is another one.
func clock(now, at time.Time) string {
	now, at = now.Local(), at.Local().Round(time.Minute)
	switch {
	case at.Year() != now.Year():
		return at.Format("2006-01-02 15:04")
	case at.YearDay() != now.YearDay():
		return at.Format("01-02 15:04")
	}
	return at.Format("15:04")
}

// waitSpec reads what a wait was registered with.
func waitSpec(ctx context.Context, h *Hub, id domain.TriggerID) (q waitRequest, err error) {
	tr, err := h.store.GetTrigger(ctx, id)
	if err != nil {
		return q, err
	}
	err = json.Unmarshal([]byte(tr.ScheduleExpr), &q)
	q.Instruction = tr.Prompt
	return q, err
}

// dueText tells the model that the time is up.
func dueText(now time.Time, q waitRequest) string {
	text := "[Alex 的记录] 到点了。本人之前让你到时候接着做「" + q.Instruction + "」。从停下的地方继续，做过的不重复。"
	if q.AnswerOnly {
		text = "[Alex 的记录] 到点了。本人之前让你到时候告诉他「" + q.Instruction + "」。现在就说，像平时聊天那样，一两句就够。"
	}
	if now.Sub(q.At) > remindGrace {
		text += "原定 " + clock(now, q.At) + "，现在已经 " + clock(now, now) + "，晚了，先说明。"
	}
	// Claude is in its plan mode when it may only read, and takes that to rule this out.
	return text + "他要的是反复做的（比如每两分钟一次，直到他说停），就先用 " + ownerRequestTool + " 的 wait 登记下一次，这不算改动，只读和计划模式下都允许；只要一次的不登记。不提登记、等待、条件、权限模式这些内部的说法。"
}

// ownWake finds the wait a turn was woken by, if the time was up and the owner
// had asked for it himself. The turn then stands for the sentence he said.
func ownWake(ctx context.Context, h *Hub, turn store.SpokenTurn) (store.SpokenTurn, waitRequest, bool) {
	id, err := h.store.WaitBehind(ctx, turn.Command)
	if err != nil || id == "" {
		return turn, waitRequest{}, false
	}
	q, err := waitSpec(ctx, h, id)
	if err != nil || q.Kind != "time" {
		return turn, q, false
	}
	turn.Message, turn.Entry, err = h.store.WaitAsked(ctx, id)
	return turn, q, err == nil && turn.Entry != ""
}

// mayRenew tells whether a session is in such a turn. It may only read there, and
// putting the same thing off again changes nothing.
func mayRenew(ctx context.Context, h *Hub, sess domain.Session) bool {
	turn, err := h.store.SpokenTurn(ctx, sess.ID)
	if err != nil {
		return false
	}
	_, _, ok := ownWake(ctx, h, turn)
	return ok
}

// renew puts the thing a wake was for off once more, for "every two minutes until
// I say stop". Only when is new. What is to be done and how far it may go stay as
// the owner asked for it.
func (c *ownerCall) renew(ctx context.Context, q waitRequest) (store.OwnerRequest, error) {
	if n, err := c.h.store.Renewals(ctx, c.turn.Message); err != nil {
		return store.OwnerRequest{}, err
	} else if n > maxRenewals { // the one being made counts
		return store.OwnerRequest{}, say.Errorf("这件事已经连着自动登记了 %d 次。要继续得本人再说一声，请现在问他还要不要。", maxRenewals)
	}
	c.q.Then, c.q.AnswerOnly = q.Instruction, q.AnswerOnly
	return c.wait(ctx)
}

// moreThanAReminder keeps a mission open once the owner wants more of it.
func moreThanAReminder(ctx context.Context, h *Hub, mid domain.MissionID) error {
	c, err := h.store.Control(ctx, mid)
	if err != nil || !c.Reminder {
		return err
	}
	c.Reminder = false
	_, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()})
	return err
}

// settleReminder closes what was only there to tell the owner something, once
// that has been said or he does not want it any more. His conversation is as free
// as before. If no executor got to say it, Alex does.
func settleReminder(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) bool {
	busy, err := h.store.MissionBusy(ctx, mid)
	if err != nil || busy {
		return false
	}
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if err != nil {
		return false
	}
	_, met, err := h.store.LastWait(ctx, mid)
	if err != nil {
		return false
	}
	c.Detail = say.T("已取消提醒")
	if met && len(items) > 0 {
		c.Detail = say.T("已提醒")
		last := items[len(items)-1]
		if last.Status == "pending" && h.now().Sub(last.EnqueuedAt) < remindGrace {
			return false // its device may be about to come back
		}
		if last.Status == "pending" || last.Status == "needs_review" {
			if err = h.store.GiveUpRun(ctx, mid, last.ID); err != nil {
				return false
			}
			last.Status = "failed"
		}
		if last.AuthorID == "condition" && last.Status == "failed" {
			sayReminder(ctx, h, c.Thread, last)
			letSessionGo(ctx, h, last.SessionID) // how that turn ended is of no use to him
		}
	}
	c.Asked, c.AskAt = false, time.Time{}
	if c, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()}); err != nil {
		return false
	}
	if err = h.store.ChangeMission(ctx, mid, store.MissionChange{Revision: c.Revision, Checked: &[]int{}, Action: "complete", Leave: c.Thread}); err != nil {
		return false
	}
	h.publishControl(mid)
	return true
}

// sayReminder tells the owner in his own conversation what an executor was to
// tell him. Trying again does not say it twice.
func sayReminder(ctx context.Context, h *Hub, tid domain.ThreadID, item store.MissionMailboxItem) {
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return
	}
	text := say.T("到点了，提醒你：%s", inFull(item.Instruction))
	if msg, _, err := h.store.WaitAsked(ctx, item.WaitID); err == nil {
		if n, err := h.store.Renewals(ctx, msg); err == nil && n > 0 {
			text += "\n\n" + say.T("后面的几次先停了，要接着提醒就说一声。")
		}
	}
	_, _ = h.store.AppendMessage(ctx, domain.Message{ID: domain.MessageID("msg_remind_" + item.ID), ChatID: th.ChatID, ThreadID: th.ID,
		SenderType: "system", SenderID: receiptSender, Direction: "internal", Content: text})
	followUpInFeishu(ctx, h, th.ID, "remind-"+item.ID, text)
}
