package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
)

func progressText(t *testing.T, h *Hub) string {
	t.Helper()
	text, _ := h.progressSummary(t.Context(), true)
	return text
}

// A progress answer lists what Alex is busy with. Whoever replies to it means
// one of those things and not the answer itself, which nobody can go on with.
func TestFeishuReplyToAProgressCardIsAboutWhatItLists(t *testing.T) {
	desk := func(t *testing.T) (*Hub, *stopDevice, *mockFeishuOpenAPI, *decider) {
		h, mac, mock, _ := ownerPhone(t)
		d := sorted(t, h)
		d.knows(map[string][2]string{"现在在做什么": {decide.Overall}, "整理值班手册": {decide.New}, "核对发布清单": {decide.New}, "查一下机票": {decide.New}})
		return h, mac, mock, d
	}
	// Feishu names the card, and the card names the question it answers.
	reply := func(t *testing.T, h *Hub, mock *mockFeishuOpenAPI, text string) SendResult {
		t.Helper()
		tellFeishu(t, h, "om_ask", "现在在做什么")
		mock.mu.Lock()
		mock.byID = map[string]map[string]any{"om_card": {"message_id": "om_card", "parent_id": "om_ask", "chat_id": "oc_dm", "msg_type": "interactive", "body": map[string]any{"content": `{"text":"正在做"}`}}}
		mock.mu.Unlock()
		res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_reply", ParentID: "om_card", RootID: "om_ask", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text,
			ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	t.Run("只有一件", func(t *testing.T) {
		h, mac, mock, _ := desk(t)
		tellFeishu(t, h, "om_old", "查一下机票")
		mac.rest(1)
		work := tellFeishu(t, h, "om_a", "整理值班手册")
		mac.dispatched(2)
		if res := reply(t, h, mock, "这个写完没"); res.ThreadID != work.ThreadID || res.Asking != nil {
			t.Fatalf("%+v\n%s", res, mock.under("om_reply"))
		}
	})
	t.Run("不止一件", func(t *testing.T) {
		h, mac, mock, _ := desk(t)
		tellFeishu(t, h, "om_old", "查一下机票")
		mac.rest(1)
		tellFeishu(t, h, "om_a", "整理值班手册")
		manual := mac.dispatched(2)
		tellFeishu(t, h, "om_b", "核对发布清单")
		mac.dispatched(3)
		res := reply(t, h, mock, "这个写完没")
		said := mock.under("om_reply")
		if res.Asking == nil || strings.Contains(said, "接不上") || strings.Contains(said, "机票") || !strings.Contains(said, "整理值班手册") || !strings.Contains(said, "核对发布清单") {
			t.Fatalf("%s", said)
		}
		tapRoute(t, h, "ou_owner", res.Asking.ID, labelled(t, res.Asking, "接着说「整理值班手册」"))
		mac.answers(manual, "手册写好了")
		if next := mac.dispatched(4); next.ThreadID != manual.ThreadID || !strings.HasPrefix(next.UserPrompt, "这个写完没") {
			t.Fatalf("%+v", next)
		}
	})
}
