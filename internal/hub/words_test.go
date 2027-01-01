package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// wordsPage is what the owner reads in a conversation: every message, whether it
// broke off, what was said in front of the steps and what is being said.
func wordsPage(t *testing.T, h *Hub, tid domain.ThreadID) string {
	t.Helper()
	var v struct {
		Messages []domain.Message `json:"messages"`
		Runs     []domain.ToolRun `json:"tool_runs"`
		Draft    string           `json:"live_draft"`
	}
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(tid), nil, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("read conversation: %d %s", w.Code, w.Body)
	}
	var out []string
	for _, r := range v.Runs {
		if r.ProgressBefore != "" {
			out = append(out, "过程："+r.ProgressBefore)
		}
	}
	for _, m := range v.Messages {
		who := map[string]string{"user": "我：", "assistant": "答：", "system": "告知："}[m.SenderType]
		if m.Unfinished {
			who = "半截："
		}
		out = append(out, who+m.Content)
	}
	if v.Draft != "" {
		out = append(out, "正在说："+v.Draft)
	}
	return strings.Join(out, "\n")
}

func wantWords(t *testing.T, h *Hub, tid domain.ThreadID, want ...string) {
	t.Helper()
	all := strings.Join(want, "\n")
	waitForCondition(t, 5*time.Second, func() bool { return wordsPage(t, h, tid) == all }, "the page to read\n"+all+"\n\nnot\n"+wordsPage(t, h, tid))
}

func (d *stopDevice) says(cmd protocol.DispatchCommandParams, part, text string) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventAssistantDelta, ending(cmd, map[string]any{"text": text, "part": part}))
}

func (d *stopDevice) fails(cmd protocol.DispatchCommandParams, class domain.ErrorClass, why string) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": class, "message": why}))
}

// back connects a device that has written more than the Hub heard before.
func (d *stopDevice) back(unheard func(), active ...domain.SessionID) {
	d.t.Helper()
	d.seq++
	d.connect(active...)
	d.seq--
	unheard()
}

// placedInTime fails a test in which a turn read as over while its last words had
// no place yet. A Feishu card that looks at that moment, as it does when the Hub has
// just started, is closed without them. Taken over in a terminal is said at once,
// and the device ends the turn after that.
func placedInTime(t *testing.T, h *Hub) {
	t.Helper()
	if _, err := h.store.Writer().Exec(`CREATE TRIGGER late AFTER UPDATE OF status ON sessions
 WHEN NEW.status NOT IN ('starting','running','waiting_approval','detached_external') AND EXISTS (SELECT 1 FROM drafts WHERE session_id=NEW.id)
 BEGIN INSERT OR REPLACE INTO system_state VALUES('late',NEW.status); END`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if status, err := h.store.GetSystemState(context.Background(), "late"); err == nil {
			t.Errorf("the turn read as %s before its last words were in their place", status)
		}
	})
}

// However a turn ends, what the owner has read of the answer stays where it was,
// once, and the next turn begins with words of its own.
func TestHalfAnAnswerStays(t *testing.T) {
	const half, more = "苏州城建于公元前 514 年，", "伍子胥"
	const unknown = "告知：设备重新连上时，这一轮已经中断。执行结果未确认，不会自动重做。先核对进度，再决定是否继续。"
	for _, c := range []struct {
		name, harness string
		end           func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub
		want          []string
	}{
		{"点停止", "cc", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
			mustStop(t, h, cmd.ThreadID, "正在停止")
			mac.killed(cmd)
			return h
		}, []string{"半截：" + half, "告知：已停止。"}},
		{"出错", "cc", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
			mac.fails(cmd, domain.ErrAPI5xx, "503")
			return h
		}, []string{"半截：" + half, "告知：[error: api_5xx] 503"}},
		{"出错的原因也写在回答里", "cc", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
			mac.says(cmd, "2", "You have hit your limit")
			mac.fails(cmd, domain.ErrRateLimit, "You have hit your limit")
			return h
		}, []string{"半截：" + half, "告知：[error: rate_limit] You have hit your limit"}},
		{"设备回来时已经不在跑", "agy", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
			mac.drop()
			mac.connect()
			return h
		}, []string{"半截：" + half, unknown}},
		{"设备重启，断线后写的也带回来", "agy", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
			mac.drop()
			mac.back(func() { mac.says(cmd, "1", more) })
			return h
		}, []string{"半截：" + half + more, unknown}},
		{"总台重启后接着写，再点停止", "cc", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
			mac.drop()
			h = restarted(t, h)
			wantWords(t, h, cmd.ThreadID, "我：讲讲苏州", "正在说："+half)
			mac.serve(h)
			mac.connect(cmd.SessionID)
			mac.says(cmd, "1", more)
			mustStop(t, h, cmd.ThreadID, "正在停止")
			mac.killed(cmd)
			return h
		}, []string{"半截：" + half + more, "告知：已停止。"}},
		{"总台和设备都重启", "agy", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
			mac.drop()
			h = restarted(t, h)
			mac.serve(h)
			mac.back(func() { mac.says(cmd, "1", more) })
			return h
		}, []string{"半截：" + half + more, unknown}},
		{"等了一天没回来，后来只带回几个字", "agy", func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) *Hub {
			mac.drop()
			lastSeen(t, h, mac.id, time.Now().Add(-2*deviceGone))
			if n, err := h.ReconcileOfflineOrphans(t.Context(), deviceGone); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			mac.back(func() { mac.says(cmd, "1", more) })
			return h
		}, []string{"半截：" + half, "告知：设备一天没有回来，不再等它了，还不知道这一轮做到哪了。可以接着说，或者换一台设备做。它回来后要是有结果，会补在这里。", "半截：" + more}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newTestHub(t)
			placedInTime(t, h)
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": c.harness}}, "is_default": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			mac := newStopDevice(t, h, "mac")
			res := mustSend(t, h, map[string]any{"prompt": "讲讲苏州"})
			cmd := mac.dispatched(1)
			mac.works(cmd, "cli-1")
			mac.says(cmd, "1", "苏州城建于")
			mac.says(cmd, "1", "公元前 514 年，")
			wantWords(t, h, res.ThreadID, "我：讲讲苏州", "正在说："+half)

			h = c.end(t, h, mac, cmd)
			page := append([]string{"我：讲讲苏州"}, c.want...)
			wantWords(t, h, res.ThreadID, page...)

			tell(t, h, res.ThreadID, "继续", map[string]any{"force_new_session": c.harness == "agy"})
			next := mac.dispatched(2)
			mac.says(next, "1", "接着说。")
			mac.answers(next, "接着说。")
			waitForCondition(t, 5*time.Second, func() bool { return strings.HasSuffix(wordsPage(t, h, res.ThreadID), "\n答：接着说。") }, "the next answer to stand by itself")
			if said := wordsPage(t, h, res.ThreadID); !strings.HasPrefix(said, strings.Join(page, "\n")+"\n") || strings.Count(said, "苏州城建于") != 1 {
				t.Fatalf("%s", said)
			}
		})
	}
}

// A device that starts again goes on in the same native session by itself. What
// it says then is no continuation of the broken sentence.
func TestADeviceThatStartedAgainSpeaksAnew(t *testing.T) {
	h := newTestHub(t)
	inSettings(t, h, "auto")
	mac := newStopDevice(t, h, "mac")
	res := mustSend(t, h, map[string]any{"prompt": "讲讲苏州", "harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1", "checkpoint_ready": true})
	mac.says(cmd, "1", "脚本还在运行，我会继续等这次运行")
	mac.drop()
	mac.connect()
	next := mac.dispatched(2)
	if next.PriorCommandID != cmd.CommandID {
		t.Fatalf("%+v", next)
	}
	mac.says(next, "1", "我先核对日志和进程。")
	wantWords(t, h, res.ThreadID, "我：讲讲苏州", "半截：脚本还在运行，我会继续等这次运行", "告知：设备重启过，已接着做。", "正在说：我先核对日志和进程。")
	mac.answers(next, "我先核对日志和进程。")
	wantWords(t, h, res.ThreadID, "我：讲讲苏州", "半截：脚本还在运行，我会继续等这次运行", "告知：设备重启过，已接着做。", "答：我先核对日志和进程。")
}

// Whoever takes over is told how far the first one came, and the page keeps it.
func TestWhoeverTakesOverKnowsTheHalf(t *testing.T) {
	h := newTestHub(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac := newStopDevice(t, h, "mac")
	res := mustSend(t, h, map[string]any{"prompt": "讲讲苏州", "tier": "workhorse"})
	first := mac.dispatched(1)
	mac.says(first, "1", "苏州城建于公元前 514 年，")
	mac.fails(first, domain.ErrRateLimit, "429")
	next := mac.dispatched(2)
	if !strings.Contains(next.LedgerBlock, "苏州城建于公元前 514 年，……（写到这里断了）") {
		t.Errorf("not told of the half:\n%s", next.LedgerBlock)
	}
	mac.says(next, "1", "苏州是一座古城。")
	mac.answers(next, "苏州是一座古城。")
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(wordsPage(t, h, res.ThreadID), "答：苏州是一座古城。") }, "the second answer")
	if said := wordsPage(t, h, res.ThreadID); strings.Count(said, "半截：苏州城建于公元前 514 年，\n") != 1 || strings.Count(said, "514") != 1 {
		t.Fatalf("%s", said)
	}
}

// Every answer has a place, in the order it was said, and is a paragraph of its
// own. The page shows the same while it is being said and afterwards.
func TestAnswersDoNotRunTogether(t *testing.T) {
	setup := func(t *testing.T) (*Hub, *stopDevice, domain.ThreadID, protocol.DispatchCommandParams) {
		h := newTestHub(t)
		placedInTime(t, h)
		mac := newStopDevice(t, h, "mac")
		res := chat(t, h, "讲讲南京", nil)
		return h, mac, res.ThreadID, mac.dispatched(1)
	}
	t.Run("先说一句，没用工具，接着回答", func(t *testing.T) {
		h, mac, tid, cmd := setup(t)
		mac.says(cmd, "item-1", "我按朝代来讲。")
		mac.says(cmd, "item-2", "南京古称金陵。")
		wantWords(t, h, tid, "我：讲讲南京", "正在说：我按朝代来讲。\n\n南京古称金陵。")
		mac.answers(cmd, "南京古称金陵。")
		wantWords(t, h, tid, "我：讲讲南京", "答：我按朝代来讲。\n\n南京古称金陵。")
	})
	t.Run("插话", func(t *testing.T) {
		h, mac, tid, cmd := setup(t)
		mac.says(cmd, "item-1", "东吴在此建都，前")
		mustSteer(t, h, tell(t, h, tid, "只讲明朝", nil))
		mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "东吴在此建都，前", "goes_on": true, "unfinished": true}))
		mac.says(cmd, "item-2", "明初定都南京。")
		wantWords(t, h, tid, "我：讲讲南京", "半截：东吴在此建都，前", "我：只讲明朝", "正在说：明初定都南京。")
		mac.answers(cmd, "明初定都南京。")
		wantWords(t, h, tid, "我：讲讲南京", "半截：东吴在此建都，前", "我：只讲明朝", "答：明初定都南京。")
	})
	t.Run("插话，回答比设备的回执还快", func(t *testing.T) {
		h, mac, tid, cmd := setup(t)
		mac.says(cmd, "item-1", "东吴在此建都，前")
		mac.mu.Lock()
		mac.quick = func() {
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "东吴在此建都，前", "goes_on": true, "unfinished": true}))
			mac.answers(cmd, "明初定都南京。")
		}
		mac.mu.Unlock()
		mustSteer(t, h, tell(t, h, tid, "只讲明朝", nil))
		wantWords(t, h, tid, "我：讲讲南京", "半截：东吴在此建都，前", "我：只讲明朝", "答：明初定都南京。")
	})
	t.Run("答完一段，第二段写到一半没额度了", func(t *testing.T) {
		h, mac, tid, cmd := setup(t)
		mac.says(cmd, "1", "手册改好了。")
		mac.says(cmd, "2", "测试跑完，共")
		mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "手册改好了。"}))
		mac.fails(cmd, domain.ErrNotRun, "exit 1")
		wantWords(t, h, tid, "我：讲讲南京", "答：手册改好了。", "半截：测试跑完，共", "告知：[error: not_run] exit 1")
	})
	t.Run("设备回来得晚，带着完整的回答", func(t *testing.T) {
		h, mac, tid, cmd := setup(t)
		mac.says(cmd, "1", "南京古称")
		mac.drop()
		lastSeen(t, h, mac.id, time.Now().Add(-2*deviceGone))
		if n, err := h.ReconcileOfflineOrphans(t.Context(), deviceGone); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		mac.back(func() {
			mac.says(cmd, "1", "金陵。")
			mac.answers(cmd, "南京古称金陵。")
		}, cmd.SessionID)
		waitForCondition(t, 5*time.Second, func() bool { return strings.HasSuffix(wordsPage(t, h, tid), "答：南京古称金陵。") }, "the whole answer")
		if said := wordsPage(t, h, tid); strings.Count(said, "南京古称") != 1 {
			t.Fatalf("%s", said)
		}
	})
	t.Run("在设备上自己接过去做", func(t *testing.T) {
		h, mac, tid, cmd := setup(t)
		mac.says(cmd, "1", "南京古称")
		if w := webCall(t, h, "POST", "/api/v1/sessions/"+string(cmd.SessionID)+"/detach", map[string]string{}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		mac.killed(cmd)
		wantWords(t, h, tid, "我：讲讲南京", "半截：南京古称", "告知：这一轮已停下。这条对话转到终端里继续了，Alex 不再往里写。")
	})
	t.Run("收尾后才送到几个字，总台又重启", func(t *testing.T) {
		h, mac, tid, cmd := setup(t)
		mac.fails(cmd, domain.ErrNotRun, "exit 1")
		mac.says(cmd, "1", "南京古称")
		mac.drop()
		h = restarted(t, h)
		wantWords(t, h, tid, "我：讲讲南京", "告知：[error: not_run] exit 1", "半截：南京古称")
	})
	t.Run("一步报了两次", func(t *testing.T) {
		h, mac, tid, cmd := setup(t)
		step := func() {
			mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": "tool-1", "kind": "command", "tool": "shell"}))
		}
		mac.says(cmd, "1", "先看目录。")
		step()
		mac.says(cmd, "2", "目录里有")
		step()
		wantWords(t, h, tid, "过程：先看目录。", "我：讲讲南京", "正在说：目录里有")
	})
	t.Run("设备把同一段又发了一遍", func(t *testing.T) {
		h, mac, tid, cmd := setup(t)
		mac.says(cmd, "1", "南京古称")
		if _, err := h.store.Writer().ExecContext(t.Context(), `UPDATE nodes SET last_hub_event_seq=? WHERE id=?`, mac.seq-1, mac.id); err != nil {
			t.Fatal(err)
		}
		mac.seq--
		mac.says(cmd, "1", "南京古称")
		mac.says(cmd, "1", "金陵。")
		wantWords(t, h, tid, "我：讲讲南京", "正在说：南京古称金陵。")
	})
}

// A long answer is stored and shown as it was written, also in front of a step.
func TestLongAnswersStayWhole(t *testing.T) {
	h := newTestHub(t)
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "写长一点", nil)
	cmd := mac.dispatched(1)
	long := strings.Repeat("南京是六朝古都，秦淮河穿城而过。\n\n", 1500) + "完"
	mac.says(cmd, "1", long)
	mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": "tool-1", "kind": "command", "tool": "shell"}))
	wantWords(t, h, res.ThreadID, "过程："+long, "我：写长一点")
	mac.answers(cmd, "再来："+long)
	wantWords(t, h, res.ThreadID, "过程："+long, "我：写长一点", "答：再来："+long)

	// An older device sends all of it piece by piece, and then only the head and the tail.
	other := chat(t, h, "再写一篇", nil)
	old := mac.dispatched(2)
	mac.says(old, "", long)
	cut, _, _ := domain.BoundTaskReport(long, "/transcripts/ses.log")
	mac.event(old.SessionID, protocol.EventAssistantMessage, ending(old, map[string]any{"text": cut, "truncated": true, "transcript_ref": "/transcripts/ses.log"}))
	wantWords(t, h, other.ThreadID, "我：再写一篇", "答："+long)
	mac.event(old.SessionID, protocol.EventSessionCompleted, ending(old, map[string]any{}))

	// More than anybody would read on a page: the beginning, and the rest as a file.
	tell(t, h, res.ThreadID, "没完没了", nil)
	next := mac.dispatched(3)
	wild := strings.Repeat("字", domain.MaxMessageBytes/3+1000)
	mac.answers(next, wild)
	var last domain.Message
	waitForCondition(t, 5*time.Second, func() bool {
		list, err := h.store.ListMessages(t.Context(), res.ThreadID, 100)
		if err == nil {
			last = list[len(list)-1]
		}
		return last.Truncated
	}, "the answer to be cut")
	if len(last.Content) > domain.MaxMessageBytes+200 || !strings.HasSuffix(last.Content, "> 这段太长，这里只放了开头，全文在附件里。") || len(last.Attachments) != 1 {
		t.Fatalf("%d bytes, ends in %q, files %+v", len(last.Content), last.Content[len(last.Content)-100:], last.Attachments)
	}
	if w := webCall(t, h, "GET", last.Attachments[0].URL, nil, nil); w.Code != 200 || w.Body.String() != wild {
		t.Fatalf("the file has %d of %d bytes: %d", w.Body.Len(), len(wild), w.Code)
	}
}

// Feishu takes only so much in one message. A long answer comes in several, and
// one that is too long for that says where the rest is.

func TestFeishuGetsLongAnswers(t *testing.T) {
	for name, c := range map[string]struct {
		lines int
		want  string
	}{
		"一万多字": {600, "全文到此结束"},
		"几十万字": {9000, "完整内容请点击下方查看详情"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock := feishuDesk(t)
			tellFeishu(t, h, "om_a", "写长一点")
			cmd := mac.dispatched(1)
			var long strings.Builder
			for i := range c.lines {
				fmt.Fprintf(&long, "%d. 南京是六朝古都，秦淮河穿城而过。\n\n", i)
			}
			mac.answers(cmd, "全文从这里开始\n\n"+long.String()+"全文到此结束")
			all := func() string {
				var out strings.Builder
				for _, call := range mock.snapshotCalls() {
					out.WriteString(cardWords(call.Body) + "\n")
				}
				return out.String()
			}
			waitForCondition(t, 20*time.Second, func() bool { return strings.Contains(all(), c.want) }, "the end to say "+c.want)
			if !strings.Contains(all(), "全文从这里开始") || strings.Contains(all(), "truncated") {
				t.Errorf("%.300s", all())
			}
			for i := range c.lines {
				if c.lines < 1000 && !strings.Contains(all(), fmt.Sprintf("%d. 南京是六朝古都", i)) {
					t.Fatalf("line %d is missing", i)
				}
			}
			h.StopFeishu(context.Background()) // waits for the last reaction
			if _, marks := mock.repliesTo("om_a"); !strings.Contains(strings.Join(marks, ""), "DONE") {
				t.Errorf("marked with %q", marks)
			}
		})
	}
}

// What was said between the steps is no answer. Feishu says so when a turn is
// stopped, in paragraphs, and shows only the half answer once there is one.
func TestFeishuTellsHalfAnswerFromTheWayThere(t *testing.T) {
	for _, writing := range []bool{false, true} {
		h, mac, mock := feishuDesk(t)
		tellFeishu(t, h, "om_a", "整理值班手册")
		cmd := mac.dispatched(1)
		step := func(id string) {
			mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": id, "kind": "command", "tool": "shell"}))
		}
		mac.says(cmd, "1", "先核对清单。")
		step("a")
		mac.says(cmd, "2", "共十六篇。")
		step("b")
		want, not := "先核对清单。\n\n共十六篇。\n\n> 已停止。还没写出结果，上面是它边做边说的话。", "清单。共"
		if writing {
			mac.says(cmd, "3", "手册分三章，第二")
			want, not = "手册分三章，第二\n\n> 已停止。", "边做边说"
		}
		mustStop(t, h, cmd.ThreadID, "正在停止")
		mac.killed(cmd)
		waitForCondition(t, 10*time.Second, func() bool { return strings.Contains(mock.under("om_a"), want) }, "Feishu to show "+want+"\nnot\n"+mock.under("om_a"))
		if all := mock.under("om_a"); strings.Contains(all, not) || writing && strings.Contains(all[strings.LastIndex(all, "手册分三章"):], "先核对清单") {
			t.Errorf("%s", all)
		}
	}
}

// Alex starts again while an executor writes. The card in Feishu goes on where it
// was, and half an answer never passes for a whole one.
func TestFeishuGoesOnWithTheHalfAfterARestart(t *testing.T) {
	for _, alive := range []bool{true, false} {
		h, mac, mock := feishuDesk(t)
		tellFeishu(t, h, "om_a", "整理值班手册")
		cmd := mac.dispatched(1)
		waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the card")
		mac.says(cmd, "1", "手册分三章，")
		shows := func(text string) {
			t.Helper()
			waitForCondition(t, 10*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_1"), text) }, "the card to show "+text+"\nnot\n"+mock.shows("card_ck_1"))
		}
		if alive {
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "手册分三章，", "goes_on": true}))
			mac.says(cmd, "2", "第二章")
			h = rebootHub(t, h, mac, cmd.SessionID)
		} else {
			h = rebootHub(t, h, mac)
		}
		h.StartOutboxWorker(t.Context())
		t.Cleanup(h.StopOutboxWorker)
		if alive {
			shows("第二章")
			// It may hear again of what was said while it was being taken up.
			msgs, _ := h.store.ListMessages(t.Context(), cmd.ThreadID, 1)
			h.feishuLive.OnAssistantMessage(cmd.SessionID, msgs[0].ID, msgs[0].Content, "")
			d, _ := h.store.OpenDraft(t.Context(), cmd.ThreadID, cmd.SessionID)
			h.feishuLive.OnAssistantDelta(cmd.SessionID, d.ID, d.Revision, d.Text)
			mac.says(cmd, "2", "讲交接。")
			shows("手册分三章，\n\n第二章讲交接。")
			if n := strings.Count(mock.shows("card_ck_1"), "手册分三章，"); n != 1 {
				t.Errorf("said %d times", n)
			}
			continue
		}
		waitForCondition(t, 10*time.Second, func() bool { return mock.mark("om_a") == "ERROR" }, "the mark")
		shows("手册分三章，\n")
	}
}

// An executor that goes on in its own conversation has no record of the answer it
// was cut off in, and wrote another story when told to go on.
func TestTheExecutorIsShownWhatItHadWritten(t *testing.T) {
	const half = "葛师傅在巷口修了四十年钟表，柜台上的零件从来不少一颗。直到那年春天，窗台上落下一只喜鹊，"
	const full = "喜鹊爱叼亮的东西，叼回去垫窝。钥匙、戒指、手表里的齿轮，它都当成宝贝，藏得很深，谁也找不着。"
	const asked, goOn = "讲一个修钟表的老头和喜鹊的故事", "继续"
	claude := map[string]any{"harness": "cc"}
	for _, c := range []struct {
		name string
		half string
		then func(k *talk, cmd protocol.DispatchCommandParams)
		more map[string]any
		want int
	}{
		{"cut off", half, nil, nil, 1},
		{"a few words", "从前，", nil, nil, 0},
		{"answered since", half, func(k *talk, _ protocol.DispatchCommandParams) {
			k.answers(k.send("先说说喜鹊", nil, nil), full)
		}, nil, 0},
		{"it was not the one who wrote it", half, func(k *talk, _ protocol.DispatchCommandParams) {
			k.fails(k.send("换你来", claude, nil), string(domain.ErrProtocol), "signal: killed")
		}, claude, 0},
		{"taken back", half, func(k *talk, _ protocol.DispatchCommandParams) { k.recall(asked) }, nil, 0},
		{"another executor, whose note has it", half, nil, claude, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			k := newTalk(t)
			cmd := k.send(asked, nil, nil)
			k.starts(cmd)
			k.event(cmd, protocol.EventAssistantDelta, map[string]any{"text": c.half, "part": "1"})
			k.event(cmd, protocol.EventSessionError, map[string]any{"error_class": domain.ErrProtocol, "message": "signal: killed", "stopped": true})
			if c.then != nil {
				c.then(k, cmd)
			}
			got := k.send(goOn, c.more, nil)
			if n := strings.Count(got.LedgerBlock, strings.TrimSpace(c.half)); n != c.want || c.want == 0 && strings.Contains(got.LedgerBlock, "没写完的回答") {
				t.Errorf("shown %d times in\n%s", n, got.LedgerBlock)
			}
			if got.UserPrompt != goOn {
				t.Errorf("the owner said %q", got.UserPrompt)
			}
		})
	}
	t.Run("words that cut in", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		res := chat(t, h, asked, nil)
		mac.says(mac.dispatched(1), "1", half)
		mustSteer(t, h, tell(t, h, res.ThreadID, "明天星期几", nil))
		var p protocol.SteerTurnParams
		if mac.wait(protocol.MethodSteerTurn, 1, &p); !strings.HasPrefix(p.Prompt, "明天星期几\n\n") || strings.Count(p.Prompt, half) != 1 {
			t.Fatalf("told %q", p.Prompt)
		}
		if said := openThread(t, h, res.ThreadID).said(); !strings.Contains(said, "user: 明天星期几\n") && !strings.HasSuffix(said, "user: 明天星期几") {
			t.Fatalf("the page shows\n%s", said)
		}
	})
}
