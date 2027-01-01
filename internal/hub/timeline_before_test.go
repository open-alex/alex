package hub

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// cutIn is the owner saying something while an executor writes: it leaves what it
// had written at that and goes on with both.
func (d *stopDevice) cutIn(cmd protocol.DispatchCommandParams, wrote string, say func()) {
	d.t.Helper()
	d.says(cmd, "at "+wrote, wrote)
	say()
	insertWaiting(d.t, d.h, cmd.ThreadID)
	d.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": wrote, "goes_on": true, "unfinished": true}))
}

func (d *stopDevice) looksAt(cmd protocol.DispatchCommandParams, what string) {
	d.t.Helper()
	step := ending(cmd, map[string]any{"id": "trn_" + what, "kind": "command", "tool": "Bash", "target": what, "status": "ok"})
	d.event(cmd.SessionID, protocol.EventToolStarted, step)
	d.event(cmd.SessionID, protocol.EventToolCompleted, step)
}

// wantWhole opens what he said last before the row, and compares all that was
// answered to it: what came first and the words that stand for it.
func wantWhole(t *testing.T, h *Hub, asked, text string, before ...string) timelineWholeView {
	t.Helper()
	for _, r := range timelineOf(t, h, "").Rows {
		if len(r.To) == 0 || r.To[len(r.To)-1].Text != asked {
			continue
		}
		id := r.ID
		if r.Wrote != "" {
			id = string(r.Wrote)
		}
		v := wholeOf(t, h, id)
		var got []string
		for _, b := range v.Before {
			got = append(got, b.Text)
		}
		if v.Text != text || strings.Join(got, "|") != strings.Join(before, "|") {
			t.Errorf("to %q it answered %q and then %q, not %q and %q", asked, got, v.Text, before, text)
		}
		if len(before) > 0 && r.Kind == "answer" && !r.More {
			t.Errorf("nothing says that there is more than %q", r.Text)
		}
		return v
	}
	t.Fatalf("no answer to %q:\n%s", asked, reads(timelineOf(t, h, "").Rows))
	return timelineWholeView{}
}

// All of an answer is also what was written before he cut in, each part with what
// was done for it, and nothing of any other turn.
func TestTheWholeAnswerBeginsBeforeHeCutIn(t *testing.T) {
	h, _ := ownerDesk(t)
	air := newStopDevice(t, h, "air", runs(domain.HarnessCodex))
	tid := chat(t, h, "整理手册", map[string]string{"harness": "codex", "node": "air"}).ThreadID
	tells := func(text string) func() { return func() { sayOnWeb(viaDomain)(t, h, tid, text) } }
	first := air.dispatched(1)
	air.works(first, "cli-1")
	air.looksAt(first, "ls")
	air.cutIn(first, "手册分三章，第二", tells("再加一节"))
	air.looksAt(first, "cat")
	air.cutIn(first, "加好了，在第", tells("写短一点"))
	air.answers(first, "短了一半")
	wantTimeline(t, h, "网页：整理手册 [done]", "域名：再加一节 [done]", "域名：写短一点 [done]", "答：短了一半（还有全文） ← 整理手册、再加一节、写短一点")
	v := wantWhole(t, h, "写短一点", "短了一半", "手册分三章，第二", "加好了，在第")
	if len(v.ToolRuns) != 2 || len(v.Before) != 2 || v.ToolRuns[0].MessageID != string(v.Before[0].ID) || v.ToolRuns[1].MessageID != string(v.Before[1].ID) {
		t.Errorf("%+v\n%+v", v.Before, v.ToolRuns)
	}

	tells("核对账单")()
	air.answers(air.dispatched(2), "都对得上")
	wantWhole(t, h, "核对账单", "都对得上")
	if w := webCall(t, h, "GET", "/api/v1/timeline/"+timelineOf(t, h, "").Rows[5].ID, nil, viaDomain); strings.Contains(w.Body.String(), `"before"`) {
		t.Errorf("there is nothing before it: %s", w.Body)
	}

	tells("再查一下发票")()
	third := air.dispatched(3)
	air.cutIn(third, "一月的开过了，", tells("也看二月"))
	air.says(third, "last", "二月的还")
	air.fails(third, domain.ErrNotRun, "exit 1")
	waitForCondition(t, 5*time.Second, func() bool { rows := timelineOf(t, h, "").Rows; return rows[len(rows)-1].Kind == "failed" }, "it to break off")
	wantWhole(t, h, "也看二月", "二月的还", "一月的开过了，")
	wantWhole(t, h, "核对账单", "都对得上")
}

// What he took back or put somewhere else is not to be had here any more, and
// neither is what was written while there was nothing else to answer.
func TestTheWholeAnswerLeavesOutWhatIsGone(t *testing.T) {
	h, _ := ownerDesk(t)
	air := newStopDevice(t, h, "air", runs(domain.HarnessCodex))
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "codex"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	recall := func(id string) {
		t.Helper()
		if _, err := h.HandleFeishuRecall(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	tellFeishu(t, h, "om_first", "查一下晚饭吃什么")
	cmd := air.dispatched(1)
	air.looksAt(cmd, "菜谱")
	air.cutIn(cmd, "晚饭可以吃面，", func() { tellFeishu(t, h, "om_later", "顺便看看明天的天气") })
	air.cutIn(cmd, "明天晴，", func() { tellFeishu(t, h, "om_last", "后天呢") })
	air.looksAt(cmd, "天气")
	air.answers(cmd, "后天有雨")
	id := wantWhole(t, h, "后天呢", "后天有雨", "晚饭可以吃面，", "明天晴，").ID
	recall("om_later")
	wantWhole(t, h, "后天呢", "后天有雨", "晚饭可以吃面，", "明天晴，")
	recall("om_first")
	if v := wantWhole(t, h, "后天呢", "后天有雨"); len(v.ToolRuns) != 1 || v.ToolRuns[0].Target != "天气" {
		t.Errorf("%+v", v.ToolRuns)
	}
	recall("om_last")
	if w := webCall(t, h, "GET", "/api/v1/timeline/"+string(id), nil, viaDomain); w.Code != http.StatusNotFound {
		t.Errorf("he took all of it back: %d %s", w.Code, w.Body)
	}
}

// Whoever takes a turn over goes on with it: what the first one wrote comes first.
// What a lost device still says when he has gone on elsewhere belongs to the turn
// it had, and takes nothing from the one that goes on.
func TestTheWholeAnswerKeepsTurnsApart(t *testing.T) {
	t.Run("另一个执行器接手", func(t *testing.T) {
		h, mac := ownerDesk(t)
		if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "agy"}}, "is_default": true}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		another(t, h, "统计慢查询", nil)
		first := mac.dispatched(1)
		mac.says(first, "1", "先看支付服务，")
		mac.fails(first, domain.ErrRateLimit, "429")
		second := mac.dispatched(2)
		if second.SessionID == first.SessionID {
			t.Fatal("nobody took over")
		}
		mac.answers(second, "慢查询有三条")
		wantTimeline(t, h, "网页：统计慢查询 [done]", "答：慢查询有三条（还有全文） ← 统计慢查询")
		wantWhole(t, h, "统计慢查询", "慢查询有三条", "先看支付服务，")
	})
	for name, late := range map[string]func(*stopDevice, protocol.DispatchCommandParams){
		"原来那台回来，说完了": func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.answers(cmd, "原来那台也整理好了")
		},
		"原来那台回来，只说了半句": func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.says(cmd, "1", "原来那台也整理好了")
			mac.killed(cmd)
		},
	} {
		for _, first := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s，先说的是它：%t", name, first), func(t *testing.T) {
				h, mac := ownerDesk(t)
				laptop := newStopDevice(t, h, "laptop")
				tid := chat(t, h, "整理手册", map[string]string{"harness": "cc", "node": "mac"}).ThreadID
				lost := mac.dispatched(1)
				mac.works(lost, "cli-mac")
				mac.drop()
				chat(t, h, "接着整理", map[string]string{"harness": "cc", "node": "laptop", "thread_id": string(tid)})
				next := laptop.dispatched(1)
				laptop.works(next, "cli-laptop")
				back := func() {
					mac.connect(lost.SessionID)
					late(mac, lost)
					waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(openThread(t, h, tid).said(), "原来那台也整理好了") }, "the late words")
				}
				if first {
					back()
				}
				laptop.answers(next, "整理好了")
				waitForCondition(t, 5*time.Second, func() bool {
					return strings.Contains(reads(timelineOf(t, h, "").Rows), "答：整理好了 ← 接着整理")
				}, "the answer")
				if !first {
					back()
				}
				wantWhole(t, h, "接着整理", "整理好了")
				wantWhole(t, h, "整理手册", "原来那台也整理好了")
			})
		}
	}
	t.Run("没做完的，Alex 接着做完", func(t *testing.T) {
		d := newOpenDesk(t)
		chat(t, d.h, "整理值班手册", withCC(nil))
		cmd := d.next()
		d.mac.says(cmd, "1", "先写了第一章，")
		d.breaks(cmd)
		wantWhole(t, d.h, "整理值班手册", "先写了第一章，")
		d.handOver("", newOnWeb(viaDomain), nil)
		d.finishes(d.carries(), "手册分三章")
		wantWhole(t, d.h, "整理值班手册", "手册分三章")
	})
	t.Run("到点了自己接着做", func(t *testing.T) {
		k := newTimer(t)
		says := func(cmd protocol.DispatchCommandParams, text string) {
			k.event(cmd, protocol.EventAssistantDelta, map[string]any{"text": text, "part": "1"})
			k.event(cmd, protocol.EventAssistantMessage, map[string]any{"text": text, "goes_on": true})
		}
		first := k.send("起个猫的名字，两分钟后再提醒我喂药", nil, nil)
		says(first, "我先想想。")
		k.does(first, "叫年糕吧", func() { k.later(first, map[string]any{"then": "给猫喂药", "answer_only": true}) })
		wake := k.due()
		says(wake, "看一下时间。")
		k.does(wake, "该给年糕喂药了", nil)
		wantWhole(t, k.h, "起个猫的名字，两分钟后再提醒我喂药", "叫年糕吧", "我先想想。")
		rows := timelineOf(t, k.h, "").Rows
		if v := wholeOf(t, k.h, rows[len(rows)-1].ID); v.Text != "该给年糕喂药了" || len(v.Before) != 1 || v.Before[0].Text != "看一下时间。" {
			t.Errorf("%+v", v)
		}
	})
}
