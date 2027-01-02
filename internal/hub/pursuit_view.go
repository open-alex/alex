package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// goalBrief is how a goal that is being pursued stands, wherever goals are listed.
type goalBrief struct {
	State string `json:"state"`
	Round int    `json:"round"`
	Limit int    `json:"limit"`
	Met   int    `json:"met"`
	Total int    `json:"total"`
}

// pursuitView leaves out what is only for the loop itself: whose word it goes by, what it
// may do, and the marks that tell one round from another.
type pursuitView struct {
	ID         string           `json:"id"`
	Mission    domain.MissionID `json:"mission_id"`
	Thread     domain.ThreadID  `json:"thread_id"`
	Revision   int              `json:"revision"`
	State      string           `json:"state"`
	Reason     string           `json:"reason,omitempty"`
	ForOwner   bool             `json:"for_owner,omitempty"` // what it waits for is his to do
	Round      int              `json:"round"`
	Limit      int              `json:"limit"`
	Every      int              `json:"every"`
	Since      time.Time        `json:"since"`
	Until      time.Time        `json:"until"`
	Tokens     int64            `json:"tokens,omitempty"`     // that it has used so far
	Historical bool             `json:"historical,omitempty"` // of a goal that is closed
	Rounds     []roundView      `json:"rounds"`
	Checks     []checkView      `json:"checks,omitempty"`
}

// checkView is a check by another model, and what it has found.
type checkView struct {
	Round   int                `json:"round"`
	Thread  domain.ThreadID    `json:"thread_id,omitempty"`
	Reply   domain.MessageID   `json:"reply_id,omitempty"`
	Harness domain.HarnessKind `json:"harness,omitempty"`
	State   string             `json:"state,omitempty"`
	Found   []checkFinding     `json:"found,omitempty"`
	LeftOut []string           `json:"left_out,omitempty"`
	Why     string             `json:"why,omitempty"`
}

type roundView struct {
	decide.Facts
	Reply    domain.MessageID `json:"reply_id,omitempty"`
	Summary  string           `json:"summary,omitempty"`
	Decision string           `json:"decision,omitempty"`
	Broke    bool             `json:"failed_turn,omitempty"`
	Progress bool             `json:"progress"`
	Missing  []int            `json:"missing,omitempty"`
	Own      bool             `json:"own,omitempty"`
}

// displayRounds puts what a round is about in the place of what the model was told. It is
// nothing the owner has written, and nobody else's business.
func displayRounds(items []store.MissionMailboxItem, owner bool) []store.MissionMailboxItem {
	out := items[:0]
	for _, it := range items {
		if it.AuthorID == goalAuthor {
			if !owner {
				continue
			}
			it.Instruction = controlNotice(it)
		}
		out = append(out, it)
	}
	return out
}

func pursuitForOwner(ctx context.Context, h *Hub, m domain.Mission) *pursuitView {
	r := pursuitOf(ctx, h, m.ID)
	if r == nil {
		return nil
	}
	th, err := h.store.GetThread(ctx, r.Thread)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return nil
	}
	view := &pursuitView{ID: r.ID, Mission: m.ID, Thread: r.Thread, Revision: r.Revision, State: r.State, Reason: store.RedactAndBoundPreview(r.Reason, 320), ForOwner: r.active() && r.His,
		Round: r.Round, Limit: r.Limit, Every: r.Every, Since: r.Since, Until: r.Until, Historical: m.Status == domain.MissionCompleted || m.Status == domain.MissionArchived, Rounds: []roundView{}}
	for _, c := range r.Checks {
		view.Checks = append(view.Checks, checkView{Round: c.Round, Thread: c.Thread, Reply: c.Reply, Harness: c.Harness, State: c.State, Found: c.Found, LeftOut: c.LeftOut, Why: c.Why})
	}
	view.Tokens, _ = h.store.TokensFor(ctx, m.ID, r.Since)
	var ids []domain.MessageID
	for _, ev := range r.Rounds {
		if ev.Reply != "" {
			ids = append(ids, ev.Reply)
		}
	}
	// Only the final, visible message of the assistant can supply a short excerpt. Never read
	// command output, drafts, hidden reasoning or transcripts.
	words, _ := h.store.Words(ctx, ids, 600)
	for _, ev := range r.Rounds {
		part := roundView{Facts: ev.Facts, Decision: ev.Decision, Broke: ev.Broke, Progress: ev.Progress, Missing: ev.Missing, Own: ev.Own}
		if msg, ok := words[ev.Reply]; ok && msg.ThreadID == r.Thread && msg.SenderType == "assistant" && !msg.Recalled && !msg.Unfinished {
			part.Reply, part.Summary = msg.ID, conclusion(store.RedactAndBoundPreview(msg.Content, 1200))
		}
		view.Rounds = append(view.Rounds, part)
	}
	return view
}

// threadGoal is the goal above the box he writes in.
type threadGoal struct {
	Mission   domain.MissionID `json:"mission_id"`
	Goal      string           `json:"goal"`
	Status    string           `json:"status"`
	Revision  int              `json:"revision"`
	Standards *milestoneView   `json:"standards,omitempty"`
	Pursuit   *pursuitView     `json:"pursuit,omitempty"`
}

func goalOfThread(ctx context.Context, h *Hub, th domain.Thread) *threadGoal {
	if th.MissionID == "" || !h.localProfileAllowed(ctx, th) {
		return nil
	}
	m, revs, err := h.store.GetMission(ctx, th.MissionID)
	if err != nil || len(revs) == 0 || m.Status != domain.MissionActive && m.Status != MissionPausedStatus {
		return nil
	}
	rev := revs[len(revs)-1]
	if rev.AuthorID == alexAuthor {
		return nil // he has not set it
	}
	if c, err := h.store.Control(ctx, m.ID); err != nil || onlyPutOff(ctx, h, c, m.ID, rev.Goal) {
		return nil // nor is that one: with a button to go on it was taken for what he had asked for just now
	}
	out := &threadGoal{Mission: m.ID, Goal: rev.Goal, Status: string(m.Status), Revision: m.CurrentRevisionNo}
	if views, err := milestoneViews(ctx, h, []domain.MissionID{m.ID}); err == nil {
		out.Standards = views[m.ID]
	}
	if seen := pursuitForOwner(ctx, h, m); seen != nil && seen.Thread == th.ID {
		seen.Rounds = nil // they are on the page of the goal
		out.Pursuit = seen
	}
	return out
}

var roundsToChoose = []int{10, 20, 40}

// steerPursuit is for the buttons: pause, go on, and how many rounds until he is asked.
func steerPursuit(h *Hub, w http.ResponseWriter, req *http.Request, mid domain.MissionID) {
	if !h.ownerWorkspace(req) || !byHisHand(h, req) {
		http.Error(w, say.T("只有本人能选"), http.StatusForbidden)
		return
	}
	var q struct {
		Action string          `json:"action"`
		Thread domain.ThreadID `json:"thread_id"`
		Every  int             `json:"every"`
	}
	if json.NewDecoder(req.Body).Decode(&q) != nil {
		http.Error(w, "action required", http.StatusBadRequest)
		return
	}
	ctx := context.WithoutCancel(req.Context())
	r := pursuitOf(ctx, h, mid)
	done := false
	switch q.Action {
	case "pause":
		done = r != nil && pausePursuit(ctx, h, mid, say.T("你暂停了。"))
	case "resume":
		tid := q.Thread
		if r != nil {
			tid = cmp.Or(tid, r.Thread)
		}
		if err := resumePursuit(ctx, h, mid, tid, true); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		done = true
	case "every":
		if slices.Contains(roundsToChoose, q.Every) && r != nil {
			done = changePursuit(ctx, h, mid, func(r *pursuit) bool {
				r.Limit += q.Every - r.Every
				if r.Every = q.Every; r.Limit < r.Round {
					r.Limit = r.Round
				}
				return true
			}) != nil
		}
	}
	if !done {
		http.Error(w, say.T("这个目标已经结束或有变化，请刷新后再看。"), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pursuit": pursuitForOwner(ctx, h, domain.Mission{ID: mid, Status: domain.MissionActive})})
}
