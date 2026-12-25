package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
)

func TestHubKnowledgeSearchBoundary(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	h.cfg.HomeDir = t.TempDir()
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	idx := h.gateway.sag2()
	if idx == nil {
		t.Fatal("missing index")
	}
	defer func() { _ = idx.Close() }()
	id := string(ag.ID)
	put := func(doc sag2.Document) sag2.Document {
		doc.AgreedAt = "2026-12-20T09:00:00Z"
		saved, _, err := idx.WriteDoc(ctx, doc, 1)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	other := put(sag2.Document{ID: "other", AgentID: "another", Title: "foreign note", Body: "never returned"})
	put(sag2.Document{ID: "bridge", AgentID: "shared", Title: "bridge", Body: "[[other]]"})
	put(sag2.Document{ID: "incidental", AgentID: id, Title: "FAQ", Body: "node_policy node_policy node_policy"})
	primary := put(sag2.Document{ID: "primary", AgentID: id, Title: "Node Policy", Body: "see [[bridge]]"})
	result, err := idx.Search(ctx, sag2.SearchRequest{AgentID: id, Query: "如何检查 nodePolicy", MaxVisibilityRank: 0})
	if err != nil || result.DegradeLevel != 0 || len(result.Hits) != 3 || result.Hits[0].DocID != "primary" {
		t.Fatalf("rewrite, rank or link filtering failed: %+v %v", result, err)
	}
	th := ownerToolThread(t, h, ag, per)
	sess, err := h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: "node", Harness: domain.HarnessFake})
	if err != nil {
		t.Fatal(err)
	}
	got := h.gateway.Handle(ctx, protocol.MCPProxyRequest{NodeID: sess.NodeID, SessionID: sess.ID, ToolName: "alex_kb_read", Arguments: json.RawMessage(`{"doc_id":"other"}`)})
	if got.Allowed {
		t.Fatalf("read across agents: %s", other.ID)
	}
	// On-disk visibility can change between rebuilds.
	primary.VisibilityRank = domain.VisibilityPrivate
	if err := os.WriteFile(filepath.Join(idx.KnowledgeDir(), primary.Path), []byte(sag2.RenderMarkdown(primary)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := idx.ReadDoc(ctx, primary.ID, 0); err == nil {
		t.Fatal("stale rank exposed reclassified Markdown")
	}
	after, err := idx.Search(ctx, sag2.SearchRequest{AgentID: id, Query: "nodePolicy", MaxVisibilityRank: 0})
	if err != nil || len(after.Hits) != 1 || after.Hits[0].DocID != "incidental" {
		t.Fatalf("reclassified document in search: %+v %v", after, err)
	}
	if links, err := idx.LinksForAgent(ctx, id, primary.ID, 2, 0); err != nil || len(links) != 0 {
		t.Fatal("reclassified document exposed links")
	}
	if _, _, err := idx.WriteDoc(ctx, sag2.Document{ID: "../invalid", AgentID: id, Title: "bad"}, 1); err == nil {
		t.Fatal("accepted invalid document id")
	}
}
