package hub

import (
	"cmp"
	"context"
	"slices"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// asNote is a question with buttons as what it asks him to do. Its words never change.
func asNote(c store.Choice) store.DeskRemainder {
	return store.DeskRemainder{ID: c.ID, Version: c.ID, Kind: "need_owner", Thread: c.Thread, Title: c.Question, Source: c.Title}
}

// compareAsks finds what several conversations wait for him to do. A question with buttons is
// answered where it is asked, whatever is like it elsewhere, so it is only compared with what
// its own conversation put down for him as well. One that he has answered is compared with what
// the same turn put down, which may ask for no more than that. Without an answer, two things stay two.
func compareAsks(ctx context.Context, h *Hub) {
	defer meetTurn(h, "asks")()
	c := readClassifier(ctx, h)
	if !c.On || !containsCandidate(c.Candidates, onThisDevice) {
		return
	}
	list, err := h.store.DeskRemainders(ctx, "")
	if err != nil {
		return
	}
	covers, err := h.store.DeskCovers(ctx)
	if err != nil {
		return
	}
	threads := map[domain.ThreadID]domain.Thread{}
	var asks []store.DeskRemainder
	for _, d := range list {
		if d.Kind != "need_owner" {
			continue
		}
		if _, ok := threads[d.Thread]; !ok {
			if threads[d.Thread], err = h.store.GetThread(ctx, d.Thread); err != nil {
				return
			}
		}
		if h.localProfileAllowed(ctx, threads[d.Thread]) {
			asks = append(asks, d)
		}
	}
	todo := func(d store.DeskRemainder) decide.ToDo {
		return decide.ToDo{From: plainLabel(feishu.CleanThreadTitle(d.Source), 120), Asks: d.Title}
	}
	open, err := h.store.OpenChoices(ctx, "")
	if err != nil {
		return
	}
	var questions []store.DeskRemainder
	for _, c := range open {
		questions = append(questions, asNote(c))
	}
	still := len(questions)
	for _, d := range asks {
		if !d.Picked || slices.ContainsFunc(questions, func(q store.DeskRemainder) bool { return q.ID == d.Answer }) {
			continue
		}
		c, err := h.store.GetChoice(ctx, d.Answer)
		if err != nil {
			return
		}
		questions = append(questions, asNote(c))
	}
	for i, wide := range slices.Concat(questions, asks) {
		for _, narrow := range asks {
			if i >= still && i < len(questions) && narrow.Answer != wide.ID {
				continue
			}
			if _, known := covers.Of(wide, narrow); known || (wide.Thread == narrow.Thread) != (i < len(questions)) {
				continue
			}
			v, ok := inPassing(ctx, h, decide.Covers(todo(wide), todo(narrow)), onThisDevice, addressPatience)
			if !ok || !stillLocal(ctx, h, v, threads[wide.Thread], false) || !stillLocal(ctx, h, v, threads[narrow.Thread], false) {
				return
			}
			yes := v.Choice == decide.NothingLeft && v.Sure >= decide.CoversSure
			if err = h.store.KeepDeskCover(ctx, wide, narrow, yes); err != nil {
				return
			}
			if yes {
				h.bus.Publish("thread.updated", map[string]any{"thread_id": wide.Thread})
			}
		}
	}
}

// oncePerAsk puts what one act of his settles into one row. The row is that of the widest
// wording, and only what that one settles itself stands under it: to close the row closes
// nothing that he has not done. He has waited since the first of them.
func oncePerAsk(list []deskMatter, covers store.DeskCovers) []deskMatter {
	settles := func(wide, narrow deskMatter) bool {
		yes, _ := covers.Of(store.DeskRemainder{ID: wide.ID, Version: wide.Version}, store.DeskRemainder{ID: narrow.ID, Version: narrow.Version})
		return yes && wide.Thread != narrow.Thread
	}
	under := map[string][]deskMatter{}
	var asks []deskMatter
	for _, r := range list {
		if r.Remainder == "need_owner" && r.State == resultOwner {
			asks = append(asks, r)
		}
	}
	for _, wide := range asks {
		for _, narrow := range asks {
			if settles(wide, narrow) {
				under[wide.ID] = append(under[wide.ID], narrow)
			}
		}
	}
	slices.SortFunc(asks, func(a, b deskMatter) int {
		return cmp.Or(cmp.Compare(len(under[b.ID]), len(under[a.ID])), a.Since.Compare(b.Since), cmp.Compare(a.ID, b.ID))
	})
	rows, taken := map[string]deskMatter{}, map[string]bool{}
	for _, lead := range asks {
		if taken[lead.ID] {
			continue
		}
		taken[lead.ID] = true
		for _, r := range under[lead.ID] {
			if taken[r.ID] {
				continue
			}
			taken[r.ID] = true
			lead.Same = append(lead.Same, r)
			if r.Since.Before(lead.Since) {
				lead.Since = r.Since
			}
		}
		rows[lead.ID] = lead
	}
	out := make([]deskMatter, 0, len(list))
	for _, r := range list {
		lead, isLead := rows[r.ID]
		if isLead {
			r = lead
		}
		if isLead || !taken[r.ID] {
			out = append(out, r)
		}
	}
	return out
}
