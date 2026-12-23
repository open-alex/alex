package node

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	defaultFSReadMaxBytes = 4096
	hardFSReadMaxBytes    = 64 * 1024
)

// WorktreeRecord mirrors a row from a Node's journal.db `active_worktrees` table
// enriched with live git inspection fields when available.
type WorktreeRecord struct {
	Node         string `json:"node,omitempty"`
	JournalPath  string `json:"journal_path,omitempty"`
	SessionID    string `json:"session_id"`
	WorktreePath string `json:"worktree_path"`
	RepoRoot     string `json:"repo_root"`
	CreatedAt    string `json:"created_at"`
	Exists       bool   `json:"exists"`
	Dirty        bool   `json:"dirty"`
	AheadCommits int    `json:"ahead_commits"`
}

// WorktreeFileStat summarizes line additions/deletions for a single file in a diff.
type WorktreeFileStat struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Status  string `json:"status"` // "modified" | "added" | "deleted"
}

// WorktreeDiff is what a session's work changed in the files of a device.
type WorktreeDiff struct {
	SessionID    string             `json:"session_id"`
	WorktreePath string             `json:"worktree_path"`
	RepoRoot     string             `json:"repo_root"`
	Branch       string             `json:"branch,omitempty"`
	BaseRef      string             `json:"base_ref,omitempty"`
	Diff         string             `json:"diff"`
	Files        []WorktreeFileStat `json:"files,omitempty"`
	Untracked    []string           `json:"untracked,omitempty"`
	Dirty        bool               `json:"dirty"`
	AheadCommits int                `json:"ahead_commits"`
	Isolated     bool               `json:"isolated,omitempty"`  // the session has a directory of its own
	Clipped      bool               `json:"clipped,omitempty"`   // there is more than is listed here
	CanUndo      bool               `json:"can_undo,omitempty"`  // the last turn's changes can be taken out again
	UndoNote     string             `json:"undo_note,omitempty"` // or why not
}

// WorktreeMergeResult summarizes a merge from a session worktree into its repo_root.
type WorktreeMergeResult struct {
	SessionID    string   `json:"session_id"`
	WorktreePath string   `json:"worktree_path"`
	RepoRoot     string   `json:"repo_root"`
	MergedCommit bool     `json:"merged_commit"`
	AppliedPatch bool     `json:"applied_patch"`
	CopiedFiles  []string `json:"copied_files,omitempty"`
	Cleaned      bool     `json:"cleaned"`
	Problem      string   `json:"problem,omitempty"` // why the directory is still there
}

// SafeGitArgs returns mandatory git global flags ensuring untrusted repositories
// cannot execute arbitrary hooks or fsmonitor helpers on Node hosts. Looking at a
// repository does not lock it: the owner may be committing there right now.
func SafeGitArgs(args ...string) []string {
	base := []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "--no-optional-locks"}
	return append(base, args...)
}

// inHome spells out a path the owner wrote with a ~. Whose home that is only
// the device knows.
func inHome(path string) string {
	if home, err := os.UserHomeDir(); err == nil && (path == "~" || strings.HasPrefix(path, "~/")) {
		return filepath.Join(home, path[1:])
	}
	return path
}

// isDir tells whether work can start there. A directory the device may not even
// look at is as good as none.
func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func ProbeGitRoot(ctx context.Context, dir string) (string, bool) {
	args := SafeGitArgs("-C", dir, "rev-parse", "--show-toplevel")
	cmd := exec.CommandContext(ctx, "git", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	root := strings.TrimSpace(out.String())
	if root == "" {
		return "", false
	}
	return root, true
}

func CreateWorktree(ctx context.Context, gitRoot, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	args := SafeGitArgs("-C", gitRoot, "worktree", "add", "--detach", destPath, "HEAD")
	cmd := exec.CommandContext(ctx, "git", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git worktree add: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func RemoveWorktree(ctx context.Context, gitRoot, destPath string) error {
	args := SafeGitArgs("-C", gitRoot, "worktree", "remove", "--force", destPath)
	cmd := exec.CommandContext(ctx, "git", args...)
	if output, err := cmd.CombinedOutput(); err != nil {
		if _, statErr := os.Stat(destPath); os.IsNotExist(statErr) {
			return nil
		}
		return fmt.Errorf("git worktree remove: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// ReadFileScoped reads a file on the local Node strictly inside scopeRoots,
// resolving symlinks to prevent escaping out of allowed roots.
func ReadFileScoped(path string, scopeRoots []string, maxBytes int) (protocol.NodeFSReadResult, error) {
	resolved, err := resolvePathWithinScopes(path, scopeRoots, true)
	if err != nil {
		return protocol.NodeFSReadResult{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return protocol.NodeFSReadResult{}, err
	}
	if info.IsDir() {
		return protocol.NodeFSReadResult{}, fmt.Errorf("path %q is a directory", path)
	}
	if maxBytes <= 0 {
		maxBytes = defaultFSReadMaxBytes
	}
	if maxBytes > hardFSReadMaxBytes {
		maxBytes = hardFSReadMaxBytes
	}
	f, err := os.Open(resolved)
	if err != nil {
		return protocol.NodeFSReadResult{}, err
	}
	defer func() { _ = f.Close() }()

	buf, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return protocol.NodeFSReadResult{}, err
	}
	truncated := len(buf) > maxBytes
	if truncated {
		buf = buf[:maxBytes]
	}
	txt := string(buf)
	if truncated {
		txt += "\n...[clipped]"
	}
	return protocol.NodeFSReadResult{
		Path:      path,
		Content:   txt,
		Truncated: truncated,
	}, nil
}

// WriteFileScoped writes a file on the local Node strictly inside scopeRoots,
// resolving existing parent symlinks to prevent escaping out of allowed roots.
func WriteFileScoped(path string, content string, scopeRoots []string) (protocol.NodeFSWriteResult, error) {
	resolved, err := resolvePathWithinScopes(path, scopeRoots, false)
	if err != nil {
		return protocol.NodeFSWriteResult{}, err
	}
	// Reject writing directly onto a scope root directory itself.
	for _, root := range scopeRoots {
		cr, rErr := filepath.EvalSymlinks(filepath.Clean(root))
		if rErr != nil {
			cr = filepath.Clean(root)
		}
		if resolved == cr {
			return protocol.NodeFSWriteResult{}, fmt.Errorf("cannot overwrite scope root directory %q", path)
		}
	}
	parent := filepath.Dir(resolved)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return protocol.NodeFSWriteResult{}, err
	}
	// Re-verify parent after MkdirAll to defend against races/symlinks.
	rechecked, err := resolvePathWithinScopes(path, scopeRoots, false)
	if err != nil {
		return protocol.NodeFSWriteResult{}, err
	}
	if rechecked != resolved {
		return protocol.NodeFSWriteResult{}, fmt.Errorf("path %q changed during directory creation", path)
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(resolved); err == nil {
		if info.IsDir() {
			return protocol.NodeFSWriteResult{}, fmt.Errorf("path %q is a directory", path)
		}
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(parent, ".alex-write-*")
	if err != nil {
		return protocol.NodeFSWriteResult{}, err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return protocol.NodeFSWriteResult{}, err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return protocol.NodeFSWriteResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return protocol.NodeFSWriteResult{}, err
	}
	if err := os.Rename(tmpPath, resolved); err != nil {
		return protocol.NodeFSWriteResult{}, err
	}
	cleanupTmp = false
	return protocol.NodeFSWriteResult{
		Path:         path,
		BytesWritten: len(content),
	}, nil
}

// resolvePathWithinScopes checks lexical scope containment AND symlink-resolved
// containment against every provided scopeRoot.
func resolvePathWithinScopes(target string, scopeRoots []string, mustExist bool) (string, error) {
	if target == "" {
		return "", fmt.Errorf("path required")
	}
	cleanTarget := filepath.Clean(target)
	if !filepath.IsAbs(cleanTarget) {
		return "", fmt.Errorf("path %q must be absolute", target)
	}
	if !protocol.IsWithinScopeRoots(cleanTarget, scopeRoots) {
		return "", fmt.Errorf("path %q outside session scope_roots", target)
	}

	resolvedTarget, err := evalSymlinksAllowMissing(cleanTarget, mustExist)
	if err != nil {
		return "", err
	}

	resolvedRoots := make([]string, 0, len(scopeRoots))
	for _, r := range scopeRoots {
		cr := filepath.Clean(r)
		if !filepath.IsAbs(cr) {
			continue
		}
		if rr, rErr := filepath.EvalSymlinks(cr); rErr == nil {
			resolvedRoots = append(resolvedRoots, rr)
		} else {
			resolvedRoots = append(resolvedRoots, cr)
		}
	}
	if !protocol.IsWithinScopeRoots(resolvedTarget, resolvedRoots) {
		return "", fmt.Errorf("resolved path %q escapes session scope_roots", target)
	}
	return resolvedTarget, nil
}

func evalSymlinksAllowMissing(cleanTarget string, mustExist bool) (string, error) {
	resolved, err := filepath.EvalSymlinks(cleanTarget)
	if err == nil {
		return resolved, nil
	}
	if mustExist {
		return "", err
	}
	// Walk upward until an existing ancestor is found, resolve symlinks there,
	// then re-join trailing non-existent components.
	var tail []string
	cur := cleanTarget
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		r, rErr := filepath.EvalSymlinks(cur)
		if rErr == nil {
			parts := append([]string{r}, tail...)
			return filepath.Join(parts...), nil
		}
		if !os.IsNotExist(rErr) {
			return "", rErr
		}
	}
}

// IntersectScopeRoots returns the target path validation helper ensuring a caller
// can only restrict (never widen) a session's known scope roots.
func IntersectScopeRoots(target string, requested, sessionRoots []string) error {
	if len(requested) == 0 {
		return fmt.Errorf("scope_roots required")
	}
	if _, err := resolvePathWithinScopes(target, requested, false); err != nil {
		return err
	}
	if len(sessionRoots) == 0 {
		return fmt.Errorf("node-recorded scope_roots required")
	}
	if _, err := resolvePathWithinScopes(target, sessionRoots, false); err != nil {
		return fmt.Errorf("path %q outside node-recorded session scope_roots: %w", target, err)
	}
	return nil
}

// ListJournalWorktrees reads active_worktrees rows from a node's journal.db.
func ListJournalWorktrees(ctx context.Context, journalPath, nodeName string) ([]WorktreeRecord, error) {
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(3000)", journalPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, `SELECT worktree_path, repo_root, session_id, created_at FROM active_worktrees ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []WorktreeRecord
	for rows.Next() {
		var rec WorktreeRecord
		if err := rows.Scan(&rec.WorktreePath, &rec.RepoRoot, &rec.SessionID, &rec.CreatedAt); err != nil {
			return nil, err
		}
		rec.Node = nodeName
		rec.JournalPath = journalPath
		if st, sErr := os.Stat(rec.WorktreePath); sErr == nil && st.IsDir() {
			rec.Exists = true
			dirty, _ := isGitDirty(ctx, rec.WorktreePath)
			rec.Dirty = dirty
			ahead, _ := countAheadCommits(ctx, rec.RepoRoot, rec.WorktreePath)
			rec.AheadCommits = ahead
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteJournalWorktree removes a worktree entry from a node's journal.db.
func DeleteJournalWorktree(ctx context.Context, journalPath, worktreePath string) error {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", journalPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(ctx, `DELETE FROM active_worktrees WHERE worktree_path = ?`, worktreePath)
	return err
}

// DiffWorktree shows what a session's own directory would bring to the
// repository: its commits, its edits and its new files.
func DiffWorktree(ctx context.Context, rec WorktreeRecord) (WorktreeDiff, error) {
	out := WorktreeDiff{SessionID: rec.SessionID, WorktreePath: rec.WorktreePath, RepoRoot: rec.RepoRoot, BaseRef: "HEAD", Isolated: true}
	if _, err := os.Stat(rec.WorktreePath); err != nil {
		return WorktreeDiff{}, fmt.Errorf("worktree %q missing: %w", rec.WorktreePath, err)
	}
	g := gitDir{root: rec.WorktreePath}
	head, err := g.run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return WorktreeDiff{}, err
	}
	if out.Branch = currentBranch(ctx, rec.WorktreePath); out.Branch == "" {
		short, _ := g.run(ctx, "rev-parse", "--short", "HEAD")
		out.Branch = "detached@" + short
	}
	base := head
	if out.AheadCommits, _ = countAheadCommits(ctx, rec.RepoRoot, rec.WorktreePath); out.AheadCommits > 0 {
		theirs, _ := gitRun(ctx, rec.RepoRoot, "rev-parse", "HEAD")
		// The repository may have gone on since. That is not this session's doing.
		if base, err = g.run(ctx, "merge-base", strings.TrimSpace(theirs), head); err != nil {
			return WorktreeDiff{}, err
		}
		out.BaseRef = base
	}

	index, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return WorktreeDiff{}, err
	}
	live, done, err := g.live(ctx, index, head)
	if err != nil {
		return WorktreeDiff{}, err
	}
	defer done()
	if out.Untracked, err = untrackedFiles(ctx, rec.WorktreePath); err != nil {
		return WorktreeDiff{}, err
	}
	tree, err := live.now(ctx)
	if err != nil {
		return WorktreeDiff{}, err
	}
	committed, err := g.run(ctx, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return WorktreeDiff{}, err
	}
	out.Dirty = tree != committed
	out.Files, out.Diff, out.Clipped, err = live.between(ctx, base, tree)
	return out, err
}

func parseNumstat(raw string) []WorktreeFileStat {
	var out []WorktreeFileStat
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		added, _ := strconv.Atoi(parts[0])
		removed, _ := strconv.Atoi(parts[1])
		out = append(out, WorktreeFileStat{
			Path:    parts[2],
			Added:   added,
			Removed: removed,
			Status:  "modified",
		})
	}
	return out
}

// MergeWorktree safely merges commits and/or working-tree edits from a session worktree
// back into rec.RepoRoot. Refuses to proceed if repo_root has uncommitted tracked changes.
func MergeWorktree(ctx context.Context, rec WorktreeRecord, keep bool) (WorktreeMergeResult, error) {
	res := WorktreeMergeResult{
		SessionID:    rec.SessionID,
		WorktreePath: rec.WorktreePath,
		RepoRoot:     rec.RepoRoot,
	}
	if _, err := os.Stat(rec.WorktreePath); err != nil {
		return res, fmt.Errorf("worktree %q missing: %w", rec.WorktreePath, err)
	}
	repoDirty, err := isGitDirty(ctx, rec.RepoRoot)
	if err != nil {
		return res, fmt.Errorf("check repo status: %w", err)
	}
	if repoDirty {
		return res, fmt.Errorf("target repository %q has uncommitted changes; commit or stash before merging worktree %s", rec.RepoRoot, rec.SessionID)
	}

	// Pre-check untracked file collisions before modifying repo_root.
	untracked, err := untrackedFiles(ctx, rec.WorktreePath)
	if err != nil {
		return res, err
	}
	for _, rel := range untracked {
		if _, statErr := os.Stat(filepath.Join(rec.RepoRoot, rel)); statErr == nil {
			return res, fmt.Errorf("untracked file %q already exists in target repo %q", rel, rec.RepoRoot)
		}
	}

	// 1. Merge commits if worktree HEAD is ahead of repo_root HEAD.
	ahead, err := countAheadCommits(ctx, rec.RepoRoot, rec.WorktreePath)
	if err != nil {
		return res, err
	}
	if ahead > 0 {
		wtHead, hErr := gitRun(ctx, rec.WorktreePath, "rev-parse", "HEAD")
		if hErr != nil {
			return res, hErr
		}
		wtHead = strings.TrimSpace(wtHead)
		if _, ffErr := gitRun(ctx, rec.RepoRoot, "merge", "--ff-only", wtHead); ffErr != nil {
			if _, mErr := gitRun(ctx, rec.RepoRoot, "merge", "--no-edit", wtHead); mErr != nil {
				if _, err := gitRun(ctx, rec.RepoRoot, "merge", "--abort"); err != nil {
					return res, say.Errorf("提交有冲突，目标仓库停在合并到一半的地方，请到那里处理：%w", err)
				}
				return res, fmt.Errorf("git merge conflict for worktree %s (aborted cleanly): %w", rec.SessionID, mErr)
			}
		}
		res.MergedCommit = true
	}

	// 2. Apply uncommitted tracked diff cleanly if present.
	patch, err := gitRunBytes(ctx, rec.WorktreePath, "diff", "--binary", "HEAD")
	if err != nil {
		return res, err
	}
	if len(bytes.TrimSpace(patch)) > 0 {
		if err := gitApplyPatch(ctx, rec.RepoRoot, patch, true); err != nil && res.MergedCommit {
			return res, say.Errorf("提交已经合入目标仓库，但还没提交的改动套不上，留在原来的目录里：%w", err)
		} else if err != nil {
			return res, fmt.Errorf("worktree patch check failed (repo unchanged): %w", err)
		}
		if err := gitApplyPatch(ctx, rec.RepoRoot, patch, false); err != nil {
			return res, fmt.Errorf("worktree patch apply failed: %w", err)
		}
		res.AppliedPatch = true
	}

	// 3. Copy untracked files into repo_root.
	for _, rel := range untracked {
		src := filepath.Join(rec.WorktreePath, rel)
		dst := filepath.Join(rec.RepoRoot, rel)
		data, rErr := os.ReadFile(src)
		if rErr != nil {
			return res, rErr
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return res, err
		}
		info, sErr := os.Stat(src)
		mode := os.FileMode(0o644)
		if sErr == nil {
			mode = info.Mode().Perm()
		}
		if err := os.WriteFile(dst, data, mode); err != nil {
			return res, err
		}
		res.CopiedFiles = append(res.CopiedFiles, rel)
	}

	if !keep {
		// The work is in by now, whatever becomes of the directory.
		if err := dropWorktree(ctx, rec); err != nil {
			res.Problem = err.Error()
		} else {
			res.Cleaned = true
		}
	}
	return res, nil
}

func untrackedFiles(ctx context.Context, dir string) ([]string, error) {
	out, err := gitRun(ctx, dir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), nil
}

// CleanWorktree removes a session worktree and deletes its journal row. Unless
// force is true it refuses to lose changes, or commits that no branch holds.
func CleanWorktree(ctx context.Context, rec WorktreeRecord, force bool) error {
	if _, err := os.Stat(rec.WorktreePath); err == nil {
		dirty, err := isGitDirty(ctx, rec.WorktreePath)
		if err != nil {
			return err
		}
		if dirty && !force {
			return fmt.Errorf("worktree %s (%s) has uncommitted changes; pass --force to discard", rec.SessionID, rec.WorktreePath)
		}
		alone, err := gitRun(ctx, rec.WorktreePath, "rev-list", "--count", "HEAD", "--not", "--branches", "--tags", "--remotes")
		if err != nil {
			return err
		}
		if n := strings.TrimSpace(alone); n != "0" && !force {
			return say.Errorf("还有 %s 个提交没有合并，清理后就找不回来了", n)
		}
	}
	return dropWorktree(ctx, rec)
}

func dropWorktree(ctx context.Context, rec WorktreeRecord) error {
	if err := RemoveWorktree(ctx, rec.RepoRoot, rec.WorktreePath); err != nil {
		return err
	}
	if rec.JournalPath != "" {
		return DeleteJournalWorktree(ctx, rec.JournalPath, rec.WorktreePath)
	}
	return nil
}

func isGitDirty(ctx context.Context, dir string) (bool, error) {
	out, err := gitRun(ctx, dir, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

func countAheadCommits(ctx context.Context, repoRoot, wtPath string) (int, error) {
	wtHead, err := gitRun(ctx, wtPath, "rev-parse", "HEAD")
	if err != nil {
		return 0, err
	}
	repoHead, err := gitRun(ctx, repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return 0, err
	}
	wtHead = strings.TrimSpace(wtHead)
	repoHead = strings.TrimSpace(repoHead)
	if wtHead == "" || repoHead == "" || wtHead == repoHead {
		return 0, nil
	}
	out, err := gitRun(ctx, repoRoot, "rev-list", "--count", repoHead+".."+wtHead)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, err
	}
	return n, nil
}

func gitRun(ctx context.Context, dir string, args ...string) (string, error) {
	b, err := gitRunBytes(ctx, dir, args...)
	return string(b), err
}

func gitRunBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	full := SafeGitArgs(append([]string{"-C", dir}, args...)...)
	cmd := exec.CommandContext(ctx, "git", full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func gitApplyPatch(ctx context.Context, dir string, patch []byte, checkOnly bool) error {
	args := []string{"-C", dir, "apply"}
	if checkOnly {
		args = append(args, "--check")
	}
	full := SafeGitArgs(args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Stdin = bytes.NewReader(patch)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git apply: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
