package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestFrontDeskBatchedCandidatesAndAutoAnchorExactBehavior(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "fd-whitebox.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	eng := NewService(st, obs.NewMetrics())
	defer eng.Close()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	if err := st.Matters().UpsertSpace(ctx, scope, domain.Space{ID: domain.DefaultSpaceID, TenantID: scope.TenantID, Name: "Default"}); err != nil {
		t.Fatalf("UpsertSpace: %v", err)
	}
	proj := domain.Project{
		ID: "proj-1", TenantID: scope.TenantID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID,
		Slug: "payments", Title: "Payments", Status: domain.ProjectStatusActive,
	}
	if err := st.Matters().CreateProject(ctx, scope, proj); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	repo := domain.Repository{
		ID: "repo-1", TenantID: scope.TenantID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID,
		Slug: "ledger-svc", Name: "ledger-svc", VCSType: string(domain.RepoVCSGit),
		RemoteURL: "https://example.test/org/ledger-svc.git", NormalizedRemote: "example.test/org/ledger-svc",
		DefaultBranch: "main",
	}
	if err := st.Repositories().CreateRepository(ctx, scope, repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if err := st.Projects().LinkProjectRepository(ctx, scope, domain.ProjectRepositoryLink{
		TenantID: scope.TenantID, ProjectID: proj.ID, RepositoryID: repo.ID, Alias: repo.Slug, CreatedAt: now,
	}); err != nil {
		t.Fatalf("LinkProjectRepository: %v", err)
	}

	// Verify autoAnchorPromptTopology resolves both repo AND parent project via batched space links.
	var fdIn SendFrontDeskInput
	eng.autoAnchorPromptTopology(ctx, scope, domain.DefaultSpaceID, "please inspect repo ledger-svc error handling", &fdIn)
	if fdIn.ProjectID != proj.ID || len(fdIn.RepoIDs) != 1 || fdIn.RepoIDs[0] != repo.ID {
		t.Fatalf("autoAnchorPromptTopology got project=%q repos=%v, want %q [%q]", fdIn.ProjectID, fdIn.RepoIDs, proj.ID, repo.ID)
	}

	// Seed main + 3 candidate threads (open gate -> needs_you, active run -> working, completed turn -> active).
	mainTh := domain.Thread{ID: "th-main", SpaceID: domain.DefaultSpaceID, Kind: domain.ThreadKindMain, State: domain.ThreadStateOpen, Title: "Main", LastTurnAt: &now}
	thGate := domain.Thread{ID: "th-gate", SpaceID: domain.DefaultSpaceID, Kind: domain.ThreadKindMatter, State: domain.ThreadStateOpen, Title: "Gate Stream", LastTurnAt: &now}
	thWork := domain.Thread{ID: "th-work", SpaceID: domain.DefaultSpaceID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Work Stream", LastTurnAt: &now}
	thIdle := domain.Thread{ID: "th-idle", SpaceID: domain.DefaultSpaceID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Idle Stream", LastTurnAt: &now}
	for _, th := range []domain.Thread{mainTh, thGate, thWork, thIdle} {
		if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
			t.Fatalf("CreateThread(%s): %v", th.ID, err)
		}
	}
	if err := st.Matters().CreateMatter(ctx, scope, domain.Matter{
		ID: "m-g", SpaceID: domain.DefaultSpaceID, ThreadID: thGate.ID, State: domain.MatterStateWaitingHuman, Title: "Gate Matter",
	}); err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}
	if err := st.Gates().CreateGate(ctx, scope, domain.Gate{
		ID: "g-1", SpaceID: domain.DefaultSpaceID, ThreadID: thGate.ID, MatterID: "m-g",
		Kind: domain.GateKindDesignConfirm, Priority: domain.GatePriorityNormal, State: domain.GateStateOpen,
		Title: "Review SQL", IdempotencyKey: "g-1", Options: []domain.GateOption{{ID: "ok", Label: "OK"}},
	}); err != nil {
		t.Fatalf("CreateGate: %v", err)
	}
	tw, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{ThreadID: thWork.ID, UserText: "build", Status: domain.TurnStatusRunning})
	if err != nil {
		t.Fatalf("CreateTurn(work): %v", err)
	}
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{
		ID: "r-work", ThreadID: thWork.ID, TurnID: tw.ID, NodeID: "n-1", HarnessInstanceID: "codex", State: domain.RunStateRunning,
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ThreadID: thIdle.ID, UserText: "check", AssistantText: "Ready for release", Status: domain.TurnStatusSucceeded,
	}); err != nil {
		t.Fatalf("CreateTurn(idle): %v", err)
	}

	cands, refs, err := eng.loadActiveStreamCandidates(ctx, scope, domain.DefaultSpaceID, mainTh.ID)
	if err != nil {
		t.Fatalf("loadActiveStreamCandidates: %v", err)
	}
	if len(cands) != 3 || len(refs) != 3 {
		t.Fatalf("expected 3 candidates/refs, got %d / %d", len(cands), len(refs))
	}
	byID := make(map[string]TriageCandidate, len(cands))
	for _, c := range cands {
		byID[c.ThreadID] = c
	}
	if byID[thGate.ID].Group != "needs_you" || byID[thGate.ID].StatusLine != "待拍板：Review SQL" {
		t.Fatalf("unexpected gate candidate: %+v", byID[thGate.ID])
	}
	if byID[thWork.ID].Group != "working" || byID[thWork.ID].StatusLine != "codex @n-1 执行中…" {
		t.Fatalf("unexpected work candidate: %+v", byID[thWork.ID])
	}
	if byID[thIdle.ID].Group != "active" || byID[thIdle.ID].StatusLine != "Ready for release" {
		t.Fatalf("unexpected idle candidate: %+v", byID[thIdle.ID])
	}
}
