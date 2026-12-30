package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"
)

// groupTools are the tools of Alex that an answer in a group may use: to look
// things up in what the owner lets others read, and in the services he picked.
// The device offers no other, and groupTool refuses the rest once more.
func groupTools(ctx context.Context, h *Hub, p domain.Profile) (tools []string) {
	knowledge := h.gateway.sag2() != nil
	v, err := h.connections(ctx)
	service := err == nil && slices.ContainsFunc(p.Tools, func(t domain.ProfileTool) bool { return v.picked(t) != nil })
	for _, tool := range protocol.Builtins() {
		if tool.Group == protocol.GroupKnowledge && knowledge || tool.Group == protocol.GroupService && service {
			tools = append(tools, tool.Name)
		}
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
	binding, ok := protocol.LookupBuiltin(tool)
	if !ok || binding.RunGroup == nil {
		return nil, refused
	}
	return binding.RunGroup(&groupCall{h: h, sess: sess, agent: th.AgentID, profile: j.profile, docs: docs, raw: raw}, ctx)
}

type groupCall struct {
	h       *Hub
	sess    domain.Session
	agent   domain.AgentID
	profile domain.Profile
	docs    []string
	raw     json.RawMessage
}

func (c *groupCall) KBSearch(ctx context.Context) (any, error) {
	idx := c.h.gateway.sag2()
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal(c.raw, &in); err != nil {
		return nil, err
	}
	found, err := idx.Search(ctx, sag2.SearchRequest{AgentID: string(c.agent), Query: in.Query, Also: c.docs, Limit: min(max(in.Limit, 0), 20)})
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
}

func (c *groupCall) KBRead(ctx context.Context) (any, error) {
	idx := c.h.gateway.sag2()
	var in struct {
		DocID string `json:"doc_id"`
	}
	if err := json.Unmarshal(c.raw, &in); err != nil {
		return nil, err
	}
	in.DocID = strings.TrimSpace(in.DocID)
	most := domain.VisibilityExternalSafe
	if slices.Contains(c.docs, in.DocID) {
		most = domain.VisibilityPrivate
	}
	doc, err := idx.ReadDoc(ctx, in.DocID, most)
	if err != nil || doc.Kind == "archive" || doc.Status != "active" || doc.AgentID != "shared" && doc.AgentID != string(c.agent) {
		return nil, fmt.Errorf("document unavailable")
	}
	return map[string]string{"doc_id": doc.ID, "title": doc.Title, "body": doc.Body}, nil
}

func (c *groupCall) ExtensionList(ctx context.Context) (any, error) {
	v, err := c.h.connections(ctx)
	if err != nil {
		return nil, say.Errorf("在群里用不了这个工具")
	}
	out := map[string][]connector.Tool{}
	for _, t := range c.profile.Tools {
		if now := v.picked(t); now != nil {
			offered := *now
			offered.ReadOnly = true
			offered.Digest = v.pin(v.Items[t.Service], now)
			out[t.Service] = append(out[t.Service], offered)
		}
	}
	return out, nil
}

func (c *groupCall) ExtensionCall(ctx context.Context) (any, error) {
	v, err := c.h.connections(ctx)
	if err != nil {
		return nil, say.Errorf("在群里用不了这个工具")
	}
	var a connectorArgs
	if json.Unmarshal(c.raw, &a) != nil || !slices.ContainsFunc(c.profile.Tools, func(t domain.ProfileTool) bool {
		return t.Service == a.Service && t.Tool == a.Tool && v.picked(t) != nil
	}) {
		return nil, say.Errorf("在群里用不了这个工具")
	}
	return c.h.callConnection(ctx, c.sess, v, a)
}
