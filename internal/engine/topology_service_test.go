package engine_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

type fakeRepoCommander struct {
	verifyFn  func(nodeID string, req engine.VerifyRepoAccessInput) (engine.VerifyRepoAccessOutcome, error)
	profileFn func(nodeID string, req engine.ProfileRepositoryInput) (domain.SourceProfileSnapshot, error)
	cleanedUp []string
}

func (f *fakeRepoCommander) CancelRun(context.Context, string, string, string) error { return nil }
func (f *fakeRepoCommander) ResolvePermission(context.Context, string, string, string, string, string) error {
	return nil
}
func (f *fakeRepoCommander) RollbackCheckpoint(context.Context, string, string, string, string, string) error {
	return nil
}
func (f *fakeRepoCommander) RebaseWorktree(context.Context, string, string, string, string, bool) (engine.RebaseOutcome, error) {
	return engine.RebaseOutcome{}, nil
}
func (f *fakeRepoCommander) MergeWorktree(context.Context, string, string, string, string, string, string, bool) (engine.MergeBranchOutcome, error) {
	return engine.MergeBranchOutcome{}, nil
}
func (f *fakeRepoCommander) VerifyRepoAccess(_ context.Context, nodeID string, req engine.VerifyRepoAccessInput) (engine.VerifyRepoAccessOutcome, error) {
	if f.verifyFn != nil {
		return f.verifyFn(nodeID, req)
	}
	return engine.VerifyRepoAccessOutcome{
		OK:                    true,
		VerifyStatus:          domain.RepoVerifyOKRW,
		ResolvedDefaultBranch: "main",
	}, nil
}
func (f *fakeRepoCommander) CleanupWorkspace(_ context.Context, nodeID string, req engine.CleanupWorkspaceInput) (engine.CleanupWorkspaceOutcome, error) {
	f.cleanedUp = append(f.cleanedUp, nodeID+":"+req.TargetRelPath)
	return engine.CleanupWorkspaceOutcome{OK: true, Removed: true}, nil
}

func (f *fakeRepoCommander) ProfileRepository(_ context.Context, nodeID string, req engine.ProfileRepositoryInput) (domain.SourceProfileSnapshot, error) {
	if f.profileFn != nil {
		return f.profileFn(nodeID, req)
	}
	return domain.SourceProfileSnapshot{
		OK:          true,
		VCSType:     req.VCSType,
		RevisionKey: "abc1234567890",
		TotalFiles:  1,
		TopEntries:  []string{"README.md"},
	}, nil
}

func openTopologyTestEnv(t *testing.T) (*sqlite.Store, *engine.Service, *fakeRepoCommander, domain.AuthScope) {
	t.Helper()
	ctx := context.Background()
	home, err := fsroot.ResolveHome(filepath.Join(t.TempDir(), "alex"))
	if err != nil {
		t.Fatal(err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hubRoot.Close() })
	st, err := sqlite.Open(ctx, hubRoot.DBPath(), obs.NewMetrics())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	eng := engine.NewService(st, obs.NewMetrics())
	cmd := &fakeRepoCommander{}
	eng.SetCommander(cmd)
	eng.SetArtifactStore(hubRoot)
	scope := domain.AuthScope{TenantID: domain.DefaultTenantID, UserID: domain.DefaultOwnerUserID}
	for _, nid := range []string{"node-a", "node-b"} {
		if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
			ID:               nid,
			Name:             nid,
			State:            domain.NodeStateOnline,
			HarnessInstances: []string{"mock"},
			CapacitySlots:    4,
			DiskFreeBytes:    20 * 1024 * 1024 * 1024,
		}); err != nil {
			t.Fatal(err)
		}
	}
	return st, eng, cmd, scope
}

func TestTopologyAutoExpansionLockAndRetraction(t *testing.T) {
	ctx := context.Background()
	_, eng, _, scope := openTopologyTestEnv(t)

	if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
		ID:              "eng",
		Name:            "Engineering",
		NodePolicyMode:  domain.NodePolicyExplicit,
		ExplicitNodeIDs: []string{"node-a"},
	}); err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	// Repository without bindings is rejected.
	if _, err := eng.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID:   "eng",
		Slug:      "empty",
		RemoteURL: "https://example.com/org/empty.git",
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for zero bindings, got %v", err)
	}
	// Register repo on node-a and node-b -> Space auto-expands derived node-b.
	repoRes, err := eng.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID:   "eng",
		Slug:      "core-api",
		RemoteURL: "https://example.com/org/core-api.git",
		InitialBindings: []engine.RepoBindingSpec{
			{NodeID: "node-a", MountMode: domain.RepoMountManaged},
			{NodeID: "node-b", MountMode: domain.RepoMountManaged},
		},
	})
	if err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if len(repoRes.AutoExpanded) == 0 || !slices.Contains(repoRes.AutoExpanded[0].AddedNodeIDs, "node-b") {
		t.Fatalf("expected space auto-expansion with node-b, got %+v", repoRes.AutoExpanded)
	}
	// Locking space boundary while node-b is derived must return ErrNodeBoundaryLocked (409).
	lock := true
	if _, err := eng.UpdateSpaceNodePolicy(ctx, scope, "eng", engine.UpdateSpaceNodePolicyInput{
		NodePolicyMode:   domain.NodePolicyExplicit,
		LockNodeBoundary: &lock,
	}); !errors.Is(err, domain.ErrNodeBoundaryLocked) {
		t.Fatalf("expected ErrNodeBoundaryLocked, got %v", err)
	}
	// Link repo to project and verify delete is blocked while linked.
	projRes, err := eng.CreateProject(ctx, scope, engine.CreateProjectInput{
		SpaceID: "eng",
		Slug:    "backend",
		Title:   "Backend",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if _, err := eng.LinkProjectRepository(ctx, scope, projRes.Project.Project.ID, engine.LinkProjectRepositoryInput{
		RepositoryID: repoRes.Repository.Repository.ID,
		Alias:        "api",
		IsPrimary:    true,
	}); err != nil {
		t.Fatalf("LinkProjectRepository: %v", err)
	}
	if err := eng.DeleteRepository(ctx, scope, repoRes.Repository.Repository.ID, false); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict deleting linked repo, got %v", err)
	}
	// Unbind node-b -> derived node retracts cleanly.
	if _, err := eng.UnbindRepositoryNode(ctx, scope, repoRes.Repository.Repository.ID, "node-b", true); err != nil {
		t.Fatalf("UnbindRepositoryNode(node-b): %v", err)
	}
	// Cannot unbind the last remaining node binding.
	if _, err := eng.UnbindRepositoryNode(ctx, scope, repoRes.Repository.Repository.ID, "node-a", false); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict unbinding last node, got %v", err)
	}
	spView, err := eng.GetSpace(ctx, scope, "eng")
	if err != nil {
		t.Fatal(err)
	}
	if len(spView.NodeBinding.DerivedNodeIDs) != 0 {
		t.Fatalf("expected derived nodes to retract to empty, got %v", spView.NodeBinding.DerivedNodeIDs)
	}
	// Locking boundary now succeeds.
	if _, err := eng.UpdateSpaceNodePolicy(ctx, scope, "eng", engine.UpdateSpaceNodePolicyInput{
		NodePolicyMode:   domain.NodePolicyExplicit,
		LockNodeBoundary: &lock,
	}); err != nil {
		t.Fatalf("expected locking boundary to succeed after retraction, got %v", err)
	}
}

func TestSchedulerWeightsDisjointAndLabelConflict(t *testing.T) {
	if _, err := engine.MergeRequiredLabels(
		map[string]string{"env": "prod"},
		map[string]string{"env": "staging"},
	); !errors.Is(err, domain.ErrLabelConflict) {
		t.Fatalf("expected ErrLabelConflict, got %v", err)
	}

	r1 := engine.RepoScheduleRequirement{
		RepositoryID: "r1",
		Slug:         "web",
		CacheKey:     "eng/web",
		AccessMode:   domain.RepoAccessReadWrite,
		Bindings:     map[string]domain.RepoNodeBinding{"node-a": {NodeID: "node-a", MountMode: domain.RepoMountManaged, VerifyStatus: domain.RepoVerifyOKRW}},
	}
	r2 := engine.RepoScheduleRequirement{
		RepositoryID: "r2",
		Slug:         "ml",
		CacheKey:     "eng/ml",
		AccessMode:   domain.RepoAccessReadWrite,
		Bindings:     map[string]domain.RepoNodeBinding{"node-b": {NodeID: "node-b", MountMode: domain.RepoMountManaged, VerifyStatus: domain.RepoVerifyOKRW}},
	}
	if err := engine.CheckDisjointRepoNodes([]engine.RepoScheduleRequirement{r1, r2}); !errors.Is(err, domain.ErrDisjointRepoNodes) {
		t.Fatalf("expected ErrDisjointRepoNodes, got %v", err)
	}

	now := time.Now().UTC()
	nodes := []domain.Node{
		{ID: "node-a", State: domain.NodeStateOnline, CapacitySlots: 4, ActiveSlots: 0, CPUUsage: 0.1, DiskFreeBytes: 2 * 1024 * 1024 * 1024, HarnessInstances: []string{"mock"}},
		{ID: "node-b", State: domain.NodeStateOnline, CapacitySlots: 4, ActiveSlots: 0, CPUUsage: 0.1, DiskFreeBytes: 10 * 1024 * 1024 * 1024, CachedRepoKeys: []string{"eng/web"}, HarnessInstances: []string{"mock"}},
		{ID: "node-c", State: domain.NodeStateOnline, CapacitySlots: 4, ActiveSlots: 0, CPUUsage: 0.1, DiskFreeBytes: 10 * 1024 * 1024 * 1024, HarnessInstances: []string{"mock"}},
	}
	sharedRepo := engine.RepoScheduleRequirement{
		RepositoryID: "r1",
		Slug:         "web",
		CacheKey:     "eng/web",
		AccessMode:   domain.RepoAccessReadWrite,
		Bindings: map[string]domain.RepoNodeBinding{
			"node-a": {NodeID: "node-a", MountMode: domain.RepoMountManaged, VerifyStatus: domain.RepoVerifyOKRW},
			"node-b": {NodeID: "node-b", MountMode: domain.RepoMountManaged, VerifyStatus: domain.RepoVerifyOKRW},
			"node-c": {NodeID: "node-c", MountMode: domain.RepoMountManaged, VerifyStatus: domain.RepoVerifyOKRW},
		},
	}
	res, err := engine.PickNode(nodes, nil, engine.ScheduleRequest{
		HarnessInstanceID: "mock",
		RequiredRepos:     []engine.RepoScheduleRequirement{sharedRepo},
		Now:               now,
	})
	if err != nil {
		t.Fatalf("PickNode: %v", err)
	}
	// node-a eliminated by 5 GiB repo disk floor; node-b wins over uncached node-c (20 vs 5 locality pts).
	if res.ChosenID != "node-b" {
		t.Fatalf("expected node-b, got %s (decisions=%+v)", res.ChosenID, res.Decisions)
	}
	if res.Decisions[0].Reason != "low_disk_space" {
		t.Fatalf("expected node-a low_disk_space, got %q", res.Decisions[0].Reason)
	}

	// Non-repo project task gives +15 locality boost to ProjectMinNodeIDs while allowing other nodes.
	nonRepoRes, err := engine.PickNode(nodes, nil, engine.ScheduleRequest{
		HarnessInstanceID: "mock",
		ProjectMinNodeIDs: []string{"node-c"},
		Now:               now,
	})
	if err != nil || nonRepoRes.ChosenID != "node-c" {
		t.Fatalf("expected node-c via Min(P) locality, got %s (err=%v)", nonRepoRes.ChosenID, err)
	}
}

func TestArtifactsIsolationLockedPassthroughAndDelegationDepth(t *testing.T) {
	ctx := context.Background()
	_, eng, _, scope := openTopologyTestEnv(t)

	for _, id := range []string{"space-a", "space-b"} {
		if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
			ID:               id,
			Name:             id,
			NodePolicyMode:   domain.NodePolicyExplicit,
			LockNodeBoundary: true,
			ExplicitNodeIDs:  []string{"node-a", "node-b"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	body := []byte("diff --git a/main.go b/main.go\n+hello\n")
	wantSum := sha256.Sum256(body)
	art, err := eng.PutArtifact(ctx, scope, engine.PutArtifactInput{
		SpaceID:    "space-a",
		Visibility: domain.VisibilitySpace,
		Name:       "fix.patch",
		MediaType:  "text/x-diff",
		Body:       bytes.NewReader(body),
	})
	if err != nil {
		t.Fatalf("PutArtifact in locked space must pass through: %v", err)
	}
	if art.SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("sha mismatch: got %s", art.SHA256)
	}
	// Same space succeeds.
	_, got, err := eng.GetArtifact(ctx, scope, art.ID, "space-a", domain.VisibilityPrivate)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("GetArtifact same space failed: err=%v", err)
	}
	// Cross-space read denied.
	if _, _, err := eng.GetArtifact(ctx, scope, art.ID, "space-b", domain.VisibilityPrivate); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden on cross-space read, got %v", err)
	}
	// Exceeding caller visibility ceiling denied.
	if _, _, err := eng.GetArtifact(ctx, scope, art.ID, "space-a", domain.VisibilityExternalSafe); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden on visibility escalation, got %v", err)
	}
	// Oversized (> 16 MiB) rejected.
	big := make([]byte, domain.MaxArtifactBytes+1)
	if _, err := eng.PutArtifact(ctx, scope, engine.PutArtifactInput{
		SpaceID: "space-a",
		Name:    "too-big.bin",
		Body:    bytes.NewReader(big),
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for oversized artifact, got %v", err)
	}

	// Async delegation depth: root (0) -> child (1) -> grandchild (2) -> great-grandchild (3) allowed; depth 4 denied.
	m0, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{SpaceID: "space-a", Title: "root"})
	if err != nil {
		t.Fatal(err)
	}
	m1, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{SpaceID: "space-a", ParentMatterID: m0.ID, Title: "d1"})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{SpaceID: "space-a", ParentMatterID: m1.ID, Title: "d2"})
	if err != nil {
		t.Fatal(err)
	}
	m3, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{SpaceID: "space-a", ParentMatterID: m2.ID, Title: "d3"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{SpaceID: "space-a", ParentMatterID: m3.ID, Title: "d4"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden at delegation depth 4, got %v", err)
	}
}

func TestCreateProjectInitialRepositoriesAndLinkedProjects(t *testing.T) {
	ctx := context.Background()
	_, eng, _, scope := openTopologyTestEnv(t)

	for _, sp := range []string{"space-a", "space-b"} {
		if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
			ID:             sp,
			Name:           sp,
			NodePolicyMode: domain.NodePolicyAll,
		}); err != nil {
			t.Fatalf("CreateSpace(%s): %v", sp, err)
		}
	}

	repoA1, err := eng.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID:   "space-a",
		Slug:      "service-api",
		Name:      "Service API",
		RemoteURL: "https://example.com/org/service-api.git",
		InitialBindings: []engine.RepoBindingSpec{
			{NodeID: "node-a", MountMode: domain.RepoMountManaged},
		},
	})
	if err != nil {
		t.Fatalf("CreateRepository(service-api): %v", err)
	}
	repoA2, err := eng.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID:   "space-a",
		Slug:      "ops-docs",
		Name:      "Ops Docs",
		RemoteURL: "https://example.com/org/ops-docs.git",
		InitialBindings: []engine.RepoBindingSpec{
			{NodeID: "node-b", MountMode: domain.RepoMountAttached, LocalPath: "/srv/ops-docs"},
		},
	})
	if err != nil {
		t.Fatalf("CreateRepository(ops-docs): %v", err)
	}
	repoB, err := eng.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID:   "space-b",
		Slug:      "other-space-repo",
		RemoteURL: "https://example.com/org/other.git",
		InitialBindings: []engine.RepoBindingSpec{
			{NodeID: "node-a", MountMode: domain.RepoMountManaged},
		},
	})
	if err != nil {
		t.Fatalf("CreateRepository(other-space-repo): %v", err)
	}

	// Cross-space initial repository must fail and roll back project creation atomically.
	if _, err := eng.CreateProject(ctx, scope, engine.CreateProjectInput{
		SpaceID: "space-a",
		Slug:    "cross-space",
		Title:   "Cross Space",
		InitialRepositories: []engine.LinkProjectRepositoryInput{
			{RepositoryID: repoA1.Repository.Repository.ID},
			{RepositoryID: repoB.Repository.Repository.ID},
		},
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for cross-space initial repository, got %v", err)
	}

	// Duplicate alias must also fail and roll back project creation.
	if _, err := eng.CreateProject(ctx, scope, engine.CreateProjectInput{
		SpaceID: "space-a",
		Slug:    "dup-alias",
		Title:   "Dup Alias",
		InitialRepositories: []engine.LinkProjectRepositoryInput{
			{RepositoryID: repoA1.Repository.Repository.ID, Alias: "main"},
			{RepositoryID: repoA2.Repository.Repository.ID, Alias: "main"},
		},
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for duplicate alias, got %v", err)
	}

	projectsAfterRollback, err := eng.ListProjects(ctx, scope, "space-a", true)
	if err != nil {
		t.Fatalf("ListProjects after rollback: %v", err)
	}
	if len(projectsAfterRollback) != 0 {
		t.Fatalf("expected 0 projects after failed transactional creates, got %d", len(projectsAfterRollback))
	}

	// Happy path: create project with two initial repositories in one transaction.
	created, err := eng.CreateProject(ctx, scope, engine.CreateProjectInput{
		SpaceID: "space-a",
		Slug:    "platform",
		Title:   "Platform",
		InitialRepositories: []engine.LinkProjectRepositoryInput{
			{RepositoryID: repoA1.Repository.Repository.ID, Alias: "api", IsPrimary: true},
			{RepositoryID: repoA2.Repository.Repository.ID},
		},
	})
	if err != nil {
		t.Fatalf("CreateProject with initial repos: %v", err)
	}
	if len(created.Project.Repositories) != 2 {
		t.Fatalf("expected 2 linked repositories, got %d", len(created.Project.Repositories))
	}

	listed, err := eng.ListRepositories(ctx, scope, "space-a")
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("expected 2 repos in space-a, got %d", len(listed))
	}
	for _, rv := range listed {
		if rv.LinkedProjectCount != 1 || len(rv.LinkedProjects) != 1 {
			t.Fatalf("repo %s expected 1 linked project, got count=%d items=%+v", rv.Repository.Slug, rv.LinkedProjectCount, rv.LinkedProjects)
		}
		if rv.LinkedProjects[0].ProjectID != created.Project.Project.ID || rv.LinkedProjects[0].Title != "Platform" {
			t.Fatalf("unexpected linked project summary on %s: %+v", rv.Repository.Slug, rv.LinkedProjects[0])
		}
	}

	single, err := eng.GetRepository(ctx, scope, repoA1.Repository.Repository.ID)
	if err != nil {
		t.Fatalf("GetRepository: %v", err)
	}
	if len(single.LinkedProjects) != 1 || single.LinkedProjects[0].Alias != "api" || !single.LinkedProjects[0].IsPrimary {
		t.Fatalf("unexpected single repo linked_projects: %+v", single.LinkedProjects)
	}

	// Verify canonical EffectiveRepoBindingPathHint formatting for managed vs attached bindings.
	managedHint := domain.EffectiveRepoBindingPathHint("hub-1", single.Repository, single.Bindings[0])
	wantManaged := "nodes/node-a/hubs/hub-1/repos/" + scope.TenantID + "/space-a/service-api.git"
	if managedHint != wantManaged {
		t.Fatalf("managed hint = %q, want %q", managedHint, wantManaged)
	}
	defaultHubHint := domain.EffectiveRepoBindingPathHint("", single.Repository, single.Bindings[0])
	wantDefault := "nodes/node-a/hubs/default/repos/" + scope.TenantID + "/space-a/service-api.git"
	if defaultHubHint != wantDefault {
		t.Fatalf("default hub managed hint = %q, want %q", defaultHubHint, wantDefault)
	}
	attachedSingle, err := eng.GetRepository(ctx, scope, repoA2.Repository.Repository.ID)
	if err != nil {
		t.Fatalf("GetRepository(ops-docs): %v", err)
	}
	if got := domain.EffectiveRepoBindingPathHint("hub-1", attachedSingle.Repository, attachedSingle.Bindings[0]); got != "/srv/ops-docs" {
		t.Fatalf("attached hint = %q, want /srv/ops-docs", got)
	}
}

func TestProbeRepoRemote(t *testing.T) {
	t.Parallel()
	_, eng, cmd, scope := openTopologyTestEnv(t)
	ctx := context.Background()

	var seenReq engine.VerifyRepoAccessInput
	var seenNode string
	cmd.verifyFn = func(nodeID string, req engine.VerifyRepoAccessInput) (engine.VerifyRepoAccessOutcome, error) {
		seenNode = nodeID
		seenReq = req
		return engine.VerifyRepoAccessOutcome{
			OK:                    true,
			VerifyStatus:          domain.RepoVerifyOKRO,
			NormalizedOrigin:      "git.example.com/acme/service",
			ResolvedDefaultBranch: "master",
		}, nil
	}

	out, err := eng.ProbeRepoRemote(ctx, scope, "node-a", "git@git.example.com:acme/service.git", "")
	if err != nil {
		t.Fatalf("ProbeRepoRemote: %v", err)
	}
	if !out.OK || out.ResolvedDefaultBranch != "master" {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	if seenNode != "node-a" || seenReq.MountMode != domain.RepoMountManaged || seenReq.VCSType != string(domain.RepoVCSGit) || seenReq.AccessMode != domain.RepoAccessReadOnly {
		t.Fatalf("unexpected verify request: node=%s req=%+v", seenNode, seenReq)
	}

	if _, err := eng.ProbeRepoRemote(ctx, scope, "node-a", "not-a-valid-url", domain.RepoAccessReadOnly); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad remote, got %v", err)
	}
}
