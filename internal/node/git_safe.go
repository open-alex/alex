package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/store/fsroot"
)

// hardenedLocalGitArgs returns git global flags that disable repo-local code execution hooks
// (fsmonitor, hooksPath, sshCommand, gpg.program, diff.external, credential.helper, network protocols).
// Note: `-c extensions.worktreeConfig=false` alone does NOT suppress `<gitdir>/config.worktree` when
// `<CommonDir>/config` enables `extensions.worktreeConfig = true`; protection against `config.worktree`
// is enforced by Node validating allowed sparse-checkout keys (or creating an empty file), OS sandboxes
// pinning it read-only (Seatbelt deny + bwrap --ro-bind), and verifyTrustedWorktreeLive checking its
// recorded SHA-256 digest before spawning git.
func hardenedLocalGitArgs(args ...string) []string {
	prefix := []string{
		"--no-replace-objects",
		"--literal-pathspecs",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.sshCommand=false",
		"-c", "core.pager=cat",
		"-c", "log.showSignature=false",
		"-c", "gpg.program=false",
		"-c", "diff.external=",
		"-c", "diff.ignoreSubmodules=all",
		"-c", "status.submoduleSummary=false",
		"-c", "submodule.recurse=false",
		"-c", "credential.helper=",
		"-c", "protocol.allow=never",
	}
	out := make([]string, 0, len(prefix)+len(args))
	out = append(out, prefix...)
	out = append(out, args...)
	return out
}

// hardenedNetworkGitArgs disables local code execution hooks while still permitting
// configured Git transports (SSH/HTTPS/file) for explicit fetch/push operations on verified repos.
func hardenedNetworkGitArgs(args ...string) []string {
	prefix := []string{
		"--no-replace-objects",
		"--literal-pathspecs",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.pager=cat",
		"-c", "log.showSignature=false",
		"-c", "gpg.program=false",
		"-c", "diff.external=",
		"-c", "diff.ignoreSubmodules=all",
		"-c", "status.submoduleSummary=false",
		"-c", "submodule.recurse=false",
	}
	out := make([]string, 0, len(prefix)+len(args))
	out = append(out, prefix...)
	out = append(out, args...)
	return out
}

// hardenedLocalGitEnv builds a minimal environment for Node-side local git commands on run worktrees.
func hardenedLocalGitEnv(extra ...string) []string {
	env := make([]string, 0, 12+len(extra))
	env = append(env,
		"PATH="+os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_ALLOW_PROTOCOL=",
	)
	env = append(env, extra...)
	return env
}

// trustedWorktreeBinding records the authoritative out-of-sandbox Git paths captured by Node
// when creating/mounting a worktree. Node-side git commands pass --git-dir, --work-tree, and
// GIT_COMMON_DIR directly from this binding (never reading agent-writable `.git`), while
// OS sandboxes + verifyTrustedWorktreeLive guarantee `<gitdir>/commondir`, `<gitdir>/gitdir`,
// and pinned `<gitdir>/config.worktree` (verified by SHA-256) remain untampered.
type trustedWorktreeBinding struct {
	WorktreePath         string `json:"worktree_path"`
	GitDir               string `json:"git_dir"`
	CommonDir            string `json:"common_dir"`
	WorktreeConfigSHA256 string `json:"worktree_config_sha256"`
}

func runGitNetworkSafe(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", hardenedNetworkGitArgs(args...)...)
	cmd.Env = nonInteractiveGitEnv()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// verifyTrustedWorktreeLive checks on-disk invariants inside the writable worktree admin dir
// immediately before spawning git. In Git, `<gitdir>/commondir` takes precedence over the
// GIT_COMMON_DIR env var, so verifying `<gitdir>/commondir` resolves strictly to `b.CommonDir`,
// rejecting attacker-dropped `config`, and verifying `<gitdir>/config.worktree` matches the
// Node-recorded SHA-256 digest fails closed BEFORE git runs.
func verifyTrustedWorktreeLive(b trustedWorktreeBinding) error {
	commonPtrPath := filepath.Join(b.GitDir, "commondir")
	info, err := os.Lstat(commonPtrPath)
	if err != nil {
		return fmt.Errorf("worktree.live.commondir_stat: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("worktree.live: commondir must be a regular file")
	}
	raw, err := os.ReadFile(commonPtrPath)
	if err != nil {
		return fmt.Errorf("worktree.live.commondir_read: %w", err)
	}
	target := strings.TrimSpace(string(raw))
	if target == "" || strings.ContainsAny(target, "\r\n\x00") {
		return errors.New("worktree.live: malformed commondir")
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(b.GitDir, target)
	}
	realTarget, err := filepath.EvalSymlinks(filepath.Clean(target))
	if err != nil {
		return fmt.Errorf("worktree.live.commondir_eval: %w", err)
	}
	if filepath.Clean(realTarget) != filepath.Clean(b.CommonDir) {
		return errors.New("worktree.live: commondir tampered (does not match trusted common_dir)")
	}
	if _, statErr := os.Lstat(filepath.Join(b.GitDir, "config")); statErr == nil {
		return errors.New("worktree.live: unexpected config inside worktree gitdir")
	}
	wtCfgPath := filepath.Join(b.GitDir, "config.worktree")
	wtCfgInfo, wtCfgErr := os.Lstat(wtCfgPath)
	if wtCfgErr != nil {
		return fmt.Errorf("worktree.live: missing pinned config.worktree: %w", wtCfgErr)
	}
	if !wtCfgInfo.Mode().IsRegular() {
		return errors.New("worktree.live: config.worktree must be a regular file")
	}
	wtCfgBytes, readErr := os.ReadFile(wtCfgPath)
	if readErr != nil {
		return fmt.Errorf("worktree.live: read config.worktree: %w", readErr)
	}
	sum := sha256.Sum256(wtCfgBytes)
	if b.WorktreeConfigSHA256 == "" || hex.EncodeToString(sum[:]) != b.WorktreeConfigSHA256 {
		return errors.New("worktree.live: config.worktree tampered (sha256 mismatch)")
	}
	return nil
}

func runPinnedGit(ctx context.Context, b trustedWorktreeBinding, extraEnv []string, args ...string) (string, error) {
	return runPinnedGitWithStdin(ctx, b, extraEnv, nil, args...)
}

func runPinnedGitWithStdin(ctx context.Context, b trustedWorktreeBinding, extraEnv []string, stdin []byte, args ...string) (string, error) {
	if err := verifyTrustedWorktreeLive(b); err != nil {
		return "", err
	}
	pinnedArgs := make([]string, 0, len(args)+2)
	pinnedArgs = append(pinnedArgs, "--git-dir="+b.GitDir, "--work-tree="+b.WorktreePath)
	pinnedArgs = append(pinnedArgs, args...)
	cmd := exec.CommandContext(ctx, "git", hardenedLocalGitArgs(pinnedArgs...)...)
	cmd.Dir = b.WorktreePath
	envExtra := make([]string, 0, len(extraEnv)+1)
	envExtra = append(envExtra, "GIT_COMMON_DIR="+b.CommonDir)
	envExtra = append(envExtra, extraEnv...)
	cmd.Env = hardenedLocalGitEnv(envExtra...)
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runPinnedGitStdoutRaw(ctx context.Context, b trustedWorktreeBinding, extraEnv []string, args ...string) ([]byte, string, error) {
	if err := verifyTrustedWorktreeLive(b); err != nil {
		return nil, "", err
	}
	pinnedArgs := make([]string, 0, len(args)+2)
	pinnedArgs = append(pinnedArgs, "--git-dir="+b.GitDir, "--work-tree="+b.WorktreePath)
	pinnedArgs = append(pinnedArgs, args...)
	cmd := exec.CommandContext(ctx, "git", hardenedLocalGitArgs(pinnedArgs...)...)
	cmd.Dir = b.WorktreePath
	envExtra := make([]string, 0, len(extraEnv)+1)
	envExtra = append(envExtra, "GIT_COMMON_DIR="+b.CommonDir)
	envExtra = append(envExtra, extraEnv...)
	cmd.Env = hardenedLocalGitEnv(envExtra...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.String(), err
}

func runPinnedGitStdout(ctx context.Context, b trustedWorktreeBinding, args ...string) (string, string, error) {
	out, stderr, err := runPinnedGitStdoutRaw(ctx, b, nil, args...)
	return string(out), stderr, err
}

func runPinnedGitNetwork(ctx context.Context, b trustedWorktreeBinding, args ...string) (string, error) {
	if err := verifyTrustedWorktreeLive(b); err != nil {
		return "", err
	}
	pinnedArgs := make([]string, 0, len(args)+2)
	pinnedArgs = append(pinnedArgs, "--git-dir="+b.GitDir, "--work-tree="+b.WorktreePath)
	pinnedArgs = append(pinnedArgs, args...)
	cmd := exec.CommandContext(ctx, "git", hardenedNetworkGitArgs(pinnedArgs...)...)
	cmd.Dir = b.WorktreePath
	cmd.Env = append(nonInteractiveGitEnv(), "GIT_COMMON_DIR="+b.CommonDir)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func trustedManifestDir(workspacesRoot string) string {
	return filepath.Join(filepath.Dir(filepath.Clean(workspacesRoot)), "manifests")
}

func trustedManifestPath(workspacesRoot, runBase string) (string, error) {
	if strings.TrimSpace(workspacesRoot) == "" || strings.TrimSpace(runBase) == "" {
		return "", errors.New("workspacesRoot and runBase are required")
	}
	realBase, err := filepath.EvalSymlinks(runBase)
	if err != nil {
		realBase = filepath.Clean(runBase)
	}
	sum := sha256.Sum256([]byte(filepath.Clean(realBase)))
	return filepath.Join(trustedManifestDir(workspacesRoot), hex.EncodeToString(sum[:])+".json"), nil
}

func trustedWorktreeBindingPath(workspacesRoot, worktreeDir string) (string, error) {
	if strings.TrimSpace(workspacesRoot) == "" || strings.TrimSpace(worktreeDir) == "" {
		return "", errors.New("workspacesRoot and worktreeDir are required")
	}
	realWT, err := filepath.EvalSymlinks(worktreeDir)
	if err != nil {
		realWT = filepath.Clean(worktreeDir)
	}
	sum := sha256.Sum256([]byte(filepath.Clean(realWT)))
	return filepath.Join(trustedManifestDir(workspacesRoot), "wt-"+hex.EncodeToString(sum[:])+".json"), nil
}

func writeAtomicPrivateFile(dst string, data []byte) error {
	return writeAtomicFile(dst, data, 0o600)
}

func writeAtomicFile(dst string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp-%d", dst, time.Now().UTC().UnixNano())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return errors.Join(err, f.Close(), os.Remove(tmp))
	}
	if err := f.Sync(); err != nil {
		return errors.Join(err, f.Close(), os.Remove(tmp))
	}
	if err := f.Close(); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	if err := os.Rename(tmp, dst); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

// validateSafeWorktreeConfigFile parses a non-empty config.worktree file using `git config --file`
// (which never invokes filters/hooks) and permits ONLY sparse-checkout boolean keys copied by
// `git worktree add` from a sparse-checkout backing repository.
func validateSafeWorktreeConfigFile(ctx context.Context, cfgPath string) error {
	cmd := exec.CommandContext(ctx, "git", "--no-replace-objects", "config", "--file", cfgPath, "--list")
	cmd.Env = hardenedLocalGitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("worktree.bind: parse config.worktree failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, _, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("worktree.bind: invalid config.worktree entry %q", line)
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "core.sparsecheckout", "core.sparsecheckoutcone", "index.sparse":
		default:
			return fmt.Errorf("worktree.bind: disallowed config.worktree key %q", key)
		}
	}
	return nil
}

// recordTrustedWorktreeBinding resolves the authoritative GitDir and CommonDir directly from
// the Node-trusted sourceRepoDir (NEVER from the agent-writable worktree/.git or commondir)
// and persists the binding outside workspacesRoot under hubs/<hub_ref>/manifests/.
func recordTrustedWorktreeBinding(ctx context.Context, workspacesRoot, sourceRepoDir, worktreeDir string) (trustedWorktreeBinding, error) {
	realWT, err := filepath.EvalSymlinks(worktreeDir)
	if err != nil {
		return trustedWorktreeBinding{}, fmt.Errorf("worktree.bind.eval_wt: %w", err)
	}
	realWT = filepath.Clean(realWT)

	commonOut, err := runGit(ctx, "-C", sourceRepoDir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return trustedWorktreeBinding{}, fmt.Errorf("worktree.bind.common_dir: %w (%s)", err, strings.TrimSpace(commonOut))
	}
	realCommon, err := filepath.EvalSymlinks(filepath.Clean(strings.TrimSpace(commonOut)))
	if err != nil {
		return trustedWorktreeBinding{}, fmt.Errorf("worktree.bind.eval_common: %w", err)
	}
	realCommon = filepath.Clean(realCommon)

	// Locate the exact worktree admin directory inside <realCommon>/worktrees/ whose `gitdir`
	// back-pointer matches `<realWT>/.git`, never reading `<realWT>/.git` itself.
	expectedGitFile := filepath.Join(realWT, ".git")
	worktreesDir := filepath.Join(realCommon, "worktrees")
	entries, err := os.ReadDir(worktreesDir)
	if err != nil {
		return trustedWorktreeBinding{}, fmt.Errorf("worktree.bind.readdir: %w", err)
	}
	var matchedGitDir string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candDir := filepath.Join(worktreesDir, entry.Name())
		backRaw, rErr := os.ReadFile(filepath.Join(candDir, "gitdir"))
		if rErr != nil {
			continue
		}
		backPath := strings.TrimSpace(string(backRaw))
		if backPath == "" {
			continue
		}
		if !filepath.IsAbs(backPath) {
			backPath = filepath.Join(candDir, backPath)
		}
		// Resolve parent directory of `.git` so even if an attacker deleted/replaced `.git`
		// inside a reused worktree, matching `<realWT>/.git` still identifies the authentic admin dir.
		backParent, pErr := filepath.EvalSymlinks(filepath.Dir(filepath.Clean(backPath)))
		if pErr != nil {
			continue
		}
		if filepath.Join(filepath.Clean(backParent), filepath.Base(backPath)) == expectedGitFile {
			realCand, cErr := filepath.EvalSymlinks(candDir)
			if cErr != nil {
				continue
			}
			matchedGitDir = filepath.Clean(realCand)
			break
		}
	}
	if matchedGitDir == "" {
		return trustedWorktreeBinding{}, errors.New("worktree.bind: worktree admin dir not found under trusted repository")
	}

	// Pin `<matchedGitDir>/config.worktree` so Linux bwrap can bind-mount it read-only (`--ro-bind`)
	// even when the backing repo has `extensions.worktreeConfig = true` (e.g. sparse-checkout/scalar).
	// If git worktree add copied sparse-checkout settings into config.worktree, validate that ONLY
	// safe `core.sparsecheckout` / `core.sparsecheckoutcone` keys exist and pin its SHA-256 digest.
	wtCfgPath := filepath.Join(matchedGitDir, "config.worktree")
	var wtCfgBytes []byte
	info, statErr := os.Lstat(wtCfgPath)
	switch {
	case errors.Is(statErr, os.ErrNotExist):
		if wErr := os.WriteFile(wtCfgPath, nil, 0o600); wErr != nil {
			return trustedWorktreeBinding{}, fmt.Errorf("worktree.bind.init_config_worktree: %w", wErr)
		}
	case statErr != nil:
		return trustedWorktreeBinding{}, fmt.Errorf("worktree.bind.stat_config_worktree: %w", statErr)
	case !info.Mode().IsRegular():
		return trustedWorktreeBinding{}, errors.New("worktree.bind: existing config.worktree must be a regular file")
	default:
		var rErr error
		wtCfgBytes, rErr = os.ReadFile(wtCfgPath)
		if rErr != nil {
			return trustedWorktreeBinding{}, fmt.Errorf("worktree.bind.read_config_worktree: %w", rErr)
		}
		if len(bytes.TrimSpace(wtCfgBytes)) > 0 {
			if vErr := validateSafeWorktreeConfigFile(ctx, wtCfgPath); vErr != nil {
				return trustedWorktreeBinding{}, vErr
			}
		}
	}
	cfgSum := sha256.Sum256(wtCfgBytes)
	binding := trustedWorktreeBinding{
		WorktreePath:         realWT,
		GitDir:               matchedGitDir,
		CommonDir:            realCommon,
		WorktreeConfigSHA256: hex.EncodeToString(cfgSum[:]),
	}
	if err := verifyTrustedWorktreeBinding(workspacesRoot, realWT, binding); err != nil {
		return trustedWorktreeBinding{}, err
	}
	// Atomically restore authentic `<realWT>/.git` pointer on creation/reuse (never following symlinks)
	// so any prior-run tamper of `.git` is healed before sandbox setup.
	if err := writeAtomicFile(expectedGitFile, []byte("gitdir: "+matchedGitDir+"\n"), 0o644); err != nil {
		return trustedWorktreeBinding{}, fmt.Errorf("worktree.bind.restore_dotgit: %w", err)
	}
	dst, err := trustedWorktreeBindingPath(workspacesRoot, realWT)
	if err != nil {
		return trustedWorktreeBinding{}, err
	}
	raw, err := json.Marshal(binding)
	if err != nil {
		return trustedWorktreeBinding{}, err
	}
	if err := writeAtomicPrivateFile(dst, raw); err != nil {
		return trustedWorktreeBinding{}, fmt.Errorf("worktree.bind.write: %w", err)
	}
	return binding, nil
}

func readTrustedWorktreeBinding(workspacesRoot, worktreeDir string) (trustedWorktreeBinding, error) {
	realWT, err := filepath.EvalSymlinks(worktreeDir)
	if err != nil {
		return trustedWorktreeBinding{}, fmt.Errorf("worktree.binding.eval: %w", err)
	}
	realWT = filepath.Clean(realWT)
	src, err := trustedWorktreeBindingPath(workspacesRoot, realWT)
	if err != nil {
		return trustedWorktreeBinding{}, err
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return trustedWorktreeBinding{}, fmt.Errorf("worktree.binding.missing: %w", err)
	}
	var binding trustedWorktreeBinding
	if err := json.Unmarshal(raw, &binding); err != nil {
		return trustedWorktreeBinding{}, fmt.Errorf("worktree.binding.parse: %w", err)
	}
	if err := verifyTrustedWorktreeBinding(workspacesRoot, realWT, binding); err != nil {
		return trustedWorktreeBinding{}, err
	}
	return binding, nil
}

func removeTrustedWorktreeBinding(workspacesRoot, worktreeDir string) {
	if dst, err := trustedWorktreeBindingPath(workspacesRoot, worktreeDir); err == nil {
		_ = os.Remove(dst) //nolint:errcheck // best-effort cleanup on worktree release
	}
}

func verifyTrustedWorktreeBinding(workspacesRoot, realWT string, b trustedWorktreeBinding) error {
	if b.WorktreePath == "" || b.GitDir == "" || b.CommonDir == "" || b.WorktreeConfigSHA256 == "" {
		return errors.New("worktree.binding: incomplete binding")
	}
	if filepath.Clean(b.WorktreePath) != filepath.Clean(realWT) {
		return errors.New("worktree.binding: worktree path mismatch")
	}
	if !filepath.IsAbs(b.GitDir) || !filepath.IsAbs(b.CommonDir) {
		return errors.New("worktree.binding: absolute git paths required")
	}
	if workspacesRoot != "" {
		if realWS, wsErr := filepath.EvalSymlinks(workspacesRoot); wsErr == nil {
			realWS = filepath.Clean(realWS)
			for _, p := range []string{filepath.Clean(b.GitDir), filepath.Clean(b.CommonDir)} {
				if p == realWS || strings.HasPrefix(p, realWS+string(filepath.Separator)) {
					return errors.New("worktree.binding: git paths must reside outside workspaces root")
				}
			}
		}
	}
	expectedParent := filepath.Join(filepath.Clean(b.CommonDir), "worktrees")
	if filepath.Dir(filepath.Clean(b.GitDir)) != expectedParent {
		return errors.New("worktree.binding: gitdir is not a direct child of common_dir/worktrees")
	}
	return nil
}

// writeTrustedWorkspaceManifest persists an authoritative copy of the mounted workspace layout
// OUTSIDE workspacesRoot (under hubs/<hub_ref>/manifests/) so sandboxed runs cannot tamper with
// which directories Node runs git checkpoint/review commands against.
func writeTrustedWorkspaceManifest(workspacesRoot, runBase string, manifestBytes []byte) error {
	dst, err := trustedManifestPath(workspacesRoot, runBase)
	if err != nil {
		return err
	}
	return writeAtomicPrivateFile(dst, manifestBytes)
}

func readTrustedWorkspaceManifest(workspacesRoot, runBase string) (workspaceManifest, error) {
	src, err := trustedManifestPath(workspacesRoot, runBase)
	if err != nil {
		return workspaceManifest{}, err
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return workspaceManifest{}, err
	}
	var mf workspaceManifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		return workspaceManifest{}, err
	}
	return mf, nil
}

const worktreeAddAtomicTimeout = 5 * time.Minute

// acquireWorktreePathLock serializes concurrent worktree detect/cleanup/add/bind operations
// targeting the same path via a cancelable advisory flock stored outside workspacesRoot.
func acquireWorktreePathLock(ctx context.Context, workspacesRoot, targetPath string) (func(), error) {
	if strings.TrimSpace(workspacesRoot) == "" || strings.TrimSpace(targetPath) == "" {
		return func() {}, nil
	}
	cleanTarget := filepath.Clean(targetPath)
	if abs, err := filepath.Abs(cleanTarget); err == nil {
		cleanTarget = abs
	}
	sum := sha256.Sum256([]byte(cleanTarget))
	lockDir := filepath.Join(trustedManifestDir(workspacesRoot), "locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, fmt.Errorf("worktree.lock_dir: %w", err)
	}
	lockPath := filepath.Join(lockDir, "wt-"+hex.EncodeToString(sum[:])+".lock")
	f, err := fsroot.AcquireFlockContext(ctx, lockPath)
	if err != nil {
		return nil, fmt.Errorf("worktree.lock: %w", err)
	}
	return func() {
		_ = fsroot.ReleaseFlock(f) //nolint:errcheck // best-effort flock release
	}, nil
}

// findTrustedWorktreeAdminDir locates worktreeDir's authoritative Git admin directory strictly
// by scanning `<commonDir>/worktrees/*/gitdir` from the trusted sourceRepoDir, NEVER reading
// agent-writable `<worktreeDir>/.git`.
func findTrustedWorktreeAdminDir(ctx context.Context, sourceRepoDir, worktreeDir string) (string, bool) {
	if strings.TrimSpace(sourceRepoDir) == "" || strings.TrimSpace(worktreeDir) == "" {
		return "", false
	}
	realWT, err := filepath.EvalSymlinks(worktreeDir)
	if err != nil {
		realWT = filepath.Clean(worktreeDir)
		if parent, pErr := filepath.EvalSymlinks(filepath.Dir(realWT)); pErr == nil {
			realWT = filepath.Join(filepath.Clean(parent), filepath.Base(realWT))
		}
	}
	realWT = filepath.Clean(realWT)

	commonOut, err := runGit(ctx, "-C", sourceRepoDir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", false
	}
	realCommon, err := filepath.EvalSymlinks(filepath.Clean(strings.TrimSpace(commonOut)))
	if err != nil {
		return "", false
	}
	expectedGitFile := filepath.Join(realWT, ".git")
	worktreesDir := filepath.Join(filepath.Clean(realCommon), "worktrees")
	entries, err := os.ReadDir(worktreesDir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candDir := filepath.Join(worktreesDir, entry.Name())
		backRaw, rErr := os.ReadFile(filepath.Join(candDir, "gitdir"))
		if rErr != nil {
			continue
		}
		backPath := strings.TrimSpace(string(backRaw))
		if backPath == "" {
			continue
		}
		if !filepath.IsAbs(backPath) {
			backPath = filepath.Join(candDir, backPath)
		}
		backClean := filepath.Clean(backPath)
		backParent, pErr := filepath.EvalSymlinks(filepath.Dir(backClean))
		if pErr != nil {
			backParent = filepath.Dir(backClean)
		}
		if filepath.Join(filepath.Clean(backParent), filepath.Base(backClean)) == expectedGitFile {
			realCand, cErr := filepath.EvalSymlinks(candDir)
			if cErr != nil {
				return filepath.Clean(candDir), true
			}
			return filepath.Clean(realCand), true
		}
	}
	return "", false
}

// isAdminDirInitializing reports whether a trusted Git worktree admin dir still holds Git's
// `locked` marker with content "initializing" left behind by an interrupted `git worktree add`.
func isAdminDirInitializing(adminDir string) bool {
	if strings.TrimSpace(adminDir) == "" {
		return false
	}
	lockedBytes, err := os.ReadFile(filepath.Join(adminDir, "locked"))
	if err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(string(lockedBytes)), "initializing")
}

func isEmptyDir(path string) bool {
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) == 0
}

// cleanupIncompleteWorktree forcefully removes a partially created worktree (strictly from an
// interrupted `git worktree add`) and prunes stale admin metadata from sourceRepo.
func cleanupIncompleteWorktree(workspacesRoot, sourceRepo, wtPath string) {
	cCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if sourceRepo != "" && wtPath != "" {
		if adminDir, found := findTrustedWorktreeAdminDir(cCtx, sourceRepo, wtPath); found && isAdminDirInitializing(adminDir) {
			_ = os.Remove(filepath.Join(adminDir, "locked")) //nolint:errcheck // best-effort incomplete worktree unlock
		}
		// Pass --force twice so Git removes even locked/initializing worktrees cleanly.
		_, _, _ = runGitNonInteractive(cCtx, "", "-C", sourceRepo, "worktree", "remove", "--force", "--force", "--", wtPath) //nolint:errcheck // best-effort incomplete worktree cleanup
	}
	if wtPath != "" {
		_ = os.RemoveAll(wtPath) //nolint:errcheck // best-effort incomplete worktree cleanup
	}
	if workspacesRoot != "" && wtPath != "" {
		removeTrustedWorktreeBinding(workspacesRoot, wtPath)
	}
	if sourceRepo != "" {
		_, _, _ = runGitNonInteractive(cCtx, "", "-C", sourceRepo, "worktree", "prune") //nolint:errcheck // best-effort incomplete worktree cleanup
	}
}
