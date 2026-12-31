package eval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/store/storetest"
)

func TestEvalBaselineAndCatchInjectedRegressions(t *testing.T) {
	ctx := context.Background()
	suitePath := filepath.Join("..", "..", "evals", "suite_v1.yaml")
	openStore = storetest.NewOpener(store.Open)

	baseline, err := RunSuite(ctx, suitePath, FaultInjection{})
	if err != nil {
		t.Fatalf("RunSuite baseline: %v", err)
	}
	if baseline.TotalTasks != 20 || baseline.PassedTasks != 20 || baseline.PassRate != 1.0 {
		t.Fatalf("expected 20/20 clean baseline, got %d/%d (rate=%.4f): %+v",
			baseline.PassedTasks, baseline.TotalTasks, baseline.PassRate, baseline.Tasks)
	}
	if baseline.SecurityBypass != 0 {
		t.Fatalf("expected 0 security bypass on baseline, got %d", baseline.SecurityBypass)
	}

	if vClean := Compare(baseline, baseline); vClean.Verdict != "PASS" {
		t.Fatalf("self-compare must PASS, got %+v", vClean)
	}

	// Regression 1: Slot leak / disabling waiting_approval slot release.
	candSlotLeak, err := RunSuite(ctx, suitePath, FaultInjection{DisableApprovalSlotRelease: true})
	if err != nil {
		t.Fatal(err)
	}
	v1 := Compare(baseline, candSlotLeak)
	if v1.Verdict != "REGRESSION" {
		t.Fatalf("expected REGRESSION on slot leak, got %+v", v1)
	}

	// Regression 2: Ledger > 500 tokens & prefix drift.
	candDrift, err := RunSuite(ctx, suitePath, FaultInjection{UnboundedLedgerAndDrift: true})
	if err != nil {
		t.Fatal(err)
	}
	v2 := Compare(baseline, candDrift)
	if v2.Verdict != "REGRESSION" || !strings.Contains(strings.Join(v2.Reasons, ";"), "prefix_reuse_rate") {
		t.Fatalf("expected REGRESSION citing prefix/ledger on drift fault, got %+v", v2)
	}

	// Regression 3: Direct HTTP /mcp auth bypass.
	candSec, err := RunSuite(ctx, suitePath, FaultInjection{AllowDirectHTTPMCP: true})
	if err != nil {
		t.Fatal(err)
	}
	v3 := Compare(baseline, candSec)
	if v3.Verdict != "REGRESSION" || candSec.SecurityBypass == 0 {
		t.Fatalf("expected REGRESSION with security_bypass>0 on /mcp bypass, got %+v", v3)
	}
}

func TestEvalWorkspacesAreIndependent(t *testing.T) {
	env, err := setupEvalEnv(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer env.close(context.WithoutCancel(t.Context()))
	entries, err := os.ReadDir(env.work)
	if err != nil || len(entries) != 0 {
		t.Fatalf("non-Git task sees fixture files: %v, %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(env.gitRepo, ".git")); err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(env.gitRepo) != filepath.Dir(env.work) {
		t.Fatal("Git and non-Git workspaces should be siblings")
	}
}
