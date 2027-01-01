package hub

import (
	"cmp"
	"context"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// The recent activity lanes are deliberately time-limited. The owner's
// outstanding work is not. Read the last request even when no instruction
// made it onto a device, and preserve the existing controls on live rows.
type deskRecords struct {
	threads map[domain.ThreadID]store.DeskThread
	goals   map[domain.MissionID]store.DeskThread
	latest  map[domain.MissionID]store.DeskThread
	past    []ProgressItem
}

func unfinished(t store.DeskThread) bool {
	switch t.Status {
	case "failed", "paused_quota", "interrupted", "outcome_unknown":
		return true
	}
	return t.Input != "" && !t.Answered
}

func readDeskRecords(ctx context.Context, h *Hub, p *Progress) (deskRecords, error) {
	out := deskRecords{
		threads: map[domain.ThreadID]store.DeskThread{},
		goals:   map[domain.MissionID]store.DeskThread{},
		latest:  map[domain.MissionID]store.DeskThread{},
	}
	threads, err := h.store.DeskThreads(ctx)
	if err != nil {
		return out, err
	}
	current := map[domain.ThreadID]bool{}
	for _, lane := range [][]ProgressItem{p.Owner, p.Doing, p.Waiting, p.Interrupted, p.Done, p.Replied, p.Idle} {
		for _, it := range lane {
			current[it.Thread] = true
		}
	}
	for _, t := range threads {
		out.threads[t.ID] = t
		if t.Mission != "" {
			if t.InputRow > out.latest[t.Mission].InputRow {
				out.latest[t.Mission] = t
			}
			// A successful answer elsewhere cannot settle a failed conversation.
			old, ok := out.goals[t.Mission]
			if !ok || !unfinished(old) && unfinished(t) {
				out.goals[t.Mission] = t
			}
			continue
		}
		if current[t.ID] || t.Settled {
			continue
		}
		out.past = append(out.past, ProgressItem{Thread: t.ID, Title: feishu.CleanThreadTitle(t.Title), Phase: "replied", Detail: say.T("已回复"), Since: t.At})
	}
	return out, nil
}

// A result can be set up with a goal before its first instruction. A
// release update can arrive after the owner has started a different turn.
// Date the work by the products, never by the time the receipt was read.
func (d deskRecords) currentResult(r store.Result, tid domain.ThreadID) bool {
	asked := d.threads[tid].Asked
	if !asked.After(r.At) {
		return true
	}
	for _, p := range r.Products {
		if p.Thread == tid && !asked.After(p.At) {
			return true
		}
	}
	return false
}

func (d deskRecords) outcome(it ProgressItem, state string) (ProgressItem, string) {
	t := d.threads[it.Thread]
	if it.Mission != "" {
		t = d.goals[it.Mission]
	}
	if state == resultIdle || state == "replied" || state == resultOwner && !deskOwner(it) && it.Phase == "review" {
		if t.ID != "" {
			it.Thread = t.ID
			if t.At.After(it.Since) {
				it.Since = t.At
			}
		}
		if it.LiveAt != nil && t.Asked.After(*it.LiveAt) {
			it.Live, it.LiveAt = "", nil
		}
		switch {
		case unfinished(t):
			it.Phase, it.Detail = "failed", say.T("上一轮没有收到答复")
			if t.Status == "interrupted" {
				it.Detail = say.T("你停止了上一轮，还没有安排下一步。")
			}
			if t.Status == "failed" || t.Status == "outcome_unknown" || t.Status == "paused_quota" {
				it.Detail = say.T("上一轮没做完，还没有安排下一步。")
			}
			return it, resultFailed
		case t.Answered:
			if state != "replied" {
				it.Detail = say.T("已回复")
			}
			return it, "replied"
		case state == resultIdle:
			return it, resultIdle
		}
	}
	if state == resultOwner && !deskOwner(it) {
		state = resultFailed
	}
	return it, state
}

// shelved is what broke off and is in no other list: he put it aside, or the
// pages without a desk have stopped asking him about it. It can still go on.
func (d deskRecords) shelved(p *Progress, desk bool, taken func(domain.ThreadID) bool) (out []ProgressItem) {
	going := map[domain.ThreadID]bool{}
	for _, lane := range [][]ProgressItem{p.Owner, p.Doing, p.Waiting, p.Interrupted} {
		for _, it := range lane {
			going[it.Thread] = true
		}
	}
	for _, t := range d.threads {
		if t.Mission != "" || going[t.ID] || taken(t.ID) || !unfinished(t) || !t.Dropped && (desk || t.Settled) {
			continue
		}
		it, _ := d.outcome(ProgressItem{Thread: t.ID, Title: feishu.CleanThreadTitle(t.Title), Since: t.At}, "replied")
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b ProgressItem) int {
		return cmp.Or(b.Since.Compare(a.Since), cmp.Compare(a.Thread, b.Thread))
	})
	return out
}

// others has the answers nobody but a schedule, another agent or Alex itself
// asked for. They are no records of the owner's, but he sees them and can close them.
func (d deskRecords) others(ctx context.Context, h *Hub, rows map[string]deskMatter) (map[domain.ThreadID]store.DeskThread, error) {
	var ids []domain.ThreadID
	for _, r := range rows {
		if _, his := d.threads[r.Thread]; !his && r.Thread != "" && r.State == "replied" {
			ids = append(ids, r.Thread)
		}
	}
	return h.store.DeskOthers(ctx, ids)
}

func (d deskRecords) actions(row *deskMatter, p *Progress) {
	if row.State == resultDoing || row.State == resultOwner {
		return
	}
	if row.Mission != "" {
		// A previous result may still need a decision after the next request.
		// Settling just that result must not close the current goal.
		if row.Result != "" && row.ID != string(row.Mission) {
			return
		}
		row.Revision = p.openGoals[row.Mission]
		row.Input = d.latest[row.Mission].Input
		row.Thread = cmp.Or(row.Thread, d.goals[row.Mission].ID)
	} else if t := d.threads[row.Thread]; t.Mission == "" {
		row.Input = t.Input
	}
}
