package node

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// holdGit keeps every git from doing anything until the test lets go.
func holdGit(t *testing.T) (letGo func()) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	held := filepath.Join(bin, "held")
	letGo = func() { _ = os.Remove(held) }
	t.Cleanup(letGo)
	for name, text := range map[string]string{held: "", filepath.Join(bin, "git"): "#!/bin/sh\nwhile [ -e " + held + " ]; do sleep 0.05; done\nexec " + real + " \"$@\"\n"} {
		if err := testprog.WriteFile(name, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return letGo
}

// A big repository takes long to look at. A stop has to get past every question
// about one, and past a turn that is only getting ready.
func TestNothingAboutFilesHoldsUpAStop(t *testing.T) {
	dir, _ := repository(t)
	for name, ask := range map[string]struct {
		method string
		params any
	}{
		"where it is":  {protocol.MethodNodeWorkdirInfo, protocol.WorkdirInfo{Dir: dir}},
		"its changes":  {protocol.MethodTurnChanges, protocol.TurnUndoRequest{SessionID: "ses"}},
		"to undo":      {protocol.MethodTurnUndo, protocol.TurnUndoRequest{SessionID: "ses"}},
		"a turn there": {protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: "cmd_there", SessionID: "ses_there", Harness: domain.HarnessCC, UserPrompt: "干活", CWD: dir}},
	} {
		t.Run(name, func(t *testing.T) {
			_, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'; exec sleep 60`)
			hub.send(protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: "cmd", SessionID: "ses", Harness: domain.HarnessCC, UserPrompt: "干活", CWD: dir})
			hub.event(protocol.EventSessionStarted)
			letGo := holdGit(t)
			hub.send(ask.method, ask.params)
			if msg := hub.reply(hub.stop("ses")); msg.Error != nil {
				t.Error(msg.Error)
			}
			letGo() // to see what it leaves takes a look
			hub.event(protocol.EventSessionError)
		})
	}
}

// What the owner says right after he has taken a turn back is about the files as
// they were before it.
func TestATurnBeginsAfterTheUndoBeforeIt(t *testing.T) {
	r, _ := newChangesRig(t)
	r.turn("echo two > mine.txt")
	plan, refused := r.askUndo("")
	if refused != "" {
		t.Fatal(refused)
	}
	under := make(chan struct{})
	once := sync.OnceFunc(func() { close(under); time.Sleep(3 * enterPause) })
	r.d.onUndo = func(string, int) error { once(); return nil }
	undo := r.send(protocol.MethodTurnUndo, protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
	<-under
	r.begin("cat mine.txt > read.txt", func(p *protocol.DispatchCommandParams) { p.SessionID = "ses_next" })
	if msg := r.reply(undo); msg.Error != nil {
		t.Fatal(msg.Error)
	}
	if kind, end := r.event(protocol.EventSessionCompleted, protocol.EventSessionError); kind != protocol.EventSessionCompleted {
		t.Fatalf("the turn failed: %v", end)
	}
	r.wantText("read.txt", "one\n")
}

func TestCopyProbeDistinguishesUntrackedFiles(t *testing.T) {
	dir, git := repository(t)
	check := func(want string) {
		t.Helper()
		got, err := lookAtDir(t.Context())(protocol.WorkdirInfo{Dir: dir, CheckCopy: true})
		if err != nil || got.(protocol.WorkdirInfo).CopyState != want {
			t.Fatalf("status %q: got %+v %v, want %s", git("status", "--porcelain"), got, err, want)
		}
	}
	check("clean")
	put(t, dir, "new\n M mine.txt", "prototype")
	writeTreeFile(t, filepath.Join(dir, "sketches", "drawing.txt"), "in progress")
	check("untracked")
	git("add", "sketches")
	check("dirty")
	git("reset", "-q", "HEAD", "--", "sketches")
	put(t, dir, "mine.txt", "revised")
	check("dirty")
	git("add", "mine.txt")
	check("dirty")
	git("restore", "--staged", "--worktree", "mine.txt")
	git("mv", "mine.txt", "renamed")
	check("dirty")
	git("mv", "renamed", "mine.txt")
	if err := os.Remove(filepath.Join(dir, "mine.txt")); err != nil {
		t.Fatal(err)
	}
	check("dirty")
	git("restore", "mine.txt")
	git("checkout", "-qb", "side")
	put(t, dir, "mine.txt", "side")
	git("commit", "-qam", "side")
	git("checkout", "-q", "-")
	put(t, dir, "mine.txt", "main")
	git("commit", "-qam", "main")
	if err := exec.CommandContext(t.Context(), "git", "-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "side").Run(); err == nil || git("ls-files", "-u") == "" {
		t.Fatal("missing conflict")
	}
	check("dirty")
}
