package hub

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

const waitPage = 50

// currentWaits are the ones that go out with the state of things, which every open page
// reads over and over: those still open, and the ended ones that a row of it is about. The
// others are history, see waitRoutes.
func currentWaits(p Progress) []WaitInfo {
	named := map[domain.TriggerID]bool{}
	for _, lane := range [][]ProgressItem{p.Owner, p.Interrupted, p.Doing, p.Waiting, p.Replied, p.Done, p.Idle} {
		for _, it := range lane {
			named[it.WaitID] = true
		}
	}
	return slices.DeleteFunc(p.Conditions, func(w WaitInfo) bool { return w.ended && !named[w.ID] })
}

// showOrigins adds what the owner said when he put something off, for his own page alone.
func showOrigins(ctx context.Context, h *Hub, waits []WaitInfo) error {
	if len(waits) == 0 {
		return nil
	}
	ids := make([]domain.TriggerID, len(waits))
	for i, w := range waits {
		ids[i] = w.ID
	}
	origins, err := h.store.WaitOrigins(ctx, ids...)
	if err != nil {
		return err
	}
	for i := range waits {
		w := &waits[i]
		if o := origins[w.ID]; o != nil && o.Thread == w.Thread && !formerly(ctx, h, o.Account) {
			w.Origin = o
		}
	}
	return nil
}

// waitRoutes has the waits that ended, the latest first and a page at a time.
func waitRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/waits", func(w http.ResponseWriter, r *http.Request) {
		ctx, q := r.Context(), r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 {
			limit = waitPage
		}
		limit = min(limit, 4*waitPage)
		list, err := h.store.WaitPage(ctx, domain.MissionID(q.Get("mission")), domain.ThreadID(q.Get("thread")), domain.TriggerID(q.Get("before")), limit+1)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		next := domain.TriggerID("")
		if len(list) > limit {
			list, next = list[:limit], list[limit-1].ID
		}
		var waits []WaitInfo
		names, err := projectNames(ctx, h)
		if err == nil {
			waits, err = describeWaits(ctx, h, list, nil, nil, names)
		}
		if err == nil && h.ownerWorkspace(r) {
			err = showOrigins(ctx, h, waits)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"waits": waits, "next": next})
	})
}

// An address in a title, of a commit or of something of Alex's own.
var addressIn = regexp.MustCompile(`\b([0-9a-fA-F]{7,64}|(mis|thr)_[0-9A-Z]{26})\b`)

// nameMissions gives those of a list the name that what they waited for has for them. Few
// need that, and nothing is read for the others.
func nameMissions(ctx context.Context, h *Hub, list []domain.Mission) error {
	var odd []domain.Mission
	var ids []domain.MissionID
	for _, m := range list {
		if m.CurrentRevisionNo == 1 && (strings.HasPrefix(m.Title, legacyWakeLead) || addressIn.MatchString(m.Title)) {
			odd, ids = append(odd, m), append(ids, m.ID)
		}
	}
	if len(odd) == 0 {
		return nil
	}
	waits, err := h.store.OpenWaits(ctx, ids)
	if err != nil {
		return err
	}
	waits = slices.DeleteFunc(waits, func(tr domain.Trigger) bool { return !slices.Contains(ids, tr.MissionID) })
	named, err := describeWaits(ctx, h, waits, odd, nil, nil)
	if err != nil {
		return err
	}
	for i := range list {
		if n := slices.IndexFunc(named, func(w WaitInfo) bool { return w.Mission == list[i].ID && w.Title != "" }); n >= 0 {
			list[i].Title = named[n].Title
		}
	}
	return nil
}
