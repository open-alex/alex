package hub

import (
	"bytes"
	"context"
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// busy is a device that has no room for a turn. Its words are kept. What waits is sent
// whenever a device connects, in Alex's own time, and that must not still be to come: these
// words would go out at once. Where tests run side by side there is always one connecting,
// so those only turn the words away.
func busy(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams) {
	t.Helper()
	waitForCondition(t, 5*time.Second, func() bool {
		hears, sends := atDevices()
		return !hears && !sends
	}, "Alex to be done with the device that has connected")
	noRoom(t, h, cmd)
}

// atDevices tells whether Alex still hears what a device says, and whether it still sends
// what waited for one. Nothing but the stacks says so.
func atDevices() (hears, sends bool) {
	name := func(f any) string { return runtime.FuncForPC(reflect.ValueOf(f).Pointer()).Name() }
	all := make([]byte, 1<<22)
	all = all[:runtime.Stack(all, true)]
	return bytes.Contains(all, []byte(name((*NodeHub).handleMessage)+"(")), bytes.Contains(all, []byte("created by "+name(New)+"."))
}

// busy would wait for nothing if atDevices looked for what is no longer there.
func TestAtDevicesSeesADeviceThatConnects(t *testing.T) {
	h, mac := ownerDesk(t)
	chat(t, h, "看看日志", nil)
	cmd := mac.dispatched(1)
	busy(t, h, cmd)
	seen := func(hears, sends bool) func() bool {
		return func() bool { a, b := atDevices(); return a == hears && b == sends }
	}

	told, goOn := h.nodes.onReconcile, make(chan struct{})
	h.nodes.SetOnReconcile(func(ctx context.Context, id domain.NodeID, active []domain.SessionID) {
		<-goOn
		told(ctx, id, active)
	})
	_, release := hold(t.Context(), h, cmd.ThreadID)
	mac.drop()
	mac.connect()
	waitForCondition(t, 5*time.Second, seen(true, false), "Alex to hear the device that connects")
	close(goOn)
	waitForCondition(t, 5*time.Second, seen(false, true), "Alex to send what waits for it")
	release()
	waitForCondition(t, 5*time.Second, seen(false, false), "Alex to be done with it")
	mac.dispatched(2)
}

func noRoom(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams) {
	turnedAway(t.Context(), h, cmd.CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
}

func pressed(t *testing.T, h *Hub, id domain.TriggerID) {
	t.Helper()
	if w := webCall(t, h, "POST", "/api/v1/triggers/"+string(id)+"/fire", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func changeTask(t *testing.T, h *Hub, method string, id domain.TriggerID, fields map[string]any) {
	t.Helper()
	if _, code, said := schedule(t, h, method, "/"+string(id), fields); code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
}

// besideARun is a run that waits to begin while the owner goes on in its conversation: he
// takes another device than the one he picked for the run, or the run waits for its key and
// he for nothing.
func besideARun(t *testing.T, how string) (h *Hub, at *stopDevice, id domain.TriggerID, his protocol.DispatchCommandParams) {
	t.Helper()
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	fields := map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-24 20:00", "prompt": "提醒我交周报"}
	if how == "the key is taken" {
		fields["coalesce_key"] = "nightly"
	} else {
		fields["target_node"] = "mac"
	}
	id = newTask(t, h, fields)
	pressed(t, h, id)
	cmd := mac.dispatched(1)
	busy(t, h, cmd)
	at, turns, more := mac, 3, map[string]any{}
	if how == "the key is taken" {
		pressed(t, h, newTask(t, h, map[string]any{"name": "别的", "kind": "cron", "schedule_expr": "0 3 * * *", "prompt": "看看仓库", "coalesce_key": "nightly"}))
		mac.dispatched(2)
	} else {
		mac.away()
		at, turns, more = newStopDevice(t, h, "nas"), 1, map[string]any{"node": "nas"}
	}
	tell(t, h, cmd.ThreadID, "先帮我列一下这周做了什么", more)
	if his = at.dispatched(turns); his.UserPrompt != "先帮我列一下这周做了什么" || his.ThreadID != cmd.ThreadID {
		t.Fatalf("the device got %q", his.UserPrompt)
	}
	return h, at, id, his
}

// A run waits to begin and the owner is at work in its conversation. What he does with
// the task then is about that run alone: his turn goes on, the page shows it, he can
// stop it, and what he says next waits for it.
func TestTakingBackARunLeavesTheOwnersTurnAlone(t *testing.T) {
	for _, how := range []string{"the device is away", "the key is taken"} {
		for _, change := range []string{"turned off", "deleted", "another time"} {
			t.Run(how+", "+change, func(t *testing.T) {
				h, at, id, his := besideARun(t, how)
				n := at.count(protocol.MethodDispatchCommand)
				working := func(when string, waits int) {
					t.Helper()
					if v := openThread(t, h, his.ThreadID); v.Session.Status != domain.SessionRunning || v.Thread.Status != "running" {
						t.Errorf("%s: his turn is at work, and it stands as %s, %s", when, v.Session.Status, v.Thread.Status)
					}
					p := must(h.progress(t.Context()))
					doing := 0
					for _, i := range p.Doing {
						if i.Thread == his.ThreadID {
							doing++
						}
					}
					if doing != 1 || len(p.Waiting) != waits {
						t.Errorf("%s: under way %+v, waits %+v", when, p.Doing, p.Waiting)
					}
					for _, i := range p.Waiting {
						if how == "the key is taken" && !strings.Contains(i.Detail, "那条对话还没停下来") {
							t.Errorf("%s: it waits as %q", when, i.Detail)
						}
					}
				}
				working("before", 1)
				switch change {
				case "turned off":
					changeTask(t, h, "PATCH", id, map[string]any{"enabled": false})
				case "deleted":
					changeTask(t, h, "DELETE", id, nil)
				default:
					changeTask(t, h, "PATCH", id, map[string]any{"schedule_expr": "2026-12-24 21:00"})
				}
				working("after", 0)
				if said := openThread(t, h, his.ThreadID).said(); !strings.Contains(said, "没有开始：") {
					t.Errorf("nothing tells what became of the run:\n%s", said)
				}
				tell(t, h, his.ThreadID, "再加上下周计划", nil)
				at.noMore(n)
				at.done(his)
				next := at.dispatched(n + 1)
				if next.UserPrompt != "再加上下周计划" {
					t.Fatalf("then comes %q", next.UserPrompt)
				}
				mustStop(t, h, his.ThreadID, "正在停止")
			})
		}
	}
}

// His turn there is over by the time the run is taken back. How it ended stays.
func TestTakingBackARunLeavesHowTheOwnersTurnEnded(t *testing.T) {
	for want, end := range map[domain.SessionStatus]func(*stopDevice, protocol.DispatchCommandParams){
		domain.SessionFailed:    func(d *stopDevice, cmd protocol.DispatchCommandParams) { d.failed(cmd, domain.ErrAPI5xx) },
		domain.SessionCompleted: (*stopDevice).done,
	} {
		t.Run(string(want), func(t *testing.T) {
			h, nas, id, his := besideARun(t, "the device is away")
			end(nas, his)
			settled(t, h, his.ThreadID)
			changeTask(t, h, "PATCH", id, map[string]any{"enabled": false})
			if v := openThread(t, h, his.ThreadID); v.Session.Status != want || v.Thread.Status != string(want) {
				t.Errorf("it stands as %s, %s", v.Session.Status, v.Thread.Status)
			}
		})
	}
	// With nothing after it, the conversation is the one of a run that never began.
	h, _, id, thread := keptWaiting(t, "once")
	if p := must(h.progress(t.Context())); len(p.Waiting) != 1 || len(p.Recent)+len(p.Doing)+len(p.Owner)+len(p.Interrupted) != 0 {
		t.Errorf("the page has it as %+v and %+v", p.Waiting, p.Recent)
	}
	changeTask(t, h, "PATCH", id, map[string]any{"enabled": false})
	if v := openThread(t, h, thread); v.Session.Status != domain.SessionInterrupted || v.Thread.Status != "interrupted" {
		t.Errorf("a run that never began stands as %s, %s", v.Session.Status, v.Thread.Status)
	}
}

// What a task has said cannot be sent as things are. What the owner says after it does
// not wait for that, and the run still comes once it can.
func TestOwnerIsNotHeldUpByWhatCannotBeSent(t *testing.T) {
	for name, byHand := range map[string]bool{"by the clock": false, "by hand": true} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(-30))
			id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 20 * * *", "prompt": "提醒我交周报"})
			if byHand {
				pressed(t, h, id)
			} else {
				clocked(t, h, evening(0))
			}
			cmd := mac.dispatched(1)
			busy(t, h, cmd)
			mac.away() // it comes back without the executor
			mac.runs = []domain.HarnessKind{domain.HarnessAgy}
			mac.connect()
			sendWaiting(t.Context(), h)
			tell(t, h, cmd.ThreadID, "顺便列一下这周做了什么", map[string]any{"harness": "agy"})
			his := mac.dispatched(2)
			if his.UserPrompt != "顺便列一下这周做了什么" {
				t.Fatalf("the device got %q", his.UserPrompt)
			}
			mac.done(his)
			settled(t, h, cmd.ThreadID)
			if list := waitingIn(t, h, cmd.ThreadID); len(list) != 1 || list[0].Text != "提醒我交周报" || strings.Contains(list[0].Note, "等它做完") {
				t.Fatalf("waits: %+v", list)
			}
			mac.away()
			mac.runs = []domain.HarnessKind{domain.HarnessCC, domain.HarnessAgy}
			mac.connect()
			sendWaiting(t.Context(), h)
			if cmd := mac.dispatched(3); cmd.UserPrompt != "提醒我交周报" {
				t.Fatalf("then comes %q", cmd.UserPrompt)
			}
		})
	}
}

// A run that was begun by hand waits for a device, and none comes. It makes room for the one
// that is due, which runs as soon as another device is there, and is let go after a day at most.
func TestTrialThatNeverBeginsIsLetGo(t *testing.T) {
	for name, c := range map[string]struct {
		fields map[string]any
		comes  time.Time // when the other device does
		runs   int       // within a week, on that one and all in time
		next   string    // what the owner reads, if he has to hear of it
	}{
		"every day":  {map[string]any{"kind": "cron", "schedule_expr": "15 20 * * *"}, evening(15), 7, ""},
		"once":       {map[string]any{"kind": "once", "schedule_expr": "2026-12-23 20:30"}, evening(30), 1, ""},
		"every week": {map[string]any{"kind": "cron", "schedule_expr": "15 20 * * 1"}, evening(1).AddDate(0, 0, 1), 1, "下一次照常"},
		"off":        {map[string]any{"kind": "cron", "schedule_expr": "15 20 * * *", "enabled": false}, evening(1).AddDate(0, 0, 1), 0, "还要做的话"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(0))
			id := newTask(t, h, c.fields)
			pressed(t, h, id)
			cmd := mac.dispatched(1)
			busy(t, h, cmd)
			mac.away()
			var nas *stopDevice
			runs, told := 0, ""
			for day := range 7 {
				for _, minute := range []int{1, 2, 15, 16, 30, 31, 12 * 60} {
					now := evening(minute).AddDate(0, 0, day)
					n := clocked(t, h, now)
					if now.Equal(c.comes) {
						nas = newStopDevice(t, h, "nas")
					}
					for _, m := range must(missedRuns(t.Context(), h, time.Time{})) {
						if strings.Contains(m.why, "12-23 20:00") {
							told = m.why + m.next
						}
					}
					if runs += n; n > 0 {
						if since := now.Sub(c.comes); minute != 15 && since != time.Minute {
							t.Errorf("runs on day %d at minute %d", day, minute)
						}
						cmd := nas.dispatched(runs)
						nas.done(cmd)
						settled(t, h, cmd.ThreadID)
					}
				}
			}
			if runs != c.runs {
				t.Errorf("%d runs in a week", runs)
			}
			if (told != "") != (c.next != "") || told != "" && !strings.Contains(told, "mac 不在线") || !strings.Contains(told, c.next) {
				t.Errorf("the owner reads %q", told)
			}
			mac.connect()
			sendWaiting(t.Context(), h)
			mac.noMore(1)
			if said := openThread(t, h, cmd.ThreadID).said(); !strings.Contains(said, "没有开始：") {
				t.Errorf("the conversation does not say so:\n%s", said)
			}
		})
	}
}

// A run begun by hand is in line at a device that goes away, or that is only busy. When
// the task is due it runs elsewhere in the first case, and in the other it keeps its place.
func TestTrialInLineGivesWayOnlyIfItsDeviceIsAway(t *testing.T) {
	for name, away := range map[string]bool{"away": true, "busy": false} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			oneAtATime(t, h)
			setTestNow(h, evening(0))
			chat(t, h, "先跑这个", nil)
			first := mac.dispatched(1)
			id := newTask(t, h, map[string]any{"prompt": "看看仓库"})
			pressed(t, h, id)
			trial := listed(t, h, id).LastRun
			nas := newStopDevice(t, h, "nas")
			if away {
				mac.away()
			}
			if n := clocked(t, h, evening(15)); (n == 1) != away {
				t.Fatalf("%d runs", n)
			}
			if !away {
				mac.done(first)
				if cmd := mac.dispatched(2); cmd.ThreadID != trial.Thread {
					t.Errorf("then comes %q", cmd.UserPrompt)
				}
				return
			}
			if cmd := nas.dispatched(1); cmd.UserPrompt != "看看仓库" || cmd.ThreadID == trial.Thread {
				t.Errorf("the other device got %q", cmd.UserPrompt)
			}
			if at := openThread(t, h, trial.Thread); at.Thread.Status != "interrupted" {
				t.Errorf("the one in line stands as %s:\n%s", at.Thread.Status, at.said())
			}
		})
	}
}

// It gives way and there is no other device either. The task is due and waits for one. That
// is all there is to say: nothing was missed.
func TestTrialThatGivesWayIsNotMissed(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	pressed(t, h, id)
	busy(t, h, mac.dispatched(1))
	mac.away()
	for _, minute := range []int{15, 20} {
		clocked(t, h, evening(minute))
	}
	if got := listed(t, h, id); got.LastError != "" || !strings.Contains(got.Waiting, "20:15") {
		t.Errorf("waits for %q, %q", got.Waiting, got.LastError)
	}
	if list := must(missedRuns(t.Context(), h, time.Time{})); len(list) != 0 {
		t.Errorf("told %+v", list)
	}
	mac.connect()
	if n := clocked(t, h, evening(21)); n != 1 {
		t.Errorf("%d runs once it is back", n)
	}
}

// The owner gives a daily task another time while today's run waits to begin. He has not
// turned it off: that run goes on waiting, also if the device has no room once more.
func TestAnotherTimeForADailyTaskKeepsWhatWaits(t *testing.T) {
	for name, fields := range map[string]map[string]any{
		"daily":      {"schedule_expr": "0 21 * * *"},
		"every hour": {"kind": "interval", "schedule_expr": "1h"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, id, thread := keptWaiting(t, "cron")
			changeTask(t, h, "PATCH", id, fields)
			sendWaiting(t.Context(), h)
			busy(t, h, mac.dispatched(2))
			if list := waitingIn(t, h, thread); len(list) != 1 {
				t.Fatalf("waits: %+v\n%s", list, openThread(t, h, thread).said())
			}
			sendWaiting(t.Context(), h)
			cmd := mac.dispatched(3)
			if cmd.ThreadID != thread {
				t.Fatal("it runs somewhere else")
			}
			mac.done(cmd)
			settled(t, h, thread)
			if n := clocked(t, h, evening(60)); n != 1 {
				t.Errorf("%d runs at the new time", n)
			}
		})
	}
}

// Alex has moved to another computer, and the owner turns his reminder on there. That is
// not another time: the run he began by hand goes on waiting.
func TestTurningAReminderOnKeepsWhatWaits(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"kind": "once", "schedule_expr": "2026-12-23 21:00"})
	pressed(t, h, id)
	cmd := mac.dispatched(1)
	busy(t, h, cmd)
	tr := must(h.store.GetTrigger(t.Context(), id))
	tr.Enabled, tr.PausedByRestore = false, true
	if err := h.store.UpdateTrigger(t.Context(), tr); err != nil {
		t.Fatal(err)
	}
	if _, code, said := schedule(t, h, "POST", "/"+string(id)+"/resume", nil); code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
	if list := waitingIn(t, h, cmd.ThreadID); len(list) != 1 || !listed(t, h, id).Enabled {
		t.Errorf("waits: %+v\n%s", list, openThread(t, h, cmd.ThreadID).said())
	}
}

// What waits goes out with no more than it was given, and with no more than the owner
// allows by then.
func TestRunThatWaitsGetsNoMoreRightsThanAllowed(t *testing.T) {
	allow := func(h *Hub, mode domain.PermissionMode) {
		t.Helper()
		if w := webCall(t, h, "PATCH", "/api/v1/config", map[string]any{"default_permission": mode}, nil); w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	for _, c := range []struct{ then, now, want domain.PermissionMode }{
		{domain.PermBypass, domain.PermDefault, domain.PermDefault},
		{domain.PermBypass, domain.PermPlan, domain.PermPlan},
		{domain.PermDefault, domain.PermBypass, domain.PermDefault},
	} {
		h, mac := ownerDesk(t)
		setTestNow(h, evening(-30))
		allow(h, c.then)
		newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 20 * * *"})
		clocked(t, h, evening(0))
		cmd := mac.dispatched(1)
		if cmd.PermissionMode != c.then {
			t.Fatalf("begins with %s", cmd.PermissionMode)
		}
		busy(t, h, cmd)
		allow(h, c.now)
		sendWaiting(t.Context(), h)
		if got := mac.dispatched(2).PermissionMode; got != c.want {
			t.Errorf("%s then and %s now: it goes out with %s", c.then, c.now, got)
		}
	}
}

// A run that was turned away waits in line, and the owner says something behind it. Alex
// begins anew: what he said still goes out after the run, though the last turn on record is
// the one that was turned away.
func TestWordsBehindARunInLineOutliveARestart(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	pressed(t, h, newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 21 * * *", "prompt": "看看仓库"}))
	first := mac.dispatched(1)
	busy(t, h, first)
	oneAtATime(t, h)
	chat(t, h, "先跑这个", nil)
	hog := mac.dispatched(2)
	sendWaiting(t.Context(), h)
	tell(t, h, first.ThreadID, "顺便列一下这周做了什么", nil)
	h = rebootHub(t, h, mac, hog.SessionID)
	oneAtATime(t, h)
	mac.done(hog)
	run := mac.dispatched(3)
	if run.UserPrompt != "看看仓库" {
		t.Fatalf("first comes %q", run.UserPrompt)
	}
	mac.done(run)
	if cmd := mac.dispatched(4); cmd.UserPrompt != "顺便列一下这周做了什么" || cmd.ThreadID != first.ThreadID {
		t.Errorf("then comes %q", cmd.UserPrompt)
	}
}
