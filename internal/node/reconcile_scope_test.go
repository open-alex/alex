package node

import (
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
)

func TestJournalFinalizeOrphanRuns(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	t.Cleanup(func() {
		if cErr := j.Close(); cErr != nil {
			t.Errorf("Close journal: %v", cErr)
		}
	})

	for _, id := range []string{"run-orphan", "run-live", "run-done"} {
		if _, err := j.RegisterRun(ctx, id, "m-1", ""); err != nil {
			t.Fatalf("RegisterRun(%s): %v", id, err)
		}
		if _, err := j.AppendEvent(ctx, &nodepb.RunJournalEvent{
			RunId:   id,
			Kind:    "started",
			Summary: "started",
		}); err != nil {
			t.Fatalf("AppendEvent(%s): %v", id, err)
		}
		if err := j.MarkAcked(ctx, id, 1); err != nil {
			t.Fatalf("MarkAcked(%s): %v", id, err)
		}
	}
	if _, err := j.AppendEvent(ctx, &nodepb.RunJournalEvent{
		RunId:         "run-done",
		Kind:          "terminal",
		Summary:       "ok",
		Terminal:      true,
		TerminalState: string(domain.RunStateSucceeded),
	}); err != nil {
		t.Fatalf("AppendEvent terminal: %v", err)
	}

	n, err := j.FinalizeOrphanRuns(ctx, map[string]struct{}{"run-live": {}}, "Node restarted before run completed")
	if err != nil {
		t.Fatalf("FinalizeOrphanRuns: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 finalized orphan run, got %d", n)
	}

	replayed, err := j.ReplayAfter(ctx, "run-orphan", 1)
	if err != nil {
		t.Fatalf("ReplayAfter(run-orphan): %v", err)
	}
	if len(replayed) != 1 || !replayed[0].Terminal || replayed[0].TerminalState != string(domain.RunStateFailedTransient) || replayed[0].ErrorCode != "node_restarted" {
		t.Fatalf("unexpected orphan terminal event: %+v", replayed)
	}

	liveMissed, err := j.ReplayAfter(ctx, "run-live", 1)
	if err != nil {
		t.Fatalf("ReplayAfter(run-live): %v", err)
	}
	if len(liveMissed) != 0 {
		t.Fatalf("expected live run untouched, got %+v", liveMissed)
	}
}

func TestResolveWorktreeScope(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		cmd  *nodepb.StartRunCommand
		want string
	}{
		{
			name: "prefers explicit worktree scope",
			cmd:  &nodepb.StartRunCommand{WorktreeScope: "thread-stable-1", MatterId: "m-1", ThreadId: "t-1", RunId: "r-1"},
			want: "thread-stable-1",
		},
		{
			name: "prefers matter id",
			cmd:  &nodepb.StartRunCommand{MatterId: "m-1", ThreadId: "t-1", RunId: "r-1"},
			want: "m-1",
		},
		{
			name: "reuses thread id when matter id empty",
			cmd:  &nodepb.StartRunCommand{ThreadId: "t-1", RunId: "r-1"},
			want: "t-1",
		},
		{
			name: "falls back to run id when both empty",
			cmd:  &nodepb.StartRunCommand{RunId: "r-1"},
			want: "r-1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := resolveWorktreeScope(tc.cmd); got != tc.want {
				t.Fatalf("resolveWorktreeScope() = %q, want %q", got, tc.want)
			}
		})
	}
}
