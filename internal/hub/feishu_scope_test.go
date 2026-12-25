package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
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
	if _, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: "om_2", ChatType: "group", ChatID: "oc_public", MsgType: "text", SenderID: "ou_owner", Text: "/new 新话题", IsMention: true}); err != nil {
		t.Fatal(err)
	}
	if got := call("alex_im_search", `{"query":"release"}`); got.Allowed {
		t.Fatal("new turn reset narrower ceiling")
	}
}

// feishuSays delivers a message the way the long connection does.
// feishuWire is Feishu's long connection. A test that sends something over it
// goes on once Alex has dealt with it, unless it uses the dispatcher itself.
type feishuWire struct {
	*dispatcher.EventDispatcher
	h *Hub
}

func connectFeishu(t *testing.T, h *Hub) *feishuWire {
	t.Helper()
	return &feishuWire{h.buildOpenLarkEventDispatcher(h.GetFeishuConfig(t.Context()), ""), h}
}

func (w *feishuWire) deliver(t *testing.T, raw string) error {
	t.Helper()
	_, err := w.Do(t.Context(), []byte(raw))
	waitForCondition(t, 10*time.Second, func() bool {
		w.h.feishuLive.mu.Lock()
		defer w.h.feishuLive.mu.Unlock()
		return len(w.h.feishuLive.taken) == 0
	}, "dealing with what came over the connection")
	return err
}

func feishuSays(t *testing.T, conn *feishuWire, id, chat, kind, sender, text string) {
	t.Helper()
	content, _ := json.Marshal(map[string]string{"text": text})
	if err := feishuDelivers(t, conn, id, chat, kind, sender, "text", string(content)); err != nil {
		t.Fatal(err)
	}
}

// An error makes Feishu deliver the message again.
func feishuDelivers(t *testing.T, conn *feishuWire, id, chat, kind, sender, msgType, content string) error {
	msg := fmt.Sprintf(`{"schema":"2.0","header":{"event_id":"evt_%s","event_type":"im.message.receive_v1","create_time":"1766130000000","app_id":"cli_test","tenant_key":"tk"},"event":{"sender":{"sender_type":"user","sender_id":{"open_id":%q}},"message":{"message_id":%q,"chat_id":%q,"chat_type":%q,"message_type":%q,"content":%q,"mentions":[{"key":"@_user_1","id":{"open_id":"ou_bot_1"}}]}}}`, id, sender, id, chat, kind, msgType, content)
	return conn.deliver(t, msg)
}

func startedNothing(t *testing.T, h *Hub, mock *mockFeishuOpenAPI) {
	t.Helper()
	if list, err := h.store.ListThreads(t.Context(), 10); err != nil || len(list) != 0 {
		t.Fatalf("started %d conversations: %v", len(list), err)
	}
	for _, c := range mock.snapshotCalls() {
		if strings.HasSuffix(c.Path, "/reply") || strings.HasSuffix(c.Path, "/reactions") {
			t.Fatalf("answered in the chat: %s %s", c.Path, c.Body)
		}
	}
}

func TestFeishuClosedGroupTellsOnlyTheOwnerOnce(t *testing.T) {
	mock := newMockFeishuOpenAPI(t)
	mock.groups = []map[string]any{{"chat_id": "oc_ops", "name": "发布值班"}, {"chat_id": "oc_new", "name": "新来的群"}}
	mock.createFailures = 1
	h, _ := setupFeishuHubWithDispatch(t, mock, false, nil)
	defer h.StopFeishu(context.Background())
	conn := connectFeishu(t, h)

	told := func() (sent []string) {
		for _, c := range mock.snapshotCalls() {
			if c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" {
				if !strings.Contains(c.Body, `"receive_id":"ou_owner"`) {
					t.Fatalf("told someone else: %s", c.Body)
				}
				sent = append(sent, c.Body)
			}
		}
		return sent
	}
	// The first reminder does not get through, so the next mention tries again.
	for i := range 4 {
		feishuSays(t, conn, fmt.Sprintf("om_ops_%d", i), "oc_ops", "group", "ou_colleague", "帮我把发布分支推一下")
	}
	startedNothing(t, h, mock)
	if sent := told(); len(sent) != 2 || !strings.Contains(sent[1], "发布值班") || !strings.Contains(sent[1], "alex.example.com%2Fchannels") {
		t.Fatalf("want one failed and one delivered reminder naming the group and linking the switch, got %q", sent)
	}
	feishuSays(t, conn, "om_new", "oc_new", "group", "ou_colleague", "你好")
	startedNothing(t, h, mock)
	if sent := told(); len(sent) != 3 || !strings.Contains(sent[2], "新来的群") {
		t.Fatalf("another group needs its own reminder, got %q", sent)
	}

	cfg := h.GetFeishuConfig(t.Context())
	cfg.AllowedChatIDs = []string{"oc_ops"}
	if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	feishuSays(t, conn, "om_open", "oc_ops", "group", "ou_colleague", "发布到哪一步了")
	list, err := h.store.ListThreads(t.Context(), 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("an open group must be answered, got %d: %v", len(list), err)
	}
	if chat, err := h.store.GetChat(t.Context(), list[0].ChatID); err != nil || chat.TrustDomain != "ext:oc_ops" {
		t.Fatalf("an open group is still an outside chat: %+v %v", chat, err)
	}
}

// The long connection may open before Feishu can say which number the bot has.
func TestFeishuDoesNotGuessWhoWasMentioned(t *testing.T) {
	mock := newMockFeishuOpenAPI(t)
	mock.botInfoFail = true
	h, _ := setupFeishuHubWithDispatch(t, mock, false, nil)
	defer h.StopFeishu(context.Background())
	openFeishuGroup(t, h, "oc_open")
	conn := connectFeishu(t, h)
	feishuSays(t, conn, "om_1", "oc_ops", "group", "ou_colleague", "你好")
	feishuSays(t, conn, "om_0", "oc_open", "group", "ou_colleague", "你好")
	if told := mock.toldOwner(); len(told) != 0 {
		t.Fatalf("told the owner about a guess: %q", told)
	}
	if list, err := h.store.ListThreads(t.Context(), 10); err != nil || len(list) != 0 {
		t.Fatalf("answered what may have been for somebody else: %+v %v", list, err)
	}
	if why := h.FeishuStatus(t.Context()).Nameless; !strings.Contains(why, "分不清群里 @ 的是不是它") {
		t.Fatalf("the page says %q", why)
	}
	mock.mu.Lock()
	mock.botInfoFail = false
	mock.mu.Unlock()
	feishuSays(t, conn, "om_2", "oc_ops", "group", "ou_colleague", "在吗")
	if told := mock.toldOwner(); len(told) != 1 {
		t.Fatalf("the number came back, but the owner was told %q", told)
	}
	if why := h.FeishuStatus(t.Context()).Nameless; why != "" {
		t.Fatalf("the page still says %q", why)
	}
}

func TestFeishuAnswersOnlyTheOwnerPrivately(t *testing.T) {
	for name, tc := range map[string]struct {
		mode, owner, kind, sender string
		answered                  bool
	}{
		"本人私聊":             {"ws", "ou_owner", "p2p", "ou_owner", true},
		"陌生人私聊":            {"ws", "ou_owner", "p2p", "ou_stranger", false},
		"没有发送人":            {"ws", "ou_owner", "p2p", "", false},
		"lark-cli 本人私聊":    {"lark_cli", "ou_owner", "p2p", "ou_owner", true},
		"lark-cli 陌生人私聊":   {"lark_cli", "ou_owner", "p2p", "ou_stranger", false},
		"没填本人编号":           {"ws", "", "p2p", "ou_owner", false},
		"没填本人编号也没有发送人":     {"ws", "", "p2p", "", false},
		"lark-cli 没填本人编号":  {"lark_cli", "", "p2p", "ou_owner", false},
		"沙箱不核对本人":          {"http", "", "p2p", "ou_anyone", true},
		"沙箱填了本人就核对":        {"http", "ou_owner", "p2p", "ou_stranger", false},
		"没写聊天类型":           {"ws", "ou_owner", "", "ou_owner", false},
		"飞书以后新增的聊天类型":      {"ws", "ou_owner", "topic_group", "ou_owner", false},
		"lark-cli 新增的聊天类型": {"lark_cli", "ou_owner", "topic_group", "ou_owner", false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			mock := newMockFeishuOpenAPI(t)
			h, _ := setupFeishuHubWithDispatch(t, mock, false, nil)
			defer h.StopFeishu(context.Background())
			cfg := h.GetFeishuConfig(ctx)
			cfg.Mode, cfg.OwnerOpenID, cfg.BaseURL = tc.mode, tc.owner, mock.srv.URL
			if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			say := func(id, text string) SendResult {
				res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: id, ChatID: "oc_dm", ChatType: tc.kind, SenderID: tc.sender, MsgType: "text", Text: text})
				if err != nil {
					t.Fatal(err)
				}
				return res
			}
			say("om_cmd", "/process on")
			if got := h.GetFeishuConfig(ctx).ShowProcessEnabled(); got != tc.answered {
				t.Fatalf("/process on changed the setting: %v", got)
			}
			if res := say("om_ask", "列一下仓库"); (res.ThreadID != "") != tc.answered {
				t.Fatalf("dispatched %q", res.ThreadID)
			}
			if !tc.answered {
				startedNothing(t, h, mock)
			}
		})
	}
}

func TestFeishuWithoutOwnerRefusesButtonsUntilFilledIn(t *testing.T) {
	ctx := t.Context()
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuHubWithDispatch(t, mock, false, nil)
	defer h.StopFeishu(context.Background())
	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: "om_apr", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "清理一下目录"})
	if err != nil || res.SessionID == "" {
		t.Fatal(res, err)
	}
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventApprovalRequested, Payload: json.RawMessage(`{"approval_id":"apr_1","kind":"tool_permission","payload":"{\"command\":\"rm -rf build\"}"}`)})
	click := func(operator string) string {
		t.Helper()
		resp, err := h.handleFeishuCardAction(ctx, &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: operator},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": "apr_1", "decision": "approve"}},
		}})
		if err != nil || resp.Toast == nil {
			t.Fatal(resp, err)
		}
		apr, err := h.lookupApproval(ctx, "apr_1")
		if err != nil {
			t.Fatal(err)
		}
		return resp.Toast.Type + " " + string(apr.Status)
	}
	setOwner := func(id string) {
		t.Helper()
		cfg := h.GetFeishuConfig(ctx)
		cfg.OwnerOpenID = id
		if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
	}
	setOwner("")
	for _, who := range []string{"ou_stranger", "ou_owner", ""} {
		if got := click(who); got != "error pending" {
			t.Fatalf("%q approved without a known owner: %s", who, got)
		}
	}
	setOwner("ou_owner")
	if got := click("ou_owner"); got != "success approved" {
		t.Fatal(got)
	}
}

func feishuPageStatus(t *testing.T, h *Hub, edit func(*http.Request)) (st FeishuRuntimeStatus) {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/channels/feishu/status", nil, edit)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil {
		t.Fatal(w.Code, w.Body)
	}
	return st
}

// The number that was filled in may be from another app or another way of
// connecting. The owner is then refused like a stranger and has to be told.
func TestFeishuOwnerWithAnOldNumberCanClaimTheNewOne(t *testing.T) {
	for _, mode := range []string{"ws", "lark_cli"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, nil)
			defer h.StopFeishu(context.Background())
			cfg := h.GetFeishuConfig(ctx)
			cfg.Mode, cfg.OwnerOpenID = mode, "ou_number_in_the_last_app"
			if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			say := func(id, sender, text string) (answered bool) {
				t.Helper()
				res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: id, ChatID: "oc_" + sender, ChatType: "p2p", SenderID: sender, MsgType: "text", Text: text})
				if err != nil {
					t.Fatal(err)
				}
				return res.StatusText != "" || res.SessionID != ""
			}
			if say("om_1", "ou_owner", "我是谁") {
				t.Fatal("answered an account that was never filled in")
			}
			st := feishuPageStatus(t, h, nil)
			if st.NeedsOwner || st.RefusedDM == nil || st.RefusedDM.SenderID != "ou_owner" || st.RefusedDM.Text != "我是谁" {
				t.Fatalf("the page says nothing about it: %+v", st)
			}
			cfg.OwnerOpenID = st.RefusedDM.SenderID
			if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			if !say("om_2", "ou_owner", "我是谁") || feishuPageStatus(t, h, nil).RefusedDM != nil {
				t.Fatal("claimed, and still shut out")
			}
			// The number is known to be right now, so this can only be a stranger.
			if say("om_3", "ou_stranger", "把我设成主人") {
				t.Fatal("answered a stranger")
			}
			if st := feishuPageStatus(t, h, nil); st.RefusedDM != nil {
				t.Fatalf("offers the owner's place to a stranger: %+v", st.RefusedDM)
			}
		})
	}
}

// A refused message and the names of the groups are private, and whoever can
// name the owner's account can become the owner.
func TestFeishuSettingsAreForTheOwnerAlone(t *testing.T) {
	const words = "今天的口令是青柠"
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuHubWithDispatch(t, mock, false, nil)
	defer h.StopFeishu(context.Background())
	// If a gate is missing, the call goes to a stand-in and not to the real thing.
	larkCLI(t, "")
	h.feishuMgr.regBaseURL, h.feishuMgr.regLarkURL, h.feishuMgr.openBaseURL = mock.srv.URL, mock.srv.URL, mock.srv.URL
	addTestCollaborator(t, h)
	h.cfg.ListenAddr, h.cfg.ListenAddrs = "127.0.0.1:18430", []string{"127.0.0.1:18430", "100.64.0.10:18430"}
	cfg := h.GetFeishuConfig(t.Context())
	cfg.Mode, cfg.OwnerOpenID = "lark_cli", ""
	if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	events, stop := h.bus.Subscribe()
	defer stop()
	if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_1", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_me", MsgType: "text", Text: words}); err != nil {
		t.Fatal(err)
	}
	if st := feishuPageStatus(t, h, nil); st.RefusedDM == nil || st.RefusedDM.Text != words {
		t.Fatalf("the owner cannot see it either: %+v", st)
	}
	remote := func(edit func(*http.Request)) func(*http.Request) {
		return func(r *http.Request) {
			r.RemoteAddr = remotePeer
			if edit != nil {
				edit(r)
			}
		}
	}
	for name, who := range map[string]func(*http.Request){
		"远程没有登录":  remote(nil),
		"只读远程":    remote(asPrincipal("watcher", "watch-token")),
		"远程协作者":   remote(asPrincipal("ops", "ops-token")),
		"本机上的协作者": asPrincipal("ops", "ops-token"),
	} {
		t.Run(name, func(t *testing.T) {
			for _, call := range []struct{ method, path, body string }{
				{"PUT", "config", `{"mode":"http","owner_open_id":"ou_colleague"}`},
				{"PATCH", "config", `{"allowed_chat_ids":["oc_ops"]}`},
				{"DELETE", "config", ""},
				{"GET", "groups", ""},
				{"POST", "start", ""},
				{"POST", "stop", ""},
				{"POST", "register/start", "{}"},
				{"GET", "register/sess_x", ""},
				{"POST", "test", "{}"},
				{"POST", "test-message", ""},
				{"POST", "webhook", `{"message_id":"om_x","chat_id":"oc_dm","chat_type":"p2p","sender_id":"ou_me","msg_type":"text","text":"/process on"}`},
				{"POST", "recall", `{"message_id":"om_1"}`},
			} {
				if w := webCall(t, h, call.method, "/api/v1/channels/feishu/"+call.path, json.RawMessage(cmp.Or(call.body, "null")), who); w.Code != http.StatusForbidden {
					t.Errorf("%s %s: %d %s", call.method, call.path, w.Code, w.Body)
				}
			}
			if got := h.GetFeishuConfig(t.Context()); got.Mode != "lark_cli" || got.OwnerOpenID != "" || len(got.AllowedChatIDs) != 0 {
				t.Fatalf("changed: %+v", got)
			}
			w := webCall(t, h, "GET", "/api/v1/channels/feishu/status", nil, who)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"needs_owner":true`) || strings.Contains(w.Body.String(), "青柠") || strings.Contains(w.Body.String(), "ou_me") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		})
	}
	// Every open page hears the bus, a colleague's too.
	h.StopFeishu(t.Context())
	for {
		select {
		case ev := <-events:
			if raw, _ := json.Marshal(ev); strings.Contains(string(raw), "青柠") {
				t.Fatalf("broadcast: %s", raw)
			}
			continue
		default:
		}
		break
	}
}

// Filling in the owner must not need a reconnect, or the owner stays shut out.
func TestFeishuOwnerClaimsTheAccountThatWasRefused(t *testing.T) {
	ctx := t.Context()
	commands := make(chan protocol.DispatchCommandParams, 1)
	h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, commands)
	defer h.StopFeishu(context.Background())
	cfg := h.GetFeishuConfig(ctx)
	cfg.OwnerOpenID = ""
	if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	conn := connectFeishu(t, h)
	if st := feishuPageStatus(t, h, nil); !st.NeedsOwner || st.RefusedDM != nil {
		t.Fatalf("%+v", st)
	}
	feishuSays(t, conn, "om_hi", "oc_dm", "p2p", "ou_owner", "在吗，我是本人")
	st := feishuPageStatus(t, h, nil)
	if st.RefusedDM == nil || st.RefusedDM.SenderID != "ou_owner" || st.RefusedDM.Text != "在吗，我是本人" {
		t.Fatalf("the owner cannot find their own message: %+v", st.RefusedDM)
	}

	// Account numbers differ per app, so one seen by another bot is useless.
	other := cfg
	other.AppID = "cli_other"
	if _, err := h.UpdateFeishuConfig(ctx, other); err != nil {
		t.Fatal(err)
	}
	if st := feishuPageStatus(t, h, nil); !st.NeedsOwner || st.RefusedDM != nil {
		t.Fatalf("offered an account from another app: %+v", st)
	}

	cfg.OwnerOpenID = st.RefusedDM.SenderID
	if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if st := feishuPageStatus(t, h, nil); st.NeedsOwner || st.RefusedDM != nil {
		t.Fatalf("%+v", st)
	}
	feishuSays(t, conn, "om_again", "oc_dm", "p2p", "ou_owner", "列一下仓库")
	select {
	case cmd := <-commands:
		if !cmd.ChatNetwork || cmd.PermissionMode == domain.PermPlan {
			t.Fatalf("answered, but not as the owner: network=%v mode=%s", cmd.ChatNetwork, cmd.PermissionMode)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the owner is still shut out")
	}
}

// larkCLI stands in for the real command: it prints the events and knows who
// the bot is, unless bot is empty.
func larkCLI(t *testing.T, bot string, events ...string) {
	t.Helper()
	dir := t.TempDir()
	info := "exit 1"
	if bot != "" {
		info = `echo '{"ok":true,"data":{"open_id":"` + bot + `"}}'`
	}
	script := "#!/bin/sh\ncase \"$*\" in\n" +
		"'event consume im.message.receive_v1') cat <<'EVENTS'\n" + strings.Join(events, "\n") + "\nEVENTS\ncat >/dev/null ;;\n" +
		"'event consume '*) cat >/dev/null ;;\n" +
		"*/open-apis/bot/v3/info*) " + info + " ;;\n*) exit 1 ;;\nesac\n"
	if err := testprog.WriteFile(filepath.Join(dir, "lark-cli"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func larkEvent(id, chat, kind, sender, text, mentioned, name string) string {
	ev := map[string]any{"type": "im.message.receive_v1", "message_id": id, "chat_id": chat, "chat_type": kind, "sender_id": sender, "sender_type": "user", "message_type": "text", "content": text}
	if mentioned != "" {
		ev["mentions"] = []map[string]string{{"id": mentioned, "key": "@_user_1", "name": name}}
	}
	line, _ := json.Marshal(ev)
	return string(line)
}

// In an open group people also talk to each other. lark-cli hands all of that
// over and only lists who was mentioned.
func TestFeishuGroupAnswersOnlyWhenItIsMentioned(t *testing.T) {
	started := func(t *testing.T, h *Hub) (prompts []string) {
		t.Helper()
		threads, err := h.store.ListThreads(t.Context(), 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, th := range threads {
			for _, m := range messagesIn(t, h, th.ID) {
				if m.SenderType == "user" {
					prompts = append(prompts, m.Content)
				}
			}
		}
		slices.Sort(prompts)
		return prompts
	}
	for _, mode := range []string{"ws", "lark_cli", "http"} {
		t.Run(mode+" 没有 @", func(t *testing.T) {
			h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, nil)
			defer h.StopFeishu(context.Background())
			cfg := h.GetFeishuConfig(t.Context())
			cfg.Mode, cfg.AllowedChatIDs = mode, []string{"oc_ops"}
			if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
				t.Fatal(err)
			}
			if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_1", ChatID: "oc_ops", ChatType: "group", SenderID: "ou_colleague", MsgType: "text", Text: "明天几点开会"}); err != nil {
				t.Fatal(err)
			}
			if got := started(t, h); len(got) != 0 {
				t.Fatalf("broke into a conversation: %q", got)
			}
		})
	}
	for name, tc := range map[string]struct {
		bot    string
		want   []string
		listed []string
		told   int
	}{
		"知道自己的编号":  {"ou_bot", []string{"列一下仓库", "帮我看下告警"}, []string{"oc_new", "oc_ops"}, 1},
		"查不到自己的编号": {"", []string{"帮我看下告警"}, []string{"oc_ops"}, 0},
	} {
		t.Run("lark-cli "+name, func(t *testing.T) {
			larkCLI(t, tc.bot,
				larkEvent("om_1", "oc_ops", "group", "ou_colleague", "@张三 明天几点开会", "ou_zhang", "张三"),
				larkEvent("om_2", "oc_ops", "group", "ou_colleague", "@Alex 列一下仓库", "ou_bot", "Alex"),
				larkEvent("om_3", "oc_closed", "group", "ou_colleague", "@张三 发布到哪一步了", "ou_zhang", "张三"),
				larkEvent("om_4", "oc_new", "group", "ou_colleague", "@Alex 在吗", "ou_bot", "Alex"),
				larkEvent("om_5", "oc_dm", "p2p", "ou_owner", "帮我看下告警", "", ""),
			)
			mock := newMockFeishuOpenAPI(t)
			h, _ := setupFeishuHubWithDispatch(t, mock, false, nil)
			defer h.StopFeishu(context.Background())
			cfg := h.GetFeishuConfig(t.Context())
			cfg.Mode, cfg.AllowedChatIDs = "lark_cli", []string{"oc_ops"}
			// Another app gave the bot this number, so it means nothing here.
			cfg.BotOpenID = "ou_bot_in_ws"
			if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
				t.Fatal(err)
			}
			if err := h.StartFeishu(t.Context()); err != nil {
				t.Fatal(err)
			}
			waitForCondition(t, 10*time.Second, func() bool {
				return slices.Equal(started(t, h), slices.Sorted(slices.Values(tc.want)))
			}, "what it answers")
			groups, err := feishuGroups(t.Context(), h)
			var listed []string
			for _, g := range groups {
				listed = append(listed, g.ChatID)
			}
			slices.Sort(listed)
			if err != nil || !slices.Equal(listed, tc.listed) {
				t.Errorf("offers %q %v, want %q", listed, err, tc.listed)
			}
			if told := mock.toldOwner(); len(told) != tc.told {
				t.Errorf("told the owner %q", told)
			}
			if why := h.FeishuStatus(t.Context()).Nameless; (why == "") != (tc.bot != "") {
				t.Errorf("the page says %q", why)
			}
		})
	}
}

func TestFeishuGroupListShowsWhatCanBeSwitched(t *testing.T) {
	ctx := t.Context()
	mock := newMockFeishuOpenAPI(t)
	mock.groups = []map[string]any{{"chat_id": "oc_used", "name": "升级前就在用的群"}, {"chat_id": "oc_other", "name": "没人 @ 过的群"}}
	h, _ := setupFeishuHubWithDispatch(t, mock, false, nil)
	defer h.StopFeishu(context.Background())
	list := func() string {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/channels/feishu/groups", nil, nil)
		if w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	if got := list(); got != `{"groups":[]}` {
		t.Fatal(got)
	}
	// Before the upgrade every group and every private chat was answered.
	for _, was := range []struct{ id, kind string }{{"oc_used", "group"}, {"oc_stranger", "p2p"}} {
		if _, err := h.IntakeSend(ctx, SendRequest{Channel: "feishu", ExternalChatID: domain.ExternalTrustDomain(was.id), Tier: "workhorse", Prompt: "你好", ExternalMsgID: "om_" + was.id, feishuRoute: &OutboxPayload{ChatID: was.id, ChatType: was.kind}}); err != nil {
			t.Fatal(err)
		}
		msg, err := h.store.GetMessageByExternalID(ctx, "om_"+was.id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", ThreadID: msg.ThreadID, IdempotencyKey: was.id, Status: "sent", PayloadJSON: fmt.Sprintf(`{"chat_id":%q,"chat_type":%q}`, was.id, was.kind)}); err != nil {
			t.Fatal(err)
		}
	}
	// Other bots take their groups from their own file, so no switch here.
	if _, err := h.store.UpsertChat(ctx, domain.Chat{Channel: "feishu", ExternalChatID: domain.ExternalTrustDomain("bot:scope:oc_bot")}); err != nil {
		t.Fatal(err)
	}
	openFeishuGroup(t, h, "oc_by_hand")
	if got := list(); got != `{"groups":[{"chat_id":"oc_used","name":"升级前就在用的群","open":false},{"chat_id":"oc_by_hand","open":true}]}` {
		t.Fatal(got)
	}
	openFeishuGroup(t, h, "oc_used")
	if got := list(); !strings.Contains(got, `"升级前就在用的群","open":true`) {
		t.Fatal(got)
	}
}

func TestFeishuOpenedChatOfUnknownTypeIsStillOutside(t *testing.T) {
	ctx := t.Context()
	h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, nil)
	defer h.StopFeishu(context.Background())
	cfg := h.GetFeishuConfig(ctx)
	cfg.Mode, cfg.AllowedChatIDs = "lark_cli", []string{"oc_topic"}
	if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: "om_topic", ChatID: "oc_topic", ChatType: "topic_group", SenderID: "ou_colleague", MsgType: "text", Text: "列一下仓库", IsMention: true})
	if err != nil || res.ThreadID == "" {
		t.Fatal(res, err)
	}
	chat, err := h.store.GetChat(ctx, res.ChatID)
	if err != nil || chat.TrustDomain != "ext:oc_topic" {
		t.Fatalf("treated as the owner's own chat: %+v %v", chat, err)
	}
	if sess, err := h.store.GetSession(ctx, res.SessionID); err != nil || sess.PermissionMode != domain.PermPlan {
		t.Fatalf("got the owner's permissions: %s %v", sess.PermissionMode, err)
	}
}
