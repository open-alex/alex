package driver

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	ManagedReposRoot string
	// AllowedWriteRoots is an operator-configured allowlist from node.toml permitting writable
	// attached plain-directory mounts under those roots. Empty by default (fail-closed).
	AllowedWriteRoots []string
	DenyPaths         []string
	AllowedWritePaths []string
	ReadOnlyDenyPaths []string
	HarnessStatePaths []string
	ToolchainCacheDir string
	RunDir            string
	RunTmpDir         string
	// PrincipalStateDir is the sole principal-scoped CLI session/state directory granted
	// read+write access inside the sandbox (including ReadOnly runs) while sibling principals
	// and host CLI session stores remain physically denied.
	PrincipalStateDir string
	// PrincipalPinMounts lists os.Root-verified per-run kernel bind mounts (host auth/config
	// files, forbidden instruction/hook/skill guards, and ReadOnly Claude memory pins) applied
	// inside PrincipalStateDir on Linux Bubblewrap after binding harness runtime dirs.
	PrincipalPinMounts []BwrapPinMount
	// StaticRulesDir is the single content-addressed AGY L0 rules directory granted read-only
	// access while sibling hash directories under static/rules remain denied.
	StaticRulesDir string
	// HostCodexHome optionally overrides the default host ~/.codex directory inspected for
	// read-only model catalog and provider auth helper files.
	HostCodexHome     string
	ReadOnly          bool
	ExternalAssistant bool
}

// DefaultHarnessStatePaths returns narrow user cache directories (never host CLI config/session
// directories such as ~/.claude, ~/.codex, or ~/.gemini, which are now isolated per principal).
func DefaultHarnessStatePaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".cache"),
		filepath.Join(home, "Library", "Caches"),
	}
}

// hostHarnessDenyAllPaths denies the ENTIRE host-global CLI directories and ~/.claude.json
// by default (preventing reads of paste-cache, shell-snapshots, CLAUDE.md, AGENTS.md, hooks.json,
// ~/.claude.json project metadata, conversations, scratch, or logs). Only the minimal auth/runtime
// allowlist in hostHarnessAuthReadAllowPaths() is re-opened read-only.
func hostHarnessDenyAllPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".claude"),
		filepath.Join(home, ".claude.json"),
		filepath.Join(home, ".codex"),
		filepath.Join(home, ".gemini"),
	}
}

func hostHarnessMetadataParents() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".claude"),
		filepath.Join(home, ".codex"),
		filepath.Join(home, ".gemini"),
		filepath.Join(home, ".gemini", "antigravity-cli"),
		filepath.Join(home, ".gemini", "antigravity"),
	}
}

// hostHarnessAuthReadAllowPaths enumerates the narrow read-only host auth/runtime allowlist
// matching the symlinks created in internal/driver/principal.go.
func hostHarnessAuthReadAllowPaths(extraCodexHome string) []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	codexDir := filepath.Join(home, ".codex")
	paths := []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".claude", ".credentials.json"),
		filepath.Join(home, ".claude", "credentials.json"),
		filepath.Join(codexDir, "auth.json"),
		filepath.Join(codexDir, "config.toml"),
		filepath.Join(codexDir, "credentials.json"),
		filepath.Join(codexDir, "models_cache.json"),
		filepath.Join(home, ".gemini", "config"),
		filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"),
		filepath.Join(home, ".gemini", "antigravity-cli", "builtin"),
		filepath.Join(home, ".gemini", "antigravity-cli", "bin"),
		filepath.Join(home, ".gemini", "antigravity-cli", "cache"),
		filepath.Join(home, ".gemini", "antigravity-cli", "installation_id"),
		filepath.Join(home, ".gemini", "antigravity-cli", "jetski_state.pbtxt"),
		filepath.Join(home, ".gemini", "antigravity", "antigravity_state.pbtxt"),
		filepath.Join(home, ".gemini", "antigravity", "jetski_state.pbtxt"),
		filepath.Join(home, ".gemini", "antigravity", "installation_id"),
		filepath.Join(home, ".gemini", "antigravity", "lib"),
		filepath.Join(home, ".gemini", "antigravity", "bin"),
		filepath.Join(home, ".gemini", "antigravity", "builtin"),
		filepath.Join(home, ".gemini", "antigravity", "cache"),
	}
	codexDirs := []string{codexDir}
	if extra := strings.TrimSpace(extraCodexHome); extra != "" && resolveRealPath(extra) != resolveRealPath(codexDir) {
		codexDirs = append(codexDirs, extra)
	}
	for _, dir := range codexDirs {
		if catalog := codexModelCatalogPath(dir); catalog != "" {
			paths = append(paths, catalog)
		}
		paths = append(paths, codexProviderAuthReadPaths(dir)...)
	}
	return paths
}

// principalSessionWriteSubpaths returns ONLY the session-storage subdirectories/files inside
// PrincipalStateDir that ReadOnly runs are permitted to write (blocking CLAUDE.md, AGENTS.md,
// hooks, skills, agents, prompts, settings.json, config.toml, etc.).
func principalSessionWriteSubpaths(principalDir string) []string {
	if strings.TrimSpace(principalDir) == "" {
		return nil
	}
	claudeDir := filepath.Join(principalDir, "claude")
	codexDir := filepath.Join(principalDir, "codex")
	agyCLI := filepath.Join(principalDir, "agy_home", ".gemini", "antigravity-cli")
	return []string{
		filepath.Join(claudeDir, "projects"),
		filepath.Join(claudeDir, "sessions"),
		filepath.Join(claudeDir, "session-env"),
		filepath.Join(claudeDir, "backups"),
		filepath.Join(claudeDir, "debug"),
		filepath.Join(claudeDir, "todos"),
		filepath.Join(claudeDir, "file-history"),
		filepath.Join(claudeDir, "plans"),
		filepath.Join(claudeDir, "shell-snapshots"),
		filepath.Join(claudeDir, "paste-cache"),
		filepath.Join(claudeDir, "history.jsonl"),
		filepath.Join(codexDir, "sessions"),
		filepath.Join(codexDir, "shell_snapshots"),
		filepath.Join(codexDir, "sqlite"),
		filepath.Join(codexDir, "tmp"),
		filepath.Join(codexDir, ".tmp"),
		filepath.Join(codexDir, "thread-writer-locks"),
		filepath.Join(codexDir, "project-metadata-locks"),
		filepath.Join(codexDir, "rollout-migrations"),
		filepath.Join(codexDir, ".sandbox_migration"),
		filepath.Join(codexDir, "history.jsonl"),
		filepath.Join(codexDir, "models_cache.json"),
		filepath.Join(codexDir, "installation_id"),
		filepath.Join(codexDir, "version.json"),
		filepath.Join(agyCLI, "conversations"),
		filepath.Join(agyCLI, "brain"),
		filepath.Join(agyCLI, "log"),
		filepath.Join(agyCLI, "presence"),
		filepath.Join(agyCLI, "implicit"),
		filepath.Join(agyCLI, "crashes"),
		filepath.Join(agyCLI, "updater"),
		filepath.Join(agyCLI, "conversation_summaries.db"),
		filepath.Join(agyCLI, "conversation_summaries.db-shm"),
		filepath.Join(agyCLI, "conversation_summaries.db-wal"),
		filepath.Join(agyCLI, "cli.log"),
		filepath.Join(agyCLI, "jetbox_summaries_proto.pb"),
		filepath.Join(agyCLI, "last_check.timestamp"),
	}
}

// writeSBPLPrincipalSessionRegexes emits narrow file-write regex rules for SQLite/state files
// created directly under <principalDir>/{codex,claude} during ReadOnly runs while strictly
// excluding instruction/hook/config files.
func writeSBPLPrincipalSessionRegexes(b *strings.Builder, principalDir string) {
	if strings.TrimSpace(principalDir) == "" {
		return
	}
	emitForDir := func(dir string, suffixes []string) {
		dirs := []string{resolveRealPath(dir)}
		if dirs[0] != dir {
			dirs = append(dirs, dir)
		}
		for _, d := range dirs {
			escapedDir := strings.ReplaceAll(regexp.QuoteMeta(d), `"`, `\"`)
			prefix := "^" + escapedDir + "/"
			for _, suffix := range suffixes {
				fmt.Fprintf(b, "(allow file-write* (regex #\"%s\"))\n", prefix+suffix)
			}
		}
	}
	emitForDir(filepath.Join(principalDir, "codex"), []string{
		`(state|thread_history|turn_metadata|logs|queue|goals|memories)_[0-9]+\.sqlite(-shm|-wal|-journal)?$`,
		`session_index\.jsonl(\.lock)?$`,
		`\.codex-global-state\.json(\.bak|\.tmp)?$`,
		`auth\.json\.lock$`,
	})
	emitForDir(filepath.Join(principalDir, "claude"), []string{
		`\.claude\.json(\.(tmp|backup)\.[^/]+)?$`,
	})
}

// writeSBPLReadOnlyPrincipalMemoryDenies blocks ReadOnly runs from writing auto-loaded memory
// files inside Claude's projects/*/memory/. (Codex 0.174.x StateRuntime::init requires opening
// memories_1.sqlite before thread_history_1.sqlite for `exec resume`; Codex ReadOnly runs instead
// enforce `-c features.memories=false` and purge stale memories_*.sqlite* before each run.)
func writeSBPLReadOnlyPrincipalMemoryDenies(b *strings.Builder, principalDir string) {
	if strings.TrimSpace(principalDir) == "" {
		return
	}
	emitDeny := func(dir, suffix string) {
		dirs := []string{resolveRealPath(dir)}
		if dirs[0] != dir {
			dirs = append(dirs, dir)
		}
		for _, d := range dirs {
			escapedDir := strings.ReplaceAll(regexp.QuoteMeta(d), `"`, `\"`)
			fmt.Fprintf(b, "(deny file-write* (regex #\"^%s/%s\"))\n", escapedDir, suffix)
		}
	}
	emitDeny(filepath.Join(principalDir, "claude", "projects"), `[^/]+/memory(/.*)?$`)
}

func principalDeniedWritePaths(principalDir string) []string {
	if strings.TrimSpace(principalDir) == "" {
		return nil
	}
	roots := []string{
		filepath.Join(principalDir, "claude"),
		filepath.Join(principalDir, "codex"),
		filepath.Join(principalDir, "agy_home"),
		filepath.Join(principalDir, "agy_home", ".gemini"),
		filepath.Join(principalDir, "agy_home", ".gemini", "antigravity-cli"),
	}
	protected := append(append([]string(nil), principalForbiddenInstructionEntries...),
		"settings.json", "config.toml", "auth.json", "credentials.json", ".credentials.json",
	)
	out := make([]string, 0, len(roots)*len(protected))
	for _, r := range roots {
		for _, name := range protected {
			out = append(out, filepath.Join(r, name))
		}
	}
	return out
}

// bwrapPrincipalReadOnlyRuntimeDirs returns the narrow harness state roots inside
// PrincipalStateDir that Linux Bubblewrap mounts writable so CLIs can create and atomically
// rename SQLite/WAL/lock state files (which require directory write on Linux). Only real
// non-symlink directory chains verified via os.OpenRoot are returned.
func bwrapPrincipalReadOnlyRuntimeDirs(principalDir string) []string {
	if strings.TrimSpace(principalDir) == "" {
		return nil
	}
	root, err := openPrincipalRoot(principalDir, false)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }() //nolint:errcheck // read-only root fd
	realPrincipal := resolveRealPath(principalDir)
	rels := []string{
		"codex",
		"claude",
		"agy_home/.gemini/antigravity-cli",
	}
	out := make([]string, 0, len(rels))
	for _, rel := range rels {
		if !isRealDirChainInRoot(root, rel) {
			continue
		}
		full := filepath.Join(realPrincipal, filepath.FromSlash(rel))
		if isPathWithinRoot(resolveRealPath(full), realPrincipal) {
			out = append(out, full)
		}
	}
	return out
}

// existingClaudeProjectMemoryDirs lists genuine non-symlink `<principalDir>/claude/projects/*/memory`
// directories strictly inside principalDir via os.OpenRoot so Linux Bubblewrap can pin them
// read-only during ReadOnly runs without ever following agent-planted symlinks onto the host.
func existingClaudeProjectMemoryDirs(principalDir string) []string {
	if strings.TrimSpace(principalDir) == "" {
		return nil
	}
	root, err := openPrincipalRoot(principalDir, false)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }() //nolint:errcheck // read-only root fd
	if !isRealDirChainInRoot(root, "claude/projects") {
		return nil
	}
	d, err := root.Open("claude/projects")
	if err != nil {
		return nil
	}
	entries, readErr := d.ReadDir(-1)
	_ = d.Close() //nolint:errcheck // best-effort close
	if readErr != nil {
		return nil
	}
	realPrincipal := resolveRealPath(principalDir)
	var out []string
	for _, e := range entries {
		name := e.Name()
		if name == "" || name == "." || name == ".." {
			continue
		}
		projRel := "claude/projects/" + name
		pInfo, pErr := root.Lstat(projRel)
		if pErr != nil || pInfo.Mode()&os.ModeSymlink != 0 || !pInfo.IsDir() {
			continue
		}
		memRel := projRel + "/memory"
		mInfo, mErr := root.Lstat(memRel)
		if mErr != nil || mInfo.Mode()&os.ModeSymlink != 0 || !mInfo.IsDir() {
			continue
		}
		full := filepath.Join(realPrincipal, "claude", "projects", name, "memory")
		realMem := resolveRealPath(full)
		if realMem != full || !isPathWithinRoot(realMem, realPrincipal) {
			continue
		}
		out = append(out, realMem)
	}
	return out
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

// strictPersistenceWriteDenyPaths lists host persistence targets (LaunchAgents, shell startup
// scripts, user binaries, keychains) that must ALWAYS be write-denied at the OS sandbox layer
// regardless of any operator-configured allowed_write_roots or sandbox_writable_paths.
func strictPersistenceWriteDenyPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, "Library", "LaunchAgents"),
		filepath.Join(home, "Library", "LaunchDaemons"),
		filepath.Join(home, "Library", "StartupItems"),
		filepath.Join(home, "Library", "Keychains"),
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".local", "share", "applications"),
		filepath.Join(home, ".systemd"),
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".zprofile"),
		filepath.Join(home, ".bash_profile"),
		filepath.Join(home, ".profile"),
		filepath.Join(home, ".zshenv"),
		filepath.Join(home, ".gitconfig"),
	}
}

// defaultPersistenceHostPaths lists host persistence, user configuration, and executable
// directories that must NEVER be mounted or granted write access as attached directories.
// Kept separate from defaultSensitiveHostPaths so read-only CLI tooling is not broken.
func defaultPersistenceHostPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, "Library", "LaunchAgents"),
		filepath.Join(home, "Library", "LaunchDaemons"),
		filepath.Join(home, "Library", "Application Support"),
		filepath.Join(home, "Library", "Preferences"),
		filepath.Join(home, "Library", "StartupItems"),
		filepath.Join(home, "Library", "Keychains"),
		filepath.Join(home, ".config"),
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".local", "share", "applications"),
		filepath.Join(home, ".systemd"),
		filepath.Join(home, ".claude"),
		filepath.Join(home, ".claude.json"),
		filepath.Join(home, ".codex"),
		filepath.Join(home, ".gemini"),
		filepath.Join(home, ".oh-my-zsh"),
		filepath.Join(home, ".zinit"),
		filepath.Join(home, ".zim"),
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".zprofile"),
		filepath.Join(home, ".bash_profile"),
		filepath.Join(home, ".profile"),
		filepath.Join(home, ".zshenv"),
		filepath.Join(home, ".tmux.conf"),
		filepath.Join(home, ".vimrc"),
		filepath.Join(home, ".gitconfig"),
	}
}

// IsSensitiveHostPath reports whether target falls inside AlexHome, any host credential path
// (such as ~/.ssh, ~/.aws, ~/.gnupg, ~/.kube), any host persistence/config directory
// (such as ~/Library/LaunchAgents, ~/.config, ~/.local/bin), or is the filesystem root/user home itself.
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
	for _, persist := range defaultPersistenceHostPaths() {
		if isPathWithinRoot(realTarget, persist) {
			return true
		}
	}
	for _, sysDir := range []string{
		"/etc", "/private/etc", "/var/root", "/root", "/proc", "/sys", "/dev",
		"/Library/LaunchAgents", "/Library/LaunchDaemons",
		"/usr/local/bin", "/opt/homebrew/bin", "/var/spool/cron",
	} {
		if isPathWithinRoot(realTarget, sysDir) {
			return true
		}
	}
	return false
}

// IsSensitiveWriteTarget reports whether target is sensitive itself OR is an ancestor of any
// sensitive/persistence host directory (such as ~/Library or ~/.local), preventing writable
// directory mounts or node.toml allowed_write_roots from opening LaunchAgents/shell-rc paths.
func IsSensitiveWriteTarget(target, alexHome string) bool {
	if IsSensitiveHostPath(target, alexHome) {
		return true
	}
	realTarget := resolveRealPath(filepath.Clean(target))
	if alexHome != "" && isPathWithinRoot(alexHome, realTarget) {
		return true
	}
	for _, sensitive := range defaultSensitiveHostPaths() {
		if isPathWithinRoot(sensitive, realTarget) {
			return true
		}
	}
	for _, persist := range defaultPersistenceHostPaths() {
		if isPathWithinRoot(persist, realTarget) {
			return true
		}
	}
	return false
}

func isWithinAllowedWriteRoot(realTarget string, allowedRoots []string, alexHome string) bool {
	if len(allowedRoots) == 0 {
		return false
	}
	for _, root := range allowedRoots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		if root == "~" || strings.HasPrefix(root, "~/") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				root = filepath.Join(home, strings.TrimPrefix(root, "~"))
			}
		}
		if !filepath.IsAbs(root) || IsSensitiveWriteTarget(root, alexHome) {
			continue
		}
		realRoot := resolveRealPath(filepath.Clean(root))
		if IsSensitiveWriteTarget(realRoot, alexHome) {
			continue
		}
		if isPathWithinRoot(realTarget, realRoot) {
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
			// Deny node.toml (may contain harness API keys), node logs, and all sibling nodes dynamically.
			nodeDir := filepath.Join(cfg.AlexHome, "nodes", cfg.NodeID)
			denies = append(denies,
				filepath.Join(nodeDir, "node.toml"),
				filepath.Join(nodeDir, "logs"),
			)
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
					filepath.Join(hubScopeDir, "manifests"),
					filepath.Join(hubScopeDir, "principals"),
					filepath.Join(hubScopeDir, "static", "rules"),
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
	denies = append(denies, hostHarnessDenyAllPaths()...)
	if cfg.ExternalAssistant {
		denies = append(denies, externalAssistantPersonalDenyPaths()...)
	}
	return denies
}

// externalAssistantPersonalDenyPaths returns personal host directories physically denied for
// Tier-2 external whitelist assistant runs (both mcp_only and local_readonly) across macOS Seatbelt
// and Linux Bubblewrap (A11.2).
func externalAssistantPersonalDenyPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, "Documents"),
		filepath.Join(home, "Desktop"),
		filepath.Join(home, "Downloads"),
		filepath.Join(home, ".config"),
		filepath.Join(home, ".kube"),
		filepath.Join(home, ".docker"),
		filepath.Join(home, ".gnupg"),
		filepath.Join(home, ".netrc"),
		filepath.Join(home, ".lark-cli"),
	}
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
	// Isolate sibling workspaces under WorkspacesRoot (other Runs/Tenants/Spaces): deny all reads & writes
	// under WorkspacesRoot, then re-open ONLY this run's explicitly allowed workspace paths (with metadata-only
	// ancestor traversal so realpath/getcwd work without listing sibling runs).
	if cfg.WorkspacesRoot != "" {
		writeSBPLPathRule(&b, "deny", "file-read* file-write*", cfg.WorkspacesRoot)
		for _, wp := range collectRunWorkspacePaths(cfg) {
			writeSBPLAncestorMetadata(&b, cfg.WorkspacesRoot, wp)
			writeSBPLPathRule(&b, "allow", "file-read*", wp)
			if cfg.ReadOnly {
				writeSBPLPathRule(&b, "deny", "file-write*", wp)
			} else {
				writeSBPLPathRule(&b, "allow", "file-write*", wp)
			}
		}
	}
	// Narrow read-only allowlist for host CLI auth/config/runtime files referenced by principal symlinks.
	for _, parent := range hostHarnessMetadataParents() {
		abs := resolveRealPath(parent)
		fmt.Fprintf(&b, "(allow file-read-metadata (literal %q))\n", abs)
		if abs != parent {
			fmt.Fprintf(&b, "(allow file-read-metadata (literal %q))\n", parent)
		}
	}
	for _, allow := range hostHarnessAuthReadAllowPaths(cfg.HostCodexHome) {
		writeSBPLPathRule(&b, "allow", "file-read*", allow)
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
	// Grant this run access to ONLY its own principal-isolated CLI state dir:
	// - ReadOnly runs can write ONLY to explicit session-storage subpaths (never CLAUDE.md/AGENTS.md/hooks/skills).
	// - Writable runs still cannot write instruction/hook/config files inside PrincipalStateDir.
	if cfg.PrincipalStateDir != "" && principalPathAllowed(cfg, cfg.PrincipalStateDir) {
		writeSBPLAncestorMetadata(&b, principalsRoot(cfg), cfg.PrincipalStateDir)
		writeSBPLPathRule(&b, "allow", "file-read*", cfg.PrincipalStateDir)
		if cfg.ReadOnly {
			for _, wp := range principalSessionWriteSubpaths(cfg.PrincipalStateDir) {
				writeSBPLPathRule(&b, "allow", "file-write*", wp)
			}
			writeSBPLPrincipalSessionRegexes(&b, cfg.PrincipalStateDir)
			writeSBPLReadOnlyPrincipalMemoryDenies(&b, cfg.PrincipalStateDir)
		} else {
			for _, rtDir := range []string{
				filepath.Join(cfg.PrincipalStateDir, "codex"),
				filepath.Join(cfg.PrincipalStateDir, "claude"),
				filepath.Join(cfg.PrincipalStateDir, "agy_home", ".gemini", "antigravity-cli"),
			} {
				absRT := resolveRealPath(rtDir)
				fmt.Fprintf(&b, "(allow file-write* (subpath %q))\n", absRT)
				if absRT != rtDir {
					fmt.Fprintf(&b, "(allow file-write* (subpath %q))\n", rtDir)
				}
			}
		}
		for _, blocked := range principalDeniedWritePaths(cfg.PrincipalStateDir) {
			writeSBPLPathRule(&b, "deny", "file-write*", blocked)
		}
	}
	// Grant read-only access to ONLY this run's content-addressed AGY L0 rules dir (siblings stay denied).
	if cfg.StaticRulesDir != "" && staticRulesPathAllowed(cfg, cfg.StaticRulesDir) {
		writeSBPLAncestorMetadata(&b, staticRulesRoot(cfg), cfg.StaticRulesDir)
		writeSBPLPathRule(&b, "allow", "file-read*", cfg.StaticRulesDir)
	}
	// Hard-deny writes to host persistence targets LAST (SBPL last-match-wins) so no misconfigured
	// allowed_write_roots or sandbox_writable_paths can ever allow LaunchAgent/shell-rc persistence.
	for _, p := range strictPersistenceWriteDenyPaths() {
		writeSBPLPathRule(&b, "deny", "file-write*", p)
	}
	// Hard-deny writes to worktree admin control files (commondir, gitdir, config, config.worktree)
	// inside any allowed git worktree admin directory so sandboxed runs cannot redirect common dir.
	for _, wp := range cfg.AllowedWritePaths {
		realWP := resolveRealPath(wp)
		if filepath.Base(filepath.Dir(realWP)) == "worktrees" {
			for _, ctrl := range []string{"commondir", "gitdir", "config", "config.worktree"} {
				writeSBPLPathRule(&b, "deny", "file-write*", filepath.Join(realWP, ctrl))
			}
		}
	}
	return b.String()
}

func principalsRoot(cfg SandboxConfig) string {
	if cfg.AlexHome != "" && cfg.NodeID != "" && cfg.HubRef != "" {
		return filepath.Join(cfg.AlexHome, "nodes", cfg.NodeID, "hubs", cfg.HubRef, "principals")
	}
	return ""
}

func staticRulesRoot(cfg SandboxConfig) string {
	if cfg.AlexHome != "" && cfg.NodeID != "" && cfg.HubRef != "" {
		return filepath.Join(cfg.AlexHome, "nodes", cfg.NodeID, "hubs", cfg.HubRef, "static", "rules")
	}
	return ""
}

func principalPathAllowed(cfg SandboxConfig, p string) bool {
	root := principalsRoot(cfg)
	if root == "" {
		return true
	}
	absRoot := resolveRealPath(root)
	absP := resolveRealPath(p)
	return absP != absRoot && isPathWithinRoot(absP, absRoot)
}

func staticRulesPathAllowed(cfg SandboxConfig, p string) bool {
	root := staticRulesRoot(cfg)
	if root == "" {
		return true
	}
	absRoot := resolveRealPath(root)
	absP := resolveRealPath(p)
	return absP != absRoot && isPathWithinRoot(absP, absRoot)
}

func writeSBPLAncestorMetadata(b *strings.Builder, root, leaf string) {
	if root == "" || leaf == "" {
		return
	}
	absRoot := resolveRealPath(root)
	cur := filepath.Dir(resolveRealPath(leaf))
	var dirs []string
	for cur != "" && cur != filepath.Dir(cur) {
		dirs = append(dirs, cur)
		if cur == absRoot {
			break
		}
		cur = filepath.Dir(cur)
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		fmt.Fprintf(b, "(allow file-read-metadata (literal %q))\n", dirs[i])
	}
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

func collectRunWorkspacePaths(cfg SandboxConfig) []string {
	if cfg.WorkspacesRoot == "" {
		return nil
	}
	candidates := make([]string, 0, len(cfg.AllowedWritePaths)+len(cfg.ReadOnlyDenyPaths))
	candidates = append(candidates, cfg.AllowedWritePaths...)
	candidates = append(candidates, cfg.ReadOnlyDenyPaths...)
	out := make([]string, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	absRoot := resolveRealPath(cfg.WorkspacesRoot)
	for _, p := range candidates {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		absP := resolveRealPath(p)
		if absP == absRoot || !isPathWithinRoot(absP, absRoot) {
			continue
		}
		if _, dup := seen[absP]; dup {
			continue
		}
		seen[absP] = struct{}{}
		out = append(out, p)
	}
	return out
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
	if cfg.PrincipalStateDir != "" {
		probePaths = append(probePaths, resolveRealPath(cfg.PrincipalStateDir))
	}
	for _, pin := range cfg.PrincipalPinMounts {
		if pin.Src != "" {
			probePaths = append(probePaths, resolveRealPath(pin.Src))
		}
	}
	if cfg.StaticRulesDir != "" {
		probePaths = append(probePaths, resolveRealPath(cfg.StaticRulesDir))
	}
	for _, allow := range hostHarnessAuthReadAllowPaths(cfg.HostCodexHome) {
		if allow != "" {
			probePaths = append(probePaths, resolveRealPath(allow))
		}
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
	deniedDirs := hostHarnessDenyAllPaths()
	for _, allow := range hostHarnessAuthReadAllowPaths(cfg.HostCodexHome) {
		rp := resolveRealPath(allow)
		if _, err := os.Stat(rp); err == nil {
			args = append(args, "--ro-bind", rp, rp)
			dst := filepath.Join(resolveRealPath(filepath.Dir(allow)), filepath.Base(allow))
			if dst != rp {
				for _, dd := range deniedDirs {
					if isPathWithinRoot(dst, dd) {
						args = append(args, "--ro-bind", rp, dst)
						break
					}
				}
			}
		}
	}
	// Mask sibling workspaces under WorkspacesRoot with tmpfs and re-bind ONLY this run's workspace paths.
	if cfg.WorkspacesRoot != "" {
		wsRP := resolveRealPath(cfg.WorkspacesRoot)
		if info, err := os.Stat(wsRP); err == nil && info.IsDir() {
			args = append(args, "--tmpfs", wsRP)
			for _, wp := range collectRunWorkspacePaths(cfg) {
				rp := resolveRealPath(wp)
				if _, sErr := os.Stat(rp); sErr != nil {
					continue
				}
				if cfg.ReadOnly {
					args = append(args, "--ro-bind", rp, rp)
				} else {
					args = append(args, "--bind", rp, rp)
				}
			}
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
			"--setenv", "CLAUDE_CODE_TMPDIR", rp,
		)
	}
	if cfg.PrincipalStateDir != "" && principalPathAllowed(cfg, cfg.PrincipalStateDir) {
		rp := resolveRealPath(cfg.PrincipalStateDir)
		if info, err := os.Lstat(rp); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
			// Keep the principal root itself --ro-bind in BOTH ReadOnly and Writable modes so
			// runs can never replace top-level codex/claude/agy_home dirs with host symlinks or
			// mutate agy_home/.gitconfig/.config. Bind ONLY os.Root-verified harness runtime dirs
			// writable, then overlay kernel-pinned --ro-bind mounts for host auth/config files,
			// forbidden instruction/hook/skill paths, and ReadOnly Claude project memory dirs.
			args = append(args, "--ro-bind", rp, rp)
			for _, rtDir := range bwrapPrincipalReadOnlyRuntimeDirs(cfg.PrincipalStateDir) {
				args = append(args, "--bind", rtDir, rtDir)
			}
			for _, pin := range cfg.PrincipalPinMounts {
				if pin.Src == "" || pin.Dst == "" {
					continue
				}
				dstClean := filepath.Clean(pin.Dst)
				if !isPathWithinRoot(dstClean, rp) || dstClean == rp {
					continue
				}
				dstInfo, dErr := os.Lstat(dstClean)
				if dErr != nil || dstInfo.Mode()&os.ModeSymlink != 0 {
					continue
				}
				srcReal := resolveRealPath(pin.Src)
				if _, sErr := os.Stat(srcReal); sErr != nil {
					continue
				}
				if pin.ReadOnly {
					args = append(args, "--ro-bind", srcReal, dstClean)
				} else {
					args = append(args, "--bind", srcReal, dstClean)
				}
			}
			if cfg.ReadOnly && len(cfg.PrincipalPinMounts) == 0 {
				// Fallback defense-in-depth when callers construct SandboxConfig directly in tests.
				for _, memDir := range existingClaudeProjectMemoryDirs(cfg.PrincipalStateDir) {
					args = append(args, "--ro-bind", memDir, memDir)
				}
			}
		}
	}
	if cfg.StaticRulesDir != "" && staticRulesPathAllowed(cfg, cfg.StaticRulesDir) {
		rp := resolveRealPath(cfg.StaticRulesDir)
		if _, err := os.Stat(rp); err == nil {
			args = append(args, "--ro-bind", rp, rp)
		}
	}
	if !cfg.ReadOnly {
		// Pin worktree admin control files read-only AFTER all --bind rules so Linux sandboxed
		// runs cannot modify, unlink, or race-swap commondir/gitdir (closing Linux TOCTOU).
		for _, wp := range cfg.AllowedWritePaths {
			if wp == "" {
				continue
			}
			realWP := resolveRealPath(wp)
			if filepath.Base(filepath.Dir(realWP)) == "worktrees" {
				for _, ctrl := range []string{"commondir", "gitdir", "config.worktree"} {
					ctrlPath := filepath.Join(realWP, ctrl)
					if _, sErr := os.Stat(ctrlPath); sErr == nil {
						args = append(args, "--ro-bind", ctrlPath, ctrlPath)
					}
				}
			}
		}
		// Keep host persistence paths read-only in bwrap as well (matching Seatbelt).
		for _, p := range strictPersistenceWriteDenyPaths() {
			rp := resolveRealPath(p)
			if _, sErr := os.Stat(rp); sErr == nil {
				args = append(args, "--ro-bind", rp, rp)
			}
		}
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
		cfg.ExternalAssistant = spec.ExternalAssistant || baseCfg.ExternalAssistant
		if cfg.ExternalAssistant {
			cfg.ReadOnly = true
		}
		cfg.AllowedWritePaths = slices.Clone(baseCfg.AllowedWritePaths)
		cfg.ReadOnlyDenyPaths = slices.Clone(baseCfg.ReadOnlyDenyPaths)
		registeredDirs := make(map[string]struct{}, len(spec.RegisteredDirWritePaths))
		for _, reg := range spec.RegisteredDirWritePaths {
			reg = strings.TrimSpace(reg)
			if reg == "" || !filepath.IsAbs(reg) || IsSensitiveWriteTarget(reg, cfg.AlexHome) {
				return nil, fmt.Errorf("confine: invalid registered directory mount %q", reg)
			}
			realReg := resolveRealPath(filepath.Clean(reg))
			if IsSensitiveWriteTarget(realReg, cfg.AlexHome) {
				return nil, fmt.Errorf("confine: registered directory mount %q resolves inside protected path", reg)
			}
			info, sErr := os.Stat(realReg)
			if sErr != nil || !info.IsDir() {
				return nil, fmt.Errorf("confine: registered directory mount %q is unavailable", reg)
			}
			if !cfg.ReadOnly && cfg.WorkspacesRoot != "" && !isPathWithinRoot(realReg, cfg.WorkspacesRoot) {
				if !isWithinAllowedWriteRoot(realReg, cfg.AllowedWriteRoots, cfg.AlexHome) {
					return nil, fmt.Errorf("confine: writable directory mount %q is outside workspaces root and not permitted by node.toml allowed_write_roots", reg)
				}
			}
			registeredDirs[realReg] = struct{}{}
			if cfg.ReadOnly {
				cfg.ReadOnlyDenyPaths = append(cfg.ReadOnlyDenyPaths, realReg)
			}
		}
		isRegisteredDir := func(p string) bool {
			if len(registeredDirs) == 0 {
				return false
			}
			_, ok := registeredDirs[resolveRealPath(filepath.Clean(p))]
			return ok
		}
		if spec.Workdir != "" {
			if cfg.WorkspacesRoot != "" && !isPathWithinRoot(spec.Workdir, cfg.WorkspacesRoot) && !isRegisteredDir(spec.Workdir) {
				if !cfg.ReadOnly {
					return nil, fmt.Errorf("confine: writable workdir %q is outside workspaces root", spec.Workdir)
				}
			}
			if cfg.ReadOnly {
				cfg.ReadOnlyDenyPaths = append(cfg.ReadOnlyDenyPaths, spec.Workdir)
			} else {
				cfg.AllowedWritePaths = append(cfg.AllowedWritePaths, spec.Workdir)
				cfg.AllowedWritePaths = append(cfg.AllowedWritePaths, worktreeGitWritePaths(spec.Workdir, cfg.AlexHome, cfg.ManagedReposRoot)...)
			}
		}
		if len(spec.ExtraWritePaths) > 0 {
			for _, extra := range spec.ExtraWritePaths {
				extra = strings.TrimSpace(extra)
				if extra == "" {
					continue
				}
				if cfg.WorkspacesRoot != "" && !isPathWithinRoot(extra, cfg.WorkspacesRoot) && !isRegisteredDir(extra) {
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
		if strings.TrimSpace(spec.PrincipalStateDir) != "" {
			if err := os.MkdirAll(spec.PrincipalStateDir, 0o700); err != nil {
				return nil, fmt.Errorf("confine: create principal state dir: %w", err)
			}
			cfg.PrincipalStateDir = spec.PrincipalStateDir
		}
		if strings.TrimSpace(spec.StaticRulesDir) != "" {
			cfg.StaticRulesDir = spec.StaticRulesDir
		}
		if strings.TrimSpace(spec.HostCodexHome) != "" {
			cfg.HostCodexHome = spec.HostCodexHome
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
				"TMPDIR":             cfg.RunTmpDir,
				"TMP":                cfg.RunTmpDir,
				"TEMP":               cfg.RunTmpDir,
				"CLAUDE_CODE_TMPDIR": cfg.RunTmpDir,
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
			if cfg.PrincipalStateDir != "" && principalPathAllowed(cfg, cfg.PrincipalStateDir) {
				pinHostEnv := os.Environ()
				if overrides := map[string]string{}; spec.HostCodexHome != "" || spec.HostClaudeConfigDir != "" {
					if spec.HostCodexHome != "" {
						overrides["CODEX_HOME"] = spec.HostCodexHome
					}
					if spec.HostClaudeConfigDir != "" {
						overrides["CLAUDE_CONFIG_DIR"] = spec.HostClaudeConfigDir
					}
					pinHostEnv = mergeEnv(pinHostEnv, overrides)
				}
				pins, pinErr := PreparePrincipalBwrapPins(cfg.PrincipalStateDir, cfg.RunDir, spec.Workdir, cfg.ReadOnly, pinHostEnv)
				if pinErr != nil {
					return nil, fmt.Errorf("confine.linux: prepare principal pins: %w", pinErr)
				}
				cfg.PrincipalPinMounts = pins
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
	// Verify `<gitDir>/gitdir` points back to this exact `<workdir>/.git` so a prior run cannot
	// forge `<workdir>/.git` to acquire write access to another repository or space's git admin dir.
	backFile := filepath.Join(gitDir, "gitdir")
	backInfo, backStatErr := os.Lstat(backFile)
	if backStatErr != nil || !backInfo.Mode().IsRegular() {
		return nil
	}
	backRaw, backReadErr := os.ReadFile(backFile)
	if backReadErr != nil {
		return nil
	}
	backTarget := strings.TrimSpace(string(backRaw))
	if backTarget == "" {
		return nil
	}
	if !filepath.IsAbs(backTarget) {
		backTarget = filepath.Join(gitDir, backTarget)
	}
	expectedDotGit := filepath.Join(resolveRealPath(workdir), ".git")
	actualBackDotGit := filepath.Join(resolveRealPath(filepath.Dir(filepath.Clean(backTarget))), filepath.Base(backTarget))
	if actualBackDotGit != expectedDotGit {
		return nil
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
