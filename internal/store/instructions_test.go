package store

import (
	"cmp"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestInstructionsMigrateOnceInFIFOOrder(t *testing.T) {
	ctx := t.Context()
	s, dir := openTestStore(t)
	mid := domain.MissionID("mis_legacy")
	_, _, err := s.CreateMission(ctx, domain.Mission{ID: mid, AgentID: "owner", Title: "legacy"}, "accept", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	old := []MissionMailboxItem{
		{ID: "mbx_z", MissionID: mid, Status: "done", Instruction: "old result", ReplyID: "msg_z"},
		{ID: "mbx_a", MissionID: mid, Status: "pending", Instruction: "new work", RequestID: "unique"},
	}
	raw, _ := json.Marshal(old)
	if _, err = s.writer.ExecContext(ctx, `DELETE FROM system_state WHERE key='instructions_migrated'`); err != nil {
		t.Fatal(err)
	}
	if err = s.SetSystemState(ctx, "mission_mailbox:"+string(mid), string(raw)); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "alex.db")
	for i := 0; i < 2; i++ {
		a, e := Open(ctx, db)
		if e != nil {
			t.Fatal(e)
		}
		items, e := a.ListMissionMailbox(ctx, mid)
		if e != nil || len(items) != 2 || items[0].ReplyID != "msg_z" || items[1].RequestID != "unique" {
			t.Fatalf("FIFO recovery: %+v %v", items, e)
		}
		if i == 0 {
			claimed, err := a.ClaimNextMissionMailboxItem(ctx, mid)
			if err != nil || claimed == nil || claimed.ID != "mbx_a" {
				t.Fatalf("claim: %v %v", claimed, err)
			}
		} else if items[1].Status != "in_flight" {
			t.Fatal("migration replayed stale data")
		}
		if err = a.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// What was taken back is not sent, whoever is just about to do that. On its way it
// cannot be taken back.
func TestAQueuedTurnCanBeTakenBackUntilItIsSent(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	for _, id := range []string{"cmd_back", "cmd_sent"} {
		if err := s.QueueDelivery(ctx, Delivery{Source: "chat", Payload: "{}", Item: MissionMailboxItem{ID: id, InputID: "msg_test", SessionID: "ses_test", NodeID: "nod_test", ThreadID: "thr_test"}}); err != nil {
			t.Fatal(err)
		}
	}
	if back, err := s.Unqueue(ctx, "cmd_back"); err != nil || !back {
		t.Fatal(back, err)
	}
	if err := s.ClaimDelivery(ctx, "cmd_back"); !errors.Is(err, ErrStopped) {
		t.Fatalf("sent all the same: %v", err)
	}
	if err := s.ClaimDelivery(ctx, "cmd_sent"); err != nil {
		t.Fatal(err)
	}
	if back, err := s.Unqueue(ctx, "cmd_sent"); err != nil || back {
		t.Fatal(back, err)
	}
}

func TestTriggerOverlapSurvivesReopenAndSettlesOnce(t *testing.T) {
	ctx := t.Context()
	s, dir := openTestStore(t)
	const key = "ci-development"
	if ok, e := s.ReserveTrigger(ctx, key, "first", true); !ok || e != nil {
		t.Fatal(ok, e)
	}
	turn := Delivery{Source: "chat", CoalesceKey: key, Payload: "unsent-only", Item: MissionMailboxItem{ID: "cmd_test", InputID: "msg_test", SessionID: "ses_test", NodeID: "nod_test", ThreadID: "thr_test"}}
	if err := s.QueueDelivery(ctx, turn); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimDelivery(ctx, turn.Item.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimDelivery(ctx, turn.Item.ID); err == nil {
		t.Fatal("double dispatch")
	}
	for _, tr := range []domain.TriggerID{"second", "third", "last"} {
		if ok, e := s.ReserveTrigger(ctx, key, tr, true); ok || e != nil {
			t.Fatal(ok, e)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	a, err := Open(ctx, filepath.Join(dir, "alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	if err = a.RecoverTriggerSlots(ctx); err != nil {
		t.Fatal(err)
	}
	if ready, err := a.TriggersInLine(ctx); err != nil || len(ready) != 0 {
		t.Fatal(ready, err)
	}
	open, err := a.OpenDeliveries(ctx)
	if err != nil || len(open) != 1 || open[0].Payload != "" || open[0].State != "sent" {
		t.Fatalf("unexpected %+v %v", open, err)
	}
	for range 2 {
		if err = a.SettleDelivery(ctx, turn.Item.ID, turn.Item.SessionID, "done"); err != nil {
			t.Fatal(err)
		}
	}
	if ready, e := a.TriggersInLine(ctx); len(ready) != 1 || ready[0] != (TriggerPlace{key, "last"}) || e != nil {
		t.Fatal(ready, e)
	}
	if err = a.LeaveLine(ctx, "last"); err != nil {
		t.Fatal(err)
	}
	if ok, e := a.ReserveTrigger(ctx, key, "next", true); !ok || e != nil {
		t.Fatal(ok, e)
	}
}

// Only a terminal that has the conversation is a reason to keep the words for it.
func TestATurnThatCannotLeaveIsTakenOverOnlyByATerminal(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	if _, err := s.CreateThread(ctx, domain.Thread{ID: "thr_test"}, ByOwner); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSession(ctx, domain.Session{ID: "ses_test", ThreadID: "thr_test", NodeID: "nod_test", Harness: domain.HarnessCC, Status: domain.SessionRunning}); err != nil {
		t.Fatal(err)
	}
	turn := Delivery{Source: "chat", Item: MissionMailboxItem{ID: "cmd_test", InputID: "msg_test", SessionID: "ses_test", NodeID: "nod_test", ThreadID: "thr_test"}}
	if err := s.QueueDelivery(ctx, turn); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Writer().ExecContext(ctx, `UPDATE instructions SET item=json_set(item,'$.status','failed') WHERE id='cmd_test'`); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimDelivery(ctx, "cmd_test"); err == nil || errors.Is(err, ErrStopped) {
		t.Fatalf("it had failed already: %v", err)
	}
	if err := s.UpdateSessionStatusOnly(ctx, "ses_test", domain.SessionDetachedExternal); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimDelivery(ctx, "cmd_test"); !errors.Is(err, ErrTakenOver) {
		t.Fatalf("in a terminal: %v", err)
	}
}

// Either the device gets a turn or its words wait: never both, and never neither.
func TestTurnIsKeptInsteadOfSent(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	const tid = domain.ThreadID("thr_test")
	for _, sent := range []bool{false, true} {
		turn := Delivery{Source: "chat", CoalesceKey: "ci", Item: MissionMailboxItem{ID: "cmd_test", InputID: "msg_test", SessionID: "ses_test", NodeID: "nod_test", ThreadID: tid}}
		if ok, err := s.ReserveTrigger(ctx, "ci", "first", true); !ok || err != nil {
			t.Fatal(ok, err)
		}
		_, err := s.AppendMessage(ctx, domain.Message{ID: turn.Item.InputID, ChatID: "chat", ThreadID: tid, SenderType: "user", Direction: "inbound", Content: "巡检"})
		if err = cmp.Or(err, s.QueueDelivery(ctx, turn)); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.ReserveTrigger(ctx, "ci", "second", true); ok || err != nil {
			t.Fatal(ok, err)
		}
		if sent {
			if err := s.ClaimDelivery(ctx, turn.Item.ID); err != nil {
				t.Fatal(err)
			}
		}
		f := Followup{ID: "flw_test", ThreadID: tid, Text: "巡检", Status: FollowupHeld, Message: turn.Item.InputID, Request: "{}"}
		if ok, err := s.KeepInstead(ctx, turn.Item.ID, f); ok == sent || err != nil {
			t.Fatal(ok, err)
		}
		msgs, e := s.ListMessages(ctx, tid, 10)
		kept, e2 := s.Followups(ctx, tid)
		next, e3 := s.TriggersInLine(ctx)
		if err := cmp.Or(e, e2, e3); err != nil {
			t.Fatal(err)
		}
		if goes := len(msgs) == 1 && len(kept) == 0 && len(next) == 0; goes != sent {
			t.Errorf("sent %v: %d messages, %d kept, %d next for the key", sent, len(msgs), len(kept), len(next))
		}
		if waits := len(msgs) == 0 && len(kept) == 1 && len(next) == 1 && s.ClaimDelivery(ctx, turn.Item.ID) != nil; waits == sent {
			t.Errorf("sent %v: %d messages, %d kept, %d next for the key", sent, len(msgs), len(kept), len(next))
		}
		f.Status = FollowupDropped
		if _, err := s.MoveFollowup(ctx, f, FollowupHeld); err != nil {
			t.Fatal(err)
		}
		if err := s.LeaveLine(ctx, "second"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRestoreNeverSendsUnclaimedChat(t *testing.T) {
	ctx := t.Context()
	s, dir := openTestStore(t)
	d := Delivery{Source: "chat", Payload: "private input", Item: MissionMailboxItem{ID: "cmd_test", InputID: "msg_test", SessionID: "ses_test", NodeID: "nod_test", ThreadID: "thr_test"}}
	if err := s.QueueDelivery(ctx, d); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "before.db")
	if err := s.Backup(ctx, file); err != nil {
		t.Fatal(err)
	}
	restored, err := Restore(ctx, file, filepath.Join(dir, "restored.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	list, err := restored.OpenDeliveries(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("open %+v %v", list, err)
	}
	if err = restored.ClaimDelivery(ctx, d.Item.ID); err == nil {
		t.Fatal("restored turn dispatched")
	}
}
