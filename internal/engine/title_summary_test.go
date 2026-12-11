package engine_test

import (
	"context"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

type stubTitleGen struct {
	title string
	calls int
}

func (g *stubTitleGen) AnswerQuick(_ context.Context, _, _, _ string) (string, error) {
	return "", nil
}

func (g *stubTitleGen) SplitAndTitle(_ context.Context, _ string) ([]engine.SplitSubtask, error) {
	return nil, nil
}

func (g *stubTitleGen) GenerateTitle(_ context.Context, _ string) (string, error) {
	g.calls++
	return g.title, nil
}

func TestSummarizeThreadTitleUpdatesThreadAndLinkedMatter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, t.TempDir()+"/alex.db", obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	eng := engine.NewService(st, obs.NewMetrics())
	scope := domain.DefaultAuthScope()
	gen := &stubTitleGen{title: "alex doctor 定时唤醒统计"}
	eng.SetTriageTestHooks(nil, gen)

	m, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID:       domain.DefaultSpaceID,
		Title:         "在 Alex 项目（open-ale...",
		TitleUnlocked: true,
		Kind:          domain.MatterKindCoding,
		Intent:        "帮我在 Alex 项目（open-alex/alex）做第 2 个自举功能 PR：补充 scheduled_timers 与 overdue_timers 统计",
		SourceChannel: "frontdesk",
	})
	if err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}

	updated, err := eng.SummarizeThreadTitle(ctx, scope, m.ThreadID)
	if err != nil {
		t.Fatalf("SummarizeThreadTitle: %v", err)
	}
	if updated.Title != "alex doctor 定时唤醒统计" || !updated.TitleLocked {
		t.Fatalf("unexpected summarized thread: %+v", updated)
	}
	if gen.calls != 1 {
		t.Fatalf("expected 1 LLM title call, got %d", gen.calls)
	}
	reloadedMatter, err := st.Matters().GetMatter(ctx, scope, m.ID)
	if err != nil {
		t.Fatalf("GetMatter: %v", err)
	}
	if reloadedMatter.Title != "alex doctor 定时唤醒统计" {
		t.Fatalf("expected linked Matter title synced, got %q", reloadedMatter.Title)
	}
}

func TestFrontDeskAutoAnchorTopologyAndAsyncTitle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, t.TempDir()+"/alex.db", obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := engine.NewService(st, obs.NewMetrics())
	defer svc.Close()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID: "node-1", TenantID: scope.TenantID, Name: "Node 1", State: domain.NodeStateOnline,
		CapacitySlots: 4, HarnessInstances: []string{"mock"}, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}

	if _, err := svc.CreateSpace(ctx, scope, engine.CreateSpaceInput{
		ID:   domain.DefaultSpaceID,
		Name: "Personal",
	}); err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}

	projRes, err := svc.CreateProject(ctx, scope, engine.CreateProjectInput{
		SpaceID: domain.DefaultSpaceID,
		Slug:    "alex",
		Title:   "Alex",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	proj := projRes.Project.Project
	repoRes, err := svc.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID:   domain.DefaultSpaceID,
		Name:      "open-alex/alex",
		Slug:      "alex",
		VCSType:   "git",
		RemoteURL: "https://github.com/open-alex/alex.git",
		ProjectID: proj.ID,
		InitialBindings: []engine.RepoBindingSpec{{
			NodeID:       "node-1",
			MountMode:    domain.RepoMountAttached,
			LocalPath:    "/tmp/alex-test",
			AllowPending: true,
		}},
	})
	if err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	repo := repoRes.Repository.Repository
	if len(repoRes.Repository.Bindings) > 0 {
		b := repoRes.Repository.Bindings[0]
		b.VerifyStatus = domain.RepoVerifyOKRW
		if err := st.Repositories().UpsertRepoNodeBinding(ctx, scope, b); err != nil {
			t.Fatalf("UpsertRepoNodeBinding: %v", err)
		}
	}

	gen := &stubTitleGen{title: "多节点滚动升级命令"}
	svc.SetTriageTestHooks(nil, gen)
	updatedCh := make(chan domain.Thread, 1)
	svc.SetThreadUpdatedHook(func(_ string, th domain.Thread) {
		select {
		case updatedCh <- th:
		default:
		}
	})

	// Send prompt naming "Alex 项目（open-alex/alex）" WITHOUT manual project_id or repo_ids.
	res, err := svc.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{
		SpaceID:           domain.DefaultSpaceID,
		Prompt:            "在 Alex 项目（open-alex/alex）帮我重构并实现多节点滚动升级命令，补齐单元测试并提 PR。",
		HarnessInstanceID: "mock",
	})
	if err != nil {
		t.Fatalf("SendFrontDeskMessage: %v", err)
	}
	if len(res.SpawnedStreams) != 1 {
		t.Fatalf("expected 1 spawned stream, got %+v", res)
	}
	spawnedID := res.SpawnedStreams[0].ThreadID

	// Verify topology auto-anchored -> spawned as a tracked Matter under project Alex + repo open-alex/alex!
	th, err := st.Threads().GetThread(ctx, scope, spawnedID)
	if err != nil {
		t.Fatalf("GetThread: %v", err)
	}
	if th.ProjectID != proj.ID || len(th.RepoIDs) != 1 || th.RepoIDs[0] != repo.ID {
		t.Fatalf("expected auto-anchored project=%s repo=%s, got project=%s repos=%v", proj.ID, repo.ID, th.ProjectID, th.RepoIDs)
	}
	if th.Kind != domain.ThreadKindMatter {
		t.Fatalf("expected auto-anchored spawn to become a tracked Matter, got kind=%s", th.Kind)
	}

	// Verify async background title summarization fires and updates both Thread & Matter.
	select {
	case updated := <-updatedCh:
		if updated.ID != spawnedID || updated.Title != "多节点滚动升级命令" {
			t.Fatalf("unexpected async title update: %+v", updated)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for async title summary hook")
	}
	m, ok, err := st.Matters().GetMatterByThread(ctx, scope, spawnedID)
	if err != nil || !ok {
		t.Fatalf("GetMatterByThread: ok=%v err=%v", ok, err)
	}
	if m.Title != "多节点滚动升级命令" {
		t.Fatalf("expected linked Matter title updated asynchronously, got %q", m.Title)
	}
}
