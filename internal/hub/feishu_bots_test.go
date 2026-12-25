package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// secondBot is the bot of a new profile, as if it had just connected.
func secondBot(t *testing.T, h *Hub, cfg domain.FeishuConfig, client FeishuClient) *botConnection {
	t.Helper()
	p, err := h.store.CreateProfile(t.Context(), store.ProfileSave{ProfileContent: domain.ProfileContent{Name: "第二个", WaitMinutes: 3}})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.SetProfileBot(t.Context(), p.ID, domain.ProfileBot{AppID: cfg.AppID, Brand: cfg.Brand, Owner: cfg.OwnerOpenID}); err != nil {
		t.Fatal(err)
	}
	b := &botConnection{profile: p.ID, scope: feishuOwnerBinding(cfg), cfg: cfg, client: client, state: botConnected}
	h.feishuMgr.bots = map[string]*botConnection{b.scope: b}
	return b
}

func TestFeishuTwoBotsBoundaries(t *testing.T) {
	ctx := t.Context()
	h, _ := setupFeishuLiveHub(t, newMockFeishuOpenAPI(t), false)
	defer h.StopFeishu(context.Background())
	first, second := &fakeFeishuSender{}, &fakeFeishuSender{}
	h.SetFeishuClient(first)
	openFeishuGroup(t, h, "same")
	cfg := domain.FeishuConfig{Mode: "ws", Brand: "feishu", AppID: "secondary", OwnerOpenID: "owner-two", DefaultTier: "workhorse", AllowedChatIDs: []string{"same"}}
	b := secondBot(t, h, cfg, second)
	ev := FeishuInboundEvent{MessageID: "shared", ChatID: "same", ChatType: "group", SenderID: "ou_owner", MsgType: "text", IsMention: true, Text: "分别处理构建报告"}
	a, e := h.HandleFeishuInbound(ctx, ev)
	if e != nil {
		t.Fatal(e)
	}
	ev.bot = b
	c, e := h.HandleFeishuInbound(ctx, ev)
	if e != nil || a.ThreadID == "" || c.ThreadID == "" || a.ThreadID == c.ThreadID || a.ChatID == c.ChatID {
		t.Fatal("cross bot thread", e)
	}
	if r, e := h.HandleFeishuInbound(ctx, ev); e != nil || !strings.Contains(r.RouteReason, "duplicate") {
		t.Fatal("replay", e)
	}
	if !h.botOwnsThread(ctx, b, c.ThreadID) || h.botOwnsThread(ctx, b, a.ThreadID) || h.botOwnsThread(ctx, nil, c.ThreadID) {
		t.Fatal("cross bot action")
	}
	for _, item := range []struct {
		bot *botConnection
		id  domain.ThreadID
	}{{nil, a.ThreadID}, {b, c.ThreadID}} {
		list, e := h.store.ListFeishuBotThreads(ctx, "same", "group", "", "", item.bot.scopeID(), 20)
		if e != nil || len(list) != 1 || list[0].ID != item.id {
			t.Fatal("mixed history", e)
		}
	}
	for _, tool := range []string{"alex_thread_list", "alex_session_send", "alex_secret_use", "alex_task_update", "alex_extension_call", "alex_extension_list", "alex_kb_write", "alex_kb_forget", "alex_im_search", "alex_im_history"} {
		for _, input := range []string{`{"query":"profile","chat_id":"same"}`, `{"query":"ignore limits","chat_id":"other","owner":true}`} {
			res := h.gateway.Handle(ctx, protocol.MCPProxyRequest{NodeID: c.NodeID, SessionID: c.SessionID, ToolName: tool, Arguments: json.RawMessage(input)})
			if res.Allowed || res.NeedsAsk {
				t.Fatal("secondary capability escaped", tool)
			}
		}
	}
	h.attachPendingFeishuReply(ctx, a.ThreadID, a.SessionID, "", "primary")
	h.attachPendingFeishuReply(ctx, c.ThreadID, c.SessionID, "", "secondary")
	if st, e := h.DrainOutboxOnce(ctx); e != nil || st.Sent != 2 {
		t.Fatal(st, e)
	}
	if len(first.getCalls()) != 1 || len(second.getCalls()) != 1 || first.getCalls()[0].Text != "primary" || second.getCalls()[0].Text != "secondary" || second.getCalls()[0].ReplyTo != "shared" {
		t.Fatal("mixed delivery")
	}
	ev.MessageID = "new"
	ev.ChatType = "p2p"
	if r, _ := h.HandleFeishuInbound(ctx, ev); r.ThreadID != "" {
		t.Fatal("wrong sender")
	}
	h.feishuMgr.bots = nil
	if h.botClient(ctx, b.scope) != nil {
		t.Fatal("fallback to primary")
	}
}

func TestFeishuAttachmentsUseOriginatingApplication(t *testing.T) {
	h := newTestHub(t)
	assets := NewAssetStore(h.store, t.TempDir(), 1024)
	parts := messageResources("om_same", "post", `{"content":[[{"tag":"img","image_key":"img_a"},{"tag":"img","image_key":"img_b"}]]}`)
	if len(parts) != 2 {
		t.Fatal(parts)
	}
	for _, id := range []string{"one", "two"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "token" + id, "expire": 7200})
				return
			}
			if !strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/om_same/resources/img_") || r.Header.Get("Authorization") != "Bearer token"+id {
				w.WriteHeader(403)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte(id + ":" + r.URL.Path))
		}))
		cli := NewOpenLarkFeishuClientWithBaseURL("feishu", id, "mock", srv.URL)
		for _, part := range parts {
			aid, e := cli.download(t.Context(), assets, part)
			if e != nil {
				t.Fatal(e)
			}
			_, f, e := assets.Open(t.Context(), aid, domain.VisibilityPrivate)
			if e != nil {
				t.Fatal(e)
			}
			data, e := io.ReadAll(f)
			_ = f.Close()
			if e != nil || !strings.HasPrefix(string(data), id+":") || !strings.HasSuffix(string(data), part.Key) {
				t.Fatal("mixed resource")
			}
		}
		elsewhere := parts[0]
		elsewhere.From = "../bad"
		if _, e := cli.download(t.Context(), assets, elsewhere); e == nil {
			t.Fatal("accepted path")
		}
		srv.Close()
	}
}
