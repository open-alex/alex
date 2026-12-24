package node

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/open-alex/alex/internal/domain"
)

// wholeRef keeps what a conversation has changed in a checkout, over all its turns.
const wholeRef = "refs/alex/whole/"

// Two commits that hold nothing but the files the turns of a conversation have
// changed: as each was before the first of them, and as the last one left it.
// What others change in between in other files does not get in.
const wholeSchema = `
CREATE TABLE IF NOT EXISTS whole_changes (
	session_id TEXT PRIMARY KEY,
	root TEXT NOT NULL,
	before_commit TEXT NOT NULL,
	after_commit TEXT NOT NULL,
	shared INTEGER NOT NULL DEFAULT 0
);`

type wholeChanges struct {
	root, before, after string
	shared              bool // with another conversation, in one of the turns
}

func (j *Journal) whole(ctx context.Context, sid domain.SessionID) (w wholeChanges, err error) {
	err = j.db.QueryRowContext(ctx, `SELECT root, before_commit, after_commit, shared FROM whole_changes WHERE session_id=?`, string(sid)).
		Scan(&w.root, &w.before, &w.after, &w.shared)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return w, err
}

// widened adds what a turn did to what those before it did.
func (g gitDir) widened(ctx context.Context, w wholeChanges, from, to string) (before, after string, err error) {
	changes, err := g.changed(ctx, from, to)
	if err != nil {
		return "", "", err
	}
	known := map[string]bool{}
	for _, side := range []string{w.before, w.after} {
		if side == "" {
			continue
		}
		names, err := g.list(ctx, "ls-tree", "-r", "-z", "--name-only", side)
		if err != nil {
			return "", "", err
		}
		for _, name := range names {
			known[name] = true
		}
	}
	first := slices.DeleteFunc(slices.Clone(changes), func(c Change) bool { return known[c.Path] })
	if before, err = g.with(ctx, w.before, first, was); err == nil {
		after, err = g.with(ctx, w.after, changes, is)
	}
	return before, after, err
}

// widen keeps what a turn did as part of the whole.
func (d *Daemon) widen(ctx context.Context, sid domain.SessionID, g gitDir, last, c turnChanges, shared bool) error {
	w, err := d.journal.whole(ctx, sid)
	if err != nil {
		return err
	}
	if w.root != c.root {
		w = wholeChanges{root: c.root}
		if last.before != "" && last.after != c.after { // an older version has kept that one only
			if w.before, w.after, err = g.widened(ctx, w, last.before, last.after); err != nil {
				return err
			}
		}
	}
	w.shared = w.shared || shared
	if w.before, w.after, err = g.widened(ctx, w, c.before, c.after); err != nil {
		return err
	}
	return d.keepWhole(ctx, sid, g, w)
}

func (d *Daemon) keepWhole(ctx context.Context, sid domain.SessionID, g gitDir, w wholeChanges) (err error) {
	if w.before, err = g.commit(ctx, w.before+"^{tree}", "alex whole session="+string(sid)); err != nil {
		return err
	}
	if w.after, err = g.commit(ctx, w.after+"^{tree}", "alex whole session="+string(sid), w.before); err != nil {
		return err
	}
	if _, err = g.run(ctx, "update-ref", wholeRef+sanitizeRefSegment(string(sid)), w.after); err != nil {
		return err
	}
	_, err = d.journal.db.ExecContext(ctx, `INSERT OR REPLACE INTO whole_changes(session_id, root, before_commit, after_commit, shared) VALUES(?, ?, ?, ?, ?)`,
		string(sid), w.root, w.before, w.after, w.shared)
	return err
}

// tookBack takes what was undone out of the whole.
func (d *Daemon) tookBack(ctx context.Context, sid domain.SessionID, g gitDir, files []undoFile) error {
	w, err := d.journal.whole(ctx, sid)
	if err != nil || w.root != g.root {
		return err
	}
	changes := make([]Change, len(files))
	for i, f := range files {
		changes[i] = f.Change
	}
	if w.after, err = g.with(ctx, w.after, changes, was); err != nil {
		return err
	}
	return d.keepWhole(ctx, sid, g, w)
}

// showWhole lists what all the turns came to. A version before this one has not
// kept that, and then there is only the last turn to show.
func (d *Daemon) showWhole(ctx context.Context, sid domain.SessionID, c turnChanges, out *WorktreeDiff) (done bool, err error) {
	w, err := d.journal.whole(ctx, sid)
	if err != nil {
		return false, err
	}
	if w.root != c.root {
		if c.before != "" {
			out.Whole = false
			return false, nil
		}
		w = wholeChanges{root: c.root}
	}
	g := gitDir{root: c.root}
	if c.running != "" {
		n, err := d.journal.note(ctx, sid, c.running)
		if err != nil {
			return false, err
		}
		live, done, err := n.dir(c.root).live(ctx, d.turnIndex(sid), c.running)
		if err != nil {
			return false, err
		}
		defer done()
		tree, err := live.now(ctx)
		if err != nil {
			return false, err
		}
		if w.before, w.after, err = live.widened(ctx, w, c.running, tree); err != nil {
			return false, err
		}
		g = live
	}
	if out.Shared = w.shared; w.before != "" {
		out.Files, out.Diff, out.Clipped, err = g.between(ctx, w.before, w.after)
	}
	return true, err
}
