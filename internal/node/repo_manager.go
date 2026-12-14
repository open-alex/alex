package node

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
)

const (
	defaultVerifyTimeout = 20 * time.Second
	minVerifyTimeout     = 3 * time.Second
	maxVerifyTimeout     = 60 * time.Second
	maxSanitizedErrLen   = 320
)

var (
	reURLCreds     = regexp.MustCompile(`(https?://)([^/\s@]+)@`)
	reAuthHeader   = regexp.MustCompile(`(?i)(authorization:\s*(?:bearer|basic)\s+)[^\s"']+`)
	reTokenPattern = regexp.MustCompile(`(gh[pousr]_[A-Za-z0-9_]+|glpat-[A-Za-z0-9\-_]+|alex_tok_[A-Za-z0-9\-_]+|sk-[A-Za-z0-9\-_]{12,})`)
	reSafeBranchID = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
)

// RepoManager handles Node-side Git access probing, serialized Alex-managed bare mirrors,
// single/multi-repo run worktree assembly, and safe workspace cleanup.
type RepoManager struct {
	alexHome         string
	hubScopeDir      string
	reposDir         string
	workspacesDir    string
	minDiskFreeBytes int64
	dirLocks         *pathRWLock
}

// NewRepoManager constructs a RepoManager rooted at a Node's per-Hub repos and workspaces directories.
func NewRepoManager(alexHome, reposDir, workspacesDir string, minDiskFreeBytes int64) *RepoManager {
	if minDiskFreeBytes <= 0 {
		minDiskFreeBytes = MinDiskFreeBytes
	}
	hubScopeDir := ""
	if reposDir != "" {
		hubScopeDir = filepath.Dir(filepath.Clean(reposDir))
	} else if workspacesDir != "" {
		hubScopeDir = filepath.Dir(filepath.Clean(workspacesDir))
	}
	return &RepoManager{
		alexHome:         alexHome,
		hubScopeDir:      hubScopeDir,
		reposDir:         filepath.Clean(reposDir),
		workspacesDir:    filepath.Clean(workspacesDir),
		minDiskFreeBytes: minDiskFreeBytes,
		dirLocks:         newPathRWLock(),
	}
}

func (m *RepoManager) locks() *pathRWLock {
	if m.dirLocks == nil {
		m.dirLocks = newPathRWLock()
	}
	return m.dirLocks
}

// VerifyRepoAccessRequest mirrors nodepb.VerifyRepoAccessCommand.
type VerifyRepoAccessRequest struct {
	MountMode        domain.RepoMountMode
	VCSType          string // "" (auto-detect for attached) | git | directory
	RemoteURL        string
	NormalizedRemote string
	LocalPath        string
	AccessMode       domain.RepoAccessMode
	Timeout          time.Duration
}

// VerifyRepoAccessResult is returned inside CommandAck.result_json for VerifyRepoAccess.
type VerifyRepoAccessResult struct {
	OK                    bool                    `json:"ok"`
	VerifyStatus          domain.RepoVerifyStatus `json:"verify_status"`
	VCSType               string                  `json:"vcs_type,omitempty"`
	DetectedRemoteURL     string                  `json:"detected_remote_url,omitempty"`
	CanonicalPath         string                  `json:"canonical_path,omitempty"`
	Shareable             bool                    `json:"shareable,omitempty"`
	ResolvedDefaultBranch string                  `json:"resolved_default_branch,omitempty"`
	NormalizedOrigin      string                  `json:"normalized_origin,omitempty"`
	ErrorCode             string                  `json:"error_code,omitempty"`
	Message               string                  `json:"message,omitempty"`
}

// CleanupWorkspaceRequest mirrors nodepb.CleanupWorkspaceCommand.
type CleanupWorkspaceRequest struct {
	Kind             string
	TargetRelPath    string
	AttachedRepoPath string
}

// CleanupWorkspaceResult is returned inside CommandAck.result_json for CleanupWorkspace.
type CleanupWorkspaceResult struct {
	OK      bool   `json:"ok"`
	Removed bool   `json:"removed"`
	Pruned  bool   `json:"pruned"`
	Message string `json:"message,omitempty"`
}

// PrepareWorkspaceRequest describes the logical repositories to mount for a single Run.
type PrepareWorkspaceRequest struct {
	TenantID    string
	UserID      string
	SpaceSlug   string
	ProjectSlug string
	ScopeID     string
	ReadOnly    bool
	// Ephemeral requests immediate post-run cleanup of detached read-only worktrees (used for
	// one-shot FreshCheckout lookups). Non-ephemeral read-only worktrees are retained under
	// workspacesRoot so post-run Workspace Review can inspect their /0..N snapshots.
	Ephemeral   bool
	Mounts      []domain.MountedRepoSpec
	RemoteRepos []domain.RemoteRepoHint
}

// EphemeralWorktree identifies a detached read-only worktree created only for the life of one Run.
type EphemeralWorktree struct {
	GitDir string
	Path   string
}

// PreparedWorkspace describes the mounted directory layout passed into HarnessDriver.Start.
type PreparedWorkspace struct {
	Workdir                 string
	WorktreePath            string
	ExtraWritePaths         []string
	RegisteredDirWritePaths []string
	ManifestPath            string
	Ephemeral               []EphemeralWorktree
	Release                 func()
}

type workspaceManifest struct {
	SpaceSlug    string                  `json:"space_slug"`
	ProjectSlug  string                  `json:"project_slug,omitempty"`
	ScopeID      string                  `json:"scope_id"`
	ReadOnly     bool                    `json:"readonly"`
	MountedRepos []workspaceManifestRepo `json:"mounted_repos"`
	RemoteRepos  []domain.RemoteRepoHint `json:"remote_repos"`
	GeneratedAt  string                  `json:"generated_at"`
}

type workspaceManifestRepo struct {
	RepositoryID string               `json:"repository_id"`
	Slug         string               `json:"slug"`
	Alias        string               `json:"alias"`
	VCSType      string               `json:"vcs_type,omitempty"`
	MountMode    domain.RepoMountMode `json:"mount_mode"`
	Path         string               `json:"path"`
	Branch       string               `json:"branch,omitempty"`
	ReadOnly     bool                 `json:"readonly"`
}

// SanitizeGitStderr removes embedded URL credentials, authorization headers, and common API tokens
// from raw Git stderr and truncates it for safe persistence and UI display.
func SanitizeGitStderr(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = reURLCreds.ReplaceAllString(s, "${1}***@")
	s = reAuthHeader.ReplaceAllString(s, "${1}***")
	s = reTokenPattern.ReplaceAllString(s, "***")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " | ")
	if len(s) > maxSanitizedErrLen {
		s = s[:maxSanitizedErrLen-3] + "..."
	}
	return s
}

func nonInteractiveGitEnv() []string {
	base := os.Environ()
	overrides := []string{
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=true",
		"SSH_ASKPASS=true",
		"SSH_ASKPASS_REQUIRE=force",
		"GCM_INTERACTIVE=never",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=10",
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "GIT_TERMINAL_PROMPT", "GIT_ASKPASS", "SSH_ASKPASS", "SSH_ASKPASS_REQUIRE", "GCM_INTERACTIVE", "GIT_SSH_COMMAND":
			continue
		default:
			out = append(out, kv)
		}
	}
	return append(out, overrides...)
}

func runGitNonInteractive(ctx context.Context, stdin string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = nonInteractiveGitEnv()
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// VerifyRepoAccess runs a real non-interactive Git reachability and access-level probe on the Node.
func (m *RepoManager) VerifyRepoAccess(ctx context.Context, req VerifyRepoAccessRequest) VerifyRepoAccessResult {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultVerifyTimeout
	}
	if timeout < minVerifyTimeout {
		timeout = minVerifyTimeout
	}
	if timeout > maxVerifyTimeout {
		timeout = maxVerifyTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	accessMode := req.AccessMode
	if accessMode == "" {
		accessMode = domain.RepoAccessReadWrite
	}
	if err := domain.ValidateRepoMountMode(req.MountMode); err != nil {
		return VerifyRepoAccessResult{VerifyStatus: domain.RepoVerifyFailed, ErrorCode: "invalid_mount_mode", Message: err.Error()}
	}
	if err := domain.ValidateRepoAccessMode(accessMode); err != nil {
		return VerifyRepoAccessResult{VerifyStatus: domain.RepoVerifyFailed, ErrorCode: "invalid_access_mode", Message: err.Error()}
	}

	expectedNorm := strings.TrimSpace(req.NormalizedRemote)
	if strings.TrimSpace(req.RemoteURL) != "" {
		norm, err := domain.NormalizeGitRemote(req.RemoteURL)
		if err != nil {
			return VerifyRepoAccessResult{VerifyStatus: domain.RepoVerifyFailed, ErrorCode: "invalid_remote", Message: err.Error()}
		}
		if expectedNorm == "" {
			expectedNorm = norm
		}
	}

	if err := domain.ValidateRepoVCSType(req.VCSType); err != nil {
		return VerifyRepoAccessResult{VerifyStatus: domain.RepoVerifyFailed, ErrorCode: "invalid_vcs_type", Message: err.Error()}
	}
	if req.MountMode == domain.RepoMountAttached {
		return m.verifyAttached(pctx, req.LocalPath, strings.TrimSpace(req.VCSType), expectedNorm, accessMode)
	}
	if strings.TrimSpace(req.VCSType) == string(domain.RepoVCSDirectory) {
		return VerifyRepoAccessResult{VerifyStatus: domain.RepoVerifyFailed, ErrorCode: "invalid_mount_mode", Message: "plain directory requires attached mount_mode"}
	}
	res := m.verifyManaged(pctx, strings.TrimSpace(req.RemoteURL), accessMode)
	res.VCSType = string(domain.RepoVCSGit)
	res.DetectedRemoteURL = strings.TrimSpace(req.RemoteURL)
	res.Shareable = domain.IsShareableGitRemote(req.RemoteURL)
	return res
}

func (m *RepoManager) verifyAttached(ctx context.Context, rawPath, requestedVCS, expectedNorm string, accessMode domain.RepoAccessMode) VerifyRepoAccessResult {
	cleanPath := strings.TrimSpace(rawPath)
	if cleanPath == "~" || strings.HasPrefix(cleanPath, "~/") {
		if homeDir, hErr := os.UserHomeDir(); hErr == nil && strings.TrimSpace(homeDir) != "" {
			if cleanPath == "~" {
				cleanPath = homeDir
			} else {
				cleanPath = filepath.Join(homeDir, cleanPath[2:])
			}
		}
	}
	if cleanPath == "" || !filepath.IsAbs(cleanPath) {
		return VerifyRepoAccessResult{
			VerifyStatus: domain.RepoVerifyFailed,
			ErrorCode:    "invalid_local_path",
			Message:      "attached repository requires an absolute local_path",
		}
	}
	cleanPath = filepath.Clean(cleanPath)
	if driver.IsSensitiveHostPath(cleanPath, m.alexHome) {
		return VerifyRepoAccessResult{
			VerifyStatus: domain.RepoVerifyFailed,
			ErrorCode:    "sensitive_path_denied",
			Message:      "attached local_path references a protected host or Alex directory",
		}
	}
	resolvedPath, rErr := filepath.EvalSymlinks(cleanPath)
	if rErr != nil {
		code := "path_not_found"
		msg := "local_path does not exist or is not accessible"
		if errors.Is(rErr, os.ErrPermission) {
			code = "permission_denied"
			msg = "permission denied accessing local_path"
		}
		return VerifyRepoAccessResult{
			VerifyStatus: domain.RepoVerifyFailed,
			ErrorCode:    code,
			Message:      msg,
		}
	}
	resolvedPath = filepath.Clean(resolvedPath)
	if driver.IsSensitiveHostPath(resolvedPath, m.alexHome) {
		return VerifyRepoAccessResult{
			VerifyStatus: domain.RepoVerifyFailed,
			ErrorCode:    "sensitive_path_denied",
			Message:      "attached local_path resolves inside a protected host or Alex directory",
		}
	}
	info, err := os.Stat(resolvedPath)
	if err != nil || !info.IsDir() {
		return VerifyRepoAccessResult{
			VerifyStatus: domain.RepoVerifyFailed,
			ErrorCode:    "path_not_found",
			Message:      "local_path does not exist or is not a directory",
		}
	}
	stdout, stderr, err := runGitNonInteractive(ctx, "", "-C", resolvedPath, "rev-parse", "--git-common-dir", "--is-bare-repository")
	if err != nil {
		if requestedVCS == string(domain.RepoVCSGit) || expectedNorm != "" {
			return VerifyRepoAccessResult{
				VerifyStatus:  domain.RepoVerifyFailed,
				CanonicalPath: resolvedPath,
				ErrorCode:     "not_a_git_repo",
				Message:       SanitizeGitStderr(stderr),
			}
		}
		return verifyPlainDirectory(resolvedPath, accessMode)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) == 0 {
		if requestedVCS == string(domain.RepoVCSGit) || expectedNorm != "" {
			return VerifyRepoAccessResult{VerifyStatus: domain.RepoVerifyFailed, CanonicalPath: resolvedPath, ErrorCode: "not_a_git_repo", Message: "unable to resolve git dir"}
		}
		return verifyPlainDirectory(resolvedPath, accessMode)
	}
	gitDir := strings.TrimSpace(lines[0])
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(resolvedPath, gitDir)
	}
	gitDir = filepath.Clean(gitDir)

	var normOrigin string
	var detectedRemote string
	if originOut, _, oErr := runGitNonInteractive(ctx, "", "-C", resolvedPath, "remote", "get-url", "origin"); oErr == nil {
		originRaw := strings.TrimSpace(originOut)
		if originRaw != "" {
			candidate := originRaw
			if filepath.IsAbs(candidate) && !strings.Contains(candidate, "..") {
				candidate = "file://" + filepath.Clean(candidate)
			}
			norm, nErr := domain.NormalizeGitRemote(candidate)
			if nErr == nil {
				normOrigin = norm
				detectedRemote = candidate
			} else if expectedNorm != "" {
				return VerifyRepoAccessResult{
					VerifyStatus:  domain.RepoVerifyFailed,
					CanonicalPath: resolvedPath,
					ErrorCode:     "remote_mismatch",
					Message:       "local origin remote URL format is unsupported or embeds credentials",
				}
			}
		}
	}
	if expectedNorm != "" && normOrigin != expectedNorm {
		return VerifyRepoAccessResult{
			VerifyStatus:     domain.RepoVerifyFailed,
			VCSType:          string(domain.RepoVCSGit),
			CanonicalPath:    resolvedPath,
			NormalizedOrigin: normOrigin,
			ErrorCode:        "remote_mismatch",
			Message:          fmt.Sprintf("local origin (%q) does not match repository remote (%q)", normOrigin, expectedNorm),
		}
	}

	defaultBranch := detectLocalDefaultBranch(ctx, resolvedPath)
	shareable := domain.IsShareableGitRemote(detectedRemote)
	writable := probeDirWritable(gitDir) && probeDirWritable(filepath.Join(gitDir, "objects"))
	if accessMode == domain.RepoAccessReadOnly {
		status := domain.RepoVerifyOKRO
		if writable {
			status = domain.RepoVerifyOKRW
		}
		return VerifyRepoAccessResult{
			OK:                    true,
			VerifyStatus:          status,
			VCSType:               string(domain.RepoVCSGit),
			DetectedRemoteURL:     detectedRemote,
			CanonicalPath:         resolvedPath,
			Shareable:             shareable,
			ResolvedDefaultBranch: defaultBranch,
			NormalizedOrigin:      normOrigin,
		}
	}
	if !writable {
		return VerifyRepoAccessResult{
			OK:                    false,
			VerifyStatus:          domain.RepoVerifyOKRO,
			VCSType:               string(domain.RepoVCSGit),
			DetectedRemoteURL:     detectedRemote,
			CanonicalPath:         resolvedPath,
			Shareable:             shareable,
			ResolvedDefaultBranch: defaultBranch,
			NormalizedOrigin:      normOrigin,
			ErrorCode:             "gitdir_readonly",
			Message:               "local repository git directory is not writable by this Node",
		}
	}
	return VerifyRepoAccessResult{
		OK:                    true,
		VerifyStatus:          domain.RepoVerifyOKRW,
		VCSType:               string(domain.RepoVCSGit),
		DetectedRemoteURL:     detectedRemote,
		CanonicalPath:         resolvedPath,
		Shareable:             shareable,
		ResolvedDefaultBranch: defaultBranch,
		NormalizedOrigin:      normOrigin,
	}
}

func verifyPlainDirectory(resolvedPath string, accessMode domain.RepoAccessMode) VerifyRepoAccessResult {
	writable := probeDirWritable(resolvedPath)
	if accessMode == domain.RepoAccessReadOnly {
		status := domain.RepoVerifyOKRO
		if writable {
			status = domain.RepoVerifyOKRW
		}
		return VerifyRepoAccessResult{
			OK:            true,
			VerifyStatus:  status,
			VCSType:       string(domain.RepoVCSDirectory),
			CanonicalPath: resolvedPath,
			Shareable:     false,
		}
	}
	if !writable {
		return VerifyRepoAccessResult{
			OK:            false,
			VerifyStatus:  domain.RepoVerifyOKRO,
			VCSType:       string(domain.RepoVCSDirectory),
			CanonicalPath: resolvedPath,
			Shareable:     false,
			ErrorCode:     "dir_readonly",
			Message:       "local directory is not writable by this Node",
		}
	}
	return VerifyRepoAccessResult{
		OK:            true,
		VerifyStatus:  domain.RepoVerifyOKRW,
		VCSType:       string(domain.RepoVCSDirectory),
		CanonicalPath: resolvedPath,
		Shareable:     false,
	}
}

func (m *RepoManager) verifyManaged(ctx context.Context, remoteURL string, accessMode domain.RepoAccessMode) VerifyRepoAccessResult {
	if remoteURL == "" {
		return VerifyRepoAccessResult{
			VerifyStatus: domain.RepoVerifyFailed,
			ErrorCode:    "remote_required",
			Message:      "managed repository requires remote_url",
		}
	}
	norm, err := domain.NormalizeGitRemote(remoteURL)
	if err != nil {
		return VerifyRepoAccessResult{
			VerifyStatus: domain.RepoVerifyFailed,
			ErrorCode:    "invalid_remote",
			Message:      err.Error(),
		}
	}
	stdout, stderr, err := runGitNonInteractive(ctx, "", "ls-remote", "--symref", "--", remoteURL, "HEAD")
	if err != nil {
		msg := SanitizeGitStderr(stderr)
		if msg == "" {
			msg = SanitizeGitStderr(err.Error())
		}
		return VerifyRepoAccessResult{
			VerifyStatus:     domain.RepoVerifyFailed,
			NormalizedOrigin: norm,
			ErrorCode:        "remote_unreachable",
			Message:          msg,
		}
	}
	defaultBranch := parseSymrefHead(stdout)
	if accessMode == domain.RepoAccessReadOnly {
		return VerifyRepoAccessResult{
			OK:                    true,
			VerifyStatus:          domain.RepoVerifyOKRO,
			ResolvedDefaultBranch: defaultBranch,
			NormalizedOrigin:      norm,
		}
	}
	if wErr := probeRemoteWriteAccess(ctx, remoteURL); wErr != nil {
		return VerifyRepoAccessResult{
			OK:                    false,
			VerifyStatus:          domain.RepoVerifyOKRO,
			ResolvedDefaultBranch: defaultBranch,
			NormalizedOrigin:      norm,
			ErrorCode:             "remote_write_denied",
			Message:               SanitizeGitStderr(wErr.Error()),
		}
	}
	return VerifyRepoAccessResult{
		OK:                    true,
		VerifyStatus:          domain.RepoVerifyOKRW,
		ResolvedDefaultBranch: defaultBranch,
		NormalizedOrigin:      norm,
	}
}

// resolveGitPushURL applies Git's url.<base>.pushInsteadOf and url.<base>.insteadOf
// rewrites (longest matching prefix, pushInsteadOf taking precedence) so write-access
// probing follows the exact same transport that `git push` will use.
func resolveGitPushURL(ctx context.Context, rawURL string) string {
	stdout, _, err := runGitNonInteractive(ctx, "", "config", "--get-regexp", `^url\..*\.(pushinsteadof|insteadof)$`)
	if err != nil || strings.TrimSpace(stdout) == "" {
		return rawURL
	}
	return applyGitURLRewrites(rawURL, stdout)
}

func applyGitURLRewrites(rawURL, configOut string) string {
	bestPushLen, bestPushBase, bestPushFrom := 0, "", ""
	bestAnyLen, bestAnyBase, bestAnyFrom := 0, "", ""
	for line := range strings.SplitSeq(configOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, " ")
		if !ok || val == "" || !strings.HasPrefix(rawURL, val) {
			continue
		}
		lowerKey := strings.ToLower(key)
		if strings.HasSuffix(lowerKey, ".pushinsteadof") && strings.HasPrefix(lowerKey, "url.") {
			base := key[len("url.") : len(key)-len(".pushinsteadof")]
			if len(val) > bestPushLen {
				bestPushLen, bestPushBase, bestPushFrom = len(val), base, val
			}
		} else if strings.HasSuffix(lowerKey, ".insteadof") && strings.HasPrefix(lowerKey, "url.") {
			base := key[len("url.") : len(key)-len(".insteadof")]
			if len(val) > bestAnyLen {
				bestAnyLen, bestAnyBase, bestAnyFrom = len(val), base, val
			}
		}
	}
	if bestPushLen > 0 {
		return bestPushBase + strings.TrimPrefix(rawURL, bestPushFrom)
	}
	if bestAnyLen > 0 {
		return bestAnyBase + strings.TrimPrefix(rawURL, bestAnyFrom)
	}
	return rawURL
}

// fillGitHTTPCredentials asks Git's configured non-interactive credential helpers
// (e.g. gh auth git-credential) for HTTP Basic credentials for u.
func fillGitHTTPCredentials(ctx context.Context, u *url.URL) (username, password string) {
	if u == nil || u.Host == "" {
		return "", ""
	}
	var in bytes.Buffer
	fmt.Fprintf(&in, "protocol=%s\nhost=%s\n", strings.ToLower(u.Scheme), u.Host)
	if p := strings.TrimPrefix(u.Path, "/"); p != "" {
		fmt.Fprintf(&in, "path=%s\n", p)
	}
	in.WriteByte('\n')

	cmd := exec.CommandContext(ctx, "git", "credential", "fill")
	cmd.Stdin = &in
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", ""
	}
	for line := range strings.SplitSeq(stdout.String(), "\n") {
		line = strings.TrimRight(line, "\r")
		if k, v, ok := strings.Cut(line, "="); ok {
			switch k {
			case "username":
				username = v
			case "password":
				password = v
			}
		}
	}
	return username, password
}

func resolveGitHTTPProxy(ctx context.Context, remoteURL string) *url.URL {
	stdout, _, err := runGitNonInteractive(ctx, "", "config", "--get-urlmatch", "http.proxy", remoteURL)
	if err != nil {
		return nil
	}
	raw := strings.TrimSpace(stdout)
	if raw == "" {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil
	}
	return parsed
}

func probeRemoteWriteAccess(ctx context.Context, remoteURL string) error {
	effectiveURL := resolveGitPushURL(ctx, remoteURL)
	if strings.Contains(effectiveURL, "://") {
		u, err := url.Parse(effectiveURL)
		if err != nil {
			return err
		}
		switch strings.ToLower(u.Scheme) {
		case "file":
			target := filepath.Clean(u.Path)
			info, statErr := os.Stat(target)
			if statErr != nil || !info.IsDir() {
				return errors.New("file remote path is not a directory")
			}
			gitDir := target
			if sub := filepath.Join(target, ".git"); isDir(sub) {
				gitDir = sub
			}
			if !probeDirWritable(gitDir) || !probeDirWritable(filepath.Join(gitDir, "objects")) {
				return errors.New("file remote repository is not writable")
			}
			return nil
		case "http", "https":
			probeURL := strings.TrimRight(effectiveURL, "/") + "/info/refs?service=git-receive-pack"
			req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
			if reqErr != nil {
				return reqErr
			}
			req.Header.Set("User-Agent", "git/alex-probe")
			if user, pass := fillGitHTTPCredentials(ctx, u); user != "" || pass != "" {
				req.SetBasicAuth(user, pass)
			}
			client := http.DefaultClient
			if proxyURL := resolveGitHTTPProxy(ctx, effectiveURL); proxyURL != nil {
				var tr *http.Transport
				if base, ok := http.DefaultTransport.(*http.Transport); ok {
					tr = base.Clone()
				} else {
					tr = &http.Transport{}
				}
				tr.Proxy = http.ProxyURL(proxyURL)
				client = &http.Client{Transport: tr}
			}
			resp, doErr := client.Do(req)
			if doErr != nil {
				return doErr
			}
			defer func() { _ = resp.Body.Close() }() //nolint:errcheck // best-effort close after HTTP status check
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			return fmt.Errorf("git-receive-pack probe returned HTTP %d (use SSH or read_only mode if credential helper is interactive)", resp.StatusCode)
		case "ssh":
			host := strings.TrimSpace(u.Hostname())
			user := ""
			if u.User != nil {
				user = u.User.Username()
			}
			port := u.Port()
			repoPath := strings.TrimPrefix(u.Path, "/")
			if strings.HasPrefix(u.Path, "/~") {
				repoPath = strings.TrimPrefix(u.Path, "/")
			} else if strings.HasPrefix(u.Path, "/") {
				repoPath = u.Path
			}
			return probeSSHReceivePack(ctx, user, host, port, repoPath)
		default:
			return fmt.Errorf("unsupported scheme %q", u.Scheme)
		}
	}
	// SCP-style [user@]host:path
	colonIdx := strings.IndexByte(effectiveURL, ':')
	if colonIdx <= 0 {
		return errors.New("invalid ssh remote URL")
	}
	hostPart := effectiveURL[:colonIdx]
	repoPath := effectiveURL[colonIdx+1:]
	user := ""
	host := hostPart
	if atIdx := strings.LastIndexByte(hostPart, '@'); atIdx >= 0 {
		user = hostPart[:atIdx]
		host = hostPart[atIdx+1:]
	}
	return probeSSHReceivePack(ctx, user, host, "", repoPath)
}

func probeSSHReceivePack(ctx context.Context, user, host, port, repoPath string) error {
	if host == "" || strings.HasPrefix(host, "-") || strings.HasPrefix(user, "-") || strings.HasPrefix(repoPath, "-") {
		return errors.New("unsafe ssh remote target")
	}
	target := host
	if user != "" {
		target = user + "@" + host
	}
	args := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	if port != "" {
		args = append(args, "-p", port)
	}
	escapedPath := "'" + strings.ReplaceAll(repoPath, "'", `'\''`) + "'"
	args = append(args, "--", target, "git-receive-pack "+escapedPath)
	cmd := exec.CommandContext(ctx, "ssh", args...)
	// Send immediate Git pkt-line flush packet so git-receive-pack closes cleanly without uploading objects.
	cmd.Stdin = strings.NewReader("0000")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := SanitizeGitStderr(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("ssh git-receive-pack probe failed: %s", msg)
	}
	return nil
}

// EnsureBareMirror serializes cloning/fetching an Alex-managed bare repository via a context-cancelable
// advisory flock. Initial sync uses a resumable `.partial` bare directory with explicit fetch refspecs
// (`+refs/heads/*:refs/remotes/origin/*`, `--no-tags`) so interrupted clones retain downloaded objects,
// initial setup performs a single fetch pass, and local `refs/heads/alex/*` branches are never pruned.
func (m *RepoManager) EnsureBareMirror(ctx context.Context, tenantID, spaceSlug, repoSlug, remoteURL string) (string, error) {
	if err := fsroot.ValidateSegment(tenantID); err != nil {
		return "", fmt.Errorf("repo.mirror: tenant_id: %w", err)
	}
	if err := domain.ValidateSpaceSlug(spaceSlug); err != nil {
		return "", fmt.Errorf("repo.mirror: space_slug: %w", err)
	}
	if err := domain.ValidateEntitySlug(repoSlug, "repo_slug"); err != nil {
		return "", fmt.Errorf("repo.mirror: %w", err)
	}
	if _, err := domain.NormalizeGitRemote(remoteURL); err != nil {
		return "", fmt.Errorf("repo.mirror: %w", err)
	}
	if strings.TrimSpace(remoteURL) == "" {
		return "", errors.New("repo.mirror: remote_url is required")
	}
	if err := os.MkdirAll(m.reposDir, 0o750); err != nil {
		return "", fmt.Errorf("repo.mirror.mkdir_root: %w", err)
	}
	if free, err := DiskFreeBytes(m.reposDir); err == nil && free < m.minDiskFreeBytes {
		return "", fmt.Errorf("repo.mirror: insufficient disk space (%d bytes free < %d required)", free, m.minDiskFreeBytes)
	}

	spaceDir := filepath.Join(m.reposDir, tenantID, spaceSlug)
	mirrorPath := filepath.Join(spaceDir, repoSlug+".git")
	lockFile, err := fsroot.AcquireFlockContext(ctx, mirrorPath+".lock")
	if err != nil {
		return "", fmt.Errorf("repo.mirror.lock: %w", err)
	}
	defer func() { _ = fsroot.ReleaseFlock(lockFile) }() //nolint:errcheck // best-effort flock release on return

	partialPath := mirrorPath + ".partial"
	const mirrorRefspec = "+refs/heads/*:refs/remotes/origin/*"

	if _, statErr := os.Stat(filepath.Join(mirrorPath, "HEAD")); errors.Is(statErr, os.ErrNotExist) {
		if err := ensureResumablePartialBare(ctx, partialPath, remoteURL, mirrorRefspec); err != nil {
			return "", err
		}
		// Phase 1 (best-effort): fetch default branch first so large monorepos commit the main
		// packfile to disk before fetching remaining branches; retries reuse those objects.
		var defBranch string
		if headOut, _, lsErr := runGitNonInteractive(ctx, "", "ls-remote", "--symref", "--", remoteURL, "HEAD"); lsErr == nil {
			if candidate := parseSymrefHead(headOut); candidate != "" && validateGitRef(candidate) == nil {
				defBranch = candidate
				if _, _, phase1Err := runGitNonInteractive(ctx, "", "--git-dir="+partialPath, "fetch", "--no-tags", "origin", "refs/heads/"+defBranch+":refs/remotes/origin/"+defBranch); phase1Err != nil {
					obs.Logger(ctx).Debug("repo mirror phase-1 default branch fetch skipped", "repo", repoSlug, "branch", defBranch, "err", phase1Err)
				}
			}
		}
		// Phase 2: fetch all upstream heads into refs/remotes/origin/* (preserving partialPath on failure/timeout).
		if _, stderr, fetchErr := runGitNonInteractive(ctx, "", "--git-dir="+partialPath, "fetch", "--prune", "--no-tags", "origin"); fetchErr != nil {
			return "", fmt.Errorf("repo.mirror.clone_fetch: %s", SanitizeGitStderr(stderr))
		}
		if _, _, headErr := runGitNonInteractive(ctx, "", "--git-dir="+partialPath, "remote", "set-head", "origin", "-a"); headErr != nil {
			obs.Logger(ctx).Debug("repo mirror set-head best-effort skipped", "repo", repoSlug, "err", headErr)
			if defBranch != "" && gitRefExists(ctx, partialPath, "refs/remotes/origin/"+defBranch) {
				if _, _, symErr := runGitNonInteractive(ctx, "", "--git-dir="+partialPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/"+defBranch); symErr != nil {
					obs.Logger(ctx).Debug("repo mirror fallback symbolic-ref skipped", "repo", repoSlug, "branch", defBranch, "err", symErr)
				}
			}
		}
		if rmErr := os.RemoveAll(mirrorPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return "", fmt.Errorf("repo.mirror.clear_stale: %w", rmErr)
		}
		if renErr := os.Rename(partialPath, mirrorPath); renErr != nil {
			return "", fmt.Errorf("repo.mirror.rename: %w", renErr)
		}
		return mirrorPath, nil
	}

	// Clean any stale leftover partial staging directory once mirrorPath exists.
	if _, pErr := os.Stat(partialPath); pErr == nil {
		_ = os.RemoveAll(partialPath) //nolint:errcheck // best-effort stale partial cleanup
	}

	if curURL, _, uErr := runGitNonInteractive(ctx, "", "--git-dir="+mirrorPath, "remote", "get-url", "origin"); uErr != nil || strings.TrimSpace(curURL) != remoteURL {
		if _, stderr, err := runGitNonInteractive(ctx, "", "--git-dir="+mirrorPath, "remote", "set-url", "origin", "--", remoteURL); err != nil {
			return "", fmt.Errorf("repo.mirror.set_url: %s", SanitizeGitStderr(stderr))
		}
	}
	if curSpec, _, fErr := runGitNonInteractive(ctx, "", "--git-dir="+mirrorPath, "config", "--get", "remote.origin.fetch"); fErr != nil || strings.TrimSpace(curSpec) != mirrorRefspec {
		if _, stderr, err := runGitNonInteractive(ctx, "", "--git-dir="+mirrorPath, "config", "remote.origin.fetch", mirrorRefspec); err != nil {
			return "", fmt.Errorf("repo.mirror.refspec: %s", SanitizeGitStderr(stderr))
		}
	}
	if _, stderr, err := runGitNonInteractive(ctx, "", "--git-dir="+mirrorPath, "fetch", "--prune", "--no-tags", "origin"); err != nil {
		return "", fmt.Errorf("repo.mirror.fetch: %s", SanitizeGitStderr(stderr))
	}
	return mirrorPath, nil
}

func ensureResumablePartialBare(ctx context.Context, partialPath, remoteURL, fetchRefspec string) error {
	reusable := false
	if _, err := os.Stat(filepath.Join(partialPath, "HEAD")); err == nil {
		if isBareOut, _, bErr := runGitNonInteractive(ctx, "", "--git-dir="+partialPath, "rev-parse", "--is-bare-repository"); bErr == nil && strings.TrimSpace(isBareOut) == "true" {
			if curURL, _, uErr := runGitNonInteractive(ctx, "", "--git-dir="+partialPath, "remote", "get-url", "origin"); uErr == nil && strings.TrimSpace(curURL) == remoteURL {
				reusable = true
			}
		}
	}
	if !reusable {
		if rmErr := os.RemoveAll(partialPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("repo.mirror.reset_partial: %w", rmErr)
		}
		if _, stderr, initErr := runGitNonInteractive(ctx, "", "init", "--bare", "--", partialPath); initErr != nil {
			return fmt.Errorf("repo.mirror.init_partial: %s", SanitizeGitStderr(stderr))
		}
		if _, stderr, addErr := runGitNonInteractive(ctx, "", "--git-dir="+partialPath, "remote", "add", "origin", "--", remoteURL); addErr != nil {
			return fmt.Errorf("repo.mirror.partial_remote: %s", SanitizeGitStderr(stderr))
		}
	}
	if _, stderr, cfgErr := runGitNonInteractive(ctx, "", "--git-dir="+partialPath, "config", "remote.origin.fetch", fetchRefspec); cfgErr != nil {
		return fmt.Errorf("repo.mirror.partial_refspec: %s", SanitizeGitStderr(stderr))
	}
	if _, stderr, tagErr := runGitNonInteractive(ctx, "", "--git-dir="+partialPath, "config", "remote.origin.tagOpt", "--no-tags"); tagErr != nil {
		return fmt.Errorf("repo.mirror.partial_tagopt: %s", SanitizeGitStderr(stderr))
	}
	return nil
}

// PrepareRunWorkspace mounts one or more logical repositories for a Run and emits a read-only (0444)
// `.alex-workspace.json` descriptor listing both locally mounted repositories and sibling remote repos.
func (m *RepoManager) PrepareRunWorkspace(ctx context.Context, req PrepareWorkspaceRequest) (PreparedWorkspace, error) {
	if len(req.Mounts) == 0 {
		return PreparedWorkspace{}, errors.New("repo.workspace: at least one repo mount is required")
	}
	tenantID := req.TenantID
	if tenantID == "" {
		tenantID = domain.DefaultTenantID
	}
	userID := req.UserID
	if userID == "" {
		userID = domain.DefaultOwnerUserID
	}
	if err := fsroot.ValidateSegment(tenantID); err != nil {
		return PreparedWorkspace{}, err
	}
	if err := fsroot.ValidateSegment(userID); err != nil {
		return PreparedWorkspace{}, err
	}
	if err := domain.ValidateSpaceSlug(req.SpaceSlug); err != nil {
		return PreparedWorkspace{}, err
	}
	projectSeg := "_space"
	if strings.TrimSpace(req.ProjectSlug) != "" {
		if err := domain.ValidateEntitySlug(req.ProjectSlug, "project_slug"); err != nil {
			return PreparedWorkspace{}, err
		}
		projectSeg = req.ProjectSlug
	}
	if err := fsroot.ValidateSegment(req.ScopeID); err != nil {
		return PreparedWorkspace{}, err
	}

	// Validate plain directory mounts upfront and acquire fair per-path RW locks in sorted order
	// (decision M2.9D-1A: concurrent read-only mounts allowed; read-write access serialized FIFO).
	resolvedDirByIndex := make(map[int]string)
	dirPathsToLock := make([]string, 0)
	for i, mount := range req.Mounts {
		if strings.TrimSpace(mount.VCSType) != string(domain.RepoVCSDirectory) {
			continue
		}
		if mount.MountMode != domain.RepoMountAttached {
			return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s): plain directory must use attached mount_mode", mount.Slug)
		}
		lp := filepath.Clean(strings.TrimSpace(mount.LocalPath))
		if lp == "" || !filepath.IsAbs(lp) || driver.IsSensitiveHostPath(lp, m.alexHome) {
			return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s): invalid directory path", mount.Slug)
		}
		resolved, rErr := filepath.EvalSymlinks(lp)
		if rErr != nil {
			return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s): directory unavailable: %w", mount.Slug, rErr)
		}
		resolved = filepath.Clean(resolved)
		if driver.IsSensitiveHostPath(resolved, m.alexHome) {
			return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s): directory resolves inside protected path", mount.Slug)
		}
		st, sErr := os.Stat(resolved)
		if sErr != nil || !st.IsDir() {
			return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s): path is not a directory", mount.Slug)
		}
		resolvedDirByIndex[i] = resolved
		dirPathsToLock = append(dirPathsToLock, resolved)
	}
	releaseLocks, lockErr := m.locks().AcquireMany(ctx, dirPathsToLock, !req.ReadOnly)
	if lockErr != nil {
		return PreparedWorkspace{}, fmt.Errorf("repo.workspace.lock: %w", lockErr)
	}
	succeeded := false
	defer func() {
		if !succeeded {
			releaseLocks()
		}
	}()

	// Single plain directory without remote sibling hints executes directly in place under pathRWLock.
	if len(req.Mounts) == 1 && len(resolvedDirByIndex) == 1 && len(req.RemoteRepos) == 0 {
		var regWrites []string
		if !req.ReadOnly {
			regWrites = []string{resolvedDirByIndex[0]}
		}
		succeeded = true
		return PreparedWorkspace{
			Workdir:                 resolvedDirByIndex[0],
			RegisteredDirWritePaths: regWrites,
			Release:                 releaseLocks,
		}, nil
	}

	if err := os.MkdirAll(m.workspacesDir, 0o750); err != nil {
		return PreparedWorkspace{}, fmt.Errorf("repo.workspace.mkdir_root: %w", err)
	}
	if free, err := DiskFreeBytes(m.workspacesDir); err == nil && free < m.minDiskFreeBytes {
		return PreparedWorkspace{}, fmt.Errorf("repo.workspace: insufficient disk space (%d bytes free < %d required)", free, m.minDiskFreeBytes)
	}

	runBase := filepath.Join(m.workspacesDir, tenantID, userID, req.SpaceSlug, projectSeg, "runs", req.ScopeID)
	if err := os.MkdirAll(runBase, 0o750); err != nil {
		return PreparedWorkspace{}, fmt.Errorf("repo.workspace.mkdir_base: %w", err)
	}

	shortScope := reSafeBranchID.ReplaceAllString(req.ScopeID, "-")
	if len(shortScope) > 12 {
		shortScope = shortScope[:12]
	}
	shortScope = strings.Trim(shortScope, "-")
	if shortScope == "" {
		shortScope = "run"
	}

	manifestRepos := make([]workspaceManifestRepo, 0, len(req.Mounts))
	extraWrites := make([]string, 0, len(req.Mounts))
	var registeredDirWrites []string
	var ephemeral []EphemeralWorktree
	seenAlias := make(map[string]struct{}, len(req.Mounts))

	for idx, mount := range req.Mounts {
		alias := strings.TrimSpace(mount.Alias)
		if alias == "" {
			alias = strings.TrimSpace(mount.Slug)
		}
		if err := domain.ValidateEntitySlug(alias, "alias"); err != nil {
			m.CleanupEphemeral(context.Background(), ephemeral)
			return PreparedWorkspace{}, err
		}
		if _, dup := seenAlias[alias]; dup {
			m.CleanupEphemeral(context.Background(), ephemeral)
			return PreparedWorkspace{}, fmt.Errorf("repo.workspace: duplicate mount alias %q", alias)
		}
		seenAlias[alias] = struct{}{}

		if resolvedDir, isPlainDir := resolvedDirByIndex[idx]; isPlainDir {
			mountPath := filepath.Join(runBase, alias)
			if len(req.Mounts) == 1 {
				if !req.ReadOnly {
					extraWrites = append(extraWrites, resolvedDir)
					registeredDirWrites = append(registeredDirWrites, resolvedDir)
				}
				manifestRepos = append(manifestRepos, workspaceManifestRepo{
					RepositoryID: mount.RepositoryID,
					Slug:         mount.Slug,
					Alias:        alias,
					VCSType:      string(domain.RepoVCSDirectory),
					MountMode:    domain.RepoMountAttached,
					Path:         resolvedDir,
					ReadOnly:     req.ReadOnly,
				})
				continue
			}
			if fi, lErr := os.Lstat(mountPath); lErr == nil {
				if fi.Mode()&os.ModeSymlink != 0 {
					_ = os.Remove(mountPath) //nolint:errcheck // replace stale directory mount symlink only
				}
			}
			if symErr := os.Symlink(resolvedDir, mountPath); symErr != nil {
				m.CleanupEphemeral(context.Background(), ephemeral)
				return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s).symlink: %w", alias, symErr)
			}
			if req.Ephemeral {
				ephemeral = append(ephemeral, EphemeralWorktree{Path: mountPath})
			}
			if !req.ReadOnly {
				extraWrites = append(extraWrites, resolvedDir)
				registeredDirWrites = append(registeredDirWrites, resolvedDir)
			}
			manifestRepos = append(manifestRepos, workspaceManifestRepo{
				RepositoryID: mount.RepositoryID,
				Slug:         mount.Slug,
				Alias:        alias,
				VCSType:      string(domain.RepoVCSDirectory),
				MountMode:    domain.RepoMountAttached,
				Path:         mountPath,
				ReadOnly:     req.ReadOnly,
			})
			continue
		}

		var sourceGitDir string
		switch mount.MountMode {
		case domain.RepoMountManaged:
			var err error
			sourceGitDir, err = m.EnsureBareMirror(ctx, tenantID, req.SpaceSlug, mount.Slug, mount.RemoteURL)
			if err != nil {
				m.CleanupEphemeral(context.Background(), ephemeral)
				return PreparedWorkspace{}, err
			}
		case domain.RepoMountAttached:
			lp := filepath.Clean(strings.TrimSpace(mount.LocalPath))
			if lp == "" || !filepath.IsAbs(lp) || driver.IsSensitiveHostPath(lp, m.alexHome) {
				m.CleanupEphemeral(context.Background(), ephemeral)
				return PreparedWorkspace{}, fmt.Errorf("repo.workspace: invalid attached path for %q", alias)
			}
			sourceGitDir = lp
		default:
			m.CleanupEphemeral(context.Background(), ephemeral)
			return PreparedWorkspace{}, fmt.Errorf("repo.workspace: unsupported mount_mode %q", mount.MountMode)
		}

		if err := ctx.Err(); err != nil {
			m.CleanupEphemeral(context.Background(), ephemeral)
			return PreparedWorkspace{}, err
		}
		mountPath := filepath.Join(runBase, alias)
		branch := ""
		// Serialize concurrent mounts targeting the same worktree path across detect -> cleanup -> add -> bind.
		unlockMount, lockErr := acquireWorktreePathLock(ctx, m.workspacesDir, mountPath)
		if lockErr != nil {
			m.CleanupEphemeral(context.Background(), ephemeral)
			return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s).lock: %w", alias, lockErr)
		}
		needAdd := false
		_, statErr := os.Lstat(mountPath)
		switch {
		case errors.Is(statErr, os.ErrNotExist):
			needAdd = true
			if adminDir, found := findTrustedWorktreeAdminDir(ctx, sourceGitDir, mountPath); found {
				if isAdminDirInitializing(adminDir) {
					cleanupIncompleteWorktree(m.workspacesDir, sourceGitDir, mountPath)
				} else {
					_, _, _ = runGitNonInteractive(ctx, "", "-C", sourceGitDir, "worktree", "prune") //nolint:errcheck // best-effort prune of missing worktree dir
				}
			}
		case statErr != nil:
			unlockMount()
			m.CleanupEphemeral(context.Background(), ephemeral)
			return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s).stat: %w", alias, statErr)
		default:
			adminDir, found := findTrustedWorktreeAdminDir(ctx, sourceGitDir, mountPath)
			switch {
			case found && isAdminDirInitializing(adminDir):
				cleanupIncompleteWorktree(m.workspacesDir, sourceGitDir, mountPath)
				needAdd = true
			case found:
				needAdd = false
			case isEmptyDir(mountPath):
				if rmErr := os.Remove(mountPath); rmErr != nil {
					unlockMount()
					m.CleanupEphemeral(context.Background(), ephemeral)
					return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s).remove_empty: %w", alias, rmErr)
				}
				needAdd = true
			default:
				unlockMount()
				m.CleanupEphemeral(context.Background(), ephemeral)
				return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s): existing non-empty path %q has no trusted git admin dir; preserved to avoid data loss", alias, mountPath)
			}
		}
		if needAdd {
			if err := ctx.Err(); err != nil {
				unlockMount()
				m.CleanupEphemeral(context.Background(), ephemeral)
				return PreparedWorkspace{}, err
			}
			// If BaseRef is a remote tag omitted by `--no-tags`, fetch that single tag on demand.
			if mount.MountMode == domain.RepoMountManaged && strings.TrimSpace(mount.BaseRef) != "" {
				tagRef := strings.TrimSpace(mount.BaseRef)
				if validateGitRef(tagRef) == nil && !gitRefExists(ctx, sourceGitDir, tagRef+"^{commit}") {
					if _, _, tagErr := runGitNonInteractive(ctx, "", "--git-dir="+sourceGitDir, "fetch", "--no-tags", "origin", "refs/tags/"+tagRef+":refs/tags/"+tagRef); tagErr != nil {
						obs.Logger(ctx).Debug("on-demand tag fetch skipped", "repo", alias, "ref", tagRef, "err", tagErr)
					}
				}
			}
			startRef, refErr := resolveStartRef(ctx, sourceGitDir, mount.BaseRef, mount.DefaultBranch)
			if refErr != nil {
				unlockMount()
				m.CleanupEphemeral(context.Background(), ephemeral)
				return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s): %w", alias, refErr)
			}
			// Run `git worktree add` without mid-checkout cancellation so a CancelRun can never leave a
			// half-checked-out worktree; check ctx right after and roll back cleanly if canceled.
			addCtx, addCancel := context.WithTimeout(context.WithoutCancel(ctx), worktreeAddAtomicTimeout)
			var stderr string
			var addErr error
			if req.ReadOnly {
				_, stderr, addErr = runGitNonInteractive(addCtx, "", "-C", sourceGitDir, "worktree", "add", "--detach", "--", mountPath, startRef)
			} else {
				branch = "alex/" + shortScope + "/" + alias
				if gitRefExists(addCtx, sourceGitDir, "refs/heads/"+branch) {
					_, stderr, addErr = runGitNonInteractive(addCtx, "", "-C", sourceGitDir, "worktree", "add", "--", mountPath, branch)
				} else {
					_, stderr, addErr = runGitNonInteractive(addCtx, "", "-C", sourceGitDir, "worktree", "add", "-b", branch, "--", mountPath, startRef)
				}
			}
			addCancel()
			if addErr != nil {
				cleanupIncompleteWorktree(m.workspacesDir, sourceGitDir, mountPath)
				unlockMount()
				m.CleanupEphemeral(context.Background(), ephemeral)
				if req.ReadOnly {
					return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s).worktree_add_ro: %s", alias, SanitizeGitStderr(stderr))
				}
				return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s).worktree_add: %s", alias, SanitizeGitStderr(stderr))
			}
			if err := ctx.Err(); err != nil {
				cleanupIncompleteWorktree(m.workspacesDir, sourceGitDir, mountPath)
				unlockMount()
				m.CleanupEphemeral(context.Background(), ephemeral)
				return PreparedWorkspace{}, err
			}
			if req.ReadOnly && req.Ephemeral {
				ephemeral = append(ephemeral, EphemeralWorktree{GitDir: sourceGitDir, Path: mountPath})
			}
			if _, bErr := recordTrustedWorktreeBinding(ctx, m.workspacesDir, sourceGitDir, mountPath); bErr != nil {
				cleanupIncompleteWorktree(m.workspacesDir, sourceGitDir, mountPath)
				unlockMount()
				m.CleanupEphemeral(context.Background(), ephemeral)
				return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s).bind: %w", alias, bErr)
			}
		} else {
			binding, bErr := recordTrustedWorktreeBinding(ctx, m.workspacesDir, sourceGitDir, mountPath)
			if bErr != nil {
				unlockMount()
				m.CleanupEphemeral(context.Background(), ephemeral)
				return PreparedWorkspace{}, fmt.Errorf("repo.workspace(%s).bind_existing: %w", alias, bErr)
			}
			if !req.ReadOnly {
				branch = "alex/" + shortScope + "/" + alias
			} else {
				// Refresh retained detached read-only worktree to latest startRef only when clean
				// using pinned --git-dir / GIT_COMMON_DIR (never reading agent-writable .git / commondir).
				if statusOut, _, sErr := runPinnedGitStdout(ctx, binding, "status", "--porcelain", "--ignore-submodules=all"); sErr == nil && strings.TrimSpace(statusOut) == "" {
					if startRef, refErr := resolveStartRef(ctx, sourceGitDir, mount.BaseRef, mount.DefaultBranch); refErr == nil {
						_, _, _ = runPinnedGitStdout(ctx, binding, "checkout", "--detach", startRef) //nolint:errcheck // best-effort detached head refresh on clean read-only worktree
					}
				}
			}
		}
		unlockMount()

		extraWrites = append(extraWrites, mountPath)
		manifestRepos = append(manifestRepos, workspaceManifestRepo{
			RepositoryID: mount.RepositoryID,
			Slug:         mount.Slug,
			Alias:        alias,
			VCSType:      string(domain.RepoVCSGit),
			MountMode:    mount.MountMode,
			Path:         mountPath,
			Branch:       branch,
			ReadOnly:     req.ReadOnly,
		})
	}

	remoteHints := req.RemoteRepos
	if remoteHints == nil {
		remoteHints = []domain.RemoteRepoHint{}
	}
	manifestBytes, err := json.Marshal(workspaceManifest{
		SpaceSlug:    req.SpaceSlug,
		ProjectSlug:  req.ProjectSlug,
		ScopeID:      req.ScopeID,
		ReadOnly:     req.ReadOnly,
		MountedRepos: manifestRepos,
		RemoteRepos:  remoteHints,
		GeneratedAt:  time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		m.CleanupEphemeral(context.Background(), ephemeral)
		return PreparedWorkspace{}, fmt.Errorf("repo.workspace.marshal_manifest: %w", err)
	}
	manifestPath := filepath.Join(runBase, ".alex-workspace.json")
	if _, statErr := os.Lstat(manifestPath); statErr == nil {
		if chErr := os.Chmod(manifestPath, 0o640); chErr != nil {
			return PreparedWorkspace{}, fmt.Errorf("repo.workspace.chmod_manifest: %w", chErr)
		}
	}
	tmpManifest := fmt.Sprintf("%s.tmp-%d", manifestPath, time.Now().UTC().UnixNano())
	if err := os.WriteFile(tmpManifest, manifestBytes, 0o444); err != nil {
		return PreparedWorkspace{}, fmt.Errorf("repo.workspace.write_manifest: %w", err)
	}
	if err := os.Rename(tmpManifest, manifestPath); err != nil {
		_ = os.Remove(tmpManifest) //nolint:errcheck // best-effort temp cleanup
		return PreparedWorkspace{}, fmt.Errorf("repo.workspace.rename_manifest: %w", err)
	}
	if chErr := os.Chmod(manifestPath, 0o444); chErr != nil {
		return PreparedWorkspace{}, fmt.Errorf("repo.workspace.lock_manifest: %w", chErr)
	}
	if tErr := writeTrustedWorkspaceManifest(m.workspacesDir, runBase, manifestBytes); tErr != nil {
		m.CleanupEphemeral(context.Background(), ephemeral)
		return PreparedWorkspace{}, fmt.Errorf("repo.workspace.trusted_manifest: %w", tErr)
	}

	if len(manifestRepos) == 1 {
		wtPath := manifestRepos[0].Path
		if manifestRepos[0].VCSType == string(domain.RepoVCSDirectory) {
			wtPath = ""
		}
		succeeded = true
		return PreparedWorkspace{
			Workdir:                 manifestRepos[0].Path,
			WorktreePath:            wtPath,
			ExtraWritePaths:         extraWrites,
			RegisteredDirWritePaths: registeredDirWrites,
			ManifestPath:            manifestPath,
			Ephemeral:               ephemeral,
			Release:                 releaseLocks,
		}, nil
	}
	succeeded = true
	return PreparedWorkspace{
		Workdir:                 runBase,
		WorktreePath:            runBase,
		ExtraWritePaths:         extraWrites,
		RegisteredDirWritePaths: registeredDirWrites,
		ManifestPath:            manifestPath,
		Ephemeral:               ephemeral,
		Release:                 releaseLocks,
	}, nil
}

// CleanupEphemeral removes detached read-only worktrees once a Run exits and prunes metadata.
func (m *RepoManager) CleanupEphemeral(ctx context.Context, items []EphemeralWorktree) {
	for _, it := range items {
		if it.Path == "" || !pathWithinBase(it.Path, m.workspacesDir) {
			continue
		}
		if it.GitDir == "" {
			_ = os.Remove(it.Path) //nolint:errcheck // removes symlink inside run workspaces root only; never traverses host dir
			continue
		}
		_, _, _ = runGitNonInteractive(ctx, "", "-C", it.GitDir, "worktree", "remove", "--force", "--", it.Path) //nolint:errcheck // best-effort ephemeral cleanup
		_ = os.RemoveAll(it.Path)                                                                                //nolint:errcheck // best-effort ephemeral cleanup
		removeTrustedWorktreeBinding(m.workspacesDir, it.Path)
		_, _, _ = runGitNonInteractive(ctx, "", "-C", it.GitDir, "worktree", "prune") //nolint:errcheck // best-effort ephemeral cleanup
	}
}

// CleanupWorkspace deletes an Alex-managed bare mirror or run workspace strictly inside hubs/<hub_ref>/{repos,workspaces}/.
// When AttachedRepoPath is supplied it ONLY executes `git worktree prune` and never removes user files.
func (m *RepoManager) CleanupWorkspace(ctx context.Context, req CleanupWorkspaceRequest) CleanupWorkspaceResult {
	var res CleanupWorkspaceResult
	if rel := strings.TrimSpace(req.TargetRelPath); rel != "" {
		if strings.HasPrefix(rel, "/") || strings.Contains(rel, `\`) {
			return CleanupWorkspaceResult{Message: "target_rel_path must be relative"}
		}
		cleanSlash := path.Clean(rel)
		inRepos := strings.HasPrefix(cleanSlash, "repos/") && cleanSlash != "repos"
		inWorkspaces := strings.HasPrefix(cleanSlash, "workspaces/") && cleanSlash != "workspaces"
		if !inRepos && !inWorkspaces {
			return CleanupWorkspaceResult{Message: "target_rel_path must stay inside repos/ or workspaces/"}
		}
		full := filepath.Join(m.hubScopeDir, filepath.FromSlash(cleanSlash))
		allowedRoot := m.workspacesDir
		if inRepos {
			allowedRoot = m.reposDir
		}
		if !pathWithinBase(full, allowedRoot) || filepath.Clean(full) == filepath.Clean(allowedRoot) {
			return CleanupWorkspaceResult{Message: "target_rel_path escapes allowed cleanup root"}
		}
		if req.Kind == "repo_mirror" || inRepos {
			lf, lErr := fsroot.AcquireFlockContext(ctx, full+".lock")
			if lErr != nil {
				return CleanupWorkspaceResult{Message: SanitizeGitStderr(lErr.Error())}
			}
			defer func() {
				_ = fsroot.ReleaseFlock(lf)   //nolint:errcheck // best-effort lock cleanup
				_ = os.Remove(full + ".lock") //nolint:errcheck // best-effort lockfile cleanup
			}()
		}
		// Ensure read-only .alex-workspace.json files inside a run workspace can be removed cleanly.
		_ = filepath.WalkDir(full, func(p string, d os.DirEntry, wErr error) error { //nolint:errcheck // best-effort chmod before RemoveAll
			if wErr == nil && !d.IsDir() && d.Name() == ".alex-workspace.json" {
				_ = os.Chmod(p, 0o640) //nolint:errcheck // best-effort chmod before RemoveAll
			}
			return nil
		})
		if err := os.RemoveAll(full); err != nil {
			return CleanupWorkspaceResult{Message: SanitizeGitStderr(err.Error())}
		}
		if strings.HasSuffix(full, ".git") {
			_ = os.RemoveAll(full + ".partial") //nolint:errcheck // best-effort partial mirror cleanup
			if matches, gErr := filepath.Glob(full + ".tmp-*"); gErr == nil {
				for _, tmpDir := range matches {
					_ = os.RemoveAll(tmpDir) //nolint:errcheck // best-effort legacy tmp mirror cleanup
				}
			}
		}
		res.Removed = true
	}
	if attached := strings.TrimSpace(req.AttachedRepoPath); attached != "" {
		cleanAttached := filepath.Clean(attached)
		if !filepath.IsAbs(cleanAttached) || driver.IsSensitiveHostPath(cleanAttached, m.alexHome) {
			return CleanupWorkspaceResult{Message: "invalid attached_repo_path"}
		}
		if isDir(cleanAttached) {
			if _, stderr, err := runGitNonInteractive(ctx, "", "-C", cleanAttached, "worktree", "prune"); err != nil {
				return CleanupWorkspaceResult{Removed: res.Removed, Message: SanitizeGitStderr(stderr)}
			}
			res.Pruned = true
		}
	}
	res.OK = true
	return res
}

// ListCachedRepoKeys scans nodes/<id>/hubs/<hub_ref>/repos/<tenant_id>/<space_slug>/<repo_slug>.git
// and returns sorted `<space_slug>/<repo_slug>` entries with an initialized bare HEAD file.
func (m *RepoManager) ListCachedRepoKeys(tenantID string) []string {
	if tenantID == "" {
		tenantID = domain.DefaultTenantID
	}
	if err := fsroot.ValidateSegment(tenantID); err != nil || m.reposDir == "" {
		return nil
	}
	root := filepath.Join(m.reposDir, tenantID)
	spaceEntries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var keys []string
	for _, se := range spaceEntries {
		if !se.IsDir() {
			continue
		}
		repoEntries, rErr := os.ReadDir(filepath.Join(root, se.Name()))
		if rErr != nil {
			continue
		}
		for _, re := range repoEntries {
			if !re.IsDir() || !strings.HasSuffix(re.Name(), ".git") {
				continue
			}
			if _, statErr := os.Stat(filepath.Join(root, se.Name(), re.Name(), "HEAD")); statErr != nil {
				continue
			}
			repoSlug := strings.TrimSuffix(re.Name(), ".git")
			if repoSlug != "" {
				keys = append(keys, domain.RepoCacheKey(se.Name(), repoSlug))
			}
		}
	}
	slices.Sort(keys)
	return keys
}

func resolveStartRef(ctx context.Context, gitDir, baseRef, defaultBranch string) (string, error) {
	if trimmed := strings.TrimSpace(baseRef); trimmed != "" {
		if err := validateGitRef(trimmed); err != nil {
			return "", err
		}
		return trimmed, nil
	}
	candidates := make([]string, 0, 4)
	if db := strings.TrimSpace(defaultBranch); db != "" {
		candidates = append(candidates, "refs/remotes/origin/"+db, "refs/heads/"+db)
	}
	candidates = append(candidates, "refs/remotes/origin/HEAD", "HEAD")
	for _, c := range candidates {
		if gitRefExists(ctx, gitDir, c) {
			return c, nil
		}
	}
	return "", errors.New("repository has no resolvable initial commit ref")
}

func gitRefExists(ctx context.Context, gitDir, ref string) bool {
	_, _, err := runGitNonInteractive(ctx, "", "-C", gitDir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return err == nil
}

func detectLocalDefaultBranch(ctx context.Context, repoDir string) string {
	if out, _, err := runGitNonInteractive(ctx, "", "-C", repoDir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		b := strings.TrimPrefix(strings.TrimSpace(out), "origin/")
		if b != "" {
			return b
		}
	}
	if out, _, err := runGitNonInteractive(ctx, "", "-C", repoDir, "symbolic-ref", "--short", "HEAD"); err == nil {
		return strings.TrimSpace(out)
	}
	return ""
}

func parseSymrefHead(stdout string) string {
	for line := range strings.SplitSeq(stdout, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "ref:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[2] == "HEAD" {
			return strings.TrimPrefix(fields[1], "refs/heads/")
		}
	}
	return ""
}

func probeDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".alex-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	closeErr := f.Close()
	rmErr := os.Remove(name)
	return closeErr == nil && rmErr == nil
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func pathWithinBase(target, base string) bool {
	absBase, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	if realBase, rErr := filepath.EvalSymlinks(absBase); rErr == nil {
		absBase = realBase
	}
	if realTarget, rErr := filepath.EvalSymlinks(absTarget); rErr == nil {
		absTarget = realTarget
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
