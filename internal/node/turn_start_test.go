package node

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// aged gives files a time some while ago. Git reads a file again whatever its index says
// if both are of the same second, and a mistake about the rest would not show.
const aged = "find . -path ./.git -prune -o -type f -exec touch -t 202601010000 {} +; "

// passes lets the second go by in which a file was changed.
func passes() { time.Sleep(1100 * time.Millisecond) }

// starts has a turn of a conversation begin and tells the snapshot it took.
func (r *changesRig) starts(sid domain.SessionID) string {
	r.t.Helper()
	if err := r.d.changesBegin(r.t.Context(), sid, r.repo); err != nil {
		r.t.Fatal(err)
	}
	c, err := r.d.journal.changes(r.t.Context(), sid)
	if err != nil {
		r.t.Fatal(err)
	}
	return c.running
}

// readAll is the tree of a checkout on top of a commit, with every file read.
func (r *changesRig) readAll(onto string) string {
	r.t.Helper()
	g, _ := asTheyAre(r.t.Context(), r.repo)
	g.index = filepath.Join(r.t.TempDir(), "index")
	for _, args := range [][]string{{"read-tree", onto}, {"add", "-A", "--", "."}} {
		if _, err := g.run(r.t.Context(), args...); err != nil {
			r.t.Fatal(err)
		}
	}
	tree, err := g.run(r.t.Context(), "write-tree", "--missing-ok")
	if err != nil {
		r.t.Fatal(err)
	}
	return tree
}

// What the turn before has seen saves time, and is never to change what an undo puts
// back. The second turn has to find the very tree it would without.
func TestASnapshotIsTheSameWithWhatTheTurnBeforeSaw(t *testing.T) {
	t.Parallel()
	const crlf = `printf 'a\r\nb\r\n' > dos.txt; printf 'echo\r\n' > run.bat; printf 'a\nb\n' > unix.txt; `
	const commit = "git add -A; git commit -qm more; "
	for name, c := range map[string]struct {
		first, then string
		forgets     bool // and takes the long way
		atOnce      bool
	}{
		"nothing":                       {first: aged + "git add -A"},
		"staged":                        {then: "echo two >> mine.txt; echo n > new.txt; git add -A"},
		"staged, and edited since":      {then: "echo two >> mine.txt; git add -A; echo three >> mine.txt"},
		"unstaged":                      {then: "echo two >> mine.txt"},
		"untracked":                     {then: "mkdir -p d/e; echo n > d/e/new.txt"},
		"untracked before":              {first: "echo n > new.txt; " + aged, then: "echo m >> new.txt"},
		"deleted":                       {then: "rm mine.txt"},
		"deleted, and staged":           {then: "git rm -q mine.txt"},
		"no more tracked":               {then: "git rm -q --cached mine.txt"},
		"mode":                          {then: "chmod +x mine.txt"},
		"mode, not told by the owner's": {first: "git config core.fileMode false", then: "chmod +x mine.txt"},
		"the same size":                 {then: "echo two > mine.txt; echo six > mine.txt"},
		"the same size, an old time":    {first: aged + "git add -A", then: "echo six > mine.txt; " + aged},
		"the same size, at once":        {then: "echo six > mine.txt", atOnce: true},
		"an old time as well, at once":  {first: aged + "git add -A", then: "echo six > mine.txt; " + aged, atOnce: true},
		"assume-unchanged":              {first: aged + "git update-index --assume-unchanged mine.txt", then: "echo two >> mine.txt"},
		"skip-worktree":                 {first: aged + "git update-index --skip-worktree mine.txt", then: "echo two >> mine.txt"},
		"taken as unchanged by setting": {first: "git config core.ignoreStat true; " + aged + "git add -A", then: "echo two >> mine.txt"},
		"unmerged": {
			first: "git checkout -qb other; echo x > mine.txt; git commit -qam x; git checkout -q -; echo y > mine.txt; git commit -qam y; " + aged,
			then:  "git merge -q other || true",
		},
		"committed":             {then: "echo two >> mine.txt; " + commit},
		"on another branch":     {then: "git checkout -qb other; echo two >> mine.txt; " + commit + "git checkout -q -"},
		"no commit":             {first: "rm -rf .git; git init -q; " + aged, then: "echo two >> mine.txt"},
		"no commit, staged":     {first: "rm -rf .git; git init -q; git add -A; " + aged, then: "echo two >> mine.txt"},
		"a directory for it":    {then: "rm mine.txt; mkdir mine.txt; echo x > mine.txt/x; git add -A"},
		"a file for it":         {first: "mkdir d; echo x > d/x; " + commit, then: "rm -r d; echo d > d"},
		"a link":                {first: "ln -s mine.txt l; " + commit, then: "ln -sf new l"},
		"ignored, but tracked":  {first: "echo '*.log' > .gitignore; echo x > a.log; echo y > b.log; git add -f a.log; " + commit, then: "echo z >> a.log; echo z >> b.log"},
		"ignored since":         {first: "echo x > a.log; " + aged, then: "echo '*.log' > .gitignore"},
		"a repository in it":    {first: "git init -q in; git -C in config user.name t; git -C in config user.email t@t; echo x > in/x; git -C in add -A; git -C in commit -qm x", then: "echo y > in/x; git -C in commit -qam y"},
		"what it saw is broken": {then: "echo two >> mine.txt; head -c 200 .git/alex-seen > x; mv x .git/alex-seen"},

		// The owner has staged these as Git makes them, and his index is right about that.
		"autocrlf=true":                {first: "git config core.autocrlf true; " + crlf + aged + commit},
		"autocrlf=true, edited":        {first: "git config core.autocrlf true; " + crlf + aged + commit, then: `printf 'c\r\n' >> dos.txt`},
		"autocrlf=input":               {first: "git config core.autocrlf input; " + crlf + aged + commit},
		"autocrlf from now on":         {first: crlf + aged + commit, then: "git config core.autocrlf true; git add --renormalize .; " + aged + "git add -A"},
		"*.bat eol=crlf":               {first: "echo '*.bat text eol=crlf' > .gitattributes; " + crlf + aged + commit},
		"text=auto":                    {first: "echo '* text=auto' > .gitattributes; " + crlf + aged + commit},
		"text=auto from now on":        {first: crlf + aged + commit, then: "echo '* text=auto' > .gitattributes; git add --renormalize .; " + aged + "git add -A"},
		"text=auto no more":            {first: "echo '* text=auto' > .gitattributes; " + crlf + aged + commit, then: "rm .gitattributes; git add --renormalize .; " + aged + "git add -A"},
		"another encoding":             {first: `echo '*.u text working-tree-encoding=UTF-16LE' > .gitattributes; printf 'a\0\n\0' > a.u; ` + aged + commit},
		"$Id$":                         {first: `echo '*.id ident' > .gitattributes; echo '$Id: 1 $' > a.id; ` + aged + commit},
		"a filter":                     {first: "git config filter.up.clean 'tr a-z A-Z'; echo '*.txt filter=up' > .gitattributes; " + aged + commit, forgets: true},
		"a filter from now on":         {then: "git config filter.up.clean 'tr a-z A-Z'; echo '*.txt filter=up' > .gitattributes; echo two >> mine.txt"},
		"a filter no more":             {first: "git config filter.up.clean 'tr a-z A-Z'; echo '*.txt filter=up' > .gitattributes; " + aged + commit, then: "rm .gitattributes", forgets: true},
		"rules outside, from now on":   {first: crlf + aged + commit, then: "mkdir -p .git/info; echo '* text=auto' > .git/info/attributes"},
		"rules outside, and no longer": {first: "mkdir -p .git/info; echo '* text=auto' > .git/info/attributes; " + crlf + aged + commit, then: "rm .git/info/attributes", forgets: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git := newChangesRig(t)
			sh(t, r.repo, "git config user.name t; git config user.email t@t; git config core.safecrlf false; "+c.first)
			if !c.atOnce {
				passes()
			}
			r.starts("one")
			if _, err := os.Stat(filepath.Join(r.repo, ".git", seen)); (err != nil) != c.forgets && !c.atOnce {
				t.Fatalf("has kept what it saw: %v", err)
			}
			sh(t, r.repo, c.then)
			status, index := git("status", "--porcelain"), git("ls-files", "-s")
			for _, sid := range []domain.SessionID{"two", "one"} { // the second time nothing has changed
				got := r.starts(sid)
				onto := "--empty"
				if parents := strings.Fields(git("log", "-1", "--format=%P", got)); len(parents) > 0 {
					onto = parents[0]
				}
				if tree, want := git("rev-parse", got+"^{tree}"), r.readAll(onto); tree != want {
					t.Errorf("%s has not seen the files as they are:\n%s", sid, git("diff", want, tree))
				}
			}
			if now := git("status", "--porcelain"); now != status || git("ls-files", "-s") != index {
				t.Errorf("changed what the owner has staged: %q, was %q", now, status)
			}
		})
	}
}

// As the owner sees it: line ends come back as they were, in the turn after as well.
func TestUndoKeepsLineEndsInALaterTurn(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	const text = "a\r\nb\r\n"
	put(t, r.repo, "dos.txt", text)
	sh(t, r.repo, identity+"git config core.autocrlf true; git config core.safecrlf false; "+aged+"git add -A; git commit -qm more")
	passes()
	r.turn("echo x > other.txt")
	r.turn(`printf 'c\n' > dos.txt`)
	if files, refused := r.tryUndo(); refused != "" || !slices.Equal(files, []string{"dos.txt"}) {
		t.Fatalf("undid %q, says %q", files, refused)
	}
	if got, err := os.ReadFile(filepath.Join(r.repo, "dos.txt")); err != nil || string(got) != text {
		t.Fatalf("has put back %q, %v", got, err)
	}
}

// Git writes what it reads to where it keeps contents, if it is not there. So a file it
// has read again would be back.
func TestATurnDoesNotReadAgainWhatIsTheSame(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	sh(t, r.repo, aged+"git add -A")
	passes()
	r.starts("one")
	blob := git("rev-parse", "HEAD:mine.txt")
	object := filepath.Join(r.repo, ".git", "objects", blob[:2], blob[2:])
	if err := os.Remove(object); err != nil {
		t.Fatal(err)
	}
	put(t, r.repo, "账单.md", "口径二\n")
	if got := git("rev-parse", r.starts("two")+":mine.txt"); got != blob { // and in another conversation
		t.Fatalf("has %s for a file that is %s", got, blob)
	}
	if _, err := os.Stat(object); err == nil {
		t.Error("has read a file that was still the same")
	}
}

// A file changed twice within a second can have the same size and the same times for Git,
// if a program sets one of them back. What was seen of it in between is not kept.
func TestWhatHasJustChangedIsNotRemembered(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	g := gitDir{root: r.repo, index: filepath.Join(r.repo, ".git", "index")}
	second := time.Unix(1_700_000_000, 0)
	for _, c := range []struct {
		changed, began time.Duration
		kept           bool
	}{
		{900 * time.Millisecond, 950 * time.Millisecond, false},
		{950 * time.Millisecond, 1010 * time.Millisecond, false}, // the times of files are a little behind
		{1300 * time.Millisecond, 1100 * time.Millisecond, false},
		{900 * time.Millisecond, 1100 * time.Millisecond, true},
	} {
		g.remember(t.Context(), second.Add(c.began), second.Add(c.changed))
		if _, err := os.Stat(filepath.Join(r.repo, ".git", seen)); (err == nil) != c.kept {
			t.Errorf("changed at %v, looked at %v: %v", c.changed, c.began, err)
		}
	}
}

// Each time Git is started costs some, before the executor may begin.
func TestHowOftenATurnAsksGitAsItBegins(t *testing.T) {
	r, _ := newChangesRig(t)
	r.starts("one")
	trace := t.TempDir()
	t.Setenv("GIT_TRACE2_EVENT", trace)
	r.starts("one")
	const most = 18
	if calls, err := os.ReadDir(trace); err != nil || len(calls) == 0 || len(calls) > most {
		t.Errorf("starts Git %d times, no more than %d will do: %v", len(calls), most, err)
	}
}

func TestWhereGitKeepsWhatIsTheOwners(t *testing.T) {
	t.Parallel()
	for name, root := range map[string]string{"a plain name": "repo", "a line break in it": "re\npo"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(realTemp(t), root)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			sh(t, dir, identity+"git init -q; echo x > x; git add -A; git commit -qm x; git worktree add -q --detach ../own; touch .git/MERGE_HEAD")
			own := filepath.Join(filepath.Dir(dir), "own")
			for root, want := range map[string]struct {
				git string
				now why
			}{dir: {filepath.Join(dir, ".git"), whyMerge}, own: {filepath.Join(dir, ".git", "worktrees", "own"), ""}} {
				g := gitDir{root: root, index: filepath.Join(t.TempDir(), "another")}.placed(t.Context())
				for _, name := range []string{"index", seen} {
					if at, err := g.place(t.Context(), name); err != nil || at != filepath.Join(want.git, name) {
						t.Errorf("%s of %q is %q, %v", name, root, at, err)
					}
				}
				if got := g.unfinished(t.Context()); got != want.now {
					t.Errorf("%q is in the middle of %q, want %q", root, got, want.now)
				}
			}
		})
	}
}
