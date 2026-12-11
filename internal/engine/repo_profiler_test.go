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

type stubProfileEnrichLLM struct {
	calls int
	out   engine.RepoProfileEnrichOutput
	err   error
}

func (s *stubProfileEnrichLLM) ExpandSearchQueries(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (s *stubProfileEnrichLLM) DistillTopic(_ context.Context, title, _ string) (engine.DistilledTopic, error) {
	return engine.DistilledTopic{Title: title}, nil
}

func (s *stubProfileEnrichLLM) EnrichRepoProfile(_ context.Context, _ engine.RepoProfileEnrichInput) (engine.RepoProfileEnrichOutput, error) {
	s.calls++
	if s.err != nil {
		return engine.RepoProfileEnrichOutput{}, s.err
	}
	return s.out, nil
}

func TestRepoProfilerMultiNodeDedupFencesManualNotesAndRelationPrecedence(t *testing.T) {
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

	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	eng.SetClock(func() time.Time { return now })

	scope := domain.DefaultAuthScope()
	// Register two online nodes: node-attached and node-managed (both advertising NodeCapRepoProfile).
	for _, n := range []domain.Node{
		{ID: "node-attached", TenantID: scope.TenantID, Name: "Mac", State: domain.NodeStateOnline, Capabilities: []string{domain.NodeCapRepoProfile}},
		{ID: "node-managed", TenantID: scope.TenantID, Name: "Devbox", State: domain.NodeStateOnline, Capabilities: []string{domain.NodeCapRepoProfile}},
	} {
		if err := st.Nodes().UpsertNode(ctx, scope, n); err != nil {
			t.Fatalf("upsert node %s: %v", n.ID, err)
		}
	}

	// Create Space + Project + two sibling Repositories.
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
		Slug:             "core-api",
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

	// Bind apiRepo to BOTH node-attached and node-managed to test single-node dedup preference.
	for _, b := range []domain.RepoNodeBinding{
		{ID: domain.NewID(), TenantID: scope.TenantID, RepositoryID: apiRepo.ID, NodeID: "node-attached", MountMode: domain.RepoMountAttached, LocalPath: "/tmp/core-api", AccessMode: domain.RepoAccessReadWrite, VerifyStatus: domain.RepoVerifyOKRW},
		{ID: domain.NewID(), TenantID: scope.TenantID, RepositoryID: apiRepo.ID, NodeID: "node-managed", MountMode: domain.RepoMountManaged, AccessMode: domain.RepoAccessReadWrite, VerifyStatus: domain.RepoVerifyOKRW},
	} {
		if err := st.Repositories().UpsertRepoNodeBinding(ctx, scope, b); err != nil {
			t.Fatalf("upsert binding: %v", err)
		}
	}

	var calledNodes []string
	currentRev := "11111111111111111111"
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
			OK:            true,
			VCSType:       string(domain.RepoVCSGit),
			RevisionKey:   currentRev,
			DefaultBranch: "main",
			Fetched:       req.FetchRemote,
			TotalFiles:    42,
			TopEntries:    []string{"cmd/", "internal/", "go.mod", "README.md"},
			Languages:     map[string]int{"go": 30, "sql": 5},
			Manifests:     []string{"go.mod"},
			ModuleNames:   []string{"github.com/acme/core-api"},
			RawDeps: []domain.ProfileManifestDep{
				{Kind: "go_mod", Target: "github.com/acme/shared-proto", Evidence: "go.mod"},
			},
			DocExcerpts: []domain.ProfileDocExcerpt{
				{Path: "README.md", Headings: []string{"Core API", "Deployment"}, Excerpt: "Core API orchestrates services."},
			},
		}, nil
	}

	llm := &stubProfileEnrichLLM{
		out: engine.RepoProfileEnrichOutput{
			Summary: "Core API orchestrates platform requests and consumes shared-proto contracts.",
			Tags:    []string{"orchestrator", "rpc"},
			InferredRelations: []domain.BrainRelation{
				// Attempts to overwrite deterministic depends_on edge -> MUST be ignored in favor of deterministic!
				{Type: "depends_on", Target: "repo:shared-proto", Confidence: 0.55, Evidence: "llm-guess.md"},
				// New inferred calls edge with valid evidence -> MUST be kept!
				{Type: "calls", Target: "repo:shared-proto", Confidence: 0.80, Evidence: "spaces/default/adrs/adr-01.md"},
			},
		},
	}
	eng.SetSAG2Providers(nil, llm)

	// 1. First profile refresh: must prefer node-managed, write repo + project docs, and honor edge precedence.
	res, err := eng.RefreshRepositoryProfile(ctx, scope, apiRepo.ID, engine.RefreshRepositoryProfileOptions{Force: true, FetchRemote: true})
	if err != nil {
		t.Fatalf("first refresh: %v", err)
	}
	if res.NodeID != "node-managed" || len(calledNodes) != 1 || calledNodes[0] != "node-managed" {
		t.Fatalf("expected single-node dedup to prefer managed node, got node=%s called=%v", res.NodeID, calledNodes)
	}
	if !res.UsedLLM || !res.Fetched || res.ProfilePath != "spaces/default/knowledge/repo-core-api.md" {
		t.Fatalf("unexpected refresh result: %+v", res)
	}

	doc, err := brain.ReadDoc(ctx, scope, res.ProfilePath, domain.VisibilityPrivate)
	if err != nil {
		t.Fatalf("read generated repo profile: %v", err)
	}
	if doc.EntityID != "repo:core-api" || doc.EntityType != "repository" || doc.Revision != currentRev {
		t.Fatalf("unexpected frontmatter metadata: %+v", doc)
	}
	// Check edge precedence: depends_on must remain deterministic (go.mod), calls must be inferred.
	var sawDetDep, sawInfCalls bool
	for _, rel := range doc.Relations {
		if rel.Type == "depends_on" && rel.Target == "repo:shared-proto" {
			if rel.Source != "deterministic" || rel.Evidence != "go.mod" {
				t.Fatalf("inferred edge overwrote deterministic edge: %+v", rel)
			}
			sawDetDep = true
		}
		if rel.Type == "calls" && rel.Target == "repo:shared-proto" && rel.Source == "inferred" {
			sawInfCalls = true
		}
	}
	if !sawDetDep || !sawInfCalls {
		t.Fatalf("expected both deterministic depends_on and inferred calls relations, got %+v", doc.Relations)
	}

	// Verify linked project overview doc was also generated.
	if _, err := brain.ReadDoc(ctx, scope, "spaces/default/projects/platform.md", domain.VisibilityPrivate); err != nil {
		t.Fatalf("expected project overview doc: %v", err)
	}

	// 2. Append manual notes and manual frontmatter relation, then advance clock past cooldown and change revision.
	doc.Body += "\n## 人工备注与隐性约定\n- 严禁在事务内调用外部 RPC。\n"
	doc.Relations = append(doc.Relations, domain.BrainRelation{
		Type:     "documents",
		Target:   "adr:001",
		Source:   "manual",
		Evidence: "human",
	})
	if _, err := brain.WriteDoc(ctx, scope, doc); err != nil {
		t.Fatalf("write manual edits: %v", err)
	}

	// Within 10m cooldown -> non-force refresh MUST skip without calling Node or LLM.
	now = now.Add(3 * time.Minute)
	skipRes, err := eng.RefreshRepositoryProfile(ctx, scope, apiRepo.ID, engine.RefreshRepositoryProfileOptions{Force: false, FetchRemote: true})
	if err != nil || !skipRes.Skipped || skipRes.SkipReason != "cooldown" {
		t.Fatalf("expected cooldown skip, got res=%+v err=%v", skipRes, err)
	}

	// Past cooldown, same revision -> Node returns Unchanged, skips Brain rewrite and LLM!
	now = now.Add(15 * time.Minute)
	llmBefore := llm.calls
	unchangedRes, err := eng.RefreshRepositoryProfile(ctx, scope, apiRepo.ID, engine.RefreshRepositoryProfileOptions{Force: false, FetchRemote: true})
	if err != nil || !unchangedRes.Unchanged || llm.calls != llmBefore {
		t.Fatalf("expected unchanged short-circuit without LLM call, got res=%+v llmCalls=%d->%d err=%v", unchangedRes, llmBefore, llm.calls, err)
	}

	// New revision -> refreshes fenced sections while PRESERVING manual notes and manual relation!
	currentRev = "22222222222222222222"
	now = now.Add(15 * time.Minute)
	if _, err := eng.RefreshRepositoryProfile(ctx, scope, apiRepo.ID, engine.RefreshRepositoryProfileOptions{Force: false, FetchRemote: true}); err != nil {
		t.Fatalf("refresh on new rev: %v", err)
	}
	docAfter, err := brain.ReadDoc(ctx, scope, res.ProfilePath, domain.VisibilityPrivate)
	if err != nil {
		t.Fatalf("read refreshed doc: %v", err)
	}
	if !strings.Contains(docAfter.Body, "严禁在事务内调用外部 RPC") {
		t.Fatalf("manual notes section was lost after refresh: %s", docAfter.Body)
	}
	sawManualRel := false
	for _, rel := range docAfter.Relations {
		if rel.Type == "documents" && rel.Target == "adr:001" && rel.Source == "manual" {
			sawManualRel = true
		}
	}
	if !sawManualRel {
		t.Fatalf("manual frontmatter relation was lost after refresh: %+v", docAfter.Relations)
	}

	// 3. GetProjectMeta returns cached project + repo metadata without shelling out.
	meta, err := eng.GetProjectMeta(ctx, scope, engine.ProjectMetaQuery{SpaceID: "default", ProjectID: "platform"}, domain.VisibilitySpace)
	if err != nil {
		t.Fatalf("GetProjectMeta: %v", err)
	}
	if len(meta.Projects) != 1 || len(meta.Projects[0].Repos) != 2 {
		t.Fatalf("unexpected project meta: %+v", meta)
	}

	// 4. Failure backoff during periodic sweep.
	cmd.profileFn = func(_ string, _ engine.ProfileRepositoryInput) (domain.SourceProfileSnapshot, error) {
		return domain.SourceProfileSnapshot{}, errors.New("ssh timeout")
	}
	now = now.Add(15 * time.Minute)
	_, _, failed1 := eng.SweepRepositoryProfiles(ctx, scope)
	if failed1 == 0 {
		t.Fatalf("expected failure on first failing sweep")
	}
	// Immediate second sweep must skip backed-off repo!
	refreshed2, skipped2, failed2 := eng.SweepRepositoryProfiles(ctx, scope)
	if refreshed2 != 0 || skipped2 == 0 || failed2 != 0 {
		t.Fatalf("expected exponential backoff skip on second sweep, got refreshed=%d skipped=%d failed=%d", refreshed2, skipped2, failed2)
	}
}
