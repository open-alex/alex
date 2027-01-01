package node

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/open-alex/alex/internal/protocol"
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
	Working      bool   `json:"working,omitempty"` // a turn runs there, or broke off and nobody has looked since

	back bool // all of it is in the owner's directory

	// noted has the device keep what is written into the owner's directory as work
	// of the conversation, which it can show and undo. It returns once that begins.
	noted func(context.Context) (func(), error)

	hook func(step string, i int) error // a test stops it half way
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
	SavedBranch  string             `json:"saved_branch,omitempty"` // the copy's HEAD is safe on this local branch
	CopyState    string             `json:"copy_state,omitempty"`   // modified, committed, mixed, or unknown
	CopyCommit   string             `json:"copy_commit,omitempty"`  // full HEAD, only if it accounts for all outstanding changes
	BaseRef      string             `json:"base_ref,omitempty"`
	Diff         string             `json:"diff"`
	Files        []WorktreeFileStat `json:"files,omitempty"`
	Ignored      []string           `json:"ignored,omitempty"`     // goes with a directory of its own, which nothing else tells
	IgnoredKey   string             `json:"ignored_key,omitempty"` // to agree to that
	Losses       []string           `json:"losses,omitempty"`      // what else is nowhere but there, in words
	LossesKey    string             `json:"losses_key,omitempty"`  // to agree to both
	Dirty        bool               `json:"dirty"`
	AheadCommits int                `json:"ahead_commits"`
	Isolated     bool               `json:"isolated,omitempty"`  // the session has a directory of its own
	Clipped      bool               `json:"clipped,omitempty"`   // there is more than is listed here
	ReadOnly     bool               `json:"read_only,omitempty"` // the workspace grant allows preview only
	CanUndo      bool               `json:"can_undo,omitempty"`  // the last turn's changes can be taken out again
	UndoNote     string             `json:"undo_note,omitempty"` // or why not
	Whole        bool               `json:"whole,omitempty"`     // of all the turns, not only of the last one
	Shared       bool               `json:"shared,omitempty"`    // others worked in the same directory meanwhile

	// Of a copy, and what putting it back does.
	Goes   int               `json:"goes"`             // so many files
	Both   []string          `json:"both,omitempty"`   // the owner has changed them as well, and both changes stay
	Merged []string          `json:"merged,omitempty"` // he had changed them in the same place, and the conversation has put the two together
	Clash  []string          `json:"clash,omitempty"`  // they do not go
	Why    map[string]string `json:"why,omitempty"`    // each of those, in words
	Less   []string          `json:"less,omitempty"`   // files of the owner's that are gone then
	Key    string            `json:"key,omitempty"`    // to agree to all this

	left   *remains // for AddLosses
	unsure error
}

// WorktreeMergeResult summarizes a merge from a session worktree into its repo_root.
type WorktreeMergeResult struct {
	SessionID    string            `json:"session_id"`
	WorktreePath string            `json:"worktree_path"`
	RepoRoot     string            `json:"repo_root"`
	Files        []string          `json:"files,omitempty"`  // put back
	Both         []string          `json:"both,omitempty"`   // of these, changed on both sides
	Merged       []string          `json:"merged,omitempty"` // of these, changed in the same place and put together by the conversation
	Less         []string          `json:"less,omitempty"`   // of these, the owner has them no more
	Aside        string            `json:"aside,omitempty"`  // where the ones they took the place of are
	Left         []string          `json:"left,omitempty"`   // not put back
	Why          map[string]string `json:"why,omitempty"`    // each of those, in words
	Commits      int               `json:"commits,omitempty"`
	Cleaned      bool              `json:"cleaned"`
	Problem      string            `json:"problem,omitempty"` // why the directory is still there
}

// SafeGitArgs returns mandatory git global flags ensuring untrusted repositories
// cannot execute arbitrary hooks or fsmonitor helpers on Node hosts, and that a
// look at one does not lock it while somebody commits.
func SafeGitArgs(args ...string) []string {
	base := []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "--no-optional-locks"}
	return append(base, args...)
}

// ShellQuote makes one word of a text the owner is to paste into a shell.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// isOwnDir is for one the device has made: a link in its place leads anywhere.
func isOwnDir(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir()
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

// appleGit is the Git behind the one macOS puts on the path, which looks for the
// developer tools anew each time and takes as long again as Git does.
var appleGit = sync.OnceValue(func() string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "/usr/bin/xcrun", "-f", "git").Output()
	return strings.TrimSpace(string(out))
})

// gitCommand is how the device runs Git. The developer tools can be moved or taken away
// while it runs, and it goes by the path again then.
func gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	name := "git"
	if runtime.GOOS == "darwin" {
		if found, _ := exec.LookPath(name); found == "/usr/bin/git" && isProgram(appleGit()) {
			name = appleGit()
		}
	}
	return exec.CommandContext(ctx, name, args...) // #nosec G204 -- Git, by the path or as macOS names it
}

func isProgram(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}

func ProbeGitRoot(ctx context.Context, dir string) (string, bool) {
	args := SafeGitArgs("-C", dir, "rev-parse", "--show-toplevel")
	cmd := gitCommand(ctx, args...)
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
	cmd := gitCommand(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git worktree add: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func RemoveWorktree(ctx context.Context, gitRoot, destPath string) error {
	args := SafeGitArgs("-C", gitRoot, "worktree", "remove", "--force", destPath)
	cmd := gitCommand(ctx, args...)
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

// ListJournalWorktrees reads active_worktrees rows from a node's journal.db,
// without looking into any of them.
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
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out { // a device that never ran this version keeps no such record
		_ = db.QueryRowContext(ctx, `SELECT running<>'' FROM turn_changes WHERE session_id=?`, out[i].SessionID).Scan(&out[i].Working)
	}
	return out, nil
}

// Look asks Git how far along the work in it is, which takes a while.
func (rec *WorktreeRecord) Look(ctx context.Context) {
	if rec.Exists {
		rec.Dirty, _ = isGitDirty(ctx, rec.WorktreePath)
		rec.AheadCommits, _ = countAheadCommits(ctx, rec.RepoRoot, rec.WorktreePath)
	}
}

// DeleteJournalWorktree removes a worktree entry from a node's journal.db. The
// conversation hears of it with its next turn.
func DeleteJournalWorktree(ctx context.Context, rec WorktreeRecord) error {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", rec.JournalPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	since := copyDropped
	if rec.back {
		since = copyBack
	}
	if _, err = db.ExecContext(ctx, copySchema+`INSERT OR REPLACE INTO files_since(session_id, what)
		SELECT session_id, ? FROM active_worktrees WHERE worktree_path = ?`, since, rec.WorktreePath); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, dirsSchema+`UPDATE copied_from SET gone=? WHERE copy=?`, time.Now().UnixMilli(), rec.WorktreePath); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM active_worktrees WHERE worktree_path = ?`, rec.WorktreePath)
	return err
}

// DiffWorktree shows what a session's own directory would bring to the
// repository: its commits, its edits and its new files.
func DiffWorktree(ctx context.Context, rec WorktreeRecord) (WorktreeDiff, error) {
	out := WorktreeDiff{SessionID: rec.SessionID, WorktreePath: rec.WorktreePath, RepoRoot: rec.RepoRoot, BaseRef: "HEAD", Isolated: true}
	if _, err := os.Stat(rec.WorktreePath); err != nil {
		return WorktreeDiff{}, fmt.Errorf("worktree %q missing: %w", rec.WorktreePath, err)
	}
	out.Branch = WorktreeBranch(ctx, rec.WorktreePath)
	s, done, err := rec.stands(ctx)
	if err != nil {
		return WorktreeDiff{}, err
	}
	defer done()
	out.BaseRef, out.SavedBranch = s.base, s.savedBranch
	left, unsure := s.remains(ctx)
	out.left, out.unsure = &left, unsure
	out.AheadCommits, err = rec.committed(ctx, s.base)
	if err = errors.Join(err, s.showCopy(ctx, &out)); err == nil {
		s.describeCopy(ctx, &out)
	}
	return out, err
}

// WorktreeBranch names what is checked out in dir, if it is a checkout at all.
func WorktreeBranch(ctx context.Context, dir string) string {
	if branch := currentBranch(ctx, dir); branch != "" {
		return branch
	}
	short, err := gitRun(ctx, dir, "rev-parse", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return "detached@" + strings.TrimSpace(short)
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
	cmd := gitCommand(ctx, full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, failed(strings.Join(args, " "), err, stderr.Bytes())
	}
	return stdout.Bytes(), nil
}
