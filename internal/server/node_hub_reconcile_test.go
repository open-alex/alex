package server

import (
	"context"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestReconcileStaleOutcomeUnknownRuns(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "hub.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() {
		if cErr := st.Close(); cErr != nil {
			t.Errorf("sqlite.Close: %v", cErr)
		}
	})

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:            "node-1",
		TenantID:      scope.TenantID,
		Name:          "Node 1",
		State:         domain.NodeStateReconciling,
		CapacitySlots: 4,
		CreatedAt:     now,
		UpdatedAt:     now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}

	makeUnknownTurnRun := func(threadID, turnID, runID string) {
		t.Helper()
		if err := st.Threads().CreateThread(ctx, scope, domain.Thread{
			ID:        threadID,
			TenantID:  scope.TenantID,
			SpaceID:   domain.DefaultSpaceID,
			Kind:      domain.ThreadKindTopic,
			State:     domain.ThreadStateOpen,
			Title:     threadID,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateThread(%s): %v", threadID, err)
		}
		if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID:          turnID,
			TenantID:    scope.TenantID,
			ThreadID:    threadID,
			UserText:    "hello",
			ActiveRunID: runID,
			Status:      domain.TurnStatusRunning,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			t.Fatalf("CreateTurn(%s): %v", turnID, err)
		}
		if err := st.Runs().CreateRun(ctx, scope, domain.Run{
			ID:                runID,
			TenantID:          scope.TenantID,
			ThreadID:          threadID,
			TurnID:            turnID,
			NodeID:            "node-1",
			HarnessInstanceID: "mock",
			State:             domain.RunStateOutcomeUnknown,
			Prompt:            "hello",
			CreatedAt:         now,
			UpdatedAt:         now,
		}); err != nil {
			t.Fatalf("CreateRun(%s): %v", runID, err)
		}
	}

	makeUnknownTurnRun("th-orphan", "turn-orphan", "run-orphan")
	makeUnknownTurnRun("th-alive", "turn-alive", "run-alive")

	hub := &NodeHub{store: st}
	snaps := []*nodepb.RunSnapshot{
		{RunId: "run-alive", State: string(domain.RunStateRunning), LatestSeq: 2},
	}
	if err := hub.reconcileStaleOutcomeUnknownRuns(ctx, scope, "node-1", snaps); err != nil {
		t.Fatalf("reconcileStaleOutcomeUnknownRuns: %v", err)
	}

	orphanRun, err := st.Runs().GetRun(ctx, scope, "run-orphan")
	if err != nil {
		t.Fatalf("GetRun(run-orphan): %v", err)
	}
	if orphanRun.State != domain.RunStateFailedTransient || orphanRun.ErrorCode != "reconcile_missing_on_node" {
		t.Fatalf("expected orphan run failed_transient/reconcile_missing_on_node, got %s/%s", orphanRun.State, orphanRun.ErrorCode)
	}
	orphanTurn, err := st.Threads().GetTurn(ctx, scope, "turn-orphan")
	if err != nil {
		t.Fatalf("GetTurn(turn-orphan): %v", err)
	}
	if orphanTurn.Status != domain.TurnStatusFailed {
		t.Fatalf("expected orphan turn failed, got %s", orphanTurn.Status)
	}

	aliveRun, err := st.Runs().GetRun(ctx, scope, "run-alive")
	if err != nil {
		t.Fatalf("GetRun(run-alive): %v", err)
	}
	if aliveRun.State != domain.RunStateRunning {
		t.Fatalf("expected alive run resumed to running, got %s", aliveRun.State)
	}
}

type pausedDisconnectStore struct {
	domain.Store
	entered, resume chan struct{}
}

func (s *pausedDisconnectStore) Runs() domain.StepRunRepo {
	close(s.entered)
	<-s.resume
	return s.Store.Runs()
}

func TestNodeReconnectWaitsForDisconnectEffects(t *testing.T) {
	t.Parallel()
	metrics := obs.NewMetrics()
	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "hub.db"), metrics)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	synctest.Test(t, func(t *testing.T) {
		st := &pausedDisconnectStore{Store: db, entered: make(chan struct{}), resume: make(chan struct{})}
		h := NewNodeHub("hub", st, nil, nil, metrics, nil, nil)
		scope := domain.DefaultAuthScope()
		const id = "node-1"
		ctx := t.Context()
		oldCtx, stopOld := context.WithCancel(ctx)
		defer stopOld()
		if _, err := h.claimConnection(oldCtx, id, stopOld); err != nil {
			t.Fatal(err)
		}
		if _, err := h.ensureAndEnterReconciling(oldCtx, scope, id, &nodepb.NodeHello{CapacitySlots: 12}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := db.Nodes().TransitionNodeState(ctx, scope, id, domain.NodeStateReconciling, domain.NodeStateOnline, time.Now()); err != nil {
			t.Fatal(err)
		}

		// Pause after the offline write, while the old handler can still affect runs.
		finished := make(chan struct{})
		go func() { defer close(finished); h.detachAndMarkOffline(ctx, scope, id) }()
		<-st.entered
		nextCtx, stopNext := context.WithCancel(ctx)
		defer stopNext()
		result := make(chan error, 1)
		go func() { _, err := h.claimConnection(nextCtx, id, stopNext); result <- err }()
		synctest.Wait()
		if len(result) != 0 {
			t.Error("new registration overtook disconnect effects")
		}
		close(st.resume)
		<-finished
		if err := <-result; err != nil {
			t.Error(err)
		}
		slots, err := h.ensureAndEnterReconciling(nextCtx, scope, id, &nodepb.NodeHello{CapacitySlots: 4}, time.Now())
		if err != nil || slots != 12 {
			t.Fatalf("reconnect slots = %d, want 12, err = %v", slots, err)
		}
		if err := db.Nodes().TransitionNodeState(ctx, scope, id, domain.NodeStateReconciling, domain.NodeStateOnline, time.Now()); err != nil {
			t.Fatal(err)
		}
	})
}
