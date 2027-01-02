package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// How the owner has arranged the sidebar. It is the same in every browser, so it
// is kept here and not in one of them.
const layoutKey = "layout"

type pageLayout struct {
	Menu *menuLayout `json:"menu,omitempty"`
	Tree *treeLayout `json:"tree,omitempty"`
	// The colour of a project's dot, by the project's id. One he has not picked is not here.
	Colors map[string]string `json:"colors,omitempty"`
	// The projects by their id, in his order. One that is not here is new and comes first.
	Projects []string `json:"projects,omitempty"`
	// The devices by their id, in his order. One that is not here is new and comes last.
	Devices []string `json:"devices,omitempty"`
}

type menuLayout struct {
	Order []string `json:"order"` // pages by their address, in his order
	More  []string `json:"more"`  // those he has put away under "more"
	Open  bool     `json:"open"`  // whether "more" stands open
}

type treeLayout struct {
	RecentFlat bool            `json:"recent_flat,omitempty"`
	By         string          `json:"by"`   // what the conversations are grouped by
	Shut       map[string]bool `json:"shut"` // groups and conversations he has closed or opened himself
}

var (
	groupings = []string{"project", "folder", "device", "state", "time"}
	dotColors = []string{"none", "red", "orange", "yellow", "green", "blue", "purple", "gray"}
	errLayout = say.Errorf("界面的摆法没有存下来，请刷新后再试")
)

// Far more than a sidebar holds, and little enough to read with every page.
const maxLayoutBytes, maxLayoutItems = 64 << 10, 1000

func (l pageLayout) sound() bool {
	if l.Menu != nil && len(l.Menu.Order)+len(l.Menu.More) > maxLayoutItems || len(l.Colors) > maxLayoutItems || len(l.Projects) > maxLayoutItems || len(l.Devices) > maxLayoutItems {
		return false
	}
	if l.Tree != nil && (!slices.Contains(groupings, l.Tree.By) || len(l.Tree.Shut) > maxLayoutItems) {
		return false
	}
	for _, c := range l.Colors {
		if !slices.Contains(dotColors, c) {
			return false
		}
	}
	return true
}

func layoutOf(ctx context.Context, h *Hub) (l pageLayout, err error) {
	raw, err := h.store.GetSystemState(ctx, layoutKey)
	if errors.Is(err, sql.ErrNoRows) {
		return l, nil
	}
	if err == nil && json.Unmarshal([]byte(raw), &l) != nil {
		return pageLayout{}, nil // better the usual arrangement than no sidebar
	}
	return l, err
}

// layoutHandler runs under settingsMu. It takes the parts that have changed and leaves the others as they
// are. Of two browsers that change the same part, the later one counts.
func (h *Hub) layoutHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now, err := layoutOf(ctx, h)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLayoutBytes))
		var to pageLayout
		if err != nil || json.Unmarshal(raw, &to) != nil || !to.sound() {
			http.Error(w, errLayout.Error(), http.StatusBadRequest)
			return
		}
		if to.Menu != nil {
			now.Menu = to.Menu
		}
		if to.Tree != nil {
			now.Tree = to.Tree
		}
		if to.Colors != nil {
			now.Colors = to.Colors
		}
		if to.Projects != nil {
			now.Projects = to.Projects
		}
		if to.Devices != nil {
			now.Devices = to.Devices
		}
		kept, err := json.Marshal(now)
		if err == nil {
			err = h.store.SetSystemState(ctx, layoutKey, string(kept))
		}
		if err != nil {
			http.Error(w, errLayout.Error(), http.StatusInternalServerError)
			return
		}
		h.bus.Publish("layout.updated", map[string]any{})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, answerLayout{now, hasMessages(ctx, h)})
}

type whichProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	By   string `json:"by,omitempty"` // "alex" if only what is said there told, so that he can put it right
}

// projectsOf tells which project each conversation belongs to: the one the owner put it
// in, or else the one its goal is linked to, the one whose folder it works in, or the
// one that what is said there is about.
func projectsOf(ctx context.Context, h *Hub, list []domain.Thread, latest map[domain.ThreadID]domain.Session) (map[domain.ThreadID]*whichProject, error) {
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	filed, err := h.store.FiledThreads(ctx, numbersOf(list))
	if err != nil {
		return nil, err
	}
	byDefault, err := h.store.InDefaultProject(ctx)
	if err != nil {
		return nil, err
	}
	folders := dirsOf(ctx, h, projects)
	names := map[string]string{}
	byGoal := map[domain.MissionID]*whichProject{}
	for _, p := range projects {
		names[p.ID] = p.Name
		for _, goal := range p.MissionIDs {
			byGoal[goal] = &whichProject{ID: p.ID, Name: p.Name}
		}
	}
	out := map[domain.ThreadID]*whichProject{}
	for _, th := range list {
		at := filed[th.ID]
		known := names[at.Project] != ""
		if at.By == store.ByOwner.By && (known || at.Project == "") {
			if known {
				out[th.ID] = &whichProject{ID: at.Project, Name: names[at.Project]}
			}
			continue
		}
		in := byGoal[th.MissionID]
		// It is done there because nobody said where, and so is the directory it is in now.
		// What it is about tells more.
		nobodySaid := in != nil && byDefault[th.MissionID]
		if in != nil && !nobodySaid {
			out[th.ID] = in
		} else if sess, ok := latest[th.ID]; ok {
			if p, ok := store.MatchProject(folders, sess.NodeID, append([]string{sess.CWD}, sess.ScopeRoots...)); ok && (!nobodySaid || p.ID != in.ID) {
				out[th.ID] = &whichProject{ID: p.ID, Name: p.Name}
			}
		}
		if out[th.ID] == nil && known {
			out[th.ID] = &whichProject{ID: at.Project, Name: names[at.Project], By: at.By}
		}
	}
	return out, nil
}
