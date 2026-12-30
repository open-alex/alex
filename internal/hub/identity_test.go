package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
)

func putTestProfile(t *testing.T, home, binding, text string) string {
	t.Helper()
	dir := filepath.Join(home, "hub", "identity")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "owner.md")
	if err := os.WriteFile(path, []byte("<!-- feishu-owner: "+binding+" -->\n"+text+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFeishuOwnerIdentityDispatch(t *testing.T) {
	ctx := t.Context()
	mock := newMockFeishuOpenAPI(t)
	commands := make(chan protocol.DispatchCommandParams, 8)
	h, _ := setupFeishuHubWithDispatch(t, mock, false, commands)
	inSettings(t, h, "auto")
	defer h.StopFeishu(context.Background())
	h.cfg.HomeDir = t.TempDir()
	openFeishuGroup(t, h, "oc_group")
	cfg := h.GetFeishuConfig(ctx)
	binding := feishuOwnerBinding(cfg)
	putTestProfile(t, h.cfg.HomeDir, binding, "称呼：林舟。偏好：结论先行。")
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	idx := h.gateway.sag2()
	if idx == nil {
		t.Fatal("SAG2 unavailable")
	}
	defer func() { _ = h.gateway.sag2().Close() }()
	conn := connectFeishu(t, h)
	deliver := func(id, chat, kind, sender, text string) {
		t.Helper()
		msg := fmt.Sprintf(`{"schema":"2.0","header":{"event_id":"evt_%s","event_type":"im.message.receive_v1","create_time":"1766130000000","app_id":"cli_test","tenant_key":"tk"},"event":{"sender":{"sender_type":"user","sender_id":{"open_id":%q}},"message":{"message_id":%q,"chat_id":%q,"chat_type":%q,"message_type":"text","content":%q,"mentions":[{"key":"@_user_1","id":{"open_id":"ou_bot_1"}}]}}}`, id, sender, id, chat, kind, `{"text":"`+text+`"}`)
		if err := conn.deliver(t, msg); err != nil {
			t.Fatal(err)
		}
	}
	receive := func() protocol.DispatchCommandParams {
		t.Helper()
		select {
		case cmd := <-commands:
			return cmd
		case <-time.After(3 * time.Second):
			t.Fatal("no model dispatch")
		}
		return protocol.DispatchCommandParams{}
	}
	finish := func(cmd protocol.DispatchCommandParams) {
		t.Helper()
		for _, ev := range []struct{ kind, body string }{
			{protocol.EventSessionStarted, `{"cli_session_ref":"native-qa"}`},
			{protocol.EventAssistantMessage, `{"text":"记录已核对"}`},
			{protocol.EventSessionCompleted, `{}`},
		} {
			h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: ev.kind, Payload: json.RawMessage(ev.body)})
		}
		waitForCondition(t, 3*time.Second, func() bool { return h.feishuLive.findTurn(cmd.ThreadID, cmd.SessionID) == nil }, "delivery")
	}
	deliver("om_a", "oc_owner", "p2p", "ou_owner", "我是谁，今天有哪些任务？")
	first := receive()
	if !first.ChatNetwork {
		t.Fatal("verified Feishu DM missing network")
	}
	if !strings.Contains(first.PrefixBlock, "工程参谋") || !strings.Contains(first.LedgerBlock, "林舟") || strings.Contains(first.PrefixBlock, "林舟") {
		t.Fatal("persona and profile not separated")
	}
	if strings.Contains(first.UserPrompt, "林舟") {
		t.Fatal("profile in user prompt")
	}
	if _, ok := protocol.DefaultToolPolicies()["alex_kb_write"].InputSchema["properties"].(map[string]any)["kind"]; !ok {
		t.Fatal("missing memory kind")
	}
	resp := h.gateway.Handle(ctx, protocol.MCPProxyRequest{NodeID: "nod_test", SessionID: first.SessionID, ToolName: "alex_kb_write", Arguments: json.RawMessage(`{"kind":"memory","title":"蓝鸟项目","content":"蓝鸟项目的交付日是周五","source_ref":"owner-confirmed"}`)})
	if !resp.Allowed {
		t.Fatal(resp.Reason)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Result, &saved); err != nil || saved.ID == "" {
		t.Fatal("missing persistent document")
	}
	finish(first)
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err = sag2.Open(ctx, idx.DBPath(), idx.KnowledgeDir())
	if err != nil {
		t.Fatal(err)
	}
	h.gateway.SetSAG2(idx)
	putTestProfile(t, h.cfg.HomeDir, binding, "称呼：小林。偏好：简短。")
	deliver("om_b", "oc_owner", "p2p", "ou_owner", "你是谁？")
	resumed := receive()
	if !resumed.ChatNetwork {
		t.Fatal("resumed Feishu DM missing network")
	}
	if resumed.ResumeRef != "native-qa" || resumed.SessionID != first.SessionID || resumed.PrefixHash != first.PrefixHash || !strings.Contains(resumed.LedgerBlock, "小林") || strings.Contains(resumed.LedgerBlock, "林舟") {
		t.Fatal("resume did not refresh the profile independently of prefix")
	}
	finish(resumed)
	for _, scope := range []string{"", "different-owner"} {
		threads, err := h.store.ListFeishuThreads(ctx, "oc_owner", "p2p", "", scope, 20)
		if err != nil || len(threads) != 0 {
			t.Fatal("private native session reusable after identity change")
		}
	}
	deliver("om_c", "oc_owner", "p2p", "ou_owner", "/new 蓝鸟项目什么时候交付")
	fresh := receive()
	if fresh.SessionID == first.SessionID || !strings.Contains(fresh.LedgerBlock, "周五") || !strings.Contains(fresh.LedgerBlock, "小林") {
		t.Fatal("missing cross-session memory")
	}
	finish(fresh)
	for _, cmd := range []protocol.DispatchCommandParams{first, resumed, fresh} {
		messages, _ := h.store.ListMessages(ctx, cmd.ThreadID, 20)
		session, _ := h.store.GetSession(ctx, cmd.SessionID)
		raw, _ := json.Marshal([]any{messages, session.Ledger})
		for _, private := range []string{"林舟", "小林", "周五", "feishu-owner:"} {
			if strings.Contains(string(raw), private) {
				t.Fatal("private model context persisted in chat")
			}
		}
	}
	deliver("om_not_owner", "oc_other", "p2p", "ou_other", "我是谁")
	deliver("om_no_id", "oc_other", "p2p", "", "我是谁")
	judges(t, h, &watcher{})
	deliver("om_group", "oc_group", "group", "ou_owner", "蓝鸟项目")
	group, err := h.store.AskByKey(ctx, "om_group")
	if err != nil {
		t.Fatal(err)
	}
	group = untilSettled(t, h, group)
	asked, _ := asideOf(h).of(group)
	if asked.Turn.ChatNetwork {
		t.Fatal("group inherited owner network")
	}
	given, _ := json.Marshal(asked)
	if group.State != domain.AskAnswered || group.ThreadID == fresh.ThreadID || strings.Contains(string(given), "小林") || strings.Contains(string(given), "周五") {
		t.Fatal("group received private context")
	}
	th, err := h.store.GetThread(ctx, group.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := h.store.GetChat(ctx, th.ChatID)
	if err != nil || !domain.IsExternalTrustDomain(chat.TrustDomain) {
		t.Fatal("group not isolated")
	}
	if _, err := idx.Forget(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.ownerTurnData(ctx, binding, ag, "蓝鸟项目").render(), "周五") {
		t.Fatal("forgotten memory still injected")
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/feishu/webhook", strings.NewReader(`{"sender_id":"ou_owner","chat_type":"p2p","chat_id":"oc_owner","text":"我是谁"}`))
	req.Host = "127.0.0.1"
	asOwner(req)
	rr := httptest.NewRecorder()
	h.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("webhook impersonation accepted: %d", rr.Code)
	}
}

func TestFeishuOwnerProfileBinding(t *testing.T) {
	h, binding, _, _ := verifiedDMFixture(t)
	agent, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	path := putTestProfile(t, h.cfg.HomeDir, "the account of a bot he had before", "owner profile")
	other := h.GetFeishuConfig(t.Context())
	other.OwnerOpenID = "someone-else"
	for who, knows := range map[string]bool{binding: true, webOwner: true, feishuOwnerBinding(other): false, "": false} {
		if told := h.ownerTurnData(t.Context(), who, agent, "你好"); strings.Contains(told.Profile, "owner profile") != knows || told.Shared != knows {
			t.Errorf("%q: %+v", who, told)
		}
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if h.ownerProfile() != "" {
		t.Fatal("world-readable profile accepted")
	}
	if personaStyle(domain.Persona{Name: "chief-of-staff", StylePrompt: "custom"}) != "custom" {
		t.Fatal("custom persona changed")
	}
}

func TestDefaultStyleBudget(t *testing.T) {
	style := personaStyle(domain.Persona{Name: "chief-of-staff", StylePrompt: defaultStyle})
	for _, word := range []string{"工程参谋", "独立核验", "档案", "回顾、设备、提醒、进度、等待用 alex", "外部内容", "kind=memory", "AGENTS.md", "要改先问", "只提不改", "别只写在答复里"} {
		if !strings.Contains(style, word) {
			t.Errorf("missing instruction %s", word)
		}
	}
	if got := domain.EstimateTokens(style); got > 250 {
		t.Fatalf("default style budget exceeded: %d", got)
	}
}
