package node

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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
	root, isGit := ProbeGitRoot(ctx, dir)
	if !isGit {
		return "", "", fmt.Errorf("directory %q is not a git repository", dir)
	}
	tmp, err := os.MkdirTemp("", "alex-turn-idx-*")
	if err != nil {
		return "", "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	g := gitDir{root: root, index: filepath.Join(tmp, "index")}
	return g.snapshot(ctx, sessionID, turnNo, g.head(ctx))
}

// snapshot keeps the files as they are, on top of the commit given, and leaves
// the index it used for a cheap second look.
func (g gitDir) snapshot(ctx context.Context, sessionID string, turnNo int, onto string) (ref string, commit string, err error) {
	if turnNo <= 0 {
		existing, err := ListTurnRefs(ctx, g.root, sessionID)
		if err != nil {
			return "", "", err
		}
		if turnNo = 1; len(existing) > 0 {
			turnNo = parseTurnIndexFromRef(existing[0]) + 1
		}
	}
	if err := g.load(ctx, onto); err != nil {
		return "", "", err
	}
	tree, err := g.now(ctx)
	if err != nil {
		return "", "", err
	}
	if commit, err = g.commit(ctx, tree, fmt.Sprintf("alex snapshot session=%s turn=%d", sessionID, turnNo), onto); err != nil {
		return "", "", err
	}
	ref = fmt.Sprintf("%s%s/%d", turnRefPrefix, sanitizeRefSegment(sessionID), turnNo)
	_, err = g.run(ctx, "update-ref", ref, commit)
	return ref, commit, err
}

// load has the index hold a commit. If there is an index already, it goes on knowing
// those of its files that the commit has just so. -i leaves out what the disk has: the
// files are looked at next.
func (g gitDir) load(ctx context.Context, onto string) error {
	if _, err := os.Stat(g.index); err == nil && onto != "" {
		if _, err := g.run(ctx, "read-tree", "-i", "-m", onto); err == nil {
			return nil
		}
	}
	// It was there to save time only. A git that could not read it may leave its lock.
	_, _ = os.Remove(g.index), os.Remove(g.index+".lock")
	_, err := g.run(ctx, "read-tree", cmp.Or(onto, "--empty"))
	return err
}

// ListTurnRefs returns turn snapshot refs newest-first for a session (or all sessions if empty).
func ListTurnRefs(ctx context.Context, dir, sessionID string) ([]string, error) {
	prefix := turnRefPrefix
	if strings.TrimSpace(sessionID) != "" {
		prefix = turnRefPrefix + sanitizeRefSegment(sessionID) + "/"
	}
	out, err := gitRun(ctx, dir, "for-each-ref", "--format=%(refname)", prefix)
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
