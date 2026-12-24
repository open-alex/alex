package node

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

type ownDir struct {
	t *testing.T
	WorktreeRecord
}

func (o ownDir) repo(script string) { o.t.Helper(); sh(o.t, o.RepoRoot, identity+script) }
func (o ownDir) own(script string)  { o.t.Helper(); sh(o.t, o.WorktreePath, identity+script) }

const identity = "export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@t GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@t GIT_ALLOW_PROTOCOL=file; "

func newOwnDir(t *testing.T, first string) ownDir {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	o := ownDir{t, WorktreeRecord{SessionID: "ses", RepoRoot: filepath.Join(dir, "repo"), WorktreePath: filepath.Join(dir, "own")}}
	sh(t, dir, "git init -q -b main repo; git -C repo config user.name t; git -C repo config user.email t@t")
	o.repo("echo base > main.txt; printf '.env\\nout/\\n' > .gitignore; " + first + "\ngit add -A; git commit -qm base")
	if err := CreateWorktree(t.Context(), o.RepoRoot, o.WorktreePath); err != nil {
		t.Fatal(err)
	}
	return o
}

func said(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

const withSub = `git init -q -b main ../lib; (cd ../lib; echo lib > lib; git add lib; git commit -qm lib); git -c protocol.file.allow=always submodule --quiet add ../lib lib; `

// In the middle of something, or when more would go than he has been told, nothing
// moves, in the repository and in the directory of the conversation.
func TestMergeRefusesWhatWouldBeLost(t *testing.T) {
	t.Parallel()
	const work = "echo done > main.txt; git commit -qam work; "
	for name, c := range map[string]struct{ first, own, repo, says string }{
		"the repository is in the middle of a rebase":  {first: conflicts, own: work, repo: "git rebase theirs >/dev/null 2>&1; true", says: "变基"},
		"the repository is in the middle of a merge":   {first: conflicts, own: work, repo: "git merge theirs >/dev/null 2>&1; git checkout -q HEAD -- . ; true", says: "合并"},
		"the directory is in the middle of a rebase":   {first: conflicts, own: "git rebase theirs >/dev/null 2>&1; true", says: "变基"},
		"what Git ignored, and nobody was asked about": {own: work + "mkdir out; echo report > out/report.html", says: "out/"},
		"a file of the owner's is to go":               {first: "echo x > old.txt", own: work + "git rm -q old.txt", says: "old.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			o.repo(c.repo)
			repo, own := look(t, o.RepoRoot), look(t, o.WorktreePath)
			head, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD")
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err == nil || !strings.Contains(err.Error(), c.says) || len(res.Files) > 0 || res.Cleaned {
				t.Errorf("%+v, says %q, want %q", res, said(err), c.says)
			}
			wantOnly(t, nil, repo, look(t, o.RepoRoot), nil)
			if isDir(o.WorktreePath) {
				wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
			} else {
				t.Error("the directory is gone")
			}
			if now, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD"); now != head {
				t.Error("the repository has moved on")
			}
		})
	}
}

// What does not go is named, with the reason. The rest goes, the owner's files are
// what they were, and the directory of the conversation stays as it is.
func TestMergeLeavesWhatDoesNotGo(t *testing.T) {
	t.Parallel()
	const work = "echo done > main.txt; git commit -qam work; "
	const main = "main.txt"
	for name, c := range map[string]struct{ first, own, repo, left, why, goes string }{
		"an ignored file of the owner's":                  {own: "echo TOKEN=theirs > .env; git add -f .env; git commit -qm env", repo: "echo TOKEN=mine > .env", left: ".env", why: "另外的文件"},
		"an ignored directory of the owner's":             {own: "echo x > out; git add -f out; git commit -qm out", repo: "mkdir out; echo mine > out/report", left: "out", why: "另外的文件或目录"},
		"a file where a directory is to be":               {own: "mkdir cache; echo x > cache/x; git add cache; git commit -qm cache", repo: "echo cache >> .git/info/exclude; echo mine > cache", left: "cache/x", why: "换成了别的"},
		"an ignored file, by one not committed":           {own: "echo '!.env' >> .gitignore; echo TOKEN=theirs > .env", repo: "echo TOKEN=mine > .env", left: ".env", why: "另外的文件", goes: ".gitignore"},
		"commits of a repository inside":                  {first: withSub, own: "git -c protocol.file.allow=always submodule --quiet update --init; cd lib; echo more > lib; git commit -qam more; cd ..; git add lib; git commit -qm lib; " + work, left: "lib", why: "另一个仓库", goes: main},
		"another repository made there":                   {own: "git init -q nested; cd nested; echo x > x; git add x; git commit -qm x; cd ..; " + work, left: "nested/", why: "另一个仓库", goes: main},
		"and it has no commit yet":                        {own: "git init -q nested; echo x > nested/x; " + work, left: "nested/", why: "另一个仓库", goes: main},
		"a directory of his is one by now":                {first: "mkdir d; echo a > d/a; ", own: "(cd d; git init -q; echo x >> a; git add a; git commit -qm x); " + work, left: "d/", why: "另一个仓库", goes: "d/a main.txt"},
		"and what he had there is gone":                   {first: "mkdir d; echo a > d/a; ", own: "cd d; git init -q; git add a; git commit -qm x; mv a .env; git add -A; git commit -qm y; cd ..; " + work, left: "d/", why: "另一个仓库", goes: "d/a main.txt"},
		"a file in the place of a repository inside":      {first: withSub, own: "echo x > lib/x; " + work, left: "lib/x", why: "另一个仓库", goes: main},
		"an edit of the owner's Git takes no notice of":   {own: work + "echo x > new.txt", repo: "git update-index --assume-unchanged main.txt; echo mine > main.txt", left: main, why: "同一处", goes: "new.txt"},
		"one he has Git leave out":                        {own: work + "echo x > new.txt", repo: "git update-index --skip-worktree main.txt; echo mine > main.txt", left: main, why: "同一处", goes: "new.txt"},
		"he has thrown it away":                           {own: work, repo: "git rm -q main.txt", left: main, why: "已经没有这个文件"},
		"he has changed what is to go":                    {own: "git rm -q main.txt; echo x > new.txt", repo: "echo mine > main.txt", left: main, why: "同一处", goes: "new.txt"},
		"the new name is taken":                           {own: "git mv main.txt second.txt; echo x > new.txt", repo: "echo mine > second.txt", left: "second.txt", why: "另外的文件", goes: "new.txt"},
		"a directory for a file, and the directory stays": {first: "mkdir d; echo a > d/a; echo b > d/b", own: "git rm -rq d; echo x > d; echo x > new.txt", repo: "echo mine > d/mine", left: "d", why: "另外的文件或目录", goes: "new.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			o.repo(c.repo)
			repo, own := look(t, o.RepoRoot), look(t, o.WorktreePath)
			head, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD")
			diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
			if err != nil || !slices.Contains(diff.Clash, c.left) || !strings.Contains(diff.Why[c.left], c.why) {
				t.Errorf("announces %q %q, %v", diff.Clash, diff.Why, err)
			}
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
			if err != nil || res.Cleaned || !slices.Equal(res.Left, diff.Clash) || strings.Join(res.Files, " ") != c.goes {
				t.Errorf("%+v, %v", res, err)
			}
			if c.goes != "" {
				now := look(t, o.RepoRoot)
				maps.DeleteFunc(now, func(name, is string) bool {
					return is == "empty directory" && isDir(filepath.Join(o.WorktreePath, name))
				})
				wantOnly(t, own, repo, now, strings.Fields(c.goes))
			} else {
				wantOnly(t, nil, repo, look(t, o.RepoRoot), nil)
			}
			wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
			if now, _ := gitRun(t.Context(), o.RepoRoot, "rev-parse", "HEAD"); now != head {
				t.Error("the repository has moved on")
			}
		})
	}
	// All of it goes, and still something is nowhere else.
	for name, edit := range map[string]string{"an edit": "echo more > lib", "one Git takes no notice of": "git update-index --assume-unchanged lib; echo more > lib"} {
		t.Run(name+" in a repository inside", func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, withSub)
			o.own("git -c protocol.file.allow=always submodule --quiet update --init; cd lib; " + edit + "; cd ..; " + work)
			own := look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err != nil || res.Cleaned || len(res.Left) > 0 || !slices.Equal(res.Files, []string{main}) || !strings.Contains(res.Problem, "lib") {
				t.Errorf("%+v, %v", res, err)
			}
			wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
		})
	}
}

const conflicts = `git add -A; git commit -qm start; git checkout -qb theirs; echo theirs > main.txt; git commit -qam theirs; git checkout -q main; echo ours > main.txt; `

func TestMergeBringsOverAllThereIs(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ own, repo string }{
		"":                             {},
		"whatever a diff is like":      {repo: "git config diff.noprefix true; git config diff.context 0; git config status.showUntrackedFiles no"},
		"after the repository went on": {repo: "echo more > more.txt; git add more.txt; git commit -qm more"},
		"what Git was told to take no notice of, and nobody changed": {own: "git update-index --assume-unchanged .gitignore; git update-index --skip-worktree new.txt; touch new.txt"},
		"what Git was told to take no notice of":                     {own: "git update-index --assume-unchanged .gitignore; git update-index --skip-worktree new.txt; echo '# more' >> .gitignore; echo more > new.txt"},
		"nobody would hold a commit":                                 {repo: "git checkout -q --detach"},
		"with something of the owner's not committed":                {repo: "echo more > more.txt; git config status.showUntrackedFiles no"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, "seq 1 20 > long.txt; printf 'a\\0b' > data.bin")
			o.repo(c.repo)
			o.own(`echo x > new.txt; git add new.txt; git commit -qm new
sed s/^9$/nine/ long.txt > x; mv x long.txt; printf 'a\0c' > data.bin; rm main.txt
ln -s long.txt link; ln -s nowhere dangling; echo key > key; chmod 600 key; echo run > run; chmod +x run; mkdir -p 'a b'; echo 一 > 'a b/说明.md'` + "\n" + c.own)
			want := look(t, o.WorktreePath)
			log, _ := gitRun(t.Context(), o.RepoRoot, "log", "--format=%H")
			diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
			if err != nil || !slices.Equal(diff.Less, []string{"main.txt"}) || diff.AheadCommits != 1 {
				t.Fatalf("announces %q and %d commits, %v", diff.Less, diff.AheadCommits, err)
			}
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
			if err != nil || !res.Cleaned || res.Problem != "" || res.Commits != 1 || !slices.Equal(res.Less, []string{"main.txt"}) {
				t.Fatalf("%+v, %v", res, err)
			}
			if b, err := os.ReadFile(filepath.Join(res.Aside, "main.txt")); string(b) != "base\n" {
				t.Errorf("what he had of it is not kept: %q %v", b, err)
			}
			got := look(t, o.RepoRoot)
			delete(got, "more.txt")
			wantOnly(t, nil, want, got, nil)
			staged, _ := gitRun(t.Context(), o.RepoRoot, "diff", "--cached", "--name-only")
			if now, _ := gitRun(t.Context(), o.RepoRoot, "log", "--format=%H"); now != log || staged != "" {
				t.Errorf("committed for him, or staged %q", staged)
			}
		})
	}
}

// anotherGit has every call of Git go through a script first.
func anotherGit(t *testing.T, first string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+first+"\nexec "+git+" \"$@\"\n"), 0o755); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

// lfs keeps what a file holds in a place of its own, as Git LFS does.
const lfs = `mkdir ../store; at=$(cd ../store; pwd)
cat > ../clean <<END
#!/bin/sh
cat > "$at/new.\$\$"
if [ "\$(head -c 8 "$at/new.\$\$")" = "pointer " ]; then cat "$at/new.\$\$"; exit; fi
h=\$(git hash-object --no-filters "$at/new.\$\$"); mv "$at/new.\$\$" "$at/\$h"; echo pointer \$h
END
printf '#!/bin/sh\nread -r _ h; cat "%s/$h"\n' "$at" > ../smudge; chmod +x ../clean ../smudge
git config filter.lfs.clean "$at/../clean"; git config filter.lfs.smudge "$at/../smudge"; git config filter.lfs.required true
echo '*.bin filter=lfs -text' > .gitattributes; printf 'a\0b' > a.bin; printf 'b\0b' > b.bin; `

// Git LFS gives it all back, and so do rules about line ends, wherever they are.
func TestMergeWithGitLFSAndLineEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ first, own, repo string }{
		"stored elsewhere":                     {first: lfs, own: "printf 'a\\0c' > a.bin; git commit -qam more; printf 'b\\0c' > b.bin; printf 'c\\0c' > 'c c.bin'; ln -s a.bin l.bin"},
		"and the owner has another one by now": {first: lfs, own: "echo more > main.txt", repo: "printf 'a\\0d' > a.bin; git commit -qam mine"},
		"by a rule further down":               {first: lfs + "mkdir in; mv .gitattributes *.bin in; ", own: "printf 'a\\0c' > in/a.bin; printf 'c\\0c' > in/c.bin; echo '# note' >> in/.gitattributes"},
		"new rules about line ends":            {first: "mkdir win; echo '*.bat text eol=crlf' > win/.gitattributes; printf 'a\\r\\n' > win/a.bat; printf 'a\\r\\n' > a.bat; ", own: "echo '*.bat text eol=crlf' > .gitattributes; echo '# note' >> win/.gitattributes; printf 'b\\r\\n' | tee -a a.bat > win/b.bat"},
		"line ends, and no filter":             {first: "echo '* text=auto' > .gitattributes; printf 'a\\r\\nb\\r\\n' > a.txt; ", own: "printf 'a\\r\\nc\\r\\n' > a.txt; printf 'n\\r\\n' > 'n \"n.txt'; sleep 1.2; git add -A 2>/dev/null; git commit -qm more"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, how := range []string{"", "an older version"} {
				o := newOwnDir(t, c.first)
				if how == "" {
					o = o.asGiven()
					wantOnly(t, nil, look(t, o.RepoRoot), look(t, o.WorktreePath), nil) // and no file of a few words in the place of what it stands for
				}
				o.own(c.own)
				o.repo(c.repo)
				want := look(t, o.WorktreePath)
				diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
				if err != nil {
					t.Fatal(err)
				}
				res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
				if err != nil || !res.Cleaned || res.Problem != "" || isDir(o.WorktreePath) {
					t.Fatalf("%+v, %v", res, err)
				}
				if got := look(t, o.RepoRoot); c.repo == "" {
					wantOnly(t, nil, want, got, nil)
				}
			}
		})
	}
}

// All of it goes, or nothing. Some of the files cannot be written, and others had
// been by then.
func TestMergeIsAllOrNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ own, repo string }{
		"committed":                    {own: "git add -A; git commit -qm work"},
		"nothing committed":            {},
		"the owner went on":            {repo: "echo more > more.txt; git add more.txt; git commit -qm more"},
		"in the middle of his changes": {repo: "echo half > half.txt; seq 1 9 > b; echo b > b"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, "mkdir locked; echo a > locked/a; echo b > b")
			o.own("echo x > a-new.txt; echo b2 > b; mkdir deep; echo d > deep/er; echo a2 > locked/a; echo n > locked/new; " + c.own)
			o.repo(c.repo + "\nchmod 555 locked")
			locked := filepath.Join(o.RepoRoot, "locked")
			t.Cleanup(func() { _ = os.Chmod(locked, 0o755) }) // #nosec G302 -- to remove it
			repo, own := look(t, o.RepoRoot), look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err == nil || res.Cleaned || len(res.Files) > 0 || !strings.Contains(err.Error(), "locked/") || !strings.Contains(err.Error(), "没有写入权限") || !strings.Contains(err.Error(), "一个文件都没有动") {
				t.Fatalf("%+v, %v", res, err)
			}
			wantOnly(t, nil, repo, look(t, o.RepoRoot), nil)
			wantOnly(t, nil, own, look(t, o.WorktreePath), nil)
			o.repo("chmod 755 locked")
			if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || !res.Cleaned || len(res.Files) != 5 {
				t.Fatalf("%+v, %v", res, err)
			}
		})
	}
}

// Two names that differ by case only are one file here.
func TestMergeOfANameInAnotherCase(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("names differ by case")
	}
	const first = "echo 合同 > Foo.txt; mkdir Docs; echo a > Docs/a; mkdir Docs/deep; echo d > Docs/deep/er; echo same > Same.txt; "
	const names = "git mv Foo.txt Foo2.txt; git mv Foo2.txt foo.txt; git mv Docs Docs2; git mv Docs2 docs; "
	for name, c := range map[string]struct{ repo, own string }{
		"committed":               {own: names + "git commit -qm names; "},
		"staged":                  {own: names},
		"Git knows nothing of it": {own: "mv Foo.txt foo.txt; mv Docs docs; "},
		"Git was told otherwise":  {repo: "git config core.ignoreCase false", own: names + "git commit -qm names; "},
		"and nothing of it":       {repo: "git config core.ignoreCase false", own: "mv Foo.txt foo.txt; mv Docs docs; "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, first)
			o.repo(c.repo)
			o.own(c.own + "mv Same.txt same.txt; echo x > new.txt; echo n > docs/new; echo 第二条 >> foo.txt")
			want := look(t, o.WorktreePath)
			res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
			if err != nil || !res.Cleaned || len(res.Less) > 0 {
				t.Fatalf("%+v, %v", res, err)
			}
			wantOnly(t, nil, want, look(t, o.RepoRoot), nil)
		})
	}
	// Something else of his is in the directory, or he has given the file another name, or edited it.
	o := newOwnDir(t, first+"echo '*.log' >> .gitignore; echo one > Edited.txt")
	o.own("mv Docs docs; mv Foo.txt foo.txt; mv Same.txt same.txt; mv Edited.txt edited.txt; echo a2 > docs/a")
	o.repo("echo mine > Docs/his.log; mv Same.txt x; mv x same.txt; echo two >> Edited.txt")
	repo := look(t, o.RepoRoot)
	res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, "")
	if err != nil || res.Cleaned || !slices.Equal(res.Left, []string{"docs/a", "docs/deep/er"}) || !slices.Equal(res.Files, []string{"edited.txt", "foo.txt"}) || !strings.Contains(res.Why["docs/a"], "大小写") {
		t.Fatalf("%+v, %v", res, err)
	}
	for from, to := range map[string]string{"Foo.txt": "foo.txt", "Edited.txt": "edited.txt"} {
		repo[to] = repo[from]
		delete(repo, from)
	}
	wantOnly(t, nil, repo, look(t, o.RepoRoot), nil)
}

// What the owner has agreed to is what he has seen, not whatever has the same name.
func TestIgnoredFilesThatAreNotTheOnesHeSaw(t *testing.T) {
	t.Parallel()
	for name, since := range map[string]string{
		"one more in a directory":  "echo late > out/late.html",
		"one more, further down":   "echo late > out/deep/late.html",
		"another secret":           "echo K=2 > .env",
		"the same length, just so": "echo K=2 > .env2; touch -r .env .env2; sleep 1; echo K=2 > .env; rm .env2",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, merge := range []bool{true, false} {
				o := newOwnDir(t, "echo .env2 >> .gitignore")
				o.own("mkdir -p out/deep; echo report > out/deep/report.html; echo K=1 > .env")
				diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
				if err != nil {
					t.Fatal(err)
				}
				o.own(since)
				if merge {
					_, err = MergeWorktree(t.Context(), o.WorktreeRecord, false, diff.Key)
				} else {
					err = CleanWorktree(t.Context(), o.WorktreeRecord, false, diff.IgnoredKey)
				}
				if err == nil || !strings.Contains(err.Error(), "重新看过") || !isDir(o.WorktreePath) {
					t.Errorf("merge %v: %v", merge, err)
				}
			}
		})
	}
}

// What Git ignores goes with the directory only once the owner has seen the list.
func TestIgnoredFilesGoOnlyWhenAgreed(t *testing.T) {
	t.Parallel()
	for _, merge := range []bool{true, false} {
		o := newOwnDir(t, "")
		o.own("mkdir out; echo report > out/report.html; echo K=1 > .env")
		drop := func(agreed string) error {
			if merge {
				_, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, agreed)
				return err
			}
			return CleanWorktree(t.Context(), o.WorktreeRecord, false, agreed)
		}
		if err := drop(""); err == nil || !strings.Contains(err.Error(), "out/") || !strings.Contains(err.Error(), ".env") {
			t.Fatalf("merge %v: %v", merge, err)
		}
		see := func() (diff WorktreeDiff, key string) {
			t.Helper()
			diff, err := DiffWorktree(t.Context(), o.WorktreeRecord)
			if err != nil {
				t.Fatal(err)
			}
			if merge {
				return diff, diff.Key
			}
			return diff, diff.IgnoredKey
		}
		diff, key := see()
		if !slices.Equal(diff.Ignored, []string{".env", "out/"}) || key == "" {
			t.Fatalf("lists %q %q", diff.Ignored, key)
		}
		o.own("mkdir out2; echo /out2 >> $(git rev-parse --git-path info/exclude); echo x > out2/x")
		if err := drop(key); err == nil || !strings.Contains(err.Error(), "out2") || !isDir(o.WorktreePath) {
			t.Fatalf("merge %v: %v", merge, err)
		}
		if merge { // or keep the directory
			if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, true, ""); err != nil || res.Cleaned || !isDir(o.WorktreePath) {
				t.Fatalf("%+v %v", res, err)
			}
		}
		_, key = see()
		if err := drop(key); err != nil || isDir(o.WorktreePath) {
			t.Fatalf("merge %v: %v", merge, err)
		}
	}
}

func TestCleanRefusesWhatWouldBeLost(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ first, own, says string }{
		"a new file the owner has Git not show": {own: "git config status.showUntrackedFiles no; echo x > new.txt", says: "new.txt"},
		"an edit Git takes no notice of":        {own: "git update-index --assume-unchanged main.txt; echo mine and more > main.txt", says: "main.txt"},
		"an edit Git leaves out":                {own: "git update-index --skip-worktree main.txt; echo mine and more > main.txt", says: "main.txt"},
		"a rebase half done":                    {first: conflicts, own: "git rebase theirs >/dev/null 2>&1; git checkout -q HEAD -- .; true", says: "变基"},
		"commits of a repository inside":        {first: withSub, own: "git -c protocol.file.allow=always submodule --quiet update --init; cd lib; git switch -qc mine; echo more > lib; git commit -qam more; git checkout -q --detach HEAD^", says: "lib"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOwnDir(t, c.first)
			o.own(c.own)
			if err := CleanWorktree(t.Context(), o.WorktreeRecord, false, ""); err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "过滤器") || !isDir(o.WorktreePath) {
				t.Fatalf("says %q, want %q", said(err), c.says)
			}
			if err := CleanWorktree(t.Context(), o.WorktreeRecord, true, AnyIgnored); err != nil {
				t.Fatal(err)
			}
		})
	}
	// Commits that are elsewhere too keep nothing back, nor do files that are not checked out.
	o := newOwnDir(t, withSub+"mkdir -p big; echo a > big/a; ")
	o.own("git -c protocol.file.allow=always submodule --quiet update --init; git update-index --skip-worktree big/a; rm -r big; git update-index --assume-unchanged main.txt; touch main.txt")
	if err := CleanWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(o.WorktreePath); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// A program about to start has, for a moment, all that is open here open too.
// What was locked must not stay so because of that.
func TestWhatIsLetGoCanBeTakenAtOnce(t *testing.T) {
	t.Parallel()
	repo, _ := repository(t)
	g := gitDir{root: repo}
	release, err := g.hold(t.Context(), syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Stat(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for fd := range 1024 {
		var st syscall.Stat_t
		if syscall.Fstat(fd, &st) != nil || st.Ino != dir.Sys().(*syscall.Stat_t).Ino || st.Dev != dir.Sys().(*syscall.Stat_t).Dev {
			continue
		}
		if flags, _, _ := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0); flags&syscall.FD_CLOEXEC == 0 {
			t.Error("programs keep it open once they have started")
		}
		again, err := syscall.Dup(fd)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = syscall.Close(again) }()
		found = true
		break
	}
	if !found {
		t.Fatal("nothing is locked")
	}
	release()
	if release, err = g.hold(t.Context(), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	release()
}
