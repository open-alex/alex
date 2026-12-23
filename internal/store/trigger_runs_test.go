package store

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// What a task was due for is used up together with the turn it begins, or not at
// all. Two Hubs on one database, or one that dies in between, change nothing.
func TestOneRunUsesUpOneTime(t *testing.T) {
	due := time.Date(2026, 12, 23, 12, 0, 0, 500, time.UTC)
	for name, begin := range map[string]func(s *Store, id string, f *Firing) error{
		"a turn": func(s *Store, id string, f *Firing) error {
			return s.QueueDelivery(t.Context(), Delivery{Source: "chat", Payload: "{}", Firing: f,
				Item: MissionMailboxItem{ID: "cmd_" + id, InputID: "msg_test", SessionID: "ses_test", NodeID: "nod_test", ThreadID: "thr_test"}})
		},
		"words that wait": func(s *Store, id string, f *Firing) error {
			return s.AddFollowup(t.Context(), Followup{ID: "flw_" + id, ThreadID: "thr_test", Status: FollowupHeld, Request: "{}", Firing: f})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openTestStore(t)
			tr, err := s.CreateTrigger(t.Context(), domain.Trigger{AgentID: "agt_1", Kind: "cron", ScheduleExpr: "0 20 * * *", Enabled: true, NextRunAt: due,
				State: domain.TriggerState{Counted: 7, Waits: "mac 不在线", Fault: &domain.TriggerFault{Kind: "missed", First: due}}})
			if err != nil {
				t.Fatal(err)
			}
			firing := func() *Firing {
				return &Firing{Trigger: tr.ID, At: due.Add(time.Second), Due: due, Next: due.Add(24 * time.Hour)}
			}
			check := func(runs int, next time.Time, turns int) {
				t.Helper()
				got, err := s.GetTrigger(t.Context(), tr.ID)
				var n int
				_ = s.reader.QueryRow(`SELECT COUNT(*) FROM instructions`).Scan(&n)
				if err != nil || got.RunCount != runs || !got.NextRunAt.Equal(next) || n != turns {
					t.Fatalf("runs=%d next=%s turns=%d %v", got.RunCount, got.NextRunAt, n, err)
				}
			}
			f := firing()
			if err := begin(s, "1", f); err != nil || !f.Saved {
				t.Fatal(err, f.Saved)
			}
			check(1, due.Add(24*time.Hour), 1)
			got, _ := s.GetTrigger(t.Context(), tr.ID)
			if got.State.Fault != nil || got.State.Waits != "" || got.State.Counted != 7 || got.LastRunAt == nil || !got.LastRunAt.Equal(due.Add(time.Second)) {
				t.Fatalf("%+v at %v", got.State, got.LastRunAt)
			}
			f = firing()
			if err := begin(s, "2", f); !errors.Is(err, ErrNotDue) || f.Saved {
				t.Fatalf("the same time once more: %v", err)
			}
			check(1, due.Add(24*time.Hour), 1)
			f = firing()
			f.Due, f.Next = due.Add(24*time.Hour), due.Add(48*time.Hour)
			if err := begin(s, "1", f); err == nil || f.Saved {
				t.Fatal("saved over the first one")
			}
			check(1, due.Add(24*time.Hour), 1) // what could not be saved has used up nothing
			if err := begin(s, "3", &Firing{Trigger: tr.ID, At: due.Add(time.Minute)}); err != nil {
				t.Fatal(err)
			}
			check(2, due.Add(24*time.Hour), 2) // tried out in between
			tr = got
			tr.Enabled, tr.NextRunAt = false, due
			if err := s.UpdateTrigger(t.Context(), tr); err != nil {
				t.Fatal(err)
			}
			if err := begin(s, "4", firing()); !errors.Is(err, ErrNotDue) {
				t.Fatalf("ran though it was turned off: %v", err)
			}
			check(2, due, 2)
			tr.Enabled = true
			if err := s.UpdateTrigger(t.Context(), tr); err != nil {
				t.Fatal(err)
			}
			f = firing()
			f.Last = true
			if err := begin(s, "5", f); err != nil {
				t.Fatal(err)
			}
			check(3, due, 3)
			if got, _ := s.GetTrigger(t.Context(), tr.ID); got.Enabled {
				t.Fatal("a one-off is due again")
			}
		})
	}
}

// Nobody saw how the run that holds a key ended. It does not hold it for good.
func TestKeyOfALostRunIsFree(t *testing.T) {
	for _, trailing := range []domain.TriggerID{"", "me", "another"} {
		t.Run(fmt.Sprintf("trailing %q", trailing), func(t *testing.T) {
			ctx := t.Context()
			s, _ := openTestStore(t)
			reserve := func(id domain.TriggerID, want bool) {
				t.Helper()
				if ok, err := s.ReserveTrigger(ctx, "ci", id); ok != want || err != nil {
					t.Fatalf("%s: %v %v", id, ok, err)
				}
			}
			reserve("me", true)
			turn := Delivery{Source: "chat", CoalesceKey: "ci", Payload: "{}", Item: MissionMailboxItem{ID: "cmd_test", InputID: "msg_test", SessionID: "ses_test", NodeID: "nod_test", ThreadID: "thr_test"}}
			if err := s.QueueDelivery(ctx, turn); err != nil {
				t.Fatal(err)
			}
			if trailing != "" {
				reserve(trailing, false)
			}
			if _, err := s.writer.Exec(`UPDATE instructions SET item=json_set(item,'$.status','needs_review')`); err != nil {
				t.Fatal(err)
			}
			reserve("me", trailing != "another")
			if key, id, err := s.TakeReadyTrigger(ctx); err != nil || trailing == "another" && id != "another" || trailing != "another" && key != "" {
				t.Fatalf("%q %q %v", key, id, err)
			}
		})
	}
}
