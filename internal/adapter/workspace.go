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

const (
	codexWorkspace = "alex-workspace"
	codexReading   = "alex-reading"
)

// codexRights is how far a program may go. With a grant it knows the profiles it
// was started with, and whether it has the network is settled for good then.
// Without one it has said which tier it works with, and no turn gets more.
type codexRights struct {
	granted, reads, online bool
	tier                   domain.PermissionMode
}

func rightsOf(req protocol.AdapterStartRequest) codexRights {
	r := codexRights{granted: req.Grant != nil, tier: domain.NormalizePermissionMode(req.PermissionMode)}
	if r.reads = r.tier == domain.PermPlan; r.granted {
		r.online, r.tier = req.ChatNetwork, ""
	}
	return r
}

// allow tells whether the program can do a turn with these rights. If not, there
// has to be a new one, and with the old one goes every command it still runs.
func (r codexRights) allow(req protocol.AdapterStartRequest) bool {
	next := rightsOf(req)
	return next.reads || r == next || !next.granted && domain.Narrower(next.tier, r.tier) == next.tier
}

func codexProfile(req protocol.AdapterStartRequest) string {
	if rightsOf(req).reads {
		return codexReading
	}
	return codexWorkspace
}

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
	profile := func(name, access, network string) string {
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
		return fmt.Sprintf("permissions.%s={ filesystem = { %s }, network = { %s } }", name, strings.Join(entries, ", "), network)
	}
	args := []string{"-c", profile(codexReading, "read", "enabled = false")}
	if !rightsOf(req).reads {
		network := "enabled = false"
		if req.ChatNetwork && g.ChatNetwork {
			network = "enabled = true"
		} else if g.Loopback {
			args = append(args, "--enable", "network_proxy")
			sock, _ := json.Marshal(g.Scratch)
			network = `enabled = true, unix_sockets = { ` + string(sock) + ` = "allow" }, allow_local_binding = true, allow_upstream_proxy = false, domains = { "localhost" = "allow", "127.0.0.1" = "allow", "::1" = "allow" }`
		}
		args = append(args, "-c", profile(codexWorkspace, "write", network))
	}
	// Some CLI versions load the default before they accept thread/start.
	args = append(args, "-c", fmt.Sprintf("default_permissions=%q", codexProfile(req)))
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
	if req.Grant == nil {
		return TranslatePermission(domain.HarnessCC, mode).NativeArgs
	}
	dir := req.Grant.ClaudeEdits()
	editable := dir != "" && req.CWD == dir && mode != domain.PermPlan && mode != domain.PermBypass
	tools, native := "Read,Glob,Grep", "plan"
	if editable {
		tools += ",Edit,Write"
		native = "acceptEdits"
	}
	if req.OneShot {
		tools = ""
	}
	return []string{"--restricted", "--tools", tools, "--permission-mode", native}
}
