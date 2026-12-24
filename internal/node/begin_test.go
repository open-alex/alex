package node

import (
	"os"
	"os/exec"
	"path/filepath"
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
		"its state":    {protocol.MethodNodeGitSnapshot, protocol.NodeGitSnapshotParams{SessionID: "ses_x", Dir: dir}},
		"to undo":      {protocol.MethodNodeGitUndo, protocol.NodeGitUndoParams{SessionID: "ses_x", Dir: dir}},
		"its turns":    {protocol.MethodNodeGitListRefs, protocol.NodeGitListRefsParams{SessionID: "ses_x", Dir: dir}},
		"a turn there": {protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: "cmd_there", SessionID: "ses_there", Harness: domain.HarnessCC, UserPrompt: "干活", CWD: dir}},
	} {
		t.Run(name, func(t *testing.T) {
			_, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'; exec sleep 60`)
			hub.say("cmd")
			hub.event(protocol.EventSessionStarted)
			letGo := holdGit(t)
			hub.send(ask.method, ask.params)
			if msg := hub.reply(hub.stop("ses")); msg.Error != nil {
				t.Error(msg.Error)
			}
			hub.event(protocol.EventSessionError)
			letGo()
		})
	}
}

// What the Hub asks about the same files still happens in the order it asked.
func TestATurnBeginsAfterTheUndoBeforeIt(t *testing.T) {
	dir, _ := repository(t)
	_, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'
printf '{"type":"result","subtype":"success","result":"%s"}\n' "$(cat mine.txt)"`)
	if msg := hub.reply(hub.send(protocol.MethodNodeGitSnapshot, protocol.NodeGitSnapshotParams{SessionID: "ses_x", Dir: dir})); msg.Error != nil {
		t.Fatal(msg.Error)
	}
	put(t, dir, "mine.txt", "two\n")
	letGo := holdGit(t)
	undo := hub.send(protocol.MethodNodeGitUndo, protocol.NodeGitUndoParams{SessionID: "ses_x", Dir: dir, Force: true})
	hub.send(protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: "cmd", SessionID: "ses", Harness: domain.HarnessCC, UserPrompt: "念一遍", CWD: dir})
	time.AfterFunc(300*time.Millisecond, letGo)
	if msg := hub.reply(undo); msg.Error != nil {
		t.Fatal(msg.Error)
	}
	if _, said := hub.event(protocol.EventAssistantMessage); said["text"] != "one" {
		t.Errorf("it read %q", said["text"])
	}
}
