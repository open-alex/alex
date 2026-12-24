package adapter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// steerable is a Codex that has written its answer and then does as told when
// more words come in.
func steerable(t *testing.T, onSteer string) *CodexAdapter {
	t.Helper()
	a := NewCodexAdapter(script(t, `while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*) echo '{"id":'$id',"result":{"thread":{"id":"native"}}}' ;;
*turn/start*) echo '{"id":'$id',"result":{"turn":{"id":"tu"}}}'
	echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"写好的回答"}}}' ;;
*turn/steer*) `+onSteer+` ;;
esac; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "")
	for limit := time.After(stopLimit); ; {
		select {
		case ev := <-a.Events():
			if ev.Kind == "delta" {
				return a
			}
		case <-limit:
			t.Fatal("no answer")
		}
	}
}

const codexDone = `echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}'`

// Codex refuses words that come after it has finished. That used to fail the
// whole turn, and with it the answer it had already written.
func TestCodexKeepsItsAnswerWhenItRefusesMoreWords(t *testing.T) {
	t.Parallel()
	a := steerable(t, `echo '{"id":'$id',"error":{"code":-32600,"message":"no active turn to steer"}}'; `+codexDone)
	if err := a.Steer(t.Context(), "ses", "再加一个日期"); err == nil || !strings.Contains(err.Error(), "no active turn to steer") {
		t.Errorf("the refusal was kept back: %v", err)
	}
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "写好的回答" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}
	expectNoMore(t, a)
}

// Only an answer from Codex tells whether it took the words in.
func TestCodexWordsCountOnceItHasAnswered(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer string
		taken  bool
	}{
		"taken":         {`sleep 0.3; echo '{"id":'$id',"result":{"turnId":"tu"}}'; ` + codexDone, true},
		"gone meantime": {`exit 0`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := steerable(t, tc.answer)
			begun := time.Now()
			err := a.Steer(t.Context(), "ses", "再加一个日期")
			if (err == nil) != tc.taken || tc.taken && time.Since(begun) < 300*time.Millisecond {
				t.Fatalf("after %s: %v", time.Since(begun), err)
			}
		})
	}
}

// Words can come before Codex has named the turn. They are refused, not lost.
func TestCodexRefusesWordsBeforeTheTurnHasAName(t *testing.T) {
	t.Parallel()
	a := NewCodexAdapter(script(t, `read -r init; read -r thread; echo '{"id":2,"result":{"thread":{"id":"native"}}}'
read -r turn; sleep 1; echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"完成"}}}'; `+codexDone+`; read -r end`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "")
	for ev := range a.Events() {
		if ev.Kind == "started" {
			break
		}
	}
	if err := a.Steer(t.Context(), "ses", "再加一个日期"); err == nil {
		t.Fatal("words nobody read were reported as taken in")
	}
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "完成" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}
}

// Codex keeps the tools of a server to itself until the model looks for one by
// name, and nobody looks for "alex_owner_request" to be reminded in a minute.
func TestCodexShowsAlexToolsFromTheStart(t *testing.T) {
	t.Parallel()
	const full = `"config":{"mcp_servers.alex.omit_tools_from":["deferred"]}`
	for _, tc := range []struct {
		method, resume, shim string
	}{
		{"thread/start", "", "alex"},
		{"thread/resume", "native", "alex"},
		{"thread/start", "", ""}, // Codex refuses a server it cannot start
	} {
		heard := filepath.Join(t.TempDir(), "heard")
		a := NewCodexAdapter(script(t, `while read -r line; do
case "$line" in *'"`+tc.method+`"'*) printf '%s' "$line" > "`+heard+`"; exit ;; esac; done`), tc.shim)
		if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses", CWD: t.TempDir(), UserPrompt: "一分钟后叫我", ResumeRef: tc.resume, MCPSocketPath: "mcp.sock", CleanEnv: os.Environ()}); err != nil {
			t.Fatal(err)
		}
		turnEnd(t, a)
		got, err := os.ReadFile(heard)
		if err != nil || strings.Contains(string(got), full) != (tc.shim != "") {
			t.Errorf("%s with %q: %s %v", tc.method, tc.shim, got, err)
		}
		_ = a.Close(context.Background())
	}
}

// A turn may do less than the one before, as when Alex wakes up to say something,
// and the next one as much as ever. The commands Codex has left running in the
// background go on all the while: they are its program's, and it stays the same.
// Only a program that was confined when it started has to make way for a turn that
// may do more, and Codex refuses the thread while the old one still has it open.
func TestCodexKeepsItsCommandsWhenATurnMayDoLess(t *testing.T) {
	t.Parallel()
	const reads, writes = `{"networkAccess":false,"type":"readOnly"}`, `{"networkAccess":true,"type":"workspaceWrite","writableRoots":["/work"]}`
	chat := protocol.AdapterStartRequest{PermissionMode: domain.PermDefault, ChatNetwork: true, ScopeRoots: []string{"/work"}}
	woken := protocol.AdapterStartRequest{PermissionMode: domain.PermPlan, ScopeRoots: []string{"/work"}}
	free := protocol.AdapterStartRequest{PermissionMode: domain.PermBypass, ScopeRoots: []string{"/work"}}
	for name, tc := range map[string]struct {
		grant    *protocol.WorkspaceGrant
		turns    []protocol.AdapterStartRequest
		rights   []string
		programs int
	}{
		"ordinary":              {nil, []protocol.AdapterStartRequest{chat, woken, chat, free, woken}, []string{writes, reads, writes, `{"type":"dangerFullAccess"}`, reads}, 1},
		"confined":              {&protocol.WorkspaceGrant{Work: "/work", Scratch: "/scratch", ChatNetwork: true}, []protocol.AdapterStartRequest{chat, woken, chat}, []string{`"alex-workspace"`, `"alex-reading"`, `"alex-workspace"`}, 1},
		"confined, woken first": {&protocol.WorkspaceGrant{Work: "/work", Scratch: "/scratch", ChatNetwork: true}, []protocol.AdapterStartRequest{woken, chat, woken}, []string{`"alex-reading"`, `"alex-workspace"`, `"alex-reading"`}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			lock, heard, starts, still, pid := filepath.Join(dir, "writer"), filepath.Join(dir, "heard"), filepath.Join(dir, "starts"), filepath.Join(dir, "still"), filepath.Join(dir, "pid")
			killLater(t, pid)
			a := NewCodexAdapter(script(t, `echo x >>"`+starts+`"; trap 'rm -rf "`+lock+`"; exit' TERM
while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*|*thread/resume*) if mkdir "`+lock+`"; then echo '{"id":'$id',"result":{"thread":{"id":"native"}}}'
	else echo '{"id":'$id',"error":{"message":"thread native already has an active writer"}}'; fi ;;
*turn/start*) printf '%s\n' "$line" >>"`+heard+`"
	[ -e "`+pid+`" ] || { sh -c '`+writing(still)+`' >/dev/null 2>&1 & echo $! >"`+pid+`"; }
	echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"好"}}}'
	`+codexDone+` ;;
esac; done`), "")
			t.Cleanup(func() { _ = a.Close(context.Background()) })
			for i, req := range tc.turns {
				req.SessionID, req.CWD, req.UserPrompt, req.CleanEnv, req.Grant = "ses", dir, "干活", os.Environ(), tc.grant
				if i > 0 {
					req.ResumeRef = "native"
				}
				if err := a.StartOrResume(t.Context(), req); err != nil {
					t.Fatal(err)
				}
				if _, end := turnEnd(t, a); end.Kind != "completed" {
					t.Fatalf("turn %d: %+v", i, end)
				}
			}
			if n := size(starts) / 2; n != int64(tc.programs) {
				t.Fatalf("%d programs", n)
			}
			if tc.programs == 1 {
				waitWriting(t, still) // a busy machine may give it no turn for a while
			}
			raw, err := os.ReadFile(heard)
			if err != nil {
				t.Fatal(err)
			}
			for i, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if !strings.Contains(line, `:`+tc.rights[i]) {
					t.Errorf("turn %d may do something else than %s: %s", i, tc.rights[i], line)
				}
				if free := tc.rights[i] == `{"type":"dangerFullAccess"}`; strings.Contains(line, `"approvalPolicy":"never"`) != free {
					t.Errorf("turn %d asks when it should not, or does not when it should: %s", i, line)
				}
			}
		})
	}
}
