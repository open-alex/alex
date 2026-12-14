package node

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/store/fsroot"
)

func TestJournalPruneAckedTerminalRunsPreservesUnackedAndActive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	defer func() { _ = j.Close() }()

	// 1. Old acked terminal run -> MUST be pruned.
	_, _ = j.RegisterRun(ctx, "run-old-acked", "m-1", "s-1")
	seq1, _ := j.AppendEvent(ctx, &nodepb.RunJournalEvent{
		RunId: "run-old-acked", MatterId: "m-1", StepId: "s-1",
		Kind: "terminal", Terminal: true, TerminalState: string(domain.RunStateSucceeded),
	})
	_ = j.MarkAcked(ctx, "run-old-acked", seq1)

	// 2. Old UNACKED terminal run -> MUST NOT be pruned.
	_, _ = j.RegisterRun(ctx, "run-old-unacked", "m-1", "s-2")
	_, _ = j.AppendEvent(ctx, &nodepb.RunJournalEvent{
		RunId: "run-old-unacked", MatterId: "m-1", StepId: "s-2",
		Kind: "terminal", Terminal: true, TerminalState: string(domain.RunStateSucceeded),
	})

	// 3. Old RUNNING run -> MUST NOT be pruned.
	_, _ = j.RegisterRun(ctx, "run-active", "m-1", "s-3")

	// Backdate all 3 runs by 10 days.
	tenDaysAgo := time.Now().UTC().Add(-10 * 24 * time.Hour).UnixNano()
	if err := j.db.WithContext(ctx).Model(&journalRunRow{}).Where("1 = 1").Updates(map[string]any{"updated_at": tenDaysAgo}).Error; err != nil {
		t.Fatalf("backdate: %v", err)
	}

	// 4. Recent acked terminal run -> MUST NOT be pruned.
	_, _ = j.RegisterRun(ctx, "run-recent-acked", "m-1", "s-4")
	seq4, _ := j.AppendEvent(ctx, &nodepb.RunJournalEvent{
		RunId: "run-recent-acked", MatterId: "m-1", StepId: "s-4",
		Kind: "terminal", Terminal: true, TerminalState: string(domain.RunStateSucceeded),
	})
	_ = j.MarkAcked(ctx, "run-recent-acked", seq4)

	pruned, err := j.PruneAckedTerminalRuns(ctx, time.Now().UTC().Add(-7*24*time.Hour), 100)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneAckedTerminalRuns got %d err=%v, want 1", pruned, err)
	}

	// Verify old acked run and its events are gone while the other 3 remain intact.
	if evs, _ := j.ReplayAfter(ctx, "run-old-acked", 0); len(evs) != 0 {
		t.Fatalf("expected pruned run events removed, got %d", len(evs))
	}
	if evs, _ := j.ReplayAfter(ctx, "run-old-unacked", 0); len(evs) != 1 {
		t.Fatalf("expected unacked run events preserved, got %d", len(evs))
	}
	if evs, _ := j.ReplayAfter(ctx, "run-recent-acked", 0); len(evs) != 1 {
		t.Fatalf("expected recent run events preserved, got %d", len(evs))
	}
}

func TestAcquireFlockContextCancelsWhileContended(t *testing.T) {
	t.Parallel()
	lockPath := filepath.Join(t.TempDir(), "mirror.lock")
	held, err := fsroot.AcquireBlockingFlock(lockPath)
	if err != nil {
		t.Fatalf("AcquireBlockingFlock: %v", err)
	}
	defer func() { _ = fsroot.ReleaseFlock(held) }()

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = fsroot.AcquireFlockContext(ctx, lockPath)
	if err == nil {
		t.Fatal("expected AcquireFlockContext to fail on deadline while contended")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("AcquireFlockContext took too long to cancel: %v", time.Since(start))
	}
}

func TestEnsureBareMirrorResumablePartialAndSingleFetch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	// Create a local upstream bare repository with 1 commit.
	srcWork := filepath.Join(tmp, "src-work")
	if err := os.MkdirAll(srcWork, 0o755); err != nil {
		t.Fatalf("mkdir src-work: %v", err)
	}
	runTestGit(t, srcWork, "init", "-b", "main")
	runTestGit(t, srcWork, "config", "user.name", "Test")
	runTestGit(t, srcWork, "config", "user.email", "test@example.test")
	if err := os.WriteFile(filepath.Join(srcWork, "README.md"), []byte("# Demo\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runTestGit(t, srcWork, "add", ".")
	runTestGit(t, srcWork, "commit", "-m", "init")
	upstreamBare := filepath.Join(tmp, "upstream.git")
	runTestGit(t, tmp, "clone", "--bare", srcWork, upstreamBare)

	rm := NewRepoManager(tmp, filepath.Join(tmp, "repos"), filepath.Join(tmp, "workspaces"), 0)

	// 1. Failed fetch against unreachable remote leaves .partial intact instead of discarding it.
	badRemote := "file://" + filepath.Join(tmp, "nonexistent-remote.git")
	if _, err := rm.EnsureBareMirror(ctx, "default", "core", "bigrepo", badRemote); err == nil {
		t.Fatal("expected error for nonexistent remote")
	}
	partialPath := filepath.Join(tmp, "repos", "default", "core", "bigrepo.git.partial")
	if _, err := os.Stat(filepath.Join(partialPath, "HEAD")); err != nil {
		t.Fatalf("expected resumable .partial dir preserved after failed fetch, stat err=%v", err)
	}

	// 2. Subsequent sync with valid remote resets/reuses .partial, completes atomically, and cleans .partial.
	mirrorPath, err := rm.EnsureBareMirror(ctx, "default", "core", "bigrepo", "file://"+upstreamBare)
	if err != nil {
		t.Fatalf("EnsureBareMirror valid: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mirrorPath, "HEAD")); err != nil {
		t.Fatalf("expected mirrorPath HEAD present: %v", err)
	}
	if _, err := os.Stat(partialPath); !os.IsNotExist(err) {
		t.Fatalf("expected .partial renamed away after success, stat err=%v", err)
	}
	if !gitRefExists(ctx, mirrorPath, "refs/remotes/origin/main") {
		t.Fatal("expected refs/remotes/origin/main populated on single-pass clone")
	}
}

func TestMonorepoBatchGitCatFileAndManifestCap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "monorepo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	runTestGit(t, repoDir, "init", "-b", "main")
	runTestGit(t, repoDir, "config", "user.name", "Test")
	runTestGit(t, repoDir, "config", "user.email", "test@example.test")

	// Root README + Makefile + root go.mod + oversized 256 KiB package.json + 60 nested manifests.
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Monorepo\n\n## Architecture\nFast batch profiler\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "Makefile"), []byte("build:\n\tgo build ./...\ntest:\n\tgo test ./...\n"), 0o644); err != nil {
		t.Fatalf("write Makefile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.test/monorepo\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	// Oversized 150 KiB manifest to ensure batch reader truncates and discards excess cleanly without stream desync!
	bigPad := strings.Repeat(" ", 150*1024)
	if err := os.WriteFile(filepath.Join(repoDir, "package.json"), []byte(`{"name":"root-web","scripts":{"dev":"vite","build":"vite build"}`+bigPad+`}`), 0o644); err != nil {
		t.Fatalf("write package.json: %v", err)
	}
	for i := range 60 {
		sub := filepath.Join(repoDir, "packages", fmt.Sprintf("svc-%02d", i))
		if i >= 40 {
			sub = filepath.Join(repoDir, "deep", "nested", "fixtures", fmt.Sprintf("f-%02d", i))
		}
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatalf("mkdir sub: %v", err)
		}
		if err := os.WriteFile(filepath.Join(sub, "package.json"), []byte(fmt.Sprintf(`{"name":"svc-%02d","dependencies":{"zod":"^3.0.0"}}`, i)), 0o644); err != nil {
			t.Fatalf("write sub package.json: %v", err)
		}
	}
	runTestGit(t, repoDir, "add", ".")
	runTestGit(t, repoDir, "commit", "-m", "seed monorepo")

	snap := sampleGitBareOrDir(ctx, repoDir, false, "main", "", "")
	if !snap.OK {
		t.Fatalf("sampleGitBareOrDir failed: code=%s msg=%s", snap.ErrorCode, snap.Message)
	}
	if len(snap.Manifests) != maxProfileManifestFiles {
		t.Fatalf("expected manifests capped at %d, got %d", maxProfileManifestFiles, len(snap.Manifests))
	}
	// Shallowest manifests (root go.mod & package.json) must be prioritized over deep/nested/fixtures/*.
	hasRootGoMod := false
	hasDeepFixture := false
	for _, mf := range snap.Manifests {
		if mf == "go.mod" {
			hasRootGoMod = true
		}
		if strings.HasPrefix(mf, "deep/nested/fixtures/") {
			hasDeepFixture = true
		}
	}
	if !hasRootGoMod {
		t.Fatalf("expected root go.mod in capped manifests, got %v", snap.Manifests)
	}
	if hasDeepFixture {
		t.Fatalf("expected deep nested fixtures excluded by depth-first cap, got %v", snap.Manifests)
	}
	if len(snap.DocExcerpts) == 0 || snap.DocExcerpts[0].Path != "README.md" {
		t.Fatalf("expected README.md excerpt read via batch cat-file, got %+v", snap.DocExcerpts)
	}
	if len(snap.ModuleNames) == 0 {
		t.Fatalf("expected module names parsed after oversized blob (no stream desync), got %+v", snap.ModuleNames)
	}
}

func TestNodeStartCancelSerializationRaces(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("cancel_before_start_rejects_without_spawning_driver", func(t *testing.T) {
		t.Parallel()
		j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "j1.db"))
		if err != nil {
			t.Fatalf("OpenJournal: %v", err)
		}
		defer func() { _ = j.Close() }()

		var startCalls atomic.Int32
		drv := &scriptedDriver{
			id: "mock",
			onStart: func(_ context.Context, _ driver.RunSpec, evCh chan driver.Event, _ <-chan struct{}) {
				startCalls.Add(1)
				evCh <- driver.Event{Kind: "terminal", Terminal: true, TerminalState: domain.RunStateSucceeded}
			},
		}
		ag := NewAgent(Config{NodeID: "n1", CapacitySlots: 2}, j, map[string]driver.HarnessDriver{"mock": drv})

		// Cancel arrives BEFORE StartRun.
		ag.handleCancelRun(ctx, &nodepb.CancelRunCommand{RunId: "run-early-cancel"})
		ag.dispatchStartRun(ctx, ctx, "", &nodepb.StartRunCommand{
			CommandId:         "cmd-early",
			RunId:             "run-early-cancel",
			HarnessInstanceId: "mock",
			Prompt:            "hello",
		})
		ag.runWG.Wait()

		if startCalls.Load() != 0 {
			t.Fatalf("expected drv.Start never called when canceled before start, got %d", startCalls.Load())
		}
		select {
		case env := <-ag.sendCh:
			ack := env.GetCommandAck()
			if ack == nil || ack.Accepted || ack.RejectReason != "canceled_before_start" {
				t.Fatalf("expected canceled_before_start ack, got %+v", ack)
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for CommandAck")
		}
	})

	t.Run("cancel_during_driver_start_cancels_immediately_after_start", func(t *testing.T) {
		t.Parallel()
		j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "j2.db"))
		if err != nil {
			t.Fatalf("OpenJournal: %v", err)
		}
		defer func() { _ = j.Close() }()

		enteredStart := make(chan struct{})
		releaseStart := make(chan struct{})
		drv := &blockingStartDriver{
			enteredStart: enteredStart,
			releaseStart: releaseStart,
		}
		ag := NewAgent(Config{NodeID: "n2", CapacitySlots: 2}, j, map[string]driver.HarnessDriver{"blocking": drv})

		ag.dispatchStartRun(ctx, ctx, "", &nodepb.StartRunCommand{
			CommandId:         "cmd-race",
			RunId:             "run-race-start",
			HarnessInstanceId: "blocking",
			Prompt:            "race",
		})

		<-enteredStart
		// Cancel arrives while drv.Start is blocked in flight!
		ag.handleCancelRun(ctx, &nodepb.CancelRunCommand{RunId: "run-race-start"})
		close(releaseStart)

		ag.runWG.Wait()
		if drv.canceled.Load() == 0 {
			t.Fatal("expected drv.Cancel called immediately once drv.Start returned")
		}
	})

	t.Run("duplicate_start_waits_for_real_failure_outcome", func(t *testing.T) {
		t.Parallel()
		j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "j3.db"))
		if err != nil {
			t.Fatalf("OpenJournal: %v", err)
		}
		defer func() { _ = j.Close() }()

		entered := make(chan struct{})
		release := make(chan struct{})
		drv := &failingAfterBlockDriver{entered: entered, release: release}
		ag := NewAgent(Config{NodeID: "n3", CapacitySlots: 2}, j, map[string]driver.HarnessDriver{"fail": drv})

		ag.dispatchStartRun(ctx, ctx, "", &nodepb.StartRunCommand{
			CommandId: "cmd-dup-1", RunId: "run-dup-fail", HarnessInstanceId: "fail", Prompt: "go",
		})
		<-entered
		// Duplicate StartRun arrives while cmd-dup-1 is still starting!
		ag.dispatchStartRun(ctx, ctx, "", &nodepb.StartRunCommand{
			CommandId: "cmd-dup-2", RunId: "run-dup-fail", HarnessInstanceId: "fail", Prompt: "go",
		})
		// Must NOT immediately receive an optimistic accepted=true ACK.
		select {
		case env := <-ag.sendCh:
			t.Fatalf("duplicate StartRun must wait for real start outcome, got premature %+v", env.GetCommandAck())
		case <-time.After(30 * time.Millisecond):
		}

		close(release)
		ag.runWG.Wait()

		acks := make(map[string]*nodepb.CommandAck)
		for range 2 {
			select {
			case env := <-ag.sendCh:
				ack := env.GetCommandAck()
				acks[ack.CommandId] = ack
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for CommandAck")
			}
		}
		for _, id := range []string{"cmd-dup-1", "cmd-dup-2"} {
			ack := acks[id]
			if ack == nil || ack.Accepted || !strings.Contains(ack.RejectReason, "driver_start_failed") {
				t.Fatalf("expected rejected ack for %s, got %+v", id, ack)
			}
		}
	})

	t.Run("subtask_cancel_does_not_abort_run_startup", func(t *testing.T) {
		t.Parallel()
		j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "j4.db"))
		if err != nil {
			t.Fatalf("OpenJournal: %v", err)
		}
		defer func() { _ = j.Close() }()

		var started atomic.Int32
		drv := &scriptedDriver{
			id: "mock",
			onStart: func(_ context.Context, _ driver.RunSpec, evCh chan driver.Event, _ <-chan struct{}) {
				started.Add(1)
				evCh <- driver.Event{Kind: "terminal", Terminal: true, TerminalState: domain.RunStateSucceeded}
			},
		}
		ag := NewAgent(Config{NodeID: "n4", CapacitySlots: 2}, j, map[string]driver.HarnessDriver{"mock": drv})

		// Subtask-only cancel arrives BEFORE StartRun -> must NOT create run-level cancel tombstone!
		ag.handleCancelRun(ctx, &nodepb.CancelRunCommand{RunId: "run-subtask-only", SubtaskId: "sub-1"})
		ag.dispatchStartRun(ctx, ctx, "", &nodepb.StartRunCommand{
			CommandId: "cmd-sub", RunId: "run-subtask-only", HarnessInstanceId: "mock", Prompt: "go",
		})
		ag.runWG.Wait()

		if started.Load() != 1 {
			t.Fatalf("subtask cancel must not prevent run startup, started=%d", started.Load())
		}
	})
}

func TestWorktreeCreateHealsCorruptInitializingWorktreeAndCleansCanceledAdd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	// Seed a real git repo with multiple files.
	srcRepo := filepath.Join(tmp, "src-repo")
	if err := os.MkdirAll(srcRepo, 0o755); err != nil {
		t.Fatalf("mkdir srcRepo: %v", err)
	}
	runTestGit(t, srcRepo, "init", "-b", "main")
	runTestGit(t, srcRepo, "config", "user.name", "Test")
	runTestGit(t, srcRepo, "config", "user.email", "test@example.test")
	for _, f := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(srcRepo, f), []byte("content-"+f+"\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	runTestGit(t, srcRepo, "add", ".")
	runTestGit(t, srcRepo, "commit", "-m", "init")

	wm := NewWorktreeManager(filepath.Join(tmp, "workspaces"), "hub-1")

	// 1. Pre-canceled context returns error cleanly and leaves NO corrupt worktree behind.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := wm.Create(canceledCtx, srcRepo, "default", "owner", "scope-cancel", "main"); err == nil {
		t.Fatal("expected error for pre-canceled Create")
	}

	// 2. Create a valid worktree, then simulate an interrupted git worktree add (P0-1):
	//    <gitDir>/locked = "initializing", missing working files, and stale index.lock.
	lease1, err := wm.Create(ctx, srcRepo, "default", "owner", "scope-corrupt", "main")
	if err != nil {
		t.Fatalf("initial Create: %v", err)
	}
	dotGitRaw, err := os.ReadFile(filepath.Join(lease1.Path, ".git"))
	if err != nil {
		t.Fatalf("read .git: %v", err)
	}
	gitDir := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(dotGitRaw)), "gitdir:"))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(lease1.Path, gitDir)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "locked"), []byte("initializing\n"), 0o600); err != nil {
		t.Fatalf("write initializing lock: %v", err)
	}
	if err := os.Remove(filepath.Join(lease1.Path, "b.txt")); err != nil {
		t.Fatalf("remove b.txt: %v", err)
	}
	if err := os.Remove(filepath.Join(lease1.Path, "c.txt")); err != nil {
		t.Fatalf("remove c.txt: %v", err)
	}
	if adminDir, found := findTrustedWorktreeAdminDir(ctx, srcRepo, lease1.Path); !found || !isAdminDirInitializing(adminDir) {
		t.Fatalf("expected trusted admin dir detected as initializing (found=%v dir=%s)", found, adminDir)
	}

	// Next Create MUST detect the initializing admin dir, remove it, and rebuild cleanly!
	lease2, err := wm.Create(ctx, srcRepo, "default", "owner", "scope-corrupt", "main")
	if err != nil {
		t.Fatalf("healing Create: %v", err)
	}
	for _, f := range []string{"a.txt", "b.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(lease2.Path, f)); err != nil {
			t.Fatalf("expected healed worktree to contain %s, stat err=%v", f, err)
		}
	}
	statusOut, stderr, err := runGitNonInteractive(ctx, "", "-C", lease2.Path, "status", "--porcelain")
	if err != nil || strings.TrimSpace(statusOut) != "" {
		t.Fatalf("expected clean healed worktree status, got %q err=%v stderr=%s", statusOut, err, stderr)
	}
	// Turn-0 baseline checkpoint tree must equal HEAD tree (zero spurious deleted files!).
	cpRef, err := wm.CreateCheckpoint(ctx, lease2.Path, "run-heal-1", 0)
	if err != nil {
		t.Fatalf("CreateCheckpoint: %v", err)
	}
	headTree, _, err := runGitNonInteractive(ctx, "", "-C", lease2.Path, "rev-parse", "HEAD^{tree}")
	if err != nil {
		t.Fatalf("rev-parse HEAD tree: %v", err)
	}
	cpTree, _, err := runGitNonInteractive(ctx, "", "-C", lease2.Path, "rev-parse", cpRef+"^{tree}")
	if err != nil {
		t.Fatalf("rev-parse checkpoint tree: %v", err)
	}
	if strings.TrimSpace(headTree) != strings.TrimSpace(cpTree) {
		t.Fatalf("baseline checkpoint tree %s != HEAD tree %s", cpTree, headTree)
	}

	// 3. P1-B: If an agent deletes `.git` in a dirty worktree (or commits on the Matter branch),
	//    Create MUST preserve dirty files & branch commits and heal `.git` via trusted admin metadata
	//    (never deleting uncommitted edits or resetting the branch with `-B`).
	if err := os.WriteFile(filepath.Join(lease2.Path, "committed.txt"), []byte("keep-commit\n"), 0o644); err != nil {
		t.Fatalf("write committed.txt: %v", err)
	}
	runTestGit(t, lease2.Path, "add", "committed.txt")
	runTestGit(t, lease2.Path, "commit", "-m", "agent progress")
	committedHEAD, _, err := runGitNonInteractive(ctx, "", "-C", lease2.Path, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse committedHEAD: %v", err)
	}
	if err := os.WriteFile(filepath.Join(lease2.Path, "dirty.txt"), []byte("uncommitted-work\n"), 0o644); err != nil {
		t.Fatalf("write dirty.txt: %v", err)
	}
	if err := os.Remove(filepath.Join(lease2.Path, ".git")); err != nil {
		t.Fatalf("remove .git: %v", err)
	}
	leaseHealed, err := wm.Create(ctx, srcRepo, "default", "owner", "scope-corrupt", "main")
	if err != nil {
		t.Fatalf("Create after agent removed .git must heal without deleting: %v", err)
	}
	if gotDirty, err := os.ReadFile(filepath.Join(leaseHealed.Path, "dirty.txt")); err != nil || string(gotDirty) != "uncommitted-work\n" {
		t.Fatalf("P1-B regression: dirty.txt lost after Create: %q err=%v", string(gotDirty), err)
	}
	if leaseHealed.HeadRef != strings.TrimSpace(committedHEAD) {
		t.Fatalf("P1-B regression: branch commit reset from %s to %s", strings.TrimSpace(committedHEAD), leaseHealed.HeadRef)
	}
	// If agent ran `git init` turning `.git` into a directory, Create MUST fail closed WITHOUT deleting dirty.txt!
	if err := os.Remove(filepath.Join(leaseHealed.Path, ".git")); err != nil {
		t.Fatalf("remove .git for dir test: %v", err)
	}
	if err := os.Mkdir(filepath.Join(leaseHealed.Path, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if _, err := wm.Create(ctx, srcRepo, "default", "owner", "scope-corrupt", "main"); err == nil {
		t.Fatal("expected fail-closed error when .git was replaced with a directory")
	}
	if gotDirty, err := os.ReadFile(filepath.Join(leaseHealed.Path, "dirty.txt")); err != nil || string(gotDirty) != "uncommitted-work\n" {
		t.Fatalf("P1-B regression: dirty.txt deleted on fail-closed .git dir: %q err=%v", string(gotDirty), err)
	}

	// 4. P1-C: Two concurrent Create calls targeting the exact same worktree scope MUST serialize
	//    cleanly so both succeed and receive the same healthy worktree.
	var wg sync.WaitGroup
	leases := make([]domain.WorktreeLease, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			leases[idx], errs[idx] = wm.Create(ctx, srcRepo, "default", "owner", "scope-concurrent", "main")
		}(i)
	}
	wg.Wait()
	for i := range 2 {
		if errs[i] != nil {
			t.Fatalf("P1-C regression: concurrent Create #%d failed: %v", i, errs[i])
		}
	}
	if leases[0].Path == "" || leases[0].Path != leases[1].Path {
		t.Fatalf("expected identical worktree path from concurrent Create, got %+v vs %+v", leases[0], leases[1])
	}
	for _, f := range []string{"a.txt", "b.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(leases[0].Path, f)); err != nil {
			t.Fatalf("concurrent worktree missing %s: %v", f, err)
		}
	}
}

func TestBatchReadGitBlobsSkipsSubmoduleWithoutTruncatingRemainingFiles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmp := t.TempDir()

	// Create a child repo and embed it as a gitlink (mode 160000) in parent repo.
	child := filepath.Join(tmp, "child")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatalf("mkdir child: %v", err)
	}
	runTestGit(t, child, "init", "-b", "main")
	runTestGit(t, child, "config", "user.name", "Test")
	runTestGit(t, child, "config", "user.email", "test@example.test")
	if err := os.WriteFile(filepath.Join(child, "sub.txt"), []byte("sub\n"), 0o644); err != nil {
		t.Fatalf("write sub.txt: %v", err)
	}
	runTestGit(t, child, "add", ".")
	runTestGit(t, child, "commit", "-m", "child init")
	childCommit, _, err := runGitNonInteractive(ctx, "", "-C", child, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse child: %v", err)
	}

	parent := filepath.Join(tmp, "parent")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	runTestGit(t, parent, "init", "-b", "main")
	runTestGit(t, parent, "config", "user.name", "Test")
	runTestGit(t, parent, "config", "user.email", "test@example.test")
	if err := os.WriteFile(filepath.Join(parent, "a.txt"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(parent, "z.txt"), []byte("omega\n"), 0o644); err != nil {
		t.Fatalf("write z.txt: %v", err)
	}
	runTestGit(t, parent, "add", "a.txt", "z.txt")
	runTestGit(t, parent, "update-index", "--add", "--cacheinfo", "160000,"+strings.TrimSpace(childCommit)+",vendor/sub")
	runTestGit(t, parent, "commit", "-m", "parent with gitlink")

	blobs := batchReadGitBlobs(ctx, []string{"-C", parent}, "HEAD", []profileFileReadReq{
		{relPath: "a.txt", maxBytes: 4096},
		{relPath: "vendor/sub", maxBytes: 4096},
		{relPath: "z.txt", maxBytes: 4096},
	})
	if string(blobs["a.txt"]) != "alpha\n" {
		t.Fatalf("expected a.txt read, got %q", string(blobs["a.txt"]))
	}
	if _, hasSub := blobs["vendor/sub"]; hasSub {
		t.Fatalf("expected submodule entry skipped, got %q", string(blobs["vendor/sub"]))
	}
	if string(blobs["z.txt"]) != "omega\n" {
		t.Fatalf("expected z.txt AFTER submodule read cleanly (P2-7), got %q", string(blobs["z.txt"]))
	}
}

type failingAfterBlockDriver struct {
	entered chan struct{}
	release chan struct{}
}

func (d *failingAfterBlockDriver) Probe(context.Context) (driver.ProbeResult, error) {
	return driver.ProbeResult{HarnessInstanceID: "fail", Available: true}, nil
}
func (d *failingAfterBlockDriver) Send(context.Context, string, string) error { return nil }
func (d *failingAfterBlockDriver) Start(context.Context, driver.RunSpec) (driver.Handle, error) {
	close(d.entered)
	<-d.release
	return nil, fmt.Errorf("simulated launch failure")
}
func (d *failingAfterBlockDriver) Cancel(context.Context, string, string) error { return nil }
func (d *failingAfterBlockDriver) ResolvePermission(context.Context, string, string, string, string) error {
	return nil
}

type blockingStartDriver struct {
	enteredStart chan struct{}
	releaseStart chan struct{}
	canceled     atomic.Int32
	cancelCh     chan struct{}
}

func (d *blockingStartDriver) Probe(context.Context) (driver.ProbeResult, error) {
	return driver.ProbeResult{HarnessInstanceID: "blocking", Available: true}, nil
}
func (d *blockingStartDriver) Send(context.Context, string, string) error { return nil }
func (d *blockingStartDriver) Start(_ context.Context, spec driver.RunSpec) (driver.Handle, error) {
	close(d.enteredStart)
	<-d.releaseStart
	d.cancelCh = make(chan struct{})
	evCh := make(chan driver.Event, 4)
	go func() {
		defer close(evCh)
		<-d.cancelCh
		evCh <- driver.Event{
			Kind:          "terminal",
			Terminal:      true,
			TerminalState: domain.RunStateCanceled,
			OccurredAt:    time.Now().UTC(),
		}
	}()
	return &scriptedHandle{id: spec.RunID, events: evCh}, nil
}
func (d *blockingStartDriver) Cancel(_ context.Context, _, _ string) error {
	if d.canceled.Add(1) == 1 && d.cancelCh != nil {
		close(d.cancelCh)
	}
	return nil
}
func (d *blockingStartDriver) ResolvePermission(context.Context, string, string, string, string) error {
	return nil
}

func runTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := append([]string{"-C", dir}, args...)
	if _, stderr, err := runGitNonInteractive(context.Background(), "", full...); err != nil {
		t.Fatalf("git %v failed: %v (%s)", args, err, stderr)
	}
}
