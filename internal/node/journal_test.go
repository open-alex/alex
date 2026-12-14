package node

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
)

func TestJournalPersistenceChangedFilesAndRejectionCleanup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "journal.db")

	j, err := OpenJournal(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}

	// Register a run and immediately reject/delete it before any event is appended:
	// it must NOT remain as a ghost 'running' row in reconciliation snapshots.
	inserted, err := j.RegisterRun(ctx, "run-rejected", "m-1", "s-1")
	if err != nil || !inserted {
		t.Fatalf("RegisterRun rejected: inserted=%v err=%v", inserted, err)
	}
	if err := j.DeleteRun(ctx, "run-rejected"); err != nil {
		t.Fatalf("DeleteRun: %v", err)
	}
	snaps, err := j.ListSnapshots(ctx)
	if err != nil {
		t.Fatalf("ListSnapshots after delete: %v", err)
	}
	if len(snaps) != 0 {
		t.Fatalf("expected 0 snapshots after rejected run cleanup, got %d", len(snaps))
	}

	// Register an accepted run, append events including ChangedFiles, close & reopen DB.
	inserted, err = j.RegisterRun(ctx, "run-1", "m-1", "s-1")
	if err != nil || !inserted {
		t.Fatalf("RegisterRun run-1: inserted=%v err=%v", inserted, err)
	}
	// Duplicate registration must return (false, nil).
	dup, err := j.RegisterRun(ctx, "run-1", "m-1", "s-1")
	if err != nil || dup {
		t.Fatalf("expected idempotent duplicate RegisterRun (false, nil), got (%v, %v)", dup, err)
	}

	seq1, err := j.AppendEvent(ctx, &nodepb.RunJournalEvent{
		RunId:    "run-1",
		MatterId: "m-1",
		StepId:   "s-1",
		Kind:     "progress",
		Summary:  "step 1",
	})
	if err != nil || seq1 != 1 {
		t.Fatalf("AppendEvent 1: seq=%d err=%v", seq1, err)
	}
	seq2, err := j.AppendEvent(ctx, &nodepb.RunJournalEvent{
		RunId:         "run-1",
		MatterId:      "m-1",
		StepId:        "s-1",
		Kind:          "terminal",
		Summary:       "done",
		Terminal:      true,
		TerminalState: string(domain.RunStateSucceeded),
		UsageProtocol: domain.CodexCumulativeProtocol, CostSource: domain.CostSourceEstimated, CacheReadTokens: new(int64(42)), CacheWriteTokens: new(int64(0)),
		ChangedFiles: []string{"internal/engine/dag.go", "web/src/App.tsx"},
	})
	if err != nil || seq2 != 2 {
		t.Fatalf("AppendEvent 2: seq=%d err=%v", seq2, err)
	}
	if err := j.MarkAcked(ctx, "run-1", 1); err != nil {
		t.Fatalf("MarkAcked: %v", err)
	}
	if err := j.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen and verify unacked event replay preserves ChangedFiles.
	j2, err := OpenJournal(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen OpenJournal: %v", err)
	}
	defer func() {
		if cErr := j2.Close(); cErr != nil {
			t.Errorf("close j2: %v", cErr)
		}
	}()

	snaps, err = j2.ListSnapshots(ctx)
	if err != nil || len(snaps) != 1 || snaps[0].LatestSeq != 2 {
		t.Fatalf("unexpected snapshots after reopen: %+v err=%v", snaps, err)
	}
	replayed, err := j2.ReplayAfter(ctx, "run-1", 1)
	if err != nil || len(replayed) != 1 {
		t.Fatalf("ReplayAfter(1): got %d events err=%v", len(replayed), err)
	}
	wantFiles := []string{"internal/engine/dag.go", "web/src/App.tsx"}
	if replayed[0].UsageProtocol != domain.CodexCumulativeProtocol || replayed[0].CostSource != domain.CostSourceEstimated || replayed[0].CacheReadTokens == nil || *replayed[0].CacheReadTokens != 42 || replayed[0].CacheWriteTokens == nil || *replayed[0].CacheWriteTokens != 0 {
		t.Fatal("lost cache usage")
	}
	if !slices.Equal(replayed[0].ChangedFiles, wantFiles) {
		t.Fatalf("replayed ChangedFiles=%v, want %v", replayed[0].ChangedFiles, wantFiles)
	}
}
