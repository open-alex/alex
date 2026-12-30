package hub

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const maxReleaseRenewals = 3

func (q waitRequest) releaseWait() bool { return q.Kind == waitRelease || q.Kind == "git" }

// Compare full refs. A local branch can have the same label as a remote one.
func commitBranch(name, fallback string) string {
	if strings.HasPrefix(name, "refs/") {
		return name
	}
	prefix := "refs/heads/"
	if name == "origin" || strings.HasPrefix(name, "origin/") {
		prefix = "refs/remotes/origin/"
		name = strings.TrimPrefix(strings.TrimPrefix(name, "origin"), "/")
	}
	if branch := cmp.Or(name, fallback); branch != "" {
		return prefix + branch
	}
	return ""
}

func (q waitRequest) releaseRenewalNote() string {
	if !q.releaseWait() {
		return ""
	}
	if q.AnswerOnly || q.Permission == domain.PermPlan {
		return "只读轮次不能续登上线等待。"
	}
	target := "原发布记录中的 until=release"
	if q.Kind == "git" {
		target = "原仓库的 until=commit，branch=" + q.Branch
	}
	if q.Nth > maxReleaseRenewals {
		return "同一批上线（" + target + "）已到续登上限，要继续得本人再说一声。"
	}
	return fmt.Sprintf("本人要求跟进同一批上线时，每次唤醒仅可用 %s 的 wait 续登一次（%s），连续最多 %d 次。commit 和 then 都写上接下来要等的提交号，权限、answer_only 和副本限制沿用原登记。计划模式不能续登。", ownerRequestTool, target, maxReleaseRenewals)
}

// Check the scope before looking up the per-turn receipt, even on retries.
func (c *ownerCall) checkReleaseRenewal(ctx context.Context, q waitRequest) error {
	if q.Thread != c.th.ID || q.forMission == "" || q.forMission != c.th.MissionID ||
		q.AnswerOnly || q.Permission == "" || least(q.Permission, c.sess.PermissionMode) == domain.PermPlan {
		return errNotOwner
	}
	if q.Nth > maxReleaseRenewals {
		return say.Errorf("这件事已经连着自动登记了 %d 次。要继续得本人再说一声，请现在问他还要不要。", maxReleaseRenewals)
	}
	a := c.q
	if a.AnswerOnly != q.AnswerOnly || a.InCopy != nil && *a.InCopy != q.InCopy ||
		a.Mission != "" || a.Thread != "" || a.Goal != "" || len(a.Milestones) != 0 || a.Times != 0 ||
		!c.sameReleaseTarget(ctx, q) {
		return say.Errorf("没有登记。只能按原权限和范围续等同一批上线。")
	}
	commit := strings.TrimSpace(a.Commit)
	if !gitObject.MatchString(commit) || !strings.Contains(strings.ToLower(a.Then), strings.ToLower(commit)) {
		return say.Errorf("没有登记。请在 commit 和 then 里写明同一个提交号，至少 7 位。")
	}
	return nil
}

func (c *ownerCall) sameReleaseTarget(ctx context.Context, q waitRequest) bool {
	a := c.q
	switch q.Kind {
	case waitRelease:
		return a.Until == "release" && a.Branch == "" && a.Directory == "" && q.Board != ""
	case "git":
		if a.Until != "commit" || q.Node == "" || q.Node != c.sess.NodeID || q.Repository == "" ||
			a.Directory != "" && a.Directory != q.Repository {
			return false
		}
		if a.Branch == "" {
			return true // keep the stored ref even if the project's default changed
		}
		var fallback string
		if a.Branch == "origin" || a.Branch == "origin/" {
			project, _, err := c.project(ctx, true)
			if err != nil {
				return false
			}
			fallback = project.Branch
		}
		return commitBranch(a.Branch, fallback) == q.Branch
	}
	return false
}

// Start with the saved scope. Only the commit and the instructions for checking
// it can change. Never search a new directory or another publisher on a wake.
func (c *ownerCall) renewRelease(ctx context.Context, q waitRequest) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	if c.th.MissionID != q.forMission {
		return none, errNotOwner
	}
	q.Commit, q.Subject, q.Instruction = strings.TrimSpace(c.q.Commit), "", strings.TrimSpace(c.q.Then)
	q.Permission = least(q.Permission, c.sess.PermissionMode)
	q.Proved = q.Proved && c.turn.Proved
	q.Nth, q.Deadline = max(q.Nth, 1)+1, time.Time{}
	switch q.Kind {
	case waitRelease:
		board, ok := readBoard(c.h.cfg.HomeDir, q.Board)
		it, found := board.find(q.Commit)
		if !ok || !found {
			return none, say.Errorf("没有登记：原发布记录里没有这个提交。")
		}
		q.Subject = plainLabel(it.Title, 95)
	case "git":
		repo := q.Repository
		if err := findCommit(ctx, c.h, &q, c.sess, repo, store.HostedProject{}); err != nil {
			return none, err
		}
		if q.Repository != repo {
			return none, errNotOwner
		}
	default:
		return none, errNotOwner
	}
	receipt, err := c.h.registerWait(ctx, c.th.MissionID, q)
	if err != nil {
		return none, err
	}
	return c.waiting(ctx, receipt, q)
}
