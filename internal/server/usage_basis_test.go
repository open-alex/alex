package server

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

// Synthetic Responses usage replayed through codex-cli 0.174.0, one fresh exec
// followed by two resume processes on the same native thread.
func TestCodexCumulativeAccounting(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	path := filepath.Join(t.TempDir(), "usage.db")
	metrics := obs.NewMetrics()
	var thread string
	var prior domain.Run
	for i, tc := range []struct{ raw, read, out, input, hit, output int64 }{
		{1100, 800, 31, 1100, 800, 31}, {1330, 900, 38, 230, 100, 7}, {1870, 1300, 51, 540, 400, 13},
	} {
		st, err := sqlite.Open(ctx, path, metrics)
		if err != nil {
			t.Fatal(err)
		}
		svc := engine.NewService(st, metrics)
		now := time.Now().UTC()
		if i == 0 {
			if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{ID: "local", State: domain.NodeStateOnline, Name: "local", HarnessInstances: []string{"codex"}, CapacitySlots: 2, LastHeartbeatAt: &now}); err != nil {
				t.Fatal(err)
			}
			th, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: domain.SeedDefaultSpaceID, Title: "usage", SourceChannel: "web"})
			if err != nil {
				t.Fatal(err)
			}
			thread = th.ID
		}
		if i == 2 {
			if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{ThreadID: thread, Origin: "system", Status: domain.TurnStatusSucceeded, AssistantText: "receipt", CreatedAt: now, CompletedAt: &now}); err != nil {
				t.Fatal(err)
			}
		}
		result, err := svc.SendThreadTurn(ctx, scope, thread, engine.SendThreadTurnInput{Prompt: "Return OK", HarnessInstanceID: "codex", SourceChannel: "web"})
		if err != nil || result.Run == nil || result.Run.UsageBaseID != prior.ID {
			t.Fatal("resume baseline", i, err)
		}
		hub := NodeHub{store: st, metrics: metrics}
		frame := &nodepb.RunJournalEvent{RunId: result.Run.ID, SessionId: "synthetic", Kind: "terminal", Seq: 1, Terminal: true, UsageProtocol: domain.CodexCumulativeProtocol, TokensIn: tc.raw, CacheReadTokens: &tc.read, CacheWriteTokens: new(int64), TokensOut: tc.out, CostUsd: domain.EstimateTokenCostUSDWithCache("codex", "", tc.raw-tc.read, tc.read, 0, tc.out)}
		for _, seq := range []int64{1, 1, 2} {
			frame.Seq = seq
			if err := hub.ingestRunJournalEvent(ctx, scope, "local", frame, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
		got, err := st.Runs().GetRun(ctx, scope, result.Run.ID)
		expectedCost := domain.EstimateTokenCostUSDWithCache("codex", "", tc.input-tc.hit, tc.hit, 0, tc.output)
		if err != nil || got.TokensIn != tc.input || got.TokensOut != tc.output || got.CacheReadTokens == nil || *got.CacheReadTokens != tc.hit || got.ReportedInput == nil || *got.ReportedInput != tc.raw || got.CostUSD != expectedCost || frame.TokensIn != tc.raw {
			t.Fatalf("turn %d: %s in=%d out=%d cost=%v err=%v", i, got.UsageBasis, got.TokensIn, got.TokensOut, got.CostUSD, err)
		}
		dto := toRunDTO(got)
		if dto.ReportedInput == nil || *dto.ReportedInput != tc.raw || dto.ReportedOutput == nil || *dto.ReportedOutput != tc.out || dto.ReportedRead == nil || *dto.ReportedRead != tc.read || dto.ReportedCost == nil || *dto.ReportedCost != frame.CostUsd || dto.UsageBasis == nil || uncertainUsage(*dto.UsageBasis) {
			t.Fatal("missing raw usage", i)
		}
		if i == 2 {
			runs, err := st.Runs().ListRunsByThread(ctx, scope, thread)
			if err != nil {
				t.Fatal(err)
			}
			totals, _, _, _, _ := aggregateRunUsage(runs, nil, now, 1)
			if totals.UncertainRuns != 0 || totals.TokensIn != 1870 || totals.TokensOut != 51 || totals.CacheReadTokens != 1300 || totals.CacheSampleInput != 1870 || totals.CacheReadSamples != 3 {
				t.Fatal("totals", totals)
			}
			sum, err := st.Runs().SumSpentSince(ctx, scope, time.Time{})
			if err != nil || math.Abs(sum-domain.EstimateTokenCostUSDWithCache("codex", "", 570, 1300, 0, 51)) > 1e-10 {
				t.Fatal("daily spend", sum, err)
			}
			for _, test := range []string{"reset", "missing", "session", "workspace", "thread", "node", "harness", "protocol", "read-reset"} {
				current := got
				if test == "missing" {
					current.UsageBaseID = ""
				}
				if test == "session" {
					current.ParkedSessionID = "different"
				}
				if test == "workspace" {
					current.SessionWorkspace = "different"
				}
				if test == "thread" {
					current.ThreadID = "other"
				}
				if test == "node" {
					current.NodeID = "other"
				}
				if test == "harness" {
					current.HarnessInstanceID = "other"
				}
				event := &nodepb.RunJournalEvent{Terminal: true, SessionId: "synthetic", UsageProtocol: domain.CodexCumulativeProtocol, TokensIn: 1870, TokensOut: 51, CacheReadTokens: new(int64(1300)), CacheWriteTokens: new(int64)}
				if test == "reset" {
					event.TokensIn = 10
				}
				if test == "read-reset" {
					event.CacheReadTokens = new(int64(5))
				}
				if test == "protocol" {
					event.UsageProtocol = "codex-unknown"
				}
				v, patch, err := settleUsage(ctx, st, scope, current, event)
				if err != nil || v.TokensIn != event.TokensIn || !uncertainUsage(patch.UsageBasis) {
					t.Fatal(test, err, patch.UsageBasis)
				}
			}
		}
		prior = got
		svc.Close()
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClaudeResumedCumulativeCostAndAGYCumulativeDeltaAndLegacyNodeGate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	path := filepath.Join(t.TempDir(), "usage-multi.db")
	metrics := obs.NewMetrics()
	st, err := sqlite.Open(ctx, path, metrics)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	svc := engine.NewService(st, metrics)
	defer svc.Close()

	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "local",
		State:            domain.NodeStateOnline,
		Name:             "local",
		HarnessInstances: []string{"claude-code", "agy"},
		Capabilities:     []string{domain.NodeCapUsageAccounting},
		CapacitySlots:    4,
		LastHeartbeatAt:  &now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "legacy",
		State:            domain.NodeStateOnline,
		Name:             "legacy",
		HarnessInstances: []string{"agy"},
		Capabilities:     []string{domain.NodeCapInputAttachments},
		CapacitySlots:    2,
		LastHeartbeatAt:  &now,
	}); err != nil {
		t.Fatal(err)
	}

	hub := NodeHub{store: st, metrics: metrics}

	// 1. Claude Code: per-turn tokens, cumulative total_cost_usd across --resume.
	thClaude, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: domain.SeedDefaultSpaceID, Title: "claude-resume", SourceChannel: "web"})
	if err != nil {
		t.Fatal(err)
	}
	r1, err := svc.SendThreadTurn(ctx, scope, thClaude.ID, engine.SendThreadTurnInput{Prompt: "T1", ExplicitNodeID: "local", HarnessInstanceID: "claude-code", SourceChannel: "web"})
	if err != nil || r1.Run == nil {
		t.Fatalf("claude T1: %v", err)
	}
	if err := hub.ingestRunJournalEvent(ctx, scope, "local", &nodepb.RunJournalEvent{
		RunId: r1.Run.ID, SessionId: "cl-sess", Kind: "terminal", Seq: 1, Terminal: true,
		UsageProtocol: domain.ClaudeStreamProtocol, CostSource: domain.CostSourceReported,
		TokensIn: 24146, CacheReadTokens: new(int64(0)), CacheWriteTokens: new(int64(24143)), TokensOut: 6, CostUsd: 0.096704,
	}, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	r2, err := svc.SendThreadTurn(ctx, scope, thClaude.ID, engine.SendThreadTurnInput{Prompt: "T2", ExplicitNodeID: "local", HarnessInstanceID: "claude-code", SourceChannel: "web"})
	if err != nil || r2.Run == nil || r2.Run.UsageBaseID != r1.Run.ID {
		t.Fatalf("claude T2 resume baseline: %+v err=%v", r2.Run, err)
	}
	if err := hub.ingestRunJournalEvent(ctx, scope, "local", &nodepb.RunJournalEvent{
		RunId: r2.Run.ID, SessionId: "cl-sess", Kind: "terminal", Seq: 1, Terminal: true,
		UsageProtocol: domain.ClaudeStreamProtocol, CostSource: domain.CostSourceReported,
		TokensIn: 24812, CacheReadTokens: new(int64(23936)), CacheWriteTokens: new(int64(873)), TokensOut: 6, CostUsd: 0.1051152,
	}, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	gotClaude2, err := st.Runs().GetRun(ctx, scope, r2.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Resumed Claude turns estimate single-turn cost from per-turn disjoint usage (avoiding fragile
	// cumulative total_cost_usd subtraction when cwd/session restoration varies across turns).
	wantEstimatedCost, ok := domain.TryEstimateTokenCostUSDWithCache("claude-code", gotClaude2.Model, 3, 23936, 873, 6)
	if !ok {
		t.Fatal("expected claude-code default model pricing")
	}
	if gotClaude2.UsageBasis != "claude-per-turn" || gotClaude2.CostSource != domain.CostSourceEstimated || gotClaude2.TokensIn != 24812 || math.Abs(gotClaude2.CostUSD-wantEstimatedCost) > 1e-9 || gotClaude2.ReportedCost == nil || math.Abs(*gotClaude2.ReportedCost-0.1051152) > 1e-9 {
		t.Fatalf("claude T2 settled wrong: basis=%q src=%q in=%d cost=%v want=%v reported=%v", gotClaude2.UsageBasis, gotClaude2.CostSource, gotClaude2.TokensIn, gotClaude2.CostUSD, wantEstimatedCost, gotClaude2.ReportedCost)
	}
	// Claude cold turn with zero reported cost still settles as claude-per-turn (not legacy-node).
	zeroClaudeRun := domain.Run{ID: "run-claude-zero", NodeID: "local", HarnessInstanceID: "claude-code", State: domain.RunStateRunning}
	_, zeroPatch, err := settleUsage(ctx, st, scope, zeroClaudeRun, &nodepb.RunJournalEvent{
		Terminal: true, UsageProtocol: domain.ClaudeStreamProtocol, CostSource: domain.CostSourceUnknown,
		TokensIn: 100, CacheReadTokens: new(int64(80)), CacheWriteTokens: new(int64(0)), TokensOut: 5, CostUsd: 0,
	})
	if err != nil || zeroPatch.UsageBasis != "claude-per-turn" || uncertainUsage(zeroPatch.UsageBasis) {
		t.Fatalf("expected zero-cost claude turn to stay claude-per-turn, got err=%v basis=%q", err, zeroPatch.UsageBasis)
	}

	// 2. AGY: cumulative disjoint tokens across --resume -> exact delta on T2 (85.7% cache hit).
	thAGY, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: domain.SeedDefaultSpaceID, Title: "agy-resume", SourceChannel: "web"})
	if err != nil {
		t.Fatal(err)
	}
	a1, err := svc.SendThreadTurn(ctx, scope, thAGY.ID, engine.SendThreadTurnInput{Prompt: "T1", ExplicitNodeID: "local", HarnessInstanceID: "agy", Model: "gemini-4-carbon-low", SourceChannel: "web"})
	if err != nil || a1.Run == nil {
		t.Fatalf("agy T1: %v", err)
	}
	if err := hub.ingestRunJournalEvent(ctx, scope, "local", &nodepb.RunJournalEvent{
		RunId: a1.Run.ID, SessionId: "agy-sess", Kind: "terminal", Seq: 1, Terminal: true,
		UsageProtocol: domain.AGYCumulativeProtocol, CostSource: domain.CostSourceEstimated,
		TokensIn: 31932, CacheReadTokens: new(int64(0)), TokensOut: 244, CostUsd: 0.016,
	}, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	a2, err := svc.SendThreadTurn(ctx, scope, thAGY.ID, engine.SendThreadTurnInput{Prompt: "T2", ExplicitNodeID: "local", HarnessInstanceID: "agy", Model: "gemini-4-carbon-low", SourceChannel: "web"})
	if err != nil || a2.Run == nil || a2.Run.UsageBaseID != a1.Run.ID {
		t.Fatalf("agy T2 baseline: %+v err=%v", a2.Run, err)
	}
	if err := hub.ingestRunJournalEvent(ctx, scope, "local", &nodepb.RunJournalEvent{
		RunId: a2.Run.ID, SessionId: "agy-sess", Kind: "terminal", Seq: 1, Terminal: true,
		UsageProtocol: domain.AGYCumulativeProtocol, CostSource: domain.CostSourceEstimated,
		TokensIn: 64970, CacheReadTokens: new(int64(28313)), TokensOut: 422, CostUsd: 0.03,
	}, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	gotAGY2, err := st.Runs().GetRun(ctx, scope, a2.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Delta TokensIn = 64970 - 31932 = 33038 (uncached 4725 + cached 28313), TokensOut = 422 - 244 = 178.
	if gotAGY2.UsageBasis != "agy-cumulative-delta" || gotAGY2.TokensIn != 33038 || gotAGY2.TokensOut != 178 || gotAGY2.CacheReadTokens == nil || *gotAGY2.CacheReadTokens != 28313 {
		t.Fatalf("agy T2 delta wrong: basis=%q in=%d out=%d read=%v", gotAGY2.UsageBasis, gotAGY2.TokensIn, gotAGY2.TokensOut, gotAGY2.CacheReadTokens)
	}

	// 3. Legacy remote node emitting "prompt" for agy must be flagged uncertain ("legacy-node").
	legacyRun := domain.Run{ID: "run-legacy", NodeID: "legacy", HarnessInstanceID: "agy", State: domain.RunStateRunning}
	_, legacyPatch, err := settleUsage(ctx, st, scope, legacyRun, &nodepb.RunJournalEvent{
		Terminal: true, UsageProtocol: "prompt", TokensIn: 5000, TokensOut: 100, CostUsd: 0.01,
	})
	if err != nil || !uncertainUsage(legacyPatch.UsageBasis) || legacyPatch.UsageBasis != "legacy-node" {
		t.Fatalf("expected legacy node agy prompt protocol to be uncertain(legacy-node), got err=%v basis=%q", err, legacyPatch.UsageBasis)
	}
}
