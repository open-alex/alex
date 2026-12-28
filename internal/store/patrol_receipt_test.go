package store

import (
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestPatrolFailureCommandBinding(t *testing.T) {
	ctx := t.Context()
	s := newMatters(t)
	now := time.Now().UTC()
	m := failureReport(t, s.Store, s.chat("web", "main", "owner"), ByOwner, now)
	ask := func(id, attempt string, proved bool) domain.MessageID {
		t.Helper()
		input, err := s.AppendMessage(ctx, domain.Message{
			ChatID: m.ChatID, ThreadID: m.ThreadID, SenderType: "user", Direction: "inbound",
		})
		if err != nil {
			t.Fatal(err)
		}
		item := MissionMailboxItem{ID: id, CommandID: id, QuotaCommand: attempt, InputID: input.ID,
			NodeID: "mac", SessionID: m.SessionID, ThreadID: m.ThreadID, Proved: proved}
		if err = s.QueueDelivery(ctx, Delivery{Item: item, Source: "chat"}); err != nil {
			t.Fatal(err)
		}
		if err = s.ClaimDelivery(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err = s.SettleDelivery(ctx, id, m.SessionID, "failed"); err != nil {
			t.Fatal(err)
		}
		return input.ID
	}
	put := func(id domain.MessageID, instruction, wire string) {
		t.Helper()
		m.ID, m.CreatedAt = id, time.Now().UTC()
		if _, err := s.AppendCommandFailure(ctx, m, domain.ErrAPI5xx, FailureCommand{Instruction: instruction, Wire: wire}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(ids ...domain.MessageID) {
		t.Helper()
		reports, err := s.PatrolFailures(ctx, now, now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var got []domain.MessageID
		for _, f := range reports {
			got = append(got, f.MessageID)
		}
		if !slices.Equal(got, ids) {
			t.Fatalf("got %v, want %v", got, ids)
		}
	}
	first := ask("first", "", true)
	ask("unverified", "", false)
	put("late", "first", "first")
	put("legacy-unverified", "", "")
	ask("relayed", "new-attempt", true)
	put("stale", "relayed", "relayed")
	put("current", "relayed", "new-attempt")
	put("private", "unverified", "unverified")
	put("wrong", "first", "new-attempt")
	put("unknown", "nonexistent", "nonexistent")
	put("legacy", "", "")
	want("legacy", "current", "late")
	if _, err := s.Writer().ExecContext(ctx, "UPDATE messages SET recalled=1 WHERE id=?", first); err != nil {
		t.Fatal(err)
	}
	want("legacy", "current")
	// Losing the latest input must not fall back to an older verified one.
	ask("missing", "", true)
	if _, err := s.Writer().ExecContext(ctx, `UPDATE instructions SET item=json_remove(item,'$.input_message_id') WHERE id='missing'`); err != nil {
		t.Fatal(err)
	}
	put("no-input", "missing", "missing")
	put("legacy-no-input", "", "")
	want("legacy", "current")
}

func TestPatrolFailureFlagsPrivateFeishuForBindingCheck(t *testing.T) {
	s := newMatters(t)
	now := time.Now().UTC()
	m := failureReport(t, s.Store, s.chat("feishu", "main", "owner"), ByOwner, now)
	if _, err := s.AppendDeviceFailure(t.Context(), m, domain.ErrProtocol); err != nil {
		t.Fatal(err)
	}
	got, err := s.PatrolFailures(t.Context(), now, now.Add(time.Second))
	if err != nil || len(got) != 1 || !got[0].Feishu || got[0].ChatID != m.ChatID {
		t.Fatalf("missing binding check: %+v, %v", got, err)
	}
}
