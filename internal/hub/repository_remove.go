package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	removalWaits  = "waits"
	removalRuns   = "runs"
	removalDone   = "done"
	removalFailed = "failed"
)

// repositoryRemoval is one working directory the owner let go of.
type repositoryRemoval struct {
	Node             domain.NodeID
	Path             string
	Seen             string `json:",omitempty"` // RepositoryStanding.Seen of what he was shown
	State            string
	Why, Trash, Kept string
}

func (r repositoryRemoval) open() bool { return r.State == removalWaits || r.State == removalRuns }

// removals go on without his page, one after the other. What came of them is kept
// until he gives the next ones, and what failed until he has seen it.
type removals struct {
	mu   sync.Mutex
	list []repositoryRemoval
	// Held while the list of repositories is read anew or something is taken off it,
	// so that a scan does not bring back what was deleted while it ran.
	turn sync.Mutex
}

func (r *removals) now() []repositoryRemoval {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.shown()
}

func (r *removals) shown() []repositoryRemoval {
	out := slices.Clone(r.list)
	for i := range out {
		out[i].Seen = ""
	}
	return out
}

// add tells whether somebody has to begin with them.
func (r *removals) add(items []repositoryRemoval) (shown []repositoryRemoval, begin bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.ContainsFunc(r.list, repositoryRemoval.open) {
		begin = true
		r.list = slices.DeleteFunc(r.list, func(it repositoryRemoval) bool { return it.State == removalDone })
	}
	for _, it := range items {
		same := func(old repositoryRemoval) bool { return old.Node == it.Node && old.Path == it.Path }
		if slices.ContainsFunc(r.list, func(old repositoryRemoval) bool { return same(old) && old.open() }) {
			continue
		}
		r.list = slices.DeleteFunc(r.list, same)
		r.list = append(r.list, repositoryRemoval{Node: it.Node, Path: it.Path, Seen: it.Seen, State: removalWaits})
	}
	return r.shown(), begin
}

func (r *removals) next() (repositoryRemoval, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.list, func(it repositoryRemoval) bool { return it.State == removalWaits })
	if i < 0 {
		return repositoryRemoval{}, false
	}
	r.list[i].State = removalRuns
	return r.list[i], true
}

// settle tells whether others are waiting.
func (r *removals) settle(done repositoryRemoval) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := slices.IndexFunc(r.list, func(it repositoryRemoval) bool { return it.State == removalRuns }); i >= 0 {
		r.list[i] = done
	}
	return slices.ContainsFunc(r.list, repositoryRemoval.open)
}

func (r *removals) forgetFailed() []repositoryRemoval {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = slices.DeleteFunc(r.list, func(it repositoryRemoval) bool { return it.State == removalFailed })
	return r.shown()
}

// removeRepositories takes what he picked and answers at once. How far it got comes
// with the list of repositories.
func (h *Hub) removeRepositories(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.ownerBrowserRequest(r) || !h.ownerWorkspace(r) {
		http.Error(w, say.T("仅限本人使用"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Items []struct {
			Node       domain.NodeID
			Path, Seen string
		}
		SeenFailed bool // he has read why some of them are still there
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || len(in.Items) > 1000 || (len(in.Items) == 0) != in.SeenFailed {
		http.Error(w, say.T("无效操作"), http.StatusBadRequest)
		return
	}
	if in.SeenFailed {
		writeJSON(w, http.StatusOK, map[string]any{"Removals": h.removals.forgetFailed()})
		return
	}
	var items []repositoryRemoval
	for _, it := range in.Items {
		if it.Node == "" || it.Path == "" {
			http.Error(w, say.T("无效操作"), http.StatusBadRequest)
			return
		}
		items = append(items, repositoryRemoval{Node: it.Node, Path: it.Path, Seen: it.Seen})
	}
	shown, begin := h.removals.add(items)
	if begin {
		go h.removeAll(context.WithoutCancel(r.Context()))
	}
	writeJSON(w, http.StatusOK, map[string]any{"Removals": shown})
}

func (h *Hub) removeAll(ctx context.Context) {
	for more := true; more; {
		more = h.removeNext(ctx)
	}
}

func (h *Hub) removeNext(ctx context.Context) bool {
	h.removals.turn.Lock()
	defer h.removals.turn.Unlock()
	it, ok := h.removals.next()
	if !ok {
		return false
	}
	now, _, _, err := h.applyRepositoryChange(ctx, repositoryChange{Node: it.Node, RepositoryChange: protocol.RepositoryChange{Do: protocol.RepositoryDelete, Path: it.Path, Seen: it.Seen}})
	it.State, it.Trash, it.Kept = removalDone, now.Trash, now.Kept
	if err != nil {
		it.State, it.Why = removalFailed, err.Error()
		deviceLog.Printf("a working directory on %s was not removed: %v", it.Node, err)
	}
	return h.removals.settle(it)
}
