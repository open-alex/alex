package hub

import (
	"context"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

const (
	// breathWindow is how soon after another a sentence may be about the same thing without
	// saying so. Nobody waits for it: a sentence that comes alone is sorted at once.
	breathWindow = 30 * time.Second

	// breathPatience is what the question about it gets, on top of the one that follows if the
	// answer is no. The local 8B model takes 0.23 s, and 0.3 s for the slowest tenth.
	breathPatience = 700 * time.Millisecond

	// intakeLong is how long a sentence from the page waits at most until the one before it
	// has found its place.
	intakeLong = 5 * time.Second
)

// inBreath finds the conversation that the owner's last sentence went to, if this one came
// right after it and belongs with it. Only what he said at the same entry counts.
func inBreath(ctx context.Context, h *Hub, req SendRequest, places []place) (at place, v verdict, ok bool) {
	if !ownWords(ctx, h, req) {
		return at, v, false
	}
	routes, err := h.store.RecentRoutes(ctx, 10)
	if err != nil {
		return at, v, false
	}
	k := slices.IndexFunc(routes, func(r store.Route) bool {
		if req.feishuRoute != nil {
			return req.after != "" && r.Message == req.after
		}
		return r.Channel == req.Channel && h.now().Sub(r.At) <= breathWindow
	})
	if k < 0 {
		return at, v, false
	}
	last, tid := routes[k], wentTo(routes[k])
	p := slices.IndexFunc(places, func(p place) bool { return p.ID == tid })
	if tid == "" || p < 0 || places[p].shared || places[p].aside {
		return at, v, false
	}
	if away, err := h.store.Archived(ctx, tid); err != nil || away {
		return at, v, false
	}
	var before []string
	for _, r := range routes[k:] {
		if r.Channel != last.Channel || wentTo(r) != tid || last.At.Sub(r.At) > breathWindow {
			break
		}
		words := saidAs(ctx, h, tid, r.Message)
		if words == "" && len(before) == 0 { // he took back what this came after
			return at, v, false
		}
		if words != "" {
			before = append(before, bothEnds(store.RedactAndBoundPreview(words, 1<<20), 300))
		}
	}
	slices.Reverse(before)
	// Whether the classifier is too slow is for the question after this one to tell: both late
	// for one sentence are not two sentences.
	c := readClassifier(ctx, h)
	c.Candidates = slices.DeleteFunc(c.Candidates, func(c ClassifierCandidate) bool { return c.Endpoint == "" })
	if !c.On || len(c.Candidates) == 0 || h.classifier.rests(placeKey, h.now()) {
		return at, v, false
	}
	defer during(ctx, tookJudge)()
	within, cancel := context.WithTimeout(ctx, breathPatience)
	defer cancel()
	v, err = choose(within, h, c, decide.GoesWith(before, wordsToSort(req)))
	return places[p], v, err == nil && decide.Together(v.Answer)
}

// wentTo is the conversation a sentence was put into, unless it was something else than a
// matter of its own or more of one.
func wentTo(r store.Route) domain.ThreadID {
	choice := r.Choice
	if r.Picked != "" {
		choice = r.Picked
	}
	if verb, _ := decide.Target(choice); r.Waiting != "" || verb != decide.Say && verb != decide.New {
		return ""
	}
	if r.MovedTo != "" {
		return r.MovedTo
	}
	return r.ThreadID
}

// saidAs is a sentence by its own number, also while it waits for its turn.
func saidAs(ctx context.Context, h *Hub, tid domain.ThreadID, key string) string {
	if m, err := h.store.GetMessageByExternalID(ctx, key); err == nil {
		if m.Recalled {
			return ""
		}
		return m.Content
	}
	waits, _ := h.store.Followups(ctx, tid)
	for _, f := range waits {
		if f.Key == key {
			return f.Text
		}
	}
	return ""
}

// inTurn lets a sentence from the page wait for the one before it, as those in a private chat
// do: what that one begins is where this one may belong. It gives up rather than hold him up.
func inTurn(ctx context.Context, h *Hub) (release func()) {
	line, _ := h.lines.LoadOrStore(intakeLine{}, make(chan struct{}, 1))
	turn := line.(chan struct{})
	patience := time.NewTimer(intakeLong)
	defer patience.Stop()
	select {
	case turn <- struct{}{}:
		return func() { <-turn }
	case <-patience.C:
	case <-ctx.Done():
	}
	return func() {}
}

type intakeLine struct{} // key in Hub.lines
