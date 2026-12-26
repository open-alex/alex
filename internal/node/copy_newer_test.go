package node

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const newer = "副本换新了"

// what stands in a copy, as its executor finds it.
func (r *changesRig) inCopy(script string) string {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "sh", "-c", script)
	cmd.Dir = r.own()
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("%s: %v: %s", script, err, out)
	}
	return string(out)
}

// A conversation has only asked something so far, and got a copy for it as the directory
// was busy. The owner goes on, and then has it change what it was asked about.
func TestCopyWithNothingOfItsOwnKeepsUp(t *testing.T) {
	t.Parallel()
	r, git, ear := newCopyRig(t)
	put(t, r.repo, ".gitignore", "out/\n")
	r.turn("cat 账单.md; mkdir out; echo x > out/built", auto)
	if told := ear.wants(t, r.own(), "你在一份副本里"); strings.Contains(told, newer) {
		t.Fatalf("a new copy is said to be another: %s", told)
	}
	at, err := os.Stat(r.own())
	if err != nil {
		t.Fatal(err)
	}

	sh(t, r.repo, identity+`printf '口径三\n二\n三\n四\n五\n六\n' > 账单.md; mkdir sub; echo sub > sub/in.txt; git add 账单.md .gitignore sub; git commit -qm three
		echo more > 'more *.txt'; rm mine.txt; echo 'done' > draft.txt; chmod +x draft.txt; ln -s 账单.md link`)
	looks := func(p *protocol.DispatchCommandParams) { p.PermissionMode = domain.PermPlan }
	r.turn("test -e sub/in.txt", resumed, looks) // which is as much a question about how it is now
	ear.wants(t, r.own(), "你在一份副本里", newer)
	sh(t, r.repo, "echo more >> draft.txt")
	r.turn("cat 账单.md 'more *.txt' draft.txt > seen.txt; sed -i.b 's/六/七/' 账单.md; rm 账单.md.b", resumed)
	ear.wants(t, r.own(), "你在一份副本里", newer, "先看文件现在的样子")
	r.wantFiles("added seen.txt +9 -0", "modified 账单.md +1 -1")
	if got := r.inCopy("cat seen.txt out/built; git log -1 --format=%s; readlink link; test -x draft.txt; test ! -e mine.txt"); got != "口径三\n二\n三\n四\n五\n六\nmore\ndone\nmore\nx\nthree\n账单.md\n" {
		t.Fatalf("goes on with something else: %q", got)
	}
	if now, err := os.Stat(r.own()); err != nil || !os.SameFile(at, now) {
		t.Fatalf("who still ran there has no directory any more: %v", err)
	}
	const changed = " M 账单.md\n"
	if in, his := r.inCopy("git -c core.quotepath=off status --porcelain | sed '/seen.txt/d'"), git("-c", "core.quotepath=off", "status", "--porcelain"); strings.TrimSpace(strings.Replace(in, changed, "", 1)) != his {
		t.Fatalf("Git tells of\n%s in the copy, and of\n%s in his directory", in, his)
	}

	sh(t, r.repo, "sed -i.b 's/口径三/口径四/' 账单.md; rm 账单.md.b") // and from now on there is something
	r.turn("cat 账单.md > again.txt; rm -r out", resumed)
	if told := ear.wants(t, r.own(), "你在一份副本里"); strings.Contains(told, newer) {
		t.Fatalf("it has work of its own there: %s", told)
	}
	r.turn("test -e again.txt", resumed, looks)
	if told := ear.wants(t, r.own(), "你在一份副本里"); strings.Contains(told, newer) {
		t.Fatalf("it has work of its own there: %s", told)
	}
	r.wantBack("again.txt", "seen.txt", "账单.md")
	r.wantText("账单.md", "口径四\n二\n三\n四\n五\n七\n")
	r.wantText("again.txt", "口径三\n二\n三\n四\n五\n七\n")
}

// When it does, and when what is in it is worth more than what is new.
func TestWhichCopyKeepsUp(t *testing.T) {
	t.Parallel()
	const goesOn = "echo 口径三 > 账单.md"
	for name, c := range map[string]struct {
		first, his string
		want       string // of the file it was asked about, in the copy
		told       bool
		moves      bool // to his commit, and no file has changed
	}{
		"he has done nothing":                    {first: "true", his: "true", want: "口径一\n"},
		"he has gone on":                         {first: "true", his: goesOn, want: "口径三\n", told: true},
		"it took back what it had tried":         {first: "echo 口径二 > 账单.md; git checkout -q 账单.md", his: goesOn, want: "口径三\n", told: true},
		"he only commits":                        {first: "true", his: "git commit -qm all --allow-empty", want: "口径一\n", moves: true},
		"and goes back a commit":                 {first: "true", his: "git reset -q --hard HEAD~1", want: "口径零\n", told: true},
		"and changes to another branch":          {first: "true", his: "git checkout -q -f -b other HEAD~1; git commit -qam other --allow-empty", want: "口径零\n", told: true},
		"he has done just the same":              {first: "echo 口径三 > 账单.md", his: goesOn + "; echo x > more", want: "口径三\n", told: true},
		"it has changed the file":                {first: "echo 口径二 > 账单.md", his: goesOn, want: "口径二\n"},
		"it has changed another one":             {first: "echo x > new.txt", his: goesOn, want: "口径一\n"},
		"it has committed that he knows not of":  {first: "git commit -qm none --allow-empty", his: goesOn, want: "口径一\n"},
		"it has a branch there":                  {first: "git checkout -q -b its", his: goesOn, want: "口径一\n"},
		"Git does not tell of what is in place":  {first: "mkdir out; echo mine > out/x", his: goesOn + "; mkdir out; echo his > out/x; git add -f out/x", want: "口径一\n"},
		"a file where it has a directory of its": {first: "mkdir out; echo mine > out/x", his: goesOn + "; echo '*' > .gitignore; echo his > out; git add -f out", want: "口径一\n"},
		"a Git was stopped there":                {first: "touch $(git rev-parse --git-dir)/index.lock", his: goesOn, want: "口径一\n"},
		"he is in the middle of a merge":         {first: "true", his: "git checkout -q -b other HEAD~1; git commit -q --allow-empty -m other; git merge -q --no-commit --no-ff -s ours @{-1}", want: "口径零\n", told: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git, ear := newCopyRig(t)
			sh(t, r.repo, identity+"echo 口径零 > 账单.md; echo out/ > .gitignore; git add -A; git commit -qm zero; echo 口径一 > 账单.md; git commit -qam one")
			r.turn(identity+c.first, auto)
			sh(t, r.repo, identity+c.his)
			before, files := git("status", "--porcelain"), look(t, r.repo)
			r.turn("true", resumed)
			if told := ear.wants(t, r.own(), "你在一份副本里"); strings.Contains(told, newer) != c.told {
				t.Fatalf("was told %s", told)
			}
			if got := r.inCopy("cat 账单.md; test ! -f out/x || test $(cat out/x) = mine"); got != c.want {
				t.Fatalf("has %q, want %q", got, c.want)
			}
			if after := git("status", "--porcelain"); after != before {
				t.Fatalf("touched his directory: %s, was %s", after, before)
			}
			if !maps.Equal(files, look(t, r.repo)) {
				t.Fatal("touched his files")
			}
			if (c.told || c.moves) && r.inCopy("git rev-parse HEAD") != git("rev-parse", "HEAD")+"\n" {
				t.Fatal("Git has it at another commit")
			}
		})
	}
}

// Git has the lines without the \r, and the copy is to have them as he has.
func TestCopyThatKeepsUpHasTheEndsOfLines(t *testing.T) {
	t.Parallel()
	r, git, ear := newCopyRig(t)
	git("config", "core.autocrlf", "true")
	put(t, r.repo, "bat", "a\r\nb\r\nc\r\nd\r\n")
	git("add", "-A")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "lines")
	r.turn("true", auto)
	put(t, r.repo, "bat", "A\r\nb\r\nc\r\nd\r\n")
	put(t, r.repo, "unix", "a\nb\n")
	git("add", "bat", "unix")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "more")
	r.turn("printf 'e\\r\\n' >> bat; cat unix > seen", resumed)
	ear.wants(t, r.own(), newer)
	r.wantBack("bat", "seen")
	r.wantText("bat", "A\r\nb\r\nc\r\nd\r\ne\r\n")
	r.wantText("seen", "a\nb\n")
}

// The device is gone in the middle of it. What has come to the copy by then is his, and
// the next turn has the rest.
func TestCopyThatWasCutOffKeepsUp(t *testing.T) {
	t.Parallel()
	r, git, ear := newCopyRig(t)
	r.turn("true", auto)
	sh(t, r.repo, identity+"echo 口径三 > 账单.md; echo two > second; git add -A; git commit -qm three")
	put(t, r.own(), "账单.md", "口径三\n")
	r.turn("cat 账单.md second > seen", resumed)
	ear.wants(t, r.own(), newer)
	r.wantFiles("added seen +2 -0")
	if got := r.inCopy("cat seen; git status --porcelain"); got != "口径三\ntwo\n?? seen\n" {
		t.Fatalf("has %q", got)
	}
	if left := git("for-each-ref", "--format=%(refname)", "refs/alex/copies/"); left != "refs/alex/copies/ses" {
		t.Fatalf("keeps %s", left)
	}
	r.wantBack("seen")
	if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{}); !strings.Contains(refused, "没有自己的副本了") {
		t.Fatalf("refused with %q", refused)
	}
	if _, err := os.Stat(filepath.Join(r.repo, "seen")); err != nil {
		t.Fatal(err)
	}
}

// All of it had come when the device went, and only the first of the two is his to see:
// what he has not committed is not in the copy's Git either.
func TestCopyThatWasCutOffAtTheEnd(t *testing.T) {
	t.Parallel()
	r, _, ear := newCopyRig(t)
	put(t, r.repo, "账单.md", "一\n二\n三\n四\n五\n六\n七\n")
	r.turn("true", auto)
	put(t, r.repo, "账单.md", "一\n二\n三\n四\n五\n六\n七七\n")
	put(t, r.own(), "账单.md", "一\n二\n三\n四\n五\n六\n七七\n")
	r.turn("true", resumed)
	ear.wants(t, r.own(), "你在一份副本里")
	put(t, r.repo, "账单.md", "一\n二\n三\n四\n五\n六\n七七七\n")
	r.turn("sed -i.b s/一/壹/ 账单.md; rm 账单.md.b", resumed)
	ear.wants(t, r.own(), newer)
	r.wantBack("账单.md")
	r.wantText("账单.md", "壹\n二\n三\n四\n五\n六\n七七七\n")
}

// He no longer has Git ignore what the conversation has made. It is its work then, and
// goes back, or he is asked before it goes.
func TestCopyThatKeepsUpWithWhatIsIgnored(t *testing.T) {
	t.Parallel()
	r, _, ear := newCopyRig(t)
	put(t, r.repo, ".gitignore", "out/\n")
	r.turn("mkdir out; echo work > out/report.md", auto)
	put(t, r.repo, ".gitignore", "other/\n")
	r.turn("true", resumed)
	ear.wants(t, r.own(), newer)
	r.wantFiles("added out/report.md +1 -0")
	if _, refused := r.calls(protocol.MethodDropCopy, protocol.TurnUndoRequest{}); !strings.Contains(refused, "out/report.md") {
		t.Fatalf("goes without a word: %q", refused)
	}
	r.wantBack("out/report.md")
	r.wantText("out/report.md", "work\n")
}

// He has got its work, and the copy is still there. He may yet take that back, and then
// it is only in the copy again.
func TestCopyHeHasGotTheWorkOf(t *testing.T) {
	t.Parallel()
	r, git, ear := newCopyRig(t)
	r.turn("echo 口径二 > 账单.md", auto)
	if res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{Keep: true}); refused != "" || res.Cleaned {
		t.Fatalf("%+v %s", res, refused)
	}
	sh(t, r.repo, identity+"echo two > second; git add second; git commit -qm two")
	r.turn("true", resumed)
	if told := ear.wants(t, r.own(), "你在一份副本里"); strings.Contains(told, newer) {
		t.Fatalf("was told %s", told)
	}
	git("checkout", "-q", "账单.md")
	r.wantFiles("modified 账单.md +1 -1")
}

// It was gone while a turn worked there. The next one only looks, and what comes to the
// copy for that is not what the first one did.
func TestWhatComesToACopyIsNotOfTheTurnThatWasCutOff(t *testing.T) {
	t.Parallel()
	r, _, ear := newCopyRig(t)
	r.turn("true", auto)
	if err := r.d.changesBegin(t.Context(), "ses", r.own()); err != nil {
		t.Fatal(err)
	}
	sh(t, r.repo, "echo 口径三 > 账单.md")
	r.turn("cat 账单.md", resumed, func(p *protocol.DispatchCommandParams) { p.PermissionMode = domain.PermPlan })
	ear.wants(t, r.own(), newer)
	r.wantFiles()
	if undone, refused := r.undo(); refused == "" {
		t.Errorf("takes back %+v, and there is %q now", undone, r.inCopy("cat 账单.md"))
	}
}
