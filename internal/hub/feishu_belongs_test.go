package hub

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"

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
