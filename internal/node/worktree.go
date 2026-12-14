package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
)

const (
	// MinDiskFreeBytes is the Node safety watermark below which new Worktree runs are rejected.
	MinDiskFreeBytes int64 = 5 * 1024 * 1024 * 1024 // 5 GiB
	// emptyFileSHA256 is the SHA-256 hex digest of an empty byte slice (used to detect non-empty sparse config.worktree).
	emptyFileSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// DiskFreeBytes reports available bytes on the filesystem containing path.
func DiskFreeBytes(path string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, fmt.Errorf("node.disk_free(%s): %w", path, err)
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// DiskTotalBytes reports total capacity bytes on the filesystem containing path.
func DiskTotalBytes(path string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, fmt.Errorf("node.disk_total(%s): %w", path, err)
	}
	return int64(st.Blocks) * int64(st.Bsize), nil
}

// WorktreeManager creates isolated git worktrees, hidden per-turn checkpoints, rebases,
// and SHA-pinned branch merges while enforcing the Worktree Lease FSM (`domain.TransitionWorktree`).
type WorktreeManager struct {
	workspacesRoot string
	hubRef         string
	minDiskBytes   int64

	mu     sync.Mutex // guards states
	states map[string]domain.WorktreeState
}

// NewWorktreeManager constructs a manager rooted at nodes/<node_id>/hubs/<hub_ref>/workspaces.
func NewWorktreeManager(workspacesRoot, hubRef string) *WorktreeManager {
	return &WorktreeManager{
		workspacesRoot: workspacesRoot,
		hubRef:         hubRef,
		minDiskBytes:   MinDiskFreeBytes,
		states:         make(map[string]domain.WorktreeState),
	}
}

func (m *WorktreeManager) setState(wtPath string, from, to domain.WorktreeState) error {
	if err := domain.TransitionWorktree(from, to); err != nil {
		return err
	}
	m.mu.Lock()
	m.states[wtPath] = to
	m.mu.Unlock()
	return nil
}

func (m *WorktreeManager) getState(wtPath string) (domain.WorktreeState, bool) {
	m.mu.Lock()
	st, ok := m.states[wtPath]
	m.mu.Unlock()
	return st, ok
}

// WithMinDiskBytes overrides the minimum free disk threshold (for tests).
func (m *WorktreeManager) WithMinDiskBytes(b int64) *WorktreeManager {
	m.minDiskBytes = b
	return m
}

var gitRefPattern = regexp.MustCompile(`^[A-Za-z0-9._/@][A-Za-z0-9._/@-]*$`)
var gitSHAPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// validateGitRef strictly validates branch/ref names before passing to git, preventing
// option injection (e.g. `--exec=...`) and ref traversal sequences.
func validateGitRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") || strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".lock") {
		return fmt.Errorf("invalid git ref %q: %w", ref, domain.ErrInvalidInput)
	}
	if !gitRefPattern.MatchString(ref) {
		return fmt.Errorf("invalid git ref %q: %w", ref, domain.ErrInvalidInput)
	}
	return nil
}

// validateWorktreePath enforces that worktreeDir resolves strictly inside m.workspacesRoot
// so Hub commands cannot target arbitrary host directories for clean/rebase/removal.
func (m *WorktreeManager) validateWorktreePath(worktreeDir string) (string, error) {
	if strings.TrimSpace(worktreeDir) == "" {
		return "", fmt.Errorf("worktree_dir required: %w", domain.ErrInvalidInput)
	}
	rootAbs, err := filepath.Abs(m.workspacesRoot)
	if err != nil {
		return "", fmt.Errorf("worktree.root_abs: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(rootAbs); err == nil {
		rootAbs = resolved
	}
	targetAbs, err := filepath.Abs(worktreeDir)
	if err != nil {
		return "", fmt.Errorf("worktree.target_abs: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(targetAbs); err == nil {
		targetAbs = resolved
	}
	rel, err := filepath.Rel(rootAbs, targetAbs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("worktree path %q escapes workspaces root: %w", worktreeDir, domain.ErrForbidden)
	}
	return targetAbs, nil
}

// Create provisions an isolated git worktree under <workspaces>/<tenant>/<user>/<repo_hash>/<matter_id>.
func (m *WorktreeManager) Create(ctx context.Context, repoDir, tenantID, userID, matterID, baseRef string) (domain.WorktreeLease, error) {
	for _, seg := range []string{tenantID, userID, matterID} {
		if err := fsroot.ValidateSegment(seg); err != nil {
			return domain.WorktreeLease{}, fmt.Errorf("worktree.create: %w", err)
		}
	}
	if strings.TrimSpace(baseRef) != "" {
		if err := validateGitRef(baseRef); err != nil {
			return domain.WorktreeLease{}, fmt.Errorf("worktree.create: %w", err)
		}
	}
	if m.minDiskBytes > 0 {
		if free, err := DiskFreeBytes(m.workspacesRoot); err == nil && free < m.minDiskBytes {
			return domain.WorktreeLease{}, fmt.Errorf("worktree.create: disk free %d < %d: %w", free, m.minDiskBytes, domain.ErrCapacityFull)
		}
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return domain.WorktreeLease{}, err
	}
	sum := sha256.Sum256([]byte(absRepo))
	repoHash := hex.EncodeToString(sum[:8])
	wtPath := filepath.Join(m.workspacesRoot, tenantID, userID, repoHash, matterID)
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o750); err != nil {
		return domain.WorktreeLease{}, fmt.Errorf("worktree.mkdir: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return domain.WorktreeLease{}, err
	}
	// Serialize concurrent runs targeting the same worktree path across detect -> cleanup -> add -> bind.
	unlockPath, lockErr := acquireWorktreePathLock(ctx, m.workspacesRoot, wtPath)
	if lockErr != nil {
		return domain.WorktreeLease{}, lockErr
	}
	defer unlockPath()

	// Inspect using trusted source repository metadata ONLY (never agent-writable wtPath/.git).
	// Auto-clean ONLY when an interrupted `git worktree add` left `locked=initializing` (or an empty dir);
	// preserve all other existing directories so uncommitted edits and branches are never destroyed.
	needCreate := false
	_, statErr := os.Lstat(wtPath)
	switch {
	case errors.Is(statErr, os.ErrNotExist):
		needCreate = true
		if adminDir, found := findTrustedWorktreeAdminDir(ctx, absRepo, wtPath); found {
			if isAdminDirInitializing(adminDir) {
				cleanupIncompleteWorktree(m.workspacesRoot, absRepo, wtPath)
			} else {
				_, _, _ = runGitNonInteractive(ctx, "", "-C", absRepo, "worktree", "prune") //nolint:errcheck // best-effort prune of missing worktree dir
			}
		}
	case statErr != nil:
		return domain.WorktreeLease{}, fmt.Errorf("worktree.stat: %w", statErr)
	default:
		adminDir, found := findTrustedWorktreeAdminDir(ctx, absRepo, wtPath)
		switch {
		case found && isAdminDirInitializing(adminDir):
			cleanupIncompleteWorktree(m.workspacesRoot, absRepo, wtPath)
			needCreate = true
		case found:
			// Legitimate existing worktree: let recordTrustedWorktreeBinding heal `.git` or fail closed
			// without ever deleting uncommitted work.
			needCreate = false
		case isEmptyDir(wtPath):
			if rmErr := os.Remove(wtPath); rmErr != nil {
				return domain.WorktreeLease{}, fmt.Errorf("worktree.remove_empty: %w", rmErr)
			}
			needCreate = true
		default:
			// Unexpected non-empty directory without a trusted admin dir: fail closed and preserve data.
			if cur, ok := m.getState(wtPath); ok && cur == domain.WorktreeStateActive {
				if tErr := m.setState(wtPath, domain.WorktreeStateActive, domain.WorktreeStatePreservedDirty); tErr != nil {
					obs.Logger(ctx).Warn("transition preserved_dirty failed", "path", wtPath, "err", tErr)
				}
			}
			return domain.WorktreeLease{}, fmt.Errorf("worktree.create: existing non-empty path %q has no trusted git admin dir; preserved to avoid data loss", wtPath)
		}
	}
	if needCreate {
		if err := ctx.Err(); err != nil {
			return domain.WorktreeLease{}, err
		}
		branchName := "alex/" + matterID
		// Never SIGKILL `git worktree add` mid-checkout on CancelRun; run with a bounded non-canceled
		// context and check ctx cancellation right after, rolling back cleanly on any failure or cancel.
		addCtx, addCancel := context.WithTimeout(context.WithoutCancel(ctx), worktreeAddAtomicTimeout)
		var args []string
		if gitRefExists(addCtx, absRepo, "refs/heads/"+branchName) {
			// Attach existing branch without `-B` so unmerged commits on the Matter branch are never reset.
			args = []string{"-C", absRepo, "worktree", "add", "--", wtPath, branchName}
		} else {
			args = []string{"-C", absRepo, "worktree", "add", "-b", branchName, "--", wtPath}
			if baseRef != "" {
				args = append(args, baseRef)
			}
		}
		out, err := runGit(addCtx, args...)
		addCancel()
		if err != nil {
			cleanupIncompleteWorktree(m.workspacesRoot, absRepo, wtPath)
			return domain.WorktreeLease{}, fmt.Errorf("worktree.git_add: %w (%s)", err, out)
		}
		if err := ctx.Err(); err != nil {
			cleanupIncompleteWorktree(m.workspacesRoot, absRepo, wtPath)
			return domain.WorktreeLease{}, err
		}
	}
	binding, err := recordTrustedWorktreeBinding(ctx, m.workspacesRoot, absRepo, wtPath)
	if err != nil {
		return domain.WorktreeLease{}, fmt.Errorf("worktree.bind: %w", err)
	}
	headSHA, err := runPinnedGit(ctx, binding, nil, "rev-parse", "HEAD")
	if err != nil {
		return domain.WorktreeLease{}, fmt.Errorf("worktree.head_sha: %w", err)
	}
	curState, hasState := m.getState(wtPath)
	if !hasState || curState == domain.WorktreeStateCleaned {
		if err := m.setState(wtPath, domain.WorktreeStateCreating, domain.WorktreeStateActive); err != nil {
			return domain.WorktreeLease{}, err
		}
	}
	now := time.Now().UTC()
	return domain.WorktreeLease{
		ID:        domain.NewID(),
		HubRef:    m.hubRef,
		TenantID:  tenantID,
		UserID:    userID,
		RepoHash:  repoHash,
		MatterID:  matterID,
		State:     domain.WorktreeStateActive,
		Path:      wtPath,
		HeadRef:   strings.TrimSpace(headSHA),
		CreatedAt: now,
		UpdatedAt: now,
	}, nil
}

// CreateCheckpoint snapshots the complete worktree (tracked + untracked files) into a hidden
// Git ref `refs/alex/checkpoints/<run_id>/<turn>` without adding commits to the user's branch.
// For multi-repo run workspaces (runBase with .alex-workspace.json), every mounted Git subdir
// receives the same checkpoint ref so Workspace Review can aggregate diffs across all repos.
func (m *WorktreeManager) CreateCheckpoint(ctx context.Context, worktreeDir, runID string, turn int) (_ string, retErr error) {
	if err := fsroot.ValidateSegment(runID); err != nil {
		return "", fmt.Errorf("worktree.checkpoint: %w", err)
	}
	worktreeDir, err := m.validateWorktreePath(worktreeDir)
	if err != nil {
		return "", fmt.Errorf("worktree.checkpoint: %w", err)
	}
	targets, err := m.resolveGitWorktreeTargets(worktreeDir)
	if err != nil {
		return "", fmt.Errorf("worktree.checkpoint: %w", err)
	}
	var lastRef string
	var firstErr error
	for _, tgt := range targets {
		ref, cpErr := m.createSingleCheckpoint(ctx, tgt.binding, runID, turn)
		if cpErr != nil {
			if firstErr == nil {
				firstErr = cpErr
			}
			continue
		}
		lastRef = ref
	}
	if lastRef == "" {
		if firstErr != nil {
			return "", firstErr
		}
		return "", errors.New("worktree.checkpoint: no git worktrees found")
	}
	return lastRef, nil
}

type gitWorktreeTarget struct {
	alias   string
	binding trustedWorktreeBinding
}

func (m *WorktreeManager) resolveGitWorktreeTargets(worktreeDir string) ([]gitWorktreeTarget, error) {
	// Prefer the Node-owned out-of-sandbox trusted manifest when present (multi-repo runBase)
	// so a sandboxed writable run cannot hijack checkpoint/diff targets via `.alex-workspace.json`
	// or by dropping a fake `.git` file at runBase.
	if mf, err := readTrustedWorkspaceManifest(m.workspacesRoot, worktreeDir); err == nil {
		targets := make([]gitWorktreeTarget, 0, len(mf.MountedRepos))
		for _, repo := range mf.MountedRepos {
			if repo.VCSType == string(domain.RepoVCSDirectory) {
				continue
			}
			if fsroot.ValidateSegment(repo.Alias) != nil {
				continue
			}
			targetPath := filepath.Join(worktreeDir, repo.Alias)
			binding, bErr := readTrustedWorktreeBinding(m.workspacesRoot, targetPath)
			if bErr != nil {
				continue
			}
			targets = append(targets, gitWorktreeTarget{
				alias:   repo.Alias,
				binding: binding,
			})
		}
		if len(targets) == 0 {
			return nil, errors.New("no valid git repositories in workspace")
		}
		return targets, nil
	}
	binding, err := readTrustedWorktreeBinding(m.workspacesRoot, worktreeDir)
	if err != nil {
		return nil, err
	}
	return []gitWorktreeTarget{{alias: "", binding: binding}}, nil
}

func (m *WorktreeManager) createSingleCheckpoint(ctx context.Context, binding trustedWorktreeBinding, runID string, turn int) (_ string, retErr error) {
	headSHA, err := runPinnedGit(ctx, binding, nil, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("worktree.checkpoint.head: %w", err)
	}
	headSHA = strings.TrimSpace(headSHA)

	// Stage everything into a temporary index file so the user's real index stays untouched.
	tmpIndexFile, err := os.CreateTemp("", "alex-cp-idx-*")
	if err != nil {
		return "", err
	}
	tmpIndexPath := tmpIndexFile.Name()
	if err := tmpIndexFile.Close(); err != nil {
		return "", err
	}
	defer func() {
		if rmErr := os.Remove(tmpIndexPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			retErr = errors.Join(retErr, rmErr)
		}
	}()

	// Seed temp index from HEAD, then add working tree state using pinned --git-dir / GIT_COMMON_DIR
	// (never consulting agent-writable .git, commondir, or config.worktree).
	extraEnv := []string{
		"GIT_INDEX_FILE=" + tmpIndexPath,
		"GIT_AUTHOR_NAME=Alex Checkpoint",
		"GIT_AUTHOR_EMAIL=checkpoint@alex.local",
		"GIT_COMMITTER_NAME=Alex Checkpoint",
		"GIT_COMMITTER_EMAIL=checkpoint@alex.local",
	}
	if out, err := runPinnedGit(ctx, binding, extraEnv, "read-tree", headSHA); err != nil {
		return "", fmt.Errorf("worktree.checkpoint.read_tree: %w (%s)", err, out)
	}
	// For sparse-checkout worktrees (non-empty pinned config.worktree), collect skip-worktree
	// (`S`) entries from the real index BEFORE staging into the flat temporary index so files
	// outside the sparse cone are preserved rather than recorded as deletions.
	var skipExact map[string]struct{}
	var skipDirs []string
	if binding.WorktreeConfigSHA256 != "" && binding.WorktreeConfigSHA256 != emptyFileSHA256 {
		if idxRaw, _, sErr := runPinnedGitStdoutRaw(ctx, binding, nil, "-c", "advice.sparseIndexExpanded=false", "ls-files", "-z", "-t"); sErr == nil && len(idxRaw) > 0 {
			skipExact, skipDirs = parseSkipWorktreePaths(idxRaw)
		}
	}

	// Never run `git add -A` on an agent-writable worktree: `git add` spawns a nested
	// `git status` inside gitlink subrepos that executes the subrepo's `.git/config` filters.
	// Enumerate dirty/deleted/untracked paths with `ls-files -z` and stage via `update-index -z`.
	pathsRaw, lsStderr, lsErr := runPinnedGitStdoutRaw(ctx, binding, extraEnv, "ls-files", "-z", "--modified", "--deleted", "--others", "--exclude-standard")
	if lsErr != nil {
		return "", fmt.Errorf("worktree.checkpoint.ls_files: %w (%s)", lsErr, strings.TrimSpace(lsStderr))
	}
	if filtered := filterCheckpointPathsNullSep(pathsRaw, skipExact, skipDirs); len(filtered) > 0 {
		if out, err := runPinnedGitWithStdin(ctx, binding, extraEnv, filtered, "update-index", "-z", "--add", "--remove", "--stdin"); err != nil {
			return "", fmt.Errorf("worktree.checkpoint.update_index: %w (%s)", err, out)
		}
	}
	treeSHA, err := runPinnedGit(ctx, binding, extraEnv, "write-tree")
	if err != nil {
		return "", fmt.Errorf("worktree.checkpoint.write_tree: %w (%s)", err, treeSHA)
	}
	treeSHA = strings.TrimSpace(treeSHA)

	commitMsg := fmt.Sprintf("alex checkpoint run=%s turn=%d", runID, turn)
	commitSHA, err := runPinnedGit(ctx, binding, extraEnv, "commit-tree", treeSHA, "-p", headSHA, "-m", commitMsg)
	if err != nil {
		return "", fmt.Errorf("worktree.checkpoint.commit_tree: %w (%s)", err, commitSHA)
	}
	commitSHA = strings.TrimSpace(commitSHA)

	refName := fmt.Sprintf("refs/alex/checkpoints/%s/%d", runID, turn)
	if out, err := runPinnedGit(ctx, binding, nil, "update-ref", refName, commitSHA); err != nil {
		return "", fmt.Errorf("worktree.checkpoint.update_ref: %w (%s)", err, out)
	}
	return refName, nil
}

// RollbackToCheckpoint restores a worktree to the exact file tree captured at checkpointRef.
func (m *WorktreeManager) RollbackToCheckpoint(ctx context.Context, worktreeDir, checkpointRef string) error {
	worktreeDir, err := m.validateWorktreePath(worktreeDir)
	if err != nil {
		return fmt.Errorf("worktree.rollback: %w", err)
	}
	if !strings.HasPrefix(checkpointRef, "refs/alex/checkpoints/") || validateGitRef(checkpointRef) != nil {
		return fmt.Errorf("invalid checkpoint ref %q: %w", checkpointRef, domain.ErrInvalidInput)
	}
	binding, err := readTrustedWorktreeBinding(m.workspacesRoot, worktreeDir)
	if err != nil {
		return fmt.Errorf("worktree.rollback: %w", err)
	}
	if out, err := runPinnedGit(ctx, binding, nil, "read-tree", "--reset", "-u", checkpointRef+"^{tree}"); err != nil {
		return fmt.Errorf("worktree.rollback.read_tree: %w (%s)", err, out)
	}
	if out, err := runPinnedGit(ctx, binding, nil, "clean", "-fd"); err != nil {
		return fmt.Errorf("worktree.rollback.clean: %w (%s)", err, out)
	}
	return nil
}

// RebaseResult describes the outcome of a deterministic AutoRebase attempt.
type RebaseResult struct {
	Clean         bool
	HeadSHA       string
	ConflictFiles []string
}

// AutoRebase attempts a clean git rebase onto targetRef; on conflict it lists exact conflict
// files and aborts cleanly when abortOnConflict is true (or leaves conflict markers for a Merge Agent).
func (m *WorktreeManager) AutoRebase(ctx context.Context, worktreeDir, targetRef string, abortOnConflict bool) (RebaseResult, error) {
	worktreeDir, err := m.validateWorktreePath(worktreeDir)
	if err != nil {
		return RebaseResult{}, fmt.Errorf("worktree.rebase: %w", err)
	}
	if err := validateGitRef(targetRef); err != nil {
		return RebaseResult{}, fmt.Errorf("worktree.rebase: %w", err)
	}
	binding, err := readTrustedWorktreeBinding(m.workspacesRoot, worktreeDir)
	if err != nil {
		return RebaseResult{}, fmt.Errorf("worktree.rebase: %w", err)
	}
	// Best-effort fetch when an origin remote exists (no-op on local-only repos).
	fetchedOrigin := false
	if !strings.Contains(targetRef, "/") {
		if _, remoteErr := runPinnedGit(ctx, binding, nil, "remote", "get-url", "origin"); remoteErr == nil {
			if _, fetchErr := runPinnedGitNetwork(ctx, binding, "fetch", "--quiet", "origin", "--", targetRef); fetchErr != nil {
				obs.Logger(ctx).Debug("git fetch origin skipped", "ref", targetRef, "err", fetchErr)
			} else {
				fetchedOrigin = true
			}
		}
	}
	// Resolve targetRef via --end-of-options to a verified 40-char commit SHA before calling
	// `git rebase`, making flag injection (such as `--exec=...`) structurally impossible.
	// On bare mirrors (and when origin/targetRef was freshly fetched and is at or ahead of local),
	// prefer refs/remotes/origin/<targetRef> so rebases track upstream rather than a stale local ref.
	var resolvedSHA string
	if fetchedOrigin && !strings.Contains(targetRef, "/") {
		if remoteOut, rErr := runPinnedGit(ctx, binding, nil, "rev-parse", "--verify", "--end-of-options", "refs/remotes/origin/"+targetRef+"^{commit}"); rErr == nil {
			remoteSHA := strings.TrimSpace(remoteOut)
			localOut, lErr := runPinnedGit(ctx, binding, nil, "rev-parse", "--verify", "--end-of-options", "refs/heads/"+targetRef+"^{commit}")
			if lErr != nil {
				resolvedSHA = remoteSHA
			} else if _, ancErr := runPinnedGit(ctx, binding, nil, "merge-base", "--is-ancestor", strings.TrimSpace(localOut), remoteSHA); ancErr == nil {
				resolvedSHA = remoteSHA
			}
		}
	}
	if resolvedSHA == "" {
		out, rErr := runPinnedGit(ctx, binding, nil, "rev-parse", "--verify", "--end-of-options", targetRef+"^{commit}")
		if rErr != nil {
			return RebaseResult{}, fmt.Errorf("worktree.rebase.resolve(%s): %w", targetRef, rErr)
		}
		resolvedSHA = strings.TrimSpace(out)
	}
	if !gitSHAPattern.MatchString(resolvedSHA) {
		return RebaseResult{}, fmt.Errorf("worktree.rebase: unexpected commit hash %q", resolvedSHA)
	}
	rebaseExtraEnv := []string{
		"GIT_AUTHOR_NAME=Alex Rebase",
		"GIT_AUTHOR_EMAIL=rebase@alex.local",
		"GIT_COMMITTER_NAME=Alex Rebase",
		"GIT_COMMITTER_EMAIL=rebase@alex.local",
	}
	_, err = runPinnedGit(ctx, binding, rebaseExtraEnv, "rebase", resolvedSHA)
	if err == nil {
		sha, shaErr := runPinnedGit(ctx, binding, nil, "rev-parse", "HEAD")
		if shaErr != nil {
			return RebaseResult{}, shaErr
		}
		return RebaseResult{Clean: true, HeadSHA: strings.TrimSpace(sha)}, nil
	}

	// Collect conflicted files cleanly without recursing into nested gitlink repositories.
	unmergedOut, diffErr := runPinnedGit(ctx, binding, nil, "diff", "--name-only", "--diff-filter=U", "--ignore-submodules=all")
	if diffErr != nil {
		return RebaseResult{}, fmt.Errorf("worktree.rebase.list_conflicts: %w", diffErr)
	}
	var conflicts []string
	for line := range strings.SplitSeq(strings.TrimSpace(unmergedOut), "\n") {
		if l := strings.TrimSpace(line); l != "" {
			conflicts = append(conflicts, l)
		}
	}
	if abortOnConflict {
		if abortOut, abortErr := runPinnedGit(ctx, binding, nil, "rebase", "--abort"); abortErr != nil {
			return RebaseResult{}, fmt.Errorf("worktree.rebase.abort: %w (%s)", abortErr, abortOut)
		}
	}
	return RebaseResult{
		Clean:         false,
		ConflictFiles: conflicts,
	}, nil
}

// MergeResult captures the verified outcome of a SHA-pinned git branch merge on the Node.
type MergeResult struct {
	MergedSHA    string `json:"merged_sha"`
	TargetBranch string `json:"target_branch"`
	Pushed       bool   `json:"pushed"`
	Cleaned      bool   `json:"cleaned"`
}

// resolveMergeRepoDir returns the canonical repository path and whether it is a bare mirror.
// When repoDir is empty or a logical Hub key ("managed:..." / "worktree:..."), it uses the
// Node-recorded trusted CommonDir rather than trusting anything inside the run worktree.
func resolveMergeRepoDir(ctx context.Context, repoDir string, binding trustedWorktreeBinding) (absRepo string, isBare bool, err error) {
	trimmed := strings.TrimSpace(repoDir)
	if trimmed == "" || strings.HasPrefix(trimmed, "managed:") || strings.HasPrefix(trimmed, "worktree:") {
		commonDir := filepath.Clean(binding.CommonDir)
		bareOut, bErr := runGit(ctx, "-C", commonDir, "rev-parse", "--is-bare-repository")
		if bErr == nil && strings.TrimSpace(bareOut) == "true" {
			return commonDir, true, nil
		}
		return filepath.Dir(commonDir), false, nil
	}
	absRepo, err = filepath.Abs(trimmed)
	if err != nil {
		return "", false, fmt.Errorf("worktree.merge.repo_abs: %w", err)
	}
	bareOut, bErr := runGit(ctx, "-C", absRepo, "rev-parse", "--is-bare-repository")
	return absRepo, bErr == nil && strings.TrimSpace(bareOut) == "true", nil
}

// MergeBranch atomically merges the worktree's verified HEAD commit onto targetRef in repoDir
// (requiring fast-forward after rebase) and optionally pushes to origin.
// Supports both normal local repositories and Alex-managed bare mirrors.
func (m *WorktreeManager) MergeBranch(ctx context.Context, repoDir, worktreeDir, targetRef, expectedHeadSHA string, push bool) (MergeResult, error) {
	worktreeDir, err := m.validateWorktreePath(worktreeDir)
	if err != nil {
		return MergeResult{}, fmt.Errorf("worktree.merge: %w", err)
	}
	if err := validateGitRef(targetRef); err != nil {
		return MergeResult{}, fmt.Errorf("worktree.merge: %w", err)
	}
	binding, err := readTrustedWorktreeBinding(m.workspacesRoot, worktreeDir)
	if err != nil {
		return MergeResult{}, fmt.Errorf("worktree.merge: %w", err)
	}
	absRepo, isBare, err := resolveMergeRepoDir(ctx, repoDir, binding)
	if err != nil {
		return MergeResult{}, err
	}
	headOut, err := runPinnedGit(ctx, binding, nil, "rev-parse", "HEAD")
	if err != nil {
		return MergeResult{}, fmt.Errorf("worktree.merge.head: %w", err)
	}
	headSHA := strings.TrimSpace(headOut)
	if !gitSHAPattern.MatchString(headSHA) {
		return MergeResult{}, fmt.Errorf("worktree.merge: invalid worktree HEAD %q", headSHA)
	}
	if expectedHeadSHA != "" && !strings.EqualFold(headSHA, strings.TrimSpace(expectedHeadSHA)) {
		return MergeResult{}, fmt.Errorf("worktree.merge: HEAD %s does not match approved head_sha %s: %w", headSHA, expectedHeadSHA, domain.ErrConflict)
	}

	var targetSHA string
	if isBare {
		if out, rErr := runGit(ctx, "-C", absRepo, "rev-parse", "--verify", "--end-of-options", "refs/remotes/origin/"+targetRef+"^{commit}"); rErr == nil {
			targetSHA = strings.TrimSpace(out)
		}
	}
	if targetSHA == "" {
		targetSHAOut, rErr := runGit(ctx, "-C", absRepo, "rev-parse", "--verify", "--end-of-options", "refs/heads/"+targetRef+"^{commit}")
		if rErr != nil {
			return MergeResult{}, fmt.Errorf("worktree.merge.target(%s): %w", targetRef, rErr)
		}
		targetSHA = strings.TrimSpace(targetSHAOut)
	}

	// Verify targetSHA is an ancestor of headSHA (clean fast-forward merge).
	if _, ancErr := runGit(ctx, "-C", absRepo, "merge-base", "--is-ancestor", targetSHA, headSHA); ancErr != nil {
		return MergeResult{}, fmt.Errorf("worktree.merge: target branch %s (%s) moved ahead of rebased worktree (%s); re-rebase required: %w",
			targetRef, targetSHA[:min(8, len(targetSHA))], headSHA[:min(8, len(headSHA))], domain.ErrConflict)
	}

	// Capture the worktree's temporary alex/* branch name before merge + cleanup.
	wtBranch := ""
	if bOut, bErr := runPinnedGit(ctx, binding, nil, "symbolic-ref", "--short", "HEAD"); bErr == nil {
		wtBranch = strings.TrimSpace(bOut)
	}

	// Advance targetRef: bare mirrors MUST use update-ref (git merge requires a working tree);
	// non-bare repos with targetRef checked out use `git merge --ff-only`, otherwise CAS update-ref.
	if isBare {
		if out, uErr := runGit(ctx, "-C", absRepo, "update-ref", "refs/heads/"+targetRef, headSHA); uErr != nil {
			return MergeResult{}, fmt.Errorf("worktree.merge.update_ref_bare: %w (%s)", uErr, out)
		}
	} else {
		curBranch, curErr := runGit(ctx, "-C", absRepo, "symbolic-ref", "--short", "HEAD")
		if curErr == nil && strings.TrimSpace(curBranch) == targetRef {
			if out, mErr := runGit(ctx, "-C", absRepo, "merge", "--ff-only", headSHA); mErr != nil {
				return MergeResult{}, fmt.Errorf("worktree.merge.ff_only: %w (%s)", mErr, out)
			}
		} else {
			if out, uErr := runGit(ctx, "-C", absRepo, "update-ref", "refs/heads/"+targetRef, headSHA, targetSHA); uErr != nil {
				return MergeResult{}, fmt.Errorf("worktree.merge.update_ref: %w (%s)", uErr, out)
			}
		}
	}

	pushed := false
	if push {
		if out, pErr := runGitNetworkSafe(ctx, "-C", absRepo, "push", "origin", headSHA+":refs/heads/"+targetRef); pErr != nil {
			return MergeResult{}, fmt.Errorf("worktree.merge.push: %w (%s)", pErr, out)
		}
		if isBare {
			if out, refErr := runGit(ctx, "-C", absRepo, "update-ref", "refs/remotes/origin/"+targetRef, headSHA); refErr != nil {
				obs.Logger(ctx).Warn("update bare origin ref after push failed", "ref", targetRef, "err", refErr, "out", strings.TrimSpace(out))
			}
		}
		pushed = true
	}

	// Automatically release the merged worktree via Worktree Lease FSM and prune its temporary alex/* branch.
	cleaned := false
	if relErr := m.Release(ctx, absRepo, worktreeDir); relErr != nil {
		obs.Logger(ctx).Warn("post-merge worktree release failed", "worktree", worktreeDir, "err", relErr)
	} else {
		cleaned = true
		if strings.HasPrefix(wtBranch, "alex/") && wtBranch != targetRef && validateGitRef(wtBranch) == nil {
			if out, delErr := runGit(ctx, "-C", absRepo, "branch", "-d", wtBranch); delErr != nil {
				obs.Logger(ctx).Warn("post-merge branch delete skipped", "branch", wtBranch, "err", delErr, "out", strings.TrimSpace(out))
			}
		}
	}

	return MergeResult{
		MergedSHA:    headSHA,
		TargetBranch: targetRef,
		Pushed:       pushed,
		Cleaned:      cleaned,
	}, nil
}

// Release removes a git worktree directory cleanly via Worktree Lease FSM transitions.
func (m *WorktreeManager) Release(ctx context.Context, repoDir, worktreeDir string) error {
	worktreeDir, err := m.validateWorktreePath(worktreeDir)
	if err != nil {
		return fmt.Errorf("worktree.release: %w", err)
	}
	cur, has := m.getState(worktreeDir)
	if !has {
		cur = domain.WorktreeStateActive
	}
	if err := m.setState(worktreeDir, cur, domain.WorktreeStateReleasing); err != nil {
		return fmt.Errorf("worktree.release.fsm: %w", err)
	}
	if out, err := runGit(ctx, "-C", repoDir, "worktree", "remove", "--force", "--", worktreeDir); err != nil {
		if rmErr := os.RemoveAll(worktreeDir); rmErr != nil {
			return errors.Join(fmt.Errorf("worktree.remove: %w (%s)", err, out), rmErr)
		}
	}
	removeTrustedWorktreeBinding(m.workspacesRoot, worktreeDir)
	if err := m.setState(worktreeDir, domain.WorktreeStateReleasing, domain.WorktreeStateCleaned); err != nil {
		return fmt.Errorf("worktree.cleaned.fsm: %w", err)
	}
	return nil
}

// ChangedFiles returns ground-truth modified/untracked/committed file paths inside worktreeDir
// for deterministic ContextPack.Progress extraction.
func (m *WorktreeManager) ChangedFiles(ctx context.Context, worktreeDir, baseRef string) []string {
	worktreeDir, err := m.validateWorktreePath(worktreeDir)
	if err != nil {
		return nil
	}
	targets, err := m.resolveGitWorktreeTargets(worktreeDir)
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var files []string
	add := func(alias, f string) {
		f = strings.TrimSpace(f)
		if f == "" {
			return
		}
		if alias != "" {
			f = alias + "/" + f
		}
		if _, ok := seen[f]; ok {
			return
		}
		seen[f] = struct{}{}
		files = append(files, f)
	}
	for _, tgt := range targets {
		if out, err := runPinnedGit(ctx, tgt.binding, nil, "status", "--porcelain", "--ignore-submodules=all"); err == nil && strings.TrimSpace(out) != "" {
			for line := range strings.SplitSeq(out, "\n") {
				if len(line) < 4 {
					continue
				}
				add(tgt.alias, line[3:])
			}
		}
		if strings.TrimSpace(baseRef) != "" && validateGitRef(baseRef) == nil {
			if out, err := runPinnedGit(ctx, tgt.binding, nil, "diff", "--name-only", "--ignore-submodules=all", baseRef+"...HEAD"); err == nil && strings.TrimSpace(out) != "" {
				for line := range strings.SplitSeq(out, "\n") {
					add(tgt.alias, line)
				}
			}
		}
	}
	return files
}

func parseSkipWorktreePaths(raw []byte) (map[string]struct{}, []string) {
	exact := make(map[string]struct{})
	var dirs []string
	for entry := range bytes.SplitSeq(raw, []byte{0}) {
		// Format from `git ls-files -z -t`: "<status-char> <path>"
		if len(entry) < 3 || entry[0] != 'S' || entry[1] != ' ' {
			continue
		}
		p := string(entry[2:])
		if strings.HasSuffix(p, "/") {
			dirs = append(dirs, p)
		} else {
			exact[p] = struct{}{}
		}
	}
	return exact, dirs
}

func filterCheckpointPathsNullSep(raw []byte, skipExact map[string]struct{}, skipDirs []string) []byte {
	if len(raw) == 0 {
		return nil
	}
	var buf bytes.Buffer
	buf.Grow(len(raw))
	for entry := range bytes.SplitSeq(raw, []byte{0}) {
		if len(entry) == 0 || entry[len(entry)-1] == '/' {
			continue
		}
		if len(skipExact) > 0 || len(skipDirs) > 0 {
			p := string(entry)
			if _, ok := skipExact[p]; ok {
				continue
			}
			skipped := false
			for _, d := range skipDirs {
				if strings.HasPrefix(p, d) {
					skipped = true
					break
				}
			}
			if skipped {
				continue
			}
		}
		buf.Write(entry)
		buf.WriteByte(0)
	}
	return buf.Bytes()
}

func runGit(ctx context.Context, args ...string) (string, error) {
	return runGitEnv(ctx, hardenedLocalGitEnv(), args...)
}

func runGitEnv(ctx context.Context, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", hardenedLocalGitArgs(args...)...)
	if env != nil {
		cmd.Env = env
	} else {
		cmd.Env = hardenedLocalGitEnv()
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}
