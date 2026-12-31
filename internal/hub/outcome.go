package hub

import (
	"cmp"
	"context"
	"slices"

	"github.com/open-alex/alex/internal/domain"
)

// Whether a change goes live is known from what the tool that releases it says of the commit
// that was waited for, see releaseOf. Without that nobody has said so.
const (
	liveNow    = "live"
	liveQueued = "queued"
	liveNone   = "none"
)

// showOutcomes tells what came of what is done, rather than only that it was answered:
// the conclusion of the last answer, and whether the change is live. The owner's page
// alone gets it, as it is what was said to him.
func showOutcomes(ctx context.Context, h *Hub, p *Progress) error {
	var missions []domain.MissionID
	var threads []domain.ThreadID
	for _, it := range slices.Concat(p.Replied, p.Done) {
		if it.Mission != "" {
			missions = append(missions, it.Mission)
		}
		if it.Thread != "" {
			threads = append(threads, it.Thread)
		}
	}
	ended, err := h.store.WaitsOf(ctx, missions, threads)
	if err != nil {
		return err
	}
	released, err := describeWaits(ctx, h, ended, nil, nil, p.projects)
	if err != nil {
		return err
	}
	released = slices.DeleteFunc(append(released, p.Conditions...), func(w WaitInfo) bool { return w.published == "" })
	var unsaid []*ProgressItem // changed files, and no wait says where they are
	for _, lane := range [][]ProgressItem{p.Replied, p.Done} {
		for i := range lane {
			it := &lane[i]
			until := it.Since
			if it.Phase == "replied" { // it is still open, so whatever was said last is about it
				until = h.now()
			}
			came, err := h.store.OutcomeOf(ctx, it.Mission, it.Thread, until)
			if err != nil {
				return err
			}
			it.changed = came.Changed
			if !it.Verified { // or the checks say more than the answer
				it.Outcome = conclusion(came.Text)
				it.OutcomeAt = came.At
			}
			for _, w := range released {
				if (w.Mission == "" || w.Mission != it.Mission) && (w.Thread == "" || w.Thread != it.Thread) {
					continue
				}
				switch {
				case (w.State == "waiting" || w.State == "met") && w.published != releaseLive && w.published != releaseFailed && w.published != releaseHeld:
					it.Live, it.LiveAt = liveQueued, nil
				case it.Live == liveQueued || w.State != "met":
				case w.published != releaseLive:
					it.Live = cmp.Or(it.Live, liveNone)
				case w.Last == nil || it.LiveAt != nil && !it.LiveAt.Before(*w.Last):
				case came.Changed.After(*w.Last): // there is more to it by now
					it.Live = cmp.Or(it.Live, liveNone)
				default:
					it.Live, it.LiveAt = liveNow, w.Last
				}
			}
			if it.Live == "" && !came.Changed.IsZero() {
				unsaid = append(unsaid, it)
			}
		}
	}
	if len(unsaid) == 0 {
		return nil
	}
	goLive, err := projectsThatRelease(ctx, h, p.projects)
	if err != nil || len(goLive) == 0 {
		return err
	}
	var where []domain.Thread
	for _, it := range unsaid {
		if th, err := h.store.GetThread(ctx, it.Thread); err == nil {
			where = append(where, th)
		}
	}
	latest, err := h.store.LatestSessions(ctx, where)
	if err != nil {
		return err
	}
	projects, err := projectsOf(ctx, h, where, latest)
	if err != nil {
		return err
	}
	for _, it := range unsaid {
		name := it.Project
		if in := projects[it.Thread]; name == "" && in != nil {
			name = in.Name
		}
		if goLive[name] {
			it.Live = liveNone
		}
	}
	return nil
}

// projectsThatRelease are those whose changes go live, by name: something of theirs was
// waited for that a tool had said anything of.
func projectsThatRelease(ctx context.Context, h *Hub, names map[domain.MissionID]string) (map[string]bool, error) {
	waits, err := h.store.CommitWaits(ctx)
	if err != nil {
		return nil, err
	}
	boards := readBoards(h.cfg.HomeDir)
	out := map[string]bool{}
	for _, w := range waits {
		name := names[w.Mission]
		if name == "" || out[name] {
			continue
		}
		if it, _ := findRelease(boards, w.Commit); w.Release || it.State != "" {
			out[name] = true
		}
	}
	return out, nil
}
