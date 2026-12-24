package hub

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// tap presses a button with this value on a card in the owner's private chat.
func tap(t *testing.T, h *Hub, card string, value map[string]any) *callback.CardActionTriggerResponse {
	t.Helper()
	resp, err := h.handleFeishuCardAction(t.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_owner"},
		Context:  &callback.Context{OpenMessageID: card, OpenChatID: "oc_dm"},
		Action:   &callback.CallBackAction{Value: value},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// buttons lists the values of all buttons for an action that a card came with, in
// the order they were sent.
func (m *mockFeishuOpenAPI) buttons(action string) (values []map[string]any) {
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			var inner any
			if strings.HasPrefix(v, "{") && json.Unmarshal([]byte(v), &inner) == nil {
				walk(inner)
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			if v["action"] == action {
				values = append(values, v)
			}
			for _, item := range v {
				walk(item)
			}
		}
	}
	for _, c := range m.snapshotCalls() {
		walk(c.Body)
	}
	return values
}

// begins lets the outbox worker run on a desk whose device has room.
func (d *refusedDesk) begins() *refusedDesk {
	d.h.StartOutboxWorker(d.Context())
	d.Cleanup(d.h.StopOutboxWorker)
	return d
}

// A failed, then B was done. "重试" on the card of A used to do B again.
func TestFeishuRetryMeansTheSentenceOfItsCard(t *testing.T) {
	eachView(t, func(t *testing.T, shows bool) {
		d := newRefusedDesk(t, shows, false).begins()
		d.mac.fails(d.mac.taken(1), domain.ErrorClass("other"), "boom")
		d.reads("om_a", "ERROR", "重试")
		button := d.mock.buttons("retry")[0]
		d.says("om_b", "把旧的排班表删掉")
		d.mac.answers(d.mac.taken(2), "删了")
		d.reads("om_b", "DONE", "删了")
		if resp := tap(t, d.h, "om_card", button); resp.Toast.Type != "success" {
			t.Fatalf("%+v", resp.Toast)
		}
		again := d.mac.taken(3)
		if !strings.HasPrefix(again.UserPrompt, "整理值班手册") || strings.Contains(again.UserPrompt, "删掉") {
			t.Fatalf("sent %q", again.UserPrompt)
		}
		// It fails once more, and is asked for once more.
		d.mac.fails(again, domain.ErrorClass("other"), "boom")
		d.reads("om_card", "ERROR", "重试")
		buttons := d.mock.buttons("retry")
		tap(t, d.h, "om_card_2", buttons[len(buttons)-1])
		last := d.mac.taken(4)
		if !strings.HasPrefix(last.UserPrompt, "整理值班手册") {
			t.Fatalf("sent %q", last.UserPrompt)
		}
		d.mac.answers(last, "手册分三章")
		d.reads("om_card_2", "DONE", "手册分三章")
	})
}

// Feishu takes a moment to change a card, and he taps the button twice. The work is
// done again once, and he may ask for it once more when that has ended.
func TestFeishuRetryTappedTwiceIsOne(t *testing.T) {
	eachView(t, func(t *testing.T, shows bool) {
		d := newRefusedDesk(t, shows, false).begins()
		d.mac.fails(d.mac.taken(1), domain.ErrorClass("other"), "boom")
		d.reads("om_a", "ERROR", "重试")
		button := d.mock.buttons("retry")[0]
		said := make(chan string, 2)
		for range 2 {
			go func() { said <- tap(t, d.h, "om_card", button).Toast.Content }()
		}
		if got := []string{<-said, <-said}; !slices.Contains(got, "已重新派发任务") || !slices.Contains(got, "已经在重做了。") {
			t.Errorf("%q", got)
		}
		again := d.mac.taken(2)
		d.mac.works(again, "cli-1")
		if got := tap(t, d.h, "om_card", button).Toast.Content; got != "已经在重做了。" {
			t.Errorf("%q", got)
		}
		d.mac.fails(again, domain.ErrorClass("other"), "boom")
		d.reads("om_card", "ERROR", "重试")
		if n := d.mac.count(protocol.MethodDispatchCommand); n != 2 {
			t.Fatalf("%d turns", n)
		}
		tap(t, d.h, "om_card", button)
		d.mac.answers(d.mac.taken(3), "手册分三章")
	})
}

// "/stop" stands in the conversation as the last thing the owner said. "重试" on the
// card that was stopped sent that to the executor.
func TestFeishuRetryAfterAStopSendsTheWork(t *testing.T) {
	d := newRefusedDesk(t, false, true) // held up until the small card may come soon
	d.h.feishuLive.slow = 200 * time.Millisecond
	d.begins()
	cmd := d.free(1)
	d.mac.works(cmd, "cli-1")
	d.says("om_b", "整理交接手册")
	d.mac.answers(cmd, "好了")
	next := d.mac.taken(2)
	waitForCondition(t, 5*time.Second, func() bool { return keepsCard(t, d.h, "om_b") }, "the small card")
	go func() { d.mac.stopped(1); d.mac.killed(next) }()
	tellFeishu(t, d.h, "om_s", "/stop")
	d.reads("om_b", "", "重试")
	// A card from before the button named the message is known by its own number.
	tap(t, d.h, shownFor(t, d.h, "om_b").Message, map[string]any{"action": "retry", "thread_id": string(d.thread)})
	if got := d.mac.taken(3).UserPrompt; !strings.HasPrefix(got, "整理交接手册") {
		t.Fatalf("sent %q", got)
	}
}

// A turn may be about more than one sentence, and somebody else may have taken it
// over. What was taken back since is not done again.
func TestFeishuRetrySendsAllThatTheTurnWasAbout(t *testing.T) {
	for _, recalled := range []string{"", "om_b", "om_c"} {
		d := newRefusedDesk(t, true, false).begins()
		if w := webCall(t, d.h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "agy"}}, "is_default": true}, nil); w.Code != 200 {
			t.Fatal(w.Body)
		}
		first := d.mac.taken(1)
		d.says("om_b", "把标题改短")
		d.says("om_c", "再加一章")
		d.mac.answers(first, "手册分三章")
		both := d.mac.taken(2)
		d.mac.works(both, "cli-1")
		d.mac.fails(both, domain.ErrRateLimit, "429")
		other := d.mac.taken(3)
		if other.Harness == both.Harness {
			t.Fatal("wrong fixture: nobody took it over")
		}
		d.mac.fails(other, domain.ErrorClass("other"), "boom")
		d.reads("om_c", "ERROR", "重试")
		if recalled != "" {
			if _, err := d.h.HandleFeishuRecall(t.Context(), recalled); err != nil {
				t.Fatal(err)
			}
		}
		buttons := d.mock.buttons("retry")
		tap(t, d.h, "om_card", buttons[len(buttons)-1])
		got := d.mac.taken(4).UserPrompt
		b, c := strings.Index(got, "把标题改短"), strings.Index(got, "再加一章")
		if (b >= 0) != (recalled != "om_b") || (c >= 0) != (recalled != "om_c") || b >= 0 && c >= 0 && b > c {
			t.Errorf("%q was taken back, sent %q", recalled, got)
		}
	}
}

// The picture is half of the question.
func TestFeishuRetrySendsThePictureToo(t *testing.T) {
	h, mac, mock, conn := album(t, 20*time.Second)
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
	conn.shows(t, "om_p1")
	waitForCondition(t, 2*time.Second, func() bool { return mock.mark("om_p1") == "OnIt" }, "the mark")
	conn.says(t, "om_say", "这张图说的是什么")
	first := mac.taken(1)
	mac.fails(first, domain.ErrorClass("other"), "boom")
	waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_say") == "ERROR" && len(mock.buttons("retry")) > 0 }, "the failure")
	tap(t, h, "om_card", mock.buttons("retry")[0])
	if again := mac.taken(2); len(again.Attachments) != 1 || again.Attachments[0].ID != first.Attachments[0].ID || !strings.HasPrefix(again.UserPrompt, "这张图说的是什么") {
		t.Fatalf("%q with %+v", again.UserPrompt, again.Attachments)
	}
}

// Without knowing the sentence nothing is done: another one may do harm.
func TestFeishuRetrySaysWhenItFindsNoSentence(t *testing.T) {
	for name, value := range map[string]func(d *refusedDesk) map[string]any{
		"认不出的卡片": func(*refusedDesk) map[string]any { return map[string]any{} },
		"那句撤回了": func(d *refusedDesk) map[string]any {
			if _, err := d.h.HandleFeishuRecall(d.Context(), "om_a"); err != nil {
				d.Fatal(err)
			}
			return map[string]any{"reply": string(d.row("om_a"))}
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newRefusedDesk(t, true, false).begins()
			d.mac.fails(d.mac.taken(1), domain.ErrorClass("other"), "boom")
			d.reads("om_a", "ERROR", "重试")
			d.says("om_b", "把旧的排班表删掉")
			d.mac.answers(d.mac.taken(2), "删了")
			d.reads("om_b", "DONE", "删了")
			v := value(d)
			v["action"], v["thread_id"] = "retry", string(d.thread)
			if resp := tap(t, d.h, "om_nobody", v); resp.Toast.Type != "error" || !strings.Contains(resp.Toast.Content, "找不到这张卡片是哪句话的") {
				t.Fatalf("%+v", resp.Toast)
			}
			if n := d.mac.count(protocol.MethodDispatchCommand); n != 2 {
				t.Fatalf("%d turns", n)
			}
		})
	}
}

// Something else goes on in the conversation. The sentence waits its turn like any
// other, and its answer comes under the card.
func TestFeishuRetryWaitsForWhatGoesOn(t *testing.T) {
	d := newRefusedDesk(t, true, false).begins()
	d.mac.fails(d.mac.taken(1), domain.ErrorClass("other"), "boom")
	d.reads("om_a", "ERROR", "重试")
	d.says("om_b", "把旧的排班表删掉")
	busy := d.mac.taken(2)
	if resp := tap(t, d.h, "om_card", d.mock.buttons("retry")[0]); !strings.Contains(resp.Toast.Content, "等它做完就发") {
		t.Errorf("%+v", resp.Toast)
	}
	if resp := tap(t, d.h, "om_card", d.mock.buttons("retry")[0]); resp.Toast.Content != "已经在重做了。" {
		t.Errorf("%+v", resp.Toast)
	}
	d.mac.answers(busy, "删了")
	d.reads("om_b", "DONE", "删了")
	again := d.mac.taken(3)
	if !strings.HasPrefix(again.UserPrompt, "整理值班手册") {
		t.Fatalf("sent %q", again.UserPrompt)
	}
	d.reads("om_card", "OnIt", "") // no real answer comes before the card says that it began
	d.mac.answers(again, "手册分三章")
	d.reads("om_card", "DONE", "手册分三章")
	d.goesOnAfter(3)
}
