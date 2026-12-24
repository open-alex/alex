package node

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// heard keeps what an executor was started with.
type heard struct {
	protocol.HarnessAdapter
	mu   sync.Mutex
	last protocol.AdapterStartRequest
}

func (h *heard) StartOrResume(ctx context.Context, req protocol.AdapterStartRequest) error {
	h.mu.Lock()
	h.last = req
	h.mu.Unlock()
	return h.HarnessAdapter.StartOrResume(ctx, req)
}

func (h *heard) wants(t *testing.T, cwd string, says ...string) string {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last.CWD != cwd {
		t.Fatalf("works in %s, want %s", h.last.CWD, cwd)
	}
	for _, s := range says {
		if !strings.Contains(h.last.LedgerBlock, s) {
			t.Fatalf("was not told %q: %s", s, h.last.LedgerBlock)
		}
	}
	return h.last.LedgerBlock
}

// newCopyRig has an owner in the middle of something: nothing of it is committed.
func newCopyRig(t *testing.T) (r *changesRig, git func(args ...string) string, ear *heard) {
	t.Helper()
	ear = &heard{}
	r, git = newChangesRig(t, func(d *Daemon) {
		ear.HarnessAdapter = d.cfg.Adapters[domain.HarnessCC]
		d.cfg.Adapters[domain.HarnessCC] = ear
	})
	put(t, r.repo, "mine.txt", "one\n2\n3\n4\n5\n6\n7\nlast\n")
	put(t, r.repo, "draft.txt", "half done\n")
	return r, git, ear
}

func (r *changesRig) own() string { return filepath.Join(r.d.cfg.NodeDir, "worktrees", "ses") }

func (r *changesRig) calls(method string, q protocol.TurnUndoRequest) (res WorktreeMergeResult, refused string) {
	r.t.Helper()
	q.SessionID = "ses"
	msg := r.reply(r.send(method, q))
	if msg.Error != nil {
		if !msg.Error.Ours {
			r.t.Fatalf("not written for the owner: %v", msg.Error)
		}
		return res, msg.Error.Message
	}
	if err := json.Unmarshal(msg.Result, &res); err != nil {
		r.t.Fatal(err)
	}
	return res, ""
}

func (r *changesRig) wantBack(files ...string) WorktreeMergeResult {
	r.t.Helper()
	res, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{})
	if slices.Sort(res.Files); refused != "" || res.Problem != "" || !slices.Equal(res.Files, files) {
		r.t.Fatalf("put back %q %s%s, want %q", res.Files, refused, res.Problem, files)
	}
	return res
}

func resumed(p *protocol.DispatchCommandParams) { p.ResumeRef = "s1" }

func TestCopyBeginsAsTheOwnersDirectoryIs(t *testing.T) {
	t.Parallel()
	r, git, ear := newCopyRig(t)
	sh(t, r.repo, "rm 账单.md; mkdir sub; echo x > sub/in.txt")
	before := git("status", "--porcelain")

	r.turn("cat ../mine.txt ../draft.txt > seen.txt; test ! -e ../账单.md; echo $? >> seen.txt", auto, func(p *protocol.DispatchCommandParams) { p.CWD = filepath.Join(r.repo, "sub") })
	ear.wants(t, filepath.Join(r.own(), "sub"), "你在一份副本里", filepath.Join(r.repo, "sub"), "不要说已经改好了用户的目录")
	diff := r.wantFiles("added sub/seen.txt +10 -0")
	if !diff.Isolated || diff.RepoRoot != r.repo || strings.Contains(diff.Diff, "draft.txt") {
		t.Fatalf("shows what is the owner's: %+v", diff)
	}
	if got, err := os.ReadFile(filepath.Join(r.own(), "sub", "seen.txt")); err != nil || string(got) != "one\n2\n3\n4\n5\n6\n7\nlast\nhalf done\n0\n" {
		t.Fatalf("began with something else: %q %v", got, err)
	}
	if after := git("status", "--porcelain"); after != before {
		t.Fatalf("changed the owner's directory: %s", after)
	}
}

func TestCopyGoesBackFileByFile(t *testing.T) {
	t.Parallel()
	r, git, ear := newCopyRig(t)
	put(t, r.d.cfg.NodeDir, "project-roots.json", `["`+t.TempDir()+`"]`) // where the owner may browse is another matter
	r.turn("echo 口径二 > 账单.md; echo x > new.txt; chmod 700 new.txt; mkdir deep; echo y > deep/er.txt", auto)
	r.wantFiles("added deep/er.txt +1 -0", "added new.txt +1 -0", "modified 账单.md +1 -1")
	put(t, r.repo, "draft.txt", "went on\n")
	if res := r.wantBack("deep/er.txt", "new.txt", "账单.md"); !res.Cleaned || len(res.Left)+len(res.Both) > 0 {
		t.Fatalf("not all of it: %+v", res)
	}
	r.wantText("账单.md", "口径二\n")
	r.wantText("draft.txt", "went on\n")
	r.wantText("mine.txt", "one\n2\n3\n4\n5\n6\n7\nlast\n")
	if info, err := os.Stat(filepath.Join(r.repo, "new.txt")); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("other permissions: %v %v", info, err)
	}
	if staged, copies := git("diff", "--cached", "--name-only"), git("worktree", "list"); staged != "" || isDir(r.own()) || strings.Contains(copies, "\n") {
		t.Fatalf("staged %q, copies %q", staged, copies)
	}
	if refs := git("for-each-ref", "refs/alex/copies", "refs/alex/kept"); refs != "" {
		t.Fatalf("left behind: %s", refs)
	}
	if err := os.Remove(filepath.Join(r.d.cfg.NodeDir, "project-roots.json")); err != nil {
		t.Fatal(err)
	}

	// It is the work of the conversation still, and can be undone where it is now.
	diff := r.wantFiles("added deep/er.txt +1 -0", "added new.txt +1 -0", "modified 账单.md +1 -1")
	if diff.Isolated || diff.WorktreePath != r.repo {
		t.Fatalf("shows %+v", diff)
	}
	r.turn("echo z > later.txt", resumed)
	ear.wants(t, r.repo, "已经放回用户的目录")
	r.wantUndone("later.txt")
	r.turn("true", resumed)
	if told := ear.wants(t, r.repo, "撤销了这条对话最近一次的改动"); strings.Contains(told, "副本") {
		t.Fatalf("told again: %s", told)
	}
	r.turn("true", resumed)
	if told := ear.wants(t, r.repo); told != "" {
		t.Fatalf("told again: %s", told)
	}
}

func TestWhatCameBackCanBeUndone(t *testing.T) {
	t.Parallel()
	r, git, _ := newCopyRig(t)
	before := git("status", "--porcelain")
	r.turn("echo 口径二 > 账单.md; echo x > new.txt", auto)
	r.wantBack("new.txt", "账单.md")
	r.wantUndone("new.txt", "账单.md")
	if after := git("status", "--porcelain"); after != before {
		t.Fatalf("left behind: %s", after)
	}
}

// Both have worked on the same files. Only what does not go together stays out.
func TestCopyDoesNotOverwriteTheOwner(t *testing.T) {
	t.Parallel()
	r, _, _ := newCopyRig(t)
	put(t, r.repo, ".gitignore", "secret\n")
	r.turn("echo 口径二 > 账单.md; sed -i.bak s/one/eins/ mine.txt; rm mine.txt.bak; echo x > new.txt; echo mine > taken; mkdir -p dir; echo x > dir/file; printf '' > .gitignore; echo theirs > secret", auto)
	put(t, r.repo, "账单.md", "口径三\n")
	put(t, r.repo, "mine.txt", "one\n2\n3\n4\n5\n6\n7\nLAST\n")
	put(t, r.repo, "taken", "not the same\n")
	put(t, r.repo, "dir", "a file\n")
	put(t, r.repo, "secret", "key\n")

	diff, _ := r.ask()
	clash := []string{"dir/file", "secret", "taken", "账单.md"}
	if slices.Sort(diff.Clash); !slices.Equal(diff.Clash, clash) || !slices.Equal(diff.Both, []string{"mine.txt"}) {
		t.Fatalf("announces %q and %q", diff.Clash, diff.Both)
	}
	res := r.wantBack(".gitignore", "mine.txt", "new.txt")
	if slices.Sort(res.Left); !slices.Equal(res.Left, clash) || !slices.Equal(res.Both, []string{"mine.txt"}) || res.Cleaned || !isDir(r.own()) {
		t.Fatalf("does not say so: %+v", res)
	}
	r.wantText("mine.txt", "eins\n2\n3\n4\n5\n6\n7\nLAST\n")
	r.wantText("账单.md", "口径三\n")
	r.wantText("taken", "not the same\n")
	r.wantText("dir", "a file\n")
	r.wantText("secret", "key\n")
	r.wantText("new.txt", "x\n")

	// What is left is on show, and nothing else. Once both are the same, all of it is back.
	diff, _ = r.ask()
	if len(diff.Files) != 4 || !diff.Isolated || len(diff.Both) > 0 {
		t.Fatalf("still shows %+v", diff.Files)
	}
	sh(t, r.repo, "rm dir; mkdir dir")
	for _, name := range clash {
		text, err := os.ReadFile(filepath.Join(r.own(), name))
		if err != nil {
			t.Fatal(err)
		}
		put(t, r.repo, name, string(text))
	}
	if res := r.wantBack(); !res.Cleaned {
		t.Fatalf("still there: %+v", res)
	}
}

// A filter of the repository leaves out part of a file on its way to Git, such as
// what a notebook has printed. What the owner has of it is in no snapshot of his.
// The copy begins without what the filter leaves out, and that is no change to it.
func TestCopyKeepsWhatAFilterLeavesOut(t *testing.T) {
	t.Parallel()
	r, git, _ := newCopyRig(t)
	git("config", "filter.strip.clean", "grep -v ^out || true")
	put(t, r.repo, ".gitattributes", "*.nb filter=strip\n")
	put(t, r.repo, "a.nb", "code\nout 1\n")
	put(t, r.repo, "b.nb", "code\n")
	put(t, r.repo, "c.nb", "code\n")
	put(t, r.repo, "d.nb", "one\ntwo\nthree\nout 4\n")
	sh(t, r.repo, "touch -t 202601010000 *.nb") // so old that Git does not look again
	git("add", "-A")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "notebooks")

	r.turn("cat a.nb > seen; printf 'more\\nout 2\\n' >> b.nb; printf 'more\\nout 3\\n' >> c.nb; git add b.nb; sed s/one/1/ d.nb > d; mv d d.nb", auto)
	r.wantFiles("added seen +1 -0", "modified b.nb +2 -0", "modified c.nb +2 -0", "modified d.nb +1 -1")
	put(t, r.repo, "c.nb", "code\nout of the owner\n")
	git("add", "c.nb") // from now on Git takes it for unchanged
	if res := r.wantBack("b.nb", "d.nb", "seen"); !slices.Equal(res.Left, []string{"c.nb"}) || res.Cleaned {
		t.Fatalf("does not say so: %+v", res)
	}
	r.wantText("a.nb", "code\nout 1\n")
	r.wantText("b.nb", "code\nmore\nout 2\n")
	r.wantText("c.nb", "code\nout of the owner\n")
	r.wantText("d.nb", "1\ntwo\nthree\nout 4\n")
}

// Git has the lines without the \\r, and says so of any file it has just looked at.
func TestCopyKeepsTheEndsOfLines(t *testing.T) {
	t.Parallel()
	r, git, _ := newCopyRig(t)
	git("config", "core.autocrlf", "true")
	put(t, r.repo, "bat", "a\r\nb\r\nc\r\nd\r\n")
	put(t, r.repo, "other", "a\r\n")
	sh(t, r.repo, "touch -t 202601010000 bat other") // so old that Git does not look again
	git("add", "-A")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "lines")
	put(t, r.repo, "crlf.txt", "a\r\nb\r\nc\r\nd\r\n")
	r.turn("cat crlf.txt > seen; for f in bat crlf.txt; do printf 'e\\r\\n' >> $f; done; printf 'x\\r\\n' > new.txt; git add bat; git status", auto)
	r.wantFiles("added new.txt +1 -0", "added seen +4 -0", "modified bat +1 -0", "modified crlf.txt +1 -0")
	put(t, r.repo, "crlf.txt", "A\r\nb\r\nc\r\nd\r\n")
	git("status")
	r.wantBack("bat", "crlf.txt", "new.txt", "seen")
	r.wantText("seen", "a\r\nb\r\nc\r\nd\r\n")
	r.wantText("bat", "a\r\nb\r\nc\r\nd\r\ne\r\n")
	r.wantText("crlf.txt", "A\r\nb\r\nc\r\nd\r\ne\r\n")
	r.wantText("other", "a\r\n")
	r.wantText("new.txt", "x\r\n")
}

func TestCommitsInACopy(t *testing.T) {
	t.Parallel()
	const commit = "echo 口径二 > 账单.md; git -c user.name=t -c user.email=t@t commit -qm 'new terms' 账单.md; echo x > new.txt"
	t.Run("the owner is in the middle of something", func(t *testing.T) {
		t.Parallel()
		r, git, _ := newCopyRig(t)
		head := git("rev-parse", "HEAD")
		r.turn(commit, auto)
		if diff := r.wantFiles("added new.txt +1 -0", "modified 账单.md +1 -1"); diff.AheadCommits != 1 {
			t.Fatalf("%d commits", diff.AheadCommits)
		}
		if res := r.wantBack("new.txt", "账单.md"); res.Commits != 1 || !res.Cleaned {
			t.Fatalf("does not say what became of the commit: %+v", res)
		}
		r.wantText("账单.md", "口径二\n")
		if git("rev-parse", "HEAD") != head || git("log", "-1", "--format=%s", "refs/alex/kept/ses") != "new terms" {
			t.Fatal("the commit is lost, or came along")
		}
	})
	t.Run("nothing is in the way", func(t *testing.T) { // and still it is the owner who commits
		t.Parallel()
		r, git := newChangesRig(t)
		git("add", "-A")
		git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "all", "--allow-empty")
		log := git("log", "--format=%H %s")
		r.turn(commit, auto)
		if res := r.wantBack("new.txt", "账单.md"); res.Commits != 1 || !res.Cleaned {
			t.Fatalf("does not say what became of the commit: %+v", res)
		}
		if now := git("log", "--format=%H %s"); now != log || git("diff", "--cached", "--name-only") != "" {
			t.Fatalf("something was committed or staged: %s", now)
		}
		r.wantText("new.txt", "x\n")
		r.wantFiles("added new.txt +1 -0", "modified 账单.md +1 -1")
	})
}

func TestCopyWaitsForWhoIsAtWork(t *testing.T) {
	t.Parallel()
	r, git, _ := newCopyRig(t)
	r.turn("echo 口径二 > 账单.md", auto)
	if err := r.d.arrive(t.Context(), "ses_other", r.repo); err != nil {
		t.Fatal(err)
	}
	before := git("status", "--porcelain")
	if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{}); !strings.Contains(refused, "还有另一条对话没做完") {
		t.Fatalf("refused with %q", refused)
	}
	if after := git("status", "--porcelain"); after != before {
		t.Fatalf("touched the directory: %s", after)
	}
	r.d.leaves(t.Context(), "ses_other")
	r.wantBack("账单.md")
}

func TestCopyThatIsNotWanted(t *testing.T) {
	t.Parallel()
	r, git, ear := newCopyRig(t)
	before := git("status", "--porcelain")
	r.turn("echo 口径二 > 账单.md", auto)
	if _, refused := r.calls(protocol.MethodDropCopy, protocol.TurnUndoRequest{}); !strings.Contains(refused, "账单.md") || strings.Contains(refused, "draft.txt") {
		t.Fatalf("goes with it: %q", refused)
	}
	diff, _ := r.ask()
	if res, refused := r.calls(protocol.MethodDropCopy, protocol.TurnUndoRequest{Force: true, Agreed: diff.LossesKey}); refused != "" || !res.Cleaned || isDir(r.own()) {
		t.Fatalf("still there: %+v %s", res, refused)
	}
	if diff := r.wantFiles(); diff.Isolated || diff.CanUndo {
		t.Fatalf("shows %+v", diff)
	}
	if after := git("status", "--porcelain"); after != before {
		t.Fatalf("touched the directory: %s", after)
	}
	if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{}); !strings.Contains(refused, "没有自己的副本了") {
		t.Fatalf("refused with %q", refused)
	}
	r.turn("true", resumed, func(p *protocol.DispatchCommandParams) { p.PermissionMode = domain.PermPlan }) // one that only looks hears it too
	ear.wants(t, r.repo, "没有要你之前那份副本")
}

// Another executor takes the conversation over, or a turn that only looks.
func TestTheConversationKeepsItsCopy(t *testing.T) {
	t.Parallel()
	r, _, ear := newCopyRig(t)
	r.turn("echo x > new.txt", auto, func(p *protocol.DispatchCommandParams) { p.SessionID = "ses_first" })
	own := filepath.Join(r.d.cfg.NodeDir, "worktrees", "ses_first")
	r.turn("cat new.txt > again.txt", func(p *protocol.DispatchCommandParams) { p.Follows = "ses_first" })
	ear.wants(t, own, "你在一份副本里")
	r.wantFiles("added again.txt +1 -0", "added new.txt +1 -0")
	r.turn("cat again.txt", func(p *protocol.DispatchCommandParams) { p.PermissionMode = domain.PermPlan })
	ear.wants(t, own, "你在一份副本里")
	r.wantBack("again.txt", "new.txt")
}

// Git has only the files that are checked out, and the remote is away.
func TestCopyLeavesAwayWhatWasNeverFetched(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sh(t, dir, identity+`git init -q -b main origin; cd origin; git config uploadpack.allowFilter true
echo base > main.txt; echo base > other.txt; mkdir far; for i in 1 2 3; do echo $i > far/$i; done; git add -A; git commit -qm base; cd ..
git clone -q --filter=blob:none --sparse "file://$PWD/origin" repo; git -C repo config user.name t; git -C repo config user.email t@t
mv origin gone; echo mine > repo/other.txt`)
	o := ownDir{t, WorktreeRecord{SessionID: "ses", RepoRoot: filepath.Join(dir, "repo"), WorktreePath: filepath.Join(dir, "own")}}
	says := func(dir, script string) string {
		cmd := exec.CommandContext(t.Context(), "sh", "-c", script)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", script, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := newCopy(t.Context(), o.RepoRoot, o.WorktreePath); err != nil {
		t.Fatal(err)
	}
	if got := says(o.WorktreePath, "ls; cat other.txt"); got != "main.txt\nother.txt\nmine" {
		t.Fatalf("began as %q", got)
	}
	o.own("echo done > main.txt; echo x > new.txt")
	if diff, err := DiffWorktree(t.Context(), o.WorktreeRecord); err != nil || len(diff.Files) != 2 || len(diff.Clash) > 0 {
		t.Fatalf("shows %+v, %v", diff, err)
	}
	if res, err := MergeWorktree(t.Context(), o.WorktreeRecord, false, ""); err != nil || !res.Cleaned || len(res.Files) != 2 {
		t.Fatalf("%+v, %v", res, err)
	}
	if got := says(o.RepoRoot, "ls; cat main.txt other.txt; git status --porcelain; git rev-list --objects --all --missing=print | grep -c '^?'"); got != "main.txt\nnew.txt\nother.txt\ndone\nmine\n M main.txt\n M other.txt\n?? new.txt\n3" {
		t.Fatalf("the owner has %q", got)
	}
}

func TestCopyOfARepositoryWithNothingInIt(t *testing.T) {
	t.Parallel()
	r, _, _ := newCopyRig(t)
	sh(t, r.repo, "rm -rf .git; git init -q")
	r.begin("echo x > new.txt", auto)
	kind, end := r.event(protocol.EventSessionCompleted, protocol.EventSessionError)
	if said, _ := end["message"].(string); kind != protocol.EventSessionError || !strings.Contains(said, "还没有提交过") {
		t.Fatalf("ends with %s %v", kind, end)
	}
}

func TestWithoutADirectoryTheExecutorSaysWhere(t *testing.T) {
	t.Parallel()
	r, _, ear := newCopyRig(t)
	at, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	r.begin("true", func(p *protocol.DispatchCommandParams) { p.CWD = "." })
	if _, began := r.event(protocol.EventSessionStarted); began["started_in"] != at {
		t.Fatalf("began in %v", began)
	}
	r.event(protocol.EventSessionCompleted)
	ear.wants(t, at, "用户没有选目录", at, "完整路径")
}
