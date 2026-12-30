package hub

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// A repository is eligible only when both the project registry and the
// device agree on the checkout, common Git directory and canonical identity.
type checkedRepository struct {
	folder   store.ProjectFolder
	project  string
	main     string
	snapshot string
	info     protocol.WorkdirInfo
}

func (a checkedRepository) overlaps(b checkedRepository) bool {
	x, y := a.folder, b.folder
	if x.RepositoryID == y.RepositoryID || strings.EqualFold(x.Remote, y.Remote) {
		return true
	}
	if x.NodeID != y.NodeID {
		return false
	}
	if x.WorkdirID != "" && x.WorkdirID == y.WorkdirID {
		return true
	}
	for _, one := range []string{x.Path, a.main} {
		for _, other := range []string{y.Path, b.main} {
			one, other := strings.ToLower(one), strings.ToLower(other)
			if isBelow(one, other) || isBelow(other, one) {
				return true
			}
		}
	}
	return false
}

type repositoryCheck struct {
	h        *Hub
	projects []store.Project
	verified map[store.ProjectFolder]checkedRepository
}

// A folder explicitly chosen on the page can stand for its unique project.
// A display-only filing choice or a repository name alone cannot bind a path.
func (c *repositoryCheck) resolve(ctx context.Context, work SendRequest) (checkedRepository, bool) {
	var empty checkedRepository
	dir := given(work.CWD)
	if dir == "" && work.ProjectID == "" || work.ProjectID != "" && work.FiledIn != "" && work.FiledIn != work.ProjectID {
		return empty, false
	}
	node := nodeNamed(ctx, c.h, work.NodeName)
	project := cmp.Or(work.ProjectID, work.FiledIn)
	var found checkedRepository
	for _, p := range c.projects {
		if project != "" && project != p.ID {
			continue
		}
		for _, f := range p.Folders {
			if dir != "" && dir != f.Path || node != "" && node != f.NodeID || !anyOf(work.Nodes).has(f.NodeID) {
				continue
			}
			// A local-only identity derives from a path. Require a canonical
			// origin too, so two copies cannot pass just because paths differ.
			if found.project != "" || f.RepositoryID == "" || f.Remote == "" || f.VCS != "git" || f.GitRoot != f.Path || !filepath.IsAbs(f.Path) {
				return empty, false
			}
			if dir == "" && len(p.Repositories) != 1 {
				return empty, false
			}
			if work.Repository != nil {
				if !slices.Contains(work.Repository.Nodes, f.NodeID) || !slices.ContainsFunc(p.Repositories, func(r store.RepositoryLink) bool {
					return r.ID == f.RepositoryID && (strings.EqualFold(r.Name, work.Repository.Name) || strings.EqualFold(r.Alias, work.Repository.Name))
				}) {
					return empty, false
				}
			}
			found = checkedRepository{folder: f, project: p.ID}
		}
	}
	f := found.folder
	if found.project == "" || len(work.ScopeRoots) > 0 && !slices.Equal(work.ScopeRoots, []string{f.Path}) {
		return empty, false
	}
	if known, ok := c.verified[f]; ok {
		found.main, found.info = known.main, known.info
		return found, true
	}
	inspection, err := c.h.nodes.projectDir(ctx, f.NodeID, protocol.ProjectDirRequest{Path: f.Path, InspectOnly: true})
	if err != nil || inspection.Limited || inspection.Identity == nil || inspection.Path != f.Path ||
		!protocol.IsWithinScopeRoots(f.Path, inspection.Roots) || !protocol.IsWithinScopeRoots(inspection.Identity.Main, inspection.Roots) ||
		folderAt(f.NodeID, inspection).RepositoryID != f.RepositoryID || inspection.Identity.Remote != f.Remote {
		return empty, false
	}
	info, err := c.h.nodes.workdirInfo(ctx, f.NodeID, f.Path)
	main := inspection.Identity.Main
	if err != nil || info.Exists == nil || !*info.Exists || info.Dir != f.Path || info.GitRoot != f.Path ||
		!filepath.IsAbs(main) || filepath.Clean(main) != main || info.Repository != filepath.Join(main, ".git") {
		return empty, false
	}
	found.main, found.info = main, info
	c.verified[f] = found
	return found, true
}

// The desk runs in its own session. Its explicit selection describes the
// work it is coordinating even when that session itself has no directory.
func (c *repositoryCheck) occupied(ctx context.Context, sess domain.Session) ([]checkedRepository, bool) {
	var out []checkedRepository
	if given(sess.CWD) == "" && slices.ContainsFunc(sess.ScopeRoots, func(root string) bool { return given(root) != "" }) {
		return nil, false
	}
	if given(sess.CWD) != "" {
		at, ok := c.resolve(ctx, SendRequest{CWD: sess.CWD, Nodes: []domain.NodeID{sess.NodeID}, ScopeRoots: sess.ScopeRoots})
		if !ok || len(sess.ScopeRoots) != 1 {
			return nil, false
		}
		out = append(out, at)
	}
	if sess.WorktreePath != "" && sess.WorktreePath != sess.CWD {
		// Only accept a known checkout of the same repository.
		at, ok := c.resolve(ctx, SendRequest{CWD: sess.WorktreePath, Nodes: []domain.NodeID{sess.NodeID}})
		if !ok || len(out) == 0 || at.folder.RepositoryID != out[0].folder.RepositoryID {
			return nil, false
		}
		out = append(out, at)
	}
	if isDesk(ctx, c.h, sess.ThreadID) {
		c.h.mu.Lock()
		picks := c.h.turnPrompt[sess.ID].workPicks
		c.h.mu.Unlock()
		work, err := workChoices(SendRequest{picks: picks})
		if err != nil {
			return nil, false
		}
		if given(work.CWD) != "" || work.ProjectID != "" || work.Repository != nil || len(work.ScopeRoots) > 0 {
			at, ok := c.resolve(ctx, work)
			if !ok {
				return nil, false
			}
			out = append(out, at)
		}
	}
	return out, len(out) > 0
}

// Check all currently claimed work, including children that have already
// left this queue. Unknown scopes are not evidence of independence.
func verifyRepositoryRead(ctx context.Context, h *Hub, work SendRequest, initial store.Followup, parent string) (*checkedRepository, string) {
	const unknown = "无法核实仓库身份、授权目录或执行范围"
	snapshot, err := h.store.ScopeSnapshot(ctx)
	if err != nil {
		return nil, unknown
	}
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil, unknown
	}
	c := repositoryCheck{h: h, projects: projects, verified: make(map[store.ProjectFolder]checkedRepository)}
	target, ok := c.resolve(ctx, work)
	if !ok {
		return nil, unknown
	}
	active, err := h.store.OpenDeliveries(ctx)
	if err != nil {
		return nil, unknown
	}
	var source string
	for _, d := range active {
		sess, err := h.store.GetSession(ctx, d.Item.SessionID)
		if err != nil || d.Item.Others || d.Item.StopAt != nil {
			return nil, unknown
		}
		used, ok := c.occupied(ctx, sess)
		if !ok {
			return nil, unknown
		}
		for _, at := range used {
			if target.overlaps(at) {
				return nil, "与在途任务共用仓库或工作区"
			}
			if d.Item.ID == parent {
				source = at.folder.RepositoryID
			}
		}
	}
	if source == "" {
		return nil, unknown
	}
	threads, err := h.store.WaitingThreads(ctx)
	if err != nil {
		return nil, unknown
	}
	for _, tid := range threads {
		words, err := h.store.Followups(ctx, tid)
		if err != nil {
			return nil, unknown
		}
		for _, f := range words {
			if f.ID == initial.ID || f.Status == store.FollowupUnsent {
				continue
			}
			said := unpack(f)
			w, err := workChoices(said)
			if err != nil || !ordinary(f, said) || said.ownerBinding != webOwner || f.Status != store.FollowupHeld {
				return nil, unknown
			}
			at, ok := c.resolve(ctx, w)
			if !ok {
				return nil, "其他排队消息的资源范围不明"
			}
			if target.overlaps(at) {
				return nil, "与排队消息共用仓库或工作区"
			}
		}
	}
	target.snapshot = snapshot
	return &target, fmt.Sprintf("已核对原仓 %s，另开项目 %s，目标仓 %s，节点 %s，范围限该仓，只读", source, target.project, target.folder.RepositoryID, target.folder.NodeID)
}
