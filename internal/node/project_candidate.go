package node

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// own lists the files that a job may commit. An older Hub names none and means
// everything there is.
func own(q protocol.ProjectJob) []string {
	if len(q.Paths) == 0 {
		return nil
	}
	return slices.Concat(q.Paths, q.Agreed)
}

func overlap(list, set []string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(p string) bool { return !slices.Contains(set, p) })
}

// entries says how these files lie in a tree, the way update-index reads it, as
// far as they are not the same in the other one.
func entries(ctx context.Context, g gitDir, from, to string, files []string) ([]byte, error) {
	out, _, err := g.read(ctx, 16<<20, "diff-tree", "--no-ext-diff", "--no-renames", "--no-abbrev", "-r", "--raw", "-z", from, to)
	var b bytes.Buffer
	for pair := range slices.Chunk(strings.Split(string(out), "\x00"), 2) {
		if len(pair) == 2 && slices.Contains(files, pair[1]) {
			if meta := strings.Fields(pair[0]); len(meta) == 5 { // :mode mode object object kind
				b.WriteString(meta[1] + " " + meta[3] + "\t" + pair[1] + "\x00")
			}
		}
	}
	return b.Bytes(), err
}

// putIn changes these files in an index. An entry they have no room for, a
// directory where one of them is a file now, goes away.
func (g gitDir) putIn(ctx context.Context, entries []byte) error {
	cmd := g.command(ctx, "update-index", "-z", "--index-info")
	cmd.Stdin = bytes.NewReader(entries)
	return cmd.Run()
}

// putOn is the tree that one becomes with these files.
func putOn(ctx context.Context, repo, tree string, entries []byte) (string, error) {
	tmp, err := os.MkdirTemp("", "alex-index-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	g := gitDir{root: repo, index: filepath.Join(tmp, "index")}
	if _, err = g.run(ctx, "read-tree", tree); err == nil {
		err = g.putIn(ctx, entries)
	}
	if err != nil {
		return "", err
	}
	return g.run(ctx, "write-tree")
}

// candidate is the tree that these files make of the commit a change started
// from. What else lies in the checkout is not in it.
func candidate(ctx context.Context, c protocol.ProjectChange, files []string) (string, error) {
	list, err := entries(ctx, gitDir{root: c.Repository}, c.Base+"^{tree}", c.After, files)
	if err != nil {
		return "", err
	}
	return putOn(ctx, c.Repository, c.Base, list)
}

// stagedIndex is the index the owner has after a commit: his own, with the files of
// the job as the commit has them. As in a commit by git itself it lies in the lock
// until the branch has moved, so nobody else writes to the index meanwhile, and if
// the branch cannot move his is still the one it was.
type stagedIndex struct{ path string }

func (s stagedIndex) use() error  { return os.Rename(s.path+".lock", s.path) }
func (s stagedIndex) drop() error { return os.Remove(s.path + ".lock") }

// stage makes one. It refuses if something of the owner's would have to go for that,
// or if another program is writing to the index.
func stage(ctx context.Context, q protocol.ProjectJob, tree string) (s stagedIndex, err error) {
	unclear := say.Errorf("无法核对暂存区")
	g := gitDir{root: q.Change.Repository}
	if s.path, err = g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index"); err != nil {
		return s, unclear
	}
	mode, at := os.FileMode(0o644), time.Now()
	if old, err := os.Stat(s.path); err == nil {
		mode, at = old.Mode().Perm(), old.ModTime()
	}
	lock, err := os.OpenFile(s.path+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return s, say.Errorf("暂存区正被别的 git 操作占用，还没有提交")
	}
	defer func() {
		if e := lock.Close(); err == nil && e != nil {
			err = unclear
		}
		if err != nil {
			_ = s.drop()
		}
	}()
	tmp, err := os.MkdirTemp("", "alex-index-*")
	if err != nil {
		return s, unclear
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	g.index = filepath.Join(tmp, "index")
	raw, err := os.ReadFile(s.path)
	if err == nil {
		err = os.WriteFile(g.index, raw, 0o600)
	}
	if err == nil { // git takes a file for unchanged only if the index is newer
		err = os.Chtimes(g.index, at, at)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) { // nothing was ever staged
		return s, unclear
	}
	list, err := entries(ctx, g, q.Change.Base+"^{tree}", tree, own(q))
	var was, then string
	if err == nil {
		was, err = g.run(ctx, "write-tree")
	}
	if err == nil {
		err = g.putIn(ctx, list)
	}
	if err == nil {
		then, err = g.run(ctx, "write-tree")
	}
	var changes []string
	if err == nil {
		changes, err = names(ctx, g, was, then)
	}
	if err != nil {
		return s, unclear
	}
	if his := slices.DeleteFunc(changes, func(p string) bool { return slices.Contains(own(q), p) }); len(his) > 0 {
		return s, say.Errorf("暂存区里的 %s 和这次改动放不到一起，还没有提交", strings.Join(his[:min(3, len(his))], say.T("、")))
	}
	if raw, err = os.ReadFile(g.index); err == nil {
		_, err = lock.Write(raw)
	}
	if err != nil {
		return s, unclear
	}
	return s, nil
}

// jobTree is the candidate of a job.
func jobTree(ctx context.Context, q protocol.ProjectJob) (string, error) {
	if len(q.Paths) == 0 {
		return q.Change.After, nil
	}
	return candidate(ctx, q.Change, own(q))
}

// leftOut names what else is not committed in the checkout and could matter to a
// check. A credential is never tried out.
func leftOut(ctx context.Context, q protocol.ProjectJob) ([]string, error) {
	if len(q.Paths) == 0 {
		return nil, nil
	}
	all, err := names(ctx, gitDir{root: q.Change.Repository}, q.Change.Base+"^{tree}", q.Change.After)
	files := own(q)
	return slices.DeleteFunc(all, func(p string) bool { return private(p) || slices.Contains(files, p) }), err
}
