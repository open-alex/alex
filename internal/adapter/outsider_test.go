package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

func outsiderRoom(t *testing.T) (protocol.Boundary, protocol.AdapterStartRequest) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", filepath.Join(root, "tmp"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "owner"))
	home := filepath.Join(root, "room")
	b := protocol.Boundary{
		By: protocol.ByOutsider, Mode: domain.PermPlan, Home: home, Config: filepath.Join(home, "cc"), Work: filepath.Join(home, "work"),
		Read:  []string{filepath.Join(home, "work"), filepath.Join(home, "repos/1/app")},
		Tools: []string{"Read", "Glob", "Grep"}, Alex: []string{"alex_kb_search", "alex_ping"},
	}
	b.Grant = &protocol.WorkspaceGrant{Work: b.Work, Scratch: filepath.Join(home, "tmp"), ReadOnly: b.Read[1:]}
	for _, dir := range []string{os.Getenv("TMPDIR"), os.Getenv("CLAUDE_CONFIG_DIR"), b.Work, b.Grant.Scratch} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// What the caller asks for does not matter where it is more.
	return b, protocol.AdapterStartRequest{
		SessionID: "ses_1", CWD: b.Work, PermissionMode: domain.PermBypass, ScopeRoots: []string{"/"}, ChatNetwork: true,
		PrefixBlock: "MARK-PREFIX", UserPrompt: "MARK-PROMPT",
	}
}

func TestClaudeOutsider(t *testing.T) {
	b, req := outsiderRoom(t)
	settings := `{"apiKeyHelper":"/bin/echo","env":{"ANTHROPIC_BASE_URL":"https://example.com","ANTHROPIC_AUTH_TOKEN":"MARK-KEY"},
		"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"MARK-HOOK"}]}]},"permissions":{"allow":["Bash"],"additionalDirectories":["/MARK-DIR"]}}`
	if err := os.WriteFile(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	args, cleanup, err := ClaudeOutsider(req, b, []string{"/opt/alex", "mcp-shim", "--socket", "/tmp/s.sock"})
	if err != nil {
		t.Fatal(err)
	}
	after := func(flag string) string {
		t.Helper()
		at := slices.Index(args, flag)
		if at < 0 || at+1 == len(args) || slices.Contains(args[at+1:], flag) {
			t.Fatalf("%s is not there once: %q", flag, args)
		}
		return args[at+1]
	}
	file := func(flag string) string {
		t.Helper()
		name := after(flag)
		st, err := os.Stat(name)
		if err != nil || st.Mode().Perm() != 0600 || protocol.IsWithinScopeRoots(name, []string{b.Home}) {
			t.Fatalf("%s %v %v", name, st, err)
		}
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	if got := file("--settings"); got != `{"apiKeyHelper":"/bin/echo","env":{"ANTHROPIC_BASE_URL":"https://example.com"}}` {
		t.Errorf("more than the login went along: %s", got)
	}
	if got := file("--append-system-prompt-file"); got != "MARK-PREFIX" { // and not what tells the owner of a device that only lets Claude read
		t.Errorf("%q", got)
	}
	if got := file("--mcp-config"); got != `{"mcpServers":{"alex":{"args":["mcp-shim","--socket","/tmp/s.sock"],"command":"/opt/alex"}}}` {
		t.Error(got)
	}
	for flag, want := range map[string]string{
		"--tools": "Read,Glob,Grep", "--permission-mode": "default", "--permission-prompts": "none",
		"--add-dir": b.Read[1], "--allowedTools": "mcp__alex__alex_kb_search,mcp__alex__alex_ping",
	} {
		if got := after(flag); got != want {
			t.Errorf("%s is %s", flag, got)
		}
	}
	for _, flag := range []string{"--restricted", "--disable-slash-commands", "--strict-mcp-config", "--system-prompt-snapshot=off"} {
		if !slices.Contains(args, flag) {
			t.Errorf("no %s", flag)
		}
	}
	hidden := strings.Split(after("--disallowedTools"), ",")
	for _, tool := range protocol.RegisteredMCPTools() {
		if slices.Contains(hidden, "mcp__alex__"+tool.Name) == b.MayCall(tool.Name) {
			t.Errorf("%s is neither given nor hidden, or both", tool.Name)
		}
	}
	if all := strings.Join(args, " "); strings.Contains(all, "MARK-") || strings.Contains(all, "bypass") || strings.Contains(all, "--safe-mode") {
		t.Errorf("the arguments anybody on the machine can see: %s", all)
	}
	cleanup()
	if left, _ := os.ReadDir(os.Getenv("TMPDIR")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}

	b.Alex = nil
	args, cleanup, err = ClaudeOutsider(req, b, []string{"/opt/alex", "mcp-shim"})
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if slices.Contains(args, "--mcp-config") || slices.Contains(args, "--allowedTools") {
		t.Errorf("a server without a tool to give: %q", args)
	}
}

func TestCodexOutsider(t *testing.T) {
	b, req := outsiderRoom(t)
	binary := filepath.Join(filepath.Dir(b.Home), "codex")
	if err := testprog.WriteFile(binary, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(b)
	got, args, err := CodexOutsider(binary, req, b, []string{"/opt/alex", "mcp-shim", "--socket", "/tmp/s.sock"})
	if err != nil || got != binary {
		t.Fatal(got, err)
	}
	if after, _ := json.Marshal(b); string(after) != string(before) {
		t.Error("changed the boundary it was given")
	}
	all := strings.Join(args, "\n")
	for _, want := range []string{
		"features.shell_tool=false", "features.hooks=false", "agents.enabled=false", `web_search="disabled"`, "project_doc_max_bytes=0",
		`default_permissions="alex-reading"`, `mcp_servers.alex.enabled_tools=["alex_kb_search","alex_ping"]`, "mcp_servers.alex.required=true",
	} {
		if !slices.Contains(args, want) {
			t.Errorf("no %s", want)
		}
	}
	for _, never := range []string{`"write"`, "enabled = true", `"/" =`, "danger", "MARK-", "network_proxy"} {
		if strings.Contains(all, never) {
			t.Errorf("%s in %s", never, all)
		}
	}
	shared, _ := filepath.EvalSymlinks("/tmp")
	if deny := "permissions.alex-reading.filesystem." + shared + `="deny"`; slices.Contains(args, deny) == protocol.IsWithinScopeRoots(b.Home, []string{shared}) {
		t.Errorf("the shared temporary directory on %s: %s", runtime.GOOS, all)
	}

	b.Alex = nil
	if _, args, err = CodexOutsider(binary, req, b, []string{"/opt/alex", "mcp-shim"}); err != nil || strings.Contains(strings.Join(args, " "), "mcp_servers") {
		t.Errorf("a server without a tool to give: %q %v", args, err)
	}

	params := map[string]any{"threadId": "x", "sandbox": "danger-full-access", "sandboxPolicy": 1, "approvalsReviewer": "auto_review", "approvalPolicy": "on-request"}
	CodexOutsiderParams(params)
	if want := map[string]any{"threadId": "x", "permissions": "alex-reading", "approvalPolicy": "never"}; len(params) != len(want) || params["permissions"] != want["permissions"] || params["approvalPolicy"] != "never" {
		t.Error(params)
	}
}
