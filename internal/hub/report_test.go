package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// began puts the start of the last turn back, for one that takes longer than a test.
func began(t *testing.T, h *Hub, ago time.Duration) {
	t.Helper()
	if _, err := h.store.Writer().ExecContext(t.Context(), `UPDATE instructions SET item=json_set(item,'$.started_at',?) WHERE rowid=(SELECT MAX(rowid) FROM instructions WHERE source='chat')`,
		time.Now().Add(-ago).UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
}

func lastRow(t *testing.T, h *Hub) *timelineRow {
	t.Helper()
	rows := timelineOf(t, h, "").Rows
	return rows[len(rows)-1]
}

func TestWorkIsReported(t *testing.T) {
	long := "两处都改好了，测试全过。\n\n" + strings.Repeat("- 逐项核对过，和写的一致\n", 5)
	files := map[string]any{"files": []protocol.TurnFile{{Path: "a.go", Added: 3}, {Path: "b.go", Removed: 1}}}
	for name, tc := range map[string]struct {
		took         time.Duration
		done         map[string]any
		text         string
		last         int
		report, says string
		more         bool
	}{
		"问答":        {time.Second, nil, long, 0, "", strings.TrimSpace(long), false},
		"改了文件":      {time.Second, files, long, 0, "done", "两处都改好了，测试全过。", true},
		"做得久":       {3 * time.Minute, nil, "**都对**，不用改。", 0, "done", "都对，不用改。", false},
		"后台跑完又答了一次": {3 * time.Minute, nil, "已经在后台跑，等结果。\n\n" + long, len(strings.TrimSpace(long)), "done", "两处都改好了，测试全过。", true},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			sayOnWeb(viaLocal)(t, h, "", "改两处")
			cmd := mac.dispatched(1)
			began(t, h, tc.took)
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": strings.TrimSpace(tc.text), "last_answer": tc.last}))
			if tc.done == nil {
				tc.done = map[string]any{}
			}
			mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, tc.done))
			row := lastRow(t, h)
			if row.Report != tc.report || strings.ReplaceAll(row.Text, "*", "") != tc.says || row.More != tc.more {
				t.Fatalf("%q %q more=%v", row.Report, row.Text, row.More)
			}
			if whole := wholeOf(t, h, row.ID); whole.Text != strings.TrimSpace(tc.text) {
				t.Fatalf("the whole answer is %q", whole.Text)
			}
		})
	}
}

// What waits for him and what did not get done say so, and a question he has answered
// does not pass for something done.
func TestReportSaysHowItCameOut(t *testing.T) {
	h, mac := ownerDesk(t)
	sayOnWeb(viaLocal)(t, h, "", "改标题")
	cmd := mac.dispatched(1)
	began(t, h, 3*time.Minute)
	putsQuestion(t, h, cmd, mac.id, threeWays)
	mac.answers(cmd, "改了两版，等你选。")
	row := lastRow(t, h)
	if row.Report != "owner" || row.Choice == nil {
		t.Fatalf("%q %+v", row.Report, row.Choice)
	}
	if w := webCall(t, h, "POST", "/api/v1/choices/"+row.Choice.ID+"/dismiss", nil, viaLocal); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if got := lastRow(t, h).Report; got != "asked" {
		t.Fatal(got)
	}
	newOnWeb(viaLocal)(t, h, "", "拷备份")
	cmd = mac.dispatched(2)
	began(t, h, 3*time.Minute)
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": "protocol_error", "message": "disk is gone"}))
	if row = lastRow(t, h); row.Report != "failed" || row.Took < reportAfter.Milliseconds() {
		t.Fatalf("%q %d", row.Report, row.Took)
	}
}

// handsOver is work from the front page that has been going on for a while.
func (r *awayRig) handsOver(text string, ago time.Duration) SendResult {
	r.Helper()
	res := r.say("", text)
	began(r.T, r.h, ago)
	return res
}

func TestFeishuTellsThatLongWorkIsDone(t *testing.T) {
	r := started(t)
	res := r.handsOver("把手册重写一遍", 12*time.Minute)
	r.device(res, protocol.EventAssistantMessage, map[string]any{"text": "三章都**重写好了**。\n\n明细在下面。"})
	r.device(res, protocol.EventSessionCompleted, map[string]any{"files": []protocol.TurnFile{{Path: "a.md"}, {Path: "b.md"}}})
	r.wait(40 * time.Second)
	r.want(0)
	r.wait(10 * time.Second)
	r.want(1, "做完了", "把手册重写一遍", "三章都重写好了。", "用时 12 分", "改了 2 个文件", linkTo(res))
	if strings.Contains(r.cards()[0], "明细在下面") || strings.Contains(r.cards()[0], "在等你") {
		t.Fatal(r.cards()[0])
	}
	r.wait(time.Minute)
	r.restart()
	r.wait(time.Minute)
	r.want(1)
}

func TestFeishuLeavesOutWorkHeNeedNotHearOf(t *testing.T) {
	for name, run := range map[string]func(*awayRig) int{
		"他在网页上看过了": func(r *awayRig) int {
			res := r.handsOver("重写手册", 12*time.Minute)
			r.answers(res, "写好了")
			reply := unreadReply(r.T, r.h, res.ThreadID)
			if reply == "" {
				r.Fatal("做得久的没有算未读")
			}
			if w := r.web("POST", "/api/v1/threads/"+string(res.ThreadID)+"/seen?reply="+reply, nil); w.Code != 200 {
				r.Fatal(w.Code, w.Body)
			}
			return 0
		},
		"一会儿就做完": func(r *awayRig) int {
			r.answers(r.handsOver("重写手册", 4*time.Minute), "写好了")
			return 0
		},
		"关了这一类": func(r *awayRig) int {
			r.preferences([]string{noticeDone}, nil)
			r.answers(r.handsOver("重写手册", 12*time.Minute), "写好了")
			return 0
		},
		"关了飞书通知": func(r *awayRig) int {
			r.settings(map[string]any{"private_notices": false})
			r.answers(r.handsOver("重写手册", 12*time.Minute), "写好了")
			return 0
		},
		"他说过做完告诉他，只说一次": func(r *awayRig) int {
			res := r.handsOver("重写手册", 12*time.Minute)
			r.asks(res, map[string]any{"action": "tell_when_done"})
			r.answers(res, "写好了")
			r.tick(time.Second)
			return 1
		},
		"没做完只发原来那张": func(r *awayRig) int {
			r.fail(r.handsOver("重写手册", 12*time.Minute), domain.ErrAPI5xx, "503")
			return 1
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := started(t)
			n := run(r)
			r.wait(time.Minute)
			r.wait(time.Minute)
			r.want(n)
		})
	}
}

// What got done before Alex told this stays where it is, and so does it before he
// switched notices on.
func TestFeishuDoesNotBringUpWorkDoneBefore(t *testing.T) {
	r := started(t)
	if _, err := r.h.store.Writer().ExecContext(t.Context(), `DELETE FROM system_state WHERE key=?`, doneSinceKey); err != nil {
		t.Fatal(err)
	}
	r.answers(r.handsOver("上个月的活", 12*time.Minute), "写好了")
	r.wait(time.Minute)
	r.wait(time.Minute)
	r.want(0)
}

func TestFeishuSeveralDoneOnOneCard(t *testing.T) {
	r := started(t)
	for _, what := range []string{"一", "二", "三", "四"} {
		r.answers(r.handsOver("第"+what+"件", 12*time.Minute), what+"好了")
	}
	r.wait(time.Minute)
	r.want(1, "4 件事做完了", "一好了", "四好了")
	if strings.Contains(r.cards()[0], "在等你") || strings.Contains(r.cards()[0], "停下的") {
		t.Fatal(r.cards()[0])
	}
}

func TestFeishuAsksInsteadOfSayingDone(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出做完")
	began(t, r.h, 12*time.Minute)
	r.asks(res)
	r.wait(time.Minute)
	r.wait(time.Minute)
	r.want(1, "先发哪一版")
}

// The executor is told to ask, rather than have a question stand at the end of an answer.
func TestExecutorIsToldToAskAtTheEnd(t *testing.T) {
	h, mac := ownerDesk(t)
	sayOnWeb(viaLocal)(t, h, "", "改标题")
	if cmd := mac.dispatched(1); !strings.Contains(cmd.PrefixBlock, "用 "+protocol.ChoiceTool+" 问") {
		t.Fatal(cmd.PrefixBlock)
	}
}
