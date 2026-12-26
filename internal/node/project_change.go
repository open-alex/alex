package node

import (
	"context"

	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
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
	index, err := gitDir{root: repo}.indexTree(ctx)
	return &protocol.ProjectChange{Repository: repo, Base: head, Before: before, Branch: currentBranch(ctx, repo), DirtyStart: err != nil || before != base || index != base}, nil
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

// endPayload adds to the news of an ending what the turn did to the checkout,
// however it ended. If it cannot tell, the Hub asks later, or the next turn of the
// conversation says it as well.
func (d *Daemon) endPayload(ctx context.Context, sid domain.SessionID, out map[string]any) map[string]any {
	o := d.observed(sid)
	if o == nil {
		return out
	}
	limit, cancel := context.WithTimeout(ctx, changesTime)
	defer cancel()
	r, err := o.report(limit, string(sid))
	if err != nil {
		Log.Printf("cannot tell what %s changed: %v", sid, err)
		out["project_error"] = inGitsWords(err)
		return out
	}
	if err := d.journal.told(ctx, sid); err != nil {
		Log.Printf("the next turn of %s will tell once more what this one changed: %v", sid, err)
	}
	if head, e := rev(ctx, o.Repository, "HEAD"); e != nil || head != o.Base || currentBranch(ctx, o.Repository) != o.Branch {
		r.Change.Conflict = say.T("执行期间分支或提交已变化，请先核对实际产出")
	}
	out["project_change"] = r.Change
	if r.Files != nil {
		out["project_files"] = r.Files
	}
	return out
}

// unmoved tells whether what a job is about still is what the Hub was told of. If
// not, it has to look again before anything is checked or committed. Whatever else
// changes in the checkout meanwhile is none of its business, and neither is what turns of
// other conversations have made of its files since, as far as the Hub knows of it.
func unmoved(ctx context.Context, q protocol.ProjectJob) error {
	c := q.Change
	head, err := rev(ctx, c.Repository, "HEAD")
	if err != nil || head != c.Base || currentBranch(ctx, c.Repository) != c.Branch {
		return say.Errorf("项目分支或 HEAD 已变化")
	}
	now, err := captureTree(ctx, c.Repository, q.ID)
	if err == nil && now != c.After && len(q.Paths) > 0 {
		var moved []Change
		moved, err = changesOf(ctx, gitDir{root: c.Repository}, c.After, now, own(q))
		if !slices.ContainsFunc(moved, func(f Change) bool { return contentOf(f.Is) != q.Over[f.Path] }) {
			now = c.After
		}
	}
	if err != nil || now != c.After {
		return say.Errorf("提交检查前发现工作区已变化，保留现有改动")
	}
	return nil
}

// Tools give these names to files that hold a credential. Code and notes about
// credentials are called other things, and nothing gets a refused file committed.
var (
	credentialFile = regexp.MustCompile(`^(\.env.*|.*\.(env|pem|key|p12|pfx|ppk|kdbx)|credentials(\.json|\.csv)?|client_secret.*\.json|id_(rsa|dsa|ecdsa|ed25519))$`)
	sampleEnv      = regexp.MustCompile(`^((.*[._-])?(example|sample|template)\.env|\.env(\..+)?\.(example|sample|template))$`)
)

// Private tells by its name whether a file may hold a credential or is an executor's
// own setting. It is neither committed nor sent to the owner without his word.
func Private(path string) bool {
	file := strings.ToLower(filepath.Base(path))
	return credentialFile.MatchString(file) && !sampleEnv.MatchString(file) || file == ".gitmodules" || strings.HasPrefix(path, ".codex/") || strings.HasPrefix(path, ".claude/")
}

// needsWord holds a job back until the owner has agreed to what it would do to
// his files. A model cannot silently add credential material, submodules or a new
// symlink. An ordinary file that it deletes is still in the history, and undoing the
// turn brings it back, so nobody is asked.
func needsWord(ctx context.Context, q protocol.ProjectJob, tree string) *protocol.ProjectResult {
	c, g := q.Change, gitDir{root: q.Change.Repository}
	refuse := func(why string, ask ...string) *protocol.ProjectResult {
		r := reviewJob(why)
		r.Ask = ask
		return &r
	}
	list, err := g.changed(ctx, c.Base+"^{tree}", tree)
	if err != nil {
		return refuse(say.T("无法核对改动类型"))
	}
	var secret, links, inside []string
	for _, d := range list {
		switch {
		case Private(d.Path):
			secret = append(secret, d.Path)
		case slices.Contains(q.Agreed, d.Path):
		case d.Is.Mode == link:
			links = append(links, d.Path)
		case d.Is.Mode == gitlink, d.Was.Mode == link, d.Was.Mode == gitlink:
			inside = append(inside, d.Path)
		}
	}
	if len(secret) > 0 {
		return refuse(say.T("%s 可能是凭据或执行器自己的设置，不会自动提交。把它移走、加进 .gitignore 或者改回去，再重新检查", strings.Join(secret[:min(5, len(secret))], say.T("、"))))
	}
	if ask := slices.Concat(links, inside); len(ask) > 0 {
		var said []string
		for _, one := range []struct {
			zh    string
			files []string
		}{{say.Later("%s 是个链接，不是普通文件"), links}, {say.Later("%s 原来或现在是链接、子仓库"), inside}} {
			if len(one.files) > 0 {
				said = append(said, say.T(one.zh, someFiles(one.files)))
			}
		}
		r := refuse(strings.Join(said, say.T("；")), ask...)
		r.Named = true
		return r
	}
	index, err := g.indexTree(ctx)
	if err != nil {
		return refuse(say.T("暂存区里有还没解决的冲突，或者读不出来。解决以后再检查"))
	}
	half, err := halfStaged(ctx, g, c.Base, index, c.After)
	if half = slices.DeleteFunc(half, func(p string) bool {
		return slices.Contains(q.Agreed, p) || len(q.Paths) > 0 && !slices.Contains(q.Paths, p)
	}); err != nil || len(half) > 0 {
		return refuse(say.T("有文件只暂存了一部分"), half...)
	}
	return nil
}
