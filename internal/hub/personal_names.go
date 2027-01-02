package hub

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/store"
)

// Ask the device what the conversations and people in a live archive are
// called. Apart from reading messages: the plugin lets go of its line when
// that waits, and a name can come later.
func namePersonal(ctx context.Context, h *Hub) {
	if h.vault == nil {
		return
	}
	seeded, rest := map[string]bool{}, map[string]time.Time{}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			list, err := h.vault.PersonalSources(ctx)
			if err != nil {
				continue
			}
			for _, s := range list {
				if !s.Enabled || !s.Binding.LiveOnly || now.Before(rest[s.ID]) {
					continue
				}
				if !seeded[s.ID] {
					seeded[s.ID] = h.vault.SeedPersonalNames(ctx, s) == nil
				}
				// A device or a plugin of before answers with a refusal.
				if askNames(ctx, h, s) != nil {
					rest[s.ID] = now.Add(time.Minute)
				}
			}
		}
	}
}

func askNames(ctx context.Context, h *Hub, s store.PersonalSource) error {
	due, err := h.vault.PersonalNamesDue(ctx, s, larkarchive.NamesMost, h.now())
	if err != nil || len(due) == 0 {
		return err
	}
	q := larkarchive.Request{Name: s.Binding.Name, Pin: s.Binding.Pin, Part: larkarchive.Names}
	for _, n := range due {
		switch n.Kind {
		case larkarchive.NameChat:
			q.Chats = append(q.Chats, n.ID)
		case larkarchive.NameApp:
			q.Apps = append(q.Apps, n.ID)
		default:
			q.People = append(q.People, n.ID)
		}
	}
	p, err := readPersonal(ctx, h.nodes, s.Node, q)
	if err != nil {
		return err
	}
	if p.Part != larkarchive.Names {
		return larkarchive.ErrSource
	}
	return h.vault.SavePersonalNames(ctx, s, due, p.Names, h.now())
}
