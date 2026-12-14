package reactor_test

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/reactor"
)

type fakeSupervisorStore struct {
	mu          sync.Mutex
	activeRuns  []domain.Run
	deadLetters int64
	nodes       []domain.Node
	health      []domain.HarnessHealth
	events      []domain.Event
}

func (f *fakeSupervisorStore) WithTx(ctx context.Context, fn func(context.Context, domain.Repos) error) error {
	return fn(ctx, f)
}
func (f *fakeSupervisorStore) Goals() domain.GoalRepo                     { return nil }
func (f *fakeSupervisorStore) Threads() domain.ThreadRepo                 { return nil }
func (f *fakeSupervisorStore) Spaces() domain.SpaceRepo                   { return nil }
func (f *fakeSupervisorStore) Projects() domain.ProjectRepo               { return nil }
func (f *fakeSupervisorStore) Repositories() domain.RepositoryRepo        { return nil }
func (f *fakeSupervisorStore) Artifacts() domain.ArtifactRepo             { return nil }
func (f *fakeSupervisorStore) Routing() domain.ChannelRoutingRepo         { return nil }
func (f *fakeSupervisorStore) Masks() domain.ChannelMaskRepo              { return nil }
func (f *fakeSupervisorStore) Capabilities() domain.CapabilityProfileRepo { return nil }
func (f *fakeSupervisorStore) Matters() domain.MatterRepo                 { return nil }
func (f *fakeSupervisorStore) Runs() domain.StepRunRepo                   { return f }
func (f *fakeSupervisorStore) Gates() domain.GateRepo                     { return nil }
func (f *fakeSupervisorStore) Events() domain.EventRepo                   { return f }
func (f *fakeSupervisorStore) EventRules() domain.EventRuleRepo           { return nil }
func (f *fakeSupervisorStore) Nodes() domain.NodeRepo                     { return f }
func (f *fakeSupervisorStore) Outbox() domain.OutboxTimerRepo             { return f }
func (f *fakeSupervisorStore) Auth() domain.AuthRepo                      { return nil }
func (f *fakeSupervisorStore) MergeQueue() domain.MergeQueueRepo          { return nil }
func (f *fakeSupervisorStore) Channels() domain.ChannelRepo               { return nil }
func (f *fakeSupervisorStore) ExternalMCP() domain.ExternalMCPRepo        { return nil }
func (f *fakeSupervisorStore) Close() error                               { return nil }
func (f *fakeSupervisorStore) QuickCheck(context.Context) error           { return nil }
func (f *fakeSupervisorStore) BackupTo(context.Context, string) error {
	return nil
}

// RunRepo subset (only ListRunsByStates used by Supervisor).
func (f *fakeSupervisorStore) CreateStep(context.Context, domain.AuthScope, domain.Step) error {
	return nil
}
func (f *fakeSupervisorStore) ListRunsByThread(context.Context, domain.AuthScope, string) ([]domain.Run, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) ListActiveRunsByThreads(context.Context, domain.AuthScope, []string) (map[string][]domain.Run, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) ListRunsByTurnIDs(context.Context, domain.AuthScope, []string) (map[string][]domain.Run, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) GetStep(context.Context, domain.AuthScope, string) (domain.Step, error) {
	return domain.Step{}, domain.ErrNotFound
}
func (f *fakeSupervisorStore) ListStepsByMatter(context.Context, domain.AuthScope, string) ([]domain.Step, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) TransitionStepState(context.Context, domain.AuthScope, string, domain.StepState, domain.StepState, time.Time) error {
	return nil
}
func (f *fakeSupervisorStore) IncrementStepHandoff(context.Context, domain.AuthScope, string, time.Time) error {
	return nil
}
func (f *fakeSupervisorStore) CreateRun(context.Context, domain.AuthScope, domain.Run) error {
	return nil
}
func (f *fakeSupervisorStore) GetRun(context.Context, domain.AuthScope, string) (domain.Run, error) {
	return domain.Run{}, domain.ErrNotFound
}
func (f *fakeSupervisorStore) ListRunsByMatter(context.Context, domain.AuthScope, string) ([]domain.Run, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) ListRunsByMatters(context.Context, domain.AuthScope, []string) ([]domain.Run, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) ListRunsByNodeAndStates(context.Context, domain.AuthScope, string, []domain.RunState) ([]domain.Run, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) ListRunsByStates(_ context.Context, _ domain.AuthScope, _ []domain.RunState) ([]domain.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Run, len(f.activeRuns))
	copy(out, f.activeRuns)
	return out, nil
}
func (f *fakeSupervisorStore) TransitionRunState(context.Context, domain.AuthScope, string, domain.RunState, domain.RunState, domain.RunPatch) error {
	return nil
}
func (f *fakeSupervisorStore) UpdateRunProgress(context.Context, domain.AuthScope, string, domain.RunProgress) error {
	return nil
}
func (f *fakeSupervisorStore) RunAudits(context.Context, domain.AuthScope, []string) ([]domain.RunAudit, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) UsageWindow(context.Context, domain.AuthScope, string, time.Time, time.Time, int) ([]domain.Run, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) ListRunsSince(context.Context, domain.AuthScope, time.Time, int) ([]domain.Run, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) SumSpentSince(context.Context, domain.AuthScope, time.Time) (float64, error) {
	return 0, nil
}

// EventRepo subset.
func (f *fakeSupervisorStore) AppendEvent(_ context.Context, _ domain.AuthScope, ev domain.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ev)
	return nil
}
func (f *fakeSupervisorStore) QueryEvents(_ context.Context, _ domain.AuthScope, q domain.EventQuery) ([]domain.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.Event
	for _, ev := range f.events {
		if q.RunID != "" && ev.RunID != q.RunID {
			continue
		}
		out = append(out, ev)
	}
	if q.Limit > 0 && len(out) > q.Limit {
		if q.LatestFirst {
			out = append([]domain.Event(nil), out[len(out)-q.Limit:]...)
		} else {
			out = append([]domain.Event(nil), out[:q.Limit]...)
		}
	}
	return out, nil
}

// NodeRepo subset.
func (f *fakeSupervisorStore) UpsertNode(context.Context, domain.AuthScope, domain.Node) error {
	return nil
}
func (f *fakeSupervisorStore) GetNode(context.Context, domain.AuthScope, string) (domain.Node, error) {
	return domain.Node{}, domain.ErrNotFound
}
func (f *fakeSupervisorStore) ListNodes(_ context.Context, _ domain.AuthScope) ([]domain.Node, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Node, len(f.nodes))
	copy(out, f.nodes)
	return out, nil
}
func (f *fakeSupervisorStore) DeleteNode(context.Context, domain.AuthScope, string) error {
	return nil
}
func (f *fakeSupervisorStore) TransitionNodeState(context.Context, domain.AuthScope, string, domain.NodeState, domain.NodeState, time.Time) error {
	return nil
}
func (f *fakeSupervisorStore) UpdateNodeCapacitySlots(context.Context, domain.AuthScope, string, int, time.Time) error {
	return nil
}
func (f *fakeSupervisorStore) UpdateNodeVitals(context.Context, domain.AuthScope, string, int, float64, int64, int64, time.Time) error {
	return nil
}
func (f *fakeSupervisorStore) UpdateNodeCapacityTotals(context.Context, domain.AuthScope, string, int, int64, int64, time.Time) error {
	return nil
}
func (f *fakeSupervisorStore) UpdateNodeCachedRepos(context.Context, domain.AuthScope, string, []string, time.Time) error {
	return nil
}
func (f *fakeSupervisorStore) UpsertHarnessHealth(_ context.Context, _ domain.AuthScope, h domain.HarnessHealth) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.health {
		if f.health[i].NodeID == h.NodeID && f.health[i].HarnessInstanceID == h.HarnessInstanceID {
			f.health[i] = h
			return nil
		}
	}
	f.health = append(f.health, h)
	return nil
}
func (f *fakeSupervisorStore) ListHarnessHealth(_ context.Context, _ domain.AuthScope) ([]domain.HarnessHealth, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.HarnessHealth, len(f.health))
	copy(out, f.health)
	return out, nil
}

// OutboxTimerRepo subset.
func (f *fakeSupervisorStore) EnqueueOutbox(context.Context, domain.AuthScope, domain.OutboxTask) error {
	return nil
}
func (f *fakeSupervisorStore) LeaseDueOutbox(context.Context, time.Time, time.Duration, int) ([]domain.OutboxTask, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) MarkOutboxFired(context.Context, string, time.Time) error { return nil }
func (f *fakeSupervisorStore) RetryOrDeadLetterOutbox(context.Context, string, time.Time, string, time.Time) (domain.OutboxState, error) {
	return domain.OutboxStateScheduled, nil
}
func (f *fakeSupervisorStore) CountDeadLetters(_ context.Context, _ domain.AuthScope) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deadLetters, nil
}
func (f *fakeSupervisorStore) ScheduleTimer(context.Context, domain.AuthScope, domain.Timer) error {
	return nil
}
func (f *fakeSupervisorStore) GetTimer(context.Context, domain.AuthScope, string) (domain.Timer, error) {
	return domain.Timer{}, domain.ErrNotFound
}
func (f *fakeSupervisorStore) SetTimerPaused(context.Context, domain.AuthScope, domain.Timer, domain.TimerState, time.Time, time.Time) error {
	return domain.ErrNotFound
}
func (f *fakeSupervisorStore) TimerPending(context.Context, domain.AuthScope, string) (bool, error) {
	return false, nil
}

func (f *fakeSupervisorStore) ListScheduledTimers(context.Context, domain.AuthScope, string, int) ([]domain.Timer, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) CancelTimerByID(context.Context, domain.AuthScope, string, time.Time) (bool, error) {
	return false, nil
}
func (f *fakeSupervisorStore) CancelTimersByKey(context.Context, domain.AuthScope, string, time.Time) (int64, error) {
	return 0, nil
}
func (f *fakeSupervisorStore) LeaseDueTimers(context.Context, time.Time, time.Duration, int) ([]domain.Timer, error) {
	return nil, nil
}
func (f *fakeSupervisorStore) MarkTimerFired(context.Context, string, time.Time) error { return nil }
func (f *fakeSupervisorStore) RetryOrDeadLetterTimer(context.Context, string, *time.Time, time.Time, string, time.Time) (domain.TimerState, error) {
	return domain.TimerStateScheduled, nil
}
func (f *fakeSupervisorStore) DeferTimerWithoutAttempt(context.Context, string, *time.Time, time.Time, time.Duration, string, time.Time) (domain.TimerState, error) {
	return domain.TimerStateScheduled, nil
}
func (f *fakeSupervisorStore) CountDeadLetterTimers(context.Context, domain.AuthScope) (int64, error) {
	return 0, nil
}

type recordingEscalator struct {
	mu      sync.Mutex
	stalled map[string]int
}

func (r *recordingEscalator) OpenStallGate(_ context.Context, _ domain.AuthScope, run domain.Run, _, _ time.Duration) (domain.Gate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stalled[run.ID]++
	if r.stalled[run.ID] > 1 {
		return domain.Gate{}, domain.ErrConflict
	}
	return domain.Gate{ID: "gate-" + run.ID, RunID: run.ID}, nil
}

func TestSupervisorWatchdogWithSynctest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		now := time.Now().UTC()
		st := &fakeSupervisorStore{
			activeRuns: []domain.Run{
				{ID: "run-stalled", MatterID: "m-1", State: domain.RunStateRunning, UpdatedAt: now},
			},
			deadLetters: 2,
			nodes: []domain.Node{
				{ID: "node-low", Name: "low-disk-box", State: domain.NodeStateOnline, DiskFreeBytes: 1 * 1024 * 1024 * 1024},
				{ID: "node-offline", Name: "offline-box", State: domain.NodeStateOffline, DiskFreeBytes: 100},
			},
		}
		esc := &recordingEscalator{stalled: make(map[string]int)}
		var (
			noticeMu sync.Mutex
			notices  []string
		)
		sup := reactor.NewSupervisor(st, esc, obs.NewMetrics(), reactor.SupervisorConfig{
			Interval:      1 * time.Minute,
			StallTimeout:  10 * time.Minute,
			MinDiskBytes:  5 * 1024 * 1024 * 1024,
			AlertCooldown: 10 * time.Minute,
			OnSystemNotice: func(kind, _ string) {
				noticeMu.Lock()
				notices = append(notices, kind)
				noticeMu.Unlock()
			},
		})

		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := sup.Run(ctx, domain.DefaultAuthScope()); err != nil && ctx.Err() == nil {
				t.Errorf("Supervisor.Run unexpected error: %v", err)
			}
		}()

		// Initial tick fires immediately: dead_letter + low_disk fire once; run is not stalled yet.
		synctest.Wait()
		esc.mu.Lock()
		stalledEarly := esc.stalled["run-stalled"]
		esc.mu.Unlock()
		if stalledEarly != 0 {
			t.Fatalf("expected run not stalled at t=0, got %d", stalledEarly)
		}

		// Advance 5 minutes: alerts stay throttled under 10m cooldown, run still below 10m stall timeout.
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		noticeMu.Lock()
		nMid := len(notices)
		noticeMu.Unlock()
		if nMid != 2 {
			t.Fatalf("expected exactly 2 throttled watchdog notices (dead_letter + low_disk), got %d (%v)", nMid, notices)
		}

		// Advance past 10m stall timeout & cooldown: run triggers stall escalation, and throttled alerts can re-fire.
		time.Sleep(6 * time.Minute)
		synctest.Wait()

		cancel()
		<-done

		esc.mu.Lock()
		stalledAfter := esc.stalled["run-stalled"]
		esc.mu.Unlock()
		if stalledAfter == 0 {
			t.Fatal("expected stalled run to trigger OpenStallGate after 10m virtual time")
		}
		st.mu.Lock()
		evCount := len(st.events)
		st.mu.Unlock()
		if evCount < 4 {
			t.Fatalf("expected watchdog events re-emitted after cooldown, got %d", evCount)
		}
	})
}

func TestSupervisorAdvancesExpiredCircuitBreakers(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	past := now.Add(-5 * time.Minute)
	future := now.Add(10 * time.Minute)

	st := &fakeSupervisorStore{
		health: []domain.HarnessHealth{
			{
				TenantID:          domain.DefaultTenantID,
				NodeID:            "n1",
				HarnessInstanceID: "claude-code",
				State:             domain.CircuitStateRateLimited,
				CooldownUntil:     &past,
				LastReason:        "503 upstream",
			},
			{
				TenantID:          domain.DefaultTenantID,
				NodeID:            "n1",
				HarnessInstanceID: "codex",
				State:             domain.CircuitStateQuotaExhausted,
				CooldownUntil:     &future,
				LastReason:        "quota exhausted",
			},
		},
	}
	sup := reactor.NewSupervisor(st, nil, obs.NewMetrics(), reactor.SupervisorConfig{})
	if err := sup.CheckOnce(context.Background(), domain.DefaultAuthScope()); err != nil {
		t.Fatalf("CheckOnce: %v", err)
	}
	got, _ := st.ListHarnessHealth(context.Background(), domain.DefaultAuthScope())
	byID := make(map[string]domain.HarnessHealth, len(got))
	for _, h := range got {
		byID[h.HarnessInstanceID] = h
	}
	if byID["claude-code"].State != domain.CircuitStateHalfOpen || byID["claude-code"].CooldownUntil != nil {
		t.Fatalf("expected expired rate_limited -> half_open with nil cooldown, got %+v", byID["claude-code"])
	}
	if byID["codex"].State != domain.CircuitStateQuotaExhausted {
		t.Fatalf("expected unexpired quota_exhausted unchanged, got %+v", byID["codex"])
	}
}

func (f *fakeSupervisorStore) CancelMatterTimers(context.Context, domain.AuthScope, string, string, time.Time) (int64, error) {
	return 0, nil
}
