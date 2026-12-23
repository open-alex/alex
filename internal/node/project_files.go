package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// More files than this are not one change that somebody made, and are not named.
const maxNamedFiles = 2000

// observation is what a checkout was like before the turn that is running.
type observation struct {
	protocol.ProjectChange
	from  string // the snapshot of it
	since string // the commit that the files on record are not in
}

// observe looks at the checkout before a turn. cut is the snapshot from before
// an earlier turn of the same conversation that never got to say what it did,
// so this one says it as well.
func observe(ctx context.Context, repo, since, snapshot, cut string) (*observation, error) {
	if cut != "" {
		snapshot = cut
	}
	change, err := beginChange(ctx, repo, snapshot)
	if err != nil {
		return nil, err
	}
	return &observation{*change, snapshot, since}, nil
}

// report says what became of a checkout during a turn, however that ended.
func (o *observation) report(ctx context.Context, sid string) (out protocol.ProjectReport, err error) {
	repo := o.Repository
	if o.After, err = captureTree(ctx, repo, sid); err != nil {
		return out, err
	}
	out.Change = &o.ProjectChange
	g := gitDir{root: repo}
	if out.Files, err = namedFiles(ctx, g, o.After, o.since); err == nil && out.Files != nil {
		err = turnFiles(ctx, g, out.Files, o.from, o.After)
	}
	return out, err
}

// turnFiles names what lay there before a turn and what the turn changed, from
// the snapshot that was taken before it.
func turnFiles(ctx context.Context, g gitDir, f *protocol.ProjectFiles, from, to string) (err error) {
	if f.Found, err = names(ctx, g, from+"^^{tree}", from+"^{tree}"); err == nil {
		f.Made, err = names(ctx, g, from+"^{tree}", to+"^{tree}")
	}
	return err
}

// lookAt is the same when the Hub asks, about the checkout as it is. With a
// session it adds what that one's last turn changed, for a turn whose ending
// never came.
func (d *Daemon) lookAt(ctx context.Context, repo string, session domain.SessionID, since string) (out protocol.ProjectReport, err error) {
	head, err := rev(ctx, repo, "HEAD")
	if err != nil {
		return out, err
	}
	g, done, err := liveDir(ctx, repo, "", head)
	if err != nil {
		return out, err
	}
	defer done()
	now, err := g.now(ctx)
	if err != nil {
		return out, err
	}
	out.Change = &protocol.ProjectChange{Repository: repo, Branch: currentBranch(ctx, repo), Base: head, Before: now, After: now}
	if out.Files, err = namedFiles(ctx, g, now, since); err != nil || out.Files == nil || session == "" {
		return out, err
	}
	c, err := d.journal.changes(ctx, session)
	if err != nil || c.root != repo {
		return out, nil // it changed nothing here
	}
	from, to := c.before, c.after
	if c.running != "" {
		from, to = c.running, now
	}
	if from == "" {
		return out, nil
	}
	if err = turnFiles(ctx, g, out.Files, from, to); err == nil && c.running != "" {
		err = d.changesEnd(ctx, session) // or the next turn would say it once more
	}
	return out, err
}

// statusOf names what is not committed without reading the files.
func statusOf(ctx context.Context, repo string) (*protocol.ProjectFiles, error) {
	head, err := rev(ctx, repo, "HEAD")
	if err != nil {
		return nil, err
	}
	out, err := gitRun(ctx, repo, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	f := &protocol.ProjectFiles{Head: head, Branch: currentBranch(ctx, repo)}
	for line := range strings.SplitSeq(out, "\x00") {
		if len(line) > 3 {
			f.Left = append(f.Left, line[3:])
		}
	}
	return f, nil
}

// namedFiles names what is not committed, from a tree of the files as they are.
// It returns nothing if they are too many. since is the commit the Hub knew of: a
// file that was committed after it and is different again holds something newer.
func namedFiles(ctx context.Context, g gitDir, now, since string) (*protocol.ProjectFiles, error) {
	head, err := rev(ctx, g.root, "HEAD")
	if err != nil {
		return nil, err
	}
	f := &protocol.ProjectFiles{Head: head, Branch: currentBranch(ctx, g.root)}
	if f.Left, err = names(ctx, g, head+"^{tree}", now); err != nil || len(f.Left) > maxNamedFiles {
		return nil, err
	}
	if since != "" && since != head {
		later, err := names(ctx, g, since, head)
		if err != nil { // it does not know that commit any more
			later = f.Left
		}
		f.Taken = overlap(f.Left, later)
	}
	index, err := indexTree(ctx, g)
	if err != nil { // the owner has a merge to resolve. A check says so, and this is no reason to forget a change
		return f, nil
	}
	f.Staged, err = halfStaged(ctx, g, head, index, now)
	return f, err
}

// indexTree is the tree of what the owner has staged. Git notes in the index that
// it wrote that tree, so it gets a copy of his.
func indexTree(ctx context.Context, g gitDir) (string, error) {
	path, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "alex-index-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	g.index = filepath.Join(tmp, "index")
	index, err := os.ReadFile(path)
	if err == nil {
		err = os.WriteFile(g.index, index, 0o600)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) { // nothing was ever staged
		return "", err
	}
	return g.run(ctx, "write-tree")
}

// halfStaged names the files whose place in the index is neither what is
// committed nor what the file is. Nobody but the owner puts them there like that.
func halfStaged(ctx context.Context, g gitDir, head, index, now string) ([]string, error) {
	staged, err := names(ctx, g, head+"^{tree}", index)
	if err != nil || len(staged) == 0 {
		return nil, err
	}
	other, err := names(ctx, g, index, now)
	return slices.DeleteFunc(staged, func(p string) bool { return !slices.Contains(other, p) }), err
}

// names lists the paths that differ between two trees.
func names(ctx context.Context, g gitDir, from, to string) ([]string, error) {
	out, _, err := g.read(ctx, 16<<20, "diff-tree", "--no-ext-diff", "--no-renames", "-r", "--name-only", "-z", from, to)
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), err
}
