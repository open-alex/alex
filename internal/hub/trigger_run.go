package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	triggerPatience = 24 * time.Hour // how long a time that passed is made up for
	triggerFailures = 3              // in a row, and a task is not tried again
	defaultTaskTier = "fast"
)

// errStillRunning is for a task whose last run goes on.
var errStillRunning = errors.New("the last run has not ended")

// waitError is what a task waits for although it is time. It begins once that is over.
type waitError struct{ why string }

func (e waitError) Error() string { return e.why }

// ownTrigger keeps a task to its caller, who has to read it again: a run and the
// page would otherwise save their own picture of it over each other's.
func ownTrigger(h *Hub, id domain.TriggerID) *sync.Mutex { return inLine(h, id) }

// ownKey keeps a key to its caller. Whoever needs a task as well takes that first.
func ownKey(h *Hub, key string) *sync.Mutex { return inLine(h, "key "+key) }

func inLine(h *Hub, what any) *sync.Mutex {
	line, _ := h.lines.LoadOrStore(what, &sync.Mutex{})
	return line.(*sync.Mutex)
}

// TickTriggers does what is due to each scheduled task and says how many began.
func (h *Hub) TickTriggers(ctx context.Context) int {
	list, err := h.store.ListSchedules(ctx)
	if err != nil {
		return 0
	}
	began := 0
	for _, tr := range list {
		if (goesByClock(tr) || gaveUpTooSoon(tr, h.now()) || ranLately(tr, h.now()) || tr.State.Left != domain.TriggerTraces{}) && tendTrigger(ctx, h, tr.ID) {
			began++
		}
	}
	reportBack(ctx, h, list)
	return began
}

func goesByClock(tr domain.Trigger) bool {
	return tr.Enabled && !tr.PausedByRestore && byClock(tr.Kind) && !tr.NextRunAt.IsZero()
}

// gaveUpTooSoon tells a reminder that was let go while the clock was far ahead.
func gaveUpTooSoon(tr domain.Trigger, now time.Time) bool {
	f := tr.State.Fault
	return tr.Kind == "once" && !tr.Enabled && f != nil && f.Kind == "missed" && f.First.Equal(tr.NextRunAt) && tr.NextRunAt.After(now)
}

// ranLately tells a task whose last run may still wait to begin, or have to be tried
// again, although the task itself is off by now. What waits for a condition begins no
// run of its own: it goes on in the work it belongs to.
func ranLately(tr domain.Trigger, now time.Time) bool {
	return tr.Kind != "condition" && tr.LastRunAt != nil && now.Sub(*tr.LastRunAt) < missedShown
}

// tendTrigger begins a run if it is time. A time that has come stays due until a
// run is on record for it, or for a day at most.
func tendTrigger(ctx context.Context, h *Hub, id domain.TriggerID) (began bool) {
	line := ownTrigger(h, id)
	if !line.TryLock() {
		return false // someone is changing it or runs it right now
	}
	defer line.Unlock()
	if paused, err := triggersPaused(ctx, h); err != nil || paused {
		return false
	}
	now := h.now()
	tr, err := h.store.GetTrigger(ctx, id)
	if err == nil && gaveUpTooSoon(tr, now) {
		tr.Enabled, tr.State.Fault, tr.LastError = true, nil, ""
		saveTrigger(ctx, h, tr)
	}
	if err != nil || putAway(ctx, h, &tr) != nil || !goesByClock(tr) && !ranLately(tr, now) {
		return false
	}
	past, err := h.store.TriggerPast(ctx, id)
	if err != nil {
		return false
	}
	w, err := waitsToBegin(ctx, h, tr, past)
	if err != nil {
		return false
	}
	due := goesByClock(tr) && !tr.NextRunAt.After(now)
	if w != nil && (now.Sub(w.At) > triggerPatience || due && w.trial && (!w.queued || w.Status == "offline")) {
		if tr, past, err = stopWaiting(ctx, h, tr, w, now); err != nil {
			return false
		}
	} else if w != nil && w.queued && w.Status == "offline" && canBegin(ctx, h, taskSays(tr, &store.Firing{Trigger: tr.ID})) {
		_ = beginAnew(ctx, h, tr, w.Thread)
		return false
	}
	was := tr
	if tr, err = triedAgain(ctx, h, tr, past.Runs); err != nil {
		return false
	}
	if tr.Enabled != was.Enabled || tr.State.Retry != was.State.Retry {
		saveTrigger(ctx, h, tr)
	}
	if w != nil && !w.trial || goesByClock(tr) && !tr.NextRunAt.After(now) {
		if goal, err := closedGoalOf(ctx, h, tr, past.Runs); err != nil {
			return false
		} else if goal != "" {
			endWithGoal(ctx, h, tr, goal, now)
			return false
		}
	}
	if !goesByClock(tr) || isTriedAgain(tr) && now.Sub(tr.NextRunAt) <= triggerPatience && now.Sub(*tr.LastRunAt) < limitPause(tr) {
		return false
	}
	if n, why := failedInARow(tr, past.Runs); n >= triggerFailures && tr.Kind != "once" {
		tr.Enabled, tr.LastError = false, say.T("连着 %d 次没做成，已停用。最后一次：%s", n, why)
		ran := tr.State.Fault == nil || tr.State.Fault.Kind != "refused"
		tr.State.Fault = &domain.TriggerFault{Kind: "stopped", Why: why, First: now, At: now, Times: n, Ran: ran}
		saveTrigger(ctx, h, tr)
		return false
	}
	if last := tr.LastRunAt; tr.Kind != "once" && last != nil && !last.After(now) && !tr.NextRunAt.After(*last) {
		// The clock was far behind meanwhile. The task ran for this time before that.
		if next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, *last); err == nil {
			tr.NextRunAt = next
			saveTrigger(ctx, h, tr)
		}
	}
	if tr.NextRunAt.After(now) {
		_ = keepToClock(ctx, h, tr, now)
		return false
	}
	if tr.Action == domain.Remind {
		return remindOwner(ctx, h, tr, now, false) == nil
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
		began, err = beginRun(ctx, h, &tr, past)
	}
	var wait waitError
	switch {
	case began || errors.Is(err, context.Canceled) || errors.Is(err, store.ErrNotDue):
	case errors.Is(err, errStillRunning):
		heldUp(ctx, h, tr, past, now)
	case errors.As(err, &wait):
		waitTrigger(ctx, h, tr, wait.why)
	case say.Ours(err) && !errors.Is(err, ErrNoCapable):
		if goal, _ := closedGoalOf(ctx, h, tr, past.Runs); goal != "" { // just now
			endWithGoal(ctx, h, tr, goal, now)
		} else {
			refuseTrigger(ctx, h, tr, whyNot(tr, err), now)
		}
	default: // a device that is away or slow, or trouble of our own: it may well work in a while
		waitTrigger(ctx, h, tr, whyNot(tr, err))
	}
	return began
}

// stopWaiting gives up a run that has waited to begin for a day, or until the task is due
// if the owner just tried it out: that one may well find another device.
func stopWaiting(ctx context.Context, h *Hub, tr domain.Trigger, w *waitingRun, now time.Time) (domain.Trigger, store.TriggerPast, error) {
	late := now.Sub(w.At) > triggerPatience
	why := say.T("到点了，由按时的这一次来做")
	if late {
		why = say.T("%s，等了一天", w.why)
	}
	n, err := callOff(ctx, h, tr.ID, why)
	if err == nil && n > 0 && late { // or it has just begun after all
		next := tr.NextRunAt
		tr.NextRunAt = w.At
		tr = didNotRun(tr, "missed", w.why, now)
		tr.NextRunAt = next
		saveTrigger(ctx, h, tr)
	}
	past, e := h.store.TriggerPast(ctx, tr.ID)
	return tr, past, cmp.Or(err, e)
}

// beginRun sends what a task says. The run is on record together with the turn
// it begins, so began holds even if something goes wrong after that. A task that
// is due is no longer, whoever sets it off. The caller owns the task, and nobody else
// gets into the conversation from before it is looked at until the run is there.
func beginRun(ctx context.Context, h *Hub, tr *domain.Trigger, past store.TriggerPast) (began bool, err error) {
	runs := past.Runs
	if err = cmp.Or(putAway(ctx, h, tr), canRun(ctx, h, *tr)); err != nil {
		return false, err
	}
	if goal, err := closedGoalOf(ctx, h, *tr, runs); err != nil {
		return false, err
	} else if goal != "" {
		return false, say.Errorf("「%s」已经结束，它的定时任务不再执行。重新打开这件事项，或者停用任务", goal)
	}
	now := h.now()
	key := strings.TrimSpace(tr.CoalesceKey)
	due := goesByClock(*tr) && !tr.NextRunAt.After(now)
	if err = lastRunOver(ctx, h, *tr, past, !due); err != nil {
		return false, err
	}
	if due && isTriedAgain(*tr) {
		held, release := hold(ctx, h, runs[0].Thread)
		defer release()
		ctx = held
		if *tr, err = triedAgain(ctx, h, *tr, runs); err != nil {
			return false, err
		}
		if !tr.Enabled { // the owner's words were on their way
			saveTrigger(ctx, h, *tr)
			return false, store.ErrNotDue
		}
	}
	ctx, traces, release, err := occupy(ctx, h, *tr, runs)
	if err != nil {
		return false, err
	}
	defer release()
	f := store.Firing{Trigger: tr.ID, Key: key, Traces: traces, At: now, Trial: true}
	if due {
		f.Trial, f.Due, f.Last, f.Late = false, tr.NextRunAt, tr.Kind == "once", lateWords(*tr, now)
		if !f.Last {
			if f.Next, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, now); err != nil {
				return false, err
			}
		}
	}
	if key != "" {
		line := ownKey(h, key)
		line.Lock()
		defer line.Unlock()
		first, err := h.store.ReserveTrigger(ctx, key, tr.ID, f.Trial) // a time that has come waits by itself
		if err != nil {
			return false, err
		}
		if !first {
			h.bus.Publish("trigger.coalesced", map[string]any{"trigger_id": tr.ID, "coalesce_key": key})
			return false, errStillRunning
		}
		defer func() {
			if err != nil || !began {
				_ = h.store.ReleaseUnsentTrigger(context.WithoutCancel(ctx), key)
			}
		}()
	}
	req := withNotes(ctx, h, *tr, taskSays(*tr, &f))
	req.message, req.title = traces.Message, fmt.Sprintf("%s · %s", tr.Name, now.Local().Format("01-02 15:04")) // see store.Topics
	if tr.State.Left = traces; !traces.New {
		req.ThreadID = traces.Thread
	}
	if err = h.store.UpdateTrigger(ctx, *tr); err != nil {
		return false, err
	}
	req.PermissionMode = turnTier(ctx, h, req, now)
	_, err = start(ctx, h, req)
	if !f.Saved {
		_ = putAway(ctx, h, tr) // or later
		return false, err
	}
	tr.State.Left = domain.TriggerTraces{}
	_ = h.store.LeaveLine(context.WithoutCancel(ctx), tr.ID) // this is the run it stood in line for
	h.bus.Publish("trigger.fired", map[string]any{"trigger_id": tr.ID, "thread_id": traces.Thread})
	return true, err
}

// taskSays is what a task says when it runs, the way it is now.
func taskSays(tr domain.Trigger, run *store.Firing) SendRequest {
	return SendRequest{
		by:             speaker{Name: itself, Proved: !tr.State.Unproved},
		firing:         run,
		Channel:        "trigger",
		ExternalChatID: "trigger:" + string(tr.ID),
		MissionID:      tr.MissionID,
		NodeName:       tr.TargetNode,
		ProjectID:      tr.ProjectID,
		FiledIn:        tr.ProjectID,
		Tier:           cmp.Or(tr.Tier, defaultTaskTier),
		Prompt:         cmp.Or(strings.TrimSpace(tr.Prompt), tr.Name),
	}
}

// withNotes adds to the words of a run what its model cannot know.
func withNotes(ctx context.Context, h *Hub, tr domain.Trigger, req SendRequest) SendRequest {
	runs, _ := h.store.TriggerRuns(ctx, tr.ID)
	req.modelPrompt = req.Prompt + aloneNotes(ctx, h, tr, runs)
	return req
}

// occupy picks the conversation a run goes on in, or names a new one, and keeps
// everybody else out of it until release.
func occupy(ctx context.Context, h *Hub, tr domain.Trigger, runs []store.TriggerRun) (context.Context, domain.TriggerTraces, func(), error) {
	at := domain.TriggerTraces{Session: domain.SessionID(domain.NewID("ses")), Message: domain.MessageID(domain.NewID("msg"))}
	for {
		into, err := runsIn(ctx, h, tr, runs)
		if err != nil {
			return ctx, at, nil, err
		}
		if at.New = into == ""; at.New {
			into = domain.ThreadID(domain.NewID("thr"))
		}
		if at.Thread = into; ctx.Value(holding{}) == into {
			return ctx, at, func() {}, nil
		}
		held, release := hold(ctx, h, into)
		if at.New {
			return held, at, release, nil
		}
		if still, err := runsIn(held, h, tr, runs); err == nil && still == into {
			return held, at, release, nil
		}
		release() // somebody was faster
	}
}

// lastRunOver makes a task wait for its own last run, whatever key it has been given
// since. A press of the button gets in line behind that if the run has a key.
func lastRunOver(ctx context.Context, h *Hub, tr domain.Trigger, past store.TriggerPast, pressed bool) (err error) {
	busy := len(past.Kept) > 0
	for _, r := range past.Runs {
		if busy = busy || r.Live; err == nil && r.Live && r.Key != "" && pressed {
			err = h.store.GetInLine(ctx, r.Key, tr.ID)
		}
	}
	if err != nil || !busy {
		return err
	}
	h.bus.Publish("trigger.coalesced", map[string]any{"trigger_id": tr.ID})
	return errStillRunning
}

// runsIn is the conversation a task runs in, or none for a new one.
func runsIn(ctx context.Context, h *Hub, tr domain.Trigger, runs []store.TriggerRun) (tid domain.ThreadID, err error) {
	if len(runs) > 0 && atLimit(runs[0]) && runs[0].Row > tr.State.Anew {
		// One that stopped at a limit is not begun over and over beside itself.
		more, err := h.store.SaidSince(ctx, runs[0])
		goal, e := closedGoalIn(ctx, h, runs[0].Thread)
		if err = cmp.Or(err, e); err != nil {
			return "", err
		}
		if !more && goal == "" {
			if !h.AtRest(ctx, runs[0].Thread) {
				return "", errStillRunning
			}
			return runs[0].Thread, nil
		}
	}
	if tr.Mode != "enqueue" {
		return "", nil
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
// failed last. A limit, a run the owner stopped or began by hand and one that a
// device lost say nothing about the task.
func failedInARow(tr domain.Trigger, runs []store.TriggerRun) (n int, why string) {
	if f := tr.State.Fault; f != nil && f.Kind == "refused" {
		n, why = f.Times, f.Why
	}
	for _, r := range runs {
		if r.Row <= tr.State.Counted || r.Status == "done" {
			break
		}
		if r.Status == "failed" && !r.Trial && !atLimit(r) {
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

// heldUp is for a task that is due while its last run goes on. That time keeps its
// turn until then, or the latest one if there were several. An interval counts
// from the last run, so it only begins to count anew, but not from one that the owner
// tried out. After a few times in a row and an hour that run may well hang, and the owner
// has to hear of it.
func heldUp(ctx context.Context, h *Hub, tr domain.Trigger, past store.TriggerPast, now time.Time) {
	due, waits := tr.NextRunAt, tr.State.Waits
	why, held := say.T("上一轮还没跑完"), time.Duration(0)
	if w, err := waitsToBegin(ctx, h, tr, past); err != nil {
		return
	} else if w != nil {
		why = say.T("上一轮还没开始，%s", w.why)
	}
	if tr.LastRunAt != nil {
		held = now.Sub(*tr.LastRunAt)
	}
	if other, _, err := inTheWay(ctx, h, tr, past.Runs); err != nil {
		return
	} else if other.ID != tr.ID {
		if tr.State.Held.IsZero() || tr.State.Held.After(now) {
			tr.State.Held = now
		}
		why, held = say.T("和它不能同时跑的「%s」还没跑完", other.Name), now.Sub(tr.State.Held)
	}
	skip := func(next time.Time) {
		tr.CoalescedCount++
		tr.State.Skipped++
		if held >= triggerPatience || held >= time.Hour && tr.State.Skipped >= triggerFailures {
			tr = didNotRun(tr, "missed", why, now)
		}
		tr.NextRunAt = next
	}
	if keepsItsTurn(h, tr, past.Runs) {
		for tr.Kind != "once" {
			next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, tr.NextRunAt)
			if err != nil || next.After(now) {
				break
			}
			skip(next)
		}
		tr.State.Waits = why
	} else if next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, now); err == nil {
		skip(next)
	}
	if !tr.NextRunAt.Equal(due) || tr.State.Waits != waits {
		saveTrigger(ctx, h, tr)
	}
}

// inTheWay is the run a task has to let end first and whose that is: its own, or
// one of another task with the same key.
func inTheWay(ctx context.Context, h *Hub, tr domain.Trigger, runs []store.TriggerRun) (domain.Trigger, domain.ThreadID, error) {
	for _, r := range runs {
		if r.Live {
			return tr, r.Thread, nil
		}
	}
	key := strings.TrimSpace(tr.CoalesceKey)
	id, err := h.store.KeyHolder(ctx, key)
	if err != nil || key == "" || id == "" || id == tr.ID {
		return tr, "", err
	}
	other, err := h.store.GetTrigger(ctx, id)
	if errors.Is(err, sql.ErrNoRows) { // what it began goes on
		other, err = domain.Trigger{ID: id, Name: say.T("已删掉的任务")}, nil
	}
	if err != nil {
		return other, "", err
	}
	if runs, err = h.store.TriggerRuns(ctx, id); err == nil && len(runs) > 0 && runs[0].Live {
		return other, runs[0].Thread, nil
	}
	return other, "", err
}

// keepsItsTurn tells the tasks that go off late rather than not at all: those with a time
// of their own, and any whose last run is one the owner tried out or went away with its
// device.
func keepsItsTurn(h *Hub, tr domain.Trigger, runs []store.TriggerRun) bool {
	return tr.Kind == "once" || strings.TrimSpace(tr.CoalesceKey) != "" || followsClock(tr.Kind, tr.ScheduleExpr) ||
		slices.ContainsFunc(runs, func(r store.TriggerRun) bool { return r.Live && (r.Trial || !r.Queued && !h.nodes.IsOnline(r.Node)) })
}

// isDueAgain tells whether the task that began a turn is due once more while a device is
// there that can do it, in the directory of the same conversation if it goes on in that.
func isDueAgain(ctx context.Context, h *Hub, it store.MissionMailboxItem) bool {
	if it.Firing == nil {
		return false
	}
	tr, err := h.store.GetTrigger(ctx, it.Firing.Trigger)
	req := taskSays(tr, it.Firing)
	if tr.Mode == "enqueue" {
		req.ThreadID = it.ThreadID
	}
	return err == nil && goesByClock(tr) && !tr.NextRunAt.After(h.now()) && canBegin(ctx, h, req)
}

// endLeft takes the end of a run that was no longer waited for, which may come after its
// device was back without it.
func endLeft(ctx context.Context, h *Hub, ev protocol.NodeEventParams, id string) error {
	it, err := h.store.LeftTurn(ctx, ev.SessionID)
	switch {
	case errors.Is(err, sql.ErrNoRows) || err == nil && it.ID != id:
		return nil
	case err != nil:
		return err
	case ev.EventType == protocol.EventSessionCompleted:
		_, err = h.store.MoveTurn(ctx, it.SessionID, domain.SessionCompleted, domain.SlotReleased, "completed", domain.SessionOutcomeUnknown, domain.SessionInterrupted)
		return err
	}
	return closeLeft(ctx, h, it)
}

// closeLeft says in the conversation of such a run which device does it by now. Nothing else
// is changed but what was still open there.
func closeLeft(ctx context.Context, h *Hub, it store.MissionMailboxItem) error {
	th, err := h.store.GetThread(ctx, it.ThreadID)
	runs, e := h.store.TriggerRuns(ctx, it.Firing.Trigger)
	if err = cmp.Or(err, e); err != nil {
		return err
	}
	how := say.T("已停止。")
	if i := slices.IndexFunc(runs, func(r store.TriggerRun) bool { return r.Message == it.Firing.Message }); i > 0 && runs[i-1].Node != it.NodeID {
		how = say.T("已由 %s 接手，停下了。", nameOfDevice(ctx, h, runs[i-1].Node))
	}
	_, _ = h.store.MoveTurn(ctx, it.SessionID, domain.SessionInterrupted, domain.SlotReleased, "interrupted", domain.SessionOutcomeUnknown, domain.SessionWaitingApproval)
	retireApprovals(ctx, h, it.SessionID, domain.SessionInterrupted)
	_, _ = h.store.FinalizeRunningToolRuns(ctx, it.SessionID, "interrupted", h.now())
	// Its number keeps it from being said twice.
	_, _ = h.store.AppendMessage(ctx, domain.Message{ID: domain.MessageID("msg_left_" + it.ID), ChatID: th.ChatID, ThreadID: th.ID, SessionID: it.SessionID,
		SenderType: "system", SenderID: "hub", Direction: "internal", Content: say.T("之前在 %s 上的那一轮%s", nameOfDevice(ctx, h, it.NodeID), how)})
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	return nil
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
	tr.State.Fault, tr.State.Waits, tr.State.Retry.Over = &fault, "", tr.State.Retry.Run != ""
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
	list, err := h.store.ListSchedules(ctx)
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
	ctx = context.WithoutCancel(ctx) // he may close the page right after that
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
	if paused, err := triggersPaused(ctx, h); err != nil {
		return tr, false, err
	} else if paused {
		return tr, false, say.Errorf("定时任务全部暂停着。先在自动化页点「全部恢复」")
	}
	if tr.Action == domain.Remind {
		tr, err = remindNow(ctx, h, tr)
		return tr, false, err
	}
	if paused, why := h.IsBudgetPaused(ctx); paused {
		return tr, false, errBudgetPaused(why)
	}
	past, err := h.store.TriggerPast(ctx, id)
	if err == nil {
		tr, err = triedAgain(ctx, h, tr, past.Runs)
	}
	if err == nil {
		_, err = beginRun(ctx, h, &tr, past)
	}
	if skipped = errors.Is(err, errStillRunning); skipped {
		err = nil
	}
	if now, e := h.store.GetTrigger(ctx, id); e == nil {
		tr = now
	}
	return tr, skipped, err
}

// runsAgain tells whether a task goes off by itself once what is in its way is over.
func runsAgain(ctx context.Context, h *Hub, tr domain.Trigger) bool {
	in, err := h.store.InLine(ctx, "", tr.ID)
	runs, e := h.store.TriggerRuns(ctx, tr.ID)
	return err == nil && in || e == nil && goesByClock(tr) && !tr.NextRunAt.After(h.now()) && keepsItsTurn(h, tr, runs)
}

// drainReadyTriggers is for a button that was pressed during a run.
func (h *Hub) drainReadyTriggers(ctx context.Context) {
	if paused, _ := h.IsBudgetPaused(ctx); paused {
		return
	}
	if paused, err := triggersPaused(ctx, h); err != nil || paused {
		return
	}
	places, _ := h.store.TriggersInLine(ctx)
	for _, p := range places {
		takeTurn(ctx, h, p)
	}
}

func takeTurn(ctx context.Context, h *Hub, p store.TriggerPlace) {
	line := ownTrigger(h, p.Trigger)
	line.Lock()
	defer line.Unlock()
	tr, err := h.store.GetTrigger(ctx, p.Trigger)
	wanted, e := h.store.InLine(ctx, p.Key, p.Trigger) // or the owner has just turned it off
	if err != nil || e != nil || !wanted || tr.PausedByRestore {
		_ = h.store.LeaveLine(ctx, p.Trigger)
		return
	}
	past, err := h.store.TriggerPast(ctx, p.Trigger)
	if err == nil {
		tr, err = triedAgain(ctx, h, tr, past.Runs)
	}
	if err == nil {
		_, err = beginRun(ctx, h, &tr, past)
	}
	var wait waitError
	switch {
	case err == nil || errors.Is(err, context.Canceled):
	case errors.Is(err, errStillRunning) || errors.As(err, &wait):
		_ = h.store.LetPass(ctx, p.Key, p.Trigger)
	default:
		_ = h.store.LeaveLine(ctx, p.Trigger)
		if !goesByClock(tr) || tr.NextRunAt.After(h.now()) { // or it is tried again for that
			tr.LastError = say.T("排在后面的那次没跑成：%s", whyNot(tr, err))
			saveTrigger(ctx, h, tr)
		}
	}
}

// whyNot is why a run did not begin, without what to do next: Alex does that itself.
func whyNot(tr domain.Trigger, err error) string {
	why, known := plainly(err)
	if !known && !strings.Contains(tr.State.Waits+tr.LastError, why) { // it is tried every few seconds
		fmt.Fprintf(os.Stderr, "alex triggers: %s did not begin: %v\n", tr.ID, err)
	}
	why, _, _ = strings.Cut(why, "。")
	why, _, _ = strings.Cut(why, ". ")
	return strings.TrimSuffix(why, ".")
}

// plainly keeps the words of a program from the owner.
func plainly(err error) (string, bool) {
	why, known := knownReason(err)
	if !known {
		why = say.T("Alex 内部出错了")
	}
	return why, known
}
