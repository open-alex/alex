package store

import (
	"context"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func (s *Store) deskTurn(ctx context.Context, t *testing.T, id, status string) {
	t.Helper()
	if _, err := s.writer.ExecContext(ctx, `INSERT INTO instructions(id,source,item,delivery,updated_at) VALUES(?1,'chat',json_object('id',?1,'status',?2),'sent','')
 ON CONFLICT(id) DO UPDATE SET item=json_set(item,'$.status',?2)`, id, status); err != nil {
		t.Fatal(err)
	}
}

// ends has a turn end and lets go of what was in it.
func (s *Store) ends(t *testing.T, id, status string) []DeskEvent {
	t.Helper()
	s.deskTurn(t.Context(), t, id, status)
	over, err := s.DeskTurnsOver(t.Context())
	if err != nil || over[id] == "" {
		t.Fatalf("%s is not over: %v %v", id, over, err)
	}
	left, err := s.EndDeskTurn(t.Context(), id, over[id])
	if err != nil {
		t.Fatal(err)
	}
	return left
}

// What nobody settled is brought up once more, and then the owner hears of it. A turn
// that was cut short does not count.
func TestDeskEventsStayUntilTheyAreSettled(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	e, fresh, err := s.AddDeskEvent(ctx, DeskEvent{Key: DeskSaidKey("w-1"), Kind: DeskSaid, Text: "整理值班手册"})
	if err != nil || !fresh || e.State != DeskOpen {
		t.Fatalf("%+v %v %v", e, fresh, err)
	}
	if again, fresh, err := s.AddDeskEvent(ctx, DeskEvent{Key: DeskSaidKey("w-1"), Kind: DeskSaid, Text: "整理值班手册"}); err != nil || fresh || again.ID != e.ID {
		t.Fatalf("written down twice: %+v %v", again, err)
	}
	began, _, _ := s.AddDeskEvent(ctx, DeskEvent{Key: "began:1", Kind: DeskBegan, Text: "另开了一条"})
	carry := func(turn string, woken bool, ids ...string) {
		t.Helper()
		s.deskTurn(ctx, t, turn, "in_flight")
		if err := s.CarryDeskEvents(ctx, turn, ids, woken); err != nil {
			t.Fatal(err)
		}
		if over, err := s.DeskTurnsOver(ctx); err != nil || len(over) != 0 {
			t.Fatalf("over while it runs: %v %v", over, err)
		}
	}
	carry("t1", false, e.ID, began.ID)
	if left := s.ends(t, "t1", "interrupted"); left != nil {
		t.Fatalf("cut short: %+v", left)
	}
	carry("t2", false, e.ID, began.ID)
	if left := s.ends(t, "t2", "done"); left != nil {
		t.Fatalf("the first time: %+v", left)
	}
	if b, _ := s.DeskEventBy(ctx, began.ID); b.State != DeskSettled {
		t.Fatalf("what it only had to know is %s", b.State)
	}
	carry("t3", false, e.ID)
	if left := s.ends(t, "t3", "done"); len(left) != 1 || left[0].ID != e.ID || left[0].State != DeskUnhandled {
		t.Fatalf("the second time: %+v", left)
	}
	if moved, err := s.SettleDeskEvent(ctx, e.ID, DeskSettled, ""); err != nil || !moved {
		t.Fatalf("settled late: %v %v", moved, err)
	}
	if moved, _ := s.SettleDeskEvent(ctx, e.ID, DeskTodo, "再看"); moved {
		t.Fatal("settled twice")
	}

	put, _, _ := s.AddDeskEvent(ctx, DeskEvent{Key: DeskSaidKey("w-2"), Kind: DeskSaid, Text: "核对账单"})
	_, _ = s.SettleDeskEvent(ctx, put.ID, DeskTodo, "对到三月")
	carry("t4", true, put.ID)
	if left := s.ends(t, "t4", "interrupted"); left != nil {
		t.Fatalf("it had no time: %+v", left)
	}
	carry("t5", true, put.ID)
	_, _ = s.SettleDeskEvent(ctx, put.ID, DeskTodo, "还是三月")
	if left := s.ends(t, "t5", "done"); left != nil {
		t.Fatalf("woken once: %+v", left)
	}
	carry("t6", true, put.ID)
	if left := s.ends(t, "t6", "done"); len(left) != 1 || left[0].State != DeskWaiting {
		t.Fatalf("woken twice for nothing: %+v", left)
	}
}

// Work is handed out once for each piece of what was said, also when the turn that did
// so is told of it again.
func TestDeskTasksAreHandedOutOnce(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	one := DeskTask{Event: "evt_1", Part: 1, Title: "手册", Goal: "写好"}
	if _, fresh, err := s.ClaimDeskTask(ctx, one); err != nil || !fresh {
		t.Fatal(fresh, err)
	}
	if err := s.PlaceDeskTask(ctx, one); err != nil { // it came to nothing
		t.Fatal(err)
	}
	if _, fresh, _ := s.ClaimDeskTask(ctx, one); !fresh {
		t.Fatal("cannot be tried again")
	}
	one.Thread = domain.ThreadID("thr_1")
	if err := s.PlaceDeskTask(ctx, one); err != nil {
		t.Fatal(err)
	}
	if got, fresh, err := s.ClaimDeskTask(ctx, DeskTask{Event: "evt_1", Part: 1, Title: "别的说法", Goal: "写好"}); err != nil || fresh || got.Thread != "thr_1" || got.Title != "手册" {
		t.Fatalf("%+v %v %v", got, fresh, err)
	}
}
