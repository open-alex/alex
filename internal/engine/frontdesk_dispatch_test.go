package engine_test

import (
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func splitClassifier() *stubClassifier {
	return &stubClassifier{fn: func(string, []engine.TriageCandidate, int) engine.ClassifierOutput {
		return engine.ClassifierOutput{TargetChoice: "__new_stream__", IsMultiIntent: 0.91, NeedsHeavyTools: 0.93}
	}}
}

func TestFrontDeskDispatchBudget(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)
	main, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatal(err)
	}
	seed, err := eng.SendThreadTurn(ctx, scope, main.ID, engine.SendThreadTurnInput{Prompt: "seed", HarnessInstanceID: "agy"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Runs().UpdateRunProgress(ctx, scope, seed.Run.ID, domain.RunProgress{CostUSD: 148.1721}); err != nil {
		t.Fatal(err)
	}
	if got := eng.BudgetLimits(); got != (engine.BudgetLimits{}) {
		t.Fatalf("unexpected default caps: %+v", got)
	}
	run, err := st.Runs().GetRun(ctx, scope, seed.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if run.CostUSD != 148.1721 {
		t.Fatalf("usage not recorded: %v", run.CostUSD)
	}
	if err := eng.CheckActiveRunBudget(ctx, scope, run); err != nil {
		t.Fatalf("uncapped run blocked: %v", err)
	}
	eng.SetBudgetLimits(engine.BudgetLimits{MaxDailyCostUSD: 100})
	eng.SetTriageTestHooks(splitClassifier(), &stubGenerator{})
	for _, prompt := range []string{"检查界面，除此之外检查后台", "检查界面，另外检查后台"} {
		result, err := eng.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{Prompt: prompt, SpaceID: main.SpaceID, HarnessInstanceID: "agy"})
		var limit *domain.BudgetExceededError
		if !errors.Is(err, domain.ErrBudgetExceeded) || !errors.As(err, &limit) || limit.Tier != "daily" || limit.CostUSD != 148.1721 || limit.LimitUSD != 100 {
			t.Fatalf("expected daily cap, got %v", err)
		}
		if result.Turn != nil || result.Queued || len(result.SpawnedStreams) != 0 {
			t.Fatalf("false receipt: %+v", result)
		}
	}
	threads, err := st.Threads().ListThreads(ctx, scope, domain.ThreadFilter{SpaceID: main.SpaceID})
	if err != nil || len(threads) != 1 {
		t.Fatalf("unexpected targets: %d %v", len(threads), err)
	}
	turns, err := st.Threads().ListTurnsByThread(ctx, scope, main.ID, 10)
	if err != nil || len(turns) != 1 {
		t.Fatalf("unexpected receipt: %d %v", len(turns), err)
	}
	eng.SetBudgetLimits(engine.BudgetLimits{})
	res, err := eng.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{
		Prompt: "检查界面，除此之外检查后台", SpaceID: main.SpaceID, HarnessInstanceID: "agy",
	})
	if err != nil || res.Turn == nil || len(res.SpawnedStreams) == 0 {
		t.Fatalf("dispatch after disabling daily cap: %v, streams=%d", err, len(res.SpawnedStreams))
	}
}

func TestFrontDeskSplitAcknowledgements(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, prompt       string
		rejectAll, partial bool
	}{
		{"single fallback", "检查界面，除此之外检查后台", false, false},
		{"none accepted", "检查界面，另外检查后台", true, false},
		{"one accepted", "检查界面，另外检查后台", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			scope := domain.DefaultAuthScope()
			st, eng := openThreadTestEngine(t)
			eng.SetTriageTestHooks(splitClassifier(), &stubGenerator{})
			in := engine.SendFrontDeskInput{Prompt: tc.prompt, SpaceID: domain.DefaultSpaceID, HarnessInstanceID: "agy"}
			if tc.rejectAll {
				in.ExplicitNodeID = "missing-node"
			}
			if tc.partial {
				eng.SetTurnCreatedHook(func(_ string, _ domain.Turn, r domain.Run, _ *domain.Matter, _ int) {
					if err := st.Runs().UpdateRunProgress(ctx, scope, r.ID, domain.RunProgress{CostUSD: 125}); err != nil {
						t.Error(err)
					}
					eng.SetBudgetLimits(engine.BudgetLimits{MaxDailyCostUSD: 100})
				})
			}
			res, err := eng.SendFrontDeskMessage(ctx, scope, in)
			if tc.rejectAll {
				if err == nil || res.Turn != nil || len(res.SpawnedStreams) != 0 {
					t.Fatalf("dispatch error swallowed: %v %+v", err, res)
				}
				return
			}
			if err != nil || len(res.SpawnedStreams) != 1 || res.Turn == nil || strings.Contains(res.ReplyText, "1 个并行") {
				t.Fatalf("invalid receipt: %v %+v", err, res)
			}
			var meta domain.TurnTriageMeta
			if err := json.Unmarshal([]byte(res.Turn.TriageMetaJSON), &meta); err != nil {
				t.Fatal(err)
			}
			if len(meta.SpawnedThreadIDs) != 1 || meta.SpawnedThreadIDs[0] != res.SpawnedStreams[0].ThreadID {
				t.Fatal("unaccepted thread in receipt")
			}
			runs, err := st.Runs().ListRunsByThread(ctx, scope, meta.SpawnedThreadIDs[0])
			if err != nil || len(runs) != 1 {
				t.Fatalf("accepted run not found: %v", err)
			}
			if tc.partial {
				if !strings.Contains(res.ReplyText, "第 2 项未派发") || !strings.Contains(res.ReplyText, "预算") {
					t.Fatalf("silent partial failure: %s", res.ReplyText)
				}
			} else if res.Trace.Decision != "SPAWN_STREAM" || res.Run == nil {
				t.Fatal("split should fall back to a single dispatch")
			}
		})
	}
}
