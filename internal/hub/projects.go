package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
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
		http.Error(w, "请在 Hub 本机打开项目", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodGet:
		projects, err := h.store.ListProjects(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, 200, projects)
	case http.MethodPost:
		var p store.Project
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&p) != nil {
			http.Error(w, "请检查项目内容", http.StatusBadRequest)
			return
		}
		if len(p.Folders) > 50 {
			http.Error(w, "每个项目最多关联 50 个目录", http.StatusBadRequest)
			return
		}
		// Never trust browser-reported paths, workdir IDs or repository types.
		for i, f := range p.Folders {
			dir, e := h.nodes.projectDir(r.Context(), f.NodeID, protocol.ProjectDirRequest{Path: strings.TrimSpace(f.Path), InspectOnly: true})
			if e != nil {
				http.Error(w, fmt.Sprintf("第 %d 个目录：%v", i+1, e), http.StatusBadRequest)
				return
			}
			p.Folders[i] = store.ProjectFolder{NodeID: f.NodeID, Path: dir.Path, VCS: dir.VCS, GitRoot: dir.GitRoot}
		}
		id, err := h.store.SaveProject(r.Context(), p)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.bus.Publish("project.updated", map[string]string{"id": id})
		writeJSON(w, 200, map[string]string{"id": id})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
func (h *Hub) changeMission(w http.ResponseWriter, r *http.Request, mid domain.MissionID) {
	if !h.ownerWorkspace(r) {
		http.Error(w, "请在 Hub 本机管理事项", http.StatusForbidden)
		return
	}
	var change store.MissionChange
	if json.NewDecoder(r.Body).Decode(&change) != nil {
		http.Error(w, "请检查事项内容", http.StatusBadRequest)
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
		http.Error(w, "请在 Hub 本机打开目录浏览", http.StatusForbidden)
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
		http.Error(w, "请先选择节点", http.StatusBadRequest)
		return
	}
	result, err := h.nodes.projectDir(r.Context(), q.NodeID, q.ProjectDirRequest)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
