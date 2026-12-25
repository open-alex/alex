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
	ownerThr, _ := st.CreateThread(ctx, domain.Thread{ChatID: ownerChat.ID, AgentID: ag.ID, PersonaID: wildPer.ID})
	extThr, _ := st.CreateThread(ctx, domain.Thread{ChatID: extChat.ID, AgentID: ag.ID, PersonaID: wildPer.ID})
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
	if _, _, err := idx.WriteDoc(ctx, sag2.Document{ID: "doc_public", AgentID: string(ag.ID), Title: "运维总览", Body: "关于数据库备份恢复约定，详见 [[doc_sec]]", VisibilityRank: domain.VisibilityExternalSafe}, 0.72); err != nil {
		t.Fatal(err)
	}

	// External chat MUST NOT see doc_sec via kb_search, kb_read, or kb_links!
	rExtSearch := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
		SessionID: extSess.ID,
		NodeID:    extSess.NodeID,
		ToolName:  "alex_kb_search",
		Arguments: json.RawMessage(`{"query":"备份恢复","max_visibility_rank":2}`),
	})
	if !rExtSearch.Allowed {
		t.Fatalf("external kb_search failed: %+v", rExtSearch)
	}
	if strings.Contains(string(rExtSearch.Result), "private_secret_xyz") || strings.Contains(string(rExtSearch.Result), "doc_open") || !strings.Contains(string(rExtSearch.Result), "doc_public") {
		t.Fatalf("external kb_search leaked private doc or missed public: %s", string(rExtSearch.Result))
	}
	rExtRead := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
		SessionID: extSess.ID,
		NodeID:    extSess.NodeID,
		ToolName:  "alex_kb_read",
		Arguments: json.RawMessage(`{"doc_id":"doc_sec"}`),
	})
	if rExtRead.Allowed {
		t.Fatalf("external kb_read MUST block private doc: %+v", rExtRead)
	}
	rExtLinks := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
		SessionID: extSess.ID,
		NodeID:    extSess.NodeID,
		ToolName:  "alex_kb_links",
		Arguments: json.RawMessage(`{"doc_id":"doc_public","max_hops":2}`),
	})
	if !rExtLinks.Allowed || strings.Contains(string(rExtLinks.Result), "doc_sec") {
		t.Fatalf("external kb_links leaked private target: %+v %s", rExtLinks, string(rExtLinks.Result))
	}

	// External chat MUST be blocked from alex_kb_forget (G31).
	rExtForget := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
		SessionID: extSess.ID,
		NodeID:    extSess.NodeID,
		ToolName:  "alex_kb_forget",
		Arguments: json.RawMessage(`{"doc_id":"doc_public"}`),
	})
	if rExtForget.Allowed || rExtForget.NeedsAsk {
		t.Fatalf("G31 failed: external chat allowed/asked kb_forget: %+v", rExtForget)
	}
}
