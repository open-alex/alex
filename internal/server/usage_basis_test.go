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
