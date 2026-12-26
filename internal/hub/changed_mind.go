package hub

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	// changedMindBy settles a request that nobody pressed a button for: the owner
	// said something else in its place.
	changedMindBy = "changed_mind"
	// The words are kept by the time this is asked, so it may take a moment longer
	// than what a sentence waits for on its way.
	mindPatience = 3 * time.Second
)

// changedMind tells whether what the owner says while a step waits for approval
// does away with that step. No words ever approve of one: whatever else is said
// waits, as it does if nobody can judge it. What he picks elsewhere is about that alone.
func changedMind(ctx context.Context, h *Hub, req SendRequest, f store.Followup, last domain.Session) bool {
	if f.Past != "" || req.chose || len(req.AssetIDs) > 0 || req.ForceNewSession || req.Channel == "trigger" || !ownWords(ctx, h, req) {
		return false
	}
	steps := stepsAsked(ctx, h, last.ID)
	if len(steps) == 0 {
		return false
	}
	var does []string
	for _, a := range steps {
		does = append(does, bothEnds(approvalStep(a), 300))
	}
	v, ok := inPassing(ctx, h, decide.Changed(strings.Join(does, "\n"), saidUpTo(ctx, h, last), bothEnds(req.Prompt, 200)), ClassifierCandidate.mayStop, mindPatience)
	return ok && decide.GivenUp(v.Answer)
}

// saidUpTo is what the owner asked for last, and what the assistant said before
// the step it asks about.
func saidUpTo(ctx context.Context, h *Hub, last domain.Session) (before decide.Said) {
	msgs, _ := h.store.ListMessages(ctx, last.ThreadID, 12)
	for _, m := range slices.Backward(msgs) {
		if m.SenderType == "user" && !m.Recalled {
			before.User = forClassifier(m.Content, 0)
			break
		}
	}
	d, _ := h.store.OpenDraft(ctx, last.ThreadID, last.ID)
	for _, p := range slices.Backward(d.Said) {
		if strings.TrimSpace(p.Text) != "" {
			before.Assistant = forClassifier(p.Text, 0)
			break
		}
	}
	return before
}

// hearsNow tells whether words get to a turn before it is over. One that asks about
// a step takes those that say to do something else, if there is a judge of that.
func hearsNow(ctx context.Context, h *Hub, sess domain.Session) bool {
	if heldToOne(h, sess.ID) {
		return false
	}
	if sess.Status == domain.SessionRunning && hearsMidTurn(sess.Harness) {
		_, only, _ := onlyLookedBack(ctx, h, sess.ThreadID)
		return !only // what comes out of that begins in another place
	}
	c := readClassifier(ctx, h)
	return len(stepsAsked(ctx, h, sess.ID)) > 0 && c.On && slices.ContainsFunc(c.Candidates, func(c ClassifierCandidate) bool { return c.Endpoint != "" && c.mayStop() })
}

// stepsAsked lists what a turn cannot go on without an answer to.
func stepsAsked(ctx context.Context, h *Hub, sid domain.SessionID) []domain.Approval {
	list, _ := h.store.SessionApprovals(ctx, sid)
	return slices.DeleteFunc(list, func(a domain.Approval) bool { return a.Status != domain.ApprovalPending || isToolAsk(a.ID) })
}

// giveUpSteps refuses what a turn is waiting for, now that it has been told
// something else.
func giveUpSteps(ctx context.Context, h *Hub, sid domain.SessionID) {
	for _, a := range stepsAsked(ctx, h, sid) {
		_, _ = h.resolveApprovalWithSource(ctx, a.ID, false, changedMindBy, "", say.T("你改了主意"), false)
	}
}
