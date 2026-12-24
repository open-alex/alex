package store

import (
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
	if ok, e := s.ReserveTrigger(ctx, key, "first"); !ok || e != nil {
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
		if ok, e := s.ReserveTrigger(ctx, key, tr); ok || e != nil {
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
	if k, _, err := a.TakeReadyTrigger(ctx); err != nil || k != "" {
		t.Fatal(k, err)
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
	if k, id, e := a.TakeReadyTrigger(ctx); k != key || id != "last" || e != nil {
		t.Fatal(k, id, e)
	}
	if k, _, e := a.TakeReadyTrigger(ctx); e != nil || k != "" {
		t.Fatal(k, e)
	}
	if err = a.ReleaseUnsentTrigger(ctx, key); err != nil {
		t.Fatal(err)
	}
	if ok, e := a.ReserveTrigger(ctx, key, "next"); !ok || e != nil {
		t.Fatal(ok, e)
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
