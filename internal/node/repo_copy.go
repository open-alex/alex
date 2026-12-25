package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// errOutsideGrant says no more, for what is outside is not for the asker either.
func errOutsideGrant() error {
	return say.Errorf("profile 里写的仓库不在这台设备限定的目录里")
}

// maxRepoCopy keeps a question in a group from filling the owner's disk.
const maxRepoCopy = 2 << 30

type repoCopy struct {
	Commit string
	Files  int
	Bytes  int64
}

// copyRepo puts the files of one commit into dest, which must not exist yet, for
// somebody who may read them and nothing else. There is no .git in it, so no
// remote, hook, history or other branch. What is not committed is not there. A
// committed link is a small file that names its target, so none leads out. With
// within, all of the repository has to be in there, not only its files.
func copyRepo(ctx context.Context, repo, rev, dest string, within []string) (out repoCopy, err error) {
	text, err := gitRun(ctx, repo, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "--git-path", "objects", "--show-object-format")
	if err != nil {
		return out, err
	}
	facts := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(facts) != 4 {
		return out, errors.New("cannot tell where the repository is")
	}
	common, objects, format := facts[1], facts[2], facts[3]
	// Git also looks further up. That would be more than what was named.
	if named, err := os.Stat(repo); err != nil {
		return out, err
	} else if top, err := os.Stat(facts[0]); err != nil || !os.SameFile(named, top) {
		return out, say.Errorf("profile 里写的目录不是一个仓库的最上层")
	}
	if !allWithin(within, common) {
		return out, errOutsideGrant()
	}
	if text, err = gitRun(ctx, repo, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}"); err != nil {
		return out, fmt.Errorf("no such commit: %w", err)
	}
	out.Commit = strings.TrimSpace(text)

	// A repository of its own that only borrows the objects. The settings of the
	// original can name programs for git to run on every file.
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".copy-*")
	if err != nil {
		return out, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir=" + tmp, "-c", "core.symlinks=false", "-c", "core.quotePath=false", "-c", "checkout.workers=0"}, args...)...)
		cmd.Dir = tmp
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + tmp, "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_ATTR_NOSYSTEM=1", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0",
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
		}
		return stdout.String(), nil
	}
	if _, err = git("init", "--quiet", "--bare", "--template=", "--object-format="+format, tmp); err != nil {
		return out, err
	}
	if err = os.MkdirAll(filepath.Join(tmp, "objects", "info"), 0700); err != nil {
		return out, err
	}
	if err = os.WriteFile(filepath.Join(tmp, "objects", "info", "alternates"), []byte(objects+"\n"), 0600); err != nil {
		return out, err
	}
	// They need not be where the repository is, and it can borrow in turn, from
	// others that were never named.
	lent, err := git("count-objects", "-v")
	if err != nil {
		return out, err
	}
	for line := range strings.Lines(lent) {
		if from, ok := strings.CutPrefix(line, "alternate: "); ok && !allWithin(within, strings.TrimSuffix(from, "\n")) {
			return out, errOutsideGrant()
		}
	}
	list, err := git("ls-tree", "-r", "-z", "--format=%(objectsize)", out.Commit)
	if err != nil {
		return out, err
	}
	for size := range strings.SplitSeq(list, "\x00") {
		if n, err := strconv.ParseInt(strings.TrimSpace(size), 10, 64); err == nil { // "-" is a submodule
			out.Files++
			out.Bytes += n
		}
	}
	if out.Bytes > maxRepoCopy {
		return out, say.Errorf("这个仓库有 %d MB，太大了，没有准备副本", out.Bytes>>20)
	}
	if _, err = git("read-tree", out.Commit); err != nil {
		return out, err
	}
	if err = os.Mkdir(dest, 0700); err != nil {
		return out, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, removeCopy(dest))
		}
	}()
	if _, err = git("--work-tree="+dest, "checkout-index", "--all", "--quiet"); err != nil {
		return out, err
	}
	return out, filepath.WalkDir(dest, func(path string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case e.IsDir():
			return os.Chmod(path, 0500)
		case !e.Type().IsRegular():
			return fmt.Errorf("not a plain file: %s", e.Name())
		}
		return os.Chmod(path, 0400)
	})
}

// allWithin looks at where the paths really lead. Without roots everything is in.
func allWithin(roots []string, paths ...string) bool {
	return len(roots) == 0 || !slices.ContainsFunc(paths, func(path string) bool {
		real, err := filepath.EvalSymlinks(path)
		return err != nil || !protocol.IsWithinScopeRoots(real, roots)
	})
}

// removeCopy takes a copy away. Nothing in it can be written to until then.
func removeCopy(dest string) error {
	err := filepath.WalkDir(dest, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() {
			return os.Chmod(path, 0700)
		}
		return nil
	})
	return errors.Join(err, os.RemoveAll(dest))
}
