package hub

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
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

// shows is what a card with the process says now, from what it was made with on.
// The mock gives every card its own number.
func (m *mockFeishuOpenAPI) shows(card string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cardWords(m.cards[card])
}

// How many places of a chat a text got to: messages of their own, and cards. A card
// that gets it while the turn runs, and again with its end, is one place.
func timesTold(m *mockFeishuOpenAPI, text string) int {
	places := map[string]bool{}
	for i, c := range m.snapshotCalls() {
		if c.Known || !strings.Contains(cardWords(c.Body), text) {
			continue
		}
		_, card, _ := strings.Cut(c.Path, "/cards/")
		card, _, _ = strings.Cut(card, "/")
		switch {
		case c.Method == http.MethodPut || c.Method == http.MethodPatch:
			places[cmp.Or(card, c.Path)] = true
		case strings.HasSuffix(c.Path, "/reply") || c.Path == "/open-apis/im/v1/messages":
			places[fmt.Sprint(i)] = true
		}
	}
	return len(places)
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
	for _, restarted := range []bool{false, true} {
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
				b := tellFeishu(t, h, "om_b", "顺便把日期补全")
				mustSteer(t, h, b)
				if b.ThreadID != a.ThreadID {
					t.Fatalf("wrong fixture: %+v", b)
				}
				waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "" && mock.mark("om_b") == "OnIt" }, "the mark to move on")
				if shows {
					waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_1"), "回在后一句下面") }, "the first card to be closed")
				}
				if restarted {
					waitForCondition(t, 3*time.Second, func() bool { return keepsMark(t, h, "om_b") && (!shows || keepsCard(t, h, "om_b")) }, "the second card")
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
	mustSteer(t, r.h, r.dm("om_b", "顺便核对发票"))
	r.fail(res, domain.ErrAPI5xx, "503")
	waitForCondition(t, 3*time.Second, func() bool { return r.mock.mark("om_b") == "ERROR" && r.mock.mark("om_a") == "" }, "the failure under the later message")
	r.settled("om_b", "") // the mark changes a moment before the row does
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

// An executor may answer while the card of its turn is still being set up.
func TestFeishuShowsAnAnswerThatCameBeforeItsCard(t *testing.T) {
	for _, card := range []bool{false, true} {
		t.Run(fmt.Sprint("process shown: ", card), func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			showProcess(t, h, card)
			ctx, cfg := t.Context(), h.GetFeishuConfig(t.Context())
			ev := FeishuInboundEvent{MessageID: "om_a", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "整理值班手册", ownerBinding: feishuOwnerBinding(cfg)}
			reply, err := takeFeishuReply(ctx, h, cfg, feishuOwnerBinding(cfg), ev)
			if err != nil {
				t.Fatal(err)
			}
			res, err := h.startFromFeishu(ctx, cfg, ev, reply)
			if err != nil {
				t.Fatal(err)
			}
			cmd := mac.dispatched(1)
			if _, err := h.store.AppendMessage(ctx, domain.Message{ThreadID: res.ThreadID, SessionID: res.SessionID, SenderType: "assistant", Content: "手册分三章"}); err != nil {
				t.Fatal(err)
			}
			reply.answer(ctx, cfg, res)
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the card to be set up")
			mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
			waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 }, "the end of the turn")
			if got := mock.under("om_a"); !strings.Contains(got, "手册分三章") || mock.mark("om_a") != "DONE" {
				t.Fatalf("under the message: %s", got)
			}
		})
	}
}

// Another session of the same conversation may end while a Feishu card is open.
func TestFeishuCardTakesOnlyItsOwnTurn(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	a := tellFeishu(t, h, "om_a", "整理值班手册")
	mine := mac.dispatched(1)
	chat(t, h, "换个模型看第二章", map[string]string{"harness": "agy", "thread_id": string(a.ThreadID)})
	mac.answers(mine, "手册分三章")
	page := mac.dispatched(2) // it waited its turn
	if page.SessionID == mine.SessionID {
		t.Fatal("wrong fixture: the same session")
	}
	mac.answers(page, "第二章是值班表")
	waitForCondition(t, 5*time.Second, func() bool {
		return mock.mark("om_a") == "DONE" && slices.ContainsFunc(messagesIn(t, h, a.ThreadID), func(m domain.Message) bool { return m.Content == "第二章是值班表" })
	}, "both answers")
	if timesTold(mock, "第二章是值班表") != 0 || timesTold(mock, "手册分三章") == 0 {
		t.Fatalf("under the message: %s", mock.under("om_a"))
	}
}

// The first executor may hit its limit before the card of its turn is set up.
// Whenever that is, the card shows what the second one says and who that is, and
// it does not stay "in progress".
func TestFeishuCardFindsWhoeverTookOver(t *testing.T) {
	for _, shows := range []bool{true, false} {
		for at := range 10 {
			cardAfter, late := at%6, at > 5 // late: the card looks only once everything is over
			t.Run(fmt.Sprintf("process shown: %v, card after step %d, late: %v", shows, cardAfter, late), func(t *testing.T) {
				h, mac, mock := feishuDesk(t)
				showProcess(t, h, shows)
				if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				ctx, cfg := t.Context(), h.GetFeishuConfig(t.Context())
				ev := FeishuInboundEvent{MessageID: "om_a", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "整理值班手册", ownerBinding: feishuOwnerBinding(cfg)}
				reply, err := takeFeishuReply(ctx, h, cfg, feishuOwnerBinding(cfg), ev)
				if err != nil {
					t.Fatal(err)
				}
				res, err := h.startFromFeishu(ctx, cfg, ev, reply)
				if err != nil {
					t.Fatal(err)
				}
				first := mac.dispatched(1)
				var second protocol.DispatchCommandParams
				for i, step := range []func(){
					func() {},
					func() { // the card comes while this is being recorded
						mac.emit(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
					},
					func() {
						if second = mac.dispatched(2); second.Harness != domain.HarnessFake {
							t.Fatalf("%s took over", second.Harness)
						}
					},
					func() {
						mac.event(second.SessionID, protocol.EventToolStarted, ending(second, map[string]any{"id": "trn_1", "kind": "file", "tool": "Read", "target": "handbook.md"}))
					},
					func() {
						mac.event(second.SessionID, protocol.EventAssistantMessage, ending(second, map[string]any{"text": "手册分三章"}))
					},
					func() { mac.event(second.SessionID, protocol.EventSessionCompleted, ending(second, map[string]any{})) },
				} {
					if step(); i == cardAfter {
						if late {
							holdCards(h, res.ThreadID, 1)
						}
						reply.answer(ctx, cfg, res)
					}
				}
				if late {
					holdCards(h, res.ThreadID, -1)
				}
				// Without a card the answer goes out as any other message, and nothing was marked.
				ends := map[bool]string{true: "DONE"}[cardAfter < 4]
				waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_a") == ends }, "the end of the turn")
				got := mock.under("om_a")
				if !strings.Contains(got, "手册分三章") || strings.Contains(got, "没做完") {
					t.Fatalf("under the message: %s", got)
				}
				if cardAfter < 4 && (!strings.Contains(got, "改由") || shows && (!strings.Contains(got, ">Fake<") || strings.Contains(got, ">Claude Code<"))) {
					t.Errorf("it does not say who took over: %s", got)
				}
			})
		}
	}
}

// The second one can be done before the card hears of it, on another device.
func TestFeishuCardHearsOfATakeoverThatIsOver(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	res := tellFeishu(t, h, "om_a", "整理值班手册")
	first := mac.dispatched(1)
	waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the card")
	card := h.feishuLive.findTurn(res.ThreadID, first.SessionID)
	belongs := func(to domain.SessionID) {
		h.feishuLive.mu.Lock()
		card.mu.Lock()
		card.sessionID = to
		card.mu.Unlock()
		h.feishuLive.mu.Unlock()
	}
	belongs("ses_late")
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	second := mac.dispatched(2)
	mac.event(second.SessionID, protocol.EventAssistantMessage, ending(second, map[string]any{"text": "手册分三章"}))
	mac.event(second.SessionID, protocol.EventSessionCompleted, ending(second, map[string]any{}))
	h.feishuLive.carryOn("ses_late", SendResult{ThreadID: res.ThreadID, SessionID: second.SessionID})
	waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_a") == "DONE" }, "the end of the turn")
	if got := mock.under("om_a"); !strings.Contains(got, "手册分三章") {
		t.Fatalf("under the message: %s", got)
	}
}

// holdCards keeps the cards of a conversation from looking at what became of
// their turn, as while its end is being recorded.
func holdCards(h *Hub, tid domain.ThreadID, n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ending.now[tid] += n
}

// Words said into the first turn hold the answer from then on, also if their
// card comes after somebody else took that turn over.
func TestFeishuCardOfAnAddedWordFindsWhoeverTookOver(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "fake"}, {"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ctx, cfg := t.Context(), h.GetFeishuConfig(t.Context())
	tellFeishu(t, h, "om_a", "整理值班手册")
	first := mac.dispatched(1)
	mac.works(first, "cli-1")
	ev := FeishuInboundEvent{MessageID: "om_b", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "顺便把日期补全", ownerBinding: feishuOwnerBinding(cfg)}
	reply, err := takeFeishuReply(ctx, h, cfg, feishuOwnerBinding(cfg), ev)
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.startFromFeishu(ctx, cfg, ev, reply)
	if err != nil {
		t.Fatal(err)
	}
	// The owner taps "now" after seeing the waiting status. Delay opening
	// the live card until the next executor has taken the turn over.
	reply.answer(ctx, cfg, res)
	h.SetFeishuClient(slowCards{h.getFeishuClient(ctx).(*feishu.OpenLarkClient), new(atomic.Bool), func() {
		mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
		mac.dispatched(2)
	}})
	mustSteer(t, h, res)
	second := mac.dispatched(2)
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_a"), "结果回在后一句下面") }, "the first message to hand on")
	mac.event(second.SessionID, protocol.EventAssistantMessage, ending(second, map[string]any{"text": "手册分三章"}))
	mac.event(second.SessionID, protocol.EventSessionCompleted, ending(second, map[string]any{}))
	waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_b") == "DONE" }, "the end of the turn")
	if a, b := mock.under("om_a"), mock.under("om_b"); !strings.Contains(b, "手册分三章") || !strings.Contains(b, ">Claude Code<") || strings.Contains(a, "手册分三章") {
		t.Fatalf("under the first message: %s\nunder the second: %s", a, b)
	}
}

// The card says why nothing happens yet, and the mark on the message changes
// once it does.
func TestFeishuSaysWhatATaskWaitsFor(t *testing.T) {
	t.Run("排队", func(t *testing.T) {
		for _, shows := range []bool{true, false} {
			h, mac, mock := oftenShown(t)
			showProcess(t, h, shows)
			oneAtATime(t, h)
			chat(t, h, "别的事占着", map[string]string{"harness": "cc"})
			busy := mac.dispatched(1)
			tellFeishu(t, h, "om_a", "/new 整理值班手册")
			waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OneSecond" }, "the waiting mark")
			if shows {
				waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(cardOpened(mock), "排队中，第 1 个") }, "the card to say so")
			}
			mac.rest(1)
			waitForCondition(t, 8*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "its turn")
			if shows {
				waitForCondition(t, 3*time.Second, func() bool {
					now := mock.shows("card_ck_1")
					return !strings.Contains(now, "排队") && strings.Contains(now, "正在处理")
				}, "the card to say so")
			}
			if next := mac.dispatched(2); next.SessionID == busy.SessionID {
				t.Fatal("wrong fixture")
			} else {
				mac.answers(next, "手册分三章")
			}
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
		}
	})
	t.Run("等同一目录", func(t *testing.T) {
		h, mac, mock := oftenShown(t)
		dir := t.TempDir()
		begun := chat(t, h, "整理值班手册", map[string]string{"harness": "cc", "cwd": dir})
		mac.rest(1)
		chat(t, h, "检查同一批文件", map[string]string{"harness": "cc", "cwd": dir})
		busy := mac.dispatched(2)
		tellFeishu(t, h, "om_a", "接着写第二章 #"+string(begun.ThreadID))
		waitForCondition(t, 3*time.Second, func() bool {
			return mock.mark("om_a") == "OneSecond" && strings.Contains(cardOpened(mock), "等同一目录里的另一件做完")
		}, "the card to say so")
		mac.answers(busy, "都在")
		next := mac.dispatched(3)
		waitForCondition(t, 8*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "its turn")
		mac.answers(next, "第二章是值班表")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
	})
	t.Run("设备离线", func(t *testing.T) {
		h, mac, mock := oftenShown(t)
		tellFeishu(t, h, "om_a", "整理值班手册")
		mac.dispatched(1)
		waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the work to begin")
		mac.drop()
		waitForCondition(t, 8*time.Second, func() bool {
			return strings.Contains(cardOpened(mock)+mock.shows("card_ck_1"), "mac 不在线，还不知道做到哪了")
		}, "the card to say so")
	})
	t.Run("服务重启后还在排队", func(t *testing.T) {
		h, mac, mock := oftenShown(t)
		if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
			t.Fatal(err)
		}
		if w := webCall(t, h, "PUT", "/api/v1/settings/instructions", map[string]any{"revision": 0, "markdown": "回答一律用中文", "on": true}, nil); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		chat(t, h, "别的事占着", map[string]string{"harness": "cc"})
		busy := mac.dispatched(1)
		tellFeishu(t, h, "om_a", "/new 整理值班手册")
		waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OneSecond" && keepsCard(t, h, "om_a") }, "the waiting mark")
		h = rebootHub(t, h, mac, busy.SessionID)
		h.StartOutboxWorker(t.Context())
		t.Cleanup(h.StopOutboxWorker)
		mac.rest(1)
		next := mac.dispatched(2)
		has(t, next.PrefixBlock, "回答一律用中文")
		waitForCondition(t, 8*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "its turn")
		mac.answers(next, "手册分三章")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
		if n := cardsUnder(mock, "om_a"); n != 1 {
			t.Fatalf("%d cards under the message", n)
		}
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

// The Hub that opened the card and put the mark on the message is gone. The one
// that takes over still brings both to an end.
func TestFeishuCardOutlivesTheHub(t *testing.T) {
	online := func(t *testing.T, h *Hub) {
		h.StartOutboxWorker(t.Context())
		t.Cleanup(h.StopOutboxWorker)
	}
	for _, shows := range []bool{true, false} {
		for _, tc := range []struct {
			name, want, mark string
			then             func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub
		}{
			{"重启后做完", "手册分三章", "DONE", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
				h = rebootHub(t, h, mac, cmd.SessionID)
				online(t, h)
				mac.answers(cmd, "手册分三章")
				return h
			}},
			{"飞书连上之前就做完了", "手册分三章", "DONE", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
				h = rebootHub(t, h, mac, cmd.SessionID)
				mac.answers(cmd, "手册分三章")
				online(t, h)
				return h
			}},
			{"重启打断了它", "执行结果未确认", "ERROR", func(t *testing.T, h *Hub, mac *stopDevice, _ protocol.DispatchCommandParams) *Hub {
				h = rebootHub(t, h, mac)
				online(t, h)
				return h
			}},
			{"回答存下了还没送到就重启", "手册分三章", "DONE", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
				mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "手册分三章"}))
				h = rebootHub(t, h, mac, cmd.SessionID)
				mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
				online(t, h)
				return h
			}},
			{"回答存下了，重启后才断", "手册分三章", "ERROR", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
				mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "手册分三章"}))
				h = rebootHub(t, h, mac, cmd.SessionID)
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "助手没做完就断了"}))
				online(t, h)
				return h
			}},
		} {
			t.Run(tc.name+map[bool]string{true: "，显示过程", false: "，只回结果"}[shows], func(t *testing.T) {
				h, mac, mock, _ := ownerPhone(t)
				showProcess(t, h, shows)
				tellFeishu(t, h, "om_a", "整理值班手册")
				cmd := mac.dispatched(1)
				waitForCondition(t, 3*time.Second, func() bool { return keepsMark(t, h, "om_a") && (!shows || keepsCard(t, h, "om_a")) }, "the work to show")
				h = tc.then(t, h, mac, cmd)
				waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_a") == tc.mark }, "the message to be settled, it has "+mock.mark("om_a"))
				if tc.mark == "ERROR" && tc.want == "执行结果未确认" {
					for _, fact := range []string{"设备重新连上时，这一轮已经中断", "不会自动重做"} {
						if !strings.Contains(mock.under("om_a"), fact) {
							t.Errorf("missing %s in %s", fact, mock.under("om_a"))
						}
					}
				}
				if n := timesTold(mock, tc.want); n != 1 {
					t.Errorf("told %d times", n)
				}
				if shows && !strings.Contains(mock.shows("card_ck_1"), tc.want) {
					t.Errorf("the card still says: %s", mock.shows("card_ck_1"))
				}
				if n := cardsUnder(mock, "om_a"); n != 1 {
					t.Errorf("%d cards under the message", n)
				}
			})
		}
	}
}

// The Hub may be told to stop while Feishu is taking in a mark or a card. The next
// one has to know of it, or the message would say "in progress" for good.
func TestFeishuRestartWhileItIsBeingTold(t *testing.T) {
	for what, shows := range map[string]bool{"/reactions": false, "/reply": true} {
		t.Run(what, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			showProcess(t, h, shows)
			mock.mu.Lock()
			mock.slow = what
			mock.mu.Unlock()
			tellFeishu(t, h, "om_a", "整理值班手册")
			cmd := mac.dispatched(1)
			waitForCondition(t, 3*time.Second, func() bool { return mock.countPathContains("/messages/om_a"+what, http.MethodPost) == 1 }, "Feishu to be told")
			h = rebootHub(t, h, mac, cmd.SessionID)
			mac.answers(cmd, "手册分三章")
			waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_a") == "DONE" }, "the message to be settled")
			if n, got := cardsUnder(mock, "om_a"), mock.under("om_a"); n != 1 || !strings.Contains(got, "手册分三章") {
				t.Errorf("%d cards under the message: %s", n, got)
			}
		})
	}
}

// What was said while the Hub started stands on the card at once, not only when the
// next words come.
func TestFeishuCardCatchesUpAfterARestart(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	tellFeishu(t, h, "om_a", "整理值班手册")
	cmd := mac.dispatched(1)
	waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the card")
	h = rebootHub(t, h, mac, cmd.SessionID)
	mac.says(cmd, "1", "手册分三章")
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
	waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(mock.under("om_a"), "手册分三章") }, "the words on the card")
}

// An answer that comes just when it is looked for is found with its id or not at
// all. A card that does not know the id takes it for another one and has it twice.
func TestAnAnswerIsFoundTogetherWithItsID(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", nil)
	mac.answers(mac.dispatched(1), "手册分三章")
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the answer")
	said, err := h.store.ListMessages(t.Context(), res.ThreadID, 5)
	if err != nil || len(said) != 2 {
		t.Fatalf("%+v %v", said, err)
	}
	done := make(chan error, 1)
	go func() {
		var err error
		for i := 0; i < 300 && err == nil; i++ { // it comes and goes
			_, err = h.store.Writer().Exec(`UPDATE messages SET recalled=1-recalled WHERE sender_type='assistant'`)
		}
		done <- err
	}()
	for {
		if id, text, _, _ := answerTo(t.Context(), h, said[0]); (id == "") != (text == "") {
			t.Fatalf("id %q goes with %q", id, text)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
	}
}

// A card may be too old to change. Then the answer comes as a new reply.
func TestFeishuAnswersAnewWhenTheOldCardIsLost(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	tellFeishu(t, h, "om_a", "整理值班手册")
	cmd := mac.dispatched(1)
	waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OnIt" && keepsCard(t, h, "om_a") }, "the work to show")
	mock.mu.Lock()
	mock.cardUpdateCode = 300317
	mock.mu.Unlock()
	h = rebootHub(t, h, mac, cmd.SessionID)
	mac.answers(cmd, "手册分三章")
	waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 }, "the answer")
	if cards, _ := mock.repliesTo("om_a"); len(cards) != 2 || !strings.Contains(cards[1], "手册分三章") || mock.mark("om_a") != "DONE" {
		t.Fatalf("%s %q", mock.mark("om_a"), cards)
	}
}

// oftenShown is ownerPhone with cards that are brought up to date without the
// usual pause of a few seconds, which these tests would only sit out.
func oftenShown(t *testing.T) (*Hub, *stopDevice, *mockFeishuOpenAPI) {
	t.Helper()
	h, mac, mock, _ := ownerPhone(t)
	h.feishuLive.tick = 50 * time.Millisecond
	return h, mac, mock
}

// Feishu is stopped when the Hub is, and when its settings are saved. Something may
// begin at that very moment.
func TestFeishuStopsWhileSomethingBegins(t *testing.T) {
	h, _, mock := feishuDesk(t)
	mock.mu.Lock()
	mock.slow = "/om_card"
	mock.mu.Unlock()
	apr := domain.Approval{ID: "apr_1", Status: domain.ApprovalApproved}
	ref := h.feishuLive.trackApproval(apr, h.getFeishuClient(t.Context()).(feishu.RichClient), feishu.ReplyTarget{OriginMessageID: "om_a", ChatType: "p2p"})
	ref.MessageID, ref.Busy = "om_card", false
	go h.feishuLive.OnApprovalResolved(t.Context(), apr, true, "web", "owner", "", false)
	time.Sleep(50 * time.Millisecond) // waiting for it would keep the two in order and hide the race
	h.feishuLive.Stop()
	waitForCondition(t, 3*time.Second, func() bool {
		ref.Mu.Lock()
		defer ref.Mu.Unlock()
		return mock.countPathContains("/om_card", http.MethodPatch) == 1 && !ref.Busy
	}, "what had begun to be through")
}

// Stop waits for what had begun. What begins while it waits is not part of that:
// counted along, it would keep the Hub from stopping, or bring it down.
func TestFeishuStopWaitsForWhatHadBegun(t *testing.T) {
	h, _, _ := feishuDesk(t)
	m := h.feishuLive
	first, second, stopping, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.background(func() { <-first })
	m.mu.Lock()
	m.turns = append(m.turns, &feishuLiveTurn{cancel: func() { close(stopping) }})
	m.mu.Unlock()
	go func() {
		m.Stop()
		close(stopped)
	}()
	<-stopping
	m.background(func() { <-second })
	select {
	case <-stopped:
		t.Error("it did not wait for what had begun")
	case <-time.After(50 * time.Millisecond):
	}
	close(first)
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Error("it waits for what began after it")
	}
	close(second)
	m.mu.Lock()
	m.turns = nil
	m.mu.Unlock()
}

// What had not begun when Feishu was stopped is left to the next process. Begun all
// the same, it can be cut off halfway, and then nobody knows the number of the card.
func TestFeishuBeginsNothingOnceItIsStopped(t *testing.T) {
	h, _, mock := feishuDesk(t)
	client := h.getFeishuClient(t.Context()).(feishu.RichClient)
	turn := h.feishuLive.newTurn(t.Context(), client, SendResult{ThreadID: "thr_1", SessionID: "ses_1"}, feishu.ReplyTarget{OriginMessageID: "om_a"}, true, "")
	turn.cancel()
	h.feishuLive.runTurn(turn)
	if marks, cards := mock.countPathContains("/reactions", http.MethodPost), mock.countPathContains("/reply", http.MethodPost); marks+cards != 0 {
		t.Errorf("%d marks and %d cards were begun", marks, cards)
	}
}

// The device may ask while the mark for "in progress" is on its way. That one is
// out of date by then and must not take the place of the request.
func TestFeishuKeepsTheMarkOfARequest(t *testing.T) {
	for name, approved := range map[string]bool{"approved": true, "declined, and the work goes on another way": false} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock := oftenShown(t)
			marks := h.feishuLive.reactions.Slot("om_a")
			marks.Gate <- struct{}{} // Feishu takes its time with the one before
			tellFeishu(t, h, "om_a", "整理值班手册")
			cmd := mac.dispatched(1)
			place := func() string {
				card := h.feishuLive.findTurn("", cmd.SessionID)
				card.mu.Lock()
				defer card.mu.Unlock()
				return card.where
			}
			waitForCondition(t, 3*time.Second, func() bool { return place() == "正在执行" }, "the turn to run")
			mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "command_id": cmd.CommandID, "payload": `{"command":"git push"}`})
			<-marks.Gate
			waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "Alarm" }, "the request")
			for _, c := range mock.snapshotCalls() {
				if strings.Contains(c.Path, "/reactions") && strings.Contains(c.Body, "OnIt") {
					t.Errorf("it was marked as in progress while it waited for the owner")
				}
			}
			if w := webCall(t, h, "POST", "/api/v1/approvals/apr_1/resolve", map[string]any{"approved": approved}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the work to go on")
		})
	}
}

// requestShown waits for the card of a request. From then on an answer changes it by itself.
func requestShown(t *testing.T, h *Hub, id domain.ApprovalID) (message string) {
	t.Helper()
	waitForCondition(t, 3*time.Second, func() bool {
		h.feishuLive.mu.Lock()
		ref := h.feishuLive.approvals[id]
		h.feishuLive.mu.Unlock()
		if ref == nil {
			return false
		}
		ref.Mu.Lock()
		defer ref.Mu.Unlock()
		message = ref.MessageID
		return message != "" && !ref.Busy
	}, "the request "+string(id))
	return message
}

// tellsFeishu returns what waits for all that is begun from here on. The turn itself goes on.
func tellsFeishu(h *Hub) (told func()) {
	swap := func(to *sync.WaitGroup) (was *sync.WaitGroup) {
		h.feishuLive.mu.Lock()
		defer h.feishuLive.mu.Unlock()
		was, h.feishuLive.wg = h.feishuLive.wg, to
		return was
	}
	turn := swap(new(sync.WaitGroup))
	return func() {
		swap(new(sync.WaitGroup)).Wait() // nothing is added any more to what is waited for
		swap(turn).Wait()                // and what that began in turn
	}
}

// The mark for "in progress" follows the card that shows the answer. By then the
// owner may be asked for something else, or the work may be over.
func TestFeishuMarksAnApprovedStepOnlyWhileTheWorkGoesOn(t *testing.T) {
	type act func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams)
	ask := func(mac *stopDevice, cmd protocol.DispatchCommandParams, id string) {
		mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": id, "command_id": cmd.CommandID, "payload": `{"command":"git push"}`})
	}
	asksAgain := func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
		ask(mac, cmd, "apr_2")
	}
	for _, tc := range []struct {
		name          string
		before, after act
		want          string
	}{
		{name: "nothing else", want: "OnIt"},
		{name: "asks for the next step", after: asksAgain, want: "Alarm"},
		{name: "had asked for both at once", before: asksAgain, want: "Alarm"},
		{name: "a tool of Alex asks, which no turn waits for", before: func(t *testing.T, h *Hub, _ *stopDevice, cmd protocol.DispatchCommandParams) {
			if _, err := h.store.CreateApproval(t.Context(), domain.Approval{ID: "ask_1", SessionID: cmd.SessionID, ThreadID: cmd.ThreadID, NodeID: "nod_mac", Kind: domain.ApprovalToolPerm}); err != nil {
				t.Fatal(err)
			}
		}, want: "OnIt"},
		{name: "is done", after: func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.answers(cmd, "手册分三章")
		}, want: "DONE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			tellFeishu(t, h, "om_a", "整理值班手册")
			cmd := mac.dispatched(1)
			ask(mac, cmd, "apr_1")
			if tc.before != nil {
				tc.before(t, h, mac, cmd)
			}
			if tc.before != nil && tc.want == "Alarm" {
				requestShown(t, h, "apr_2")
			}
			card, shown := requestShown(t, h, "apr_1"), make(chan struct{})
			show := sync.OnceFunc(func() { close(shown) })
			t.Cleanup(show)
			mock.mu.Lock()
			mock.slow, mock.until = "/"+card, shown
			mock.mu.Unlock()
			told := tellsFeishu(h)
			if w := webCall(t, h, "POST", "/api/v1/approvals/apr_1/resolve", map[string]any{"approved": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			waitForCondition(t, 3*time.Second, func() bool { return mock.countPathContains("/"+card, http.MethodPatch) == 1 }, "the card to be changed")
			if tc.after != nil {
				tc.after(t, h, mac, cmd)
				if tc.want == "Alarm" {
					requestShown(t, h, "apr_2")
				}
				waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == tc.want }, "what came next")
			}
			show()
			told()
			if got := mock.mark("om_a"); got != tc.want {
				t.Errorf("marked %q, want %q", got, tc.want)
			}
		})
	}
}

// The last answer takes "waiting for you" off the message, also when it is a no:
// the work was marked as in progress before, and nothing else would say so again.
func TestFeishuGoesOnAfterTheLastAnswer(t *testing.T) {
	for name, answers := range map[string][]bool{
		"refused":                {false},
		"approved, then refused": {true, false},
		"refused, then approved": {false, true},
		"never answered":         nil,
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			tellFeishu(t, h, "om_a", "整理值班手册")
			cmd := mac.dispatched(1)
			waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the work to begin")
			for i := range max(len(answers), 1) {
				id := fmt.Sprintf("apr_%d", i)
				mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": id, "command_id": cmd.CommandID, "payload": `{"command":"git push"}`})
				requestShown(t, h, domain.ApprovalID(id))
			}
			for i, approved := range answers {
				if got := mock.mark("om_a"); got != "Alarm" {
					t.Fatalf("marked %q with %d answers to come", got, len(answers)-i)
				}
				told := tellsFeishu(h)
				if w := webCall(t, h, "POST", fmt.Sprintf("/api/v1/approvals/apr_%d/resolve", i), map[string]any{"approved": approved}, nil); w.Code != 200 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				told()
			}
			if got := mock.mark("om_a"); answers != nil && got != "OnIt" {
				t.Errorf("all is answered, and the message is marked %q", got)
			}
			told := tellsFeishu(h)
			mac.answers(cmd, "手册分三章")
			waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the work to be done")
			told()
			if got := mock.mark("om_a"); got != "DONE" {
				t.Errorf("done, and the message is marked %q", got)
			}
		})
	}
}

// Claude answered and then ran out of quota, and the card takes no more. The new
// one has the answer and says why there is no more to it.
func TestFeishuSaysWhyWhenTheOldCardIsLost(t *testing.T) {
	const answer = "手册改好了：第一章重写，第二章补了表。"
	h, mac, mock, _ := ownerPhone(t)
	tellFeishu(t, h, "om_a", "整理值班手册")
	cmd := mac.dispatched(1)
	waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OnIt" && keepsCard(t, h, "om_a") }, "the work to show")
	mock.mu.Lock()
	mock.cardUpdateCode = 300317
	mock.mu.Unlock()
	mac.event(cmd.SessionID, protocol.EventAssistantDelta, ending(cmd, map[string]any{"text": answer}))
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": answer}))
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_a") == "ERROR" }, "the end")
	cards, _ := mock.repliesTo("om_a")
	if len(cards) != 2 {
		t.Fatalf("%q", cards)
	}
	if got := "\n" + cardWords(cards[1]) + "\n"; strings.Count(got, "\n"+answer+"\n") != 1 || !strings.Contains(got, "没做完：模型限流") {
		t.Errorf("the new card says%s", got)
	}
}

// A message is answered by its own turn. What another one of the conversation
// says in the meantime does not get under it.
func TestFeishuShowsNoAnswerOfAnotherTurn(t *testing.T) {
	const other = "另外那一轮的回答"
	online := func(t *testing.T, h *Hub) {
		h.StartOutboxWorker(t.Context())
		t.Cleanup(h.StopOutboxWorker)
	}
	broken := map[string]any{"error_class": domain.ErrProtocol, "message": "boom"}
	for _, shows := range []bool{true, false} {
		process := map[bool]string{true: ", process shown"}[shows]
		// The device was away, and the owner went on at another one. The answer of the
		// first turn comes in while a later one is at work.
		t.Run("a late one"+process, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			showProcess(t, h, shows)
			res := tellFeishu(t, h, "om_a", "整理值班手册")
			first := mac.dispatched(1)
			mac.works(first, "cli-1")
			laptop := newStopDevice(t, h, "laptop")
			mac.drop()
			tell(t, h, res.ThreadID, "接着整理", map[string]any{"node": "laptop"})
			laptop.answers(laptop.dispatched(1), "整理好了")
			if last := tellFeishu(t, h, "om_b", "附录也看一下"); last.ThreadID != res.ThreadID {
				t.Fatalf("%+v", last)
			}
			last := laptop.dispatched(2)
			waitForCondition(t, 3*time.Second, func() bool { return keepsMark(t, h, "om_b") && (!shows || keepsCard(t, h, "om_b")) }, "the work to show")
			mac.connect()
			mac.answers(first, other)
			h = rebootHub(t, h, laptop, last.SessionID)
			online(t, h)
			if shows {
				laptop.event(last.SessionID, protocol.EventAssistantDelta, ending(last, map[string]any{"text": "我先看附录"}))
				waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_2"), "我先看附录") }, "the card to go on")
				if got := mock.under("om_b"); strings.Contains(got, other) {
					t.Errorf("while it is at work: %s", got)
				}
			}
			laptop.event(last.SessionID, protocol.EventSessionError, ending(last, broken))
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_b") == "ERROR" }, "the end")
			if got := mock.under("om_b"); strings.Contains(got, other) || !strings.Contains(got, "没做完") {
				t.Errorf("in the end: %s", got)
			}
		})
		// It broke off without an answer, and the next turn of the same session was
		// done before Feishu was there to hear of either.
		t.Run("the next one"+process, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			showProcess(t, h, shows)
			res := tellFeishu(t, h, "om_a", "整理值班手册")
			first := mac.dispatched(1)
			mac.works(first, "cli-1")
			waitForCondition(t, 3*time.Second, func() bool { return keepsMark(t, h, "om_a") && (!shows || keepsCard(t, h, "om_a")) }, "the work to show")
			h = rebootHub(t, h, mac, first.SessionID)
			mac.event(first.SessionID, protocol.EventSessionError, ending(first, broken))
			tell(t, h, res.ThreadID, "附录也看一下", nil)
			next := mac.dispatched(2)
			if next.SessionID != first.SessionID {
				t.Fatalf("it went on in %s", next.SessionID)
			}
			mac.answers(next, other)
			online(t, h)
			waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_a") == "ERROR" }, "the end")
			if got := mock.under("om_a"); strings.Contains(got, other) || !strings.Contains(got, "没做完") {
				t.Errorf("in the end: %s", got)
			}
		})
	}
}

// Work that waits for the owner across a restart goes on being shown once he
// has answered.
func TestFeishuGoesOnAfterAnApprovalAcrossARestart(t *testing.T) {
	h, mac, mock := oftenShown(t)
	tellFeishu(t, h, "om_a", "整理值班手册")
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "command_id": cmd.CommandID, "payload": `{"command":"git push"}`})
	waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "Alarm" }, "the request")
	h = rebootHub(t, h, mac, cmd.SessionID)
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
	time.Sleep(100 * time.Millisecond)
	if got := mock.mark("om_a"); got != "Alarm" {
		t.Fatalf("still waiting, but marked %q", got)
	}
	if w := webCall(t, h, "POST", "/api/v1/approvals/apr_1/resolve", map[string]any{"approved": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	waitForCondition(t, 8*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the work to go on")
	mac.answers(cmd, "手册分三章")
	waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
}

// keepsCard tells whether the Hub has noted which card shows the work, and
// keepsMark which reaction does. Only then can another Hub take them away.
func keepsCard(t *testing.T, h *Hub, id string) bool { return shownFor(t, h, id).Message != "" }
func keepsMark(t *testing.T, h *Hub, id string) bool { return shownFor(t, h, id).Reaction != "" }
func shownFor(t *testing.T, h *Hub, id string) feishu.Shown {
	t.Helper()
	var p OutboxPayload
	row, err := h.store.OutboxByKey(t.Context(), "feishu-reply-"+id)
	if err != nil || json.Unmarshal([]byte(row.PayloadJSON), &p) != nil {
		t.Fatal(row, err)
	}
	return p.Shown
}

func cardsUnder(m *mockFeishuOpenAPI, id string) int {
	cards, _ := m.repliesTo(id)
	return len(cards)
}

func showProcess(t *testing.T, h *Hub, on bool) {
	t.Helper()
	cfg := h.GetFeishuConfig(t.Context())
	cfg.ShowProcess = &on
	if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
}
