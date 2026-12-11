package server

import (
	"path/filepath"
	"testing"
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
