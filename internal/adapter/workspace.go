package adapter

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const codexWorkspace = "alex-workspace"

// On macOS the CLI starts itself as a filesystem helper. When Homebrew
// installed a symlink, execute and admit the same canonical file. Never allow
// a parent directory or derive an executable from a conversation payload.
func codexLaunch(binary, platform string, req protocol.AdapterStartRequest) (string, []string, error) {
	if platform == "darwin" && req.Grant != nil {
		file, e := exec.LookPath(binary)
		if e != nil {
			return "", nil, e
		}
		real, e := filepath.EvalSymlinks(file)
		if e != nil {
			return "", nil, e
		}
		if !filepath.IsAbs(real) || strings.ContainsAny(real, "*?[]\n\r") {
			return "", nil, fmt.Errorf("invalid Codex executable path")
		}
		if st, err := os.Stat(real); err != nil || !st.Mode().IsRegular() || st.Mode()&0111 == 0 {
			return "", nil, fmt.Errorf("invalid Codex executable file")
		}
		grant := *req.Grant
		grant.ReadOnly = append(slices.Clone(grant.ReadOnly), real)
		req.Grant = &grant
		binary = real
	}
	return binary, append([]string{"app-server", "--stdio"}, codexGrantArgs(req)...), nil
}

// A loopback-only grant still needs the native proxy and its allowlist.
// Only an explicitly authorized owner chat may select unrestricted networking.
func codexGrantArgs(req protocol.AdapterStartRequest) []string {
	g := req.Grant
	if g == nil {
		return nil
	}
	plan := domain.NormalizePermissionMode(req.PermissionMode) == domain.PermPlan
	access := "write"
	if plan {
		access = "read"
	}
	fs := map[string]string{":minimal": "read"}
	for _, root := range g.ReadOnly {
		fs[root] = "read"
	}
	for _, root := range req.ScopeRoots {
		fs[root] = access
	}
	fs[g.Work], fs[g.Scratch] = access, access
	var entries []string
	for path, mode := range fs {
		quoted, _ := json.Marshal(path)
		entries = append(entries, fmt.Sprintf("%s = %q", quoted, mode))
	}
	sort.Strings(entries)
	network := "enabled = false"
	var args []string
	if req.ChatNetwork && g.ChatNetwork && !plan {
		network = "enabled = true"
	} else if g.Loopback && !plan {
		args = append(args, "--enable", "network_proxy")
		sock, _ := json.Marshal(g.Scratch)
		network = `enabled = true, unix_sockets = { ` + string(sock) + ` = "allow" }, allow_local_binding = true, allow_upstream_proxy = false, domains = { "localhost" = "allow", "127.0.0.1" = "allow", "::1" = "allow" }`
	}
	profile := fmt.Sprintf("permissions.%s={ filesystem = { %s }, network = { %s } }", codexWorkspace, strings.Join(entries, ", "), network)
	// Some CLI versions load the default before they accept thread/start.
	// Bind it to the identical restricted profile for the lifetime of this process.
	args = append(args, "-c", profile, "-c", fmt.Sprintf("default_permissions=%q", codexWorkspace))
	// Set HOME only for commands. The app-server must still use the local
	// subscription but shell tools should not consult the operator's dotfiles.
	for _, pair := range buildEnvironment(g) {
		key, value, _ := strings.Cut(pair, "=")
		quoted, _ := json.Marshal(value)
		args = append(args, "-c", "shell_environment_policy.set."+key+"="+string(quoted))
	}
	return args
}

func buildEnvironment(g *protocol.WorkspaceGrant) []string {
	tmp := g.Scratch
	env := []string{
		"HOME=" + tmp, "TMPDIR=" + tmp,
		"GOCACHE=" + filepath.Join(tmp, "go-build"),
		"GOLANGCI_LINT_CACHE=" + filepath.Join(tmp, "lint"),
		"npm_config_cache=" + filepath.Join(tmp, "npm"),
		"PLAYWRIGHT_BROWSERS_PATH=" + filepath.Join(tmp, "ms-playwright"),
	}
	home, _ := os.UserHomeDir()
	var tools []string
	for _, root := range g.ReadOnly {
		switch root {
		case filepath.Join(home, "go/pkg/mod"):
			env = append(env, "GOMODCACHE="+root)
		case filepath.Join(home, ".pi/agent/bin"):
			tools = append(tools, root)
		case "/Library/Developer/CommandLineTools":
			tools = append(tools, filepath.Join(root, "usr/bin"))
		}
	}
	if len(tools) > 0 {
		env = append(env, "PATH="+strings.Join(append(tools, os.Getenv("PATH")), string(os.PathListSeparator)))
	}
	return env
}

// Claude's restricted mode confines the native file tools to the workspace.
// Only an explicitly authorized checkout may edit. Native Bash, network and
// arbitrary command tools are omitted; checks are run by the node separately.
func claudePermissionArgs(req protocol.AdapterStartRequest) []string {
	mode := NormalizePermissionMode(req.PermissionMode)
	if req.OnlyTool != "" {
		// There is no other tool to hold back. In plan mode Claude takes even this
		// one for a change, and only says what it would have done.
		return append([]string{"--restricted", "--tools", ""}, TranslatePermission(domain.HarnessCC, domain.PermDefault).NativeArgs...)
	}
	if req.Grant == nil {
		return TranslatePermission(domain.HarnessCC, mode).NativeArgs
	}
	editable := req.Grant.Checkout != "" && req.CWD == req.Grant.Checkout && req.Grant.Verification != "" && mode != domain.PermPlan && mode != domain.PermBypass
	tools := "Read,Glob,Grep"
	mode = domain.PermPlan
	if editable {
		tools += ",Edit,Write"
		mode = domain.PermAcceptEdits
	}
	if req.OneShot {
		tools = ""
	}
	return append([]string{"--restricted", "--tools", tools}, TranslatePermission(domain.HarnessCC, mode).NativeArgs...)
}
