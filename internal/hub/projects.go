package hub

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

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
			RepoIDs     []string `json:"repository_ids"`
			MapRevision int      `json:"map_revision"`
		}
		p := &in.Project
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in) != nil {
			http.Error(w, say.T("请检查项目内容"), http.StatusBadRequest)
			return
		}
		// Metadata-only links carry no directory grant. Only accept identities from
		// the current owner inventory or an unchanged reference on this project.
		allowed := map[string]store.RepositoryLink{}
		toSort := true // it is new, or called or described otherwise than before
		if p.ID != "" {
			projects, err := h.store.ListProjects(r.Context())
			if err != nil {
				http.Error(w, say.T("项目读取失败"), http.StatusInternalServerError)
				return
			}
			for _, prior := range projects {
				if prior.ID == p.ID {
					toSort = strings.TrimSpace(p.Name) != prior.Name || p.Description != prior.Description
					for _, v := range prior.Repositories {
						if v.MetadataOnly {
							allowed[v.ID] = v
						}
					}
				}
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
			verified := store.ProjectFolder{NodeID: f.NodeID, Path: dir.Path, VCS: dir.VCS, GitRoot: dir.GitRoot}
			if dir.Identity != nil && dir.VCS == "git" && dir.GitRoot == dir.Path && dir.Identity.Path == dir.Path && !dir.Identity.DiscoveryOnly {
				verified.RepositoryID = repoIdentity(f.NodeID, *dir.Identity)
				verified.Remote = dir.Identity.Remote
			}
			if f.RepositoryID != "" && verified.RepositoryID != f.RepositoryID {
				http.Error(w, say.T("目录与选中仓库不再一致，请重新扫描"), http.StatusConflict)
				return
			}
			p.Folders[i] = verified
		}
		id, err := h.store.SaveProject(r.Context(), *p)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.bus.Publish("project.updated", map[string]string{"id": id})
		if toSort {
			startFiling(r.Context(), h, id)
		}
		writeJSON(w, 200, map[string]string{"id": id})
	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		h.missionMu.Lock()
		err := h.store.DeleteProject(r.Context(), id)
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
	if q.Everything != nil && !byHisHand(h, r) {
		http.Error(w, say.T("放开或收回设备的目录，只能由本人在网页上操作"), http.StatusForbidden)
		return
	}
	result, err := h.nodes.projectDir(r.Context(), q.NodeID, q.ProjectDirRequest)
	if err != nil {
		status := http.StatusBadRequest
		if _, ok := errors.AsType[notOpenedError](err); ok {
			status = http.StatusUnprocessableEntity // the page offers to open it
		}
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// A choice is a logical repository ID. Resolve physical locations from the
// owner's inventory and then inspect every selected path at save time.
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
			for _, loc := range g.Locations {
				if loc.DiscoveryOnly {
					count++
					continue
				}
				count++
				idx := slices.IndexFunc(out, func(f store.ProjectFolder) bool { return f.NodeID == loc.Node && f.Path == loc.Path })
				if idx >= 0 {
					out[idx].RepositoryID = id
					continue
				}
				out = append(out, store.ProjectFolder{RepositoryID: id, NodeID: loc.Node, Path: loc.Path})
				if len(out) > 50 {
					return nil, say.Errorf("所选副本超过 50 个工作目录")
				}
			}
		}
		if count == 0 {
			return nil, say.Errorf("仓库已移除或仅可查看，请核对设备目录授权")
		}
	}
	return out, nil
}
