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
	reviewNote
	Classified bool                `json:"classified,omitempty"`
	Source     string              `json:"source,omitempty"`
	Reply      domain.MessageID    `json:"reply,omitempty"`
	Quote      string              `json:"quote,omitempty"`
	Version    string              `json:"version,omitempty"`
	History    []store.DeskVersion `json:"history,omitempty"`
	Remainder  string              `json:"remainder,omitempty"`
	Same       []deskMatter        `json:"same,omitempty"` // what other conversations wait for and is settled by this one
	Released   bool                `json:"released,omitempty"`
	Revision   int                 `json:"revision,omitempty"`
	Input      domain.MessageID    `json:"input,omitempty"`
	ID         string              `json:"id"`
	Title      string              `json:"title"`
	State      string              `json:"state"`
	Detail     string              `json:"detail,omitempty"`
	Summary    string              `json:"summary,omitempty"`
	Thread     domain.ThreadID     `json:"thread_id,omitempty"`
	Mission    domain.MissionID    `json:"mission_id,omitempty"`
	Result     string              `json:"result_id,omitempty"`
	Since      time.Time           `json:"since"`
	ReplyAt    time.Time           `json:"reply_at,omitzero"`
	LiveAt     time.Time           `json:"live_at,omitzero"`
}

const (
	undelivered = "undelivered"
	delivered   = "delivered"
	unverified  = "unverified"
)

// An edit seen during a turn may be a scratch file or a note. Only the
// checkout ledger knows whether work was actually left behind.
func deskHasChanges(it ProgressItem) bool {
	return len(it.Files) > 0 || it.uncommitted
}

func outstandingDetail(it ProgressItem) string {
	switch {
	case deskHasChanges(it):
		return say.T("还有未提交的改动")
	case it.staged:
		return say.T("只部署到了演练环境")
	default:
		return say.T("正在等待发布")
	}
}

func deskOutcome(it ProgressItem) string {
	switch {
	case deskHasChanges(it):
		return undelivered
	case it.Live == liveNow && it.LiveAt != nil && !it.changed.After(*it.LiveAt):
		return delivered
	case it.Live == liveQueued || it.staged:
		return undelivered
	case it.integrated:
		return unverified
	}
	return "replied"
}

// A single confirmed outstanding commit takes precedence over unverified
// commits. A separate file or finding cannot vouch for any of them.
func deskProducts(r store.Result) (state, detail string) {
	var found, shipped, pending, staged, unknown, excluded, reply bool
	for _, p := range r.Products {
		if p.State == store.ProductReplaced || p.State == "dropped" {
			continue
		}
		found = true
		switch {
		case p.State == releaseFailed || p.State == releaseHeld:
			return resultFailed, cmp.Or(p.Reason, say.T("发布未通过"))
		case p.State == "staging":
			staged = true
		case p.State == "queued" || p.State == "checking":
			pending = true
		case p.Commit != "" || p.Kind == "code":
			if p.State == store.ProductCommitted && p.Excluded {
				excluded = true
			} else if !p.Known || p.State != releaseLive {
				unknown = true
			} else {
				shipped = true
			}
		case p.State == "draft" || p.Asset == "" && p.Kind != "finding" && (!p.Known || p.State != "in_effect"):
			reply = true
		}
	}
	switch {
	case excluded:
		return undelivered, say.T("未在发布记录中匹配到这个提交")
	case pending:
		return undelivered, say.T("正在等待发布")
	case staged:
		return undelivered, say.T("只部署到了演练环境")
	case unknown:
		return unverified, say.T("已提交，尚未核实上线")
	// A draft of notes beside code that is live does not take that back.
	case shipped:
		return delivered, ""
	case reply:
		return "replied", ""
	case found:
		return delivered, ""
	}
	return "", ""
}

func deskOwner(it ProgressItem) bool {
	return it.Delay != nil || it.Unsent != nil || it.Approval != "" || it.Choice != nil || it.GroupAsk != nil || it.Phase == "copy" ||
		it.Phase == "confirm" || it.Phase == "waiting_approval" || it.Mission != "" && it.Generation != "" && it.Phase != "failed" && it.Phase != "outcome_unknown" && it.Phase != "paused"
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

// Release updates also move r.Changed. Use the registration time for the
// summary, and only current, verified code for the delivery timestamp.
func resultTimes(r store.Result, releases map[string]time.Time) (reply, live time.Time) {
	if r.Summary != "" {
		reply = r.At
	}
	for _, p := range r.Products {
		if p.State == store.ProductReplaced || p.State == "dropped" {
			continue
		}
		if !reply.IsZero() && p.At.After(reply) {
			reply = p.At
		}
		if !p.Known || p.State != releaseLive || (p.Commit == "" && p.Kind != "code") {
			continue
		}
		at := releases[p.Commit]
		// A direct receipt updates both timestamps together. Batch discovery
		// preserves the original times, which cannot date a release.
		if at.IsZero() && p.Changed.Equal(r.Changed) && p.Changed.After(p.At) {
			at = p.Changed
		}
		if at.After(live) {
			live = at
		}
	}
	return reply, live
}

// A wake may still be armed until the next check. The owner can already
// see why publication stopped, without firing the wake or declaring delivery.
func releaseProblem(state, reason string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(reason), "\n")
	why := plainLabel(first, 60)
	switch state {
	case releaseFailed:
		if why != "" {
			return say.T("没过检查：%s", why)
		}
		return say.T("没过检查，没有上线")
	case releaseHeld:
		if why != "" {
			return say.T("发布扣住了：%s", why)
		}
		return say.T("发布扣住了")
	}
	return ""
}

// ofOneGoal makes one matter of all that was made for a goal: it is one thing that he wants,
// however many things come of it. Each stays on its own on the page of the goal.
func ofOneGoal(results []store.Result, titles map[domain.MissionID]string) []store.Result {
	at := map[domain.MissionID]int{}
	var out []store.Result
	for _, r := range results { // the latest first
		i, more := at[r.Mission]
		if !more || r.Mission == "" {
			at[r.Mission] = len(out)
			out = append(out, r)
			continue
		}
		one := &out[i]
		one.Title = cmp.Or(titles[r.Mission], one.Title)
		one.Products = slices.Concat(one.Products, r.Products)
		one.Guessed = false
	}
	return out
}

func showDesk(ctx context.Context, h *Hub, d frontDesk, p *Progress) error {
	tips := map[string]string{}
	releases := map[string]time.Time{}
	boards := map[string]publishingBoard{}
	for _, board := range readBoards(h.cfg.HomeDir) {
		boards[board.name] = board
		for _, entry := range board.items {
			if entry.State == releaseLive && entry.At != "" {
				at, _ := time.Parse(time.RFC3339, entry.At)
				for _, commit := range append(entry.includes, entry.Commit) {
					if commit != "" && at.After(releases[commit]) {
						releases[commit] = at
					}
				}
			}
		}
		if live := latestLive(board); live.Commit != "" {
			tips[board.name] = live.Commit
		}
	}
	results, err := h.store.DeskResults(ctx, tips)
	if err != nil {
		return err
	}
	results = ofOneGoal(results, p.goalTitles)
	parents, words, err := h.store.DeskOrigins(ctx, append(seats(ctx, h), d.Thread))
	if err != nil {
		return err
	}
	records, err := readDeskRecords(ctx, h, p)
	if err != nil {
		return err
	}
	var ids []domain.ThreadID
	for _, lane := range [][]ProgressItem{p.Owner, p.Interrupted, p.Doing, p.Waiting, p.Replied, p.Done, p.Idle, records.past} {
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
		if mid != "" || tid == "" {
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
	// Like resultOutlines, attach live progress to the most recent result of
	// the conversation. Keep distinct, explicitly recorded results separate.
	latest := map[domain.ThreadID]string{}

	waits := map[domain.TriggerID]WaitInfo{}
	releasesByGoal := map[domain.MissionID]WaitInfo{}
	for _, w := range p.Conditions {
		waits[w.ID] = w
		if w.State == "waiting" && w.Release {
			releasesByGoal[w.Mission] = w
		}
	}
	for _, r := range results {
		// WaitedCommit also creates an unnamed result for the same commit.
		// Keep the mission's controls and detail link, without a second task.
		if r.Guessed && len(r.Products) == 1 {
			product := r.Products[0]
			if w, ok := releasesByGoal[product.Mission]; ok && w.Thread == product.Thread && strings.EqualFold(product.Commit, w.Commit) {
				continue
			}
		}
		state, detail := deskProducts(r)
		if state == "" {
			continue
		}
		// All that was made for a goal stands in the row of the goal, whichever turn made it.
		current := r.Mission != "" || records.currentResult(r, r.Thread)
		if records.seen(r, state) {
			goal, working := records.working[r.Thread]
			if !working || goal != r.Mission || !records.pickedFrom(r, r.Thread) {
				continue
			}
			current = true
		}
		id := key(r.Thread, r.Mission)
		if _, exists := rows[id]; exists {
			id = r.ID
		}
		if !current {
			// The receipt still belongs to the previous request.
			id = r.ID
		}
		row := deskMatter{ID: id, Title: r.Title, State: state, Detail: cmp.Or(detail, r.Summary), Thread: r.Thread, Mission: r.Mission, Result: r.ID, Since: r.Changed}
		if state == unverified {
			row.Summary = r.Summary
		}
		if state == delivered {
			row.ReplyAt, row.LiveAt = resultTimes(r, releases)
			row.Released = slices.ContainsFunc(r.Products, func(p store.Product) bool {
				return p.Known && p.State == releaseLive && (p.Commit != "" || p.Kind == "code")
			})
		}
		rows[id] = row
		if r.Thread != "" && current {
			latest[r.Thread] = cmp.Or(latest[r.Thread], id)
		}
		for _, product := range r.Products {
			if product.Thread == "" || !records.currentResult(r, product.Thread) {
				continue
			}
			latest[product.Thread] = cmp.Or(latest[product.Thread], id)
		}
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
		{records.past, "replied"}, {p.Idle, resultIdle}, {p.Done, "replied"}, {p.Replied, "replied"},
		{p.Interrupted, resultFailed}, {p.Waiting, "waiting"},
		{p.Doing, resultDoing}, {p.Owner, resultOwner},
	} {
		for i := range lane.items {
			source := &lane.items[i]
			if source.Phase == "done" && source.Mission != "" {
				continue
			}
			it, state := records.outcome(*source, lane.state)
			if records.threads[it.Thread].Settled && it.Mission == "" && state != resultOwner && state != resultDoing && state != "waiting" {
				continue
			}
			if state == resultFailed && it.Mission == "" && retried[it.Thread] {
				continue
			}
			target := cmp.Or(it.stopTarget, it.Thread)
			id := cmp.Or(latest[target], key(target, it.Mission), string(it.Trigger), it.Message)
			if it.Mission != "" && rows[id].Mission != it.Mission {
				id = string(it.Mission)
			}
			// Two terminal requests in one topic can be settled independently.
			if it.Mission == "" && it.Thread != "" && latest[target] == "" && parents[it.Thread] == "" && !retried[it.Thread] && (state == "replied" || state == resultFailed) {
				id = string(it.Thread)
			}
			if it.GroupAsk != nil {
				id = it.GroupAsk.ID
			}
			title := it.Title
			if text, seat := words[it.Thread]; seat && it.Thread != "" && it.Mission == "" {
				if text == "" && (lane.state == "replied" || state == resultDoing) {
					continue
				}
				title = cmp.Or(titleFrom(text), title)
			}
			if topic := topics[it.Thread]; topic != nil && it.Mission == "" && id == string(topic.ID) {
				title = topic.Title
			}
			source.Matter = id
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
				state = deskOutcome(it)
				if old.Result != "" {
					// A later reply, edit timestamp or old wait cannot undo
					// the live receipts of all current products.
					if old.State != resultFailed && (deskHasChanges(it) || old.State != delivered && state == undelivered) {
						old.State, old.Detail, old.Released = state, outstandingDetail(it), false
						rows[id] = old
					}
					continue
				}
				if old.State == undelivered || (old.State != "" && old.State != resultIdle && state != undelivered && !it.Since.After(old.Since)) {
					continue
				}
				detail = cmp.Or(it.Outcome, it.Detail)
				// A lane label is not an answer. Leave the title as the fallback.
				if it.Outcome == "" && it.Detail == say.T("已回复") {
					detail = ""
				}
				if state == undelivered {
					detail = outstandingDetail(it)
				}
				if it.quiet && state == "replied" { // a check that found nothing is no result for him to look at
					state = "answer_only"
				}
			case resultIdle:
				if deskHasChanges(it) {
					state, detail = undelivered, outstandingDetail(it)
				} else if old.ID != "" {
					continue
				}
			case resultFailed:
				if old.State == resultOwner || old.State == resultDoing {
					continue
				}
				if it.Phase != "failed" && it.Phase != "outcome_unknown" && it.Phase != "paused" && it.Phase != "paused_quota" {
					state = deskOutcome(it)
				}
			case "waiting":
				w := waits[it.WaitID]
				if w.Release && w.published == releaseLive && old.State == delivered {
					continue
				}
				if w.Release {
					entry, _ := boards[w.board].find(w.Commit)
					if reason := releaseProblem(entry.State, entry.Reason); reason != "" {
						state, detail = resultFailed, reason
					}
				}
			}
			row := deskMatter{ID: id, Title: cmp.Or(old.Title, title), State: state, Detail: detail,
				Thread: it.Thread, Mission: it.Mission, Result: old.Result, Since: it.Since}
			row.Released = state == delivered
			if state == delivered && it.LiveAt != nil && it.Outcome != "" {
				row.ReplyAt, row.LiveAt = it.OutcomeAt, *it.LiveAt
			}
			rows[id] = row
		}
	}
	// What a retry stands for, or a result that is listed, is there already.
	p.Shelved = records.shelved(p, d.On, func(tid domain.ThreadID) bool { return retried[tid] || latest[tid] != "" })
	remaining, err := h.store.DeskRemainders(ctx, "")
	if err != nil {
		return err
	}
	// The legacy progress page also has a recent replies lane. The desk
	// already represents this exact request with independently actionable rows.
	for i := range p.Done {
		it := &p.Done[i]
		if it.Phase == "replied" && it.Mission == "" && records.threads[it.Thread].Recorded && deskOutcome(*it) == "replied" {
			it.Recorded = true
		}
	}
	config := readClassifier(ctx, h)
	sortOn := config.On && config.DeskSort
	list := make([]deskMatter, 0, len(rows)+len(remaining))
	for _, item := range remaining {
		if records.putDown(item) {
			continue
		}
		row := deskMatter{ID: item.ID, Thread: item.Thread, Title: item.Title, Since: item.At, State: resultFailed, Remainder: item.Kind, Source: item.Source, Reply: item.Reply, Version: item.Version, History: item.History}
		switch item.Kind {
		case "need_owner":
			row.State = resultOwner
		case "pending":
			row.Detail = say.T("停下了，没有在接着做")
		case "review":
			row.State = "replied"
		case store.RemainderLeft:
			row.State, row.Detail = "waiting", say.T("你定了先放着，有新情况再提醒。")
		case "missing":
			if sortOn {
				groupReply(&row, item.Verdict)
			}
			if !row.Classified {
				row.Detail = say.T("没交代")
			}
		}
		list = append(list, row)
	}
	others, err := records.others(ctx, h, rows)
	if err != nil {
		return err
	}
	for _, r := range rows {
		// A reply with separately actionable items must not reappear as
		// another task when its last item is closed.
		if r.State == "replied" && r.Mission == "" && r.Result == "" && records.threads[r.Thread].Recorded {
			continue
		}
		records.actions(&r, p)
		if o, ok := others[r.Thread]; ok && r.Mission == "" && r.Result == "" {
			if o.Part || r.State == "replied" && (o.Settled || o.Begun == "other") {
				continue // whoever asked has the answer
			}
			if r.State == "replied" {
				r.Input = o.Input
			}
		}
		if t := records.threads[r.Thread]; sortOn && r.State == "replied" && r.Mission == "" && r.Result == "" && t.Verdict != "" {
			groupReply(&r, t.Verdict)
			r.Source, r.Reply, r.Since = t.Title, t.Reply, t.Asked
		}
		list = append(list, r)
	}
	var replies []domain.MessageID
	for _, r := range list {
		if r.State == resultOwner && r.Reply != "" {
			replies = append(replies, r.Reply)
		}
	}
	if len(replies) > 0 {
		words, err := h.store.Words(ctx, replies, 0)
		if err != nil {
			return err
		}
		for i := range list {
			r := &list[i]
			if m, ok := words[r.Reply]; ok && m.ThreadID == r.Thread && !m.Recalled && r.State == resultOwner {
				r.Quote = deskQuote(r.Title, m.Content)
			}
		}
	}
	list = oncePerAsk(list, records.covers)
	slices.SortFunc(list, func(a, b deskMatter) int { return cmp.Or(b.Since.Compare(a.Since), cmp.Compare(a.ID, b.ID)) })
	p.Desk = list
	return deskReviews(ctx, h, p, results)
}
