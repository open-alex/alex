package node

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// More files than this are not one change that somebody made, and are not named.
const maxNamedFiles = 2000

// observation is what a checkout was like before the turn that is running.
type observation struct {
	protocol.ProjectChange
	from string                // the snapshot of it
	q    protocol.ProjectProbe // what the Hub wants to know besides
}

// observe looks at the checkout before a turn. cut is the snapshot from before
// an earlier turn of the same conversation that never got to say what it did,
// so this one says it as well.
func observe(ctx context.Context, q protocol.ProjectProbe, snapshot, cut string) (*observation, error) {
	if cut != "" {
		snapshot = cut
	}
	change, err := beginChange(ctx, q.Repository, snapshot)
	if err != nil {
		return nil, err
	}
	return &observation{*change, snapshot, q}, nil
}

// report says what became of a checkout during a turn, however that ended.
func (o *observation) report(ctx context.Context, sid string) (out protocol.ProjectReport, err error) {
	repo := o.Repository
	if o.After, err = captureTree(ctx, repo, sid); err != nil {
		return out, err
	}
	out.Change = &o.ProjectChange
	g := gitDir{root: repo}
	if out.Files, err = namedFiles(ctx, g, o.After, o.q); err == nil && out.Files != nil {
		err = turnFiles(ctx, g, out.Files, o.from, o.After)
	}
	return out, err
}

// turnFiles names what lay there before a turn and what the turn changed, from
// the snapshot that was taken before it.
func turnFiles(ctx context.Context, g gitDir, f *protocol.ProjectFiles, from, to string) (err error) {
	if f.FoundAs, err = contents(ctx, g, from+"^^{tree}", from+"^{tree}"); err == nil {
		f.Found = slices.Sorted(maps.Keys(f.FoundAs))
		f.Made, err = names(ctx, g, from+"^{tree}", to+"^{tree}")
	}
	return err
}

// lookAt is the same when the Hub asks, about the checkout as it is. With a
// session it adds what that one's last turn changed, for a turn whose ending
// never came.
func (d *Daemon) lookAt(ctx context.Context, q protocol.ProjectProbe) (out protocol.ProjectReport, err error) {
	repo, session := q.Repository, q.Session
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
	if out.Files, err = namedFiles(ctx, g, now, q); err != nil || out.Files == nil || session == "" {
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

// inGitsWords is what git gives as the reason for a failure, for the owner. He is the
// one who can do something about a file that cannot be read.
func inGitsWords(err error) string {
	text := err.Error()
	if strings.Contains(text, "signal: killed") {
		return say.T("git 在 %d 秒内没有做完", int(changesTime.Seconds()))
	}
	if _, said, ok := strings.Cut(text, "exit status "); ok {
		if _, said, ok = strings.Cut(said, ": "); ok && said != "" {
			text = said
		}
	}
	lines := strings.Split(text, "\n")
	for _, line := range lines { // warnings come before it
		_, isError := strings.CutPrefix(line, "error: ")
		_, isFatal := strings.CutPrefix(line, "fatal: ")
		if isError || isFatal {
			lines[0] = line[len("error: "):]
			break
		}
	}
	return protocol.MaskText(strings.TrimSpace(lines[0]), 300)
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
			f.Left = append(f.Left, strings.TrimSuffix(line[3:], "/")) // a repository of its own
		}
	}
	return f, nil
}

// namedFiles names what is not committed, from a tree of the files as they are.
// It returns nothing if they are too many. q.Since is the commit the Hub knew of: a
// file that was committed after it and is different again holds something newer.
func namedFiles(ctx context.Context, g gitDir, now string, q protocol.ProjectProbe) (*protocol.ProjectFiles, error) {
	head, err := rev(ctx, g.root, "HEAD")
	if err != nil {
		return nil, err
	}
	f := &protocol.ProjectFiles{Head: head, Branch: currentBranch(ctx, g.root)}
	if f.LeftAs, err = contents(ctx, g, head+"^{tree}", now); err != nil || len(f.LeftAs) > maxNamedFiles {
		return nil, err
	}
	f.Left = slices.Sorted(maps.Keys(f.LeftAs))
	if q.Tree != "" {
		if f.KnownAs, err = contents(ctx, g, q.Since+"^{tree}", q.Tree); err != nil || len(f.KnownAs) > maxNamedFiles {
			f.KnownAs = nil // git has thrown it away, say. Then the owner is asked which files they are
		}
	}
	if q.Since != "" && q.Since != head {
		later, err := names(ctx, g, q.Since, head)
		if err != nil { // it does not know that commit any more
			later = f.Left
		} else {
			f.Later = committedBy(ctx, g, q.Since, head, later)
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

// committedBy says for each file that was committed since which job of Alex's did it,
// or nothing if somebody else did, or has written to it after that.
func committedBy(ctx context.Context, g gitDir, since, head string, files []string) map[string]string {
	by := map[string]string{}
	for _, name := range files[:min(maxNamedFiles, len(files))] {
		by[name] = ""
	}
	log, _ := g.run(ctx, "log", "--no-show-signature", "--max-count=50", "--committer=<"+ownAddress+">", "--format=%H %s", since+".."+head)
	for line := range strings.Lines(log) {
		commit, subject, _ := strings.Cut(strings.TrimSpace(line), " ")
		job := jobInside.FindString(subject)
		made, err := names(ctx, g, commit+"^", commit)
		if err != nil || job == "" {
			continue
		}
		if after, err := names(ctx, g, commit, head); err == nil {
			for _, name := range made {
				if by[name] == "" && !slices.Contains(after, name) {
					by[name] = job
				}
			}
		}
	}
	return by
}

// contents says of each file that differs between two trees what is in it in the
// second one.
func contents(ctx context.Context, g gitDir, from, to string) (map[string]string, error) {
	all := map[string]string{}
	list, err := differences(ctx, g, from, to)
	for _, d := range list {
		all[d.path] = d.mode + " " + d.id[:min(16, len(d.id))]
	}
	return all, err
}

// difference is one file that is not the same in two trees.
type difference struct{ path, was, mode, id, kind string }

func differences(ctx context.Context, g gitDir, from, to string) (all []difference, err error) {
	out, _, err := g.read(ctx, 16<<20, "diff-tree", "--no-ext-diff", "--no-renames", "--no-abbrev", "-r", "--raw", "-z", from, to)
	for pair := range slices.Chunk(strings.Split(string(out), "\x00"), 2) {
		if len(pair) < 2 {
			break
		}
		meta := strings.Fields(pair[0]) // :mode mode object object kind
		if len(meta) != 5 {
			return nil, fmt.Errorf("git diff-tree: %q", pair[0])
		}
		all = append(all, difference{pair[1], strings.TrimPrefix(meta[0], ":"), meta[1], meta[3], meta[4]})
	}
	return all, err
}

// names lists the paths that differ between two trees.
func names(ctx context.Context, g gitDir, from, to string) ([]string, error) {
	out, _, err := g.read(ctx, 16<<20, "diff-tree", "--no-ext-diff", "--no-renames", "-r", "--name-only", "-z", from, to)
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), err
}
