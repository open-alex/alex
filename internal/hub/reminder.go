package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"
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
	now, at = now.Local(), at.Local()
	switch {
	case at.Year() != now.Year():
		return at.Format("2006-01-02 15:04")
	case at.YearDay() != now.YearDay():
		return at.Format("01-02 15:04")
	}
	return at.Format("15:04")
}

// timeReceipt says when the owner hears of it again, and of what.
func timeReceipt(now time.Time, q waitRequest, text string) string {
	receipt := say.Later("%s 接着做：%s")
	if q.AnswerOnly {
		receipt = say.Later("%s 提醒你：%s")
	}
	if text = inFull(text); q.Times > 1 {
		text += say.T("（共 %d 次）", q.Times)
	}
	return say.T(receipt, clock(now, q.At), text)
}

// count says which time this is, if there is more than one. The model's own
// words about it are not relied on: they stay as they were the first time.
func (q waitRequest) count() string {
	nth := max(q.Nth, 1)
	switch {
	case q.Times > 1:
		return say.T("第 %d 次，共 %d 次", nth, q.Times)
	case nth > 1:
		return say.T("第 %d 次", nth)
	}
	return ""
}

func (q waitRequest) last() bool { return q.Times > 0 && max(q.Nth, 1) >= q.Times }

// waitSpec reads what a wait was registered with.
func waitSpec(ctx context.Context, h *Hub, id domain.TriggerID) (q waitRequest, err error) {
	tr, err := h.store.GetTrigger(ctx, id)
	if err != nil {
		return q, err
	}
	err = json.Unmarshal([]byte(tr.ScheduleExpr), &q)
	q.Instruction, q.id, q.name = tr.Prompt, tr.ID, tr.Name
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
	if n := q.count(); n != "" {
		text += "这是" + n + "，说到次数以这个为准。"
	}
	switch {
	case q.last():
		text += "这是最后一次，不再登记。"
	case q.Times > 0:
		text += "先用 " + ownerRequestTool + " 的 wait 登记下一次，then 不用填，" + renewAllowed + "。"
	default:
		text += "他要的是反复做的（比如每两分钟一次，直到他说停），就先用 " + ownerRequestTool + " 的 wait 登记下一次，then 不用填，" + renewAllowed + "；只要一次的不登记。"
	}
	return text + "不提登记、等待、条件、权限模式这些内部的说法。"
}

// Claude is in its plan mode when it may only read, and takes that to rule this out.
const renewAllowed = "这不算改动，只读和计划模式下都允许"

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
// I say stop". Only when is new. What is to be done, how far it may go and how
// often in all stay as the owner asked for it.
func (c *ownerCall) renew(ctx context.Context, q waitRequest) (store.OwnerRequest, error) {
	if q.last() {
		return store.OwnerRequest{}, say.Errorf("说好的 %d 次已经到了，不用再登记。", q.Times)
	}
	if q.count() != "" && rang(ctx, c.h, q.id) {
		return store.OwnerRequest{}, say.Errorf("你一直没说话，Alex 已经替你提醒过，也告诉本人后面的几次先停了。不用再登记，也不用再提醒一遍。")
	}
	if q.Nth > maxRenewals {
		return store.OwnerRequest{}, say.Errorf("这件事已经连着自动登记了 %d 次。要继续得本人再说一声，请现在问他还要不要。", maxRenewals)
	}
	if then := strings.TrimSpace(c.q.Then); then != "" && then != q.Instruction {
		return store.OwnerRequest{}, say.Errorf("没有登记。这一轮只能把「%s」再登记一次，then 不用填。要是想登记的是别的事，它在这里登记不了：不要说已经安排好，如实告诉本人，请他在新对话里再说那一件（飞书里发 /new 加上要说的话）。", inFull(q.Instruction))
	}
	c.q.Then, c.q.AnswerOnly, c.q.Times, c.nth = q.Instruction, q.AnswerOnly, q.Times, max(q.Nth, 1)+1
	return c.wait(ctx)
}

// endRepeats takes back what is still to come of a reminder that the owner stops
// while it is being said, as one ends an alarm. The next time may have been put down
// a moment ago, or not yet. It tells whether the reminder was to come again and does
// not any more.
func endRepeats(ctx context.Context, h *Hub, tid domain.ThreadID, sid domain.SessionID, turn string) bool {
	id, err := h.store.WaitBehind(ctx, turn)
	tr, e := h.store.GetTrigger(ctx, id)
	q, e2 := waitSpec(ctx, h, id)
	if cmp.Or(err, e, e2) != nil || !q.AnswerOnly {
		return false
	}
	if now, err := h.store.GetLatestSessionByThread(ctx, tid); err != nil || now.ID != sid {
		return false // he only went on elsewhere
	}
	last, _, err := h.store.LastWait(ctx, tr.MissionID)
	if err != nil {
		return false
	}
	if next, err := waitSpec(ctx, h, last.ID); err != nil || next.Nth <= max(q.Nth, 1) {
		return err == nil && q.count() != "" && !q.last()
	}
	c, err := h.store.Control(ctx, tr.MissionID)
	if err == nil && c.WaitID == last.ID {
		_, err = h.answerControl(ctx, tr.MissionID, ownerAnswer{Generation: c.Generation}, true)
	}
	return err == nil
}

// afterStop says what becomes of the reminder that a stopped turn was about: the
// one it was saying does not come again, and the one it had put down still does.
func afterStop(ctx context.Context, h *Hub, tid domain.ThreadID, sid domain.SessionID, turn string) string {
	if endRepeats(ctx, h, tid, sid, turn) {
		return say.T("后面的提醒也不再响。")
	}
	th, err := h.store.GetThread(ctx, tid)
	if err != nil || th.MissionID == "" {
		return ""
	}
	c, err := h.store.Control(ctx, th.MissionID)
	if err != nil || c.WaitID == "" {
		return ""
	}
	if his, err := h.store.WaitSetIn(ctx, c.WaitID, turn); err != nil || !his {
		return ""
	}
	return stillComes(ctx, h, c.WaitID)
}

// stillComes says that something he asked for earlier has not gone away.
func stillComes(ctx context.Context, h *Hub, wait domain.TriggerID) string {
	q, err := waitSpec(ctx, h, wait)
	switch {
	case err != nil:
		return ""
	case q.tellsHim():
		return say.T("%s 的提醒还在，不要了就说一声。", clock(h.now(), q.At))
	case q.Kind == "time":
		return say.T("%s 还会接着做，不要了就说一声。", clock(h.now(), q.At))
	}
	return say.T("还在等的「%s」没有取消，不要了就说一声。", q.name)
}

func andThen(text, rest string) string {
	if text == say.T("已停止。") && rest == say.T("后面的提醒也不再响。") {
		return say.T("已停止，后面的提醒也不再响。")
	}
	return strings.TrimSpace(text + rest)
}

// moreThanAReminder keeps a mission open once the owner wants more of it.
func moreThanAReminder(ctx context.Context, h *Hub, mid domain.MissionID) error {
	c, err := h.store.Control(ctx, mid)
	if err != nil || !c.PutOff {
		return err
	}
	c.PutOff, c.Reminder = false, false
	_, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()})
	return err
}

// settleReminder closes what was only there to tell the owner something, once
// that has been said or he does not want it any more. His conversation is as free
// as before. One that comes again stays, but each time is seen to by itself.
func settleReminder(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) bool {
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if err != nil {
		return false
	}
	var last store.MissionMailboxItem
	if len(items) > 0 {
		last = items[len(items)-1]
	}
	busy, err := h.store.MissionBusy(ctx, mid)
	if err != nil || last.ID != "" && !reminded(ctx, h, mid, c, last) || busy || c.WaitID != "" {
		return false
	}
	_, met, err := h.store.LastWait(ctx, mid)
	if err != nil {
		return false
	}
	c.Detail = say.T("已取消提醒")
	if met && last.Status != "cancelled" {
		c.Detail = say.T("已提醒")
	}
	c.Asked, c.AskAt = false, time.Time{}
	if c, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()}); err != nil {
		return false
	}
	if err = h.store.ChangeMission(ctx, mid, store.MissionChange{Revision: c.Revision, Checked: &[]int{}, Action: "complete", Leave: c.Thread}); err != nil {
		return false
	}
	if last.Status == "failed" || last.Status == "needs_review" {
		letSessionGo(ctx, h, last.SessionID) // how that turn ended is of no use to him
	}
	h.publishControl(mid)
	return true
}
