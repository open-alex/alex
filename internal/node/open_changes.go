package node

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

const (
	openChangeAge   = 24 * time.Hour // what nobody has touched since is not being worked on
	openChangeMost  = 6
	openChangeFiles = 30
	openChangeLine  = 50 // commits. More than that is a line of its own and not a change
)

// openChanges are the changes in the other worktrees of a repository that no branch of a
// remote has yet, the latest first. It goes by what Git has on record: who changed a file,
// with which tool and whether Alex was there makes no difference.
func openChanges(ctx context.Context, root string) []protocol.OpenChange {
	listed, err := gitRun(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil
	}
	type copied struct{ dir, head, branch string }
	var trees []copied
	for part := range strings.SplitSeq(listed, "\n\n") {
		var c copied
		for line := range strings.Lines(part) {
			switch key, v, _ := strings.Cut(strings.TrimSpace(line), " "); key {
			case "worktree":
				c.dir = v
			case "HEAD":
				c.head = v
			case "branch":
				c.branch = strings.TrimPrefix(v, "refs/heads/")
			}
		}
		if c.dir != "" && c.head != "" {
			trees = append(trees, c)
		}
	}
	if len(trees) < 2 {
		return nil
	}
	first := trees[0]
	remote, _ := gitRun(ctx, root, "for-each-ref", "--count=1", "--format=x", "refs/remotes")
	main, _ := gitRun(ctx, root, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	main = strings.TrimPrefix(strings.TrimSpace(main), "origin/")

	found := make([]protocol.OpenChange, len(trees))
	var all sync.WaitGroup
	turns := make(chan struct{}, 8)
	for i, c := range trees {
		if c.dir == root {
			continue
		}
		all.Go(func() {
			turns <- struct{}{}
			defer func() { <-turns }()
			at := touched(ctx, c.dir)
			if time.Since(at) > openChangeAge {
				return
			}
			not := []string{"--no-merges", c.head, "--not"}
			switch {
			case strings.TrimSpace(remote) == "":
				not = append(not, first.head)
			case c.branch != "" && c.branch != first.branch && c.branch != main:
				not = append(not, "--exclude=*/"+c.branch, "--remotes") // pushed for review is not in yet
			default:
				not = append(not, "--remotes")
			}
			found[i] = openIn(ctx, c.dir, not)
			found[i].Dir, found[i].Branch, found[i].At = c.dir, c.branch, at
		})
	}
	all.Wait()
	found = slices.DeleteFunc(found, func(c protocol.OpenChange) bool { return c.Total == 0 })
	slices.SortFunc(found, func(a, b protocol.OpenChange) int { return cmp.Or(b.At.Compare(a.At), cmp.Compare(a.Dir, b.Dir)) })
	return found[:min(len(found), openChangeMost)]
}

// touched is when something was last staged, committed or checked out there.
func touched(ctx context.Context, dir string) (at time.Time) {
	own, err := gitRun(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return at
	}
	for _, name := range []string{"index", "logs/HEAD"} {
		if f, err := os.Stat(filepath.Join(strings.TrimSpace(own), name)); err == nil && f.ModTime().After(at) {
			at = f.ModTime()
		}
	}
	return at
}

func openIn(ctx context.Context, dir string, not []string) (c protocol.OpenChange) {
	g, seen := gitDir{root: dir}, map[string]bool{}
	note := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			c.Files = append(c.Files, name)
		}
	}
	// New files alone are mostly what was copied there along with the repository.
	status, err := g.list(ctx, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=normal")
	edited := err == nil && slices.ContainsFunc(status, func(line string) bool { return !strings.HasPrefix(line, "?? ") })
	count, _ := gitRun(ctx, dir, append([]string{"rev-list", "--count"}, not...)...)
	if n, _ := strconv.Atoi(strings.TrimSpace(count)); n > 0 && n <= openChangeLine {
		c.Commits = n
		subject, _ := gitRun(ctx, dir, append([]string{"log", "-1", "--format=%s"}, not...)...)
		c.Subject = strings.TrimSpace(subject)
	}
	if edited || c.Commits > 0 {
		for _, line := range status {
			if len(line) > 3 {
				note(line[3:])
			}
		}
	}
	if c.Commits > 0 {
		names, _ := g.list(ctx, append([]string{"log", "-z", "--name-only", "--format="}, not...)...)
		for _, name := range names {
			note(strings.TrimSpace(name))
		}
	}
	c.Total = len(c.Files)
	c.Files = c.Files[:min(c.Total, openChangeFiles)]
	return c
}
