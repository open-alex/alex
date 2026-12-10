package node_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
)

func TestWorktreeRejectsGitFlagInjectionAndPathEscape(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	wsRoot := t.TempDir()
	outsideDir := t.TempDir()
	insideWT := filepath.Join(wsRoot, "default", "owner", "repo1", "m1")
	if err := os.MkdirAll(insideWT, 0o750); err != nil {
		t.Fatalf("mkdir worktree: %v", err)
	}

	wm := node.NewWorktreeManager(wsRoot, "default").WithMinDiskBytes(0)

	// 1. Flag injection via targetRef (`--exec=...`) must fail with ErrInvalidInput BEFORE running git.
	pwnFile := filepath.Join(wsRoot, "pwned-by-rebase")
	if _, err := wm.AutoRebase(ctx, insideWT, "--exec=touch "+pwnFile, true); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for --exec targetRef, got %v", err)
	}
	if _, err := os.Stat(pwnFile); !os.IsNotExist(err) {
		t.Fatalf("flag injection executed shell command and created %s", pwnFile)
	}

	// 2. Arbitrary worktreeDir outside workspacesRoot must be rejected with ErrForbidden.
	if _, err := wm.AutoRebase(ctx, outsideDir, "main", true); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for outside AutoRebase, got %v", err)
	}
	if err := wm.RollbackToCheckpoint(ctx, outsideDir, "refs/alex/checkpoints/r1/1"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for outside RollbackToCheckpoint, got %v", err)
	}
	if err := wm.Release(ctx, outsideDir, outsideDir); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for outside Release, got %v", err)
	}
}
