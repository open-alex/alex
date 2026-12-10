package engine_test

import (
	"context"
	"testing"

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
