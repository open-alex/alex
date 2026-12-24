package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// twoExecutors gives the model tier of the tasks a second one to go on with. One
// that failed is asked again when some time has passed on the clock of the test.
func twoExecutors(t *testing.T, h *Hub) {
	t.Helper()
	h.circuit.nowFn = h.now
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func settled(t *testing.T, h *Hub, tid domain.ThreadID) {
	t.Helper()
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), tid) }, "the run to be wound up")
}

// The first executor is out of quota and the second does the work. It is one run
// of the task: done, told, and out of the way of the next.
func TestTaskAnotherExecutorTookOverIsOneRun(t *testing.T) {
	for name, key := range map[string]string{"plain": "", "with a key": "nightly"} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			twoExecutors(t, h)
			n := &ownerNotices{hub: h}
			setTestNow(h, evening(0).AddDate(-1, 0, 0)) // what the store writes down is real time
			n.tick(t.Context())
			setTestNow(h, evening(-30))
			id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0,30 20 * * *", "report": "feishu", "coalesce_key": key})
			if n := clocked(t, h, evening(0)); n != 1 {
				t.Fatalf("%d runs", n)
			}
			mac.failed(mac.dispatched(1), domain.ErrRateLimit)
			second := mac.dispatched(2)
			if second.Harness != domain.HarnessFake {
				t.Fatalf("taken over by %s", second.Harness)
			}
			settledOld := func() bool { got := listed(t, h, id).LastRun; return got != nil && got.Status == "running" }
			waitForCondition(t, 3*time.Second, settledOld, "the page to say that it runs")
			if n := clocked(t, h, evening(30)); n != 0 {
				t.Fatalf("%d more beside it", n)
			}
			mac.noMore(2)
			mac.done(second)
			settled(t, h, second.ThreadID)
			setTestNow(h, evening(31))
			n.tick(t.Context())
			if got := listed(t, h, id).LastRun; got.Status != "done" || got.Thread != second.ThreadID {
				t.Errorf("last run: %+v", got)
			}
			var told int
			if err := h.store.Reader().QueryRow(`SELECT COUNT(*) FROM outbox WHERE idempotency_key LIKE 'notice-job-%'`).Scan(&told); err != nil || told != 1 {
				t.Errorf("%d answers for Feishu %v", told, err)
			}
			if n := clocked(t, h, evening(31)); n != 1 {
				t.Errorf("%d runs for half past eight once it was done", n)
			}
		})
	}
}

func TestFailuresOfWhoeverTookOverCount(t *testing.T) {
	h, mac := ownerDesk(t)
	twoExecutors(t, h)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	for i := range triggerFailures {
		if n := clocked(t, h, evening(15*(i+1))); n != 1 {
			t.Fatalf("%d runs, round %d", n, i)
		}
		first := mac.dispatched(2*i + 1)
		mac.failed(first, domain.ErrRateLimit)
		mac.failed(mac.dispatched(2*i+2), domain.ErrAPI5xx)
		settled(t, h, first.ThreadID)
	}
	clocked(t, h, evening(15*triggerFailures+1))
	if got := listed(t, h, id); got.Enabled || !strings.Contains(got.LastError, "模型服务出错") {
		t.Fatalf("enabled=%v %q", got.Enabled, got.LastError)
	}
}

// Nobody is left to go on with it. That is no mistake of the task: it stays on,
// tries again in the one conversation, and works once a limit is over. It did so
// before anybody asked, too.
func TestTaskWhoseExecutorsAreAllAtTheirLimit(t *testing.T) {
	h, mac := ownerDesk(t)
	twoExecutors(t, h)
	setTestNow(h, evening(0))
	id := newTask(t, h, nil)
	sent := 0
	var thread domain.ThreadID
	for i := range triggerFailures + 2 {
		if n := clocked(t, h, evening(15*(i+1))); n != 1 {
			t.Fatalf("%d runs, round %d", n, i)
		}
		sent++
		cmd := mac.dispatched(sent)
		if thread == "" {
			thread = cmd.ThreadID
		}
		if cmd.ThreadID != thread {
			t.Fatalf("round %d began another conversation", i)
		}
		mac.failed(cmd, domain.ErrRateLimit)
		time.Sleep(50 * time.Millisecond)
		if mac.count(protocol.MethodDispatchCommand) > sent {
			sent++
			mac.failed(mac.dispatched(sent), domain.ErrRateLimit)
		}
		settled(t, h, thread)
	}
	if sent < triggerFailures+3 {
		t.Fatalf("%d turns, the second executor was never asked", sent)
	}
	got := listed(t, h, id)
	if !got.Enabled || got.LastRun.Status != "failed" || !strings.Contains(got.LastRun.Words, "限流") {
		t.Fatalf("enabled=%v %+v", got.Enabled, got.LastRun)
	}
	if n := clocked(t, h, evening(90)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	mac.done(mac.dispatched(sent + 1))
	mac.noMore(sent + 1)
	if got = listed(t, h, id); !got.Enabled || got.LastRun.Status != "done" {
		t.Fatalf("enabled=%v %+v", got.Enabled, got.LastRun)
	}
}
