package hub

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func TestDeskShortcutAndTimeline(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCC)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	d := sorted(t, r.h)
	const title = "整理值班手册"
	res := webCall(t, r.h, "POST", "/api/v1/chat/send", map[string]any{
		"prompt": title, "harness": "cc", "from_chat_page": true,
	}, viaDomain)
	if res.Code != 200 {
		t.Fatal(res.Body)
	}
	first := r.mac.dispatched(1)
	r.ends(first, "原来的回答")
	d.says(decide.Say, title, .51)
	got := r.says("再补交接人", nil)
	if got.ThreadID != first.ThreadID || got.RouteConfidence != .51 || got.Asking != nil {
		t.Fatalf("follow-up: %+v", got)
	}
	r.desk = readDesk(t.Context(), r.h).Thread
	r.ends(r.work(first.ThreadID, 2), "已经补好了")
	r.quiet(0)
	rows := timelineOf(t, r.h, "").Rows
	if len(rows) != 2 || rows[0].Text != "再补交接人" || rows[0].Route == nil || !rows[0].Route.Movable || rows[1].Text != "已经补好了" {
		t.Fatalf("timeline: %s", reads(rows))
	}
	for i, c := range []struct {
		verb, target string
		sure         float64
	}{
		{decide.New, "", .99}, {decide.Say, title, .5}, {decide.Which, "", .98},
		{decide.Overall, "", .99}, {decide.Chat, "", .98}, {decide.Recap, "", .98},
	} {
		d.says(c.verb, c.target, c.sure)
		words := fmt.Sprintf("另一句话 %d", i)
		next := r.says(words, nil)
		if next.ThreadID != r.desk || next.Asking != nil {
			t.Fatalf("%s: %+v", c.verb, next)
		}
		cmd := r.turn(i + 1)
		if i == 0 {
			r.told(cmd, "本人从首页直接接着这条对话说了", title, "再补交接人")
		}
		r.settles(cmd, "done", "", eventAbout(t, cmd, words))
		r.ends(cmd, "好了")
	}
	events, err := r.h.store.DeskEvents(t.Context(), store.DeskOpen)
	if err != nil || len(events) != 0 {
		t.Fatalf("unsettled: %+v %v", events, err)
	}
	if err := switchDesk(t.Context(), r.h, false); err != nil {
		t.Fatal(err)
	}
	if all := reads(timelineOf(t, r.h, "").Rows); !strings.Contains(all, "原来的回答") || !strings.Contains(all, title) {
		t.Fatalf("desk off: %s", all)
	}
}

func TestDeskShortcutEarlierAndTimeout(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCC)
	old := r.says("写个悬疑小说开头，主角是修空调的", map[string]any{"force_new_session": true})
	r.ends(r.work(old.ThreadID, 1), "老周说，空调不会撒谎。")
	for i := range 9 {
		next := r.says(fmt.Sprintf("单独查第%d件", i), map[string]any{"force_new_session": true})
		r.ends(r.work(next.ThreadID, 1), "办好了")
	}
	d := sorted(t, r.h)
	const words = "修空调那小说 女主给起个名"
	d.mu.Lock()
	d.where = map[string]string{words: "悬疑小说开头"}
	d.mu.Unlock()
	d.says(decide.New, "", .99)
	got := r.says(words, nil)
	if got.ThreadID != old.ThreadID || got.RouteConfidence != .9 {
		t.Fatalf("earlier: %+v", got)
	}
	r.ends(r.work(old.ThreadID, 2), "好的")
	d.mu.Lock()
	d.hang = make(chan struct{})
	d.mu.Unlock()
	defer close(d.hang)
	began := time.Now()
	got = r.says("再问一件事", map[string]any{"external_msg_id": "web_timeout"})
	if elapsed := time.Since(began); got.ThreadID != readDesk(t.Context(), r.h).Thread || got.Asking != nil || elapsed > placePatience+time.Second {
		t.Fatalf("timeout: %s %+v", elapsed, got)
	}
	log, err := r.h.store.RouteFor(t.Context(), "web_timeout")
	if err != nil || log.Classification == nil || !log.Classification.Asked || log.Classification.Reason != "timeout" || log.MS < 1000 {
		t.Fatalf("timeout record: %+v, %+v, %v", log, log.Classification, err)
	}
}

func TestDeskMixedEntriesInOneTurn(t *testing.T) {
	h, _ := ownerDesk(t)
	air := newStopDevice(t, h, "air", runs(domain.HarnessCodex))
	res := chat(t, h, "没有来源的旧消息", map[string]string{"harness": "codex", "node": "air"})
	cmd := air.dispatched(1)
	air.works(cmd, "cli-1")
	if err := switchDesk(t.Context(), h, true); err != nil {
		t.Fatal(err)
	}
	sayInFeishu(t, h, "", "飞书补充的")
	if err := sayNow(t.Context(), h, waitingIn(t, h, res.ThreadID)[0].ID, webOwner); err != nil {
		t.Fatal(err)
	}
	w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": res.ThreadID, "prompt": "对话页补充的", "from_chat_page": true}, viaDomain)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	wantTimeline(t, h, "网页：没有来源的旧消息 [running]", "飞书：飞书补充的 [running]")
	air.answers(cmd, "改完了")
	wantTimeline(t, h, "网页：没有来源的旧消息 [done]", "飞书：飞书补充的 [done]", "答：改完了 ← 没有来源的旧消息、飞书补充的")
}

func TestDeskShortcutBusyAndStop(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCC)
	const title = "核对发布清单"
	job := r.says(title, map[string]any{"force_new_session": true})
	r.mac.begins(r.work(job.ThreadID, 1))
	d := sorted(t, r.h)
	d.says(decide.Say, title, .69)
	first := r.says("补上检查时间", nil)
	r.desk = first.ThreadID
	if r.desk == job.ThreadID || r.desk != readDesk(t.Context(), r.h).Thread || first.Asking != nil {
		t.Fatalf("unsure: %+v", first)
	}
	d.says(decide.Say, title, .7)
	// The desk is busy and another takes the seat. What the words are clearly about goes there.
	if res := r.says("补上签字人", nil); res.ThreadID != job.ThreadID || !res.Held || res.Asking != nil || readDesk(t.Context(), r.h).Thread == r.desk {
		t.Fatalf("busy: %+v", res)
	}
	d.says(decide.Stop, title, .99)
	if res := r.says("清单那件停下", nil); res.ThreadID != job.ThreadID || res.RouteAction != "stopped" {
		t.Fatalf("stop: %+v", res)
	}
}

func TestDeskManualRunnerAndReceipt(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex, domain.HarnessCC)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r.says("先理一下思路", nil)
	first := r.turn(1)
	r.settles(first, "done", "", eventAbout(t, first, "先理一下思路"))
	r.ends(first, "好了")
	w := webCall(t, r.h, "POST", "/api/v1/chat/send", map[string]any{
		"thread_id": r.desk, "prompt": "换个角度看", "harness": "cc", "model": "opus",
	}, viaDomain)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	next := r.turn(2)
	if first.Harness != domain.HarnessCodex || next.Harness != domain.HarnessCC || next.Model != "opus" {
		t.Fatalf("desk executor: %s -> %s %s", first.Harness, next.Harness, next.Model)
	}
	r.settles(next, "done", "", eventAbout(t, next, "换个角度看"))
	r.ends(next, "看完了")
	if _, err := r.h.receipt(t.Context(), SendRequest{Channel: "web", ownerBinding: webOwner, FromChatPage: true, Prompt: "对话页里的指令"}, "", "对话页里的回执"); err != nil {
		t.Fatal(err)
	}
	if got := reads(timelineOf(t, r.h, "").Rows); strings.Contains(got, "对话页里") || !strings.Contains(got, "看完了") {
		t.Fatal(got)
	}
}

func TestDeskClassificationRecord(t *testing.T) {
	for _, tc := range []struct {
		reason, choice string
		sure           float64
		asked          bool
	}{
		{"off", "", 0, false}, {"error", "", 0, true}, {"desk", decide.New, .97, true}, {"unsure", decide.New, .35, true},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			r := newDeskRig(t, domain.HarnessCC)
			if tc.asked {
				d := sorted(t, r.h)
				d.says(decide.New, "", tc.sure)
				d.mu.Lock()
				d.down = tc.reason == "error"
				d.mu.Unlock()
			}
			r.says("查一下天气", map[string]any{"external_msg_id": "web_probe"})
			log, err := r.h.store.RouteFor(t.Context(), "web_probe")
			if err != nil || log.Choice != decide.Say+"_"+string(r.desk) {
				t.Fatalf("route: %+v %v", log, err)
			}
			c := log.Classification
			if c == nil || c.Asked != tc.asked || c.Reason != tc.reason || c.Choice != tc.choice || c.Sure != tc.sure {
				t.Fatalf("classification: %+v", c)
			}
		})
	}
}
