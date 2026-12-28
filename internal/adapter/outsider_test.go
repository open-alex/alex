package adapter

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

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

// A program that starts with more than it was to get is ended before anything of
// its answer gets out.
func TestOutsiderStartsWithMore(t *testing.T) {
	good := `{"tools":["Read","Glob","Grep","mcp__alex__alex_ping"],"mcp_servers":[{"name":"alex","status":"connected"}],"skills":[],"slash_commands":[],"plugins":[{"name":"x","path":"builtin"}],"permissionMode":"default"}`
	b, req := outsiderRoom(t)
	for name, c := range map[string]struct{ from, to string }{
		"as agreed":             {"", ""},
		"less than agreed":      {`"Grep",`, ``},
		"a tool of its own":     {`"Read"`, `"Read","Bash"`},
		"a tool of Alex":        {`alex_ping`, `alex_im_search`},
		"a server":              {`[{"name":"alex"`, `[{"name":"mail","status":"connected"},{"name":"alex"`},
		"a skill":               {`"skills":[]`, `"skills":["own"]`},
		"a word of the owner's": {`"slash_commands":[]`, `"slash_commands":["own"]`},
		"a plugin":              {`"builtin"`, `"/somewhere"`},
		"more rights":           {`"default"`, `"bypassPermissions"`},
		"nothing about rights":  {`"permissionMode"`, `"mode"`},
		"no tools of Alex":      {`"connected"`, `"failed"`},
		"tools told otherwise":  {`"tools":["Read"`, `"tools":[{"name":"Bash"}`},
		"nothing about tools":   {`"tools"`, `"tools_by_name"`},
		"nothing about servers": {`"mcp_servers"`, `"servers"`},
		"nothing about skills":  {`"skills":[]`, `"skills":null`},
		"no report":             {`{`, `{"subtype":"status",`},
	} {
		init := strings.TrimPrefix(strings.Replace(good, c.from, c.to, 1), "{")
		script := filepath.Join(filepath.Dir(b.Home), "claude")
		text := "#!/bin/sh\ncat > '" + filepath.Join(b.Home, "heard") + "'\n" +
			`echo '{"type":"system","subtype":"init","session_id":"s1",` + init + "'\n" +
			`echo '{"type":"result","result":"MARK-ANSWER"}'` + "\n"
		if err := testprog.WriteFile(script, []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
		req.Outsider, req.LedgerBlock, req.PermissionMode = &b, "MARK-LEDGER", domain.PermPlan
		ad := NewClaudeAdapter(script, "/opt/alex")
		if err := ad.StartOrResume(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		var said, class string
		for ev := range ad.Events() {
			said += ev.Text
			if ev.Kind == "error" {
				class = string(ev.ErrorClass)
			}
			if ev.Kind == "error" || ev.Kind == "completed" {
				break
			}
		}
		_ = ad.Close(t.Context())
		fine := strings.HasSuffix(name, "agreed")
		if fine != (class == "") || fine != strings.Contains(said, "MARK-ANSWER") || !fine && class != string(domain.ErrPolicyBlocked) {
			t.Errorf("%s: %q %q", name, said, class)
		}
		if heard, _ := os.ReadFile(filepath.Join(b.Home, "heard")); !strings.Contains(string(heard), "MARK-LEDGER") {
			t.Errorf("%s: it was not told what came along, only %q", name, heard)
		}
	}

	const thread = `{"approvalPolicy":"never","sandbox":{"type":"readOnly","networkAccess":false},"instructionSources":[]}`
	for name, c := range map[string]struct{ from, to string }{
		"as agreed":    {"", ""},
		"it asks":      {"never", "on-request"},
		"it writes":    {"readOnly", "workspaceWrite"},
		"the network":  {"false", "true"},
		"instructions": {"[]", `["/somewhere/AGENTS.md"]`},
		"no word":      {"sandbox", "box"},
	} {
		var res map[string]any
		if err := json.Unmarshal([]byte(strings.Replace(thread, c.from, c.to, 1)), &res); err != nil {
			t.Fatal(err)
		}
		if err := codexExceeds(res); (err == nil) != (name == "as agreed") {
			t.Errorf("Codex, %s: %v", name, err)
		}
	}
}

// A login that has run out is renewed by the owner's own Claude, in his own
// place and only then. The room never gets what it takes to renew one.
func TestClaudeRenewsALoginBeforeSomebodyElseIsAnswered(t *testing.T) {
	own := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", own)
	kept := func(token string, left time.Duration) string {
		return fmt.Sprintf(`{"claudeAiOauth":{"accessToken":%q,"refreshToken":"MARK-REFRESH","expiresAt":%d}}`, token, time.Now().Add(left).UnixMilli())
	}
	file, ran := filepath.Join(own, ".credentials.json"), filepath.Join(own, "ran")
	for name, c := range map[string]struct {
		left  time.Duration
		does  string
		token string
		runs  bool
	}{
		"still good":             {time.Hour, "exit 1", "old", false},
		"about to run out":       {time.Minute, `printf %s "$NEXT" > "$CLAUDE_CONFIG_DIR/.credentials.json"`, "new", true},
		"run out":                {-time.Hour, `printf %s "$NEXT" > "$CLAUDE_CONFIG_DIR/.credentials.json"; exit 1`, "new", true},
		"it cannot be renewed":   {-time.Hour, "exit 1", "", true},
		"he signed out just now": {-time.Hour, `rm "$CLAUDE_CONFIG_DIR/.credentials.json"`, "", true},
	} {
		if err := errors.Join(os.RemoveAll(ran), os.WriteFile(file, []byte(kept("old", c.left)), 0600)); err != nil {
			t.Fatal(err)
		}
		ad := NewClaudeAdapter(program(t, `: > "$CLAUDE_CONFIG_DIR/ran"`+"\n"+c.does), "")
		login, err := ad.LoginForOthers(t.Context(), []string{"PATH=/usr/bin:/bin", "CLAUDE_CONFIG_DIR=" + own, "NEXT=" + kept("new", time.Hour)}, nil, own, "sonnet")
		_, never := os.Stat(ran)
		if login.Token != c.token && c.token != "" || (err == nil) != (c.token != "") || (never == nil) != c.runs {
			t.Errorf("%s: %+v, %v, it ran: %t", name, login, err, never == nil)
		}
		if err != nil && strings.Contains(err.Error(), "MARK") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
