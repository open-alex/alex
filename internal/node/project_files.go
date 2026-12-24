package node

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// More files than this are not one change that somebody made, and are not named.
const maxNamedFiles = 2000

// observation is what a checkout was like before the turn that is running.
type observation struct {
	protocol.ProjectChange
	start string // the snapshot of it
	from  string // the same, or that from before an earlier turn which never got to say what it did
	since string // the commit that the files on record are not in
}

// A turn that has not said yet what it changed, by the snapshot from before it.
const untoldSchema = `
CREATE TABLE IF NOT EXISTS turns_untold (
	session_id TEXT PRIMARY KEY,
	root TEXT NOT NULL,
	since TEXT NOT NULL
);`

func (j *Journal) untold(ctx context.Context, sid domain.SessionID, root string) (since string, err error) {
	err = j.db.QueryRowContext(ctx, `SELECT since FROM turns_untold WHERE session_id=? AND root=?`, string(sid), root).Scan(&since)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return since, err
}

func (j *Journal) tellLater(ctx context.Context, sid domain.SessionID, o *observation) error {
	_, err := j.db.ExecContext(ctx, `INSERT OR REPLACE INTO turns_untold(session_id, root, since) VALUES(?, ?, ?)`, string(sid), o.Repository, o.from)
	return err
}

func (j *Journal) told(ctx context.Context, sid domain.SessionID) error {
	_, err := j.db.ExecContext(ctx, `DELETE FROM turns_untold WHERE session_id=?`, string(sid))
	return err
}

// observe looks at the checkout before a turn. An earlier one of the same
// conversation may never have got to say what it did, so this one says it as well.
// What lay there when this one began may be the owner's.
func (d *Daemon) observe(ctx context.Context, repo string, sid domain.SessionID, since string) (*observation, error) {
	cut, err := d.journal.untold(ctx, sid, repo)
	if err != nil {
		return nil, err
	}
	_, start, err := SnapshotTurnRef(ctx, repo, string(sid), 0)
	if err != nil {
		return nil, err
	}
	from := cmp.Or(cut, start)
	change, err := beginChange(ctx, repo, from)
	if err != nil {
		return nil, err
	}
	return &observation{*change, start, from, since}, nil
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
		err = turnFiles(ctx, g, out.Files, o.Base, o.start, o.from, o.After)
	}
	return out, err
}

// turnFiles names what lay there when a turn started, over the commit that the owner
// was at, and what was changed since from, which is when it started or earlier.
func turnFiles(ctx context.Context, g gitDir, f *protocol.ProjectFiles, base, start, from, to string) (err error) {
	if f.FoundAs, err = contents(ctx, g, base+"^{tree}", start+"^{tree}"); err == nil {
		f.Found = slices.Sorted(maps.Keys(f.FoundAs))
		f.Made, err = names(ctx, g, from+"^{tree}", to+"^{tree}")
	}
	return err
}

// lookAt is the same when the Hub asks, about the checkout as it is. With a
// session it adds what that one's last turn changed, for a turn whose ending
// never came and for what the owner has put back out of a copy.
func (d *Daemon) lookAt(ctx context.Context, repo string, session domain.SessionID, since string) (out protocol.ProjectReport, err error) {
	head, err := rev(ctx, repo, "HEAD")
	if err != nil {
		return out, err
	}
	g, done, err := gitDir{root: repo}.live(ctx, "", head)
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
	from, err := d.journal.untold(ctx, session, repo)
	if err != nil {
		return out, err
	}
	base, to := from+"^", now
	if from == "" { // the turn has told, but nobody heard it, or there was none and the owner has put something back
		c, err := d.journal.changes(ctx, session)
		if from, to = c.before, c.after; c.running != "" { // cut off under an older program
			from, to = c.running, now
		}
		if err != nil || c.root != repo || from == "" {
			return out, nil // it changed nothing here
		}
		n, err := d.journal.note(ctx, session, cmp.Or(c.running, c.after))
		if err != nil {
			return out, err
		}
		base = cmp.Or(n.At, from+"^")
	}
	if err = turnFiles(ctx, g, out.Files, base, from, from, to); err == nil {
		err = d.journal.told(ctx, session) // or the next turn would say it once more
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
// It returns nothing if they are too many. since is the commit the Hub knew of: a
// file that was committed after it and is different again holds something newer.
func namedFiles(ctx context.Context, g gitDir, now, since string) (*protocol.ProjectFiles, error) {
	head, err := rev(ctx, g.root, "HEAD")
	if err != nil {
		return nil, err
	}
	f := &protocol.ProjectFiles{Head: head, Branch: currentBranch(ctx, g.root)}
	if f.LeftAs, err = contents(ctx, g, head+"^{tree}", now); err != nil || len(f.LeftAs) > maxNamedFiles {
		return nil, err
	}
	f.Left = slices.Sorted(maps.Keys(f.LeftAs))
	if since != "" && since != head {
		later, err := names(ctx, g, since, head)
		if err != nil { // it does not know that commit any more
			later = f.Left
		} else {
			f.Later = committedBy(ctx, g, since, head, later)
		}
		f.Taken = overlap(f.Left, later)
	}
	index, err := g.indexTree(ctx)
	if err != nil { // the owner has a merge to resolve. A check says so, and this is no reason to forget a change
		return f, nil
	}
	f.Staged, err = halfStaged(ctx, g, head, index, now)
	return f, err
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
	list, err := g.changed(ctx, from, to)
	for _, c := range list {
		all[c.Path] = "none"
		if c.Is.Blob != "" {
			all[c.Path] = c.Is.Mode + " " + c.Is.Blob[:16]
		}
	}
	return all, err
}

// names lists the paths that differ between two trees.
func names(ctx context.Context, g gitDir, from, to string) ([]string, error) {
	out, _, err := g.read(ctx, 16<<20, "diff-tree", "--no-ext-diff", "--no-renames", "-r", "--name-only", "-z", from, to)
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), err
}
