package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// envValue returns the value of key from an os.Environ-style slice, or "" if unset.
func envValue(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(kv, prefix))
		}
	}
	return ""
}

// withoutEnvKeys returns a copy of env with all entries matching keys removed.
func withoutEnvKeys(env []string, keys ...string) []string {
	if len(keys) == 0 {
		return env
	}
	drop := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		drop[k] = struct{}{}
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok {
			if _, banned := drop[k]; banned {
				continue
			}
		}
		out = append(out, kv)
	}
	return out
}

// ensureReadOnlySymlink maintains a symlink at dst pointing to src if src exists on host.
// It never copies credentials into the principal directory.
func ensureReadOnlySymlink(src, dst string) {
	if src == "" || dst == "" {
		return
	}
	if _, err := os.Stat(src); err != nil {
		return
	}
	if existing, err := os.Readlink(dst); err == nil && existing == src {
		return
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return
	}
	_ = os.Remove(dst)       //nolint:errcheck // replace stale symlink/file atomically below
	_ = os.Symlink(src, dst) //nolint:errcheck // best-effort read-only auth/config link
}

// principalForbiddenInstructionEntries lists prompt/hook/skill paths that must never persist
// inside an isolated principal harness directory across runs.
var principalForbiddenInstructionEntries = []string{
	"CLAUDE.md",
	"AGENTS.md",
	"agents",
	"skills",
	"commands",
	"hooks",
	"hooks.json",
	"prompts",
	"automations",
	"rules",
	".agents",
	"plugins",
}

func cleanPrincipalInstructionEntries(baseDir string) {
	for _, name := range principalForbiddenInstructionEntries {
		target := filepath.Join(baseDir, name)
		if _, err := os.Lstat(target); err == nil {
			_ = os.RemoveAll(target) //nolint:errcheck // best-effort hygiene before run start
		}
	}
}

// codexModelCatalogPath reads Codex's standard config.toml `model_catalog_json` setting
// and returns the resolved path when it points to a regular file inside codexDir.
func codexModelCatalogPath(codexDir string) string {
	if strings.TrimSpace(codexDir) == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(codexDir, "config.toml"))
	if err != nil {
		return ""
	}
	var cfg struct {
		ModelCatalogJSON string `toml:"model_catalog_json"`
	}
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return ""
	}
	p := strings.TrimSpace(cfg.ModelCatalogJSON)
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(codexDir, p)
	}
	p = filepath.Clean(p)
	if !isPathWithinRoot(resolveRealPath(p), resolveRealPath(codexDir)) {
		return ""
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return ""
	}
	return p
}

// PreparePrincipalCodexHome prepares a persistent, principal-isolated CODEX_HOME under
// <principalStateDir>/codex with read-only symlinks to host auth/config files so sessions
// and memories are strictly scoped per (tenant, user, mask, actor, rw|ro).
func PreparePrincipalCodexHome(principalStateDir string, env []string) (string, error) {
	dst := filepath.Join(principalStateDir, "codex")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return "", fmt.Errorf("principal.codex.mkdir: %w", err)
	}
	cleanPrincipalInstructionEntries(dst)
	for _, sub := range []string{"sessions", "shell_snapshots", "sqlite", "tmp", ".tmp", "thread-writer-locks", "project-metadata-locks", "rollout-migrations"} {
		if err := os.MkdirAll(filepath.Join(dst, sub), 0o700); err != nil {
			return "", fmt.Errorf("principal.codex.mkdir(%s): %w", sub, err)
		}
	}
	src := envValue(env, "CODEX_HOME")
	if src == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			src = filepath.Join(home, ".codex")
		}
	}
	if src != "" && resolveRealPath(src) != resolveRealPath(dst) {
		for _, name := range []string{"auth.json", "config.toml", "credentials.json", "models_cache.json"} {
			ensureReadOnlySymlink(filepath.Join(src, name), filepath.Join(dst, name))
		}
		if catalog := codexModelCatalogPath(src); catalog != "" {
			if rel, err := filepath.Rel(src, catalog); err == nil && !strings.HasPrefix(rel, "..") {
				ensureReadOnlySymlink(catalog, filepath.Join(dst, rel))
			}
		}
	}
	return dst, nil
}

// PreparePrincipalClaudeConfigDir prepares a persistent, principal-isolated CLAUDE_CONFIG_DIR
// under <principalStateDir>/claude with read-only symlinks to host auth/settings files so
// projects/sessions never leak across principals or back to host ~/.claude.
func PreparePrincipalClaudeConfigDir(principalStateDir string, env []string) (string, error) {
	dst := filepath.Join(principalStateDir, "claude")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return "", fmt.Errorf("principal.claude.mkdir: %w", err)
	}
	cleanPrincipalInstructionEntries(dst)
	for _, sub := range []string{"projects", "sessions", "session-env", "backups", "debug", "todos", "file-history", "plans", "shell-snapshots", "paste-cache"} {
		if err := os.MkdirAll(filepath.Join(dst, sub), 0o700); err != nil {
			return "", fmt.Errorf("principal.claude.mkdir(%s): %w", sub, err)
		}
	}
	src := envValue(env, "CLAUDE_CONFIG_DIR")
	if src == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			src = filepath.Join(home, ".claude")
		}
	}
	if src != "" && resolveRealPath(src) != resolveRealPath(dst) {
		for _, name := range []string{"settings.json", ".credentials.json", "credentials.json"} {
			ensureReadOnlySymlink(filepath.Join(src, name), filepath.Join(dst, name))
		}
	}
	return dst, nil
}

// PreparePrincipalAGYHome prepares an isolated HOME directory under <principalStateDir>/agy_home
// so Antigravity CLI stores conversations/brain/summaries exclusively inside this principal's dir
// while reading host auth/runtime binaries read-only (never symlinking host conversations or brain).
func PreparePrincipalAGYHome(principalStateDir string) (string, error) {
	dstHome := filepath.Join(principalStateDir, "agy_home")
	cliDir := filepath.Join(dstHome, ".gemini", "antigravity-cli")
	agDir := filepath.Join(dstHome, ".gemini", "antigravity")
	if err := os.MkdirAll(cliDir, 0o700); err != nil {
		return "", fmt.Errorf("principal.agy.mkdir_cli: %w", err)
	}
	if err := os.MkdirAll(agDir, 0o700); err != nil {
		return "", fmt.Errorf("principal.agy.mkdir_ag: %w", err)
	}
	cleanPrincipalInstructionEntries(dstHome)
	cleanPrincipalInstructionEntries(cliDir)
	for _, sub := range []string{"conversations", "brain", "log", "presence", "implicit", "crashes", "updater"} {
		if err := os.MkdirAll(filepath.Join(cliDir, sub), 0o700); err != nil {
			return "", fmt.Errorf("principal.agy.mkdir(%s): %w", sub, err)
		}
	}
	hostHome, err := os.UserHomeDir()
	if err != nil || hostHome == "" || resolveRealPath(hostHome) == resolveRealPath(dstHome) {
		return dstHome, nil
	}
	if runtime.GOOS == "darwin" {
		ensureReadOnlySymlink(filepath.Join(hostHome, "Library"), filepath.Join(dstHome, "Library"))
	} else {
		ensureReadOnlySymlink(filepath.Join(hostHome, ".config"), filepath.Join(dstHome, ".config"))
	}
	// Preserve non-secret git author identity for writable commits without exposing .git-credentials or .ssh.
	ensureReadOnlySymlink(filepath.Join(hostHome, ".gitconfig"), filepath.Join(dstHome, ".gitconfig"))

	hostGemini := filepath.Join(hostHome, ".gemini")
	ensureReadOnlySymlink(filepath.Join(hostGemini, "config"), filepath.Join(dstHome, ".gemini", "config"))

	hostCLI := filepath.Join(hostGemini, "antigravity-cli")
	for _, name := range []string{"settings.json", "builtin", "bin", "cache", "installation_id", "jetski_state.pbtxt"} {
		ensureReadOnlySymlink(filepath.Join(hostCLI, name), filepath.Join(cliDir, name))
	}
	hostAG := filepath.Join(hostGemini, "antigravity")
	for _, name := range []string{"antigravity_state.pbtxt", "jetski_state.pbtxt", "installation_id", "lib", "bin", "builtin", "cache"} {
		ensureReadOnlySymlink(filepath.Join(hostAG, name), filepath.Join(agDir, name))
	}
	return dstHome, nil
}

// StageContentAddressedAGYRules writes byte-stable L0 markdown atomically under
// <staticRulesRoot>/<sha256[:16]>/.agents/rules/alex-context.md and verifies its hash on readback.
// Keeping this zero-secret rules path constant across turns preserves AGY's system-prompt prefix cache.
func StageContentAddressedAGYRules(staticRulesRoot, content string) (string, error) {
	sum := sha256.Sum256([]byte(content))
	digest := hex.EncodeToString(sum[:])[:16]
	ruleRoot := filepath.Join(staticRulesRoot, digest)
	rulesDir := filepath.Join(ruleRoot, ".agents", "rules")
	if err := os.MkdirAll(rulesDir, 0o700); err != nil {
		return "", fmt.Errorf("stage_static_rules.mkdir: %w", err)
	}
	target := filepath.Join(rulesDir, "alex-context.md")
	if existing, err := os.ReadFile(target); err == nil {
		if sha256.Sum256(existing) == sum {
			return ruleRoot, nil
		}
	}
	tmp, err := os.CreateTemp(rulesDir, "alex-context-*.tmp")
	if err != nil {
		return "", fmt.Errorf("stage_static_rules.temp: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := func(cause error) error {
		return errors.Join(cause, tmp.Close(), os.Remove(tmpPath))
	}
	if err := tmp.Chmod(0o600); err != nil {
		return "", cleanupTmp(fmt.Errorf("stage_static_rules.chmod: %w", err))
	}
	if _, err := tmp.WriteString(content); err != nil {
		return "", cleanupTmp(fmt.Errorf("stage_static_rules.write: %w", err))
	}
	if err := tmp.Sync(); err != nil {
		return "", cleanupTmp(fmt.Errorf("stage_static_rules.sync: %w", err))
	}
	if err := tmp.Close(); err != nil {
		if rmErr := os.Remove(tmpPath); rmErr != nil {
			return "", fmt.Errorf("stage_static_rules.close: %w (remove: %w)", err, rmErr)
		}
		return "", fmt.Errorf("stage_static_rules.close: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		if rmErr := os.Remove(tmpPath); rmErr != nil {
			return "", fmt.Errorf("stage_static_rules.rename: %w (remove: %w)", err, rmErr)
		}
		return "", fmt.Errorf("stage_static_rules.rename: %w", err)
	}
	verify, err := os.ReadFile(target)
	if err != nil {
		return "", fmt.Errorf("stage_static_rules.verify_read: %w", err)
	}
	if sha256.Sum256(verify) != sum {
		return "", fmt.Errorf("stage_static_rules.verify_mismatch: content hash changed unexpectedly")
	}
	return ruleRoot, nil
}
