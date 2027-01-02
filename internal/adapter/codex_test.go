package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

// Codex looks at a picture by itself, and is told where any other file is.
func TestCodexHearsWordsWithTheirFiles(t *testing.T) {
	t.Parallel()
	log := filepath.Join(t.TempDir(), "heard")
	a := steerable(t, `printf '%s\n' "$line" >"`+log+`"; echo '{"id":'$id',"result":{"turnId":"tu"}}'`)
	if err := a.Steer(t.Context(), "ses", "照这张图改",
		protocol.StagedAttachment{Name: "image.png", ContentType: "image/png", LocalPath: "/stage/image.png"},
		protocol.StagedAttachment{Name: "a.txt", ContentType: "text/plain", LocalPath: "/stage/a.txt"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	var sent struct {
		Params struct {
			ExpectedTurnID string `json:"expectedTurnId"`
			Input          []struct{ Type, Text, Path string }
		}
	}
	if err = errors.Join(err, json.Unmarshal(raw, &sent)); err != nil {
		t.Fatal(err)
	}
	in := sent.Params.Input
	if sent.Params.ExpectedTurnID != "tu" || len(in) != 2 || !strings.HasPrefix(in[0].Text, "照这张图改") || !strings.Contains(in[0].Text, "/stage/a.txt") || in[1].Type != "localImage" || in[1].Path != "/stage/image.png" {
		t.Fatalf("heard %s", raw)
	}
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
	// With a refusal it hears what that means, too: see refusal_test.go.
	a := NewCodexAdapter(script(t, `hear() { while read -r line; do case "$line" in
*turn/steer*) printf '{"id":%s,"result":{"turnId":"tu"}}\n' "$(expr "$line" : '.*"id":\([0-9]*\)')" ;;
*) printf '%s\n' "$line" >>"`+log+`"; return ;;
esac; done; }
step() { case "$line" in *accept*) echo completed ;; *) echo declined ;; esac; }
hear; hear; echo '{"id":2,"result":{"thread":{"id":"native"},"approvalsReviewer":"auto_review"}}'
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

// Where the owner is asked first, Codex may change nothing by itself. What he
// refuses is not done, and the rest of the turn goes on.
func TestCodexAsksFirst(t *testing.T) {
	t.Parallel()
	for _, mode := range []domain.PermissionMode{domain.PermDefault, ""} {
		for _, resume := range []string{"", "native"} {
			for _, approve := range []bool{true, false} {
				t.Run(fmt.Sprint(mode, resume, approve), func(t *testing.T) {
					t.Parallel()
					heard, asked, ended := asking(t, protocol.AdapterStartRequest{ChatNetwork: true, PermissionMode: mode, ScopeRoots: []string{"/work"}, ResumeRef: resume}, approve)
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
}

// In auto it works in its directory by itself.
func TestCodexWorksFreelyInItsDirectoryWhereItMayEdit(t *testing.T) {
	t.Parallel()
	heard, _, _ := asking(t, protocol.AdapterStartRequest{PermissionMode: domain.PermAuto, ScopeRoots: []string{"/work"}}, true)
	thread, _ := heard[1]["params"].(map[string]any)
	turn, _ := heard[2]["params"].(map[string]any)
	if thread["sandbox"] != "workspace-write" || thread["approvalPolicy"] != "on-request" || thread["approvalsReviewer"] != "auto_review" ||
		fmt.Sprint(turn["sandboxPolicy"]) != "map[networkAccess:false type:workspaceWrite writableRoots:[/work]]" || turn["approvalPolicy"] != "on-request" || turn["approvalsReviewer"] != "auto_review" {
		t.Fatalf("%v\n%v", thread, turn)
	}
}

// Alex's data is on another disk, and so is what it gives a turn to write to. Codex 0.180
// runs nothing for a turn that has such a directory through a link.
func TestCodexGetsNoDirectoryThroughALink(t *testing.T) {
	top, err := filepath.EvalSymlinks(t.TempDir())
	real, link := filepath.Join(top, "disk", "work"), filepath.Join(top, "alex", "work")
	if err = errors.Join(err, os.MkdirAll(real, 0o700), os.Symlink("disk", filepath.Dir(link))); err != nil {
		t.Fatal(err)
	}
	req := protocol.AdapterStartRequest{PermissionMode: domain.PermAuto, CWD: link, ScopeRoots: []string{"/work", link}}
	buf := &turnBuffer{}
	if err := NewCodexAdapter("", "").startTurn(&codexSession{stdin: buf, threadID: "thread"}, req); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"cwd":"`+real+`"`) { // the one it works in is one of them, whether it is on the list or not
		t.Errorf("%s", buf.String())
	}
	req.Grant = &protocol.WorkspaceGrant{Work: "/work", Scratch: "/scratch"}
	for _, got := range []string{buf.String(), strings.Join(codexGrantArgs(req), " ")} {
		if !strings.Contains(got, `"/work"`) || !strings.Contains(got, `"`+real+`"`) || strings.Contains(got, link) {
			t.Errorf("%s", got)
		}
	}
}

// leading is a Codex whose main turn starts a helper and is over before that.
// What is said and in which order was recorded with codex-cli 0.179.0. then runs
// after the main turn, with the words of the main turn's end in mainEnd.
func leading(t *testing.T, mainEnd, then string) (*CodexAdapter, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "heard")
	a := NewCodexAdapter(script(t, `hear() { read -r line && printf '%s\n' "$line" >>"`+log+`"; }
tell() { printf '%s\n' "$1"; }
hear; hear; tell '{"id":2,"result":{"thread":{"id":"main"}}}'
hear; tell '{"method":"turn/started","params":{"threadId":"main","turn":{"id":"tu"}}}'
tell '{"method":"thread/status/changed","params":{"threadId":"helper","status":{"type":"idle"}}}'
tell '{"method":"item/completed","params":{"threadId":"main","item":{"id":"c1","type":"collabAgentToolCall","tool":"spawnAgent","prompt":"查附录","status":"completed","receiverThreadIds":["helper"],"agentsStates":{"helper":{"status":"pendingInit"}}}}}'
helper() { tell '{"method":"turn/started","params":{"threadId":"helper","turn":{"id":"sub"}}}'; }
helped() { tell '{"method":"item/completed","params":{"threadId":"helper","item":{"type":"agentMessage","text":"帮手的话"}}}'
tell '{"method":"thread/status/changed","params":{"threadId":"helper","status":{"type":"idle"}}}'
tell '{"method":"turn/completed","params":{"threadId":"helper","turn":{"id":"sub","status":"completed"}}}'; }
ask() { tell '{"id":91,"method":"item/commandExecution/requestApproval","params":{"threadId":"helper","turnId":"sub","itemId":"i1","command":"touch appendix.md"}}'; hear; }
over() { tell '{"method":"item/completed","params":{"threadId":"main","item":{"type":"agentMessage","text":"手册写好了"}}}'
tell '{"method":"turn/completed","params":{"threadId":"main","turn":{"id":"tu",'"$1"'}}}'; }
`+strings.ReplaceAll(then, "over", "over '"+mainEnd+"'")), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "")
	return a, log
}

func nextOf(t *testing.T, a protocol.HarnessAdapter, kinds ...string) protocol.AdapterEvent {
	t.Helper()
	for limit := time.After(stopLimit); ; {
		select {
		case ev := <-a.Events():
			if slices.Contains(kinds, ev.Kind) {
				return ev
			}
		case <-limit:
			t.Fatalf("no %v", kinds)
		}
	}
}

// answered expects the answer of the main turn, although a helper is at work.
func answered(t *testing.T, a *CodexAdapter) {
	t.Helper()
	if ev := nextOf(t, a, "message", "approval", "activity", "completed", "error"); ev.Kind != "message" || ev.Text != "手册写好了" {
		t.Fatalf("%s %q came before the answer", ev.Kind, ev.Text+ev.ErrorMessage)
	}
}

// The main turn has written its answer while a helper is still at work and is
// yet to ask for something. The answer is there at once, and the turn is over
// when all of it is.
func TestCodexIsDoneWhenItsHelpersAre(t *testing.T) {
	t.Parallel()
	a, log := leading(t, `"status":"completed"`, `helper; over; sleep 0.3; ask; helped; read -r end`)
	answered(t, a)
	ask := nextOf(t, a, "message", "approval", "completed", "error")
	if ask.Kind != "approval" {
		t.Fatalf("reported %s before the helper was done", ask.Kind)
	}
	if err := a.ResolveApproval(t.Context(), "ses", ask.ApprovalID, true); err != nil {
		t.Fatal(err)
	}
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}
	if raw, _ := os.ReadFile(log); !strings.Contains(string(raw), `"decision":"accept"`) {
		t.Errorf("the helper did not hear the answer: %s", raw)
	}
	expectNoMore(t, a)
}

// Stop has to reach a helper as well. The answer that was written stays.
func TestCodexHelperCanBeStopped(t *testing.T) {
	t.Parallel()
	alive := filepath.Join(t.TempDir(), "alive")
	a, _ := leading(t, `"status":"completed"`, `sh -c '`+writing(alive)+`' & helper; over; sleep 0.2; ask; wait`)
	answered(t, a)
	nextOf(t, a, "approval")
	begun := time.Now()
	stop(t, a)
	text, end := turnEnd(t, a)
	if end.Kind != "error" || text != "" || time.Since(begun) > 10*time.Second {
		t.Errorf("after %s the turn ended with %q and %+v", time.Since(begun), text, end)
	}
	if grows(alive) {
		t.Error("the helper is still at it")
	}
}

// The device loses Codex while a helper is at work. The answer was out already.
func TestCodexIsLostWithAHelperAtWork(t *testing.T) {
	t.Parallel()
	gone := filepath.Join(t.TempDir(), "gone")
	a, _ := leading(t, `"status":"completed"`, `helper; over; until [ -e "`+gone+`" ]; do sleep 0.05; done`)
	answered(t, a)
	if err := os.WriteFile(gone, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if text, end := turnEnd(t, a); end.Kind != "error" || text != "" || end.ErrorMessage != "回答写完了，它的助手还没做完就中断了" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}
	expectNoMore(t, a)
}

// Codex goes on by itself with what its helper found. The turn that ended before
// that is not the end, although the helper is done by then.
func TestCodexGoesOnWithWhatAHelperFound(t *testing.T) {
	t.Parallel()
	a, _ := leading(t, `"status":"completed"`, `helper; over; sleep 0.2
tell '{"method":"turn/started","params":{"threadId":"main","turn":{"id":"tu2"}}}'; helped; sleep 0.3
tell '{"method":"item/completed","params":{"threadId":"main","item":{"type":"agentMessage","text":"附录也核对过了"}}}'
tell '{"method":"turn/completed","params":{"threadId":"main","turn":{"id":"tu2","status":"completed"}}}'; read -r end`)
	answered(t, a)
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "附录也核对过了" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}
	expectNoMore(t, a)
}

// Somebody has to say that a helper did not get through, because the answer was
// written before that. The turn itself is fine.
func TestCodexTellsThatAHelperFailed(t *testing.T) {
	t.Parallel()
	const limit = `"error":{"message":"You have hit your usage limit.","codexErrorInfo":"usageLimitExceeded"}`
	breaks := `tell '{"method":"error","params":{"threadId":"helper","turnId":"sub",` + limit + `,"willRetry":false}}'
tell '{"method":"turn/completed","params":{"threadId":"helper","turn":{"id":"sub","status":"failed",` + limit + `}}}'; read -r end`
	a, _ := leading(t, `"status":"completed"`, `helper; over; sleep 0.2; `+breaks)
	answered(t, a)
	told := nextOf(t, a, "message", "activity", "completed", "error")
	if told.Kind != "activity" || told.ToolKind != protocol.ActivityHelperFailed || told.ErrorClass != domain.ErrQuotaExhaust || told.Text != "You have hit your usage limit." {
		t.Fatalf("%+v", told)
	}
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}
	expectNoMore(t, a)

	// The main turn is still at it. It hears of that itself and can say so.
	a, _ = leading(t, `"status":"completed"`, `helper; `+strings.Replace(breaks, "read -r end", "over; read -r end", 1))
	if ev := nextOf(t, a, "message", "activity", "completed", "error"); ev.Kind != "message" {
		t.Fatalf("%+v", ev)
	}
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}

	// Two that hit the same limit are told of once below an answer. One that hits it
	// later is told of below the next answer.
	starts := func(id string) string {
		return `tell '{"method":"turn/started","params":{"threadId":"` + id + `","turn":{"id":"tu2"}}}'; `
	}
	fails := func(id string) string {
		return `tell '{"method":"turn/completed","params":{"threadId":"` + id + `","turn":{"id":"sub","status":"failed",` + limit + `}}}'; `
	}
	a, _ = leading(t, `"status":"completed"`, `helper; `+starts("second")+starts("third")+`over; `+fails("helper")+fails("second")+starts("main")+`
tell '{"method":"item/completed","params":{"threadId":"main","item":{"type":"agentMessage","text":"附录也核对过了"}}}'
tell '{"method":"turn/completed","params":{"threadId":"main","turn":{"id":"tu2","status":"completed"}}}'; `+fails("third")+`read -r end`)
	answered(t, a)
	for _, want := range []string{"activity", "message", "activity", "completed"} {
		if ev := nextOf(t, a, "message", "activity", "completed", "error"); ev.Kind != want {
			t.Fatalf("%+v instead of %s", ev, want)
		}
	}
}

// After a limit somebody else goes on with the work. A helper must not be at it too.
func TestCodexHelperEndsWithAFailedTurn(t *testing.T) {
	t.Parallel()
	alive := filepath.Join(t.TempDir(), "alive")
	a, _ := leading(t, `"status":"failed","error":{"message":"limit","codexErrorInfo":"usageLimitExceeded"}`, `sh -c '`+writing(alive)+`' & helper; over; wait`)
	if _, end := turnEnd(t, a); end.ErrorClass != domain.ErrQuotaExhaust {
		t.Errorf("the turn ended with %+v", end)
	}
	if grows(alive) {
		t.Error("the helper is still at it")
	}
}

// A helper nobody saw starting asks after the turn was reported as over. There
// is no turn any more that could wait for the owner, so it is turned down.
func TestCodexTurnsDownWhatComesAfterTheEnd(t *testing.T) {
	t.Parallel()
	a, log := leading(t, `"status":"completed"`, `over; sleep 0.3; ask; helped; read -r end`)
	if _, end := turnEnd(t, a); end.Kind != "completed" {
		t.Fatalf("%+v", end)
	}
	for deadline := time.Now().Add(stopLimit); ; time.Sleep(20 * time.Millisecond) {
		if raw, _ := os.ReadFile(log); strings.Contains(string(raw), `"decision":"decline"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the helper still waits for an answer")
		}
	}
	expectNoMore(t, a)
}

// Codex keeps the tools of a server to itself until the model looks for one by
// name, and nobody looks for "alex_owner_request" to be reminded in a minute.
// The question it would put in a window of its own is one that nobody ever sees.
func TestCodexShowsAlexToolsFromTheStart(t *testing.T) {
	t.Parallel()
	const full, quiet = `"mcp_servers.alex.omit_tools_from":["deferred"]`, `"tools.experimental_request_user_input.enabled":false`
	for _, tc := range []struct {
		method, resume, shim string
		ext                  int
	}{
		{"thread/start", "", "alex", 0},
		{"thread/start", "", "alex", 1},
		{"thread/resume", "native", "alex", 1},
		{"thread/start", "", "", 0}, // Codex refuses a server it cannot start
	} {
		heard := filepath.Join(t.TempDir(), "heard")
		a := NewCodexAdapter(script(t, `echo "$@" > "`+heard+`"
while read -r line; do
case "$line" in *'"`+tc.method+`"'*) printf '%s' "$line" >> "`+heard+`"; exit ;; esac; done`), tc.shim)
		if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{ExtRevision: tc.ext, SessionID: "ses", CWD: t.TempDir(), UserPrompt: "一分钟后叫我", ResumeRef: tc.resume, MCPSocketPath: "mcp.sock", CleanEnv: os.Environ()}); err != nil {
			t.Fatal(err)
		}
		turnEnd(t, a)
		got, err := os.ReadFile(heard)
		if strings.Contains(string(got), "mcp_servers.alex_ext.command") != (tc.ext > 0) || strings.Contains(string(got), "--ext") != (tc.ext > 0) || strings.Contains(string(got), "alex_ext.omit_tools_from") {
			t.Errorf("wrong external tools: %s", got)
		}
		if err != nil || strings.Contains(string(got), full) != (tc.shim != "") || !strings.Contains(string(got), quiet) {
			t.Errorf("%s with %q: %s %v", tc.method, tc.shim, got, err)
		}
		_ = a.Close(context.Background())
	}
}

// A turn may do less than the one before, as when Alex wakes up to say something,
// and the next one as much as ever. The commands Codex has left running in the
// background go on all the while: they are its program's, and it stays the same.
// Only a program that began with less has to make way for a turn that may do more:
// it has not said whether it can. Codex refuses the thread while the old one still
// has it open.
func TestCodexKeepsItsCommandsWhenATurnMayDoLess(t *testing.T) {
	t.Parallel()
	const reads, writes = `{"networkAccess":false,"type":"readOnly"}`, `{"networkAccess":true,"type":"workspaceWrite","writableRoots":["/work"]}`
	const asks = `{"networkAccess":false,"type":"readOnly"}`
	chat := protocol.AdapterStartRequest{PermissionMode: domain.PermAuto, ChatNetwork: true, ScopeRoots: []string{"/work"}}
	asked := protocol.AdapterStartRequest{PermissionMode: domain.PermDefault, ChatNetwork: true, ScopeRoots: []string{"/work"}}
	woken := protocol.AdapterStartRequest{PermissionMode: domain.PermPlan, ScopeRoots: []string{"/work"}}
	free := protocol.AdapterStartRequest{PermissionMode: domain.PermBypass, ScopeRoots: []string{"/work"}}
	for name, tc := range map[string]struct {
		grant    *protocol.WorkspaceGrant
		turns    []protocol.AdapterStartRequest
		rights   []string
		programs int
	}{
		"ordinary":              {nil, []protocol.AdapterStartRequest{chat, woken, chat, asked, chat}, []string{writes, reads, writes, asks, writes}, 1},
		"in full":               {nil, []protocol.AdapterStartRequest{free, woken, free}, []string{`{"type":"dangerFullAccess"}`, reads, `{"type":"dangerFullAccess"}`}, 1},
		"woken first":           {nil, []protocol.AdapterStartRequest{woken, chat, woken}, []string{reads, writes, reads}, 2},
		"confined":              {&protocol.WorkspaceGrant{Work: "/work", Scratch: "/scratch", ChatNetwork: true}, []protocol.AdapterStartRequest{chat, woken, chat}, []string{`"alex-workspace"`, `"alex-reading"`, `"alex-workspace"`}, 1},
		"confined, asked":       {&protocol.WorkspaceGrant{Work: "/work", Scratch: "/scratch", ChatNetwork: true}, []protocol.AdapterStartRequest{chat, asked, chat}, []string{`"auto_review"`, `"user"`, `"auto_review"`}, 1},
		"confined, asked first": {&protocol.WorkspaceGrant{Work: "/work", Scratch: "/scratch", ChatNetwork: true}, []protocol.AdapterStartRequest{asked, chat}, []string{`"user"`, `"auto_review"`}, 2},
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
*thread/start*|*thread/resume*) case "$line" in
	*danger-full-access*) says='"approvalPolicy":"never","sandbox":{"type":"dangerFullAccess"}' ;;
	*) says='"approvalPolicy":"on-request","approvalsReviewer":"auto_review","sandbox":{"type":"workspaceWrite"}' ;; esac
	if mkdir "`+lock+`"; then echo '{"id":'$id',"result":{"thread":{"id":"native"},'$says'}}'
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

// Codex waits for the next words with the thread open, and lets no other program write to it.
func TestCodexLetsGoOfAConversation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	lock := filepath.Join(dir, "writer")
	a := NewCodexAdapter(script(t, `trap 'rm -rf "`+lock+`"; exit' TERM
while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*|*thread/resume*) mkdir "`+lock+`" && echo '{"id":'$id',"result":{"thread":{"id":"native"}}}' ;;
*turn/start*) echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"好"}}}'
	`+codexDone+` ;;
esac; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	turn := func(ref string) {
		t.Helper()
		if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses", CWD: dir, UserPrompt: "干活", ResumeRef: ref, CleanEnv: os.Environ()}); err != nil {
			t.Fatal(err)
		}
		if _, end := turnEnd(t, a); end.Kind != "completed" {
			t.Fatalf("%+v", end)
		}
	}
	turn("")
	if _, err := os.Stat(lock); err != nil {
		t.Fatal("it does not keep the thread open, so there is nothing to test")
	}
	for range 2 { // nothing is left to end the second time
		if err := a.Leave(t.Context(), "ses"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(lock); err == nil {
		t.Fatal("the thread is still open")
	}
	turn("native") // and it goes on after the owner is done
}
