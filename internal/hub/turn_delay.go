package hub

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// These are observations, never deadlines. Only the owner page and the desk
// inbox use them. Dispatch, recovery and mission control keep their own rules.
const (
	noOutputAfter  = 20 * time.Minute
	repeatAfter    = 10 * time.Minute
	queueAfter     = 10 * time.Minute
	offlineAfter   = 5 * time.Minute
	askAfterNotice = 15 * time.Minute
	// Nobody watches a scheduled task, so the owner is told when it has been silent for this long.
	scheduleSilent = time.Hour
)

type turnDelay struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	key  string
	lag  time.Duration
}

func delayKey(turn string, since time.Time) string { return "delay:" + turn + ":" + sqlTime(since) }

func delay(kind string, since, now time.Time, turn string) *turnDelay {
	minutes := int(now.Sub(since) / time.Minute)
	took := say.T("%d 分钟", minutes)
	if minutes >= 60 {
		took = say.T("%d 小时 %d 分", minutes/60, minutes%60)
	}
	d := &turnDelay{Kind: kind, key: delayKey(turn, since), lag: now.Sub(since)}
	switch kind {
	case "silent":
		d.Text = say.T("%s没有新动静", took)
	case "repeating":
		d.Text = say.T("%s反复调用同一工具，结果没变", took)
	case "offline":
		d.Text = say.T("设备已离线 %s，任务还没结束", took)
	case "queued":
		d.Text = say.T("已排队 %s，还没人接手", took)
	}
	return d
}

// A build or release can legitimately return the same pending result for a
// long time. An open command or registered wait is checked separately.
var normalPoll = regexp.MustCompile(`(?i)\b(gh\s+(run|pr checks)|shipq|build|builds|ci|release|deploy|wait|sleep|write_stdin)\b|等发布|等构建|等上线`)

type repeatedCalls struct {
	last  domain.ToolRun
	first time.Time
	count int
}

func (r *repeatedCalls) observe(s domain.ToolRun) {
	if s.Kind == "file" || s.Scope.Background || editsFile(s) || len(s.Pictures) > 0 ||
		s.CompletedAt.Sub(s.StartedAt) >= repeatAfter || normalPoll.MatchString(s.Tool+" "+s.Target+" "+s.InputPreview) {
		*r = repeatedCalls{}
		return
	}
	p := r.last
	if r.count == 0 || s.ProgressBefore != "" || p.Kind != s.Kind || p.Tool != s.Tool || p.Target != s.Target ||
		p.Scope != s.Scope || p.InputPreview != s.InputPreview || p.Status != s.Status || p.OutputPreview != s.OutputPreview {
		r.first, r.count = *s.CompletedAt, 0
	}
	r.last, r.count = s, r.count+1
}

// All times here are Hub receipts. In particular, neither a device's start
// time nor its duration estimate can age a turn. Reconnects start a fresh
// observation window; its boundary never becomes part of an inbox key.
func inspectTurn(ctx context.Context, h *Hub, d store.Delivery, now time.Time) (*turnDelay, error) {
	it := d.Item
	began := it.EnqueuedAt
	if d.State != "queued" && it.StartedAt != nil {
		began = *it.StartedAt
	}
	if it.StopAt != nil || began.IsZero() || now.Sub(began) < offlineAfter || now.Sub(h.startedAt) < offlineAfter {
		return nil, nil
	}
	sess, err := h.store.GetSession(ctx, it.SessionID)
	if err != nil || sess.Status == domain.SessionWaitingApproval || sess.Status == domain.SessionPausedQuota || sess.Status == domain.SessionDetachedExternal {
		return nil, err
	}
	th, err := h.store.GetThread(ctx, it.ThreadID)
	if err != nil {
		return nil, err
	}
	if th.MissionID != "" {
		c, err := h.store.Control(ctx, th.MissionID)
		if err != nil || c.WaitID != "" || c.Job != nil {
			return nil, err
		}
	}
	if choices, err := h.store.OpenChoices(ctx, it.ThreadID); err != nil || len(choices) > 0 {
		return nil, err
	}
	connected, online := h.nodes.since(it.NodeID)
	if !online {
		node, err := h.store.GetNode(ctx, it.NodeID)
		if err != nil || now.Sub(h.startedAt) < timeToReturn || now.Sub(node.LastSeenAt) < offlineAfter {
			return nil, err
		}
		if node.LastSeenAt.After(began) {
			began = node.LastSeenAt
		}
		return delay("offline", began, now, it.ID), nil
	}
	observed := now.Sub(connected)
	if hubAge := now.Sub(h.startedAt); hubAge < observed {
		observed = hubAge
	}
	if d.State == "queued" {
		if observed >= queueAfter && now.Sub(began) >= queueAfter {
			return delay("queued", began, now, it.ID), nil
		}
		return nil, nil
	}
	if observed < repeatAfter || now.Sub(began) < repeatAfter {
		return nil, nil
	}
	sign, err := h.store.LastSign(ctx, it.ThreadID, it.SessionID)
	if err != nil || sign.Kind == protocol.ActivityBackground && !sign.At.Before(began) {
		return nil, err
	}
	steps, words, err := h.store.TurnActivity(ctx, it)
	if err != nil {
		return nil, err
	}
	last := began
	if words.After(last) {
		last = words
	}
	var calls repeatedCalls
	for _, s := range steps {
		if s.CompletedAt == nil {
			return nil, nil
		}
		if s.CompletedAt.After(last) {
			last = *s.CompletedAt
		}
		calls.observe(s)
	}
	repeated := calls.count >= 4 && !calls.first.Before(words) && calls.last.CompletedAt.Sub(calls.first) >= repeatAfter
	if now.Sub(last) >= noOutputAfter {
		if observed < noOutputAfter {
			return nil, nil
		}
		s := delay("silent", last, now, it.ID)
		if repeated {
			// The loop going quiet is still the same lack of progress.
			s.key = delayKey(it.ID, calls.first)
		}
		return s, nil
	}
	if repeated && now.Sub(last) <= observed {
		return delay("repeating", calls.first, now, it.ID), nil
	}
	return nil, nil
}

// stuck tells whether a scheduled task has been silent for too long.
func (d *turnDelay) stuck() bool {
	return d != nil && d.Kind == "silent" && d.lag >= scheduleSilent
}

// isSchedule leaves out what work waits for. Mission control asks about that itself.
func isSchedule(ctx context.Context, h *Hub, d store.Delivery) bool {
	if d.Item.Firing == nil {
		return false
	}
	tr, err := h.store.GetTrigger(ctx, d.Item.Firing.Trigger)
	return err == nil && tr.Kind != "condition"
}

// silentRun is a run of a scheduled task that is under way and shows nothing for it.
type silentRun struct {
	task  domain.Trigger
	turn  store.Delivery
	delay *turnDelay
}

func silentRuns(ctx context.Context, h *Hub) (out []silentRun, err error) {
	live, err := h.store.LiveTurns(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, d := range live {
		if !isSchedule(ctx, h, d) {
			continue
		}
		s, err := inspectTurn(ctx, h, d, h.now())
		if err != nil {
			return nil, err
		}
		if !s.stuck() {
			continue
		}
		tr, err := h.store.GetTrigger(ctx, d.Item.Firing.Trigger)
		if err != nil {
			return nil, err
		}
		out = append(out, silentRun{tr, d, s})
	}
	return out, nil
}

// silentNotices tells the owner of each silence once. It stops nothing.
func silentNotices(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	runs, err := silentRuns(ctx, h)
	for _, r := range runs {
		if h.now().Add(scheduleSilent - r.delay.lag).Before(since) {
			continue // it was so before he switched notices on
		}
		out = append(out, notice{id: r.delay.key, label: say.T("没动静"), title: say.T("定时任务「%s」", r.task.Name), thread: r.turn.Item.ThreadID,
			why: r.delay.Text, next: say.T("%s看看它停在哪，不要了就停掉")})
	}
	return out, err
}

// oncePerHang puts both lists together. A run that hangs can also keep the next one from
// beginning, and that is one thing to tell: whichever came first has said it.
func oncePerHang(ctx context.Context, h *Hub, missed, silent []notice) ([]notice, error) {
	for _, s := range silent {
		i := slices.IndexFunc(missed, func(m notice) bool { return m.thread == s.thread })
		if i >= 0 {
			row, err := h.store.OutboxByKey(ctx, noticePrefix+missed[i].id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if row.Status == "sent" {
				continue
			}
			missed = slices.Delete(missed, i, i+1)
		}
		missed = append(missed, s)
	}
	return missed, nil
}

// Reconcile only desk assignments. A later owner turn in the same conversation
// is private to the page. Leave an existing notice alone on a failed read.
func deskDelays(ctx context.Context, h *Hub, tasks []store.DeskTask) {
	open, err := h.store.OpenDeskDelays(ctx)
	if err != nil || len(tasks) == 0 && len(open) == 0 {
		return
	}
	live, err := h.store.LiveTurns(ctx, "")
	if err != nil {
		return
	}
	byID := map[string]store.Delivery{}
	for _, d := range live {
		byID[d.Item.ID] = d
	}
	now := h.now()
	keep := map[string]bool{}
	for _, task := range tasks {
		d, ok := byID[task.Turn]
		if !ok || task.Halted {
			continue
		}
		his, err := h.store.IsOwnerWord(ctx, task.Input)
		if err != nil {
			return
		}
		if his {
			continue
		}
		s, err := inspectTurn(ctx, h, d, now)
		if err != nil {
			return
		}
		if s == nil {
			continue
		}
		keep[s.key] = true
		if _, err = h.store.DeskDelayAt(ctx, s.key); err == nil {
			continue
		}
		if _, _, err = h.store.AddDeskEvent(ctx, store.DeskEvent{Key: s.key, Kind: store.DeskDelay, Thread: task.Thread, Title: task.Title, Text: s.Text, At: now}); err != nil {
			return
		}
	}
	for _, e := range open {
		if !keep[e.Key] {
			_, _ = h.store.SettleDeskEvent(ctx, e.ID, store.DeskSettled, "")
		}
	}
}

// The same owner-only projection feeds the home list, live cards and chat.
// Moving a row to the owner's attention changes no execution state.
func showDelays(ctx context.Context, h *Hub, p *Progress, desk bool) {
	if len(p.Doing) == 0 || h.now().Sub(h.startedAt) < offlineAfter {
		return
	}
	live, err := h.store.LiveTurns(ctx, "")
	if err != nil {
		return
	}
	turns := map[domain.ThreadID]store.Delivery{}
	for _, d := range live {
		if turns[d.Item.ThreadID].State != "sent" {
			turns[d.Item.ThreadID] = d
		}
	}
	now := h.now()
	doing := p.Doing[:0]
	for _, it := range p.Doing {
		if d, ok := turns[it.Thread]; ok {
			if it.Delay, _ = inspectTurn(ctx, h, d, now); it.Delay.stuck() && isSchedule(ctx, h, d) &&
				!slices.ContainsFunc(p.Owner, func(o ProgressItem) bool { return o.Thread == it.Thread }) {
				it.Step, it.Phase, it.Detail, it.Since = it.Delay.Text, "attention", it.Delay.Text, now.Add(-it.Delay.lag)
				p.Owner = append(p.Owner, it)
				continue
			}
		} else if !it.queuedAt.IsZero() && now.Sub(it.queuedAt) >= queueAfter && now.Sub(h.startedAt) >= queueAfter {
			it.Delay = delay("queued", it.queuedAt, now, string(it.Mission))
			it.Phase, it.Since = "queued", it.queuedAt
		}
		if s := it.Delay; s != nil {
			it.Step = s.Text
			if desk {
				at, err := h.store.DeskDelayAt(ctx, s.key)
				if err == nil && now.Sub(at) >= askAfterNotice {
					it.Phase, it.Detail, it.Since = "attention", s.Text, at
					p.Owner = append(p.Owner, it)
					continue
				}
			}
		}
		doing = append(doing, it)
	}
	p.Doing = doing
}
