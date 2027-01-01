package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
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

	latestMade = 6 // so many of what was made are on the progress page
)

type resultView struct {
	reviewNote
	store.Result
	State  string               `json:"state"`
	Detail string               `json:"detail,omitempty"` // what it waits for, or what its conversation is at
	Beside []store.ResultThread `json:"beside,omitempty"` // other results of the same conversations
	Before *store.ResultThread  `json:"before,omitempty"` // the ones next to it in the list
	After  *store.ResultThread  `json:"after,omitempty"`
}

// listedProduct is what a list shows of a product. The rest is for the page of its result.
type listedProduct struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Note    string `json:"note,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Added   int    `json:"added,omitempty"`
	Removed int    `json:"removed,omitempty"`
	Asset   string `json:"asset_id,omitempty"`
	Before  string `json:"before_asset_id,omitempty"`
	Media   string `json:"content_type,omitempty"`
	State   string `json:"state"`
}

type listedResult struct {
	resultView
	Products []listedProduct `json:"products"`
}

type resultGroup struct {
	State string `json:"state"`
	Count int    `json:"count"`
}

type resultList struct {
	Results []listedResult `json:"results"` // the latest first
	Groups  []resultGroup  `json:"groups"`  // how many fit, in the order he reads them
	Made    int            `json:"made"`    // how many have come to an end with something to look at
}

// resultAsk says which ones a page needs. Without anything it is all of them.
type resultAsk struct {
	words    string
	limit    int              // so many from the top, as he reads them
	mission  domain.MissionID // what its conversations made
	progress bool             // what the progress page has rows for
}

// readsFirst is the order of the groups: what needs him is on top, what is done at the end.
var readsFirst = []string{resultOwner, resultDoing, resultFailed, resultIdle, resultDone}

func asHeReads(list []resultView) []resultView {
	return slices.SortedStableFunc(slices.Values(list), func(a, b resultView) int {
		return cmp.Compare(slices.Index(readsFirst, a.State), slices.Index(readsFirst, b.State))
	})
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
	if !r.Made && !r.Reached {
		return resultIdle, ""
	}
	return resultDone, ""
}

// resultOutlines tells how far each of them is, the latest first. That takes all of them:
// which one a conversation is at depends on the others, and so does what is on top.
func resultOutlines(ctx context.Context, h *Hub) ([]resultView, Progress, error) {
	list, err := h.store.ResultOutlines(ctx)
	if err != nil {
		return nil, Progress{}, err
	}
	p, err := h.progress(ctx)
	if err != nil {
		return nil, p, err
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
	// The desk goes by the same rule: what was made for an earlier request is as far as it got,
	// whatever its conversation has been asked since.
	threads, err := h.store.DeskThreads(ctx)
	if err != nil {
		return nil, p, err
	}
	records := deskRecords{threads: map[domain.ThreadID]store.DeskThread{}}
	for _, t := range threads {
		records.threads[t.ID] = t
	}
	at := map[domain.ThreadID]string{} // the latest first
	for _, r := range list {
		for _, t := range r.Threads {
			if at[t.ID] == "" && r.Closed == "" && records.isAt(r, t.ID) {
				at[t.ID] = r.ID
			}
		}
	}
	out := make([]resultView, len(list))
	for i, r := range list {
		out[i].Result = r
		out[i].State, out[i].Detail = resultStanding(r, lane, at)
	}
	return out, p, nil
}

// wholeResults reads what the outlines leave out.
func wholeResults(ctx context.Context, h *Hub, list []resultView) ([]resultView, error) {
	known := map[string]resultView{}
	for _, v := range list {
		known[v.ID] = v
	}
	whole, err := h.store.Results(ctx, slices.Collect(maps.Keys(known))...)
	if err != nil {
		return nil, err
	}
	var goals []domain.MissionID
	for _, r := range whole {
		if mid := resultMission(r); mid != "" {
			goals = append(goals, mid)
		}
	}
	views, err := milestoneViews(ctx, h, goals)
	if err != nil {
		return nil, err
	}
	out := make([]resultView, len(whole))
	for i, r := range whole {
		out[i] = known[r.ID]
		out[i].Result, out[i].reviewNote = r, resultNote(r, views)
		out[i].Mission = resultGoal(r)
	}
	return out, nil
}

// listResults finds the ones that a page needs by their outlines, and reads only those whole.
func listResults(ctx context.Context, h *Hub, ask resultAsk) (resultList, error) {
	out := resultList{Results: []listedResult{}, Groups: []resultGroup{}}
	list, p, err := resultOutlines(ctx, h)
	if err != nil {
		return out, err
	}
	fits := func(resultView) bool { return true }
	switch {
	case ask.words != "":
		var with map[string]bool
		with, err = h.store.ResultsWith(ctx, ask.words)
		fits = func(r resultView) bool { return with[r.ID] }
	case ask.mission != "":
		var of map[string][]domain.ThreadID
		var in []domain.Thread
		if in, err = h.store.ListMissionThreads(ctx, ask.mission); err == nil {
			var threads []domain.ThreadID
			for _, t := range in {
				threads = append(threads, t.ID)
			}
			of, err = h.store.ResultsIn(ctx, threads)
		}
		fits = func(r resultView) bool { return r.Made && of[r.ID] != nil }
	case ask.progress && readDesk(ctx, h).On: // the desk has a row for each of these
		var on []store.Result
		on, err = h.store.DeskResults(ctx, nil)
		fits = func(r resultView) bool {
			return slices.ContainsFunc(on, func(o store.Result) bool { return o.ID == r.ID })
		}
	case ask.progress: // the latest that came to an end, and one for each conversation that needs no row of its own then
		var threads []domain.ThreadID
		for _, it := range slices.Concat(p.Done, p.Replied, p.Idle) {
			threads = append(threads, it.Thread)
		}
		var of map[string][]domain.ThreadID
		of, err = h.store.ResultsIn(ctx, threads)
		stands := map[domain.ThreadID]bool{}
		fits = func(r resultView) bool {
			if !r.Made || r.State != resultDone && r.State != resultFailed {
				return false
			}
			out.Made++
			fit := out.Made <= latestMade
			for _, t := range of[r.ID] {
				fit = fit || !stands[t]
				stands[t] = true
			}
			return fit
		}
	}
	if err != nil {
		return out, err
	}
	list = slices.DeleteFunc(list, func(r resultView) bool { return r.Closed == store.ResultDropped || !fits(r) })
	count := map[string]int{}
	for _, r := range list {
		count[r.State]++
	}
	for _, state := range readsFirst {
		if count[state] > 0 {
			out.Groups = append(out.Groups, resultGroup{state, count[state]})
		}
	}
	if ask.limit > 0 && len(list) > ask.limit {
		list = asHeReads(list)[:ask.limit]
	}
	whole, err := wholeResults(ctx, h, list)
	if err != nil {
		return out, err
	}
	for _, r := range whole {
		if r.Standards != nil {
			r.Standards.Items = nil
		}
		row := listedResult{r, []listedProduct{}}
		for _, p := range r.Products {
			row.Products = append(row.Products, listedProduct{p.Kind, p.Title, p.Note, p.Commit, p.Added, p.Removed, p.Asset, p.Before, p.Media, p.State})
		}
		out.Results = append(out.Results, row)
	}
	return out, nil
}

// oneResult is what its own page shows.
func oneResult(ctx context.Context, h *Hub, id string) (out resultView, err error) {
	list, _, err := resultOutlines(ctx, h)
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(list, func(r resultView) bool { return r.ID == id })
	if i < 0 {
		return out, store.ErrNoResult
	}
	one, err := wholeResults(ctx, h, list[i:i+1])
	if err != nil || len(one) == 0 {
		return out, cmp.Or(err, store.ErrNoResult)
	}
	out = one[0]
	if out.Beside, err = h.store.ResultsBeside(ctx, id); err != nil {
		return out, err
	}
	list = asHeReads(slices.DeleteFunc(list, func(r resultView) bool { return r.Closed == store.ResultDropped }))
	next := func(i int) *store.ResultThread {
		if i < 0 || i >= len(list) {
			return nil
		}
		return &store.ResultThread{ID: domain.ThreadID(list[i].ID), Title: list[i].Title}
	}
	if i = slices.IndexFunc(list, func(r resultView) bool { return r.ID == id }); i >= 0 {
		out.Before, out.After = next(i-1), next(i+1)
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
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		return listResults(r.Context(), h, resultAsk{strings.TrimSpace(q.Get("q")), limit, domain.MissionID(q.Get("mission")), q.Get("for") == "progress"})
	}))
	mux.HandleFunc("GET /api/v1/results/count", his(func(_ http.ResponseWriter, r *http.Request) (any, error) {
		n, err := h.store.CountResults(r.Context())
		return map[string]int{"count": n}, err
	}))
	mux.HandleFunc("GET /api/v1/results/{id}", his(func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return oneResult(r.Context(), h, r.PathValue("id"))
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
