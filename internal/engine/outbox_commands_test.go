package engine_test

import (
	"context"
	"encoding/json/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/reactor"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestDurableRunCancelPermissionOutboxAndMatterL0L3Parity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	homeDir := t.TempDir()
	home, err := fsroot.ResolveHome(homeDir)
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	t.Cleanup(func() { _ = hubRoot.Close() })

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "node-1",
		Name:             "Workstation",
		SharedScope:      domain.SharedScopePersonal,
		State:            domain.NodeStateOnline,
		HarnessInstances: []string{"codex"},
		CapacitySlots:    4,
		LastHeartbeatAt:  &now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	eng := engine.NewService(st, obs.NewMetrics())
	eng.SetBrainStore(fsroot.NewBrainStore(hubRoot))
	if _, err := eng.SaveOwnerProfile(ctx, scope, domain.OwnerProfile{
		Name:        "Alice",
		Location:    "Hangzhou",
		Timezone:    "Asia/Shanghai",
		Preferences: "Prefer deterministic Go code.",
	}); err != nil {
		t.Fatalf("SaveOwnerProfile: %v", err)
	}

	matter, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID:       "personal",
		Title:         "Step L0/L3 parity",
		SourceChannel: "feishu:personal",
	})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}
	run, _, err := eng.DispatchRun(ctx, scope, matter.ID, engine.DispatchRunInput{
		StepName:          "analyze",
		HarnessInstanceID: "codex",
		Prompt:            "Inspect module graph",
	})
	if err != nil {
		t.Fatalf("DispatchRun: %v", err)
	}
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Second), time.Minute, 10)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 start_run task, got %d err=%v", len(tasks), err)
	}
	var startPayload engine.DispatchStartRunPayload
	if err := json.Unmarshal(tasks[0].PayloadJSON, &startPayload); err != nil {
		t.Fatalf("unmarshal start_run: %v", err)
	}
	if !strings.Contains(startPayload.StaticContextMarkdown, "Alice") {
		t.Fatalf("expected L0 owner profile in DispatchRun StaticContextMarkdown, got %q", startPayload.StaticContextMarkdown)
	}
	if !strings.Contains(startPayload.Prompt, "[Turn Context:") || !strings.Contains(startPayload.Prompt, "feishu:personal") {
		t.Fatalf("expected L3 tail in DispatchRun prompt, got %q", startPayload.Prompt)
	}
	if startPayload.ThreadID != matter.ThreadID {
		t.Fatalf("expected matter.ThreadID %q propagated, got %q", matter.ThreadID, startPayload.ThreadID)
	}

	// Mint a run-scoped MCP token, then cancel queued Step run -> Step canceled, token revoked, run.terminal enqueued.
	auth := vault.NewAuthService(st.Auth())
	issued, err := auth.CreateRunAccessToken(ctx, scope, domain.RunMCPCapability{
		RunID:      run.ID,
		SpaceID:    "personal",
		Visibility: domain.VisibilityPrivate,
	}, time.Hour)
	if err != nil {
		t.Fatalf("CreateRunAccessToken: %v", err)
	}
	canceledRun, err := eng.CancelRun(ctx, scope, run.ID)
	if err != nil || canceledRun.State != domain.RunStateCanceled {
		t.Fatalf("CancelRun queued: got %+v err=%v", canceledRun, err)
	}
	step, err := st.Runs().GetStep(ctx, scope, run.StepID)
	if err != nil || step.State != domain.StepStateCanceled {
		t.Fatalf("expected step canceled alongside queued run, got %+v err=%v", step, err)
	}
	if _, err := auth.AuthenticateBearerRecord(ctx, issued.Token); err == nil {
		t.Fatalf("expected run MCP token revoked after queued run cancellation")
	}

	// Dispatch a second run, park in awaiting_approval, resolve high-risk Gate -> run remains awaiting_approval until outbox fires.
	run2, _, err := eng.DispatchRun(ctx, scope, matter.ID, engine.DispatchRunInput{
		StepName:          "apply",
		HarnessInstanceID: "codex",
		Prompt:            "Apply fix",
	})
	if err != nil {
		t.Fatalf("DispatchRun 2: %v", err)
	}
	_ = st.Runs().TransitionRunState(ctx, scope, run2.ID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, run2.ID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now})
	_ = st.Runs().TransitionRunState(ctx, scope, run2.ID, domain.RunStateRunning, domain.RunStateAwaitingApproval, domain.RunPatch{UpdatedAt: now})
	gate := domain.Gate{
		ID:           domain.NewID(),
		TenantID:     scope.TenantID,
		SpaceID:      "personal",
		MatterID:     matter.ID,
		StepID:       run2.StepID,
		RunID:        run2.ID,
		Kind:         domain.GateKindHighRiskTool,
		Priority:     domain.GatePriorityUrgent,
		State:        domain.GateStateOpen,
		Title:        "Approve command",
		Options:      []domain.GateOption{{ID: "approve", Label: "Approve"}},
		EvidenceRefs: []string{"perm_req:req-99", "node_id:node-1"},
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := st.Gates().CreateGate(ctx, scope, gate); err != nil {
		t.Fatalf("CreateGate: %v", err)
	}
	if _, err := eng.ResolveGate(ctx, scope, gate.ID, "approve", "ok"); err != nil {
		t.Fatalf("ResolveGate: %v", err)
	}
	stillPaused, err := st.Runs().GetRun(ctx, scope, run2.ID)
	if err != nil || stillPaused.State != domain.RunStateAwaitingApproval {
		t.Fatalf("run must stay awaiting_approval until node.resolve_permission outbox delivers, got %+v err=%v", stillPaused, err)
	}

	// Verify run.terminal and node.resolve_permission outbox tasks exist.
	more, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(2*time.Second), time.Minute, 20)
	if err != nil {
		t.Fatalf("LeaseDueOutbox: %v", err)
	}
	seen := make(map[string]bool, len(more))
	for _, tk := range more {
		seen[tk.Topic] = true
	}
	if !seen[engine.OutboxTopicRunTerminal] || !seen[engine.OutboxTopicNodeResolvePermission] {
		t.Fatalf("expected run.terminal and node.resolve_permission in outbox, got %+v", seen)
	}
}

func TestUnregisteredOutboxTopicAndExpiredLeaseDeadLetter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Now().UTC()

	// 1. Unregistered topic with max_attempts=1 transitions directly to dead_letter when processed by Worker.
	if err := st.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
		ID:             domain.NewID(),
		Topic:          "unknown.topic",
		PayloadJSON:    []byte(`{}`),
		IdempotencyKey: "unknown:1",
		RunAt:          now.Add(-time.Second),
		MaxAttempts:    1,
	}); err != nil {
		t.Fatalf("EnqueueOutbox unknown: %v", err)
	}
	w := reactor.NewWorker(st.Outbox(), obs.NewMetrics()).WithRetryBackoff(time.Millisecond)
	if err := w.StepOnce(ctx); err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	again, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Hour), time.Minute, 10)
	if err != nil || len(again) != 0 {
		t.Fatalf("expected dead-lettered unknown topic not re-leased, got %d err=%v", len(again), err)
	}

	// 2. Expired leased task that already hit max_attempts=1 must dead-letter instead of re-leasing infinitely.
	if err := st.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
		ID:             domain.NewID(),
		Topic:          "stuck.topic",
		PayloadJSON:    []byte(`{}`),
		IdempotencyKey: "stuck:1",
		RunAt:          now.Add(-time.Second),
		MaxAttempts:    1,
	}); err != nil {
		t.Fatalf("EnqueueOutbox stuck: %v", err)
	}
	leased, err := st.Outbox().LeaseDueOutbox(ctx, now, time.Second, 10)
	if err != nil || len(leased) != 1 {
		t.Fatalf("expected 1 leased stuck task, got %d err=%v", len(leased), err)
	}
	afterExpiry, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(5*time.Second), time.Second, 10)
	if err != nil || len(afterExpiry) != 0 {
		t.Fatalf("expected exhausted expired lease to dead-letter, got %d err=%v", len(afterExpiry), err)
	}
}
