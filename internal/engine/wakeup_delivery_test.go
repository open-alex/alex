package engine_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestWakeupDeliveryReplaysOnlyOnce(t *testing.T) {
	t.Parallel()
	for _, busy := range []bool{false, true} {
		t.Run(map[bool]string{false: "dispatch", true: "queue"}[busy], func(t *testing.T) {
			t.Parallel()
			st, eng := openThreadTestEngine(t)
			defer eng.Close()
			ctx, scope := t.Context(), domain.DefaultAuthScope()
			th, err := eng.EnsureMainThread(ctx, scope, eng.ResolveDefaultSpaceID(ctx, scope))
			if err != nil {
				t.Fatal(err)
			}
			if busy {
				if _, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{Prompt: "first", HarnessInstanceID: "agy"}); err != nil {
					t.Fatal(err)
				}
			}
			tm, err := eng.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{ThreadID: th.ID, DelaySeconds: 60, Prompt: "verify", HarnessInstanceID: "agy"})
			if err != nil {
				t.Fatal(err)
			}
			eng.SetClock(func() time.Time { return tm.FireAt })
			for range 2 {
				if err := eng.HandleThreadWakeupTimer(ctx, tm); err != nil {
					t.Fatal(err)
				}
			}
			runs, err := st.Runs().ListRunsByThread(ctx, scope, th.ID)
			if err != nil || len(runs) != 1 {
				t.Fatalf("runs = %d, err = %v", len(runs), err)
			}
			queue, err := st.Threads().ListQueuedThreadInbox(ctx, scope, th.ID, 10)
			if err != nil || len(queue) != map[bool]int{false: 0, true: 1}[busy] {
				t.Fatalf("queued = %d, err = %v", len(queue), err)
			}
			events, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{ThreadID: th.ID, Limit: 20})
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, e := range events {
				if e.Kind == "timer.wakeup.fired" {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("fired %d times", n)
			}
		})
	}
}

func TestBlockedWakeupReportsOnceToSourceWithoutRunning(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reason string
		approval     bool
	}{
		{"budget", "费用预算", false}, {"approval", "等待审批", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st, eng := openThreadTestEngine(t)
			defer eng.Close()
			ctx, scope := t.Context(), domain.DefaultAuthScope()
			th, err := eng.EnsureMainThread(ctx, scope, eng.ResolveDefaultSpaceID(ctx, scope))
			if err != nil {
				t.Fatal(err)
			}
			m, child, err := eng.PromoteThreadToMatter(ctx, scope, th.ID, engine.PromoteThreadInput{Title: "Check", Fork: true})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := eng.MoveMatter(ctx, scope, m.ID, domain.MatterStateActive, "start"); err != nil {
				t.Fatal(err)
			}
			tm, err := eng.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{ThreadID: child.ID, DelaySeconds: 60, Prompt: "private details", MarkWaitingExternal: true, HarnessInstanceID: "agy"})
			if err != nil {
				t.Fatal(err)
			}
			if tc.approval {
				if err := st.Matters().TransitionMatterState(ctx, scope, m.ID, domain.MatterStateWaitingExternal, domain.MatterStateWaitingHuman, time.Now()); err != nil {
					t.Fatal(err)
				}
			} else {
				eng.SetBudgetLimits(engine.BudgetLimits{MaxMatterCostUSD: 1})
				if err := st.Matters().AddMatterSpent(ctx, scope, m.ID, 2, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			eng.SetClock(func() time.Time { return tm.FireAt })
			for range 2 {
				if err := eng.HandleThreadWakeupTimer(ctx, tm); err != nil {
					t.Fatal(err)
				}
			}
			childTurns, err := st.Threads().ListTurnsByThread(ctx, scope, child.ID, 10)
			if err != nil || len(childTurns) > 0 {
				t.Fatalf("child turns=%d error=%v", len(childTurns), err)
			}
			turns, err := st.Threads().ListTurnsByThread(ctx, scope, th.ID, 10)
			if err != nil || len(turns) != 1 || turns[0].Origin != "system" || !strings.Contains(turns[0].AssistantText, tc.reason) || strings.Contains(turns[0].AssistantText, "private details") {
				t.Fatalf("unexpected receipt %+v %v", turns, err)
			}
			m, err = st.Matters().GetMatter(ctx, scope, m.ID)
			if err != nil || m.State == domain.MatterStateVerifying || m.State == domain.MatterStateActive {
				t.Fatalf("incorrect state %v err=%v", m.State, err)
			}
		})
	}
}

func TestWakeupScopeAndRecentReceipt(t *testing.T) {
	t.Parallel()
	st, eng := openThreadTestEngine(t)
	defer eng.Close()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	th, err := eng.EnsureMainThread(ctx, scope, eng.ResolveDefaultSpaceID(ctx, scope))
	if err != nil {
		t.Fatal(err)
	}
	in := engine.ScheduleWakeupInput{ThreadID: th.ID, SourceSpaceID: "unrelated", Prompt: "check", DelaySeconds: 60, ReadOnly: true, HarnessInstanceID: "agy"}
	if _, err := eng.ScheduleThreadWakeup(ctx, scope, in); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-space timer: %v", err)
	}
	in.SourceSpaceID = th.SpaceID
	for _, text := range []string{"first", "second"} {
		if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{ThreadID: th.ID, UserText: text, Status: domain.TurnStatusSucceeded}); err != nil {
			t.Fatal(err)
		}
	}
	tm, err := eng.ScheduleThreadWakeup(ctx, scope, in)
	if err != nil {
		t.Fatal(err)
	}
	eng.SetClock(func() time.Time { return tm.FireAt })
	if err := eng.HandleThreadWakeupTimer(ctx, tm); err != nil {
		t.Fatal(err)
	}
	turns, err := st.Threads().ListTurnsByThread(ctx, scope, th.ID, 2)
	if err != nil || len(turns) != 2 || turns[0].UserText != "second" || turns[1].Origin != "timer" {
		t.Fatalf("missing recent turn: %+v %v", turns, err)
	}
	run, err := st.Runs().GetRun(ctx, scope, turns[1].ActiveRunID)
	if err != nil || !run.ReadOnly {
		t.Fatalf("unexpected writable wakeup: %v", err)
	}
}

func TestWakeupCanceledAfterLeaseDoesNotDispatch(t *testing.T) {
	t.Parallel()
	st, eng := openThreadTestEngine(t)
	defer eng.Close()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	th, err := eng.EnsureMainThread(ctx, scope, eng.ResolveDefaultSpaceID(ctx, scope))
	if err != nil {
		t.Fatal(err)
	}
	tm, err := eng.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{ThreadID: th.ID, Prompt: "check", DelaySeconds: 60, HarnessInstanceID: "agy"})
	if err != nil {
		t.Fatal(err)
	}
	eng.SetClock(func() time.Time { return tm.FireAt })
	leased, err := st.Outbox().LeaseDueTimers(ctx, tm.FireAt, time.Minute, 1)
	if err != nil || len(leased) != 1 {
		t.Fatalf("lease: %v, got %d", err, len(leased))
	}
	if n, err := eng.CancelThreadTimers(ctx, scope, tm.ID, ""); err != nil || n != 1 {
		t.Fatalf("cancel: %v, got %d", err, n)
	}
	if err := eng.HandleThreadWakeupTimer(ctx, leased[0]); err != nil {
		t.Fatal(err)
	}
	turns, err := st.Threads().ListTurnsByThread(ctx, scope, th.ID, 1)
	if err != nil || len(turns) != 0 {
		t.Fatalf("canceled timer dispatched: %v %v", turns, err)
	}
}
