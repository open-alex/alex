package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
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
	ear.wants(t, filepath.Join(r.own(), "sub"), "你在一份副本里", filepath.Join(r.repo, "sub"), "不要说已经改好了用户的目录", "Git 提交、合入和发布都不需要先把文件应用到原目录", "只有用户明确要求把文件应用到原目录时", "应用到原目录")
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

func TestCopyOnRepositoryBranch(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"drop", "put back", "loose files"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			r, git, _ := newCopyRig(t)
			git("checkout", "-qb", "release/test")
			put(t, r.repo, "earlier", "already on release\n")
			git("add", "earlier")
			git("commit", "-qm", "earlier")
			git("checkout", "-q", "-")
			before := git("status", "--porcelain")
			r.turn("git switch -q release/test && echo done > 账单.md && git -c user.name=t -c user.email=t@t commit -qm done 账单.md", auto)
			if git("show", "release/test:账单.md") != "done" {
				t.Fatal("the copy did not commit on the branch")
			}
			switch mode {
			case "loose files":
				sh(t, r.own(), "echo staged > staged; git add staged; echo loose > loose")
				diff := r.wantFiles("added loose +1 -0", "added staged +1 -0")
				if diff.AheadCommits != 0 || diff.Goes != 2 || strings.Contains(diff.Diff, "earlier") {
					t.Fatalf("offers branch contents: %+v", diff)
				}
				if _, refused := r.calls(protocol.MethodDropCopy, protocol.TurnUndoRequest{}); !strings.Contains(refused, "loose") || !isDir(r.own()) {
					t.Fatalf("lost uncommitted work: %q", refused)
				}
				if res := r.wantBack("loose", "staged"); !res.Cleaned || res.Commits != 0 {
					t.Fatalf("unexpected result: %+v", res)
				}
				r.wantText("loose", "loose\n")
				r.wantText("staged", "staged\n")
			case "put back":
				if res := r.wantBack(); !res.Cleaned || res.Commits != 0 {
					t.Fatalf("unexpected result: %+v", res)
				}
			default:
				diff := r.wantFiles()
				if diff.Branch != "release/test" || diff.SavedBranch != "release/test" || diff.AheadCommits != 0 || diff.Dirty || diff.Goes != 0 || len(diff.Clash)+len(diff.Losses) != 0 {
					t.Fatalf("offers branch contents: %+v", diff)
				}
				if res, refused := r.calls(protocol.MethodDropCopy, protocol.TurnUndoRequest{}); refused != "" || !res.Cleaned {
					t.Fatalf("cannot discard: %+v %q", res, refused)
				}
			}
			if got := git("status", "--porcelain", "--", ".", ":(exclude)loose", ":(exclude)staged"); got != before || git("show", "release/test:账单.md") != "done" {
				t.Fatalf("changed the owner's directory or branch: %s", got)
			}
		})
	}
}

func TestCopyKeepsFilesOnlyInTheIndex(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn(identity+"git switch -qc topic && git commit -qm topic --allow-empty && echo only > staged && git add staged && rm staged", auto)
	if _, refused := r.calls(protocol.MethodDropCopy, protocol.TurnUndoRequest{}); !strings.Contains(refused, "staged") {
		t.Fatalf("would discard staged content: %q", refused)
	}
	if res, _ := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{}); res.Cleaned || r.inCopy("git show :staged") != "only\n" {
		t.Fatalf("lost staged content: %+v", res)
	}
}

func TestDetachedCopyAboveAnotherBranch(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	git("checkout", "-qb", "release/test")
	put(t, r.repo, "earlier", "on the branch\n")
	git("add", "earlier")
	git("commit", "-qm", "earlier")
	git("checkout", "-q", "-")
	r.turn(identity+"git switch -q --detach release/test && echo new > private && git add private && git commit -qm private", auto)
	diff := r.wantFiles("added private +1 -0")
	if diff.AheadCommits != 1 || !strings.Contains(strings.Join(diff.Losses, " "), "1 个提交") {
		t.Fatalf("lost a private commit: %+v", diff)
	}
	if _, refused := r.calls(protocol.MethodDropCopy, protocol.TurnUndoRequest{}); !strings.Contains(refused, "1 个提交") {
		t.Fatalf("discarded a private commit: %q", refused)
	}
	if res := r.wantBack("private"); !res.Cleaned || res.Commits != 1 || git("show", keptRef+"ses:private") != "new" {
		t.Fatalf("did not keep the commit: %+v", res)
	}
}

// Only a full match may connect the outstanding files to a publication.
func TestCopyCommitEvidence(t *testing.T) {
	t.Parallel()
	const commit = "echo done > 账单.md && git commit -qm done 账单.md"
	for name, test := range map[string]struct{ run, state string }{
		"inherited dirt alone":                      {"true", ""},
		"no commit":                                 {"echo done > 账单.md", "modified"},
		"commit alongside inherited dirt":           {commit, "committed"},
		"untracked":                                 {commit + " && echo next > draft2", "mixed"},
		"same file edited again":                    {commit + " && echo next >> 账单.md", "mixed"},
		"changed mode":                              {commit + " && chmod +x 账单.md", "mixed"},
		"staged only":                               {commit + " && echo next > staged && git add staged && rm staged", "mixed"},
		"staged removal":                            {commit + " && git rm -q --cached 账单.md", ""},
		"inherited dirt restored to HEAD":           {commit + " && git restore mine.txt", ""},
		"one committed path silently undone":        {"echo next > next && git add next && git commit -qm next && rm next && " + commit, "mixed"},
		"committed the owner's unfinished work too": {"echo done > 账单.md && git add -A && git commit -qm all", ""},
		"ignored files":                             {"echo tmp > .gitignore && git add .gitignore && git commit -qm ignore && echo more > tmp && " + commit, ""},
		"merge underway":                            {commit + " && git rev-parse HEAD > \"$(git rev-parse --git-path MERGE_HEAD)\"", ""},
		"nested":                                    {commit + " && git init -q nested && echo next > nested/work", ""},
		"commit on another branch":                  {"git switch -qc topic && " + commit, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git, _ := newCopyRig(t)
			before := git("status", "--porcelain")
			r.turn(identity+test.run, auto)
			got, refused := r.ask()
			if refused != nil {
				t.Fatal(refused)
			}
			want := ""
			if test.state == "committed" {
				want = strings.TrimSpace(r.inCopy("git rev-parse HEAD"))
			}
			if got.CopyState != test.state || got.CopyCommit != want {
				t.Fatalf("want (%q, %q), got %+v", test.state, want, got)
			}
			if after := git("status", "--porcelain"); after != before {
				t.Fatalf("owner's files changed: %s", after)
			}
		})
	}
}

func TestCopyCommitRequiresStableHeadAndExactSnapshot(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn(identity+"echo done > 账单.md && git commit -qm done 账单.md", auto)
	rec := WorktreeRecord{WorktreePath: r.own(), RepoRoot: r.repo}
	s, done, err := rec.stands(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	// Same tree, different commit. A receipt for the previous one cannot
	// stand in for the checkout that the next turn will find.
	r.inCopy(identity + "git commit --allow-empty -qm later")
	diff := WorktreeDiff{Dirty: true, AheadCommits: 1}
	s.describeCopy(t.Context(), &diff)
	if diff.CopyState != "" || diff.CopyCommit != "" {
		t.Fatalf("bound a stale preview: %+v", diff)
	}
	s.head, s.exact = strings.TrimSpace(r.inCopy("git rev-parse HEAD")), false
	s.describeCopy(t.Context(), &diff)
	if diff.CopyState != "" || diff.CopyCommit != "" {
		t.Fatalf("bound a legacy snapshot: %+v", diff)
	}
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

func TestCopyPreviewDoesNotBorrowAnotherTurn(t *testing.T) {
	t.Parallel()
	r, _, _ := newCopyRig(t)
	r.turn("echo other > unrelated.txt")
	if diff := r.wantFiles("added unrelated.txt +1 -0"); !diff.CanUndo {
		t.Fatal("the requesting session has no undo to distinguish")
	}
	r.turn("echo x > new.txt", auto, func(p *protocol.DispatchCommandParams) { p.SessionID = "ses_first" })
	own := filepath.Join(r.d.cfg.NodeDir, "worktrees", "ses_first")
	q := protocol.TurnUndoRequest{SessionID: "ses", Copy: own, Of: protocol.AllTurns}
	msg := r.reply(r.send(protocol.MethodTurnChanges, q))
	var diff WorktreeDiff
	if msg.Error != nil || json.Unmarshal(msg.Result, &diff) != nil || !diff.Isolated || diff.WorktreePath != own ||
		diff.CanUndo || len(diff.Files) != 1 || diff.Files[0].Path != "new.txt" {
		t.Fatalf("the preview mixed two sessions: %v", msg.Error)
	}
	if sid, err := r.d.journal.has(t.Context(), own); err != nil || sid != "ses_first" {
		t.Fatalf("preview reassigned the copy to %q: %v", sid, err)
	}
	// A stale path from the Hub cannot replace the device's recorded copy.
	if diff, err := r.d.readTurnChanges(t.Context(), "ses_first", q.Of, r.repo); err != nil || diff.WorktreePath != own || !diff.Isolated {
		t.Fatalf("lost the session's current copy: %v", err)
	}
	d := &Daemon{cfg: DaemonConfig{NodeDir: r.d.cfg.NodeDir}, journal: r.d.journal, activeCommands: map[domain.SessionID]string{"ses_first": "busy"}}
	if _, err := d.readTurnChanges(t.Context(), q.SessionID, q.Of, own); !errors.As(err, new(inUseError)) {
		t.Fatalf("expected the copy's holder to be busy: %v", err)
	}
	delete(d.activeCommands, "ses_first")
	d.grant = testGrants(t)["full"]
	if _, err := d.readTurnChanges(t.Context(), q.SessionID, q.Of, own); err == nil || !strings.Contains(err.Error(), "超出该设备允许的目录范围") {
		t.Fatalf("expected the copy to be outside the grant: %v", err)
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
	if _, began := r.event(protocol.EventSessionStarted); began["work_dir"] != at {
		t.Fatalf("began in %v", began)
	}
	r.event(protocol.EventSessionCompleted)
	ear.wants(t, at, "用户没有选目录", at, "完整路径")
}

// Whatever means it is given, an executor in a copy gets none to write to the owner's
// directory.
func TestACopyIsAllAnExecutorMayWriteTo(t *testing.T) {
	t.Parallel()
	r, _, ear := newCopyRig(t)
	at := func() protocol.AdapterStartRequest {
		ear.mu.Lock()
		defer ear.mu.Unlock()
		return ear.last
	}
	r.turn("true", func(p *protocol.DispatchCommandParams) { p.ScopeRoots = []string{p.CWD} })
	if req := at(); req.Copy != nil || !slices.Equal(req.ScopeRoots, []string{r.repo}) {
		t.Fatalf("in the directory itself: %+v %q", req.Copy, req.ScopeRoots)
	}
	for _, mode := range []domain.PermissionMode{domain.PermAuto, domain.PermPlan} {
		r.turn("true", func(p *protocol.DispatchCommandParams) {
			p.SessionID, p.ScopeRoots, p.PermissionMode = "ses_two", []string{p.CWD, "", filepath.Join(p.CWD, "sub")}, mode
			if mode != domain.PermPlan {
				p.WorktreeMode = "auto"
			}
		})
		own := filepath.Join(r.d.cfg.NodeDir, "worktrees", "ses_two")
		req := at()
		if req.CWD != own || req.Copy == nil || *req.Copy != (protocol.OwnCopy{Dir: own, Of: r.repo, Index: filepath.Join(r.repo, ".git", "worktrees", "ses_two", "index")}) || !slices.Contains(req.ScopeRoots, own) {
			t.Fatalf("%s: works in %s, a copy %+v, with %q", mode, req.CWD, req.Copy, req.ScopeRoots)
		}
		for _, dir := range req.ScopeRoots {
			if inside(r.repo, dir) != "" {
				t.Errorf("%s: may write to %s", mode, dir)
			}
		}
		if file, err := r.d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: "ses_two", Path: filepath.Join(r.repo, "mine.txt")}); err != nil || file.Name != "mine.txt" {
			t.Errorf("%s: the owner cannot open his own file from there: %v", mode, err)
		}
	}
}

// Who works in a copy can put something else in its place. The device follows no link
// from there.
func TestALinkInThePlaceOfACopy(t *testing.T) {
	t.Parallel()
	elsewhere := t.TempDir()
	link := func(at, to string) string { return "mv " + at + " " + at + ".away; ln -s " + to + " " + at }
	t.Run("of the directory", func(t *testing.T) {
		t.Parallel()
		r, _, ear := newCopyRig(t)
		put(t, elsewhere, "draft.txt", "not the copy\n")
		original, target := look(t, r.repo), look(t, elsewhere)
		r.turn("echo x > new.txt", auto)
		r.turn("cd /; "+link(r.own(), elsewhere), resumed)
		if _, refused := r.calls(protocol.MethodPutBack, protocol.TurnUndoRequest{}); !strings.Contains(refused, "没有自己的副本") {
			t.Fatalf("puts back what is somewhere else: %q", refused)
		}
		// Neither the link target nor the original may replace a lost copy.
		ear.mu.Lock()
		ear.last = protocol.AdapterStartRequest{}
		ear.mu.Unlock()
		r.begin("echo unexpected > draft.txt", resumed)
		kind, end := r.event(protocol.EventSessionCompleted, protocol.EventSessionError)
		if said, _ := end["message"].(string); kind != protocol.EventSessionError || end["unsent"] != true || !strings.Contains(said, "找不到这条对话原来的副本") {
			t.Errorf("expected a missing-copy refusal, got %s %+v", kind, end)
		}
		wantOnly(t, nil, original, look(t, r.repo), nil)
		wantOnly(t, nil, target, look(t, elsewhere), nil)
		ear.mu.Lock()
		defer ear.mu.Unlock()
		if ear.last.SessionID != "" {
			t.Fatalf("started an executor in %s", ear.last.CWD)
		}
	})
	t.Run("of its index", func(t *testing.T) {
		t.Parallel()
		r, git, ear := newCopyRig(t)
		index := filepath.Join(r.repo, ".git", "worktrees", "ses", "index")
		victim := filepath.Join(t.TempDir(), "victim")
		r.turn("true", auto)
		r.turn("echo x > new.txt; git add new.txt; cp "+index+" "+victim+"; "+link(index, victim), resumed)
		was, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = r.undo()
		if now, err := os.ReadFile(victim); err != nil || !bytes.Equal(was, now) {
			t.Fatalf("writes to where the link leads: %v", err)
		}
		git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qam", "more") // the copy is behind now
		r.turn("rm -f new.txt", resumed)
		r.turn("true", resumed)
		if now, err := os.ReadFile(victim); err != nil || !bytes.Equal(was, now) {
			t.Fatalf("writes to where the link leads when the copy is brought up to date: %v", err)
		}
		ear.mu.Lock()
		defer ear.mu.Unlock()
		if ear.last.Copy == nil || ear.last.Copy.Index != "" {
			t.Fatalf("opens it to the executor: %+v", ear.last.Copy)
		}
	})
}

// Only the checkout the device may check is checked by it, and only then the owner has
// no need to run the tests.
func TestWhoChecksWhatWasDoneInACopy(t *testing.T) {
	t.Parallel()
	r, _, ear := newCopyRig(t)
	const byItself, honest = "由 Alex 在设备上检查，不要让用户自己去跑测试", "没跑过测试就如实说没跑过"
	r.turn("true", auto)
	if told := ear.wants(t, r.own(), honest); strings.Contains(told, byItself) {
		t.Fatalf("promises what nobody does: %s", told)
	}
	r.d.grant = &protocol.WorkspaceGrant{Work: r.repo, Checkout: r.repo, Scratch: t.TempDir(), Verification: "go-test"}
	r.turn("true", resumed)
	ear.wants(t, r.own(), honest, byItself)
}

// The directory may disappear between the Hub selecting it and the device
// starting a resumed turn. Falling back to the original would edit his files.
func TestMissingCopyNeverWritesInTheOriginal(t *testing.T) {
	r, git, ear := newCopyRig(t)
	before := git("status", "--porcelain")
	r.turn("echo unfinished > count.txt", auto)
	moved := r.own() + "-moved"
	if err := os.Rename(r.own(), moved); err != nil {
		t.Fatal(err)
	}
	again := func(p *protocol.DispatchCommandParams) {
		p.Copy, p.Follows, p.WorktreeMode = r.own(), "ses", "none"
	}
	r.begin("echo wrong > leaked.txt", resumed, again)
	kind, end := r.event(protocol.EventSessionCompleted, protocol.EventSessionError)
	if after := git("status", "--porcelain"); after != before {
		t.Fatalf("wrote to the original when the copy was missing: %s", after)
	}
	if said, _ := end["message"].(string); kind != protocol.EventSessionError || !strings.Contains(said, "副本") {
		t.Fatalf("no reason given: %s %+v", kind, end)
	}
	if err := os.Rename(moved, r.own()); err != nil {
		t.Fatal(err)
	}
	r.turn("cat count.txt > more.txt", resumed, again)
	ear.wants(t, r.own(), "你在一份副本里")
	r.wantBack("count.txt", "more.txt")
	r.turn("echo done > next.txt", resumed)
	ear.wants(t, r.repo, "已经放回用户的目录")
	r.wantText("next.txt", "done\n")
}

// The device has begun a transfer and is waiting for the checkout to be
// released by a merge. Stopping it here must never start the executor.
func TestStopDuringCopyTransfer(t *testing.T) {
	r, git, ear := newCopyRig(t)
	before := git("status", "--porcelain")
	release, err := (gitDir{root: r.repo}).hold(t.Context(), syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	r.begin("echo wrong > unexpected", auto, resumed, func(p *protocol.DispatchCommandParams) { p.FromCommit = true })
	soon(t, "no transfer", func() bool { r.d.mu.Lock(); defer r.d.mu.Unlock(); _, ok := r.d.access["ses"]; return ok })
	if msg := r.reply(r.stop("ses")); msg.Error != nil {
		t.Fatal(msg.Error)
	}
	if kind, end := r.event(protocol.EventSessionError, protocol.EventSessionCompleted); kind != protocol.EventSessionError || end["stopped"] != true {
		t.Fatal(kind, end)
	}
	ear.wants(t, "")
	if after := git("status", "--porcelain"); after != before || isDir(r.own()) {
		t.Fatalf("unexpected change %s", after)
	}
}

// Even if a resumed program overwrites or removes a borrowed file, the
// original is never a merge target for it. Keep such edits for inspection.
func TestResumedCopyProtectsUntrackedFiles(t *testing.T) {
	r, _, _ := newCopyRig(t)
	put(t, r.repo, "one.txt", "one\n")
	put(t, r.repo, "two.txt", "two\n")
	r.turn("echo changed > one.txt; rm two.txt; echo ok > result.txt", auto, resumed)
	diff, _ := r.ask()
	if len(diff.Files) != 1 || diff.Files[0].Path != "result.txt" || len(diff.Clash) != 2 {
		t.Fatalf("unexpected changes: %+v", diff)
	}
	res := r.wantBack("result.txt")
	if res.Cleaned || len(res.Left) != 2 || len(res.Less) != 0 {
		t.Fatalf("lost borrowed files: %+v", res)
	}
	r.wantText("one.txt", "one\n")
	r.wantText("two.txt", "two\n")
	r.wantText("result.txt", "ok\n")
}
