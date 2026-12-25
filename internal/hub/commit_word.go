package hub

import (
	"context"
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
	wordsAtOnce  = 40               // more than this about one change is not read
)

// goAhead is whether a change may be committed, going by what the owner has said about it.
type goAhead struct {
	kept bool // he wants to see it first
	lost bool // whoever was asked had no answer
}

// heardUpTo is the key of one in placing: words up to that message, about the commit of
// that job.
type heardUpTo struct {
	job  string
	last domain.MessageID
}

// saidOfCommit is what he has said since the change began and since he last ordered the
// commit. After an order nothing has to be read.
func saidOfCommit(ctx context.Context, h *Hub, u *store.Uncommitted) ([]store.Saying, error) {
	words, err := h.store.OwnersWords(ctx, theOwner, u.Threads, u.Said, u.Ordered)
	for i, w := range slices.Backward(words) {
		if ordersCheck(w.Text) { // which the page offers, and is kept only once it was obeyed
			return words[i+1:], err
		}
	}
	return words, err
}

// mayCommit goes by those words. The answer may take until a later round, and is about
// the words up to last.
func mayCommit(ctx context.Context, h *Hub, c store.MissionControl) (g goAhead, last domain.MessageID, ok bool) {
	words, err := saidOfCommit(ctx, h, c.Uncommitted)
	if err != nil || len(words) == 0 {
		return g, "", err == nil
	}
	last = words[len(words)-1].ID
	ctx, files := context.WithoutCancel(ctx), c.Uncommitted.Files
	g, ok = inTime(h, heardUpTo{c.Job.ID, last}, smallWait, func() goAhead { return readWords(ctx, h, files, words) })
	return g, last, ok
}

// readWords has a model judge that sees all he said, for a word like "commit" may be
// about a button. It is the classifier, or else whoever names conversations. Where there
// is neither, a change that passes is committed.
func readWords(ctx context.Context, h *Hub, files []string, words []store.Saying) goAhead {
	if len(words) > wordsAtOnce {
		return goAhead{lost: true}
	}
	var said []decide.Told
	for i, w := range words {
		one := decide.Told{Text: bothEnds(store.RedactAndBoundPreview(w.Text, 4000), 200)}
		if i == 0 || w.Before != words[i-1].Before {
			before := []rune(strings.Join(strings.Fields(store.RedactAndBoundPreview(w.Before, 4000)), " "))
			one.Before = string(before[max(0, len(before)-80):]) // a question comes at the end
		}
		said = append(said, one)
	}
	q := decide.KeepBack(files[:min(8, len(files))], said)
	tier := readClassifier(ctx, h)
	sorts := tier.On && len(tier.Candidates) > 0
	if sorts {
		within, cancel := context.WithTimeout(ctx, keptPatience)
		defer cancel()
		if v, err := choose(within, h, tier, q); err == nil {
			return goAhead{kept: decide.Keeps(v.Answer)}
		}
	}
	c, node, ok := titleCandidate(ctx, h)
	if !ok {
		return goAhead{lost: sorts}
	}
	got, err := askExecutor(ctx, h, node, c, classifierKey, decide.Prompt(q), titlePatience)
	if err != nil {
		return goAhead{lost: true}
	}
	a, err := decide.Read(q, got.Text)
	return goAhead{kept: err == nil && decide.Keeps(a), lost: err != nil}
}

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
	g, last, ok := mayCommit(ctx, h, c)
	switch {
	case !ok:
		return false
	case g.kept || g.lost:
		awaitWord(ctx, h, mid, c, g, last)
		return false
	}
	h.placing.Delete(heardUpTo{c.Job.ID, last})
	return h.store.SetSystemState(ctx, jobKey(c.Job.ID), string(mid)) == nil
}

// awaitWord has a change that has passed wait until he lets it go. Its next step is still
// the commit.
func awaitWord(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl, g goAhead, last domain.MessageID) {
	m, _, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return
	}
	u, job := *c.Uncommitted, *c.Job
	job.Step, u.Hold, u.Read = "integrate", store.HoldKept, last
	if u.Why = say.T("检查通过了，你说过先别提交，等你看。"); g.lost {
		u.Why = say.T("检查通过了，但没能弄清你是不是要先看一眼，所以还没有提交。")
	}
	c.Uncommitted, c.Job = &u, &job
	h.placing.Delete(heardUpTo{job.ID, last})
	now := h.now()
	c.Rest(now, now)
	_ = tellResult(ctx, h, mid, store.ControlChange{State: c, Tell: heldText(c, m), Also: u.Threads, Now: now})
}

// saidMore reads again what he says about a change that is kept back. It is committed
// once he lets it go in his own words, just as if he had pressed the button.
func saidMore(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) bool {
	if !passedCheck(c) || checkoutBusy(ctx, h, mid, c.Uncommitted.Node, c.Uncommitted.Change.Repository) {
		return false
	}
	words, err := saidOfCommit(ctx, h, c.Uncommitted)
	if err != nil || len(words) == 0 || words[len(words)-1].ID == c.Uncommitted.Read {
		return false
	}
	g, last, ok := mayCommit(ctx, h, c)
	if !ok {
		return false
	}
	u, now := *c.Uncommitted, h.now()
	if u.Read = last; !g.kept && !g.lost {
		u.Hold, u.Why = "", ""
	} else {
		h.placing.Delete(heardUpTo{c.Job.ID, last})
	}
	c.Uncommitted = &u
	c.Rest(now, now.Add(stallInterval))
	return tellResult(ctx, h, mid, store.ControlChange{State: c, Now: now}) == nil
}

// passedCheck tells whether all that a change waits for is his word.
func passedCheck(c store.MissionControl) bool {
	return c.Uncommitted.Open() && c.Uncommitted.Hold == store.HoldKept && c.Job != nil && c.Job.Step == "integrate"
}
