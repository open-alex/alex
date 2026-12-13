package engine_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestRepoProfilerDeterministicSyncTwoLayerLayoutAndQuotaFallbackChain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(dir, "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer st.Close()

	home, err := fsroot.ResolveHome(dir)
	if err != nil {
		t.Fatalf("resolve home: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("open hub: %v", err)
	}
	defer hubRoot.Close()

	brain := fsroot.NewBrainStore(hubRoot)
	cmd := &fakeRepoCommander{}
	eng := engine.NewService(st, obs.NewMetrics())
	defer eng.Close()
	eng.SetBrainStore(brain)
	eng.SetCommander(cmd)

	now := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	eng.SetClock(func() time.Time { return now })

	scope := domain.DefaultAuthScope()
	// Register two online nodes: node-attached and node-managed (with agy, codex, claude-code).
	for _, n := range []domain.Node{
		{
			ID: "node-attached", TenantID: scope.TenantID, Name: "Mac", State: domain.NodeStateOnline,
			CapacitySlots: 4, Capabilities: []string{domain.NodeCapRepoProfile},
			HarnessInstances: []string{"agy", "codex", "claude-code"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "agy", Kind: "agy", AvailableModels: []string{"gemini-4-carbon-low"}, ModelsProbed: true},
				{ID: "codex", Kind: "codex", AvailableModels: []string{"gpt-5.2-codex"}, ModelsProbed: true},
				{ID: "claude-code", Kind: "claude-code", AvailableModels: []string{"haiku"}, ModelsProbed: true},
			},
		},
		{
			ID: "node-managed", TenantID: scope.TenantID, Name: "Devbox", State: domain.NodeStateOnline,
			CapacitySlots: 4, Capabilities: []string{domain.NodeCapRepoProfile},
			HarnessInstances: []string{"agy", "codex", "claude-code"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "agy", Kind: "agy", AvailableModels: []string{"gemini-4-carbon-low"}, ModelsProbed: true},
				{ID: "codex", Kind: "codex", AvailableModels: []string{"gpt-5.2-codex"}, ModelsProbed: true},
				{ID: "claude-code", Kind: "claude-code", AvailableModels: []string{"haiku"}, ModelsProbed: true},
			},
		},
	} {
		if err := st.Nodes().UpsertNode(ctx, scope, n); err != nil {
			t.Fatalf("upsert node %s: %v", n.ID, err)
		}
	}

	// Configure 3-tier quota fallback chain: agy -> codex -> claude-code (haiku).
	enabled := true
	for _, capIn := range []engine.CreateCapabilityInput{
		{
			ID: "fast-profiler-claude", Name: "Claude Haiku Fallback", HarnessInstanceID: "claude-code", Model: "haiku",
			Tags: []string{"profiling", "fast"}, CostTier: "low", SpeedTier: "fast", Priority: 30, Enabled: &enabled,
		},
		{
			ID: "fast-profiler-codex", Name: "Codex Fast Fallback", HarnessInstanceID: "codex", Model: "gpt-5.2-codex", ReasoningEffort: "low",
			Tags: []string{"profiling", "fast"}, CostTier: "low", SpeedTier: "fast", FallbackIDs: []string{"fast-profiler-claude"}, Priority: 20, Enabled: &enabled,
		},
		{
			ID: "fast-profiler", Name: "AGY Fast Profiler", HarnessInstanceID: "agy", Model: "gemini-4-carbon-low",
			Tags: []string{"profiling", "research", "fast"}, CostTier: "low", SpeedTier: "fast", FallbackIDs: []string{"fast-profiler-codex", "fast-profiler-claude"}, Priority: 10, Enabled: &enabled,
		},
	} {
		if _, err := eng.CreateCapabilityProfile(ctx, scope, capIn); err != nil {
			t.Fatalf("create capability %s: %v", capIn.ID, err)
		}
	}

	if err := st.Matters().UpsertSpace(ctx, scope, domain.Space{ID: "default", TenantID: scope.TenantID, Name: "Default"}); err != nil {
		t.Fatalf("upsert space: %v", err)
	}
	proj := domain.Project{
		ID:          domain.NewID(),
		TenantID:    scope.TenantID,
		SpaceID:     "default",
		OwnerUserID: scope.UserID,
		Slug:        "platform",
		Title:       "Platform",
		Description: "Core control plane and shared protobuf contracts",
		Status:      domain.ProjectStatusActive,
	}
	if err := st.Matters().CreateProject(ctx, scope, proj); err != nil {
		t.Fatalf("create project: %v", err)
	}

	protoRepo := domain.Repository{
		ID:               domain.NewID(),
		TenantID:         scope.TenantID,
		SpaceID:          "default",
		OwnerUserID:      scope.UserID,
		Slug:             "shared-proto",
		Name:             "Shared Proto",
		VCSType:          string(domain.RepoVCSGit),
		RemoteURL:        "https://github.com/acme/shared-proto.git",
		NormalizedRemote: "github.com/acme/shared-proto",
		DefaultBranch:    "main",
	}
	apiRepo := domain.Repository{
		ID:               domain.NewID(),
		TenantID:         scope.TenantID,
		SpaceID:          "default",
		OwnerUserID:      scope.UserID,
		Slug:             "core_api",
		Name:             "Core API",
		VCSType:          string(domain.RepoVCSGit),
		RemoteURL:        "https://github.com/acme/core-api.git",
		NormalizedRemote: "github.com/acme/core-api",
		DefaultBranch:    "main",
	}
	for _, r := range []domain.Repository{protoRepo, apiRepo} {
		if err := st.Repositories().CreateRepository(ctx, scope, r); err != nil {
			t.Fatalf("create repo %s: %v", r.Slug, err)
		}
		if err := st.Projects().LinkProjectRepository(ctx, scope, domain.ProjectRepositoryLink{
			TenantID:     scope.TenantID,
			ProjectID:    proj.ID,
			RepositoryID: r.ID,
			Alias:        r.Slug,
		}); err != nil {
			t.Fatalf("link repo %s: %v", r.Slug, err)
		}
	}

	for _, b := range []domain.RepoNodeBinding{
		{ID: domain.NewID(), TenantID: scope.TenantID, RepositoryID: apiRepo.ID, NodeID: "node-attached", MountMode: domain.RepoMountAttached, LocalPath: "/tmp/core-api", AccessMode: domain.RepoAccessReadWrite, VerifyStatus: domain.RepoVerifyOKRW},
		{ID: domain.NewID(), TenantID: scope.TenantID, RepositoryID: apiRepo.ID, NodeID: "node-managed", MountMode: domain.RepoMountManaged, AccessMode: domain.RepoAccessReadWrite, VerifyStatus: domain.RepoVerifyOKRW},
	} {
		if err := st.Repositories().UpsertRepoNodeBinding(ctx, scope, b); err != nil {
			t.Fatalf("upsert binding: %v", err)
		}
	}

	var calledNodes []string
	currentRev := strings.Repeat("1", 40)
	cmd.profileFn = func(nodeID string, req engine.ProfileRepositoryInput) (domain.SourceProfileSnapshot, error) {
		calledNodes = append(calledNodes, nodeID)
		if req.KnownRevision == currentRev {
			return domain.SourceProfileSnapshot{
				OK:          true,
				VCSType:     string(domain.RepoVCSGit),
				RevisionKey: currentRev,
				Unchanged:   true,
				Fetched:     req.FetchRemote,
			}, nil
		}
		return domain.SourceProfileSnapshot{
			OK:             true,
			VCSType:        string(domain.RepoVCSGit),
			RevisionKey:    currentRev,
			DefaultBranch:  "main",
			Fetched:        req.FetchRemote,
			TotalFiles:     88,
			TopEntries:     []string{"cmd/", "internal/", "go.mod", "Makefile"},
			DirTreeSummary: []string{"internal/engine/ (31)", "internal/server/ (24)"},
			BuildCommands:  []string{"make ci", "make test"},
			Languages:      map[string]int{"go": 70, "sql": 10},
			Manifests:      []string{"go.mod"},
			ModuleNames:    []string{"github.com/acme/core-api"},
			RawDeps: []domain.ProfileManifestDep{
				{Kind: "go_mod", Target: "github.com/acme/shared-proto", Evidence: "go.mod"},
			},
		}, nil
	}

	// A failed initial fetch must not publish fallback facts or call an Agent.
	sample := cmd.profileFn
	cmd.profileFn = func(_ string, req engine.ProfileRepositoryInput) (domain.SourceProfileSnapshot, error) {
		return domain.SourceProfileSnapshot{OK: true, RevisionKey: currentRev, DefaultBranch: "main", FetchError: "unavailable"}, nil
	}
	syncOpts := engine.RefreshRepositoryProfileOptions{Mode: engine.RepoProfileModeSync, Force: true, FetchRemote: true}
	failed, syncErr := eng.RefreshRepositoryProfile(ctx, scope, apiRepo.ID, syncOpts)
	if syncErr != nil || !failed.Skipped || failed.SkipReason != "remote_unverified" || failed.DeepProfileMatterID != "" {
		t.Fatalf("unexpected fallback: %+v %v", failed, syncErr)
	}
	unchanged, readErr := st.Repositories().GetRepository(ctx, scope, apiRepo.ID)
	if readErr != nil || unchanged.ProfileRevision != "" || unchanged.LastProfileError == "" {
		t.Fatalf("invalid state after fetch failure: %v", readErr)
	}
	cmd.profileFn = func(nodeID string, req engine.ProfileRepositoryInput) (domain.SourceProfileSnapshot, error) {
		if !req.FetchRemote || req.TimeoutSeconds != 90 {
			t.Fatal("expected a bounded remote retry")
		}
		return sample(nodeID, req)
	}
	// 1. Sync mode: pure 0-token deterministic sync writes 2-layer repos/<slug>/index.md, preferring managed node.
	res, err := eng.RefreshRepositoryProfile(ctx, scope, apiRepo.ID, engine.RefreshRepositoryProfileOptions{
		Mode:        engine.RepoProfileModeSync,
		Force:       true,
		FetchRemote: true,
	})
	if err != nil {
		t.Fatalf("sync refresh: %v", err)
	}
	if res.NodeID != "node-managed" || len(calledNodes) != 1 || res.ProfilePath != "spaces/default/repos/core_api/index.md" {
		t.Fatalf("unexpected sync result: %+v called=%v", res, calledNodes)
	}
	cmd.profileFn = sample
	if res.DeepProfileMatterID != "" || !res.Fetched || res.Revision != currentRev {
		t.Fatalf("bad retry: %+v", res)
	}
	doc, err := brain.ReadDoc(ctx, scope, res.ProfilePath, domain.VisibilityPrivate)
	if err != nil {
		t.Fatalf("read generated index.md: %v", err)
	}
	if doc.EntityID != "repo:core_api" || !strings.Contains(doc.Body, "make ci") {
		t.Fatalf("unexpected index.md content: %+v", doc)
	}

	// 2. Trip agy circuit breaker on BOTH nodes -> Deep mode MUST automatically fall back to codex (zero Claude quota used)!
	coolUntil := now.Add(30 * time.Minute)
	for _, nid := range []string{"node-managed", "node-attached"} {
		if err := st.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
			TenantID:          scope.TenantID,
			NodeID:            nid,
			HarnessInstanceID: "agy",
			State:             domain.CircuitStateQuotaExhausted,
			CooldownUntil:     &coolUntil,
			UpdatedAt:         now,
		}); err != nil {
			t.Fatalf("trip agy health on %s: %v", nid, err)
		}
	}

	deepRes, err := eng.RefreshRepositoryProfile(ctx, scope, apiRepo.ID, engine.RefreshRepositoryProfileOptions{
		Mode:        engine.RepoProfileModeDeep,
		Force:       true,
		FetchRemote: true,
	})
	if err != nil {
		t.Fatalf("deep refresh with agy cooling: %v", err)
	}
	if deepRes.DeepProfileStatus != "running" || deepRes.DeepProfileMatterID == "" {
		t.Fatalf("expected deep profile Matter running via fallback, got %+v", deepRes)
	}

	// Inspect the planned 2-step DAG: explore-draft (running on codex!) -> distill-verify (pending, depends on explore-draft).
	steps, err := st.Runs().ListStepsByMatter(ctx, scope, deepRes.DeepProfileMatterID)
	if err != nil || len(steps) != 2 {
		t.Fatalf("expected 2-step iterative distillation DAG, err=%v steps=%+v", err, steps)
	}
	runs, err := st.Runs().ListRunsByMatter(ctx, scope, deepRes.DeepProfileMatterID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected 1 dispatched step-1 run, err=%v runs=%+v", err, runs)
	}
	if runs[0].HarnessInstanceID != "codex" || !runs[0].ReadOnly {
		t.Fatalf("expected fallback to read-only codex run (skipping cooling agy, preserving claude), got %+v", runs[0])
	}
	// Verify backing thread is archived so FrontDesk sidebar stays clean.
	m, err := st.Matters().GetMatter(ctx, scope, deepRes.DeepProfileMatterID)
	if err != nil || m.SourceChannel != domain.RepoProfilerSourceChannel || !m.AllowedToolsRestricted {
		t.Fatalf("unexpected deep profile matter: err=%v matter=%+v", err, m)
	}
	if m.MaxBudgetUSD != 0 {
		t.Fatalf("deep profiling must inherit the Hub budget, got override %v", m.MaxBudgetUSD)
	}
	th, err := st.Threads().GetThread(ctx, scope, m.ThreadID)
	if err != nil || th.State != domain.ThreadStateArchived {
		t.Fatalf("expected backing thread archived, err=%v th=%+v", err, th)
	}

	for _, step := range steps {
		if step.BaseRef != currentRev {
			t.Fatal("unbound profile revision", step.BaseRef)
		}
	}
	before := len(calledNodes)
	again, err := eng.RefreshRepositoryProfile(ctx, scope, apiRepo.ID, engine.RefreshRepositoryProfileOptions{Mode: engine.RepoProfileModeDeep, Force: true, FetchRemote: true})
	if err != nil || !again.Skipped || len(calledNodes) != before || again.DeepProfileMatterID != m.ID {
		t.Fatal("duplicate profile", again, err)
	}

	// 3. Trip codex AND claude-code too -> all 3 harnesses cooling -> new repo defers cleanly as deferred_quota!
	for _, nid := range []string{"node-managed", "node-attached"} {
		for _, h := range []string{"codex", "claude-code"} {
			if err := st.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
				TenantID:          scope.TenantID,
				NodeID:            nid,
				HarnessInstanceID: h,
				State:             domain.CircuitStateQuotaExhausted,
				CooldownUntil:     &coolUntil,
				UpdatedAt:         now,
			}); err != nil {
				t.Fatalf("trip %s health: %v", h, err)
			}
		}
	}
	if err := st.Repositories().UpsertRepoNodeBinding(ctx, scope, domain.RepoNodeBinding{
		ID: domain.NewID(), TenantID: scope.TenantID, RepositoryID: protoRepo.ID, NodeID: "node-managed",
		MountMode: domain.RepoMountManaged, AccessMode: domain.RepoAccessReadWrite, VerifyStatus: domain.RepoVerifyOKRW,
	}); err != nil {
		t.Fatalf("bind protoRepo: %v", err)
	}
	deferRes, err := eng.RefreshRepositoryProfile(ctx, scope, protoRepo.ID, engine.RefreshRepositoryProfileOptions{
		Mode:        engine.RepoProfileModeDeep,
		Force:       true,
		FetchRemote: true,
	})
	if err != nil {
		t.Fatalf("deep refresh when all harnesses cooling should not fail sync: %v", err)
	}
	if deferRes.DeepProfileStatus != "deferred_quota" || deferRes.DeepProfileMatterID != "" {
		t.Fatalf("expected deferred_quota without creating stuck matter, got %+v", deferRes)
	}

	// 4. Write a Layer-2 card and verify GetProjectMeta lists both index.md and architecture.md!
	if _, err := brain.WriteDoc(ctx, scope, domain.BrainDoc{
		Path:       "spaces/default/repos/core_api/architecture.md",
		SpaceID:    "default",
		Category:   "repos",
		Title:      "Core API Architecture",
		Visibility: domain.VisibilitySpace,
		Body:       "Layered domain -> store -> engine.\n",
	}); err != nil {
		t.Fatalf("write L2 card: %v", err)
	}
	meta, err := eng.GetProjectMeta(ctx, scope, engine.ProjectMetaQuery{SpaceID: "default", ProjectID: "platform", RepoID: "core_api"}, domain.VisibilitySpace)
	if err != nil || len(meta.Projects) != 1 || len(meta.Projects[0].Repos) != 1 {
		t.Fatalf("unexpected GetProjectMeta: err=%v meta=%+v", err, meta)
	}
	if len(meta.Projects[0].Repos[0].ProfileDocs) != 2 {
		t.Fatalf("expected 2 profile docs (index.md + architecture.md), got %+v", meta.Projects[0].Repos[0].ProfileDocs)
	}

	// 5. Failure backoff during periodic sweep.
	cmd.profileFn = func(_ string, _ engine.ProfileRepositoryInput) (domain.SourceProfileSnapshot, error) {
		return domain.SourceProfileSnapshot{}, errors.New("ssh timeout")
	}
	now = now.Add(15 * time.Minute)
	_, _, failed1 := eng.SweepRepositoryProfiles(ctx, scope)
	if failed1 == 0 {
		t.Fatalf("expected failure on first failing sweep")
	}
	refreshed2, skipped2, failed2 := eng.SweepRepositoryProfiles(ctx, scope)
	if refreshed2 != 0 || skipped2 == 0 || failed2 != 0 {
		t.Fatalf("expected backoff skip on second sweep, got refreshed=%d skipped=%d failed=%d", refreshed2, skipped2, failed2)
	}
}
