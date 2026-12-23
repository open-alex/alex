package adapter

import (
	"context"
	"encoding/json"
	"fmt"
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

// asking is a Codex that wants to change a file, run a command and reach a
// server, one after the other. It goes on whatever the answers are, and keeps
// what it was told in a file.
func asking(t *testing.T, req protocol.AdapterStartRequest, approve bool) (heard []map[string]any, asked []protocol.AdapterEvent, ended map[string]string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "heard")
	a := NewCodexAdapter(script(t, `hear() { read -r line; printf '%s\n' "$line" >>"`+log+`"; }
step() { case "$line" in *accept*) echo completed ;; *) echo declined ;; esac; }
hear; hear; echo '{"id":2,"result":{"thread":{"id":"native"}}}'
hear; echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
change='"id":"i1","type":"fileChange","changes":[{"path":"/work/a.txt","kind":{"type":"update","move_path":null},"diff":"-old\n+new"},{"path":"/work/b.txt","kind":{"type":"delete"},"diff":"gone"}]'
printf '%s\n' '{"method":"item/started","params":{"item":{'"$change"',"status":"inProgress"}}}'
echo '{"id":91,"method":"item/fileChange/requestApproval","params":{"itemId":"i1","reason":null}}'
hear; printf '%s\n' '{"method":"item/completed","params":{"item":{'"$change"',"status":"'$(step)'"}}}'
echo '{"method":"item/started","params":{"item":{"id":"i2","type":"commandExecution","command":"make","status":"inProgress"}}}'
echo '{"id":92,"method":"item/commandExecution/requestApproval","params":{"itemId":"i2","command":"make"}}'
hear; echo '{"method":"item/completed","params":{"item":{"id":"i2","type":"commandExecution","command":"make","status":"'$(step)'"}}}'
echo '{"id":93,"method":"item/permissions/requestApproval","params":{"itemId":"i3","permissions":{"network":{"enabled":true},"fileSystem":null}}}'; hear
echo '{"id":94,"method":"mcpServer/elicitation/request","params":{"serverName":"mail","mode":"form","message":"Send it?"}}'; hear
echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"完成"}}}'; `+codexDone+`; read -r end`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	req.SessionID, req.CWD, req.UserPrompt = "ses", t.TempDir(), "干活"
	if err := a.StartOrResume(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	ended = map[string]string{}
	for limit := time.After(stopLimit); ended["turn"] == ""; {
		select {
		case ev := <-a.Events():
			switch ev.Kind {
			case "approval":
				asked = append(asked, ev)
				if err := a.ResolveApproval(t.Context(), "ses", ev.ApprovalID, approve); err != nil {
					t.Fatal(err)
				}
			case "tool_completed":
				ended[ev.ToolCallID] = ev.ToolStatus
			case "error", "completed":
				ended["turn"] = ev.Kind
			}
		case <-limit:
			t.Fatal("the turn never ended")
		}
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(raw)) {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatal(err)
		}
		heard = append(heard, msg)
	}
	return heard, asked, ended
}

// A Codex that was handed a turn may change nothing by itself. What the owner
// refuses is not done, and the rest of the turn goes on.
func TestCodexAsksFirst(t *testing.T) {
	t.Parallel()
	for _, mode := range []domain.PermissionMode{domain.PermDefault, domain.PermAcceptEdits} {
		for _, resume := range []string{"", "native"} {
			for _, approve := range []bool{true, false} {
				t.Run(fmt.Sprint(mode, resume, approve), func(t *testing.T) {
					t.Parallel()
					heard, asked, ended := asking(t, protocol.AdapterStartRequest{AskFirst: true, ChatNetwork: true, PermissionMode: mode, ScopeRoots: []string{"/work"}, ResumeRef: resume}, approve)
					thread, _ := heard[1]["params"].(map[string]any)
					turn, _ := heard[2]["params"].(map[string]any)
					if thread["sandbox"] != "read-only" || thread["approvalPolicy"] != "on-request" || thread["approvalsReviewer"] != "user" {
						t.Errorf("opened with %v", thread)
					}
					if fmt.Sprint(turn["sandboxPolicy"]) != "map[networkAccess:false type:readOnly]" || turn["approvalPolicy"] != "on-request" || turn["approvalsReviewer"] != "user" {
						t.Errorf("began with %v", turn)
					}
					want := []string{"map[decision:accept]", "map[decision:accept]", "map[permissions:map[network:map[enabled:true]] scope:turn]", "map[action:accept content:map[]]"}
					status := "ok"
					if !approve {
						want, status = []string{"map[decision:decline]", "map[decision:decline]", "map[permissions:map[] scope:turn]", "map[action:decline content:<nil>]"}, "denied"
					}
					for i, w := range want {
						if got := fmt.Sprint(heard[3+i]["result"]); got != w || heard[3+i]["id"] != float64(91+i) {
							t.Errorf("answer %d is %v: %s, want %s", i, heard[3+i]["id"], got, w)
						}
					}
					if ended["i1"] != status || ended["i2"] != status || ended["turn"] != "completed" {
						t.Errorf("the steps ended as %v", ended)
					}
					// The request does not say which files are to be changed, and how.
					for _, part := range []string{"file_change", `/work/a.txt`, `update /work/a.txt\n-old\n+new`, `delete /work/b.txt`} {
						if !strings.Contains(asked[0].ApprovalBody, part) {
							t.Errorf("the owner is not told %q: %s", part, asked[0].ApprovalBody)
						}
					}
				})
			}
		}
	}
	grant := protocol.AdapterStartRequest{AskFirst: true, ChatNetwork: true, ScopeRoots: []string{"/work"}, Grant: &protocol.WorkspaceGrant{Work: "/work", Scratch: "/scratch", Loopback: true, ChatNetwork: true}}
	if args := strings.Join(codexGrantArgs(grant), " "); strings.Contains(args, `"write"`) || strings.Contains(args, "enabled = true") || !strings.Contains(args, `"/work" = "read"`) {
		t.Errorf("on a limited device it may write: %s", args)
	}
}

// In a conversation the owner began with Codex, or moved there, it works in its
// directory without asking, as before.
func TestCodexWorksFreelyInItsDirectoryWhenChosen(t *testing.T) {
	t.Parallel()
	heard, _, _ := asking(t, protocol.AdapterStartRequest{PermissionMode: domain.PermDefault, ScopeRoots: []string{"/work"}}, true)
	thread, _ := heard[1]["params"].(map[string]any)
	turn, _ := heard[2]["params"].(map[string]any)
	if thread["sandbox"] != "workspace-write" || thread["approvalPolicy"] != "on-request" || thread["approvalsReviewer"] != nil ||
		fmt.Sprint(turn["sandboxPolicy"]) != "map[networkAccess:false type:workspaceWrite writableRoots:[/work]]" || turn["approvalPolicy"] != nil {
		t.Fatalf("%v\n%v", thread, turn)
	}
}
