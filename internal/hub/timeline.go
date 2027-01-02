package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	gast "github.com/yuin/goldmark/ast"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	timelinePage  = 60
	timelineMost  = 200
	saidShown     = 2000 // letters of what the owner said
	answerShown   = 200  // up to that long an answer is shown as it is
	conclusionMax = 80
)

type timelineThread struct {
	Desk    bool             `json:"desk,omitempty"`
	ID      domain.ThreadID  `json:"id"`
	Title   string           `json:"title"`
	Mission domain.MissionID `json:"mission_id,omitempty"`
	Topic   *store.Topic     `json:"topic,omitempty"`

	NoMatter bool `json:"no_matter,omitempty"` // it can be put into no topic
}

type alsoSent struct {
	ID     string         `json:"id"`
	Thread timelineThread `json:"thread"`
	Route  *timelineRoute `json:"route"`
}

type timelineRoute struct {
	store.Route
	Why     string `json:"why"`
	Movable bool   `json:"movable"`
}

type saidShort struct {
	At         time.Time        `json:"at,omitzero"`
	Incomplete bool             `json:"incomplete,omitempty"`
	ID         domain.MessageID `json:"id"`
	Text       string           `json:"text"`
}

// quotedLine is what he quoted when he said something.
type quotedLine struct {
	ID     domain.MessageID `json:"id"`
	Kind   string           `json:"kind"` // said or answer
	Thread timelineThread   `json:"thread"`
	Text   string           `json:"text"`
}

type saidFrom struct {
	Entry string `json:"entry"`
	Bot   string `json:"bot,omitempty"` // unless it is Alex itself
}

// timelineRow is one line of what the owner and Alex said to each other, wherever
// that was. What he said has one result, and so has all that Alex went on with by
// itself after that: the latest.
type timelineRow struct {
	Incomplete  bool                       `json:"incomplete,omitempty"`
	UnreadReply bool                       `json:"unread_reply,omitempty"`
	Also        *alsoSent                  `json:"also,omitempty"`
	TopicAdvice *store.TopicAdvice         `json:"topic_advice,omitempty"`
	ID          string                     `json:"id"`
	Kind        string                     `json:"kind"` // said, answer, failed, receipt, result, compacted or news
	At          time.Time                  `json:"at"`
	Text        string                     `json:"text"`
	More        bool                       `json:"more,omitempty"`
	Thread      timelineThread             `json:"thread"`
	Turn        domain.MessageID           `json:"turn,omitempty"`
	Attachments []domain.MessageAttachment `json:"attachments,omitempty"`
	MovedTitle  string                     `json:"moved_title,omitempty"`

	From     *saidFrom       `json:"from,omitempty"`
	Sent     string          `json:"external_msg_id,omitempty"` // what the page he said it on calls it
	State    string          `json:"state,omitempty"`           // unsent, queued, running, owner, done, failed or stopped
	Note     string          `json:"note,omitempty"`
	Words    string          `json:"words,omitempty"` // the number of what has not gone out
	StopNext string          `json:"stop_next,omitempty"`
	Now      bool            `json:"now,omitempty"` // see followupView
	Apart    bool            `json:"apart,omitempty"`
	MovedTo  domain.ThreadID `json:"moved_to,omitempty"`
	Decision string          `json:"decision,omitempty"`
	Sending  bool            `json:"sending,omitempty"`
	Auto     bool            `json:"auto,omitempty"`
	Checking bool            `json:"checking,omitempty"` // Alex woke the desk, and so far it found nothing new
	Route    *timelineRoute  `json:"route,omitempty"`
	Quote    *quotedLine     `json:"quote,omitempty"`

	Session       domain.SessionID `json:"session_id,omitempty"`
	To            []saidShort      `json:"to,omitempty"`
	Steps         int              `json:"steps,omitempty"` // tools only
	HasCompaction bool             `json:"has_compaction,omitempty"`
	HasSummary    bool             `json:"has_summary,omitempty"`

	// Of all the executors that had it, one after the other.
	Took  int64               `json:"took_ms,omitempty"`
	Files []protocol.TurnFile `json:"files,omitempty"`

	DeskWork bool   `json:"desk_work,omitempty"`
	Report   string `json:"report,omitempty"` // see report

	// With a front desk only, see stand.
	AtDesk bool       `json:"at_desk,omitempty"` // he said it to the desk, and the desk itself answered
	Stands string     `json:"stands,omitempty"`  // how the matter is after this turn
	Brief  string     `json:"brief,omitempty"`   // its conclusion, where the text is more than that
	Needs  []needNote `json:"needs,omitempty"`   // what he has to do for it to go on
	Asked  *saidShort `json:"asked,omitempty"`   // what he had said, where the row answers no sentence of its own
	Events []string   `json:"events,omitempty"`  // what the desk was woken for, and what led to that
	Matter *matterRef `json:"matter,omitempty"`  // which that is about, if it is one

	Half  bool             `json:"half,omitempty"`
	Stop  *stopping        `json:"stop,omitempty"`
	Wrote domain.MessageID `json:"wrote,omitempty"` // what it had written before it broke off
	Open  domain.MessageID `json:"open,omitempty"`  // still stands there; what puts it away

	Choice *choiceView `json:"choice,omitempty"` // what it asked him

	line    store.TalkLine
	command string // of a turn that Alex began at the desk and that goes on
	step    *talkStep
	said    []store.TalkLine   // what it is for
	asked   *store.TalkLine    // what he had said there last by then
	before  []domain.MessageID // what the same turn had answered until then
}

type timelinePageView struct {
	TaskScope *store.TopicMembers `json:"task_scope,omitempty"`
	Rows      []*timelineRow      `json:"rows"`
	Before    string              `json:"before"`
	Seen      *timelineSeen       `json:"seen,omitempty"`
	Away      *awayStretch        `json:"away,omitempty"`
	GoesOn    *timelineThread     `json:"goes_on,omitempty"`
	Checks    []timelineCheck     `json:"checks,omitempty"` // with a front desk only
}

// talkPart is what the owner said until Alex answered, and all that Alex did on
// its own after that until he spoke again.
type talkPart struct {
	said  []store.TalkLine
	steps []*talkStep
}

// talkStep is one sentence that made an executor, or Alex itself, answer.
type talkStep struct {
	asked  *store.TalkLine // what he had said there last by then, on whichever page
	notice *store.TalkLine // the desk can begin a turn by itself, even before the owner speaks
	input  domain.MessageID
	from   time.Time         // when it could begin
	told   string            // see store.MarkTold
	turns  []*store.TalkTurn // the executors that had it
	turn   *store.TalkTurn   // the last of them, if any did
	wrote  []store.TalkLine  // all that it answered, the last of which is the answer
	answer *store.TalkLine
	broke  *store.TalkLine
}

// since is from when a turn was about these sentences, if what began it is not on
// the line: he took it back or put it elsewhere, or somebody else had said it.
func (s *talkStep) since(said []store.TalkLine) (at time.Time) {
	if len(said) > 0 && said[0].ID != s.input {
		at = said[0].At
	}
	return at
}

// before is what a turn had answered when he cut in or somebody else took over, up
// to the words that stand for it.
func (s *talkStep) before(said []store.TalkLine) (ids []domain.MessageID) {
	for _, l := range s.wrote[:len(s.wrote)-1] {
		if !l.At.Before(s.since(said)) {
			ids = append(ids, l.ID)
		}
	}
	return ids
}

// partsOf reads a conversation as such parts, and returns the receipts and news
// that stand between them.
func partsOf(talk *store.Talk, desk bool) (parts []*talkPart, aside []store.TalkLine) {
	turns, wrote, heard := map[domain.MessageID][]*store.TalkTurn{}, map[domain.MessageID]domain.MessageID{}, map[domain.MessageID]domain.MessageID{}
	by := map[domain.MessageID][]domain.SessionID{}
	for i, t := range talk.Turns {
		turns[t.Input], wrote[t.Reply], by[t.Input] = append(turns[t.Input], &talk.Turns[i]), t.Input, append(by[t.Input], t.Session)
		for _, m := range t.Heard {
			heard[m] = t.Input
		}
	}
	at, in := map[domain.MessageID]*talkStep{}, map[domain.MessageID]*talkPart{}
	var cur *talkPart
	var runs []*talkStep // those that an executor had
	var ended time.Time
	// A lost device may still say something when the next turn has begun elsewhere.
	of := func(l store.TalkLine) *talkStep {
		for _, s := range slices.Backward(runs) {
			if slices.Contains(by[s.input], l.Session) && !s.from.After(l.At) {
				return s
			}
		}
		if len(runs) == 0 {
			return nil
		}
		return runs[len(runs)-1]
	}
	for i := range talk.Lines {
		l := talk.Lines[i]
		switch {
		case l.Kind == "user" || l.By == "hub-control":
			input := cmp.Or(heard[l.ID], l.ID)
			his := l.By != "hub-control" && (l.Word != "" || l.Who == theOwner || l.Who == "" && (l.By == "web" || l.By == "feishu"))
			step := at[input]
			if step == nil {
				step = &talkStep{input: input, from: l.At, told: l.Told, turns: turns[input]}
				// A desk wake never becomes a continuation of the preceding
				// owner request, even once another conversation takes the seat.
				wake := l.By == "hub-control" && strings.HasPrefix(l.Key, deskWake)
				if (desk || wake) && !l.Gone && (l.By == "hub-control" || l.Who == itself) {
					step.notice = &talk.Lines[i]
				}
				if n := len(step.turns); n > 0 {
					step.turn = step.turns[n-1]
				}
				if ended.After(l.At) { // he said it while another turn went on
					step.from = ended
				}
				if own := !desk && !his && !wake && l.By != "trigger" && (l.By == "hub-control" || l.Who == itself) && l.By != sessionSend; !own || cur == nil {
					cur = &talkPart{}
					parts = append(parts, cur)
				}
				cur.steps = append(cur.steps, step)
				at[input], in[input] = step, cur
				if step.turn != nil {
					runs = append(runs, step)
				}
			}
			if p := in[input]; his {
				if p.steps[0] != step { // he had his say while Alex went on by itself
					p.steps = slices.DeleteFunc(p.steps, func(s *talkStep) bool { return s == step })
					p = &talkPart{steps: []*talkStep{step}}
					parts, in[input], cur = append(parts, p), p, p
				}
				if !l.Gone {
					p.said = append(p.said, l)
				}
			}
		case l.Scheduled || l.By == store.UndeliveredSender || l.By == receiptSender || l.By == store.ResultSender || l.By == store.NewsSender || l.By == store.CompactedSender:
			if !l.Gone {
				aside = append(aside, l)
			}
		default:
			step := at[wrote[l.ID]]
			if step == nil && l.Session != "" {
				step = of(l)
			}
			if step == nil && cur != nil {
				step = cur.steps[len(cur.steps)-1]
			}
			if step != nil && step.turn != nil && l.At.After(ended) {
				ended = l.At
			}
			switch {
			case step == nil || l.Gone:
			case l.Kind == "assistant":
				step.wrote = append(step.wrote, l)
				step.answer, step.broke = &talk.Lines[i], nil
			default:
				step.broke = &talk.Lines[i]
			}
		}
	}
	return parts, aside
}

// livePlace is where a turn is that has not ended.
type livePlace struct{ state, note string }

// timeline puts together one page of it.
type timeline struct {
	desk     frontDesk
	h        *Hub
	talks    map[domain.ThreadID]*store.Talk
	rows     map[domain.ThreadID]map[domain.MessageID][]*timelineRow // by the message they stand at
	live     map[string]livePlace                                    // by turn
	open     map[domain.MessageID]domain.MessageID                   // what puts away what still stands there, by the sentence behind it
	routes   map[domain.ThreadID]map[domain.MessageID]store.Route
	topics   map[domain.ThreadID]*store.Topic
	noMatter map[domain.ThreadID]bool
	asked    map[string]*choiceView // by turn, the last of each
	limits   map[domain.ThreadID]limitWait
	since    time.Time                          // see store.DeskReportsSince
	quiet    map[domain.ThreadID][]*timelineRow // what is left out because nothing was new
}

func newTimeline(ctx context.Context, h *Hub) (*timeline, error) {
	b := &timeline{desk: readDesk(ctx, h), h: h, talks: map[domain.ThreadID]*store.Talk{}, rows: map[domain.ThreadID]map[domain.MessageID][]*timelineRow{},
		live: map[string]livePlace{}, open: map[domain.MessageID]domain.MessageID{}, routes: map[domain.ThreadID]map[domain.MessageID]store.Route{}, topics: map[domain.ThreadID]*store.Topic{}, noMatter: map[domain.ThreadID]bool{}, asked: map[string]*choiceView{}, quiet: map[domain.ThreadID][]*timelineRow{}}
	live, err := h.store.LiveTurns(ctx, "")
	again, e := yetToBegin(ctx, h, "")
	if err = cmp.Or(err, e); err != nil {
		return nil, err
	}
	for _, d := range append(live, again...) {
		th, err := h.store.GetThread(ctx, d.Item.ThreadID)
		if err != nil {
			return nil, err
		}
		state, note := whereAt(ctx, h, th)
		at := livePlace{"running", note}
		if state == "running" {
			at.note = ""
		}
		if d.State == "queued" {
			at.state = "queued"
		} else if th.Status == string(domain.SessionWaitingApproval) {
			at = livePlace{state: "owner"}
		}
		b.live[d.Item.ID] = at
	}
	failed, err := failedTurns(ctx, h)
	ends, e := openEnds(ctx, h)
	limits, e2 := limitWaits(ctx, h)
	b.limits = limits
	var e3 error
	if b.since, e3 = h.store.DeskReportsSince(ctx); cmp.Or(err, e, e2, e3) != nil {
		return nil, cmp.Or(err, e, e2, e3)
	}
	for _, f := range failed {
		if f.waits {
			b.open[h.store.CameOf(ctx, domain.MessageID(f.Message))] = domain.MessageID(f.Message)
		}
	}
	for _, c := range ends {
		if !c.seen && c.mission == "" {
			b.open[h.store.CameOf(ctx, domain.MessageID(c.ask))] = domain.MessageID(c.ask)
		}
	}
	return b, nil
}

// learn reads the conversations that are new to this page.
func (b *timeline) learn(ctx context.Context, spots []store.Spot) error {
	var ids []domain.ThreadID
	for _, s := range spots {
		if _, known := b.rows[s.ThreadID]; !known {
			b.rows[s.ThreadID], ids = map[domain.MessageID][]*timelineRow{}, append(ids, s.ThreadID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	talks, err := b.h.store.Talks(ctx, ids)
	if err == nil {
		err = b.sort(ctx, ids)
	}
	asked, e := b.h.store.ChoicesIn(ctx, ids...)
	if err = cmp.Or(err, e); err != nil {
		return err
	}
	for _, c := range asked {
		b.asked[c.Turn] = viewChoice(c)
	}
	threads := make([]domain.Thread, 0, len(talks))
	for _, talk := range talks {
		threads = append(threads, talk.Thread)
	}
	chats, err := b.h.store.ChatsOf(ctx, threads)
	if err != nil {
		return err
	}
	for id, talk := range talks {
		if !ownedIn(ctx, b.h, id, chats[talk.ChatID]) {
			continue
		}
		b.talks[id] = talk
		main := b.desk.On && id == b.desk.Thread
		parts, aside := partsOf(talk, main)
		var asked *store.TalkLine
		for _, p := range parts { // before what he said elsewhere is left out
			if n := len(p.said); n > 0 {
				last := p.said[n-1]
				asked = &last
			}
			for _, s := range p.steps {
				s.asked = asked
			}
		}
		if b.desk.On && !main {
			// Filter before pagination, and before pairing answers. One turn
			// may have heard sentences from several different entry points.
			// Compactions stay for whoever opens one; elsewhere keeps them off the page.
			aside = slices.DeleteFunc(aside, func(l store.TalkLine) bool { return l.By != store.CompactedSender && !l.Scheduled })
			for _, p := range parts {
				p.said = slices.DeleteFunc(p.said, func(l store.TalkLine) bool { return !l.AtDesk && (talk.ChatPage[l.ID] || l.By == "cli") })
			}
		}
		for _, p := range parts {
			b.lay(talk, p)
		}
		for _, l := range aside {
			if strings.HasPrefix(string(l.ID), store.DeskLeftPrefix) {
				continue
			}
			kind := "receipt"
			switch {
			case l.By == store.CompactedSender:
				kind = "compacted"
			case l.By == store.ResultSender:
				kind = "result"
			case l.Scheduled || l.By == store.NewsSender:
				kind = "news"
			}
			row := &timelineRow{ID: string(l.ID), Kind: kind, At: l.At, line: l}
			if kind == "news" {
				row.Session = l.Session
			}
			b.put(l.ID, row, talk)
		}
	}
	return err
}

// sort finds out which matters conversations belong to.
func (b *timeline) sort(ctx context.Context, ids []domain.ThreadID) error {
	topics, err := topicsOf(ctx, b.h, ids...)
	if err != nil {
		return err
	}
	maps.Copy(b.topics, topics)
	none, err := b.h.store.OfNoMatter(ctx, ids)
	maps.Copy(b.noMatter, none)
	return err
}

func (b *timeline) thread(th domain.Thread) timelineThread {
	return timelineThread{ID: th.ID, Title: feishu.CleanThreadTitle(th.Title), Mission: th.MissionID, Topic: b.topics[th.ID],
		NoMatter: b.noMatter[th.ID], Desk: b.desk.On && th.ID == b.desk.Thread}
}

func (b *timeline) put(at domain.MessageID, row *timelineRow, talk *store.Talk) {
	row.Thread = b.thread(talk.Thread)
	b.rows[talk.ID][at] = append(b.rows[talk.ID][at], row)
}

// lay turns a part into rows. What he took back is gone with its answer.
func (b *timeline) lay(talk *store.Talk, p *talkPart) {
	if len(p.said) == 0 {
		if len(p.steps) > 0 && p.steps[0].notice != nil {
			step := p.steps[0]
			if l := step.notice; l.By == "hub-control" && strings.HasPrefix(l.Key, deskWake) {
				state, note := howItStands(b, step)
				if state == "running" || state == "owner" || state == "queued" {
					b.put(l.ID, &timelineRow{ID: string(l.ID), Kind: "news", At: l.At, Turn: l.ID, State: state, Note: note, line: *l, command: step.turnID()}, talk)
					return
				}
				if l.At.Before(b.since) {
					return
				}
			}
			b.ends(talk, p.steps, nil)
		}
		return
	}
	asked, own := p.steps[:1], p.steps[1:]
	work := asked[0].deskWork()
	state, note := howItStands(b, asked[0])
	if state == "failed" && len(own) > 0 { // Alex makes up for it
		asked, own = p.steps, nil
		state, note = howItStands(b, asked[len(asked)-1])
	}
	for _, l := range p.said {
		// Only automatic transfers leave a link. Keep the child answer
		// and its attribution, but never echo the transferred input.
		if l.Transferred {
			continue
		}
		b.put(l.ID, &timelineRow{ID: string(l.ID), Kind: "said", DeskWork: work, At: l.At, Turn: asked[0].input, State: state, Note: note, line: l}, talk)
	}
	b.ends(talk, asked, p.said)
	// What an earlier main conversation reported stays with what was said to it.
	if !b.desk.On || talk.ID == b.desk.Thread || slices.ContainsFunc(p.said, func(l store.TalkLine) bool { return l.AtDesk }) {
		b.ends(talk, own, nil)
	}
}

func (s *talkStep) turnID() string {
	if s.turn == nil {
		return ""
	}
	return s.turn.ID
}

func (s *talkStep) deskWork() bool {
	return slices.ContainsFunc(s.turns, func(t *store.TalkTurn) bool { return t.DeskWork })
}

// ends lays the latest result there is of some steps.
func (b *timeline) ends(talk *store.Talk, steps []*talkStep, said []store.TalkLine) {
	goesOn := false
	for i := len(steps) - 1; i >= 0; i-- {
		step := steps[i]
		state, _ := howItStands(b, step)
		row := &timelineRow{Kind: "answer", DeskWork: steps[0].deskWork(), Turn: steps[0].input, step: step, said: said, asked: step.asked}
		if len(said) > 0 { // unless there is a message for it
			row.line = said[len(said)-1]
			row.ID = string(row.line.ID) + endOf
		}
		for _, t := range step.turns {
			row.Choice = cmp.Or(b.asked[t.ID], row.Choice)
		}
		if step.answer != nil {
			row.line, row.ID, row.Half, row.before = *step.answer, string(step.answer.ID), step.answer.Half, step.before(said)
		}
		switch {
		case state == "queued" || state == "running" || state == "owner":
			goesOn = true
			continue
		case state == "failed" && goesOn: // which is being made up for
			return
		case state == "failed":
			if row.Kind = "failed"; step.answer != nil {
				row.Wrote = step.answer.ID
			}
			if step.broke != nil {
				row.line, row.ID = *step.broke, string(step.broke.ID)
			}
			row.Open = b.open[step.input]
		case step.answer == nil && (step.turn != nil || step.told == "") && row.Choice == nil:
			continue
		}
		if row.ID == "" {
			continue
		}
		if row.At = row.line.At; !strings.HasSuffix(row.ID, endOf) {
			row.Session = row.line.Session
		}
		if state == "done" && step.turn != nil && step.turn.Quiet { // what it had to tell before still stands
			row.Thread = b.thread(talk.Thread)
			b.quiet[talk.ID] = append(b.quiet[talk.ID], row)
			continue
		}
		b.put(row.line.ID, row, talk)
		return
	}
}

// endOf marks an end that left no message of its own: a failure, or a stop.
const endOf = ":end"

func howItStands(b *timeline, step *talkStep) (state, note string) {
	if step.turn == nil {
		if step.broke != nil {
			return "failed", ""
		}
		return "done", ""
	}
	if at, ok := b.live[step.turn.ID]; ok {
		return at.state, at.note
	}
	switch step.turn.Delivery {
	case "interrupted":
		return "stopped", step.told
	case "done", "":
		if step.broke == nil {
			return "done", ""
		}
	}
	return "failed", ""
}

// elsewhere is whether another conversation than the main desk summed itself up. The
// owner sees that where it happened; on the desk it reads as if the desk had done it.
// The row is known all the same: its own conversation opens the details by it.
func (b *timeline) elsewhere(r *timelineRow, in domain.ThreadID) bool {
	return r.Kind == "compacted" && b.desk.On && in != b.desk.Thread
}

// timelineRows returns one page, of some conversations only if that is asked for,
// and where the one before it ends.
func timelineRows(ctx context.Context, h *Hub, before int64, limit int, only []domain.ThreadID) (rows []*timelineRow, next int64, err error) {
	b, err := newTimeline(ctx, h)
	if err != nil {
		return nil, 0, err
	}
	var desk domain.ThreadID
	if b.desk.On {
		desk = b.desk.Thread
	}
	from, until := before, time.Time{}
	if before > 0 {
		if until, err = h.store.TimeOfRow(ctx, before); err != nil {
			return nil, 0, err
		}
	}
	var since time.Time
	for batch := limit * 3; len(rows) < limit; batch = min(batch*2, 5000) {
		spots, err := h.store.SpotsBefore(ctx, from, batch, only, desk)
		if err == nil {
			err = b.learn(ctx, spots)
		}
		if err != nil {
			return nil, 0, err
		}
		next = 0
		for i, s := range spots {
			here := b.rows[s.ThreadID][s.ID]
			for k := len(here) - 1; k >= 0; k-- {
				if b.elsewhere(here[k], s.ThreadID) {
					continue
				}
				if here[k].Kind == "said" {
					here[k].At = s.At // time received, independent of when the turn began
				}
				rows = append(rows, here[k])
			}
			if from, since = s.Row, s.At; len(rows) < limit {
				continue
			}
			if len(spots) == batch || slices.ContainsFunc(spots[i+1:], func(s store.Spot) bool {
				return slices.ContainsFunc(b.rows[s.ThreadID][s.ID], func(r *timelineRow) bool { return !b.elsewhere(r, s.ThreadID) })
			}) {
				next = s.Row
			}
			break
		}
		if len(spots) < batch && next == 0 {
			since = time.Time{}
			break
		}
	}
	slices.Reverse(rows)
	if err = b.fill(ctx, rows); err != nil {
		return nil, 0, err
	}
	waiting, err := b.waiting(ctx, since, until, only)
	for _, w := range waiting {
		if slices.ContainsFunc(rows, func(r *timelineRow) bool { return r.ID == w.ID }) {
			continue // the delivery and the queue read overlapped
		}
		k := len(rows)
		for k > 0 && rows[k-1].At.After(w.At) {
			k--
		}
		rows = slices.Insert(rows, k, w)
	}
	return rows, next, err
}

// fill adds what the rows say.
func (b *timeline) fill(ctx context.Context, rows []*timelineRow) error {
	var ids []domain.MessageID
	var keys []string
	var work []store.Stretch
	for _, r := range rows {
		ids = append(ids, r.line.ID, r.Wrote)
		for _, l := range r.said {
			ids = append(ids, l.ID)
		}
		if r.Kind == "said" && r.line.By == "feishu" {
			keys = append(keys, r.line.Key)
		}
		if r.step != nil && r.step.turn != nil {
			work = append(work, r.took())
		}
	}
	steps, err := b.h.store.StepsIn(ctx, work)
	if err != nil {
		return err
	}
	texts, err := b.h.store.Words(ctx, ids, saidShown+1)
	if err != nil {
		return err
	}
	bots, err := b.botsOf(ctx, keys)
	if err != nil {
		return err
	}
	for _, r := range rows {
		text := texts[r.line.ID]
		switch r.Kind {
		case "compacted":
			r.Text, r.HasCompaction = text.Content, text.HasCompaction
			continue
		case "news":
			if strings.HasPrefix(r.line.Key, deskWake) {
				r.Text = say.T("正在跟进")
				if r.Checking, err = b.h.store.SaysUnchanged(ctx, r.command); err != nil {
					return err
				}
			} else {
				fits(r, text)
			}
		case "said":
			r.Text, r.More = firstLetters(text.Content, saidShown)
			r.More, r.Attachments = r.More || text.Truncated, text.Attachments
			r.From = &saidFrom{Entry: "web"}
			if r.line.By == "feishu" {
				r.From = &saidFrom{Entry: "feishu", Bot: bots[r.line.Key]}
			} else if r.Sent = r.line.Key; r.line.Domain {
				r.From.Entry = "domain"
			}
			b.routed(ctx, r)
			continue
		case "answer":
			if r.step.answer != nil {
				fits(r, text)
				r.More = r.More || len(r.before) > 0
			} else {
				r.Text = r.step.told
				if r.Text == "" && r.Choice != nil {
					r.Text = say.T("问了你一个问题")
				}
			}
		case "failed":
			stop := whyStopped(string(domain.SessionOutcomeUnknown), "", b.h.now())
			if broke := r.step.broke; broke != nil && broke.Broke {
				stop = whyStopped("", text.Content, b.h.now())
			} else if t := r.step.turn; broke == nil && t != nil && t.Delivery != "sent" && b.talks[r.Thread.ID].Status != string(domain.SessionOutcomeUnknown) {
				stop = whyStopped(string(domain.SessionFailed), "", b.h.now())
			}
			w, waits := b.limits[r.Thread.ID]
			if waits = waits && r.step.input == b.h.store.CameOf(ctx, w.last.Item.InputID); waits {
				stop = w.told(ctx, b.h, stop)
			} else if r.Open != "" {
				stop = explainManualQuota(ctx, b.h, r.Thread.ID, text.ID, text.Content, stop)
			}
			if stop.Next = here(stop.Next); r.Open == "" {
				stop.Next = ""
			}
			stop = stop.signInAt(ctx, b.h, text.SessionID)
			r.Stop, r.Text = &stop, conclusion(texts[r.Wrote].Content)
			r.More = r.Wrote != "" && r.Text != strings.TrimSpace(texts[r.Wrote].Content)
		default:
			fits(r, text)
		}
		n := steps[r.line.ID]
		r.Steps, r.HasSummary = n.Tools, n.HasSummary
		if r.step != nil {
			r.Took, r.Files = r.step.work()
		}
		for _, l := range r.said {
			short, _ := firstLetters(strings.Join(strings.Fields(texts[l.ID].Content), " "), 40)
			r.To = append(r.To, saidShort{ID: l.ID, Text: short})
		}
	}
	if err = b.reports(ctx, rows); err != nil {
		return err
	}
	if err = b.stand(ctx, rows); err != nil {
		return err
	}
	return b.quotes(ctx, rows)
}

// quotes adds what he quoted, as long as it still stands there.
func (b *timeline) quotes(ctx context.Context, rows []*timelineRow) error {
	var ids []domain.MessageID
	for _, r := range rows {
		if r.Route != nil && r.Route.Quoted != "" {
			ids = append(ids, r.Route.Quoted)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	words, err := b.h.store.Words(ctx, ids, saidShown)
	var in []domain.ThreadID
	for _, m := range words {
		in = append(in, m.ThreadID)
	}
	if err = cmp.Or(err, b.sort(ctx, in)); err != nil {
		return err
	}
	for _, r := range rows {
		if r.Route == nil {
			continue
		}
		m, there := words[r.Route.Quoted]
		if !there || m.Recalled {
			continue
		}
		th, err := b.h.store.GetThread(ctx, m.ThreadID)
		if err != nil {
			return err
		}
		if !b.h.localProfileAllowed(ctx, th) {
			continue
		}
		q := &quotedLine{ID: m.ID, Kind: "answer", Thread: b.thread(th), Text: conclusion(m.Content)}
		if m.SenderType == "user" {
			q.Kind = "said"
			q.Text, _ = firstLetters(strings.Join(strings.Fields(m.Content), " "), conclusionMax)
		}
		r.Quote = q
	}
	return nil
}

// took is when a turn was at work on what it ended with.
func (r *timelineRow) took() store.Stretch {
	from, to := r.step.from, r.At
	if since := r.step.since(r.said); since.After(from) {
		from = since
	}
	if (r.Half || r.Kind == "failed") && r.step.turn.Ended.After(to) {
		to = r.step.turn.Ended // the words of an answer that broke off are older
	}
	return store.NewStretch(r.line.ID, r.Thread.ID, from, to)
}

// work is how long the executors were at it, and what they changed.
func (s *talkStep) work() (ms int64, files []protocol.TurnFile) {
	if len(s.turns) == 0 {
		return 0, nil
	}
	if first := s.turns[0].Began; !first.IsZero() && slices.Contains([]string{"done", "failed", "interrupted"}, s.turn.Delivery) {
		ms = max(0, s.turn.Ended.Sub(first).Milliseconds())
	}
	at := map[string]int{}
	for _, t := range s.turns {
		var some []protocol.TurnFile
		_ = json.Unmarshal(t.Files, &some)
		for _, f := range some {
			if i, there := at[f.Path]; there {
				files[i].Added, files[i].Removed = files[i].Added+f.Added, files[i].Removed+f.Removed
				continue
			}
			at[f.Path], files = len(files), append(files, f)
		}
	}
	return ms, files
}

// fits shows a message as far as there is room for it.
func fits(r *timelineRow, m domain.Message) {
	r.Incomplete = m.Truncated || m.Unfinished
	r.Text, r.Attachments = strings.TrimSpace(displayReceipt(m)), m.Attachments
	if r.More = utf8.RuneCountInString(r.Text) > answerShown; r.More {
		r.Text = conclusion(r.Text)
	}
	r.More = r.More || m.Truncated
}

// routed says why a sentence is where it is, if Alex or he on asking put it there.
func (b *timeline) routed(ctx context.Context, r *timelineRow) {
	in := r.Thread.ID
	if b.routes[in] == nil {
		b.routes[in] = routesIn(ctx, b.h, in)
	}
	if log, ok := b.routes[in][r.line.ID]; ok {
		r.Route = &timelineRoute{log, whyThere(log), r.line.Word != ""}
	}
}

func whyThere(log store.Route) string {
	verb, _ := decide.Target(cmp.Or(log.Picked, log.Choice))
	switch {
	case log.Picked != "":
		return say.T("你选的")
	case log.Classification != nil && log.Classification.Reason != "direct":
		return say.T("交给总台")
	case verb == decide.Chat:
		return say.T("随口一问，放在闲聊里")
	case verb == decide.Recap:
		return say.T("回顾做过的事")
	case log.By == byOwner && verb == decide.New:
		return say.T("你要求新开一条")
	case log.By == byOwner:
		return say.T("你指定的对话")
	case log.By == byRule && verb == decide.New:
		return say.T("新开一条对话")
	case log.By == byRule:
		return say.T("接着最近一条对话")
	}
	return say.T("按意思判断")
}

// botsOf names the bots that sentences were said to, unless it was Alex itself.
func (b *timeline) botsOf(ctx context.Context, keys []string) (map[string]string, error) {
	scopes, err := b.h.store.BotsOf(ctx, keys)
	if err != nil || len(scopes) == 0 {
		return nil, err
	}
	profiles, err := b.h.store.ListProfiles(ctx)
	names := map[string]string{}
	for _, p := range profiles {
		names[feishuOwnerBinding(feishu.BotConfig(p))] = p.Name
	}
	for key, scope := range scopes {
		scopes[key] = cmp.Or(names[scope], say.T("删掉的 profile"))
	}
	return scopes, err
}

// waiting lists what the owner said in a stretch of time and has not gone out yet.
func (b *timeline) waiting(ctx context.Context, since, until time.Time, only []domain.ThreadID) (out []*timelineRow, err error) {
	threads, err := b.h.store.WaitingThreads(ctx, store.FollowupUnsent, store.FollowupApart)
	if err == nil {
		err = b.sort(ctx, threads)
	}
	if err != nil {
		return nil, err
	}
	for _, tid := range threads {
		if only != nil && !slices.Contains(only, tid) {
			continue
		}
		th, err := b.h.store.GetThread(ctx, tid)
		if err != nil || !b.h.localProfileAllowed(ctx, th) {
			continue
		}
		list, err := b.h.store.VisibleFollowups(ctx, tid)
		if err != nil {
			return nil, err
		}
		views := map[string]followupView{}
		for _, v := range followupViews(ctx, b.h, tid, list) {
			views[v.ID] = v
		}
		for _, f := range list {
			v, shown := views[f.ID]
			by := unpack(f)
			if b.desk.On && tid != b.desk.Thread && (by.FromChatPage || by.Channel == "cli" || by.controlNotice != "") {
				continue
			}
			if !shown || by.by.Name != theOwner && by.ownerBinding == "" || f.At.Before(since) || !until.IsZero() && !f.At.Before(until) {
				continue
			}
			r := &timelineRow{ID: string(f.Message), Kind: "said", At: f.At, Thread: b.thread(th),
				State: "queued", Note: v.Note, Words: f.ID, MovedTo: v.MovedTo, Decision: v.Decision, Sending: f.Status == store.FollowupSending, Now: v.Now, StopNext: v.StopNext, Apart: v.Apart, Auto: v.Auto, Attachments: v.Attachments, From: &saidFrom{Entry: "web"}}
			r.Text, r.More = firstLetters(v.Text, saidShown)
			switch f.Status {
			case store.FollowupUnsent:
				r.State = "unsent"
			case store.FollowupApart:
				r.State = "apart"
				r.MovedTitle = apartTitle(ctx, b.h, v.MovedTo)
			}
			if by.feishuRoute != nil {
				bots, err := b.botsOf(ctx, []string{f.Key})
				if err != nil {
					return nil, err
				}
				r.From = &saidFrom{Entry: "feishu", Bot: bots[f.Key]}
			} else if r.Sent = f.Key; by.by.Away {
				r.From.Entry = "domain"
			}
			if log, err := b.h.store.RouteFor(ctx, f.Key); err == nil {
				r.Route = &timelineRoute{Route: log, Why: whyThere(log)}
			}
			out = append(out, r)
		}
	}
	if err := b.quotes(ctx, out); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b *timelineRow) int { return a.At.Compare(b.At) })
	return out, nil
}

func firstLetters(text string, most int) (string, bool) {
	if letters := []rune(text); len(letters) > most {
		return string(letters[:most]) + "…", true
	}
	return text, false
}

// conclusion is the first thing a long answer says, in plain words: its first
// paragraph, or the first point of a list, and of that whole sentences if they fit.
func conclusion(md string) string {
	src := []byte(feishu.NormalizeMarkdownNewlines(md))
	first, heading := "", ""
	_ = gast.Walk(feishu.ParseGFM(src), func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		if !entering || n.Type() != gast.TypeBlock {
			return gast.WalkContinue, nil
		}
		switch n.Kind() {
		case gast.KindHeading:
			heading = cmp.Or(heading, plainText(n, src))
			return gast.WalkSkipChildren, nil
		case gast.KindParagraph, gast.KindTextBlock:
			if first = plainText(n, src); first != "" {
				return gast.WalkStop, nil
			}
		}
		return gast.WalkContinue, nil
	})
	letters := []rune(cmp.Or(first, heading, strings.Join(strings.Fields(md), " ")))
	if len(letters) <= conclusionMax {
		return string(letters)
	}
	for i := conclusionMax - 1; i >= conclusionMax/4; i-- {
		if strings.ContainsRune("。！？；!?;", letters[i]) || letters[i] == '.' && letters[i+1] == ' ' {
			return string(letters[:i+1])
		}
	}
	return string(letters[:conclusionMax-1]) + "…"
}

func plainText(n gast.Node, src []byte) string {
	var out strings.Builder
	_ = gast.Walk(n, func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		if !entering {
			return gast.WalkContinue, nil
		}
		switch t := n.(type) {
		case *gast.Text:
			out.Write(t.Segment.Value(src))
			if t.SoftLineBreak() || t.HardLineBreak() {
				out.WriteByte(' ')
			}
		case *gast.String:
			out.Write(t.Value)
		case *gast.AutoLink:
			out.Write(t.URL(src))
		}
		return gast.WalkContinue, nil
	})
	return strings.TrimSpace(out.String())
}

func timelineHandlers(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/timeline", func(w http.ResponseWriter, r *http.Request) {
		if !mayReadTimeline(h, w, r) {
			return
		}
		var before int64
		limit, err := timelinePage, error(nil)
		if q := r.URL.Query().Get("before"); q != "" {
			before, err = strconv.ParseInt(q, 10, 64)
		}
		if q := r.URL.Query().Get("limit"); q != "" && err == nil {
			limit, err = strconv.Atoi(q)
		}
		if err != nil || before < 0 || limit < 1 {
			http.Error(w, say.T("列表里没有这个位置，请从头再看"), http.StatusBadRequest)
			return
		}
		var members store.TopicMembers
		if topic := domain.ThreadID(r.URL.Query().Get("topic")); topic != "" {
			if members, err = h.store.SameTopic(r.Context(), topic); err == nil && len(members.Threads) == 0 {
				http.Error(w, say.T("没有找到，请刷新后再试"), http.StatusNotFound)
				return
			}
		}
		var view timelinePageView
		if err == nil {
			view, err = readTimeline(r.Context(), h, before, min(limit, timelineMost), members.Threads)
			if before == 0 && len(members.Threads) > 0 {
				view.TaskScope = &members
			}
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
	mux.HandleFunc("GET /api/v1/timeline/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !mayReadTimeline(h, w, r) {
			return
		}
		view, err := timelineWhole(r.Context(), h, r.PathValue("id"))
		if errors.Is(err, errNotOnTimeline) {
			http.Error(w, say.T("没有找到这一条"), http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
	mux.HandleFunc("POST /api/v1/timeline/seen", h.timelineSeen)
}

func mayReadTimeline(h *Hub, w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if h.ownerWorkspace(r) {
		return true
	}
	http.Error(w, say.T("请在本人网页查看"), http.StatusForbidden)
	return false
}

func readTimeline(ctx context.Context, h *Hub, before int64, limit int, only []domain.ThreadID) (view timelinePageView, err error) {
	rows, next, err := timelineRows(ctx, h, before, limit, only)
	if view.Rows = append([]*timelineRow{}, rows...); err != nil {
		return view, err
	}
	var answered []domain.ThreadID
	for _, row := range rows {
		if row.Kind == "answer" || row.line.Scheduled {
			answered = append(answered, row.Thread.ID)
		}
	}
	marks, err := h.store.UnreadReplies(ctx, answered)
	if err != nil {
		return view, err
	}
	for _, row := range rows {
		row.UnreadReply = (row.Kind == "answer" || row.line.Scheduled) && row.ID == string(marks[row.Thread.ID])
	}
	if err = topicAdviceOn(ctx, h, rows); err != nil {
		return view, err
	}
	view.Rows = togetherOnTimeline(view.Rows)
	if next > 0 {
		view.Before = strconv.FormatInt(next, 10)
	}
	if only == nil && readDesk(ctx, h).On {
		if view.Checks, err = checksOn(ctx, h, next, before); err != nil {
			return view, err
		}
	}
	if before > 0 || only != nil {
		return view, nil
	}
	if view.Seen, view.Away, err = seenAndAway(ctx, h); err != nil {
		return view, err
	}
	view.GoesOn, err = wouldGoOn(ctx, h)
	return view, err
}

// wouldGoOn is where a sentence from the page would go on that points nowhere, if
// there is no classifier to say otherwise.
func wouldGoOn(ctx context.Context, h *Hub) (*timelineThread, error) {
	if c := readClassifier(ctx, h); c.On && len(c.Candidates) > 0 {
		return nil, nil
	}
	places, err := reachable(ctx, h, &SendRequest{Channel: "web", by: speaker{Name: theOwner}, ownerBinding: webOwner}, 20)
	if k := slices.IndexFunc(places, func(p place) bool { return p.latest }); err == nil && k >= 0 {
		topics, err := topicsOf(ctx, h, places[k].ID)
		return &timelineThread{ID: places[k].ID, Title: feishu.CleanThreadTitle(places[k].Title), Mission: places[k].MissionID, Topic: topics[places[k].ID]}, err
	}
	return nil, err
}

var errNotOnTimeline = errors.New("not on the timeline")

type timelineWholeView struct {
	Compaction *domain.Compaction                  `json:"compaction,omitempty"`
	Cuts       map[domain.MessageID]store.DraftCut `json:"cuts,omitempty"`
	Incomplete bool                                `json:"incomplete"` // the last message, separate from truncation in earlier parts
	ID         domain.MessageID                    `json:"id"`
	Session    domain.SessionID                    `json:"session_id,omitempty"`
	Before     []saidShort                         `json:"before,omitempty"` // what the same turn had answered until then
	Text       string                              `json:"text"`
	Final      string                              `json:"final,omitempty"` // the last of several answers, where the text has all of them
	Truncated  bool                                `json:"truncated"`
	ToolRuns   []ToolRunSummary                    `json:"tool_runs"`
	Ran        *turnRan                            `json:"ran,omitempty"`
	Usage      *turnUsed                           `json:"usage,omitempty"`
}

// turnRan is what a turn ran with: the last one, if several executors had it.
type turnRan struct {
	Harness domain.HarnessKind `json:"harness"`
	Model   string             `json:"model,omitempty"`
	Effort  string             `json:"effort,omitempty"`
	Tier    string             `json:"tier,omitempty"` // its name, unless he picked the model himself
	Node    string             `json:"node,omitempty"`
}

type turnUsed struct {
	Input  int64 `json:"input_tokens"` // with those from the cache
	Cached int64 `json:"cached_input_tokens"`
	Output int64 `json:"output_tokens"`
}

func ranWith(ctx context.Context, h *Hub, in domain.ThreadID, t *store.TalkTurn) (*turnRan, *turnUsed, error) {
	sess, err := h.store.GetSession(ctx, t.Session)
	if err != nil {
		return nil, nil, err
	}
	u, err := h.store.UsageOf(ctx, in, t.ID)
	if err != nil {
		return nil, nil, err
	}
	ran := &turnRan{Harness: sess.Harness, Model: cmp.Or(sess.Model, u.Model), Effort: sess.Effort}
	for _, tier := range spoken(h.GetModelTiers(ctx)) {
		if tier.ID == sess.Tier {
			ran.Tier = tier.Name
		}
	}
	if node, err := h.store.GetNode(ctx, sess.NodeID); err == nil {
		ran.Node = node.Name
	}
	if u.InputTokens+u.OutputTokens == 0 {
		return ran, nil, nil
	}
	return ran, &turnUsed{u.InputTokens, u.CachedInputTokens, u.OutputTokens}, nil
}

// timelineWhole is all of what one row says, and what was done for it.
func timelineWhole(ctx context.Context, h *Hub, id string) (timelineWholeView, error) {
	at := domain.MessageID(strings.TrimSuffix(id, endOf))
	view := timelineWholeView{ID: at, ToolRuns: []ToolRunSummary{}}
	words, err := h.store.Words(ctx, []domain.MessageID{at}, 0)
	if err != nil {
		return view, err
	}
	m, ok := words[at]
	b, err := newTimeline(ctx, h)
	if err == nil {
		err = b.learn(ctx, []store.Spot{{ID: at, ThreadID: m.ThreadID}})
	}
	if err != nil {
		return view, err
	}
	row := b.row(m.ThreadID, id)
	if !ok || m.Recalled || row == nil {
		return view, errNotOnTimeline
	}
	if row.Kind == "compacted" {
		view.Text, view.Compaction = m.Content, m.Compaction
		return view, nil
	}
	if string(at) == id {
		if words, err = h.store.Words(ctx, row.before, 0); err != nil {
			return view, err
		}
		whole := []domain.Message{m}
		for _, id := range row.before {
			if m := words[id]; strings.TrimSpace(m.Content) != "" {
				whole = append(whole, m)
			}
		}
		restoreAnswers(ctx, h, whole)
		for i, m := range whole {
			whole[i].Content = displayReceipt(m)
		}
		view.Session, view.Text, view.Truncated = m.SessionID, whole[0].Content, whole[0].Truncated
		view.Incomplete = whole[0].Truncated || whole[0].Unfinished
		if last := lastAnswer(row, whole[0].Content, whole[0].Truncated); last != view.Text {
			view.Final = last
		}
		for _, m := range whole[1:] {
			view.Before, view.Truncated = append(view.Before, saidShort{ID: m.ID, At: m.CreatedAt, Text: m.Content, Incomplete: m.Truncated || m.Unfinished}), view.Truncated || m.Truncated
		}
	}
	if row.step == nil || row.step.turn == nil {
		return view, nil
	}
	runs, err := h.store.StepsFor(ctx, row.took(), 200)
	if err != nil {
		return view, err
	}
	h.restorePublicProgress(ctx, runs)
	view.ToolRuns = toolRunsShown(runs)
	if view.Cuts, err = h.store.DraftCuts(ctx, m.ThreadID); err != nil {
		return view, err
	}
	view.Ran, view.Usage, err = ranWith(ctx, h, m.ThreadID, row.step.turn)
	return view, err
}

// row finds one by its number, or by that of what was written before it broke off.
func (b *timeline) row(in domain.ThreadID, id string) *timelineRow {
	for _, here := range slices.Concat(slices.Collect(maps.Values(b.rows[in])), [][]*timelineRow{b.quiet[in]}) {
		for _, r := range here {
			if r.ID == id || r.Wrote != "" && string(r.Wrote) == id {
				return r
			}
		}
	}
	return nil
}
