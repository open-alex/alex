package engine_test

import (
	"context"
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

type stubDistillLLM struct{}

func (stubDistillLLM) ExpandSearchQueries(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (stubDistillLLM) DistillTopic(_ context.Context, title, _ string) (engine.DistilledTopic, error) {
	return engine.DistilledTopic{
		Title:     title,
		Aliases:   []string{"SAG2", "知识库检索"},
		Summary:   "确定使用独立 cache/sag2.db 承载衍生 CJK 索引，避免与主库锁竞争。",
		Decisions: []string{"衍生索引与核心数据物理分目录"},
		Pitfalls:  []string{"不要在 L0 前缀注入实时时间戳，否则破坏 Prompt Cache"},
		OwnerSuggestions: []engine.DistilledOwnerHint{
			{
				Field:        "preferences",
				ProposedText: "所有衍生缓存统一放 cache/ 目录，排除出备份",
				Reason:       "用户反复强调单根目录与磁盘副作用治理",
			},
		},
	}, nil
}

func TestSedimentThreadArchivesToBrainAndEmitsL0SuggestionWithoutSilentOverwrite(t *testing.T) {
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

	idx, err := sqlite.OpenSAG2(ctx, filepath.Join(dir, "sag2.db"))
	if err != nil {
		t.Fatalf("open sag2: %v", err)
	}
	defer idx.Close()

	brain := fsroot.NewBrainStore(hubRoot)
	eng := engine.NewService(st, obs.NewMetrics())
	eng.SetBrainStore(brain)
	eng.SetSAG2Index(idx)
	eng.SetSAG2Providers(nil, stubDistillLLM{})
	brain.SetOnWriteHook(func(ctx context.Context, scope domain.AuthScope, doc domain.BrainDoc) {
		_ = eng.IndexBrainDoc(ctx, scope, doc)
	})

	scope := domain.DefaultAuthScope()
	th, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: "personal",
		Title:   "SAG2 知识库架构拍板",
	})
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}

	// Seed initial L0 profile to verify SedimentThread NEVER overwrites it silently.
	if _, err := eng.SaveOwnerProfile(ctx, scope, domain.OwnerProfile{
		Name:        "Alice",
		Location:    "Hangzhou",
		Timezone:    "Asia/Shanghai",
		Preferences: "- Original guardrail",
	}); err != nil {
		t.Fatalf("save owner: %v", err)
	}

	// Seed a turn so transcript is non-empty for LLM distillation.
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		ThreadID:      th.ID,
		UserText:      "所有衍生缓存放 cache/ 目录，排除出备份",
		AssistantText: "已确定方案：sag2.db 放 cache/。",
		Status:        domain.TurnStatusSucceeded,
	}); err != nil {
		t.Fatalf("create turn: %v", err)
	}

	res, err := eng.SedimentThread(ctx, scope, th.ID, true)
	if err != nil {
		t.Fatalf("sediment thread: %v", err)
	}
	if !res.UsedLLM || !res.ThreadArchived || !strings.HasPrefix(res.ArchivePath, "spaces/personal/archive/") {
		t.Fatalf("unexpected sediment result: %+v", res)
	}
	if len(res.SuggestionsCreated) != 1 {
		t.Fatalf("expected 1 pending owner suggestion, got %+v", res.SuggestionsCreated)
	}

	// Verify L0 profile was NOT silently modified!
	profileBefore, err := eng.GetOwnerProfile(ctx, scope)
	if err != nil {
		t.Fatalf("get owner before accept: %v", err)
	}
	if strings.Contains(profileBefore.Preferences, "衍生缓存") {
		t.Fatalf("L0 profile must NOT be silently mutated before owner acceptance: %q", profileBefore.Preferences)
	}

	// Verify archived card is immediately searchable via SAG2!
	searchRes, err := eng.SearchSAG2(ctx, scope, "personal", "知识库检索 衍生索引", domain.VisibilityPrivate, 5)
	if err != nil || len(searchRes.Hits) == 0 {
		t.Fatalf("expected sedimented archive to be immediately searchable in SAG2: err=%v hits=%+v", err, searchRes.Hits)
	}
}

func TestSedimentThreadIdempotentAcrossDaysAndAutoTriggers(t *testing.T) {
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
	eng := engine.NewService(st, obs.NewMetrics())
	defer eng.Close()
	eng.SetBrainStore(brain)
	eng.SetSAG2Providers(nil, stubDistillLLM{})

	day1 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	now := day1
	eng.SetClock(func() time.Time { return now })

	scope := domain.DefaultAuthScope()
	// 1. Idempotent overwrite across different dates + suggestion deduplication.
	th1, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: "default",
		Title:   "幂等沉降验证",
	})
	if err != nil {
		t.Fatalf("create th1: %v", err)
	}
	for i := range 2 {
		if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID:            domain.NewID(),
			TenantID:      scope.TenantID,
			ThreadID:      th1.ID,
			UserText:      "第 " + string(rune('1'+i)) + " 轮需求",
			AssistantText: "第 " + string(rune('1'+i)) + " 轮结论",
			Status:        domain.TurnStatusSucceeded,
		}); err != nil {
			t.Fatalf("create turn: %v", err)
		}
	}
	res1, err := eng.SedimentThread(ctx, scope, th1.ID, false)
	if err != nil {
		t.Fatalf("first sediment: %v", err)
	}
	now = day1.Add(48 * time.Hour)
	res2, err := eng.SedimentThread(ctx, scope, th1.ID, false)
	if err != nil {
		t.Fatalf("second sediment: %v", err)
	}
	if res1.ArchivePath != res2.ArchivePath {
		t.Fatalf("expected idempotent archive path across days, got %q vs %q", res1.ArchivePath, res2.ArchivePath)
	}
	expectedPath := "spaces/default/archive/" + engine.SedimentThreadSlug(th1.ID) + ".md"
	if res1.ArchivePath != expectedPath {
		t.Fatalf("expected archive path %q, got %q", expectedPath, res1.ArchivePath)
	}
	sugs, err := eng.ListOwnerSuggestions(ctx, scope)
	if err != nil {
		t.Fatalf("list suggestions: %v", err)
	}
	if len(sugs) != 1 {
		t.Fatalf("expected deduplicated owner suggestion count=1, got %d (%+v)", len(sugs), sugs)
	}

	// 2. Archiving a topic with <2 substantive turns MUST skip auto-sedimentation.
	thShort, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: "default",
		Title:   "寒暄短话题",
	})
	if err != nil {
		t.Fatalf("create thShort: %v", err)
	}
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		ThreadID:      thShort.ID,
		UserText:      "在吗",
		AssistantText: "在的",
		Status:        domain.TurnStatusSucceeded,
	}); err != nil {
		t.Fatalf("create short turn: %v", err)
	}
	archived := domain.ThreadStateArchived
	if _, err := eng.UpdateThread(ctx, scope, thShort.ID, engine.UpdateThreadInput{State: &archived}); err != nil {
		t.Fatalf("archive thShort: %v", err)
	}
	eng.WaitBackground()
	shortPath := "spaces/default/archive/" + engine.SedimentThreadSlug(thShort.ID) + ".md"
	if _, err := brain.ReadDoc(ctx, scope, shortPath, domain.VisibilityPrivate); err == nil {
		t.Fatalf("expected <2 turns topic to skip auto-sedimentation, but %q exists", shortPath)
	}

	// 3. Archiving a topic with >=2 substantive turns triggers auto-sedimentation.
	thRich, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: "default",
		Title:   "完整讨论话题",
	})
	if err != nil {
		t.Fatalf("create thRich: %v", err)
	}
	for range 2 {
		if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID:            domain.NewID(),
			TenantID:      scope.TenantID,
			ThreadID:      thRich.ID,
			UserText:      "梳理缓存失效策略",
			AssistantText: "按目录围栏更新，不写入 L0",
			Status:        domain.TurnStatusSucceeded,
		}); err != nil {
			t.Fatalf("create rich turn: %v", err)
		}
	}
	if _, err := eng.UpdateThread(ctx, scope, thRich.ID, engine.UpdateThreadInput{State: &archived}); err != nil {
		t.Fatalf("archive thRich: %v", err)
	}
	eng.WaitBackground()
	richPath := "spaces/default/archive/" + engine.SedimentThreadSlug(thRich.ID) + ".md"
	if _, err := brain.ReadDoc(ctx, scope, richPath, domain.VisibilityPrivate); err != nil {
		t.Fatalf("expected archived >=2 turns topic to auto-sediment to %q: %v", richPath, err)
	}

	// 4. CompleteMatter triggers auto-sedimentation even with 1 turn + Matter facts.
	matter, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID: "default",
		Title:   "事项完成自动沉降",
		Intent:  "验证 CompleteMatter 触发知识沉降",
	})
	if err != nil {
		t.Fatalf("create matter: %v", err)
	}
	if _, err := eng.CompleteMatter(ctx, scope, matter.ID, "验收通过"); err != nil {
		t.Fatalf("complete matter: %v", err)
	}
	eng.WaitBackground()
	matterPath := "spaces/default/archive/" + engine.SedimentThreadSlug(matter.ThreadID) + ".md"
	if _, err := brain.ReadDoc(ctx, scope, matterPath, domain.VisibilityPrivate); err != nil {
		t.Fatalf("expected CompleteMatter to auto-sediment to %q: %v", matterPath, err)
	}

	// 5. AutoSedimentDisabled suppresses background sedimentation.
	cfg := eng.TriageConfig()
	cfg.AutoSedimentDisabled = true
	eng.SetTriageConfig(cfg)
	thDisabled, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: "default",
		Title:   "关闭自动沉降",
	})
	if err != nil {
		t.Fatalf("create thDisabled: %v", err)
	}
	for range 2 {
		if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID:            domain.NewID(),
			TenantID:      scope.TenantID,
			ThreadID:      thDisabled.ID,
			UserText:      "问题",
			AssistantText: "结论",
			Status:        domain.TurnStatusSucceeded,
		}); err != nil {
			t.Fatalf("create disabled turn: %v", err)
		}
	}
	if _, err := eng.UpdateThread(ctx, scope, thDisabled.ID, engine.UpdateThreadInput{State: &archived}); err != nil {
		t.Fatalf("archive thDisabled: %v", err)
	}
	eng.WaitBackground()
	disabledPath := "spaces/default/archive/" + engine.SedimentThreadSlug(thDisabled.ID) + ".md"
	if _, err := brain.ReadDoc(ctx, scope, disabledPath, domain.VisibilityPrivate); err == nil {
		t.Fatalf("expected AutoSedimentDisabled to skip archiving %q", disabledPath)
	}
}

func TestSedimentThreadCascadeArchivesDescendantMattersAndThreads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := sqlite.Open(ctx, filepath.Join(dir, "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	home, err := fsroot.ResolveHome(dir)
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() { _ = hubRoot.Close() }()

	brain := fsroot.NewBrainStore(hubRoot)
	eng := engine.NewService(st, obs.NewMetrics())
	defer eng.Close()
	eng.SetBrainStore(brain)
	scope := domain.DefaultAuthScope()

	parent, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: "default",
		Title:   "Parent Topic",
	})
	if err != nil {
		t.Fatalf("CreateThread parent: %v", err)
	}
	m1, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID:        "default",
		Title:          "Child Matter 1",
		Intent:         "child 1",
		OriginThreadID: parent.ID,
	})
	if err != nil {
		t.Fatalf("CreateMatter child1: %v", err)
	}
	m2, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID:        "default",
		Title:          "Grandchild Matter 2",
		Intent:         "child 2",
		OriginThreadID: m1.ThreadID,
		ParentMatterID: m1.ID,
	})
	if err != nil {
		t.Fatalf("CreateMatter child2: %v", err)
	}

	res, err := eng.SedimentThreadWithOptions(ctx, scope, parent.ID, true, true)
	if err != nil {
		t.Fatalf("SedimentThreadWithOptions: %v", err)
	}
	if !res.ThreadArchived || res.CascadedArchivedCount != 2 {
		t.Fatalf("expected ThreadArchived=true and CascadedArchivedCount=2, got %+v", res)
	}
	for _, mid := range []string{m1.ID, m2.ID} {
		gotM, err := st.Matters().GetMatter(ctx, scope, mid)
		if err != nil {
			t.Fatalf("GetMatter(%s): %v", mid, err)
		}
		if gotM.State != domain.MatterStateDone {
			t.Fatalf("expected descendant matter %s closed to done, got %s", mid, gotM.State)
		}
		gotT, err := st.Threads().GetThread(ctx, scope, gotM.ThreadID)
		if err != nil {
			t.Fatalf("GetThread(%s): %v", gotM.ThreadID, err)
		}
		if gotT.State != domain.ThreadStateArchived {
			t.Fatalf("expected descendant thread %s archived, got %s", gotM.ThreadID, gotT.State)
		}
	}
}
