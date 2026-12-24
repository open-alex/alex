package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Claude answers while a command runs in the background, looks at the output once
// that is done, and answers again. Its first answer comes in front of a step and in
// the final words. The owner and whoever takes over read it once, also after the
// Hub has started again.
func TestAnAnswerInFrontOfAStepIsThereOnce(t *testing.T) {
	const first, last = "手册改好了：第一章重写，第二章补了表。\n\n测试在后台跑。", "测试都过了。"
	setup := func(t *testing.T, look string) (*Hub, *stopDevice, *mockFeishuOpenAPI, domain.ThreadID, protocol.DispatchCommandParams) {
		h, mac, mock := feishuDesk(t)
		if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		res := tellFeishu(t, h, "om_a", "整理值班手册")
		cmd := mac.dispatched(1)
		waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the card")
		step := func(id string) {
			mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": id, "kind": "command", "tool": "Bash"}))
			mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": id, "kind": "command", "tool": "Bash", "status": "ok"}))
		}
		mac.says(cmd, "1", "我先改手册。")
		step("t1")
		mac.says(cmd, "2", first)
		said := first
		if look != "" {
			mac.says(cmd, "3", look)
			said += "\n\n" + look
		}
		wantWords(t, h, res.ThreadID, "过程：我先改手册。", "我：整理值班手册", "正在说："+said)
		step("t2")
		return h, mac, mock, res.ThreadID, cmd
	}
	once := func(t *testing.T, where, text, words string) {
		t.Helper()
		if n := strings.Count(text, words); n != 1 {
			t.Errorf("%s has %q %d times:\n%s", where, words, n, text)
		}
	}
	const look = "看看测试的输出。"
	t.Run("做完", func(t *testing.T) {
		h, mac, mock, tid, cmd := setup(t, look)
		mac.says(cmd, "4", last)
		mac.answers(cmd, first+"\n\n"+last)
		wantWords(t, h, tid, "过程：我先改手册。", "过程："+look, "我：整理值班手册", "答："+first+"\n\n"+last)
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" && strings.Contains(mock.shows("card_ck_1"), last) }, "the card")
		once(t, "the card", mock.shows("card_ck_1"), first+"\n\n"+last)
	})
	for name, c := range map[string]struct {
		look           string
		restart, fails bool
	}{
		"没额度了，换别的接着做":        {look, false, false},
		"没额度了，换别的接着做，总台又重启":  {look, true, false},
		"没额度了，没说要看什么":        {"", false, false},
		"没额度了，换的那个也没做完":      {look, false, true},
		"没额度了，换的那个也没做完，总台重启": {look, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, tid, cmd := setup(t, c.look)
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": first}))
			mac.fails(cmd, domain.ErrRateLimit, "429")
			next := mac.dispatched(2)
			once(t, "the note", next.LedgerBlock, "第二章补了表。")
			if c.restart {
				h = rebootHub(t, h, mac, next.SessionID)
			}
			ends, all := "DONE", first+"\n\n"+last
			if c.fails {
				ends, all = "ERROR", first
				mac.fails(next, domain.ErrProtocol, "它自己停了") // the card is not open again by then
			}
			if c.restart {
				h.StartOutboxWorker(t.Context())
				t.Cleanup(h.StopOutboxWorker)
			}
			if !c.fails {
				mac.answers(next, last)
			}
			waitForCondition(t, 5*time.Second, func() bool {
				return mock.mark("om_a") == ends && (c.fails || strings.Contains(wordsPage(t, h, tid), "答："+last))
			}, "the end")
			once(t, "the page", wordsPage(t, h, tid), "第二章补了表。")
			once(t, "the card", mock.shows("card_ck_1"), all+"\n")
			if c.look != "" {
				once(t, "the page", wordsPage(t, h, tid), look)
			}
		})
	}
}
