package engine_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func closureFixture(t *testing.T, state domain.RunState) (*sqlite.Store, *engine.Service, domain.Matter, domain.Run) {
	t.Helper()
	st, svc := openThreadTestEngine(t)
	t.Cleanup(svc.Close)
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	m, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{Title: "close test", SpaceID: "studio"})
	if err != nil {
		t.Fatal(err)
	}
	m, err = svc.MoveMatter(ctx, scope, m.ID, domain.MatterStateActive, "start")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	step := domain.Step{ID: domain.NewID(), MatterID: m.ID, Name: "read", State: domain.StepStateRunning, CreatedAt: now, UpdatedAt: now}
	if err = st.Runs().CreateStep(ctx, scope, step); err != nil {
		t.Fatal(err)
	}
	r := domain.Run{ID: domain.NewID(), MatterID: m.ID, StepID: step.ID, NodeID: "node-1", State: state, CreatedAt: now, UpdatedAt: now}
	if state == domain.RunStateQueued {
		r.NodeID = ""
	}
	if err = st.Runs().CreateRun(ctx, scope, r); err != nil {
		t.Fatal(err)
	}
	return st, svc, m, r
}
func TestCloseMatterLifecycle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		state, want domain.RunState
		cancel      bool
	}{
		{"queued", domain.RunStateQueued, domain.RunStateCanceled, false},
		{"dispatching", domain.RunStateDispatching, domain.RunStateCancelling, false},
		{"running", domain.RunStateRunning, domain.RunStateCancelling, true},
		{"approval", domain.RunStateAwaitingApproval, domain.RunStateCancelling, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, s, m, r := closureFixture(t, tc.state)
			ctx, scope := t.Context(), domain.DefaultAuthScope()
			gate := domain.Gate{ID: domain.NewID(), MatterID: m.ID, ThreadID: m.ThreadID, SpaceID: m.SpaceID, RunID: r.ID, State: domain.GateStateOpen, Kind: domain.GateKindHumanQuestion, IdempotencyKey: domain.NewID()}
			if err := st.Gates().CreateGate(ctx, scope, gate); err != nil {
				t.Fatal(err)
			}
			closeIt := func() error {
				if tc.cancel {
					_, err := s.CancelMatter(ctx, scope, m.ID, "cancel")
					return err
				}
				_, err := s.MoveMatter(ctx, scope, m.ID, domain.MatterStateCanceled, "close")
				return err
			}
			for range 2 {
				if err := closeIt(); err != nil {
					t.Fatal(err)
				}
			}
			got, err := st.Runs().GetRun(ctx, scope, r.ID)
			if err != nil || got.State != tc.want {
				t.Fatalf("after close got %s want %s: %v", got.State, tc.want, err)
			}
			g, err := st.Gates().GetGate(ctx, scope, gate.ID)
			if err != nil || g.State != domain.GateStateCanceled || g.ChosenOption != "" {
				t.Fatalf("open gate left behind: %s %v", g.State, err)
			}
			if tc.want == domain.RunStateCancelling {
				if _, err := s.MoveMatter(ctx, scope, m.ID, domain.MatterStateActive, "reopen"); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("reopened before receipt %v", err)
				}
				if err := st.Runs().TransitionRunState(ctx, scope, r.ID, tc.want, domain.RunStateCanceled, domain.RunPatch{UpdatedAt: time.Now()}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.MoveMatter(ctx, scope, m.ID, domain.MatterStateActive, "reopen"); err != nil {
				t.Fatal(err)
			}
			jobs, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Hour), time.Minute, 100)
			if err != nil {
				t.Fatal(err)
			}
			var stops int
			for _, job := range jobs {
				if job.Topic == engine.OutboxTopicNodeCancelRun {
					stops++
				}
				if job.Topic == engine.OutboxTopicNodeStartRun {
					t.Fatal("unexpected new execution")
				}
			}
			if tc.want == domain.RunStateCancelling && stops != 1 || tc.want == domain.RunStateCanceled && stops != 0 {
				t.Fatalf("unexpected cancel count %d", stops)
			}
		})
	}
}

func TestCloseDoesNotReviveLeasedWakeup(t *testing.T) {
	t.Parallel()
	st, s, m, _ := closureFixture(t, domain.RunStateSucceeded)
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	other, err := s.EnsureMainThread(ctx, scope, m.SpaceID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{m.ThreadID, other.ID} {
		if _, err := s.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{ThreadID: id, Prompt: "read only", DelaySeconds: 60, CancelOnKey: "shared", ReadOnly: true}); err != nil {
			t.Fatal(err)
		}
	}
	timers, err := st.Outbox().LeaseDueTimers(ctx, time.Now().Add(2*time.Minute), time.Minute, 10)
	if err != nil || len(timers) != 2 {
		t.Fatalf("leases %d %v", len(timers), err)
	}
	if _, err := s.MoveMatter(ctx, scope, m.ID, domain.MatterStateCanceled, "stop"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MoveMatter(ctx, scope, m.ID, domain.MatterStateActive, "reopen"); err != nil {
		t.Fatal(err)
	}
	for _, tm := range timers {
		pending, err := st.Outbox().TimerPending(ctx, scope, tm.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !pending {
			if err := s.HandleThreadWakeupTimer(ctx, tm); err != nil {
				t.Fatal(err)
			}
		}
	}
	left, err := s.ListThreadTimers(ctx, scope, "")
	if err != nil || len(left) != 1 || left[0].Payload.ThreadID != other.ID {
		t.Fatalf("remaining timers=%d %v", len(left), err)
	}
	runs, err := st.Runs().ListRunsByMatter(ctx, scope, m.ID)
	if err != nil || len(runs) != 1 {
		t.Fatal("stale timer dispatched")
	}
}

type failingCloseStore struct{ domain.Store }
type failingCloseTx struct{ domain.Repos }
type failingCloseRuns struct{ domain.StepRunRepo }

func (st failingCloseStore) WithTx(ctx context.Context, fn func(context.Context, domain.Repos) error) error {
	return st.Store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error { return fn(ctx, failingCloseTx{tx}) })
}
func (tx failingCloseTx) Runs() domain.StepRunRepo { return failingCloseRuns{tx.Repos.Runs()} }
func (failingCloseRuns) TransitionStepState(context.Context, domain.AuthScope, string, domain.StepState, domain.StepState, time.Time) error {
	return domain.ErrConflict
}
func TestCloseRollbackAndOwnership(t *testing.T) {
	t.Parallel()
	st, s, m, r := closureFixture(t, domain.RunStateRunning)
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	other := scope
	other.UserID = "another"
	if _, err := s.CancelMatter(ctx, other, m.ID, "x"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("wrong owner %v", err)
	}
	bad := engine.NewService(failingCloseStore{st}, nil)
	defer bad.Close()
	if _, err := bad.MoveMatter(ctx, scope, m.ID, domain.MatterStateDone, "x"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("swallowed step failure: %v", err)
	}
	got, err := st.Matters().GetMatter(ctx, scope, m.ID)
	if err != nil || got.State != m.State {
		t.Fatal("partially closed")
	}
	run, err := st.Runs().GetRun(ctx, scope, r.ID)
	if err != nil || run.State != r.State {
		t.Fatal("run changed despite rollback")
	}
}

func TestStopRunDoesNotCloseMatterOrOtherApprovals(t *testing.T) {
	t.Parallel()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	st, s, m, r := closureFixture(t, domain.RunStateAwaitingApproval)
	for _, id := range []string{"this", "other"} {
		g := domain.Gate{ID: id, MatterID: m.ID, SpaceID: m.SpaceID, State: domain.GateStateOpen, Kind: domain.GateKindHumanQuestion, IdempotencyKey: id}
		if id == "this" {
			g.RunID = r.ID
		}
		if err := st.Gates().CreateGate(ctx, scope, g); err != nil {
			t.Fatal(err)
		}
	}
	hash := domain.NewID()
	if err := st.Auth().CreateAccessToken(ctx, domain.AccessTokenRecord{ID: domain.NewID(), TenantID: scope.TenantID, UserID: scope.UserID, TokenHash: hash, RunCapability: &domain.RunMCPCapability{RunID: r.ID, MatterID: m.ID}}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		got, err := s.CancelRun(ctx, scope, r.ID)
		if err != nil || got.State != domain.RunStateCancelling {
			t.Fatalf("stop: %s %v", got.State, err)
		}
	}
	tok, err := st.Auth().GetAccessTokenByHash(ctx, hash)
	if err != nil || tok.RevokedAt == nil {
		t.Fatalf("run grant still active: %v", err)
	}
	for id, want := range map[string]domain.GateState{"this": domain.GateStateCanceled, "other": domain.GateStateOpen} {
		got, err := st.Gates().GetGate(ctx, scope, id)
		if err != nil || got.State != want {
			t.Fatalf("%s approval=%s %v", id, got.State, err)
		}
	}
	got, err := st.Matters().GetMatter(ctx, scope, m.ID)
	if err != nil || got.State != domain.MatterStateActive {
		t.Fatal("stop closed matter")
	}
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Minute), time.Minute, 50)
	if err != nil {
		t.Fatal(err)
	}
	var stops int
	for _, job := range tasks {
		if job.Topic == engine.OutboxTopicNodeCancelRun {
			stops++
		}
	}
	if stops != 1 {
		t.Fatalf("stop commands=%d", stops)
	}
}
func TestCloseUnknownRequiresReconciliation(t *testing.T) {
	t.Parallel()
	st, s, m, r := closureFixture(t, domain.RunStateOutcomeUnknown)
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	if _, err := s.CancelRun(ctx, scope, r.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stop unknown %v", err)
	}
	if _, err := s.CancelMatter(ctx, scope, m.ID, "cancel"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("close unknown %v", err)
	}
	got, err := st.Matters().GetMatter(ctx, scope, m.ID)
	if err != nil || m.State != got.State {
		t.Fatal("partially closed")
	}
}
func TestClosedQueuedLeaseCannotBePromoted(t *testing.T) {
	t.Parallel()
	st, s, m, _ := closureFixture(t, domain.RunStateSucceeded)
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	other, err := s.CreateMatter(ctx, scope, engine.CreateMatterInput{Title: "leases", SpaceID: m.SpaceID})
	if err != nil {
		t.Fatal(err)
	}
	third, err := s.CreateMatter(ctx, scope, engine.CreateMatterInput{Title: "next", SpaceID: m.SpaceID})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{other.ID, m.ID, third.ID} {
		got, _, _, err := st.MergeQueue().EnqueueOrAcquire(ctx, scope, domain.MergeQueueEntry{MatterID: id, RepoDir: "demo", TargetBranch: "main"})
		if err != nil || got != (id == other.ID) {
			t.Fatalf("acquire=%v %v", got, err)
		}
	}
	if entry, found, err := st.MergeQueue().GetActiveByMatter(ctx, scope, m.ID); err != nil || !found || entry.State != domain.MergeQueueStateQueued {
		t.Fatal("missing queued waiter")
	}
	if _, err := s.CancelMatter(ctx, scope, m.ID, "stop"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.MergeQueue().GetActiveByMatter(ctx, scope, m.ID); err != nil || ok {
		t.Fatal("closed waiter kept a lease")
	}
	if _, ok, err := st.MergeQueue().GetActiveByMatter(ctx, scope, other.ID); err != nil || !ok {
		t.Fatal("unrelated holder lost a lease")
	}
	if entry, found, err := st.MergeQueue().GetActiveByMatter(ctx, scope, third.ID); err != nil || !found || entry.State != domain.MergeQueueStateQueued {
		t.Fatal("premature promotion")
	}
	if _, err := s.CancelMatter(ctx, scope, other.ID, "release"); err != nil {
		t.Fatal(err)
	}
	if entry, found, err := st.MergeQueue().GetActiveByMatter(ctx, scope, third.ID); err != nil || !found || entry.State != domain.MergeQueueStateActive {
		t.Fatal("next waiter not promoted")
	}
}

func TestOtherClosureEntrypoints(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"complete", "abort"} {
		t.Run(name, func(t *testing.T) {
			st, s, m, r := closureFixture(t, domain.RunStateRunning)
			ctx, scope := t.Context(), domain.DefaultAuthScope()
			if name == "complete" {
				if _, err := s.MoveMatter(ctx, scope, m.ID, domain.MatterStateVerifying, "review"); err != nil {
					t.Fatal(err)
				}
				result, err := s.CompleteMatter(ctx, scope, m.ID, "accepted")
				if err != nil || len(result.ContextPack.Progress.Completed) != 1 || result.ContextPack.Progress.Completed[0] != "accepted" {
					t.Fatalf("completion %v %v", result.ContextPack.Progress.Completed, err)
				}
			} else {
				g := domain.Gate{ID: domain.NewID(), MatterID: m.ID, SpaceID: m.SpaceID, State: domain.GateStateOpen, Kind: domain.GateKindHumanQuestion, IdempotencyKey: domain.NewID(), Options: []domain.GateOption{{ID: "abort"}}}
				if err := st.Gates().CreateGate(ctx, scope, g); err != nil {
					t.Fatal(err)
				}
				if _, err := s.ResolveGate(ctx, scope, g.ID, "abort", "stop"); err != nil {
					t.Fatal(err)
				}
			}
			got, err := st.Runs().GetRun(ctx, scope, r.ID)
			if err != nil || got.State != domain.RunStateCancelling {
				t.Fatalf("run %s %v", got.State, err)
			}
		})
	}
}
