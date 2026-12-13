package domain

import "slices"

// ---------------------------------------------------------------------------
// 1. Matter FSM
// ---------------------------------------------------------------------------

// MatterState represents the lifecycle state of a Matter.
type MatterState string

// MatterState values define the Matter lifecycle.
const (
	MatterStateIntake          MatterState = "intake"
	MatterStateActive          MatterState = "active"
	MatterStateWaitingHuman    MatterState = "waiting_human"
	MatterStateWaitingExternal MatterState = "waiting_external"
	MatterStateVerifying       MatterState = "verifying"
	MatterStateDone            MatterState = "done"
	MatterStateCanceled        MatterState = "canceled"
)

var matterTransitions = map[MatterState][]MatterState{
	MatterStateIntake:          {MatterStateActive, MatterStateDone, MatterStateCanceled},
	MatterStateActive:          {MatterStateWaitingHuman, MatterStateWaitingExternal, MatterStateVerifying, MatterStateDone, MatterStateCanceled},
	MatterStateWaitingHuman:    {MatterStateActive, MatterStateWaitingExternal, MatterStateCanceled},
	MatterStateWaitingExternal: {MatterStateActive, MatterStateWaitingHuman, MatterStateVerifying, MatterStateCanceled},
	MatterStateVerifying:       {MatterStateActive, MatterStateWaitingHuman, MatterStateDone, MatterStateCanceled},
	MatterStateDone:            {},
	MatterStateCanceled:        {},
}

// IsValidMatterState reports whether s is one of the canonical Matter lifecycle states.
func IsValidMatterState(s MatterState) bool {
	_, ok := matterTransitions[s]
	return ok
}

// TransitionMatter validates an automated Matter FSM state transition.
func TransitionMatter(from, to MatterState) error {
	return checkTransition("matter", from, to, matterTransitions)
}

// MoveMatter validates an explicit human Kanban drag or reopen between canonical Matter states.
// Unlike TransitionMatter, humans may reorganize cards across any two valid states (including
// reopening done/canceled work back to active); callers remain responsible for canceling active
// Runs and open Gates when moving into done or canceled.
func MoveMatter(from, to MatterState) error {
	if !IsValidMatterState(from) || !IsValidMatterState(to) {
		return checkTransition("matter", from, to, matterTransitions)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 2. Step FSM
// ---------------------------------------------------------------------------

// StepState represents the lifecycle state of a planned Step inside a Matter.
type StepState string

// StepState values define the Step DAG lifecycle.
const (
	StepStatePending   StepState = "pending"
	StepStateReady     StepState = "ready"
	StepStateRunning   StepState = "running"
	StepStateBlocked   StepState = "blocked"
	StepStateSucceeded StepState = "succeeded"
	StepStateFailed    StepState = "failed"
	StepStateSkipped   StepState = "skipped"
	StepStateCanceled  StepState = "canceled"
)

var stepTransitions = map[StepState][]StepState{
	StepStatePending:   {StepStateReady, StepStateSkipped, StepStateCanceled},
	StepStateReady:     {StepStateRunning, StepStateSkipped, StepStateCanceled},
	StepStateRunning:   {StepStateBlocked, StepStateSucceeded, StepStateFailed, StepStateCanceled},
	StepStateBlocked:   {StepStateRunning, StepStateFailed, StepStateCanceled},
	StepStateSucceeded: {},
	StepStateFailed:    {StepStatePending, StepStateReady, StepStateCanceled},
	StepStateSkipped:   {},
	StepStateCanceled:  {StepStatePending, StepStateReady},
}

// TransitionStep validates a Step state transition.
func TransitionStep(from, to StepState) error {
	return checkTransition("step", from, to, stepTransitions)
}

// ---------------------------------------------------------------------------
// 3. Run FSM
// ---------------------------------------------------------------------------

// RunState represents the lifecycle state of a single execution attempt.
type RunState string

// RunState values define the Run attempt lifecycle.
const (
	RunStateQueued           RunState = "queued"
	RunStateDispatching      RunState = "dispatching"
	RunStateRunning          RunState = "running"
	RunStateAwaitingApproval RunState = "awaiting_approval"
	RunStateCancelling       RunState = "cancelling"
	RunStateSucceeded        RunState = "succeeded"
	RunStateFailedQuota      RunState = "failed_quota"
	RunStateFailedTransient  RunState = "failed_transient"
	RunStateFailedFatal      RunState = "failed_fatal"
	RunStateCanceled         RunState = "canceled"
	RunStateOutcomeUnknown   RunState = "outcome_unknown"
)

var runTransitions = map[RunState][]RunState{
	RunStateQueued:      {RunStateDispatching, RunStateCanceled},
	RunStateDispatching: {RunStateRunning, RunStateCancelling, RunStateFailedTransient, RunStateFailedFatal, RunStateOutcomeUnknown, RunStateCanceled},
	RunStateRunning: {
		RunStateAwaitingApproval,
		RunStateCancelling,
		RunStateSucceeded,
		RunStateFailedQuota,
		RunStateFailedTransient,
		RunStateFailedFatal,
		RunStateOutcomeUnknown,
	},
	RunStateAwaitingApproval: {
		RunStateRunning,
		RunStateCancelling,
		RunStateFailedQuota,
		RunStateFailedTransient,
		RunStateFailedFatal,
		RunStateCanceled,
		RunStateOutcomeUnknown,
	},
	RunStateCancelling: {
		RunStateCanceled,
		RunStateSucceeded,
		RunStateFailedQuota,
		RunStateFailedTransient,
		RunStateFailedFatal,
		RunStateOutcomeUnknown,
	},
	// outcome_unknown may ONLY transition out via Node Local Execution Journal reconciliation.
	RunStateOutcomeUnknown: {
		RunStateRunning,
		RunStateAwaitingApproval,
		RunStateSucceeded,
		RunStateFailedQuota,
		RunStateFailedTransient,
		RunStateFailedFatal,
		RunStateCanceled,
	},
	RunStateSucceeded:       {},
	RunStateFailedQuota:     {},
	RunStateFailedTransient: {},
	RunStateFailedFatal:     {},
	RunStateCanceled:        {},
}

// TransitionRun validates a Run state transition.
func TransitionRun(from, to RunState) error {
	return checkTransition("run", from, to, runTransitions)
}

// IsActiveRunState returns true when a Run occupies the single-active-run slot of its Step.
func IsActiveRunState(s RunState) bool {
	switch s {
	case RunStateQueued, RunStateDispatching, RunStateRunning, RunStateAwaitingApproval, RunStateCancelling, RunStateOutcomeUnknown:
		return true
	case RunStateSucceeded, RunStateFailedQuota, RunStateFailedTransient, RunStateFailedFatal, RunStateCanceled:
		return false
	default:
		return false
	}
}

// CanInjectRunMessage enforces the invariant that no external or parent input is injected
// while a Run is blocked awaiting human approval.
func CanInjectRunMessage(s RunState) error {
	if s == RunStateAwaitingApproval {
		return ErrAwaitingApproval
	}
	if s != RunStateRunning {
		return ErrConflict
	}
	return nil
}

// ---------------------------------------------------------------------------
// 4. Gate FSM
// ---------------------------------------------------------------------------

// GateState represents the lifecycle state of a human Gate.
type GateState string

// GateState values define the human Gate lifecycle.
const (
	GateStateOpen      GateState = "open"
	GateStateResolving GateState = "resolving"
	GateStateResolved  GateState = "resolved"
	GateStateExpired   GateState = "expired"
	GateStateCanceled  GateState = "canceled"
)

var gateTransitions = map[GateState][]GateState{
	GateStateOpen:      {GateStateResolving, GateStateExpired, GateStateCanceled},
	GateStateResolving: {GateStateResolved, GateStateOpen, GateStateCanceled},
	GateStateResolved:  {},
	GateStateExpired:   {},
	GateStateCanceled:  {},
}

// TransitionGate validates a Gate state transition.
func TransitionGate(from, to GateState) error {
	return checkTransition("gate", from, to, gateTransitions)
}

// ---------------------------------------------------------------------------
// 5. Node Connection FSM
// ---------------------------------------------------------------------------

// NodeState represents the connection and scheduling eligibility state of an execution Node.
type NodeState string

// NodeState values define the execution Node connection lifecycle.
const (
	NodeStateOffline     NodeState = "offline"
	NodeStateHandshaking NodeState = "handshaking"
	NodeStateReconciling NodeState = "reconciling"
	NodeStateOnline      NodeState = "online"
	NodeStateDraining    NodeState = "draining"
)

var nodeTransitions = map[NodeState][]NodeState{
	NodeStateOffline:     {NodeStateHandshaking},
	NodeStateHandshaking: {NodeStateReconciling, NodeStateOffline},
	NodeStateReconciling: {NodeStateOnline, NodeStateOffline},
	NodeStateOnline:      {NodeStateDraining, NodeStateOffline},
	NodeStateDraining:    {NodeStateOnline, NodeStateOffline},
}

// TransitionNode validates a Node connection state transition.
func TransitionNode(from, to NodeState) error {
	return checkTransition("node", from, to, nodeTransitions)
}

// CanScheduleOnNode enforces the invariant that new Runs are only dispatched to online Nodes.
func CanScheduleOnNode(s NodeState) bool {
	return s == NodeStateOnline
}

// ---------------------------------------------------------------------------
// 6. Harness Circuit Breaker FSM
// ---------------------------------------------------------------------------

// CircuitState represents the quota/rate-limit circuit breaker state of a harness instance.
type CircuitState string

// CircuitState values define the Harness circuit-breaker lifecycle.
const (
	CircuitStateHealthy        CircuitState = "healthy"
	CircuitStateRateLimited    CircuitState = "rate_limited"
	CircuitStateQuotaExhausted CircuitState = "quota_exhausted"
	CircuitStateHalfOpen       CircuitState = "half_open"
)

var circuitTransitions = map[CircuitState][]CircuitState{
	CircuitStateHealthy:        {CircuitStateRateLimited, CircuitStateQuotaExhausted},
	CircuitStateRateLimited:    {CircuitStateHalfOpen, CircuitStateQuotaExhausted, CircuitStateHealthy},
	CircuitStateQuotaExhausted: {CircuitStateHalfOpen, CircuitStateHealthy},
	CircuitStateHalfOpen:       {CircuitStateHealthy, CircuitStateRateLimited, CircuitStateQuotaExhausted},
}

// TransitionCircuit validates a Harness circuit-breaker state transition.
func TransitionCircuit(from, to CircuitState) error {
	return checkTransition("harness_circuit", from, to, circuitTransitions)
}

// ---------------------------------------------------------------------------
// 7. Outbox & Timer FSM
// ---------------------------------------------------------------------------

// OutboxState represents the lifecycle state of a transactional outbox task.
type OutboxState string

// OutboxState values define the transactional Outbox task lifecycle.
const (
	OutboxStateScheduled  OutboxState = "scheduled"
	OutboxStateLeased     OutboxState = "leased"
	OutboxStateFired      OutboxState = "fired"
	OutboxStateCanceled   OutboxState = "canceled"
	OutboxStateDeadLetter OutboxState = "dead_letter"
)

var outboxTransitions = map[OutboxState][]OutboxState{
	OutboxStateScheduled:  {OutboxStateLeased, OutboxStateCanceled},
	OutboxStateLeased:     {OutboxStateFired, OutboxStateScheduled, OutboxStateCanceled, OutboxStateDeadLetter},
	OutboxStateFired:      {},
	OutboxStateCanceled:   {},
	OutboxStateDeadLetter: {},
}

// TransitionOutbox validates an Outbox task state transition.
func TransitionOutbox(from, to OutboxState) error {
	return checkTransition("outbox", from, to, outboxTransitions)
}

// TimerState represents the lifecycle state of a persistent Reactor timer.
type TimerState string

// TimerState values define the Reactor persistent timer lifecycle.
const (
	TimerStateScheduled  TimerState = "scheduled"
	TimerStatePaused     TimerState = "paused"
	TimerStateLeased     TimerState = "leased"
	TimerStateFired      TimerState = "fired"
	TimerStateCanceled   TimerState = "canceled"
	TimerStateDeadLetter TimerState = "dead_letter"
)

var timerTransitions = map[TimerState][]TimerState{
	TimerStateScheduled:  {TimerStateLeased, TimerStateCanceled, TimerStatePaused},
	TimerStatePaused:     {TimerStateScheduled, TimerStateCanceled},
	TimerStateLeased:     {TimerStateFired, TimerStateScheduled, TimerStateCanceled, TimerStateDeadLetter},
	TimerStateFired:      {},
	TimerStateCanceled:   {},
	TimerStateDeadLetter: {},
}

// TransitionTimer validates a Timer state transition.
func TransitionTimer(from, to TimerState) error {
	return checkTransition("timer", from, to, timerTransitions)
}

// ---------------------------------------------------------------------------
// 8. Worktree Lease FSM
// ---------------------------------------------------------------------------

// WorktreeState represents the Node-side lifecycle of an isolated git worktree.
type WorktreeState string

// WorktreeState values define the Node-side git worktree lease lifecycle.
const (
	WorktreeStateCreating       WorktreeState = "creating"
	WorktreeStateActive         WorktreeState = "active"
	WorktreeStatePreservedDirty WorktreeState = "preserved_dirty"
	WorktreeStateReleasing      WorktreeState = "releasing"
	WorktreeStateCleaned        WorktreeState = "cleaned"
)

var worktreeTransitions = map[WorktreeState][]WorktreeState{
	WorktreeStateCreating:       {WorktreeStateActive, WorktreeStateReleasing},
	WorktreeStateActive:         {WorktreeStatePreservedDirty, WorktreeStateReleasing},
	WorktreeStatePreservedDirty: {WorktreeStateActive, WorktreeStateReleasing},
	WorktreeStateReleasing:      {WorktreeStateCleaned, WorktreeStatePreservedDirty},
	WorktreeStateCleaned:        {},
}

// TransitionWorktree validates a Worktree Lease state transition.
func TransitionWorktree(from, to WorktreeState) error {
	return checkTransition("worktree", from, to, worktreeTransitions)
}

func checkTransition[S ~string](entity string, from, to S, matrix map[S][]S) error {
	allowed, ok := matrix[from]
	if !ok || !slices.Contains(allowed, to) {
		return &TransitionError{
			Entity: entity,
			From:   string(from),
			To:     string(to),
		}
	}
	return nil
}
