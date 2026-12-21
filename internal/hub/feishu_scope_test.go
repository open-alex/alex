package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestFeishuScopedGroupDispatch(t *testing.T) {
	ctx := t.Context()
	mock := newMockFeishuOpenAPI(t)
	mock.listMessagesItems = []map[string]any{
		{"message_id": "om_case", "chat_id": "oc_public", "msg_type": "text", "body": map[string]any{"content": `{"text":"Release note"}`}},
		{"message_id": "om_skip", "chat_id": "oc_public", "msg_type": "text", "body": map[string]any{"content": `{"text":"unrelated"}`}},
	}
	commands := make(chan protocol.DispatchCommandParams, 4)
	h, _ := setupFeishuHubWithDispatch(t, mock, false, commands)
	h.alerts = []string{"private-alert-canary"}
	defer h.StopFeishu(context.Background())
	cfg := h.GetFeishuConfig(ctx)
	cfg.AllowedChatIDs = []string{"oc_public"}
	if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	send := func(id string) SendResult {
		r, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: "om_" + id, ChatType: "group", ChatID: id, MsgType: "text", SenderID: "ou_owner", Text: "构建日志", IsMention: true})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := send("oc_other"); r.ThreadID != "" {
		t.Fatal("group allowlist ignored")
	}
	r := send("oc_public")
	if r.ThreadID == "" {
		t.Fatal("allowed group ignored")
	}
	select {
	case cmd := <-commands:
		if !strings.HasPrefix(cmd.UserPrompt, "<external_data nonce=") || !strings.Contains(cmd.UserPrompt, "构建日志") || !strings.Contains(cmd.UserPrompt, "Release note") {
			t.Fatal("untrusted group text and context must be inside the envelope")
		}
		if strings.Contains(cmd.LedgerBlock, "private-alert-canary") || strings.Contains(cmd.LedgerBlock, "[SLOTS]") {
			t.Fatal("external dispatch includes private Hub state")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing group dispatch")
	}
	sess, err := h.store.GetSession(ctx, r.SessionID)
	if err != nil || sess.PermissionMode != domain.PermPlan {
		t.Fatalf("group session permission %s: %v", sess.PermissionMode, err)
	}
	call := func(tool, args string) protocol.MCPProxyResponse {
		return h.gateway.Handle(ctx, protocol.MCPProxyRequest{NodeID: r.NodeID, SessionID: r.SessionID, ToolName: tool, Arguments: json.RawMessage(args)})
	}
	for _, tool := range []string{"alex_thread_list", "alex_secret_list", "alex_task_update", "alex_session_send", "alex_kb_write"} {
		if got := call(tool, "{}"); got.Allowed || got.NeedsAsk {
			t.Errorf("%s exceeded group ceiling", tool)
		}
	}
	if got := call("alex_im_history", `{"chat_id":"oc_other"}`); got.Allowed {
		t.Fatal("unrelated chat history allowed")
	}
	got := call("alex_im_search", `{"query":"release"}`)
	if !got.Allowed || !strings.Contains(string(got.Result), "Release note") || strings.Contains(string(got.Result), "unrelated") || !strings.Contains(string(got.Result), "recent") {
		t.Fatalf("scoped search: %s %s", got.Result, got.Reason)
	}

	if got := call("alex_im_search", `{"query":"release","chat_id":"oc_other"}`); got.Allowed {
		t.Fatal("cross-chat search")
	}
	runs, err := h.store.ListToolRunsBySession(ctx, r.SessionID, 50)
	if err != nil || len(runs) == 0 {
		t.Fatalf("tool audit: %v", err)
	}
	for _, run := range runs {
		if run.Tool == "alex_im_search" && (run.InputPreview != "" || run.OutputPreview != "" || run.Target != "") {
			t.Fatal("IM audit retained sensitive content")
		}
	}
	if err := h.store.SetChatTrustDomain(ctx, r.ChatID, "ext:oc_public", []string{"alex_ping"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: "om_2", ChatType: "group", ChatID: "oc_public", MsgType: "text", SenderID: "ou_owner", Text: "新任务：新话题", IsMention: true}); err != nil {
		t.Fatal(err)
	}
	if got := call("alex_im_search", `{"query":"release"}`); got.Allowed {
		t.Fatal("new turn reset narrower ceiling")
	}
}
