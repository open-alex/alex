package driver

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// SandboxConfig defines the OS confinement path boundaries for harness subprocesses.
type SandboxConfig struct {
	AlexHome       string
	NodeID         string
	HubRef         string
	WorkspacesRoot string
	// ManagedReposRoot points to nodes/<id>/hubs/<hub_ref>/repos so git worktrees backed by
	// Alex-managed bare mirrors may write only their own worktree metadata, objects, and alex/* refs.
	ManagedReposRoot  string
	DenyPaths         []string
	AllowedWritePaths []string
	ReadOnlyDenyPaths []string
	HarnessStatePaths []string
	ToolchainCacheDir string
	RunDir            string
	RunTmpDir         string
	ReadOnly          bool
}

// DefaultHarnessStatePaths returns narrow user CLI state/cache directories required by
// claude/codex/agy during writable runs (never granted writable in ReadOnly mode).
func DefaultHarnessStatePaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".claude"),
		filepath.Join(home, ".claude.json"),
		filepath.Join(home, ".codex"),
		filepath.Join(home, ".gemini"),
		filepath.Join(home, ".cache"),
		filepath.Join(home, "Library", "Caches"),
	}
}

// FilterExtraStatePaths expands leading "~/" and canonicalizes optional operator-configured
// writable CLI state directories from node.toml (applied strictly in writable runs).
// It drops empty paths, filesystem roots, the home directory itself, anything overlapping
// alexHome, and any default sensitive host credential directory.
func FilterExtraStatePaths(paths []string, alexHome string) []string {
	if len(paths) == 0 {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	realHome := ""
	if home != "" {
		realHome = resolveRealPath(home)
	}
	realAlex := ""
	if strings.TrimSpace(alexHome) != "" {
		realAlex = resolveRealPath(strings.TrimSpace(alexHome))
	}
	sensitive := defaultSensitiveHostPaths()
	realSensitive := make([]string, 0, len(sensitive))
	for _, sp := range sensitive {
		realSensitive = append(realSensitive, resolveRealPath(sp))
	}
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if p == "~" || strings.HasPrefix(p, "~/") {
			if home == "" {
				continue
			}
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
		if !filepath.IsAbs(p) {
			continue
		}
		realP := resolveRealPath(filepath.Clean(p))
		if realP == filepath.Dir(realP) || (realHome != "" && realP == realHome) {
			continue
		}
		if realAlex != "" && (isPathWithinRoot(realP, realAlex) || isPathWithinRoot(realAlex, realP)) {
			continue
		}
		blocked := false
		for _, rs := range realSensitive {
			if isPathWithinRoot(realP, rs) || isPathWithinRoot(rs, realP) {
				blocked = true
				break
			}
		}
		if blocked || slices.Contains(out, realP) {
			continue
		}
		out = append(out, realP)
	}
	return out
}

// defaultSensitiveHostPaths lists host credential & secret paths physically denied on BOTH
// macOS Seatbelt and Linux Bubblewrap.
func defaultSensitiveHostPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".aws"),
		filepath.Join(home, ".gnupg"),
		filepath.Join(home, ".kube"),
		filepath.Join(home, ".docker"),
		filepath.Join(home, ".git-credentials"),
		filepath.Join(home, ".netrc"),
		filepath.Join(home, ".npmrc"),
		filepath.Join(home, ".pypirc"),
		filepath.Join(home, ".zsh_history"),
		filepath.Join(home, ".bash_history"),
		// Note: ~/Library/Keychains is intentionally NOT file-read denied on macOS because
		// login.keychain-db is encrypted at rest and guarded by securityd per-app ACLs;
		// native macOS OAuth CLIs (agy, claude) require read-only Security.framework access.
		// Writes to ~/Library/Keychains remain strictly blocked by default (deny file-write*).
	}
}

// IsSensitiveHostPath reports whether target falls inside AlexHome or any host credential path
// (such as ~/.ssh, ~/.aws, ~/.gnupg, ~/.kube) or is the filesystem root/user home itself.
func IsSensitiveHostPath(target, alexHome string) bool {
	if strings.TrimSpace(target) == "" {
		return true
	}
	realTarget := resolveRealPath(filepath.Clean(target))
	if realTarget == string(filepath.Separator) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && realTarget == resolveRealPath(home) {
		return true
	}
	if alexHome != "" && isPathWithinRoot(realTarget, alexHome) {
		return true
	}
	for _, sensitive := range defaultSensitiveHostPaths() {
		if isPathWithinRoot(realTarget, sensitive) {
			return true
		}
	}
	for _, sysDir := range []string{"/etc", "/private/etc", "/var/root", "/root", "/proc", "/sys", "/dev"} {
		if isPathWithinRoot(realTarget, sysDir) {
			return true
		}
	}
	return false
}

func collectAllDenyPaths(cfg SandboxConfig) []string {
	denies := make([]string, 0, len(cfg.DenyPaths)+20)
	if cfg.AlexHome != "" {
		denies = append(denies, filepath.Join(cfg.AlexHome, "hubs"))
		if cfg.NodeID != "" {
			// Deny node.toml (may contain harness API keys) and all sibling nodes dynamically.
			nodeDir := filepath.Join(cfg.AlexHome, "nodes", cfg.NodeID)
			denies = append(denies, filepath.Join(nodeDir, "node.toml"))
			if nodesEntries, err := os.ReadDir(filepath.Join(cfg.AlexHome, "nodes")); err == nil {
				for _, e := range nodesEntries {
					if e.Name() != cfg.NodeID {
						denies = append(denies, filepath.Join(cfg.AlexHome, "nodes", e.Name()))
					}
				}
			}
			if cfg.HubRef != "" {
				hubScopeDir := filepath.Join(nodeDir, "hubs", cfg.HubRef)
				denies = append(denies,
					filepath.Join(hubScopeDir, "creds"),
					filepath.Join(hubScopeDir, "journal"),
					filepath.Join(hubScopeDir, "principals"),
				)
				if hubEntries, err := os.ReadDir(filepath.Join(nodeDir, "hubs")); err == nil {
					for _, e := range hubEntries {
						if e.Name() != cfg.HubRef {
							denies = append(denies, filepath.Join(nodeDir, "hubs", e.Name()))
						}
					}
				}
			}
		}
	}
	denies = append(denies, cfg.DenyPaths...)
	denies = append(denies, defaultSensitiveHostPaths()...)
	return denies
}

// ToolchainEnv returns environment variables isolating common build/download caches
// under cacheRoot so concurrent runs do not pollute host home directories.
func ToolchainEnv(cacheRoot string) map[string]string {
	if cacheRoot == "" {
		return nil
	}
	return map[string]string{
		"GOPATH":               filepath.Join(cacheRoot, "go", "path"),
		"GOMODCACHE":           filepath.Join(cacheRoot, "go", "pkg", "mod"),
		"GOCACHE":              filepath.Join(cacheRoot, "go", "build"),
		"GOLANGCI_LINT_CACHE":  filepath.Join(cacheRoot, "golangci-lint"),
		"XDG_CACHE_HOME":       filepath.Join(cacheRoot, "xdg-cache"),
		"CARGO_HOME":           filepath.Join(cacheRoot, "cargo"),
		"NPM_CONFIG_CACHE":     filepath.Join(cacheRoot, "npm"),
		"PNPM_HOME":            filepath.Join(cacheRoot, "pnpm-home"),
		"npm_config_store_dir": filepath.Join(cacheRoot, "pnpm-store"),
		"npm_config_cache_dir": filepath.Join(cacheRoot, "pnpm-cache"),
		"npm_config_state_dir": filepath.Join(cacheRoot, "pnpm-state"),
		"PIP_CACHE_DIR":        filepath.Join(cacheRoot, "pip"),
		"UV_CACHE_DIR":         filepath.Join(cacheRoot, "uv"),
	}
}

// BuildSeatbeltProfile renders a macOS Seatbelt (SBPL) policy that blocks access to
// Alex Hub state, Node credentials/journal, and host secret directories while confining writes.
// In SBPL, later matching rules override earlier ones, so hard denies are emitted LAST.
func BuildSeatbeltProfile(cfg SandboxConfig) string {
	var b strings.Builder
	b.WriteString("(version 1)\n")
	b.WriteString("(allow default)\n")

	// Default deny all filesystem writes outside explicitly allowed paths.
	// Allow standard terminal/PTY device nodes so sandboxed CLIs (e.g. agy run_command)
	// can allocate PTYs without relaxing filesystem write isolation.
	b.WriteString("(deny file-write*)\n")
	if cfg.RunTmpDir != "" {
		b.WriteString("(allow file-write* (literal \"/dev/null\") (literal \"/dev/tty\") (literal \"/dev/ptmx\") (regex #\"^/dev/ttys[0-9]+$\"))\n")
		writeSBPLPathRule(&b, "allow", "file-write*", cfg.RunTmpDir)
	} else {
		b.WriteString("(allow file-write* (literal \"/dev/null\") (literal \"/dev/tty\") (literal \"/dev/ptmx\") (regex #\"^/dev/ttys[0-9]+$\") (subpath \"/private/tmp\") (subpath \"/tmp\"))\n")
	}
	if !cfg.ReadOnly {
		for _, stPath := range cfg.HarnessStatePaths {
			if stPath == "" {
				continue
			}
			abs := resolveRealPath(stPath)
			fmt.Fprintf(&b, "(allow file-write* (subpath %q) (literal %q))\n", abs, abs)
			if abs != stPath {
				fmt.Fprintf(&b, "(allow file-write* (subpath %q) (literal %q))\n", stPath, stPath)
			}
		}
		for _, w := range cfg.AllowedWritePaths {
			if w == "" {
				continue
			}
			abs := resolveRealPath(w)
			fmt.Fprintf(&b, "(allow file-write* (subpath %q))\n", abs)
			if abs != w {
				fmt.Fprintf(&b, "(allow file-write* (subpath %q))\n", w)
			}
		}
		if cfg.ToolchainCacheDir != "" {
			abs := resolveRealPath(cfg.ToolchainCacheDir)
			fmt.Fprintf(&b, "(allow file-write* (subpath %q))\n", abs)
		}
	} else {
		// Defense in depth: explicitly deny writes to workspace paths even if located under /tmp.
		roDenies := append(append([]string(nil), cfg.AllowedWritePaths...), cfg.ReadOnlyDenyPaths...)
		for _, w := range roDenies {
			if w == "" {
				continue
			}
			abs := resolveRealPath(w)
			fmt.Fprintf(&b, "(deny file-write* (subpath %q))\n", abs)
			if abs != w {
				fmt.Fprintf(&b, "(deny file-write* (subpath %q))\n", w)
			}
		}
	}

	// Hard deny reads & writes on sensitive Alex and host directories (emitted LAST so denies always win).
	for _, p := range collectAllDenyPaths(cfg) {
		if p == "" {
			continue
		}
		writeSBPLPathRule(&b, "deny", "file-read* file-write*", p)
	}
	// Isolate sibling per-run staging directories (which hold 0600 MCP bearer token files) while
	// keeping only this run's staged dir readable and its dedicated tmp subdir writable.
	if cfg.RunDir != "" {
		if runsRoot := runIsolationParent(cfg.RunDir); runsRoot != "" {
			writeSBPLPathRule(&b, "deny", "file-read* file-write*", runsRoot)
			if rawParent := filepath.Dir(cfg.RunDir); rawParent != runsRoot {
				writeSBPLPathRule(&b, "deny", "file-read* file-write*", rawParent)
			}
			// realpath(3) needs to stat the parent to resolve this run's
			// temporary home. Never grant directory listing or subtree access.
			fmt.Fprintf(&b, "(allow file-read-metadata (literal %q))\n", runsRoot)
		}
		writeSBPLPathRule(&b, "allow", "file-read*", cfg.RunDir)
		if cfg.RunTmpDir != "" {
			writeSBPLPathRule(&b, "allow", "file-write*", cfg.RunTmpDir)
		}
	}
	return b.String()
}

func runIsolationParent(runDir string) string {
	if strings.TrimSpace(runDir) == "" {
		return ""
	}
	abs := resolveRealPath(runDir)
	parent := filepath.Dir(abs)
	if filepath.Base(parent) == "runs" && parent != abs {
		return parent
	}
	return ""
}

func writeSBPLPathRule(b *strings.Builder, action, ops, p string) {
	abs := resolveRealPath(p)
	fmt.Fprintf(b, "(%s %s (subpath %q) (literal %q))\n", action, ops, abs, abs)
	if abs != p {
		fmt.Fprintf(b, "(%s %s (subpath %q) (literal %q))\n", action, ops, p, p)
	}
}

// bwrapExtraReadOnlyMounts inspects /proc/self/mountinfo on Linux and returns any
// non-root host mountpoints (e.g. /data00, /home, /opt) that contain one or more
// resolved sandbox paths. Because `bwrap --ro-bind / /` does not recursively bind
// submounts, mounting those parents read-only first prevents dangling home symlinks
// (such as /home/user -> /data00/home/user) and broken submount bind targets.
func bwrapExtraReadOnlyMounts(resolvedPaths []string) []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	return parseLinuxMountPoints(string(raw), resolvedPaths)
}

func parseLinuxMountPoints(mountinfo string, resolvedPaths []string) []string {
	var mounts []string
	seenMount := make(map[string]struct{})
	for line := range strings.SplitSeq(mountinfo, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		mp := strings.ReplaceAll(fields[4], `\040`, " ")
		if mp == "" || mp == "/" || mp == "/dev" || mp == "/proc" || mp == "/sys" || mp == "/tmp" || mp == "/run" {
			continue
		}
		if strings.HasPrefix(mp, "/dev/") || strings.HasPrefix(mp, "/proc/") || strings.HasPrefix(mp, "/sys/") || strings.HasPrefix(mp, "/tmp/") || strings.HasPrefix(mp, "/run/") {
			continue
		}
		mp = filepath.Clean(mp)
		if _, dup := seenMount[mp]; dup {
			continue
		}
		seenMount[mp] = struct{}{}
		mounts = append(mounts, mp)
	}
	needed := make(map[string]struct{})
	for _, p := range resolvedPaths {
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		for _, mp := range mounts {
			if clean == mp || strings.HasPrefix(clean, mp+"/") {
				needed[mp] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(needed))
	for mp := range needed {
		out = append(out, mp)
	}
	slices.SortFunc(out, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	return out
}

// BuildBwrapArgs builds Linux Bubblewrap (bwrap) arguments enforcing the same confinement contract.
func BuildBwrapArgs(cfg SandboxConfig, cmdPath string, cmdArgs []string) []string {
	args := []string{
		"--die-with-parent",
		"--new-session",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
	}

	// Collect all canonicalized paths so separate data mountpoints (e.g. /data00)
	// are mounted read-only before writable bind mounts and --tmpfs deny masks.
	var probePaths []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		probePaths = append(probePaths, resolveRealPath(home))
	}
	if cfg.AlexHome != "" {
		probePaths = append(probePaths, resolveRealPath(cfg.AlexHome))
	}
	if cmdPath != "" {
		probePaths = append(probePaths, resolveRealPath(cmdPath))
	}
	for _, p := range cfg.HarnessStatePaths {
		if p != "" {
			probePaths = append(probePaths, resolveRealPath(p))
		}
	}
	for _, p := range cfg.AllowedWritePaths {
		if p != "" {
			probePaths = append(probePaths, resolveRealPath(p))
		}
	}
	if cfg.ToolchainCacheDir != "" {
		probePaths = append(probePaths, resolveRealPath(cfg.ToolchainCacheDir))
	}
	if cfg.RunDir != "" {
		probePaths = append(probePaths, resolveRealPath(cfg.RunDir))
	}
	if cfg.RunTmpDir != "" {
		probePaths = append(probePaths, resolveRealPath(cfg.RunTmpDir))
	}
	for _, mp := range bwrapExtraReadOnlyMounts(probePaths) {
		args = append(args, "--ro-bind", mp, mp)
	}

	if !cfg.ReadOnly {
		for _, stPath := range cfg.HarnessStatePaths {
			if stPath != "" {
				rp := resolveRealPath(stPath)
				if _, err := os.Stat(rp); err == nil {
					args = append(args, "--bind", rp, rp)
				}
			}
		}
		for _, w := range cfg.AllowedWritePaths {
			if w != "" {
				rp := resolveRealPath(w)
				if _, err := os.Stat(rp); err == nil {
					args = append(args, "--bind", rp, rp)
				}
			}
		}
		if cfg.ToolchainCacheDir != "" {
			rp := resolveRealPath(cfg.ToolchainCacheDir)
			if _, err := os.Stat(rp); err == nil {
				args = append(args, "--bind", rp, rp)
			}
		}
	}
	for _, d := range collectAllDenyPaths(cfg) {
		if d == "" {
			continue
		}
		rp := resolveRealPath(d)
		info, err := os.Stat(rp)
		if err != nil {
			continue
		}
		if info.IsDir() {
			args = append(args, "--tmpfs", rp)
		} else {
			args = append(args, "--ro-bind", "/dev/null", rp)
		}
	}
	if cfg.RunDir != "" {
		if runsRoot := runIsolationParent(cfg.RunDir); runsRoot != "" {
			if info, err := os.Stat(runsRoot); err == nil && info.IsDir() {
				args = append(args, "--tmpfs", runsRoot)
			}
		}
		rp := resolveRealPath(cfg.RunDir)
		if _, err := os.Stat(rp); err == nil {
			args = append(args, "--ro-bind", rp, rp)
		}
	}
	if cfg.RunTmpDir != "" {
		rp := resolveRealPath(cfg.RunTmpDir)
		if _, err := os.Stat(rp); err == nil {
			args = append(args, "--bind", rp, rp)
		}
		args = append(args,
			"--setenv", "TMPDIR", rp,
			"--setenv", "TMP", rp,
			"--setenv", "TEMP", rp,
		)
	}
	args = append(args, "--", cmdPath)
	args = append(args, cmdArgs...)
	return args
}

// NewOSExecWrapper returns an ExecWrapper that confines subprocesses with Seatbelt (macOS)
// or Bubblewrap (Linux) and applies isolated toolchain cache env vars.
func NewOSExecWrapper(baseCfg SandboxConfig) ExecWrapper {
	return func(ctx context.Context, cmd *exec.Cmd, spec RunSpec, readonly bool) (*exec.Cmd, error) {
		cfg := baseCfg
		cfg.ReadOnly = readonly || baseCfg.ReadOnly
		if spec.Workdir != "" {
			if cfg.WorkspacesRoot != "" && !isPathWithinRoot(spec.Workdir, cfg.WorkspacesRoot) {
				if !cfg.ReadOnly {
					return nil, fmt.Errorf("confine: writable workdir %q is outside workspaces root", spec.Workdir)
				}
			}
			if cfg.ReadOnly {
				cfg.ReadOnlyDenyPaths = append(append([]string(nil), baseCfg.ReadOnlyDenyPaths...), spec.Workdir)
			} else {
				cfg.AllowedWritePaths = append(append([]string(nil), baseCfg.AllowedWritePaths...), spec.Workdir)
				cfg.AllowedWritePaths = append(cfg.AllowedWritePaths, worktreeGitWritePaths(spec.Workdir, cfg.AlexHome, cfg.ManagedReposRoot)...)
			}
		}
		if len(spec.ExtraWritePaths) > 0 {
			for _, extra := range spec.ExtraWritePaths {
				extra = strings.TrimSpace(extra)
				if extra == "" {
					continue
				}
				if cfg.WorkspacesRoot != "" && !isPathWithinRoot(extra, cfg.WorkspacesRoot) {
					return nil, fmt.Errorf("confine: extra write path %q is outside workspaces root", extra)
				}
				if cfg.ReadOnly {
					cfg.ReadOnlyDenyPaths = append(cfg.ReadOnlyDenyPaths, extra)
				} else {
					cfg.AllowedWritePaths = append(cfg.AllowedWritePaths, extra)
					cfg.AllowedWritePaths = append(cfg.AllowedWritePaths, worktreeGitWritePaths(extra, cfg.AlexHome, cfg.ManagedReposRoot)...)
				}
			}
		}
		if strings.TrimSpace(spec.RunDir) != "" {
			runTmp := filepath.Join(spec.RunDir, "tmp")
			if err := os.MkdirAll(runTmp, 0o700); err != nil {
				return nil, fmt.Errorf("confine: create per-run tmp dir: %w", err)
			}
			cfg.RunDir = spec.RunDir
			cfg.RunTmpDir = runTmp
		}
		if !cfg.ReadOnly && strings.TrimSpace(cfg.ToolchainCacheDir) != "" {
			if err := os.MkdirAll(cfg.ToolchainCacheDir, 0o750); err != nil {
				return nil, fmt.Errorf("confine: create toolchain cache dir: %w", err)
			}
		}
		env := mergeEnv(cmd.Env, ToolchainEnv(cfg.ToolchainCacheDir))
		// A refusal hint only. Absence never authorizes a controlled handoff.
		if spec.RunID != "" {
			env = mergeEnv(env, map[string]string{"ALEX_MANAGED_RUN": "1"})
		}
		if cfg.RunTmpDir != "" {
			env = mergeEnv(env, map[string]string{
				"TMPDIR": cfg.RunTmpDir,
				"TMP":    cfg.RunTmpDir,
				"TEMP":   cfg.RunTmpDir,
			})
		}

		switch runtime.GOOS {
		case "darwin":
			sbPath, err := exec.LookPath("sandbox-exec")
			if err != nil {
				return nil, fmt.Errorf("confine.darwin: sandbox-exec not found: %w", err)
			}
			if cfg.RunTmpDir == "" {
				env = mergeEnv(env, map[string]string{"TMPDIR": "/tmp"})
			}
			profile := BuildSeatbeltProfile(cfg)
			wrappedArgs := append([]string{"-p", profile, cmd.Path}, cmd.Args[1:]...)
			wrapped := exec.CommandContext(ctx, sbPath, wrappedArgs...)
			wrapped.Dir = cmd.Dir
			wrapped.Env = env
			return wrapped, nil
		case "linux":
			bwrapPath, err := exec.LookPath("bwrap")
			if err != nil {
				return nil, fmt.Errorf("confine.linux: bwrap not found: %w", err)
			}
			wrappedArgs := BuildBwrapArgs(cfg, cmd.Path, cmd.Args[1:])
			wrapped := exec.CommandContext(ctx, bwrapPath, wrappedArgs...)
			wrapped.Dir = cmd.Dir
			wrapped.Env = env
			return wrapped, nil
		default:
			return nil, fmt.Errorf("confine: OS sandbox unsupported on %s (pass --no-sandbox only in trusted dev environments)", runtime.GOOS)
		}
	}
}

func isPathWithinRoot(target, root string) bool {
	absRoot := resolveRealPath(root)
	absTarget := resolveRealPath(target)
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func resolveRealPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != "" {
		return resolved
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// worktreeGitWritePaths detects if workdir is a git worktree (`.git` file with `gitdir: ...`)
// and returns the worktree's git metadata, object store, and alex branch ref directories so
// git status/add/commit inside the isolated worktree succeeds without exposing unrelated refs.
// Untrusted `.git` files pointing outside a genuine `/.git/worktrees/<name>` or inside AlexHome are rejected.
func worktreeGitWritePaths(workdir, alexHome, managedReposRoot string) []string {
	dotGit := filepath.Join(workdir, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil || info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return nil
	}
	line := strings.TrimSpace(string(raw))
	gitDir, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return nil
	}
	gitDir = strings.TrimSpace(gitDir)
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(workdir, gitDir)
	}
	gitDir = resolveRealPath(filepath.Clean(gitDir))
	// Accept either:
	//   1) external attached repo: <repo>/.git/worktrees/<name> strictly outside AlexHome
	//   2) Alex-managed bare mirror: <ManagedReposRoot>/<tenant>/<space_slug>/<repo_slug>.git/worktrees/<name>
	worktreesParent := filepath.Dir(gitDir)
	commonGit := filepath.Dir(worktreesParent)
	if filepath.Base(worktreesParent) != "worktrees" {
		return nil
	}
	inManagedMirror := managedReposRoot != "" &&
		strings.HasSuffix(filepath.Base(commonGit), ".git") &&
		filepath.Base(commonGit) != ".git" &&
		isPathWithinRoot(commonGit, managedReposRoot) &&
		isPathWithinRoot(gitDir, commonGit)
	if !inManagedMirror {
		if filepath.Base(commonGit) != ".git" {
			return nil
		}
		if alexHome != "" && isPathWithinRoot(gitDir, alexHome) {
			return nil
		}
	} else if alexHome != "" {
		// Defense in depth: never permit writing into Hub data even if ManagedReposRoot is misconfigured.
		if isPathWithinRoot(gitDir, filepath.Join(alexHome, "hubs")) {
			return nil
		}
	}
	alexHeadsRef := filepath.Join(commonGit, "refs", "heads", "alex")
	alexRef := filepath.Join(commonGit, "refs", "alex")
	alexHeadsLog := filepath.Join(commonGit, "logs", "refs", "heads", "alex")
	alexLog := filepath.Join(commonGit, "logs", "refs", "alex")
	for _, dir := range []string{alexHeadsRef, alexRef, alexHeadsLog, alexLog} {
		if mkErr := os.MkdirAll(dir, 0o750); mkErr != nil {
			continue
		}
	}
	return []string{
		gitDir,
		filepath.Join(commonGit, "objects"),
		alexHeadsRef,
		alexRef,
		alexHeadsLog,
		alexLog,
	}
}
