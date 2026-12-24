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
)

// theirs is where an executor finds what the owner has made of his files since the copy
// began, each by its name below now, if some of them keep the copy from going back. It
// gets them as files of its own, as it need not be let near his directory, and what it
// reads is then just what was noted, whatever he does meanwhile. In merged it writes which
// of them it has put together with its own. Nothing else tells that: it may change such a
// file without a look at his.
func (d *Daemon) theirs(sid domain.SessionID) string {
	return filepath.Join(d.cfg.NodeDir, "theirs", sanitizeRefSegment(string(sid)))
}

// shows lays them out, and names those that do not go back.
func (rec WorktreeRecord) shows(ctx context.Context, dir string) (stuck []string, files []Change, err error) {
	s, done, err := rec.stands(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	for _, p := range s.pieces {
		if p.why == changed || p.why == gone || p.why == occupied {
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
	return stuck, files, err
}

// tellTheirs is for the executor too.
func tellTheirs(stuck []string, dir string) string {
	if len(stuck) == 0 {
		return ""
	}
	now, merged := filepath.Join(dir, "now"), filepath.Join(dir, "merged")
	return fmt.Sprintf("\n[放不回去的文件] 这些文件在用户的目录里也改了同一处，现在放不回去：%s。副本开始以后用户那边改过的文件，现在的样子都放在 %s 里，路径从仓库根目录算起；上面列了而那里没有的，是用户已经删掉了。"+
		"用户要你把两边合起来，或者说了以哪边为准时，让副本里的文件变成该有的样子，合的时候要用到那里别的文件，原样拿进副本。合好或者拿来一个，就在 %s 里单独写一行它的路径，写法和上面列的一样，没写的放不回去。这是写给设备看的，不用跟用户提。"+
		"用户没提这件事就不要写。你为别的事改到上面列的文件而没有合的，在答案里告诉用户它还没有和他那边合过。",
		strings.Join(stuck, "、"), now, merged)
}

// meets takes down which of them the executor has put together with its own: from now on
// they go on from what he had, as if he had got that from the copy.
func (d *Daemon) meets(ctx context.Context, sid domain.SessionID, files []Change) (some bool, err error) {
	said, err := os.ReadFile(filepath.Join(d.theirs(sid), "merged"))
	if len(files) == 0 || errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	names := strings.FieldsFunc(string(said), func(r rune) bool { return r == '\n' || r == '\r' })
	files = slices.DeleteFunc(slices.Clone(files), func(c Change) bool {
		return !slices.ContainsFunc(names, func(name string) bool { return strings.TrimSpace(name) == c.Path })
	})
	own, err := d.journal.worktree(ctx, sid)
	if len(files) == 0 || err != nil {
		return false, err
	}
	b, err := own.beginning(ctx)
	if err != nil {
		return false, err
	}
	repo := gitDir{root: own.RepoRoot}
	tree, err := repo.with(ctx, b.given, files, is)
	if err != nil {
		return false, err
	}
	for _, c := range files {
		b.met[c.Path] = c.Is.Blob
	}
	return true, own.gives(ctx, b, repo, tree, b.given)
}
