package hub

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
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
	waitForCondition(t, 5*time.Second, func() bool { // or Feishu refuses the request as well, and it arrives in the chat
		h.feishuLive.mu.Lock()
		ref := h.feishuLive.approvals["apr_1"]
		h.feishuLive.mu.Unlock()
		ref.Mu.Lock()
		defer ref.Mu.Unlock()
		return ref.MessageID != ""
	}, "the request to be there")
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

	_, button := stopOffered(t, h, mock, "om_a")
	resp := tap(t, h, "om_offer", button)
	if resp.Card == nil {
		t.Fatalf("%+v", resp)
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
	waitForCondition(t, 5*time.Second, func() bool { return title() == "再加一节排班" }, "the name to go")
	tellFeishu(t, h, "om_d", "发给我看看")
	if next := mac.dispatched(4); strings.Contains(next.LedgerBlock, "整理值班手册") {
		t.Fatalf("the next turn is told %s", next.LedgerBlock)
	}
	if told := mock.arrived(); slices.ContainsFunc(told, func(c string) bool { return strings.Contains(cardWords(c), "没有停") }) {
		t.Fatalf("nothing was running: %q", told)
	}
}

// onPhone is the album with the answers coming too.
func onPhone(t *testing.T) (*Hub, *stopDevice, *mockFeishuOpenAPI, *feishuWire) {
	t.Helper()
	h, mac, mock, conn := album(t, 20*time.Second)
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
	return h, mac, mock, conn
}

// told waits for something Alex says in the chat of its own accord.
func (m *mockFeishuOpenAPI) told(t *testing.T, words string) {
	t.Helper()
	waitForCondition(t, 5*time.Second, func() bool {
		return slices.ContainsFunc(m.arrived(), func(c string) bool { return strings.Contains(cardWords(c), words) })
	}, words)
}

// stopOffered waits for the card that offers to stop what was taken back, and returns
// its number and its button.
func stopOffered(t *testing.T, h *Hub, mock *mockFeishuOpenAPI, message string) (card string, button map[string]any) {
	t.Helper()
	var p OutboxPayload
	waitForCondition(t, 5*time.Second, func() bool {
		row, err := h.store.OutboxByKey(t.Context(), "feishu-recalled-"+message)
		return err == nil && json.Unmarshal([]byte(row.PayloadJSON), &p) == nil && p.Card != ""
	}, "the offer to stop")
	mock.told(t, "已经在做了")
	for _, b := range mock.buttons("interrupt") { // the card of the turn has one too
		if b["recalled"] == message {
			button = b
		}
	}
	return p.Card, button
}

// The offer to stop is about the sentence that was taken back. What was said after
// it, often the same thing put better, goes on.
func TestFeishuStopsOnlyWhatWasRecalled(t *testing.T) {
	begin := func(t *testing.T) (*Hub, *stopDevice, *mockFeishuOpenAPI, protocol.DispatchCommandParams, string, map[string]any) {
		h, mac, mock, conn := onPhone(t)
		conn.says(t, "om_a", "整理值班手册第二章")
		first := mac.taken(1)
		mac.works(first, "cli-1")
		takeBackInFeishu(t, conn, "om_a")
		card, button := stopOffered(t, h, mock, "om_a")
		if to, ok := feishuRoute(t.Context(), h, first.ThreadID); !ok || to.OwnerScope == "" { // the offer does not know whom it is for
			t.Errorf("what comes up later goes to %+v", to)
		}
		conn.says(t, "om_b", "整理值班手册第三章")
		waitForCondition(t, 5*time.Second, func() bool { return len(waitingIn(t, h, first.ThreadID)) == 1 }, "the next to wait")
		return h, mac, mock, first, card, button
	}
	t.Run("那句做完了", func(t *testing.T) {
		h, mac, mock, first, card, button := begin(t)
		mac.answers(first, "第二章写好了")
		mac.works(mac.taken(2), "cli-1")
		waitForCondition(t, 5*time.Second, func() bool { return len(mock.rewritten()[card]) == 1 }, "the card to say so")
		if now := mock.rewritten()[card][0]; !strings.Contains(now, "那句已经做完。") || strings.Contains(now, "停下") {
			t.Fatalf("%s", now)
		}
		resp := tap(t, h, card, button) // the phone may show the old one
		if raw, _ := json.Marshal(resp.Card.Data); !strings.Contains(string(raw), "那句已经做完。") || strings.Contains(string(raw), "callback") {
			t.Errorf("%s", raw)
		}
		if n := mac.count(protocol.MethodInterruptTurn); n != 0 {
			t.Fatal("stopped what was said after it")
		}
	})
	t.Run("那句没做成", func(t *testing.T) {
		_, mac, mock, first, card, _ := begin(t)
		mac.fails(first, domain.ErrorClass("other"), "boom")
		waitForCondition(t, 5*time.Second, func() bool { return len(mock.rewritten()[card]) == 1 }, "the card to say so")
		if now := mock.rewritten()[card][0]; !strings.Contains(now, "那句没有做完，已经停了。") {
			t.Fatalf("%s", now)
		}
	})
	t.Run("那句还在做", func(t *testing.T) {
		h, mac, mock, first, card, button := begin(t)
		if got := tap(t, h, card, button).Toast.Content; !strings.HasSuffix(got, "正在停止。") {
			t.Errorf("%q", got)
		}
		if at := mac.stopped(1); at.SessionID != first.SessionID {
			t.Fatalf("%+v", at)
		}
		mac.killed(first)
		next := mac.taken(2)
		if !strings.HasPrefix(next.UserPrompt, "整理值班手册第三章") {
			t.Fatalf("%q", next.UserPrompt)
		}
		mac.answers(next, "第三章写好了")
		waitForCondition(t, 8*time.Second, func() bool { return mock.mark("om_b") == "DONE" && len(mock.rewritten()[card]) == 1 }, "the answer")
		if now := mock.rewritten()[card][0]; !strings.Contains(now, "已停止。") {
			t.Fatalf("%s", now)
		}
		if n := mac.count(protocol.MethodInterruptTurn); n != 1 || len(waitingIn(t, h, first.ThreadID)) != 0 {
			t.Fatalf("%d stops, %+v", n, waitingIn(t, h, first.ThreadID))
		}
	})
}

// It waits for a free place, and no executor has seen it.
func TestFeishuRecallTakesASentenceOutOfTheQueue(t *testing.T) {
	eachView(t, func(t *testing.T, shows bool) {
		h, mac, mock, conn := onPhone(t)
		showProcess(t, h, shows)
		oneAtATime(t, h)
		chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
		first := mac.taken(1)
		conn.says(t, "om_a", "/new 把工资表发给全员")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "OneSecond" }, "it to queue")
		takeBackInFeishu(t, conn, "om_a")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "" }, "its mark to come off")
		if shows {
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_a"), "这句已经撤回，不会再发。") }, "its card to say so")
		} else {
			mock.told(t, "这句已经撤回，不会再发。")
		}
		if list := mock.arrived(); len(list) != map[bool]int{true: 0, false: 1}[shows] {
			t.Errorf("he reads %q", list)
		}
		conn.says(t, "om_b", "核对一下排班") // the queue goes on without it
		mac.answers(first, "核对完了")
		next := mac.taken(2)
		if !strings.HasPrefix(next.UserPrompt, "核对一下排班") || strings.Contains(next.LedgerBlock, "工资表") {
			t.Fatalf("%q after %s", next.UserPrompt, next.LedgerBlock)
		}
		mac.answers(next, "没有问题")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_b") == "DONE" }, "the answer")
	})
}

// Of two that wait for a free place together, the other one still goes.
func TestFeishuRecallTakesOneOfTwoOutOfTheQueue(t *testing.T) {
	d := newRefusedDesk(t, true, false).begins()
	oneAtATime(t, d.h)
	first := d.mac.taken(1)
	d.says("om_b", "把标题改短")
	d.says("om_c", "再加一章")
	other := chat(t, d.h, "核对发布清单", map[string]string{"harness": "cc"})
	d.mac.answers(first, "手册分三章")
	busy := d.mac.taken(2)
	if busy.ThreadID != other.ThreadID {
		t.Fatalf("wrong fixture: %q went first", busy.UserPrompt)
	}
	waitForCondition(t, 5*time.Second, func() bool { return d.mock.mark("om_b") == "OneSecond" }, "the first message to queue")
	d.reads("om_c", "DONE", "等它做完就发")
	if _, err := d.h.HandleFeishuRecall(t.Context(), "om_b"); err != nil {
		t.Fatal(err)
	}
	d.mac.answers(busy, "核对完了")
	cmd := d.mac.taken(3)
	if !strings.HasPrefix(cmd.UserPrompt, "再加一章") || strings.Contains(cmd.UserPrompt, "把标题改短") {
		t.Fatalf("%q", cmd.UserPrompt)
	}
	d.mac.answers(cmd, "加好了")
	d.reads("om_c", "DONE", "加好了")
	d.goesOnAfter(3)
}

// A picture that was taken back does not go out any more, wherever the sentence is
// that it was sent with.
func TestFeishuRecallTakesThePictureOffItsSentence(t *testing.T) {
	const words = "这张图说的是什么"
	shown := func(t *testing.T, mock *mockFeishuOpenAPI, conn *feishuWire, anew ...string) {
		t.Helper()
		conn.shows(t, "om_p1")
		waitForCondition(t, 2*time.Second, func() bool { return mock.mark("om_p1") == "OnIt" }, "the mark")
		conn.says(t, "om_say", strings.Join(append(anew, words), " "))
	}
	alone := func(t *testing.T, cmd protocol.DispatchCommandParams) {
		t.Helper()
		if !strings.HasPrefix(cmd.UserPrompt, words) || len(cmd.Attachments) != 0 {
			t.Fatalf("%q with %d pictures", cmd.UserPrompt, len(cmd.Attachments))
		}
	}
	t.Run("等前一轮", func(t *testing.T) {
		h, mac, mock, conn := onPhone(t)
		conn.says(t, "om_a", "整理值班手册")
		first := mac.taken(1)
		shown(t, mock, conn)
		waitForCondition(t, 5*time.Second, func() bool { return len(waitingIn(t, h, first.ThreadID)) == 1 }, "it to wait")
		takeBackInFeishu(t, conn, "om_p1")
		mac.answers(first, "手册分三章")
		alone(t, mac.taken(2))
	})
	t.Run("排队", func(t *testing.T) {
		h, mac, mock, conn := onPhone(t)
		oneAtATime(t, h)
		chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
		first := mac.taken(1)
		shown(t, mock, conn, "/new")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_say") == "OneSecond" }, "it to queue")
		takeBackInFeishu(t, conn, "om_p1")
		mac.answers(first, "核对完了")
		cmd := mac.taken(2)
		alone(t, cmd)
		mac.answers(cmd, "看不到图")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_say") == "DONE" }, "the answer")
	})
	for name, begins := range map[string]bool{"Alex 正在反问": false, "已经在做": true} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, conn := onPhone(t)
			if !begins {
				d := sorted(t, h)
				chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
				chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
				mac.taken(2)
				d.says(decide.Unclear, "", 1)
			}
			shown(t, mock, conn)
			if begins {
				mac.works(mac.taken(1), "cli-1")
			} else {
				waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_say") == "Alarm" }, "the question")
			}
			takeBackInFeishu(t, conn, "om_p1")
			mock.told(t, "没撤成：它和别的话一起交上去了。要停就说「停」。")
			for _, b := range mock.buttons("interrupt") {
				if b["recalled"] != nil {
					t.Errorf("offers to stop %+v", b)
				}
			}
		})
	}
}

// It is one of several in a turn that goes on. What the others mean without it, Alex
// cannot tell: it stops nothing and says so.
func TestFeishuRecallOfAPartStopsNothing(t *testing.T) {
	d := newRefusedDesk(t, true, false, "fake").begins()
	first := d.mac.taken(1)
	d.says("om_b", "把标题改短")
	held := d.says("om_c", "再加一章")
	d.mac.answers(first, "手册分三章")
	both := d.mac.taken(2)
	d.mac.works(both, "cli-1")
	mustSteer(t, d.h, held)
	if _, err := d.h.HandleFeishuRecall(t.Context(), "om_b"); err != nil {
		t.Fatal(err)
	}
	d.mock.told(t, "没撤成：它和别的话一起交上去了。要停就说「停」。")
	d.mac.answers(both, "改好了，也加好了")
	d.reads("om_c", "DONE", "改好了，也加好了")
	if n := d.mac.count(protocol.MethodInterruptTurn); n != 0 {
		t.Fatal("stopped what he did not ask to stop")
	}
}

// Once everything in a turn is taken back, "停下" stops it, and none of that goes out
// again, whichever was taken back last.
func TestFeishuStopsATurnWhoseWordsAreAllRecalled(t *testing.T) {
	begin := map[string]func(t *testing.T, h *Hub, mac *stopDevice, mock *mockFeishuOpenAPI, conn *feishuWire) protocol.DispatchCommandParams{
		"先排队后插话": func(t *testing.T, h *Hub, mac *stopDevice, _ *mockFeishuOpenAPI, conn *feishuWire) protocol.DispatchCommandParams {
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
				t.Fatal(w.Body)
			}
			conn.says(t, "om_a", "整理值班手册")
			first := mac.taken(1)
			mac.works(first, "cli-1")
			for i, id := range []string{"om_1", "om_2"} {
				conn.says(t, id, []string{"把标题改短", "写好发给全员"}[i])
				waitForCondition(t, 5*time.Second, func() bool { return len(waitingIn(t, h, first.ThreadID)) == i+1 }, "it to wait")
			}
			mac.answers(first, "手册分三章")
			second := mac.taken(2)
			mac.works(second, "cli-1")
			waitForCondition(t, 5*time.Second, func() bool { return len(waitingIn(t, h, first.ThreadID)) == 1 }, "the first sentence to start")
			if err := sayNow(t.Context(), h, waitingIn(t, h, first.ThreadID)[0].ID, webOwner); err != nil {
				t.Fatal(err)
			}
			return second
		},
		"后一句补进前一句": func(t *testing.T, h *Hub, mac *stopDevice, _ *mockFeishuOpenAPI, conn *feishuWire) protocol.DispatchCommandParams {
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
				t.Fatal(w.Body)
			}
			conn.says(t, "om_1", "整理值班手册")
			first := mac.taken(1)
			mac.works(first, "cli-1")
			waitForCondition(t, 5*time.Second, func() bool {
				sess, err := h.store.GetSession(t.Context(), first.SessionID)
				return err == nil && sess.Status == domain.SessionRunning
			}, "it to run")
			conn.says(t, "om_2", "写好发给全员")
			waitForCondition(t, 5*time.Second, func() bool { return len(waitingIn(t, h, first.ThreadID)) == 1 }, "it to wait")
			if err := sayNow(t.Context(), h, waitingIn(t, h, first.ThreadID)[0].ID, webOwner); err != nil {
				t.Fatal(err)
			}
			waitForCondition(t, 5*time.Second, func() bool {
				f, err := h.store.FollowupBy(t.Context(), "", "om_2")
				return err == nil && f.Status == store.FollowupSent
			}, "it to be added")
			return first
		},
		"图和字": func(t *testing.T, _ *Hub, mac *stopDevice, mock *mockFeishuOpenAPI, conn *feishuWire) protocol.DispatchCommandParams {
			conn.shows(t, "om_1")
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_1") == "OnIt" }, "the mark")
			conn.says(t, "om_2", "这张图说的是什么")
			return mac.taken(1)
		},
	}
	for name, words := range begin {
		for _, order := range [][]string{{"om_1", "om_2"}, {"om_2", "om_1"}} {
			t.Run(name+"，最后撤回 "+order[1], func(t *testing.T) {
				h, mac, mock, conn := onPhone(t)
				cmd := words(t, h, mac, mock, conn)
				mac.works(cmd, "cli-1")
				turns := len(mac.begun())
				takeBackInFeishu(t, conn, order[0])
				waitForCondition(t, 5*time.Second, func() bool { return len(mock.arrived()) == 1 }, "a word about the first")
				takeBackInFeishu(t, conn, order[1])
				card, button := stopOffered(t, h, mock, order[1])
				if got := tap(t, h, card, button).Toast.Content; got != "正在停止。" {
					t.Errorf("%q", got)
				}
				mac.stopped(1)
				mac.killed(cmd)
				waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), cmd.ThreadID) }, "it to stop")
				flushAll(t, h)
				time.Sleep(100 * time.Millisecond)
				if all := mac.begun(); len(all) != turns {
					t.Fatalf("sent %q again", all[turns].UserPrompt)
				}
			})
		}
	}
}

// Called after nothing but a time, a conversation takes its name from what is said
// next. Feishu has "撤回并重新编辑" for just that.
func TestAConversationIsCalledByWhatIsSaidNext(t *testing.T) {
	h, mac, mock, conn := onPhone(t)
	title := func(tid domain.ThreadID) string {
		th, err := h.store.GetThread(t.Context(), tid)
		if err != nil {
			t.Fatal(err)
		}
		return th.Title
	}
	conn.says(t, "om_a", "整理值班手册第二章")
	first := mac.taken(1)
	mac.works(first, "cli-1")
	takeBackInFeishu(t, conn, "om_a") // Alex may be at the last of taking it in, and settles this after that
	waitForCondition(t, 5*time.Second, func() bool { return strings.HasPrefix(title(first.ThreadID), "已撤回 · ") }, "the name to go")
	conn.says(t, "om_b", "整理值班手册第三章")
	waitForCondition(t, 5*time.Second, func() bool { return title(first.ThreadID) == "整理值班手册第三章" }, "the name, although the sentence has to wait")
	mac.answers(first, "第二章写好了")
	mac.answers(mac.taken(2), "第三章写好了")
	waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_b") == "DONE" }, "the answer")
	conn.says(t, "om_c", "再加一节交接")
	mac.answers(mac.taken(3), "加好了")
	waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_c") == "DONE" }, "the answer")
	if got := title(first.ThreadID); got != "整理值班手册第三章" {
		t.Fatalf("called %q", got)
	}
	// "/stop" is no name.
	res := tellFeishu(t, h, "om_d", "/new 查一下机票")
	mac.works(mac.taken(4), "cli-2")
	tellFeishu(t, h, "om_s", "/stop")
	mac.stopped(1)
	mac.killed(mac.taken(4))
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "it to stop")
	takeBackInFeishu(t, conn, "om_d")
	waitForCondition(t, 5*time.Second, func() bool { return strings.HasPrefix(title(res.ThreadID), "已撤回 · ") }, "the name to go")
}

// Alex said at once that it would send the sentence later, or asked what it was
// about. Neither may stand there once it is not true any more.
func TestFeishuTakesBackThatASentenceWaits(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(d *refusedDesk)
		now    string
	}{
		"撤回": {func(d *refusedDesk) {
			if _, err := d.h.HandleFeishuRecall(d.Context(), "om_b"); err != nil {
				d.Fatal(err)
			}
		}, "这句已经撤回，不会再发。"},
		"在网页上删掉": {func(d *refusedDesk) { d.followup("DELETE", "") }, "这句已经在网页上删掉，不会再发。"},
		"在网页上另开": {func(d *refusedDesk) { d.followup("POST", "/apart") }, "这句在网页上另开了一条对话，结果在那边。"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newRefusedDesk(t, false, false).begins()
			d.mac.taken(1)
			d.says("om_b", "把标题改短")
			d.reads("om_b", "DONE", "等它做完就发")
			card := shownFor(t, d.h, "om_b").Message
			if card == "" {
				row, _ := d.h.store.OutboxByKey(t.Context(), "feishu-reply-om_b")
				var p OutboxPayload
				_ = json.Unmarshal([]byte(row.PayloadJSON), &p)
				card = p.Card
			}
			tc.change(d)
			waitForCondition(t, 5*time.Second, func() bool { return len(d.mock.rewritten()[card]) == 1 }, "the words to change")
			if now := d.mock.rewritten()[card][0]; !strings.Contains(now, tc.now) || strings.Contains(now, "等它做完就发") {
				t.Fatalf("%s", now)
			}
		})
	}
	t.Run("撤回 Alex 正在反问的", func(t *testing.T) {
		h, mac, mock, conn := onPhone(t)
		d := sorted(t, h)
		conn.says(t, "om_a", "整理值班手册")
		mac.rest(1)
		d.says(decide.Say, "整理值班手册", 0.5)
		conn.says(t, "om_vague", "再加一节交接")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_vague") == "Alarm" }, "the question")
		takeBackInFeishu(t, conn, "om_vague")
		waitForCondition(t, 5*time.Second, func() bool { return len(mock.rewritten()) == 1 }, "the question to go")
		for _, now := range mock.rewritten() {
			if !strings.Contains(now[0], "这句已经撤回，不会再发。") || strings.Contains(now[0], "route") {
				t.Fatalf("%s", now)
			}
		}
	})
}
