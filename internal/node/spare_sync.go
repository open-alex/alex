package node

import (
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Fetch, verify and open under the same repository lock. A previous visit may
// have left a worktree here. Never reset it to make a handoff appear to fit.
func (d *Daemon) resumeSpare(ctx context.Context, q protocol.SpareRepoRequest) (protocol.SpareRepoResult, error) {
	var none protocol.SpareRepoResult
	if q.Have == "" {
		return none, say.Errorf("缺少交接提交")
	}
	got, err := d.updateSpare(ctx, q)
	if err != nil {
		return none, say.Errorf("无法从共享远端取得任务分支 %s，请检查分支和读取权限", q.Branch)
	}
	if got.Head != q.Have {
		return none, say.Errorf("远端 %s 与交接提交 %s 不一致，已停止接手", q.Branch, q.Have[:9])
	}
	mirror := filepath.Join(d.spareRoot(), q.ID+".git")
	if _, err := spareGit(ctx, mirror, "merge-base", "--is-ancestor", q.Base, q.Have); err != nil {
		return none, say.Errorf("交接提交不在任务基线上")
	}
	got, err = d.openSpare(ctx, q)
	if err != nil {
		return none, err
	}
	if got.Head != q.Have || !d.onTask(ctx, q, got.Dir) {
		return none, say.Errorf("本地任务分支或 HEAD 与交接提交 %s 不一致，已保留原目录", q.Have[:9])
	}
	return got, nil
}

func (d *Daemon) onTask(ctx context.Context, q protocol.SpareRepoRequest, dir string) bool {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != filepath.Join(d.spareRoot(), q.Key, q.Name) {
		return false
	}
	common, err := spareGit(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || common != filepath.Join(d.spareRoot(), q.ID+".git") {
		return false
	}
	branch, err := spareGit(ctx, dir, "symbolic-ref", "HEAD")
	return err == nil && branch == "refs/heads/"+q.Branch
}

// Only a positive answer for this exact repository qualifies. git itself
// enforces the actual credential and branch protection at push time.
func sparePushProblem(ctx context.Context, remote, branch string) string {
	unknown := say.T("无法确认是私有仓库，不自动推送")
	slug, ok := strings.CutPrefix(remote, "github.com/")
	gh := findTool("gh")
	if !ok || strings.Count(slug, "/") != 1 || gh == "" {
		return unknown
	}
	var info struct {
		FullName    string `json:"full_name"`
		Default     string `json:"default_branch"`
		Visibility  string
		Private     bool
		Permissions struct{ Push bool }
	}
	raw, err := ghCommand(ctx, gh, "api", "--hostname", "github.com", "repos/"+slug).Output()
	if err != nil || json.Unmarshal(raw, &info) != nil || !strings.EqualFold(info.FullName, slug) {
		return unknown
	}
	switch {
	case info.Visibility == "public":
		return say.T("公开仓库需要先审查，不自动推送")
	case info.Visibility != "private" || !info.Private:
		return unknown
	case !info.Permissions.Push:
		return say.T("这台设备没有推送权限")
	case info.Default == "" || info.Default == branch:
		return say.T("无法排除默认分支，不自动推送")
	}
	return ""
}

func (d *Daemon) syncSpare(ctx context.Context, q protocol.SpareRepoRequest) (res protocol.SpareRepoResult, err error) {
	if !d.onTask(ctx, q, q.Dir) {
		return res, say.Errorf("当前目录或分支与任务不一致，不自动推送")
	}
	if res.Head, err = spareGit(ctx, q.Dir, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
		return res, err
	}
	status, err := spareGit(ctx, q.Dir, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return res, err
	}
	if status != "" {
		res.Dirty = strings.Count(status, "\n") + 1
	}
	if res.Head == cmp.Or(q.Have, q.Base) {
		return res, nil
	}
	res.Problem = d.publishSpare(ctx, q, res.Head)
	if res.Problem == "" {
		res.Verified = res.Head
	}
	return res, nil
}

func (d *Daemon) publishSpare(ctx context.Context, q protocol.SpareRepoRequest, head string) string {
	if !d.mayAskRemote() {
		return say.T("这台设备不允许访问共享远端")
	}
	if _, err := spareGit(ctx, q.Dir, "merge-base", "--is-ancestor", cmp.Or(q.Have, q.Base), head); err != nil {
		return say.T("任务分支不能快进，未覆盖远端")
	}
	if why := sparePushProblem(ctx, q.Remote, q.Branch); why != "" {
		return why
	}
	// A worktree can change origin independently of the project's registration.
	url := "https://" + q.Remote + ".git"
	for _, args := range [][]string{{"remote", "get-url", "--all", "origin"}, {"remote", "get-url", "--push", "--all", "origin"}} {
		if target, err := spareGit(ctx, q.Dir, args...); err != nil || target != url {
			return say.T("读写远端与登记的仓库不一致")
		}
	}
	ref := "refs/heads/" + q.Branch
	before, err := spareGit(ctx, q.Dir, "ls-remote", "--symref", "origin", "HEAD", ref)
	if err != nil {
		return say.T("无法核对远端任务分支")
	}
	var current, def string
	for line := range strings.SplitSeq(before, "\n") {
		value, name, _ := strings.Cut(line, "\t")
		if name == "HEAD" && strings.HasPrefix(value, "ref: refs/heads/") {
			def = strings.TrimPrefix(value, "ref: ")
		}
		if name == ref {
			current = value
		}
	}
	if def == "" || def == ref {
		return say.T("不能推送默认分支或无法确认默认分支")
	}
	if current == head {
		return ""
	} // e.g. the previous acknowledgement was lost
	if current != q.Have {
		return say.T("远端任务分支与上次交接不一致，未覆盖远端")
	}
	if _, err := spareGit(ctx, q.Dir, "-c", "remote.origin.mirror=false", "push", "--no-follow-tags", "--recurse-submodules=no", "--", "origin", head+":"+ref); err != nil {
		return say.T("推送失败，请检查写入权限和分支保护")
	}
	after, err := spareGit(ctx, q.Dir, "ls-remote", "--exit-code", "--refs", "origin", ref)
	if err != nil || after != head+"\t"+ref {
		return say.T("远端回读与本地提交不一致，同步未确认")
	}
	return ""
}
