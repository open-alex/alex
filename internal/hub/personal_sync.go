package hub

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Every successful page and the cursor that names it commit together. A
// concurrent grant change fences out old work through SavePersonal's version.
func commitPersonalPage(ctx context.Context, h *Hub, s *store.PersonalSource, p larkarchive.Page, live bool) error {
	before := s.Updated
	if live {
		s.Updated = h.now().UnixMilli()
		// Keep the fence across page boundaries and worker restarts. Older
		// Nodes cannot distinguish a replayed upsert from a new message.
		s.Resuming = (s.Resuming || s.Problem != "") && p.More
		s.Problem = ""
	} else {
		// No history source is trusted to classify its own records as live.
		for i := range p.Records {
			p.Records[i].Live = false
		}
	}
	for _, chat := range p.WithdrawnChats {
		if chat == "" || s.DeniedChats[chat] || !s.Binding.Allows(larkarchive.Record{Kind: "message", Chat: chat}) {
			continue
		}
		if s.DeniedChats == nil {
			s.DeniedChats = map[string]bool{}
		}
		s.DeniedChats[chat] = true
		s.Watch.Rooms = slices.DeleteFunc(s.Watch.Rooms, func(r store.WatchedRoom) bool { return r.Chat == chat })
		s.Epoch = domain.NewID("grant")
	}
	if s.Binding.LiveOnly {
		// Feishu counts in whole seconds.
		p.Records = slices.DeleteFunc(p.Records, func(r larkarchive.Record) bool { return r.At/1000 < s.Since/1000 })
	}
	for i := range p.Records {
		p.Records[i].Text = larkarchive.Flat(p.Records[i].Text)
	}
	if s.Binding.LiveOnly {
		mendLine(s, &p, before, h.now().UnixMilli())
	} else {
		s.Gap = s.Gap || p.Gap
	}
	if s.Cursor = p.Next; p.App.ID != "" {
		s.App = p.App
	}
	if p.Part != "" {
		s.Coverage = p.Coverage
	}
	if err := h.vault.SavePersonal(ctx, *s, p.Records, h.now()); err != nil {
		return err
	}
	s.Version++
	return nil
}

// mendLine goes on after a live source may have missed something. Nothing brings
// that back, so the owner is told when it was and everything goes on.
func mendLine(s *store.PersonalSource, p *larkarchive.Page, before, now int64) {
	s.Resuming = false // its line never says anything twice
	if s.Gap {         // from when that stopped everything until he turned it on again
		s.Gap = false
		s.Broke(0, now)
	}
	switch {
	case p.Gap:
		if s.Broke(before, now); s.Broken {
			// The plugin goes on saying so for as long as that line lasts. Ask for a new one.
			p.Next = ""
		}
		s.Broken = true
	case s.Broken:
		if s.Cursor == "" { // what came until the new line stood is lost as well
			s.Broke(before, now)
		}
		s.Broken = false
	}
}

func personalPage(ctx context.Context, h *Hub, s store.PersonalSource, part string, watch bool) (larkarchive.Page, error) {
	q := larkarchive.Request{Name: s.Binding.Name, Pin: s.Binding.Pin, Cursor: s.Cursor, Part: part, Watch: watch, Recover: !s.Binding.LiveOnly && (s.Resuming || s.Problem != "")}
	p, err := readPersonal(ctx, h.nodes, s.Node, q)
	if err != nil || !reflect.DeepEqual(p.Binding, s.Binding) || (len(p.Records) > 0 || p.More) && p.Next == s.Cursor || s.Cursor != "" && p.Next == "" {
		return larkarchive.Page{}, store.ErrPersonalChanged
	}
	// A previous Node may only understand combined pages. Use those once,
	// never run an extra combined read as a history or repair pass.
	if p.Part != part && (p.Part != "" || part != larkarchive.Changes) {
		return larkarchive.Page{}, store.ErrPersonalChanged
	}
	if q.Recover {
		for i := range p.Records {
			p.Records[i].Live = false
		}
	}
	return p, nil
}

func syncPersonal(ctx context.Context, h *Hub, s store.PersonalSource) time.Duration {
	retry := 20 * time.Second
	if s.Binding.LiveOnly {
		// The plugin lets go of its line after 15 seconds without a reader, and
		// what comes before the next one is lost.
		retry = 3 * time.Second
	}
	if !s.Enabled {
		_ = h.vault.ExpirePersonal(ctx, s, h.now())
		return time.Hour
	}
	part := ""
	if s.Binding.Provider == "openlark" || s.Binding.LiveOnly {
		part = larkarchive.Changes
		if h.now().Sub(time.UnixMilli(s.Updated)) > time.Minute {
			s.Resuming = true
		}
	}
	var more bool
	for i := 0; i < 5; i++ {
		p, err := personalPage(ctx, h, s, part, i == 0 && part == larkarchive.Changes && s.Cursor != "" && !s.Coverage.Checking && !s.Coverage.HistoryPending)
		if err != nil {
			s.Problem = say.T("同步中断，只能查已保存的记录")
			_ = h.vault.SavePersonal(ctx, s, nil, h.now())
			return retry
		}
		if commitPersonalPage(ctx, h, &s, p, true) != nil {
			return retry
		}
		part, more = p.Part, p.More
		if !more {
			break
		}
	}
	if part == larkarchive.Changes && !s.Binding.LiveOnly {
		// Slow or denied supplemental reads must never roll back live receipts.
		if !syncSupplements(ctx, h, &s) {
			return retry
		}
	}
	if part == larkarchive.Changes {
		return time.Second
	}
	return retry
}

func syncSupplements(ctx context.Context, h *Hub, s *store.PersonalSource) bool {
	now := h.now()
	var parts []string
	if s.Coverage.HistoryPending {
		parts = append(parts, larkarchive.History)
	}
	if s.Binding.HistoryDays > 0 && (s.Coverage.Checking || now.Sub(time.UnixMilli(s.Coverage.LastCheck)) >= 15*time.Minute) {
		parts = append(parts, larkarchive.Audit)
	}
	if (s.Binding.Calendar || s.Binding.Documents || len(s.Binding.DocIDs) > 0) && now.Sub(time.UnixMilli(s.LastResources)) >= time.Minute {
		parts = append(parts, larkarchive.Resources)
	}
	partial := ""
	for _, part := range parts {
		p, err := personalPage(ctx, h, *s, part, false)
		if err != nil {
			partial = say.T("部分历史、核对或资料同步失败，将自动重试")
			continue
		}
		if part == larkarchive.Resources && !p.More {
			s.LastResources = now.UnixMilli()
		}
		if commitPersonalPage(ctx, h, s, p, false) != nil {
			return false
		}
	}
	if partial != s.Partial {
		s.Partial = partial
		if h.vault.SavePersonal(ctx, *s, nil, h.now()) != nil {
			return false
		}
		s.Version++
	}
	return true
}

// Only one consumer per archive. A failed device cannot stall a second
// account. Re-read grants between leases, including when resuming after a
// process restart. The first head of a recovered feed is archive-only.
func watchPersonal(ctx context.Context, h *Hub) {
	if h.vault == nil || h.vault.RecoverPersonal(ctx) != nil {
		return
	}
	type result struct {
		id    string
		after time.Duration
	}
	finished := make(chan result)
	running := map[string]bool{}
	read, reading := make(chan string), map[string]bool{}
	due := map[string]time.Time{}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-finished:
			delete(running, r.id)
			due[r.id] = time.Now().Add(r.after)
		case id := <-read:
			delete(reading, id)
		case now := <-tick.C:
			list, err := h.vault.PersonalSources(ctx)
			if err != nil {
				continue
			}
			for _, s := range list {
				when, seen := due[s.ID]
				// A model takes longer than the plugin keeps its line without a reader.
				if seen && !reading[s.ID] && s.Watch.On() {
					reading[s.ID] = true
					go func() {
						for readWatched(ctx, h, s) {
						}
						select {
						case read <- s.ID:
						case <-ctx.Done():
						}
					}()
				}
				if running[s.ID] || now.Before(when) && (!s.Enabled || !s.Resuming || s.Problem != "") {
					continue
				}
				if !seen && s.Enabled && (s.Binding.Provider == "openlark" || s.Binding.LiveOnly) {
					s.Resuming = true
				}
				running[s.ID] = true
				go func() {
					next := syncPersonal(ctx, h, s)
					select {
					case finished <- result{s.ID, next}:
					case <-ctx.Done():
					}
				}()
			}
		}
	}
}
