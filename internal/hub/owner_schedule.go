package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // a small Linux image has none, and "9 o'clock in New York" has to work there too

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	listSchedules = "list_schedules"
	tellWhenDone  = "tell_when_done"

	remindGap   = time.Minute      // how close to each other reminders may be
	workGap     = 10 * time.Minute // and runs, which cost quota
	perSentence = 10               // schedules
)

// claim is what a sentence can lead to only once. One sentence may well ask for
// several schedules, write down or call off several pieces of work. The same time written in
// another way is the same one.
func (c *ownerCall) claim() string {
	switch q := c.q; q.Action {
	case "schedule":
		if loc, err := c.zone(); err == nil {
			if sameClock(loc, c.h.now()) {
				q.Zone = ""
			}
			if at, err := clockTime(q.At, loc); err == nil {
				q.At, q.Zone = at.UTC().Format(time.RFC3339), ""
			}
		}
		return q.Action + ":" + domain.ComputeHash(q.What, q.At, strconv.FormatInt(q.Seconds, 10), strings.Join(strings.Fields(q.Cron), " "), q.Zone, strings.TrimSpace(q.Then))[:16]
	case "cancel_schedule":
		return q.Action + ":" + string(q.Schedule)
	case "later":
		return q.Action + ":" + domain.ComputeHash(strings.TrimSpace(q.Goal))[:16]
	case "cancel_wait", "drop", "take_over":
		if q.Everything {
			return q.Action + ":all"
		}
		if q.Mission != "" {
			return q.Action + ":" + string(q.Mission)
		}
	}
	return c.q.Action
}

// schedule sets up what the owner asked for in words. What he meant is up to the
// model, which fills in fields. They are only checked here.
func (c *ownerCall) schedule(ctx context.Context) (none store.OwnerRequest, err error) {
	h, now, text := c.h, c.h.now(), strings.TrimSpace(c.q.Then)
	tr := domain.Trigger{AgentID: c.th.AgentID, Name: shorten(cmp.Or(strings.TrimSpace(c.q.Name), text), 40), Prompt: text,
		Report: domain.ReportBack, Enabled: true, AskedIn: c.turn.Message, State: domain.TriggerState{Unproved: !c.turn.Proved}}
	switch {
	case c.q.What != domain.Remind && c.q.What != "do":
		return none, say.Errorf("请用 what 写明是 remind（到点把 then 这句话告诉本人）还是 do（到点去做 then，再把结果告诉本人）")
	case text == "" || len(text) > 6000:
		return none, say.Errorf("请用 then 写明到点要说的话或要做的事，要能单独看懂")
	}
	gap := workGap
	if c.q.What == domain.Remind {
		tr.Action, gap = domain.Remind, remindGap
	} else {
		tr.NewsOnly, tr.State.Permission = c.q.NewsOnly, c.sess.PermissionMode
		if err = c.place(ctx, &tr); err != nil {
			return none, err
		}
	}
	if err = c.setTime(&tr, gap, now); err != nil {
		return none, err
	}
	all, err := h.store.ListTriggers(ctx)
	if err != nil {
		return none, err
	}
	if n := len(slices.DeleteFunc(all, func(o domain.Trigger) bool { return o.AskedIn != tr.AskedIn })); n >= perSentence {
		return none, say.Errorf("这一句话已经定了 %d 个，先到这里。请如实告诉本人还剩哪些没定", n)
	}
	if tr, err = h.store.CreateTrigger(ctx, tr); err != nil {
		return none, err
	}
	h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tr.ID})
	return store.OwnerRequest{Schedule: tr.ID, Receipt: c.setUp(ctx, tr, now)}, nil
}

// place is where the work is done: in the project this conversation is about, and on
// this device if the model says that it takes what is here.
func (c *ownerCall) place(ctx context.Context, tr *domain.Trigger) error {
	p, ok, err := c.project(ctx, false)
	if err != nil {
		return err
	}
	if ok {
		tr.ProjectID = p.ID
	}
	if c.q.ThisDevice {
		n, err := c.h.store.GetNode(ctx, c.sess.NodeID)
		if err != nil {
			return err
		}
		tr.TargetNode = cmp.Or(n.Name, string(n.ID))
	}
	return checkTrigger(ctx, c.h, *tr)
}

// zone is where the clock hangs that the owner means.
func (c *ownerCall) zone() (*time.Location, error) {
	if c.q.Zone == "" {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(c.q.Zone)
	if err != nil {
		return nil, say.Errorf("不认得时区「%s」，要写成 America/New_York 这样的名字。本人没提别的地方就不要写", plainLabel(c.q.Zone, 40))
	}
	return loc, nil
}

func (c *ownerCall) setTime(tr *domain.Trigger, gap time.Duration, now time.Time) error {
	loc, err := c.zone()
	if err != nil {
		return err
	}
	if c.q.Cron == "" {
		tr.Kind = "once"
		if tr.NextRunAt, err = c.once(loc, now); err != nil {
			return err
		}
		if at := tr.NextRunAt.Local(); at.Second() == 0 {
			tr.ScheduleExpr = at.Format("2006-01-02 15:04")
		} else {
			tr.ScheduleExpr = at.Format(time.RFC3339)
		}
		return nil
	}
	if c.q.At != "" || c.q.Seconds != 0 {
		return say.Errorf("cron 是重复的，at 和 seconds 是一次的，只能选一样")
	}
	tr.Kind, tr.ScheduleExpr = "cron", strings.TrimSpace(c.q.Cron)
	if followsClock(tr.Kind, tr.ScheduleExpr) && !sameClock(loc, now) {
		tr.ScheduleExpr = zonePrefix + c.q.Zone + " " + tr.ScheduleExpr
	}
	if tr.NextRunAt, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, now); err != nil {
		return err
	}
	// What repeats does so within the day, or not that often anyway.
	at := tr.NextRunAt
	for range 60 {
		next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, at)
		if err != nil {
			return err
		}
		if next.Sub(at) < gap {
			if tr.Action == domain.Remind {
				return say.Errorf("太密了，提醒最密每 1 分钟一次。请如实告诉本人，问他要不要改成每 1 分钟一次（* * * * *）")
			}
			return say.Errorf("太密了，到点去做的事最密每 10 分钟一次，因为每次都花额度。请如实告诉本人，问他是改成每 10 分钟一次（*/10 * * * *），还是只要提醒，那样最密每 1 分钟一次。要等眼前这件事的结果，用 wait")
		}
		at = next
	}
	return nil
}

// sameClock tells whether the clocks in loc show what they show here, all year.
func sameClock(loc *time.Location, now time.Time) bool {
	for month := range 12 {
		at := now.AddDate(0, month, 0)
		_, there := at.In(loc).Zone()
		if _, here := at.Local().Zone(); there != here {
			return false
		}
	}
	return true
}

// once reads a clock time at loc. A model that has been talking since yesterday may
// take yesterday for today, so it has to say which day it thinks it is.
func (c *ownerCall) once(loc *time.Location, now time.Time) (time.Time, error) {
	here := now.In(loc)
	clock := here.Format("2006-01-02T15:04 -07:00")
	if c.q.At == "" {
		if c.q.Seconds <= 0 || c.q.Seconds > int64(365*24*time.Hour/time.Second) {
			return now, say.Errorf("请写明时间：一次的用 at 或 seconds，重复的用 cron。现在是 %s", clock)
		}
		return now.Add(time.Duration(c.q.Seconds) * time.Second), nil
	}
	if today := strings.TrimSpace(c.q.Today); today != here.Format(time.DateOnly) && today != now.Local().Format(time.DateOnly) {
		return now, say.Errorf("today 要写今天的日期。现在是 %s，周%s，按这个把 at 重新算一遍", clock, dayOfWeek(int(here.Weekday())))
	}
	at, err := clockTime(c.q.At, loc)
	if err != nil {
		return now, say.Errorf("at 要写成 2026-12-25T09:00 这样，现在是 %s", clock)
	}
	_, offset := at.Zone()
	if _, want := at.In(loc).Zone(); offset != want {
		return now, say.Errorf("at 的时区和本人这里不一样。写成本人这里的钟点，不带时区；说的是别处的时间就写上 zone。现在是 %s", clock)
	}
	if !at.After(now) {
		return now, say.Errorf("%s 已经过了，现在是 %s", at.Format("2006-01-02 15:04"), clock)
	}
	return at, nil
}

// clockTime reads a time that is written with its zone or else is one at loc.
func clockTime(at string, loc *time.Location) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, at)
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02 15:04"} {
		if err == nil {
			break
		}
		t, err = time.ParseInLocation(layout, at, loc)
	}
	return t, err
}

// setUp tells the owner what he can count on: what, when next, where he hears of it
// and how to get rid of it.
func (c *ownerCall) setUp(ctx context.Context, tr domain.Trigger, now time.Time) string {
	next, what, more := sayMoment(tr.NextRunAt, now, true), inFull(tr.Prompt), ""
	if tr.Action != domain.Remind && len([]rune(what)) > 60 { // that is for whoever does it
		what, more = tr.Name, say.T("具体怎么做，在自动化页看得到。")
	}
	var head string
	switch {
	case tr.Action == domain.Remind && tr.Kind == "once":
		head = say.T("定好了：%s 提醒你「%s」，只提醒这一次。", next, what)
	case tr.Action == domain.Remind:
		head = say.T("定好了：%s提醒你「%s」。下一次是%s。", sayPlan(tr, now)+" ", what, next)
	case tr.Kind == "once":
		head = say.T("定好了：%s 去做「%s」，只做这一次。", next, what)
	default:
		head = say.T("定好了：%s去做「%s」。下一次是%s。", sayPlan(tr, now)+" ", what, next)
	}
	if tr.TargetNode != "" {
		head += say.T("在设备 %s 上做。", tr.TargetNode)
	}
	if tr.NewsOnly {
		head += say.T("有新情况才告诉你，没有就不打扰。")
	}
	if paused, err := triggersPaused(ctx, c.h); err == nil && paused {
		more += "\n\n" + say.T("现在定时任务全部暂停着，在[自动化页](/automations)点「全部恢复」以后才会开始。")
	}
	return head + more + "\n\n" + c.whereTold(ctx, tr.Action == domain.Remind) + say.T("想取消就说一声，也可以在[自动化页](/automations)停用。")
}

// whereTold is honest about a page that nobody looks at.
func (c *ownerCall) whereTold(ctx context.Context, reminder bool) string {
	what := say.T("结果")
	if reminder {
		what = say.T("提醒")
	}
	if c.turn.Entry == entryFeishu {
		return say.T("%s会发到飞书这里。", what)
	}
	if cfg, err := readFeishuConfig(ctx, c.h); err == nil && noticesOn(cfg) {
		return say.T("%s会写在这条对话里，同时发到你的飞书私聊。", what)
	}
	return say.T("%s会写在这条对话里。飞书私聊通知没开，不打开网页就看不到。", what)
}

// hasRun tells a schedule for one time that has passed.
func hasRun(h *Hub, tr domain.Trigger) bool {
	return tr.Kind == "once" && !tr.NextRunAt.After(h.now())
}

// turnedOff tells whether what a sentence set up is gone again before its time came:
// turned off or deleted. If the sentence wants the same once more, it gets a new one.
func (c *ownerCall) turnedOff(ctx context.Context, done store.OwnerRequest) bool {
	if c.q.Action != "schedule" || done.Schedule == "" {
		return false
	}
	tr, err := c.h.store.GetTrigger(ctx, done.Schedule)
	return errors.Is(err, sql.ErrNoRows) || err == nil && !tr.Enabled && !hasRun(c.h, tr)
}

// cancelSchedule turns it off. It stays on the page, where he can turn it on again.
func (c *ownerCall) cancelSchedule(ctx context.Context) (none store.OwnerRequest, err error) {
	tr, err := c.h.store.GetTrigger(ctx, c.q.Schedule)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !byClock(tr.Kind) {
		return none, say.Errorf("没有这个定时。先用 %s 核对编号", listSchedules)
	}
	if err != nil {
		return none, err
	}
	was, err := switchOff(ctx, c.h, tr.ID, say.T("你停用了这个任务"))
	if err != nil {
		return none, err
	}
	words := say.T("已停用定时「%s」（%s），不会再自己开始。", tr.Name, sayPlan(tr, c.h.now()))
	if !was.Enabled {
		words = say.T("定时「%s」本来就停着，没有再动它。", tr.Name)
	}
	return store.OwnerRequest{Schedule: tr.ID, Receipt: words + say.T("还想要的话，在[自动化页](/automations)启用。")}, nil
}

// switchOff does what the button on the page does, and returns the task as the page
// showed it before.
func switchOff(ctx context.Context, h *Hub, id domain.TriggerID, why string) (shown taskView, err error) {
	line := ownTrigger(h, id)
	line.Lock()
	defer line.Unlock()
	tr, err := h.store.GetTrigger(ctx, id)
	if err != nil {
		return shown, err
	}
	if shown, err = showTrigger(ctx, h, tr); err != nil {
		return shown, err
	}
	was, now, _, err := changeTrigger(ctx, h, tr, strings.NewReader(`{"enabled":false}`))
	if err == nil {
		now, err = startOver(ctx, h, was, now, true)
	}
	if err == nil {
		err = h.store.UpdateTrigger(ctx, now)
	}
	if err == nil {
		_, err = callOff(ctx, h, id, why)
	}
	h.bus.Publish("trigger.updated", map[string]any{"trigger_id": id})
	return shown, err
}

// schedulesStand goes with "stopped". Stopping is about what runs, and who wants a
// schedule gone has to say so. Of one conversation that is only said if it has to do
// with a schedule, because he asked for that there or it is what the schedule did.
func schedulesStand(ctx context.Context, h *Hub, stopped domain.ThreadID) string {
	list, _ := h.store.ListSchedules(ctx)
	for _, tr := range list {
		if !goesByClock(tr) {
			continue
		}
		ran, _ := h.store.TriggerThread(ctx, tr)
		if stopped == "" || stopped == tr.Thread || stopped == ran {
			return say.T("定时没有动。")
		}
	}
	return ""
}

// tellDone is for work that takes a while, when he wants to hear that it is over.
func (c *ownerCall) tellDone(ctx context.Context) (store.OwnerRequest, error) {
	if c.turn.Entry == entryFeishu {
		return store.OwnerRequest{Receipt: say.T("好，做完就在飞书这里告诉你。")}, nil
	}
	return store.OwnerRequest{Receipt: say.T("好，做完就告诉你。") + c.whereTold(ctx, false)}, nil
}

// scheduleLines goes below what is under way. What begins by itself later is a part of
// what Alex is at.
func scheduleLines(ctx context.Context, h *Hub, web bool) string {
	list, err := h.store.ListSchedules(ctx)
	list = slices.DeleteFunc(list, func(tr domain.Trigger) bool { return !goesByClock(tr) })
	if err != nil || len(list) == 0 {
		return ""
	}
	slices.SortStableFunc(list, func(a, b domain.Trigger) int { return a.NextRunAt.Compare(b.NextRunAt) })
	const shown = 3
	text := "\n\n" + say.T("**定时 · %d**", len(list))
	if paused, err := triggersPaused(ctx, h); err == nil && paused {
		text += say.T("（全部暂停着）")
	}
	if more := len(list) - shown; more > 0 && web {
		text += say.T(" · [另有 %d 个，查看全部](/automations)", more)
	} else if more > 0 {
		text += say.T(" · 另有 %d 个，可在自动化页查看", more)
	}
	for _, tr := range list[:min(shown, len(list))] {
		text += "\n- " + sayPlan(tr, h.now()) + " · " + plainLabel(tr.Name, 32)
	}
	return text
}

// schedules is what the model needs to answer which there are, and to cancel one.
// Whatever can still go off is there, the next one first. Of the rest the latest are,
// after that those that have done what they were for.
func schedules(ctx context.Context, h *Hub) (any, error) {
	list, err := h.store.ListSchedules(ctx)
	if err != nil {
		return nil, err
	}
	var on, off, over []domain.Trigger
	for _, tr := range list {
		switch {
		case !byClock(tr.Kind):
		case tr.Enabled || tr.PausedByRestore:
			on = append(on, tr)
		case !hasRun(h, tr):
			off = append(off, tr)
		default:
			over = append(over, tr)
		}
	}
	soonest := func(a, b domain.Trigger) int { return a.NextRunAt.Compare(b.NextRunAt) }
	latest := func(a, b domain.Trigger) int { return soonest(b, a) }
	slices.SortFunc(on, soonest)
	slices.SortFunc(off, latest)
	slices.SortFunc(over, latest)
	rest, note := append(off, over...), "Alex 的定时都在这里，本人在「自动化」页（/automations）能看和改。"
	if more := len(rest) - 40; more > 0 {
		rest = rest[:40]
		note = fmt.Sprintf("开着的都在这里。停用的和已经到过点的还有 %d 个没列，本人在「自动化」页（/automations）能看和改。", more)
	}
	list = append(on, rest...)
	now, out := h.now(), []map[string]any{}
	for _, tr := range list {
		v, err := showTrigger(ctx, h, tr)
		if err != nil {
			return nil, err
		}
		row := map[string]any{"schedule_id": tr.ID, "name": tr.Name, "what": cmp.Or(tr.Action, "do"), "when": v.When, "on": v.Enabled, "then": shorten(tr.Prompt, 200)}
		if v.Enabled {
			row["next"] = sayMoment(tr.NextRunAt, now, true)
		}
		if tr.PausedByRestore {
			row["on"], row["note"] = false, "从备份恢复的，还停着"
		}
		if v.LastRun != nil {
			row["last"] = v.LastRun.Words + " " + v.LastRun.At.Format("01-02 15:04")
		}
		out = append(out, row)
	}
	if paused, err := triggersPaused(ctx, h); err != nil {
		return nil, err
	} else if paused {
		note = "本人把定时全部暂停了，现在一个都不会开始，过了的点也不补。要恢复得他自己在「自动化」页点「全部恢复」。" + note
	}
	return map[string]any{"now": now.Local().Format(time.RFC3339), "schedules": out, "note": note}, nil
}
