package e2e

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

func TestScenariosV04Ops(t *testing.T) {
	t.Run("SchemaV1ToV6Idempotent", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "legacy_v1.db")
		db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=journal_mode(WAL)")
		if err != nil {
			t.Fatal(err)
		}
		// Seed minimal v1 tables with an existing chat/node row.
		legacyDDL := `
CREATE TABLE system_state (key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT INTO system_state(key, value) VALUES ('schema_version', '1');
CREATE TABLE chats (
	id TEXT PRIMARY KEY, channel TEXT NOT NULL, external_chat_id TEXT NOT NULL,
	agent_id TEXT NOT NULL, persona_id TEXT NOT NULL DEFAULT '', active_thread_id TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL, UNIQUE(channel, external_chat_id)
);
INSERT INTO chats(id, channel, external_chat_id, agent_id, created_at) VALUES ('cht_v1', 'cli', 'main', 'agt_1', '2026-01-01T00:00:00Z');
CREATE TABLE nodes (
	id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, labels_json TEXT NOT NULL DEFAULT '{}',
	auth_token_hash TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'offline',
	last_seen_at TEXT NOT NULL, last_hub_event_seq INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL
);
INSERT INTO nodes(id, name, auth_token_hash, last_seen_at, created_at) VALUES ('nod_v1', 'legacy-local', 'hash', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
`
		if _, err := db.ExecContext(t.Context(), legacyDDL); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		_ = db.Close()

		// First open upgrades v1 -> v6 preserving existing rows.
		st, err := store.Open(t.Context(), dbPath)
		if err != nil {
			t.Fatalf("upgrade open failed: %v", err)
		}
		ver, err := st.GetSystemState(t.Context(), "schema_version")
		if err != nil || ver != "6" {
			_ = st.Close()
			t.Fatalf("expected schema_version=6 after upgrade, got %q err=%v", ver, err)
		}
		ch, err := st.GetChat(t.Context(), "cht_v1")
		if err != nil || ch.ID != "cht_v1" {
			_ = st.Close()
			t.Fatalf("legacy chat lost on migration: %+v err=%v", ch, err)
		}
		_ = st.Close()

		// Second open is strictly idempotent.
		st2, err := store.Open(t.Context(), dbPath)
		if err != nil {
			t.Fatalf("idempotent re-open failed: %v", err)
		}
		defer func() { _ = st2.Close() }()
		if ver2, _ := st2.GetSystemState(t.Context(), "schema_version"); ver2 != "6" {
			t.Fatalf("expected schema_version=6 on reopen, got %q", ver2)
		}
		ch2, err := st2.GetChat(t.Context(), "cht_v1")
		if err != nil || ch2.ExternalChatID != "main" || ch2.AgentID != "agt_1" {
			t.Fatal("legacy chat changed after reopen")
		}
		n, err := st2.GetNode(t.Context(), "nod_v1")
		if err != nil || n.Name != "legacy-local" || n.AuthTokenHash != "hash" {
			t.Fatal("legacy node lost after reopen")
		}
	})

	t.Run("WireAndRESTStability", func(t *testing.T) {
		info := version.Current()
		if info.Version != fmt.Sprintf("%d.%d.%d", info.Major, info.Minor, info.Patch) || info.ProtocolVersion != 1 {
			t.Fatalf("inconsistent version or unexpected wire revision: %+v", info)
		}
		if protocol.MethodNodeRegister != "node.register" || protocol.MethodNodeMCPProxy != "node.mcp_proxy" ||
			protocol.MethodDispatchCommand != "hub.dispatch_command" || protocol.MethodNodeEvent != "node.event" || protocol.MethodAckEvents != "hub.ack_events" {
			t.Fatal("wire v1 method changed")
		}
		sb := NewSandbox(t, 2, false)
		h := sb.Hub.Handler()
		for _, ep := range []string{
			"/healthz",
			"/api/v1/status",
			"/api/v1/budget",
			"/api/v1/rsi/proposals",
			"/api/v1/backup/litestream/status",
			"/api/v1/missions",
		} {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740"+ep, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if ep == "/api/v1/status" {
				var res struct {
					Version version.Info `json:"version"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.Version != info {
					t.Fatalf("status and binary version disagree: %+v %v", res.Version, err)
				}
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("contract endpoint GET %s returned %d: %s", ep, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("P1_BudgetDailyCapPausesAutomaticWork", func(t *testing.T) {
		sb := NewSandbox(t, 2, false)
		h := sb.Hub.Handler()

		patchReq := httptest.NewRequest(http.MethodPatch, "http://127.0.0.1:9740/api/v1/budget", bytes.NewBufferString(`{"daily_cost_limit_usd":2.5,"max_consecutive_usage_unknown":3}`))
		patchRec := httptest.NewRecorder()
		h.ServeHTTP(patchRec, AsOwner(patchReq))
		if patchRec.Code != http.StatusOK {
			t.Fatalf("PATCH /api/v1/budget failed: %d %s", patchRec.Code, patchRec.Body.String())
		}

		if err := sb.Store.RecordUsage(sb.Ctx, domain.UsageEvent{Harness: domain.HarnessPi, CostUSD: 2.5}); err != nil {
			t.Fatal(err)
		}

		getReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/budget", nil)
		getRec := httptest.NewRecorder()
		h.ServeHTTP(getRec, getReq)
		var st hub.BudgetStatus
		if err := json.Unmarshal(getRec.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if !st.Paused {
			t.Fatalf("expected budget paused via HTTP status, got %+v", st)
		}

		// Manual Owner turn remains allowed with soft warning in StatusText.
		res, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			Channel:        "cli",
			ExternalChatID: "manual-budget-warn",
			Prompt:         "still allowed",
		})
		if err != nil {
			t.Fatalf("manual owner turn blocked by budget pause: %v", err)
		}
		if !strings.Contains(res.StatusText, "budget warning") {
			t.Fatalf("expected budget warning on manual turn, got %q", res.StatusText)
		}
		sb.WaitThreadStatus(res.ThreadID, "completed")

		resReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/budget/resume", nil)
		resRec := httptest.NewRecorder()
		h.ServeHTTP(resRec, AsOwner(resReq))
		if resRec.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/budget/resume failed: %d", resRec.Code)
		}
	})

	t.Run("P1_FeishuSaysItCannotHear", func(t *testing.T) {
		sb := NewSandbox(t, 2, false)
		there := httptest.NewServer(http.NotFoundHandler())
		defer there.Close()
		sb.Hub.SetFeishuClient(&feishu.HTTPClient{BaseURL: there.URL})
		if _, err := sb.Hub.UpdateFeishuConfig(sb.Ctx, domain.FeishuConfig{Mode: "lark_cli", OwnerOpenID: "ou_owner"}); err != nil {
			t.Fatal(err)
		}
		res, err := sb.Hub.HandleFeishuInbound(sb.Ctx, hub.FeishuInboundEvent{
			MessageID: "om_audio_defer_1",
			ChatID:    "oc_audio",
			ChatType:  "p2p",
			SenderID:  "ou_owner",
			MsgType:   "audio",
		})
		if err != nil {
			t.Fatalf("HandleFeishuInbound audio: %v", err)
		}
		// No executor has to spend a turn on a message nobody can hear.
		if res.ThreadID != "" || !strings.Contains(res.StatusText, "听不了语音") {
			t.Fatalf("%+v", res)
		}
	})

	t.Run("V04_RSIPatrolAsksForNothing", func(t *testing.T) {
		sb := NewSandbox(t, 2, false)
		sb.Hub.Circuit().RecordFailure("nod_1", "cc", "rate_limit", "429")
		sb.Hub.Circuit().RecordFailure("nod_1", "cc", "rate_limit", "429")
		sb.Hub.Circuit().RecordFailure("nod_1", "cc", "rate_limit", "429")

		h := sb.Hub.Handler()
		pReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/rsi/patrol", nil)
		pRec := httptest.NewRecorder()
		h.ServeHTTP(pRec, AsOwner(pReq))
		if pRec.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/rsi/patrol failed: %d %s", pRec.Code, pRec.Body.String())
		}
		var out struct {
			Created []hub.RSIProposal `json:"created"`
		}
		if err := json.Unmarshal(pRec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Created) != 1 || out.Created[0].Kind != "circuit_breaker" {
			t.Fatalf("expected the resting executor, got %+v", out)
		}
		if list, err := sb.Hub.Store().ListApprovals(t.Context(), ""); err != nil || len(list) != 0 {
			t.Fatalf("a finding was put up for approval: %+v %v", list, err)
		}
	})

	t.Run("V04_LitestreamConfigExcludesSAG2", func(t *testing.T) {
		sb := NewSandbox(t, 2, false)
		h := sb.Hub.Handler()
		// Reject config_path outside hub dir.
		badPath := filepath.Join(t.TempDir(), "escape.yml")
		badBody := `{"enabled":true,"replica_url":"file://` + filepath.Join(t.TempDir(), "rep") + `","config_path":"` + badPath + `"}`
		badReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/backup/litestream/config", bytes.NewBufferString(badBody))
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, AsOwner(badReq))
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for outside config_path, got %d %s", badRec.Code, badRec.Body.String())
		}

		body := `{"enabled":true,"replica_url":"file://` + filepath.Join(t.TempDir(), "rep") + `"}`
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/backup/litestream/config", bytes.NewBufferString(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, AsOwner(req))
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/backup/litestream/config failed: %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			ConfigPath string `json:"config_path"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(out.ConfigPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "alex.db") || !strings.Contains(string(raw), "sag2.db is intentionally EXCLUDED") {
			t.Fatalf("unexpected litestream.yml:\n%s", string(raw))
		}
	})
}
