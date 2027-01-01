package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func ownerSees(t *testing.T, h *Hub, id domain.TriggerID) (out []ProgressItem) {
	t.Helper()
	p, err := h.progress(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	showNotices(t.Context(), h, p.Owner)
	for _, it := range p.Owner {
		if it.Trigger == id {
			out = append(out, it)
		}
	}
	return out
}

// Three times it could not even begin. Turned off for that it needs the owner more
// than before, and the page says what for and where.
func TestTaskThatCouldNotBeginStaysWithTheOwner(t *testing.T) {
	r := started(t)
	if err := r.h.store.UpsertNode(t.Context(), domain.Node{ID: "nod_mini", Name: "mini"}); err != nil {
		t.Fatal(err)
	}
	pid := project(t, r.h, "值班", store.ProjectFolder{NodeID: "nod_test", Path: "/work/oncall"})
	id := r.task(map[string]any{"project_id": pid, "target_node": "TestNode"})
	if _, err := r.h.store.SaveProject(t.Context(), store.Project{ID: pid, Name: "值班", Folders: []store.ProjectFolder{{NodeID: "nod_mini", Path: "/work/oncall"}}}); err != nil {
		t.Fatal(err)
	}
	for i := range triggerFailures {
		r.forward(time.Hour)
		r.h.TickTriggers(t.Context())
		r.h.TickTriggers(t.Context())
		r.wait(2 * time.Minute)
		got := ownerSees(t, r.h, id)
		if len(got) != 1 {
			t.Fatalf("after %d times: %+v", i+1, got)
		}
		raw, _ := json.Marshal(got[0])
		var row map[string]any
		_ = json.Unmarshal(raw, &row)
		if row["trigger_id"] != string(id) || row["trigger_name"] != "晨报" || row["path"] != "/automations" {
			t.Errorf("the page cannot link to it: %s", raw)
		}
		if n := got[0].Notice; n == nil || !strings.Contains(n.Text, "已发到飞书") {
			t.Errorf("after %d times the page says %+v though Feishu has it", i+1, n)
		}
	}
	if got := must(r.h.store.GetTrigger(t.Context(), id)); got.Enabled {
		t.Fatal("still tried")
	}
	if got := ownerSees(t, r.h, id)[0]; !strings.Contains(got.Detail, "已停用") || !strings.Contains(got.Detail, "没有「值班」的目录") {
		t.Errorf("%q", got.Detail)
	}
	r.want(2)
}

// The page is closed while the Hub still looks for a place for the run.
func TestRunBeginsThoughTheCallerLeft(t *testing.T) {
	h, _ := ownerDesk(t)
	slow := newStopDevice(t, h, "slow", func(d *stopDevice, _ *domain.Node) { d.looksUp = make(chan struct{}) })
	setTestNow(h, evening(0))
	pid := project(t, h, "值班", store.ProjectFolder{NodeID: slow.id, Path: "/work/oncall"})
	id := newTask(t, h, map[string]any{"project_id": pid, "coalesce_key": "nightly"})
	ctx, leave := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, _, err := h.FireTriggerByID(ctx, id)
		done <- err
	}()
	waitForCondition(t, 3*time.Second, func() bool { return slow.count(protocol.MethodNodeWorkdirInfo) > 0 }, "the device to be asked for the directory")
	leave()
	time.Sleep(50 * time.Millisecond)
	close(slow.looksUp)
	if err := <-done; err != nil {
		t.Errorf("gave up: %v", err)
	}
	slow.done(slow.dispatched(1))
	if n := clocked(t, h, evening(15)); n != 1 {
		t.Fatalf("%d runs when it was due", n)
	}
}

// Something else went wrong between taking the key and sending the turn.
func TestKeyThatWasOnlyReservedIsTakenOver(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	newTask(t, h, map[string]any{"coalesce_key": "nightly"})
	if ok, err := h.store.ReserveTrigger(t.Context(), "nightly", "trg_gone", true); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if n := clocked(t, h, evening(15)); n != 1 {
		t.Fatalf("%d runs: nobody but a restart of the Hub frees the key", n)
	}
	mac.dispatched(1)
}

// Wrong by more than a day for a moment, as after an empty battery.
func TestClockFarBehindDoesNotRepeatARun(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 20 * * *"})
	if n := clocked(t, h, evening(0)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	mac.done(mac.dispatched(1))
	clocked(t, h, evening(6).Add(-36*time.Hour))
	for _, minute := range []int{7, 8} {
		if n := clocked(t, h, evening(minute)); n != 0 {
			t.Fatal("again for eight o'clock")
		}
	}
	if got := listed(t, h, id); !got.NextRunAt.Equal(evening(0).AddDate(0, 0, 1)) || got.LastError != "" {
		t.Fatalf("next %s %q", got.NextRunAt, got.LastError)
	}
}

func TestClockFarAheadDoesNotEndAReminder(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "2026-12-25 20:00"})
	clocked(t, h, evening(0).AddDate(1, 0, 0))
	if got := listed(t, h, id); got.Enabled {
		t.Fatal("a year late and still on")
	}
	clocked(t, h, evening(1))
	if got := listed(t, h, id); !got.Enabled || got.LastError != "" {
		t.Fatalf("not on again: %q", got.LastError)
	}
	if n := clocked(t, h, evening(0).AddDate(0, 0, 2)); n != 1 {
		t.Fatalf("%d runs at its time", n)
	}
	mac.done(mac.dispatched(1))
	clocked(t, h, evening(1).AddDate(0, 0, 2))
	mac.noMore(1)
	if got := listed(t, h, id); got.Enabled {
		t.Fatal("on again after it ran")
	}
}

// A model tier or a device that is gone does not come back by waiting for it.
func TestTaskWithoutItsTierOrDeviceIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		fields map[string]any
		want   string
	}{
		"no such model tier": {map[string]any{"tier": "nope"}, "nope"},
		"no such device":     {map[string]any{"target_node": "gone"}, "gone"},
	} {
		t.Run(name, func(t *testing.T) {
			r := started(t)
			id := r.task(map[string]any{"kind": "cron", "schedule_expr": "0 * * * *"})
			if w := r.web("PATCH", "/api/v1/triggers/"+string(id), tc.fields); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
				t.Errorf("saved: %d %s", w.Code, w.Body)
			}
			body := map[string]any{"name": "晨报", "kind": "once", "schedule_expr": "+1h", "prompt": "写一份晨报", "enabled": true}
			for k, v := range tc.fields {
				body[k] = v
			}
			if w := r.web("POST", "/api/v1/triggers", body); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
				t.Errorf("created: %d %s", w.Code, w.Body)
			}
			// It was there when the task was saved.
			tr := must(r.h.store.GetTrigger(t.Context(), id))
			if tier, ok := tc.fields["tier"].(string); ok {
				tr.Tier = tier
			} else {
				tr.TargetNode = tc.fields["target_node"].(string)
			}
			if err := r.h.store.UpdateTrigger(t.Context(), tr); err != nil {
				t.Fatal(err)
			}
			for i := range triggerFailures {
				r.forward(time.Hour)
				r.h.TickTriggers(t.Context())
				got := must(r.h.store.GetTrigger(t.Context(), id))
				if !strings.Contains(got.LastError, tc.want) || got.State.Waits != "" {
					t.Fatalf("round %d: %q, waits for %q", i+1, got.LastError, got.State.Waits)
				}
			}
			r.h.TickTriggers(t.Context())
			if got := must(r.h.store.GetTrigger(t.Context(), id)); got.Enabled {
				t.Fatal("tried for good")
			}
		})
	}
}

// busy has every turn run a command that does not come to an end.
func (r *awayRig) busy() {
	r.Helper()
	live, err := r.h.store.LiveTurns(r.Context(), "")
	if err != nil || len(live) == 0 {
		r.Fatal(live, err)
	}
	for _, d := range live {
		if _, err = r.h.store.UpsertToolRun(r.Context(), domain.ToolRun{ThreadID: d.Item.ThreadID, SessionID: d.Item.SessionID, ID: "long", Kind: "command", Tool: "shell", Target: "make", Status: "running", StartedAt: time.Now()}); err != nil {
			r.Fatal(err)
		}
	}
}

// A run that shows nothing at all also keeps the next ones from beginning. That is one
// thing, and he hears of it once, whichever of the two comes first.
func TestOwnerHearsOnceOfARunThatHangs(t *testing.T) {
	for name, silentLater := range map[string]bool{"silent first": false, "in the way first": true} {
		t.Run(name, func(t *testing.T) {
			r := started(t)
			r.task(nil)
			for r.h.TickTriggers(t.Context()) == 0 {
				r.forward(5 * time.Minute)
			}
			words := "没动静"
			if silentLater {
				r.busy()
				words = "上一轮还没跑完"
			}
			pass := func(hours int) {
				for range hours {
					r.forward(55 * time.Minute)
					r.h.TickTriggers(t.Context())
					r.wait(5 * time.Minute)
				}
			}
			pass(5)
			r.want(1, "晨报", words, "停掉", "%2Fc%2F")
			if silentLater { // the command has ended, and nothing follows
				live, err := r.h.store.LiveTurns(t.Context(), "")
				if err != nil || len(live) != 1 {
					t.Fatal(live, err)
				}
				at := time.Now()
				if _, err = r.h.store.UpsertToolRun(t.Context(), domain.ToolRun{ThreadID: live[0].Item.ThreadID, SessionID: live[0].Item.SessionID, ID: "long", Kind: "command", Tool: "shell", Target: "make", Status: "ok", StartedAt: at, CompletedAt: &at}); err != nil {
					t.Fatal(err)
				}
				if runs, err := silentRuns(t.Context(), r.h); err != nil || len(runs) != 1 {
					t.Fatalf("%+v %v", runs, err)
				}
			}
			pass(8)
			r.want(1)
		})
	}
}

// Nothing tells a run that hangs from one that is slow. Once it has cost a few
// times the owner hears of it, and is led to the one that holds things up.
func TestOwnerHearsOfARunThatHoldsUpItsTask(t *testing.T) {
	for name, tc := range map[string]struct {
		fields map[string]any
		quiet  time.Duration // for so long nobody bothers him
		within time.Duration
	}{
		"every hour": {nil, 2 * time.Hour, 4 * time.Hour},
		"every day":  {map[string]any{"kind": "cron", "schedule_expr": "0 9 * * *"}, 24 * time.Hour, 49 * time.Hour},
		"every five minutes, done within the hour": {map[string]any{"schedule_expr": "5m"}, 50 * time.Minute, 90 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			r := started(t)
			id := r.task(tc.fields)
			for r.h.TickTriggers(t.Context()) == 0 {
				r.forward(5 * time.Minute)
			}
			r.busy()
			began := r.now()
			for r.now().Sub(began) < tc.within && len(r.cards()) == 0 {
				r.forward(5 * time.Minute)
				r.h.TickTriggers(t.Context())
				r.wait(time.Minute)
				r.forward(-time.Minute)
			}
			if got := r.now().Sub(began); got < tc.quiet {
				t.Errorf("told after %s", got)
			}
			r.want(1, "晨报", "没跑成", "上一轮还没跑完", "停掉", "%2Fc%2F")
			if got := ownerSees(t, r.h, id); len(got) != 1 || !strings.Contains(got[0].Detail, "上一轮还没跑完") || got[0].Thread == "" {
				t.Errorf("waiting for the owner: %+v", got)
			}
			for range 12 { // still the same run
				r.forward(time.Hour)
				r.h.TickTriggers(t.Context())
				r.wait(0)
			}
			r.want(1)
		})
	}
}

// A press of the button, or its last time, is still going when eight o'clock comes. The device drops
// off as that one ends. Eight o'clock is not lost with it.
func TestTimeThatCameDuringARunIsNotLost(t *testing.T) {
	for name, tc := range map[string]struct {
		key    string
		away   bool
		itself bool // it began by itself, not by hand
	}{"plain": {}, "with a key": {key: "nightly"}, "plain, device away": {away: true}, "with a key, device away": {key: "nightly", away: true}, "its last time": {itself: true}} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(-65))
			when, next := "0 20 * * *", evening(0).AddDate(0, 0, 1)
			if tc.itself {
				when, next = "0 * * * *", evening(60)
			}
			id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": when, "coalesce_key": tc.key})
			if tc.itself {
				clocked(t, h, evening(-60))
			} else {
				pressed(t, h, id)
			}
			cmd := mac.dispatched(1)
			for minute := range 3 {
				if n := clocked(t, h, evening(minute)); n != 0 {
					t.Fatalf("%d runs beside it", n)
				}
			}
			if got := listed(t, h, id); !strings.Contains(got.Waiting, "上一轮还没跑完") {
				t.Errorf("says %q while it waits", got.Waiting)
			}
			mac.done(cmd)
			settled(t, h, cmd.ThreadID)
			if tc.away {
				mac.away()
				if n := clocked(t, h, evening(4)); n != 0 {
					t.Fatalf("%d runs without a device", n)
				}
				if got := listed(t, h, id); !strings.Contains(got.Waiting, "不在线") {
					t.Errorf("says %q while the device is away", got.Waiting)
				}
				mac.connect()
			}
			clocked(t, h, evening(5))
			mac.done(mac.dispatched(2))
			settled(t, h, mac.dispatched(2).ThreadID)
			clocked(t, h, evening(6))
			mac.noMore(2)
			if got := listed(t, h, id); got.RunCount != 2 || !got.NextRunAt.Equal(next) {
				t.Errorf("runs=%d next=%s", got.RunCount, got.NextRunAt)
			}
		})
	}
}

// Pressed twice, and the device is away when it is the second one's turn.
func TestSecondPressThatCouldNotRunSaysSo(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 9 * * *", "coalesce_key": "nightly"})
	for i := range 2 {
		if _, skipped, err := h.FireTriggerByID(t.Context(), id); err != nil || skipped != (i == 1) {
			t.Fatalf("press %d: %v %v", i+1, skipped, err)
		}
	}
	cmd := mac.dispatched(1)
	mac.done(cmd)
	settled(t, h, cmd.ThreadID)
	mac.away()
	clocked(t, h, evening(1))
	if got := listed(t, h, id); !strings.Contains(got.LastError, "不在线") {
		t.Fatalf("says %q", got.LastError)
	}
}

// Yesterday's run is made up for a moment before today's is due. Both run, one
// after the other.
func TestMakingUpDoesNotCostTheNextTime(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 20 * * *"})
	mac.away()
	clocked(t, h, evening(0))
	mac.connect()
	tomorrow := func(minute int) time.Time { return evening(minute).AddDate(0, 0, 1) }
	if n := clocked(t, h, tomorrow(-5)); n != 1 {
		t.Fatalf("%d runs to make up for it", n)
	}
	for minute := range 3 {
		if n := clocked(t, h, tomorrow(minute)); n != 0 {
			t.Fatalf("%d runs beside it", n)
		}
	}
	mac.done(mac.dispatched(1))
	settled(t, h, mac.dispatched(1).ThreadID)
	if n := clocked(t, h, tomorrow(3)); n != 1 {
		t.Fatalf("%d runs for today", n)
	}
	mac.done(mac.dispatched(2))
	settled(t, h, mac.dispatched(2).ThreadID)
	if n := clocked(t, h, tomorrow(4)); n != 0 {
		t.Fatalf("%d more", n)
	}
	if got := listed(t, h, id); !got.NextRunAt.Equal(evening(0).AddDate(0, 0, 2)) {
		t.Errorf("next %s", got.NextRunAt)
	}
}

// Trying a task out says nothing about how it does by itself.
func TestTriesByHandDoNotTurnATaskOff(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	runs := 0
	fail := func() {
		t.Helper()
		runs++
		cmd := mac.dispatched(runs)
		mac.failed(cmd, domain.ErrAPI5xx)
		settled(t, h, cmd.ThreadID)
	}
	for range triggerFailures + 1 {
		if _, _, err := h.FireTriggerByID(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		fail()
	}
	clocked(t, h, evening(1))
	if got := listed(t, h, id); !got.Enabled {
		t.Fatalf("turned off: %q", got.LastError)
	}
	for i := range triggerFailures {
		if n := clocked(t, h, evening(15*(i+1))); n != 1 {
			t.Fatalf("%d runs", n)
		}
		fail()
	}
	clocked(t, h, evening(15*triggerFailures+1))
	got := listed(t, h, id)
	if got.Enabled || !strings.Contains(got.LastError, "3 次") {
		t.Fatalf("enabled=%v %q", got.Enabled, got.LastError)
	}
	// Tried again to see what is wrong: it is still off, and still for that reason.
	if _, _, err := h.FireTriggerByID(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	runs++
	mac.done(mac.dispatched(runs))
	if now := listed(t, h, id); now.Enabled || now.LastError != got.LastError {
		t.Errorf("enabled=%v %q", now.Enabled, now.LastError)
	}
	if _, code, said := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"enabled": true}); code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
	if now := listed(t, h, id); !now.Enabled || now.LastError != "" {
		t.Errorf("turned on: enabled=%v %q", now.Enabled, now.LastError)
	}
}

// What the Hub hands out can be put back as it is.
func TestTaskCanBePutBackAsItWasRead(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, map[string]any{"mode": "enqueue", "coalesce_key": "nightly"})
	clocked(t, h, evening(15))
	mac.done(mac.dispatched(1))
	mac.away()
	clocked(t, h, evening(30))
	before := listed(t, h, id)
	if before.Waiting == "" || before.LastRun == nil {
		t.Fatalf("%+v", before)
	}
	read := json.RawMessage(webCall(t, h, "GET", "/api/v1/triggers/"+string(id), nil, nil).Body.Bytes())
	if _, code, said := schedule(t, h, "PUT", "/"+string(id), read); code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
	if got := listed(t, h, id); got.RunCount != 1 || got.LastRun == nil || got.LastRun.Status != "done" || !got.NextRunAt.Equal(before.NextRunAt) || got.CoalesceKey != "nightly" || !got.Enabled {
		t.Errorf("%+v", got)
	}
	copied, code, said := schedule(t, h, "POST", "", read)
	if code != http.StatusOK || copied.ID == id || copied.RunCount != 0 || copied.LastRunAt != nil {
		t.Errorf("a copy: %d %s", code, said)
	}
	if _, code, said := schedule(t, h, "PUT", "/"+string(id), map[string]any{"waitng": ""}); code != http.StatusBadRequest || !strings.Contains(said, "waitng") {
		t.Errorf("a slip of the pen: %d %s", code, said)
	}
}

// Where the answer goes is settled when there is one.
func TestAnswerGoesWhereItIsWantedWhenItIsReady(t *testing.T) {
	r := started(t)
	id := r.task(nil)
	want := func(where string) {
		t.Helper()
		if w := r.web("PATCH", "/api/v1/triggers/"+string(id), map[string]any{"report": where}); w.Code != http.StatusOK {
			t.Fatal(w.Body.String())
		}
	}
	r.answers(r.run(), "第一份")
	res := r.run()
	want("feishu")
	r.answers(res, "第二份")
	r.wait(time.Minute)
	r.want(1, "第二份")
	res = r.run()
	want("web")
	r.answers(res, "第三份")
	r.wait(time.Minute)
	r.want(1)
	want("feishu")
	r.wait(time.Minute)
	r.want(1)
}

// The button was pressed twice, so the task goes off once more after this run. Once
// the owner turns it off or deletes it, it does not, whatever its time says.
func TestTaskTurnedOffDoesNotRunFromTheQueue(t *testing.T) {
	off := func(on ...bool) func(*testing.T, *Hub, domain.TriggerID) {
		return func(t *testing.T, h *Hub, id domain.TriggerID) {
			for _, enabled := range append([]bool{false}, on...) {
				if _, code, said := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"enabled": enabled}); code != http.StatusOK {
					t.Fatalf("%d %s", code, said)
				}
			}
		}
	}
	for kind, when := range map[string]map[string]any{
		"once":     {"kind": "once", "schedule_expr": "2026-12-23 20:00"},
		"daily":    {"kind": "cron", "schedule_expr": "0 20 * * *"},
		"interval": {"kind": "interval", "schedule_expr": "30m"},
	} {
		for how, tc := range map[string]struct {
			do   func(*testing.T, *Hub, domain.TriggerID)
			more int // runs after that
		}{
			"turned off":       {off(), 0},
			"off and on again": {off(true), 1},                                   // at its time, as usual
			"left alone":       {func(*testing.T, *Hub, domain.TriggerID) {}, 1}, // for its time and the button
			"deleted": {func(t *testing.T, h *Hub, id domain.TriggerID) {
				webCall(t, h, "DELETE", "/api/v1/triggers/"+string(id), nil, nil)
			}, 0},
			"off, first run ended": {off(), 0},
		} {
			t.Run(kind+"/"+how, func(t *testing.T) {
				h, mac := ownerDesk(t)
				setTestNow(h, evening(-30))
				when["coalesce_key"] = "nightly"
				id := newTask(t, h, when)
				setTestNow(h, evening(-5))
				for i := range 2 {
					if _, skipped, err := h.FireTriggerByID(t.Context(), id); err != nil || skipped != (i == 1) {
						t.Fatalf("press %d: %v %v", i+1, skipped, err)
					}
				}
				cmd := mac.dispatched(1)
				if how == "off, first run ended" { // but the next has not begun
					mac.done(cmd)
					settled(t, h, cmd.ThreadID)
				}
				setTestNow(h, evening(-2))
				tc.do(t, h, id)
				if how == "off and on again" && kind == "interval" {
					tc.more = 0 // it counts from when it was turned on
				}
				clocked(t, h, evening(0))
				if how != "off, first run ended" {
					mac.done(cmd)
					settled(t, h, cmd.ThreadID)
				}
				for minute := 1; minute < 10; minute++ {
					clocked(t, h, evening(minute))
					if n := mac.count(protocol.MethodDispatchCommand); n == 2 && minute < 5 {
						mac.done(mac.dispatched(2))
						settled(t, h, mac.dispatched(2).ThreadID)
					}
				}
				mac.noMore(1 + tc.more)
			})
		}
	}
}

// A reminder whose time is used up is off as well, but nobody turned it off. Pressed
// twice, it runs twice, as the page says.
func TestReminderThatIsOverStillRunsByHand(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	id := newTask(t, h, map[string]any{"kind": "once", "schedule_expr": "2026-12-23 20:00", "coalesce_key": "nightly"})
	clocked(t, h, evening(0))
	mac.done(mac.dispatched(1))
	settled(t, h, mac.dispatched(1).ThreadID)
	for range 2 {
		if _, _, err := h.FireTriggerByID(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	mac.done(mac.dispatched(2))
	settled(t, h, mac.dispatched(2).ThreadID)
	clocked(t, h, evening(1))
	mac.done(mac.dispatched(3))
	settled(t, h, mac.dispatched(3).ThreadID)
	clocked(t, h, evening(2))
	mac.noMore(3)
}

// It came due once more during the run that turned out to be its third failure.
func TestTaskThatFailedTooOftenDoesNotRunFromTheQueue(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, map[string]any{"coalesce_key": "nightly"})
	for i := range triggerFailures {
		clocked(t, h, evening(15*(i+1)))
		cmd := mac.dispatched(i + 1)
		if i == triggerFailures-1 {
			clocked(t, h, evening(15*(i+2)))
		}
		mac.failed(cmd, domain.ErrAPI5xx)
		settled(t, h, cmd.ThreadID)
	}
	for minute := range 3 {
		clocked(t, h, evening(15*(triggerFailures+1)+minute))
	}
	mac.noMore(triggerFailures)
	if got := listed(t, h, id); got.Enabled {
		t.Fatal("still on")
	}
}

// It came due while the only device had no room. Turned off before that changes it
// does not begin. One that is at work is not cut off.
func TestTaskTurnedOffDoesNotBeginOnceThereIsRoom(t *testing.T) {
	for how, method := range map[string]string{"turned off": "PATCH", "deleted": "DELETE"} {
		t.Run(how, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(-30))
			if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
				t.Fatal(err)
			}
			var ids []domain.TriggerID
			for range 2 {
				ids = append(ids, newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 20 * * *"}))
			}
			if n := clocked(t, h, evening(0)); n != 2 {
				t.Fatalf("%d runs", n)
			}
			first := mac.dispatched(1)
			mac.noMore(1)
			for _, id := range ids {
				if w := webCall(t, h, method, "/api/v1/triggers/"+string(id), map[string]any{"enabled": false}, nil); w.Code != http.StatusOK {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
			}
			if n := mac.count(protocol.MethodInterruptTurn); n != 0 {
				t.Errorf("cut off the one at work")
			}
			mac.done(first)
			settled(t, h, first.ThreadID)
			clocked(t, h, evening(1))
			mac.noMore(1)
			if th := mustThread(t, h, first.ThreadID); th.Status != "completed" {
				t.Errorf("the one at work ended as %s", th.Status)
			}
			if live, err := h.store.LiveTurns(t.Context(), ""); err != nil || len(live) != 0 {
				t.Errorf("still waits: %+v %v", live, err)
			}
		})
	}
}

// Two tasks take turns and the other one is at it for long. That it waits is no news
// before it has cost it a few times and an hour, and then it is named as the owner
// named it.
func TestOwnerHearsOfAnotherTaskThatHoldsUpThisOne(t *testing.T) {
	r := started(t)
	long := r.task(map[string]any{"name": "整理相册", "kind": "once", "schedule_expr": "+1000h", "coalesce_key": "nightly", "report": "web"})
	if _, _, err := r.h.FireTriggerByID(t.Context(), long); err != nil {
		t.Fatal(err)
	}
	r.busy()
	id := r.task(map[string]any{"schedule_expr": "5m", "coalesce_key": "nightly"})
	began := r.now()
	for r.now().Sub(began) < 90*time.Minute && len(r.cards()) == 0 {
		r.forward(5 * time.Minute)
		r.h.TickTriggers(t.Context())
		r.wait(time.Minute)
		r.forward(-time.Minute)
	}
	if got := r.now().Sub(began); got < time.Hour {
		t.Errorf("told after %s", got)
	}
	r.want(1, "晨报", "没跑成", "整理相册")
	got := listed(t, r.h, id)
	if said := r.cards()[0] + got.LastError + got.Waiting; strings.Contains(said, "合并键") || !strings.Contains(got.Waiting, "整理相册") {
		t.Errorf("the owner reads %s", said)
	}
}

// The key is changed while a run goes on. That run is still in the way of the next.
// If the button was pressed during it, the task goes off once more after it.
func TestChangingTheKeyDoesNotLetATaskRunBesideItself(t *testing.T) {
	for name, c := range map[string]struct {
		was, is string
		early   bool // the button was pressed before the change
	}{"another one": {"nightly", "weekly", false}, "another one, pressed before": {"nightly", "weekly", true}, "a first one": {"", "nightly", false}, "none any more": {"nightly", "", false}, "none any more, pressed before": {"nightly", "", true}} {
		for _, at := range []string{"15 20 * * *", "15,30 20 * * *"} {
			t.Run(name+" "+at, func(t *testing.T) {
				h, mac := ownerDesk(t)
				setTestNow(h, evening(0))
				id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": at, "coalesce_key": c.was})
				if n := clocked(t, h, evening(15)); n != 1 {
					t.Fatalf("%d runs", n)
				}
				press := func() (again bool) {
					t.Helper()
					var res struct{ Coalesced, Again bool }
					if w := webCall(t, h, "POST", "/api/v1/triggers/"+string(id)+"/fire", nil, nil); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &res) != nil || !res.Coalesced {
						t.Fatalf("%d %s", w.Code, w.Body)
					}
					return res.Again
				}
				again := c.early && press()
				if _, code, said := schedule(t, h, "PATCH", "/"+string(id), map[string]any{"coalesce_key": c.is}); code != http.StatusOK {
					t.Fatalf("%d %s", code, said)
				}
				if !c.early {
					again = press()
				}
				if again != (c.was != "") {
					t.Errorf("another run is promised: %v", again)
				}
				for _, minute := range []int{30, 31} {
					if n := clocked(t, h, evening(minute)); n != 0 {
						t.Fatalf("%d runs beside it", n)
					}
				}
				mac.noMore(1)
				runs := 1
				if again || at != "15 20 * * *" { // one is enough for both
					runs = 2
				}
				for n := 1; n <= runs; n++ {
					cmd := mac.dispatched(n)
					mac.done(cmd)
					settled(t, h, cmd.ThreadID)
					clocked(t, h, evening(31+n))
				}
				clocked(t, h, evening(40))
				mac.noMore(runs)
			})
		}
	}
}

// The key is changed while a run goes on. That run has the one it began with until it is
// over: others with that one wait for it, and those with the new one do not.
func TestRunHasTheKeyItBeganWith(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	ids := []domain.TriggerID{}
	for i, c := range []struct{ key, at string }{{"nightly", "5 20 * * *"}, {"nightly", "10 20 * * *"}, {"weekly", "15 20 * * *"}} {
		ids = append(ids, newTask(t, h, map[string]any{"name": fmt.Sprintf("任务 %d", i+1), "kind": "cron", "schedule_expr": c.at, "coalesce_key": c.key, "prompt": fmt.Sprintf("做第 %d 件", i+1)}))
	}
	clocked(t, h, evening(5))
	first := mac.dispatched(1)
	if _, code, said := schedule(t, h, "PATCH", "/"+string(ids[0]), map[string]any{"coalesce_key": "weekly"}); code != http.StatusOK {
		t.Fatalf("%d %s", code, said)
	}
	if n := clocked(t, h, evening(10)); n != 0 {
		t.Fatalf("%d runs beside the one that has its key", n)
	}
	if v := listed(t, h, ids[1]); !strings.Contains(v.Waiting, "任务 1") {
		t.Errorf("the one that waits says %q", v.Waiting)
	}
	if n := clocked(t, h, evening(15)); n != 1 || mac.dispatched(2).UserPrompt != "做第 3 件" {
		t.Fatalf("%d runs with the other key", n)
	}
	mac.done(first)
	settled(t, h, first.ThreadID)
	if n := clocked(t, h, evening(16)); n != 1 || mac.dispatched(3).UserPrompt != "做第 2 件" {
		t.Fatalf("%d runs after it", n)
	}
}

// Something of Alex's own is broken, over and over. That leaves nothing behind, no
// conversation in which nothing happened and no words nobody heard, and the owner does
// not read what a program says about it.
func TestRunThatCouldNotBeginLeavesNothingBehind(t *testing.T) {
	for name, c := range map[string]struct{ table, mode string }{
		"no session": {"sessions", ""}, "no turn": {"instructions", ""}, "not even a sentence": {"messages", ""},
		"no turn in its conversation": {"instructions", "enqueue"}, "no sentence in its conversation": {"messages", "enqueue"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			setTestNow(h, evening(0))
			id := newTask(t, h, map[string]any{"mode": c.mode})
			runs := 1
			if c.mode != "" {
				clocked(t, h, evening(15))
				first := mac.dispatched(runs)
				mac.done(first)
				settled(t, h, first.ThreadID)
				runs++
			}
			was := func() (out [5]any) {
				t.Helper()
				for i, what := range []string{"threads", "sessions", "messages", "messages_fts"} {
					out[i] = count(t, h, what)
				}
				var how string
				if err := h.store.Reader().QueryRow(`SELECT COALESCE((SELECT t.status||' '||t.slot_state||' '||s.status FROM threads t JOIN sessions s ON s.thread_id=t.id),'')`).Scan(&how); err != nil {
					t.Fatal(err)
				}
				out[4] = how
				return out
			}
			before := was()
			if _, err := h.store.Writer().Exec(`CREATE TRIGGER broken BEFORE INSERT ON ` + c.table + ` BEGIN SELECT RAISE(ABORT,'no rows in result set'); END`); err != nil {
				t.Fatal(err)
			}
			for second := range 6 {
				if n := clocked(t, h, evening(30).Add(time.Duration(10*second)*time.Second)); n != 0 {
					t.Fatalf("%d runs", n)
				}
			}
			byHand := webCall(t, h, "POST", "/api/v1/triggers/"+string(id)+"/fire", nil, nil)
			if byHand.Code == http.StatusOK {
				t.Fatal("it ran after all")
			}
			got := listed(t, h, id)
			for _, said := range []string{got.Waiting, byHand.Body.String()} {
				if !strings.Contains(said, "出错") || strings.Contains(said, "rows") || strings.Contains(strings.ToLower(said), "sql") {
					t.Errorf("the owner reads %q", said)
				}
			}
			if after := was(); after != before {
				t.Errorf("before %v, after %v", before, after)
			}
			if _, err := h.store.Writer().Exec(`DROP TRIGGER broken`); err != nil {
				t.Fatal(err)
			}
			if n := clocked(t, h, evening(32)); n != 1 {
				t.Fatalf("%d runs once that is mended", n)
			}
			mac.dispatched(runs)
		})
	}
}

// The button was pressed twice. When it is the second one's turn the owner talks in
// the conversation the task goes on in.
func TestSecondPressWaitsForTheConversation(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 9 * * *", "coalesce_key": "nightly", "mode": "enqueue"})
	for i := range 2 {
		if _, skipped, err := h.FireTriggerByID(t.Context(), id); err != nil || skipped != (i == 1) {
			t.Fatalf("press %d: %v %v", i+1, skipped, err)
		}
	}
	first := mac.dispatched(1)
	mac.done(first)
	settled(t, h, first.ThreadID)
	chat(t, h, "再看一眼磁盘", map[string]string{"thread_id": string(first.ThreadID)})
	said := mac.dispatched(2)
	for minute := 1; minute < 4; minute++ {
		clocked(t, h, evening(minute))
	}
	mac.noMore(2)
	if got := listed(t, h, id); got.LastError != "" {
		t.Errorf("given up: %q", got.LastError)
	}
	mac.done(said)
	settled(t, h, first.ThreadID)
	clocked(t, h, evening(5))
	if cmd := mac.dispatched(3); cmd.ThreadID != first.ThreadID {
		t.Error("ran elsewhere")
	}
	clocked(t, h, evening(6))
	mac.noMore(3)
}

// It is a task's turn, but it has to wait for its conversation. Another one with the
// same key does not wait for that as well.
func TestTaskThatCannotTakeItsTurnLetsTheOtherPass(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 9 * * *", "coalesce_key": "nightly", "mode": "enqueue"})
	newTask(t, h, map[string]any{"name": "备份", "kind": "cron", "schedule_expr": "5 20 * * *", "coalesce_key": "nightly", "prompt": "备份一次"})
	for range 2 {
		if _, _, err := h.FireTriggerByID(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	first := mac.dispatched(1)
	mac.done(first)
	settled(t, h, first.ThreadID)
	chat(t, h, "再看一眼磁盘", map[string]string{"thread_id": string(first.ThreadID)})
	said := mac.dispatched(2)
	clocked(t, h, evening(1))
	if n := clocked(t, h, evening(5)); n != 1 {
		t.Fatalf("%d runs of the other one", n)
	}
	backup := mac.dispatched(3)
	mac.done(said)
	settled(t, h, first.ThreadID)
	clocked(t, h, evening(6))
	mac.noMore(3)
	mac.done(backup)
	settled(t, h, backup.ThreadID)
	clocked(t, h, evening(7))
	if cmd := mac.dispatched(4); cmd.ThreadID != first.ThreadID {
		t.Error("ran elsewhere")
	}
}

// A press that waits its turn is not one that was passed over.
func TestPressThatWaitsIsNotCountedAsSkipped(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 9 * * *", "coalesce_key": "nightly"})
	for range 3 {
		if _, _, err := h.FireTriggerByID(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if got := listed(t, h, id); got.CoalescedCount != 0 {
		t.Errorf("says that %d were passed over", got.CoalescedCount)
	}
	mac.done(mac.dispatched(1))
	settled(t, h, mac.dispatched(1).ThreadID)
	clocked(t, h, evening(1))
	mac.dispatched(2)
}

// A reminder has one chance only. At a limit of every executor it tries again, in
// the same conversation, and the owner hears of it if that takes more than a day.
func TestReminderAtALimitTriesAgain(t *testing.T) {
	limited := func(t *testing.T) (*awayRig, domain.TriggerID, domain.ThreadID) {
		r := started(t)
		r.h.circuit.nowFn = r.now
		id := r.task(map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "+1h"})
		first := r.run()
		r.fail(first, domain.ErrRateLimit, "limit reached")
		settled(t, r.h, first.ThreadID)
		return r, id, first.ThreadID
	}
	// tick goes on for a while and lets every run it begins hit the limit again.
	tick := func(r *awayRig, thread domain.ThreadID, d time.Duration) (runs int) {
		r.Helper()
		for end := r.now().Add(d); r.now().Before(end); {
			r.forward(10 * time.Minute)
			if r.h.TickTriggers(r.Context()) == 1 {
				runs++
				list, err := r.h.store.ListSessionsByStatus(r.Context(), domain.SessionRunning)
				if err != nil || len(list) != 1 || list[0].ThreadID != thread {
					r.Fatalf("goes on in %+v %v, not in %s", list, err, thread)
				}
				r.fail(SendResult{SessionID: list[0].ID, ThreadID: thread}, domain.ErrRateLimit, "limit reached")
				settled(r.T, r.h, thread)
			}
			r.wait(time.Minute)
		}
		return runs
	}
	t.Run("and it works", func(t *testing.T) {
		r, id, thread := limited(t)
		if n := tick(r, thread, 3*time.Hour); n < 3 || n > 12 {
			t.Fatalf("tried %d more times in three hours", n)
		}
		for tick(r, thread, 10*time.Minute) == 0 {
			r.want(0)
		}
		if n := r.h.TickTriggers(t.Context()); n != 0 {
			t.Fatal("tried again at once")
		}
		if got := listed(t, r.h, id); !got.Enabled || !strings.Contains(got.Waiting, "额度") {
			t.Errorf("enabled=%v, waits for %q", got.Enabled, got.Waiting)
		}
		r.forward(30 * time.Minute)
		if n := r.h.TickTriggers(t.Context()); n != 1 {
			t.Fatalf("%d runs", n)
		}
		list := must(r.h.store.ListSessionsByStatus(t.Context(), domain.SessionRunning))
		r.answers(SendResult{SessionID: list[0].ID, ThreadID: thread}, "该交周报了")
		if got := listed(t, r.h, id); got.Enabled || got.LastError != "" || got.LastRun.Status != "done" {
			t.Errorf("%+v", got)
		}
		tick(r, thread, 2*time.Hour)
		r.want(1, "该交周报了")
	})
	t.Run("and it does not", func(t *testing.T) {
		r, id, thread := limited(t)
		tick(r, thread, 23*time.Hour)
		r.want(0)
		tick(r, thread, 3*time.Hour)
		r.want(1, "交周报", "额度", "重新定个时间")
		if card := r.cards()[0]; strings.Contains(card, "跑成功之前") || strings.Contains(card, "下一次") {
			t.Errorf("speaks of a next time: %s", card)
		}
		if got := listed(t, r.h, id); got.Enabled || got.LastError == "" {
			t.Errorf("%+v", got)
		}
		if n := tick(r, thread, 6*time.Hour); n != 0 {
			t.Errorf("tried %d more times", n)
		}
		r.want(1)
	})
	t.Run("the owner goes on with it himself", func(t *testing.T) {
		r, id, thread := limited(t)
		if n := tick(r, thread, 20*time.Minute); n == 0 {
			t.Fatal("not tried again")
		}
		r.h.TickTriggers(t.Context())
		if got := listed(t, r.h, id); !got.Enabled {
			t.Fatal("has given up")
		}
		r.forward(2 * time.Minute)
		chat(t, r.h, "继续", map[string]string{"thread_id": string(thread), "harness": ""})
		r.forward(time.Hour)
		if n := r.h.TickTriggers(t.Context()); n != 0 {
			t.Error("began beside him")
		}
		list := must(r.h.store.ListSessionsByStatus(t.Context(), domain.SessionRunning))
		r.answers(SendResult{SessionID: list[0].ID, ThreadID: thread}, "该交周报了")
		if n := tick(r, thread, 26*time.Hour); n != 0 {
			t.Errorf("tried %d times", n)
		}
		if got := listed(t, r.h, id); got.Enabled || got.Waiting != "" || got.LastError != "" {
			t.Errorf("%+v", got)
		}
		r.want(0)
	})
	t.Run("the owner deletes it", func(t *testing.T) {
		r, id, thread := limited(t)
		if w := r.web("DELETE", "/api/v1/triggers/"+string(id), nil); w.Code != http.StatusOK {
			t.Fatal(w.Body.String())
		}
		if n := tick(r, thread, 26*time.Hour); n != 0 {
			t.Errorf("tried %d times", n)
		}
		r.want(0)
	})
	t.Run("the owner turns it off", func(t *testing.T) {
		r, id, thread := limited(t)
		r.h.TickTriggers(t.Context())
		if w := r.web("PATCH", "/api/v1/triggers/"+string(id), map[string]any{"enabled": false}); w.Code != http.StatusOK {
			t.Fatal(w.Body.String())
		}
		if n := tick(r, thread, 26*time.Hour); n != 0 {
			t.Errorf("tried %d times", n)
		}
		r.want(0)
	})
	t.Run("it was only tried by hand", func(t *testing.T) {
		r := started(t)
		r.h.circuit.nowFn = r.now
		id := r.task(map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "+100h"})
		if _, _, err := r.h.FireTriggerByID(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		list := must(r.h.store.ListSessionsByStatus(t.Context(), domain.SessionRunning))
		r.fail(SendResult{SessionID: list[0].ID, ThreadID: list[0].ThreadID}, domain.ErrRateLimit, "limit reached")
		settled(t, r.h, list[0].ThreadID)
		if n := tick(r, list[0].ThreadID, 2*time.Hour); n != 0 {
			t.Errorf("tried %d times ahead of its time", n)
		}
		r.want(1, "交周报", "额度")
		if card := r.cards()[0]; strings.Contains(card, "跑成功之前") {
			t.Errorf("speaks of the next times: %s", card)
		}
	})
}
