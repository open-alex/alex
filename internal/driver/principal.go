package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

// BwrapPinMount describes a single kernel bind mount applied inside PrincipalStateDir on Linux
// Bubblewrap so host auth/config files, forbidden instruction/hook paths, and ReadOnly Claude
// memory directories are pinned immutable (`EROFS`/`EBUSY`) even across concurrent runs.
type BwrapPinMount struct {
	Src      string
	Dst      string
	ReadOnly bool
}

// principalPrepLocks serializes short (<1ms) host-side os.Root prepare/sanitize mutations on the
// same PrincipalStateDir without serializing harness execution itself.
var principalPrepLocks sync.Map // map[string]*sync.Mutex

func lockPrincipalPrep(principalStateDir string) func() {
	key := resolveRealPath(filepath.Clean(principalStateDir))
	muAny, _ := principalPrepLocks.LoadOrStore(key, &sync.Mutex{})
	mu, ok := muAny.(*sync.Mutex)
	if !ok {
		return func() {}
	}
	mu.Lock()
	return mu.Unlock
}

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

// principalForbiddenInstructionFiles lists file-typed instruction/hook paths that must never
// persist or be writable inside an isolated principal harness directory.
var principalForbiddenInstructionFiles = []string{
	"CLAUDE.md",
	"AGENTS.md",
	"AGENTS.override.md",
	"GEMINI.md",
	"hooks.json",
}

// principalForbiddenInstructionDirs lists directory-typed instruction/hook/skill paths that must
// never persist or be writable inside an isolated principal harness directory.
var principalForbiddenInstructionDirs = []string{
	"agents",
	"skills",
	"commands",
	"hooks",
	"prompts",
	"automations",
	"rules",
	".agents",
	"plugins",
}

// principalForbiddenInstructionEntries lists all prompt/hook/skill paths that must never persist
// inside an isolated principal harness directory across runs.
var principalForbiddenInstructionEntries = append(
	append([]string(nil), principalForbiddenInstructionFiles...),
	principalForbiddenInstructionDirs...,
)

// openPrincipalRoot opens principalStateDir via os.OpenRoot after verifying principalStateDir
// itself is a genuine non-symlink directory (creating it when create is true).
func openPrincipalRoot(principalStateDir string, create bool) (*os.Root, error) {
	clean := filepath.Clean(strings.TrimSpace(principalStateDir))
	if clean == "" || clean == "." || clean == string(filepath.Separator) {
		return nil, fmt.Errorf("principal.open_root: invalid principal dir %q", principalStateDir)
	}
	info, err := os.Lstat(clean)
	if err != nil {
		if !create || !os.IsNotExist(err) {
			return nil, err
		}
		if mkErr := os.MkdirAll(clean, 0o700); mkErr != nil {
			return nil, mkErr
		}
		info, err = os.Lstat(clean)
		if err != nil {
			return nil, err
		}
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("principal.open_root: %q is not a real directory", clean)
	}
	return os.OpenRoot(clean)
}

func splitRelSegments(rel string) ([]string, bool) {
	cleaned := path.Clean(filepath.ToSlash(strings.TrimSpace(rel)))
	if cleaned == "" || cleaned == "." || cleaned == "/" || strings.HasPrefix(cleaned, "/") || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return nil, false
	}
	parts := strings.Split(cleaned, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return nil, false
		}
	}
	return parts, true
}

// ensureRealDirInRoot verifies every segment along rel inside root is a real non-symlink directory.
// If any intermediate or leaf segment was replaced by a symlink or regular file, it unlinks ONLY
// that entry inside root (never following symlinks) and creates a clean 0o700 directory.
func ensureRealDirInRoot(root *os.Root, rel string) error {
	parts, ok := splitRelSegments(rel)
	if !ok {
		return fmt.Errorf("principal.ensure_dir: invalid relative path %q", rel)
	}
	cur := ""
	for _, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		info, err := root.Lstat(cur)
		if err != nil {
			if !os.IsNotExist(err) {
				return err
			}
			if mkErr := root.Mkdir(cur, 0o700); mkErr != nil && !os.IsExist(mkErr) {
				return mkErr
			}
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			if rmErr := root.Remove(cur); rmErr != nil && !os.IsNotExist(rmErr) {
				return rmErr
			}
			if mkErr := root.Mkdir(cur, 0o700); mkErr != nil && !os.IsExist(mkErr) {
				return mkErr
			}
		}
	}
	return nil
}

// isRealDirChainInRoot reports whether every segment along rel exists inside root as a real
// non-symlink directory. It never follows symlinks.
func isRealDirChainInRoot(root *os.Root, rel string) bool {
	parts, ok := splitRelSegments(rel)
	if !ok {
		return false
	}
	cur := ""
	for _, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		info, err := root.Lstat(cur)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return false
		}
	}
	return true
}

// unlinkIfSymlinkChainInRoot checks each segment along rel inside root; if any segment is a
// symlink, it unlinks ONLY that symlink (never traversing into its target) and returns true.
func unlinkIfSymlinkChainInRoot(root *os.Root, rel string) bool {
	parts, ok := splitRelSegments(rel)
	if !ok {
		return false
	}
	cur := ""
	for _, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		info, err := root.Lstat(cur)
		if err != nil {
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			_ = root.Remove(cur) //nolint:errcheck // best-effort symlink hygiene
			return true
		}
		if !info.IsDir() {
			return false
		}
	}
	return false
}

// safeRemoveInRoot removes rel strictly inside root after verifying every ancestor directory along
// rel is a real non-symlink directory. Symlinks are unlinked without following their target.
func safeRemoveInRoot(root *os.Root, rel string) error {
	parts, ok := splitRelSegments(rel)
	if !ok {
		return nil
	}
	if len(parts) > 1 {
		parent := strings.Join(parts[:len(parts)-1], "/")
		if !isRealDirChainInRoot(root, parent) {
			return nil
		}
	}
	clean := strings.Join(parts, "/")
	info, err := root.Lstat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return root.Remove(clean)
	}
	return root.RemoveAll(clean)
}

// ensureReadOnlySymlinkInRoot maintains a symlink at relDst inside root pointing to hostSrc when
// hostSrc exists on the host. Every parent component inside root is verified to be a real
// non-symlink directory, and credentials are never copied into the principal directory.
func ensureReadOnlySymlinkInRoot(root *os.Root, hostSrc, relDst string) {
	if hostSrc == "" || relDst == "" {
		return
	}
	if _, err := os.Stat(hostSrc); err != nil {
		return
	}
	parts, ok := splitRelSegments(relDst)
	if !ok {
		return
	}
	if len(parts) > 1 {
		if err := ensureRealDirInRoot(root, strings.Join(parts[:len(parts)-1], "/")); err != nil {
			return
		}
	}
	clean := strings.Join(parts, "/")
	if info, err := root.Lstat(clean); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if existing, rErr := root.Readlink(clean); rErr == nil && existing == hostSrc {
				return
			}
		}
		_ = safeRemoveInRoot(root, clean) //nolint:errcheck // replace stale symlink/file/dir safely inside root
	}
	_ = root.Symlink(hostSrc, clean) //nolint:errcheck // best-effort read-only auth/config link
}

// ensurePinFileInRoot guarantees a 0-byte regular file at relDst inside root for Linux bwrap
// --ro-bind pinning. Existing 0-byte regular files keep their inode intact so concurrent runs
// holding active bind mounts are never disrupted.
func ensurePinFileInRoot(root *os.Root, relDst string) error {
	parts, ok := splitRelSegments(relDst)
	if !ok {
		return fmt.Errorf("principal.pin_file: invalid path %q", relDst)
	}
	if len(parts) > 1 {
		if err := ensureRealDirInRoot(root, strings.Join(parts[:len(parts)-1], "/")); err != nil {
			return err
		}
	}
	clean := strings.Join(parts, "/")
	if info, err := root.Lstat(clean); err == nil {
		if info.Mode().IsRegular() && info.Size() == 0 {
			return nil
		}
		if rmErr := safeRemoveInRoot(root, clean); rmErr != nil {
			return rmErr
		}
	}
	f, err := root.OpenFile(clean, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			if info, lErr := root.Lstat(clean); lErr == nil && info.Mode().IsRegular() && info.Size() == 0 {
				return nil
			}
		}
		return err
	}
	return f.Close()
}

// ensureEmptyPinDirInRoot guarantees a real empty directory at relDst inside root without unlinking
// the directory inode itself when it already exists as a real dir (preserving active bind mounts).
func ensureEmptyPinDirInRoot(root *os.Root, relDst string) error {
	if err := ensureRealDirInRoot(root, relDst); err != nil {
		return err
	}
	d, err := root.Open(relDst)
	if err != nil {
		return err
	}
	entries, readErr := d.ReadDir(-1)
	closeErr := d.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	for _, e := range entries {
		_ = safeRemoveInRoot(root, path.Join(relDst, e.Name())) //nolint:errcheck // best-effort empty pin dir
	}
	return nil
}

func cleanPrincipalInstructionEntriesInRoot(root *os.Root, relDir string, preserveEmptyPins bool) {
	if !isRealDirChainInRoot(root, relDir) {
		return
	}
	for _, name := range principalForbiddenInstructionFiles {
		rel := path.Join(relDir, name)
		info, err := root.Lstat(rel)
		if err != nil {
			continue
		}
		if preserveEmptyPins && info.Mode().IsRegular() && info.Size() == 0 {
			continue
		}
		_ = safeRemoveInRoot(root, rel) //nolint:errcheck // best-effort hygiene inside root
	}
	for _, name := range principalForbiddenInstructionDirs {
		rel := path.Join(relDir, name)
		info, err := root.Lstat(rel)
		if err != nil {
			continue
		}
		if preserveEmptyPins && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
			_ = ensureEmptyPinDirInRoot(root, rel) //nolint:errcheck // preserve empty mountpoint inode
			continue
		}
		_ = safeRemoveInRoot(root, rel) //nolint:errcheck // best-effort hygiene inside root
	}
}

// SanitizePrincipalStateDir removes any forbidden instruction/hook/skill entries, any forged
// non-symlink auth/config files, and any symlinked top-level harness directories strictly inside
// principalStateDir via os.OpenRoot (never traversing symlinks onto the host). When readonly is
// true it also clears auto-memory artifacts (`codex/memories_*.sqlite*` and
// `claude/projects/*/memory`).
func SanitizePrincipalStateDir(principalStateDir string, readonly bool) {
	if strings.TrimSpace(principalStateDir) == "" {
		return
	}
	unlock := lockPrincipalPrep(principalStateDir)
	defer unlock()
	sanitizePrincipalStateDirLocked(principalStateDir, readonly, runtime.GOOS == "linux")
}

func sanitizePrincipalStateDirLocked(principalStateDir string, readonly, preserveEmptyPins bool) {
	root, err := openPrincipalRoot(principalStateDir, false)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }() //nolint:errcheck // read/cleanup root fd

	// Neutralize any agent-planted symlinks on harness container dirs before inspecting children.
	for _, chain := range []string{
		"codex",
		"claude",
		"claude/projects",
		"agy_home",
		"agy_home/.gemini",
		"agy_home/.gemini/antigravity-cli",
	} {
		unlinkIfSymlinkChainInRoot(root, chain)
	}

	for _, dir := range []string{"codex", "claude", "agy_home", "agy_home/.gemini", "agy_home/.gemini/antigravity-cli"} {
		cleanPrincipalInstructionEntriesInRoot(root, dir, preserveEmptyPins)
	}

	removeForgedConfigInRoot := func(relDir string, names ...string) {
		if !isRealDirChainInRoot(root, relDir) {
			return
		}
		for _, name := range names {
			rel := path.Join(relDir, name)
			info, lErr := root.Lstat(rel)
			if lErr != nil {
				continue
			}
			// Keep valid host symlinks (macOS / --no-sandbox) and 0-byte bwrap pin placeholders on Linux.
			if info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if preserveEmptyPins && info.Mode().IsRegular() && info.Size() == 0 {
				continue
			}
			_ = safeRemoveInRoot(root, rel) //nolint:errcheck // best-effort forged config removal inside root
		}
	}
	removeForgedConfigInRoot("codex", "auth.json", "config.toml", "credentials.json")
	removeForgedConfigInRoot("claude", "settings.json", ".credentials.json", "credentials.json")
	removeForgedConfigInRoot("agy_home/.gemini/antigravity-cli", "settings.json")

	if !readonly {
		return
	}
	if isRealDirChainInRoot(root, "codex") {
		if d, oErr := root.Open("codex"); oErr == nil {
			entries, readErr := d.ReadDir(-1)
			_ = d.Close() //nolint:errcheck // best-effort close
			if readErr == nil {
				for _, e := range entries {
					name := e.Name()
					if strings.HasPrefix(name, "memories_") && strings.Contains(name, ".sqlite") {
						_ = safeRemoveInRoot(root, path.Join("codex", name)) //nolint:errcheck // readonly memory hygiene
					}
				}
			}
		}
	}
	if isRealDirChainInRoot(root, "claude/projects") {
		if d, oErr := root.Open("claude/projects"); oErr == nil {
			entries, readErr := d.ReadDir(-1)
			_ = d.Close() //nolint:errcheck // best-effort close
			if readErr == nil {
				for _, e := range entries {
					projRel := path.Join("claude/projects", e.Name())
					pInfo, lErr := root.Lstat(projRel)
					if lErr != nil || pInfo.Mode()&os.ModeSymlink != 0 || !pInfo.IsDir() {
						continue
					}
					memRel := path.Join(projRel, "memory")
					mInfo, mErr := root.Lstat(memRel)
					if mErr != nil {
						continue
					}
					if preserveEmptyPins && mInfo.Mode()&os.ModeSymlink == 0 && mInfo.IsDir() {
						_ = ensureEmptyPinDirInRoot(root, memRel) //nolint:errcheck // clear files while keeping empty mountpoint
					} else {
						_ = safeRemoveInRoot(root, memRel) //nolint:errcheck // readonly memory hygiene
					}
				}
			}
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

func isForbiddenCodexAuthRel(parts []string) bool {
	if len(parts) == 0 {
		return true
	}
	top := parts[0]
	if slices.Contains(principalForbiddenInstructionDirs, top) {
		return true
	}
	switch top {
	case "sessions", "shell_snapshots", "sqlite", "tmp", ".tmp", "log",
		"thread-writer-locks", "project-metadata-locks", "rollout-migrations",
		"app-server-control", "app-server-daemon", "visualizations", "cache",
		"tui-thread-reference-capabilities", "mcp-oauth-locks":
		return true
	}
	base := parts[len(parts)-1]
	if slices.Contains(principalForbiddenInstructionFiles, base) {
		return true
	}
	lowerBase := strings.ToLower(base)
	if lowerBase == "history.jsonl" || lowerBase == "session_index.jsonl" ||
		lowerBase == ".codex-global-state.json" || strings.Contains(lowerBase, ".sqlite") {
		return true
	}
	return false
}

// codexProviderAuthReadPaths parses `[model_providers.*.auth]` (`command` and `args`) from host
// `config.toml` and returns canonical paths to regular non-forbidden files strictly inside
// codexDir (e.g. `~/.codex/cpa-api-key`) so OS sandboxes re-open them read-only.
func codexProviderAuthReadPaths(codexDir string) []string {
	if strings.TrimSpace(codexDir) == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(codexDir, "config.toml"))
	if err != nil {
		return nil
	}
	var cfg struct {
		ModelProviders map[string]struct {
			Auth struct {
				Command string   `toml:"command"`
				Args    []string `toml:"args"`
			} `toml:"auth"`
		} `toml:"model_providers"`
	}
	if err := toml.Unmarshal(raw, &cfg); err != nil || len(cfg.ModelProviders) == 0 {
		return nil
	}
	realCodexDir := resolveRealPath(codexDir)
	home, homeErr := os.UserHomeDir()
	if homeErr != nil {
		home = ""
	}
	seen := make(map[string]struct{})
	var out []string
	consider := func(rawTok string) {
		tok := strings.TrimSpace(rawTok)
		if tok == "" {
			return
		}
		if tok == "~" || strings.HasPrefix(tok, "~/") {
			if home == "" {
				return
			}
			tok = filepath.Join(home, strings.TrimPrefix(tok, "~"))
		}
		if !filepath.IsAbs(tok) {
			if strings.HasPrefix(tok, "-") {
				return
			}
			tok = filepath.Join(codexDir, tok)
		}
		tok = filepath.Clean(tok)
		realTarget := resolveRealPath(tok)
		if realTarget == realCodexDir || !isPathWithinRoot(realTarget, realCodexDir) {
			return
		}
		rel, rErr := filepath.Rel(realCodexDir, realTarget)
		if rErr != nil {
			return
		}
		parts, ok := splitRelSegments(filepath.ToSlash(rel))
		if !ok || isForbiddenCodexAuthRel(parts) {
			return
		}
		info, sErr := os.Stat(realTarget)
		if sErr != nil || !info.Mode().IsRegular() {
			return
		}
		candidate := realTarget
		if aliasDir := resolveRealPath(filepath.Dir(tok)); isPathWithinRoot(aliasDir, realCodexDir) {
			alias := filepath.Join(aliasDir, filepath.Base(tok))
			if alias != realTarget {
				if aRel, aErr := filepath.Rel(realCodexDir, alias); aErr == nil {
					if aParts, aOK := splitRelSegments(filepath.ToSlash(aRel)); aOK && !isForbiddenCodexAuthRel(aParts) {
						candidate = alias
					}
				}
			}
		}
		if _, dup := seen[candidate]; dup {
			return
		}
		seen[candidate] = struct{}{}
		out = append(out, candidate)
	}
	for _, prov := range cfg.ModelProviders {
		consider(prov.Auth.Command)
		for _, arg := range prov.Auth.Args {
			consider(arg)
			if _, rhs, ok := strings.Cut(arg, "="); ok && rhs != "" {
				consider(rhs)
			}
		}
	}
	slices.Sort(out)
	return out
}

func resolveHostCodexDir(env []string, principalStateDir string) string {
	src := envValue(env, "CODEX_HOME")
	if src != "" && principalStateDir != "" && isPathWithinRoot(src, principalStateDir) {
		src = ""
	}
	if src == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			src = filepath.Join(home, ".codex")
		}
	}
	return src
}

func resolveHostClaudeDir(env []string, principalStateDir string) string {
	src := envValue(env, "CLAUDE_CONFIG_DIR")
	if src != "" && principalStateDir != "" && isPathWithinRoot(src, principalStateDir) {
		src = ""
	}
	if src == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			src = filepath.Join(home, ".claude")
		}
	}
	return src
}

// PreparePrincipalCodexHome prepares a persistent, principal-isolated CODEX_HOME under
// <principalStateDir>/codex strictly through os.OpenRoot with read-only symlinks to host
// auth/config files so sessions and memories are scoped per (tenant, user, mask, actor, rw|ro).
func PreparePrincipalCodexHome(principalStateDir string, env []string) (string, error) {
	return preparePrincipalCodexHome(principalStateDir, env, false)
}

func preparePrincipalCodexHome(principalStateDir string, env []string, pinPlaceholders bool) (string, error) {
	unlock := lockPrincipalPrep(principalStateDir)
	defer unlock()
	root, err := openPrincipalRoot(principalStateDir, true)
	if err != nil {
		return "", fmt.Errorf("principal.codex.open_root: %w", err)
	}
	defer func() { _ = root.Close() }() //nolint:errcheck // best-effort close

	if err := ensureRealDirInRoot(root, "codex"); err != nil {
		return "", fmt.Errorf("principal.codex.mkdir: %w", err)
	}
	cleanPrincipalInstructionEntriesInRoot(root, "codex", pinPlaceholders)
	for _, sub := range []string{"sessions", "shell_snapshots", "sqlite", "tmp", ".tmp", "thread-writer-locks", "project-metadata-locks", "rollout-migrations"} {
		if err := ensureRealDirInRoot(root, path.Join("codex", sub)); err != nil {
			return "", fmt.Errorf("principal.codex.mkdir(%s): %w", sub, err)
		}
	}
	dst := filepath.Join(principalStateDir, "codex")
	src := resolveHostCodexDir(env, principalStateDir)
	if src != "" && resolveRealPath(src) != resolveRealPath(dst) {
		for _, name := range []string{"auth.json", "config.toml", "credentials.json", "models_cache.json"} {
			hostFile := filepath.Join(src, name)
			if _, sErr := os.Stat(hostFile); sErr != nil {
				continue
			}
			relDst := path.Join("codex", name)
			if pinPlaceholders {
				_ = ensurePinFileInRoot(root, relDst) //nolint:errcheck // mountpoint prepared again by bwrap
			} else {
				ensureReadOnlySymlinkInRoot(root, hostFile, relDst)
			}
		}
		if catalog := codexModelCatalogPath(src); catalog != "" {
			if rel, rErr := filepath.Rel(resolveRealPath(src), resolveRealPath(catalog)); rErr == nil {
				relSlash := filepath.ToSlash(rel)
				if _, ok := splitRelSegments(relSlash); ok {
					relDst := path.Join("codex", relSlash)
					if pinPlaceholders {
						_ = ensurePinFileInRoot(root, relDst) //nolint:errcheck // mountpoint prepared again by bwrap
					} else {
						ensureReadOnlySymlinkInRoot(root, catalog, relDst)
					}
				}
			}
		}
		for _, authFile := range codexProviderAuthReadPaths(src) {
			if rel, rErr := filepath.Rel(resolveRealPath(src), authFile); rErr == nil {
				relSlash := filepath.ToSlash(rel)
				if _, ok := splitRelSegments(relSlash); ok {
					relDst := path.Join("codex", relSlash)
					if pinPlaceholders {
						_ = ensurePinFileInRoot(root, relDst) //nolint:errcheck // mountpoint prepared again by bwrap
					} else {
						ensureReadOnlySymlinkInRoot(root, authFile, relDst)
					}
				}
			}
		}
	}
	return dst, nil
}

// PreparePrincipalClaudeConfigDir prepares a persistent, principal-isolated CLAUDE_CONFIG_DIR
// under <principalStateDir>/claude strictly through os.OpenRoot with read-only symlinks to host
// auth/settings files so projects/sessions never leak across principals or back to host ~/.claude.
func PreparePrincipalClaudeConfigDir(principalStateDir string, env []string) (string, error) {
	return preparePrincipalClaudeConfigDir(principalStateDir, env, false)
}

func preparePrincipalClaudeConfigDir(principalStateDir string, env []string, pinPlaceholders bool) (string, error) {
	unlock := lockPrincipalPrep(principalStateDir)
	defer unlock()
	root, err := openPrincipalRoot(principalStateDir, true)
	if err != nil {
		return "", fmt.Errorf("principal.claude.open_root: %w", err)
	}
	defer func() { _ = root.Close() }() //nolint:errcheck // best-effort close

	if err := ensureRealDirInRoot(root, "claude"); err != nil {
		return "", fmt.Errorf("principal.claude.mkdir: %w", err)
	}
	cleanPrincipalInstructionEntriesInRoot(root, "claude", pinPlaceholders)
	for _, sub := range []string{"projects", "sessions", "session-env", "backups", "debug", "todos", "file-history", "plans", "shell-snapshots", "paste-cache"} {
		if err := ensureRealDirInRoot(root, path.Join("claude", sub)); err != nil {
			return "", fmt.Errorf("principal.claude.mkdir(%s): %w", sub, err)
		}
	}
	dst := filepath.Join(principalStateDir, "claude")
	src := resolveHostClaudeDir(env, principalStateDir)
	if src != "" && resolveRealPath(src) != resolveRealPath(dst) {
		for _, name := range []string{"settings.json", ".credentials.json", "credentials.json"} {
			hostFile := filepath.Join(src, name)
			if _, sErr := os.Stat(hostFile); sErr != nil {
				continue
			}
			relDst := path.Join("claude", name)
			if pinPlaceholders {
				_ = ensurePinFileInRoot(root, relDst) //nolint:errcheck // mountpoint prepared again by bwrap
			} else {
				ensureReadOnlySymlinkInRoot(root, hostFile, relDst)
			}
		}
	}
	return dst, nil
}

// PreparePrincipalAGYHome prepares an isolated HOME directory under <principalStateDir>/agy_home
// strictly through os.OpenRoot so Antigravity CLI stores conversations/brain/summaries exclusively
// inside this principal's dir while reading host auth/runtime binaries read-only.
func PreparePrincipalAGYHome(principalStateDir string) (string, error) {
	return preparePrincipalAGYHome(principalStateDir, false)
}

func preparePrincipalAGYHome(principalStateDir string, pinPlaceholders bool) (string, error) {
	unlock := lockPrincipalPrep(principalStateDir)
	defer unlock()
	root, err := openPrincipalRoot(principalStateDir, true)
	if err != nil {
		return "", fmt.Errorf("principal.agy.open_root: %w", err)
	}
	defer func() { _ = root.Close() }() //nolint:errcheck // best-effort close

	cliRel := "agy_home/.gemini/antigravity-cli"
	agRel := "agy_home/.gemini/antigravity"
	if err := ensureRealDirInRoot(root, cliRel); err != nil {
		return "", fmt.Errorf("principal.agy.mkdir_cli: %w", err)
	}
	if err := ensureRealDirInRoot(root, agRel); err != nil {
		return "", fmt.Errorf("principal.agy.mkdir_ag: %w", err)
	}
	cleanPrincipalInstructionEntriesInRoot(root, "agy_home", pinPlaceholders)
	cleanPrincipalInstructionEntriesInRoot(root, cliRel, pinPlaceholders)
	for _, sub := range []string{"conversations", "brain", "log", "presence", "implicit", "crashes", "updater"} {
		if err := ensureRealDirInRoot(root, path.Join(cliRel, sub)); err != nil {
			return "", fmt.Errorf("principal.agy.mkdir(%s): %w", sub, err)
		}
	}
	dstHome := filepath.Join(principalStateDir, "agy_home")
	hostHome, err := os.UserHomeDir()
	if err != nil || hostHome == "" || resolveRealPath(hostHome) == resolveRealPath(dstHome) {
		return dstHome, nil
	}
	if runtime.GOOS == "darwin" {
		ensureReadOnlySymlinkInRoot(root, filepath.Join(hostHome, "Library"), "agy_home/Library")
	} else {
		ensureReadOnlySymlinkInRoot(root, filepath.Join(hostHome, ".config"), "agy_home/.config")
	}
	// Preserve non-secret git author identity for writable commits without exposing .git-credentials or .ssh.
	ensureReadOnlySymlinkInRoot(root, filepath.Join(hostHome, ".gitconfig"), "agy_home/.gitconfig")

	hostGemini := filepath.Join(hostHome, ".gemini")
	ensureReadOnlySymlinkInRoot(root, filepath.Join(hostGemini, "config"), "agy_home/.gemini/config")

	hostCLI := filepath.Join(hostGemini, "antigravity-cli")
	for _, name := range []string{"settings.json", "builtin", "bin", "cache", "installation_id", "jetski_state.pbtxt"} {
		hostEntry := filepath.Join(hostCLI, name)
		info, sErr := os.Stat(hostEntry)
		if sErr != nil {
			continue
		}
		relDst := path.Join(cliRel, name)
		if pinPlaceholders {
			if info.IsDir() {
				_ = ensureEmptyPinDirInRoot(root, relDst) //nolint:errcheck
			} else {
				_ = ensurePinFileInRoot(root, relDst) //nolint:errcheck
			}
		} else {
			ensureReadOnlySymlinkInRoot(root, hostEntry, relDst)
		}
	}
	hostAG := filepath.Join(hostGemini, "antigravity")
	for _, name := range []string{"antigravity_state.pbtxt", "jetski_state.pbtxt", "installation_id", "lib", "bin", "builtin", "cache"} {
		ensureReadOnlySymlinkInRoot(root, filepath.Join(hostAG, name), path.Join(agRel, name))
	}
	return dstHome, nil
}

// claudeProjectSlug encodes an absolute workdir path using Claude Code's project folder naming
// convention (every non-alphanumeric rune becomes '-').
func claudeProjectSlug(workdir string) string {
	clean := filepath.Clean(strings.TrimSpace(workdir))
	if clean == "" || clean == "." {
		return ""
	}
	var b strings.Builder
	b.Grow(len(clean))
	for _, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// PreparePrincipalBwrapPins prepares os.Root-validated mountpoint placeholders inside
// principalStateDir and returns the exact kernel-enforced bind mounts for Linux Bubblewrap.
// Both ReadOnly and Writable Linux runs pin host auth/config files read-only, pin every forbidden
// instruction/hook/skill path read-only (blocking mid-run tampering and concurrent cross-run
// poisoning with EROFS/EBUSY), and in ReadOnly mode pre-create and pin Claude project memory dirs
// read-only (covering both existing and brand-new workdirs).
func PreparePrincipalBwrapPins(principalStateDir, runDir, workdir string, readOnly bool, hostEnv []string) ([]BwrapPinMount, error) {
	if strings.TrimSpace(principalStateDir) == "" {
		return nil, nil
	}
	unlock := lockPrincipalPrep(principalStateDir)
	defer unlock()

	sanitizePrincipalStateDirLocked(principalStateDir, readOnly, true)
	root, err := openPrincipalRoot(principalStateDir, true)
	if err != nil {
		return nil, fmt.Errorf("principal.bwrap_pins.open_root: %w", err)
	}
	defer func() { _ = root.Close() }() //nolint:errcheck // best-effort close

	realPrincipal := resolveRealPath(principalStateDir)
	// Stage per-run read-only empty fixtures inside runDir/pins (or fallback to principal/.pins).
	fixtureBase := filepath.Join(realPrincipal, ".bwrap-pins")
	if strings.TrimSpace(runDir) != "" {
		fixtureBase = filepath.Join(resolveRealPath(runDir), "pins")
	}
	emptyDir := filepath.Join(fixtureBase, "empty-dir")
	emptyObj := filepath.Join(fixtureBase, "empty-obj.json")
	if err := os.MkdirAll(emptyDir, 0o700); err != nil {
		return nil, fmt.Errorf("principal.bwrap_pins.empty_dir: %w", err)
	}
	if _, sErr := os.Stat(emptyObj); sErr != nil {
		if wErr := os.WriteFile(emptyObj, []byte("{}\n"), 0o600); wErr != nil {
			return nil, fmt.Errorf("principal.bwrap_pins.empty_obj: %w", wErr)
		}
	}

	var pins []BwrapPinMount
	pinForbidden := func(relHarnessDir string) error {
		for _, fname := range principalForbiddenInstructionFiles {
			rel := path.Join(relHarnessDir, fname)
			if err := ensurePinFileInRoot(root, rel); err != nil {
				return err
			}
			src := "/dev/null"
			if fname == "hooks.json" {
				src = emptyObj
			}
			pins = append(pins, BwrapPinMount{
				Src:      src,
				Dst:      filepath.Join(realPrincipal, filepath.FromSlash(rel)),
				ReadOnly: true,
			})
		}
		for _, dname := range principalForbiddenInstructionDirs {
			rel := path.Join(relHarnessDir, dname)
			if err := ensureEmptyPinDirInRoot(root, rel); err != nil {
				return err
			}
			pins = append(pins, BwrapPinMount{
				Src:      emptyDir,
				Dst:      filepath.Join(realPrincipal, filepath.FromSlash(rel)),
				ReadOnly: true,
			})
		}
		return nil
	}
	pinHostEntry := func(hostEntry, relDst, missingFallbackSrc string) {
		info, sErr := os.Stat(hostEntry)
		if sErr != nil {
			if missingFallbackSrc == "" {
				return
			}
			if err := ensurePinFileInRoot(root, relDst); err != nil {
				return
			}
			pins = append(pins, BwrapPinMount{
				Src:      missingFallbackSrc,
				Dst:      filepath.Join(realPrincipal, filepath.FromSlash(relDst)),
				ReadOnly: true,
			})
			return
		}
		realHost := resolveRealPath(hostEntry)
		if info.IsDir() {
			if err := ensureEmptyPinDirInRoot(root, relDst); err != nil {
				return
			}
		} else {
			if err := ensurePinFileInRoot(root, relDst); err != nil {
				return
			}
		}
		pins = append(pins, BwrapPinMount{
			Src:      realHost,
			Dst:      filepath.Join(realPrincipal, filepath.FromSlash(relDst)),
			ReadOnly: true,
		})
	}

	// 1. Codex runtime dir pins
	if isRealDirChainInRoot(root, "codex") {
		hostCodex := resolveHostCodexDir(hostEnv, principalStateDir)
		codexDifferent := hostCodex != "" && resolveRealPath(hostCodex) != filepath.Join(realPrincipal, "codex")
		if codexDifferent {
			pinHostEntry(filepath.Join(hostCodex, "config.toml"), "codex/config.toml", "/dev/null")
			for _, name := range []string{"auth.json", "credentials.json", "models_cache.json"} {
				pinHostEntry(filepath.Join(hostCodex, name), path.Join("codex", name), "")
			}
			if catalog := codexModelCatalogPath(hostCodex); catalog != "" {
				if rel, rErr := filepath.Rel(resolveRealPath(hostCodex), resolveRealPath(catalog)); rErr == nil {
					relSlash := filepath.ToSlash(rel)
					if _, ok := splitRelSegments(relSlash); ok {
						pinHostEntry(catalog, path.Join("codex", relSlash), "")
					}
				}
			}
			for _, authFile := range codexProviderAuthReadPaths(hostCodex) {
				if rel, rErr := filepath.Rel(resolveRealPath(hostCodex), authFile); rErr == nil {
					relSlash := filepath.ToSlash(rel)
					if _, ok := splitRelSegments(relSlash); ok {
						pinHostEntry(authFile, path.Join("codex", relSlash), "")
					}
				}
			}
		} else {
			pinHostEntry("", "codex/config.toml", "/dev/null")
		}
		if err := pinForbidden("codex"); err != nil {
			return nil, err
		}
	}

	// 2. Claude runtime dir pins (+ non-unlinkable claude/projects mountpoint & ReadOnly memory pins)
	if isRealDirChainInRoot(root, "claude") {
		hostClaude := resolveHostClaudeDir(hostEnv, principalStateDir)
		claudeDifferent := hostClaude != "" && resolveRealPath(hostClaude) != filepath.Join(realPrincipal, "claude")
		if claudeDifferent {
			pinHostEntry(filepath.Join(hostClaude, "settings.json"), "claude/settings.json", emptyObj)
			for _, name := range []string{".credentials.json", "credentials.json"} {
				pinHostEntry(filepath.Join(hostClaude, name), path.Join("claude", name), "")
			}
		} else {
			pinHostEntry("", "claude/settings.json", emptyObj)
		}
		if err := pinForbidden("claude"); err != nil {
			return nil, err
		}
		if err := ensureRealDirInRoot(root, "claude/projects"); err != nil {
			return nil, err
		}
		claudeProjectsAbs := filepath.Join(realPrincipal, "claude", "projects")
		// Bind claude/projects itself so an agent inside the sandbox hits EBUSY if it tries
		// to unlink or replace claude/projects with a symlink mid-run.
		pins = append(pins, BwrapPinMount{
			Src:      claudeProjectsAbs,
			Dst:      claudeProjectsAbs,
			ReadOnly: false,
		})
		if readOnly {
			// Pre-create memory mountpoints for both raw and canonical workdir slugs so even a
			// brand-new workspace cannot create auto-memory files in ReadOnly mode.
			if wd := strings.TrimSpace(workdir); wd != "" {
				seenSlug := make(map[string]struct{}, 2)
				for _, cand := range []string{filepath.Clean(wd), resolveRealPath(wd)} {
					slug := claudeProjectSlug(cand)
					if slug == "" {
						continue
					}
					if _, dup := seenSlug[slug]; dup {
						continue
					}
					seenSlug[slug] = struct{}{}
					_ = ensureEmptyPinDirInRoot(root, path.Join("claude/projects", slug, "memory")) //nolint:errcheck
				}
			}
			for _, memDir := range existingClaudeProjectMemoryDirs(principalStateDir) {
				pins = append(pins, BwrapPinMount{
					Src:      emptyDir,
					Dst:      memDir,
					ReadOnly: true,
				})
			}
		}
	}

	// 3. AGY CLI runtime dir pins
	cliRel := "agy_home/.gemini/antigravity-cli"
	if isRealDirChainInRoot(root, cliRel) {
		if hostHome, hErr := os.UserHomeDir(); hErr == nil && hostHome != "" {
			hostCLI := filepath.Join(hostHome, ".gemini", "antigravity-cli")
			pinHostEntry(filepath.Join(hostCLI, "settings.json"), path.Join(cliRel, "settings.json"), emptyObj)
			for _, name := range []string{"builtin", "bin", "cache", "installation_id", "jetski_state.pbtxt"} {
				pinHostEntry(filepath.Join(hostCLI, name), path.Join(cliRel, name), "")
			}
		} else {
			pinHostEntry("", path.Join(cliRel, "settings.json"), emptyObj)
		}
		if err := pinForbidden(cliRel); err != nil {
			return nil, err
		}
	}
	return pins, nil
}

const agyAlwaysOnRuleFrontmatter = "---\ntrigger: always_on\n---\n\n"

// formatAGYAlwaysOnRule ensures `.agents/rules/*.md` files staged for Antigravity CLI carry
// `trigger: always_on` YAML frontmatter; without it, agy rejects the rule file with
// `Invalid rule trigger: CORTEX_MEMORY_TRIGGER_UNSPECIFIED` and silently drops L0 + channel masks.
func formatAGYAlwaysOnRule(content string) string {
	if strings.HasPrefix(content, "---\n") {
		if end := strings.Index(content[4:], "\n---"); end >= 0 {
			fm := content[4 : 4+end]
			if strings.Contains(fm, "trigger:") {
				return content
			}
			return "---\ntrigger: always_on\n" + content[4:]
		}
	}
	return agyAlwaysOnRuleFrontmatter + content
}

// StageContentAddressedAGYRules writes byte-stable L0 markdown atomically under
// <staticRulesRoot>/<sha256[:16]>/.agents/rules/alex-context.md and verifies its hash on readback.
// Keeping this zero-secret rules path constant across turns preserves AGY's system-prompt prefix cache.
func StageContentAddressedAGYRules(staticRulesRoot, content string) (string, error) {
	formatted := formatAGYAlwaysOnRule(content)
	sum := sha256.Sum256([]byte(formatted))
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
	if _, err := tmp.WriteString(formatted); err != nil {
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
