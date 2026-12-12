package node

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/api/gen/openapi"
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

type reviewRepo string

// Both legacy single-repo and named repository mounts have a scope segment.
func (m *WorktreeManager) reviewRoot(c *nodepb.ReviewWorkspaceCommand) (reviewRepo, error) {
	for _, s := range []string{c.TenantId, c.UserId, c.ScopeId, c.RunId} {
		if fsroot.ValidateSegment(s) != nil {
			return "", errReviewDenied
		}
	}
	prefix := "refs/alex/checkpoints/" + c.RunId + "/"
	turn, err := strconv.Atoi(strings.TrimPrefix(c.Checkpoint, prefix))
	if err != nil || turn < 1 || c.Checkpoint != prefix+strconv.Itoa(turn) {
		return "", errReviewDenied
	}
	wt, err := m.validateWorktreePath(c.WorktreePath)
	if err != nil {
		return "", errReviewDenied
	}
	root, err := filepath.EvalSymlinks(m.workspacesRoot)
	if err != nil {
		return "", errReviewMissing
	}
	rel, err := filepath.Rel(root, wt)
	if err != nil {
		return "", errReviewDenied
	}
	parts := strings.Split(rel, string(filepath.Separator))
	legacy := len(parts) == 4 && parts[3] == c.ScopeId
	mounted := len(parts) == 7 && parts[4] == "runs" && parts[5] == c.ScopeId
	if !legacy && !mounted || parts[0] != c.TenantId || parts[1] != c.UserId {
		return "", errReviewDenied
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", errReviewMissing
	}

	marker, err := dir.Lstat(filepath.Join(rel, ".git"))
	if closeErr := dir.Close(); closeErr != nil || err != nil || !marker.Mode().IsRegular() {
		return "", errReviewMissing
	}
	return reviewRepo(wt), nil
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
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "--literal-pathspecs", "-C", string(repo)}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL="}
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
	repo, err := m.reviewRoot(c)
	if err != nil {
		return out, err
	}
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
		out.Content, err = repo.blob(ctx, rev, c.Path)
		if errors.Is(err, errNoBlob) {
			out.Missing = true
			err = nil
		}
	case "changes":
		if out.Base == "" {
			return out, errors.New("缺少运行前快照，无法判断本轮改动。仍可浏览文件和分支")
		}

		err = repo.list(ctx, &out, "changes", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--numstat", "-z", out.Base, out.Head, "--")
	case "branches":
		err = repo.list(ctx, &out, c.View, "for-each-ref", "--format=%(objectname)%09%(refname:strip=2)", "refs/heads/")
	case "tree":
		err = repo.list(ctx, &out, c.View, "ls-tree", "-rz", "--name-only", out.Head)
	case "history":
		args := []string{"log", "-50", "--format=%H%x09%as · %s", out.Head, "--"}
		if c.Path != "" {
			if !reviewPath(c.Path) {
				return out, errReviewDenied
			}
			args = append(args, c.Path)
		}
		err = repo.list(ctx, &out, c.View, args...)
	default:
		return out, errReviewDenied
	}
	return out, err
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
