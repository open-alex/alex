package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// ClaudeOutsider is all that limits Claude in a turn for somebody other than the
// owner: no settings, instructions, hooks, skills or servers but the ones given
// here, the file tools in its own directories, and a refusal wherever it would
// ask. CLAUDE_CONFIG_DIR in req.CleanEnv has to name a directory of its own.
// shim starts the server with Alex's tools.
func ClaudeOutsider(req protocol.AdapterStartRequest, b protocol.Boundary, shim []string) ([]string, func(), error) {
	req.Grant, req.PermissionMode = b.Grant, domain.PermPlan // else it is told what the owner can do about it
	if req.ExtRevision != 0 {
		b.Tools = append(slices.Clone(b.Tools), "ToolSearch")
	}
	args, cleanup, err := claudeWorkspaceContext(req)
	if err != nil {
		return nil, nil, err
	}
	args = append(args, "--restricted", "--disable-slash-commands", "--permission-prompts", "none", "--permission-mode", "default",
		"--tools", strings.Join(b.Tools, ","))
	for _, dir := range b.Read {
		if dir != b.Work {
			args = append(args, "--add-dir", dir)
		}
	}
	if len(b.Alex) == 0 || len(shim) == 0 {
		return args, cleanup, nil
	}
	var allowed, hidden []string
	for _, name := range b.Alex {
		allowed = append(allowed, "mcp__alex__"+name)
	}
	for _, tool := range protocol.RegisteredMCPTools() {
		if !b.MayCall(tool.Name) {
			hidden = append(hidden, "mcp__alex__"+tool.Name)
		}
	}
	config := map[string]any{"alex": map[string]any{"command": shim[0], "args": shim[1:]}}
	if req.ExtRevision != 0 {
		config["alex_ext"] = map[string]any{"command": shim[0], "args": append(slices.Clone(shim[1:]), "--ext")}
		allowed = append(allowed, "mcp__alex_ext__*", "ToolSearch")
	}
	servers, err := json.Marshal(map[string]any{"mcpServers": config})
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	// Outside the room. Its login file and this one are not for the model to read.
	file, err := os.CreateTemp("", "alex-mcp-*.json")
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	_, err = file.Write(servers)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	done := func() {
		cleanup()
		_ = os.Remove(file.Name())
	}
	if err != nil {
		done()
		return nil, nil, err
	}
	args = append(args, "--mcp-config", file.Name(), "--allowedTools", strings.Join(allowed, ","))
	if len(hidden) > 0 {
		args = append(args, "--disallowedTools", strings.Join(hidden, ","))
	}
	return args, done, nil
}

// claudeExceeds holds what Claude reports at its start against what it was to
// get. A switch that another version takes otherwise shows here, before anything
// of its answer gets out. What it does not report counts as too much.
func claudeExceeds(b protocol.Boundary, init map[string]any, ext bool) error {
	var more, untold []string
	list := func(key string) (names []string) {
		items, told := init[key].([]any)
		if !told && (key == "tools" || key == "mcp_servers" || key == "skills") {
			untold = append(untold, key)
		}
		for _, item := range items {
			name, _ := item.(string)
			if object, ok := item.(map[string]any); ok {
				name = fmt.Sprint(object["name"])
				if key == "plugins" && object["path"] == "builtin" || key == "mcp_servers" && (name == "alex" || ext && name == "alex_ext") && object["status"] != "failed" {
					continue
				}
			}
			names = append(names, name)
		}
		return names
	}
	for _, tool := range list("tools") {
		if ext && (tool == "ToolSearch" || strings.HasPrefix(tool, "mcp__alex_ext__")) {
			continue
		}
		name, ours := strings.CutPrefix(tool, "mcp__alex__")
		if !slices.Contains(b.Tools, tool) && (!ours || !b.MayCall(name)) {
			more = append(more, tool)
		}
	}
	for _, key := range []string{"mcp_servers", "skills", "slash_commands", "plugins"} {
		more = append(more, list(key)...)
	}
	if mode := init["permissionMode"]; mode != "default" {
		more = append(more, fmt.Sprint(mode))
	}
	switch {
	case len(more) > 0:
		return exceeds("Claude", strings.Join(more, "、"))
	case len(untold) > 0:
		return tellsNothing(untold...)
	}
	return nil
}

func tellsNothing(of ...string) error {
	return say.Errorf("Claude 启动时没有报自己带着什么（%s），没法核对，这一轮没有进行", strings.Join(of, "、"))
}

// codexExceeds does it for the answer to thread/start and thread/resume. Of its
// servers Codex reports one by one, and of its tools nothing.
func codexExceeds(res map[string]any) error {
	sandbox, _ := res["sandbox"].(map[string]any)
	instructions, _ := res["instructionSources"].([]any)
	if res["approvalPolicy"] != "never" || sandbox["type"] != "readOnly" || sandbox["networkAccess"] == true || len(instructions) > 0 {
		return exceeds("Codex", fmt.Sprint(res["approvalPolicy"], " ", sandbox["type"], " ", instructions))
	}
	return nil
}

func exceeds(program, what string) error {
	return say.Errorf("%s 启动时带着不该给别人用的东西（%s），这一轮没有进行", program, what)
}

// ClaudeLogin is what Claude signs in with where it answers somebody else.
// Without a token it is a key or a helper, which come along by themselves.
type ClaudeLogin struct {
	Token string
	until time.Time
}

// stale is a little early, for the turn has yet to run.
func (l ClaudeLogin) stale() bool {
	return !l.until.IsZero() && time.Until(l.until) < 5*time.Minute
}

// ClaudeLoginForOthers finds it. Of a subscription that is kept in a file in the
// owner's directory it takes the token of these hours and nothing else: the
// model is told his address if it signs in as he does, and he would be signed
// out if it renewed what is his in the room. A login in the keychain is out of
// reach.
func ClaudeLoginForOthers(env []string, own string) (login ClaudeLogin, err error) {
	for _, pair := range env {
		switch name, value, _ := strings.Cut(pair, "="); name {
		case "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN":
			if value != "" {
				return login, nil
			}
		}
	}
	config, err := claudeProviderConfig(protocol.AdapterStartRequest{})
	if err != nil {
		return login, err
	}
	var provider claudeProvider
	if len(config) > 0 {
		err = json.Unmarshal(config, &provider)
	}
	if err != nil || provider.Helper != "" {
		return login, err
	}
	var kept struct {
		Login struct {
			Token string `json:"accessToken"`
			Until int64  `json:"expiresAt"`
		} `json:"claudeAiOauth"`
	}
	text, err := os.ReadFile(filepath.Join(own, ".credentials.json"))
	if err != nil || json.Unmarshal(text, &kept) != nil || kept.Login.Token == "" { // what is wrong with it may quote it
		return login, say.Errorf("这台设备上的 Claude 没有能用来回答别人的登录，存在系统钥匙串里的读不到。在这台设备上运行 claude setup-token，把得到的 token 设成设备程序的环境变量 CLAUDE_CODE_OAUTH_TOKEN")
	}
	login.Token = kept.Login.Token
	if kept.Login.Until > 0 {
		login.until = time.UnixMilli(kept.Login.Until)
	}
	return login, nil
}

// renewPatience bounds the fixed, tool-free renewal prompt.
const renewPatience = 45 * time.Second

// LoginForOthers has the owner's own Claude renew a login that has run out, by
// using it once as he would. Only the selected model goes along, never the
// question. his is his environment, env that of the room.
func (a *ClaudeAdapter) LoginForOthers(ctx context.Context, his, env []string, own, model string) (ClaudeLogin, error) {
	login, err := ClaudeLoginForOthers(env, own)
	if err != nil || !login.stale() {
		return login, err
	}
	asked, cancel := context.WithTimeout(ctx, renewPatience)
	defer cancel()
	args := withClaudeModel([]string{"-p", "--safe-mode"}, model)
	args = append(args, "--tools", "", "--no-session-persistence", "--", "Say ok.")
	cmd := exec.CommandContext(asked, a.BinaryPath, args...)
	StopWithTree(asked, cmd)
	cmd.Env, cmd.Dir = his, os.TempDir()
	_ = cmd.Run() // what counts is whether there is a new one
	if login, err = ClaudeLoginForOthers(env, own); err == nil && login.stale() {
		err = say.Errorf("这台设备上的 Claude 登录过期了，没能自动续上。在这台设备上打开 Claude，重新登录一次")
	}
	return login, err
}

// CodexOutsider does the same for the Codex app-server. It reads files by
// running commands, and a command sees the name of the owner and of his machine
// even in the sandbox, so here it has neither. A switch that some other version
// does not know ends the program at the start, which is as it should be.
func CodexOutsider(binary string, req protocol.AdapterStartRequest, b protocol.Boundary, shim []string) (string, []string, error) {
	req.Grant, req.PermissionMode, req.ScopeRoots, req.ChatNetwork = b.Grant, domain.PermPlan, nil, false
	binary, args, err := codexLaunch(binary, runtime.GOOS, req)
	if err != nil {
		return "", nil, err
	}
	set := func(pairs ...string) {
		for _, pair := range pairs {
			args = append(args, "-c", pair)
		}
	}
	for _, feature := range []string{
		"shell_tool", "shell_snapshot", "view_image", "hooks", "memories", "apps", "plugins", "remote_plugin",
		"browser_use", "computer_use", "image_generation", "goals",
	} {
		set("features." + feature + "=false")
	}
	set(`web_search="disabled"`, "agents.enabled=false", "skills.bundled.enabled=false", "skills.include_instructions=false",
		"tools.experimental_request_user_input.enabled=false",
		"project_doc_max_bytes=0") // an AGENTS.md there was sent by the outsider
	// The profile lets everybody at the shared temporary directory.
	if shared, err := filepath.EvalSymlinks("/tmp"); err == nil && !protocol.IsWithinScopeRoots(b.Home, []string{shared}) {
		set("permissions." + codexReading + ".filesystem." + shared + `="deny"`)
	}
	if len(b.Alex) > 0 && len(shim) > 0 {
		names, err := json.Marshal(b.Alex)
		if err != nil {
			return "", nil, err
		}
		rest, err := json.Marshal(shim[1:])
		if err != nil {
			return "", nil, err
		}
		// Where nobody can be asked, a tool runs only if it was approved beforehand.
		set(fmt.Sprintf("mcp_servers.alex.command=%q", shim[0]), "mcp_servers.alex.args="+string(rest),
			"mcp_servers.alex.enabled_tools="+string(names), `mcp_servers.alex.default_tools_approval_mode="approve"`,
			"mcp_servers.alex.required=true")
	}
	return binary, args, nil
}

// CodexOutsiderParams goes over what thread/start, thread/resume and turn/start
// are sent with.
func CodexOutsiderParams(params map[string]any) {
	delete(params, "sandbox")
	delete(params, "sandboxPolicy")
	delete(params, "approvalsReviewer")
	params["permissions"], params["approvalPolicy"] = codexReading, "never"
}
