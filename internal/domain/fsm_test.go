package domain_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func verifyMatrix[S ~string](
	t *testing.T,
	all []S,
	allowed map[S][]S,
	fn func(from, to S) error,
) {
	t.Helper()
	for _, from := range all {
		for _, to := range all {
			wantAllowed := slices.Contains(allowed[from], to)
			err := fn(from, to)
			if wantAllowed && err != nil {
				t.Errorf("transition %q -> %q expected allowed, got error: %v", from, to, err)
			}
			if !wantAllowed {
				if err == nil {
					t.Errorf("transition %q -> %q expected error, got nil", from, to)
					continue
				}
				if !errors.Is(err, domain.ErrInvalidTransition) {
					t.Errorf("transition %q -> %q expected ErrInvalidTransition, got %v", from, to, err)
				}
				if _, ok := errors.AsType[*domain.TransitionError](err); !ok {
					t.Errorf("transition %q -> %q expected *TransitionError, got %T", from, to, err)
				}
			}
		}
	}
}

func TestMatterFSM(t *testing.T) {
	t.Parallel()
	all := []domain.MatterState{
		domain.MatterStateIntake,
		domain.MatterStateActive,
		domain.MatterStateWaitingHuman,
		domain.MatterStateWaitingExternal,
		domain.MatterStateVerifying,
		domain.MatterStateDone,
		domain.MatterStateCanceled,
	}
	allowed := map[domain.MatterState][]domain.MatterState{
		domain.MatterStateIntake:          {domain.MatterStateActive, domain.MatterStateDone, domain.MatterStateCanceled},
		domain.MatterStateActive:          {domain.MatterStateWaitingHuman, domain.MatterStateWaitingExternal, domain.MatterStateVerifying, domain.MatterStateDone, domain.MatterStateCanceled},
		domain.MatterStateWaitingHuman:    {domain.MatterStateActive, domain.MatterStateWaitingExternal, domain.MatterStateCanceled},
		domain.MatterStateWaitingExternal: {domain.MatterStateActive, domain.MatterStateWaitingHuman, domain.MatterStateVerifying, domain.MatterStateCanceled},
		domain.MatterStateVerifying:       {domain.MatterStateActive, domain.MatterStateWaitingHuman, domain.MatterStateDone, domain.MatterStateCanceled},
		domain.MatterStateDone:            {},
		domain.MatterStateCanceled:        {},
	}
	verifyMatrix(t, all, allowed, domain.TransitionMatter)
}

func TestStepFSM(t *testing.T) {
	t.Parallel()
	all := []domain.StepState{
		domain.StepStatePending,
		domain.StepStateReady,
		domain.StepStateRunning,
		domain.StepStateBlocked,
		domain.StepStateSucceeded,
		domain.StepStateFailed,
		domain.StepStateSkipped,
		domain.StepStateCanceled,
	}
	allowed := map[domain.StepState][]domain.StepState{
		domain.StepStatePending:   {domain.StepStateReady, domain.StepStateSkipped, domain.StepStateCanceled},
		domain.StepStateReady:     {domain.StepStateRunning, domain.StepStateSkipped, domain.StepStateCanceled},
		domain.StepStateRunning:   {domain.StepStateBlocked, domain.StepStateSucceeded, domain.StepStateFailed, domain.StepStateCanceled},
		domain.StepStateBlocked:   {domain.StepStateRunning, domain.StepStateFailed, domain.StepStateCanceled},
		domain.StepStateSucceeded: {},
		domain.StepStateFailed:    {domain.StepStatePending, domain.StepStateReady, domain.StepStateCanceled},
		domain.StepStateSkipped:   {},
		domain.StepStateCanceled:  {domain.StepStatePending, domain.StepStateReady},
	}
	verifyMatrix(t, all, allowed, domain.TransitionStep)
}

func TestRunFSM(t *testing.T) {
	t.Parallel()
	all := []domain.RunState{
		domain.RunStateQueued,
		domain.RunStateDispatching,
		domain.RunStateRunning,
		domain.RunStateAwaitingApproval,
		domain.RunStateCancelling,
		domain.RunStateSucceeded,
		domain.RunStateFailedQuota,
		domain.RunStateFailedTransient,
		domain.RunStateFailedFatal,
		domain.RunStateCanceled,
		domain.RunStateOutcomeUnknown,
	}
	allowed := map[domain.RunState][]domain.RunState{
		domain.RunStateQueued:      {domain.RunStateDispatching, domain.RunStateCanceled},
		domain.RunStateDispatching: {domain.RunStateRunning, domain.RunStateCancelling, domain.RunStateFailedTransient, domain.RunStateFailedFatal, domain.RunStateOutcomeUnknown, domain.RunStateCanceled},
		domain.RunStateRunning: {
			domain.RunStateAwaitingApproval,
			domain.RunStateCancelling,
			domain.RunStateSucceeded,
			domain.RunStateFailedQuota,
			domain.RunStateFailedTransient,
			domain.RunStateFailedFatal,
			domain.RunStateOutcomeUnknown,
		},
		domain.RunStateAwaitingApproval: {domain.RunStateRunning, domain.RunStateCancelling, domain.RunStateFailedQuota, domain.RunStateFailedTransient, domain.RunStateFailedFatal, domain.RunStateCanceled, domain.RunStateOutcomeUnknown},
		domain.RunStateCancelling:       {domain.RunStateCanceled, domain.RunStateSucceeded, domain.RunStateFailedQuota, domain.RunStateFailedTransient, domain.RunStateFailedFatal, domain.RunStateOutcomeUnknown},
		domain.RunStateOutcomeUnknown: {
			domain.RunStateRunning,
			domain.RunStateAwaitingApproval,
			domain.RunStateSucceeded,
			domain.RunStateFailedQuota,
			domain.RunStateFailedTransient,
			domain.RunStateFailedFatal,
			domain.RunStateCanceled,
		},
		domain.RunStateSucceeded:       {},
		domain.RunStateFailedQuota:     {},
		domain.RunStateFailedTransient: {},
		domain.RunStateFailedFatal:     {},
		domain.RunStateCanceled:        {},
	}
	verifyMatrix(t, all, allowed, domain.TransitionRun)
}

func TestGateFSM(t *testing.T) {
	t.Parallel()
	all := []domain.GateState{
		domain.GateStateOpen,
		domain.GateStateResolving,
		domain.GateStateResolved,
		domain.GateStateExpired,
		domain.GateStateCanceled,
	}
	allowed := map[domain.GateState][]domain.GateState{
		domain.GateStateOpen:      {domain.GateStateResolving, domain.GateStateExpired, domain.GateStateCanceled},
		domain.GateStateResolving: {domain.GateStateResolved, domain.GateStateOpen, domain.GateStateCanceled},
		domain.GateStateResolved:  {},
		domain.GateStateExpired:   {},
		domain.GateStateCanceled:  {},
	}
	verifyMatrix(t, all, allowed, domain.TransitionGate)
}

func TestNodeFSM(t *testing.T) {
	t.Parallel()
	all := []domain.NodeState{
		domain.NodeStateOffline,
		domain.NodeStateHandshaking,
		domain.NodeStateReconciling,
		domain.NodeStateOnline,
		domain.NodeStateDraining,
	}
	allowed := map[domain.NodeState][]domain.NodeState{
		domain.NodeStateOffline:     {domain.NodeStateHandshaking},
		domain.NodeStateHandshaking: {domain.NodeStateReconciling, domain.NodeStateOffline},
		domain.NodeStateReconciling: {domain.NodeStateOnline, domain.NodeStateOffline},
		domain.NodeStateOnline:      {domain.NodeStateDraining, domain.NodeStateOffline},
		domain.NodeStateDraining:    {domain.NodeStateOnline, domain.NodeStateOffline},
	}
	verifyMatrix(t, all, allowed, domain.TransitionNode)
}

func TestHarnessCircuitFSM(t *testing.T) {
	t.Parallel()
	all := []domain.CircuitState{
		domain.CircuitStateHealthy,
		domain.CircuitStateRateLimited,
		domain.CircuitStateQuotaExhausted,
		domain.CircuitStateHalfOpen,
	}
	allowed := map[domain.CircuitState][]domain.CircuitState{
		domain.CircuitStateHealthy:        {domain.CircuitStateRateLimited, domain.CircuitStateQuotaExhausted},
		domain.CircuitStateRateLimited:    {domain.CircuitStateHalfOpen, domain.CircuitStateQuotaExhausted, domain.CircuitStateHealthy},
		domain.CircuitStateQuotaExhausted: {domain.CircuitStateHalfOpen, domain.CircuitStateHealthy},
		domain.CircuitStateHalfOpen:       {domain.CircuitStateHealthy, domain.CircuitStateRateLimited, domain.CircuitStateQuotaExhausted},
	}
	verifyMatrix(t, all, allowed, domain.TransitionCircuit)
}

func TestOutboxAndTimerFSM(t *testing.T) {
	t.Parallel()
	outboxAll := []domain.OutboxState{
		domain.OutboxStateScheduled,
		domain.OutboxStateLeased,
		domain.OutboxStateFired,
		domain.OutboxStateCanceled,
		domain.OutboxStateDeadLetter,
	}
	outboxAllowed := map[domain.OutboxState][]domain.OutboxState{
		domain.OutboxStateScheduled:  {domain.OutboxStateLeased, domain.OutboxStateCanceled},
		domain.OutboxStateLeased:     {domain.OutboxStateFired, domain.OutboxStateScheduled, domain.OutboxStateCanceled, domain.OutboxStateDeadLetter},
		domain.OutboxStateFired:      {},
		domain.OutboxStateCanceled:   {},
		domain.OutboxStateDeadLetter: {},
	}
	verifyMatrix(t, outboxAll, outboxAllowed, domain.TransitionOutbox)

	timerAll := []domain.TimerState{
		domain.TimerStateScheduled,
		domain.TimerStatePaused,
		domain.TimerStateLeased,
		domain.TimerStateFired,
		domain.TimerStateCanceled,
		domain.TimerStateDeadLetter,
	}
	timerAllowed := map[domain.TimerState][]domain.TimerState{
		domain.TimerStateScheduled:  {domain.TimerStateLeased, domain.TimerStateCanceled, domain.TimerStatePaused},
		domain.TimerStatePaused:     {domain.TimerStateScheduled, domain.TimerStateCanceled},
		domain.TimerStateLeased:     {domain.TimerStateFired, domain.TimerStateScheduled, domain.TimerStateCanceled, domain.TimerStateDeadLetter},
		domain.TimerStateFired:      {},
		domain.TimerStateCanceled:   {},
		domain.TimerStateDeadLetter: {},
	}
	verifyMatrix(t, timerAll, timerAllowed, domain.TransitionTimer)
}

func TestWorktreeLeaseFSM(t *testing.T) {
	t.Parallel()
	all := []domain.WorktreeState{
		domain.WorktreeStateCreating,
		domain.WorktreeStateActive,
		domain.WorktreeStatePreservedDirty,
		domain.WorktreeStateReleasing,
		domain.WorktreeStateCleaned,
	}
	allowed := map[domain.WorktreeState][]domain.WorktreeState{
		domain.WorktreeStateCreating:       {domain.WorktreeStateActive, domain.WorktreeStateReleasing},
		domain.WorktreeStateActive:         {domain.WorktreeStatePreservedDirty, domain.WorktreeStateReleasing},
		domain.WorktreeStatePreservedDirty: {domain.WorktreeStateActive, domain.WorktreeStateReleasing},
		domain.WorktreeStateReleasing:      {domain.WorktreeStateCleaned, domain.WorktreeStatePreservedDirty},
		domain.WorktreeStateCleaned:        {},
	}
	verifyMatrix(t, all, allowed, domain.TransitionWorktree)
}

func TestCrossFSMInvariants(t *testing.T) {
	t.Parallel()

	// Node must be strictly online before accepting new runs.
	if !domain.CanScheduleOnNode(domain.NodeStateOnline) {
		t.Fatal("expected online node to be schedulable")
	}
	for _, s := range []domain.NodeState{domain.NodeStateOffline, domain.NodeStateHandshaking, domain.NodeStateReconciling, domain.NodeStateDraining} {
		if domain.CanScheduleOnNode(s) {
			t.Fatalf("node state %q must not accept new runs", s)
		}
	}

	// Awaiting approval blocks external/parent message injection.
	if err := domain.CanInjectRunMessage(domain.RunStateAwaitingApproval); !errors.Is(err, domain.ErrAwaitingApproval) {
		t.Fatalf("expected ErrAwaitingApproval, got %v", err)
	}
	if err := domain.CanInjectRunMessage(domain.RunStateRunning); err != nil {
		t.Fatalf("expected nil for running state, got %v", err)
	}

	// UUIDv7 ID generation sanity check.
	id1, id2 := domain.NewID(), domain.NewID()
	if id1 == "" || id1 == id2 {
		t.Fatalf("expected unique non-empty UUIDv7 IDs, got %q and %q", id1, id2)
	}
}
