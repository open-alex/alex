package hub

import (
	"context"
	"errors"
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
			p.Records[i].Live, p.Records[i].Fresh = false, false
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
		s.Rules = slices.DeleteFunc(s.Rules, func(rule store.PersonalRule) bool { return rule.Chat == chat })
		s.Epoch = domain.NewID("grant")
	}
	// A withdrawn anchor cannot continue to authorize a reply chain.
	for _, r := range p.Records {
		if r.Kind != "message" || !r.Deleted || r.ID == "" {
			continue
		}
		before := len(s.Rules)
		s.Rules = slices.DeleteFunc(s.Rules, func(rule store.PersonalRule) bool {
			return rule.Chat == r.Chat && (rule.Anchor == r.ID || rule.Thread == r.ID)
		})
		if before != len(s.Rules) {
			s.RuleEpoch = domain.NewID("rules")
		}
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
	s.Cursor = p.Next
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
// that back, so the owner is told when it was and the delegations stay.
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
			p.Records[i].Live, p.Records[i].Fresh = false, false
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

func processPersonalDraft(ctx context.Context, h *Hub, s store.PersonalSource) {
	if !s.Enabled || !s.Agent || s.Gap || s.Resuming || s.Partial != "" || s.Problem != "" || len(s.Rules) == 0 {
		return
	}
	if s.Binding.LiveOnly && s.Coverage.Head > s.Coverage.Sequence { // it may have been taken back in what is still to come
		return
	}
	rows, err := h.vault.PersonalSearch(ctx, s, "", true, h.now())
	if err != nil || len(rows) == 0 {
		return
	}
	for _, r := range rows {
		rule, ok := s.RuleByID(r.RuleID)
		if !ok || !rule.Matches(r.Record) || !rule.Active(h.now().UnixMilli()) || !rule.Active(r.At) || r.Due < h.now().Add(-5*time.Minute).UnixMilli() {
			_ = h.vault.PersonalTask(ctx, s, r, "pending", "review")
			continue
		}
		if _, p, err := ruleProfile(ctx, h, &rule, false); err == nil {
			if _, _, ok := pickWriter(ctx, h, rule, p); !ok {
				continue
			}
		}
		err := draftPersonal(ctx, h, s, r, rule)
		if errors.Is(err, store.ErrPersonalLimit) {
			_ = h.vault.PersonalTask(ctx, s, r, "pending", "capped")
			continue
		}
		if err != nil {
			// A policy failure never runs under a different agent or identity.
			_ = h.vault.PersonalTask(ctx, s, r, "pending", "review")
		}
		return // bound calls per sync, without an offline rule blocking another
	}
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
	drafted, drafting := make(chan string), map[string]bool{}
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
		case id := <-drafted:
			delete(drafting, id)
		case now := <-tick.C:
			list, err := h.vault.PersonalSources(ctx)
			if err != nil {
				continue
			}
			for _, s := range list {
				when, seen := due[s.ID]
				// A draft takes longer than the plugin keeps its line without a reader.
				if seen && !drafting[s.ID] && len(s.Rules) > 0 {
					drafting[s.ID] = true
					go func() {
						processPersonalDraft(ctx, h, s)
						select {
						case drafted <- s.ID:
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
