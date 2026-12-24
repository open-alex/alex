package adapter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A turn that is held to one tool of Alex starts without any of the executor's
// own, and reads nothing the owner set up for himself. The next one is as usual.
func TestATurnWithOneToolHasNoOther(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	run := func(a protocol.HarnessAdapter, only, resume, log string) string {
		t.Helper()
		_ = os.Remove(log)
		if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses", CWD: t.TempDir(), UserPrompt: "看看", ResumeRef: resume, CleanEnv: os.Environ(),
			PermissionMode: domain.PermBypass, MCPSocketPath: "/tmp/none.sock", OnlyTool: only}); err != nil {
			t.Fatal(err)
		}
		turnEnd(t, a)
		b, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	log := filepath.Join(t.TempDir(), "log")
	claude := NewClaudeAdapter(script(t, `for arg; do echo "[$arg]" >>"`+log+`"; [ "$last" = --mcp-config ] && cat "$arg" >>"`+log+`"; last=$arg; done
echo '{"type":"system","subtype":"init","session_id":"native"}'; echo '{"type":"result","result":"好"}'`), "alex")
	t.Cleanup(func() { _ = claude.Close(context.Background()) })
	got := run(claude, protocol.HistoryTool, "", log)
	for _, want := range []string{"[--tools]\n[]", "[--restricted]", "[--strict-mcp-config]", `"--only","alex_history"`} {
		if !strings.Contains(got, want) {
			t.Errorf("Claude starts without %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "[plan]") || strings.Contains(got, "bypass") { // Claude would only plan to use the tool, and say so
		t.Errorf("Claude starts to make a plan, or without any limit:\n%s", got)
	}
	if strings.Contains(got, "safe-mode") { // it would take the one tool away as well
		t.Errorf("Claude starts without any tool:\n%s", got)
	}
	if got = run(claude, "", "native", log); strings.Contains(got, "--only") || strings.Contains(got, "[--restricted]") {
		t.Errorf("the next turn of Claude is held to it too:\n%s", got)
	}

	codex := NewCodexAdapter(script(t, `echo "$*" >>"`+log+`"
if [ "$1" = mcp ]; then echo '[{"name":"alex"},{"name":"notes","enabled":true},{"name":"my mail.v2","enabled":true}]'; exit; fi
while read -r line; do echo "$line" >>"`+log+`"; case "$line" in
*thread/start*|*thread/resume*) echo '{"id":2,"result":{"thread":{"id":"native"}}}' ;;
*turn/start*) echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"好"}}}'
	echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}' ;;
esac; done`), "alex")
	t.Cleanup(func() { _ = codex.Close(context.Background()) })
	got = run(codex, protocol.HistoryTool, "", log)
	for _, want := range []string{"features.shell_tool=false", `web_search="disabled"`, "features.multi_agent=false", `"--only","alex_history"`, `"approvalPolicy":"never"`, `"sandbox":"read-only"`,
		// What the owner connected himself runs outside of the sandbox. Plugins bring more of it.
		"mcp list --json -c features.apps=false", "features.plugins=false", "features.view_image=false", `-c mcp_servers={"notes"={enabled=false},"my mail.v2"={enabled=false}}`} {
		if !strings.Contains(got, want) {
			t.Errorf("Codex starts without %q:\n%s", want, got)
		}
	}
	if got = run(codex, "", "native", log); strings.Contains(got, "--only") || strings.Contains(got, "shell_tool") || !strings.Contains(got, "thread/resume") {
		t.Errorf("the next turn of Codex is held to it too:\n%s", got)
	}

	for _, says := range []string{"exit 1", "echo no servers", "echo '{}'"} { // then nobody knows what the turn could reach
		blind := NewCodexAdapter(script(t, `echo "$*" >"`+log+`"; `+says), "alex")
		t.Cleanup(func() { _ = blind.Close(context.Background()) })
		err := blind.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses", CWD: t.TempDir(), UserPrompt: "看看", CleanEnv: os.Environ(), OnlyTool: protocol.HistoryTool})
		if b, _ := os.ReadFile(log); err == nil || strings.Contains(string(b), "app-server") {
			t.Errorf("%s: Codex runs all the same: %v, %s", says, err, b)
		}
	}
}

// Codex lets a single program write to a thread. The one with every tool has to
// be gone before the one with a single tool goes on, and the other way round.
func TestCodexMakesWayForATurnWithOneTool(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	lock := filepath.Join(dir, "writer")
	a := NewCodexAdapter(script(t, `[ "$1" = mcp ] && echo '[]' && exit
trap 'sleep 0.4; rm -rf "`+lock+`"; exit' TERM INT
while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*|*thread/resume*) if mkdir "`+lock+`"; then echo '{"id":'$id',"result":{"thread":{"id":"native"}}}'
	else echo '{"id":'$id',"error":{"message":"thread native already has an active writer"}}'; fi ;;
*turn/start*) echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"好"}}}'
	echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}' ;;
esac; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	for i, only := range []string{"", protocol.MeetTool, ""} {
		req := protocol.AdapterStartRequest{SessionID: "ses", CWD: dir, UserPrompt: "写草稿", CleanEnv: os.Environ(), OnlyTool: only}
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
}
