package hub

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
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

// step has a device take a step from beginning to end.
func (d *stopDevice) step(cmd protocol.DispatchCommandParams, id string) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": id, "kind": "command", "tool": "Bash"}))
	d.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": id, "kind": "command", "tool": "Bash", "status": "ok"}))
}

// What an executor says and what it then calls its answer are compared paragraph by
// paragraph. All that was read is there afterwards, once, in its order and unbroken.
func TestWhatWasSaidIsThereOnce(t *testing.T) {
	const poem, more = "手册改好了。\n\n测试在后台跑。", "手册改好了。\n\n测试在后台跑。都过了。"
	for _, c := range []struct {
		name    string
		says    []string // "[id]" is a step
		answers []string
		want    []string
	}{
		{"同一段说了两遍", []string{poem, poem}, []string{poem, poem}, []string{"答：" + poem}},
		{"同一段再说一遍，多了一句", []string{poem, more}, []string{poem, more}, []string{"答：" + more}},
		{"两遍之间看了一次输出", []string{poem, "[t1]", more}, []string{poem, more}, []string{"答：" + more}},
		{"设备只报后一遍", []string{poem, more}, []string{more}, []string{"答：" + more}},
		{"没听到边写边发的字", nil, []string{poem, more}, []string{"答：" + more}},
		{"只听到后一遍", []string{more}, []string{poem, more}, []string{"答：" + more}},
		{"先说一句，回答是后一段", []string{"完成了第一步，接着看。", "完成"}, []string{"完成"}, []string{"答：完成了第一步，接着看。\n\n完成"}},
		{"只报了最后一段的末尾", []string{"完成了第一步，接着看。", "结论：都改好了。\n\n完成"}, []string{"完成"}, []string{"答：完成了第一步，接着看。\n\n结论：都改好了。\n\n完成"}},
		{"回答是前一句的开头", []string{"好的。先看看。", "好的。"}, []string{"好的。"}, []string{"答：好的。先看看。\n\n好的。"}},
		{"步骤前的话跟回答开头一样", []string{"好的。", "[t1]", "好的。都改了。"}, []string{"好的。都改了。"}, []string{"过程：好的。", "答：好的。都改了。"}},
		{"步骤前的话跟回答末尾一样", []string{"都过了。", "[t1]"}, []string{"测试都过了。"}, []string{"过程：都过了。", "答：测试都过了。"}},
		{"一个步骤前说了三段，中间是回答", []string{"改完了，写总结。", poem, "看看输出。", "[t1]", "都过了。"}, []string{poem, "都过了。"}, []string{"过程：改完了，写总结。\n\n看看输出。", "答：" + poem + "\n\n都过了。"}},
		{"把说过的连在一起报", []string{"先看目录。", "[t1]", "有三个文件。"}, []string{"先看目录。有三个文件。"}, []string{"答：先看目录。\n\n有三个文件。"}},
		{"回答之后又说了", []string{poem, "都过了。"}, []string{poem}, []string{"答：" + poem, "答：都过了。"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理手册", map[string]string{"harness": "cc"})
			cmd := mac.dispatched(1)
			// The same words in front of a step of an earlier turn are not these.
			mac.says(cmd, "1", poem)
			mac.step(cmd, "earlier")
			mac.answers(cmd, "好。")
			tell(t, h, res.ThreadID, "接着整理", nil)
			next := mac.dispatched(2)
			for i, words := range c.says {
				if id, step := strings.CutPrefix(words, "["); step {
					mac.step(next, id)
				} else {
					mac.says(next, fmt.Sprint(i), words)
				}
			}
			mac.event(next.SessionID, protocol.EventAssistantMessage, ending(next, map[string]any{"text": strings.Join(c.answers, "\n\n"), "last_answer": len(c.answers[len(c.answers)-1])}))
			mac.event(next.SessionID, protocol.EventSessionCompleted, ending(next, map[string]any{}))
			want := []string{"过程：" + poem, "我：整理手册", "答：好。", "我：接着整理"}
			for _, line := range c.want {
				if strings.HasPrefix(line, "过程：") {
					want = append([]string{want[0], line}, want[1:]...)
				} else {
					want = append(want, line)
				}
			}
			wantWords(t, h, res.ThreadID, want...)
			var left int
			if err := h.store.Reader().QueryRow(`SELECT count(*) FROM said`).Scan(&left); err != nil || left > 0 {
				t.Errorf("%d paragraphs of finished turns are kept twice: %v", left, err)
			}
		})
	}
}

// It broke off while it said the same again. What there is of that says nothing new.
func TestTheSameAgainBreaksOff(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理手册", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.says(cmd, "1", "手册改好了。测试在后台跑。")
	mac.says(cmd, "2", "手册改好了。测试")
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "手册改好了。测试在后台跑。"}))
	mac.fails(cmd, domain.ErrAPI5xx, "503")
	wantWords(t, h, res.ThreadID, "我：整理手册", "答：手册改好了。测试在后台跑。", "告知：[error: api_5xx] 503")
}

// Two of Alex's own tools can be called at once. The sentence before them stands in
// front of one.
func TestStepsAtOnceShareASentence(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理手册", nil)
	cmd := mac.dispatched(1)
	var want []string
	for i := range 30 {
		words := fmt.Sprintf("第%d件。", i)
		mac.says(cmd, "1", words)
		var both sync.WaitGroup
		for j := range 2 {
			both.Go(func() {
				h.recordGatewayTool(context.Background(), domain.ToolRun{ID: fmt.Sprintf("own-%d-%d", i, j), ThreadID: res.ThreadID, SessionID: cmd.SessionID, Kind: "mcp", Tool: "alex_status", Status: "ok", StartedAt: h.now()})
			})
		}
		both.Wait()
		want = append(want, "过程："+words)
	}
	wantWords(t, h, res.ThreadID, append(want, "我：整理手册")...)
}

// What it says before it calls one of Alex's own tools stands in front of that step,
// and is not in the answer as well.
func TestWordsBeforeAlexsOwnToolAreThereOnce(t *testing.T) {
	h, mac := ownerDesk(t)
	res := chat(t, h, "把测试跑一遍，跑完告诉我", nil)
	cmd := mac.dispatched(1)
	mac.says(cmd, "1", "我先登记，再跑测试。")
	asks(t, h, cmd, map[string]any{"action": "tell_when_done"})
	mac.step(cmd, "t1")
	mac.says(cmd, "2", "都通过。")
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "都通过。"}))
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	wantWords(t, h, res.ThreadID, "过程：我先登记，再跑测试。", "我：把测试跑一遍，跑完告诉我",
		"告知：好，做完就告诉你。结果会写在这条对话里，同时发到你的飞书私聊。", "答：都通过。")
}

// A turn was given up, by the owner who took it over at the device or because the
// device was away for a day. It still writes, and every heartbeat says so. What comes
// is one text, not a piece for each heartbeat, and in the end the whole answer. One
// that was taken over is asked to stop, and nothing cuts it before it has.
func TestWhoStillWritesIsNotCutOff(t *testing.T) {
	const half, whole = "南京古称金陵，", "南京古称金陵，六朝在此建都。"
	for name, tc := range map[string]struct {
		halves       int
		writes, ends string
		giveUp       func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams)
	}{
		"在设备上自己接过去做": {0, whole, "\n告知：这一轮刚好做完，结果在上面。这条对话转到终端里继续了，Alex 不再往里写。", func(t *testing.T, h *Hub, _ *stopDevice, cmd protocol.DispatchCommandParams) {
			if w := webCall(t, h, "POST", "/api/v1/sessions/"+string(cmd.SessionID)+"/detach", map[string]string{}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		}},
		"等了一天没回来": {1, "六朝在此建都。", "", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.drop()
			lastSeen(t, h, mac.id, time.Now().Add(-2*deviceGone))
			if n, err := h.ReconcileOfflineOrphans(t.Context(), deviceGone); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			mac.connect(cmd.SessionID)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "讲讲南京", map[string]string{"harness": "cc"})
			cmd := mac.dispatched(1)
			mac.step(cmd, "t1")
			mac.says(cmd, "1", half)
			tc.giveUp(t, h, mac, cmd)
			mac.heartbeat(cmd.SessionID)
			for _, words := range []string{"六朝", "在此", "建都。"} {
				mac.says(cmd, "1", words)
				mac.heartbeat(cmd.SessionID) // dealt with before what comes next
			}
			mac.event(cmd.SessionID, protocol.EventActivityNote, ending(cmd, map[string]any{"text": "还在写"}))
			if got := wordsPage(t, h, res.ThreadID); strings.Count(got, "半截：") != tc.halves || !strings.HasSuffix(got, "\n正在说："+tc.writes) {
				t.Errorf("while it writes\n%s", got)
			}
			mac.answers(cmd, whole)
			waitForCondition(t, 5*time.Second, func() bool { return strings.HasSuffix(wordsPage(t, h, res.ThreadID), "\n答："+whole+tc.ends) }, "the whole answer")
			if got := wordsPage(t, h, res.ThreadID); strings.Contains(got, "半截：") {
				t.Errorf("the half is still there\n%s", got)
			}
			msgs, err := h.store.ListMessages(t.Context(), res.ThreadID, 10)
			runs, runsErr := h.store.ListToolRunsBySession(t.Context(), cmd.SessionID, 10)
			answer := slices.IndexFunc(msgs, func(m domain.Message) bool { return m.Content == whole })
			if err != nil || runsErr != nil || answer < 0 || len(runs) != 1 || runs[0].MessageID != msgs[answer].ID {
				t.Errorf("its step is not with the answer: %+v %v %v", runs, err, runsErr)
			}
		})
	}
}
