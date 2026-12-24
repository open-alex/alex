package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// triedAgain settles whether the run of a reminder that met a limit everywhere is tried
// again, and the reminder is on just for that. It belongs to this one run. As soon as
// anything else is said in its conversation, by whomever and however that goes, or the
// owner turns the reminder off, it is over for good. The caller owns the task and
// saves what comes back.
func triedAgain(ctx context.Context, h *Hub, tr domain.Trigger, runs []store.TriggerRun) (domain.Trigger, error) {
	retry, promised := tr.State.Retry, isTriedAgain(tr)
	if tr.Kind != "once" || !promised && (len(runs) == 0 || tr.Enabled || tr.PausedByRestore || tr.State.Fault != nil ||
		runs[0].Trial || !atLimit(runs[0]) || runs[0].Row <= tr.State.Counted || runs[0].Message == retry.Run) {
		return tr, nil
	}
	again := len(runs) > 0 && atLimit(runs[0])
	if again && !promised {
		retry.Run = runs[0].Message
	}
	if again = again && runs[0].Message == retry.Run; again {
		more, err := h.store.SaidSince(ctx, runs[0])
		if err != nil || !more && !h.AtRest(ctx, runs[0].Thread) {
			return tr, err // it has only just ended, and another executor may take it over
		}
		again = !more
	}
	retry.Over = !again
	tr.State.Retry, tr.Enabled = retry, again
	if !again {
		tr.State.Waits = ""
	} else if !promised {
		tr.State.Waits, _, _ = stopWords(runs[0].Status, runs[0].Failure)
	}
	return tr, nil
}

// isTriedAgain tells a reminder that is on for that alone.
func isTriedAgain(tr domain.Trigger) bool {
	return tr.Enabled && tr.State.Retry.Run != "" && !tr.State.Retry.Over
}

// limitPause is how long a limit is left alone: half as long as it has been at it.
func limitPause(tr domain.Trigger) time.Duration {
	return min(max(tr.LastRunAt.Sub(tr.NextRunAt)/2, time.Minute), 30*time.Minute)
}

// waitingRun is a run that has not begun although it is on record, as the page shows it.
type waitingRun struct {
	taskPast
	run    domain.MessageID
	why    string
	trial  bool
	queued bool // its turn is on record, or else only its words are
	bare   bool // no other turn came after its own
}

// waitsToBegin finds the run of a task that waits for its device: its words are kept
// because the device could not take them, or its turn is in line there.
func waitsToBegin(ctx context.Context, h *Hub, tr domain.Trigger, past store.TriggerPast) (*waitingRun, error) {
	w, runs, kept := &waitingRun{}, past.Runs, past.Kept
	switch {
	case len(kept) > 0:
		w.Thread, w.run, w.trial = kept[0].ThreadID, kept[0].Message, unpack(kept[0]).firing.Trial
		w.Status, w.why, w.Words = whatFor(ctx, h, kept[0])
		var err error
		if w.bare, err = isBare(ctx, h, kept[0]); err != nil {
			return nil, err
		}
	case len(runs) > 0 && runs[0].Queued:
		th, err := h.store.GetThread(ctx, runs[0].Thread)
		if err != nil {
			return nil, err
		}
		w.Thread, w.run, w.trial, w.queued = th.ID, runs[0].Message, runs[0].Trial, true
		w.Status, w.Words = whereAt(ctx, h, th)
		if w.why = w.Words; w.Status == "offline" {
			sess, err := h.store.GetLatestSessionByThread(ctx, th.ID)
			if err != nil {
				return nil, err
			}
			w.why = cmp.Or(offline(ctx, h, sess.NodeID), w.why)
		}
	default:
		return nil, nil
	}
	if tr.LastRunAt != nil {
		w.At = tr.LastRunAt.Local()
	}
	return w, nil
}

// whatFor says what the words of a task wait for that are kept.
func whatFor(ctx context.Context, h *Hub, f store.Followup) (status, why, words string) {
	req := unpack(f)
	if away := awaits(ctx, h, f); away != "" {
		return "offline", away, say.T("%s，回来后再开始", away)
	}
	paused, budget := h.IsBudgetPaused(ctx)
	other, busy, _ := inTheWay(ctx, h, domain.Trigger{ID: req.firing.Trigger, CoalesceKey: req.firing.Key}, nil)
	switch {
	case !h.AtRest(ctx, f.ThreadID):
		why = say.T("它接着用的那条对话还没停下来")
	case paused:
		why = budget
	case busy != "":
		why = say.T("和它不能同时跑的「%s」还没跑完", other.Name)
	case f.Why != "": // the last try
		why = f.Why
	default:
		last, _ := h.store.GetLatestSessionByThread(ctx, f.ThreadID)
		why = say.T("设备 %s 正忙", nameOfDevice(ctx, h, last.NodeID))
	}
	return "queued", why, say.T("%s，之后自动开始", why)
}

// itsTurn tells whether what a task has said may go out now, and keeps its key for it
// until release. It gave the key back while it waited.
func itsTurn(ctx context.Context, h *Hub, f store.Followup) (release func(), ok bool) {
	run := unpack(f).firing
	if run == nil {
		return func() {}, true
	}
	if goal, err := closedGoalIn(ctx, h, f.ThreadID); err != nil || goal != "" {
		if err == nil && run.Trial { // the others end together with their task, see endWithGoal
			_, _ = dropKept(ctx, h, f, say.T("「%s」已经结束", goal))
		}
		return nil, false
	}
	if paused, _ := h.IsBudgetPaused(ctx); paused {
		return nil, false
	}
	if run.Key == "" {
		return func() {}, true
	}
	line := ownKey(h, run.Key)
	line.Lock()
	if first, err := h.store.ReserveTrigger(ctx, run.Key, run.Trigger, false); err != nil || !first {
		line.Unlock()
		return nil, false
	}
	return func() {
		_ = h.store.ReleaseUnsentTrigger(context.WithoutCancel(ctx), run.Key) // unless its turn has it now
		line.Unlock()
	}, true
}

// keptRun is the run a turn was to begin as words that wait. Its task tells what it says and
// who may do it, as reworded has it, but it gets no more rights than it had.
func keptRun(ctx context.Context, h *Hub, it store.MissionMailboxItem) (f store.Followup, err error) {
	tr, err := h.store.GetTrigger(ctx, it.Firing.Trigger)
	sess, e := h.store.GetSession(ctx, it.SessionID)
	th, e2 := h.store.GetThread(ctx, it.ThreadID)
	if err = cmp.Or(err, e, e2); err != nil {
		return f, err
	}
	if it.InputID != it.Firing.Message {
		return f, errFollowupGone // another executor was to go on with it
	}
	h.mu.Lock()
	asked := h.turnPrompt[it.SessionID].asked
	h.mu.Unlock()
	if asked.IsZero() {
		asked = it.EnqueuedAt
	}
	req := taskSays(tr, it.Firing)
	req.ThreadID, req.MissionID, req.PermissionMode = it.ThreadID, th.MissionID, sess.PermissionMode
	return store.Followup{ID: domain.NewID("flw"), ThreadID: it.ThreadID, Text: req.Prompt, Status: store.FollowupHeld, At: asked, Message: it.InputID, Request: pack(req)}, nil
}

// reworded has the words of a run that waits say what its task says now.
func reworded(tr domain.Trigger, f store.Followup) store.Followup {
	was := unpack(f)
	req := taskSays(tr, was.firing)
	req.ThreadID, req.MissionID, req.PermissionMode = f.ThreadID, was.MissionID, was.PermissionMode
	if req.ProjectID == "" && was.ProjectID != "" {
		req.CWD = "." // not where that was
	}
	f.Text, f.Request = req.Prompt, pack(req)
	return f
}

// askAnew is for a task that says something else now, or wants it done elsewhere.
func askAnew(ctx context.Context, h *Hub, tr domain.Trigger) error {
	past, err := h.store.TriggerPast(ctx, tr.ID)
	if err != nil {
		return err
	}
	w, err := waitsToBegin(ctx, h, tr, past)
	if err != nil || w == nil {
		return err
	}
	return beginAnew(ctx, h, tr, w.Thread)
}

// beginAnew has the run of a task that has not begun in a conversation say what the task
// says now, and lets it begin wherever that is possible now. A run whose turn is on its way
// already stays as it is. The caller owns the task.
func beginAnew(ctx context.Context, h *Hub, tr domain.Trigger, tid domain.ThreadID) error {
	ctx, release := hold(ctx, h, tid)
	defer release()
	defer sendHeld(ctx, h, tid)
	turns, err := h.store.LiveTurns(ctx, tid)
	if err != nil {
		return err
	}
	for _, d := range turns {
		if d.State == "queued" && d.Item.Firing != nil && d.Item.Firing.Trigger == tr.ID {
			if err := keepInstead(ctx, h, d.Item); err != nil {
				return err
			}
		}
	}
	kept, err := h.store.KeptRuns(ctx, tr.ID)
	for _, f := range kept {
		if err == nil && f.ThreadID == tid {
			_, err = h.store.MoveFollowup(ctx, reworded(tr, f), store.FollowupHeld)
		}
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	return err
}

// keepInstead takes the turn of a run out of the line at its device and keeps its words. The
// device was never asked, so nothing of it can run there. The caller holds the conversation.
func keepInstead(ctx context.Context, h *Hub, it store.MissionMailboxItem) error {
	words, err := h.store.FollowupsOf(ctx, it.ID)
	if err == nil && len(words) == 0 {
		var f store.Followup
		f, err = keptRun(ctx, h, it)
		words = append(words, f)
	}
	if err != nil {
		return err
	}
	turn, queued := h.slots.Withdraw(it.NodeID, it.ID)
	h.mu.Lock()
	_, waits := h.recoveries[it.ID] // since Alex began anew, until its device is back
	h.mu.Unlock()
	if !queued && !waits {
		return nil
	}
	f := words[0]
	f.Status, f.Turn, f.Why = store.FollowupHeld, "", ""
	ok, err := h.store.KeepInstead(ctx, it.ID, f)
	if err != nil && queued {
		if now, _ := h.slots.TryAcquire(turn); now {
			h.dispatchPromoted(ctx, turn)
		}
	}
	if err != nil || !ok {
		return err
	}
	h.releaseWorkdir(it.SessionID)
	h.mu.Lock()
	delete(h.recoveries, it.ID)
	delete(h.turnPrompt, it.SessionID)
	h.mu.Unlock()
	letSessionGo(ctx, h, it.SessionID)
	skipBack(ctx, h, it.ThreadID)
	return nil
}

// canBegin tells whether a device that is there now could do what is asked, in a new
// conversation.
func canBegin(ctx context.Context, h *Hub, req SendRequest) bool {
	req.ThreadID = ""
	among, err := placeTurn(ctx, h, &req)
	if err == nil {
		_, _, _, err = h.resolveTierCandidate(ctx, req.Tier, string(nodeNamed(ctx, h, req.NodeName)), "", nil, domain.Session{}, among)
	}
	return err == nil
}

// leftDevice is why a run goes on in a new session: because of its device, or else what m
// says. alone tells that nothing else was said in its conversation, so that nothing is left
// behind either.
func leftDevice(ctx context.Context, h *Hub, m handoff) (why string, alone bool, err error) {
	alone, err = saysNothing(ctx, h, m.thread.ID, m.said)
	moved, away := m.from.NodeID != m.to.NodeID, offline(ctx, h, m.from.NodeID)
	switch {
	case moved && away != "":
		return say.T("%s，改在 %s 上做", away, nameOfDevice(ctx, h, m.to.NodeID)), alone, err
	case !alone:
		return m.why, false, err
	case moved:
		return say.T("改在 %s 上做", nameOfDevice(ctx, h, m.to.NodeID)), true, err
	}
	return "", true, err
}

// saysNothing tells whether nobody has said anything in a conversation, but for one message.
func saysNothing(ctx context.Context, h *Hub, tid domain.ThreadID, but domain.MessageID) (empty bool, err error) {
	err = h.store.Reader().QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM messages WHERE thread_id=? AND id<>? AND sender_type<>'system')`, tid, but).Scan(&empty)
	return empty, err
}

// letTrialGo has a run that the owner only tried out, and whose device went away with it,
// make room for the one that is due. The device ends it as soon as it is back.
func letTrialGo(ctx context.Context, h *Hub, r store.TriggerRun) error {
	ctx, release := hold(ctx, h, r.Thread)
	defer release()
	turns, err := h.store.LiveTurns(ctx, r.Thread)
	if err != nil {
		return err
	}
	for _, d := range turns {
		if d.Item.Firing == nil || d.Item.Firing.Message != r.Message || h.nodes.IsOnline(d.Item.NodeID) {
			continue
		}
		if _, err := stopTurn(ctx, h, d, "moved on"); err != nil {
			return err
		}
		if err := h.store.LetKeyGo(ctx, d.Item.SessionID); err != nil {
			return err
		}
		th, err := h.store.GetThread(ctx, r.Thread)
		if err != nil {
			return err
		}
		_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: d.Item.SessionID, SenderType: "system", SenderID: "hub", Direction: "internal",
			Content: say.T("%s。到点了，由按时的这一次来做，设备回来后这次试跑会停下。", offline(ctx, h, d.Item.NodeID))})
		h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	}
	return nil
}

// runGoesOn tells whether a run is at work. One that was told to stop while its device is
// away ends as soon as that is back, and nothing waits for it.
func runGoesOn(h *Hub, r store.TriggerRun) bool {
	return r.Live && (!r.Stopped || h.nodes.IsOnline(r.Node))
}

// callOff takes back the runs of a task that have not begun, and says why where they
// were to begin: one more that the button asked for during a run, a turn in line for its
// device and words that are kept until it can take them. One that is at work goes on.
func callOff(ctx context.Context, h *Hub, id domain.TriggerID, why string) (n int, err error) {
	if err = h.store.LeaveLine(ctx, id); err != nil {
		return 0, err
	}
	past, err := h.store.TriggerPast(ctx, id)
	if err != nil {
		return 0, err
	}
	var where []domain.ThreadID
	for _, r := range past.Runs {
		if r.Live {
			where = append(where, r.Thread)
		}
	}
	for _, f := range past.Kept {
		where = append(where, f.ThreadID)
	}
	slices.Sort(where)
	for _, tid := range slices.Compact(where) {
		back, err := takeBack(ctx, h, id, tid, why)
		if n += back; err != nil {
			return n, err
		}
	}
	return n, nil
}

func takeBack(ctx context.Context, h *Hub, id domain.TriggerID, tid domain.ThreadID, why string) (n int, err error) {
	ctx, release := hold(ctx, h, tid)
	defer release()
	defer sendHeld(ctx, h, tid) // what else waits there
	turns, err := h.store.LiveTurns(ctx, tid)
	if err != nil {
		return 0, err
	}
	for _, d := range turns {
		if d.State == "queued" && d.Item.Firing != nil && d.Item.Firing.Trigger == id {
			freeBehind(ctx, h, d.Item)
			if _, err := stopTurn(ctx, h, d, "task called off"); err != nil {
				return n, err
			}
			n++
		}
	}
	kept, err := h.store.KeptRuns(ctx, id)
	if err != nil {
		return n, err
	}
	for _, f := range kept {
		if f.ThreadID != tid {
			continue
		}
		ok, err := dropKept(ctx, h, f, why)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

func dropKept(ctx context.Context, h *Hub, f store.Followup, why string) (bool, error) {
	f.Status = store.FollowupDropped
	ok, err := h.store.MoveFollowup(ctx, f, store.FollowupHeld)
	if ok {
		neverBegan(ctx, h, f, why)
	}
	return ok, err
}

// neverBegan leaves word in a conversation that would be empty otherwise. How the
// conversation stands is only for the run to say if no other turn came after its own.
func neverBegan(ctx context.Context, h *Hub, f store.Followup, why string) {
	th, err := h.store.GetThread(ctx, f.ThreadID)
	last, e := h.store.GetLatestSessionByThread(ctx, f.ThreadID)
	bare, e2 := isBare(ctx, h, f)
	if cmp.Or(err, e, e2) != nil {
		return
	}
	word := domain.Message{ChatID: th.ChatID, ThreadID: f.ThreadID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: say.T("没有开始：%s。", why)}
	if bare {
		word.SessionID = last.ID
		_ = h.store.UpdateSessionStatusOnly(ctx, last.ID, domain.SessionInterrupted)
		_ = h.store.UpdateThreadState(ctx, last.ID, domain.SlotReleased, "interrupted")
	}
	_, _ = h.store.AppendMessage(ctx, word)
	h.bus.Publish("thread.updated", map[string]any{"thread_id": f.ThreadID})
}

// isBare tells whether no other turn came after the one a device did not take, so that
// how the conversation stands is about that one.
func isBare(ctx context.Context, h *Hub, f store.Followup) (bool, error) {
	last, _, err := h.store.LastTurn(ctx, f.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return last.Item.ID == f.Past, err
}

// offSince tells whether a task was turned off or deleted since a run left for its
// device, which then would not take it.
func offSince(ctx context.Context, h *Hub, run *store.Firing) bool {
	if run == nil {
		return false
	}
	tr, err := h.store.GetTrigger(ctx, run.Trigger)
	return errors.Is(err, sql.ErrNoRows) || err == nil && tr.State.Retry == domain.TriggerRetry{Run: run.Message, Over: true}
}

// putAway takes out what a run left behind that did not get as far as being on record.
// The disk may be full just then, so that is tried until it works. The caller owns the
// task and nobody holds the conversation, or the caller does.
func putAway(ctx context.Context, h *Hub, tr *domain.Trigger) error {
	left := tr.State.Left
	if left == (domain.TriggerTraces{}) {
		return nil
	}
	if ctx.Value(holding{}) != left.Thread {
		held, release := hold(ctx, h, left.Thread)
		defer release()
		ctx = held
	}
	if err := h.store.PutAway(context.WithoutCancel(ctx), tr.ID, left); err != nil {
		fmt.Fprintf(os.Stderr, "alex triggers: what %s left in %s is still there: %v\n", tr.ID, left.Thread, err)
		return err
	}
	tr.State.Left = domain.TriggerTraces{}
	return nil
}

// runsThatWait lists the runs that go on by themselves: those whose words are kept for
// their device, and those of a reminder that are tried again after a limit. There is
// nothing for the owner to do. bare are the conversations where nothing else came after
// such a run, so that how they stand says no more than that.
func runsThatWait(ctx context.Context, h *Hub) (out []ProgressItem, bare map[domain.ThreadID]bool, err error) {
	bare = map[domain.ThreadID]bool{}
	list, err := h.store.ListTriggers(ctx)
	for _, tr := range list {
		if !ranLately(tr, h.now()) {
			continue
		}
		past, err := h.store.TriggerPast(ctx, tr.ID)
		if err != nil {
			return nil, nil, err
		}
		w, err := waitsToBegin(ctx, h, tr, past)
		if err != nil {
			return nil, nil, err
		}
		if tr, err = triedAgain(ctx, h, tr, past.Runs); err != nil {
			return nil, nil, err
		}
		item := ProgressItem{Phase: "waiting", Unassigned: true}
		switch {
		case w != nil && !w.queued:
			item.Thread, item.Detail = w.Thread, w.Words
			bare[w.Thread] = w.bare
		case w == nil && isTriedAgain(tr):
			at := tr.LastRunAt.Add(limitPause(tr))
			item.Thread, item.NextCheck, item.Detail = past.Runs[0].Thread, &at, say.T("%s，恢复后自动再试", tr.State.Waits)
			bare[item.Thread] = true
		default:
			continue
		}
		th, err := h.store.GetThread(ctx, item.Thread)
		if err != nil {
			return nil, nil, err
		}
		item.Mission, item.Title, item.Since = th.MissionID, cleanThreadTitle(th.Title), th.UpdatedAt
		out = append(out, item)
	}
	return out, bare, err
}
