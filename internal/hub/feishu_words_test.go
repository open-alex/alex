package hub

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func feishuOnline(t *testing.T, h *Hub) {
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
}

// lastUnder is what stands under a message now: its first card with the process, or
// the reply that came in the place of that one.
func lastUnder(m *mockFeishuOpenAPI, id string) string {
	if cards, _ := m.repliesTo(id); len(cards) > 1 {
		return cardWords(cards[len(cards)-1])
	}
	return m.shows("card_ck_1")
}

// Alex starts again while a turn runs, and is told of its end only once the next
// one was answered. The card has the words of its own turn and why it ended.
func TestFeishuCardTellsOfItsOwnTurn(t *testing.T) {
	for name, said := range map[string]string{"一个字没写": "", "写了一半": "慢查询有三条，第一条"} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			res := tellFeishu(t, h, "om_a", "统计慢查询")
			first := mac.dispatched(1)
			mac.works(first, "cli-1")
			waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the card")
			h = rebootHub(t, h, mac, first.SessionID)
			if said != "" {
				mac.says(first, "1", said)
			}
			mac.fails(first, domain.ErrProtocol, "它自己停了")
			tell(t, h, res.ThreadID, "讲讲苏州", nil)
			next := mac.dispatched(2)
			mac.answers(next, "苏州城建于公元前 514 年。")
			feishuOnline(t, h)
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "ERROR" }, "the end")
			if got := mock.shows("card_ck_1"); strings.Contains(got, "苏州") || !strings.Contains(got, "没做完：执行器报了错") || !strings.Contains(got, said) {
				t.Errorf("%s", got)
			}
		})
	}
	// The device was away, and the owner went on at another one. The answer it brings
	// back late is not that of the message at work.
	t.Run("别的设备晚回来的答案", func(t *testing.T) {
		h, mac, mock, _ := ownerPhone(t)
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
		waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_b") == "OnIt" && keepsCard(t, h, "om_b") }, "the work to show")
		mac.connect()
		mac.answers(first, "手册分三章")
		h = rebootHub(t, h, laptop, last.SessionID)
		feishuOnline(t, h)
		laptop.says(last, "1", "我先看附录")
		waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_2"), "我先看附录") }, "the card to go on")
		laptop.fails(last, domain.ErrProtocol, "它自己停了")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_b") == "ERROR" }, "the end")
		if got := mock.under("om_b"); strings.Contains(got, "手册分三章") || !strings.Contains(got, "它自己停了") {
			t.Errorf("%s", got)
		}
	})
	t.Run("换人做完的，引用时还认得答案", func(t *testing.T) {
		h, mac, mock, quote := ownerPhone(t)
		if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		tellFeishu(t, h, "om_a", "统计慢查询")
		first := mac.dispatched(1)
		mac.says(first, "1", "慢查询有")
		mac.fails(first, domain.ErrRateLimit, "429")
		mac.answers(mac.dispatched(2), "一共三条，都在订单表")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
		quote("om_b", shownFor(t, h, "om_a").Message, "om_a", "这条再细说一下")
		if next := mac.dispatched(3); !strings.Contains(next.UserPrompt, "一共三条，都在订单表") {
			t.Errorf("%s", next.UserPrompt)
		}
	})
}

// Feishu does not take the last words of a failed turn at the first try. The second
// one has both, what was written and why there is no more.
func TestFeishuSaysWhyAlsoAtTheSecondTry(t *testing.T) {
	const half = "慢查询有三条，第一条"
	for name, c := range map[string]struct {
		restart bool
		why     string
	}{"一直开着": {false, "它自己停了"}, "重启后收尾": {true, "没做完：执行器报了错"}} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			tellFeishu(t, h, "om_a", "统计慢查询")
			cmd := mac.dispatched(1)
			waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the card")
			if c.restart {
				h = rebootHub(t, h, mac, cmd.SessionID)
			}
			mac.says(cmd, "1", half)
			mock.mu.Lock()
			mock.cardUpdateCode = 300317 // it takes no more updates of the card at all
			mock.mu.Unlock()
			mac.fails(cmd, domain.ErrProtocol, "它自己停了")
			row, err := h.store.OutboxByKey(t.Context(), "feishu-reply-om_a")
			if err != nil {
				t.Fatal(err)
			}
			waitForCondition(t, 5*time.Second, func() bool { return !h.feishuLive.holds(row.ID) }, "the first try") // Alex looks after what an earlier run left before it takes anything in
			feishuOnline(t, h)
			waitForCondition(t, 20*time.Second, func() bool { return cardsUnder(mock, "om_a") > 1 && mock.mark("om_a") == "ERROR" }, "the reply that comes instead")
			if got := lastUnder(mock, "om_a"); strings.Count(got, "\n"+half) != 1 || !strings.Contains(got, c.why) {
				t.Errorf("%s", got)
			}
		})
	}
}

// What the page shows once is there once on the card as well.
func TestFeishuHasTheSameWordsOnce(t *testing.T) {
	const half, whole = "苏州城建于公元前 514 年，", "苏州城建于公元前 514 年，伍子胥主持。"
	for name, run := range map[string]func(mac *stopDevice, cmd protocol.DispatchCommandParams){
		"设备重启，从头再说一遍": func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1", "checkpoint_ready": true})
			mac.says(cmd, "1", half)
			mac.drop()
			mac.connect()
			next := mac.dispatched(2)
			mac.says(next, "1", whole)
			mac.answers(next, whole)
		},
		"同一段说了两遍": func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.says(cmd, "1", whole)
			mac.says(cmd, "2", whole)
			mac.answers(cmd, whole+"\n\n"+whole)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			inSettings(t, h, "auto")
			res := tellFeishu(t, h, "om_a", "讲讲苏州")
			cmd := mac.dispatched(1)
			waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the card")
			run(mac, cmd)
			reads := []string{"我：讲讲苏州", "答：" + whole}
			if mac.count(protocol.MethodDispatchCommand) > 1 {
				reads = slices.Insert(reads, 1, "告知：设备重启过，已接着做。")
			}
			wantWords(t, h, res.ThreadID, reads...)
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the end")
			if got, _, _ := strings.Cut(mock.shows("card_ck_1"), "final_output"); strings.Count(got, half) != 1 {
				t.Errorf("%s", got)
			}
		})
	}
}
