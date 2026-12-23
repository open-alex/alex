package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Only a turn the owner can answer is started with the tool that asks. The
// others keep refusing by themselves, and a one-shot answer has no tools at all.
func TestOnlySomeClaudeTurnsAsk(t *testing.T) {
	t.Parallel()
	grant := func() *protocol.WorkspaceGrant {
		return &protocol.WorkspaceGrant{Work: t.TempDir(), Scratch: t.TempDir()}
	}
	for name, tc := range map[string]struct {
		req  protocol.AdapterStartRequest
		asks bool
	}{
		"no mode":        {protocol.AdapterStartRequest{}, true},
		"default":        {protocol.AdapterStartRequest{PermissionMode: domain.PermDefault}, true},
		"accept edits":   {protocol.AdapterStartRequest{PermissionMode: domain.PermAcceptEdits}, true},
		"read-only":      {protocol.AdapterStartRequest{PermissionMode: domain.PermPlan}, false},
		"bypass":         {protocol.AdapterStartRequest{PermissionMode: domain.PermBypass}, false},
		"granted device": {protocol.AdapterStartRequest{Grant: grant()}, false},
		"one shot":       {protocol.AdapterStartRequest{OneShot: true}, false},
		"sorting words":  {protocol.AdapterStartRequest{OneShot: true, PermissionMode: domain.PermPlan, Grant: grant()}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			said := filepath.Join(t.TempDir(), "said")
			a := NewClaudeAdapter(script(t, `echo "$*" >"`+said+`"
while [ $# -gt 0 ]; do [ "$1" = --mcp-config ] && cat "$2" >>"`+said+`"; shift; done
echo '{"type":"result","result":"完成"}'`), "/opt/alex")
			t.Cleanup(func() { _ = a.Close(t.Context()) })
			tc.req.SessionID, tc.req.CWD, tc.req.MCPSocketPath, tc.req.CleanEnv = "ses", t.TempDir(), "/tmp/turn.sock", os.Environ()
			if err := a.StartOrResume(t.Context(), tc.req); err != nil {
				t.Fatal(err)
			}
			if _, end := turnEnd(t, a); end.Kind != "completed" {
				t.Fatal(end.ErrorMessage)
			}
			b, err := os.ReadFile(said)
			if err != nil {
				t.Fatal(err)
			}
			args, config, _ := strings.Cut(string(b), "\n")
			if got := strings.Contains(args, "--permission-prompt-tool mcp__owner__approve --disallowedTools AskUserQuestion,EnterPlanMode,ExitPlanMode"); got != tc.asks {
				t.Errorf("asks = %v: %s", got, args)
			}
			var cfg struct {
				Servers map[string]struct {
					Args    []string
					Timeout time.Duration
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal([]byte(config), &cfg); err != nil {
				t.Fatal(err)
			}
			owner, offered := cfg.Servers["owner"]
			if offered != tc.asks {
				t.Errorf("servers %v", cfg.Servers)
			}
			if tc.asks && (owner.Args[len(owner.Args)-1] != "--ask" || owner.Timeout*time.Millisecond <= 12*time.Hour) {
				t.Errorf("the request would not outlast its deadline: %+v", owner)
			}
		})
	}
}

func TestWhatClaudeAsksForAndWhatItIsTold(t *testing.T) {
	t.Parallel()
	left := filepath.Join(t.TempDir(), "left")
	a := NewClaudeAdapter(script(t, `trap 'sleep 0.5; echo x >"`+left+`"; exit 130' INT
echo '{"type":"system","subtype":"init","session_id":"native"}'; while :; do sleep 0.1; done`), "")
	t.Cleanup(func() { _ = a.Close(t.Context()) })
	startTurn(t, t.Context(), a, "")
	if ev := <-a.Events(); ev.Kind != "started" {
		t.Fatalf("%+v", ev)
	}
	told := make(chan string, 1)
	ask := func(request string) {
		go func() { told <- string(a.Ask("ses", "/work", json.RawMessage(request))) }()
	}
	answer := func() string {
		t.Helper()
		select {
		case got := <-told:
			return got
		case <-time.After(stopLimit):
			t.Fatal("Claude is still waiting")
			return ""
		}
	}

	ask(`{"tool_name":"Bash","input":{"command":"go test ./...","description":"跑测试"}}`)
	ev := <-a.Events()
	if ev.Kind != "approval" || ev.ApprovalBody != `{"args":{"command":"go test ./...","description":"跑测试"},"start_dir":"/work","tool":"Bash"}` {
		t.Fatalf("shown to the owner: %+v", ev)
	}
	if strings.HasPrefix(string(ev.ApprovalID), "ask_") {
		t.Fatal("the Hub would take it for a request of its own tools and never send the answer")
	}
	if a.ResolveApproval(t.Context(), "other", ev.ApprovalID, true) == nil {
		t.Fatal("another conversation answered for this one")
	}
	if err := a.ResolveApproval(t.Context(), "ses", ev.ApprovalID, true); err != nil {
		t.Fatal(err)
	}
	if got := answer(); got != `{"behavior":"allow","updatedInput":{}}` {
		t.Fatal(got)
	}

	ask(`{"tool_name":"Write","input":{"file_path":"/work/a.txt","content":"1"}}`)
	ev = <-a.Events()
	if ev.ApprovalBody != `{"args":{"file_path":"/work/a.txt","content":"1"},"start_dir":"/work","tool":"Write"}` {
		t.Fatalf("shown to the owner: %s", ev.ApprovalBody)
	}
	if err := a.ResolveApproval(t.Context(), "ses", ev.ApprovalID, false); err != nil {
		t.Fatal(err)
	}
	if got := answer(); !strings.HasPrefix(got, `{"behavior":"deny","message":"本人没有同意`) {
		t.Fatal(got)
	}

	ask(`{"tool_name":"Bash","input":{"command":"make"}}`)
	ev = <-a.Events()
	stop(t, a)
	if a.ResolveApproval(t.Context(), "ses", ev.ApprovalID, true) == nil {
		t.Fatal("an approval was accepted after the stop")
	}
	ask(`{"tool_name":"Bash","input":{"command":"make install"}}`) // while it is leaving
	if got := answer(); !strings.HasPrefix(got, `{"behavior":"deny"`) {
		t.Fatal(got)
	}
	// Told any earlier, Claude would write that the owner refused, and finish.
	if size(left) == 0 {
		t.Fatal("Claude was answered while it was still leaving")
	}
	if got := answer(); !strings.HasPrefix(got, `{"behavior":"deny"`) {
		t.Fatal(got)
	}
	if end := <-a.Events(); end.Kind != "error" {
		t.Fatalf("the owner was asked although the turn had been stopped: %+v", end)
	}
	if got := string(a.Ask("ses", "/work", json.RawMessage(`{"tool_name":"Bash","input":{"command":"make"}}`))); !strings.HasPrefix(got, `{"behavior":"deny"`) {
		t.Fatal(got)
	}
	expectNoMore(t, a)
}

// A step nobody agreed to never ran. Claude reports it as an error, in words
// that are meant for the model.
func TestAStepTheOwnerRefusedIsNoError(t *testing.T) {
	t.Parallel()
	model := `The user doesn't want to proceed with this tool use. STOP what you are doing.`
	step := func(id string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"Bash","input":{"command":"make"}}]}}`
	}
	result := func(id string) string {
		return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","is_error":true,"content":"` + model + `"}]}}`
	}
	answered := filepath.Join(t.TempDir(), "answered")
	a := NewClaudeAdapter(script(t, `trap 'echo "$held"; exit 130' INT
held='`+strings.ReplaceAll(result("toolu_held"), "'", `'"'"'`)+`'
echo '`+step("toolu_no")+`'
while [ ! -e "`+answered+`" ]; do sleep 0.05; done
echo '`+strings.ReplaceAll(result("toolu_no"), "'", `'"'"'`)+`'
echo '`+strings.ReplaceAll(result("toolu_broke"), "'", `'"'"'`)+`'
echo '`+step("toolu_held")+`'
while :; do sleep 0.05; done`), "")
	t.Cleanup(func() { _ = a.Close(t.Context()) })
	startTurn(t, t.Context(), a, "")
	next := func(kind string) protocol.AdapterEvent {
		t.Helper()
		for {
			select {
			case ev := <-a.Events():
				if ev.Kind == kind {
					return ev
				}
			case <-time.After(stopLimit):
				t.Fatal("no " + kind)
			}
		}
	}
	ask := func(id string) domain.ApprovalID {
		go a.Ask("ses", "/work", json.RawMessage(`{"tool_name":"Bash","tool_use_id":"`+id+`","input":{"command":"make"}}`))
		return next("approval").ApprovalID
	}
	if err := a.ResolveApproval(t.Context(), "ses", ask("toolu_no"), false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(answered, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ev := next("tool_completed"); ev.ToolCallID != "toolu_no" || ev.ToolStatus != "denied" || ev.ToolOutput != "" {
		t.Fatalf("%+v", ev)
	}
	if ev := next("tool_completed"); ev.ToolStatus != "error" || ev.ToolOutput != model {
		t.Fatalf("a step that did fail: %+v", ev)
	}
	next("tool_started")
	ask("toolu_held")
	stop(t, a)
	if ev := next("tool_completed"); ev.ToolCallID != "toolu_held" || ev.ToolStatus != "interrupted" || ev.ToolOutput != "" {
		t.Fatalf("%+v", ev)
	}
}
