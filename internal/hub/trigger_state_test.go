package hub

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// broken keeps the database from doing something until it is mended, as a full disk does.
func broken(t *testing.T, h *Hub, what string) (mend func()) {
	t.Helper()
	name := domain.NewID("broken")
	exec := func(q string) {
		t.Helper()
		if _, err := h.store.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER ` + name + ` BEFORE ` + what + ` BEGIN SELECT RAISE(ABORT,'disk'); END`)
	return func() { t.Helper(); exec(`DROP TRIGGER ` + name) }
}

// whileThere has other look at a conversation while somebody else is there, who does f.
// Whatever it does there has to wait for that, and to go by how things are then.
func whileThere(t *testing.T, h *Hub, tid domain.ThreadID, other func(), f func(context.Context)) {
	t.Helper()
	ctx, release := hold(t.Context(), h, tid)
	done := make(chan struct{})
	go func() { other(); close(done) }()
	select {
	case <-done:
		t.Error("it does not wait for who is there")
	case <-time.After(300 * time.Millisecond):
	}
	f(ctx)
	release()
	<-done
}

// What waits leaves for the device just when the owner turns the task off or deletes it.
// The device turns it away once more. Now nobody wants it.
func TestRunThatLeavesAsItIsTakenBackIsNotKeptAgain(t *testing.T) {
	for how, method := range map[string]string{"turned off": "PATCH", "deleted": "DELETE"} {
		t.Run(how, func(t *testing.T) {
			h, mac, id, thread := keptWaiting(t, "cron")
			whileThere(t, h, thread, func() { changeTask(t, h, method, id, map[string]any{"enabled": false}) }, func(ctx context.Context) {
				sendHeld(ctx, h, thread)
			})
			busy(t, h, mac.dispatched(2))
			if list := must(h.store.Followups(t.Context(), thread)); len(list) != 0 {
				t.Errorf("waits: %+v", list)
			}
			sendWaiting(t.Context(), h)
			mac.noMore(2)
		})
	}
}

// The reminder has its new time while its run is on the way, so that run is not wanted
// for the old one. The device turns it away: it is not kept.
func TestReminderOnItsWayIsGivenAnotherTime(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"kind": "once", "schedule_expr": "2026-12-23 20:00", "prompt": "提醒我交周报"})
	clocked(t, h, evening(0))
	cmd := mac.dispatched(1)
	if !listed(t, h, id).Enabled {
		t.Error("it is at work, and the page has no way to turn it off")
	}
	changeTask(t, h, "PATCH", id, map[string]any{"schedule_expr": "2026-12-23 21:00"})
	busy(t, h, cmd)
	sendWaiting(t.Context(), h)
	clocked(t, h, evening(59))
	mac.noMore(1)
	if n := clocked(t, h, evening(60)); n != 1 {
		t.Fatalf("%d runs at the new time", n)
	}
	cmd = mac.dispatched(2)
	mac.done(cmd)
	settled(t, h, cmd.ThreadID)
	if listed(t, h, id).Enabled {
		t.Error("it is over, and still on")
	}
}

// The page sends a reminder back as it read it, which is on while its run is at work. That
// changes its name and does not have it run once more.
func TestReminderAtWorkIsSentBackAsItWasRead(t *testing.T) {
	h, mac, id := at(t, "once")
	cmd := mac.dispatched(1)
	changeTask(t, h, "PATCH", id, map[string]any{"name": "周报", "enabled": listed(t, h, id).Enabled})
	mac.done(cmd)
	settled(t, h, cmd.ThreadID)
	if n := clocked(t, h, evening(1)); n != 0 {
		t.Errorf("%d more", n)
	}
	if got := listed(t, h, id); got.Enabled || got.Name != "周报" {
		t.Errorf("%s, enabled=%v", got.Name, got.Enabled)
	}
}

// The run has not begun and the owner's words are behind it. He turns the task off, and
// they take its place: he has not stopped his own.
func TestWordsBehindARunThatIsTakenBackGoOn(t *testing.T) {
	for how, sent := range map[string]bool{"it is in line": false, "the device turns it away": true} {
		t.Run(how, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(0))
			if !sent {
				oneAtATime(t, h)
				chat(t, h, "先跑这个", nil)
				mac.dispatched(1)
			}
			id := newTask(t, h, map[string]any{"prompt": "看看仓库"})
			pressed(t, h, id)
			first := mac.dispatched(1)
			run := listed(t, h, id).LastRun
			tell(t, h, run.Thread, "顺便列一下这周做了什么", nil)
			changeTask(t, h, "PATCH", id, map[string]any{"enabled": false})
			if sent {
				busy(t, h, first)
			} else {
				mac.done(first)
			}
			if cmd := mac.dispatched(2); cmd.UserPrompt != "顺便列一下这周做了什么" || cmd.ThreadID != run.Thread {
				t.Errorf("then comes %q", cmd.UserPrompt)
			}
		})
	}
}

// It is time and the conversation of the task is free. By the time the task gets into it
// the owner is at work there.
func TestTaskLooksAgainBeforeItSpeaks(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	newTask(t, h, map[string]any{"mode": "enqueue", "prompt": "看看仓库"})
	clocked(t, h, evening(15))
	first := mac.dispatched(1)
	mac.done(first)
	settled(t, h, first.ThreadID)
	began := 0
	whileThere(t, h, first.ThreadID, func() { began = clocked(t, h, evening(30)) }, func(ctx context.Context) {
		if _, err := h.startTurn(ctx, SendRequest{Channel: "web", ThreadID: first.ThreadID, Prompt: "先帮我列一下这周做了什么"}); err != nil {
			t.Error(err)
		}
	})
	if began != 0 {
		t.Fatal("it runs beside him")
	}
	his := mac.dispatched(2)
	mac.noMore(2)
	mac.done(his)
	settled(t, h, first.ThreadID)
	if n := clocked(t, h, evening(31)); n != 1 {
		t.Errorf("%d runs once he is done", n)
	}
}

// Something goes wrong just as a task is deleted. It is still there, but does nothing any
// more: he does not want it.
func TestTaskThatCannotBeDeletedDoesNotRun(t *testing.T) {
	h, mac, id, thread := keptWaiting(t, "cron")
	mend := broken(t, h, "DELETE ON triggers")
	if _, code, said := schedule(t, h, "DELETE", "/"+string(id), nil); code != http.StatusInternalServerError {
		t.Fatalf("%d %s", code, said)
	}
	sendWaiting(t.Context(), h)
	if n := clocked(t, h, evening(24*60)); n != 0 || listed(t, h, id).Enabled {
		t.Errorf("%d runs, enabled=%v", n, listed(t, h, id).Enabled)
	}
	mac.noMore(1)
	if list := must(h.store.Followups(t.Context(), thread)); len(list) != 0 {
		t.Errorf("waits: %+v", list)
	}
	mend()
	changeTask(t, h, "DELETE", id, nil)
}

// A run did not get on record and could not be put away either. That is still done when
// there is room, though the task is off or deleted by then.
func TestWhatIsLeftBehindIsPutAwayWithTheTask(t *testing.T) {
	for _, how := range []string{"turned off", "deleted"} {
		t.Run(how, func(t *testing.T) {
			h, _ := ownerDesk(t)
			setTestNow(h, evening(0))
			id := newTask(t, h, nil)
			before := count(t, h, "threads")
			broken(t, h, "INSERT ON instructions")
			mend := broken(t, h, "DELETE ON sessions")
			clocked(t, h, evening(15))
			if n := count(t, h, "threads") - before; n != 1 {
				t.Fatalf("%d conversations are left behind, this checks nothing", n)
			}
			if how == "turned off" {
				changeTask(t, h, "PATCH", id, map[string]any{"enabled": false})
				mend()
				clocked(t, h, evening(16))
			} else {
				mend()
				changeTask(t, h, "DELETE", id, nil)
			}
			for _, what := range []string{"threads", "sessions", "messages"} {
				if n := count(t, h, what); n != before {
					t.Errorf("%d %s", n, what)
				}
			}
		})
	}
}

// Once a run is on record there is nothing to put away.
func TestRunOnRecordLeavesNothingToPutAway(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	clocked(t, h, evening(15))
	mac.dispatched(1)
	if left := must(h.store.GetTrigger(t.Context(), id)).State.Left; left != (domain.TriggerTraces{}) {
		t.Errorf("%+v", left)
	}
}

// The goal of a task is closed. It cannot be resumed, and if that happens just as the task
// begins it is off for that reason, not because something is wrong with it.
func TestGoalIsClosedAsItsTaskBegins(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	goal := dutyGoal(t, h)
	id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 20 * * *", "mission_id": goal})
	// What it missed is noted first, and that is when the goal is closed.
	if _, err := h.store.Writer().Exec(`CREATE TRIGGER closes AFTER UPDATE ON triggers BEGIN UPDATE missions SET status='completed'; END`); err != nil {
		t.Fatal(err)
	}
	ended(t, h, id, evening(1).Add(48*time.Hour), evening(2).Add(48*time.Hour))
	mac.noMore(0)
	if _, code, said := schedule(t, h, "POST", "/"+string(id)+"/resume", nil); code != http.StatusBadRequest || !strings.Contains(said, "先重新打开这件事项") {
		t.Errorf("resumed: %d %s", code, said)
	}
	// He opens it again and tries the task out. That does not turn it on, and the page
	// still says why it is off.
	if _, err := h.store.Writer().Exec(`DROP TRIGGER closes`); err != nil {
		t.Fatal(err)
	}
	setGoal(t, h, goal, domain.MissionActive)
	pressed(t, h, id)
	mac.done(mac.dispatched(1))
	if got := listed(t, h, id); got.Enabled || !strings.Contains(got.LastError, "「值班手册」已经结束，这个任务已停用") {
		t.Errorf("enabled=%v %q", got.Enabled, got.LastError)
	}
}

// The budget is used up while a run waits for its device. It waits for that too.
func TestRunThatWaitsMindsTheBudget(t *testing.T) {
	h, mac, id, thread := keptWaiting(t, "cron")
	if _, err := h.UpdateBudgetConfig(t.Context(), BudgetConfig{DailyCostLimitUSD: 1}); err != nil {
		t.Fatal(err)
	}
	chat(t, h, "先跑这个", nil)
	other := mac.dispatched(2)
	mac.event(other.SessionID, protocol.EventUsageReported, ending(other, map[string]any{"input_tokens": 10, "output_tokens": 5, "cost_usd": 2}))
	mac.done(other)
	waitForCondition(t, 5*time.Second, func() bool { paused, _ := h.IsBudgetPaused(t.Context()); return paused }, "the budget to be used up")
	sendWaiting(t.Context(), h)
	mac.noMore(2)
	if got := listed(t, h, id).LastRun; got == nil || !strings.Contains(got.Words, "今天已经花了") {
		t.Errorf("the page says %+v", got)
	}
	if _, err := h.ResumeBudget(t.Context()); err != nil {
		t.Fatal(err)
	}
	sendWaiting(t.Context(), h)
	if cmd := mac.dispatched(3); cmd.ThreadID != thread {
		t.Error("it runs somewhere else")
	}
}

// A run that waits has a key and still cannot be sent. It does not keep the key.
func TestRunThatCannotBeSentGivesItsKeyBack(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	pressed(t, h, newTask(t, h, map[string]any{"coalesce_key": "nightly"}))
	busy(t, h, mac.dispatched(1))
	broken(t, h, `INSERT ON instructions WHEN json_extract(NEW.item,'$.firing') IS NOT NULL`)
	sendWaiting(t.Context(), h)
	mac.noMore(1)
	if by, err := h.store.KeyHolder(t.Context(), "nightly"); err != nil || by != "" {
		t.Errorf("held by %q %v", by, err)
	}
}

// The owner's turn in the conversation of a run that waits ends badly. His own words would
// come back to him after that. The run has nothing to do with it and still comes.
func TestRunThatWaitsDoesNotMindHowTheOwnersTurnEnded(t *testing.T) {
	h, nas, _, his := besideARun(t, "the device is away")
	nas.failed(his, domain.ErrAPI5xx)
	settled(t, h, his.ThreadID)
	mac := newStopDevice(t, h, "mac")
	sendWaiting(t.Context(), h)
	if cmd := mac.dispatched(1); cmd.UserPrompt != "提醒我交周报" || cmd.ThreadID != his.ThreadID {
		t.Errorf("the device got %q", cmd.UserPrompt)
	}
}

// The page says why a run waits as things are now: not what was wrong the time before.
func TestRunThatWaitsSaysWhatItWaitsForNow(t *testing.T) {
	h, mac, id, thread := keptWaiting(t, "cron")
	says := func(want string) {
		t.Helper()
		run, list := listed(t, h, id).LastRun, waitingIn(t, h, thread)
		if run == nil || !strings.Contains(run.Words, want) || len(list) != 1 || list[0].Note != run.Words {
			t.Errorf("not %q: the task says %+v, the conversation %+v", want, run, list)
		}
	}
	says("mac 正忙")
	mend := broken(t, h, `INSERT ON instructions WHEN json_extract(NEW.item,'$.firing') IS NOT NULL`)
	sendWaiting(t.Context(), h)
	says("Alex 内部出错了")
	mend()
	sendWaiting(t.Context(), h)
	busy(t, h, mac.dispatched(2))
	says("mac 正忙")
}

// A task that comes round again was missed for a day, and by now a run of it waits for its
// device. The owner is told what to do about that one.
func TestOwnerIsToldAboutARunThatWaitsBehindAMissedOne(t *testing.T) {
	h, mac, id, _ := keptWaiting(t, "once")
	tr := must(h.store.GetTrigger(t.Context(), id))
	tr.State.Fault = &domain.TriggerFault{Kind: "missed", Why: "设备 mac 不在线", First: evening(-60), At: evening(-30), Times: 1}
	if err := h.store.UpdateTrigger(t.Context(), tr); err != nil {
		t.Fatal(err)
	}
	if list := must(missedRuns(t.Context(), h, time.Time{})); len(list) != 1 || !strings.Contains(list[0].next, "能开始了会自动跑") {
		t.Errorf("%+v", list)
	}
	mac.noMore(1)
}

// He tells something to the conversation of a reminder that is to be tried again, which
// ends that. That holds although he takes his words back before they went out.
func TestReminderIsNotTriedAgainThoughHeTakesHisWordsBack(t *testing.T) {
	r := remind(t, false, "")
	r.limit(r.first)
	clocked(t, r.h, r.at)
	busy(t, r.h, r.say("算了，不用再提醒了"))
	clocked(t, r.h, r.at.Add(time.Minute))
	list := must(r.h.store.Followups(t.Context(), r.first.ThreadID))
	if len(list) != 1 {
		t.Fatalf("%+v", list)
	}
	if w := webCall(t, r.h, "DELETE", "/api/v1/followups/"+list[0].ID, nil, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if n := r.pass(3 * time.Hour); n != 0 {
		t.Errorf("tried again %d times", n)
	}
}

// What he said before a run began, and nobody got to, does not end it.
func TestWordsFromBeforeARunDoNotEndIt(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"kind": "once", "schedule_expr": "2026-12-23 20:00", "mode": "enqueue", "prompt": "提醒我交周报"})
	pressed(t, h, id)
	first := mac.dispatched(1)
	tell(t, h, first.ThreadID, "顺便列一下这周做了什么", nil)
	mac.failed(first, domain.ErrAPI5xx)
	waitForCondition(t, 3*time.Second, func() bool {
		list := must(h.store.Followups(t.Context(), first.ThreadID))
		return len(list) == 1 && list[0].Status == store.FollowupUnsent
	}, "his words to come back")
	if n := clocked(t, h, evening(0)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	cmd := mac.dispatched(2)
	mac.failed(cmd, domain.ErrRateLimit)
	settled(t, h, cmd.ThreadID)
	if n := clocked(t, h, evening(1)) + clocked(t, h, evening(5)); n != 1 {
		t.Errorf("tried again %d times", n)
	}
}

// The run that was tried again could not begin, and he turns the reminder off. The one
// before it met a limit as well, but that is not tried again either.
func TestTurningOffATryDoesNotBringBackTheRunBefore(t *testing.T) {
	r := remind(t, false, "")
	r.limit(r.first)
	for clocked(t, r.h, r.at) == 0 {
		r.at = r.at.Add(time.Minute)
	}
	busy(t, r.h, r.next())
	r.turn(false)
	sendWaiting(t.Context(), r.h)
	if n := r.pass(26 * time.Hour); n != 0 {
		t.Errorf("tried again %d times", n)
	}
	if got := listed(t, r.h, r.id); got.Enabled || got.LastError != "" {
		t.Errorf("enabled=%v %q", got.Enabled, got.LastError)
	}
}

// A run has met a limit and another executor is about to take it over. A look at the task
// in that moment promises nothing: it may be done yet, or meet the limit there too, and
// that is tried again.
func TestLimitIsSettledOnceNobodyTakesOver(t *testing.T) {
	for _, kind := range []string{"once", "cron"} {
		t.Run(kind, func(t *testing.T) {
			h, mac, id := at(t, kind)
			first := mac.dispatched(1)
			ending := func(n int) {
				h.mu.Lock()
				defer h.mu.Unlock()
				h.ending.now[first.ThreadID] += n
			}
			ending(1)
			mac.failed(first, domain.ErrRateLimit)
			waitForCondition(t, 5*time.Second, func() bool { return len(must(h.store.LiveTurns(t.Context(), first.ThreadID))) == 0 }, "the turn to be over")
			if n := clocked(t, h, evening(5)) + clocked(t, h, evening(10)); n != 0 {
				t.Errorf("%d runs beside whoever takes over", n)
			}
			if tr := must(h.store.GetTrigger(t.Context(), id)); tr.State.Retry != (domain.TriggerRetry{}) {
				t.Errorf("already settled: %+v", tr.State.Retry)
			}
			ending(-1)
			if n := clocked(t, h, evening(11)) + clocked(t, h, evening(20)); n != 1 {
				t.Errorf("tried again %d times", n)
			}
		})
	}
}

// at is a task that has just begun its run for eight o'clock.
func at(t *testing.T, kind string) (h *Hub, mac *stopDevice, id domain.TriggerID) {
	t.Helper()
	h, mac = ownerDesk(t)
	setTestNow(h, evening(-30))
	id = newTask(t, h, map[string]any{"kind": kind, "schedule_expr": map[string]string{"once": "2026-12-23 20:00", "cron": "*/5 20 * * *"}[kind], "prompt": "提醒我交周报"})
	if n := clocked(t, h, evening(0)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	return h, mac, id
}

// He gives a task that is at its limit to another project. What it says next is about that
// one, in a conversation of its own.
func TestTaskAtItsLimitIsGivenAnotherProject(t *testing.T) {
	h, mac, id := at(t, "cron")
	first := mac.dispatched(1)
	mac.failed(first, domain.ErrRateLimit)
	settled(t, h, first.ThreadID)
	project, err := h.store.SaveProject(t.Context(), store.Project{Name: "支付改造", Folders: []store.ProjectFolder{{NodeID: mac.id, Path: hostedRepo, VCS: "git"}}})
	if err != nil {
		t.Fatal(err)
	}
	changeTask(t, h, "PATCH", id, map[string]any{"project_id": project})
	if n := clocked(t, h, evening(5)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	if cmd := mac.dispatched(2); cmd.ThreadID == first.ThreadID {
		t.Error("it goes on in the conversation about the project before")
	}
}

// The button was pressed while another task had the key. By then the owner had gone on in
// the conversation of the limit, so his press is a run of its own.
func TestPressBehindAnotherTaskIsNoLongerForTheLimit(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"kind": "once", "schedule_expr": "2026-12-23 20:00", "coalesce_key": "nightly", "prompt": "提醒我交周报"})
	clocked(t, h, evening(0))
	first := mac.dispatched(1)
	mac.failed(first, domain.ErrRateLimit)
	settled(t, h, first.ThreadID)
	clocked(t, h, evening(0)) // it is to be tried again
	tell(t, h, first.ThreadID, "先帮我列一下这周做了什么", nil)
	mac.done(mac.dispatched(2))
	settled(t, h, first.ThreadID)
	pressed(t, h, newTask(t, h, map[string]any{"coalesce_key": "nightly", "prompt": "看看仓库"}))
	other := mac.dispatched(3)
	pressed(t, h, id)
	mac.done(other)
	settled(t, h, other.ThreadID)
	h.drainReadyTriggers(t.Context())
	if cmd := mac.dispatched(4); cmd.UserPrompt != "提醒我交周报" || cmd.ThreadID == first.ThreadID {
		t.Errorf("the device got %q in %s", cmd.UserPrompt, cmd.ThreadID)
	}
}

// After a day it is given up for good, and that is on record.
func TestLimitThatLastsADayIsSettled(t *testing.T) {
	r := remind(t, false, "")
	r.limit(r.first)
	r.pass(27 * time.Hour)
	if tr := must(r.h.store.GetTrigger(t.Context(), r.id)); tr.Enabled || tr.State.Retry.Run == "" || !tr.State.Retry.Over {
		t.Errorf("enabled=%v %+v", tr.Enabled, tr.State.Retry)
	}
}

// Which goal a task works for is settled when it is made. Whoever sends it back with
// another one does not move it there.
func TestTaskKeepsItsGoal(t *testing.T) {
	h, _ := ownerDesk(t)
	setTestNow(h, evening(0))
	goal := dutyGoal(t, h)
	id := newTask(t, h, map[string]any{"mission_id": goal})
	for _, method := range []string{"PATCH", "PUT"} {
		said, _, _ := schedule(t, h, method, "/"+string(id), map[string]any{"mission_id": dutyGoal(t, h), "name": method})
		if tr := must(h.store.GetTrigger(t.Context(), id)); tr.MissionID != goal || said.MissionID != goal || tr.Name != method {
			t.Errorf("%s: %q works for %s, and the page is told %s", method, tr.Name, tr.MissionID, said.MissionID)
		}
	}
}
