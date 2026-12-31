package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// The owner looks at results: what he wanted, what was made for it and whether it is any
// good to him yet. How far each is follows from its products and from what its
// conversation is doing. Nobody has to say so.

const (
	resultOwner  = "owner"  // he has to say something first
	resultDoing  = "doing"  // somebody is at it, or it is not live yet
	resultFailed = "failed" // it did not go live, and nobody is at it
	resultIdle   = "idle"   // he set it up, and nothing has come of it
	resultDone   = "done"
)

type resultView struct {
	reviewNote
	store.Result
	State  string               `json:"state"`
	Detail string               `json:"detail,omitempty"` // what it waits for, or what its conversation is at
	Beside []store.ResultThread `json:"beside,omitempty"` // other results of the same conversations
}

// resultStanding is how far a result is. lane tells what a conversation is doing, and only the
// result that it was at last is what it is doing that for.
func resultStanding(r store.Result, lane map[domain.ThreadID]ProgressItem, at map[domain.ThreadID]string) (state, detail string) {
	if r.Closed != "" {
		return resultDone, ""
	}
	busy := false
	for _, t := range r.Threads {
		it, ok := lane[t.ID]
		if !ok || at[t.ID] != r.ID {
			continue
		}
		if it.Phase == resultOwner {
			return resultOwner, it.Detail
		}
		busy, detail = true, it.Detail
	}
	failed := false
	var last time.Time // when the latest code was made: what did not go live before that has been seen to
	for _, p := range r.Products {
		if p.Kind == "code" && p.At.After(last) && p.State != store.ProductReplaced && p.State != "dropped" {
			last = p.At
		}
	}
	for _, p := range r.Products {
		switch p.State {
		case "queued", "checking":
			busy = true
		case releaseFailed, releaseHeld:
			failed = failed || !p.At.Before(last)
		}
	}
	switch {
	case busy:
		return resultDoing, detail
	case failed:
		return resultFailed, ""
	}
	if len(r.Products) == 0 && !r.Reached {
		return resultIdle, ""
	}
	return resultDone, ""
}

func resultViews(ctx context.Context, h *Hub, id string) ([]resultView, error) {
	list, err := h.store.Results(ctx, "")
	if err != nil {
		return nil, err
	}
	p, err := h.progress(ctx)
	if err != nil {
		return nil, err
	}
	lane := map[domain.ThreadID]ProgressItem{}
	for _, one := range []struct {
		items []ProgressItem
		phase string
	}{{p.Waiting, resultDoing}, {p.Doing, resultDoing}, {p.Interrupted, resultOwner}, {p.Owner, resultOwner}} {
		for _, it := range one.items {
			if it.Thread != "" {
				it.Phase = one.phase
				lane[it.Thread] = it
			}
		}
	}
	at := map[domain.ThreadID]string{} // the latest first
	for _, r := range list {
		for _, t := range r.Threads {
			if at[t.ID] == "" && r.Closed == "" {
				at[t.ID] = r.ID
			}
		}
	}
	var ids []domain.MissionID
	for _, r := range list {
		if mid := resultMission(r); mid != "" && (id == "" || r.ID == id) {
			ids = append(ids, mid)
		}
	}
	views, err := milestoneViews(ctx, h, ids)
	if err != nil {
		return nil, err
	}
	if id == "" {
		for _, v := range views {
			v.Items = nil
		}
	}
	out := []resultView{}
	for _, r := range list {
		if id != "" && r.ID != id || id == "" && r.Closed == store.ResultDropped {
			continue
		}
		v := resultView{Result: r, reviewNote: resultNote(r, views)}
		v.State, v.Detail = resultStanding(r, lane, at)
		if id == "" { // the names of all files are for its own page
			for i := range v.Products {
				v.Products[i].Files = nil
			}
		} else if v.Beside, err = h.store.ResultsBeside(ctx, id); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func resultRoutes(h *Hub, mux *http.ServeMux) {
	his := func(serve func(http.ResponseWriter, *http.Request) (any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if !h.ownerWorkspace(r) {
				http.Error(w, say.T("请在本人网页查看事项"), http.StatusForbidden)
				return
			}
			out, err := serve(w, r)
			switch {
			case errors.Is(err, store.ErrNoResult) || errors.Is(err, sql.ErrNoRows):
				http.NotFound(w, r)
			case say.Ours(err) || errors.As(err, new(feishu.RefusalError)):
				http.Error(w, err.Error(), http.StatusConflict)
			case err != nil:
				http.Error(w, err.Error(), http.StatusInternalServerError)
			default:
				writeJSON(w, http.StatusOK, out)
			}
		}
	}
	mux.HandleFunc("GET /api/v1/results", his(func(_ http.ResponseWriter, r *http.Request) (any, error) {
		list, err := resultViews(r.Context(), h, "")
		return map[string]any{"results": list}, err
	}))
	mux.HandleFunc("GET /api/v1/results/{id}", his(func(_ http.ResponseWriter, r *http.Request) (any, error) {
		list, err := resultViews(r.Context(), h, r.PathValue("id"))
		if err == nil && len(list) == 0 {
			err = store.ErrNoResult
		}
		if err != nil {
			return nil, err
		}
		return list[0], nil
	}))
	mux.HandleFunc("POST /api/v1/results/{result}", his(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct {
			Title  *string `json:"title"`
			Closed *string `json:"closed"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&q); err != nil {
			return nil, say.Errorf("请求格式无效")
		}
		if q.Title != nil {
			if *q.Title = shorten(inOneLine(*q.Title), longestProduct); *q.Title == "" {
				return nil, say.Errorf("标题要有，最多 %d 个字", longestProduct)
			}
		}
		if q.Closed != nil && !slices.Contains([]string{"", store.ResultDone, store.ResultDropped}, *q.Closed) {
			return nil, say.Errorf("请求格式无效")
		}
		if err := h.store.ChangeResult(r.Context(), r.PathValue("result"), q.Title, q.Closed, h.now()); err != nil {
			return nil, err
		}
		h.bus.Publish("results.updated", map[string]any{})
		return map[string]any{"ok": true}, nil
	}))
	mux.HandleFunc("GET /api/v1/products/{id}/diff", his(func(_ http.ResponseWriter, r *http.Request) (any, error) {
		p, err := h.store.GetProduct(r.Context(), r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		file := r.URL.Query().Get("file")
		if p.Commit == "" || p.Repo == "" || file == "" {
			return nil, say.Errorf("这件没有可以看的代码改动")
		}
		return commitFactsOf(r.Context(), h, p, file)
	}))
	// What was waited for before devices could be asked has no list of files yet.
	mux.HandleFunc("GET /api/v1/products/{id}/files", his(func(_ http.ResponseWriter, r *http.Request) (any, error) {
		p, err := h.store.GetProduct(r.Context(), r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if p.Commit == "" || p.Repo == "" {
			return nil, say.Errorf("这件没有可以看的代码改动")
		}
		return commitFactsOf(r.Context(), h, p, "")
	}))
}

func commitFactsOf(ctx context.Context, h *Hub, p store.Product, file string) (out protocol.CommitFacts, err error) {
	raw, err := h.nodes.callRPC(ctx, p.Node, protocol.MethodCommitFacts, protocol.CommitAsk{Dirs: []string{p.Repo}, Commit: p.Commit, File: file}, 15*time.Second)
	if err != nil {
		return out, feishu.RefusalError(whyNoFile(ctx, h, p.Node, err))
	}
	return out, json.Unmarshal(raw, &out)
}
