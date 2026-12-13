package engine_test

import (
	"errors"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
)

func TestStallRearmsOnlyAfterAnotherQuietWindow(t *testing.T) {
	t.Parallel()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	st, svc := openThreadTestEngine(t)
	defer svc.Close()
	th, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: domain.SeedDefaultSpaceID, Title: "preview"})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{ThreadID: th.ID, Status: domain.TurnStatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	id := domain.NewID()
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{ID: id, ThreadID: th.ID, TurnID: turn.ID, NodeID: "node-1", State: domain.RunStateRunning}); err != nil {
		t.Fatal(err)
	}
	run, err := st.Runs().GetRun(ctx, scope, id)
	if err != nil {
		t.Fatal(err)
	}
	const delay = 10 * time.Minute
	now := run.UpdatedAt.Add(delay)
	svc.SetClock(func() time.Time { return now })
	open := func(s *engine.Service, r domain.Run, want bool) domain.Gate {
		t.Helper()
		gate, err := s.OpenStallGate(ctx, scope, r, now.Sub(r.UpdatedAt), delay)
		if want && err != nil || !want && !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("want gate %t at %v, got %v", want, now, err)
		}
		return gate
	}
	first := open(svc, run, true)
	now = now.Add(2 * time.Hour)
	open(svc, run, false)
	if _, err := svc.ResolveGate(ctx, scope, first.ID, "continue", ""); err != nil {
		t.Fatal(err)
	}
	restarted := engine.NewService(st, obs.NewMetrics())
	defer restarted.Close()
	restarted.SetClock(func() time.Time { return now })
	now = now.Add(delay - time.Nanosecond)
	open(restarted, run, false)
	now = now.Add(time.Nanosecond)
	second := open(restarted, run, true)
	if second.IdempotencyKey == first.IdempotencyKey {
		t.Fatal("continue did not rearm")
	}
	open(restarted, run, false)
	if _, err := restarted.ResolveGate(ctx, scope, second.ID, "continue", ""); err != nil {
		t.Fatal(err)
	}
	now = now.Add(delay / 2)
	if err := st.Runs().UpdateRunProgress(ctx, scope, id, domain.RunProgress{LastAckedSeq: 2, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(delay / 2)
	open(restarted, run, false)
	fresh, err := st.Runs().GetRun(ctx, scope, id)
	if err != nil {
		t.Fatal(err)
	}
	open(restarted, fresh, false)
	now = now.Add(delay / 2)
	open(restarted, fresh, true)
	gates, err := st.Gates().ListGatesByThread(ctx, scope, th.ID)
	if err != nil || len(gates) != 3 {
		t.Fatalf("got %d gates: %v", len(gates), err)
	}
}
