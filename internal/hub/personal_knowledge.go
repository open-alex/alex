package hub

import (
	"context"

	"github.com/open-alex/alex/internal/domain"
)

// A verified owner speaking through a bot still isn't on the owner's
// private web page. Apply this gate to both knowledge and IM tools.
func (c *builtinCall) privateFeishuAllowed(ctx context.Context) bool {
	h := c.g.hub
	if h == nil || h.vault == nil || !c.g.maySearchArchive(ctx, c.sess, c.th, c.trustDomain) || !h.extensionOwner(ctx, c.sess) {
		return false
	}
	origin, e := h.store.GetChat(ctx, c.th.ChatID)
	return e == nil && origin.Channel == "web"
}

func (c *builtinCall) privateNotes(ctx context.Context, query, id string, limit int) ([]map[string]any, error) {
	h := c.g.hub
	list, e := h.vault.PersonalSources(ctx)
	if e != nil {
		return nil, e
	}
	if limit < 1 {
		limit = 5
	}
	limit = min(limit, 10)
	var hits []map[string]any
	for _, s := range list {
		rows, e := h.vault.PersonalNotes(ctx, s, query, id, limit-len(hits), h.now())
		if e != nil {
			return nil, e
		}
		for _, r := range rows {
			item := map[string]any{"doc_id": r.NoteID, "kind": "feishu", "visibility_rank": domain.VisibilityPrivate, "trust_origin": "external", "source": s.Binding.Name, "object_kind": r.Kind, "source_ref": r.ID, "chat_id": r.Chat, "sender": r.Sender, "at_ms": r.At, "revision": r.Revision}
			if id != "" {
				item["content"] = r.Draft
				item["evidence"] = shorten(r.Text, 1600)
			} else {
				item["snippet"] = shorten(r.Draft, 420)
			}
			hits = append(hits, item)
		}
		if len(hits) >= limit {
			break
		}
	}
	return hits, nil
}
