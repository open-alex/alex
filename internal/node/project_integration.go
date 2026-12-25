package node

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/release"
	"github.com/open-alex/alex/internal/say"
)

// Integrate by comparing the original branch tip and the files of the change with
// the verified snapshot. Never check out, force push, or run git hooks.
func (d *Daemon) integrate(ctx context.Context, q protocol.ProjectJob, r protocol.ProjectResult) protocol.ProjectResult {
	c := q.Change
	if c.DirtyStart {
		return reviewJob(say.T("开始前工作区已有改动，暂不提交"))
	}
	if err := unmoved(ctx, q); err != nil {
		return protocol.ProjectResult{Status: "moved", Summary: say.T("检查结束时工作区已改变，不自动集成")}
	}
	tree, err := jobTree(ctx, q)
	if err != nil {
		return reviewJob(say.T("无法核对改动类型"))
	}
	if r := needsWord(ctx, q, tree); r != nil {
		return *r
	}
	if got, err := rev(ctx, c.Repository, r.Commit+"^{tree}"); err != nil || got != tree {
		return reviewJob(say.T("工作区与受检提交不一致"))
	}
	if parent, err := rev(ctx, c.Repository, r.Commit+"^"); err != nil || parent != c.Base {
		return reviewJob(say.T("候选版本的上游提交不一致"))
	}
	// The index is ready before the branch moves. If it is locked nothing has
	// happened yet, and the owner never has one that would undo the commit. Files
	// are never touched. A device that shuts down does not cut this short.
	var index stagedIndex
	if len(q.Paths) > 0 {
		if index, err = stage(ctx, q, tree); err != nil {
			return reviewJob(err.Error())
		}
	}
	last := context.WithoutCancel(ctx)
	if _, err := gitRun(last, c.Repository, "update-ref", "refs/heads/"+c.Branch, r.Commit, c.Base); err != nil {
		if len(q.Paths) > 0 && index.drop() != nil {
			return reviewJob(say.T("无法快进目标分支，暂存区的内容没有变，但 %s 没能删掉。删掉它，git 才能继续用", index.path+".lock"))
		}
		return reviewJob(say.T("无法快进目标分支，未覆盖其他提交"))
	}
	if len(q.Paths) == 0 {
		// Refresh the index only; read-tree without -u never changes files.
		_, err = gitRun(last, c.Repository, "read-tree", r.Commit)
	} else {
		err = index.use()
	}
	if err != nil {
		return reviewJob(say.T("已更新分支，暂存区需人工核对"))
	}
	left, err := statusOf(ctx, c.Repository)
	written := func(name string) bool { return q.Over[name] != "" }
	if err != nil || len(q.Paths) == 0 && len(left.Left) > 0 || len(slices.DeleteFunc(overlap(left.Left, own(q)), written)) > 0 {
		return reviewJob(say.T("提交后工作区仍有变更，已停止交付"))
	}
	if q.Finish == "staging" {
		// A fixed, node-owned file remote, never origin or a URL from a model.
		target := filepath.Join(d.grant.StagingRoot, "integration.git")
		real, e := filepath.EvalSymlinks(target)
		if e != nil || real != target {
			return reviewJob(say.T("未登记独立演练分支"))
		}
		ref := "refs/heads/" + c.Branch
		cmd := exec.CommandContext(ctx, "git", SafeGitArgs("-C", c.Repository, "push", "--porcelain", "--", target, r.Commit+":"+ref)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + d.grant.Scratch, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=file", "GIT_TERMINAL_PROMPT=0"}
		if err := cmd.Run(); err != nil {
			return reviewJob(say.T("本地已提交，演练分支无法快进"))
		}
		if got, e := rev(ctx, target, ref); e != nil || got != r.Commit {
			return reviewJob(say.T("演练分支回读不匹配"))
		}
	}
	r.Summary = say.T("目标分支 %s · %s，工作区干净", c.Branch, r.Commit[:9])
	if n := len(left.Left); n > 0 {
		r.Summary = say.T("目标分支 %s · %s，另外 %d 个没提交的文件没有动", c.Branch, r.Commit[:9], n)
	}
	return r
}

func (d *Daemon) requestUpgrade(ctx context.Context, q protocol.ProjectJob, r protocol.ProjectResult) protocol.ProjectResult {
	if ctx.Err() != nil {
		return reviewJob(say.T("发布上下文已关闭"))
	}
	if got, e := rev(ctx, q.Change.Repository, "HEAD"); e != nil || got != r.Commit {
		return reviewJob(say.T("工作版本已变化，暂不切换"))
	}
	intent := release.Intent{Job: q.ID, Commit: r.Commit, SHA256: r.BinaryHash}
	err := release.Submit(d.grant.StagingRoot, filepath.Join(d.jobDir(q.ID), "alex"), intent)
	if err != nil {
		return reviewJob(say.T("无法提交演练升级，%v", err))
	}
	r.Status = "switching"
	r.Summary = say.T("已提交升级，等待独立进程核对运行版本与设备")
	return r
}

func (d *Daemon) upgradeResult(q protocol.ProjectJob, r protocol.ProjectResult) protocol.ProjectResult {
	receipt, err := release.ReadResult(d.grant.StagingRoot, q.ID)
	if errors.Is(err, os.ErrNotExist) {
		return r
	}
	if err != nil || receipt.Commit != r.Commit || receipt.SHA256 != r.BinaryHash {
		return reviewJob(say.T("升级回执不匹配，请核对演练站"))
	}
	r.Status = "passed"
	r.Summary = receipt.Detail
	if !receipt.Passed {
		r.Status = "review"
	}
	return r
}
