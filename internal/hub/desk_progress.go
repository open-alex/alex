package hub

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A projection of the same progress snapshot. Actions remain on the original
// items (and retain their approval, choice, generation and thread IDs).
type deskMatter struct {
	ID      string           `json:"id"`
	Title   string           `json:"title"`
	State   string           `json:"state"`
	Detail  string           `json:"detail,omitempty"`
	Thread  domain.ThreadID  `json:"thread_id,omitempty"`
	Mission domain.MissionID `json:"mission_id,omitempty"`
	Result  string           `json:"result_id,omitempty"`
	Since   time.Time        `json:"since"`
}

const (
	undelivered = "undelivered"
	delivered   = "delivered"
)

// A check or a local integration alone does not establish that a change
// reached its destination. Nor does a receipt cover edits that came later.
func deskOutcome(it ProgressItem) string {
	switch {
	case it.Copy != "" || len(it.Files) > 0 || it.Live == liveQueued:
		return undelivered
	case it.Live == liveNow && it.LiveAt != nil && !it.changed.After(*it.LiveAt),
		!it.staged.IsZero() && !it.changed.After(it.staged):
		return delivered
	case !it.changed.IsZero() || it.Live == liveNone || len(it.Evidence) > 0:
		return undelivered
	}
	return "replied"
}

// Check every current product. A released commit cannot stand for a second
// commit, and the executor's own assertion is never proof of publication.
func deskProducts(r store.Result) (state, detail string) {
	state = delivered
	found := false
	for _, p := range r.Products {
		if p.State == store.ProductReplaced || p.State == "dropped" {
			continue
		}
		found = true
		switch {
		case p.State == releaseFailed || p.State == releaseHeld:
			return resultFailed, cmp.Or(p.Reason, say.T("发布未通过"))
		case p.Commit != "" || p.Kind == "code":
			if !p.Known || p.State != releaseLive {
				state, detail = undelivered, say.T("尚未核实上线")
				if p.State == store.ProductCommitted && p.Known {
					detail = say.T("已提交，尚未核实上线")
				}
			}
		case p.State == "draft" || p.Asset == "" && p.Kind != "finding" && !(p.Known && p.State == "in_effect"):
			state = undelivered
		}
	}
	if !found {
		return "", ""
	}
	return state, detail
}

func deskOwner(it ProgressItem) bool {
	return it.Approval != "" || it.Choice != nil || it.GroupAsk != nil || it.Phase == "copy" ||
		it.Mission != "" && it.Generation != "" && it.Phase != "failed" && it.Phase != "outcome_unknown" && it.Phase != "paused"
}

// Stops is written by the Hub. A choice among several conversations is
// independent until the owner picks one.
func stopTarget(c store.Choice) domain.ThreadID {
	var target string
	for _, option := range c.Options {
		for pair := range strings.SplitSeq(option.Stops, ",") {
			id, _, ok := strings.Cut(pair, ":")
			if !ok {
				continue
			}
			if target != "" && target != id {
				return ""
			}
			target = id
		}
	}
	return domain.ThreadID(target)
}

func showDesk(ctx context.Context, h *Hub, d frontDesk, p *Progress) error {
	results, err := h.store.DeskResults(ctx)
	if err != nil {
		return err
	}
	parents, words, err := h.store.DeskOrigins(ctx, append(seats(ctx, h), d.Thread))
	if err != nil {
		return err
	}
	var ids []domain.ThreadID
	for _, lane := range [][]ProgressItem{p.Owner, p.Interrupted, p.Doing, p.Waiting, p.Replied, p.Done, p.Idle} {
		for _, it := range lane {
			if it.Thread != "" {
				ids = append(ids, it.Thread)
			}
		}
	}
	for _, r := range results {
		ids = append(ids, r.Thread)
	}
	topics, err := topicsOf(ctx, h, ids...)
	if err != nil {
		return err
	}

	// A retry belongs to the original part. The seat is shared by unrelated
	// requests and must never link its children to one another.
	key := func(tid domain.ThreadID, mid domain.MissionID) string {
		if tid == "" {
			return string(mid)
		}
		for range 50 {
			if t := topics[tid]; t != nil {
				return string(t.ID)
			}
			if parents[tid] == "" {
				break
			}
			tid = parents[tid]
		}
		return string(tid)
	}
	rows := map[string]deskMatter{}
	// Like resultViews, attach live progress to the most recent result of
	// the conversation. Keep distinct, explicitly recorded results separate.
	latest := map[domain.ThreadID]string{}
	proofAt := map[string]time.Time{}
	for _, r := range results {
		state, detail := deskProducts(r)
		if state == "" {
			continue
		}
		id := key(r.Thread, r.Mission)
		if _, exists := rows[id]; exists {
			id = r.ID
		}
		rows[id] = deskMatter{ID: id, Title: r.Title, State: state, Detail: cmp.Or(detail, r.Summary), Thread: r.Thread, Mission: r.Mission, Result: r.ID, Since: r.Changed}
		if r.Thread != "" {
			latest[r.Thread] = cmp.Or(latest[r.Thread], id)
		}
		for _, product := range r.Products {
			latest[product.Thread] = cmp.Or(latest[product.Thread], id)
			if product.Commit != "" && product.Changed.After(proofAt[id]) {
				proofAt[id] = product.Changed
			}
		}
	}
	waits := map[domain.TriggerID]WaitInfo{}
	for _, w := range p.Conditions {
		waits[w.ID] = w
	}
	// An old failure stays in progress until acknowledged, but a retry
	// already represents it on the desk. Live decisions always take priority.
	retried := map[domain.ThreadID]bool{}
	for _, tid := range ids {
		if parent := parents[tid]; parent != "" {
			retried[parent] = true
		}
	}
	for _, lane := range []struct {
		items []ProgressItem
		state string
	}{
		{p.Idle, resultIdle}, {p.Done, "replied"}, {p.Replied, "replied"},
		{p.Interrupted, resultFailed}, {p.Waiting, "waiting"},
		{p.Doing, resultDoing}, {p.Owner, resultOwner},
	} {
		for i := range lane.items {
			it := &lane.items[i]
			state := lane.state
			if state == resultOwner && !deskOwner(*it) {
				state = resultFailed
			}
			if state == resultFailed && retried[it.Thread] {
				continue
			}
			target := cmp.Or(it.stopTarget, it.Thread)
			id := cmp.Or(latest[target], key(target, it.Mission), string(it.Trigger), it.Message)
			if it.GroupAsk != nil {
				id = it.GroupAsk.ID
			}
			title := it.Title
			if text, seat := words[it.Thread]; seat && it.Thread != "" && it.Mission == "" {
				if text == "" && (state == "replied" || state == resultDoing) {
					continue
				}
				title = cmp.Or(titleFrom(text), title)
			}
			if topic := topics[it.Thread]; topic != nil {
				title = topic.Title
			}
			it.Matter = id
			if it.stopTarget != "" {
				// The choice already has a stop button for this exact task.
				// Do not add an unconditional stop next to the confirmation.
				for j := range p.Doing {
					if p.Doing[j].Thread == it.stopTarget {
						p.Doing[j].Matter = ""
					}
				}
			}
			old := rows[id]
			detail := cmp.Or(it.Step, it.Detail)
			switch state {
			case "replied":
				state = deskOutcome(*it)
				if old.Result != "" {
					if old.State == delivered && it.changed.After(proofAt[id]) && state == undelivered {
						old.State, old.Detail = state, say.T("有新的改动，尚未核实上线")
						rows[id] = old
					}
					continue
				}
				if old.State == undelivered || (old.State != "" && old.State != resultIdle && state != undelivered && !it.Since.After(old.Since)) {
					continue
				}
				detail = cmp.Or(it.Outcome, it.Detail)
				if state == undelivered {
					detail = say.T("尚未核实上线")
				}
			case resultIdle:
				if old.ID != "" {
					continue
				}
			case resultFailed:
				if old.State == resultOwner || old.State == resultDoing {
					continue
				}
				if it.Phase != "failed" && it.Phase != "outcome_unknown" && it.Phase != "paused" && it.Phase != "paused_quota" {
					state = undelivered
				}
			case "waiting":
				if w := waits[it.WaitID]; w.Kind == "git" || w.Release {
					state = undelivered
				} else {
					state = resultDoing
				}
			}
			rows[id] = deskMatter{ID: id, Title: cmp.Or(old.Title, title), State: state, Detail: detail,
				Thread: it.Thread, Mission: it.Mission, Result: old.Result, Since: it.Since}
		}
	}
	list := make([]deskMatter, 0, len(rows))
	for _, r := range rows {
		list = append(list, r)
	}
	slices.SortFunc(list, func(a, b deskMatter) int { return cmp.Or(b.Since.Compare(a.Since), cmp.Compare(a.ID, b.ID)) })
	p.Desk = list
	return nil
}
