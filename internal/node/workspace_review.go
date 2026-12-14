package node

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store/fsroot"
)

// Bound both Git output and the number of rows sent over the control socket.
const (
	reviewMaxBytes   = 256 << 10
	reviewMaxEntries = 1000
)

var (
	errNoBlob        = errors.New("版本中无此路径")
	errReviewDenied  = errors.New("路径或版本不属于当前运行的可读范围")
	errReviewMissing = errors.New("快照已失效或节点无法读取此 Git 版本")
	errReviewLarge   = errors.New("超出预览大小限制，请在节点本地查看")
)

func (a *Agent) handleWorkspaceReview(ctx context.Context, tp string, c *nodepb.ReviewWorkspaceCommand) {
	if a.worktrees == nil {
		a.sendCommandAck(tp, c.CommandId, "", false, "节点未启用工作树", nil)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := a.worktrees.review(ctx, c)
	if err != nil {
		a.sendCommandAck(tp, c.CommandId, "", false, err.Error(), nil)
		return
	}
	data, err := json.Marshal(res)
	if err != nil {
		a.sendCommandAck(tp, c.CommandId, "", false, "无法编码快照", nil)
		return
	}
	a.sendCommandAck(tp, c.CommandId, "", true, "ok", data)
}

type reviewRepo trustedWorktreeBinding

type namedReviewRepo struct {
	alias string
	repo  reviewRepo
}

// Both legacy single-repo, named single-repo, and multi-repo runBase mounts have a scope segment.
func (m *WorktreeManager) reviewRoots(c *nodepb.ReviewWorkspaceCommand) ([]namedReviewRepo, error) {
	for _, s := range []string{c.TenantId, c.UserId, c.ScopeId, c.RunId} {
		if fsroot.ValidateSegment(s) != nil {
			return nil, errReviewDenied
		}
	}
	prefix := "refs/alex/checkpoints/" + c.RunId + "/"
	turn, err := strconv.Atoi(strings.TrimPrefix(c.Checkpoint, prefix))
	if err != nil || turn < 1 || c.Checkpoint != prefix+strconv.Itoa(turn) {
		return nil, errReviewDenied
	}
	wt, err := m.validateWorktreePath(c.WorktreePath)
	if err != nil {
		return nil, errReviewDenied
	}
	root, err := filepath.EvalSymlinks(m.workspacesRoot)
	if err != nil {
		return nil, errReviewMissing
	}
	rel, err := filepath.Rel(root, wt)
	if err != nil {
		return nil, errReviewDenied
	}
	parts := strings.Split(rel, string(filepath.Separator))
	legacy := len(parts) == 4 && parts[3] == c.ScopeId
	mounted := len(parts) == 7 && parts[4] == "runs" && parts[5] == c.ScopeId
	multiRoot := len(parts) == 6 && parts[4] == "runs" && parts[5] == c.ScopeId
	if (!legacy && !mounted && !multiRoot) || parts[0] != c.TenantId || parts[1] != c.UserId {
		return nil, errReviewDenied
	}

	if !multiRoot {
		binding, bErr := readTrustedWorktreeBinding(m.workspacesRoot, wt)
		if bErr != nil {
			return nil, errReviewMissing
		}
		return []namedReviewRepo{{alias: "", repo: reviewRepo(binding)}}, nil
	}

	// Read ONLY the Node-owned out-of-sandbox trusted manifest and per-worktree bindings so a
	// writable run cannot inject arbitrary git targets or redirect .git / commondir.
	mf, err := readTrustedWorkspaceManifest(m.workspacesRoot, wt)
	if err != nil {
		return nil, errReviewMissing
	}
	out := make([]namedReviewRepo, 0, len(mf.MountedRepos))
	for _, mr := range mf.MountedRepos {
		if mr.VCSType == string(domain.RepoVCSDirectory) {
			continue
		}
		if fsroot.ValidateSegment(mr.Alias) != nil {
			continue
		}
		targetPath := filepath.Join(wt, mr.Alias)
		binding, bErr := readTrustedWorktreeBinding(m.workspacesRoot, targetPath)
		if bErr != nil {
			continue
		}
		out = append(out, namedReviewRepo{
			alias: mr.Alias,
			repo:  reviewRepo(binding),
		})
	}
	if len(out) == 0 {
		return nil, errReviewMissing
	}
	return out, nil
}

type reviewBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *reviewBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		return 0, errReviewLarge
	}
	return b.buf.Write(p)
}

func (repo reviewRepo) git(ctx context.Context, args ...string) (string, error) {
	if verifyTrustedWorktreeLive(trustedWorktreeBinding(repo)) != nil {
		return "", errReviewDenied
	}
	pinned := make([]string, 0, len(args)+2)
	pinned = append(pinned, "--git-dir="+repo.GitDir, "--work-tree="+repo.WorktreePath)
	pinned = append(pinned, args...)
	cmd := exec.CommandContext(ctx, "git", hardenedLocalGitArgs(pinned...)...)
	cmd.Dir = repo.WorktreePath
	cmd.Env = hardenedLocalGitEnv("GIT_COMMON_DIR=" + repo.CommonDir)
	buf := &reviewBuffer{limit: reviewMaxBytes}
	cmd.Stdout = buf
	if err := cmd.Run(); err != nil {
		if errors.Is(err, errReviewLarge) {
			return "", errReviewLarge
		}
		return "", errReviewMissing
	}
	return buf.buf.String(), nil
}

func (repo reviewRepo) commit(ctx context.Context, ref string) (string, error) {
	out, err := repo.git(ctx, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	oid := strings.TrimSpace(out)
	if err != nil || !gitSHAPattern.MatchString(oid) {
		return "", errReviewMissing
	}
	return oid, nil
}

func visibleBranch(name, current string) bool {
	return validateGitRef(name) == nil && (!strings.HasPrefix(name, "alex/") || name == current)
}

func (repo reviewRepo) resolve(ctx context.Context, c *nodepb.ReviewWorkspaceCommand, out *openapi.WorkspaceReview) error {
	current, err := repo.git(ctx, "branch", "--show-current")
	if err != nil {
		return err
	}
	out.Branch = strings.TrimSpace(current)
	ref := c.Checkpoint
	if c.Branch != "" {
		if !visibleBranch(c.Branch, out.Branch) {
			return errReviewDenied
		}
		ref = "refs/heads/" + c.Branch
	}
	out.Head, err = repo.commit(ctx, ref)
	if err != nil {
		return err
	}
	if c.Revision != "" && c.Revision != out.Head {
		if c.View == "changes" && c.Branch == "" {
			return errReviewDenied
		}
		if !gitSHAPattern.MatchString(c.Revision) {
			return errReviewDenied
		}
		if _, err := repo.git(ctx, "merge-base", "--is-ancestor", c.Revision, out.Head); err != nil {
			return errReviewDenied
		}
		out.Head = c.Revision
	}
	if c.Base != "" {
		if c.Branch == "" || !visibleBranch(c.Base, out.Branch) {
			return errReviewDenied
		}
		base, err := repo.commit(ctx, "refs/heads/"+c.Base)
		if err != nil {
			return err
		}
		ancestor, err := repo.git(ctx, "merge-base", base, out.Head)
		if err != nil {
			return err
		}
		out.Base = strings.TrimSpace(ancestor)
	} else if c.Branch == "" && c.View != "history" {
		base, err := repo.commit(ctx, "refs/alex/checkpoints/"+c.RunId+"/0")
		if err == nil {
			out.Base = base
		} // Older runs can still be browsed without an attributable diff.
	}
	if c.Branch != "" {
		out.Branch = c.Branch
	}
	return nil
}

func (m *WorktreeManager) review(ctx context.Context, c *nodepb.ReviewWorkspaceCommand) (openapi.WorkspaceReview, error) {
	out := openapi.WorkspaceReview{Entries: []openapi.WorkspaceEntry{}}
	repos, err := m.reviewRoots(c)
	if err != nil {
		return out, err
	}
	if len(repos) == 1 && repos[0].alias == "" {
		return m.reviewSingleRepo(ctx, repos[0].repo, c)
	}
	return m.reviewMultiRepo(ctx, repos, c)
}

func (m *WorktreeManager) reviewSingleRepo(ctx context.Context, repo reviewRepo, c *nodepb.ReviewWorkspaceCommand) (openapi.WorkspaceReview, error) {
	out := openapi.WorkspaceReview{Entries: []openapi.WorkspaceEntry{}}
	if err := repo.resolve(ctx, c, &out); err != nil {
		return out, err
	}
	switch c.View {
	case "file":
		rev := out.Head
		if c.Before {
			rev = out.Base
		}
		if rev == "" || !reviewPath(c.Path) {
			return out, errReviewDenied
		}
		var err error
		out.Content, err = repo.blob(ctx, rev, c.Path)
		if errors.Is(err, errNoBlob) {
			out.Missing = true
			err = nil
		}
		return out, err
	case "changes":
		if out.Base == "" {
			return out, errors.New("缺少运行前快照，无法判断本轮改动。仍可浏览文件和分支")
		}
		return out, repo.list(ctx, &out, "changes", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--numstat", "-z", out.Base, out.Head, "--")
	case "branches":
		return out, repo.list(ctx, &out, c.View, "for-each-ref", "--format=%(objectname)%09%(refname:strip=2)", "refs/heads/")
	case "tree":
		return out, repo.list(ctx, &out, c.View, "ls-tree", "-rz", "--name-only", out.Head)
	case "history":
		args := []string{"log", "-50", "--format=%H%x09%as · %s", out.Head, "--"}
		if c.Path != "" {
			if !reviewPath(c.Path) {
				return out, errReviewDenied
			}
			args = append(args, c.Path)
		}
		return out, repo.list(ctx, &out, c.View, args...)
	default:
		return out, errReviewDenied
	}
}

func splitAliasQualified(raw string) (alias, rest string, ok bool) {
	if raw == "" {
		return "", "", false
	}
	alias, rest, ok = strings.Cut(raw, "/")
	if !ok || fsroot.ValidateSegment(alias) != nil || rest == "" {
		return "", "", false
	}
	return alias, rest, true
}

func cloneReviewCmd(c *nodepb.ReviewWorkspaceCommand) *nodepb.ReviewWorkspaceCommand {
	return proto.CloneOf(c)
}

func (m *WorktreeManager) reviewMultiRepo(ctx context.Context, repos []namedReviewRepo, c *nodepb.ReviewWorkspaceCommand) (openapi.WorkspaceReview, error) {
	byAlias := make(map[string]namedReviewRepo, len(repos))
	for _, r := range repos {
		byAlias[r.alias] = r
	}
	if c.View == "file" {
		alias, relPath, ok := splitAliasQualified(c.Path)
		if !ok {
			return openapi.WorkspaceReview{}, errReviewDenied
		}
		target, exists := byAlias[alias]
		if !exists {
			return openapi.WorkspaceReview{}, errReviewDenied
		}
		sub := cloneReviewCmd(c)
		sub.Path = relPath
		if bAlias, bName, hasPrefix := splitAliasQualified(c.Branch); hasPrefix && bAlias == alias {
			sub.Branch = bName
		}
		if bAlias, bName, hasPrefix := splitAliasQualified(c.Base); hasPrefix && bAlias == alias {
			sub.Base = bName
		}
		return m.reviewSingleRepo(ctx, target.repo, sub)
	}

	// If branch or path scopes down to a single mounted alias, delegate directly with prefixed names.
	targetRepos := repos
	if c.Branch != "" {
		if bAlias, bName, hasPrefix := splitAliasQualified(c.Branch); hasPrefix {
			if target, exists := byAlias[bAlias]; exists {
				sub := cloneReviewCmd(c)
				sub.Branch = bName
				if baseAlias, baseName, hasBase := splitAliasQualified(c.Base); hasBase && baseAlias == bAlias {
					sub.Base = baseName
				}
				if pAlias, pRel, hasPath := splitAliasQualified(c.Path); hasPath && pAlias == bAlias {
					sub.Path = pRel
				}
				res, err := m.reviewSingleRepo(ctx, target.repo, sub)
				if err != nil {
					return res, err
				}
				if res.Branch != "" {
					res.Branch = bAlias + "/" + res.Branch
				}
				for i := range res.Entries {
					if c.View == "changes" || c.View == "tree" || c.View == "branches" {
						res.Entries[i].Name = bAlias + "/" + res.Entries[i].Name
					}
				}
				return res, nil
			}
			return openapi.WorkspaceReview{}, errReviewDenied
		}
	}
	if c.View == "history" && c.Path != "" {
		if pAlias, pRel, hasPath := splitAliasQualified(c.Path); hasPath {
			target, exists := byAlias[pAlias]
			if !exists {
				return openapi.WorkspaceReview{}, errReviewDenied
			}
			sub := cloneReviewCmd(c)
			sub.Path = pRel
			res, err := m.reviewSingleRepo(ctx, target.repo, sub)
			if err != nil {
				return res, err
			}
			for i := range res.Entries {
				res.Entries[i].Name = "[" + pAlias + "] " + res.Entries[i].Name
			}
			return res, nil
		}
		return openapi.WorkspaceReview{}, errReviewDenied
	}

	agg := openapi.WorkspaceReview{Entries: []openapi.WorkspaceEntry{}}
	var branches []string
	var hasChangesBase bool
	var lastErr error
	for _, nr := range targetRepos {
		sub := cloneReviewCmd(c)
		res, err := m.reviewSingleRepo(ctx, nr.repo, sub)
		if err != nil {
			lastErr = err
			continue
		}
		if res.Branch != "" {
			branches = append(branches, nr.alias+"/"+res.Branch)
		}
		if agg.Head == "" {
			agg.Head = res.Head
		}
		if agg.Base == "" && res.Base != "" {
			agg.Base = res.Base
		}
		if res.Base != "" {
			hasChangesBase = true
		}
		if res.More {
			agg.More = true
		}
		for _, entry := range res.Entries {
			if len(agg.Entries) >= reviewMaxEntries {
				agg.More = true
				break
			}
			switch c.View {
			case "changes", "tree", "branches":
				entry.Name = nr.alias + "/" + entry.Name
			case "history":
				entry.Name = "[" + nr.alias + "] " + entry.Name
			}
			agg.Entries = append(agg.Entries, entry)
		}
	}
	if len(branches) > 0 {
		agg.Branch = strings.Join(branches, ", ")
	}
	if c.View == "changes" && !hasChangesBase {
		if lastErr != nil {
			return agg, lastErr
		}
		return agg, errors.New("缺少运行前快照，无法判断本轮改动。仍可浏览文件和分支")
	}
	if agg.Head == "" && lastErr != nil {
		return agg, lastErr
	}
	return agg, nil
}

func reviewPath(p string) bool {
	if !fs.ValidPath(p) || p == "." || len(p) > 2048 || strings.ContainsAny(p, "\x00\n\r\t\\") {
		return false
	}
	for part := range strings.SplitSeq(strings.ToLower(p), "/") {
		switch part {
		case ".git", ".ssh", ".aws", ".gnupg", ".npmrc", ".netrc", ".docker", "credentials", "id_rsa", "id_ed25519", "secrets", "vault", "creds":
			return false
		}
		if strings.HasPrefix(part, ".env") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") || strings.HasSuffix(part, ".p12") {
			return false
		}
	}
	return true
}

// Resolve the exact tree entry, then only read a regular blob by object ID.
// A Git symlink is never dereferenced or presented as a regular document.
func (repo reviewRepo) blob(ctx context.Context, rev, p string) (string, error) {
	row, err := repo.git(ctx, "ls-tree", "-z", rev, "--", p)
	if err != nil {
		return "", err
	}
	if row == "" {
		return "", errNoBlob
	}
	meta, path, ok := strings.Cut(row, "\t")
	fields := strings.Fields(meta)
	if !ok || path != p+"\x00" || len(fields) != 3 || fields[1] != "blob" || !strings.HasPrefix(fields[0], "100") || !gitSHAPattern.MatchString(fields[2]) {
		return "", errReviewDenied
	}
	size, err := repo.git(ctx, "cat-file", "-s", fields[2])
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSpace(size))
	if err != nil || n > reviewMaxBytes {
		return "", errReviewLarge
	}
	body, err := repo.git(ctx, "cat-file", "blob", fields[2])
	if err != nil {
		return "", err
	}
	if strings.ContainsRune(body, 0) || !utf8.ValidString(body) {
		return "", errors.New("二进制或非 UTF-8 文件，无法进行文本预览")
	}
	return body, nil
}

func (repo reviewRepo) list(ctx context.Context, out *openapi.WorkspaceReview, kind string, args ...string) error {
	data, err := repo.git(ctx, args...)
	if err != nil {
		return err
	}
	sep := "\x00"
	if kind == "history" || kind == "branches" {
		sep = "\n"
	}
	for line := range strings.SplitSeq(data, sep) {
		if line == "" {
			continue
		}
		if len(out.Entries) >= reviewMaxEntries {
			out.More = true
			break
		}
		item := openapi.WorkspaceEntry{Name: line}
		switch kind {
		case "history", "branches":
			item.Revision, item.Name, _ = strings.Cut(line, "\t")
			if !gitSHAPattern.MatchString(item.Revision) || !utf8.ValidString(item.Name) || kind == "branches" && !visibleBranch(item.Name, out.Branch) {
				continue
			}
		case "changes":
			a, rest, ok := strings.Cut(line, "\t")
			d, p, found := strings.Cut(rest, "\t")
			if !ok || !found {
				return fmt.Errorf("无法读取变更统计")
			}
			item.Name = p
			item.Binary = a == "-" || d == "-"
			if !item.Binary {
				if item.Added, err = strconv.Atoi(a); err != nil {
					return errReviewMissing
				}
				if item.Removed, err = strconv.Atoi(d); err != nil {
					return errReviewMissing
				}
			}
		}
		if (kind == "changes" || kind == "tree") && !reviewPath(item.Name) {
			out.More = true
			continue
		}
		out.Entries = append(out.Entries, item)
	}
	return nil
}
