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

func verifiedDMFixture(t *testing.T) (*Hub, string, <-chan protocol.DispatchCommandParams, func(string, string) protocol.DispatchCommandParams) {
	t.Helper()
	ctx := t.Context()
	mock := newMockFeishuOpenAPI(t)
	mock.listMessagesItems = []map[string]any{{"message_id": "old", "chat_id": "oc_qa", "msg_type": "text", "body": map[string]any{"content": `{"text":"previous topic canary"}`}}}
	cmds := make(chan protocol.DispatchCommandParams, 5)
	h, _ := setupFeishuHubWithDispatch(t, mock, false, cmds)
	t.Cleanup(func() { h.StopFeishu(context.Background()) })
	h.cfg.HomeDir = t.TempDir()
	t.Cleanup(func() {
		if idx := h.gateway.sag2(); idx != nil {
			_ = idx.Close()
		}
	})
	binding := feishuOwnerBinding(h.GetFeishuConfig(ctx))

	send := func(id, text string) protocol.DispatchCommandParams {
		t.Helper()
		_, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: id, ChatID: "oc_qa", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text, ownerBinding: binding})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case cmd := <-cmds:
			ref, _ := json.Marshal(map[string]string{"cli_session_ref": "qa-" + string(cmd.SessionID)})
			h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionStarted, Payload: ref})
			h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventAssistantMessage, Payload: json.RawMessage(`{"text":"ok"}`)})
			h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage("{}")})
			waitForCondition(t, 3*time.Second, func() bool { return h.feishuLive.findTurn(cmd.ThreadID, cmd.SessionID) == nil }, "delivery")
			if cmd.UserPrompt != strings.TrimPrefix(text, "/new ") || strings.Contains(cmd.LedgerBlock, "[SLOTS]") || strings.Contains(cmd.LedgerBlock, "[LEDGER]") {
				t.Errorf("unexpected replay or boilerplate on %s", id)
			}
			return cmd
		case <-time.After(3 * time.Second):
			t.Fatal("dispatch timeout")
		}
		return protocol.DispatchCommandParams{}
	}
	return h, binding, cmds, send
}

func TestCacheVerifiedDMNoReplayOfTimelineOrProfile(t *testing.T) {
	h, binding, _, send := verifiedDMFixture(t)
	putTestProfile(t, h.cfg.HomeDir, binding, "称呼：林舟。")
	a := send("qa1", "你知道我是谁吗，顺便整理一下日程")
	b := send("qa2", "再说一遍")
	if !strings.Contains(a.LedgerBlock, "林舟") || a.SessionID != b.SessionID || b.ResumeRef != "qa-"+string(a.SessionID) || b.PrefixHash != a.PrefixHash || b.LedgerBlock != "" {
		t.Error("ordinary follow-up must add zero bytes")
	}
	putTestProfile(t, h.cfg.HomeDir, binding, "称呼：小林。")
	c := send("qa3", "那现在呢？")
	if c.SessionID != a.SessionID || !strings.Contains(c.LedgerBlock, "小林") {
		t.Error("profile update missed")
	}
	if d := send("qa4", "继续"); d.LedgerBlock != "" {
		t.Error("profile update repeated")
	}
	if e := send("qa5", "/new 测试"); e.SessionID == a.SessionID || !strings.Contains(e.LedgerBlock, "小林") {
		t.Error("new native session lacks profile")
	}
}
func TestCacheOrdinaryWebInputExact(t *testing.T) {
	commands := make(chan protocol.DispatchCommandParams, 1)
	h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, commands)
	defer h.StopFeishu(context.Background())
	h.cfg.HomeDir = t.TempDir()
	h.alerts = []string{"unrelated failure"}
	r, err := h.Send(t.Context(), SendRequest{Channel: "web", NodeName: "TestNode", Harness: domain.HarnessCodex, Prompt: "测试空白\n第二行"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case cmd := <-commands:
		if cmd.LedgerBlock != "<alex_delta>\n[本人档案] 当前来源未验证为本人，不能查看个人档案。问到身份或称呼时照实说，不要猜。\n</alex_delta>" || cmd.UserPrompt != "测试空白\n第二行" || cmd.SessionID != r.SessionID {
			t.Fatal("plain prompt polluted")
		}
	case <-time.After(time.Second):
		t.Fatal("no command")
	}
}

func TestDMVerifiedReplayWithStaleTitle(t *testing.T) {
	ctx := t.Context()
	h, binding, cmds, send := verifiedDMFixture(t)
	if err := h.writeSettings(personalSettings{Web: true, Name: "林舟", binding: binding, Revision: "new"}); err != nil {
		t.Fatal(err)
	}
	stale := send("qa1", "接着说，刚才网页给的新回执是什么？只答回执，不调工具。")
	cur := send("qa2", "/new 再核对一次我的称呼")
	if cur.ThreadID == stale.ThreadID {
		t.Fatal("new topic lost")
	}
	web, err := h.Send(ctx, SendRequest{Channel: "web", ThreadID: cur.ThreadID, Prompt: "仅本轮使用合成回执，不调工具。", Tier: "workhorse", ownerBinding: webOwner})
	if err != nil || web.SessionID != cur.SessionID {
		t.Fatalf("web lost session %v", err)
	}
	var cmd protocol.DispatchCommandParams
	select {
	case cmd = <-cmds:
	case <-time.After(3 * time.Second):
		t.Fatal("web dispatch timeout")
	}
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventAssistantMessage, Payload: json.RawMessage(`{"text":"合成回执"}`)})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage("{}")})
	last := send("qa3", "接着说，刚才网页给的最新回执是什么？只答回执，不调工具，也不要保存长期记忆。")
	if !cur.ChatNetwork || !cmd.ChatNetwork || !last.ChatNetwork {
		t.Fatal("Feishu and web must retain the same network policy")
	}
	if last.SessionID != cur.SessionID || last.ThreadID != cur.ThreadID || last.ResumeRef != "qa-"+string(cur.SessionID) || last.ResumeRef != cmd.ResumeRef || last.LedgerBlock != "" {
		t.Fatalf("identity or ledger mismatch")
	}
}
