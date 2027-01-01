package hub

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	keptPatience = 20 * time.Second // for all candidates of the classifier together
	wordsBefore  = 40               // sentences that he said before the turn that made a change
	wordsAtOnce  = 2 * wordsBefore  // more than this about one change is not read
	wordEnd      = 1500             // runes at either end of a long message. What is between is not read
)

// goAhead is whether a change may be committed, going by what the owner has said about it.
type goAhead struct {
	kept bool // he wants to see it first
	lost bool // nobody could tell: whoever was asked had no answer, or has not read all he said
}

// heardUpTo is the key of one in placing: words about a change up to that message.
type heardUpTo struct {
	mission domain.MissionID
	last    domain.MessageID
}

// saidOfCommit is what he has said about a change and has not overruled since. After an
// order nothing has to be read. One that was not carried out by itself went to an
// executor, for the change was not kept back yet.
func saidOfCommit(ctx context.Context, h *Hub, u *store.Uncommitted) (words []store.Saying, ordered bool, err error) {
	after := map[domain.ThreadID]domain.MessageID{}
	for _, tid := range u.Threads {
		var known bool
		if after[tid], known = u.Past[tid]; !known { // by an earlier version
			if after[tid], err = h.store.Before(ctx, theOwner, tid, "", wordsBefore); err != nil {
				return nil, false, err
			}
		}
	}
	words, err = h.store.OwnersWords(ctx, theOwner, after)
	for i, w := range slices.Backward(words) {
		if ordersCommit(w.Text) {
			words, ordered = words[i+1:], true
			break
		}
	}
	return slices.DeleteFunc(words, func(w store.Saying) bool { return ordersCheck(w.Text) }), ordered, err
}

// mayCommit goes by those words. Once a change is kept back, all that is left to find
// out is whether he has let it go since. The answer may take until a later round, and
// is about the words up to last.
func mayCommit(ctx context.Context, h *Hub, mid domain.MissionID, u *store.Uncommitted) (g goAhead, last domain.MessageID, ok bool) {
	words, ordered, err := saidOfCommit(ctx, h, u)
	if err != nil {
		return g, "", false
	}
	// What he takes back does not keep anything, so that is read from the start again.
	read := slices.IndexFunc(words, func(w store.Saying) bool { return w.ID == u.Read })
	waits := read >= 0 && !ordered
	if words = words[read+1:]; len(words) == 0 {
		return goAhead{kept: waits}, "", true
	}
	if waits { // picking a way to go on approves of nothing, and what it says are not his words
		if words = slices.DeleteFunc(words, func(w store.Saying) bool { return w.Picked }); len(words) == 0 {
			return goAhead{kept: true}, "", true
		}
	}
	last = words[len(words)-1].ID
	ctx, files := context.WithoutCancel(ctx), u.Files
	g, ok = inTime(h, heardUpTo{mid, last}, smallWait, func() goAhead { return readWords(ctx, h, files, words, waits) })
	return g, last, ok
}

// readWords has a model judge that sees all he said, for a word like "commit" may be
// about a button. It is the classifier, or else whoever names conversations. Where there
// is neither, a change that passes is committed.
func readWords(ctx context.Context, h *Hub, files []string, words []store.Saying, waits bool) goAhead {
	if len(words) > wordsAtOnce {
		return goAhead{lost: true}
	}
	said, whole := toldBefore(words)
	q := decide.KeepBack(files[:min(8, len(files))], said)
	if waits {
		q = decide.LetGo(files[:min(8, len(files))], said)
	}
	a, asked, err := judged(ctx, h, q)
	if !asked && !waits {
		return goAhead{}
	}
	if err != nil {
		return goAhead{lost: true}
	}
	kept, sure := decide.Keeps(a)
	if kept && !waits && len(said) > 1 { // he may have let it go before the check was over
		if b, _, e := judged(ctx, h, decide.LetGo(files[:min(8, len(files))], said[1:])); e == nil {
			if goes, _ := decide.LetsGo(b); goes {
				kept = false
			}
		}
	}
	if waits {
		kept, sure = decide.LetsGo(a)
		kept = !kept
	}
	return goAhead{kept: kept && sure, lost: kept && !sure || !kept && !whole}
}

// toldBefore is what he has said as a model is shown it, each with what he had been told
// before. whole is false where something in the middle of a long one is left out.
func toldBefore(words []store.Saying) (said []decide.Told, whole bool) {
	whole = true
	for i, w := range words {
		text := store.RedactAndBoundPreview(w.Text, math.MaxInt)
		one := decide.Told{Text: bothEnds(text, wordEnd)}
		whole = whole && one.Text == text
		if i == 0 || w.Before != words[i-1].Before {
			before := []rune(strings.Join(strings.Fields(store.RedactAndBoundPreview(w.Before, math.MaxInt)), " "))
			one.Before = string(before[max(0, len(before)-80):]) // a question comes at the end
		}
		said = append(said, one)
	}
	return said, whole
}

// judged puts a question about his words to whoever is there. Without anybody who ever
// could answer nobody is asked. One that is away or rests just now is somebody.
func judged(ctx context.Context, h *Hub, q decide.Question) (a decide.Answer, asked bool, err error) {
	tier := readClassifier(ctx, h)
	sorts := tier.On && len(tier.Candidates) > 0
	if sorts {
		within, cancel := context.WithTimeout(ctx, keptPatience)
		defer cancel()
		if v, err := choose(within, h, tier, q); err == nil {
			return v.Answer, true, nil
		}
	}
	c, node, ok := titleCandidate(ctx, h)
	if !ok {
		return a, sorts || mayNameLater(ctx, h), errNobodyThere
	}
	got, err := askSmall(ctx, h, &node, &c, classifierKey, decide.Prompt(q), titlePatience)
	if err == nil {
		a, err = decide.Read(q, got.Text)
	}
	return a, true, err
}

var errNobodyThere = errors.New("nobody is there to ask")

// commitBegun tells whether a job has been told to commit. Nothing he says holds it then.
func commitBegun(ctx context.Context, h *Hub, job *protocol.ProjectJob) bool {
	mid, err := h.store.GetSystemState(ctx, jobKey(job.ID))
	return err == nil && mid != ""
}

// letCommit stands before every commit. It lets one through that has begun, or that he
// has said nothing against, and puts that on record. Otherwise the change is kept back,
// or he has to wait for the answer.
func letCommit(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) bool {
	if commitBegun(ctx, h, c.Job) {
		return true
	}
	u := c.Uncommitted
	g, last, ok := mayCommit(ctx, h, mid, u)
	switch {
	case !ok:
		return false
	case g.kept || g.lost:
		awaitWord(ctx, h, mid, c, g, last)
		return false
	}
	line := inLine(h, projectSend(mid))
	line.Lock()
	defer line.Unlock()
	if !currentProjectStep(ctx, h, mid, c) {
		return false
	}
	h.placing.Delete(heardUpTo{mid, last})
	return h.store.Committed(ctx, soFar(u, last)) == nil && h.store.SetSystemState(ctx, jobKey(c.Job.ID), string(mid)) == nil
}

// soFar is how far that is in each of the conversations, if last is the last thing he
// has said about a change, or nothing.
func soFar(u *store.Uncommitted, last domain.MessageID) map[domain.ThreadID]domain.MessageID {
	if last == "" {
		return u.Past
	}
	return each(u.Threads, last)
}

func each(threads []domain.ThreadID, id domain.MessageID) map[domain.ThreadID]domain.MessageID {
	all := map[domain.ThreadID]domain.MessageID{}
	for _, tid := range threads {
		all[tid] = id
	}
	return all
}

// awaitWord has a change that has passed wait until he lets it go. Its next step is still
// the commit.
func awaitWord(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl, g goAhead, last domain.MessageID) {
	m, _, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return
	}
	u, job := *c.Uncommitted, *c.Job
	job.Step, u.Hold, u.Read = "integrate", store.HoldKept, cmp.Or(last, u.Read)
	if u.Why = say.T("检查通过了，你说过先别提交，等你看。"); g.lost {
		u.Why = say.T("检查通过了，但没能弄清你是不是要先看一眼，所以还没有提交。")
	}
	c.Uncommitted, c.Job = &u, &job
	h.placing.Delete(heardUpTo{mid, last})
	now := h.now()
	c.Rest(now, now)
	_ = tellResult(ctx, h, mid, store.ControlChange{State: c, Tell: heldText(ctx, h, c, m), Also: u.Threads, Now: now})
}

// saidMore reads what he says about a change that is kept back. It is committed once he
// lets it go in his own words, just as if he had pressed the button. If he does not, or
// nobody can tell, he hears that it still lies there: he may think that he has.
func saidMore(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) bool {
	u := *c.Uncommitted
	if checkoutBusy(ctx, h, mid, u.Node, u.Change.Repository) {
		return false
	}
	g, last, ok := mayCommit(ctx, h, mid, &u)
	if !ok || g.kept && last == "" {
		return false
	}
	m, _, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return false
	}
	op := store.ControlChange{Also: u.Threads, Now: h.now()}
	switch {
	case g.lost:
		u.Read, op.Tell = last, say.T("没能弄清你是不是说可以提交了，所以还没提交。要提交，回「%s」。", say.T(checkAndCommit))
	case g.kept:
		u.Read, op.Tell = last, say.T("还没提交。要提交，回「%s」。", say.T(checkAndCommit))
	default:
		u.Hold, u.Why = "", ""
		u.LetGo(soFar(&u, last))
	}
	if op.Tell != "" {
		op.Tell = nameApart(c, m, op.Tell)
	}
	c.Uncommitted = &u
	c.Rest(op.Now, op.Now.Add(stallInterval))
	op.State = c
	if tellResult(ctx, h, mid, op) != nil {
		return false
	}
	h.placing.Delete(heardUpTo{mid, last})
	return true
}

// passedCheck tells whether all that a change waits for is his word.
func passedCheck(c store.MissionControl) bool {
	return c.Uncommitted.Open() && c.Uncommitted.Hold == store.HoldKept && c.Job != nil && c.Job.Step == "integrate"
}
