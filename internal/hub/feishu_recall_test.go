package hub

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/protocol"
)

func takeBackInFeishu(t *testing.T, conn *feishuWire, id string) {
	t.Helper()
	if err := conn.deliver(t, `{"schema":"2.0","header":{"event_id":"evt_`+id+`","event_type":"im.message.recalled_v1"},"event":{"message_id":"`+id+`","chat_id":"oc_dm"}}`); err != nil {
		t.Fatal(err)
	}
}

// arrived lists the messages that are no replies.
func (m *mockFeishuOpenAPI) arrived() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.inbox)
}

// What was taken back is not to be read anywhere any more. The work goes on, and
// the owner is told so where he took it back, and can stop it there.
func TestFeishuRecallTakesTheWordsOffEverything(t *testing.T) {
	const words = "把每个文档都看一遍"
	h, mac, mock, conn := album(t, 0)
	showProcess(t, h, false) // or the card with the process is one more that arrives
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
	conn.says(t, "om_a", words)
	cmd := mac.dispatched(1)
	waitForCondition(t, 5*time.Second, func() bool { return h.feishuLive.findTurn(cmd.ThreadID, "") != nil }, "the turn")
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "payload": `{"tool":"Bash","args":{"command":"make"}}`})
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_a"), words) && mock.mark("om_a") == "Alarm" }, "the request")
	mock.mu.Lock()
	mock.calls, mock.inbox = nil, nil
	mock.replyErrByMsgID = map[string]int{"om_a": 230011} // Feishu: it was withdrawn
	mock.mu.Unlock()

	takeBackInFeishu(t, conn, "om_a")
	waitForCondition(t, 5*time.Second, func() bool { return len(mock.arrived()) == 1 }, "a word about the work")
	if now := slices.Concat(slices.Collect(maps.Values(mock.rewritten()))...); len(now) != 1 || !strings.Contains(now[0], "已撤回 · ") || !strings.Contains(now[0], "approve") {
		t.Fatalf("the request reads %q", now)
	}
	card := mock.arrived()[0]
	if !strings.Contains(cardWords(card), "没有停") || !strings.Contains(card, "停下") {
		t.Fatalf("%s", card)
	}
	th, err := h.store.GetThread(t.Context(), cmd.ThreadID)
	if err != nil || !strings.HasPrefix(th.Title, "已撤回 · ") {
		t.Fatalf("%q %v", th.Title, err)
	}
	for _, path := range []string{"/api/v1/threads", "/api/v1/threads/" + string(cmd.ThreadID)} {
		if w := webCall(t, h, "GET", path, nil, nil); w.Code != 200 || strings.Contains(w.Body.String(), words) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}

	resp, err := h.handleFeishuCardAction(t.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_owner"},
		Context:  &callback.Context{OpenMessageID: "om_offer", OpenChatID: "oc_dm"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "interrupt", "thread_id": string(cmd.ThreadID), "recalled": "om_a"}},
	}})
	if err != nil || resp.Card == nil {
		t.Fatalf("%+v %v", resp, err)
	}
	if raw, _ := json.Marshal(resp.Card.Data); !strings.Contains(string(raw), "正在停止。") || strings.Contains(string(raw), words) || strings.Contains(string(raw), `"callback"`) {
		t.Fatalf("%s", raw)
	}
	mac.stopped(1)
	mac.killed(cmd)
	waitForCondition(t, 8*time.Second, func() bool { return len(mock.rewritten()["om_offer"]) == 1 }, "the card to say that it has stopped")
	if now := mock.rewritten()["om_offer"][0]; !strings.Contains(now, "已停止。") {
		t.Fatalf("%s", now)
	}
	if n := len(mock.arrived()); n != 1 {
		for _, c := range mock.arrived() {
			t.Errorf("one of %d cards: %q", n, cardWords(c))
		}
	}
	for _, c := range mock.snapshotCalls() {
		if c.Method != http.MethodGet && strings.Contains(cardWords(c.Body), words) {
			t.Errorf("still reads it: %s", c.Body)
		}
	}
}

func TestFeishuRecallLeavesTheRestAlone(t *testing.T) {
	h, mac, mock, conn := album(t, 0)
	h.StartOutboxWorker(t.Context()) // sends what is done before its card is there
	t.Cleanup(h.StopOutboxWorker)
	conn.says(t, "om_a", "整理值班手册")
	first := mac.dispatched(1)
	mac.answers(first, "手册分三章")
	waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
	tellFeishu(t, h, "om_b", "再加一节交接")
	mac.rest(2)
	waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_b") == "DONE" }, "the second answer")
	title := func() string {
		th, err := h.store.GetThread(t.Context(), first.ThreadID)
		if err != nil {
			t.Fatal(err)
		}
		return th.Title
	}
	takeBackInFeishu(t, conn, "om_b")
	if got := title(); got != "整理值班手册" {
		t.Fatalf("called %q", got)
	}
	tellFeishu(t, h, "om_c", "再加一节排班")
	mac.rest(3)
	takeBackInFeishu(t, conn, "om_a")
	if got := title(); got != "再加一节排班" {
		t.Fatalf("called %q", got)
	}
	tellFeishu(t, h, "om_d", "发给我看看")
	if next := mac.dispatched(4); strings.Contains(next.LedgerBlock, "整理值班手册") {
		t.Fatalf("the next turn is told %s", next.LedgerBlock)
	}
	if told := mock.arrived(); slices.ContainsFunc(told, func(c string) bool { return strings.Contains(cardWords(c), "没有停") }) {
		t.Fatalf("nothing was running: %q", told)
	}
}
