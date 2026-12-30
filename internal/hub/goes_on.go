package hub

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
)

// spokeOf lists the conversations the owner said something in within the last
// day, the latest first, wherever he said it.
func spokeOf(ctx context.Context, h *Hub) (ids []domain.ThreadID, err error) {
	list, err := h.store.SaidLately(ctx, theOwner, h.now().Add(-feishuWarmWindow))
	for _, one := range list {
		if !slices.Contains(ids, one.ThreadID) {
			ids = append(ids, one.ThreadID)
		}
	}
	return ids, err
}

// whereHeWas marks the conversation the owner goes on with if he does not say
// which one he means: the one he spoke in last, from every entry the same. What he
// said about a run of a schedule or while getting to know each other is about that
// alone, and what comes next begins anew. So it does after what he has put away
// or taken to a terminal. A bot leaves out what has another voice.
func whereHeWas(ctx context.Context, h *Hub, req SendRequest, spoke []domain.ThreadID, here []domain.Thread, places []place) error {
	if len(spoke) == 0 {
		return nil
	}
	_, voice, err := h.resolveAgentAndPersona(ctx, req.AgentName, req.PersonaName)
	if err != nil {
		return err
	}
	desk := readDesk(ctx, h).Thread // where a sentence goes that is for it, and no other, see deskFor
	for _, id := range spoke {
		if id == desk {
			continue
		}
		k := slices.IndexFunc(places, func(p place) bool { return p.ID == id })
		if k < 0 {
			if s, err := h.store.GetLatestSessionByThread(ctx, id); err == nil && s.Status == domain.SessionDetachedExternal {
				return nil
			}
			continue
		}
		if places[k].shared {
			continue
		}
		p := &places[k]
		if req.feishuRoute != nil && p.PersonaID != voice.ID && !slices.ContainsFunc(here, func(th domain.Thread) bool { return th.ID == id }) {
			continue
		}
		if away, err := h.store.Archived(ctx, id); err != nil || away {
			return err
		}
		ch, err := h.store.GetChat(ctx, p.ChatID)
		m, e := meetingNow(ctx, h)
		p.latest = ch.Channel != "trigger" && ch.Channel != "mission" && m.Thread != id
		return cmp.Or(err, e)
	}
	return nil
}

// ongoing is the conversation that small talk goes on in, however long ago that
// was, or a look back within the hour: one that began with it and is not busy.
// What has become a goal of its own is neither any longer. Each bot has its own,
// as each talks its own way.
func ongoing(ctx context.Context, h *Hub, req SendRequest, places []place, kind string) ([]place, domain.ThreadID, error) {
	began, err := h.store.ThreadsBegunBy(ctx, kind)
	if err != nil {
		return places, "", err
	}
	_, voice, err := h.resolveAgentAndPersona(ctx, req.AgentName, req.PersonaName)
	if err != nil {
		return places, "", err
	}
	fits := func(p place) bool {
		return began[p.ID] && p.PersonaID == voice.ID && p.MissionID == "" && !p.running && !p.shared && (kind == decide.Chat || h.now().Sub(p.UpdatedAt) <= time.Hour)
	}
	k := slices.IndexFunc(places, fits)
	if k < 0 && kind == decide.Chat && len(began) > 0 {
		if places, err = reachable(ctx, h, &req, 200); err != nil {
			return places, "", err
		}
		k = slices.IndexFunc(places, fits)
	}
	if k < 0 {
		return places, "", nil
	}
	return places, places[k].ID, nil
}
