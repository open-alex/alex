package node

import (
	"context"

	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

func rev(ctx context.Context, repo, ref string) (string, error) {
	out, err := gitRun(ctx, repo, "rev-parse", "--verify", ref)
	return strings.TrimSpace(out), err
}

func currentBranch(ctx context.Context, repo string) string {
	name, _ := gitRun(ctx, repo, "symbolic-ref", "--quiet", "--short", "HEAD")
	return strings.TrimSpace(name)
}

func (d *Daemon) observedCheckout(p protocol.DispatchCommandParams) bool {
	if d.grant == nil || p.ObserveRepo == "" || p.ObserveRepo != d.grant.Checkout || p.WorktreeMode == "auto" {
		return false
	}
	root, err := filepath.EvalSymlinks(p.ObserveRepo)
	return err == nil && root == p.ObserveRepo
}

func beginChange(ctx context.Context, repo, commit string) (*protocol.ProjectChange, error) {
	head, err := rev(ctx, repo, "HEAD")
	if err != nil {
		return nil, err
	}
	before, err := rev(ctx, repo, commit+"^{tree}")
	if err != nil {
		return nil, err
	}
	base, err := rev(ctx, repo, head+"^{tree}")
	if err != nil {
		return nil, err
	}
	index, err := gitRun(ctx, repo, "write-tree", "--missing-ok")
	if err != nil {
		return nil, err
	}
	return &protocol.ProjectChange{Repository: repo, Base: head, Before: before, Branch: currentBranch(ctx, repo), DirtyStart: before != base || strings.TrimSpace(index) != base}, nil
}

// git refs point at temporary tree snapshots. This never stages or resets
// the owner's index. Later integration checks the tree again under a lock.
func captureTree(ctx context.Context, repo, sid string) (string, error) {
	_, commit, err := SnapshotTurnRef(ctx, repo, sid, 0)
	if err != nil {
		return "", err
	}
	return rev(ctx, repo, commit+"^{tree}")
}

func (d *Daemon) completePayload(ctx context.Context, sid string, change *protocol.ProjectChange) map[string]any {
	out := map[string]any{}
	if change == nil {
		return out
	}
	updated := *change
	after, err := captureTree(ctx, change.Repository, sid)
	updated.After = after
	head, e := rev(ctx, change.Repository, "HEAD")
	if err != nil || e != nil || head != change.Base || currentBranch(ctx, change.Repository) != change.Branch {
		updated.Conflict = say.T("执行期间分支或提交已变化，请先核对实际产出")
	}
	out["project_change"] = updated
	return out
}

func cleanIndex(ctx context.Context, c protocol.ProjectChange) error {
	current, err := rev(ctx, c.Repository, "HEAD")
	if err != nil || current != c.Base || currentBranch(ctx, c.Repository) != c.Branch {
		return say.Errorf("项目分支或 HEAD 已变化")
	}
	base, err := rev(ctx, c.Repository, c.Base+"^{tree}")
	if err != nil {
		return err
	}
	tree, err := gitRun(ctx, c.Repository, "write-tree", "--missing-ok")
	if err != nil || strings.TrimSpace(tree) != base {
		return say.Errorf("暂存区已有改动，不自动纳入")
	}
	return nil
}

// A model cannot turn an automatic fix into an unreviewed deletion or
// silently add credential material, submodules or a new symlink.
func reviewPaths(ctx context.Context, change protocol.ProjectChange) error {
	out, err := gitRun(ctx, change.Repository, "diff-tree", "--no-ext-diff", "--no-renames", "-r", "--raw", "-z", change.Base+"^{tree}", change.After)
	if err != nil {
		return err
	}
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		meta, path := strings.Fields(fields[i]), fields[i+1]
		if len(meta) < 5 {
			return say.Errorf("无法核对改动类型")
		}
		if meta[4] == "D" || meta[4] == "T" || meta[1] == "120000" || meta[1] == "160000" {
			return say.Errorf("删除或特殊文件改动需先确认")
		}
		file := strings.ToLower(filepath.Base(path))
		if strings.HasPrefix(file, ".env") || strings.HasSuffix(file, ".pem") || strings.HasSuffix(file, ".key") || file == "credentials" || file == "id_rsa" || file == "id_ed25519" || file == ".gitmodules" || strings.HasPrefix(path, ".codex/") || strings.HasPrefix(path, ".claude/") {
			return say.Errorf("改动涉及敏感文件，请人工核对")
		}
	}
	return nil
}
