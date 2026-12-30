package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	filingKey  = "project-filing"
	filingNews = 24 * time.Hour // so long the project says what came of it
)

// filing is one look at the recent conversations in no project, after there is another one,
// or one is called or described otherwise. The owner sees how far it is and what came of it,
// and can take that back.
type filing struct {
	For     []string        `json:"for"` // the projects that are new, or called otherwise
	Running bool            `json:"running"`
	Seen    int             `json:"seen"`
	Of      int             `json:"of"`
	Mute    int             `json:"mute"` // of these the classifier said nothing about
	Moved   []store.MovedIn `json:"moved"`
	Ended   time.Time       `json:"ended,omitzero"`
}

// filings guards the record of it. There is one look at a time.
type filings struct {
	mu    sync.Mutex
	going bool
	again bool // another project came meanwhile, so what was seen is to be seen again
}

func filingOf(ctx context.Context, h *Hub) (f filing, err error) {
	raw, err := h.store.GetSystemState(ctx, filingKey)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	} else if err == nil {
		err = json.Unmarshal([]byte(raw), &f)
	}
	if f.For == nil {
		f.For = []string{}
	}
	if f.Moved == nil {
		f.Moved = []store.MovedIn{}
	}
	return f, err
}

// changeFiling runs under filings.mu.
func changeFiling(ctx context.Context, h *Hub, change func(*filing)) error {
	f, err := filingOf(ctx, h)
	if err != nil {
		return err
	}
	change(&f)
	raw, err := json.Marshal(f)
	if err == nil {
		err = h.store.SetSystemState(ctx, filingKey, string(raw))
	}
	if err == nil {
		h.bus.Publish("project.filing", map[string]any{"running": f.Running})
	}
	return err
}

// startFiling has the recent conversations looked at once more because of a project. It is
// on record before this returns, so the page that shows the project next shows that too.
func startFiling(ctx context.Context, h *Hub, project string) {
	ctx = context.WithoutCancel(ctx)
	if len(toChooseFrom(ctx, h)) == 0 {
		return
	}
	h.filings.mu.Lock()
	defer h.filings.mu.Unlock()
	if err := changeFiling(ctx, h, func(f *filing) {
		if !f.Running { // what the last one found is old news
			*f = filing{Moved: []store.MovedIn{}}
		}
		if f.Running = true; !slices.Contains(f.For, project) {
			f.For = append(f.For, project)
		}
	}); err != nil {
		return
	}
	if h.filings.again = h.filings.going; !h.filings.going {
		h.filings.going = true
		go fileRecent(ctx, h)
	}
}

// goOnFiling takes up what a restart broke off. Nothing is asked twice, see AskForProject.
func goOnFiling(ctx context.Context, h *Hub) {
	h.filings.mu.Lock()
	defer h.filings.mu.Unlock()
	if f, err := filingOf(ctx, h); err == nil && f.Running && !h.filings.going {
		h.filings.going = true
		go fileRecent(context.WithoutCancel(ctx), h)
	}
}

func fileRecent(ctx context.Context, h *Hub) {
	defer requestSuggestions(h)
	note := func(change func(*filing)) {
		h.filings.mu.Lock()
		defer h.filings.mu.Unlock()
		_ = changeFiling(ctx, h, change)
	}
	for {
		h.filings.mu.Lock()
		h.filings.again = false
		h.filings.mu.Unlock()
		ids, failed := inNoProject(ctx, h)
		note(func(f *filing) { f.Seen, f.Of, f.Mute = 0, len(ids), 0 })
		for _, id := range ids {
			found := lookForProject(ctx, h, id)
			note(func(f *filing) {
				f.Seen++
				if found.mute {
					f.Mute++
				}
				f.add(found.moved)
			})
			if h.filings.anew() {
				break
			}
		}
		if h.filings.end(func() {
			_ = changeFiling(ctx, h, func(f *filing) {
				if f.Running, f.Ended = false, h.now(); failed != nil {
					*f = filing{} // better nothing than that there was none
				}
			})
		}) {
			return
		}
	}
}

func (s *filings) anew() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.again
}

// end is over with it unless there is more to look at.
func (s *filings) end(note func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.again {
		return false
	}
	note()
	s.going = false
	return true
}

// add keeps where each was before all this.
func (f *filing) add(moved []store.MovedIn) {
	for _, one := range moved {
		if i := slices.IndexFunc(f.Moved, func(m store.MovedIn) bool { return m.ID == one.ID }); i >= 0 {
			f.Moved[i].To = one.To
		} else {
			f.Moved = append(f.Moved, one)
		}
	}
}

// inNoProject has the recent conversations that may be put in one without the owner.
func inNoProject(ctx context.Context, h *Hub) ([]domain.ThreadID, error) {
	ids, _, err := unfiledPage(ctx, h, "")
	return ids, err
}

func unfiledPage(ctx context.Context, h *Hub, before string) ([]domain.ThreadID, string, error) {
	page, err := h.store.ListThreadPage(ctx, store.ThreadFilter{Limit: recentThreads, Before: before, Unfiled: true})
	if err != nil {
		return nil, "", err
	}
	ids, err := eligibleThreads(ctx, h, page.Threads)
	return ids, page.Next, err
}

func eligibleThreads(ctx context.Context, h *Hub, list []domain.Thread) ([]domain.ThreadID, error) {
	latest, err := h.store.LatestSessions(ctx, list)
	if err != nil {
		return nil, err
	}
	in, err := projectsOf(ctx, h, list, latest)
	if err != nil {
		return nil, err
	}
	filed, err := h.store.FiledThreads(ctx, numbersOf(list))
	if err != nil {
		return nil, err
	}
	none, err := h.store.OfNoMatter(ctx, numbersOf(list))
	if err != nil {
		return nil, err
	}
	desk := readDesk(ctx, h).Thread
	var out []domain.ThreadID
	for _, th := range list {
		if th.ID != desk && in[th.ID] == nil && filed[th.ID].By == "" && !none[th.ID] && h.localProfileAllowed(ctx, th) {
			out = append(out, th.ID)
		}
	}
	return out, nil
}

// projectGone drops what was to be said about a project that is deleted.
func projectGone(ctx context.Context, h *Hub, id string) {
	h.filings.mu.Lock()
	defer h.filings.mu.Unlock()
	_ = changeFiling(ctx, h, func(f *filing) {
		f.For = slices.DeleteFunc(f.For, func(one string) bool { return one == id })
		f.Moved = slices.DeleteFunc(f.Moved, func(one store.MovedIn) bool { return one.To == id })
	})
}

// filingHandler tells how far it is and what came of it. The owner is done with what it says
// about one project, or about all of them, and can have some taken back with that.
func filingHandler(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { serveFiling(h, w, r) }
}

func serveFiling(h *Hub, w http.ResponseWriter, r *http.Request) {
	if !h.ownerWorkspace(r) {
		http.Error(w, say.T("请在本人网页打开项目"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		f, err := filingOf(ctx, h)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !f.Running && h.now().Sub(f.Ended) > filingNews {
			f = filing{For: []string{}, Moved: []store.MovedIn{}}
		}
		writeJSON(w, http.StatusOK, struct {
			filing
			Suggestion *projectSuggestion `json:"suggestion,omitempty"`
		}{f, currentSuggestion(ctx, h)})
	case http.MethodPost:
		var said struct {
			Suggestion string            `json:"suggestion"`
			Name       *string           `json:"name"`
			Project    string            `json:"project"`
			Back       []domain.ThreadID `json:"back"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&said) != nil {
			http.Error(w, say.T("没有说撤回哪几条"), http.StatusBadRequest)
			return
		}
		if said.Suggestion != "" {
			id, err := answerSuggestion(ctx, h, said.Suggestion, said.Name)
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"id": id})
			return
		}
		back, err := takeBackFiling(ctx, h, said.Project, said.Back)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"back": back})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func takeBackFiling(ctx context.Context, h *Hub, project string, ids []domain.ThreadID) (back int, err error) {
	h.filings.mu.Lock()
	defer h.filings.mu.Unlock()
	f, err := filingOf(ctx, h)
	if err != nil {
		return 0, err
	}
	if f.Running {
		return 0, say.Errorf("还在看最近的对话，看完再撤")
	}
	his := func(one store.MovedIn) bool { return slices.Contains(ids, one.ID) }
	if len(ids) > 0 {
		moved := slices.DeleteFunc(slices.Clone(f.Moved), func(one store.MovedIn) bool { return !his(one) })
		if back, err = h.store.TakeBack(ctx, moved); err != nil {
			return 0, err
		}
		h.bus.Publish("thread.filed", map[string]any{})
	}
	return back, changeFiling(ctx, h, func(f *filing) {
		f.For = slices.DeleteFunc(f.For, func(one string) bool { return project == "" || one == project })
		f.Moved = slices.DeleteFunc(f.Moved, his)
	})
}
