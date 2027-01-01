package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

type repositoryChange struct {
	Node domain.NodeID
	protocol.RepositoryChange
}

// repositoryUse is what depends on a working directory in Alex itself.
type repositoryUse struct {
	Projects []string
	Talks    int
	Busy     bool
}

func liesIn(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func (h *Hub) repositoryUse(ctx context.Context, node domain.NodeID, path string) (use repositoryUse, err error) {
	if use.Busy, use.Talks, err = h.store.WorkAt(ctx, node, path); err != nil {
		return use, err
	}
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return use, err
	}
	hosted, err := h.store.HostedProjects(ctx)
	if err != nil {
		return use, err
	}
	add := func(name string, on domain.NodeID, dir string) {
		if on == node && liesIn(path, dir) && !slices.Contains(use.Projects, name) {
			use.Projects = append(use.Projects, name)
		}
	}
	for _, p := range projects {
		for _, f := range p.Folders {
			add(p.Name, f.NodeID, f.Path)
		}
	}
	for _, p := range hosted {
		add(p.Name, p.NodeID, p.Repository)
	}
	return use, nil
}

// changeRepository is the owner at work on a repository of one of his devices. The
// device has the last word on what it lets go of. No tool and no turn comes this way.
func (h *Hub) changeRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.ownerBrowserRequest(r) || !h.ownerWorkspace(r) {
		http.Error(w, say.T("仅限本人使用"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var in repositoryChange
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || in.Node == "" || in.Path == "" {
		http.Error(w, say.T("无效操作"), http.StatusBadRequest)
		return
	}
	// What was begun on the device is finished, also when he closes the page.
	ctx := context.WithoutCancel(r.Context())
	refuse := func(text string) { http.Error(w, text, http.StatusConflict) }
	s, err := h.repoState(ctx)
	if err != nil {
		http.Error(w, say.T("无法读取仓库清单"), http.StatusInternalServerError)
		return
	}
	if !slices.ContainsFunc(s.Nodes, func(n repositoryNode) bool {
		return n.Node == in.Node && slices.ContainsFunc(n.Data.Copies, func(c protocol.RepositoryIdentity) bool { return c.Path == in.Path && !c.DiscoveryOnly })
	}) {
		refuse(say.T("清单里没有这个目录，或者设备没有放开它，请重新扫描"))
		return
	}
	if !h.nodes.IsOnline(in.Node) {
		refuse(say.T("设备离线"))
		return
	}
	use, err := h.repositoryUse(ctx, in.Node, in.Path)
	if err != nil {
		http.Error(w, say.T("无法读取项目和对话"), http.StatusInternalServerError)
		return
	}
	looks := in.Do == protocol.RepositoryLook || in.Do == protocol.RepositoryBranches
	takesAway := in.Do == protocol.RepositoryDelete || in.Do == protocol.RepositoryMove
	switch {
	case looks:
	case use.Busy:
		refuse(say.T("有对话正在这里做事，等它做完或先停下它"))
		return
	case takesAway && len(use.Projects) > 0:
		refuse(say.T("项目「%s」在用这个目录，先从项目里移除它", strings.Join(use.Projects, say.T("、"))))
		return
	}
	raw, err := h.nodes.callRPC(ctx, in.Node, protocol.MethodRepositoryChange, in.RepositoryChange, 90*time.Second)
	var now protocol.RepositoryStanding
	if err == nil {
		err = json.Unmarshal(raw, &now)
	}
	if err != nil {
		refuse(failureReason(ctx, h, err))
		return
	}
	if !looks {
		if err = h.noteRepository(ctx, in, now.RepositoryIdentity); err != nil {
			http.Error(w, say.T("设备上已经做完，但清单没能更新，请重新扫描"), http.StatusInternalServerError)
			return
		}
	}
	now.Manifests = nil
	writeJSON(w, http.StatusOK, map[string]any{"Standing": now, "Use": use})
}

// noteRepository brings the last list up to what was just done, so that he need not scan again.
func (h *Hub) noteRepository(ctx context.Context, in repositoryChange, now protocol.RepositoryIdentity) error {
	h.scanMu.Lock()
	defer h.scanMu.Unlock()
	s, err := h.repoState(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(s.Nodes, func(n repositoryNode) bool { return n.Node == in.Node })
	if i < 0 {
		return nil
	}
	list := &s.Nodes[i].Data.Copies
	switch in.Do {
	case protocol.RepositoryDelete:
		*list = slices.DeleteFunc(*list, func(c protocol.RepositoryIdentity) bool { return liesIn(in.Path, c.Path) })
	case protocol.RepositoryMove:
		moved := func(path *string) {
			if rel, err := filepath.Rel(in.Path, *path); err == nil && filepath.IsLocal(rel) {
				*path = filepath.Join(now.Path, rel)
			}
		}
		for k := range *list {
			moved(&(*list)[k].Path)
			moved(&(*list)[k].Main)
		}
	default:
		for k, c := range *list {
			if c.Path == now.Path {
				now.Sessions = c.Sessions
				(*list)[k] = now
			}
		}
	}
	s.Revision++
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return h.store.SetSystemState(ctx, mapKey, string(b))
}
