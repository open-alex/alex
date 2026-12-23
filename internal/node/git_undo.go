package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const turnRefPrefix = "refs/alex/turns/"

// ErrUndoDirtyWorktree is returned when UndoTurn refuses to overwrite external
// uncommitted edits unless force=true is explicitly requested.
var ErrUndoDirtyWorktree = errors.New("worktree has uncommitted external modifications")

// TurnUndoResult summarizes a turn-level snapshot restore.
type TurnUndoResult struct {
	RestoredRef string `json:"restored_ref"`
	TurnIndex   int    `json:"turn_index"`
	Summary     string `json:"summary,omitempty"`
}

func sanitizeRefSegment(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "session"
	}
	return out
}

func parseTurnIndexFromRef(ref string) int {
	parts := strings.Split(ref, "/")
	if len(parts) == 0 {
		return 0
	}
	n, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil {
		return 0
	}
	return n
}

func isValidTurnRef(ref string) bool {
	return strings.HasPrefix(ref, turnRefPrefix) && !strings.Contains(ref, "..") && !strings.ContainsAny(ref, " \t\n\r")
}

// SnapshotTurnRef captures the exact working tree + index into a lightweight git ref
// `refs/alex/turns/<session_id>/<turn_no>` using a temporary GIT_INDEX_FILE.
// It NEVER touches `git stash`, HEAD, or the user's real git index.
func SnapshotTurnRef(ctx context.Context, dir, sessionID string, turnNo int) (ref string, commit string, err error) {
	return snapshotTurn(ctx, dir, sessionID, turnNo, "")
}

// snapshotTurn leaves the index it used in keep, for a cheap second look.
func snapshotTurn(ctx context.Context, dir, sessionID string, turnNo int, keep string) (ref string, commit string, err error) {
	root, isGit := ProbeGitRoot(ctx, dir)
	if !isGit {
		return "", "", fmt.Errorf("directory %q is not a git repository", dir)
	}
	if turnNo <= 0 {
		existing, err := ListTurnRefs(ctx, root, sessionID)
		if err != nil {
			return "", "", err
		}
		maxIdx := 0
		for _, r := range existing {
			if n := parseTurnIndexFromRef(r); n > maxIdx {
				maxIdx = n
			}
		}
		turnNo = maxIdx + 1
	}

	tmpIdxFile, err := os.CreateTemp("", "alex-turn-idx-*")
	if err != nil {
		return "", "", err
	}
	tmpIdxPath := tmpIdxFile.Name()
	_ = tmpIdxFile.Close()
	_ = os.Remove(tmpIdxPath) // git expects non-existent or valid index file
	defer func() { _ = os.Remove(tmpIdxPath) }()
	if keep != "" {
		if err := os.MkdirAll(filepath.Dir(keep), 0o700); err != nil {
			return "", "", err
		}
		_ = os.Remove(keep)
		tmpIdxPath = keep
	}

	idxEnv := append(os.Environ(),
		"GIT_INDEX_FILE="+tmpIdxPath,
		"GIT_AUTHOR_NAME=Alex",
		"GIT_AUTHOR_EMAIL=alex@local",
		"GIT_COMMITTER_NAME=Alex",
		"GIT_COMMITTER_EMAIL=alex@local",
	)
	runWithIdx := func(args ...string) (string, error) {
		full := SafeGitArgs(append([]string{"-C", root}, args...)...)
		cmd := exec.CommandContext(ctx, "git", full...)
		cmd.Env = idxEnv
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if rErr := cmd.Run(); rErr != nil {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), rErr, strings.TrimSpace(stderr.String()))
		}
		return strings.TrimSpace(stdout.String()), nil
	}

	parentHash, headErr := gitRun(ctx, root, "rev-parse", "--verify", "HEAD")
	parentHash = strings.TrimSpace(parentHash)
	if headErr == nil && parentHash != "" {
		if _, err := runWithIdx("read-tree", "HEAD"); err != nil {
			return "", "", err
		}
	} else {
		if _, err := runWithIdx("read-tree", "--empty"); err != nil {
			return "", "", err
		}
	}
	if _, err := runWithIdx("add", "-A"); err != nil {
		return "", "", err
	}
	treeHash, err := runWithIdx("write-tree")
	if err != nil {
		return "", "", err
	}
	commitArgs := []string{"commit-tree", treeHash}
	if headErr == nil && parentHash != "" {
		commitArgs = append(commitArgs, "-p", parentHash)
	}
	msg := fmt.Sprintf("alex snapshot session=%s turn=%d", sessionID, turnNo)
	commitArgs = append(commitArgs, "-m", msg)
	commitHash, err := runWithIdx(commitArgs...)
	if err != nil {
		return "", "", err
	}
	ref = fmt.Sprintf("%s%s/%d", turnRefPrefix, sanitizeRefSegment(sessionID), turnNo)
	if _, err := gitRun(ctx, root, "update-ref", ref, commitHash); err != nil {
		return "", "", err
	}
	return ref, commitHash, nil
}

// ListTurnRefs returns turn snapshot refs newest-first for a session (or all sessions if empty).
func ListTurnRefs(ctx context.Context, dir, sessionID string) ([]string, error) {
	root, isGit := ProbeGitRoot(ctx, dir)
	if !isGit {
		return nil, nil
	}
	prefix := turnRefPrefix
	if strings.TrimSpace(sessionID) != "" {
		prefix = turnRefPrefix + sanitizeRefSegment(sessionID) + "/"
	}
	out, err := gitRun(ctx, root, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return nil, err
	}
	var refs []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if r := strings.TrimSpace(line); r != "" {
			refs = append(refs, r)
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		ti, tj := parseTurnIndexFromRef(refs[i]), parseTurnIndexFromRef(refs[j])
		if ti != tj {
			return ti > tj
		}
		return refs[i] > refs[j]
	})
	return refs, nil
}

// UndoTurn restores the working tree to snapshot ref without touching `git stash`.
// Refuses with ErrUndoDirtyWorktree + diff summary when uncommitted external edits exist
// unless force=true.
func UndoTurn(ctx context.Context, dir, sessionID, ref string, force bool) (TurnUndoResult, error) {
	root, isGit := ProbeGitRoot(ctx, dir)
	if !isGit {
		return TurnUndoResult{}, fmt.Errorf("directory %q is not a git repository", dir)
	}
	targetRef := strings.TrimSpace(ref)
	if targetRef == "" {
		refs, err := ListTurnRefs(ctx, root, sessionID)
		if err != nil {
			return TurnUndoResult{}, err
		}
		if len(refs) == 0 {
			return TurnUndoResult{}, fmt.Errorf("no turn snapshot refs found for session %q", sessionID)
		}
		targetRef = refs[0]
	}
	if !isValidTurnRef(targetRef) || targetRef != fmt.Sprintf("%s%s/%d", turnRefPrefix, sanitizeRefSegment(sessionID), parseTurnIndexFromRef(targetRef)) {
		return TurnUndoResult{}, fmt.Errorf("invalid turn snapshot ref %q", targetRef)
	}
	if _, err := gitRun(ctx, root, "rev-parse", "--verify", targetRef); err != nil {
		return TurnUndoResult{}, fmt.Errorf("turn snapshot ref %q not found: %w", targetRef, err)
	}

	dirty, err := isGitDirty(ctx, root)
	if err != nil {
		return TurnUndoResult{}, err
	}
	if dirty && !force {
		stat, _ := gitRun(ctx, root, "status", "--short")
		diffStat, _ := gitRun(ctx, root, "diff", "--stat", targetRef)
		summary := strings.TrimSpace(stat)
		if ds := strings.TrimSpace(diffStat); ds != "" {
			summary = summary + "\n" + ds
		}
		return TurnUndoResult{
			RestoredRef: targetRef,
			TurnIndex:   parseTurnIndexFromRef(targetRef),
			Summary:     summary,
		}, fmt.Errorf("%w (pass force=true to overwrite):\n%s", ErrUndoDirtyWorktree, summary)
	}

	// Restore tracked tree state directly from snapshot ref.
	if _, err := gitRun(ctx, root, "read-tree", "--reset", "-u", targetRef); err != nil {
		return TurnUndoResult{}, fmt.Errorf("restore turn ref %q: %w", targetRef, err)
	}
	// Clean untracked files added after the snapshot when forcing.
	if force {
		untrackedOut, uErr := gitRun(ctx, root, "ls-files", "--others", "--exclude-standard")
		if uErr == nil {
			for _, line := range strings.Split(strings.TrimSpace(untrackedOut), "\n") {
				rel := strings.TrimSpace(line)
				if rel != "" {
					_ = os.RemoveAll(filepath.Join(root, filepath.FromSlash(rel)))
				}
			}
		}
	}
	return TurnUndoResult{
		RestoredRef: targetRef,
		TurnIndex:   parseTurnIndexFromRef(targetRef),
		Summary:     fmt.Sprintf("restored working tree to %s", targetRef),
	}, nil
}
