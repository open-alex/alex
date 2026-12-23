package hub

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func feishuInbox(t *testing.T) (*Hub, *mockFeishuOpenAPI, *dispatcher.EventDispatcher, <-chan protocol.DispatchCommandParams) {
	t.Helper()
	mock := newMockFeishuOpenAPI(t)
	mock.groups = []map[string]any{{"chat_id": "oc_ops", "name": "发布值班"}}
	cmds := make(chan protocol.DispatchCommandParams, 20)
	h, _ := setupFeishuHubWithDispatch(t, mock, false, cmds)
	t.Cleanup(func() { h.StopFeishu(context.Background()) })
	h.cfg.HomeDir = t.TempDir()
	t.Cleanup(func() {
		if idx := h.gateway.sag2(); idx != nil {
			_ = idx.Close()
		}
	})
	h.assets = NewAssetStore(h.store, t.TempDir(), 1024)
	openFeishuGroup(t, h, "oc_ops")
	return h, mock, h.buildOpenLarkEventDispatcher(h.GetFeishuConfig(t.Context()), ""), cmds
}

func turnOffDevices(h *Hub) {
	h.nodes.mu.Lock()
	defer h.nodes.mu.Unlock()
	clear(h.nodes.conns)
}

// repliesTo returns what appeared under one Feishu message, reactions included.
func (m *mockFeishuOpenAPI) repliesTo(id string) (cards, reactions []string) {
	for _, c := range m.snapshotCalls() {
		if c.Method != http.MethodPost || !strings.Contains(c.Path, "/messages/"+id+"/") {
			continue
		}
		if strings.HasSuffix(c.Path, "/reply") {
			cards = append(cards, c.Body)
		} else {
			reactions = append(reactions, c.Body)
		}
	}
	return cards, reactions
}

func (m *mockFeishuOpenAPI) toldOwner() (cards []string) {
	for _, c := range m.snapshotCalls() {
		if c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(c.Body, `"receive_id":"ou_owner"`) {
			cards = append(cards, c.Body)
		}
	}
	return cards
}

func TestFeishuSaysWhyNothingWasDone(t *testing.T) {
	type said struct{ msgType, content string }
	text := func(s string) said { return said{"text", `{"text":"` + s + `"}`} }
	task := text("帮我看下线上告警")
	noSave := func(t *testing.T, h *Hub, _ *mockFeishuOpenAPI) {
		if _, err := h.store.Writer().Exec(`CREATE TRIGGER full BEFORE INSERT ON system_state WHEN NEW.key='feishu_config' BEGIN SELECT RAISE(ABORT,'disk full'); END`); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		spoil func(*testing.T, *Hub, *mockFeishuOpenAPI)
		said
		want []string
	}{
		{"设备全关着", func(_ *testing.T, h *Hub, _ *mockFeishuOpenAPI) { turnOffDevices(h) }, task,
			[]string{"没发出去", "TestNode 不在线", "等它连上后再发一次"}},
		{"设备在线但助手没登录", func(t *testing.T, h *Hub, _ *mockFeishuOpenAPI) {
			if err := h.store.UpsertNode(t.Context(), domain.Node{ID: "nod_test", Name: "TestNode", Status: domain.NodeOnline,
				Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCodex, Status: "unauthenticated"}}}); err != nil {
				t.Fatal(err)
			}
		}, task, []string{"没发出去", "TestNode 上的 Codex 还没有登录", "登录后再发一次"}},
		{"设备刚好断开", func(_ *testing.T, h *Hub, _ *mockFeishuOpenAPI) {
			h.nodes.mu.Lock()
			defer h.nodes.mu.Unlock()
			_ = h.nodes.conns["nod_test"].conn.CloseNow()
		}, task, []string{"没发出去", "设备刚刚断开", "再发一次"}},
		{"飞书不给读附件", func(_ *testing.T, _ *Hub, m *mockFeishuOpenAPI) { m.resourceStatus = 403 }, said{"image", `{"image_key":"img_a"}`},
			[]string{"没发出去", "图片没读到", "飞书没有让我读", "网页上传"}},
		{"附件格式不支持", nil, said{"file", `{"file_key":"file_a","file_name":"清单.csv"}`},
			[]string{"没发出去", "清单.csv", "格式", "网页上传"}},
		{"一次发了太多图", nil, said{"post", `{"content":[[` + strings.Repeat(`{"tag":"img","image_key":"img_a"},`, 6) + `{"tag":"img","image_key":"img_b"}]]}`},
			[]string{"没发出去", "六个", "分几次"}},
		{"设备不在，等它回来再停", func(_ *testing.T, h *Hub, _ *mockFeishuOpenAPI) { turnOffDevices(h) }, text("/stop"),
			[]string{"TestNode 不在线", "等设备回来再停"}},
		{"开关没保存成", noSave, text("/process on"), []string{"没保存成", "再发一次"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, mock, conn, cmds := feishuInbox(t)
			running := domain.ThreadID("")
			if strings.Contains(tc.content, "/stop") {
				feishuSays(t, conn, "om_work", "oc_dm", "p2p", "ou_owner", "统计支付服务的慢查询")
				running = nextDispatch(t, cmds).ThreadID
			}
			if tc.spoil != nil {
				tc.spoil(t, h, mock)
			}
			if err := feishuDelivers(t, conn, "om_ask", "oc_dm", "p2p", "ou_owner", tc.msgType, tc.content); err != nil {
				t.Fatalf("Feishu would deliver it again and again: %v", err)
			}
			cards, reactions := mock.repliesTo("om_ask")
			if len(cards) != 1 {
				t.Fatalf("want one answer under the message, got %d", len(cards))
			}
			for _, want := range tc.want {
				if !strings.Contains(cards[0], want) {
					t.Errorf("no %q in %s", want, cards[0])
				}
			}
			for _, raw := range []string{"NO_CAPABLE", "nod_test", "offline", "tier"} {
				if strings.Contains(cards[0], raw) {
					t.Errorf("shows %q: %s", raw, cards[0])
				}
			}
			mark := "ERROR"
			if running != "" {
				mark = "DONE" // the stop is taken in and happens by itself
			}
			if len(reactions) != 1 || !strings.Contains(reactions[0], mark) {
				t.Errorf("reactions %q", reactions)
			}
			select {
			case cmd := <-cmds:
				t.Fatalf("started anyway: %+v", cmd)
			default:
			}
			if running != "" && h.feishuLive.findTurn(running, "") == nil {
				t.Fatal("called stopped while it still runs")
			}
			if stats, err := h.DrainOutboxOnce(t.Context()); err != nil || stats.Sent+stats.Retried != 0 {
				t.Fatalf("answered again: %+v %v", stats, err)
			}
		})
	}
}

// People in a group learn that nothing happened, and only the owner learns why.
func TestFeishuGroupFailureStaysNeutral(t *testing.T) {
	h, mock, conn, _ := feishuInbox(t)
	turnOffDevices(h)
	mock.resourceStatus = 403
	feishuSays(t, conn, "om_1", "oc_ops", "group", "ou_colleague", "发布到哪一步了")
	if err := feishuDelivers(t, conn, "om_2", "oc_ops", "group", "ou_colleague", "file", `{"file_key":"file_a","file_name":"清单.csv"}`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"om_1", "om_2"} {
		cards, reactions := mock.repliesTo(id)
		if len(cards) != 1 || !strings.Contains(cards[0], "没有处理成功") || !strings.Contains(cards[0], "已转告本人") {
			t.Fatalf("%s: %q", id, cards)
		}
		for _, private := range []string{"设备", "没发出去", "附件", "清单", "alex.example.com"} {
			if strings.Contains(cards[0], private) {
				t.Errorf("%s shows %q to the group: %s", id, private, cards[0])
			}
		}
		if len(reactions) != 1 || !strings.Contains(reactions[0], "ERROR") {
			t.Errorf("%s: reactions %q", id, reactions)
		}
	}
	told := mock.toldOwner()
	if len(told) != 2 || !strings.Contains(told[0], "发布值班") || !strings.Contains(told[0], "发布到哪一步了") || !strings.Contains(told[0], "TestNode 不在线") || !strings.Contains(told[1], "附件") {
		t.Fatalf("the owner was told %q", told)
	}

	// Do not claim to have passed it on when that failed too.
	mock.mu.Lock()
	mock.createFailures = 1
	mock.mu.Unlock()
	feishuSays(t, conn, "om_3", "oc_ops", "group", "ou_colleague", "再看一眼")
	if cards, _ := mock.repliesTo("om_3"); len(cards) != 1 || !strings.Contains(cards[0], "没有处理成功") || strings.Contains(cards[0], "转告") {
		t.Fatalf("%q", cards)
	}
}

// Feishu delivers a message again when no answer comes within three seconds,
// so a second copy arrives while the first is still being worked on.
func TestFeishuSameMessageIsHandledOnce(t *testing.T) {
	h, mock, conn, cmds := feishuInbox(t)
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if err := feishuDelivers(t, conn, "om_same", "oc_dm", "p2p", "ou_owner", "text", `{"text":"把发布说明写好并提交到仓库里"}`); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	cmd := nextDispatch(t, cmds)
	select {
	case again := <-cmds:
		t.Errorf("worked on twice: %s and %s", cmd.ThreadID, again.ThreadID)
	case <-time.After(200 * time.Millisecond):
	}
	if list, err := h.store.ListThreads(t.Context(), 10); err != nil || len(list) != 1 || len(messagesIn(t, h, cmd.ThreadID)) != 1 {
		t.Errorf("stored %d conversations: %v", len(list), err)
	}

	progressAsked(t, h, "现在在做什么")
	for _, text := range []string{"/process on", "/help", "现在在做什么"} {
		id := "om_" + domain.NewID("x")
		feishuSays(t, conn, id, "oc_dm", "p2p", "ou_owner", text)
		feishuSays(t, conn, id, "oc_dm", "p2p", "ou_owner", text)
		if cards, _ := mock.repliesTo(id); len(cards) != 1 {
			t.Errorf("%s: answered %d times", text, len(cards))
		}
	}
}

// Without its row a message can neither be kept from running twice nor be
// answered, so Feishu has to bring it again.
func TestFeishuBringsBackWhatCouldNotBeRegistered(t *testing.T) {
	h, mock, conn, cmds := feishuInbox(t)
	if _, err := h.store.Writer().Exec(`CREATE TRIGGER full BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT,'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	deliver := func() error {
		return feishuDelivers(t, conn, "om_ask", "oc_dm", "p2p", "ou_owner", "text", `{"text":"帮我看下线上告警"}`)
	}
	if err := deliver(); err == nil {
		t.Fatal("told Feishu that the message arrived")
	}
	startedNothing(t, h, mock)
	if _, err := h.store.Writer().Exec(`DROP TRIGGER full`); err != nil {
		t.Fatal(err)
	}
	if err := deliver(); err != nil {
		t.Fatal(err)
	}
	if cmd := nextDispatch(t, cmds); cmd.UserPrompt != "帮我看下线上告警" {
		t.Fatalf("%+v", cmd)
	}
}

// Settings that cannot be read say nothing about who the owner is.
func TestFeishuWaitsForSettingsItCannotRead(t *testing.T) {
	h, mock, conn, cmds := feishuInbox(t)
	rename := func(from, to string) {
		t.Helper()
		if _, err := h.store.Writer().Exec("ALTER TABLE " + from + " RENAME TO " + to); err != nil {
			t.Fatal(err)
		}
	}
	const chat, kind, who, text = "oc_dm", "p2p", "ou_owner", "帮我看下线上告警"
	deliver := func() error {
		return feishuDelivers(t, conn, "om_ask", chat, kind, who, "text", `{"text":"`+text+`"}`)
	}
	rename("system_state", "gone")
	if err := deliver(); err == nil {
		t.Error("told Feishu that the owner's message was handled")
	}
	if res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_ask", ChatID: chat, ChatType: kind, SenderID: who, MsgType: "text", Text: text}); err == nil {
		t.Errorf("took the owner for a stranger: %+v", res)
	}
	click := &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: who}, Action: &callback.CallBackAction{Value: map[string]any{"action": "interrupt", "thread_id": "thr_1"}},
	}}
	if resp, err := h.handleFeishuCardAction(t.Context(), click); err != nil || !strings.Contains(resp.Toast.Content, "再点一次") {
		t.Errorf("a button took the owner for a stranger: %+v %v", resp, err)
	}
	rename("gone", "system_state")
	startedNothing(t, h, mock)
	if err := deliver(); err != nil {
		t.Fatal(err)
	}
	if cmd := nextDispatch(t, cmds); cmd.UserPrompt != text {
		t.Fatalf("%+v", cmd)
	}
}

func TestFeishuAnswerThatDidNotArriveIsSentAgain(t *testing.T) {
	h, mock, conn, _ := feishuInbox(t)
	turnOffDevices(h)
	for text, want := range map[string]string{
		"帮我看下线上告警": "TestNode 不在线",
		"/help":    "可用指令",
		"我是谁":      "TestNode 不在线",
	} {
		id := "om_" + domain.NewID("x")
		mock.mu.Lock()
		mock.replyErrByMsgID[id] = 230002
		mock.mu.Unlock()
		feishuSays(t, conn, id, "oc_dm", "p2p", "ou_owner", text)
		mock.mu.Lock()
		delete(mock.replyErrByMsgID, id)
		mock.mu.Unlock()
		if stats, err := h.DrainOutboxOnce(t.Context()); err != nil || stats.Sent != 1 {
			t.Errorf("%s: dropped: %+v %v", text, stats, err)
			continue
		}
		if cards, _ := mock.repliesTo(id); len(cards) != 2 || !strings.Contains(cards[1], want) {
			t.Errorf("%s: %q", text, cards)
		}
	}
}

// feishuEntry sends messages in one of the ways a bot can be connected and reads
// back what appeared under them.
type feishuEntry struct {
	name, mode, chat, kind string
	restarted              bool
}

var feishuEntries = []feishuEntry{
	{name: "长连接", mode: "ws", chat: "oc_dm", kind: "p2p"},
	{name: "长连接，服务重启过", mode: "ws", chat: "oc_dm", kind: "p2p", restarted: true},
	{name: "长连接的群", mode: "ws", chat: "oc_ops", kind: "group"},
	{name: "长连接的群，服务重启过", mode: "ws", chat: "oc_ops", kind: "group", restarted: true},
	{name: "lark-cli", mode: "lark_cli", chat: "oc_dm", kind: "p2p"},
	{name: "lark-cli，服务重启过", mode: "lark_cli", chat: "oc_dm", kind: "p2p", restarted: true},
	{name: "沙箱的群", mode: "http", chat: "oc_ops", kind: "group"},
}

func (e feishuEntry) open(t *testing.T) (h *Hub, cmds <-chan protocol.DispatchCommandParams, say func(id, text string) SendResult, under func(id string) []string) {
	t.Helper()
	h, mock, _, cmds := feishuInbox(t)
	plain := &fakeFeishuSender{}
	if e.mode != "ws" {
		cfg := h.GetFeishuConfig(t.Context())
		cfg.Mode = e.mode
		if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		h.SetFeishuClient(plain)
	}
	say = func(id, text string) SendResult {
		t.Helper()
		res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: id, ChatID: e.chat, ChatType: e.kind, SenderID: "ou_owner", MsgType: "text", Text: text, IsMention: e.kind == "group",
			ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	under = func(id string) (texts []string) {
		if e.mode == "ws" {
			texts, _ = mock.repliesTo(id)
		}
		for _, call := range plain.getCalls() {
			if call.ReplyTo == id {
				texts = append(texts, call.Text)
			}
		}
		return texts
	}
	return h, cmds, say, under
}

// restart forgets what a new process would not know.
func (e feishuEntry) restart(t *testing.T, h *Hub) {
	t.Helper()
	if !e.restarted {
		return
	}
	h.feishuLive.Stop()
	h.feishuLive = newFeishuLiveManager(h)
	if _, err := h.prepareDeliveries(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// oneAnswer waits for the only answer a message gets.
func oneAnswer(t *testing.T, h *Hub, under func(string) []string, id string) string {
	t.Helper()
	waitForCondition(t, 3*time.Second, func() bool {
		if _, err := h.DrainOutboxOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		return len(under(id)) > 0
	}, "an answer under "+id)
	waitForCondition(t, 3*time.Second, func() bool {
		rows, err := h.store.ListOutbox(t.Context(), "sent")
		return err == nil && slices.ContainsFunc(rows, func(r domain.OutboxEntry) bool { return r.IdempotencyKey == "feishu-reply-"+id })
	}, "the row under "+id+" being settled")
	if _, err := h.DrainOutboxOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := under(id); len(got) != 1 {
		t.Fatalf("answered %d times: %q", len(got), got)
	}
	return under(id)[0]
}

// A device that comes back without the work cannot say how far it got.
func TestFeishuSaysWhenTheResultIsUnknown(t *testing.T) {
	for _, entry := range feishuEntries {
		t.Run(entry.name, func(t *testing.T) {
			h, cmds, say, under := entry.open(t)
			say("om_work", "把发布说明写好并提交到仓库里")
			nextDispatch(t, cmds)
			h.rememberDisconnect(t.Context(), "nod_test")
			entry.restart(t, h)
			h.reconcileDeliveries(t.Context(), "nod_test", nil)
			got := oneAnswer(t, h, under, "om_work")
			if !strings.Contains(got, "执行结果未确认") || !strings.Contains(got, "不会自动重做") || entry.kind == "group" && strings.Contains(got, "设备") {
				t.Fatal(got)
			}
		})
	}
}

// Work that waited its turn may find the device gone when the turn comes. If the
// Hub knows by then, it waits on; here it finds out as it sends.
func TestFeishuSaysWhenQueuedWorkCouldNotStart(t *testing.T) {
	for _, entry := range feishuEntries {
		t.Run(entry.name, func(t *testing.T) {
			h, cmds, say, under := entry.open(t)
			if _, _, err := h.EnsureDefaults(t.Context()); err != nil {
				t.Fatal(err)
			}
			oneAtATime(t, h)
			say("om_first", "整理值班手册")
			first := nextDispatch(t, cmds)
			if res := say("om_queued", "/new 把发布说明写好"); !res.Queued {
				t.Fatalf("wrong fixture: %+v", res)
			}
			if entry.restarted {
				h.feishuLive.Stop()
				h.feishuLive = newFeishuLiveManager(h)
			}
			turnOffDevices(h)
			h.slots.away = nil
			finishReply(t, h, first)
			got := oneAnswer(t, h, under, "om_queued")
			if entry.kind == "group" {
				if !strings.Contains(got, "没有处理成功") || strings.Contains(got, "设备") {
					t.Fatal(got)
				}
			} else if !strings.Contains(got, "没发出去") || !strings.Contains(got, "设备刚刚断开") || !strings.Contains(got, "再发一次") {
				t.Fatal(got)
			}
		})
	}
}

// takenIn is the row a message leaves before any work begins.
func takenIn(t *testing.T, h *Hub, ev FeishuInboundEvent, age time.Duration) *feishuReply {
	t.Helper()
	reply, err := takeFeishuReply(t.Context(), h, h.GetFeishuConfig(t.Context()), ev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.Writer().Exec(`UPDATE outbox SET created_at=? WHERE id=?`, h.startedAt.Add(-age).UTC().Format(time.RFC3339Nano), string(reply.id)); err != nil {
		t.Fatal(err)
	}
	return reply
}

// A crash between taking a message in and starting it would lose the message:
// a second copy counts as handled.
func TestFeishuMessageCutOffByRestartIsReturned(t *testing.T) {
	h, _, _, _ := feishuInbox(t)
	ctx := t.Context()
	plain := &fakeFeishuSender{}
	h.SetFeishuClient(plain)
	for id, age := range map[string]time.Duration{"om_cut": time.Minute, "om_working": time.Minute, "om_old": 72 * time.Hour, "om_review": time.Minute, "om_now": -time.Minute} {
		reply := takenIn(t, h, FeishuInboundEvent{MessageID: id, ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner"}, age)
		switch id {
		case "om_working":
			if err := h.store.LinkOutbox(ctx, reply.id, "cht_1", "thr_1"); err != nil {
				t.Fatal(err)
			}
		case "om_review":
			if _, err := h.store.UpdateOutboxStatus(ctx, reply.id, "needs_review", 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The version before this one answered first and left such a row behind.
	// Other notices wait in the same table.
	for _, key := range []string{"feishu-reply-om_answered_before_the_upgrade", "notice-1"} {
		if _, err := h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: key, CreatedAt: h.startedAt.Add(-time.Minute),
			PayloadJSON: `{"chat_id":"oc_dm","chat_type":"p2p","reply_to":"` + key + `","text":""}`}); err != nil {
			t.Fatal(err)
		}
	}
	h.StartOutboxWorker(ctx)
	waitForCondition(t, 3*time.Second, func() bool { return len(plain.getCalls()) > 0 }, "the answer about the restart")
	h.StopOutboxWorker()
	if _, err := h.DrainOutboxOnce(ctx); err != nil {
		t.Fatal(err)
	}
	sent := plain.getCalls()
	if len(sent) != 1 || sent[0].ReplyTo != "om_cut" || !strings.Contains(sent[0].Text, "重启") || !strings.Contains(sent[0].Text, "再发一次") {
		t.Fatalf("%+v", sent)
	}
	rows, err := h.store.ListOutbox(ctx, "sent")
	if err != nil || !slices.ContainsFunc(rows, func(r domain.OutboxEntry) bool { return r.IdempotencyKey == "feishu-reply-om_cut" }) {
		t.Fatalf("%+v %v", rows, err)
	}
}

// The crash may also come after the work was handed over, before the row knew
// which conversation it went to. Asking to send that again would do it twice.
func TestFeishuWorkHandedOverBeforeACrashStillAnswers(t *testing.T) {
	online := func(h *Hub) { h.StartOutboxWorker(t.Context()) }
	for _, tc := range []struct {
		name string
		then func(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams)
		want string
	}{
		{"做完时飞书已经连上", func(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams) {
			online(h)
			finishReply(t, h, cmd)
		}, "好的"},
		{"飞书连上之前就做完了", func(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams) {
			finishReply(t, h, cmd)
			online(h)
		}, "好的"},
		{"设备回来时没有这件事", func(t *testing.T, h *Hub, _ protocol.DispatchCommandParams) {
			h.reconcileDeliveries(t.Context(), "nod_test", nil)
			online(h)
		}, "执行结果未确认"},
		{"话存下了但没派出去", func(t *testing.T, h *Hub, _ protocol.DispatchCommandParams) {
			if _, err := h.store.Writer().Exec(`DELETE FROM instructions`); err != nil {
				t.Fatal(err)
			}
			online(h)
		}, "再发一次"},
	} {
		for _, entry := range feishuEntries {
			if !entry.restarted {
				continue
			}
			for crash, noted := range map[string]bool{"还没记下由哪一轮来回": false, "记下了，还没有卡片": true} {
				t.Run(tc.name+"/"+entry.name+"/"+crash, func(t *testing.T) {
					h, cmds, _, under := entry.open(t)
					t.Cleanup(h.StopOutboxWorker)
					ev := FeishuInboundEvent{MessageID: "om_work", ChatID: entry.chat, ChatType: entry.kind, SenderID: "ou_owner", MsgType: "text", Text: "把发布说明写好", IsMention: true}
					reply := takenIn(t, h, ev, time.Second)
					reply.client = &fakeFeishuSender{} // which shows no cards
					if _, err := h.startFromFeishu(t.Context(), h.GetFeishuConfig(t.Context()), ev, reply); err != nil {
						t.Fatal(err)
					}
					if !noted {
						if _, err := h.store.Writer().Exec(`UPDATE outbox SET chat_id='', thread_id='', payload_json=json_remove(payload_json,'$.shown.turn') WHERE id=?`, string(reply.id)); err != nil {
							t.Fatal(err)
						}
					}
					cmd := nextDispatch(t, cmds)
					entry.restart(t, h)
					tc.then(t, h, cmd)
					if got := oneAnswer(t, h, under, "om_work"); !strings.Contains(got, tc.want) || tc.want != "再发一次" && strings.Contains(got, "请再发一次") {
						t.Fatal(got)
					}
				})
			}
		}
	}
}
