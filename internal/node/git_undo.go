package node

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const turnRefPrefix = "refs/alex/turns/"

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

// One undo at a time: a second click finds nothing left to do.
var undoing sync.Mutex

const (
	maxUndoFiles = 5000
	maxUndoBytes = 64 << 20
)

// undoTurn takes out of the files what the last turn put in, and leaves what
// was done to them since. Where the two touch, no file is changed.
func (d *Daemon) undoTurn(ctx context.Context, sid domain.SessionID) (out protocol.TurnUndone, err error) {
	undoing.Lock()
	defer undoing.Unlock()
	c, _, running, err := d.lastTurn(ctx, sid)
	switch {
	case err != nil:
		return out, err
	case running:
		return out, say.Errorf("这条对话还在做，先停下它再撤销")
	case c.before == "":
		return out, say.Errorf("没有可以撤销的改动")
	}
	if busy, err := d.changing(ctx, c.root, sid); err != nil {
		return out, err
	} else if busy {
		return out, say.Errorf("另一条对话正在这个目录里做事，等它做完再撤销")
	}
	g := gitDir{root: c.root}
	files, err := g.names(ctx, c.before, c.after)
	if err != nil {
		return out, err
	}
	tooMuch := say.Errorf("这一轮的改动太多，没法自动撤销")
	if len(files) > maxUndoFiles {
		return out, tooMuch
	}
	live, done, err := liveDir(ctx, c.root, "", c.before)
	if err != nil {
		return out, err
	}
	defer done()
	now, err := live.now(ctx)
	if err != nil {
		return out, err
	}
	if files, err = live.names(ctx, c.before, now, files...); err != nil {
		return out, err
	}
	if len(files) == 0 {
		return out, say.Errorf("这些文件已经是这一轮之前的样子")
	}
	back, clipped, err := g.patch(ctx, c.after, c.before, files...)
	if err == nil && clipped {
		err = tooMuch
	}
	if err != nil {
		return out, err
	}
	// Lines next to each other need a merge, which older Git cannot do here.
	if live.apply(ctx, back, "--cached") != nil && live.apply(ctx, back, "--cached", "--3way") != nil {
		since, err := live.names(ctx, c.after, now, files...)
		if err != nil {
			return out, err
		}
		return out, say.Errorf("%s 在这一轮之后又改过，和这一轮改在了同一处。一个文件都没有动", someFiles(since))
	}
	want, err := live.run(ctx, "write-tree")
	if err != nil {
		return out, err
	}
	step, _, err := live.patch(ctx, now, want, files...)
	if err != nil {
		return out, err
	}

	// From here on it goes through, even if nobody waits for the answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := g.apply(ctx, step); err != nil {
		return out, say.Errorf("文件刚刚又变了，一个都没有动，可以再试一次")
	}
	if now, err = live.now(ctx); err != nil {
		return out, err
	}
	if left, err := live.names(ctx, now, want, files...); err != nil || len(left) > 0 {
		return out, say.Errorf("没有全部改回来，请核对 %s", someFiles(left))
	}
	if head, err := g.names(ctx, c.after, "HEAD", files...); err == nil {
		out.Committed = len(head) < len(files)
		// What the turn had staged would still go into the owner's next commit.
		staged, _ := g.names(ctx, "--cached", "HEAD", files...)
		others, _ := g.names(ctx, "--cached", c.after, files...)
		staged = slices.DeleteFunc(staged, func(f string) bool { return slices.Contains(others, f) })
		if len(staged) > 0 {
			if _, err := g.run(ctx, append([]string{"--literal-pathspecs", "reset", "-q", "HEAD", "--"}, staged...)...); err != nil {
				return out, say.Errorf("文件已经改回来，但暂存区里还留着这一轮的内容：%w", err)
			}
		}
	}
	out.Files = files
	_, err = d.journal.db.ExecContext(ctx, `UPDATE turn_changes SET before_commit='', after_commit='' WHERE session_id=? AND after_commit=?`, string(sid), c.after)
	return out, err
}

// changing tells whether another conversation is at work in there.
func (d *Daemon) changing(ctx context.Context, root string, but domain.SessionID) (busy bool, err error) {
	d.mu.Lock()
	active, _ := json.Marshal(slices.Collect(maps.Keys(d.activeCommands)))
	d.mu.Unlock()
	err = d.journal.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM turn_changes WHERE root=? AND running<>'' AND session_id<>? AND session_id IN (SELECT value FROM json_each(?)))`, root, string(but), string(active)).Scan(&busy)
	return busy, err
}

func someFiles(files []string) string {
	if len(files) > 3 {
		return say.T("%s 等 %d 个文件", strings.Join(files[:3], say.T("、")), len(files))
	}
	return strings.Join(files, say.T("、"))
}
