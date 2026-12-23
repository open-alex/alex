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
		if th, err = h.store.CreateThread(t.Context(), th); err != nil {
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
