package hub

import (
	"cmp"
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// What the owner wants to be told at a time he hears then, by an executor or else
// by Alex himself, and once. Whatever runs in his conversation goes on.

func (q waitRequest) tellsHim() bool { return q.Kind == "time" && q.AnswerOnly }

func ringID(wait domain.TriggerID) domain.MessageID { return domain.MessageID("msg_remind_" + wait) }

// rang tells whether Alex has said a reminder himself.
func rang(ctx context.Context, h *Hub, wait domain.TriggerID) (yes bool) {
	err := h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=?)`, ringID(wait)).Scan(&yes)
	return err == nil && yes
}

// reminded makes sure that the owner has heard what the last wake was to tell him.
// If no executor has said it in time, Alex does. It reports false as long as one may.
//
// That a turn has begun to speak does not count. What comes before its answer is
// mostly what it is about to do.
func reminded(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl, last store.MissionMailboxItem) bool {
	q, err := waitSpec(ctx, h, last.WaitID)
	if err != nil {
		return false
	}
	late := h.now().Sub(last.EnqueuedAt) >= remindGrace
	switch last.Status {
	case "pending": // its device may be about to come back
		if !late {
			return false
		}
	case "in_flight":
		if !late || last.ReplyID != "" || last.StopAt != nil {
			return false
		}
		if h.store.ReturnRun(ctx, last.ID) != nil { // nobody has begun if it is still in line
			return false
		}
	case "needs_review": // nobody has to look into what only read
		_ = h.store.SettleDelivery(ctx, last.ID, last.SessionID, "failed")
	case "failed":
	default:
		return true
	}
	over := last.Status == "failed" || h.store.GiveUpRun(ctx, mid, last.ID) == nil
	if !over && last.Status != "in_flight" {
		return false
	}
	if over && last.Status == "in_flight" {
		closeUnsent(ctx, h, QueuedTurn{ThreadID: last.ThreadID, SessionID: last.SessionID, NodeID: last.NodeID}, store.ErrStopped)
	}
	switch {
	case !sayReminder(ctx, h, c, q):
		return over && rang(ctx, h, q.id)
	case over:
		letSessionGo(ctx, h, last.SessionID)
	default:
		showRung(ctx, h, mid)
	}
	return over
}

// showRung has the page of a reminder say that there is nothing to wait for in the
// turn that still runs.
func showRung(ctx context.Context, h *Hub, mid domain.MissionID) {
	c, err := h.store.Control(ctx, mid)
	if err != nil || !c.Reminder {
		return
	}
	c.Detail, c.AskAt = say.T("已提醒你，对话里那一轮还没结束"), time.Time{}
	if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()}); err == nil {
		h.publishControl(mid)
	}
}

// ringBeside does the same for a reminder in a conversation that also has work of
// its own to do. That stays when the reminder has been said.
func ringBeside(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) {
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if err != nil || len(items) == 0 {
		return
	}
	last := items[len(items)-1]
	over := last.Status != "pending" && last.Status != "in_flight"
	if last.AuthorID != "condition" || over && h.now().Sub(last.EnqueuedAt) > stallInterval { // he has long seen how that went
		return
	}
	if q, err := waitSpec(ctx, h, last.WaitID); err == nil && q.tellsHim() {
		reminded(ctx, h, mid, c, last)
	}
}

// ringOver has Alex say a reminder whose conversation has had no room for it since
// it was due. Nobody is woken for it afterwards, and what runs there counts for the
// mission again.
func ringOver(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) {
	q, err := waitSpec(ctx, h, c.WaitID)
	if err != nil || !q.tellsHim() || h.now().Sub(q.At) < remindGrace {
		return
	}
	if !sayReminder(ctx, h, c, q) && !rang(ctx, h, q.id) {
		return
	}
	c.Phase = "queued"
	if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, FinishWait: q.id, Met: true, Now: h.now()}); err != nil {
		return
	}
	th, err := h.store.GetThread(ctx, c.Thread)
	sess, e := h.store.GetLatestSessionByThread(ctx, c.Thread)
	if cmp.Or(err, e) == nil {
		h.trackMissionTurn(ctx, th, sess)
	}
	h.publishControl(mid)
	showRung(ctx, h, mid)
}

// sayReminder tells the owner in his own conversation what an executor was to tell
// him. Trying again does not say it twice. It reports whether it was said just now.
func sayReminder(ctx context.Context, h *Hub, c store.MissionControl, q waitRequest) bool {
	th, err := h.store.GetThread(ctx, c.Thread)
	if err != nil {
		return false
	}
	text := say.T("到点了，提醒你：%s", inFull(q.Instruction))
	if q.count() != "" {
		text += say.T("（%s）", q.count())
		if !q.last() && (c.WaitID == "" || c.WaitID == q.id) {
			text += "\n\n" + say.T("后面的几次先停了，要接着提醒就说一声。")
		}
	}
	_, err = h.store.AppendMessage(ctx, domain.Message{ID: ringID(q.id), ChatID: th.ChatID, ThreadID: th.ID,
		SenderType: "system", SenderID: receiptSender, Direction: "internal", Content: text})
	followUpInFeishu(ctx, h, th.ID, "remind-"+string(q.id), text)
	if err != nil {
		return false
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	return true
}

// toCome is what a mission waits for, also if its time has come but the wake has
// not gone out yet.
func toCome(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) (domain.TriggerID, error) {
	if c.WaitID != "" {
		return c.WaitID, nil
	}
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if n := len(items); err == nil && n > 0 && items[n-1].Status == "pending" && items[n-1].AuthorID == "condition" {
		return items[n-1].WaitID, nil
	}
	return "", err
}

// takeBack calls off what is due but has not reached an executor, because its device
// is away.
func takeBack(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) (store.MissionControl, error) {
	begun := say.Errorf("等待的条件已经满足，没有还在等的事")
	if id, err := toCome(ctx, h, mid, c); err != nil || id == "" {
		return c, cmp.Or(err, begun)
	}
	c.Phase, c.Detail, c.Asked, c.AskAt = "review", say.T("等待已取消。可以直接交代下一步。"), true, time.Time{}
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Override: true, Now: h.now()})
	if err != nil {
		return c, err
	}
	h.publishControl(mid)
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if err != nil || items[len(items)-1].Status != "cancelled" {
		return c, cmp.Or(err, begun) // it went out this moment
	}
	return c, nil
}

// onlyPutOff tells whether a mission is there for nothing but what the owner put
// off in a conversation.
func onlyPutOff(ctx context.Context, h *Hub, c store.MissionControl, mid domain.MissionID, goal string) bool {
	tr, _, err := h.store.LastWait(ctx, mid)
	return c.PutOff && err == nil && tr.Prompt == goal
}
