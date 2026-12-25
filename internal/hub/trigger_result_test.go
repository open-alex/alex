package hub

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// taskRow is a scheduled task as the page gets it.
type taskRow struct {
	domain.Trigger
	Waiting string `json:"waiting"`
	LastRun *struct {
		Thread domain.ThreadID `json:"thread_id"`
		Status string          `json:"status"`
		Words  string          `json:"words"`
		At     string          `json:"at"`
	} `json:"last_run"`
}

func listed(t *testing.T, h *Hub, id domain.TriggerID) taskRow {
	t.Helper()
	var v struct{ Triggers []taskRow }
	if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/triggers", nil, nil).Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	for _, tr := range v.Triggers {
		if tr.ID == id {
			return tr
		}
	}
	t.Fatalf("%s is not listed", id)
	return taskRow{}
}

func newTask(t *testing.T, h *Hub, fields map[string]any) domain.TriggerID {
	t.Helper()
	body := map[string]any{"name": "巡检", "kind": "interval", "schedule_expr": "15m", "prompt": "巡检服务", "tier": "workhorse", "enabled": true}
	for k, v := range fields {
		body[k] = v
	}
	tr, code, said := schedule(t, h, "POST", "", body)
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
	return tr.ID
}

func (d *stopDevice) away() {
	d.t.Helper()
	d.drop()
	waitForCondition(d.t, 3*time.Second, func() bool { return !d.h.nodes.IsOnline(d.id) }, "the device to be away")
}

// clocked moves the Hub's clock and does what it does every ten seconds.
func clocked(t *testing.T, h *Hub, now time.Time) int {
	t.Helper()
	setTestNow(h, now)
	n := h.TickTriggers(t.Context())
	h.drainReadyTriggers(t.Context())
	return n
}

func evening(minute int) time.Time {
	return time.Date(2026, 12, 23, 20, minute, 0, 0, time.Local)
}

// The computer is asleep when a reminder comes due. It is made up for once the
// computer is back, and only once.
func TestReminderWaitsForTheDevice(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-23 20:00", "prompt": "提醒我交周报"})
	mac.away()
	events, stop := h.bus.Subscribe()
	defer stop()
	for i := range 4 {
		if n := clocked(t, h, evening(0).Add(time.Duration(i)*10*time.Second)); n != 0 {
			t.Fatalf("%d runs without a device", n)
		}
	}
	got := listed(t, h, id)
	if !got.Enabled || got.RunCount != 0 {
		t.Fatalf("given up: enabled=%v runs=%d %q", got.Enabled, got.RunCount, got.LastError)
	}
	for _, want := range []string{"20:00", "不在线"} {
		if !strings.Contains(got.Waiting, want) {
			t.Errorf("waits for %q, no %q in it", got.Waiting, want)
		}
	}
	if strings.Contains(got.Waiting, "再发一次") {
		t.Errorf("%q tells the owner to do what Alex does", got.Waiting)
	}
	told := 0
	for len(events) > 0 {
		if ev := <-events; strings.HasPrefix(ev.Type, "trigger.") {
			told++
		}
	}
	if told != 1 {
		t.Errorf("the page was told %d times that it waits", told)
	}
	mac.connect()
	if n := clocked(t, h, evening(20)); n != 1 {
		t.Fatalf("%d runs once the device is back", n)
	}
	mac.done(mac.dispatched(1))
	if n := clocked(t, h, evening(21)); n != 0 {
		t.Fatalf("%d more", n)
	}
	mac.noMore(1)
	if got = listed(t, h, id); got.Enabled || got.RunCount != 1 || got.Waiting != "" || got.LastError != "" {
		t.Fatalf("%+v", got)
	}
}

// A day late is too late: a reminder says which time was missed and stops, a
// daily task goes on with the day it is.
func TestTaskADayLateIsLetGo(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	once := newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-23 20:00", "target_node": "mac"})
	daily := newTask(t, h, map[string]any{"name": "晨报", "kind": "cron", "schedule_expr": "0 20 * * *"})
	mac.away()
	clocked(t, h, evening(0))
	next := evening(0).Add(25 * time.Hour) // the daily one has been due once more since
	clocked(t, h, next)
	clocked(t, h, next.Add(10*time.Second))
	got := listed(t, h, once)
	if got.Enabled || got.RunCount != 0 || !strings.Contains(got.LastError, "12-23 20:00") || !strings.Contains(got.LastError, "mac") {
		t.Errorf("reminder: enabled=%v runs=%d %q", got.Enabled, got.RunCount, got.LastError)
	}
	if got = listed(t, h, daily); !got.Enabled || !got.NextRunAt.Equal(evening(0).Add(24*time.Hour)) {
		t.Errorf("daily: enabled=%v next=%s", got.Enabled, got.NextRunAt)
	}
	mac.connect()
	if n := clocked(t, h, next.Add(time.Minute)); n != 1 {
		t.Fatalf("%d runs once the device is back, want the daily one", n)
	}
	mac.done(mac.dispatched(1))
	if got = listed(t, h, daily); !got.NextRunAt.Equal(evening(0).Add(48 * time.Hour)) {
		t.Errorf("daily goes on at %s", got.NextRunAt)
	}
	mac.noMore(1)
}

// The computer slept for days. Of the times that passed, the latest is made up for if that
// was within a day, and nothing else is: then the task goes on as it is planned.
func TestTaskADayLateMakesUpForTheLastTime(t *testing.T) {
	day := func(d, hour, minute int) time.Time { return time.Date(2026, 12, d, hour, minute, 0, 0, time.Local) }
	for name, c := range map[string]struct {
		kind, expr string
		wakes      time.Time
		due        time.Time // what is made up for, if anything
		next       time.Time
	}{
		"daily, an hour late":        {"cron", "0 20 * * *", day(25, 21, 0), day(25, 20, 0), day(26, 20, 0)},
		"daily, an hour early":       {"cron", "0 20 * * *", day(25, 19, 0), day(24, 20, 0), day(25, 20, 0)},
		"every hour":                 {"cron", "0 * * * *", day(25, 21, 30), day(25, 21, 0), day(25, 22, 0)},
		"twice a day":                {"cron", "0 8,20 * * *", day(25, 12, 0), day(25, 8, 0), day(25, 20, 0)},
		"every Wednesday":            {"cron", "0 20 * * 3", day(26, 12, 0), time.Time{}, day(30, 20, 0)},
		"@daily":                     {"interval", "@daily", day(26, 12, 0), day(26, 0, 0), day(27, 0, 0)},
		"every six hours, from then": {"interval", "6h", day(26, 12, 0), day(26, 12, 0), day(26, 18, 0)},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, day(23, 19, 0))
			id := newTask(t, h, map[string]any{"kind": c.kind, "schedule_expr": c.expr})
			first := listed(t, h, id).NextRunAt
			mac.away()
			if n := clocked(t, h, c.wakes); n != 0 {
				t.Fatalf("%d runs without a device", n)
			}
			want := c.due
			if want.IsZero() {
				want = c.next
			}
			got := listed(t, h, id)
			if !got.NextRunAt.Equal(want) || !strings.Contains(got.LastError, first.Local().Format("01-02 15:04")+" 那次没跑成") {
				t.Errorf("it is due at %s and says %q", got.NextRunAt, got.LastError)
			}
			mac.connect()
			runs := clocked(t, h, c.wakes) + clocked(t, h, c.wakes.Add(time.Second))
			if (runs == 1) == c.due.IsZero() || runs > 1 {
				t.Errorf("%d runs once the device is there", runs)
			}
			if got := listed(t, h, id); !got.NextRunAt.Equal(c.next) {
				t.Errorf("then at %s", got.NextRunAt)
			}
		})
	}
}

// A task that takes longer than its interval does not pile up, and one whose
// end nobody saw does not keep it from running for good.
func TestTaskDoesNotRunBesideItself(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	if n := clocked(t, h, evening(15)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	mac.dispatched(1)
	for _, minute := range []int{30, 45} {
		if n := clocked(t, h, evening(minute)); n != 0 {
			t.Fatalf("%d runs at 20:%d beside the first", n, minute)
		}
	}
	if _, skipped, err := h.FireTriggerByID(t.Context(), id); err != nil || !skipped {
		t.Fatalf("the button starts another: %v %v", skipped, err)
	}
	mac.noMore(1)
	if got := listed(t, h, id); got.RunCount != 1 || got.CoalescedCount != 2 || !got.NextRunAt.Equal(evening(60)) {
		t.Fatalf("runs=%d skipped=%d next=%s", got.RunCount, got.CoalescedCount, got.NextRunAt)
	}
	mac.away()
	mac.connect() // without the turn it had
	waitForCondition(t, 3*time.Second, func() bool { return listed(t, h, id).LastRun != nil && listed(t, h, id).LastRun.Status == "unknown" }, "the first to be given up")
	if n := clocked(t, h, evening(60)); n != 1 {
		t.Fatalf("%d runs after nobody knows how the first ended", n)
	}
	mac.done(mac.dispatched(2))
	mac.noMore(2)
}

// Whatever happens to the Hub or its clock, one time that came due is one run. The
// two restarts and the backup went well in 9e87eba0 too; they are here to stay so.
func TestOneDueTimeIsOneRun(t *testing.T) {
	daily := map[string]any{"name": "晨报", "kind": "cron", "schedule_expr": "0 20 * * *"}
	t.Run("the Hub starts again", func(t *testing.T) {
		h, mac := ownerDesk(t)
		setTestNow(h, evening(-30))
		ids := []domain.TriggerID{newTask(t, h, daily), newTask(t, h, map[string]any{"kind": "once", "schedule_expr": "2026-12-23 20:00"})}
		if n := clocked(t, h, evening(0)); n != 2 {
			t.Fatalf("%d runs", n)
		}
		a, b := mac.dispatched(1), mac.dispatched(2)
		h = rebootHub(t, h, mac, a.SessionID, b.SessionID)
		if n := clocked(t, h, evening(1)); n != 0 {
			t.Fatalf("%d more after a restart", n)
		}
		mac.event(a.SessionID, protocol.EventSessionCompleted, ending(a, map[string]any{}))
		mac.event(b.SessionID, protocol.EventSessionCompleted, ending(b, map[string]any{}))
		if n := clocked(t, h, evening(2)); n != 0 {
			t.Fatalf("%d more after they ended", n)
		}
		mac.noMore(2)
		for _, id := range ids {
			if got := listed(t, h, id); got.RunCount != 1 {
				t.Errorf("%s ran %d times", got.Name, got.RunCount)
			}
		}
	})
	t.Run("the Hub was away when it came due", func(t *testing.T) {
		h, mac := ownerDesk(t)
		setTestNow(h, evening(-30))
		newTask(t, h, daily)
		h = rebootHub(t, h, mac)
		if n := clocked(t, h, evening(120)); n != 1 {
			t.Fatalf("%d runs to make up for it", n)
		}
		mac.done(mac.dispatched(1))
		if n := clocked(t, h, evening(121)); n != 0 {
			t.Fatalf("%d more", n)
		}
	})
	t.Run("the clock is set back", func(t *testing.T) {
		h, mac := ownerDesk(t)
		setTestNow(h, evening(-30))
		id := newTask(t, h, daily)
		if n := clocked(t, h, evening(0).Add(5*time.Second)); n != 1 {
			t.Fatalf("%d runs", n)
		}
		mac.done(mac.dispatched(1))
		clocked(t, h, evening(-10))
		h = rebootHub(t, h, mac) // works its times out anew
		setTestNow(h, evening(-9))
		if err := rescheduleCron(t.Context(), h); err != nil {
			t.Fatal(err)
		}
		for minute := -9; minute < 5; minute++ {
			if n := clocked(t, h, evening(minute)); n != 0 {
				t.Fatalf("again at %d past eight", minute)
			}
		}
		if got := listed(t, h, id); !got.NextRunAt.Equal(evening(0).Add(24 * time.Hour)) {
			t.Fatalf("next %s", got.NextRunAt)
		}
	})
	t.Run("the clock jumps ahead and is put right", func(t *testing.T) {
		h, mac := ownerDesk(t)
		setTestNow(h, evening(-30))
		id := newTask(t, h, daily)
		// Nobody can tell that from a Hub that was away for a year: one run, not 365.
		for minute := range 3 {
			clocked(t, h, evening(minute).AddDate(1, 0, 0))
		}
		mac.done(mac.dispatched(1))
		clocked(t, h, evening(-29))
		if got := listed(t, h, id); !got.Enabled || !got.NextRunAt.Equal(evening(0)) || got.LastError != "" {
			t.Fatalf("enabled=%v next %s %q", got.Enabled, got.NextRunAt, got.LastError)
		}
		if n := clocked(t, h, evening(0)); n != 1 {
			t.Fatalf("%d runs at eight", n)
		}
		mac.done(mac.dispatched(2))
		mac.noMore(2)
	})
	t.Run("another computer takes over from a backup", func(t *testing.T) {
		h, mac := ownerDesk(t)
		setTestNow(h, evening(-30))
		id := newTask(t, h, daily)
		clocked(t, h, evening(0))
		mac.dispatched(1) // still at work when the backup is made
		dir := t.TempDir()
		if err := h.store.Backup(t.Context(), filepath.Join(dir, "backup.db")); err != nil {
			t.Fatal(err)
		}
		st, err := store.Restore(t.Context(), filepath.Join(dir, "backup.db"), filepath.Join(dir, "new", "alex.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		moved := New(st, h.vault, h.cfg)
		for day := range 3 {
			if n := clocked(t, moved, evening(1).AddDate(0, 0, day)); n != 0 {
				t.Fatalf("%d runs on a computer nobody has switched them on at", n)
			}
		}
		setTestNow(moved, evening(1))
		if _, code, said := schedule(t, moved, "POST", "/"+string(id)+"/resume", nil); code != http.StatusOK {
			t.Fatalf("%d %s", code, said)
		}
		if n := clocked(t, moved, evening(2)); n != 0 {
			t.Fatalf("%d runs for a time the old one took", n)
		}
		mac.away()
		mac.serve(moved)
		mac.connect()
		if n := clocked(t, moved, evening(0).AddDate(0, 0, 1)); n != 1 {
			t.Fatalf("%d runs the day after: the run in the backup is still in its way", n)
		}
	})
}

// A page that was opened before the task ran saves its old picture of it. That went
// well in 9e87eba0 too.
func TestChangingATaskWhileItRunsDoesNotRunItAgain(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 20 * * *"})
	if n := clocked(t, h, evening(0)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	if _, code, said := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"name": "晚报", "kind": "cron", "schedule_expr": "0 20 * * *"}); code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
	mac.done(mac.dispatched(1))
	if n := clocked(t, h, evening(1)); n != 0 {
		t.Fatalf("%d more", n)
	}
	// Changed for good while it waits: what comes due is the new time.
	mac.away()
	clocked(t, h, evening(0).AddDate(0, 0, 1))
	if _, code, said := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"schedule_expr": "0 22 * * *"}); code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
	mac.connect()
	if n := clocked(t, h, evening(5).AddDate(0, 0, 1)); n != 0 {
		t.Fatalf("%d runs for the time it no longer has", n)
	}
	mac.noMore(1)
}

func (d *stopDevice) failed(cmd protocol.DispatchCommandParams, class domain.ErrorClass) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": class, "message": "no"}))
}

// Three failures in a row end it. Turned on again it gets three more.
func TestTaskStopsAfterThreeFailuresInARow(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	runs, minute := 0, 0
	run := func(class domain.ErrorClass) {
		t.Helper()
		minute += 15
		if n := clocked(t, h, evening(minute)); n != 1 {
			t.Fatalf("%d runs at minute %d: %+v", n, minute, listed(t, h, id))
		}
		runs++
		if cmd := mac.dispatched(runs); class == "" {
			mac.done(cmd)
		} else {
			mac.failed(cmd, class)
		}
	}
	run(domain.ErrAPI5xx)
	run(domain.ErrAPI5xx)
	run("") // works once, so it counts from the start
	run(domain.ErrAPI5xx)
	run(domain.ErrAPI5xx)
	clocked(t, h, evening(minute+1))
	if got := listed(t, h, id); !got.Enabled {
		t.Fatalf("stopped after two: %q", got.LastError)
	}
	run(domain.ErrAPI5xx)
	clocked(t, h, evening(minute+1))
	got := listed(t, h, id)
	if got.Enabled || !strings.Contains(got.LastError, "3 次") || !strings.Contains(got.LastError, "模型服务出错") {
		t.Fatalf("enabled=%v %q", got.Enabled, got.LastError)
	}
	clocked(t, h, evening(minute+30))
	mac.noMore(runs)

	setTestNow(h, evening(minute+30))
	minute += 30
	if _, code, said := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"enabled": true}); code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
	if got = listed(t, h, id); !got.Enabled || got.LastError != "" {
		t.Fatalf("turned on again: %+v", got)
	}
	run(domain.ErrAPI5xx)
	run(domain.ErrAPI5xx)
	clocked(t, h, evening(minute+1))
	if got = listed(t, h, id); !got.Enabled {
		t.Fatalf("stopped after two more: %q", got.LastError)
	}
	run(domain.ErrAPI5xx)
	clocked(t, h, evening(minute+1))
	if got = listed(t, h, id); got.Enabled {
		t.Fatal("goes on after three more")
	}
}

// Words that go back to waiting leave the conversation, and the next one takes the
// row they had. That must not pass off a new failure as one from before.
func TestFailuresCountThoughAMessageIsGone(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	stray, err := h.store.CreateThread(t.Context(), domain.Thread{Title: "别的事"}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: stray.ID, SenderType: "user", Direction: "inbound", Content: "等一下再说"})
	if err != nil {
		t.Fatal(err)
	}
	if _, code, said := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"name": "晚上看一遍"}); code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
	if _, err = h.store.Writer().Exec(`DELETE FROM messages WHERE id=?`, msg.ID); err != nil {
		t.Fatal(err)
	}
	for i := range triggerFailures {
		if n := clocked(t, h, evening(15*(i+1))); n != 1 {
			t.Fatalf("%d runs, round %d", n, i)
		}
		mac.failed(mac.dispatched(i+1), domain.ErrAPI5xx)
	}
	clocked(t, h, evening(15*triggerFailures+1))
	if got := listed(t, h, id); got.Enabled {
		t.Fatal("one failure was not counted")
	}
}

// A limit is nobody's mistake. The task goes on by itself, in the conversation
// that waits for it, and does not begin another each time.
func TestTaskAtItsLimitTriesAgainInOneConversation(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	var thread domain.ThreadID
	for i := range 5 {
		if n := clocked(t, h, evening(15*(i+1))); n != 1 {
			t.Fatalf("%d runs, round %d", n, i)
		}
		cmd := mac.dispatched(i + 1)
		if thread == "" {
			thread = cmd.ThreadID
		}
		if cmd.ThreadID != thread {
			t.Fatalf("round %d began another conversation", i)
		}
		mac.failed(cmd, domain.ErrRateLimit)
	}
	clocked(t, h, evening(76))
	if got := listed(t, h, id); !got.Enabled {
		t.Fatalf("stopped by a limit: %q", got.LastError)
	}
	clocked(t, h, evening(90))
	mac.done(mac.dispatched(6))
	clocked(t, h, evening(105))
	if cmd := mac.dispatched(7); cmd.ThreadID == thread {
		t.Fatal("stays in that conversation though the limit is over")
	}
}

// What the owner stops himself is no failure either.
func TestStoppingATaskThreeTimesDoesNotEndIt(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	for i := range 3 {
		clocked(t, h, evening(15*(i+1)))
		cmd := mac.dispatched(i + 1)
		mustStop(t, h, cmd.ThreadID, "正在停止")
		mac.stopped(i + 1)
		mac.killed(cmd)
	}
	clocked(t, h, evening(46))
	if got := listed(t, h, id); !got.Enabled || got.LastRun == nil || got.LastRun.Status != "interrupted" {
		t.Fatalf("%+v", got)
	}
}

// The project a task is for decides where it runs, like anywhere else.
func TestTaskRunsInItsProject(t *testing.T) {
	h, mac := ownerDesk(t)
	mini := newStopDevice(t, h, "mini")
	setTestNow(h, evening(0))
	pid := project(t, h, "值班", store.ProjectFolder{NodeID: mac.id, Path: "/work/oncall"})
	id := newTask(t, h, map[string]any{"project_id": pid})
	if got := listed(t, h, id); got.ProjectID != pid {
		t.Fatalf("kept %q", got.ProjectID)
	}
	mac.away()
	clocked(t, h, evening(15))
	mini.noMore(0)
	if got := listed(t, h, id); !strings.Contains(got.Waiting, "值班") || !strings.Contains(got.Waiting, "mac") {
		t.Fatalf("waits for %q", got.Waiting)
	}
	mac.connect()
	if n := clocked(t, h, evening(20)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	cmd := mac.dispatched(1)
	if cmd.CWD != "/work/oncall" {
		t.Fatalf("ran in %q", cmd.CWD)
	}
	mac.done(cmd)
	if title := mustThread(t, h, cmd.ThreadID).Title; !strings.Contains(title, "巡检") || !strings.Contains(title, "12-23") || strings.Contains(title, "巡检服务") {
		t.Errorf("the conversation is called %q", title)
	}
}

// Going on in the last conversation would go on in the old project.
func TestTaskWithAnotherProjectBeginsAnew(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, map[string]any{"mode": "enqueue"})
	next := func(n int) protocol.DispatchCommandParams {
		t.Helper()
		clocked(t, h, evening(15*n))
		cmd := mac.dispatched(n)
		mac.done(cmd)
		return cmd
	}
	first := next(1)
	if again := next(2); again.ThreadID != first.ThreadID {
		t.Fatal("does not go on")
	}
	pid := project(t, h, "值班", store.ProjectFolder{NodeID: mac.id, Path: "/work/oncall"})
	if _, code, said := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"project_id": pid}); code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
	moved := next(3)
	if moved.ThreadID == first.ThreadID || moved.CWD != "/work/oncall" {
		t.Fatalf("went on in %s at %q", moved.ThreadID, moved.CWD)
	}
	if again := next(4); again.ThreadID != moved.ThreadID || again.CWD != "/work/oncall" {
		t.Fatalf("then in %s at %q", again.ThreadID, again.CWD)
	}
}

// What cannot work is refused when it is saved, not at nine in the morning.
func TestTaskThatCannotRunIsRefusedWhenSaved(t *testing.T) {
	h, mac := ownerDesk(t)
	newStopDevice(t, h, "mini")
	pid := project(t, h, "值班", store.ProjectFolder{NodeID: mac.id, Path: "/work/oncall"})
	good := newTask(t, h, nil)
	for name, tc := range map[string]struct {
		fields map[string]any
		want   string
	}{
		"no such project":          {map[string]any{"project_id": "prj_gone"}, "这个项目已经不在了"},
		"a project somewhere else": {map[string]any{"project_id": pid, "target_node": "mini"}, "值班"},
		"a field nobody knows":     {map[string]any{"projekt": pid}, "projekt"},
		"an unknown place to tell": {map[string]any{"report": "email"}, "email"},
	} {
		body := map[string]any{"name": "巡检", "kind": "interval", "schedule_expr": "15m", "prompt": "巡检服务", "tier": "workhorse", "enabled": true}
		for k, v := range tc.fields {
			body[k] = v
		}
		if _, code, said := schedule(t, h, "POST", "", body); code != http.StatusBadRequest || !strings.Contains(said, tc.want) {
			t.Errorf("%s: %d %s", name, code, said)
		}
		if _, code, said := schedule(t, h, "PATCH", "/"+string(good), tc.fields); code != http.StatusBadRequest || !strings.Contains(said, tc.want) {
			t.Errorf("%s, changed: %d %s", name, code, said)
		}
	}
	mac.away() // which is no reason to refuse it
	newTask(t, h, map[string]any{"project_id": pid, "target_node": "mac"})
}

// While the owner talks in the conversation of a task, the task waits for its
// turn and then runs once.
func TestTaskWaitsForItsConversation(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, map[string]any{"mode": "enqueue"})
	clocked(t, h, evening(15))
	first := mac.dispatched(1)
	mac.done(first)
	chat(t, h, "再看一眼磁盘", map[string]string{"thread_id": string(first.ThreadID)})
	said := mac.dispatched(2)
	for _, minute := range []int{30, 31, 46} {
		if n := clocked(t, h, evening(minute)); n != 0 {
			t.Fatalf("%d runs while the owner is at it", n)
		}
	}
	if got := listed(t, h, id); got.Waiting == "" {
		t.Error("does not say that it waits")
	}
	mac.done(said)
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), first.ThreadID) }, "the conversation to rest")
	if n := clocked(t, h, evening(47)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	if cmd := mac.dispatched(3); cmd.ThreadID != first.ThreadID {
		t.Fatal("ran elsewhere")
	}
	if got := listed(t, h, id); got.RunCount != 2 {
		t.Fatalf("%d runs counted", got.RunCount)
	}
}

// The page says how the last run went and where its answer is.
func TestTaskSaysHowItsLastRunWent(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	if got := listed(t, h, id); got.LastRun != nil {
		t.Fatalf("%+v", got.LastRun)
	}
	check := func(minute, n int, end func(protocol.DispatchCommandParams), status, words string) {
		t.Helper()
		clocked(t, h, evening(minute))
		cmd := mac.dispatched(n)
		if got := listed(t, h, id).LastRun; got == nil || got.Status != "running" || got.Thread != cmd.ThreadID {
			t.Errorf("while it runs: %+v", got)
		}
		end(cmd)
		if got := listed(t, h, id).LastRun; got == nil || got.Status != status || !strings.Contains(got.Words, words) || got.Thread != cmd.ThreadID || got.At == "" {
			t.Errorf("%s: %+v", status, got)
		}
	}
	check(15, 1, mac.done, "done", "做完了")
	check(30, 2, func(cmd protocol.DispatchCommandParams) { mac.failed(cmd, domain.ErrAPI5xx) }, "failed", "模型服务出错")
}

func TestNextRunIsWorkedOutByTheHub(t *testing.T) {
	h := newTestHub(t)
	setTestNow(h, time.Date(2026, 12, 25, 21, 0, 0, 0, time.Local)) // a Friday
	ask := func(kind, expr string) (int, string) {
		w := webCall(t, h, "GET", "/api/v1/triggers/next?kind="+kind+"&expr="+strings.ReplaceAll(expr, " ", "+"), nil, nil)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	monday := time.Date(2026, 12, 28, 9, 0, 0, 0, time.Local).Format(time.RFC3339)
	if code, said := ask("cron", "0 9 * * 1-5"); code != http.StatusOK || !strings.Contains(said, monday) {
		t.Fatalf("%d %s, want %s", code, said, monday)
	}
	if code, said := ask("once", "2026-12-24 09:00"); code != http.StatusBadRequest || !strings.Contains(said, "已经过了") {
		t.Fatalf("%d %s", code, said)
	}
}

func (r *awayRig) task(fields map[string]any) domain.TriggerID {
	r.Helper()
	body := map[string]any{"name": "晨报", "kind": "interval", "schedule_expr": "1h", "prompt": "写一份晨报", "enabled": true}
	for k, v := range fields {
		body[k] = v
	}
	w := r.web("POST", "/api/v1/triggers", body)
	var tr domain.Trigger
	if err := json.Unmarshal(w.Body.Bytes(), &tr); w.Code != http.StatusOK || err != nil {
		r.Fatalf("create the task: %d %s", w.Code, w.Body.String())
	}
	return tr.ID
}

// run lets an hour pass and returns the turn the task began.
func (r *awayRig) run() SendResult {
	r.Helper()
	r.forward(time.Hour)
	if n := r.h.TickTriggers(r.Context()); n != 1 {
		r.Fatalf("%d tasks started", n)
	}
	return r.running()
}

func (r *awayRig) running() SendResult {
	r.Helper()
	list, err := r.h.store.ListSessionsByStatus(r.Context(), domain.SessionRunning)
	if err != nil || len(list) != 1 {
		r.Fatalf("running: %+v %v", list, err)
	}
	return SendResult{SessionID: list[0].ID, ThreadID: list[0].ThreadID}
}

func (r *awayRig) answers(res SendResult, text string) {
	r.Helper()
	if text != "" {
		r.device(res, protocol.EventAssistantMessage, map[string]any{"text": text})
	}
	r.finish(res)
	waitForCondition(r.T, 3*time.Second, func() bool { return r.h.AtRest(r.Context(), res.ThreadID) }, "the run to be wound up")
}

// What a task found comes to the owner as an answer he can reply to.
func TestFeishuGetsWhatATaskFound(t *testing.T) {
	r := started(t)
	r.task(map[string]any{"report": "feishu"})
	first := r.run()
	r.answers(first, "昨晚三个服务都正常，磁盘还剩 **40%**。")
	r.wait(time.Second)
	r.want(1, "晨报", "昨晚三个服务都正常", "40%", linkTo(first))
	if card := r.cards()[0]; strings.Contains(card, "下一步") || strings.Contains(card, "已停下") {
		t.Errorf("reads like something went wrong: %s", card)
	}
	r.wait(time.Minute)
	r.restart()
	r.wait(time.Minute)
	r.want(1)

	card := ""
	if rows := r.rows(); len(rows) == 1 {
		var st noticeState
		_ = json.Unmarshal([]byte(rows[0].PayloadJSON), &st)
		card = st.Message
	}
	res, err := r.h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_more", ParentID: card, ChatID: "oc_owner", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text",
		Text: "磁盘主要是谁占的", ownerBinding: feishuOwnerBinding(r.h.GetFeishuConfig(t.Context()))})
	if card == "" || err != nil || res.ThreadID != first.ThreadID {
		t.Fatalf("a reply to card %q went to %s, want %s: %v", card, res.ThreadID, first.ThreadID, err)
	}
	r.finish(res)

	r.answers(r.run(), "")
	r.wait(time.Second)
	r.want(2, "晨报", "没有文字答复")
}

// Feishu was out of reach while the task ran twice more.
func TestFeishuGetsOnlyTheLastOfWhatATaskFound(t *testing.T) {
	r := started(t)
	r.task(map[string]any{"report": "feishu"})
	r.online(false)
	r.answers(r.run(), "第一份")
	r.wait(time.Minute)
	r.answers(r.run(), "第二份")
	r.wait(time.Minute)
	r.online(true)
	r.wait(5 * time.Minute)
	r.want(1, "第二份")
	r.wait(5 * time.Minute)
	r.want(1)
}

// Where the answer goes is the owner's choice. A reminder comes to him by itself.
func TestTaskAnswersGoWhereTheOwnerWantsThem(t *testing.T) {
	for name, tc := range map[string]struct {
		fields map[string]any
		want   int
	}{
		"every hour":               {nil, 0},
		"once":                     {map[string]any{"kind": "once", "schedule_expr": "+1h"}, 1},
		"once, only on the page":   {map[string]any{"kind": "once", "schedule_expr": "+1h", "report": "web"}, 0},
		"every hour, on the phone": {map[string]any{"report": "feishu"}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := started(t)
			r.task(tc.fields)
			r.answers(r.run(), "都正常")
			r.wait(time.Minute)
			r.want(tc.want)
		})
	}
	t.Run("not what it found before he asked for it", func(t *testing.T) {
		r := started(t)
		id := r.task(nil)
		r.answers(r.run(), "旧的一份")
		if w := r.web("PATCH", "/api/v1/triggers/"+string(id), map[string]any{"report": "feishu"}); w.Code != http.StatusOK {
			t.Fatal(w.Body.String())
		}
		r.wait(time.Minute)
		r.want(0)
		r.answers(r.run(), "新的一份")
		r.wait(time.Minute)
		r.want(1, "新的一份")
	})
}

// A task that never began has no conversation that says so.
func TestFeishuSaysATaskDidNotRun(t *testing.T) {
	r := started(t)
	if err := r.h.store.UpsertNode(t.Context(), domain.Node{ID: "nod_mini", Name: "mini"}); err != nil {
		t.Fatal(err)
	}
	pid := project(t, r.h, "值班", store.ProjectFolder{NodeID: "nod_test", Path: "/work/oncall"})
	id := r.task(map[string]any{"project_id": pid, "target_node": "TestNode"})
	// Then the project moves to another computer.
	if _, err := r.h.store.SaveProject(t.Context(), store.Project{ID: pid, Name: "值班", Folders: []store.ProjectFolder{{NodeID: "nod_mini", Path: "/work/oncall"}}}); err != nil {
		t.Fatal(err)
	}
	miss := func() {
		t.Helper()
		r.forward(time.Hour)
		if n := r.h.TickTriggers(t.Context()); n != 0 {
			t.Fatalf("%d tasks started", n)
		}
	}
	miss()
	r.wait(40 * time.Second)
	r.want(0)
	r.wait(10 * time.Second)
	r.want(1, "晨报", "没跑成", "没有「值班」的目录", "mini", "automations")
	if card := r.cards()[0]; strings.Contains(card, "%s") {
		t.Errorf("%s", card)
	}
	owner := func() (out []ProgressItem) {
		p, err := r.h.progress(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range p.Owner {
			if it.Trigger == id {
				out = append(out, it)
			}
		}
		return out
	}
	if got := owner(); len(got) != 1 || !strings.Contains(got[0].Title, "晨报") || !strings.Contains(got[0].Detail, "没有「值班」的目录") {
		t.Fatalf("waiting for the owner: %+v", got)
	}
	r.restart()
	miss()
	r.wait(time.Minute)
	r.want(1) // once is enough while it is the same trouble
	miss()
	r.h.TickTriggers(t.Context())
	r.wait(time.Minute)
	r.want(2, "晨报", "已停用", "3 次")
	if got := must(r.h.store.GetTrigger(t.Context(), id)); got.Enabled {
		t.Fatal("still tried")
	}
	if w := r.web("PATCH", "/api/v1/triggers/"+string(id), map[string]any{"project_id": "", "enabled": true}); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if got := owner(); len(got) != 0 {
		t.Fatalf("put right and still listed: %+v", got)
	}
	r.answers(r.run(), "好了")
	r.wait(time.Minute)
	r.want(2)
}

// The computer was off for longer than a reminder is made up for.
func TestFeishuSaysAReminderWasMissed(t *testing.T) {
	r := started(t)
	conn := r.h.nodes.conn("nod_test")
	r.h.nodes.detachConn("nod_test", conn)
	r.task(map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "+1h"})
	r.forward(time.Hour)
	r.h.TickTriggers(t.Context())
	r.wait(time.Hour)
	r.want(0)
	r.forward(24 * time.Hour)
	r.h.TickTriggers(t.Context())
	r.wait(time.Minute)
	r.want(1, "交周报", "没跑成", "不在线", "重新定个时间")
}
