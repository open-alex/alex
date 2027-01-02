package hub

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// How a matter is after one of its turns. The front desk tells the owner of work that goes on in
// other conversations, and that a turn has ended says nothing about the work. All of it goes by
// what was put on record: what it waits for, what is left, and what he has to decide. The words of
// an answer are never looked at. Where nothing was put on record it goes on.
const (
	standsOwner    = resultOwner  // he has to say or do something
	standsBroke    = "broke"      // the turn itself did not get to its end
	standsFailed   = resultFailed // it did not pass the checks before the release
	standsShipping = "shipping"   // it is made, and waits for its release
	standsGoesOn   = "progress"
	standsDone     = resultDone // nothing is left, and what had to go live is live and was checked
)

// needNote is something that he was asked to do, with what settles exactly that wording.
type needNote struct {
	ID      string `json:"id,omitempty"` // none for an approval
	Version string `json:"version,omitempty"`
	Title   string `json:"title,omitempty"`
}

// matterRecords is what the rows of a page go by.
type matterRecords struct {
	notes    map[string]store.TurnNotes
	open     map[domain.ThreadID][]store.DeskRemainder
	waits    map[domain.ThreadID][]store.ThreadWait
	made     map[domain.ThreadID][]store.Product
	missions map[domain.MissionID]domain.Mission
	boards   []publishingBoard
	covers   store.DeskCovers
	waiting  map[domain.ThreadID]bool // for whatever it is
}

// stand says of each answer how its matter is. One that another turn has followed since keeps what
// was so when it ended, as he has read it. The last one of its conversation is as things are now.
func (b *timeline) stand(ctx context.Context, rows []*timelineRow) error {
	if !b.desk.On {
		return nil
	}
	var turns []string
	var threads []domain.ThreadID
	var missions []domain.MissionID
	var ids []domain.MessageID
	for _, r := range rows {
		if r.Kind == "news" {
			r.Brief = briefOf(r.Text)
		}
		if r.step == nil || r.Kind != "answer" && r.Kind != "failed" {
			continue
		}
		for _, t := range r.step.turns {
			turns = append(turns, t.ID)
		}
		if !slices.Contains(threads, r.Thread.ID) {
			threads = append(threads, r.Thread.ID)
		}
		if r.Thread.Mission != "" {
			missions = append(missions, r.Thread.Mission)
		}
		if r.Kind == "answer" && r.Report == "" && r.step.answer != nil {
			ids = append(ids, r.line.ID)
		}
	}
	if len(threads) == 0 {
		return nil
	}
	s, err := b.matterRecords(ctx, turns, threads, missions)
	if err != nil {
		return err
	}
	whole, err := b.h.store.Words(ctx, ids, 0)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.step == nil || r.Kind != "answer" && r.Kind != "failed" {
			continue
		}
		r.AtDesk = !r.DeskWork && slices.ContainsFunc(r.said, func(l store.TalkLine) bool { return l.AtDesk })
		if m, ok := whole[r.line.ID]; ok {
			r.Brief = briefOf(lastAnswer(r, m.Content, m.Truncated))
		}
		last := b.latest(r.Thread.ID) == r
		if !r.Thread.Desk || r.woken() {
			r.Needs = b.needs(s, r, last && !r.Thread.Desk) // at the desk only what this turn put down
		}
		if r.Stands = b.standsAt(s, r, last); r.Stands != standsDone || !last {
			continue
		}
		// Asked only of what would be over otherwise.
		if goal := pursuitNow(ctx, b.h, s.missions[r.Thread.Mission]); goal.active() {
			r.Stands = standsGoesOn
		}
	}
	if err = b.toldTo(ctx, rows); err != nil {
		return err
	}
	return b.askedFor(ctx, rows)
}

func (b *timeline) matterRecords(ctx context.Context, turns []string, threads []domain.ThreadID, missions []domain.MissionID) (s matterRecords, err error) {
	s = matterRecords{open: map[domain.ThreadID][]store.DeskRemainder{}, waits: map[domain.ThreadID][]store.ThreadWait{}, missions: map[domain.MissionID]domain.Mission{},
		boards: readBoards(b.h.cfg.HomeDir), waiting: map[domain.ThreadID]bool{}}
	if s.notes, err = b.h.store.NotesOf(ctx, turns); err != nil {
		return s, err
	}
	open, err := b.h.store.DeskRemainders(ctx, "")
	if err != nil {
		return s, err
	}
	for _, n := range open {
		s.open[n.Thread] = append(s.open[n.Thread], n)
	}
	if s.covers, err = b.h.store.DeskCovers(ctx); err != nil {
		return s, err
	}
	waits, err := b.h.store.ThreadWaits(ctx, threads)
	if err != nil {
		return s, err
	}
	for _, w := range waits {
		s.waits[w.Thread], s.waiting[w.Thread] = append(s.waits[w.Thread], w), s.waiting[w.Thread] || !w.Ended
	}
	if s.made, err = b.h.store.MadeIn(ctx, threads); err != nil {
		return s, err
	}
	goals, err := b.h.store.MissionsNamed(ctx, missions)
	if err != nil {
		return s, err
	}
	for _, m := range goals {
		s.missions[m.ID] = m
	}
	return s, nil
}

// needs is what he was asked to do and has not done. It is the same as on the list of what waits
// for him, see putDown.
func (b *timeline) needs(s matterRecords, r *timelineRow, last bool) (out []needNote) {
	id := r.Thread.ID
	said := b.talks[id].SaidThere()
	for _, n := range s.open[id] {
		if n.Kind != "need_owner" || !last && !slices.ContainsFunc(r.step.turns, func(t *store.TalkTurn) bool { return t.ID == n.Turn }) {
			continue
		}
		if answeredThere(n, s.covers, b.goesOn(id) != "" || s.waiting[id], id != b.desk.Thread && said.After(n.Last)) {
			continue
		}
		out = append(out, needNote{ID: n.ID, Version: n.Version, Title: n.Title})
	}
	if last && b.goesOn(id) == "owner" {
		out = append(out, needNote{})
	}
	return out
}

func (b *timeline) standsAt(s matterRecords, r *timelineRow, last bool) string {
	id := r.Thread.ID
	switch {
	case len(r.Needs) > 0 || r.Choice != nil && r.Choice.State == store.ChoiceOpen:
		return standsOwner
	case r.Kind == "failed" && (r.Stop == nil || r.Stop.Wait == ""):
		return standsBroke
	case r.Kind == "failed" || r.Half: // it goes on by itself
		return standsGoesOn
	case last && s.missions[r.Thread.Mission].Status == domain.MissionCompleted: // he has said so
		return standsDone
	}
	if state := s.release(r, last); state != "" {
		return state
	}
	turn := r.step.turn
	if turn == nil || !s.notes[turn.ID].Wrapped {
		return standsGoesOn
	}
	made := s.made[id]
	if last {
		left := slices.ContainsFunc(s.open[id], func(n store.DeskRemainder) bool { return n.Kind != "review" })
		if left || b.goesOn(id) != "" || s.waiting[id] {
			return standsGoesOn
		}
	} else if made = madeBy(r, made); s.notes[turn.ID].Left {
		return standsGoesOn
	}
	// A commit that is live has still to be looked at there. Files that nobody handed in may be anywhere.
	state, _ := deskProducts(store.Result{Products: made})
	unseen := slices.ContainsFunc(made, func(p store.Product) bool {
		return (p.Commit != "" || p.Kind == "code") && (p.Checked == "" || p.Unchecked != "")
	})
	if state != delivered && (state != "" || len(r.Files) > 0) || unseen {
		return standsGoesOn
	}
	return standsDone
}

// release is how far what the turn made is on its way out, as long as that is what it is about.
func (s matterRecords) release(r *timelineRow, last bool) string {
	began := []domain.MessageID{r.step.input}
	for _, l := range r.said {
		began = append(began, l.ID)
	}
	var mine bool
	for _, w := range slices.Backward(s.waits[r.Thread.ID]) {
		if w.Kind != "release" {
			continue
		}
		set := slices.ContainsFunc(r.step.turns, func(t *store.TalkTurn) bool { return w.SetBy(t.ID, began...) })
		if !last {
			mine = mine || set
			continue
		}
		if w.Ended {
			continue
		}
		k := slices.IndexFunc(s.boards, func(b publishingBoard) bool { return b.name == w.Board })
		if k < 0 {
			return standsShipping
		}
		switch it, _ := s.boards[k].find(w.Commit); it.State {
		case releaseFailed, releaseHeld:
			return standsFailed
		case releaseLive: // and it is about to go on and look at it
			return standsGoesOn
		}
		return standsShipping
	}
	if !last {
		if mine {
			return standsShipping
		}
		return ""
	}
	// Nothing wakes it. What it made last tells.
	for _, p := range s.made[r.Thread.ID] {
		if p.Commit == "" && p.Kind != "code" {
			continue
		}
		switch p.State {
		case releaseFailed, releaseHeld:
			return standsFailed
		case "queued", "checking":
			return standsShipping
		}
		return ""
	}
	return ""
}

// madeBy is what was handed in while a turn was at it.
func madeBy(r *timelineRow, all []store.Product) []store.Product {
	from, to := r.step.from, r.At.Add(time.Minute)
	if first := r.step.turns[0].Began; !first.IsZero() {
		from = first
	}
	return slices.DeleteFunc(slices.Clone(all), func(p store.Product) bool { return p.At.Before(from) || p.At.After(to) })
}

// latest is the last that came of a conversation.
func (b *timeline) latest(in domain.ThreadID) (last *timelineRow) {
	for _, here := range b.rows[in] {
		for _, r := range here {
			if (r.Kind == "answer" || r.Kind == "failed") && (last == nil || r.At.After(last.At)) {
				last = r
			}
		}
	}
	return last
}

// goesOn is the state of the turn that is under way in a conversation, if one is.
func (b *timeline) goesOn(in domain.ThreadID) (state string) {
	for _, t := range b.talks[in].Turns {
		if at, ok := b.live[t.ID]; ok {
			state = at.state
		}
	}
	return state
}

func briefOf(text string) string {
	if text = strings.TrimSpace(text); text == "" {
		return ""
	}
	return conclusion(text)
}

// askedFor adds what he had said to the rows that answer no sentence on the page: a turn that
// Alex began by itself, or an answer to something he wrote on the page of that conversation.
func (b *timeline) askedFor(ctx context.Context, rows []*timelineRow) error {
	var ids []domain.MessageID
	for _, r := range rows {
		if r.step != nil && len(r.said) == 0 && r.asked != nil {
			ids = append(ids, r.asked.ID)
		}
	}
	words, err := b.h.store.Words(ctx, ids, saidShown)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.step == nil || len(r.said) > 0 || r.asked == nil {
			continue
		}
		if m, ok := words[r.asked.ID]; ok && !m.Recalled {
			short, _ := firstLetters(strings.Join(strings.Fields(feishu.CleanThreadTitle(m.Content)), " "), 40)
			r.Asked = &saidShort{ID: m.ID, Text: cmp.Or(short, string(m.ID))}
		}
	}
	return nil
}
