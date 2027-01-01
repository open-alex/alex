package hub

import (
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// A device that was updated or restarted by order had no trouble with its connection.
// One whose socket broke, or whose program ended by itself, did.
func TestOnlyUnwantedDisconnectsCount(t *testing.T) {
	first := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	for name, c := range map[string]struct {
		back func(d *stopDevice)
		want int
	}{
		"another build":     {func(d *stopDevice) { d.commit, d.started = "bbb", first.Add(time.Minute) }, 0},
		"the network broke": {func(*stopDevice) {}, 1},
		"ended by itself":   {func(d *stopDevice) { d.started = first.Add(time.Minute) }, 1},
		"restarted by order": {func(d *stopDevice) {
			run := &upgradeRun{since: first, view: domain.NodeUpgrade{Restart: true, State: domain.UpgradeRunning, Step: domain.UpgradeRestart}}
			if !d.h.upgrades.begin(d.id, run) {
				d.t.Fatal("no restart")
			}
			d.started = first.Add(time.Minute)
		}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			h.health.past = map[int64]healthPoint{}
			mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) { d.commit, d.started = "aaa", first })
			drops := func(at time.Time) int {
				collectHealth(t.Context(), h, at)
				return h.health.latest.Devices[0].Drops
			}
			now := time.Now()
			mac.drop()
			if n := drops(now); n != 1 {
				t.Fatalf("while it is away: %d", n)
			}
			c.back(mac)
			mac.connect()
			if n := drops(now); n != c.want {
				t.Fatalf("back again: %d, want %d", n, c.want)
			}
			// What is on record says the same after the Hub was restarted.
			saved, err := h.store.SystemStates(t.Context(), minutePrefix)
			if err != nil || len(saved) == 0 {
				t.Fatal(saved, err)
			}
			if n := drops(now.Add(time.Minute)); n != c.want {
				t.Fatalf("a minute later: %d, want %d", n, c.want)
			}
		})
	}
}

// The disconnect can lie in a minute that is over and on record, and an older one of the
// same device is none of it. Writing must not wait for the lock that timing a write takes.
func TestForgivenDisconnectIsTakenOffTheRecord(t *testing.T) {
	h := newTestHub(t)
	ctx, m := t.Context(), &h.health
	h.store.ObserveWriteWait(func(d time.Duration) { m.observe(writeWaitTime, d) })
	now := time.Now().Truncate(time.Minute)
	minute := now.Unix() / 60
	old, last := healthPoint{Minute: minute - 30, Drops: map[domain.NodeID]int{"mac": 1}}, healthPoint{Minute: minute - 3, Drops: map[domain.NodeID]int{"mac": 1, "box": 2}}
	m.past = map[int64]healthPoint{old.Minute: old, last.Minute: last}
	was := domain.Node{ID: "mac", Commit: "aaa", LastSeenAt: now.Add(-3 * time.Minute)}
	setTestNow(h, now)
	excuseRestart(h, was, store.NodeSince{}, protocol.NodeRegisterParams{Commit: "bbb"})
	excuseRestart(h, domain.Node{ID: "box", Commit: "aaa", LastSeenAt: now}, store.NodeSince{}, protocol.NodeRegisterParams{Commit: "bbb"}) // nothing was counted then
	done := make(chan struct{})
	go func() { m.forgive(ctx, h.store, minute); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stuck")
	}
	if m.past[old.Minute].Drops["mac"] != 1 || m.past[last.Minute].Drops["mac"] != 0 || m.past[last.Minute].Drops["box"] != 2 || last.Drops["mac"] != 1 {
		t.Fatalf("%+v, published %+v", m.past, last)
	}
	saved, err := h.store.SystemStates(ctx, minutePrefix)
	if err != nil || len(saved) != 1 {
		t.Fatal(saved, err)
	}
	// A computer that was started again, and a clock that was only put right.
	boot := now.Add(-time.Hour)
	for at, want := range map[time.Time]int{boot.Add(30 * time.Minute): 1, boot.Add(2 * time.Second): 0} {
		m.excused = nil
		excuseRestart(h, was, store.NodeSince{Computer: boot}, protocol.NodeRegisterParams{Commit: "aaa", BootedAt: at})
		if len(m.excused) != want {
			t.Errorf("booted at %s: %d", at, len(m.excused))
		}
	}
}

func scheduleState(t *testing.T, h *Hub) scheduleHealth {
	t.Helper()
	r := &healthReport{}
	sampleSchedules(t.Context(), h, h.now(), r)
	if len(r.Schedules) != 1 {
		t.Fatalf("%+v", r.Schedules)
	}
	return r.Schedules[0]
}

func dailyRun(t *testing.T) (*Hub, *stopDevice, protocol.DispatchCommandParams) {
	t.Helper()
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	newTask(t, h, map[string]any{"name": "每日清单", "kind": "cron", "schedule_expr": "0 20 * * *", "prompt": "列一份清单", "report": "web"})
	if n := clocked(t, h, evening(0)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	cmd := mac.dispatched(1)
	mac.begins(cmd)
	return h, mac, cmd
}

// A run that broke off is settled once it was tried again in its conversation and worked.
func TestScheduleIsWellAgainAfterARetry(t *testing.T) {
	h, mac, cmd := dailyRun(t)
	mac.failed(cmd, domain.ErrModel)
	if s := scheduleState(t, h); s.State != "failed" || s.Failures != 1 {
		t.Fatalf("after the failure: %+v", s)
	}
	chat(t, h, "重试", map[string]string{"thread_id": string(cmd.ThreadID)})
	again := mac.dispatched(2)
	mac.begins(again)
	if s := scheduleState(t, h); s.State != "failed" {
		t.Fatalf("still at it: %+v", s)
	}
	mac.answers(again, "清单在这里")
	if s := scheduleState(t, h); s.State != "done" || s.Failures != 0 {
		t.Fatalf("after the retry: %+v", s)
	}
}

// Nobody watches a scheduled task. After an hour without a sign the owner is told once,
// and nothing is stopped.
func TestSilentScheduleTellsTheOwner(t *testing.T) {
	h, mac, cmd := dailyRun(t)
	began := time.Now()
	h.startedAt = began.Add(-time.Hour)
	look := func(after time.Duration, want int) string {
		t.Helper()
		setTestNow(h, began.Add(after))
		list, err := silentNotices(t.Context(), h, time.Time{})
		if err != nil || len(list) != want {
			t.Fatalf("after %s: %+v %v", after, list, err)
		}
		if state := scheduleState(t, h).State; (state == "silent") != (want == 1) {
			t.Fatalf("after %s the page says %s", after, state)
		}
		if want == 0 {
			return ""
		}
		if list[0].thread != cmd.ThreadID || list[0].title != "定时任务「每日清单」" {
			t.Fatalf("%+v", list[0])
		}
		return list[0].id
	}
	n := &ownerNotices{hub: h}
	setTestNow(h, began)
	n.tick(t.Context())
	look(50*time.Minute, 0)
	checkDelay(t, h, cmd.ThreadID, "silent", false)
	id := look(70*time.Minute, 1)
	for range 2 {
		n.tick(t.Context())
	}
	var sent int
	if err := h.store.Reader().QueryRow(`SELECT count(*) FROM outbox WHERE idempotency_key=? AND status IN ('pending','sent')`, noticePrefix+id).Scan(&sent); err != nil || sent != 1 {
		t.Fatalf("%d notices %v", sent, err)
	}
	checkDelay(t, h, cmd.ThreadID, "silent", true)
	if later := look(3*time.Hour, 1); later != id {
		t.Errorf("told twice: %s, %s", id, later)
	}
	if list, err := silentNotices(t.Context(), h, began.Add(2*time.Hour)); err != nil || len(list) != 0 {
		t.Errorf("from before notices were switched on: %+v %v", list, err)
	}
	if mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Error("it was stopped")
	}
	// What he asked for himself is in front of him already.
	own := chat(t, h, "看一下", nil)
	if runs, err := silentRuns(t.Context(), h); err != nil || len(runs) != 1 || runs[0].turn.Item.ThreadID == own.ThreadID {
		t.Errorf("%+v %v", runs, err)
	}
}
