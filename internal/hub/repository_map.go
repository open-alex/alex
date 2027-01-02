package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

const mapKey = "repository-inventory-v1"

type repositoryNode struct {
	Node domain.NodeID
	Name string
	Data protocol.RepositoryInventory
}
type repoLocation struct {
	Node domain.NodeID
	Name string
	protocol.RepositoryIdentity
}
type repoGroup struct {
	ID, Name, Remote string
	Locations        []repoLocation
	Sessions         int
}
type repositoryState struct {
	SourceScope            string // set by an earlier version, which asked about single sources
	Revision               int
	At                     time.Time
	Automatic, UseSessions bool
	Nodes                  []repositoryNode
}
type mapRequest struct {
	Later                      bool // for scan: answer at once, the devices are looked through without the page
	DiscoveryOnce              bool
	Action                     string
	Revision                   int
	Nodes                      []domain.NodeID
	Repos                      []string
	Project, Name, Description string
	Automatic, UseSessions     bool
}

func (h *Hub) repoState(ctx context.Context) (repositoryState, error) {
	var s repositoryState
	raw, e := h.store.GetSystemState(ctx, mapKey)
	if errors.Is(e, sql.ErrNoRows) {
		return s, nil
	}
	if e != nil {
		return s, e
	}
	e = json.Unmarshal([]byte(raw), &s)
	// That was a narrower yes than the switch of today, so he is asked again.
	if s.SourceScope != "" {
		s.UseSessions, s.SourceScope = false, ""
	}
	return s, e
}
func repoIdentity(n domain.NodeID, c protocol.RepositoryIdentity) string {
	return c.ID(n)
}
func (s repositoryState) groups() []repoGroup {
	found := map[string]int{}
	var list []repoGroup
	for _, row := range s.Nodes {
		for _, c := range row.Data.Copies {
			id := repoIdentity(row.Node, c)
			i, ok := found[id]
			if !ok {
				name := filepath.Base(c.Path)
				if c.Remote != "" {
					name = filepath.Base(c.Remote)
				}
				i = len(list)
				found[id] = i
				list = append(list, repoGroup{ID: id, Name: name, Remote: c.Remote})
			}
			g := &list[i]
			g.Locations = append(g.Locations, repoLocation{row.Node, row.Name, c})
			g.Sessions += c.Sessions
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Sessions != list[j].Sessions {
			return list[i].Sessions > list[j].Sessions
		}
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].ID < list[j].ID
	})
	return list
}
func (h *Hub) loadRepositoryNode(ctx context.Context, id domain.NodeID, dirs []protocol.SessionDirs) repositoryNode {
	row := repositoryNode{Node: id}
	n, e := h.store.GetNode(ctx, id)
	if e != nil {
		row.Data.Problem = say.T("设备已移除")
		return row
	}
	row.Name = n.Name
	if !h.nodes.IsOnline(id) {
		row.Data.Problem = say.T("设备离线")
		return row
	}
	raw, e := h.nodes.callRPC(ctx, id, protocol.MethodRepositoryMap, dirs, 85*time.Second)
	if e != nil || json.Unmarshal(raw, &row.Data) != nil || len(row.Data.Copies) > 5000 {
		why := say.T("未获得设备回执")
		if errors.Is(e, errNoReply) {
			why = say.T("设备没来得及答复，请稍后再扫一次")
		}
		row.Data = protocol.RepositoryInventory{Problem: reasonOr(e, why)}
		return row
	}
	for _, v := range row.Data.Copies {
		if !filepath.IsAbs(v.Path) || !filepath.IsAbs(v.Main) || filepath.Clean(v.Path) != v.Path || filepath.Clean(v.Main) != v.Main || strings.ContainsAny(v.Remote, "@?#\\\n\r") || len(v.Remote) > 512 {
			row.Data = protocol.RepositoryInventory{Problem: say.T("仓库元数据无效")}
			break
		}
	}
	return row
}

// sessionDirs is what the owner agreed to with the switch in the scan dialog.
func (s repositoryState) sessionDirs(once bool) []protocol.SessionDirs {
	if !s.UseSessions {
		return nil
	}
	return []protocol.SessionDirs{{Days: 90, DiscoveryOnce: once}}
}

func (h *Hub) discover(ctx context.Context, s repositoryState, nodes []domain.NodeID, once bool) (repositoryState, error) {
	if len(nodes) == 0 || len(nodes) > 32 {
		return s, say.Errorf("请选择 1 至 32 个设备")
	}
	list := make([]repositoryNode, len(nodes))
	var wg sync.WaitGroup
	pool := make(chan struct{}, 6)
	for i, id := range nodes {
		if slices.Contains(nodes[:i], id) {
			wg.Wait()
			return s, say.Errorf("重复选择设备")
		}
		wg.Go(func() {
			pool <- struct{}{}
			defer func() { <-pool }()
			list[i] = h.loadRepositoryNode(ctx, id, s.sessionDirs(once))
			// Nothing was read, so the last list still stands.
			if k := slices.IndexFunc(s.Nodes, func(r repositoryNode) bool { return r.Node == id }); k >= 0 && list[i].Name != "" && list[i].Data.Problem != "" && len(list[i].Data.Copies) == 0 {
				list[i].Data.Copies = s.Nodes[k].Data.Copies
			}
		})
	}
	wg.Wait()
	// A device he did not pick this time keeps what was found on it before.
	kept := make([]repositoryNode, 0, len(s.Nodes)+len(list))
	for _, row := range s.Nodes {
		if i := slices.IndexFunc(list, func(r repositoryNode) bool { return r.Node == row.Node }); i >= 0 {
			kept = append(kept, list[i])
			list = slices.Delete(list, i, i+1)
			continue
		}
		_, err := h.store.GetNode(ctx, row.Node)
		switch {
		case err == nil:
			kept = append(kept, row)
		case !errors.Is(err, sql.ErrNoRows):
			return s, err
		}
	}
	s.At = h.now()
	s.Nodes = append(kept, list...)
	return s, nil
}
func (h *Hub) linkRepositories(ctx context.Context, s repositoryState, in mapRequest) (string, error) {
	if len(in.Repos) == 0 || len(in.Repos) > 50 {
		return "", say.Errorf("请选择仓库")
	}
	invalid := say.Errorf("仓库或绑定已变化，请重新扫描后核对")
	need := map[domain.NodeID][]repoLocation{}
	found := 0
	for _, g := range s.groups() {
		if !slices.Contains(in.Repos, g.ID) {
			continue
		}
		if !slices.ContainsFunc(g.Locations, func(c repoLocation) bool { return !c.DiscoveryOnly }) {
			return "", say.Errorf("仅发现的仓库需要设备项目目录授权才能关联")
		}
		found++
		for _, c := range onePerDevice(g.Locations) {
			need[c.Node] = append(need[c.Node], c)
		}
	}
	if found != len(in.Repos) {
		return "", invalid
	}
	var folders []store.ProjectFolder
	for n, repos := range need {
		// Revalidate authorization, identity and worktree relationships immediately
		// before committing. Never accept a client-provided directory or remote.
		row := h.loadRepositoryNode(ctx, n, s.sessionDirs(false))
		if row.Data.Problem != "" {
			return "", errors.New(row.Data.Problem)
		}
		for _, v := range repos {
			if !slices.ContainsFunc(row.Data.Copies, func(c protocol.RepositoryIdentity) bool {
				return !c.DiscoveryOnly && c.Path == v.Path && c.Remote == v.Remote && c.Main == v.Main
			}) {
				return "", invalid
			}
			folders = append(folders, store.ProjectFolder{NodeID: n, Path: v.Path, VCS: "git", GitRoot: v.Path, RepositoryID: repoIdentity(n, v.RepositoryIdentity), Remote: v.Remote})
		}
	}
	sort.Slice(folders, func(i, j int) bool {
		if folders[i].NodeID == folders[j].NodeID {
			return folders[i].Path < folders[j].Path
		}
		return folders[i].NodeID < folders[j].NodeID
	})
	h.scanMu.Lock()
	defer h.scanMu.Unlock()
	current, e := h.repoState(ctx)
	if e != nil || current.Revision != s.Revision {
		return "", invalid
	}
	return h.store.LinkRepositoryFolders(ctx, in.Project, in.Name, folders)
}

// listMovedError is about a list that somebody else changed in the meantime.
type listMovedError struct{}

func (listMovedError) Error() string { return say.T("其他页面已更新仓库，请刷新") }

func (h *Hub) saveRepoState(ctx context.Context, s *repositoryState) error {
	h.scanMu.Lock()
	defer h.scanMu.Unlock()
	old, e := h.repoState(ctx)
	if e != nil {
		return say.Errorf("无法读取仓库清单")
	}
	if old.Revision != s.Revision {
		return listMovedError{}
	}
	s.Revision++
	b, e := json.Marshal(s)
	if e != nil || len(b) > 12<<20 {
		return say.Errorf("结果过大，请减少所选设备")
	}
	return h.store.SetSystemState(ctx, mapKey, string(b))
}
func (h *Hub) repositoryMapHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.ownerBrowserRequest(r) || !h.ownerWorkspace(r) {
		http.Error(w, say.T("仅限本人使用"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	s, e := h.repoState(ctx)
	if e != nil {
		http.Error(w, say.T("无法读取仓库清单"), 500)
		return
	}
	begun := false
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var in mapRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || in.Revision != s.Revision {
			http.Error(w, say.T("请刷新后重试"), http.StatusConflict)
			return
		}
		switch in.Action {
		case "suggest":
			projects, err := h.store.ListProjects(ctx)
			if err != nil {
				http.Error(w, say.T("项目读取失败"), 500)
				return
			}
			cards := repositoryCards(s, projects)
			writeJSON(w, 200, map[string]any{"Cards": cards, "Candidates": suggestRepositories(cards, in.Project, in.Name, in.Description, in.Repos)})
			return
		case "scan":
			s.Automatic = in.Automatic
			s.UseSessions = in.UseSessions
			if in.DiscoveryOnce && (!s.UseSessions || s.Automatic) {
				http.Error(w, say.T("只读识别仅限一次，不能定时执行"), 400)
				return
			}
			if len(in.Nodes) == 0 || len(in.Nodes) > 32 {
				http.Error(w, say.T("请选择 1 至 32 个设备"), http.StatusConflict)
				return
			}
			if !h.scanning.CompareAndSwap(false, true) {
				http.Error(w, say.T("正在扫描，完成后清单自动更新"), http.StatusConflict)
				return
			}
			h.scanProblem.Store(new(string))
			if in.Later {
				begun = true
				asked := s
				go func() { _, _ = h.scanForHim(context.WithoutCancel(ctx), asked, in) }()
				// What he sees until then is the last list, also its settings.
				s, e = h.repoState(ctx)
				break
			}
			s, e = h.scanForHim(context.WithoutCancel(ctx), s, in)
		case "clear":
			if h.scanning.Load() {
				http.Error(w, say.T("正在扫描，完成后清单自动更新"), http.StatusConflict)
				return
			}
			s = repositoryState{Revision: s.Revision}
		case "link":
			var id string
			id, e = h.linkRepositories(ctx, s, in)
			if e == nil {
				h.bus.Publish("project.updated", map[string]string{"id": id})
			}
		default:
			http.Error(w, say.T("无效操作"), 400)
			return
		}
		if e == nil && in.Action == "clear" {
			e = h.saveRepoState(ctx, &s)
		}
		if e != nil {
			http.Error(w, e.Error(), http.StatusConflict)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	groups := s.groups()
	for i := range groups {
		for j := range groups[i].Locations {
			groups[i].Locations[j].Manifests = nil
		}
	}
	for i := range s.Nodes {
		s.Nodes[i].Data.Copies = nil
	}
	problem := ""
	if p := h.scanProblem.Load(); p != nil {
		problem = *p
	}
	writeJSON(w, 200, map[string]any{"State": s, "Groups": groups, "Scanning": begun || h.scanning.Load(), "ScanProblem": problem, "Removals": h.removals.now()})
}

// scanForHim goes on without his page: a phone that is put away or a page that is
// loaded again would otherwise throw away what the devices had already found.
func (h *Hub) scanForHim(ctx context.Context, s repositoryState, in mapRequest) (repositoryState, error) {
	defer h.scanning.Store(false)
	h.removals.turn.Lock()
	defer h.removals.turn.Unlock()
	begun := time.Now()
	var err error
	for range 3 {
		// He may have waited for a removal, or changed a repository while the devices
		// were looked through. Then the list is a newer one and they are asked again.
		now, e := h.repoState(ctx)
		if e != nil {
			err = say.Errorf("无法读取仓库清单")
			break
		}
		now.Automatic, now.UseSessions = s.Automatic, s.UseSessions
		if s, err = h.discover(ctx, now, in.Nodes, in.DiscoveryOnce); err == nil {
			err = h.saveRepoState(ctx, &s)
		}
		if !errors.As(err, new(listMovedError)) {
			break
		}
	}
	if err != nil {
		why := err.Error()
		h.scanProblem.Store(&why)
	}
	deviceLog.Printf("repository scan of %d devices took %s: %v", len(in.Nodes), time.Since(begun).Round(time.Millisecond), err)
	return s, err
}
func (h *Hub) refreshMap(ctx context.Context) {
	h.removals.turn.Lock()
	defer h.removals.turn.Unlock()
	s, e := h.repoState(ctx)
	if e != nil || !s.Automatic || h.now().Before(s.At.Add(time.Hour)) {
		return
	}
	var ids []domain.NodeID
	for _, row := range s.Nodes {
		ids = append(ids, row.Node)
	}
	if next, e := h.discover(ctx, s, ids, false); e == nil {
		_ = h.saveRepoState(ctx, &next)
	}
}
