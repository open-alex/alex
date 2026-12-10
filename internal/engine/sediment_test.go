package engine_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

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
