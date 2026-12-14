package node

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/store/fsroot"
)

const (
	defaultProfileTimeout    = 30 * time.Second
	minProfileTimeout        = 5 * time.Second
	maxProfileTimeout        = 90 * time.Second
	maxProfileTreeFiles      = 4000
	maxProfileTopEntries     = 40
	maxProfileDocFiles       = 4
	maxProfileDocBytes       = 16 * 1024
	maxProfileDocRunes       = 1800
	maxProfileManifestFiles  = 32
	maxProfileManifestBytes  = 64 * 1024
	maxProfileProtoFiles     = 12
	maxProfileDeps           = 120
	maxProfileRecentCommits  = 8
	maxProfileDirWalkDepth   = 4
	maxProfileHeadingsPerDoc = 12
)

var (
	reProtoImport   = regexp.MustCompile(`^\s*import\s+(?:public\s+)?["']([^"']+)["']\s*;`)
	reProtoPackage  = regexp.MustCompile(`^\s*package\s+([a-zA-Z0-9_.]+)\s*;`)
	reThriftInclude = regexp.MustCompile(`^\s*include\s+["']([^"']+)["']`)
	reMakeTarget    = regexp.MustCompile(`^([a-zA-Z0-9][a-zA-Z0-9_.-]*)\s*:(?:[^=]|$)`)
	reDockerFrom    = regexp.MustCompile(`(?i)^\s*FROM\s+(?:--platform=\S+\s+)?([^\s]+)`)
	reComposeImage  = regexp.MustCompile(`^\s*image\s*:\s*["']?([^"'\s#]+)["']?`)
	rePyDepName     = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)`)
	rePomArtifact   = regexp.MustCompile(`<artifactId>\s*([^<\s]+)\s*</artifactId>`)
	rePomGroup      = regexp.MustCompile(`<groupId>\s*([^<\s]+)\s*</groupId>`)
)

// ProfileRepositoryRequest mirrors nodepb.ProfileRepositoryCommand.
type ProfileRepositoryRequest struct {
	MountMode        domain.RepoMountMode
	VCSType          string
	RemoteURL        string
	LocalPath        string
	DefaultBranch    string
	TenantID         string
	SpaceSlug        string
	RepoSlug         string
	FetchRemote      bool
	KnownRevision    string
	DeepBaseRevision string
	Timeout          time.Duration
}

// ProfileRepository runs a strictly read-only, non-interactive source snapshot (optional git fetch --prune
// plus zero-checkout Git tree/manifest/doc sampling, or bounded directory walk for plain directories).
func (m *RepoManager) ProfileRepository(ctx context.Context, req ProfileRepositoryRequest) domain.SourceProfileSnapshot {
	timeout := clampProfileTimeout(req.Timeout)
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := domain.ValidateRepoMountMode(req.MountMode); err != nil {
		return profileErrSnapshot(req.VCSType, "invalid_mount_mode", err.Error())
	}
	vcsType := strings.TrimSpace(req.VCSType)
	if vcsType == "" {
		vcsType = string(domain.RepoVCSGit)
	}
	if err := domain.ValidateRepoVCSType(vcsType); err != nil {
		return profileErrSnapshot(vcsType, "invalid_vcs_type", err.Error())
	}
	if vcsType == string(domain.RepoVCSDirectory) {
		return m.profilePlainDirectory(pctx, req)
	}
	if req.MountMode == domain.RepoMountManaged {
		return m.profileManagedGitRepo(pctx, req)
	}
	return m.profileAttachedGitRepo(pctx, req)
}

func clampProfileTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return defaultProfileTimeout
	}
	if d < minProfileTimeout {
		return minProfileTimeout
	}
	if d > maxProfileTimeout {
		return maxProfileTimeout
	}
	return d
}

func profileErrSnapshot(vcsType, code, msg string) domain.SourceProfileSnapshot {
	return domain.SourceProfileSnapshot{
		OK:        false,
		VCSType:   vcsType,
		ErrorCode: code,
		Message:   strings.TrimSpace(msg),
	}
}

func (m *RepoManager) resolveSafeAttachedPath(rawPath string) (string, string, string) {
	cleanPath := strings.TrimSpace(rawPath)
	if cleanPath == "" {
		return "", "missing_local_path", "local_path is required"
	}
	if cleanPath == "~" || strings.HasPrefix(cleanPath, "~/") {
		if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
			cleanPath = filepath.Join(home, strings.TrimPrefix(cleanPath, "~"))
		}
	}
	cleanPath = filepath.Clean(cleanPath)
	if driver.IsSensitiveHostPath(cleanPath, m.alexHome) {
		return "", "sensitive_path_denied", "attached local_path references a protected host or Alex directory"
	}
	resolvedPath, rErr := filepath.EvalSymlinks(cleanPath)
	if rErr != nil {
		if errors.Is(rErr, os.ErrPermission) {
			return "", "permission_denied", "permission denied accessing local_path"
		}
		return "", "path_not_found", "local_path does not exist or is not accessible"
	}
	resolvedPath = filepath.Clean(resolvedPath)
	if driver.IsSensitiveHostPath(resolvedPath, m.alexHome) {
		return "", "sensitive_path_denied", "attached local_path resolves inside a protected host or Alex directory"
	}
	info, err := os.Stat(resolvedPath)
	if err != nil || !info.IsDir() {
		return "", "path_not_found", "local_path does not exist or is not a directory"
	}
	return resolvedPath, "", ""
}

func (m *RepoManager) profileManagedGitRepo(ctx context.Context, req ProfileRepositoryRequest) domain.SourceProfileSnapshot {
	tenantID := strings.TrimSpace(req.TenantID)
	if tenantID == "" {
		tenantID = domain.DefaultTenantID
	}
	if err := fsroot.ValidateSegment(tenantID); err != nil {
		return profileErrSnapshot(string(domain.RepoVCSGit), "invalid_tenant", err.Error())
	}
	if err := domain.ValidateSpaceSlug(req.SpaceSlug); err != nil {
		return profileErrSnapshot(string(domain.RepoVCSGit), "invalid_space", err.Error())
	}
	if err := domain.ValidateEntitySlug(req.RepoSlug, "repo_slug"); err != nil {
		return profileErrSnapshot(string(domain.RepoVCSGit), "invalid_repo_slug", err.Error())
	}

	mirrorPath := filepath.Join(m.reposDir, tenantID, req.SpaceSlug, req.RepoSlug+".git")
	fetched := false
	fetchErrMsg := ""

	_, statErr := os.Stat(filepath.Join(mirrorPath, "HEAD"))
	mirrorExists := statErr == nil
	if req.FetchRemote || !mirrorExists {
		if strings.TrimSpace(req.RemoteURL) == "" {
			return profileErrSnapshot(string(domain.RepoVCSGit), "missing_remote_url", "managed repository requires remote_url")
		}
		ensured, err := m.EnsureBareMirror(ctx, tenantID, req.SpaceSlug, req.RepoSlug, req.RemoteURL)
		if err != nil {
			if !mirrorExists {
				return profileErrSnapshot(string(domain.RepoVCSGit), "mirror_fetch_failed", err.Error())
			}
			fetchErrMsg = SanitizeGitStderr(err.Error())
		} else {
			mirrorPath = ensured
			fetched = true
		}
	}

	lockFile, err := fsroot.AcquireFlockContext(ctx, mirrorPath+".lock")
	if err != nil {
		return profileErrSnapshot(string(domain.RepoVCSGit), "mirror_lock_failed", err.Error())
	}
	defer func() { _ = fsroot.ReleaseFlock(lockFile) }() //nolint:errcheck // best-effort flock release on return

	snap := sampleGitBareOrDir(ctx, mirrorPath, true, req.DefaultBranch, req.KnownRevision, req.DeepBaseRevision)
	snap.Fetched = fetched
	snap.FetchError = fetchErrMsg
	return snap
}

func (m *RepoManager) profileAttachedGitRepo(ctx context.Context, req ProfileRepositoryRequest) domain.SourceProfileSnapshot {
	resolvedPath, errCode, errMsg := m.resolveSafeAttachedPath(req.LocalPath)
	if errCode != "" {
		return profileErrSnapshot(string(domain.RepoVCSGit), errCode, errMsg)
	}
	if _, stderr, err := runGitNonInteractive(ctx, "", "-C", resolvedPath, "rev-parse", "--git-dir"); err != nil {
		return profileErrSnapshot(string(domain.RepoVCSGit), "not_a_git_repo", SanitizeGitStderr(stderr))
	}

	fetched := false
	fetchErrMsg := ""
	if req.FetchRemote {
		if originOut, _, oErr := runGitNonInteractive(ctx, "", "-C", resolvedPath, "remote", "get-url", "origin"); oErr == nil && strings.TrimSpace(originOut) != "" {
			// Strictly read-only refs update; NEVER pull, checkout, merge, or touch the user's working tree.
			if _, stderr, fErr := runGitNonInteractive(ctx, "", "-C", resolvedPath, "fetch", "--prune", "origin"); fErr != nil {
				fetchErrMsg = SanitizeGitStderr(stderr)
				if fetchErrMsg == "" {
					fetchErrMsg = SanitizeGitStderr(fErr.Error())
				}
			} else {
				fetched = true
			}
		}
	}

	snap := sampleGitBareOrDir(ctx, resolvedPath, false, req.DefaultBranch, req.KnownRevision, req.DeepBaseRevision)
	if fetched && snap.OK {
		// A successful fetch can still lack the configured remote branch.
		// A local-only commit must never masquerade as a new push.
		remote, _, err := runGitNonInteractive(ctx, "", "-C", resolvedPath, "rev-parse", "--verify", "refs/remotes/origin/"+snap.DefaultBranch+"^{commit}")
		if err != nil || !strings.EqualFold(strings.TrimSpace(remote), snap.RevisionKey) {
			fetched = false
			fetchErrMsg = "remote branch not verified"
		}
	}
	snap.Fetched = fetched
	snap.FetchError = fetchErrMsg
	return snap
}

func sampleGitBareOrDir(ctx context.Context, target string, isBare bool, defaultBranch, knownRevision, deepBaseRevision string) domain.SourceProfileSnapshot {
	gitArgsPrefix := []string{"-C", target}
	if isBare {
		gitArgsPrefix = []string{"--git-dir=" + target}
	}
	runGit := func(args ...string) (string, string, error) {
		full := make([]string, 0, len(gitArgsPrefix)+len(args))
		full = append(full, gitArgsPrefix...)
		full = append(full, args...)
		return runGitNonInteractive(ctx, "", full...)
	}

	ref, resolvedBranch := resolveProfileGitRef(runGit, defaultBranch, isBare)
	if ref == "" {
		return profileErrSnapshot(string(domain.RepoVCSGit), "empty_repo", "repository has no readable commits or refs")
	}

	shaOut, stderr, err := runGit("rev-parse", ref)
	if err != nil {
		return profileErrSnapshot(string(domain.RepoVCSGit), "rev_parse_failed", SanitizeGitStderr(stderr))
	}
	headSHA := strings.TrimSpace(shaOut)
	if knownRevision != "" && strings.EqualFold(knownRevision, headSHA) {
		snap := domain.SourceProfileSnapshot{
			OK:            true,
			VCSType:       string(domain.RepoVCSGit),
			RevisionKey:   headSHA,
			DefaultBranch: resolvedBranch,
			Unchanged:     true,
		}
		populateGitDrift(runGit, deepBaseRevision, headSHA, &snap)
		return snap
	}

	treeOut, stderr, err := runGit("ls-tree", "-r", "--name-only", headSHA)
	if err != nil {
		return profileErrSnapshot(string(domain.RepoVCSGit), "ls_tree_failed", SanitizeGitStderr(stderr))
	}

	allFiles := parseLineList(treeOut, maxProfileTreeFiles)
	batchRead := func(reqs []profileFileReadReq) map[string][]byte {
		return batchReadGitBlobs(ctx, gitArgsPrefix, headSHA, reqs)
	}

	snap := buildProfileSnapshotFromFiles(string(domain.RepoVCSGit), headSHA, resolvedBranch, allFiles, batchRead)
	snap.RecentCommits = readGitRecentCommits(runGit, headSHA)
	populateGitDrift(runGit, deepBaseRevision, headSHA, &snap)
	return snap
}

type profileFileReadReq struct {
	relPath  string
	maxBytes int
}

// batchReadGitBlobs reads all requested repository blobs at headSHA in a single `git cat-file --batch`
// subprocess, bounding memory per blob and discarding excess bytes without buffering large files.
func batchReadGitBlobs(ctx context.Context, gitArgsPrefix []string, headSHA string, reqs []profileFileReadReq) map[string][]byte {
	out := make(map[string][]byte, len(reqs))
	if len(reqs) == 0 {
		return out
	}
	// Deduplicate requests, retaining the largest maxBytes per relative path.
	dedup := make([]profileFileReadReq, 0, len(reqs))
	seenIdx := make(map[string]int, len(reqs))
	for _, r := range reqs {
		if r.relPath == "" || r.maxBytes <= 0 || strings.ContainsAny(r.relPath, "\r\n\x00") {
			continue
		}
		if idx, ok := seenIdx[r.relPath]; ok {
			if r.maxBytes > dedup[idx].maxBytes {
				dedup[idx].maxBytes = r.maxBytes
			}
			continue
		}
		seenIdx[r.relPath] = len(dedup)
		dedup = append(dedup, r)
	}
	if len(dedup) == 0 {
		return out
	}

	var stdinBuf bytes.Buffer
	for _, r := range dedup {
		stdinBuf.WriteString(headSHA)
		stdinBuf.WriteByte(':')
		stdinBuf.WriteString(r.relPath)
		stdinBuf.WriteByte('\n')
	}

	args := make([]string, 0, len(gitArgsPrefix)+10)
	args = append(args,
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.autocrlf=false",
	)
	args = append(args, gitArgsPrefix...)
	args = append(args, "cat-file", "--batch")

	// #nosec G204 -- fixed git binary with hardened config flags and validated commit/path specs on stdin.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=10",
	)
	cmd.Stdin = bytes.NewReader(stdinBuf.Bytes())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return out
	}
	if err := cmd.Start(); err != nil {
		return out
	}

	br := bufio.NewReaderSize(stdoutPipe, 32*1024)
	for _, r := range dedup {
		headerLine, rErr := br.ReadString('\n')
		if rErr != nil {
			break
		}
		header := strings.TrimSuffix(strings.TrimSuffix(headerLine, "\n"), "\r")
		if strings.HasSuffix(header, " missing") || strings.HasSuffix(header, " ambiguous") {
			continue
		}
		fields := strings.Fields(header)
		if len(fields) == 2 && fields[1] == "submodule" {
			// Gitlink/submodule entries emit `<oid> submodule\n` with no object body.
			continue
		}
		if len(fields) < 3 {
			break
		}
		objType := fields[len(fields)-2]
		objSize, sErr := strconv.ParseInt(fields[len(fields)-1], 10, 64)
		if sErr != nil || objSize < 0 {
			break
		}
		if objType != "blob" {
			if _, dErr := io.CopyN(io.Discard, br, objSize+1); dErr != nil {
				break
			}
			continue
		}
		toRead := min(objSize, int64(r.maxBytes))
		buf := make([]byte, toRead)
		if toRead > 0 {
			if _, readErr := io.ReadFull(br, buf); readErr != nil {
				break
			}
		}
		if rem := objSize - toRead; rem > 0 {
			if _, dErr := io.CopyN(io.Discard, br, rem); dErr != nil {
				break
			}
		}
		// Consume the mandatory trailing LF after each object body.
		if _, lfErr := br.ReadByte(); lfErr != nil {
			break
		}
		if len(buf) > 0 {
			out[r.relPath] = buf
		}
	}
	_, _ = io.Copy(io.Discard, br) //nolint:errcheck // drain stdout before Wait to prevent SIGPIPE/block
	_ = cmd.Wait()                 //nolint:errcheck // partial read results already collected safely
	return out
}

const structuralDriftFileThreshold = 30

func populateGitDrift(runGit func(args ...string) (string, string, error), deepBase, headSHA string, snap *domain.SourceProfileSnapshot) {
	base := strings.TrimSpace(deepBase)
	if base == "" || strings.EqualFold(base, headSHA) {
		return
	}
	if _, _, err := runGit("cat-file", "-e", base+"^{commit}"); err != nil {
		snap.StructuralDrift = true
		return
	}
	if _, _, err := runGit("merge-base", "--is-ancestor", base, headSHA); err != nil {
		return
	}
	if cntOut, _, err := runGit("rev-list", "--count", base+".."+headSHA); err == nil {
		var n int
		if _, sErr := fmt.Sscanf(strings.TrimSpace(cntOut), "%d", &n); sErr == nil {
			snap.DiffCommitsCount = n
		}
	}
	if namesOut, _, err := runGit("diff", "--name-only", base+".."+headSHA); err == nil {
		changed := parseLineList(namesOut, 2000)
		snap.DiffFilesChanged = len(changed)
		if len(changed) >= structuralDriftFileThreshold {
			snap.StructuralDrift = true
		}
		for _, f := range changed {
			low := strings.ToLower(f)
			if isManifestFile(f) || strings.HasSuffix(low, ".proto") || strings.HasSuffix(low, ".thrift") || strings.HasPrefix(low, ".github/workflows/") || strings.EqualFold(path.Base(f), "makefile") {
				snap.StructuralDrift = true
				break
			}
		}
	}
	if statOut, _, err := runGit("diff", "--stat=100", base+".."+headSHA); err == nil {
		snap.DiffStatSummary = truncateProfileRunes(strings.TrimSpace(statOut), 2400)
	}
}

func resolveProfileGitRef(runGit func(args ...string) (string, string, error), defaultBranch string, isBare bool) (string, string) {
	branch := strings.TrimSpace(defaultBranch)
	if branch == "" {
		if sym, _, err := runGit("symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
			branch = strings.TrimPrefix(strings.TrimSpace(sym), "origin/")
		}
	}
	if branch == "" {
		if sym, _, err := runGit("symbolic-ref", "--short", "HEAD"); err == nil {
			branch = strings.TrimSpace(sym)
		}
	}

	candidates := make([]struct{ ref, br string }, 0, 6)
	if branch != "" {
		candidates = append(candidates,
			struct{ ref, br string }{"refs/remotes/origin/" + branch, branch},
			struct{ ref, br string }{"refs/heads/" + branch, branch},
		)
	}
	if !isBare {
		candidates = append(candidates, struct{ ref, br string }{"HEAD", branch})
	}
	candidates = append(candidates,
		struct{ ref, br string }{"refs/remotes/origin/main", "main"},
		struct{ ref, br string }{"refs/remotes/origin/master", "master"},
		struct{ ref, br string }{"HEAD", branch},
	)

	for _, c := range candidates {
		if _, _, err := runGit("rev-parse", "--verify", "--quiet", c.ref+"^{commit}"); err == nil {
			resolved := c.br
			if resolved == "" {
				resolved = "main"
			}
			return c.ref, resolved
		}
	}
	return "", ""
}

func readGitRecentCommits(runGit func(args ...string) (string, string, error), ref string) []domain.ProfileCommitSummary {
	out, _, err := runGit("log", fmt.Sprintf("-n%d", maxProfileRecentCommits), "--format=%h\x1f%as\x1f%s", ref)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	commits := make([]domain.ProfileCommitSummary, 0, len(lines))
	for _, line := range lines {
		parts := strings.SplitN(line, "\x1f", 3)
		if len(parts) < 3 {
			continue
		}
		commits = append(commits, domain.ProfileCommitSummary{
			ShortSHA: strings.TrimSpace(parts[0]),
			Date:     strings.TrimSpace(parts[1]),
			Subject:  truncateProfileRunes(strings.TrimSpace(parts[2]), 140),
		})
	}
	return commits
}

func (m *RepoManager) profilePlainDirectory(ctx context.Context, req ProfileRepositoryRequest) domain.SourceProfileSnapshot {
	resolvedPath, errCode, errMsg := m.resolveSafeAttachedPath(req.LocalPath)
	if errCode != "" {
		return profileErrSnapshot(string(domain.RepoVCSDirectory), errCode, errMsg)
	}

	root, err := os.OpenRoot(resolvedPath)
	if err != nil {
		return profileErrSnapshot(string(domain.RepoVCSDirectory), "open_root_failed", err.Error())
	}
	defer func() { _ = root.Close() }() //nolint:errcheck // best-effort read-only root close

	type fileSig struct {
		rel   string
		size  int64
		mtime int64
	}
	sigs := make([]fileSig, 0, 128)
	allFiles := make([]string, 0, 128)

	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			return nil
		}
		if rel == "." {
			return nil
		}
		cleanRel := filepath.ToSlash(rel)
		depth := strings.Count(cleanRel, "/") + 1
		if d.IsDir() {
			if shouldSkipProfileDir(d.Name()) || depth > maxProfileDirWalkDepth {
				return fs.SkipDir
			}
			return nil
		}
		if len(allFiles) >= maxProfileTreeFiles {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		allFiles = append(allFiles, cleanRel)
		if info, iErr := d.Info(); iErr == nil {
			sigs = append(sigs, fileSig{rel: cleanRel, size: info.Size(), mtime: info.ModTime().Unix()})
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		return profileErrSnapshot(string(domain.RepoVCSDirectory), "dir_walk_failed", err.Error())
	}

	sort.Slice(sigs, func(i, j int) bool { return sigs[i].rel < sigs[j].rel })
	hasher := sha256.New()
	for _, s := range sigs {
		if _, wErr := fmt.Fprintf(hasher, "%s|%d|%d\n", s.rel, s.size, s.mtime); wErr != nil {
			return profileErrSnapshot(string(domain.RepoVCSDirectory), "hash_failed", wErr.Error())
		}
	}
	revKey := "dir-" + hex.EncodeToString(hasher.Sum(nil))[:16]
	if req.KnownRevision != "" && strings.EqualFold(req.KnownRevision, revKey) {
		return domain.SourceProfileSnapshot{
			OK:          true,
			VCSType:     string(domain.RepoVCSDirectory),
			RevisionKey: revKey,
			Unchanged:   true,
		}
	}

	batchRead := func(reqs []profileFileReadReq) map[string][]byte {
		out := make(map[string][]byte, len(reqs))
		for _, r := range reqs {
			if _, exists := out[r.relPath]; exists || r.relPath == "" || r.maxBytes <= 0 {
				continue
			}
			f, oErr := root.Open(filepath.FromSlash(r.relPath))
			if oErr != nil {
				continue
			}
			data, rErr := io.ReadAll(io.LimitReader(f, int64(r.maxBytes)))
			_ = f.Close() //nolint:errcheck // best-effort read-only close
			if rErr == nil && len(data) > 0 {
				out[r.relPath] = data
			}
		}
		return out
	}

	return buildProfileSnapshotFromFiles(string(domain.RepoVCSDirectory), revKey, "", allFiles, batchRead)
}

func shouldSkipProfileDir(name string) bool {
	switch strings.ToLower(name) {
	case ".git", "node_modules", "vendor", ".venv", "venv", "dist", "build", "target", "__pycache__", ".next", ".turbo", ".cache", ".idea":
		return true
	default:
		return strings.HasPrefix(name, ".") && name != ".github"
	}
}

func parseLineList(raw string, limit int) []string {
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, min(len(lines), limit))
	for _, line := range lines {
		clean := strings.TrimSpace(line)
		if clean == "" {
			continue
		}
		out = append(out, filepath.ToSlash(clean))
		if len(out) >= limit {
			break
		}
	}
	return out
}

func buildProfileSnapshotFromFiles(
	vcsType, revisionKey, defaultBranch string,
	allFiles []string,
	batchRead func(reqs []profileFileReadReq) map[string][]byte,
) domain.SourceProfileSnapshot {
	topSet := make(map[string]struct{})
	dir2Counts := make(map[string]int)
	languages := make(map[string]int)
	manifests := make([]string, 0, 8)
	docCandidates := make([]string, 0, 8)
	protoFiles := make([]string, 0, maxProfileProtoFiles)
	thriftFiles := make([]string, 0, maxProfileProtoFiles)
	hasMakefile := false
	hasUnittestSh := false
	hasManagePy := false

	for _, rel := range allFiles {
		first, rest, hasSlash := strings.Cut(rel, "/")
		if hasSlash {
			topSet[first+"/"] = struct{}{}
			if second, _, hasSecond := strings.Cut(rest, "/"); hasSecond {
				dir2Counts[first+"/"+second+"/"]++
			} else {
				dir2Counts[first+"/"]++
			}
		} else {
			topSet[first] = struct{}{}
			switch strings.ToLower(first) {
			case "makefile":
				hasMakefile = true
			case "unittest.sh":
				hasUnittestSh = true
			case "manage.py":
				hasManagePy = true
			}
		}
		if lang := detectFileLanguage(rel); lang != "" {
			languages[lang]++
		}
		if isManifestFile(rel) {
			manifests = append(manifests, rel)
		}
		if isKeyDocFile(rel, rest) {
			docCandidates = append(docCandidates, rel)
		}
		low := strings.ToLower(rel)
		if strings.HasSuffix(low, ".proto") && len(protoFiles) < maxProfileProtoFiles {
			protoFiles = append(protoFiles, rel)
		}
		if strings.HasSuffix(low, ".thrift") && len(thriftFiles) < maxProfileProtoFiles {
			thriftFiles = append(thriftFiles, rel)
		}
	}

	topEntries := make([]string, 0, len(topSet))
	for k := range topSet {
		topEntries = append(topEntries, k)
	}
	slices.Sort(topEntries)
	if len(topEntries) > maxProfileTopEntries {
		topEntries = topEntries[:maxProfileTopEntries]
	}

	// Prioritize shallowest manifests first (root & top-level workspaces) and cap before any file reads
	// so monorepos with hundreds of nested package.json/Dockerfile files stay fast and bounded.
	sortManifestPaths(manifests)
	if len(manifests) > maxProfileManifestFiles {
		manifests = manifests[:maxProfileManifestFiles]
	}
	sortKeyDocs(docCandidates)
	if len(docCandidates) > maxProfileDocFiles {
		docCandidates = docCandidates[:maxProfileDocFiles]
	}

	// Preload all needed files in a single batched pass (one `git cat-file --batch` for Git repos).
	reqs := make([]profileFileReadReq, 0, 1+len(docCandidates)+len(manifests)+len(protoFiles)+len(thriftFiles))
	if hasMakefile {
		reqs = append(reqs, profileFileReadReq{relPath: "Makefile", maxBytes: 16 * 1024})
	}
	for _, docPath := range docCandidates {
		reqs = append(reqs, profileFileReadReq{relPath: docPath, maxBytes: maxProfileDocBytes})
	}
	for _, mf := range manifests {
		reqs = append(reqs, profileFileReadReq{relPath: mf, maxBytes: maxProfileManifestBytes})
	}
	for _, pf := range protoFiles {
		reqs = append(reqs, profileFileReadReq{relPath: pf, maxBytes: maxProfileManifestBytes})
	}
	for _, tf := range thriftFiles {
		reqs = append(reqs, profileFileReadReq{relPath: tf, maxBytes: maxProfileManifestBytes})
	}
	loaded := batchRead(reqs)
	readFile := func(relPath string, maxBytes int) ([]byte, error) {
		data, ok := loaded[relPath]
		if !ok || len(data) == 0 {
			return nil, os.ErrNotExist
		}
		if len(data) > maxBytes {
			return data[:maxBytes], nil
		}
		return data, nil
	}

	dirTreeSummary := buildDirTreeSummary(dir2Counts, 45)
	buildCommands := collectBuildCommands(hasMakefile, hasUnittestSh, hasManagePy, manifests, readFile)

	excerpts := make([]domain.ProfileDocExcerpt, 0, len(docCandidates))
	for _, docPath := range docCandidates {
		data, err := readFile(docPath, maxProfileDocBytes)
		if err != nil || len(data) == 0 {
			continue
		}
		text := strings.TrimSpace(string(data))
		if text == "" {
			continue
		}
		excerpts = append(excerpts, domain.ProfileDocExcerpt{
			Path:     docPath,
			Headings: extractMarkdownHeadings(text, maxProfileHeadingsPerDoc),
			Excerpt:  truncateProfileRunes(text, maxProfileDocRunes),
		})
	}

	moduleSet := make(map[string]struct{})
	deps := make([]domain.ProfileManifestDep, 0, 32)
	depSeen := make(map[string]struct{})
	addDep := func(d domain.ProfileManifestDep) {
		if len(deps) >= maxProfileDeps || strings.TrimSpace(d.Target) == "" {
			return
		}
		key := d.Kind + "|" + strings.ToLower(strings.TrimSpace(d.Target))
		if _, dup := depSeen[key]; dup {
			return
		}
		depSeen[key] = struct{}{}
		deps = append(deps, d)
	}

	for _, mf := range manifests {
		data, err := readFile(mf, maxProfileManifestBytes)
		if err != nil || len(data) == 0 {
			continue
		}
		mods, parsed := parseManifestFile(mf, data)
		for _, mod := range mods {
			if clean := strings.TrimSpace(mod); clean != "" {
				moduleSet[clean] = struct{}{}
			}
		}
		for _, dep := range parsed {
			addDep(dep)
		}
	}
	for _, pf := range protoFiles {
		data, err := readFile(pf, maxProfileManifestBytes)
		if err != nil || len(data) == 0 {
			continue
		}
		mods, parsed := parseProtoFile(pf, data)
		for _, mod := range mods {
			if clean := strings.TrimSpace(mod); clean != "" {
				moduleSet[clean] = struct{}{}
			}
		}
		for _, dep := range parsed {
			addDep(dep)
		}
	}

	for _, tf := range thriftFiles {
		data, err := readFile(tf, maxProfileManifestBytes)
		if err != nil || len(data) == 0 {
			continue
		}
		for _, dep := range parseThriftFile(tf, data) {
			addDep(dep)
		}
	}

	moduleNames := make([]string, 0, len(moduleSet))
	for m := range moduleSet {
		moduleNames = append(moduleNames, m)
	}
	slices.Sort(moduleNames)

	return domain.SourceProfileSnapshot{
		OK:             true,
		VCSType:        vcsType,
		RevisionKey:    revisionKey,
		DefaultBranch:  defaultBranch,
		TotalFiles:     len(allFiles),
		TopEntries:     topEntries,
		DirTreeSummary: dirTreeSummary,
		BuildCommands:  buildCommands,
		Languages:      languages,
		Manifests:      manifests,
		ModuleNames:    moduleNames,
		RawDeps:        deps,
		DocExcerpts:    excerpts,
	}
}

func buildDirTreeSummary(counts map[string]int, limit int) []string {
	type item struct {
		dir   string
		count int
	}
	list := make([]item, 0, len(counts))
	for k, v := range counts {
		list = append(list, item{dir: k, count: v})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].count != list[j].count {
			return list[i].count > list[j].count
		}
		return list[i].dir < list[j].dir
	})
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]string, 0, len(list))
	for _, it := range list {
		out = append(out, fmt.Sprintf("%s (%d)", it.dir, it.count))
	}
	return out
}

func collectBuildCommands(hasMakefile, hasUnittestSh, hasManagePy bool, manifests []string, readFile func(string, int) ([]byte, error)) []string {
	var cmds []string
	add := func(c string) {
		if len(cmds) < 16 && !slices.Contains(cmds, c) {
			cmds = append(cmds, c)
		}
	}
	if hasMakefile {
		if data, err := readFile("Makefile", 16*1024); err == nil {
			scanner := bufio.NewScanner(strings.NewReader(string(data)))
			for scanner.Scan() {
				line := scanner.Text()
				if strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " ") || strings.HasPrefix(line, ".") || strings.HasPrefix(line, "#") {
					continue
				}
				if m := reMakeTarget.FindStringSubmatch(line); len(m) == 2 {
					add("make " + m[1])
				}
			}
		}
	}
	for _, mf := range manifests {
		if strings.EqualFold(path.Base(mf), "package.json") {
			if data, err := readFile(mf, 32*1024); err == nil {
				var pkg struct {
					Scripts map[string]string `json:"scripts"`
				}
				if json.Unmarshal(data, &pkg) == nil {
					dirPrefix := path.Dir(mf)
					keys := make([]string, 0, len(pkg.Scripts))
					for k := range pkg.Scripts {
						keys = append(keys, k)
					}
					slices.Sort(keys)
					for _, k := range keys {
						if dirPrefix == "." {
							add("npm run " + k)
						} else {
							add(fmt.Sprintf("pnpm --dir %s run %s", dirPrefix, k))
						}
					}
				}
			}
		}
	}
	if hasUnittestSh {
		add("./unittest.sh")
	}
	if hasManagePy {
		add("python manage.py test")
	}
	return cmds
}

func parseThriftFile(relPath string, data []byte) []domain.ProfileManifestDep {
	var deps []domain.ProfileManifestDep
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		if m := reThriftInclude.FindStringSubmatch(scanner.Text()); len(m) == 2 {
			deps = append(deps, domain.ProfileManifestDep{Kind: "thrift", Target: m[1], Evidence: relPath})
		}
	}
	return deps
}

func detectFileLanguage(relPath string) string {
	base := strings.ToLower(path.Base(relPath))
	if base == "dockerfile" || strings.HasPrefix(base, "dockerfile.") {
		return "docker"
	}
	switch strings.ToLower(path.Ext(base)) {
	case ".go":
		return "go"
	case ".ts", ".tsx":
		return "typescript"
	case ".js", ".jsx", ".mjs", ".cjs":
		return "javascript"
	case ".py":
		return "python"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".kt", ".kts":
		return "kotlin"
	case ".swift":
		return "swift"
	case ".c", ".cc", ".cpp", ".h", ".hpp":
		return "c_cpp"
	case ".proto":
		return "protobuf"
	case ".thrift":
		return "thrift"
	case ".sql":
		return "sql"
	case ".sh", ".bash", ".zsh":
		return "shell"
	case ".yaml", ".yml":
		return "yaml"
	case ".md", ".mdx":
		return "markdown"
	default:
		return ""
	}
}

func isManifestFile(relPath string) bool {
	if strings.Count(relPath, "/") > 2 {
		return false
	}
	base := strings.ToLower(path.Base(relPath))
	switch base {
	case "go.mod", "package.json", "cargo.toml", "pyproject.toml", "requirements.txt", "pom.xml",
		"dockerfile", "docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml":
		return true
	default:
		return strings.HasPrefix(base, "dockerfile.")
	}
}

func isKeyDocFile(relPath, _ string) bool {
	if strings.Count(relPath, "/") > 1 {
		return false
	}
	base := strings.ToLower(path.Base(relPath))
	switch base {
	case "readme.md", "agents.md", "claude.md", "architecture.md", "design.md":
		return true
	default:
		return strings.Count(relPath, "/") == 0 && strings.HasSuffix(base, ".md")
	}
}

func sortManifestPaths(paths []string) {
	sort.Slice(paths, func(i, j int) bool {
		di, dj := strings.Count(paths[i], "/"), strings.Count(paths[j], "/")
		if di != dj {
			return di < dj
		}
		return paths[i] < paths[j]
	})
}

func sortKeyDocs(docs []string) {
	priority := func(p string) int {
		lower := strings.ToLower(p)
		switch lower {
		case "readme.md":
			return 0
		case "agents.md":
			return 1
		case "architecture.md":
			return 2
		case "claude.md":
			return 3
		default:
			if !strings.Contains(lower, "/") {
				return 4
			}
			return 5
		}
	}
	sort.Slice(docs, func(i, j int) bool {
		pi, pj := priority(docs[i]), priority(docs[j])
		if pi != pj {
			return pi < pj
		}
		return docs[i] < docs[j]
	})
}

func extractMarkdownHeadings(text string, limit int) []string {
	out := make([]string, 0, min(8, limit))
	scanner := bufio.NewScanner(strings.NewReader(text))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "#") {
			continue
		}
		heading := strings.TrimSpace(strings.TrimLeft(line, "#"))
		if heading != "" {
			out = append(out, truncateProfileRunes(heading, 100))
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func parseManifestFile(relPath string, data []byte) ([]string, []domain.ProfileManifestDep) {
	base := strings.ToLower(path.Base(relPath))
	switch {
	case base == "go.mod":
		return parseGoMod(relPath, data)
	case base == "package.json":
		return parsePackageJSON(relPath, data)
	case base == "cargo.toml":
		return parseCargoToml(relPath, data)
	case base == "pyproject.toml":
		return parsePyprojectToml(relPath, data)
	case base == "requirements.txt":
		return nil, parseRequirementsTxt(relPath, data)
	case base == "pom.xml":
		return parsePomXML(relPath, data)
	case base == "dockerfile" || strings.HasPrefix(base, "dockerfile."):
		return nil, parseDockerfile(relPath, data)
	case strings.Contains(base, "compose") && (strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml")):
		return nil, parseComposeYAML(relPath, data)
	default:
		return nil, nil
	}
}

func parseGoMod(relPath string, data []byte) ([]string, []domain.ProfileManifestDep) {
	var mods []string
	var deps []domain.ProfileManifestDep
	inRequire := false
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		if after, ok := strings.CutPrefix(line, "module "); ok {
			mod := strings.Trim(strings.TrimSpace(after), `"`)
			if mod != "" {
				mods = append(mods, mod)
			}
			continue
		}
		if strings.HasPrefix(line, "require (") || line == "require(" {
			inRequire = true
			continue
		}
		if inRequire {
			if line == ")" {
				inRequire = false
				continue
			}
			fields := strings.Fields(line)
			if len(fields) >= 1 {
				deps = append(deps, domain.ProfileManifestDep{Kind: "go_mod", Target: fields[0], Evidence: relPath})
			}
			continue
		}
		if after, ok := strings.CutPrefix(line, "require "); ok {
			fields := strings.Fields(after)
			if len(fields) >= 1 {
				deps = append(deps, domain.ProfileManifestDep{Kind: "go_mod", Target: fields[0], Evidence: relPath})
			}
		}
	}
	return mods, deps
}

func parsePackageJSON(relPath string, data []byte) ([]string, []domain.ProfileManifestDep) {
	var pkg struct {
		Name             string            `json:"name"`
		Dependencies     map[string]string `json:"dependencies"`
		DevDependencies  map[string]string `json:"devDependencies"`
		PeerDependencies map[string]string `json:"peerDependencies"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil, nil
	}
	var mods []string
	if strings.TrimSpace(pkg.Name) != "" {
		mods = append(mods, strings.TrimSpace(pkg.Name))
	}
	deps := make([]domain.ProfileManifestDep, 0, len(pkg.Dependencies)+len(pkg.DevDependencies))
	for _, m := range []map[string]string{pkg.Dependencies, pkg.PeerDependencies, pkg.DevDependencies} {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			deps = append(deps, domain.ProfileManifestDep{Kind: "npm", Target: k, Evidence: relPath})
		}
	}
	return mods, deps
}

func parseCargoToml(relPath string, data []byte) ([]string, []domain.ProfileManifestDep) {
	var mods []string
	var deps []domain.ProfileManifestDep
	section := ""
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if idx := strings.Index(line, "#"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		if section == "package" && key == "name" && val != "" {
			mods = append(mods, val)
		} else if section == "dependencies" || section == "dev-dependencies" || section == "workspace.dependencies" {
			if key != "" {
				deps = append(deps, domain.ProfileManifestDep{Kind: "cargo", Target: key, Evidence: relPath})
			}
		}
	}
	return mods, deps
}

func parsePyprojectToml(relPath string, data []byte) ([]string, []domain.ProfileManifestDep) {
	var mods []string
	var deps []domain.ProfileManifestDep
	section := ""
	inDepsArray := false
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if idx := strings.Index(line, "#"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			inDepsArray = false
			continue
		}
		if section == "project" {
			if strings.HasPrefix(line, "name") {
				if _, v, ok := strings.Cut(line, "="); ok {
					val := strings.Trim(strings.TrimSpace(v), `"'`)
					if val != "" {
						mods = append(mods, val)
					}
				}
				continue
			}
			if strings.HasPrefix(line, "dependencies") && strings.Contains(line, "[") {
				inDepsArray = true
			}
			if inDepsArray {
				for part := range strings.SplitSeq(line, ",") {
					clean := strings.Trim(strings.TrimSpace(part), `[]"' `)
					if m := rePyDepName.FindStringSubmatch(clean); len(m) == 2 && m[1] != "dependencies" {
						deps = append(deps, domain.ProfileManifestDep{Kind: "python", Target: m[1], Evidence: relPath})
					}
				}
				if strings.Contains(line, "]") {
					inDepsArray = false
				}
			}
		}
	}
	return mods, deps
}

func parseRequirementsTxt(relPath string, data []byte) []domain.ProfileManifestDep {
	var deps []domain.ProfileManifestDep
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if idx := strings.Index(line, "#"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" || strings.HasPrefix(line, "-") {
			continue
		}
		if m := rePyDepName.FindStringSubmatch(line); len(m) == 2 {
			deps = append(deps, domain.ProfileManifestDep{Kind: "python", Target: m[1], Evidence: relPath})
		}
	}
	return deps
}

func parsePomXML(relPath string, data []byte) ([]string, []domain.ProfileManifestDep) {
	text := string(data)
	var mods []string
	var deps []domain.ProfileManifestDep
	if m := rePomArtifact.FindStringSubmatch(text); len(m) == 2 {
		mods = append(mods, m[1])
	}
	chunks := strings.Split(text, "<dependency>")
	for _, ch := range chunks[1:] {
		before, _, ok := strings.Cut(ch, "</dependency>")
		if !ok {
			continue
		}
		block := before
		g := rePomGroup.FindStringSubmatch(block)
		a := rePomArtifact.FindStringSubmatch(block)
		if len(g) == 2 && len(a) == 2 {
			deps = append(deps, domain.ProfileManifestDep{Kind: "maven", Target: g[1] + ":" + a[1], Evidence: relPath})
		} else if len(a) == 2 {
			deps = append(deps, domain.ProfileManifestDep{Kind: "maven", Target: a[1], Evidence: relPath})
		}
	}
	return mods, deps
}

func parseProtoFile(relPath string, data []byte) ([]string, []domain.ProfileManifestDep) {
	var mods []string
	var deps []domain.ProfileManifestDep
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := scanner.Text()
		if m := reProtoPackage.FindStringSubmatch(line); len(m) == 2 {
			mods = append(mods, m[1])
		}
		if m := reProtoImport.FindStringSubmatch(line); len(m) == 2 {
			if !strings.HasPrefix(m[1], "google/protobuf/") {
				deps = append(deps, domain.ProfileManifestDep{Kind: "proto", Target: m[1], Evidence: relPath})
			}
		}
	}
	return mods, deps
}

func parseDockerfile(relPath string, data []byte) []domain.ProfileManifestDep {
	var deps []domain.ProfileManifestDep
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		if m := reDockerFrom.FindStringSubmatch(scanner.Text()); len(m) == 2 {
			img := strings.TrimSpace(m[1])
			if img != "" && !strings.EqualFold(img, "scratch") {
				deps = append(deps, domain.ProfileManifestDep{Kind: "docker", Target: img, Evidence: relPath})
			}
		}
	}
	return deps
}

func parseComposeYAML(relPath string, data []byte) []domain.ProfileManifestDep {
	var deps []domain.ProfileManifestDep
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		if m := reComposeImage.FindStringSubmatch(scanner.Text()); len(m) == 2 {
			deps = append(deps, domain.ProfileManifestDep{Kind: "docker", Target: strings.TrimSpace(m[1]), Evidence: relPath})
		}
	}
	return deps
}

func truncateProfileRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-3]) + "..."
}
