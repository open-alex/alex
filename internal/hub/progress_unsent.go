package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// The desk may use a topic or result title. Keep the actual destination
// with the words, even when they share a row with a different decision.
type unsentWords struct {
	Title string         `json:"title"`
	Words []followupView `json:"words"`
}

// Only the owner's page gets these previews. Reading progress must never
// put a sentence back in the queue or make it a notification.
func showUnsent(ctx context.Context, h *Hub, p *Progress) error {
	list, err := h.store.UnsentFollowups(ctx)
	if err != nil || len(list) == 0 {
		return err
	}
	byThread := map[domain.ThreadID][]store.Followup{}
	var threads []domain.ThreadID
	for _, f := range list {
		if unpack(f).firing != nil {
			continue
		}
		if byThread[f.ThreadID] == nil {
			threads = append(threads, f.ThreadID)
		}
		byThread[f.ThreadID] = append(byThread[f.ThreadID], f)
	}
	for _, tid := range threads {
		th, err := h.store.GetThread(ctx, tid)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if !h.localProfileAllowed(ctx, th) {
			continue
		}
		u := &unsentWords{Title: cmp.Or(feishu.CleanThreadTitle(th.Title), say.T("没有名字的那条"))}
		for _, f := range byThread[tid] {
			u.Words = append(u.Words, followupView{ID: f.ID, Text: plainLabel(f.Text, 100), At: f.At,
				Status: f.Status, Note: followupNote(ctx, h, f, nil), Auto: carriedAuto(f)})
		}
		same := func(it ProgressItem) bool { return it.Thread == tid && it.GroupAsk == nil && it.stopTarget == "" }
		if i := slices.IndexFunc(p.Owner, same); i >= 0 {
			p.Owner[i].Unsent = u
			continue
		}
		// A failure is already actionable. Move it with its existing controls;
		// once the words are dealt with it returns to its original lane.
		if i := slices.IndexFunc(p.Interrupted, same); i >= 0 {
			it := p.Interrupted[i]
			it.Unsent = u
			p.Owner = append(p.Owner, it)
			p.Interrupted = slices.Delete(p.Interrupted, i, i+1)
			continue
		}
		first := u.Words[0]
		p.Owner = append(p.Owner, ProgressItem{Thread: tid, Title: u.Title, Phase: store.FollowupUnsent,
			Detail: say.T("没发出去：%s", first.Text), Since: first.At, Unsent: u})
	}
	return nil
}
