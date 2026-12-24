package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// passes lets time go by, with Alex looking at the clock now and then.
func (k *timer) passes(d time.Duration) {
	k.Helper()
	for step := 30 * time.Second; d > 0; d -= step {
		setTestNow(k.h, k.h.now().Add(min(step, d)))
		k.h.tickControls(k.Context())
	}
}

// running tells whether the turn in his conversation still goes on.
func (k *timer) running() bool {
	k.Helper()
	return mustThread(k.T, k.h, k.tid).Status == "running"
}

// Whatever becomes of the turn that was to tell him, or of the one that is in its
// way, he hears it two minutes after its time and once. Nobody stops the turn.
func TestAReminderRingsWhileATurnGoesOn(t *testing.T) {
	const words = "到点了，提醒你：给猫喂药"
	const shown = "已提醒你，对话里那一轮还没结束"
	stuck := func(k *timer) protocol.DispatchCommandParams {
		k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
		k.passes(2 * time.Minute)
		wake := k.heard()
		k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
		k.event(wake, protocol.EventToolStarted, map[string]any{"id": "call_1", "kind": "command", "tool": "shell", "input_preview": "date"})
		return wake
	}
	for _, begins := range []struct {
		name string
		turn func(*timer) protocol.DispatchCommandParams
	}{
		{"执行器卡住", stuck},
		{"对话正忙", func(k *timer) protocol.DispatchCommandParams {
			k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
			talk := k.send("先讲个故事", nil, nil)
			k.event(talk, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			k.passes(2 * time.Minute)
			return talk
		}},
		{"交代的那一轮还没完", func(k *timer) protocol.DispatchCommandParams {
			first := k.send("两分钟后提醒我给猫喂药，再把日志整理了", nil, nil)
			k.native = "native-first"
			k.event(first, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			k.later(first, map[string]any{"then": "给猫喂药", "answer_only": true})
			k.passes(2 * time.Minute)
			return first
		}},
	} {
		for how, ends := range map[string]func(*timer, protocol.DispatchCommandParams){
			"后来说完了": func(k *timer, cmd protocol.DispatchCommandParams) { k.does(cmd, "好了", nil) },
			"后来失败了": func(k *timer, cmd protocol.DispatchCommandParams) {
				k.event(cmd, protocol.EventSessionError, map[string]any{"error_class": "quota_exhausted", "message": "usage limit reached"})
			},
			"后来设备重启": func(k *timer, cmd protocol.DispatchCommandParams) { k.restarts(cmd) },
			"后来按了停止": func(k *timer, cmd protocol.DispatchCommandParams) {
				k.stops()
				k.event(cmd, protocol.EventSessionError, map[string]any{"stopped": true})
			},
		} {
			t.Run(begins.name+how, func(t *testing.T) {
				t.Parallel()
				k := newTimer(t)
				cmd := begins.turn(k)
				mid := mustThread(t, k.h, k.tid).MissionID
				k.passes(remindGrace - 30*time.Second)
				if k.told(words) != 0 {
					t.Fatal("left the executor no time")
				}
				k.passes(time.Minute)
				if k.told(words) != 1 {
					t.Fatalf("not told: %q", k.lastWords())
				}
				if !k.running() {
					t.Error("the turn was ended")
				}
				if lane, it := k.board(mid); lane != "正在做" || it.Detail != shown {
					t.Errorf("filed under %q: %q", lane, it.Detail)
				}
				k.passes(20 * time.Minute)
				k.quiet()
				ends(k, cmd)
				k.passes(5 * time.Minute)
				k.quiet()
				if n := k.told(words); n != 1 {
					t.Errorf("told %d times", n)
				}
				if lane, it := k.board(mid); lane != "刚完成" || it.Detail != "已提醒" {
					t.Errorf("filed under %q: %q", lane, it.Detail)
				}
				if th := mustThread(t, k.h, k.tid); th.MissionID != "" || begins.name == "执行器卡住" && how != "后来按了停止" && th.Status != "completed" {
					t.Errorf("the conversation is still held by it: %+v", th)
				}
			})
		}
	}
}

// The executor has told him, but its turn does not come to an end. Alex has nothing
// to add.
func TestAlexSaysNothingOnceTheExecutorHas(t *testing.T) {
	k := newTimer(t)
	k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
	k.passes(2 * time.Minute)
	wake := k.heard()
	k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
	k.event(wake, protocol.EventAssistantMessage, map[string]any{"text": "该给猫喂药啦"})
	k.passes(20 * time.Minute)
	k.event(wake, protocol.EventSessionCompleted, map[string]any{})
	k.passes(5 * time.Minute)
	k.quiet()
	if got := k.lastWords(); got != "该给猫喂药啦" {
		t.Errorf("something was added: %q", got)
	}
}

// He pressed stop on it, so he knows. That his device has not answered yet changes
// nothing about that.
func TestAReminderThatHeStoppedIsNotSaid(t *testing.T) {
	k := newTimer(t)
	k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
	k.passes(2 * time.Minute)
	wake := k.heard()
	k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
	k.stops()
	k.passes(5 * time.Minute)
	if n := k.told("到点了，提醒你：给猫喂药"); n != 0 {
		t.Errorf("told %d times", n)
	}
}

// Work that he put off is not something to be told. It waits until there is room.
func TestWorkPutOffWaitsForATalk(t *testing.T) {
	k := newTimer(t)
	first := k.send("两分钟后接着整理日志", nil, nil)
	k.does(first, "好", func() { k.later(first, map[string]any{"then": "整理日志"}) })
	talk := k.send("先讲个故事", nil, nil)
	k.event(talk, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
	said := len(k.page())
	k.passes(10 * time.Minute)
	if n := len(k.page()); n != said {
		t.Errorf("says %q", k.lastWords())
	}
	k.does(talk, "从前有座山", nil)
	k.passes(time.Minute)
	k.wantIn(k.heard().UserPrompt, "「整理日志」")
}

// That an executor has begun to speak is not yet that it has told him.
func TestAnExecutorThatStopsHalfwayHasNotToldHim(t *testing.T) {
	k := newTimer(t)
	k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
	k.passes(2 * time.Minute)
	wake := k.heard()
	k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
	k.event(wake, protocol.EventAssistantMessage, map[string]any{"text": "我先看一下现在几点。", "goes_on": true})
	k.passes(3 * time.Minute)
	if k.told("到点了，提醒你：给猫喂药") != 1 {
		t.Errorf("not told: %q", k.lastWords())
	}
}

// Every place on his device is taken. He is told all the same, and nobody starts
// with it once there is room.
func TestAReminderInLineForItsDevice(t *testing.T) {
	k := newTimer(t)
	if err := setDeviceTurns(t.Context(), k.h, "nod_test", 1); err != nil {
		t.Fatal(err)
	}
	k.remindMe("两分钟后提醒我给猫喂药", "给猫喂药")
	reminder, mid := k.tid, mustThread(t, k.h, k.tid).MissionID
	k.tid = ""
	other := k.send("把日志整理了", nil, nil)
	k.tid = reminder
	k.passes(2 * time.Minute)
	k.quiet()
	if st := mustThread(t, k.h, reminder).Status; st != "queued" {
		t.Fatalf("not in line: %s", st)
	}
	k.passes(3 * time.Minute)
	if k.told("到点了，提醒你：给猫喂药") != 1 {
		t.Fatalf("not told: %q", k.lastWords())
	}
	if lane, it := k.board(mid); lane != "刚完成" || it.Detail != "已提醒" {
		t.Errorf("filed under %q: %q", lane, it.Detail)
	}
	if st := k.h.slots.Status("nod_test"); st.Queued != 0 {
		t.Errorf("still takes a place in the line: %+v", st)
	}
	k.tid = other.ThreadID
	k.does(other, "好了", nil)
	k.quiet()
	k.tid = reminder
	next := k.send("喂了", nil, nil)
	if next.ResumeRef == "" {
		t.Errorf("lost what was said: %+v", next)
	}
}

// He was told that the ones to come are off. The executor that comes round later
// does not put them down again.
func TestARepeatedReminderThatGotStuckIsOver(t *testing.T) {
	const words = "到点了，提醒你：坐直（第 1 次，共 3 次）\n\n后面的几次先停了，要接着提醒就说一声。"
	args := map[string]any{"then": "坐直", "answer_only": true, "times": 3}
	t.Run("执行器卡住", func(t *testing.T) {
		k := newTimer(t)
		first := k.send("每两分钟提醒我坐直，提醒三次", nil, nil)
		k.does(first, "好", func() { k.later(first, args) })
		k.passes(2 * time.Minute)
		wake := k.heard()
		k.passes(3 * time.Minute)
		if k.told(words) != 1 {
			t.Fatalf("says %q", k.lastWords())
		}
		k.does(wake, "坐直", func() {
			out, refused := calls(t, k.h, wake, ownerRequestTool, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "坐直", "answer_only": true})
			k.wantIn(refused, "已经替你提醒过", "不用再登记")
			if refused == "" {
				t.Errorf("rings on although he was told that it does not: %v", out)
			}
		})
		k.passes(20 * time.Minute)
		k.quiet()
	})
	t.Run("对话正忙", func(t *testing.T) {
		k := newTimer(t)
		first := k.send("每两分钟提醒我坐直，提醒三次", nil, nil)
		k.does(first, "好", func() { k.later(first, args) })
		talk := k.send("先讲个故事", nil, nil)
		k.passes(5 * time.Minute)
		k.does(talk, "从前有座山", nil)
		k.passes(20 * time.Minute)
		k.quiet()
		if k.told(words) != 1 {
			t.Fatalf("says %q", k.lastWords())
		}
	})
	t.Run("下一次已经登记好", func(t *testing.T) {
		k := newTimer(t)
		first := k.send("每两分钟提醒我坐直，提醒三次", nil, nil)
		k.does(first, "好", func() { k.later(first, args) })
		k.passes(2 * time.Minute)
		wake := k.heard()
		k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
		k.later(wake, map[string]any{"seconds": 600})
		k.passes(3 * time.Minute)
		if k.told("到点了，提醒你：坐直（第 1 次，共 3 次）") != 1 {
			t.Fatalf("says %q", k.lastWords())
		}
		k.does(wake, "坐直", nil)
		k.passes(8 * time.Minute)
		k.wantIn(k.heard().UserPrompt, "第 2 次")
	})
}

// A goal is worked on for hours in the conversation in which he asked to be reminded
// of something else.
func TestAReminderBesideAGoalRings(t *testing.T) {
	const words = "到点了，提醒你：关火"
	begins := func(t *testing.T) (*timer, protocol.DispatchCommandParams, domain.MissionID) {
		k := newTimer(t)
		cmd := k.send("日志整理你负责到底，另外两分钟后提醒我关火", nil, nil)
		k.native = "native-first"
		k.event(cmd, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
		asks(t, k.h, cmd, map[string]any{"action": "goal", "goal": "整理好日志"})
		k.later(cmd, map[string]any{"then": "关火", "answer_only": true})
		return k, cmd, mustThread(t, k.h, k.tid).MissionID
	}
	t.Run("活还在做", func(t *testing.T) {
		k, cmd, mid := begins(t)
		k.passes(5 * time.Minute)
		if k.told(words) != 1 {
			t.Fatalf("not told: %q", k.lastWords())
		}
		if lane, it := k.board(mid); lane != "正在做" || !strings.HasPrefix(it.Detail, "正在执行") {
			t.Errorf("filed under %q: %q", lane, it.Detail)
		}
		k.does(cmd, "整理好了", nil)
		k.passes(10 * time.Minute)
		k.quiet()
		if lane, it := k.board(mid); lane == "刚完成" || strings.Contains(it.Detail, "失败") {
			t.Errorf("filed under %q: %q", lane, it.Detail)
		}
		if n := k.told(words); n != 1 {
			t.Errorf("told %d times", n)
		}
	})
	for name, goes := range map[string]func(*timer){
		"额度用完": func(k *timer) { k.fails(k.due(), "quota_exhausted", "usage limit reached") },
		"设备重启": func(k *timer) {
			wake := k.due()
			k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			k.restarts(wake)
		},
		"没能开始": func(k *timer) {
			k.h.missionDispatchFn = func(context.Context, SendRequest) (SendResult, error) {
				return SendResult{}, say.Errorf("这台设备上没有这个目录")
			}
			k.passes(3 * time.Minute)
			k.h.missionDispatchFn = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			k, cmd, mid := begins(t)
			k.does(cmd, "先整理到这", nil)
			goes(k)
			k.passes(20 * time.Minute)
			k.quiet()
			if k.told(words) != 1 {
				t.Fatalf("not told: %q", k.lastWords())
			}
			for _, m := range k.page() {
				if strings.Contains(m.Content, "没能开始") {
					t.Errorf("he has nothing to do about it: %q", m.Content)
				}
			}
			if lane, it := k.board(mid); lane != "等你" || it.Detail != "已提醒" {
				t.Errorf("filed under %q: %q", lane, it.Detail)
			}
			if next := k.send("接着整理", nil, nil); next.ChatNetwork {
				t.Error("work got the network of a chat")
			}
		})
	}
	t.Run("设备不在线", func(t *testing.T) {
		k, cmd, mid := begins(t)
		k.does(cmd, "先整理到这", nil)
		back := k.away()
		k.passes(6 * time.Minute)
		if k.told(words) != 1 {
			t.Fatalf("not told: %q", k.lastWords())
		}
		back()
		k.h.drainPendingMissions(t.Context())
		k.passes(5 * time.Minute)
		k.quiet()
		if lane, it := k.board(mid); lane != "等你" || it.Detail != "已提醒" {
			t.Errorf("filed under %q: %q", lane, it.Detail)
		}
	})
}

// What went wrong before Alex did this is not brought up again days later.
func TestAnOldReminderStaysQuiet(t *testing.T) {
	k := newTimer(t)
	cmd := k.send("日志整理你负责到底，另外两分钟后提醒我关火", nil, nil)
	k.does(cmd, "好", func() {
		asks(t, k.h, cmd, map[string]any{"action": "goal", "goal": "整理好日志"})
		k.later(cmd, map[string]any{"then": "关火", "answer_only": true})
	})
	k.fails(k.due(), "quota_exhausted", "usage limit reached")
	if _, err := k.h.store.Writer().ExecContext(t.Context(), `DELETE FROM messages WHERE id LIKE 'msg_remind_%'`); err != nil { // an earlier version did not say it
		t.Fatal(err)
	}
	setTestNow(k.h, k.h.now().Add(48*time.Hour))
	next := k.send("接着整理", nil, nil)
	k.passes(5 * time.Minute)
	if n := k.told("到点了，提醒你：关火"); n != 0 {
		t.Errorf("rang %d times", n)
	}
	k.does(next, "好", nil)
}

// He stops the turn that put it down, not the reminder, and is told so.
func TestStoppingTheTurnThatPutItOff(t *testing.T) {
	button := func(k *timer) string {
		text, err := k.h.InterruptThread(k.Context(), k.tid, "web")
		if err != nil {
			k.Fatal(err)
		}
		return text
	}
	for _, tc := range []struct {
		name, still string
		wait        map[string]any
		stop        func(*timer) string
		before      string
	}{
		{"按钮", "09:02 的提醒还在，不要了就说一声。", map[string]any{"answer_only": true}, button, "正在停止。"},
		{"反复的", "09:02 的提醒还在，不要了就说一声。", map[string]any{"answer_only": true, "times": 3}, button, "正在停止。"},
		{"接着做", "09:02 还会接着做，不要了就说一声。", nil, button, "正在停止。"},
		{"飞书", "09:02 的提醒还在，不要了就说一声。", map[string]any{"answer_only": true}, func(k *timer) string { return tellFeishu(k.T, k.h, "om_stop", "/stop").StatusText }, "停的是「两分钟后提醒我喝水」。正在停止。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTimer(t)
			cmd := k.send("两分钟后提醒我喝水", nil, nil)
			k.native = "native-first"
			k.event(cmd, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			args := map[string]any{"then": "喝水"}
			for key, v := range tc.wait {
				args[key] = v
			}
			k.later(cmd, args)
			if got := tc.stop(k); got != tc.before+tc.still {
				t.Errorf("says %q", got)
			}
			k.event(cmd, protocol.EventSessionError, map[string]any{"stopped": true})
			if got := k.lastWords(); got != "已停止。"+tc.still {
				t.Errorf("the conversation says %q", got)
			}
			k.passes(2 * time.Minute)
			k.wantIn(k.heard().UserPrompt, "「喝水」")
		})
	}
	t.Run("别的那一轮", func(t *testing.T) {
		k := newTimer(t)
		k.remindMe("两分钟后提醒我喝水", "喝水")
		talk := k.send("先讲个故事", nil, nil)
		if got := button(k); got != "正在停止。" {
			t.Errorf("says %q", got)
		}
		k.event(talk, protocol.EventSessionError, map[string]any{"stopped": true})
		if got := k.lastWords(); got != "已停止。" {
			t.Errorf("the conversation says %q", got)
		}
	})
}

// The time comes while his device is away. From another one he says never mind, or
// not yet.
func TestAReminderThatIsDueCanStillBeCalledOff(t *testing.T) {
	begins := func(t *testing.T, reminder bool) (k *timer, talk protocol.DispatchCommandParams, mid domain.MissionID, back func()) {
		k = newTimer(t)
		k.second()
		first := k.send("两分钟后提醒我喝水", nil, nil)
		k.does(first, "好", func() { k.later(first, map[string]any{"then": "喝水", "answer_only": reminder}) })
		mid = mustThread(t, k.h, k.tid).MissionID
		back = k.away()
		k.passes(2 * time.Minute)
		return k, k.send("算了，那边关机了", map[string]any{"node": "Second"}, nil), mid, back
	}
	for name, reminder := range map[string]bool{"提醒": true, "接着做": false} {
		t.Run("不要了"+name, func(t *testing.T) {
			k, talk, mid, back := begins(t, reminder)
			k.does(talk, "好", func() {
				got := asks(t, k.h, talk, map[string]any{"action": "cancel_wait"})["receipt"].(string)
				if reminder && got != "已取消 09:02 的提醒。" || !reminder && !strings.HasPrefix(got, "已取消等待「") {
					t.Errorf("says %q", got)
				}
			})
			back()
			k.passes(20 * time.Minute)
			k.quiet()
			if n := k.told("到点了，提醒你：喝水"); n != 0 {
				t.Errorf("rang %d times", n)
			}
			if lane, it := k.board(mid); reminder && (lane != "刚完成" || it.Detail != "已取消提醒") || !reminder && lane != "等你" {
				t.Errorf("filed under %q: %q", lane, it.Detail)
			}
		})
	}
	t.Run("再等十分钟", func(t *testing.T) {
		k, talk, _, _ := begins(t, true)
		k.does(talk, "好", func() {
			if got := asks(t, k.h, talk, map[string]any{"action": "extend_wait", "seconds": 600})["receipt"]; got != "09:12 提醒你：喝水" {
				t.Errorf("says %q", got)
			}
		})
		k.passes(8 * time.Minute)
		k.quiet()
		k.passes(3 * time.Minute)
		if wake := k.heard(); !k.device2(wake) || !strings.Contains(wake.UserPrompt, "「喝水」") {
			t.Fatalf("%+v", wake)
		}
	})
	t.Run("已经在说了", func(t *testing.T) {
		k := newTimer(t)
		k.remindMe("两分钟后提醒我喝水", "喝水")
		k.does(k.due(), "喝水啦", nil)
		cmd := k.send("不用提醒了", nil, nil)
		if out, refused := calls(t, k.h, cmd, ownerRequestTool, map[string]any{"action": "cancel_wait"}); refused == "" {
			t.Errorf("claims to have called it off: %v", out)
		}
	})
}

// A goal that he sets while something waits is taken on, and what waits still comes.
func TestAGoalSetWhileAReminderWaits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		wait  map[string]any
		late  time.Duration // how long the reminder is due when he sets the goal
		still string
	}{
		{"提醒", map[string]any{"answer_only": true}, -time.Minute, "09:02 的提醒还在，不要了就说一声。"},
		{"接着做", nil, -time.Minute, "09:02 还会接着做，不要了就说一声。"},
		{"刚好到点", map[string]any{"answer_only": true}, 10 * time.Second, "09:02 的提醒还在，不要了就说一声。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTimer(t)
			first := k.send("两分钟后提醒我喝水", nil, nil)
			args := map[string]any{"then": "喝水"}
			for key, v := range tc.wait {
				args[key] = v
			}
			k.does(first, "好", func() { k.later(first, args) })
			mid := mustThread(t, k.h, k.tid).MissionID
			cmd := k.send("灰度报告你负责到底", nil, nil)
			setTestNow(k.h, k.h.now().Add(2*time.Minute+tc.late))
			k.does(cmd, "开始写", func() {
				out := asks(t, k.h, cmd, map[string]any{"action": "goal", "goal": "写完灰度报告", "milestones": []string{"报告发出"}})
				k.wantIn(out["receipt"].(string), "已接手目标「写完灰度报告」", "报告发出", tc.still)
				if out["mission_id"] != string(mid) {
					t.Errorf("taken on elsewhere: %v", out)
				}
			})
			m, _, err := k.h.store.GetMission(t.Context(), mid)
			if err != nil || m.Ledger.Objective != "写完灰度报告" || m.Title != "写完灰度报告" {
				t.Fatalf("%+v %v", m, err)
			}
			if tc.late > 0 {
				k.h.tickControls(t.Context())
			} else {
				k.passes(time.Minute)
			}
			wake := k.heard()
			k.wantIn(wake.UserPrompt, "「喝水」")
			if (wake.PermissionMode == domain.PermPlan) != (tc.wait != nil) || wake.ResumeRef != k.native {
				t.Errorf("woke up as somebody else: %+v", wake)
			}
			k.does(wake, "喝水啦", nil)
			k.passes(time.Minute)
			if lane, _ := k.board(mid); lane == "" || lane == "刚完成" {
				t.Errorf("the goal went with the reminder: %q", lane)
			}
			if next := k.send("接着写", nil, nil); next.ChatNetwork {
				t.Error("work got the network of a chat")
			}
		})
	}
}

// What he put off has been done by then. Nothing of it is still to come.
func TestAGoalSetAfterWhatWasPutOff(t *testing.T) {
	k := newTimer(t)
	first := k.send("两分钟后接着整理日志", nil, nil)
	k.does(first, "好", func() { k.later(first, map[string]any{"then": "整理日志"}) })
	mid := mustThread(t, k.h, k.tid).MissionID
	k.does(k.due(), "整理好了", nil)
	k.passes(time.Minute)
	cmd := k.send("灰度报告你负责到底", nil, nil)
	k.does(cmd, "开始写", func() {
		if out, refused := calls(t, k.h, cmd, ownerRequestTool, map[string]any{"action": "cancel_wait"}); refused == "" {
			t.Errorf("claims to have called it off: %v", out)
		}
		out := asks(t, k.h, cmd, map[string]any{"action": "goal", "goal": "写完灰度报告"})
		k.wantIn(out["receipt"].(string), "已接手目标「写完灰度报告」")
		k.wantOut(out["receipt"].(string), "还会接着做")
	})
	if m, _, err := k.h.store.GetMission(t.Context(), mid); err != nil || m.Title != "写完灰度报告" {
		t.Errorf("%+v %v", m, err)
	}
}

// It is due and its device is away when he sets the goal at another one.
func TestAGoalSetWhileAReminderIsDue(t *testing.T) {
	k := newTimer(t)
	k.second()
	k.remindMe("两分钟后提醒我喝水", "喝水")
	k.away()
	k.passes(2 * time.Minute)
	k.quiet()
	cmd := k.send("灰度报告你负责到底", map[string]any{"node": "Second"}, nil)
	k.does(cmd, "好", func() {
		k.wantIn(asks(t, k.h, cmd, map[string]any{"action": "goal", "goal": "写完灰度报告"})["receipt"].(string), "已接手目标「写完灰度报告」", "09:02 的提醒还在")
	})
	if wake := k.heard(); !strings.Contains(wake.UserPrompt, "「喝水」") || wake.PermissionMode != domain.PermPlan {
		t.Fatalf("%+v", wake)
	}
}

// The first goal of a project does not take the reminder away either.
func TestTheFirstGoalOfAProjectBesideAReminder(t *testing.T) {
	k := newTimer(t)
	first := k.send("新建一个项目叫蓝鲸", nil, nil)
	k.does(first, "好", func() { asks(t, k.h, first, map[string]any{"action": "create_project", "name": "蓝鲸"}) })
	k.remindMe("两分钟后提醒我喝水", "喝水")
	mid := mustThread(t, k.h, k.tid).MissionID
	cmd := k.send("灰度报告你负责到底", nil, nil)
	k.does(cmd, "好", func() {
		k.wantIn(asks(t, k.h, cmd, map[string]any{"action": "goal", "goal": "写完灰度报告"})["receipt"].(string), "已接手目标「写完灰度报告」", "09:02 的提醒还在")
	})
	if m, _, err := k.h.store.GetMission(t.Context(), mid); err != nil || m.Title != "蓝鲸 · 启动" || m.Ledger.Objective != "写完灰度报告" {
		t.Errorf("%+v %v", m, err)
	}
	k.passes(2 * time.Minute)
	k.wantIn(k.heard().UserPrompt, "「喝水」")
}

// Only one thing at a time can wait in a conversation. The model must not say that
// it has put down the second, nor give up the first for it.
func TestASecondReminderIsRefusedInPlainWords(t *testing.T) {
	k := newTimer(t)
	first := k.send("两分钟后提醒我喝水，十分钟后提醒我收衣服", nil, nil)
	k.does(first, "好", func() {
		k.later(first, map[string]any{"then": "喝水", "answer_only": true})
		again := k.later(first, map[string]any{"then": "收衣服", "answer_only": true, "seconds": 600})
		k.wantIn(again["note"].(string), "一次只能等一件", "新对话")
		k.wantOut(again["note"].(string), "请本人再说一句")
	})
	cmd := k.send("十分钟后再提醒我收衣服", nil, nil)
	k.does(cmd, "这条对话里登记不了", func() {
		_, refused := calls(t, k.h, cmd, ownerRequestTool, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "收衣服", "answer_only": true})
		k.wantIn(refused, "没有登记", "09:02 提醒「喝水」", "不要", "取消", "新对话", "extend_wait")
	})
	k.passes(2 * time.Minute)
	k.wantIn(k.heard().UserPrompt, "「喝水」")
}

// A model that puts the second one down later instead has it refused as well. It
// would otherwise tell him that it will come, and he would hear the first one again.
func TestAWakeCannotPutDownAnotherReminder(t *testing.T) {
	k := newTimer(t)
	first := k.send("两分钟后提醒我喝水，十分钟后提醒我收衣服", nil, nil)
	k.does(first, "好", func() { k.later(first, map[string]any{"then": "喝水", "answer_only": true}) })
	mid := mustThread(t, k.h, k.tid).MissionID
	wake := k.due()
	k.wantIn(wake.UserPrompt, "then 不用填")
	k.does(wake, "该喝水了。收衣服的那件这里登记不了", func() {
		out, refused := calls(t, k.h, wake, ownerRequestTool, map[string]any{"action": "wait", "until": "time", "seconds": 480, "then": "收衣服", "answer_only": true})
		k.wantIn(refused, "没有登记", "只能把「喝水」再登记一次", "新对话")
		if refused == "" {
			t.Errorf("he would hear of something else: %v", out)
		}
	})
	k.passes(20 * time.Minute)
	k.quiet()
	if lane, it := k.board(mid); lane != "刚完成" || it.Detail != "已提醒" {
		t.Errorf("filed under %q: %q", lane, it.Detail)
	}
}

// The model is told to end its turn. If it waited there all the same and has said
// something since, whether that was the reminder is for it to know.
func TestAWakeKnowsThatItMayHaveToldHim(t *testing.T) {
	for name, waited := range map[string]bool{"等在那里": true, "马上结束": false} {
		t.Run(name, func(t *testing.T) {
			k := newTimer(t)
			setTestNow(k.h, time.Now())
			first := k.send("两分钟后提醒我喝水", nil, nil)
			k.does(first, "到点了，喝水", func() {
				k.wantIn(k.later(first, map[string]any{"then": "喝水", "answer_only": true})["note"].(string), "现在就结束这一轮")
				if waited { // the messages carry the time of the machine
					if _, err := k.h.store.Writer().ExecContext(t.Context(), `UPDATE triggers SET next_run_at=?, schedule_expr=json_set(schedule_expr,'$.at',?) WHERE kind='condition'`,
						time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano), time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)); err != nil {
						t.Fatal(err)
					}
				}
			})
			wake := k.due()
			if got := strings.Contains(wake.UserPrompt, "已经提醒过他，就不要再提醒一遍"); got != waited {
				t.Errorf("%q", wake.UserPrompt)
			}
		})
	}
}

// Changing the goal of what was put off makes it work like any other.
func TestAChangedGoalIsNoChat(t *testing.T) {
	k := newTimer(t)
	first := k.send("两分钟后接着整理日志", nil, nil)
	k.does(first, "好", func() { k.later(first, map[string]any{"then": "整理日志"}) })
	mid := mustThread(t, k.h, k.tid).MissionID
	if c, err := k.h.store.Control(t.Context(), mid); err != nil || !c.PutOff {
		t.Fatalf("%+v %v", c, err)
	}
	k.call("POST", "/api/v1/missions/"+string(mid)+"/revise", map[string]any{"goal": "写完灰度报告", "reason": "先做这个"})
	next := k.send("按新的来", nil, nil)
	if next.ChatNetwork {
		t.Error("work got the network of a chat")
	}
	k.does(next, "好", nil)
	if c, err := k.h.store.Control(t.Context(), mid); err != nil || c.PutOff || c.Reminder {
		t.Fatalf("%+v %v", c, err)
	}
	if next = k.send("接着写", nil, nil); next.ChatNetwork {
		t.Error("work got the network of a chat")
	}
}
