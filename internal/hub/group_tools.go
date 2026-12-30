package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"
)

// groupTools are the tools of Alex that an answer in a group may use: to look
// things up in what the owner lets others read, and in the services he picked.
// The device offers no other, and groupTool refuses the rest once more.
func groupTools(ctx context.Context, h *Hub, p domain.Profile) (tools []string) {
	if h.gateway.sag2() != nil {
		tools = append(tools, "alex_kb_search", "alex_kb_read")
	}
	if v, err := h.connections(ctx); err == nil && slices.ContainsFunc(p.Tools, func(t domain.ProfileTool) bool { return v.picked(t) != nil }) {
		tools = append(tools, "alex_extension_list", "alex_extension_call")
	}
	return tools
}

// groupShelf is what an answer in a group may be looked up in, as sag2.Shelf
// tells it. A document that was changed after the owner had picked it is out
// until he picks it again.
func groupShelf(ctx context.Context, h *Hub, agent domain.AgentID, p domain.Profile) (docs []string, state string, err error) {
	idx := h.gateway.sag2()
	if idx == nil {
		return nil, "", nil
	}
	picked := map[string]string{}
	for _, d := range p.Docs {
		picked[d.ID] = d.Digest
	}
	return idx.Shelf(ctx, string(agent), picked)
}

// picked finds what the owner picked for a profile, if it only looks things up,
// has not changed since, and he still allows it.
func (v connections) picked(t domain.ProfileTool) *connector.Tool {
	c := v.Items[t.Service]
	now := c.tool(t.Tool)
	if t.Changes || now == nil || now.Digest != t.Digest || c.Paused || !c.Allowed[t.Tool] || !c.Reads[t.Tool] {
		return nil
	}
	return now
}

// groupTool runs a tool for a question from a group, for as long as that is being
// worked on.
func groupTool(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, tool string, raw json.RawMessage) (any, error) {
	refused := say.Errorf("在群里用不了这个工具")
	if h == nil {
		return nil, refused
	}
	j := h.groups.at(sess.ID)
	if j == nil || !slices.Contains(groupTools(ctx, h, j.profile), tool) || len(raw) > 32768 || scrub(string(raw)) != string(raw) {
		return nil, refused
	}
	docs, _, err := groupShelf(ctx, h, th.AgentID, j.profile)
	if err != nil {
		return nil, err
	}
	idx := h.gateway.sag2()
	switch tool {
	case "alex_kb_search":
		var in struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		found, err := idx.Search(ctx, sag2.SearchRequest{AgentID: string(th.AgentID), Query: in.Query, Also: docs, Limit: min(max(in.Limit, 0), 20)})
		if err != nil {
			return nil, err
		}
		type hit struct {
			DocID   string `json:"doc_id"`
			Title   string `json:"title"`
			Heading string `json:"heading,omitempty"`
			Snippet string `json:"snippet"`
		}
		hits := []hit{}
		for _, f := range found.Hits {
			hits = append(hits, hit{f.DocID, f.Title, f.Heading, f.Snippet})
		}
		return map[string]any{"hits": hits}, nil
	case "alex_kb_read":
		var in struct {
			DocID string `json:"doc_id"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		in.DocID = strings.TrimSpace(in.DocID)
		most := domain.VisibilityExternalSafe
		if slices.Contains(docs, in.DocID) {
			most = domain.VisibilityPrivate
		}
		doc, err := idx.ReadDoc(ctx, in.DocID, most)
		if err != nil || doc.Kind == "archive" || doc.Status != "active" || doc.AgentID != "shared" && doc.AgentID != string(th.AgentID) {
			return nil, fmt.Errorf("document unavailable")
		}
		return map[string]string{"doc_id": doc.ID, "title": doc.Title, "body": doc.Body}, nil
	}
	v, err := h.connections(ctx)
	if err != nil {
		return nil, refused
	}
	if tool == "alex_extension_list" {
		out := map[string][]connector.Tool{}
		for _, t := range j.profile.Tools {
			if now := v.picked(t); now != nil {
				offered := *now
				offered.ReadOnly = true
				offered.Digest = v.pin(v.Items[t.Service], now)
				out[t.Service] = append(out[t.Service], offered)
			}
		}
		return out, nil
	}
	var a connectorArgs
	if json.Unmarshal(raw, &a) != nil || !slices.ContainsFunc(j.profile.Tools, func(t domain.ProfileTool) bool {
		return t.Service == a.Service && t.Tool == a.Tool && v.picked(t) != nil
	}) {
		return nil, refused
	}
	return h.callConnection(ctx, sess, v, a)
}
