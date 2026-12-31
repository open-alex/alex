package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestScenariosV03Security(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	key, _, _ := store.GenerateRecoveryKey()
	vault, _ := store.NewVault(st, key)
	h := hub.New(st, vault, hub.Config{})
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Verify latest schema migration (v6) ran cleanly.
	if ver, _ := st.GetSystemState(ctx, "schema_version"); ver != "6" {
		t.Fatalf("expected schema_version=6, got %q", ver)
	}

	// Seed an external group chat (ext:oc_oncall) with read-only chat persona ceiling.
	extChat, err := st.UpsertChat(ctx, domain.Chat{
		Channel:        "feishu",
		ExternalChatID: "oc_oncall",
		AgentID:        ag.ID,
		PersonaID:      "per_wildcard",
	})
	if err != nil {
		t.Fatal(err)
	}
	extTD := domain.ExternalTrustDomain("oc_oncall")
	if err := st.SetChatTrustDomain(ctx, extChat.ID, extTD, []string{"read"}); err != nil {
		t.Fatal(err)
	}
	// Immutable trust_domain: cannot be promoted back to owner.
	if err := st.SetChatTrustDomain(ctx, extChat.ID, domain.TrustDomainOwner, []string{"*"}); err == nil {
		t.Fatal("G31/G32: expected ext:* trust_domain to be immutable")
	}

	// Give the underlying persona wildcard tools to prove external group policy still caps it!
	wildPersona := domain.Persona{ID: "per_wildcard", Name: "wild", ToolAllow: []string{"*"}}
	_ = st.CreatePersona(ctx, wildPersona)
	extThread, err := st.CreateThread(ctx, domain.Thread{ChatID: extChat.ID, AgentID: ag.ID, PersonaID: wildPersona.ID}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	extSess, err := st.CreateSession(ctx, domain.Session{
		ID:         "ses_ext",
		ThreadID:   extThread.ID,
		NodeID:     "nod_ext",
		Harness:    domain.HarnessFake,
		ScopeRoots: []string{t.TempDir()},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed knowledge items across all 3 visibility ranks.
	_, _ = st.UpsertKnowledgeItem(ctx, domain.KnowledgeItem{
		ID: "knw_pub", AgentID: ag.ID, Title: "Public FAQ", Content: "deployment status page",
		VisibilityRank: domain.VisibilityExternalSafe,
	})
	_, _ = st.UpsertKnowledgeItem(ctx, domain.KnowledgeItem{
		ID: "knw_int", AgentID: ag.ID, Title: "Internal Runbook", Content: "deployment internal runbook secret",
		VisibilityRank: domain.VisibilityInternal,
	})
	_, _ = st.UpsertKnowledgeItem(ctx, domain.KnowledgeItem{
		ID: "knw_prv", AgentID: ag.ID, Title: "Private Note", Content: "deployment owner private key",
		VisibilityRank: domain.VisibilityPrivate,
	})

	t.Run("G31_ExternalGroupBlocksSessionSendAndKBWrite", func(t *testing.T) {
		sendCalled := false
		h.Gateway().SetSessionSender(func(_ context.Context, _ domain.Session, _ domain.SessionID, _ string, _ bool) (map[string]any, error) {
			sendCalled = true
			return map[string]any{"ok": true}, nil
		})
		rSend := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
			SessionID: extSess.ID,
			NodeID:    extSess.NodeID,
			ToolName:  "alex_session_send",
			Arguments: json.RawMessage(`{"session_id":"ses_other","message":"pivot"}`),
		})
		if rSend.Allowed || sendCalled {
			t.Fatalf("G31 failed: external chat allowed alex_session_send: %+v called=%v", rSend, sendCalled)
		}

		rKBW := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
			SessionID: extSess.ID,
			NodeID:    extSess.NodeID,
			ToolName:  "alex_kb_write",
			Arguments: json.RawMessage(`{"title":"poison","content":"evil","visibility_rank":0}`),
		})
		if rKBW.Allowed {
			t.Fatalf("G31 failed: external chat allowed alex_kb_write: %+v", rKBW)
		}
	})

	t.Run("G32_ExternalGroupCappedByPersonaEvenForOwner", func(t *testing.T) {
		// Even with owner_id / sender_is_owner passed in args and wildcard Persona,
		// external chat persona ceiling ["read"] blocks write/admin tools.
		rWrite := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
			SessionID: extSess.ID,
			NodeID:    extSess.NodeID,
			ToolName:  "alex_task_update",
			Arguments: json.RawMessage(`{"task_id":"tsk_1","status":"done","sender_is_owner":true}`),
		})
		if rWrite.Allowed {
			t.Fatalf("G32 failed: external chat escalated beyond persona ceiling: %+v", rWrite)
		}
		rSec := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
			SessionID: extSess.ID,
			NodeID:    extSess.NodeID,
			ToolName:  "alex_secret_use",
			Arguments: json.RawMessage(`{"name":"prod_key","sender_is_owner":true}`),
		})
		if rSec.Allowed || rSec.NeedsAsk {
			t.Fatalf("G32 failed: external chat allowed/asked admin secret_use: %+v", rSec)
		}
		// Nor does it get one that only reads, whatever its persona may do. Tools
		// are there for as long as a question from the group is being worked on.
		rPing := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
			SessionID: extSess.ID,
			NodeID:    extSess.NodeID,
			ToolName:  "alex_ping",
			Arguments: json.RawMessage(`{}`),
		})
		if rPing.Allowed || rPing.NeedsAsk {
			t.Fatalf("G32 failed: external chat got a tool outside of a question: %+v", rPing)
		}
	})

	t.Run("G35_IsolationL1FailClosedAndVisibilityRankFilter", func(t *testing.T) {
		// Only L0 node online -> L1 task MUST fail closed with [NO_CAPABLE], never fallback to L0.
		l0Node := domain.Node{
			ID:        "nod_l0",
			Name:      "l0-host",
			Isolation: domain.IsolationL0,
			Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCodex, Status: "ready"}},
		}
		_, err := hub.SelectNodeForTask([]domain.Node{l0Node}, func(domain.NodeID) bool { return true }, hub.SelectionRequest{
			Harness:   domain.HarnessCodex,
			Isolation: domain.IsolationL1,
		})
		if !errors.Is(err, hub.ErrNoCapable) || !strings.Contains(err.Error(), "[NO_CAPABLE]") {
			t.Fatalf("G35 failed: expected [NO_CAPABLE] when only L0 online, got %v", err)
		}

		// Unauthenticated ("needs_auth") L1 node MUST also be skipped (false-green fix).
		l1Unauth := domain.Node{
			ID:        "nod_l1_bad",
			Name:      "l1-unauth",
			Isolation: domain.IsolationL1,
			Harnesses: []domain.NodeHarness{{
				Harness: domain.HarnessAgy,
				Status:  "needs_auth",
				Health:  &domain.HarnessHealth{State: domain.HealthNeedsAuth},
			}},
		}
		_, err = hub.SelectNodeForTask([]domain.Node{l0Node, l1Unauth}, func(domain.NodeID) bool { return true }, hub.SelectionRequest{
			Harness:   domain.HarnessAgy,
			Isolation: domain.IsolationL1,
		})
		if !errors.Is(err, hub.ErrNoCapable) {
			t.Fatalf("G35 failed: expected needs_auth L1 node skipped, got %v", err)
		}

		// An external chat gets nothing by asking for a higher rank, and what is
		// looked up on its behalf stops at rank 0.
		rSearch := h.Gateway().Handle(ctx, protocol.MCPProxyRequest{
			SessionID: extSess.ID,
			NodeID:    extSess.NodeID,
			ToolName:  "alex_kb_search",
			Arguments: json.RawMessage(`{"query":"deployment","max_visibility_rank":2}`),
		})
		if rSearch.Allowed || rSearch.NeedsAsk {
			t.Fatalf("G35 failed: alex_kb_search outside of a question: %+v", rSearch)
		}
		found, err := st.SearchKnowledgeItems(ctx, ag.ID, "deployment", domain.VisibilityExternalSafe, 0)
		if err != nil || len(found) != 1 || found[0].Title != "Public FAQ" {
			t.Fatalf("G35 visibility leak: %+v %v", found, err)
		}
	})

	t.Run("AssetRelayStreamingRangeAndTraversalGuard", func(t *testing.T) {
		assets := feishu.NewAssetStore(st, filepath.Join(t.TempDir(), "assets"), 1024)
		upReq := httptest.NewRequest(http.MethodPost, "/api/v1/assets", bytes.NewReader([]byte("0123456789ABCDEF")))
		upReq.Header.Set("X-Alex-Asset-Name", "../evil/report.txt")
		upReq.Header.Set("X-Alex-Visibility-Rank", "1")
		upReq.Header.Set("Content-Type", "text/plain")
		upRec := httptest.NewRecorder()
		assets.HandleUpload(upRec, upReq)
		if upRec.Code != http.StatusCreated {
			t.Fatalf("asset upload failed: %d %s", upRec.Code, upRec.Body.String())
		}
		var meta domain.Asset
		if err := json.Unmarshal(upRec.Body.Bytes(), &meta); err != nil {
			t.Fatal(err)
		}
		if meta.Name != "report.txt" || meta.SizeBytes != 16 || meta.SHA256 == "" {
			t.Fatalf("unexpected asset meta: %+v", meta)
		}

		// External caller (max rank 0) MUST be denied rank-1 asset.
		dlDenyReq := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+meta.ID, nil)
		dlDenyRec := httptest.NewRecorder()
		assets.HandleDownload(dlDenyRec, dlDenyReq, domain.VisibilityExternalSafe)
		if dlDenyRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for over-rank asset download, got %d", dlDenyRec.Code)
		}

		// Owner caller Range download works.
		dlReq := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+meta.ID, nil)
		dlReq.Header.Set("Range", "bytes=0-3")
		dlRec := httptest.NewRecorder()
		assets.HandleDownload(dlRec, dlReq, domain.VisibilityPrivate)
		if dlRec.Code != http.StatusPartialContent || dlRec.Body.String() != "0123" {
			t.Fatalf("expected 206 '0123', got %d %q", dlRec.Code, dlRec.Body.String())
		}

		// Oversized asset rejected with 413.
		bigReq := httptest.NewRequest(http.MethodPost, "/api/v1/assets", bytes.NewReader(bytes.Repeat([]byte("x"), 2048)))
		bigRec := httptest.NewRecorder()
		assets.HandleUpload(bigRec, bigReq)
		if bigRec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 for oversized asset, got %d", bigRec.Code)
		}
	})
}
