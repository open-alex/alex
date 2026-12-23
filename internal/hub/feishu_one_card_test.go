package hub

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// refusedDesk is a conversation from Feishu whose device can turn sentences away.
type refusedDesk struct {
	*testing.T
	h      *Hub
	mac    *stopDevice
	mock   *mockFeishuOpenAPI
	thread domain.ThreadID
}

func newRefusedDesk(t *testing.T, shows, busy bool) *refusedDesk {
	t.Helper()
	h, mac, mock, _ := ownerPhone(t)
	showProcess(t, h, shows)
	// Said anywhere but in Feishu, a sentence would have to begin a new session.
	if w := webCall(t, h, "PUT", "/api/v1/settings/instructions", map[string]any{"revision": 0, "markdown": "回答尽量短", "feishu": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	d := &refusedDesk{T: t, h: h, mac: mac, mock: mock}
	d.busy(busy)
	d.thread = tellFeishu(t, h, "om_a", "整理值班手册").ThreadID
	return d
}

func (d *refusedDesk) busy(on bool) {
	d.mac.mu.Lock()
	defer d.mac.mu.Unlock()
	if d.mac.full = nil; on {
		d.mac.full = &protocol.WireError{Code: protocol.CodeBusy, Message: "session busy or node stopping"}
	}
}

func (d *refusedDesk) says(id, text string) { tellFeishu(d.T, d.h, id, text+" #"+string(d.thread)) }

func (d *refusedDesk) row(id string) domain.OutboxID {
	d.Helper()
	row, err := d.h.store.OutboxByKey(d.Context(), "feishu-reply-"+id)
	if err != nil {
		d.Fatal(id, err)
	}
	return row.ID
}

func (d *refusedDesk) waits(id string) {
	d.Helper()
	waitForCondition(d.T, 5*time.Second, func() bool {
		return d.h.feishuLive.holds(d.row(id)) && len(waitingIn(d.T, d.h, d.thread)) > 0
	}, id+" to wait with its card")
}

// turnedAway lets om_b wait behind om_a, and the device then turns it away.
func (d *refusedDesk) turnedAway() {
	d.Helper()
	first := d.mac.dispatched(1)
	d.says("om_b", "把标题改短")
	d.busy(true)
	d.mac.answers(first, "手册分三章")
	d.mac.dispatched(2)
	d.waits("om_b")
}

func (d *refusedDesk) followup(method, then string) {
	d.Helper()
	if w := webCall(d.T, d.h, method, "/api/v1/followups/"+waitingIn(d.T, d.h, d.thread)[0].ID+then, nil, nil); w.Code != 200 {
		d.Fatalf("%d %s", w.Code, w.Body)
	}
}

func (d *refusedDesk) deleted(id string) {
	d.Helper()
	d.followup("DELETE", "")
	d.reads(id, "", "已经在网页上删掉")
	if strings.Contains(d.mock.under(id), "重试") {
		d.Errorf("offers to try something else again:\n%s", d.mock.under(id))
	}
	d.busy(false)
}

func (d *refusedDesk) reads(id, mark, words string) {
	d.Helper()
	for range 100 {
		if d.mock.mark(id) == mark && strings.Contains(d.mock.under(id), words) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	d.Fatalf("%s is marked %q and reads:\n%s", id, d.mock.mark(id), d.mock.under(id))
}

// goesOnAfter says something else after so many turns, and finds it answered and
// every card closed.
func (d *refusedDesk) goesOnAfter(turns int) {
	d.Helper()
	d.says("om_z", "查一下排班")
	last := d.mac.dispatched(turns + 1)
	if !strings.HasPrefix(last.UserPrompt, "查一下排班") {
		d.Fatalf("wrong fixture: %q", last.UserPrompt)
	}
	d.mac.answers(last, "今天是老王")
	d.reads("om_z", "DONE", "今天是老王")
	waitForCondition(d.T, 3*time.Second, func() bool {
		d.h.feishuLive.mu.Lock()
		defer d.h.feishuLive.mu.Unlock()
		return len(d.h.feishuLive.turns) == 0
	}, "every card to be closed")
}

// A device may turn a sentence away, and Alex sends it again. The message in
// Feishu has one card all the while. One left open would take the answer to what
// is said next.
func TestAFeishuSentenceKeepsItsCardUntilItIsAnswered(t *testing.T) {
	for name, goes := range map[string]func(d *refusedDesk) (turns int){
		"the first sentence": func(d *refusedDesk) int {
			d.mac.dispatched(1)
			d.waits("om_a")
			d.busy(false)
			flushAll(d.T, d.h)
			d.mac.answers(d.mac.dispatched(2), "手册分三章")
			d.reads("om_a", "DONE", "手册分三章")
			if n := cardsUnder(d.mock, "om_a"); n != 1 {
				d.Errorf("%d cards under om_a", n)
			}
			return 2
		},
		"the first sentence, deleted on the page": func(d *refusedDesk) int {
			d.mac.dispatched(1)
			d.waits("om_a")
			d.deleted("om_a")
			return 1
		},
		"one that waited": func(d *refusedDesk) int {
			d.turnedAway()
			d.busy(false)
			flushAll(d.T, d.h)
			d.mac.answers(d.mac.dispatched(3), "标题改短了")
			d.reads("om_b", "DONE", "标题改短了")
			if n := cardsUnder(d.mock, "om_b"); n != 2 { // the first says that it waits
				d.Errorf("%d cards under om_b", n)
			}
			return 3
		},
		"one that goes into a new session": func(d *refusedDesk) int {
			d.turnedAway()
			old := d.mac.dispatched(2).SessionID
			if err := d.h.store.SetSystemState(d.Context(), noResumeKey(old), "原来的会话打不开了"); err != nil {
				d.Fatal(err)
			}
			d.busy(false)
			flushAll(d.T, d.h)
			next := d.mac.dispatched(3)
			if next.SessionID == old {
				d.Fatal("wrong fixture: the same session")
			}
			d.mac.answers(next, "标题改短了")
			d.reads("om_b", "DONE", "标题改短了")
			return 3
		},
		"two that go out together": func(d *refusedDesk) int {
			d.turnedAway()
			d.says("om_c", "再加一章")
			d.mac.dispatched(3)
			waitForCondition(d.T, 3*time.Second, func() bool { return len(waitingIn(d.T, d.h, d.thread)) == 2 }, "both to wait")
			d.busy(false)
			flushAll(d.T, d.h)
			both := d.mac.dispatched(4)
			if !strings.HasPrefix(both.UserPrompt, "把标题改短") || !strings.Contains(both.UserPrompt, "再加一章") {
				d.Fatalf("wrong fixture: %q", both.UserPrompt)
			}
			d.mac.answers(both, "都改好了")
			d.reads("om_c", "DONE", "都改好了")
			d.reads("om_b", "", "")
			if under := d.mock.under("om_b"); strings.Contains(under, "都改好了") {
				d.Errorf("answered twice:\n%s", under)
			}
			return 4
		},
		"deleted on the page": func(d *refusedDesk) int {
			d.turnedAway()
			d.deleted("om_b")
			return 2
		},
		"given back, and another with it": func(d *refusedDesk) int {
			d.turnedAway()
			d.busy(false)
			node, err := d.h.store.GetNode(d.Context(), d.mac.id)
			if err != nil {
				d.Fatal(err)
			}
			runs := func(list []domain.NodeHarness) {
				node.Harnesses = list
				if err := d.h.store.UpsertNode(d.Context(), node); err != nil {
					d.Fatal(err)
				}
			}
			all := node.Harnesses
			runs(all[:1]) // Claude is gone from the device
			d.says("om_c", "再加一章")
			d.reads("om_b", "", "没有送到")
			d.reads("om_c", "DONE", "没有送到")
			runs(all) // it is back, and the first one goes out after all
			d.followup("POST", "/resend")
			d.mac.answers(d.mac.dispatched(3), "标题改短了")
			d.reads("om_b", "DONE", "标题改短了")
			return 3
		},
	} {
		for _, shows := range []bool{true, false} {
			t.Run(name+map[bool]string{true: ", with the process", false: ", with the result only"}[shows], func(t *testing.T) {
				d := newRefusedDesk(t, shows, strings.HasPrefix(name, "the first sentence"))
				d.goesOnAfter(goes(d))
			})
		}
	}
}

// A sentence merged into the next one may go out alone after all. Its row was
// closed by then.
func TestASentenceOnceMergedIsAnsweredWhenItGoesOutAlone(t *testing.T) {
	d := newRefusedDesk(t, true, false)
	d.turnedAway()
	d.says("om_c", "再加一章")
	d.mac.dispatched(3)
	d.reads("om_b", "", "结果回在后一句下面")
	waitForCondition(t, 3*time.Second, func() bool { return len(waitingIn(t, d.h, d.thread)) == 2 }, "both to wait")
	if w := webCall(t, d.h, "DELETE", "/api/v1/followups/"+waitingIn(t, d.h, d.thread)[1].ID, nil, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	d.reads("om_c", "", "已经在网页上删掉")
	d.busy(false)
	flushAll(t, d.h)
	d.mac.answers(d.mac.dispatched(4), "标题改短了")
	d.reads("om_b", "DONE", "标题改短了")
}

// The turn may be over before Alex has noted which card goes on with it.
func TestAnAnswerThatOvertakesTheBookkeepingIsToldOnce(t *testing.T) {
	// Whichever card is open for the session by then takes the answer.
	overtaken := func(d *refusedDesk) (over *atomic.Bool) {
		row := d.row("om_b")
		over = new(atomic.Bool)
		d.h.SetClock(func() time.Time {
			turns, _ := d.h.store.LiveTurns(d.Context(), d.thread)
			if len(turns) != 1 || turns[0].State != "sent" || !over.CompareAndSwap(false, true) {
				return time.Now()
			}
			if sid := turns[0].Item.SessionID; d.h.feishuLive.running(sid) != nil {
				d.h.feishuLive.OnAssistantMessage(d.thread, sid, "标题改短了")
				d.h.feishuLive.OnSessionTerminal(d.Context(), d.thread, sid, FeishuTurnStateCompleted, "")
				for end := time.Now().Add(3 * time.Second); d.h.feishuLive.holds(row) && time.Now().Before(end); {
					time.Sleep(5 * time.Millisecond)
				}
			}
			return time.Now()
		})
		return over
	}
	t.Run("alone", func(t *testing.T) {
		d := newRefusedDesk(t, true, false)
		d.turnedAway()
		d.busy(false)
		over := overtaken(d)
		flushAll(t, d.h)
		d.mac.answers(d.mac.dispatched(3), "标题改短了")
		d.reads("om_b", "DONE", "标题改短了")
		waitForCondition(t, 3*time.Second, func() bool { return d.h.AtRest(t.Context(), d.thread) && !d.h.feishuLive.holds(d.row("om_b")) }, "the turn to end")
		if n := cardsUnder(d.mock, "om_b"); !over.Load() || n != 2 {
			t.Fatalf("%d cards under om_b, one of them says that it waits", n)
		}
	})
	t.Run("with another", func(t *testing.T) {
		d := newRefusedDesk(t, true, false)
		d.turnedAway()
		d.busy(false)
		over := overtaken(d)
		d.says("om_c", "再加一章")
		d.mac.answers(d.mac.dispatched(3), "标题改短了")
		d.reads("om_c", "DONE", "标题改短了")
		d.reads("om_b", "", "结果回在后一句下面")
		if under := d.mock.under("om_b"); !over.Load() || strings.Contains(under, "标题改短了") {
			t.Fatalf("answered under the earlier one too:\n%s", under)
		}
	})
}

// What Alex sends again is still said in the chat it came from.
func TestASentenceFromAGroupThatWasTurnedAwayIsAnsweredThere(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	openFeishuGroup(t, h, "oc_ops")
	d := &refusedDesk{T: t, h: h, mac: mac, mock: mock}
	d.busy(true)
	res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_g", ChatID: "oc_ops", ChatType: "group", SenderID: "ou_colleague", MsgType: "text", Text: "明天几点开会", IsMention: true})
	if err != nil {
		t.Fatal(err)
	}
	d.thread = res.ThreadID
	mac.dispatched(1)
	waitForCondition(t, 5*time.Second, func() bool { return len(waitingIn(t, h, d.thread)) == 1 }, "the sentence to wait")
	d.busy(false)
	flushAll(t, h)
	mac.answers(mac.dispatched(2), "下午三点")
	d.reads("om_g", "DONE", "下午三点")
}

// Whoever shows a message a second time goes on with the card it has.
func TestShowingAMessageTwiceOpensOneCard(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	d := refusedDesk{T: t, h: h}
	res := tellFeishu(t, h, "om_a", "整理值班手册")
	cmd := mac.dispatched(1)
	client, _ := h.getFeishuClient(t.Context()).(FeishuRichClient)
	h.feishuLive.StartTurn(t.Context(), client, res, FeishuReplyTarget{OriginMessageID: "om_a", ChatID: "oc_dm", ChatType: "p2p"}, true, d.row("om_a"))
	mac.answers(cmd, "手册分三章")
	waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
	if n := cardsUnder(mock, "om_a"); n != 1 {
		t.Fatalf("%d cards under the message", n)
	}
}
