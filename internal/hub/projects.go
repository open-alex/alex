package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

func (h *Hub) ownerWorkspace(r *http.Request) bool {
	if !localWeb(r) && !isWebOwner(r) {
		return false
	}
	actor, err := h.ResolveRequestPrincipal(r.Context(), r)
	return err == nil && actor.Role == RoleOwner
}
func (h *Hub) projectsHandler(w http.ResponseWriter, r *http.Request) {
	if !h.ownerWorkspace(r) {
		http.Error(w, say.T("请在本人网页打开项目"), http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodGet:
		projects, err := h.store.ListProjects(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if inv, err := h.repoState(r.Context()); err == nil {
			resolveRegisteredRepositories(inv, projects)
		}
		writeJSON(w, 200, projects)
	case http.MethodPost:
		var in struct {
			store.Project
			Edit        *store.Project `json:"edit"`
			RepoIDs     []string       `json:"repository_ids"`
			MapRevision int            `json:"map_revision"`
			Make        *newDir        `json:"make"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in) != nil {
			http.Error(w, say.T("请检查项目内容"), http.StatusBadRequest)
			return
		}
		// Keep the edit nested so an older Hub cannot mistake it for a full
		// project with an empty list of folders.
		p := &in.Project
		if in.Edit != nil {
			p = in.Edit
		}
		var prior store.Project
		if p.ID != "" {
			projects, err := h.store.ListProjects(r.Context())
			if err != nil {
				http.Error(w, say.T("项目读取失败"), http.StatusInternalServerError)
				return
			}
			for _, project := range projects {
				if project.ID == p.ID {
					prior = project
					break
				}
			}
		}
		toSort := prior.ID == "" || strings.TrimSpace(p.Name) != prior.Name || p.Description != prior.Description
		saved := func(ctx context.Context, id string) {
			h.bus.Publish("project.updated", map[string]string{"id": id})
			if toSort {
				startFiling(ctx, h, id)
			}
			writeJSON(w, 200, map[string]string{"id": id})
		}
		// A name or description change never contacts a device or replaces its bindings.
		if in.Edit != nil {
			id, err := h.store.EditProject(r.Context(), *p)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			saved(r.Context(), id)
			return
		}
		if !toSort && in.Make == nil && len(in.RepoIDs) == 0 && p.Revision != "" && p.Revision == prior.Revision {
			if reduced, ok := projectUnlink(r.Context(), h, prior, *p); ok {
				id, err := h.store.SaveProject(r.Context(), reduced)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				saved(r.Context(), id)
				return
			}
		}
		// Metadata-only links carry no directory grant. Only accept identities from
		// the current owner inventory or an unchanged reference on this project.
		allowed := map[string]store.RepositoryLink{}
		for _, v := range prior.Repositories {
			if v.MetadataOnly {
				allowed[v.ID] = v
			}
		}
		if len(in.RepoIDs) > 0 {
			h.scanMu.Lock()
			defer h.scanMu.Unlock()
			inv, e := h.repoState(r.Context())
			if e != nil || inv.Revision != in.MapRevision {
				http.Error(w, say.T("仓库清单已变化，请刷新后再选择"), http.StatusConflict)
				return
			}
			for _, g := range inv.groups() {
				if slices.Contains(in.RepoIDs, g.ID) && !slices.ContainsFunc(g.Locations, func(loc repoLocation) bool { return !loc.DiscoveryOnly }) {
					allowed[g.ID] = store.RepositoryLink{ID: g.ID, Name: g.Name, Remote: g.Remote, MetadataOnly: true}
				}
			}
			expanded, e := expandSelection(inv, in.RepoIDs, p.Folders)
			if e != nil {
				http.Error(w, e.Error(), http.StatusBadRequest)
				return
			}
			p.Folders = expanded
		}
		for i, v := range p.Repositories {
			original := allowed[v.ID]
			p.Repositories[i] = store.RepositoryLink{ID: v.ID, Alias: v.Alias, Primary: v.Primary, Reason: v.Reason, Name: original.Name, Remote: original.Remote, MetadataOnly: original.MetadataOnly}
		}
		for _, id := range in.RepoIDs {
			if v, ok := allowed[id]; ok && !slices.ContainsFunc(p.Repositories, func(r store.RepositoryLink) bool { return r.ID == id }) {
				p.Repositories = append(p.Repositories, v)
			}
		}
		if len(p.Folders) > 50 {
			http.Error(w, say.T("每个项目最多关联 50 个目录"), http.StatusBadRequest)
			return
		}
		// Never trust browser-reported paths, workdir IDs or repository types.
		for i, f := range p.Folders {
			dir, e := h.nodes.projectDir(r.Context(), f.NodeID, protocol.ProjectDirRequest{Path: strings.TrimSpace(f.Path), InspectOnly: true})
			if e != nil {
				http.Error(w, say.T("第 %d 个目录：%v", i+1, e), http.StatusBadRequest)
				return
			}
			verified := folderAt(f.NodeID, dir)
			if f.RepositoryID != "" && verified.RepositoryID != f.RepositoryID {
				http.Error(w, say.T("目录与选中仓库不再一致，请重新扫描"), http.StatusConflict)
				return
			}
			p.Folders[i] = verified
		}
		id, err := saveWithNewDir(r.Context(), h, *p, in.Make)
		if err != nil {
			http.Error(w, err.Error(), browseStatus(err))
			return
		}
		saved(r.Context(), id)
	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		h.missionMu.Lock()
		unused, err := unusedSetup(r.Context(), h, id)
		if err == nil {
			err = h.store.DeleteProject(r.Context(), id, unused...)
		}
		h.missionMu.Unlock()
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, say.T("这个项目已经不在了，请刷新页面"), http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		projectGone(r.Context(), h, id)
		h.bus.Publish("project.deleted", map[string]string{"id": id})
		writeJSON(w, 200, map[string]string{"id": id})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// Removing whole repositories grants no new access. Match the exact view from
// GET (including older checkouts identified by a scan), then save only the
// retained stored folders. A stale path on another device need not be inspected.
func projectUnlink(ctx context.Context, h *Hub, prior, next store.Project) (store.Project, bool) {
	view := prior
	if slices.ContainsFunc(prior.Folders, func(f store.ProjectFolder) bool {
		return f.RepositoryID == "" && f.VCS == "git" && f.GitRoot == f.Path
	}) {
		inv, err := h.repoState(ctx)
		if err != nil {
			return store.Project{}, false
		}
		projects := []store.Project{prior}
		resolveRegisteredRepositories(inv, projects)
		view = projects[0]
	}
	if len(next.Repositories) >= len(view.Repositories) {
		return store.Project{}, false
	}
	kept := make(map[string]bool)
	for _, link := range next.Repositories {
		kept[link.ID] = true
	}
	drop := func(r store.RepositoryLink) bool { return !kept[r.ID] }
	links := slices.DeleteFunc(slices.Clone(view.Repositories), drop)
	// As in the project editor, the first remaining location can take over
	// when the previous default is removed.
	if !slices.Equal(links, next.Repositories) && len(links) > 0 && !slices.ContainsFunc(links, func(r store.RepositoryLink) bool { return r.Primary }) {
		first := links[0].ID
		if len(next.Folders) > 0 {
			first = next.Folders[0].RepositoryID
		}
		for i := range links {
			links[i].Primary = links[i].ID == first
		}
	}
	if !slices.Equal(links, next.Repositories) {
		return store.Project{}, false
	}
	folders := make([]store.ProjectFolder, 0, len(next.Folders))
	for i, f := range view.Folders {
		if f.RepositoryID != "" && !kept[f.RepositoryID] {
			continue
		}
		if len(folders) >= len(next.Folders) || next.Folders[len(folders)] != f {
			return store.Project{}, false
		}
		folders = append(folders, prior.Folders[i])
	}
	if len(folders) != len(next.Folders) {
		return store.Project{}, false
	}
	prior.Folders = folders
	prior.Repositories = slices.DeleteFunc(prior.Repositories, drop)
	for i, r := range prior.Repositories {
		prior.Repositories[i].Primary = slices.ContainsFunc(links, func(v store.RepositoryLink) bool { return v.ID == r.ID && v.Primary })
	}
	return prior, true
}

// unusedSetup is what came with the project for its first conversation, if nothing was ever
// asked for in it. Without the project it stands for nothing.
func unusedSetup(ctx context.Context, h *Hub, project string) (unused []domain.MissionID, err error) {
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		if p.ID != project {
			continue
		}
		for _, mid := range p.MissionIDs {
			m, _, err := h.store.GetMission(ctx, mid)
			if err != nil {
				return nil, err
			}
			if m.Status != domain.MissionActive || m.CurrentRevisionNo != 1 || !say.Is(m.Ledger.Objective, projectSetupGoal) {
				continue
			}
			c, err := h.store.Control(ctx, mid)
			if err != nil {
				return nil, err
			}
			box, err := h.store.MissionMailboxProgress(ctx, m)
			if err != nil {
				return nil, err
			}
			if c.Phase == "" && cmp.Or(box.Running, box.Queued, box.Latest, box.Review) == nil {
				unused = append(unused, mid)
			}
		}
	}
	return unused, nil
}

// mergeProjects puts one project into another one. What runs keeps its session, see DeleteProject.
func mergeProjects(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) {
			http.Error(w, say.T("请在本人网页打开项目"), http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var in struct{ From, Into string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in) != nil || in.From == "" || in.Into == "" {
			http.Error(w, say.T("请选另一个项目"), http.StatusBadRequest)
			return
		}
		h.missionMu.Lock()
		err := h.store.MergeProject(r.Context(), in.From, in.Into)
		h.missionMu.Unlock()
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, say.T("这个项目已经不在了，请刷新页面"), http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		projectGone(r.Context(), h, in.From)
		h.bus.Publish("project.deleted", map[string]string{"id": in.From, "into": in.Into})
		writeJSON(w, http.StatusOK, map[string]string{"id": in.Into})
	}
}

func (h *Hub) changeMission(w http.ResponseWriter, r *http.Request, mid domain.MissionID) {
	if !h.ownerWorkspace(r) {
		http.Error(w, say.T("请在本人网页管理事项"), http.StatusForbidden)
		return
	}
	var change store.MissionChange
	if json.NewDecoder(r.Body).Decode(&change) != nil {
		http.Error(w, say.T("请检查事项内容"), http.StatusBadRequest)
		return
	}
	h.missionMu.Lock()
	err := h.store.ChangeMission(r.Context(), mid, change)
	h.missionMu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	result := map[string]any{"mission_id": mid}
	h.bus.Publish("mission.updated", result)
	writeJSON(w, 200, result)
}

func (h *Hub) browseProject(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.ownerWorkspace(r) {
		http.Error(w, say.T("请在本人网页浏览目录"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var q struct {
		NodeID domain.NodeID `json:"node_id"`
		protocol.ProjectDirRequest
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&q) != nil || q.NodeID == "" {
		http.Error(w, say.T("请先选择设备"), http.StatusBadRequest)
		return
	}
	// An executor on this machine gets as far as the page does. What a device
	// opens is for the owner to say.
	if q.Make || q.Undo { // only along with a project
		http.Error(w, say.T("目录只在保存项目时建"), http.StatusBadRequest)
		return
	}
	if q.Everything != nil && !byHisHand(h, r) {
		http.Error(w, say.T("放开或收回设备的目录，只能由本人在网页上操作"), http.StatusForbidden)
		return
	}
	result, err := h.nodes.projectDir(r.Context(), q.NodeID, q.ProjectDirRequest)
	if err != nil {
		http.Error(w, err.Error(), browseStatus(err))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// browseStatus tells the page what it can offer: to open the directories of the device,
// or to take the directory as it is.
func browseStatus(err error) int {
	if _, ok := errors.AsType[notOpenedError](err); ok {
		return http.StatusUnprocessableEntity
	}
	if _, ok := errors.AsType[occupiedError](err); ok {
		return http.StatusPreconditionFailed
	}
	return http.StatusBadRequest
}

// newDir is a directory that is made along with a project.
type newDir struct {
	NodeID domain.NodeID `json:"node_id"`
	Path   string        `json:"path"`
	Git    bool          `json:"git"`
	Reuse  bool          `json:"reuse"` // there is something in it, and he wants it all the same
}

// saveWithNewDir saves a project, with a directory made for it if one is asked for. That
// comes last, when all else has been checked, and does not outlive a project that could
// not be saved.
func saveWithNewDir(ctx context.Context, h *Hub, p store.Project, at *newDir) (string, error) {
	if at == nil {
		return h.store.SaveProject(ctx, p)
	}
	all, err := h.store.ListProjects(ctx)
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return "", say.Errorf("请填写项目名称")
	}
	if slices.ContainsFunc(all, func(o store.Project) bool { return o.Name == name && o.ID != p.ID }) {
		return "", say.Errorf("项目名称已存在")
	}
	dir, err := h.nodes.projectDir(ctx, at.NodeID, protocol.ProjectDirRequest{Path: strings.TrimSpace(at.Path), Make: true, Git: at.Git, Reuse: at.Reuse})
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(p.Folders, func(f store.ProjectFolder) bool { return f.NodeID == at.NodeID && f.Path == dir.Path }) {
		p.Folders = append(p.Folders, folderAt(at.NodeID, dir))
	}
	id, err := h.store.SaveProject(ctx, p)
	if err != nil && dir.Made {
		// It has its own time: the request may be what ran out.
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
		defer cancel()
		_, _ = h.nodes.projectDir(undo, at.NodeID, protocol.ProjectDirRequest{Path: dir.Path, Undo: true})
	}
	return id, err
}

// folderAt is a directory as its device found it.
func folderAt(node domain.NodeID, dir protocol.ProjectDirResult) store.ProjectFolder {
	f := store.ProjectFolder{NodeID: node, Path: dir.Path, VCS: dir.VCS, GitRoot: dir.GitRoot}
	if dir.Identity != nil && dir.VCS == "git" && dir.GitRoot == dir.Path && dir.Identity.Path == dir.Path && !dir.Identity.DiscoveryOnly {
		f.RepositoryID = repoIdentity(node, *dir.Identity)
		f.Remote = dir.Identity.Remote
	}
	return f
}

// A choice is a logical repository ID. Resolve physical locations from the
// owner's inventory and then inspect every selected path at save time. Of the copies
// that a device has, one is where the work is done.
func expandSelection(inv repositoryState, ids []string, manual []store.ProjectFolder) ([]store.ProjectFolder, error) {
	if len(ids) > 50 {
		return nil, say.Errorf("一次最多选择 50 个仓库")
	}
	groups := inv.groups()
	out := append([]store.ProjectFolder(nil), manual...)
	for i, id := range ids {
		if slices.Contains(ids[:i], id) {
			return nil, say.Errorf("请勿重复选择仓库")
		}
		count := 0
		for _, g := range groups {
			if g.ID != id {
				continue
			}
			count += len(g.Locations)
			for _, loc := range onePerDevice(g.Locations) {
				idx := slices.IndexFunc(out, func(f store.ProjectFolder) bool { return f.NodeID == loc.Node && f.Path == loc.Path })
				if idx >= 0 {
					out[idx].RepositoryID = id
					continue
				}
				if slices.ContainsFunc(out, func(f store.ProjectFolder) bool { return f.NodeID == loc.Node && f.RepositoryID == id }) {
					continue // he chose another copy there
				}
				out = append(out, store.ProjectFolder{RepositoryID: id, NodeID: loc.Node, Path: loc.Path})
				if len(out) > 50 {
					return nil, say.Errorf("每个项目最多关联 50 个目录")
				}
			}
		}
		if count == 0 {
			return nil, say.Errorf("仓库已移除或仅可查看，请核对设备目录授权")
		}
	}
	return out, nil
}
