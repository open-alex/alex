package engine_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestSendThreadTurnStickyNodeAndHarness(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := engine.NewService(st, obs.NewMetrics())
	scope := domain.AuthScope{TenantID: domain.DefaultTenantID, UserID: domain.DefaultOwnerUserID}
	now := time.Now().UTC()

	// Register two online nodes:
	// - node-local has higher-priority default agy
	// - node-remote has claude-code (and cooling agy)
	for _, n := range []domain.Node{
		{
			ID:               "node-local",
			TenantID:         scope.TenantID,
			Name:             "Local",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"agy", "claude-code"},
			LastHeartbeatAt:  &now,
		},
		{
			ID:               "node-remote",
			TenantID:         scope.TenantID,
			Name:             "Remote",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"agy", "claude-code"},
			LastHeartbeatAt:  &now,
		},
	} {
		if err := st.Nodes().UpsertNode(ctx, scope, n); err != nil {
			t.Fatalf("upsert node %s: %v", n.ID, err)
		}
	}
	// Seed default capability pointing to agy (priority 10) and fallback claude-code (priority 20).
	for _, cp := range []domain.CapabilityProfile{
		{ID: "default-agy", TenantID: scope.TenantID, Name: "Default AGY", HarnessInstanceID: "agy", CostTier: "medium", SpeedTier: "fast", Priority: 10, IsDefault: true, Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "fallback-claude", TenantID: scope.TenantID, Name: "Claude", HarnessInstanceID: "claude-code", CostTier: "medium", SpeedTier: "medium", Priority: 20, Enabled: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Capabilities().CreateCapabilityProfile(ctx, scope, cp); err != nil {
			t.Fatalf("create cap %s: %v", cp.ID, err)
		}
	}

	th, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: "default",
		Title:   "Remote Repo Task",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}

	// Turn 1 explicitly runs on node-remote with claude-code and succeeds with a parked native session.
	res1, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:            "Check repos on node-remote",
		ExplicitNodeID:    "node-remote",
		HarnessInstanceID: "claude-code",
		Model:             "sonnet",
	})
	if err != nil {
		t.Fatalf("SendThreadTurn 1: %v", err)
	}
	if res1.Run.NodeID != "node-remote" || res1.Run.HarnessInstanceID != "claude-code" {
		t.Fatalf("turn 1 scheduled unexpectedly: %s/%s", res1.Run.NodeID, res1.Run.HarnessInstanceID)
	}
	if err := st.Runs().TransitionRunState(ctx, scope, res1.Run.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now}); err != nil {
		t.Fatalf("queued->dispatching: %v", err)
	}
	if err := st.Runs().TransitionRunState(ctx, scope, res1.Run.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now}); err != nil {
		t.Fatalf("dispatching->running: %v", err)
	}
	if err := st.Runs().TransitionRunState(ctx, scope, res1.Run.ID, domain.RunStateRunning, domain.RunStateSucceeded, domain.RunPatch{
		ParkedSessionID: "sess-claude-1",
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("running->succeeded: %v", err)
	}
	if err := st.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{
		ThreadID:          th.ID,
		NodeID:            "node-remote",
		HarnessInstanceID: "claude-code",
		NativeSessionID:   "sess-claude-1",
		UpdatedAt:         now,
	}); err != nil {
		t.Fatalf("UpsertThreadSession: %v", err)
	}

	// Turn 2: brief follow-up ("批准") without mentioning any node MUST stay pinned to node-remote / claude-code
	// and resume sess-claude-1 instead of jumping to node-local / agy!
	res2, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt: "批准",
	})
	if err != nil {
		t.Fatalf("SendThreadTurn 2: %v", err)
	}
	if res2.Run.NodeID != "node-remote" || res2.Run.HarnessInstanceID != "claude-code" {
		t.Fatalf("expected sticky follow-up on node-remote/claude-code, got %s/%s", res2.Run.NodeID, res2.Run.HarnessInstanceID)
	}
	if res2.Run.ParkedSessionID != "sess-claude-1" {
		t.Fatalf("expected resumed parked_session_id sess-claude-1, got %q", res2.Run.ParkedSessionID)
	}
}
