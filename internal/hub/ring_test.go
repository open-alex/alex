package hub

import (
	"context"
	"fmt"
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
	for step := max(30*time.Second, d/40); d > 0; d -= step {
		setTestNow(k.h, k.h.now().Add(min(step, d)))
		k.h.tickControls(k.Context())
	}
}

// running tells whether the turn in his conversation still goes on.
func (k *timer) running() bool {
	k.Helper()
	return mustThread(k.T, k.h, k.tid).Status == "running"
}

// rung counts how often Alex has said by himself that the time for something has come.
func (k *timer) rung(what string) (n int) {
	k.Helper()
	for _, m := range k.page() {
		if m.SenderType == "system" && strings.HasPrefix(m.Content, "到点了："+what+"\n") {
			n++
		}
	}
	return n
}

const (
	notRun = "到点告诉过你了，但这次没跑成。想接着做，在原对话里说一声。"
	lookup = "看看部署日志有没有报错" // a question is put off with the same words as a reminder
)

// Whatever becomes of the turn that was to tell him, he hears it two minutes after its
// time and once. Nobody stops the turn. What it did not get done is not called done.
func TestAReminderRingsWhileItsTurnHangs(t *testing.T) {
	for how, tc := range map[string]struct {
		ends         func(*timer, protocol.DispatchCommandParams)
		lane, detail string
	}{
		"后来说完了": {func(k *timer, cmd protocol.DispatchCommandParams) { k.does(cmd, "没有报错", nil) }, "刚完成", "已提醒"},
		"后来失败了": {func(k *timer, cmd protocol.DispatchCommandParams) {
			k.fails(cmd, "protocol_error", "stream closed")
		}, "等你", notRun},
		"后来额度用完": {func(k *timer, cmd protocol.DispatchCommandParams) {
			k.fails(cmd, "quota_exhausted", "usage limit reached")
		}, "等你", "没做完：额度用完了。等额度恢复后打开对话说「继续」，或者换个模型。"},
		"后来设备重启": {(*timer).restarts, "等你", notRun},
		"后来按了停止": {func(k *timer, cmd protocol.DispatchCommandParams) {
			k.stops()
			k.event(cmd, protocol.EventSessionError, map[string]any{"stopped": true})
		}, "刚完成", "已提醒"},
	} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			k := newTimer(t)
			k.remindMe("两分钟后看看部署日志有没有报错，告诉我", lookup)
			mid := mustThread(t, k.h, k.tid).MissionID
			k.passes(2 * time.Minute)
			wake := k.heard()
			k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			// What it is about to do is not yet what he wants to know.
			k.event(wake, protocol.EventAssistantMessage, map[string]any{"text": "我先看一下日志在哪。", "goes_on": true})
			k.passes(remindGrace - 30*time.Second)
			if k.rung(lookup) != 0 {
				t.Fatal("left the executor no time")
			}
			k.passes(time.Minute)
			if k.rung(lookup) != 1 {
				t.Fatalf("not told: %q", k.lastWords())
			}
			if !k.running() {
				t.Error("the turn was ended")
			}
			k.passes(20 * time.Minute)
			if lane, _ := k.board(mid); lane != "正在做" {
				t.Errorf("filed under %q", lane)
			}
			tc.ends(k, wake)
			k.passes(5 * time.Minute)
			k.quiet()
			if n := k.rung(lookup); n != 1 {
				t.Errorf("told %d times", n)
			}
			if lane, it := k.board(mid); lane != tc.lane || it.Detail != tc.detail {
				t.Errorf("filed under %q: %q", lane, it.Detail)
			}
			k.does(k.send("还在吗", nil, nil), "在", nil)
			k.passes(time.Minute)
			if th := mustThread(t, k.h, k.tid); th.MissionID != "" || th.Status != "completed" {
				t.Errorf("the conversation is still held by it: %+v", th)
			}
		})
	}
}

// There is no room for it when it is due. He hears of it, and as soon as there is
// room somebody does what he asked for, once, and knows what he has been told.
func TestWhatIsDueIsDoneOnceThereIsRoom(t *testing.T) {
	busy := func(k *timer) (room func()) {
		talk := k.send("先把日报写了", nil, nil)
		k.event(talk, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
		return func() { k.does(talk, "日报写好了", nil) }
	}
	for where, fills := range map[string]func(*timer) (room func()){
		"对话正忙": busy,
		"设备不在线": func(k *timer) func() {
			back := k.away()
			return func() { back(); k.h.drainPendingMissions(k.Context()) }
		},
		"设备上排队": func(k *timer) func() {
			if err := setDeviceTurns(k.Context(), k.h, "nod_test", 1); err != nil {
				k.Fatal(err)
			}
			mine := k.tid
			k.tid = ""
			other := k.send("把日志整理了", nil, nil)
			k.tid = mine
			return func() { k.tid = other.ThreadID; k.does(other, "好了", nil); k.tid = mine }
		},
	} {
		for _, goal := range []bool{false, true} {
			t.Run(fmt.Sprint(where, "/有目标=", goal), func(t *testing.T) {
				t.Parallel()
				k := newTimer(t)
				first := k.send("灰度上线，两分钟后看看部署日志有没有报错，告诉我", nil, nil)
				k.does(first, "好", func() {
					if goal {
						asks(t, k.h, first, map[string]any{"action": "goal", "goal": "灰度上线"})
					}
					k.later(first, map[string]any{"then": lookup, "answer_only": true})
				})
				mid := mustThread(t, k.h, k.tid).MissionID
				room := fills(k)
				k.passes(2*time.Minute + remindGrace - 30*time.Second)
				if k.rung(lookup) != 0 {
					t.Fatal("did not wait at all")
				}
				k.passes(time.Minute)
				if k.rung(lookup) != 1 {
					t.Fatalf("not told: %q", k.lastWords())
				}
				k.passes(10 * time.Hour) // a lid that is shut for the night
				k.quiet()
				if lane, it := k.board(mid); lane == "刚完成" || lane == "" || strings.Contains(it.Detail, "已提醒") {
					t.Errorf("nobody has looked, and it is filed under %q: %q", lane, it.Detail)
				}
				room()
				k.passes(time.Minute)
				wake := k.heard()
				k.wantIn(wake.UserPrompt, "「"+lookup+"」", "已经替你告诉过本人", "不要再提醒一遍", "现在去查")
				if where != "设备上排队" { // that one was put together before
					k.wantOut(wake.UserPrompt, "现在就说", "先说明")
				}
				k.does(wake, "没有报错", nil)
				k.passes(10 * time.Minute)
				k.quiet()
				if n := k.rung(lookup); n != 1 {
					t.Errorf("told %d times", n)
				}
				if lane, _ := k.board(mid); lane == "" || (lane == "刚完成") == goal {
					t.Errorf("filed under %q", lane)
				}
			})
		}
	}
}

// What comes again goes on after a time that Alex had to say himself, also if nobody
// knows how often he wants it.
func TestARepeatedReminderGoesOnAfterAlexHasSaidIt(t *testing.T) {
	for _, tc := range []struct {
		name, said, now, next string
		args                  map[string]any
	}{
		{"没说几次", "每天九点提醒我写日报", "写日报", "第 2 次", nil},
		{"说了三次", "每两分钟提醒我写日报，提醒三次", "写日报（第 1 次，共 3 次）", "第 2 次，共 3 次", map[string]any{"times": 3}},
	} {
		begins := func(t *testing.T) (*timer, domain.MissionID) {
			k := newTimer(t)
			args := map[string]any{"then": "写日报", "answer_only": true}
			for key, v := range tc.args {
				args[key] = v
			}
			first := k.send(tc.said, nil, nil)
			k.does(first, "好", func() { k.later(first, args) })
			return k, mustThread(t, k.h, k.tid).MissionID
		}
		goesOn := func(k *timer, mid domain.MissionID) {
			k.Helper()
			if n := k.rung(tc.now); n != 1 {
				k.Errorf("told %d times: %q", n, k.lastWords())
			}
			if lane, _ := k.board(mid); lane != "等条件" {
				k.Errorf("filed under %q", lane)
			}
			k.passes(2 * time.Hour)
			k.wantIn(k.heard().UserPrompt, "「写日报」", tc.next)
		}
		t.Run(tc.name+"/对话正忙", func(t *testing.T) {
			k, mid := begins(t)
			talk := k.send("把旧测试整理一遍", nil, nil)
			k.event(talk, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			k.passes(20 * time.Minute)
			k.does(talk, "整理好了", nil)
			k.passes(time.Minute)
			wake := k.heard()
			k.wantIn(wake.UserPrompt, "原定 09:02", "登记下一次")
			k.does(wake, "说过啦", func() { k.later(wake, map[string]any{"seconds": 3600}) })
			goesOn(k, mid)
		})
		t.Run(tc.name+"/执行器卡住", func(t *testing.T) {
			k, mid := begins(t)
			k.passes(2 * time.Minute)
			wake := k.heard()
			k.passes(20 * time.Minute)
			k.does(wake, "写日报啦", func() { k.later(wake, map[string]any{"seconds": 3600}) })
			goesOn(k, mid)
		})
	}
}

// The next time is put down already when this one goes wrong, beside work of its own.
func TestThisTimeIsSaidAlthoughTheNextIsSet(t *testing.T) {
	for how, goes := range map[string]func(*timer, protocol.DispatchCommandParams){
		"额度用完": func(k *timer, wake protocol.DispatchCommandParams) {
			k.fails(wake, "quota_exhausted", "usage limit reached")
		},
		"执行器卡住": func(*timer, protocol.DispatchCommandParams) {},
	} {
		t.Run(how, func(t *testing.T) {
			k := newTimer(t)
			cmd := k.send("日志整理你负责到底，另外每小时提醒我喝水", nil, nil)
			k.does(cmd, "好", func() {
				asks(t, k.h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "整理好日志"})
				k.later(cmd, map[string]any{"then": "喝水", "answer_only": true, "times": 5})
			})
			wake := k.due()
			k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			k.later(wake, map[string]any{"seconds": 3600})
			goes(k, wake)
			k.passes(20 * time.Minute)
			if n := k.rung("喝水（第 1 次，共 5 次）"); n != 1 {
				t.Errorf("told %d times", n)
			}
		})
	}
}

// Nobody can begin, or the turn goes wrong, beside work of its own. The work stays.
func TestAWakeThatFailsBesideAGoal(t *testing.T) {
	for name, goes := range map[string]func(*timer){
		"说到一半断了": func(k *timer) { k.fails(k.due(), "protocol_error", "stream closed") },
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
			k := newTimer(t)
			cmd := k.send("日志整理你负责到底，另外两分钟后提醒我关火", nil, nil)
			k.does(cmd, "先整理到这", func() {
				asks(t, k.h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "整理好日志"})
				k.later(cmd, map[string]any{"then": "关火", "answer_only": true})
			})
			mid := mustThread(t, k.h, k.tid).MissionID
			goes(k)
			k.passes(20 * time.Minute)
			k.quiet()
			if n := k.rung("关火"); n != 1 {
				t.Fatalf("told %d times: %q", n, k.lastWords())
			}
			if k.told("到点了：关火\n\n我先说一声。这次没跑成，要查要做的都还没做，要接着就回一句。") != 1 {
				t.Errorf("%q", k.lastWords())
			}
			if lane, it := k.board(mid); lane != "等你" || it.Detail != notRun {
				t.Errorf("filed under %q: %q", lane, it.Detail)
			}
			if next := k.send("接着整理", nil, nil); next.ChatNetwork {
				t.Error("work got the network of a chat")
			}
		})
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
	if n := k.rung("给猫喂药"); n != 0 {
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

// No device is there when it is due. He goes on at another one as soon as that is
// back. It comes before anything new that is to wait.
func TestAnotherReminderWhileOneIsDue(t *testing.T) {
	k := newTimer(t)
	k.remindMe("两分钟后提醒我关火", "关火")
	k.away()
	k.passes(2*time.Minute + 30*time.Second)
	k.second()
	talk := k.send("一小时后提醒我收衣服", map[string]any{"node": "Second"}, nil)
	k.does(talk, "这条对话里登记不了", func() {
		_, refused := calls(t, k.h, talk, ownerRequestTool, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "收衣服", "answer_only": true})
		k.wantIn(refused, "没有登记", "09:02 提醒「关火」", "新对话")
	})
	k.wantIn(k.heard().UserPrompt, "「关火」")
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

// The time comes while no device is there. From another one he says never mind, or
// not yet, before it could go out.
func TestAReminderThatIsDueCanStillBeCalledOff(t *testing.T) {
	begins := func(t *testing.T, reminder bool) (k *timer, talk protocol.DispatchCommandParams, mid domain.MissionID, back func()) {
		k = newTimer(t)
		first := k.send("两分钟后提醒我喝水", nil, nil)
		k.does(first, "好", func() { k.later(first, map[string]any{"then": "喝水", "answer_only": reminder}) })
		mid = mustThread(t, k.h, k.tid).MissionID
		back = k.away()
		k.passes(2 * time.Minute)
		k.second()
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
			if n := k.rung("喝水"); n != 0 {
				t.Errorf("rang %d times", n)
			}
			if lane, it := k.board(mid); reminder && (lane != "刚完成" || it.Detail != "已取消提醒") || !reminder && lane != "待开始" {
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
	// "半小时" after what? Taken from now it once made half past eight tomorrow into tonight.
	t.Run("还没到点就推迟半小时", func(t *testing.T) {
		k := newTimer(t)
		first := k.send("明早八点提醒我交水费", nil, nil)
		due := k.h.now().Add(23 * time.Hour).Truncate(time.Minute)
		k.does(first, "好", func() {
			k.later(first, map[string]any{"at": due.Format(time.RFC3339), "then": "交水费", "answer_only": true})
		})
		talk := k.send("改成八点半吧", nil, nil)
		k.does(talk, "好", func() {
			out, refused := calls(t, k.h, talk, ownerRequestTool, map[string]any{"action": "extend_wait", "seconds": 1800})
			if k.wantIn(refused, "还没改", due.Local().Format(time.RFC3339), "at"); refused == "" {
				t.Errorf("moved to %v", out)
			}
			at := due.Add(30 * time.Minute)
			if got := asks(t, k.h, talk, map[string]any{"action": "extend_wait", "at": at.Format(time.RFC3339)})["receipt"].(string); !strings.Contains(got, at.Local().Format("15:04")) {
				t.Errorf("says %q", got)
			}
		})
		k.passes(23*time.Hour + 10*time.Minute)
		if n := k.rung("交水费"); n != 0 {
			t.Fatalf("rang %d times before it was due", n)
		}
		k.passes(25 * time.Minute)
		k.wantIn(k.heard().UserPrompt, "「交水费」")
	})
	t.Run("Alex 已经说过一声", func(t *testing.T) {
		k := newTimer(t)
		k.remindMe("两分钟后看看部署日志有没有报错，告诉我", lookup)
		mid, back := mustThread(t, k.h, k.tid).MissionID, k.away()
		k.passes(10 * time.Minute)
		k.second()
		talk := k.send("不用看了", map[string]any{"node": "Second"}, nil)
		k.does(talk, "好", func() { asks(t, k.h, talk, map[string]any{"action": "cancel_wait"}) })
		back()
		k.passes(20 * time.Minute)
		k.quiet()
		if lane, it := k.board(mid); k.rung(lookup) != 1 || lane != "刚完成" || it.Detail != "已取消提醒" {
			t.Errorf("rang %d times, filed under %q: %q", k.rung(lookup), lane, it.Detail)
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
				out := asks(t, k.h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "写完灰度报告", "milestones": []string{"报告发出"}})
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

// It is due and no device was there for it when he sets the goal at another one.
func TestAGoalSetWhileAReminderIsDue(t *testing.T) {
	k := newTimer(t)
	k.remindMe("两分钟后提醒我喝水", "喝水")
	k.away()
	k.passes(2 * time.Minute)
	k.quiet()
	k.second()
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
				k.wantIn(k.later(first, map[string]any{"then": "喝水", "answer_only": true})["note"].(string), "别的事照常做完，然后结束这一轮")
				if waited { // the messages carry the time of the machine
					if _, err := k.h.store.Writer().ExecContext(t.Context(), `UPDATE triggers SET next_run_at=?, schedule_expr=json_set(schedule_expr,'$.at',?) WHERE kind='condition'`,
						time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano), time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)); err != nil {
						t.Fatal(err)
					}
				}
			})
			wake := k.due()
			if got := strings.Contains(wake.UserPrompt, "已经照这件事告诉过他，就不要再说一遍"); got != waited {
				t.Errorf("%q", wake.UserPrompt)
			}
			k.wantOut(wake.UserPrompt, "替你告诉过本人")
		})
	}
}

// That a short line will do is for what he wanted to hear, not for work.
func TestWorkIsNotTakenForSaid(t *testing.T) {
	k := newTimer(t)
	setTestNow(k.h, time.Now())
	first := k.send("两秒后接着整理日志", nil, nil)
	k.does(first, "好", func() { k.later(first, map[string]any{"then": "整理日志", "seconds": 1}) })
	time.Sleep(1100 * time.Millisecond)
	k.does(k.send("讲个故事", nil, nil), "从前有座山", nil)
	if spoke, err := k.h.store.SpokeSince(t.Context(), k.tid, time.Now().Add(-time.Second)); err != nil || !spoke {
		t.Fatal("he was not spoken to", err)
	}
	k.wantOut(k.due().UserPrompt, "简短接一句")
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
