package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/protocol"
)

// rewritten lists what cards that were already there were changed to, by the
// message that shows them.
func (m *mockFeishuOpenAPI) rewritten() map[string][]string {
	out := map[string][]string{}
	for _, c := range m.snapshotCalls() {
		if id, ok := strings.CutPrefix(c.Path, "/open-apis/im/v1/messages/"); ok && c.Method == http.MethodPatch {
			out[id] = append(out[id], cardWords(c.Body))
		}
	}
	return out
}

func tapQuestion(t *testing.T, h *Hub, card, id, choice string) string {
	t.Helper()
	resp, err := h.handleFeishuCardAction(t.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_owner"},
		Context:  &callback.Context{OpenMessageID: card},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "route", "route": id, "choice": choice}},
	}})
	if err != nil || resp.Card == nil {
		t.Fatalf("%+v %v", resp, err)
	}
	raw, _ := json.Marshal(resp.Card.Data)
	return cardWords(string(raw))
}

// Stopping one thing is one card. It calls the work by what was asked for last,
// says so while the device is still at it, and is then changed in place.
func TestFeishuStopIsOneCard(t *testing.T) {
	begin := func(t *testing.T) (*Hub, *stopDevice, *mockFeishuOpenAPI) {
		h, mac, mock, _ := ownerPhone(t)
		showProcess(t, h, false)
		tellFeishu(t, h, "om_a", "整理成一个 packages.md")
		mac.answers(mac.dispatched(1), "整理好了")
		tellFeishu(t, h, "om_b", "再单独放一个 hub.md")
		mac.dispatched(2)
		return h, mac, mock
	}
	// Nothing may appear under the sentence that was stopped halfway.
	silent := func(t *testing.T, mock *mockFeishuOpenAPI) {
		t.Helper()
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_b") == "" }, "the mark to come off")
		if cards, _ := mock.repliesTo("om_b"); len(cards) != 0 {
			t.Errorf("says it once more: %s", cardWords(cards[0]))
		}
	}
	t.Run("设备马上停下", func(t *testing.T) {
		h, mac, mock := begin(t)
		var device sync.WaitGroup
		device.Go(func() {
			mac.stopped(1)
			mac.killed(mac.dispatched(2))
		})
		tellFeishu(t, h, "om_stop", "/stop")
		device.Wait() // or it goes on looking at a Hub that is gone
		silent(t, mock)
		cards, _ := mock.repliesTo("om_stop")
		if len(cards) != 1 || !strings.Contains(cardWords(cards[0]), "停的是「再单独放一个 hub.md」。已停止。") || len(mock.rewritten()) != 0 || mock.mark("om_stop") != "DONE" {
			t.Fatalf("%q, then %q, marked %q", cards, mock.rewritten(), mock.mark("om_stop"))
		}
	})
	t.Run("设备过一会才停，中间重启过", func(t *testing.T) {
		h, mac, mock := begin(t)
		cmd := mac.dispatched(2)
		tellFeishu(t, h, "om_stop", "/stop")
		if said := mock.under("om_stop"); !strings.Contains(said, "停的是「再单独放一个 hub.md」。正在停止。") || mock.mark("om_stop") != "OnIt" {
			t.Fatalf("%q, marked %q", said, mock.mark("om_stop"))
		}
		h = rebootHub(t, h, mac, cmd.SessionID)
		h.StartOutboxWorker(t.Context())
		t.Cleanup(h.StopOutboxWorker)
		time.Sleep(2500 * time.Millisecond)
		if n := len(mock.rewritten()); n != 0 {
			t.Fatal("called stopped before the device did")
		}
		mac.killed(cmd)
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_stop") == "DONE" }, "the end of it")
		cards, _ := mock.repliesTo("om_stop")
		if list := mock.rewritten(); len(cards) != 1 || len(list) != 1 {
			t.Fatalf("%d cards, changed %q", len(cards), list)
		} else {
			for _, now := range list {
				if len(now) != 1 || !strings.Contains(now[0], "停的是「再单独放一个 hub.md」。已停止。") {
					t.Fatalf("%q", now)
				}
			}
		}
	})
	t.Run("从反问里点停", func(t *testing.T) {
		h, mac, mock := begin(t)
		h.StartOutboxWorker(t.Context())
		t.Cleanup(h.StopOutboxWorker)
		d := sorted(t, h)
		d.says(decide.Stop, "packages.md", 0.5)
		q := tellFeishu(t, h, "om_vague", "别弄了").Asking
		says := tapQuestion(t, h, "om_question", q.ID, labelled(t, q, "停掉「整理成一个 packages.md」"))
		if !strings.Contains(says, "停的是「再单独放一个 hub.md」。正在停止。") {
			t.Fatalf("the question turns into %q", says)
		}
		mac.stopped(1)
		mac.killed(mac.dispatched(2))
		waitForCondition(t, 8*time.Second, func() bool { return mock.mark("om_vague") == "DONE" }, "the end of it")
		if now := mock.rewritten()["om_question"]; len(now) != 1 || !strings.Contains(now[0], "已停止。") {
			t.Fatalf("%q", now)
		}
		silent(t, mock)
		if cards, _ := mock.repliesTo("om_vague"); len(cards) != 1 {
			t.Fatalf("%d cards for one stop", len(cards))
		}
	})
	t.Run("在网页上选好以后，飞书里不再反问", func(t *testing.T) {
		h, _, mock := begin(t)
		d := sorted(t, h)
		d.says(decide.Say, "packages.md", 0.5)
		q := tellFeishu(t, h, "om_vague", "加一节").Asking
		if code, body := pick(t, h, q.ID, decide.New, viaLocal); code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		list := mock.rewritten()
		if len(list) != 1 {
			t.Fatalf("%q", list)
		}
		for _, now := range list {
			if !strings.Contains(now[0], "已经在网页上选好了") || strings.Contains(now[0], "callback") {
				t.Fatalf("%q", now)
			}
		}
	})
}

// The owner stopped it while it waited for a yes. That is one line on the page,
// and nothing in it has failed. On the phone, the step says that it was not done
// and not what the executor tells its model about it.
func TestFeishuStepsThatWereNotDone(t *testing.T) {
	model := "The user doesn't want to proceed with this tool use."
	for name, tc := range map[string]struct{ status, says, stored string }{
		"停下时还在等批准": {status: "error", says: "已经停下，没有做完。", stored: "interrupted"},
		"没有批准":     {status: "denied", says: "没有得到批准，没有执行。", stored: "denied"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			showProcess(t, h, true)
			res := tellFeishu(t, h, "om_a", "整理值班手册")
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventToolStarted, map[string]any{"id": "toolu_1", "kind": "command", "tool": "Bash", "target": "make", "status": "running"})
			mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "payload": `{"tool":"Bash","args":{"command":"make"}}`})
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "Alarm" }, "the request")
			ended := func() {
				mac.event(cmd.SessionID, protocol.EventToolCompleted, map[string]any{"id": "toolu_1", "kind": "command", "tool": "Bash", "status": tc.status, "output_preview": model, "duration_ms": 1500})
			}
			mac.event(cmd.SessionID, protocol.EventUsageReported, map[string]any{"input_tokens": 26900, "output_tokens": 225, "cost_usd": 0.0689})
			if tc.stored == "interrupted" {
				if _, err := h.InterruptThread(t.Context(), res.ThreadID, "test"); err != nil {
					t.Fatal(err)
				}
				ended()
				mac.killed(cmd)
			} else {
				if _, err := h.resolveApprovalWithSource(t.Context(), "apr_1", false, "owner", "web", "", false); err != nil {
					t.Fatal(err)
				}
				ended()
				mac.answers(cmd, "没有打包，等你定。")
			}
			waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 }, "the end of it")

			card := mock.shows("card_ck_1")
			if !strings.Contains(card, tc.says) || strings.Contains(card, model) || strings.Contains(card, "tok") || strings.Contains(card, "$") || strings.Count(card, "耗时") != 1 {
				t.Errorf("the card says %s", card)
			}
			runs, err := h.store.ListToolRunsBySession(t.Context(), cmd.SessionID, 10)
			if err != nil || len(runs) != 1 || runs[0].Status != tc.stored {
				t.Errorf("%+v %v", runs, err)
			}
			msgs, err := h.store.ListMessages(t.Context(), res.ThreadID, 50)
			if err != nil {
				t.Fatal(err)
			}
			var notes []string
			for _, m := range msgs {
				if m.SenderType == "system" {
					notes = append(notes, m.Content)
				}
			}
			if want := map[string]string{"interrupted": "已叫停，等你批准的「make」没有执行。要继续就直接说。"}[tc.stored]; strings.Join(notes, "|") != want {
				t.Errorf("the page says %q", notes)
			}
		})
	}
}
