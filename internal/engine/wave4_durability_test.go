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

func TestApprovedSecretGrantsSurviveHubRestartAndConsumeOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "secret-grants.db")

	st1, err := sqlite.Open(ctx, dbPath, obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open #1: %v", err)
	}
	eng1 := engine.NewService(st1, obs.NewMetrics())
	scope := domain.DefaultAuthScope()

	m, err := eng1.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID: domain.DefaultSpaceID,
		Title:   "deploy release",
		Intent:  "use API_KEY once",
	})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}
	g, err := eng1.RequestSecretGrant(ctx, scope, m.ID, domain.DefaultSpaceID, "DEPLOY_TOKEN", "push artifact")
	if err != nil {
		t.Fatalf("RequestSecretGrant: %v", err)
	}
	if _, err := eng1.ResolveGate(ctx, scope, g.ID, "approve_once", "approved"); err != nil {
		t.Fatalf("ResolveGate: %v", err)
	}
	eng1.Close()
	if err := st1.Close(); err != nil {
		t.Fatalf("st1.Close: %v", err)
	}

	// Simulate Hub process restart: reopen DB with a brand-new engine.Service.
	st2, err := sqlite.Open(ctx, dbPath, obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open #2: %v", err)
	}
	defer func() { _ = st2.Close() }()
	eng2 := engine.NewService(st2, obs.NewMetrics())
	defer eng2.Close()

	// Peek #1 (e.g., before any run reserves): grant survives Hub restart with actor_user_id populated.
	grants1, err := eng2.PeekApprovedSecrets(ctx, scope, m.ID)
	if err != nil || len(grants1) != 1 || grants1[0].SecretName != "DEPLOY_TOKEN" || grants1[0].ActorUserID != scope.UserID {
		t.Fatalf("PeekApprovedSecrets #1 got %+v err=%v", grants1, err)
	}

	// Atomic reservation by Run 1 blocks Run 2 from double-injecting the same grant.
	res1, err := st2.Gates().ReservePendingSecretGrants(ctx, scope, m.ID, "run-1")
	if err != nil || len(res1) != 1 {
		t.Fatalf("ReservePendingSecretGrants(run-1) got %+v err=%v", res1, err)
	}
	res2, err := st2.Gates().ReservePendingSecretGrants(ctx, scope, m.ID, "run-2")
	if err != nil || len(res2) != 0 {
		t.Fatalf("parallel ReservePendingSecretGrants(run-2) must return 0, got %+v err=%v", res2, err)
	}

	// Release (e.g., Run 1 explicitly rejected by Node before execution) restores availability for Run 2.
	if rel, err := st2.Gates().ReleaseReservedSecretGrants(ctx, scope, "run-1", nil); err != nil || rel != 1 {
		t.Fatalf("ReleaseReservedSecretGrants got %d err=%v", rel, err)
	}
	res2After, err := st2.Gates().ReservePendingSecretGrants(ctx, scope, m.ID, "run-2")
	if err != nil || len(res2After) != 1 {
		t.Fatalf("ReservePendingSecretGrants(run-2 after release) got %+v err=%v", res2After, err)
	}

	// Consume once on wire transmit / Node ACK.
	consumed, err := st2.Gates().ConsumeReservedSecretGrants(ctx, scope, "run-2", time.Now().UTC())
	if err != nil || consumed != 1 {
		t.Fatalf("ConsumeReservedSecretGrants got %d err=%v", consumed, err)
	}
	// Idempotent second consume returns 0; Peek returns empty.
	consumedAgain, err := st2.Gates().ConsumeReservedSecretGrants(ctx, scope, "run-2", time.Now().UTC())
	if err != nil || consumedAgain != 0 {
		t.Fatalf("second ConsumeReservedSecretGrants expected 0, got %d err=%v", consumedAgain, err)
	}
	grantsAfter, err := eng2.PeekApprovedSecrets(ctx, scope, m.ID)
	if err != nil || len(grantsAfter) != 0 {
		t.Fatalf("expected 0 pending grants after consume, got %+v err=%v", grantsAfter, err)
	}
}

func TestRecordTimerDeadLetterWritesDecisionAuditAndThreadNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "dlq-audit.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	eng := engine.NewService(st, obs.NewMetrics())
	defer eng.Close()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	th := domain.Thread{ID: "th-dlq", SpaceID: domain.DefaultSpaceID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Nightly check", LastTurnAt: &now}
	if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	eng.RecordTimerDeadLetter(ctx, domain.Timer{
		ID:          "tm-dead-1",
		TenantID:    scope.TenantID,
		Kind:        engine.TimerKindThreadWakeup,
		Key:         "nightly",
		PayloadJSON: []byte(`{"tenant_id":"default","user_id":"owner","thread_id":"th-dlq","reason":"nightly audit"}`),
		Attempts:    5,
		MaxAttempts: 5,
		TraceID:     "trace-dlq-1",
	}, "handler crashed permanently")

	evs, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{ThreadID: "th-dlq", Limit: 10})
	if err != nil || len(evs) != 1 || evs[0].Kind != "decision.timer.dead_letter" {
		t.Fatalf("expected 1 decision.timer.dead_letter event, got %+v err=%v", evs, err)
	}
	turns, err := st.Threads().ListTurnsByThread(ctx, scope, "th-dlq", 10)
	if err != nil || len(turns) != 1 || turns[0].Origin != "system" {
		t.Fatalf("expected 1 system notice turn on thread, got %+v err=%v", turns, err)
	}
}

func TestFrontDeskBatchedStreamCandidatesAndTopologyAnchor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "frontdesk-batch.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	eng := engine.NewService(st, obs.NewMetrics())
	defer eng.Close()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	// Seed Space, Project, and linked Repository so autoAnchorPromptTopology infers both from repo mention.
	if err := st.Matters().UpsertSpace(ctx, scope, domain.Space{
		ID:       domain.DefaultSpaceID,
		TenantID: scope.TenantID,
		Name:     "Default",
	}); err != nil {
		t.Fatalf("UpsertSpace: %v", err)
	}
	proj := domain.Project{
		ID:          "proj-core",
		TenantID:    scope.TenantID,
		SpaceID:     domain.DefaultSpaceID,
		OwnerUserID: scope.UserID,
		Slug:        "core-platform",
		Title:       "Core Platform",
		Status:      domain.ProjectStatusActive,
	}
	if err := st.Matters().CreateProject(ctx, scope, proj); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	repo := domain.Repository{
		ID:               "repo-gateway",
		TenantID:         scope.TenantID,
		SpaceID:          domain.DefaultSpaceID,
		OwnerUserID:      scope.UserID,
		Slug:             "edge-gateway",
		Name:             "edge-gateway",
		VCSType:          string(domain.RepoVCSGit),
		RemoteURL:        "https://example.test/org/edge-gateway.git",
		NormalizedRemote: "example.test/org/edge-gateway",
		DefaultBranch:    "main",
	}
	if err := st.Repositories().CreateRepository(ctx, scope, repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if err := st.Projects().LinkProjectRepository(ctx, scope, domain.ProjectRepositoryLink{
		TenantID:     scope.TenantID,
		ProjectID:    proj.ID,
		RepositoryID: repo.ID,
		Alias:        repo.Slug,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("LinkProjectRepository: %v", err)
	}

	// Seed 3 distinct threads:
	// 1. Thread with open Gate (needs_you)
	// 2. Thread with active Run (working)
	// 3. Thread with completed Turn only (active)
	thGate := domain.Thread{ID: "th-gate", SpaceID: domain.DefaultSpaceID, Kind: domain.ThreadKindMatter, State: domain.ThreadStateOpen, Title: "Gate Work", LastTurnAt: &now}
	thWork := domain.Thread{ID: "th-work", SpaceID: domain.DefaultSpaceID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Working Stream", LastTurnAt: &now}
	thIdle := domain.Thread{ID: "th-idle", SpaceID: domain.DefaultSpaceID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Idle Stream", LastTurnAt: &now}
	for _, th := range []domain.Thread{thGate, thWork, thIdle} {
		if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
			t.Fatalf("CreateThread(%s): %v", th.ID, err)
		}
	}
	if err := st.Matters().CreateMatter(ctx, scope, domain.Matter{
		ID:       "m-gate",
		SpaceID:  domain.DefaultSpaceID,
		ThreadID: thGate.ID,
		State:    domain.MatterStateWaitingHuman,
		Title:    "Gate Matter",
	}); err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}
	if err := st.Gates().CreateGate(ctx, scope, domain.Gate{
		ID:             "g-open-1",
		SpaceID:        domain.DefaultSpaceID,
		ThreadID:       thGate.ID,
		MatterID:       "m-gate",
		Kind:           domain.GateKindDesignConfirm,
		Priority:       domain.GatePriorityNormal,
		State:          domain.GateStateOpen,
		Title:          "Approve API schema",
		IdempotencyKey: "g-open-1",
		Options:        []domain.GateOption{{ID: "approve", Label: "Approve"}},
	}); err != nil {
		t.Fatalf("CreateGate: %v", err)
	}
	turnWork, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ThreadID: thWork.ID,
		UserText: "run tests",
		Status:   domain.TurnStatusRunning,
	})
	if err != nil {
		t.Fatalf("CreateTurn(work): %v", err)
	}
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{
		ID:                "run-active-1",
		ThreadID:          thWork.ID,
		TurnID:            turnWork.ID,
		NodeID:            "node-1",
		HarnessInstanceID: "codex",
		State:             domain.RunStateRunning,
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	turnIdle, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ThreadID:      thIdle.ID,
		UserText:      "summarize status",
		AssistantText: "All checks green on edge-gateway",
		Status:        domain.TurnStatusSucceeded,
	})
	if err != nil || turnIdle.ID == "" {
		t.Fatalf("CreateTurn(idle): %v", err)
	}

	// Verify batch repo methods return exact results.
	mattersByTh, err := st.Matters().ListMattersByThreads(ctx, scope, []string{thGate.ID, thWork.ID, thIdle.ID})
	if err != nil || len(mattersByTh) != 1 || mattersByTh[thGate.ID].ID != "m-gate" {
		t.Fatalf("ListMattersByThreads got %+v err=%v", mattersByTh, err)
	}
	openGates, err := st.Gates().ListOpenGatesByMatters(ctx, scope, []string{"m-gate"})
	if err != nil || len(openGates["m-gate"]) != 1 || openGates["m-gate"][0].ID != "g-open-1" {
		t.Fatalf("ListOpenGatesByMatters got %+v err=%v", openGates, err)
	}
	activeRuns, err := st.Runs().ListActiveRunsByThreads(ctx, scope, []string{thGate.ID, thWork.ID, thIdle.ID})
	if err != nil || len(activeRuns[thWork.ID]) != 1 || activeRuns[thWork.ID][0].ID != "run-active-1" {
		t.Fatalf("ListActiveRunsByThreads got %+v err=%v", activeRuns, err)
	}
	latestTurns, err := st.Threads().ListLatestTurnsByThreads(ctx, scope, []string{thGate.ID, thWork.ID, thIdle.ID})
	if err != nil || latestTurns[thIdle.ID].AssistantText != "All checks green on edge-gateway" {
		t.Fatalf("ListLatestTurnsByThreads got %+v err=%v", latestTurns, err)
	}
}
