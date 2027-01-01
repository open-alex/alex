package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// remindMe begins a conversation with a reminder in two minutes.
func (k *timer) remindMe(text, what string) string {
	k.Helper()
	first := k.send(text, nil, nil)
	var receipt string
	k.does(first, "好", func() {
		receipt = k.later(first, map[string]any{"then": what, "answer_only": true})["receipt"].(string)
	})
	return receipt
}

// board is what the owner finds on the progress page about a mission.
func (k *timer) board(id domain.MissionID) (lane string, item ProgressItem) {
	k.Helper()
	p, err := k.h.progress(k.Context())
	if err != nil {
		k.Fatal(err)
	}
	for name, items := range map[string][]ProgressItem{"正在做": p.Doing, "等你": p.Owner, "等条件": p.Waiting, "已回复": p.Replied, "刚完成": p.Done, "待开始": p.Idle} {
		for _, it := range items {
			if it.Mission == id {
				return name, it
			}
		}
	}
	return "", item
}

func (k *timer) lastWords() string {
	k.Helper()
	list := k.page()
	return list[len(list)-1].Content
}

// A reminder reads like one, and once it is said nothing is left to check.
func TestReminderIsDoneOnceItIsSaid(t *testing.T) {
	k := newTimer(t)
	const said = "先帮我想个猫的名字，两分钟后再提醒我给猫喂药"
	if receipt := k.remindMe(said, "给猫喂药"); receipt != "09:02 提醒你：给猫喂药" {
		t.Fatalf("receipt %q", receipt)
	}
	mid := mustThread(t, k.h, k.tid).MissionID
	// The list has room for the first clause of what he said. What he will be
	// reminded of stands with the wait.
	lane, it := k.board(mid)
	if lane != "等条件" || it.Title != "先帮我想个猫的名字" || it.Detail != "等待09:02" {
		t.Fatalf("%s %+v", lane, it)
	}
	if p, err := k.h.progress(t.Context()); err != nil || !slices.ContainsFunc(p.Conditions, func(w WaitInfo) bool { return w.ID == it.WaitID && w.Action == "给猫喂药" }) {
		t.Fatalf("nothing says what it is for: %v %+v", err, p.Conditions)
	}
	wake := k.due()
	k.wantIn(wake.UserPrompt, "到点了", "「给猫喂药」", "只读")
	k.wantOut(wake.UserPrompt, "登记的等待条件", "Hub 已核验", "说明依据", "mis_")
	if got := k.lastWords(); got != "到点了。" {
		t.Errorf("the page says %q", got)
	}
	k.h.tickControls(t.Context())
	if lane, it := k.board(mid); lane != "正在做" || it.Detail == "已提醒" {
		t.Errorf("filed under %q while it is being said: %+v", lane, it)
	}
	k.does(wake, "该给猫喂药啦", nil)
	if lane, it := k.board(mid); lane != "刚完成" || it.Detail != "已提醒" {
		t.Fatalf("%s %+v", lane, it)
	}
	if got := k.lastWords(); got != "该给猫喂药啦" {
		t.Errorf("something was added: %q", got)
	}
	// The conversation goes on like any other, with the next reminder too.
	next := k.send("十分钟后再提醒我看看它吃了没", map[string]any{"permission_mode": k.shown()}, nil)
	if !next.ChatNetwork || next.PermissionMode != domain.PermAuto {
		t.Fatalf("%+v", next)
	}
	k.does(next, "好", func() {
		if got := k.later(next, map[string]any{"then": "看看猫吃了没", "answer_only": true, "seconds": 600})["receipt"]; got != "09:13 提醒你：看看猫吃了没" {
			t.Errorf("receipt %q", got)
		}
	})
}

// What has to be worked on is not done just because something was said.
func TestWorkPutOffStaysOpen(t *testing.T) {
	k := newTimer(t)
	first := k.send("明天上午九点接着整理日志", nil, nil)
	k.does(first, "好", func() {
		got := k.later(first, map[string]any{"then": "继续整理日志", "seconds": 0, "at": time.Date(2026, 12, 25, 9, 0, 0, 0, time.Local).Format(time.RFC3339)})["receipt"].(string)
		if !strings.HasPrefix(got, "12-25 09:00 接着做：继续整理日志") {
			t.Errorf("receipt %q", got)
		}
	})
	mid := mustThread(t, k.h, k.tid).MissionID
	setTestNow(k.h, k.h.now().Add(24*time.Hour))
	wake := k.due()
	k.wantIn(wake.UserPrompt, "继续整理日志", "原定 09:00，现在已经 09:03")
	k.does(wake, "还差两份", nil)
	if lane, _ := k.board(mid); lane == "" || lane == "刚完成" {
		t.Fatalf("in %q", lane)
	}
	// What he says next is not read together with the request he made then.
	k.call("POST", "/api/v1/missions/"+string(mid)+"/instruct", map[string]any{"instruction": "先核对最后两份", "thread_id": k.tid})
	next := k.heard().UserPrompt
	k.wantIn(next, "继续整理日志", "先核对最后两份")
	if strings.Contains(next, "明天上午九点") {
		t.Errorf("asked for it a second time: %q", next)
	}
}

// "Every two minutes until I say stop" goes on by itself, with the same thing and
// no more rights, but not for ever.
func TestAWakeMayPutTheSameThingOffAgain(t *testing.T) {
	k := newTimer(t)
	k.remindMe("每两分钟提醒我坐直，直到我说停", "坐直")
	mid := mustThread(t, k.h, k.tid).MissionID
	again := map[string]any{"answer_only": false}
	for n := range maxRenewals {
		wake := k.due()
		if wake.PermissionMode != domain.PermPlan || !strings.Contains(wake.UserPrompt, "「坐直」") {
			t.Fatalf("%d: %+v", n, wake)
		}
		k.does(wake, "坐直", func() {
			wait := k.later(wake, again)["wait_id"]
			if out := k.later(wake, again); out["repeated"] != true || out["wait_id"] != wait {
				t.Fatalf("one wake put it off twice: %v", out)
			}
		})
	}
	told := 0
	for _, m := range k.page() {
		if m.SenderID == receiptSender {
			told++
		}
	}
	if told != 1 {
		t.Errorf("%d receipts for one request", told)
	}
	wake := k.due()
	k.does(wake, "还要继续提醒吗", func() {
		args := map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "坐直", "answer_only": true}
		if _, refused := calls(t, k.h, wake, ownerRequestTool, args); !strings.Contains(refused, "本人再说一声") {
			t.Fatalf("goes on for ever: %q", refused)
		}
	})
	if lane, _ := k.board(mid); lane != "刚完成" {
		t.Fatalf("in %q", lane)
	}
}

// "Tell me three times" is counted by Alex. What the model writes about it, or
// which executor it is by then, does not make it four.
func TestAlexCountsTheTimes(t *testing.T) {
	k := newTimer(t)
	first := k.send("每隔两分钟报一下 tick.log 几行，报三次就行", nil, nil)
	k.does(first, "好", func() {
		if got := k.later(first, map[string]any{"then": "报一下 tick.log 几行", "answer_only": true, "times": 3})["receipt"]; got != "09:02 提醒你：报一下 tick.log 几行（共 3 次）" {
			t.Errorf("receipt %q", got)
		}
	})
	mid := mustThread(t, k.h, k.tid).MissionID
	for n, now := range []string{"这是第 1 次，共 3 次", "这是第 2 次，共 3 次"} {
		wake := k.due()
		k.wantIn(wake.UserPrompt, "「报一下 tick.log 几行」", now, "登记下一次")
		k.does(wake, "12 行", func() { k.later(wake, map[string]any{"then": "报一下 tick.log 几行 ", "times": 9}) })
		if p, err := k.h.progress(t.Context()); err != nil || len(p.Conditions) == 0 || p.Conditions[0].Action != fmt.Sprintf("报一下 tick.log 几行 · 第 %d 次，共 3 次", n+2) {
			t.Fatalf("on the page: %+v %v", p.Conditions, err)
		}
	}
	taken := k.send("换 Claude 接着聊", map[string]any{"harness": "cc"}, nil)
	k.does(taken, "好", nil)
	wake := k.due()
	k.wantIn(wake.UserPrompt, "这是第 3 次，共 3 次", "最后一次")
	k.does(wake, "14 行", func() {
		args := map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "报一下 tick.log 几行", "answer_only": true}
		if _, refused := calls(t, k.h, wake, ownerRequestTool, args); !strings.Contains(refused, "说好的 3 次") {
			t.Fatalf("a fourth time: %q", refused)
		}
	})
	if lane, _ := k.board(mid); lane != "刚完成" {
		t.Fatalf("in %q", lane)
	}
}

func TestOwnerEndsARepeatedReminder(t *testing.T) {
	k := newTimer(t)
	k.remindMe("每两分钟提醒我坐直，直到我说停", "坐直")
	mid := mustThread(t, k.h, k.tid).MissionID
	wake := k.due()
	k.does(wake, "坐直", func() { k.later(wake, nil) })
	stop := k.send("好了不用提醒了", nil, nil)
	k.does(stop, "好，不提醒了", func() {
		if got := asks(t, k.h, stop, map[string]any{"action": "cancel_wait"})["receipt"]; got != "已取消 09:05 的提醒。" {
			t.Errorf("receipt %q", got)
		}
	})
	if lane, it := k.board(mid); lane != "刚完成" || it.Detail != "已取消提醒" {
		t.Fatalf("%s %+v", lane, it)
	}
	setTestNow(k.h, k.h.now().Add(time.Hour))
	k.h.tickControls(t.Context())
	k.quiet()
}

// He is reminded every two minutes and stops it while it is being said. That is how
// one ends an alarm, so it does not ring again, wherever he says so. What is only
// said once, or is work, stops like any other turn.
func TestStoppingARepeatedReminderEndsIt(t *testing.T) {
	button := func(k *timer) string {
		var v struct{ Message string }
		if err := json.Unmarshal(k.call("POST", "/api/v1/threads/"+string(k.tid)+"/interrupt", map[string]any{"reason": "web"}), &v); err != nil {
			k.Fatal(err)
		}
		return v.Message
	}
	says := func(k *timer, path string, more map[string]any) string {
		body := map[string]any{"prompt": "/stop"}
		maps.Copy(body, more)
		var v SendResult
		if err := json.Unmarshal(k.call("POST", path, body), &v); err != nil {
			k.Fatal(err)
		}
		return v.StatusText
	}
	const over, title = "正在停止。后面的提醒也不再响。", "停的是「每两分钟提醒我坐直」。"
	for _, tc := range []struct {
		name    string
		stop    func(*timer) string
		wait    map[string]any
		renewed bool
		says    string
		rings   bool
	}{
		{"停止按钮", button, map[string]any{"answer_only": true}, true, over, false},
		{"对话里说停", func(k *timer) string { return says(k, "/api/v1/chat/send", map[string]any{"thread_id": k.tid}) }, map[string]any{"answer_only": true}, true, over, false},
		{"首页说停", func(k *timer) string { return says(k, "/api/v1/intake/send", nil) }, map[string]any{"answer_only": true}, true, title + over, false},
		{"飞书说停", func(k *timer) string { return tellFeishu(k.T, k.h, "om_stop", "/stop").StatusText }, map[string]any{"answer_only": true}, true, title + over, false},
		{"还没登记下一次", button, map[string]any{"answer_only": true, "times": 3}, false, over, false},
		{"只提醒一次", button, map[string]any{"answer_only": true}, false, "正在停止。", false},
		{"反复接着做", button, nil, true, "正在停止。09:05 还会接着做，不要了就说一声。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k := newTimer(t)
			first := k.send("每两分钟提醒我坐直", nil, nil)
			args := map[string]any{"then": "坐直"}
			maps.Copy(args, tc.wait)
			k.does(first, "好", func() { k.later(first, args) })
			mid := mustThread(t, k.h, k.tid).MissionID
			wake := k.due()
			k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			if tc.renewed {
				k.later(wake, nil)
			}
			if got := tc.stop(k); got != tc.says {
				t.Errorf("says %q", got)
			}
			k.event(wake, protocol.EventSessionError, map[string]any{"stopped": true})
			want := "已停止。" + strings.TrimPrefix(tc.says, "正在停止。")
			if strings.HasSuffix(tc.says, over) {
				want = "已停止，后面的提醒也不再响。"
			}
			if got := k.lastWords(); got != want {
				t.Errorf("the conversation says %q", got)
			}
			if row, err := k.h.store.OutboxByKey(t.Context(), "feishu-reply-om_stop"); err == nil {
				var p OutboxPayload
				_ = json.Unmarshal([]byte(row.PayloadJSON), &p)
				if card, _ := howStopsGo(t.Context(), k.h, p.Stops); card != title+want {
					t.Errorf("the card in Feishu says %q", card)
				}
			}
			if tc.rings {
				k.due()
				return
			}
			setTestNow(k.h, k.h.now().Add(time.Hour))
			k.h.tickControls(t.Context())
			k.quiet()
			if lane, _ := k.board(mid); lane != "刚完成" {
				t.Errorf("in %q", lane)
			}
		})
	}
}

// The next time was put down just as he pressed stop, or the turn was over by then.
func TestARepeatedReminderAndItsStopCross(t *testing.T) {
	for _, tc := range []struct {
		name string
		goes func(*timer, protocol.DispatchCommandParams)
		says string
	}{
		{"停止之后才登记", func(k *timer, wake protocol.DispatchCommandParams) {
			k.stops()
			k.later(wake, nil)
			k.event(wake, protocol.EventSessionError, map[string]any{"stopped": true})
		}, "已停止，后面的提醒也不再响。"},
		{"停止时刚好说完", func(k *timer, wake protocol.DispatchCommandParams) {
			k.later(wake, nil)
			k.stops()
			k.event(wake, protocol.EventSessionCompleted, map[string]any{})
		}, "后面的提醒也不再响。"},
		{"下一次也已经到点", func(k *timer, wake protocol.DispatchCommandParams) {
			k.later(wake, nil)
			setTestNow(k.h, k.h.now().Add(3*time.Minute))
			k.h.tickControls(k.Context())
			k.quiet()
			k.stops()
			k.event(wake, protocol.EventSessionError, map[string]any{"stopped": true})
		}, "已停止，后面的提醒也不再响。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k := newTimer(t)
			k.remindMe("每两分钟提醒我坐直，直到我说停", "坐直")
			wake := k.due()
			k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			tc.goes(k, wake)
			if k.told(tc.says) != 1 {
				t.Errorf("the conversation says %q", k.lastWords())
			}
			setTestNow(k.h, k.h.now().Add(time.Hour))
			k.h.tickControls(t.Context())
			k.quiet()
		})
	}
}

// His device goes away while it says one, and he goes on at another. Its turn is
// ended once it is back, but he has not stopped anything.
func TestGoingOnElsewhereStopsNoReminder(t *testing.T) {
	k := newTimer(t)
	k.second()
	k.remindMe("每两分钟提醒我坐直，直到我说停", "坐直")
	wake := k.due()
	k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
	k.later(wake, nil)
	back := k.away()
	talk := k.send("那边关机了，这边接着聊", map[string]any{"node": "Second"}, nil)
	k.does(talk, "好的", nil)
	back()
	k.event(wake, protocol.EventSessionError, map[string]any{"stopped": true})
	if next := k.due(); next.SessionID != talk.SessionID {
		t.Fatalf("%+v", next)
	}
}

// Nor has he when he goes on in a terminal while it says one. It comes again once
// the conversation is handed back.
func TestGoingOnInATerminalStopsNoReminder(t *testing.T) {
	k := newTimer(t)
	k.remindMe("每两分钟提醒我坐直，直到我说停", "坐直")
	wake := k.due()
	k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
	k.later(wake, nil)
	k.call("POST", "/api/v1/sessions/"+string(wake.SessionID)+"/detach", map[string]any{})
	k.event(wake, protocol.EventSessionError, map[string]any{"stopped": true})
	if got := k.lastWords(); got != "这一轮已停下。这条对话转到终端里继续了，Alex 不再往里写。" {
		t.Errorf("the conversation says %q", got)
	}
	k.call("POST", "/api/v1/sessions/"+string(wake.SessionID)+"/handback", map[string]any{})
	k.wantIn(k.due().UserPrompt, "「坐直」")
}

// The program ends a moment later, and the receipt says so of the reminder as well.
func TestStoppedAtOnceEndsTheReminderToo(t *testing.T) {
	stopSoon = 3 * time.Second
	t.Cleanup(func() { stopSoon = 0 })
	k := newTimer(t)
	k.remindMe("每两分钟提醒我坐直，直到我说停", "坐直")
	wake := k.due()
	k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
	k.later(wake, nil)
	var ends sync.WaitGroup
	ends.Go(func() {
		for range 500 {
			if said, _ := k.h.store.GetSystemState(t.Context(), saidToStop+"om_stop"); said != "" {
				break // the device has been asked, and the receipt waits a little for it
			}
			time.Sleep(10 * time.Millisecond)
		}
		k.event(wake, protocol.EventSessionError, map[string]any{"stopped": true})
	})
	defer ends.Wait()
	if got := tellFeishu(t, k.h, "om_stop", "/stop").StatusText; got != "停的是「每两分钟提醒我坐直」。已停止，后面的提醒也不再响。" {
		t.Errorf("says %q", got)
	}
}

func (k *timer) stops() {
	k.Helper()
	if _, err := k.h.InterruptThread(k.Context(), k.tid, "web"); err != nil {
		k.Fatal(err)
	}
}

// quiet fails if Alex asks anything of the device.
func (k *timer) quiet() {
	k.Helper()
	select {
	case cmd := <-k.cmds:
		k.Fatalf("not expected: %+v", cmd)
	case <-time.After(50 * time.Millisecond):
	}
}

// Telling him needs no executor. If none got to say it, he hears it anyway, once.
func TestReminderIsSaidWithoutAnExecutor(t *testing.T) {
	var back func()
	for _, tc := range []struct {
		name string
		goes func(k *timer)
		back func(k *timer)
	}{
		{"没有额度也没有人能接手", func(k *timer) {
			k.fails(k.due(), "quota_exhausted", "usage limit reached")
		}, nil},
		{"设备不在线", func(k *timer) {
			back = k.away()
			for range 2 {
				setTestNow(k.h, k.h.now().Add(2*time.Minute-10*time.Second))
				k.h.tickControls(k.Context())
			}
			if k.rung("给猫喂药") != 0 {
				k.Fatal("did not wait for the device at all")
			}
			setTestNow(k.h, k.h.now().Add(remindGrace))
			k.h.tickControls(k.Context())
		}, func(k *timer) {
			setTestNow(k.h, k.h.now().Add(10*time.Hour)) // a lid that is shut for the night
			k.h.tickControls(k.Context())
			back()
			k.h.drainPendingMissions(k.Context())
		}},
		{"说到一半设备重启", func(k *timer) {
			wake := k.due()
			k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			open, err := k.h.store.OpenDeliveries(k.Context())
			if err != nil || len(open) != 1 {
				k.Fatal(open, err)
			}
			sess, err := k.h.store.GetSession(k.Context(), wake.SessionID)
			if err != nil || !giveUp(k.Context(), k.h, sess, open[0], orphanOnReturn) {
				k.Fatal(err)
			}
			k.h.tickControls(k.Context())
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTimer(t)
			k.remindMe("先帮我想个猫的名字，两分钟后再提醒我给猫喂药", "给猫喂药")
			mid := mustThread(t, k.h, k.tid).MissionID
			tc.goes(k)
			setTestNow(k.h, k.h.now().Add(time.Hour))
			k.h.tickControls(t.Context())
			k.quiet()
			if n := k.rung("给猫喂药"); n != 1 {
				t.Fatalf("told %d times: %q", n, k.lastWords())
			}
			if tc.back != nil { // it comes to that after all
				tc.back(k)
				wake := k.heard()
				k.wantIn(wake.UserPrompt, "「给猫喂药」", "已经替你告诉过本人")
				k.does(wake, "说过啦", nil)
			} else {
				// Whether that was all he wanted nobody can tell. It is not called done.
				if lane, it := k.board(mid); lane != "等你" || it.Detail == "已提醒" {
					t.Fatalf("in %q: %q", lane, it.Detail)
				}
				k.does(k.send("知道了", nil, nil), "好", nil)
			}
			k.h.tickControls(t.Context())
			if lane, _ := k.board(mid); lane != "刚完成" {
				t.Fatalf("in %q", lane)
			}
			if th := mustThread(t, k.h, k.tid); th.MissionID != "" || th.Status != "completed" {
				t.Fatalf("the conversation is still held by it: %+v", th)
			}
			if n := k.rung("给猫喂药"); n != 1 {
				t.Errorf("told %d times", n)
			}
		})
	}
}

// Once he wants more than to be told, it is work like any other: being told does
// not finish it, and it has no network of its own accord.
func TestAReminderCanBecomeWork(t *testing.T) {
	for name, wants := range map[string]func(*timer, domain.MissionID){
		"在对话里交代": func(k *timer, _ domain.MissionID) {
			cmd := k.send("猫的事你负责到底", nil, nil)
			k.does(cmd, "好", func() { asks(k.T, k.h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "照顾好猫"}) })
			k.does(k.due(), "该喂药了", nil)
		},
		"在事项页改目标": func(k *timer, mid domain.MissionID) {
			k.call("POST", "/api/v1/missions/"+string(mid)+"/revise", map[string]any{"goal": "照顾好猫", "reason": "不只是提醒"})
			setTestNow(k.h, k.h.now().Add(3*time.Minute))
			k.h.tickControls(k.Context()) // asks him first, as with any goal that changed
			k.does(k.send("按新的来", nil, nil), "好", nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			k := newTimer(t)
			k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
			mid := mustThread(t, k.h, k.tid).MissionID
			wants(k, mid)
			k.h.tickControls(t.Context())
			if lane, _ := k.board(mid); lane == "刚完成" {
				t.Error("the work was dropped with the reminder")
			}
			if next := k.send("喂了，接着照顾", nil, nil); next.ChatNetwork {
				t.Error("work got the network of a chat")
			}
		})
	}
}

// He writes on the page of the matter instead of waiting. What he asked for there
// is still his to look at, it does not go away as a reminder that has been said.
func TestAnInstructionInsteadOfAReminder(t *testing.T) {
	k := newTimer(t)
	k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
	mid := mustThread(t, k.h, k.tid).MissionID
	k.call("POST", "/api/v1/missions/"+string(mid)+"/instruct", map[string]any{"instruction": "别等了，现在就写一份照顾猫的清单"})
	k.does(k.due(), "写好了", nil)
	k.h.tickControls(t.Context())
	if lane, item := k.board(mid); lane != "已回复" {
		t.Errorf("filed under %q: %+v", lane, item)
	}
}

// He writes there while he is being told, and then the device is gone. That he has
// been told does not make up for it.
func TestAnInstructionBesideAReminder(t *testing.T) {
	k := newTimer(t)
	k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
	mid := mustThread(t, k.h, k.tid).MissionID
	wake := k.due()
	var reconnect func()
	k.does(wake, "该喂药了", func() {
		k.call("POST", "/api/v1/missions/"+string(mid)+"/instruct", map[string]any{"instruction": "写一份照顾猫的清单", "thread_id": k.tid})
		reconnect = k.away()
	})
	k.h.tickControls(t.Context())
	if lane, item := k.board(mid); lane != "等你" || !strings.HasPrefix(item.Detail, "没做完：TestNode 不在线。") {
		t.Errorf("filed under %q: %+v", lane, item)
	}
	// Reconnecting must not silently replay the instruction just reported
	// to the owner as failed. A separate background project queue may resume.
	reconnect()
	k.h.drainPendingMissions(t.Context())
	items, err := k.h.store.ListMissionMailbox(t.Context(), mid)
	if err != nil || len(items) == 0 {
		t.Fatalf("missing instruction: %v", err)
	}
	last := items[len(items)-1]
	if last.Status != "failed" || last.Instruction != "写一份照顾猫的清单" || last.SessionID != "" {
		t.Fatalf("the offline instruction was lost or retried: %+v", last)
	}
}

// What he wants to be told belongs to no project, and what tells him has no use
// for the tools that act on his accounts.
func TestAReminderIsNoWorkOnAProject(t *testing.T) {
	h, cmds := ownerSite(t)
	id := sayOnWeb(viaDomain)(t, h, "", "两分钟后提醒我给猫喂药").ThreadID
	cmd := nextDispatch(t, cmds)
	// It goes on outside any directory, like those of earlier versions.
	if _, err := h.store.Writer().Exec(`UPDATE sessions SET cwd='',scope_roots_json='[]' WHERE id=?`, cmd.SessionID); err != nil {
		t.Fatal(err)
	}
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "给猫喂药", "answer_only": true})
	projects, err := h.store.HostedProjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if p, bound := h.boundProject(t.Context(), mustThread(t, h, id).MissionID, projects); bound {
		t.Errorf("filed under %s", p.Name)
	}
	if _, refused := calls(t, h, cmd, "alex_extension_list", map[string]any{}); refused != "" {
		t.Fatalf("he cannot use them himself: %s", refused)
	}
	finishReply(t, h, cmd)
	setTestNow(h, h.now().Add(3*time.Minute))
	h.tickControls(t.Context())
	if out, refused := calls(t, h, nextDispatch(t, cmds), "alex_extension_list", map[string]any{}); refused == "" {
		t.Errorf("the wake may use them: %v", out)
	}
}

// What he says through the domain is work of the default project unless he names
// another place, and a reminder he sets there stays with it.
func TestAReminderFromTheDomainStaysWithTheDefaultProject(t *testing.T) {
	h, cmds := ownerSite(t)
	id := sayOnWeb(viaDomain)(t, h, "", "两分钟后提醒我给猫喂药").ThreadID
	asks(t, h, nextDispatch(t, cmds), map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "给猫喂药", "answer_only": true})
	projects, err := h.store.HostedProjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if p, bound := h.boundProject(t.Context(), mustThread(t, h, id).MissionID, projects); !bound || !p.Default {
		t.Errorf("filed under %q, bound: %v", p.Name, bound)
	}
}

// He is talking when the time comes. He is told two minutes later at the latest, and
// what he says then is no answer to a question nobody asked.
func TestReminderOutlastsATalk(t *testing.T) {
	k := newTimer(t)
	first := k.send("两小时后提醒我给猫喂药", nil, nil)
	k.does(first, "好", func() {
		k.later(first, map[string]any{"then": "给猫喂药", "answer_only": true, "seconds": 7200})
	})
	talking := k.send("先讲个故事", nil, nil)
	setTestNow(k.h, k.h.now().Add(2*time.Hour+time.Second))
	k.h.tickControls(t.Context())
	k.quiet()
	if k.rung("给猫喂药") != 0 {
		t.Fatal("talks over the one who is still answering him")
	}
	setTestNow(k.h, k.h.now().Add(2*remindGrace))
	k.h.tickControls(t.Context())
	if k.rung("给猫喂药") != 1 {
		t.Fatalf("not told: %q", k.lastWords())
	}
	k.does(talking, "从前有座山", nil)
	next := k.send("再讲一个", nil, nil)
	k.wantOut(next.UserPrompt, "没等到的条件")
	k.does(next, "山里有座庙", nil)
	k.h.tickControls(t.Context())
	k.wantIn(k.heard().UserPrompt, "「给猫喂药」", "已经替你告诉过本人")
}

// He is done before that, and the one he talks to tells him.
func TestReminderFollowsATalk(t *testing.T) {
	k := newTimer(t)
	k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
	talking := k.send("先讲个故事", nil, nil)
	k.passes(3 * time.Minute)
	k.quiet()
	k.does(talking, "从前有座山", nil)
	k.passes(30 * time.Second)
	if wake := k.heard(); !strings.Contains(wake.UserPrompt, "给猫喂药") {
		t.Fatalf("%+v", wake)
	}
	if k.rung("给猫喂药") != 0 {
		t.Error("said by both")
	}
}

// The owner went on with Claude after asking Codex. The reminder comes where the
// conversation is now.
func TestReminderFollowsTheConversation(t *testing.T) {
	k := newTimer(t)
	k.remindMe("每两分钟提醒我坐直，直到我说停", "坐直")
	wake := k.due()
	k.does(wake, "坐直", func() { k.later(wake, nil) })
	taken := k.send("换 Claude 接着聊", map[string]any{"harness": "cc"}, nil)
	k.does(taken, "好", nil)
	if wake = k.due(); wake.Harness != domain.HarnessCC || wake.ResumeRef != k.native {
		t.Fatalf("went back to the other one: %+v", wake)
	}
}

// The Hub was away when the time came. It says so once, and says that it is late.
func TestReminderAfterTheHubWasAway(t *testing.T) {
	k := newTimer(t)
	k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
	mid := mustThread(t, k.h, k.tid).MissionID
	after := New(k.h.store, nil, k.h.cfg)
	after.SetClock(func() time.Time { return time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local) })
	after.nodes.conns["nod_test"] = k.h.nodes.conns["nod_test"]
	var sent []SendRequest
	after.missionDispatchFn = func(_ context.Context, req SendRequest) (SendResult, error) {
		sent = append(sent, req)
		return SendResult{ThreadID: k.tid, SessionID: "native"}, nil
	}
	for range 3 {
		after.tickControls(t.Context())
		if _, _, err := after.DispatchNextMissionItem(t.Context(), mid); err != nil {
			t.Fatal(err)
		}
	}
	if len(sent) != 1 || sent[0].ownerBinding != webOwner {
		t.Fatalf("%d wakes: %+v", len(sent), sent)
	}
	k.wantIn(sent[0].modelPrompt, "原定 09:02，现在已经 12:00")
}

func missionItem(t *testing.T, h *Hub, mid domain.MissionID) store.MissionMailboxItem {
	t.Helper()
	items, err := h.store.ListMissionMailbox(t.Context(), mid)
	if err != nil || len(items) == 0 {
		t.Fatal(items, err)
	}
	return items[len(items)-1]
}

// Only what never left starts over, see TestAStepThatKnowsHimGoesOutAfterARestart. A
// wake that is running goes on.
func TestARestartLeavesARunningWakeAlone(t *testing.T) {
	k := newTimer(t)
	k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
	mid := mustThread(t, k.h, k.tid).MissionID
	wake := k.due()
	k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
	before := missionItem(t, k.h, mid)
	if _, err := k.h.RecoverMissionMailboxes(t.Context()); err != nil {
		t.Fatal(err)
	}
	if it := missionItem(t, k.h, mid); it.Status != "in_flight" || it.CommandID != before.CommandID {
		t.Fatalf("%+v", it)
	}
	if th := mustThread(t, k.h, k.tid); th.SlotState == domain.SlotReleased {
		t.Fatalf("the page takes it for over: %s", th.Status)
	}
	k.does(wake, "该喂药了", nil)
	if lane, item := k.board(mid); lane != "刚完成" {
		t.Errorf("filed under %q: %+v", lane, item)
	}
}

// The Hub restarts while a wake still waits for a free slot on the device. It is
// sent afterwards, once, with what the owner had said.
func TestWakeInTheQueueOutlivesARestart(t *testing.T) {
	k := newTimer(t)
	first := k.send("先帮我想个猫的名字，两分钟后接着整理日志", nil, nil)
	k.does(first, "叫年糕吧", func() { k.later(first, map[string]any{"then": "继续整理日志"}) })
	native, mid := k.native, mustThread(t, k.h, k.tid).MissionID
	k.h.slots.SetCaps(map[domain.NodeID]int{"nod_test": 1})
	talk := k.tid
	k.tid = ""
	busy := k.send("另一件事", nil, nil)
	k.tid = talk
	setTestNow(k.h, k.h.now().Add(3*time.Minute))
	k.h.tickControls(t.Context())
	k.quiet()
	if it := missionItem(t, k.h, mid); it.Status != "in_flight" {
		t.Fatalf("not in the queue: %+v", it)
	}
	if _, err := k.h.RecoverMissionMailboxes(t.Context()); err != nil {
		t.Fatal(err)
	}
	if it := missionItem(t, k.h, mid); it.Status != "pending" {
		t.Fatalf("%+v", it)
	}
	if th := mustThread(t, k.h, k.tid); th.Status != "completed" || th.SlotState != domain.SlotReleased {
		t.Errorf("the page shows it at work: %s, %s", th.Status, th.SlotState)
	}
	k.does(busy, "好了", nil)
	k.h.drainPendingMissions(t.Context())
	wake := k.heard()
	if wake.ResumeRef != native || !strings.Contains(wake.UserPrompt, "继续整理日志") {
		t.Fatalf("%+v", wake)
	}
	due := 0
	for _, m := range k.page() {
		if m.Content == "到点了。" {
			due++
		}
	}
	if due != 1 {
		t.Errorf("the page says it is time %d times", due)
	}
}
