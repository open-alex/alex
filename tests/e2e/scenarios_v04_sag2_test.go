package e2e

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/store"
)

func TestScenariosV04SAG2(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(tmp, "alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	key, _, _ := store.GenerateRecoveryKey()
	vault, _ := store.NewVault(st, key)
	h := hub.New(st, vault, hub.Config{HomeDir: tmp})
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}

	idx, err := sag2.Open(ctx, filepath.Join(tmp, "hub", "cache", "sag2.db"), filepath.Join(tmp, "hub", "knowledge"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	h.Gateway().SetSAG2(idx)

	ownerChat, _ := st.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "owner-main", AgentID: ag.ID, PersonaID: "per_w"})
	extChat, _ := st.UpsertChat(ctx, domain.Chat{Channel: "feishu", ExternalChatID: "oc_ext_sag2", AgentID: ag.ID, PersonaID: "per_w"})
	_ = st.SetChatTrustDomain(ctx, extChat.ID, domain.ExternalTrustDomain("oc_ext_sag2"), []string{"read"})

	wildPer := domain.Persona{ID: "per_w", Name: "wild", ToolAllow: []string{"*"}}
	_ = st.CreatePersona(ctx, wildPer)
	ownerThr, _ := st.CreateThread(ctx, domain.Thread{ChatID: ownerChat.ID, AgentID: ag.ID, PersonaID: wildPer.ID}, store.ByOwner)
	extThr, _ := st.CreateThread(ctx, domain.Thread{ChatID: extChat.ID, AgentID: ag.ID, PersonaID: wildPer.ID}, store.ByOwner)
	ownerSess, _ := st.CreateSession(ctx, domain.Session{ID: "ses_own_sag", ThreadID: ownerThr.ID, NodeID: "nod_1", Harness: domain.HarnessFake})
	extSess, _ := st.CreateSession(ctx, domain.Session{ID: "ses_ext_sag", ThreadID: extThr.ID, NodeID: "nod_1", Harness: domain.HarnessFake})

	// Owner writes a private doc and an external_safe doc linked to it.
	rPriv := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
		SessionID: ownerSess.ID,
		NodeID:    ownerSess.NodeID,
		ToolName:  "alex_kb_write",
		Arguments: json.RawMessage(`{"id":"doc_sec","title":"私密架构","content":"数据库备份恢复约定 private_secret_xyz","visibility_rank":2}`),
	})
	if !rPriv.Allowed {
		t.Fatalf("owner kb_write private failed: %+v", rPriv)
	}
	rPub := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
		SessionID: ownerSess.ID,
		NodeID:    ownerSess.NodeID,
		ToolName:  "alex_kb_write",
		Arguments: json.RawMessage(`{"id":"doc_open","title":"运维总览","content":"关于数据库备份恢复约定，详见 [[doc_sec]]","visibility_rank":0}`),
	})
	if !rPub.Allowed {
		t.Fatalf("owner kb_write public failed: %+v", rPub)
	}
	// A model does not make anything public. What is, the owner has agreed to.
	if doc, err := idx.ReadDoc(ctx, "doc_open", domain.VisibilityPrivate); err != nil || doc.VisibilityRank != domain.VisibilityPrivate {
		t.Fatalf("%+v %v", doc, err)
	}
	if _, _, err := idx.WriteDoc(ctx, sag2.Document{ID: "doc_public", AgentID: string(ag.ID), Title: "运维总览", Body: "关于数据库备份恢复约定，详见 [[doc_sec]]", VisibilityRank: domain.VisibilityExternalSafe, AgreedAt: "2026-12-20T09:00:00Z"}, 0.72); err != nil {
		t.Fatal(err)
	}

	// What is looked up for others MUST NOT show doc_sec, neither by search nor by
	// reading or following links.
	found, err := idx.Search(ctx, sag2.SearchRequest{AgentID: string(ag.ID), Query: "备份恢复"})
	if raw, _ := json.Marshal(found); err != nil || strings.Contains(string(raw), "private_secret_xyz") || strings.Contains(string(raw), "doc_open") || !strings.Contains(string(raw), "doc_public") {
		t.Fatalf("search for others leaked a private doc or missed the public one: %s %v", raw, err)
	}
	if doc, err := idx.ReadDoc(ctx, "doc_sec", domain.VisibilityExternalSafe); err == nil {
		t.Fatalf("others may read a private doc: %+v", doc)
	}
	links, err := idx.LinksForAgent(ctx, string(ag.ID), "doc_public", 2, domain.VisibilityExternalSafe)
	if raw, _ := json.Marshal(links); err != nil || strings.Contains(string(raw), "doc_sec") {
		t.Fatalf("links for others leaked a private target: %s %v", raw, err)
	}

	// An external chat gets none of the tools itself: they are there only while a
	// question from it is being worked on, and never one that changes something.
	for tool, args := range map[string]string{
		"alex_kb_search": `{"query":"备份恢复","max_visibility_rank":2}`,
		"alex_kb_read":   `{"doc_id":"doc_sec"}`,
		"alex_kb_links":  `{"doc_id":"doc_public","max_hops":2}`,
		"alex_kb_forget": `{"doc_id":"doc_public"}`,
	} {
		if got := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{SessionID: extSess.ID, NodeID: extSess.NodeID, ToolName: tool, Arguments: json.RawMessage(args)}); got.Allowed || got.NeedsAsk {
			t.Fatalf("external chat allowed/asked %s: %+v", tool, got)
		}
	}
}
