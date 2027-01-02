package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const watchKey = "repository-watches-v1"

type repositoryWatch struct {
	Node    domain.NodeID `json:"node"`
	Root    string        `json:"root"`
	Last    time.Time     `json:"last"`
	Added   int           `json:"added"`
	Problem string        `json:"problem,omitempty"`
	Known   []string      `json:"known,omitempty"`
}
type repositoryRequest struct {
	Action string        `json:"action"`
	Node   domain.NodeID `json:"node"`
	Root   string        `json:"root"`
	Paths  []string      `json:"paths"`
}

func (h *Hub) watches(ctx context.Context) (map[domain.NodeID]repositoryWatch, error) {
	out := map[domain.NodeID]repositoryWatch{}
	raw, e := h.store.GetSystemState(ctx, watchKey)
	if errors.Is(e, sql.ErrNoRows) {
		return out, nil
	}
	if e != nil {
		return nil, e
	}
	e = json.Unmarshal([]byte(raw), &out)
	return out, e
}
func (h *Hub) saveWatches(ctx context.Context, list map[domain.NodeID]repositoryWatch) error {
	b, e := json.Marshal(list)
	if e != nil {
		return e
	}
	return h.store.SetSystemState(ctx, watchKey, string(b))
}
func (h *Hub) scanRepos(ctx context.Context, node domain.NodeID, root string) (protocol.RepoScan, error) {
	var out protocol.RepoScan
	raw, e := h.nodes.callRPC(ctx, node, protocol.MethodRepoScan, protocol.RepoScanRequest{Root: root}, 45*time.Second)
	if e != nil {
		if _, reason, ok := strings.Cut(e.Error(), "): "); ok {
			return out, errors.New(reason)
		}
		return out, errors.New(reasonOr(e, say.T("设备离线或不支持扫描，请检查连接和 project-roots.json")))
	}
	invalid := say.Errorf("仓库扫描结果无效，请重新选择目录")
	if json.Unmarshal(raw, &out) != nil || !filepath.IsAbs(out.Root) || root != "" && root != out.Root || len(out.Paths) > 5000 {
		return out, invalid
	}
	for _, p := range out.Paths {
		rel, err := filepath.Rel(out.Root, p)
		if err != nil || !filepath.IsLocal(rel) || filepath.Clean(p) != p {
			return out, invalid
		}
	}
	return out, nil
}
func (h *Hub) repositoryHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.ownerBrowserRequest(r) || !h.ownerWorkspace(r) {
		http.Error(w, say.T("仅限本人管理项目"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	var q repositoryRequest
	var scan protocol.RepoScan
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&q) != nil || q.Node == "" || !slices.Contains([]string{"scan", "import", "watch", "stop"}, q.Action) {
			http.Error(w, say.T("请核对设备和操作"), 400)
			return
		}
		if q.Action == "watch" && q.Root == "" {
			http.Error(w, say.T("请先扫描选定的目录"), 400)
			return
		}
		if q.Action != "stop" {
			var e error
			scan, e = h.scanRepos(ctx, q.Node, q.Root)
			if e != nil {
				http.Error(w, e.Error(), http.StatusConflict)
				return
			}
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.scanMu.Lock()
	defer h.scanMu.Unlock()
	watches, e := h.watches(ctx)
	if e != nil {
		http.Error(w, say.T("读取自动扫描设置失败"), 500)
		return
	}
	added := 0
	switch q.Action {
	case "import":
		if len(q.Paths) == 0 || len(q.Paths) > 250 {
			http.Error(w, say.T("请勾选要导入的仓库"), 400)
			return
		}
		for _, p := range q.Paths {
			if !slices.Contains(scan.Paths, p) {
				http.Error(w, say.T("仓库已移动或授权已变化，请重新扫描"), http.StatusConflict)
				return
			}
		}
		added, e = h.store.ImportRepositories(ctx, q.Node, q.Paths)
	case "watch":
		if scan.Limited || scan.Skipped > 0 {
			http.Error(w, say.T("目录未完整扫描，请选择更小且可读的目录"), http.StatusConflict)
			return
		}
		watches[q.Node] = repositoryWatch{Node: q.Node, Root: scan.Root, Last: h.now(), Known: scan.Paths}
		e = h.saveWatches(ctx, watches)
	case "stop":
		delete(watches, q.Node)
		e = h.saveWatches(ctx, watches)
	}
	if e != nil {
		http.Error(w, say.T("保存失败，请核对目录、项目名和设备状态"), http.StatusConflict)
		return
	}
	if added > 0 {
		h.bus.Publish("project.updated", map[string]any{"added": added})
	}
	for n, watch := range watches {
		watch.Known = nil
		watches[n] = watch
	}
	writeJSON(w, 200, map[string]any{"scan": scan, "watches": watches, "added": added})
}
func (h *Hub) refreshRepositories(ctx context.Context) {
	h.scanMu.Lock()
	watches, e := h.watches(ctx)
	h.scanMu.Unlock()
	if e != nil {
		return
	}
	for node, old := range watches {
		if ctx.Err() != nil || h.now().Before(old.Last.Add(time.Hour)) || h.slots.leaving(node) {
			continue
		}
		scan, err := h.scanRepos(ctx, node, old.Root)
		h.scanMu.Lock()
		current, e := h.watches(ctx)
		watch, ok := current[node]
		if e != nil || !ok || watch.Root != old.Root || !watch.Last.Equal(old.Last) {
			h.scanMu.Unlock()
			continue
		}
		watch.Last = h.now()
		watch.Added = 0
		watch.Problem = ""
		if err != nil || scan.Limited || scan.Skipped > 0 {
			watch.Problem = reasonOr(err, say.T("未完整扫描，保留上次记录，下次自动重试"))
		} else {
			var incoming []string
			for _, p := range scan.Paths {
				if !slices.Contains(old.Known, p) {
					incoming = append(incoming, p)
				}
			}
			n, e := h.store.ImportRepositories(ctx, node, incoming)
			if e != nil {
				watch.Problem = say.T("导入失败，下次自动重试")
			} else {
				watch.Added = n
				watch.Known = scan.Paths
				if n > 0 {
					h.bus.Publish("project.updated", map[string]any{"added": n})
				}
			}
		}
		current[node] = watch
		_ = h.saveWatches(ctx, current)
		h.scanMu.Unlock()
	}
}
func (h *Hub) watchRepositories(ctx context.Context) {
	tick := time.NewTicker(5 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			h.refreshRepositories(ctx)
			h.refreshMap(ctx)
		}
	}
}
