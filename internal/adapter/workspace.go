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

// codexRights is how far a program may go. It has said which tier it works with, and
// no turn gets more. With a grant it also knows the profiles it was started with:
// whether it has the network, and which checkout it is to leave alone, is settled for
// good then.
type codexRights struct {
	granted, reads, online bool
	copied                 protocol.OwnCopy
	tier                   domain.PermissionMode
	only                   string // which tools there are is settled when it starts
	external               int
	desk                   bool // the same
}

func rightsOf(req protocol.AdapterStartRequest) codexRights {
	r := codexRights{granted: req.Grant != nil, tier: domain.NormalizePermissionMode(req.PermissionMode), only: req.OnlyTool, desk: req.Desk, external: req.ExtRevision}
	if r.reads = r.tier == domain.PermPlan; r.granted {
		r.online = req.ChatNetwork
	}
	if req.Copy != nil {
		r.copied = *req.Copy
	}
	return r
}

// allow tells whether the program can do a turn with these rights. If not, there
// has to be a new one, and with the old one goes every command it still runs.
func (r codexRights) allow(req protocol.AdapterStartRequest) bool {
	next := rightsOf(req)
	more := domain.Narrower(next.tier, r.tier) != next.tier
	r.tier = next.tier
	return next.external == r.external && next.only == r.only && next.desk == r.desk && r.copied == next.copied && (next.reads || r == next && !more)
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
	if platform != "darwin" && req.Copy != nil { // no other sandbox is known to let Git put a new index in the place of the old one
		own := *req.Copy
		own.Index, req.Copy = "", &own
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
		for _, root := range realDirs(req.ScopeRoots) {
			fs[root] = access
		}
		fs[g.Work], fs[g.Scratch] = access, access
		if req.Copy != nil { // of two rules, the one for what is further down counts
			fs[req.Copy.Of] = "read"
			if index := req.Copy.Index; index != "" { // Codex keeps what is Git's to itself, and no file can be checked out again without
				fs[index], fs[index+".lock"] = access, access
			}
		}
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

// realDirs is where directories really are. Codex runs no command at all if one that it
// may write to is reached through a link, as all of Alex's own are if he has put its data
// on another disk.
func realDirs(dirs []string) []string {
	out := slices.Clone(dirs)
	for i, dir := range out {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			out[i] = real
		}
	}
	return out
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
	if g.GitConfig != "" {
		env = append(env, "GIT_CONFIG_GLOBAL="+g.GitConfig)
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
	if req.OnlyTool != "" {
		// There is no other tool to hold back. In plan mode Claude takes even this
		// one for a change, and only says what it would have done.
		return append([]string{"--restricted", "--tools", ""}, TranslatePermission(domain.HarnessCC, domain.PermDefault).NativeArgs...)
	}
	if req.Grant == nil {
		return TranslatePermission(domain.HarnessCC, NormalizePermissionMode(req.PermissionMode)).NativeArgs
	}
	tools, native := "Read,Glob,Grep", "default" // it refuses what is not named, and there is nobody to ask
	switch {
	case claudeEdits(req):
		tools += ",Edit,Write"
		native = "acceptEdits"
	case req.OneShot || NormalizePermissionMode(req.PermissionMode) == domain.PermPlan:
		native = "plan"
	}
	if req.ExtRevision != 0 {
		tools += ",ToolSearch"
	}
	if req.OneShot {
		tools = ""
	}
	return []string{"--restricted", "--tools", tools, "--permission-mode", native}
}

// claudeEdits tells whether Claude may change files under a grant. In a copy of the
// one checkout it may as well: what it does there comes to the owner by the same check.
func claudeEdits(req protocol.AdapterStartRequest) bool {
	mode, at := NormalizePermissionMode(req.PermissionMode), req.CWD
	if req.Copy != nil && req.Copy.Dir == at {
		at = req.Copy.Of
	}
	dir := req.Grant.ClaudeEdits()
	return dir != "" && at == dir && mode != domain.PermPlan && mode != domain.PermBypass
}

// claudeOnlyReads tells Claude why it can change nothing here, and what the owner
// can do about it. Else it finds itself in its plan mode, and asks them to leave a
// mode they did not choose and cannot see.
func claudeOnlyReads(req protocol.AdapterStartRequest) string {
	if req.Grant == nil || req.OneShot || claudeEdits(req) || NormalizePermissionMode(req.PermissionMode) == domain.PermPlan {
		return ""
	}
	text := "\n[这里只能读] 在这台设备上你只能读当前目录和附件里的文件，看不到别处，不能新建或改文件，也不能跑命令。这是设备给 Alex 定的范围，不是谁打开的模式：用户那边没有「计划模式」可以退出，也没有计划等着批准，不要这样说，也不要说等他一句话你就动手。" +
		"他要的事得改文件或跑命令时，先把能读的读完，给出结论和具体怎么改，再用平常的话告诉他：你在这里只能看，所以没有动手；"
	if dir := req.Grant.ClaudeEdits(); dir != "" {
		text += "要你改仓库 " + dir + " 里的文件，请他新开一条对话，目录选这个仓库；"
	}
	return text + "只是要你看别处的文件，请他新开一条对话，目录选那里；其他要动手的事，请他换一个执行器或换一台设备来做。"
}
