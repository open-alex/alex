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
	begin := func(s *Store, id string, f *Firing) error {
		return s.QueueDelivery(t.Context(), Delivery{Source: "chat", Payload: "{}", Firing: f,
			Item: MissionMailboxItem{ID: "cmd_" + id, InputID: "msg_test", SessionID: "ses_test", NodeID: "nod_test", ThreadID: "thr_test"}})
	}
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
}

// Nobody saw how the run that holds a key ended. It does not hold it for good.
func TestKeyOfALostRunIsFree(t *testing.T) {
	for _, trailing := range []domain.TriggerID{"", "me", "another"} {
		t.Run(fmt.Sprintf("trailing %q", trailing), func(t *testing.T) {
			ctx := t.Context()
			s, _ := openTestStore(t)
			reserve := func(id domain.TriggerID, want bool) {
				t.Helper()
				if ok, err := s.ReserveTrigger(ctx, "ci", id, true); ok != want || err != nil {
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
			if ready, err := s.TriggersInLine(ctx); err != nil || len(ready) != 0 != (trailing == "another") || trailing == "another" && ready[0].Trigger != "another" {
				t.Fatalf("%+v %v", ready, err)
			}
		})
	}
}

// Two tasks share a key. Whoever has to wait gets his turn, also if the other one
// asks first when the key is free, and nobody waits who left.
func TestTasksTakeTurnsWithAKey(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	check := func(step string, ok, want bool, err error) {
		t.Helper()
		if ok != want || err != nil {
			t.Fatalf("%s: %v %v", step, ok, err)
		}
	}
	reserve := func(id domain.TriggerID, inLine, want bool) {
		t.Helper()
		ok, err := s.ReserveTrigger(ctx, "ci", id, inLine)
		check(string(id), ok, want, err)
	}
	next := func(want domain.TriggerID) {
		t.Helper()
		if ready, err := s.TriggersInLine(ctx); err != nil || len(ready) > 1 || len(ready) == 0 != (want == "") || want != "" && ready[0].Trigger != want {
			t.Fatalf("next is %+v, want %q %v", ready, want, err)
		}
	}
	run := func(n string) func() {
		t.Helper()
		turn := Delivery{Source: "chat", CoalesceKey: "ci", Payload: "{}", Item: MissionMailboxItem{ID: "cmd_" + n, InputID: "msg_test", SessionID: domain.SessionID("ses_" + n), NodeID: "nod_test", ThreadID: "thr_test"}}
		if err := s.QueueDelivery(ctx, turn); err != nil {
			t.Fatal(err)
		}
		return func() {
			if err := s.SettleDelivery(ctx, turn.Item.ID, turn.Item.SessionID, "done"); err != nil {
				t.Fatal(err)
			}
		}
	}
	reserve("a", true, true)
	end := run("1")
	reserve("c", false, false) // comes back by itself
	next("")
	reserve("b", true, false)
	end()
	reserve("a", true, false) // it is b's turn
	next("b")
	reserve("b", true, true)
	end = run("2")
	end()
	next("a")
	reserve("a", true, true) // which is not through yet when b asks again
	reserve("b", true, true)
	end = run("3")
	in, err := s.InLine(ctx, "ci", "a")
	check("a in line", in, true, err)
	if err := s.LeaveLine(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	in, err = s.InLine(ctx, "ci", "a")
	check("a in line after it left", in, false, err)
	reserve("a", false, false) // b goes on all the same
	end()
	next("")
	reserve("a", true, true)
	pass := func(id domain.TriggerID) {
		t.Helper()
		if err := s.LetPass(ctx, "ci", id); err != nil {
			t.Fatal(err)
		}
	}
	pass("a") // it cannot begin yet, and nobody else is there
	next("a")
	reserve("b", true, true) // so it does not hold up b
	end = run("4")
	end()
	next("a")
	reserve("b", true, false)
	pass("a")
	next("b")
	pass("b")
	next("a")
}

// Turns did not always say whose run they are, and an executor that took over began
// with a copy of the words, from "handoff". What the owner said in between is not the
// task's, nor is what only looks like it now.
func TestRunOfATaskIsOneWhoeverEndedIt(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	chat, err := s.UpsertChat(ctx, domain.Chat{Channel: "trigger", ExternalChatID: "trigger:trg_1"})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	turn := func(th domain.Thread, words domain.Message, status, reply string, run *Firing, from domain.SessionID) domain.SessionID {
		t.Helper()
		n++
		state := domain.SessionCompleted
		if status == "failed" {
			state = domain.SessionFailed
		}
		ses, err := s.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: "nod_test", Harness: domain.HarnessCC, Status: state})
		if err != nil {
			t.Fatal(err)
		}
		if status == "failed" {
			if _, err := s.AppendMessage(ctx, domain.Message{ChatID: chat.ID, ThreadID: th.ID, SessionID: ses.ID, SenderType: "system", Direction: "outbound", Content: "[error: " + reply + "] no"}); err != nil {
				t.Fatal(err)
			}
		}
		id := fmt.Sprintf("cmd_%d", n)
		if err := s.QueueDelivery(ctx, Delivery{Source: "chat", Payload: "{}", Firing: run, From: from, Item: MissionMailboxItem{ID: id, InputID: words.ID, SessionID: ses.ID, NodeID: "nod_test", ThreadID: th.ID, ReplyID: domain.MessageID(reply)}}); err != nil {
			t.Fatal(err)
		}
		if err := s.SettleDelivery(ctx, id, ses.ID, status); err != nil {
			t.Fatal(err)
		}
		return ses.ID
	}
	thread := func() domain.Thread {
		t.Helper()
		th, err := s.CreateThread(ctx, domain.Thread{ChatID: chat.ID, Title: "巡检"}, ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		return th
	}
	says := func(th domain.Thread, who string) domain.Message {
		t.Helper()
		m, err := s.AppendMessage(ctx, domain.Message{ChatID: chat.ID, ThreadID: th.ID, SenderType: "user", SenderID: who, Direction: "inbound", Content: "巡检服务"})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	old, now, other := thread(), thread(), thread()
	first := says(old, "trigger")
	turn(old, first, "failed", "rate_limit", nil, "")
	turn(old, says(old, "handoff"), "done", "msg_answer", nil, "")
	turn(old, says(old, "owner"), "failed", "api_5xx", nil, "")
	turn(old, says(old, "handoff"), "done", "msg_other", nil, "") // that was the owner's
	if _, err := s.writer.ExecContext(ctx, `DELETE FROM system_state WHERE key='task_runs_marked'`); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateInstructions(ctx); err != nil {
		t.Fatal(err)
	}
	second := says(now, "trigger")
	broken := turn(now, second, "failed", "rate_limit", &Firing{Trigger: "trg_1", Trial: true, Saved: true}, "")
	turn(now, second, "failed", "api_5xx", nil, broken)
	turn(other, says(other, "trigger"), "done", "msg_forged", nil, "")
	if err := s.migrateInstructions(ctx); err != nil { // it does that once
		t.Fatal(err)
	}
	runs, err := s.TriggerRuns(ctx, "trg_1")
	if err != nil || len(runs) != 2 {
		t.Fatalf("%+v %v", runs, err)
	}
	if r := runs[0]; r.Message != second.ID || !r.Trial || r.Status != "failed" || r.Failure != "[error: api_5xx] no" {
		t.Errorf("same words: %+v", r)
	}
	if r := runs[1]; r.Message != first.ID || r.Thread != old.ID || r.Status != "done" || r.Reply != "msg_answer" {
		t.Errorf("a copy of them: %+v", r)
	}
}

// Words that wait become a turn and the other way round, any number of times a second.
// Whoever looks finds them in one place or the other.
func TestTriggerPastMissesNothingOnItsWay(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	chat, err := s.UpsertChat(ctx, domain.Chat{Channel: "trigger", ExternalChatID: "trigger:trg_1"})
	if err != nil {
		t.Fatal(err)
	}
	th, err := s.CreateThread(ctx, domain.Thread{ChatID: chat.ID, Title: "巡检"}, ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	ses, err := s.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: "nod_test", Harness: domain.HarnessCC, Status: domain.SessionRunning})
	if err != nil {
		t.Fatal(err)
	}
	words, err := s.AppendMessage(ctx, domain.Message{ChatID: chat.ID, ThreadID: th.ID, SenderType: "user", SenderID: "trigger", Direction: "inbound", Content: "巡检服务"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.QueueDelivery(ctx, Delivery{Source: "chat", Payload: "{}", Firing: &Firing{Trigger: "trg_1", Trial: true, Saved: true, Message: words.ID}, Item: MissionMailboxItem{ID: "cmd_1", InputID: words.ID, SessionID: ses.ID, NodeID: "nod_test", ThreadID: th.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddFollowup(ctx, Followup{ID: "fol_1", ThreadID: th.ID, Status: FollowupSent, Request: `{"firing":{"trigger":"trg_1"}}`}); err != nil {
		t.Fatal(err)
	}
	stop, stopped := make(chan struct{}), make(chan error, 1)
	go func() {
		var err error
		for waits := true; err == nil; waits = !waits {
			select {
			case <-stop:
				stopped <- nil
				return
			default:
			}
			sentence, turn := FollowupHeld, "failed"
			if !waits {
				sentence, turn = FollowupSent, "in_flight"
			}
			_, err = s.writer.ExecContext(ctx, `UPDATE instructions SET item=json_set(item,'$.status',CASE id WHEN 'fol_1' THEN ? ELSE ? END) WHERE id IN ('fol_1','cmd_1')`, sentence, turn)
		}
		stopped <- err
	}()
	missed := 0
	for range 500 {
		past, err := s.TriggerPast(ctx, "trg_1")
		if err != nil {
			t.Fatal(err)
		}
		if len(past.Kept) == 0 && (len(past.Runs) == 0 || past.Runs[0].Status != "in_flight") {
			missed++
		}
	}
	close(stop)
	if err := <-stopped; err != nil || missed > 0 {
		t.Errorf("%d times it was in neither place, %v", missed, err)
	}
}

// What is to be put away has got on record after all, which only shows once the Hub is
// back. Then it is the run and stays, by whichever of its numbers it is known.
func TestPutAwayLeavesWhatIsOnRecord(t *testing.T) {
	for name, c := range map[string]struct {
		recorded, moved bool
		stays           int
	}{"lost": {stays: 0}, "on record": {recorded: true, stays: 1}, "taken over by another session": {recorded: true, moved: true, stays: 1}} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, _ := openTestStore(t)
			chat, err := s.UpsertChat(ctx, domain.Chat{Channel: "trigger", ExternalChatID: "trigger:trg_1"})
			if err != nil {
				t.Fatal(err)
			}
			th, err := s.CreateThread(ctx, domain.Thread{ChatID: chat.ID, Title: "巡检"}, ByOwner)
			if err != nil {
				t.Fatal(err)
			}
			ses, err := s.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: "nod_test", Harness: domain.HarnessCC, Status: domain.SessionRunning})
			if err != nil {
				t.Fatal(err)
			}
			m, err := s.AppendMessage(ctx, domain.Message{ChatID: chat.ID, ThreadID: th.ID, SessionID: ses.ID, SenderType: "user", SenderID: "trigger", Direction: "inbound", Content: "巡检服务"})
			if err != nil {
				t.Fatal(err)
			}
			left := domain.TriggerTraces{Thread: th.ID, New: true, Session: ses.ID, Message: m.ID}
			tr, err := s.CreateTrigger(ctx, domain.Trigger{ID: "trg_1", Kind: "event", State: domain.TriggerState{Left: left}})
			if err != nil {
				t.Fatal(err)
			}
			if c.recorded {
				if err := s.QueueDelivery(ctx, Delivery{Source: "chat", Payload: "{}", Firing: &Firing{Trigger: tr.ID, Trial: true, Message: m.ID}, Item: MissionMailboxItem{ID: "cmd_1", InputID: m.ID, SessionID: ses.ID, NodeID: "nod_test", ThreadID: th.ID}}); err != nil {
					t.Fatal(err)
				}
				if _, err := s.writer.ExecContext(ctx, `UPDATE triggers SET state_json=?`, packState(tr.State)); err != nil { // as it was read before
					t.Fatal(err)
				}
			}
			if c.moved {
				if _, err := s.writer.ExecContext(ctx, `UPDATE instructions SET item=json_set(item,'$.session_id','ses_other')`); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.PutAway(ctx, tr.ID, left); err != nil {
				t.Fatal(err)
			}
			for _, table := range []string{"threads", "sessions", "messages"} {
				var n int
				if err := s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil || n != c.stays {
					t.Errorf("%d %s %v", n, table, err)
				}
			}
			if tr, err = s.GetTrigger(ctx, tr.ID); err != nil || tr.State.Left != (domain.TriggerTraces{}) {
				t.Errorf("still to be put away: %+v %v", tr.State.Left, err)
			}
		})
	}
}
