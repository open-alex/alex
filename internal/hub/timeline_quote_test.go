package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// quoting sends from the page with a message quoted.
func quoting(t *testing.T, h *Hub, path, text string, quoted string, more map[string]any) (res SendResult) {
	t.Helper()
	body := map[string]any{"prompt": text, "quote": quoted}
	for k, v := range more {
		body[k] = v
	}
	w := webCall(t, h, "POST", path, body, viaDomain)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		t.Fatalf("%s: %d %s", text, w.Code, w.Body)
	}
	return res
}

const (
	fromHome   = "/api/v1/intake/send"
	inTheirOwn = "/api/v1/chat/send"
)

// What he quotes on the page says where a sentence goes, unless he chose that
// himself, and the model reads it.
func TestASentenceThatQuotesOnThePage(t *testing.T) {
	h, mac := ownerDesk(t)
	book := sayOnWeb(viaLocal)(t, h, "", "整理手册")
	mac.answers(mac.dispatched(1), "## 手册\n\n手册分三章。\n\n第二章最长")
	bill := newOnWeb(viaDomain)(t, h, "", "核对账单")
	mac.answers(mac.dispatched(2), "账单对上了")
	rows := timelineOf(t, h, "").Rows
	answer, said := rows[1], rows[0]

	if res := quoting(t, h, fromHome, "第二章拆开", answer.ID, nil); res.ThreadID != book.ThreadID {
		t.Errorf("it went to another conversation: %+v", res)
	}
	cmd := mac.dispatched(3)
	if !strings.Contains(cmd.UserPrompt, "第二章拆开") || !strings.Contains(cmd.UserPrompt, "[quoted assistant]: ## 手册") {
		t.Errorf("the model reads %q", cmd.UserPrompt)
	}
	mac.answers(cmd, "拆好了")

	if res := quoting(t, h, fromHome, "照这个给车库也做一份", said.ID, map[string]any{"force_new_session": true}); res.ThreadID == book.ThreadID || res.ThreadID == bill.ThreadID {
		t.Errorf("he asked for a new one: %+v", res)
	}
	if cmd = mac.dispatched(4); !strings.Contains(cmd.UserPrompt, "[quoted user]: 整理手册") {
		t.Errorf("the model reads %q", cmd.UserPrompt)
	}
	mac.answers(cmd, "做好了")

	for _, path := range []string{fromHome, inTheirOwn} {
		if res := quoting(t, h, path, "按这个格式再列一遍", answer.ID, map[string]any{"thread_id": bill.ThreadID}); res.ThreadID != bill.ThreadID {
			t.Errorf("%s: he chose the conversation: %+v", path, res)
		}
	}
	cmd = mac.dispatched(5)
	if !strings.Contains(cmd.UserPrompt, "[quoted assistant]: ## 手册") {
		t.Errorf("the model reads %q", cmd.UserPrompt)
	}

	want := map[string]*quotedLine{
		"第二章拆开":      {ID: domain.MessageID(answer.ID), Kind: "answer", Text: "手册分三章。"},
		"照这个给车库也做一份": {ID: domain.MessageID(said.ID), Kind: "said", Text: "整理手册"},
		"按这个格式再列一遍":  {ID: domain.MessageID(answer.ID), Kind: "answer", Text: "手册分三章。"},
	}
	seen := 0
	check := func(waiting int) {
		t.Helper()
		for _, r := range timelineOf(t, h, "").Rows {
			q := want[r.Text]
			if r.Kind != "said" || q == nil {
				if r.Quote != nil {
					t.Errorf("%q quotes %+v", r.Text, r.Quote)
				}
				continue
			}
			if r.State == "queued" {
				waiting--
			}
			if seen++; r.Quote == nil || r.Quote.ID != q.ID || r.Quote.Kind != q.Kind || r.Quote.Text != q.Text || r.Quote.Thread.ID != book.ThreadID || r.Quote.Thread.Title == "" {
				t.Errorf("%q quotes %+v", r.Text, r.Quote)
			}
		}
		if waiting != 0 {
			t.Errorf("%d more are waiting than there should be", -waiting)
		}
	}
	check(1) // the last one is behind the one before
	mac.answers(cmd, "列好了")
	if cmd = mac.dispatched(6); !strings.Contains(cmd.UserPrompt, "[quoted assistant]: ## 手册") {
		t.Errorf("after it waited the model reads %q", cmd.UserPrompt)
	}
	check(0)
	if seen != 8 {
		t.Errorf("%d sentences that quote", seen)
	}
}

func TestAQuoteFromFeishuShowsToo(t *testing.T) {
	h, mac := ownerDesk(t)
	tellFeishu(t, h, "om_a", "整理手册")
	mac.answers(mac.dispatched(1), "手册分三章")
	if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_b", ParentID: "om_a", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "写短一点",
		ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}); err != nil {
		t.Fatal(err)
	}
	mac.answers(mac.dispatched(2), "短了一半")
	rows := timelineOf(t, h, "").Rows
	if q := rows[2].Quote; q == nil || q.Text != "整理手册" || q.Kind != "said" {
		t.Fatalf("%+v", q)
	}
	if _, err := h.HandleFeishuRecall(t.Context(), "om_a"); err != nil {
		t.Fatal(err)
	}
	for _, r := range timelineOf(t, h, "").Rows {
		if r.Quote != nil {
			t.Errorf("%q still shows what he took back: %+v", r.Text, r.Quote)
		}
	}
}

func TestWhatCannotBeQuoted(t *testing.T) {
	h, mac := ownerDesk(t)
	mac.answersOthers(repeats)
	tellFeishu(t, h, "om_a", "整理手册")
	mac.answers(mac.dispatched(1), "手册分三章")
	mine := timelineOf(t, h, "").Rows[1].ID
	inGroup(t, h, "ou_someone", "@_user_1 别人问一句")
	ids := map[string]string{"nothing there is": "msg_nowhere", "an end without a message": mine + endOf}
	waitForCondition(t, 10*time.Second, func() bool {
		for _, th := range everyThread(t, h) {
			for _, m := range messagesIn(t, h, th.ID) {
				if m.SenderType == "assistant" && string(m.ID) != mine {
					ids["what was said in a group"] = string(m.ID)
				}
			}
		}
		return len(ids) == 3
	}, "the answer in the group to be kept")
	before := len(everyThread(t, h))
	for what, id := range ids {
		for _, path := range []string{fromHome, inTheirOwn} {
			if w := webCall(t, h, "POST", path, map[string]string{"prompt": "接着说", "quote": id}, viaLocal); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "你引用的那句找不到了") {
				t.Errorf("%s: %d %s", what, w.Code, w.Body)
			}
		}
	}
	if w := webCall(t, h, "POST", fromHome, map[string]string{"prompt": "接着说", "quote": mine, "channel": "cli"}, noOwner); w.Code != http.StatusBadRequest {
		t.Errorf("a program quotes him: %d %s", w.Code, w.Body)
	}
	if n := len(everyThread(t, h)); n != before {
		t.Errorf("%d conversations were %d", n, before)
	}
}

// He goes on with it in a terminal. The sentence is about that conversation, so it
// does not go to another one.
func TestAQuoteFromAConversationInATerminal(t *testing.T) {
	h, mac := ownerDesk(t)
	manual := chat(t, h, "整理手册", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "手册整理好了。")
	answer := timelineOf(t, h, "").Rows[1].ID
	chat(t, h, "写周报", withCC(nil))
	mac.answers(mac.dispatched(2), "周报好了。")
	if w := webCall(t, h, "POST", "/api/v1/threads/"+string(manual)+"/detach", map[string]string{"reason": "x"}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	direct := webCall(t, h, "POST", inTheirOwn, map[string]any{"prompt": "第二章拆开", "thread_id": manual}, viaDomain)
	quoted := webCall(t, h, "POST", fromHome, map[string]any{"prompt": "第二章拆开", "quote": answer}, viaDomain)
	if quoted.Code != http.StatusBadRequest || quoted.Body.String() != direct.Body.String() || !strings.Contains(quoted.Body.String(), "终端") {
		t.Errorf("quoting says %d %s, and in the conversation itself it is %d %s", quoted.Code, quoted.Body, direct.Code, direct.Body)
	}
	mac.noMore(2)
	if res := quoting(t, h, fromHome, "另写一份", answer, map[string]any{"force_new_session": true}); res.ThreadID == manual || res.SessionID == "" {
		t.Errorf("as a new one: %+v", res)
	}
}
