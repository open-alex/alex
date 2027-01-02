package hub

import (
	"cmp"
	"context"
	"slices"
	"time"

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
	shared  map[domain.ThreadID]bool             // the front desk sits or sat there, where one sentence has nothing to do with the next
	seat    domain.ThreadID                      // where it sits now
	working map[domain.ThreadID]domain.MissionID // what is being done there or waits to go on, and the goal it is for
	sent    map[domain.ThreadID]bool             // work that was handed out from there is not over, and its end comes back there
	asked   map[domain.ThreadID]store.Choice     // the question with buttons that is open there
	covers  store.DeskCovers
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
		shared:  map[domain.ThreadID]bool{},
		working: map[domain.ThreadID]domain.MissionID{},
		sent:    map[domain.ThreadID]bool{},
		asked:   map[domain.ThreadID]store.Choice{},
	}
	out.seat = readDesk(ctx, h).Thread
	for _, tid := range append(seats(ctx, h), out.seat) {
		out.shared[tid] = true
	}
	for _, lane := range [][]ProgressItem{p.Waiting, p.Doing} {
		for _, it := range lane {
			out.working[it.Thread] = it.Mission
		}
	}
	from, err := h.store.DeskSentFrom(ctx)
	if err != nil {
		return out, err
	}
	for _, lane := range [][]ProgressItem{p.Waiting, p.Doing, p.Owner} {
		for _, it := range lane {
			for _, asker := range from[it.Thread] {
				out.sent[asker] = out.sent[asker] || asker != it.Thread
			}
		}
	}
	open, err := h.store.OpenChoices(ctx, "")
	if err != nil {
		return out, err
	}
	for _, c := range open {
		out.asked[c.Thread] = c
	}
	if out.covers, err = h.store.DeskCovers(ctx); err != nil {
		return out, err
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
	t := d.threads[tid]
	if !t.Asked.After(r.At) {
		return true
	}
	for _, p := range r.Products { // one that was brought up to date keeps the time it was first made
		if p.Thread == tid && (!t.Asked.After(p.At) || t.Input != "" && p.Message == t.Input) {
			return true
		}
	}
	return false
}

// pickedFrom tells whether the last request there is what the owner picked when he was
// shown this result: what is done since is the next step of it, and no other matter.
func (d deskRecords) pickedFrom(r store.Result, tid domain.ThreadID) bool {
	picked := d.threads[tid].Picked
	return picked != "" && slices.ContainsFunc(r.Products, func(p store.Product) bool { return p.Thread == tid && p.Message == picked })
}

// isAt tells whether what a conversation is doing now is this result. One that it made for an
// earlier request is not being made any more. Where it made nothing for it yet, it still will.
func (d deskRecords) isAt(r store.Result, tid domain.ThreadID) bool {
	return d.currentResult(r, tid) || d.pickedFrom(r, tid) ||
		!slices.ContainsFunc(r.Products, func(p store.Product) bool { return p.Thread == tid })
}

// saidSince tells whether the owner has spoken there himself after that time.
func (d deskRecords) saidSince(tid domain.ThreadID, at time.Time) bool {
	return !d.shared[tid] && d.threads[tid].Said.After(at)
}

// seen tells of a result that was there to be looked at, and the owner has gone on talking in
// that conversation since. A plain answer is not listed any longer then, and nor is this. What
// is still to be delivered is no matter of looking at it.
func (d deskRecords) seen(r store.Result, state string) bool {
	switch state {
	case "replied", delivered:
	case unverified: // where nothing is ever released, no receipt will come
		if slices.ContainsFunc(r.Products, func(p store.Product) bool {
			return p.State != store.ProductReplaced && p.State != "dropped" && p.Commit != "" && !p.Untracked && (!p.Known || p.State != releaseLive)
		}) {
			return false
		}
	default:
		return false
	}
	return !slices.ContainsFunc(r.Products, func(p store.Product) bool { return !d.saidSince(p.Thread, p.Changed) })
}

// putDown tells of a note that has nothing to ask or to remind him of now: the conversation is
// at it, or has others at it, he has just answered there, or what it says is done he can look
// at or has passed. The seat at the front desk is no exception once it is left: what he says
// there from then on is about what is there. What asks for no more than a question that he has
// answered since is over for good. Where a question of it is open, that is the one thing to answer: what asks
// for the same is said there already, and what the conversation does itself goes on from his
// answer. Both are back when the question is closed and they are not.
func (d deskRecords) putDown(n store.DeskRemainder) bool {
	_, working := d.working[n.Thread]
	if c, open := d.asked[n.Thread]; open {
		if n.Own && n.Thread != d.seat && (c.Turn == n.Turn || c.At.After(n.Last)) {
			return true
		}
		if same, _ := d.covers.Of(asNote(c), n); same && n.Kind == "need_owner" {
			return true
		}
	}
	switch n.Kind {
	case "need_owner":
		return answeredThere(n, d.covers, working, n.Thread != d.seat && d.threads[n.Thread].Said.After(n.Last))
	case "review":
		return working || n.Made || d.saidSince(n.Thread, n.Last)
	case "missing": // an answer is an answer, also where the executor did not say what is left
		return working || n.Reply != ""
	}
	return working || d.sent[n.Thread]
}

// answeredThere tells of something he was asked to do that he has answered since, and the
// conversation goes on with that. Where he picked an option, and the note asks for nothing
// else, it is answered also after that. The home page goes by it as well, see needs.
func answeredThere(n store.DeskRemainder, covers store.DeskCovers, working, said bool) bool {
	if n.Picked {
		if same, _ := covers.Of(asNote(store.Choice{ID: n.Answer}), n); same {
			return true
		}
	}
	return working && (said || n.Picked)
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

// others has the conversations where nobody but a schedule, another agent or Alex itself
// asked for something. They are no records of the owner's, but what a schedule or Alex
// asked for him he sees and can close.
func (d deskRecords) others(ctx context.Context, h *Hub, rows map[string]deskMatter) (map[domain.ThreadID]store.DeskThread, error) {
	var ids []domain.ThreadID
	for _, r := range rows {
		if _, his := d.threads[r.Thread]; !his && r.Thread != "" && r.State != resultDoing && r.State != resultOwner {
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
