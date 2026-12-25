package node

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func (r *changesRig) askUndo(turn string) (protocol.TurnUndone, string) {
	r.t.Helper()
	msg := r.reply(r.send(protocol.MethodTurnUndo, protocol.TurnUndoRequest{SessionID: "ses", Turn: turn}))
	var out protocol.TurnUndone
	if msg.Error != nil {
		if !msg.Error.Ours {
			r.t.Fatalf("not written for the owner: %v", msg.Error)
		}
		return out, msg.Error.Message
	}
	if err := json.Unmarshal(msg.Result, &out); err != nil {
		r.t.Fatal(err)
	}
	return out, ""
}

// undo looks at what it would come to, and goes ahead with that.
func (r *changesRig) undo() (protocol.TurnUndone, string) {
	r.t.Helper()
	plan, refused := r.askUndo("")
	if refused != "" {
		return plan, refused
	}
	if plan.Turn == "" || plan.Done {
		r.t.Fatalf("asked only what it would do: %+v", plan)
	}
	done, refused := r.askUndo(plan.Turn)
	if refused == "" && (!done.Done || !slices.Equal(done.Back, plan.Back) || !slices.Equal(done.Removed, plan.Removed)) {
		r.t.Fatalf("did %+v after it had announced %+v", done, plan)
	}
	return done, refused
}

func undone(d protocol.TurnUndone) []string {
	files := slices.Concat(d.Back, d.Removed)
	slices.Sort(files)
	return files
}

func (r *changesRig) wantUndone(files ...string) protocol.TurnUndone {
	r.t.Helper()
	if diff, _ := r.ask(); !diff.CanUndo {
		r.t.Fatalf("does not offer to undo: %s", diff.UndoNote)
	}
	done, refused := r.undo()
	if refused != "" || !slices.Equal(undone(done), files) {
		r.t.Fatalf("undid %q %s, want %q", undone(done), refused, files)
	}
	if diff, _ := r.ask(); diff.CanUndo {
		r.t.Fatal("still offers to undo")
	}
	return done
}

func (r *changesRig) wantRefused(why string) {
	r.t.Helper()
	if done, refused := r.undo(); !strings.Contains(refused, why) {
		r.t.Fatalf("undid %q, refused with %q, want %q", undone(done), refused, why)
	}
}

func (r *changesRig) wantText(name, want string) {
	r.t.Helper()
	got, err := os.ReadFile(filepath.Join(r.repo, name))
	if want == "" && os.IsNotExist(err) {
		return
	}
	if err != nil || string(got) != want {
		r.t.Fatalf("%s holds %q %v, want %q", name, got, err, want)
	}
}

func auto(p *protocol.DispatchCommandParams) { p.WorktreeMode = "auto" }

func TestUndoPutsTheFilesBack(t *testing.T) {
	t.Parallel()
	const long = "1\n2\n3\n4\n5\n6\n7\n8\n"
	for name, c := range map[string]struct {
		script, since string // what the turn did, and what the owner did afterwards
		files         []string
		left          map[string]string
		status        string
		committed     []string
	}{
		"edited, added and deleted": {
			script: "echo 口径二 > 账单.md; echo '<p>' > report.html; rm mine.txt",
			files:  []string{"mine.txt", "report.html", "账单.md"},
			left:   map[string]string{"账单.md": "口径一\n", "report.html": "", "mine.txt": "one\n"},
		},
		"staged by the turn, while the owner has staged another": {
			script: "sed s/2/two/ long.txt > x && mv x long.txt; echo x > new.txt; git add -A",
			since:  "echo two >> mine.txt; git add mine.txt",
			files:  []string{"long.txt", "new.txt"},
			left:   map[string]string{"new.txt": "", "long.txt": long, "mine.txt": "one\ntwo\n"},
			status: "M  mine.txt",
		},
		"committed": {
			script:    "sed s/2/two/ long.txt > x && mv x long.txt; git -c user.name=t -c user.email=t@t commit -qam done",
			files:     []string{"long.txt"},
			left:      map[string]string{"long.txt": long},
			status:    "M long.txt",
			committed: []string{"long.txt"},
		},
		"committed in part": {
			script:    "sed s/2/two/ long.txt > x && mv x long.txt; git -c user.name=t -c user.email=t@t commit -qam done; echo two >> mine.txt",
			files:     []string{"long.txt", "mine.txt"},
			left:      map[string]string{"long.txt": long, "mine.txt": "one\n"},
			status:    "M long.txt",
			committed: []string{"long.txt"},
		},
		"not text, not a plain name, and executable": {
			script: `printf 'a\0b' > 'a b [1].bin'; chmod +x long.txt; mkdir -p deep/er; echo x > deep/er/x`,
			files:  []string{"a b [1].bin", "deep/er/x", "long.txt"},
			left:   map[string]string{"a b [1].bin": "", "deep/er/x": "", "long.txt": long},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, git := newChangesRig(t)
			put(t, r.repo, "long.txt", long)
			git("add", "-A")
			git("commit", "-qm", "long")
			r.turn(c.script)
			if c.since != "" {
				sh(t, r.repo, c.since)
			}
			head := git("rev-parse", "HEAD")
			done := r.wantUndone(c.files...)
			for name, text := range c.left {
				r.wantText(name, text)
			}
			if got := git("status", "--porcelain"); got != c.status {
				t.Fatalf("leaves %q, want %q", got, c.status)
			}
			if done.Committed != (len(c.committed) > 0) || !slices.Equal(done.InCommit, c.committed) || git("rev-parse", "HEAD") != head {
				t.Fatalf("committed %v %q", done.Committed, done.InCommit)
			}
			r.wantRefused("没有可以撤销的改动")
		})
	}
}

// What was there before the turn, uncommitted, is the owner's and comes back.
func TestUndoKeepsWhatWasUncommittedBefore(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	put(t, r.repo, "mine.txt", "half done\n")
	put(t, r.repo, "draft.txt", "draft\n")
	r.turn("echo gone > mine.txt; echo gone > draft.txt")
	r.wantUndone("draft.txt", "mine.txt")
	r.wantText("mine.txt", "half done\n")
	r.wantText("draft.txt", "draft\n")
	if got := git("status", "--porcelain"); got != "M mine.txt\n?? draft.txt" {
		t.Fatalf("leaves %q", got)
	}
}

func TestUndoTouchesNothingWhenItCannot(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	r.wantRefused("没有可以撤销的改动")
	r.turn("echo 口径二 > 账单.md; echo x > new.txt")
	put(t, r.repo, "账单.md", "口径三\n")
	r.wantRefused("账单.md 在这一轮之后又改过。一个文件都没有动")
	r.wantText("账单.md", "口径三\n")
	r.wantText("new.txt", "x\n")
	if got := git("status", "--porcelain", "new.txt"); got != "?? new.txt" {
		t.Fatalf("leaves %q", got)
	}

	put(t, r.repo, "账单.md", "口径一\n")
	if err := os.Remove(filepath.Join(r.repo, "new.txt")); err != nil {
		t.Fatal(err)
	}
	r.wantRefused("这些文件已经是这一轮之前的样子")

	// Not while it is still working, nor while another conversation works there.
	put(t, r.repo, "账单.md", "口径二\n")
	put(t, r.repo, "new.txt", "x\n")
	hold := "touch written; " + until("go") + "; rm go written"
	other := func(p *protocol.DispatchCommandParams) { p.SessionID = "ses_other" }
	for why, set := range map[string]func(*protocol.DispatchCommandParams){"别的对话正在这个目录里做事": other, "这条对话还在做": func(*protocol.DispatchCommandParams) {}} {
		r.begin(hold, set)
		soon(t, "the turn never began", func() bool { return git("ls-files", "--others", "written") != "" })
		if diff, _ := r.ask(); why == "这条对话还在做" && diff.CanUndo {
			t.Fatal("offers to undo while it works")
		}
		r.wantRefused(why)
		r.wantText("账单.md", "口径二\n")
		put(t, r.repo, "go", "")
		r.event(protocol.EventSessionCompleted)
	}
}

func TestUndoInADirectoryOfItsOwn(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	r.turn("echo 口径二 > 账单.md; echo x > new.txt", auto)
	own := filepath.Join(r.d.cfg.NodeDir, "worktrees", "ses")
	put(t, own, "mine.txt", "by hand\n")
	r.wantUndone("new.txt", "账单.md")
	r.wantText("账单.md", "口径一\n")
	for name, want := range map[string]string{"账单.md": "口径一\n", "mine.txt": "by hand\n"} {
		if got, err := os.ReadFile(filepath.Join(own, name)); err != nil || string(got) != want {
			t.Fatalf("%s holds %q %v", name, got, err)
		}
	}
	if got := git("status", "--porcelain"); got != "" {
		t.Fatalf("touched the repository: %q", got)
	}

	// Once the directory is gone, there is nothing to see and nothing to undo.
	if err := CleanWorktree(t.Context(), WorktreeRecord{RepoRoot: r.repo, WorktreePath: own, JournalPath: filepath.Join(r.d.cfg.NodeDir, "journal.db")}, true, AnyIgnored); err != nil {
		t.Fatal(err)
	}
	if diff := r.wantFiles(); diff.CanUndo {
		t.Fatal("offers to undo what is gone")
	}
	r.wantRefused("没有可以撤销的改动")
}

// The device keeps its own copy of what a turn left, which is not what the turn began with.
func TestUndoInTheRepositoryOfAProject(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.d.grant = &protocol.WorkspaceGrant{Work: filepath.Dir(r.repo), Checkout: r.repo, Verification: "go-test"}
	r.turn("echo 口径二 > 账单.md", func(p *protocol.DispatchCommandParams) {
		p.ObserveRepo, p.PermissionMode = r.repo, domain.PermDefault
	})
	if refs, err := ListTurnRefs(t.Context(), r.repo, "ses"); err != nil || len(refs) != 3 {
		t.Fatalf("not observed: %v %v", refs, err)
	}
	r.wantUndone("账单.md")
	r.wantText("账单.md", "口径一\n")
}

func sh(t *testing.T, dir, script string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", "-c", script)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v: %s", script, err, out)
	}
}
