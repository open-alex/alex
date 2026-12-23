package hub

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	triggerPatience = 24 * time.Hour // how long a time that passed is made up for
	triggerFailures = 3              // in a row, and a task is not tried again
)

// errStillRunning is for a task whose last run goes on.
var errStillRunning = errors.New("the last run has not ended")

// waitError is what a task waits for although it is time. It begins once that is over.
type waitError struct{ why string }

func (e waitError) Error() string { return e.why }

// ownTrigger keeps a task to its caller, who has to read it again: a run and the
// page would otherwise save their own picture of it over each other's.
func ownTrigger(h *Hub, id domain.TriggerID) *sync.Mutex {
	line, _ := h.lines.LoadOrStore(id, &sync.Mutex{})
	return line.(*sync.Mutex)
}

// TickTriggers does what is due to each scheduled task and says how many began.
func (h *Hub) TickTriggers(ctx context.Context) int {
	list, err := h.store.ListTriggers(ctx)
	if err != nil {
		return 0
	}
	began := 0
	for _, tr := range list {
		if goesByClock(tr) && tendTrigger(ctx, h, tr.ID) {
			began++
		}
	}
	return began
}

func goesByClock(tr domain.Trigger) bool {
	return tr.Enabled && !tr.PausedByRestore && byClock(tr.Kind) && !tr.NextRunAt.IsZero()
}

// tendTrigger begins a run if it is time. A time that has come stays due until a
// run is on record for it, or for a day at most.
func tendTrigger(ctx context.Context, h *Hub, id domain.TriggerID) (began bool) {
	line := ownTrigger(h, id)
	if !line.TryLock() {
		return false // someone is changing it or runs it right now
	}
	defer line.Unlock()
	tr, err := h.store.GetTrigger(ctx, id)
	if err != nil || !goesByClock(tr) {
		return false
	}
	runs, err := h.store.TriggerRuns(ctx, id)
	if err != nil {
		return false
	}
	if n, why := failedInARow(tr, runs); n >= triggerFailures && tr.Kind != "once" {
		tr.Enabled, tr.LastError = false, say.T("连着 %d 次没做成，已停用。最后一次：%s", n, why)
		tr.State.Fault = &domain.TriggerFault{Kind: "stopped", Why: why, First: h.now(), At: h.now(), Times: n}
		saveTrigger(ctx, h, tr)
		return false
	}
	now := h.now()
	if tr.NextRunAt.After(now) {
		_ = keepToClock(ctx, h, tr, now)
		return false
	}
	if now.Sub(tr.NextRunAt) > triggerPatience {
		if tr = passOver(ctx, h, tr, now); !goesByClock(tr) || tr.NextRunAt.After(now) {
			return false
		}
	}
	paused, why := h.IsBudgetPaused(ctx)
	if paused {
		err = waitError{why}
	} else {
		began, err = beginRun(ctx, h, tr, runs, false)
	}
	var wait waitError
	switch {
	case began || errors.Is(err, context.Canceled) || errors.Is(err, store.ErrNotDue):
	case errors.Is(err, errStillRunning) && tr.Kind != "once":
		if next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, now); err == nil {
			tr.NextRunAt, tr.State.Waits = next, ""
			tr.CoalescedCount++
			saveTrigger(ctx, h, tr)
		}
	case errors.Is(err, errStillRunning):
		waitTrigger(ctx, h, tr, say.T("上一轮还没跑完"))
	case errors.As(err, &wait):
		waitTrigger(ctx, h, tr, wait.why)
	case say.Ours(err) && !errors.Is(err, ErrNoCapable):
		refuseTrigger(ctx, h, tr, firstSentence(failureReason(ctx, h, err)), now)
	default: // a device that is away or slow, or trouble of our own: it may well work in a while
		waitTrigger(ctx, h, tr, firstSentence(failureReason(ctx, h, err)))
	}
	return began
}

// beginRun sends what a task says. The run is on record together with the turn
// it begins, so began holds even if something goes wrong after that. A task that
// is due is no longer, whoever sets it off. The caller owns the task.
func beginRun(ctx context.Context, h *Hub, tr domain.Trigger, runs []store.TriggerRun, trailing bool) (began bool, err error) {
	now := h.now()
	key := strings.TrimSpace(tr.CoalesceKey)
	f := store.Firing{Trigger: tr.ID, Key: key, At: now}
	if goesByClock(tr) && !tr.NextRunAt.After(now) {
		f.Due, f.Last = tr.NextRunAt, tr.Kind == "once"
		if !f.Last {
			if f.Next, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, now); err != nil {
				return false, err
			}
		}
	}
	if key != "" && !trailing {
		first, err := h.store.ReserveTrigger(ctx, key, tr.ID)
		if err != nil {
			return false, err
		}
		if !first {
			h.bus.Publish("trigger.coalesced", map[string]any{"trigger_id": tr.ID, "coalesce_key": key})
			return false, errStillRunning
		}
	}
	defer func() {
		if key != "" && (err != nil || !began) {
			_ = h.store.ReleaseUnsentTrigger(ctx, key)
		}
	}()
	if key == "" {
		for _, r := range runs {
			if r.Live {
				return false, errStillRunning
			}
		}
		if waits, err := h.store.TriggerWaits(ctx, tr.ID); err != nil || waits {
			return false, cmp.Or(err, errStillRunning)
		}
	}
	req := SendRequest{
		firing:         &f,
		title:          fmt.Sprintf("%s · %s", tr.Name, now.Local().Format("01-02 15:04")),
		Channel:        "trigger",
		ExternalChatID: "trigger:" + string(tr.ID),
		MissionID:      tr.MissionID,
		NodeName:       tr.TargetNode,
		ProjectID:      tr.ProjectID,
		Tier:           cmp.Or(tr.Tier, "fast"),
		Prompt:         cmp.Or(strings.TrimSpace(tr.Prompt), tr.Name),
	}
	if req.ThreadID, err = goesOnIn(ctx, h, tr, runs); err != nil {
		return false, err
	}
	res, err := h.Send(ctx, req)
	if err == nil && !f.Saved { // the same words wait in that conversation already
		err = errStillRunning
	}
	if f.Saved {
		h.bus.Publish("trigger.fired", map[string]any{"trigger_id": tr.ID, "thread_id": res.ThreadID})
	}
	return f.Saved, err
}

// goesOnIn is the conversation a task runs in, or none for a new one.
func goesOnIn(ctx context.Context, h *Hub, tr domain.Trigger, runs []store.TriggerRun) (tid domain.ThreadID, err error) {
	if tr.Mode != "enqueue" {
		// One that stopped at a limit is not begun over and over beside itself.
		if len(runs) > 0 && runs[0].ThreadAt == string(domain.SessionPausedQuota) && atLimit(runs[0]) && runs[0].Row > tr.State.Anew {
			tid = runs[0].Thread
		}
		return tid, nil
	}
	if tid, err = h.store.TriggerThread(ctx, tr); err != nil || tid == "" {
		return "", err
	}
	waiting, err := h.store.Followups(ctx, tid)
	if err != nil {
		return "", err
	}
	for _, f := range waiting {
		if f.Status != store.FollowupUnsent {
			return "", waitError{say.T("它接着用的那条对话里还有话没轮到")}
		}
	}
	if !h.AtRest(ctx, tid) {
		return "", waitError{say.T("它接着用的那条对话还没停下来")}
	}
	return tid, nil
}

func atLimit(r store.TriggerRun) bool {
	tag, _, _ := strings.Cut(strings.TrimPrefix(r.Failure, "[error: "), "]")
	class, _, _ := strings.Cut(tag, " ") // it can go on with when the limit is over
	return r.Status == "failed" && slices.Contains([]domain.ErrorClass{domain.ErrRateLimit, domain.ErrQuotaExhaust}, domain.ErrorClass(class))
}

// failedInARow counts what a task got wrong since it last worked, and says how it
// failed last. A limit, a run the owner stopped and one that a device lost say
// nothing about the task.
func failedInARow(tr domain.Trigger, runs []store.TriggerRun) (n int, why string) {
	if f := tr.State.Fault; f != nil && f.Kind == "refused" {
		n, why = f.Times, f.Why
	}
	for _, r := range runs {
		if r.Row <= tr.State.Counted || r.Status == "done" {
			break
		}
		if r.Status == "failed" && !atLimit(r) {
			if n++; why == "" {
				why, _, _ = stopWords("failed", r.Failure)
			}
		}
	}
	return n, why
}

func saveTrigger(ctx context.Context, h *Hub, tr domain.Trigger) {
	if h.store.UpdateTrigger(ctx, tr) == nil {
		h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tr.ID})
	}
}

func waitTrigger(ctx context.Context, h *Hub, tr domain.Trigger, why string) {
	if tr.State.Waits != why {
		tr.State.Waits = why
		saveTrigger(ctx, h, tr)
	}
}

// refuseTrigger is for a task that cannot run the way it is.
func refuseTrigger(ctx context.Context, h *Hub, tr domain.Trigger, why string, now time.Time) {
	tr = didNotRun(tr, "refused", why, now)
	next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, now)
	if tr.Enabled = err == nil && tr.Kind != "once"; tr.Enabled {
		tr.NextRunAt = next
	}
	saveTrigger(ctx, h, tr)
}

// passOver gives up a time that passed more than a day ago. What a task that comes
// round again came due for since then still counts.
func passOver(ctx context.Context, h *Hub, tr domain.Trigger, now time.Time) domain.Trigger {
	tr = didNotRun(tr, "missed", cmp.Or(tr.State.Waits, say.T("那时 Alex 没有在运行")), now)
	next := now
	switch spec := strings.TrimSpace(tr.ScheduleExpr); {
	case tr.Kind == "once":
		tr.Enabled, next = false, tr.NextRunAt
	case followsClock(tr.Kind, spec):
		at, err := computeInitialNextRun(tr.Kind, spec, now.Add(-triggerPatience))
		for next = at; err == nil && !at.After(now); at, err = computeInitialNextRun(tr.Kind, spec, at) {
			next = at
		}
		if err != nil {
			next = now // it says so when it is due
		}
	}
	tr.NextRunAt = next
	saveTrigger(ctx, h, tr)
	return tr
}

func didNotRun(tr domain.Trigger, kind, why string, now time.Time) domain.Trigger {
	fault := domain.TriggerFault{Kind: kind, Why: why, First: tr.NextRunAt, At: now, Times: 1}
	if was := tr.State.Fault; was != nil && was.Kind == kind {
		fault.First, fault.Times = was.First, was.Times+1
	}
	tr.State.Fault, tr.State.Waits = &fault, ""
	tr.LastError = say.T("%s 那次没跑成：%s", tr.NextRunAt.Local().Format("01-02 15:04"), why)
	return tr
}

// followsClock tells times of the day from "@every", which counts from the last
// run. An interval without the "@" is short for that.
func followsClock(kind, expr string) bool {
	expr = strings.TrimSpace(expr)
	return (kind == "cron" || kind == "interval" && strings.HasPrefix(expr, "@")) && !strings.HasPrefix(expr, "@every ")
}

// keepToClock moves a run that is not due yet to local clock time. Older versions
// computed it in UTC, and since then the clock may have been set or the machine
// taken to another time zone. A clock that is put back does not bring back a time
// the task ran for.
func keepToClock(ctx context.Context, h *Hub, tr domain.Trigger, now time.Time) error {
	from := now
	if last := tr.LastRunAt; last != nil && last.After(now) && last.Sub(now) <= triggerPatience {
		from = *last
	}
	if tr.Kind == "once" {
		return nil
	}
	next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, from)
	if err != nil || next.Equal(tr.NextRunAt) || !followsClock(tr.Kind, tr.ScheduleExpr) && next.After(tr.NextRunAt) {
		return nil
	}
	if f := tr.State.Fault; f != nil && f.Kind == "missed" && !f.First.Before(next) {
		tr.State.Fault, tr.LastError = nil, "" // that day has not come after all
	}
	tr.NextRunAt = next
	return h.store.UpdateTrigger(ctx, tr)
}

// rescheduleCron does that for all tasks when the Hub starts.
func rescheduleCron(ctx context.Context, h *Hub) error {
	list, err := h.store.ListTriggers(ctx)
	if err != nil {
		return err
	}
	now := h.now()
	for _, tr := range list {
		if byClock(tr.Kind) && tr.NextRunAt.After(now) {
			if err := keepToClock(ctx, h, tr, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// FireTriggerByID runs a task now because the owner wants it. It does nothing
// while the last run goes on.
func (h *Hub) FireTriggerByID(ctx context.Context, id domain.TriggerID) (tr domain.Trigger, skipped bool, err error) {
	line := ownTrigger(h, id)
	line.Lock()
	defer line.Unlock()
	if tr, err = h.store.GetTrigger(ctx, id); err != nil {
		return tr, false, err
	}
	if tr.Kind == "condition" {
		return tr, false, say.Errorf("条件等待不能手动触发")
	}
	if tr.PausedByRestore && byClock(tr.Kind) {
		return tr, false, say.Errorf("「%s」是从备份恢复的，还停着。先点「恢复」", tr.Name)
	}
	if paused, why := h.IsBudgetPaused(ctx); paused {
		return tr, false, errBudgetPaused(why)
	}
	runs, err := h.store.TriggerRuns(ctx, id)
	if err == nil {
		_, err = beginRun(ctx, h, tr, runs, false)
	}
	if skipped = errors.Is(err, errStillRunning); skipped {
		err = nil
		if strings.TrimSpace(tr.CoalesceKey) != "" { // it goes off once more after that
			tr.CoalescedCount++
			saveTrigger(ctx, h, tr)
		}
	}
	if now, e := h.store.GetTrigger(ctx, id); e == nil {
		tr = now
	}
	return tr, skipped, err
}

func (h *Hub) drainReadyTriggers(ctx context.Context) {
	if paused, _ := h.IsBudgetPaused(ctx); paused {
		return
	}
	key, id, err := h.store.TakeReadyTrigger(ctx)
	if err != nil || key == "" {
		return
	}
	line := ownTrigger(h, id)
	line.Lock()
	defer line.Unlock()
	tr, err := h.store.GetTrigger(ctx, id)
	if err != nil || !tr.Enabled || tr.PausedByRestore || strings.TrimSpace(tr.CoalesceKey) != key {
		_ = h.store.ReleaseUnsentTrigger(ctx, key)
		return
	}
	_, _ = beginRun(ctx, h, tr, nil, true)
}

// firstSentence leaves out what to do next where Alex does that itself.
func firstSentence(s string) string {
	s, _, _ = strings.Cut(s, "。")
	s, _, _ = strings.Cut(s, ". ")
	return strings.TrimSuffix(s, ".")
}
