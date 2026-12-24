package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func waitForOwner(t *testing.T, h *Hub) []ProgressItem {
	t.Helper()
	return must(h.progress(t.Context())).Owner
}

// A task that was turned off after three failures has one row that says so, and he can
// put that away.
func TestTaskThatWasTurnedOffIsPutAway(t *testing.T) {
	r := started(t)
	r.task(nil)
	for range triggerFailures {
		r.fail(r.run(), domain.ErrAPI5xx, "no")
		r.wait(time.Minute)
	}
	r.h.TickTriggers(t.Context())
	r.wait(time.Minute)
	rows := waitForOwner(t, r.h)
	if len(rows) != 1 || rows[0].Trigger == "" {
		t.Fatalf("%+v", rows)
	}
	w := webCall(t, r.h, "POST", "/api/v1/progress/seen", map[string]string{"message_id": rows[0].Message}, nil)
	if rows = waitForOwner(t, r.h); w.Code != 200 || len(rows) != 0 {
		t.Fatalf("still there after %d %s: %+v", w.Code, w.Body, rows)
	}
}

// One run failed, and now the task cannot be sent at all. That is one row, about the
// latter. Once he has put it away, neither comes back.
func TestTaskThatCannotRunHasOneRow(t *testing.T) {
	r := started(t)
	pid := project(t, r.h, "值班", store.ProjectFolder{NodeID: "nod_test", Path: "/work/oncall"})
	r.task(map[string]any{"project_id": pid, "target_node": "TestNode"})
	r.fail(r.run(), domain.ErrAPI5xx, "no")
	r.wait(time.Minute)
	if rows := waitForOwner(t, r.h); len(rows) != 1 || rows[0].Thread == "" {
		t.Fatalf("after a run that failed: %+v", rows)
	}
	if err := r.h.store.UpsertNode(t.Context(), domain.Node{ID: "nod_mini", Name: "mini"}); err != nil {
		t.Fatal(err)
	}
	must(r.h.store.SaveProject(t.Context(), store.Project{ID: pid, Name: "值班", Folders: []store.ProjectFolder{{NodeID: "nod_mini", Path: "/work/oncall"}}}))
	r.forward(time.Hour)
	r.h.TickTriggers(t.Context())
	rows := waitForOwner(t, r.h)
	if len(rows) != 1 || rows[0].Path != "/automations" || !strings.Contains(rows[0].Detail, "没跑成") {
		t.Fatalf("after it could not be sent: %+v", rows)
	}
	cards := len(r.cards())
	if w := webCall(t, r.h, "POST", "/api/v1/progress/seen", map[string]string{"message_id": rows[0].Message}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.wait(time.Minute)
	if rows = waitForOwner(t, r.h); len(rows) != 0 || len(r.cards()) != cards {
		t.Errorf("he has seen it: %+v, and %d cards after %d", rows, len(r.cards()), cards)
	}
}

// A reminder that meets a limit is tried again, and nobody has to do anything about it.
// An account without credit needs the owner, now.
func TestReminderAtALimitIsNoNews(t *testing.T) {
	for class, news := range map[domain.ErrorClass]int{domain.ErrQuotaExhaust: 0, domain.ErrNoCredit: 1} {
		t.Run(string(class), func(t *testing.T) {
			r := started(t)
			r.h.circuit.nowFn = r.now
			id := r.task(map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "+1h"})
			first := r.run()
			r.fail(first, class, "no more")
			settled(t, r.h, first.ThreadID)
			r.wait(time.Minute)
			if rows := waitForOwner(t, r.h); len(rows) != news || len(r.cards()) != news {
				t.Errorf("%d cards, and %+v", len(r.cards()), rows)
			}
			r.h.TickTriggers(t.Context())
			if runs := must(r.h.store.TriggerRuns(t.Context(), id)); len(runs) != 2-news {
				t.Errorf("%d runs", len(runs))
			}
		})
	}
}

// The goal is closed after the task was looked at and before its words go out. Only the
// check at the exit sees that. The task is off all the same, and the owner is told once.
func TestGoalIsClosedOnTheWayOfItsTask(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(-30))
	goal := dutyGoal(t, h)
	id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "0 20 * * *", "mission_id": goal, "mode": "enqueue"})
	pressed(t, h, id)
	first := mac.dispatched(1)
	mac.done(first)
	settled(t, h, first.ThreadID)
	_, release := hold(t.Context(), h, first.ThreadID)
	setTestNow(h, evening(0))
	began := make(chan int)
	go func() { began <- h.TickTriggers(t.Context()) }()
	time.Sleep(300 * time.Millisecond) // it wants to go on in that conversation
	setGoal(t, h, goal, domain.MissionCompleted)
	release()
	if n := <-began; n != 0 {
		t.Errorf("%d runs", n)
	}
	mac.noMore(1)
	ended(t, h, id, evening(1), evening(5))
	if said := openThread(t, h, first.ThreadID).said(); strings.Count(said, "user:") != 1 {
		t.Errorf("something is left behind:\n%s", said)
	}
}
