package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// quotaKey is before the executor, whose sessions all share one account, and the window.
const quotaKey = "quota-reported:"

// quotaTold is what an executor last said of one of its quotas. Nothing is worked out.
type quotaTold struct {
	Name     string     `json:"name"`
	Minutes  int64      `json:"minutes,omitempty"`
	For      string     `json:"for,omitempty"`  // the models it is for, if not all
	Used     *float64   `json:"used,omitempty"` // of 1, if it said that
	ResetsAt *time.Time `json:"resets_at,omitempty"`
	At       time.Time  `json:"at"`
}

func keepQuotas(ctx context.Context, h *Hub, ev protocol.NodeEventParams, sess domain.Session) error {
	var p struct {
		Windows []protocol.QuotaWindow `json:"windows"`
	}
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return err
	}
	told, err := quotasOf(ctx, h, sess.Harness)
	if err != nil {
		return err
	}
	for _, w := range p.Windows {
		q := quotaTold{Name: w.Name, Minutes: w.Minutes, For: w.For, Used: w.Used, At: h.now()}
		if w.ResetsAt > 0 {
			back := time.Unix(w.ResetsAt, 0).UTC()
			q.ResetsAt = &back
		}
		if q.Used == nil && slices.ContainsFunc(told, func(was quotaTold) bool {
			return was.Name == q.Name && was.For == q.For && was.Used != nil && was.ResetsAt != nil && q.ResetsAt != nil && was.ResetsAt.Equal(*q.ResetsAt)
		}) {
			continue // that tells more about the same window
		}
		raw, err := json.Marshal(q)
		if err != nil { // there is no such year
			q.ResetsAt = nil
			raw, _ = json.Marshal(q)
		}
		if err := h.store.SetSystemState(ctx, quotaKey+string(sess.Harness)+":"+q.Name+":"+q.For, string(raw)); err != nil {
			return err
		}
	}
	return nil
}

// quotasOf lists the quotas of an executor, the shortest first.
func quotasOf(ctx context.Context, h *Hub, kind domain.HarnessKind) ([]quotaTold, error) {
	kept, err := h.store.SystemStates(ctx, quotaKey+string(kind)+":")
	told := []quotaTold{}
	for _, raw := range kept {
		var q quotaTold
		if json.Unmarshal([]byte(raw), &q) == nil {
			told = append(told, q)
		}
	}
	slices.SortFunc(told, func(a, b quotaTold) int {
		return cmp.Or(cmp.Compare(a.Minutes, b.Minutes), cmp.Compare(a.Name, b.Name), cmp.Compare(a.For, b.For))
	})
	return told, err
}

type harnessQuotas struct {
	Harness domain.HarnessKind `json:"harness"`
	Told    []quotaTold        `json:"told"`
}

// quotasHandler lists the executors on his devices, also those that told nothing.
func quotasHandler(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodes, err := h.store.ListNodes(r.Context())
		out, seen := []harnessQuotas{}, map[domain.HarnessKind]bool{}
		for _, n := range nodes {
			for _, on := range n.Harnesses {
				if err != nil || seen[on.Harness] || !IsHarnessReady(n, on.Harness) {
					continue
				}
				q := harnessQuotas{Harness: on.Harness}
				q.Told, err = quotasOf(r.Context(), h, on.Harness)
				out, seen[on.Harness] = append(out, q), true
			}
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		slices.SortFunc(out, func(a, b harnessQuotas) int { return cmp.Compare(a.Harness, b.Harness) })
		writeJSON(w, http.StatusOK, out)
	}
}
