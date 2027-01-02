package hub

import (
	"context"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// What the owner wants to hear at a time he hears of then. If nobody has got to it,
// Alex says so himself, once. That is a word in between. Whether he only wanted to be
// reminded or something is to be looked up first, and whether it comes again, is for
// the executor to know, so it is woken all the same as soon as there is room.

func (q waitRequest) tellsHim() bool { return q.Kind == "time" && q.AnswerOnly }

func ringID(wait domain.TriggerID) domain.MessageID { return domain.MessageID("msg_remind_" + wait) }

// rang is when Alex said a reminder himself, or zero.
func rang(ctx context.Context, h *Hub, wait domain.TriggerID) (at time.Time) {
	var text string
	if h.store.Reader().QueryRowContext(ctx, `SELECT created_at FROM messages WHERE id=?`, ringID(wait)).Scan(&text) == nil {
		at, _ = time.Parse(time.RFC3339Nano, text)
	}
	return at
}

// ring looks after the last thing that was due. What an executor says on the way to
// its answer does not count, because it is mostly what it is about to do.
func ring(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) {
	if allDone(c) {
		return // it is settled how that went
	}
	items, err := h.store.ListMissionMailbox(ctx, mid)
	items = slices.DeleteFunc(items, func(it store.MissionMailboxItem) bool { return it.Others })
	n := len(items)
	if err != nil || n == 0 {
		return
	}
	wake := items[n-1]
	q, err := waitSpec(ctx, h, wake.WaitID)
	if err != nil || !q.tellsHim() || wake.AuthorID != "condition" {
		return
	}
	switch wake.Status {
	case "pending", "in_flight":
		if h.now().Sub(wake.EnqueuedAt) >= remindGrace && wake.ReplyID == "" && wake.StopAt == nil {
			sayDue(ctx, h, q, false)
		}
	case "needs_review": // nobody has to look into what only read
		_ = h.store.SettleDelivery(ctx, wake.ID, wake.SessionID, "failed")
		_ = h.store.GiveUpRun(ctx, mid, wake.ID)
		letSessionGo(ctx, h, wake.SessionID)
		fallthrough
	case "failed":
		sayDue(ctx, h, q, true)
	}
}

// ringMeanwhile does the same while his conversation has no room for the wake.
func ringMeanwhile(ctx context.Context, h *Hub, wait domain.TriggerID) {
	if q, err := waitSpec(ctx, h, wait); err == nil && q.tellsHim() && h.now().Sub(q.At) >= remindGrace {
		sayDue(ctx, h, q, false)
	}
}

// sayDue tells the owner that the time has come, unless Alex has done so before.
func sayDue(ctx context.Context, h *Hub, q waitRequest, failed bool) {
	th, err := h.store.GetThread(ctx, q.Thread)
	if err != nil || !rang(ctx, h, q.id).IsZero() {
		return
	}
	text := inFull(q.Instruction)
	if n := q.count(); n != "" {
		text += say.T("（%s）", n)
	}
	words := say.Later("到点了：%s\n\n我先说一声。这会儿还没腾出手，要查要做的，腾出手就接着。")
	if failed {
		words = say.Later("到点了：%s\n\n我先说一声。这次没跑成，要查要做的都还没做，要接着就回一句。")
	}
	text = say.T(words, text)
	if _, err = h.store.AppendMessage(ctx, domain.Message{ID: ringID(q.id), ChatID: th.ChatID, ThreadID: th.ID,
		SenderType: "system", SenderID: receiptSender, Direction: "internal", Content: text}); err != nil {
		return
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	followUpInFeishu(ctx, h, th.ID, "remind-"+string(q.id), text)
}

// alreadyTold is what a wake has to know if Alex was faster, also if that happened
// while it was in line for its device.
func alreadyTold(ctx context.Context, h *Hub, id domain.TriggerID) string {
	at := rang(ctx, h, id)
	if at.IsZero() {
		return ""
	}
	return "\n[Alex 的记录] Alex 在 " + clock(h.now(), at) + " 已经替你告诉过本人到点了，只说了这一句，别的什么都还没做。所以：他只是要个提醒的，不要再提醒一遍，用一句话结束这一轮；要去查的，现在去查，把结果告诉他；要反复的，先照上面说的登记下一次。"
}

// toCome is what a mission waits for, also if its time has come but the wake has
// not gone out yet.
func toCome(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) (domain.TriggerID, error) {
	if c.WaitID != "" {
		return c.WaitID, nil
	}
	items, err := h.store.ListMissionMailbox(ctx, mid)
	items = slices.DeleteFunc(items, func(it store.MissionMailboxItem) bool { return it.Others })
	if n := len(items); err == nil && n > 0 && items[n-1].Status == "pending" && items[n-1].AuthorID == "condition" {
		return items[n-1].WaitID, nil
	}
	return "", err
}

// callOffDue calls off what is due but has not gone out, because its device is away or
// his conversation busy.
func callOffDue(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) (store.MissionControl, error) {
	c.Phase, c.Detail, c.Asked, c.AskAt = "review", say.T("等待已取消。可以直接交代下一步。"), true, time.Time{}
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Withdraw: true, Now: h.now()})
	if err == nil {
		h.publishControl(mid)
	}
	return c, err
}

// onlyAWait says the same for whoever has not read how the mission stands.
func onlyAWait(ctx context.Context, h *Hub, mid domain.MissionID, revs []domain.MissionRevision) bool {
	c, err := h.store.Control(ctx, mid)
	return err == nil && onlyPutOff(ctx, h, c, mid, revs[len(revs)-1].Goal)
}

// onlyPutOff tells whether a mission is there for nothing but what the owner put
// off in a conversation.
func onlyPutOff(ctx context.Context, h *Hub, c store.MissionControl, mid domain.MissionID, goal string) bool {
	if !c.PutOff {
		return false
	}
	is, err := h.store.IsWait(ctx, mid, goal)
	return err == nil && is
}
