package hub

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// saidAfter is a sentence the owner said after one that he takes elsewhere. It
// may belong to that one. Only he can tell, so he is asked.
type saidAfter struct {
	ID   domain.MessageID `json:"id"`
	Text string           `json:"text"`

	key    string // what its sender calls it
	waits  string // the followup it still is, if it has not gone out
	assets []string
	cut    bool
	tier   domain.PermissionMode // what it was to work with, if that was picked for it
}

// whatFollowed lists what the owner said in the conversation after a message, also
// what still waits there.
func whatFollowed(ctx context.Context, h *Hub, msg domain.Message) ([]saidAfter, error) {
	out := []saidAfter{}
	list, _, _, err := h.store.MessageWindow(ctx, msg.ThreadID, 200, "")
	if err != nil {
		return nil, err
	}
	routes, err := h.store.RoutesInThread(ctx, msg.ThreadID)
	if err != nil {
		return nil, err
	}
	k := slices.IndexFunc(list, func(m domain.Message) bool { return m.ID == msg.ID })
	if k < 0 {
		return out, nil
	}
	own := []string{"web", entryFeishu, "cli"}
	for _, m := range list[k+1:] {
		if m.SenderType != "user" || m.Recalled || !slices.Contains(own, m.SenderID) || routes[m.ID].MovedTo != "" || strings.TrimSpace(m.Content) == "" {
			continue
		}
		his, err := h.store.IsOwnerWord(ctx, m.ID)
		if err != nil {
			return nil, err
		}
		if !his { // moved, it would count as what the owner says
			continue
		}
		s := saidAfter{ID: m.ID, Text: m.Content, key: m.ExternalMsgID, cut: m.Truncated, tier: routes[m.ID].Permission}
		for _, a := range m.Attachments {
			s.assets = append(s.assets, a.ID)
		}
		out = append(out, s)
	}
	waits, err := h.store.Followups(ctx, msg.ThreadID)
	if err != nil {
		return nil, err
	}
	for _, f := range waits {
		req := unpack(f)
		if f.Status == store.FollowupSending || f.At.Before(msg.CreatedAt) || !slices.Contains(own, cmp.Or(req.Channel, "cli")) || byOthers(ctx, h, req) || slices.ContainsFunc(out, func(s saidAfter) bool { return s.ID == f.Message }) {
			continue
		}
		out = append(out, saidAfter{ID: f.Message, Text: f.Text, key: f.Key, waits: f.ID, assets: req.AssetIDs, tier: req.PermissionMode})
	}
	return out[:min(len(out), 5)], nil
}

// goneAlong marks the sentences that went elsewhere with another one. What has not
// gone out here yet never does.
func goneAlong(ctx context.Context, h *Hub, with store.Route, after []saidAfter) error {
	var failed []error
	for _, s := range after {
		if s.waits != "" {
			failed = append(failed, drop(ctx, h, s.waits, ""))
			continue
		}
		if s.key == "" {
			continue // its place in the conversation cannot be marked
		}
		log := with
		log.ID, log.Message, log.Quoted = domain.NewID("rte"), s.key, ""
		failed = append(failed, h.store.SaveRoute(ctx, log))
	}
	return errors.Join(failed...)
}
