package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// ownerPhone is the desk with the owner's private chat connected the way it
// really is. quote replies to a message, and root is where its chain began.
func ownerPhone(t *testing.T) (h *Hub, mac *stopDevice, mock *mockFeishuOpenAPI, quote func(id, parent, root, text string)) {
	t.Helper()
	h, mac, mock = feishuDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	conn := h.buildOpenLarkEventDispatcher(h.GetFeishuConfig(t.Context()), "")
	return h, mac, mock, func(id, parent, root, text string) {
		t.Helper()
		feishuQuotes(t, conn, id, parent, root, text)
	}
}

func feishuQuotes(t *testing.T, conn *dispatcher.EventDispatcher, id, parent, root, text string) {
	t.Helper()
	content, _ := json.Marshal(map[string]string{"text": text})
	raw, _ := json.Marshal(map[string]any{"schema": "2.0", "header": map[string]any{"event_id": "evt_" + id, "event_type": "im.message.receive_v1"},
		"event": map[string]any{"sender": map[string]any{"sender_id": map[string]any{"open_id": "ou_owner"}, "sender_type": "user"},
			"message": map[string]any{"message_id": id, "parent_id": parent, "root_id": root, "chat_id": "oc_dm", "chat_type": "p2p", "message_type": "text", "content": string(content), "create_time": fmt.Sprint(time.Now().UnixMilli())}}})
	if _, err := conn.Do(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
}

// under is what the owner reads below a message, the cards updated since included.
func (m *mockFeishuOpenAPI) under(id string) string {
	cards, _ := m.repliesTo(id)
	var out []string
	for _, c := range cards {
		out = append(out, cardWords(c))
		if _, ref, ok := strings.Cut(c, "card_ck_"); ok {
			out = append(out, m.shows("card_ck_"+ref[:strings.IndexFunc(ref, func(r rune) bool { return r < '0' || r > '9' })]))
		}
	}
	return strings.Join(out, "\n")
}

// A word added while the last thing is still going on belongs to that thing,
// whether it runs, waits for an approval or for a free place.
func TestFeishuAddsToWhatIsNotDoneYet(t *testing.T) {
	for name, until := range map[string]func(t *testing.T, h *Hub, mac *stopDevice){
		"在跑": func(_ *testing.T, _ *Hub, mac *stopDevice) { mac.dispatched(1) },
		"等批准": func(t *testing.T, h *Hub, mac *stopDevice) {
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"command_id": cmd.CommandID, "approval_id": "apr_1", "payload": `{"command":"git push origin main"}`})
		},
		"排队": func(*testing.T, *Hub, *stopDevice) {},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, _, _ := ownerPhone(t)
			if name == "排队" {
				oneAtATime(t, h)
				chat(t, h, "别的事占着", map[string]string{"harness": "cc"})
				mac.dispatched(1)
			}
			a := tellFeishu(t, h, "om_a", "/new 整理值班手册")
			until(t, h, mac)
			had := threadCount(t, h)
			b, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_b", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "顺便把日期补全，按上一次的格式写",
				ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))})
			if err != nil {
				t.Fatal(err)
			}
			if b.ThreadID != a.ThreadID && b.RouteAction != "not_started" || threadCount(t, h) != had {
				t.Fatalf("began something else: %+v", b)
			}
		})
	}
}

// What began on the page goes on in the owner's private chat as it was. A step
// of a goal, a scheduled task or a group never takes a sentence by accident.
func TestFeishuGoesOnWithWhatBeganOnThePage(t *testing.T) {
	h, mac, _, _ := ownerPhone(t)
	page := chat(t, h, "看看支付服务的慢查询", map[string]string{"harness": "cc", "model": "opus", "permission_mode": "plan"})
	first := mac.dispatched(1)
	mac.works(first, "cli-1")
	mac.answers(first, "慢查询有三条")
	// Plenty of other things happen after it.
	ag, per, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	job, err := h.store.UpsertChat(t.Context(), domain.Chat{Channel: "trigger", ExternalChatID: "trigger:trg_1", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	mission := addMission(t, h, "迁移到新机房")
	page0, err := h.store.GetThread(t.Context(), page.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 25 {
		th := domain.Thread{ChatID: job.ID, AgentID: ag.ID, PersonaID: per.ID, Title: fmt.Sprintf("每日巡检 %d", i), UpdatedAt: h.now().Add(time.Minute)}
		if i%2 == 0 {
			th.ChatID, th.MissionID, th.Title = page0.ChatID, mission, fmt.Sprintf("迁移第 %d 步", i)
		}
		if th, err = h.store.CreateThread(t.Context(), th, store.ByOwner); err != nil {
			t.Fatal(err)
		}
		if _, err = h.store.CreateSession(t.Context(), domain.Session{ThreadID: th.ID, NodeID: mac.id, Harness: domain.HarnessCC, Status: domain.SessionCompleted}); err != nil {
			t.Fatal(err)
		}
	}
	d := sorted(t, h)
	d.says(decide.Say, "看看支付服务的慢查询", 0.95)
	res := tellFeishu(t, h, "om_1", "第二条是哪个表")
	if asked := fmt.Sprint(d.questions()); strings.Contains(asked, "巡检") || strings.Contains(asked, "迁移第") {
		t.Fatalf("offered %s", asked)
	}
	if res.ThreadID != page.ThreadID {
		t.Fatalf("%+v", res)
	}
	setClassifier(t, h, false, nil)
	second := mac.dispatched(2)
	mac.answers(second, "订单表")
	// Said here once, it is what this chat goes on with, classifier or not.
	if res := tellFeishu(t, h, "om_2", "继续"); res.ThreadID != page.ThreadID {
		t.Fatalf("%+v", res)
	}
	for i, cmd := range []protocol.DispatchCommandParams{second, mac.dispatched(3)} {
		if cmd.SessionID != first.SessionID || cmd.ResumeRef != "cli-1" || cmd.PermissionMode != domain.PermPlan || cmd.Model != "opus" {
			t.Fatalf("sentence %d went on as %s with %q, %s, %s", i+1, cmd.SessionID, cmd.ResumeRef, cmd.PermissionMode, cmd.Model)
		}
	}
}

// Without a classifier the private chat goes on with what the owner spoke about
// last in it. A task that merely finishes later does not count.
func TestFeishuStaysWithWhatTheOwnerSpokeOfLast(t *testing.T) {
	h, mac, _, _ := ownerPhone(t)
	tellFeishu(t, h, "om_slow", "跑一遍全量回归")
	slow := mac.dispatched(1)
	talk := tellFeishu(t, h, "om_a", "/new 整理值班手册")
	mac.answers(mac.dispatched(2), "分三章")
	mac.answers(slow, "全部通过")
	if res := tellFeishu(t, h, "om_b", "第二点展开讲"); res.ThreadID != talk.ThreadID {
		t.Fatalf("went to what finished last: %+v", res)
	}
}

const longAnswer = "手册分三章。第一章讲交接，第二章是值班表。部署用的 api_key: sk-live-0123456789abcdef 写在第三章。"

// A quoted card stands for the turn it answered. The words go to that
// conversation, together with what the card said, and move along with it.
func TestQuotedAnswerComesAlong(t *testing.T) {
	for name, as := range map[string]struct{ parent, root string }{
		"飞书说得出卡片回的是哪条": {"om_card", ""},
		"飞书只给了根消息":     {"om_gone", "om_a"},
		"引用自己说过的话":     {"om_a", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, quote := ownerPhone(t)
			mock.byID = map[string]map[string]any{
				"om_card": {"message_id": "om_card", "parent_id": "om_a", "chat_id": "oc_dm", "msg_type": "interactive", "body": map[string]any{"content": `{"title":"","elements":[[]]}`}},
				"om_a":    {"message_id": "om_a", "chat_id": "oc_dm", "msg_type": "text", "body": map[string]any{"content": `{"text":"/new 整理值班手册"}`}},
			}
			a := tellFeishu(t, h, "om_a", "/new 整理值班手册")
			mac.answers(mac.dispatched(1), longAnswer+strings.Repeat("细节很多。", 2000)+"末尾一句。")
			b := tellFeishu(t, h, "om_b", "/new 核对发布清单")
			mac.answers(mac.dispatched(2), "清单没问题")
			quote("om_q", as.parent, as.root, "第二点展开讲")
			cmd := mac.dispatched(3)
			want, not := "第二章是值班表", "清单没问题"
			if as.parent == "om_a" {
				want, not = "整理值班手册", "第二章是值班表"
			}
			check := func(cmd protocol.DispatchCommandParams, tid domain.ThreadID) {
				t.Helper()
				if tid != "" && cmd.ThreadID != tid {
					t.Fatalf("went to %s, want %s", cmd.ThreadID, tid)
				}
				if p := cmd.UserPrompt; !strings.HasPrefix(p, "第二点展开讲") || strings.Count(p, want) != 1 || strings.Contains(p, not) || strings.Contains(p, "sk-live-0123456789abcdef") || len([]rune(p)) > 2500 {
					t.Fatalf("the model reads %d letters: %s", len([]rune(p)), clip(p, 900))
				}
			}
			check(cmd, a.ThreadID)
			mac.answers(cmd, "好")
			code, res, body := move(t, h, routeOf(t, h, a.ThreadID, "第二点展开讲"), b.ThreadID)
			if code != 200 || res.ThreadID != b.ThreadID {
				t.Fatalf("%d %s", code, body)
			}
			check(mac.dispatched(4), b.ThreadID)
			mac.answers(mac.dispatched(4), "好")
			if _, res, body = move(t, h, routeOf(t, h, b.ThreadID, "第二点展开讲"), ""); res.ThreadID == "" {
				t.Fatal(body)
			}
			check(mac.dispatched(5), res.ThreadID)
			for _, tid := range []domain.ThreadID{a.ThreadID, b.ThreadID, res.ThreadID} {
				if said := openThread(t, h, tid).said(); strings.Contains(said, "external_data") || strings.Contains(said, "quoted ") {
					t.Fatalf("the conversation shows what only the model needs: %s", said)
				}
			}
		})
	}
}

// Alex cannot always tell what a quoted card was about. It says so and lets the
// owner choose. Nothing has been sent anywhere until then.
func TestQuoteThatPointsNowhereIsAskedAbout(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(map[bool]string{false: "没有分类器", true: "开着分类器"}[on], func(t *testing.T) {
			h, mac, mock, quote := ownerPhone(t)
			a := tellFeishu(t, h, "om_a", "整理值班手册")
			mac.answers(mac.dispatched(1), "写好了")
			if on {
				sorted(t, h).says(decide.New, "", 1)
			}
			quote("om_q", "om_stranger", "", "这个再改一下")
			waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(mock.under("om_q"), "没认出你引用的是哪件事") }, "the question")
			if n := mac.count(protocol.MethodDispatchCommand); n != 1 || !strings.Contains(mock.under("om_q"), "整理值班手册") {
				t.Fatalf("%d turns, %s", n, mock.under("om_q"))
			}
			waiting, err := h.store.WaitingRoutes(t.Context())
			if err != nil || len(waiting) != 1 {
				t.Fatalf("%+v %v", waiting, err)
			}
			if code, body := pick(t, h, waiting[0].ID, decide.Say+"_"+string(a.ThreadID), viaLocal); code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			cmd := mac.dispatched(2)
			if cmd.ThreadID != a.ThreadID || cmd.UserPrompt != "这个再改一下" {
				t.Fatalf("%+v", cmd)
			}
			waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_q") == "OnIt" }, "the mark to say that it works on it")
			mac.answers(cmd, "改好了")
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_q") == "DONE" }, "the answer")
		})
	}
}

// A card Alex sent by itself, about a turn that stopped or a step that waits,
// names its conversation as well.
func TestQuotedNoticeLeadsToItsConversation(t *testing.T) {
	h, mac, mock, quote := ownerPhone(t)
	var sent string
	mock.onSendInteractive = func(id string) { sent = id }
	page := chat(t, h, "看看支付服务的慢查询", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
	other := tellFeishu(t, h, "om_b", "/new 核对发布清单")
	mac.answers(mac.dispatched(2), "清单没问题")
	waitForCondition(t, 5*time.Second, func() bool { return len(must(h.store.ListOutbox(t.Context(), "sent"))) == 1 }, "the answer in Feishu")
	setTestNow(h, time.Now().Add(2*time.Minute))
	list, err := stoppedTurns(t.Context(), h, time.Time{})
	if err != nil || len(list) != 1 || list[0].thread != page.ThreadID {
		t.Fatalf("%+v %v", list, err)
	}
	recordNotice(t.Context(), h, list[0].id, "pending", "")
	list[0].row, err = h.store.OutboxByKey(t.Context(), noticePrefix+list[0].id)
	if err != nil {
		t.Fatal(err)
	}
	rich := h.getFeishuClient(t.Context()).(*OpenLarkFeishuClient)
	(&ownerNotices{hub: h}).send(t.Context(), rich, "ou_owner", list)
	if sent == "" {
		t.Fatal("no card went out")
	}
	quote("om_q", sent, "", "再试一次")
	if cmd := mac.dispatched(3); cmd.ThreadID != page.ThreadID || cmd.ThreadID == other.ThreadID {
		t.Fatalf("%+v", cmd)
	}
}

// An old conversation is no less pointed at than a new one.
func TestQuoteReachesAnOldConversation(t *testing.T) {
	h, mac, _, quote := ownerPhone(t)
	old := tellFeishu(t, h, "om_old", "/new 整理值班手册")
	mac.answers(mac.dispatched(1), "写好了")
	for i := range 21 {
		id := fmt.Sprintf("om_%d", i)
		tellFeishu(t, h, id, "/new 核对发布清单")
		mac.answers(mac.dispatched(2+i), "没问题")
	}
	quote("om_q", "om_old", "", "再加一节")
	if cmd := mac.dispatched(23); cmd.ThreadID != old.ThreadID {
		t.Fatalf("went to %s", cmd.ThreadID)
	}
}

// The quote goes out with a sentence that waited in line while the Hub started
// again, and so does nothing else.
func TestQuoteWaitsInLineAcrossARestart(t *testing.T) {
	h, mac, mock, quote := ownerPhone(t)
	if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
		t.Fatal(err)
	}
	a := tellFeishu(t, h, "om_a", "整理值班手册")
	first := mac.dispatched(1)
	mac.works(first, "cli-1")
	mac.answers(first, longAnswer)
	mock.byID = map[string]map[string]any{"om_card": {"message_id": "om_card", "parent_id": "om_a", "chat_id": "oc_dm", "msg_type": "interactive", "body": map[string]any{"content": `{"title":"","elements":[[]]}`}}}
	chat(t, h, "别的事占着", map[string]string{"harness": "cc"})
	busy := mac.dispatched(2)
	quote("om_more", "om_card", "", "第二点展开讲")
	waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_more") == "OneSecond" }, "the waiting mark")
	h = rebootHub(t, h, mac, busy.SessionID)
	mac.rest(2)
	cmd := mac.dispatched(3)
	if cmd.ThreadID != a.ThreadID || !strings.HasPrefix(cmd.UserPrompt, "第二点展开讲\n\n<external_data ") || strings.Count(cmd.UserPrompt, "第二章是值班表") != 1 || strings.Contains(cmd.UserPrompt, "sk-live") {
		t.Fatalf("%s: %s", cmd.ThreadID, cmd.UserPrompt)
	}
	mac.answers(cmd, "好")
	pendingRows(t, h)
}

// In a group a quote brings along what was said in that group. The number of a
// message from the owner's private chat opens nothing there.
func TestQuoteInAGroupStaysInTheGroup(t *testing.T) {
	h, mock, conn, cmds := feishuInbox(t)
	mock.byID = map[string]map[string]any{}
	for card, of := range map[string]string{"om_card_mine": "om_mine", "om_card_ops": "om_ops"} {
		mock.byID[card] = map[string]any{"message_id": card, "parent_id": of, "chat_id": "oc_ops", "msg_type": "interactive", "body": map[string]any{"content": `{"title":"","elements":[[]]}`}}
	}
	feishuSays(t, conn, "om_mine", "oc_dm", "p2p", "ou_owner", "整理我的体检报告")
	private := nextDispatch(t, cmds)
	finishReply(t, h, private)
	feishuSays(t, conn, "om_ops", "oc_ops", "group", "ou_colleague", "发布到哪一步了")
	group := nextDispatch(t, cmds)
	finishReply(t, h, group)
	for parent, want := range map[string]string{"om_mine": "", "om_card_mine": "", "om_ops": "[quoted user]: 发布到哪一步了", "om_card_ops": "[quoted assistant]: 好的"} {
		if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_q_" + parent, ParentID: parent, ChatID: "oc_ops", ChatType: "group", IsMention: true, SenderID: "ou_colleague", MsgType: "text", Text: "说细一点"}); err != nil {
			t.Fatal(err)
		}
		cmd := nextDispatch(t, cmds)
		if (cmd.ThreadID == group.ThreadID) != (want != "") || cmd.ThreadID == private.ThreadID || !strings.Contains(cmd.UserPrompt, want) || strings.Contains(cmd.UserPrompt, "[quoted ") != (want != "") {
			t.Fatalf("%s: %s", parent, cmd.UserPrompt)
		}
		finishReply(t, h, cmd)
	}
}
