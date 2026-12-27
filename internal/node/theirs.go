package node

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// theirs is where an executor finds what the owner has made of his files since the copy
// began, each by its name below now, if some of them keep the copy from going back. It
// gets them as files of its own, as it need not be let near his directory, and what it
// reads is then just what was noted, whatever he does meanwhile. In merged it writes which
// of them it has put together with its own. Nothing else tells that: it may change such a
// file without a look at his. Those it has taken as they are, the device finds by itself.
func (d *Daemon) theirs(sid domain.SessionID) string {
	return filepath.Join(d.cfg.NodeDir, "theirs", sanitizeRefSegment(string(sid)))
}

// goesOnInCopy looks at the copy a turn is about to go on in. If there is nothing of the
// conversation in it, it becomes as the owner's directory is now. It only fails if that
// was begun.
func (d *Daemon) goesOnInCopy(ctx context.Context, sid domain.SessionID, own WorktreeRecord, dir string) (tell string, theirs []Change, err error) {
	s, done, err := own.stands(ctx)
	if err != nil {
		Log.Printf("%q cannot show %s what does not go back: %v", d.cfg.NodeName, sid, err)
		return "", nil, nil
	}
	defer done()
	if is, tell, err := d.keepsUp(ctx, sid, own, s); is || err != nil {
		return tell, nil, err
	}
	stuck, theirs, err := own.shows(ctx, s, dir)
	if err != nil {
		Log.Printf("%q cannot show %s what does not go back: %v", d.cfg.NodeName, sid, err)
	}
	return tellTheirs(stuck, dir), theirs, nil
}

// keepsUp has the copy become so, if it does. It is said if other files are there now.
func (d *Daemon) keepsUp(ctx context.Context, sid domain.SessionID, own WorktreeRecord, s *standing) (is bool, tell string, err error) {
	to, err := own.newer(ctx, s)
	if err != nil {
		Log.Printf("%q leaves the copy of %s as it is: %v", d.cfg.NodeName, sid, err)
	}
	if err != nil || to == nil {
		return false, "", nil
	}
	if err := own.catchUp(ctx, s, to); err != nil {
		return false, "", say.Errorf("副本没能换成 %s 现在的样子，这一轮没有开始，原因是「%s」", own.RepoRoot, inGitsWords(err))
	}
	if to.files {
		tell = tellNewer
	}
	return true, tell, nil
}

// looksInCopy does so for a turn that changes nothing. While somebody puts the copy back
// or takes something in it back, it looks at what is there.
func (d *Daemon) looksInCopy(ctx context.Context, sid domain.SessionID, own WorktreeRecord) (tell string, err error) {
	place, release, err := enter(ctx, own.WorktreePath)
	if err != nil || place == "" {
		return "", nil
	}
	defer release()
	if err := d.changesEnd(ctx, sid, true); err != nil { // of the turn before, which is not to answer for what comes now
		Log.Printf("%q lost sight of what the last turn of %s changed: %v", d.cfg.NodeName, sid, err)
	}
	s, done, err := own.stands(ctx)
	if err != nil {
		Log.Printf("%q leaves the copy of %s as it is: %v", d.cfg.NodeName, sid, err)
		return "", nil
	}
	defer done()
	_, tell, err = d.keepsUp(ctx, sid, own, s)
	return tell, err
}

// shows lays them out, and names those that do not go back. files are the ones the copy
// has otherwise so far.
func (rec WorktreeRecord) shows(ctx context.Context, s *standing, dir string) (stuck []string, files []Change, err error) {
	for _, p := range s.pieces {
		if p.stuck() {
			stuck = append(stuck, p.Path)
		}
	}
	if len(stuck) == 0 {
		return nil, nil, nil
	}
	g, tree, over, err := lookAt(ctx, rec.RepoRoot).whole(ctx, rec.RepoRoot)
	if err != nil {
		return nil, nil, err
	}
	defer over()
	if files, err = g.changed(ctx, s.start, tree); err != nil {
		return nil, nil, err
	}
	since, err := g.changed(ctx, s.given, tree)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range since { // he has it as it was in the beginning, and the copy still has his part of it
		if _, met := s.met[c.Path]; met && !slices.ContainsFunc(files, func(f Change) bool { return f.Path == c.Path }) {
			files = append(files, c)
		}
	}
	var names strings.Builder
	files = slices.DeleteFunc(files, func(c Change) bool { return c.Is.Blob != "" && defaultModes[c.Is.Mode] == 0 })
	for _, c := range files {
		if c.Is.Blob != "" {
			names.WriteString(c.Path + "\x00")
		}
	}
	stuck = slices.DeleteFunc(stuck, func(name string) bool { // not one Git is told to ignore: it may be a key
		return !slices.ContainsFunc(files, func(c Change) bool { return c.Path == name })
	})
	_, err = g.ask(ctx, names.String(), "checkout-index", "-z", "--stdin", "--prefix="+filepath.Join(dir, "now")+"/")
	files = slices.DeleteFunc(files, s.same)
	// He may take his side back before the device records the result, including
	// when a slow Git command leaves it to the next look at the copy.
	for i := range files {
		files[i].Conflict = slices.Contains(stuck, files[i].Path)
	}
	return stuck, files, err
}

// tellTheirs is for the executor too.
func tellTheirs(stuck []string, dir string) string {
	if len(stuck) == 0 {
		return ""
	}
	now, merged := filepath.Join(dir, "now"), filepath.Join(dir, "merged")
	return fmt.Sprintf("\n[放不回去的文件] 这些文件在用户的目录里也改了同一处，现在放不回去：%s。副本开始以后用户那边改过的文件，现在的样子都放在 %s 里，路径从仓库根目录算起；上面列了而那里没有的，是用户已经删掉了。"+
		"用户要你把两边合起来，或者说了以哪边为准时，让副本里的文件变成该有的样子，合的时候要用到那里别的文件，原样拿进副本。上面列的文件，合好或者拿来一个，就在 %s 里单独写一行它的路径，写法和上面列的一样；列了而没写的放不回去，没列的不用写，设备自己会合。这是写给设备看的，不用跟用户提。"+
		"用户没提这件事就不要写。你为别的事改到上面列的文件而没有合的，在答案里告诉用户它还没有和他那边合过。",
		strings.Join(stuck, "、"), now, merged)
}

// same tells whether the conversation has made just this of a file.
func (s *standing) same(c Change) bool {
	return slices.ContainsFunc(s.pieces, func(p *piece) bool { return p.Path == c.Path && p.Is == c.Is })
}

// meets takes down which of them the executor has put together with its own, and which it
// has taken as they were: from now on they go on from what he had, as if he had got that
// from the copy. The first is for those only that do not go otherwise. In all others there
// may be something of his that the executor has not looked at, and the device sees to them.
func (d *Daemon) meets(ctx context.Context, sid domain.SessionID, files []Change) (some bool, err error) {
	said, err := os.ReadFile(filepath.Join(d.theirs(sid), "merged"))
	if len(files) == 0 {
		return false, nil
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	own, err := d.journal.worktree(ctx, sid)
	if err != nil {
		return false, err
	}
	s, done, err := own.stands(ctx)
	if err != nil {
		return false, err
	}
	done()
	wrote, stuck := map[string]bool{}, map[string]bool{}
	for name := range strings.FieldsFuncSeq(string(said), func(r rune) bool { return r == '\n' || r == '\r' }) {
		name = strings.TrimSpace(name)
		for _, root := range []string{own.WorktreePath, own.RepoRoot, filepath.Join(d.theirs(sid), "now")} {
			if at := inside(root, name); filepath.IsAbs(name) && at != "" {
				name = at
			}
		}
		wrote[filepath.Clean(name)] = true
	}
	for _, p := range s.pieces {
		stuck[p.Path] = p.stuck()
	}
	files = slices.DeleteFunc(slices.Clone(files), func(c Change) bool {
		if s.same(c) {
			return s.has[c.Path] == c.Is // he has got it from here
		}
		return !wrote[c.Path] || !c.Conflict && !stuck[c.Path]
	})
	if len(files) == 0 {
		return false, nil
	}
	b, repo := s.beginning, gitDir{root: own.RepoRoot}
	tree, err := repo.with(ctx, b.given, files, is)
	if err != nil {
		return false, err
	}
	for _, c := range files {
		b.met[c.Path] = c.Is.Blob
	}
	return true, own.gives(ctx, b, repo, tree, b.given)
}
