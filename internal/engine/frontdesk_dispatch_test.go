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

func TestFrontDeskDirectFollowUpQueueAndSpace(t *testing.T) {
	t.Parallel()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)
	defer eng.Close()
	space := eng.ResolveDefaultSpaceID(ctx, scope)
	if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: "review", Name: "Review"}); err != nil {
		t.Fatal(err)
	}
	thread, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: space, Title: "Package check"})
	if err != nil {
		t.Fatal(err)
	}
	in := engine.SendFrontDeskInput{SpaceID: "review", TargetThreadID: thread.ID, Prompt: "verify", HarnessInstanceID: "codex"}
	if _, err := eng.SendFrontDeskMessage(ctx, scope, in); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unexpected cross-space route: %v", err)
	}
	in.SpaceID = space
	first, err := eng.SendFrontDeskMessage(ctx, scope, in)
	if err != nil || first.Run == nil || first.Run.ThreadID != thread.ID {
		t.Fatalf("dispatch to selected conversation failed: %v", err)
	}
	in.Prompt = "also verify checksums"
	second, err := eng.SendFrontDeskMessage(ctx, scope, in)
	if err != nil || !second.Queued || second.QueuedCount != 1 || second.Run != nil {
		t.Fatalf("expected exactly one queued follow-up, got %+v err=%v", second, err)
	}
	runs, err := st.Runs().ListRunsByThread(ctx, scope, thread.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs=%d err=%v", len(runs), err)
	}
}

func TestFrontDeskPendingFollowUpPreventsEarlyDelivery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		blocked bool
	}{
		{"follow-up dispatched", false},
		{"follow-up blocked", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, scope := t.Context(), domain.DefaultAuthScope()
			st, eng := openThreadTestEngine(t)
			defer eng.Close()
			main, err := eng.EnsureMainThread(ctx, scope, eng.ResolveDefaultSpaceID(ctx, scope))
			if err != nil {
				t.Fatal(err)
			}
			m, thread, err := eng.PromoteThreadToMatter(ctx, scope, main.ID, engine.PromoteThreadInput{Title: "Package preview", Fork: true})
			if err != nil {
				t.Fatal(err)
			}
			in := engine.SendFrontDeskInput{SpaceID: main.SpaceID, TargetThreadID: thread.ID, Prompt: "Package", HarnessInstanceID: "codex"}
			first, err := eng.SendFrontDeskMessage(ctx, scope, in)
			if err != nil || first.Run == nil {
				t.Fatalf("initial dispatch: %v", err)
			}
			in.Prompt = "Verify the archive too"
			queued, err := eng.SendFrontDeskMessage(ctx, scope, in)
			if err != nil || !queued.Queued {
				t.Fatalf("queue: %v", err)
			}
			if tc.blocked {
				eng.SetBudgetLimits(engine.BudgetLimits{MaxMatterCostUSD: 1})
				if err := st.Matters().AddMatterSpent(ctx, scope, m.ID, 2, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			finish := func(run domain.Run) {
				t.Helper()
				for _, state := range []domain.RunState{domain.RunStateDispatching, domain.RunStateRunning, domain.RunStateSucceeded} {
					if err := st.Runs().TransitionRunState(ctx, scope, run.ID, run.State, state, domain.RunPatch{UpdatedAt: time.Now()}); err != nil {
						t.Fatal(err)
					}
					run.State = state
				}
				if err := st.Threads().CompleteTurn(ctx, scope, run.TurnID, domain.TurnStatusSucceeded, "Ready", time.Now()); err != nil {
					t.Fatal(err)
				}
				eng.OnRunTerminal(ctx, scope, run, nil)
			}
			finish(*first.Run)
			cur, err := st.Matters().GetMatter(ctx, scope, m.ID)
			if err != nil || cur.State != domain.MatterStateActive {
				t.Fatalf("early delivery with outstanding work: %s %v", cur.State, err)
			}
			if tc.blocked {
				items, err := st.Threads().ListQueuedThreadInbox(ctx, scope, thread.ID, 2)
				if err != nil || len(items) != 1 {
					t.Fatalf("pending work lost: %d %v", len(items), err)
				}
				return
			}
			runs, err := st.Runs().ListRunsByThread(ctx, scope, thread.ID)
			if err != nil || len(runs) != 2 {
				t.Fatalf("expected autonomous follow-up: %d %v", len(runs), err)
			}
			finish(runs[1])
			cur, err = st.Matters().GetMatter(ctx, scope, m.ID)
			if err != nil || cur.State != domain.MatterStateVerifying {
				t.Fatalf("missing final delivery: %s %v", cur.State, err)
			}
		})
	}
}

func TestFrontDeskExplicitMatterSkipsInlineLookup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                 string
		prompt               string
		target, off, tracked bool
	}{
		{"named review", "独立事项「升级核验」。只读检查升级参数。", false, false, true},
		{"new matter", "独立新事项「升级核验」：只读复查配置", false, false, true},
		{"quoted question", "我想知道独立事项「升级核验」是什么？", false, false, false},
		{"mention only", "独立事项「升级核验」怎么样了？", false, false, false},
		{"empty body", "独立事项「升级核验」。", false, false, false},
		{"direct route wins", "独立事项「升级核验」。只读检查", true, false, false},
		{"disabled", "独立事项「升级核验」。只读检查", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, scope := t.Context(), domain.DefaultAuthScope()
			st, eng := openThreadTestEngine(t)
			defer eng.Close()
			cls := &stubClassifier{fn: func(string, []engine.TriageCandidate, int) engine.ClassifierOutput {
				return engine.ClassifierOutput{NeedsHeavyTools: 1, IsOneShotLookup: 1}
			}}
			eng.SetTriageTestHooks(cls, nil)
			in := engine.SendFrontDeskInput{SpaceID: eng.ResolveDefaultSpaceID(ctx, scope), Origin: "web", SourceChannel: "web", Prompt: tc.prompt, HarnessInstanceID: "codex"}
			if tc.off {
				eng.SetTriageConfig(domain.TriageConfig{Mode: domain.TriageModeOff})
			}
			if tc.target {
				th, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: in.SpaceID, Title: "existing"})
				if err != nil {
					t.Fatal(err)
				}
				in.TargetThreadID = th.ID
			}
			res, err := eng.SendFrontDeskMessage(ctx, scope, in)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.tracked {
				if len(res.SpawnedStreams) != 0 || res.Run == nil || (tc.target && res.Run.ThreadID != in.TargetThreadID) {
					t.Fatalf("unexpected route: %s", res.Lane)
				}
				return
			}
			if len(res.SpawnedStreams) != 1 || res.Run == nil || !res.Run.ReadOnly || cls.calls != 0 || res.Run.ThreadID == res.MainThreadID {
				t.Fatalf("unexpected dispatch: %s classifier calls=%d", res.Lane, cls.calls)
			}
			m, err := st.Matters().GetMatter(ctx, scope, res.Run.MatterID)
			if err != nil || m.Title != "升级核验" || m.OriginThreadID != res.MainThreadID || !m.ReadOnlyLocked {
				t.Fatalf("missing read-only named matter %v: %v", m, err)
			}
			tasks, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Minute), time.Minute, 50)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, task := range tasks {
				if task.Topic != engine.OutboxTopicNodeStartRun {
					continue
				}
				var payload engine.DispatchStartRunPayload
				if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
					t.Fatal(err)
				}
				intent := m.ContextPack.Intent
				if intent == "" || strings.Count(payload.Prompt, intent) != 1 || !payload.ReadOnly {
					t.Fatal("missing or duplicate intent", len(intent), len(payload.Prompt))
				}
				found = true
			}
			if !found {
				t.Fatal("missing start payload")
			}
			runs, err := st.Runs().ListRunsByThread(ctx, scope, res.MainThreadID)
			if err != nil || len(runs) > 0 {
				t.Fatalf("main occupied: %d %v", len(runs), err)
			}
		})
	}
}

func TestFrontDeskReadsNamedRepository(t *testing.T) {
	t.Parallel()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	st, svc := openThreadTestEngine(t)
	defer svc.Close()
	space := svc.ResolveDefaultSpaceID(ctx, scope)
	dir := t.TempDir()
	repo, err := svc.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID: space, Name: "team/notes", Slug: "notes", VCSType: "git", RemoteURL: "https://example.org/team/notes.git", DefaultBranch: "main",
		InitialBindings: []engine.RepoBindingSpec{{NodeID: "node-1", MountMode: domain.RepoMountAttached, LocalPath: dir, AllowPending: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	binding := repo.Repository.Bindings[0]
	binding.VerifyStatus = domain.RepoVerifyOKRW
	if err = st.Repositories().UpsertRepoNodeBinding(ctx, scope, binding); err != nil {
		t.Fatal(err)
	}
	svc.SetTriageTestHooks(&stubClassifier{fn: func(string, []engine.TriageCandidate, int) engine.ClassifierOutput {
		return engine.ClassifierOutput{NeedsHeavyTools: 1, IsOneShotLookup: 1}
	}}, nil)
	result, err := svc.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{SpaceID: space, Origin: "web", SourceChannel: "web", Prompt: "只读看下 team/notes 的 README，新人怎么确认装好了？"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Run == nil || !result.Run.ReadOnly || result.Run.RepoDir != dir || result.Run.BaseRef != "main" || len(result.SpawnedStreams) > 0 {
		t.Fatal("expected a read-only lookup on the named repository's main branch without creating a separate task")
	}
}
