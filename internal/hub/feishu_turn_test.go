package hub

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// mark is the emoji that stands on a message now. Feishu numbers the reactions
// in the order they were added, over all messages.
func (m *mockFeishuOpenAPI) mark(id string) string {
	emoji, n := map[string]string{}, 0
	for _, c := range m.snapshotCalls() {
		if !strings.Contains(c.Path, "/reactions") {
			continue
		}
		mine := strings.Contains(c.Path, "/messages/"+id+"/")
		switch c.Method {
		case http.MethodPost:
			n++
			for _, e := range []string{"OneSecond", "OnIt", "Alarm", "ERROR", "DONE"} {
				if mine && strings.Contains(c.Body, `"`+e+`"`) {
					emoji[fmt.Sprintf("rx_%d", n)] = e
				}
			}
		case http.MethodDelete:
			if mine {
				delete(emoji, c.Path[strings.LastIndex(c.Path, "/")+1:])
			}
		}
	}
	var on []string
	for _, e := range emoji {
		on = append(on, e)
	}
	slices.Sort(on)
	return strings.Join(on, "+")
}

// shows is what a card with the process says after its last update, which may
// replace only its text. The mock gives every card its own number.
func (m *mockFeishuOpenAPI) shows(card string) string {
	last := ""
	for _, c := range m.snapshotCalls() {
		if c.Method == http.MethodPut && (strings.HasSuffix(c.Path, "/cards/"+card) || strings.Contains(c.Path, "/cards/"+card+"/")) {
			last = cardWords(c.Body)
		}
	}
	return last
}

// How often a text reached Feishu under a message, as a new one or in its card.
func timesTold(m *mockFeishuOpenAPI, text string) (n int) {
	for _, c := range m.snapshotCalls() {
		if (strings.HasSuffix(c.Path, "/reply") || c.Method == http.MethodPut || c.Method == http.MethodPatch || c.Path == "/open-apis/im/v1/messages") && strings.Contains(cardWords(c.Body), text) {
			n++
		}
	}
	return n
}

func pendingRows(t *testing.T, h *Hub) []domain.OutboxEntry {
	t.Helper()
	if _, err := h.DrainOutboxOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := h.store.ListOutbox(t.Context(), "pending")
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// A word added to a running turn is answered together with it, once, under the
// later message. The earlier one says so and does not stay "in progress".
func TestFeishuAnswersAnAddedWordOnce(t *testing.T) {
	for _, restarted := range []bool{false} {
		for _, shows := range []bool{true, false} {
			name := map[bool]string{true: "服务重启过", false: "没有重启"}[restarted] + map[bool]string{true: "，显示过程", false: "，只回结果"}[shows]
			t.Run(name, func(t *testing.T) {
				h, mac, mock, _ := ownerPhone(t)
				showProcess(t, h, shows)
				if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
					t.Fatal(w.Body)
				}
				a := tellFeishu(t, h, "om_a", "整理值班手册")
				cmd := mac.dispatched(1)
				mac.works(cmd, "cli-1")
				waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the first message to be taken up")
				if b := tellFeishu(t, h, "om_b", "顺便把日期补全"); b.ThreadID != a.ThreadID || !b.Steered {
					t.Fatalf("wrong fixture: %+v", b)
				}
				waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "" && mock.mark("om_b") == "OnIt" }, "the mark to move on")
				if shows {
					waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_1"), "回在后一句下面") }, "the first card to be closed")
				}
				if restarted {
					h = rebootHub(t, h, mac, cmd.SessionID)
				}
				mac.answers(cmd, "手册分三章")
				waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_b") == "DONE" }, "both messages to be settled")
				if n := timesTold(mock, "手册分三章"); n != 1 {
					t.Errorf("answered %d times", n)
				}
				if strings.Contains(mock.under("om_a"), "手册分三章") || mock.mark("om_a") != "" {
					t.Errorf("under the first message: %s %s", mock.mark("om_a"), mock.under("om_a"))
				}
				// What is said on the page is answered on the page.
				page := chat(t, h, "第二章呢", map[string]string{"thread_id": string(a.ThreadID)})
				next := mac.dispatched(2)
				if page.ThreadID != a.ThreadID {
					t.Fatalf("%+v", page)
				}
				mac.answers(next, "第二章是值班表")
				if rows := pendingRows(t, h); len(rows) != 0 || timesTold(mock, "第二章是值班表") != 0 {
					t.Errorf("sent the page's answer to Feishu: %+v", rows)
				}
			})
		}
	}
}

// When such a turn fails, the owner learns it under the later message and is not
// told again in private.
func TestFeishuAddedWordThatFailsIsToldOnce(t *testing.T) {
	r := started(t)
	res := r.dm("om_a", "整理这周的账单")
	r.device(res, protocol.EventSessionStarted, map[string]any{"cli_session_ref": "cli-1"})
	if next := r.dm("om_b", "顺便核对发票"); !next.Steered {
		t.Fatalf("wrong fixture: %+v", next)
	}
	r.fail(res, domain.ErrAPI5xx, "503")
	waitForCondition(t, 3*time.Second, func() bool { return r.mock.mark("om_b") == "ERROR" && r.mock.mark("om_a") == "" }, "the failure under the later message")
	r.wait(2 * time.Minute)
	r.want(0)
}

// Rows that earlier versions left open must not swallow what is said later.
func TestPageAnswerNeverFillsAnOldFeishuRow(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	a := tellFeishu(t, h, "om_a", "整理值班手册")
	mac.answers(mac.dispatched(1), "手册分三章")
	waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 }, "the answer")
	if _, err := h.store.CreateOutbox(t.Context(), domain.OutboxEntry{Channel: "feishu", ThreadID: a.ThreadID, IdempotencyKey: "feishu-reply-om_old", PayloadJSON: `{"inbound":true,"chat_id":"oc_dm","chat_type":"p2p","reply_to":"om_old"}`}); err != nil {
		t.Fatal(err)
	}
	chat(t, h, "第二章呢", map[string]string{"harness": "cc", "thread_id": string(a.ThreadID)})
	mac.answers(mac.dispatched(2), "第二章是值班表")
	pendingRows(t, h)
	if n := timesTold(mock, "第二章是值班表"); n != 0 {
		t.Fatalf("told Feishu %d times", n)
	}
	// Nor does a turn the Hub knows nothing about.
	h.attachPendingFeishuReply(t.Context(), a.ThreadID, "ses_unknown", "cmd_unknown", "来历不明的回答")
	if pendingRows(t, h); timesTold(mock, "来历不明的回答") != 0 {
		t.Fatal("put it under a message that did not ask")
	}
}

// Another session of the same conversation may end while a Feishu card is open.
func TestFeishuCardTakesOnlyItsOwnTurn(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	a := tellFeishu(t, h, "om_a", "整理值班手册")
	mine := mac.dispatched(1)
	chat(t, h, "换个模型看第二章", map[string]string{"harness": "agy", "thread_id": string(a.ThreadID)})
	page := mac.dispatched(2)
	if page.SessionID == mine.SessionID {
		t.Fatal("wrong fixture: the same session")
	}
	mac.answers(page, "第二章是值班表")
	mac.answers(mine, "手册分三章")
	waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
	if timesTold(mock, "第二章是值班表") != 0 || timesTold(mock, "手册分三章") == 0 {
		t.Fatalf("under the message: %s", mock.under("om_a"))
	}
}

// The card says why nothing happens yet, and the mark on the message changes
// once it does.
func TestFeishuSaysWhatATaskWaitsFor(t *testing.T) {
	t.Run("排队", func(t *testing.T) {
		for _, shows := range []bool{true, false} {
			h, mac, mock, _ := ownerPhone(t)
			showProcess(t, h, shows)
			oneAtATime(t, h)
			chat(t, h, "别的事占着", map[string]string{"harness": "cc"})
			busy := mac.dispatched(1)
			tellFeishu(t, h, "om_a", "整理值班手册")
			waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OneSecond" }, "the waiting mark")
			if shows {
				waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(cardOpened(mock), "排队中，第 1 个") }, "the card to say so")
			}
			mac.rest(1)
			waitForCondition(t, 8*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "its turn")
			if now := mock.shows("card_ck_1"); shows && (strings.Contains(now, "排队") || !strings.Contains(now, "正在处理")) {
				t.Fatalf("the card still says: %s", now)
			}
			if next := mac.dispatched(2); next.SessionID == busy.SessionID {
				t.Fatal("wrong fixture")
			} else {
				mac.answers(next, "手册分三章")
			}
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
		}
	})
	t.Run("设备离线", func(t *testing.T) {
		h, mac, mock, _ := ownerPhone(t)
		tellFeishu(t, h, "om_a", "整理值班手册")
		mac.dispatched(1)
		waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the work to begin")
		mac.drop()
		waitForCondition(t, 8*time.Second, func() bool {
			return strings.Contains(mock.shows("card_ck_1"), "mac 不在线，还不知道做到哪了")
		}, "the card to say so")
	})
}

func cardOpened(m *mockFeishuOpenAPI) string {
	for _, c := range m.snapshotCalls() {
		if c.Method == http.MethodPost && c.Path == "/open-apis/cardkit/v1/cards" {
			return cardWords(c.Body)
		}
	}
	return ""
}

func showProcess(t *testing.T, h *Hub, on bool) {
	t.Helper()
	cfg := h.GetFeishuConfig(t.Context())
	cfg.ShowProcess = &on
	if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
}
