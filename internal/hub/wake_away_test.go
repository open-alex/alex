package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// second is another device of his. Both hear what is sent on the same channel.
func (k *timer) second() {
	k.Helper()
	n, err := k.h.store.GetNode(k.Context(), "nod_test")
	if err != nil {
		k.Fatal(err)
	}
	n.ID, n.Name, n.AuthTokenHash = "nod_two", "Second", store.HashToken("two")
	if err := k.h.store.UpsertNode(k.Context(), n); err != nil {
		k.Fatal(err)
	}
	k.h.nodes.mu.Lock()
	k.h.nodes.conns[n.ID] = k.h.nodes.conns["nod_test"]
	k.h.nodes.mu.Unlock()
}

// away takes his first device offline until the returned function is called.
func (k *timer) away() (back func()) {
	k.h.nodes.mu.Lock()
	defer k.h.nodes.mu.Unlock()
	nc := k.h.nodes.conns["nod_test"]
	delete(k.h.nodes.conns, "nod_test")
	return func() {
		k.h.nodes.mu.Lock()
		defer k.h.nodes.mu.Unlock()
		k.h.nodes.conns["nod_test"] = nc
	}
}

func (k *timer) device2(cmd protocol.DispatchCommandParams) bool {
	k.Helper()
	s, err := k.h.store.GetSession(k.Context(), cmd.SessionID)
	if err != nil {
		k.Fatal(err)
	}
	return s.NodeID == "nod_two"
}

// restarts is the device coming back without the turn it was at.
func (k *timer) restarts(cmd protocol.DispatchCommandParams) {
	k.Helper()
	open, err := k.h.store.OpenDeliveries(k.Context())
	if err != nil || len(open) != 1 {
		k.Fatal(open, err)
	}
	sess, err := k.h.store.GetSession(k.Context(), cmd.SessionID)
	k.device(func(nc *nodeConn) { nc.registered = true })
	if err != nil || !giveUp(k.Context(), k.h, sess, open[0], orphanOnReturn) {
		k.Fatal(err)
	}
}

// told counts what Alex has said by himself under this text.
func (k *timer) told(text string) (n int) {
	k.Helper()
	for _, m := range k.page() {
		if m.SenderType == "system" && m.Content == text {
			n++
		}
	}
	return n
}

// The time comes while his device is away. Once it is back he says something
// first, and what he had put off is still done by the one he talks to.
func TestTheOwnerSpeaksBeforeTheWakeLeaves(t *testing.T) {
	for name, reminder := range map[string]bool{"提醒": true, "接着做": false} {
		t.Run(name, func(t *testing.T) {
			k := newTimer(t)
			first := k.send("先帮我想个猫的名字，两分钟后接着整理日志", nil, nil)
			k.does(first, "叫年糕吧", func() { k.later(first, map[string]any{"then": "整理日志", "answer_only": reminder}) })
			native := k.native
			back := k.away()
			setTestNow(k.h, k.h.now().Add(2*time.Minute+time.Second))
			k.h.tickControls(t.Context())
			k.quiet()
			back()
			talk := k.send("先讲个故事", nil, nil)
			k.does(talk, "从前有座山", nil)
			wake := k.heard()
			if wake.SessionID != first.SessionID || wake.ResumeRef != native || (wake.PermissionMode == domain.PermPlan) != reminder {
				t.Fatalf("woke up as somebody else: %+v", wake)
			}
			k.wantIn(wake.UserPrompt, "到点了", "「整理日志」")
			if k.told("到点了。") != 1 {
				t.Errorf("the page has it as his own words: %q", k.lastWords())
			}
		})
	}
}

// The time comes while his device is away. What he had put off is done on another
// one, with what was said before, and he goes on in the same place.
func TestTheWakeGoesWhereTheOwnerWent(t *testing.T) {
	for name, reminder := range map[string]bool{"提醒": true, "接着做": false} {
		t.Run(name, func(t *testing.T) {
			k := newTimer(t)
			k.second()
			first := k.send("先帮我想个猫的名字，两分钟后接着整理日志", nil, nil)
			k.does(first, "叫年糕吧", func() { k.later(first, map[string]any{"then": "整理日志", "answer_only": reminder}) })
			k.away()
			setTestNow(k.h, k.h.now().Add(2*time.Minute+time.Second))
			k.h.tickControls(t.Context())
			k.h.drainPendingMissions(t.Context())
			wake := k.heard()
			if !k.device2(wake) {
				t.Fatalf("%+v", wake)
			}
			k.wantIn(wake.UserPrompt, "「整理日志」")
			k.wantIn(wake.LedgerBlock, "叫年糕吧")
			k.does(wake, "整理好了", nil)
			talk := k.send("那边关机了，这边接着聊", map[string]any{"node": ""}, nil)
			if !k.device2(talk) || !reminder && (talk.SessionID != wake.SessionID || talk.ResumeRef != k.native) {
				t.Fatalf("%+v", talk)
			}
		})
	}
}

// What he writes on the page of a matter was not put off, and the page shows there
// how it went.
func TestAnInstructionThatFailsWasNotPutOff(t *testing.T) {
	k := newTimer(t)
	cmd := k.send("灰度报告你负责到底", nil, nil)
	k.does(cmd, "好", func() { asks(t, k.h, cmd, map[string]any{"action": "goal", "goal": "写完灰度报告"}) })
	k.h.missionDispatchFn = func(context.Context, SendRequest) (SendResult, error) {
		return SendResult{}, say.Errorf("这台设备上没有这个目录")
	}
	mid := mustThread(t, k.h, k.tid).MissionID
	k.call("POST", "/api/v1/missions/"+string(mid)+"/instruct", map[string]any{"instruction": "写第二节", "thread_id": k.tid})
	k.h.tickControls(t.Context())
	items, err := k.h.store.ListMissionMailbox(t.Context(), mid)
	if err != nil || len(items) != 1 || items[0].Status != "failed" {
		t.Fatalf("%+v %v", items, err)
	}
	if got := k.lastWords(); strings.Contains(got, "没能开始") {
		t.Errorf("told as if it had been put off: %q", got)
	}
}

// Nobody can begin with what he had put off. He hears of it where he asked.
func TestWorkPutOffIsNotDroppedInSilence(t *testing.T) {
	for name, reminder := range map[string]bool{"提醒": true, "接着做": false} {
		t.Run(name, func(t *testing.T) {
			k := newTimer(t)
			first := k.send("两分钟后接着整理日志", nil, nil)
			k.does(first, "好", func() { k.later(first, map[string]any{"then": "整理日志", "answer_only": reminder}) })
			k.h.missionDispatchFn = func(context.Context, SendRequest) (SendResult, error) {
				return SendResult{}, say.Errorf("这台设备上没有这个目录")
			}
			setTestNow(k.h, k.h.now().Add(3*time.Minute))
			k.h.tickControls(t.Context())
			k.h.tickControls(t.Context())
			undone := k.told("该接着做「整理日志」了，但是没能开始：这台设备上没有这个目录\n\n在这里回一句，就接着做。")
			if reminded := k.told("到点了，提醒你：整理日志"); undone+reminded != 1 || (reminded == 1) != reminder {
				t.Fatalf("undone %d, reminded %d: %q", undone, reminded, k.lastWords())
			}
			k.h.missionDispatchFn = nil
			if next := k.send("那你现在整理", nil, nil); next.SessionID != first.SessionID {
				t.Fatalf("%+v", next)
			}
		})
	}
}

// He has asked for it every two minutes. That one of the times goes wrong is no
// reason to stop, and he hears it from Alex like a single reminder.
func TestARepeatedReminderGoesOnAfterATimeThatFailed(t *testing.T) {
	for name, goes := range map[string]func(*timer, protocol.DispatchCommandParams){
		"额度用完": func(k *timer, wake protocol.DispatchCommandParams) {
			k.fails(wake, "quota_exhausted", "usage limit reached")
		},
		"设备重启": (*timer).restarts,
	} {
		t.Run(name, func(t *testing.T) {
			k := newTimer(t)
			k.remindMe("每两分钟提醒我坐直，直到我说停", "坐直")
			native, mid := k.native, mustThread(t, k.h, k.tid).MissionID
			for i, said := range []string{"到点了，提醒你：坐直", "到点了，提醒你：坐直（第 2 次）", "到点了，提醒你：坐直（第 3 次）", "到点了，提醒你：坐直（第 4 次）"} {
				wake := k.due()
				k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
				k.later(wake, nil)
				goes(k, wake)
				// He can talk right away.
				talk := k.send("还在吗", nil, nil)
				if wake.ResumeRef != native || talk.ResumeRef != native {
					t.Fatalf("time %d: forgot what they talked about: %q, then %q", i+1, wake.ResumeRef, talk.ResumeRef)
				}
				k.does(talk, "在", nil)
				k.h.tickControls(t.Context())
				if k.told(said) != 1 {
					t.Fatalf("time %d: %q", i+1, k.lastWords())
				}
				if lane, _ := k.board(mid); lane != "等条件" {
					t.Fatalf("time %d: in %q", i+1, lane)
				}
			}
			for _, m := range k.page() {
				if strings.Contains(m.Content, "后面的几次先停了") {
					t.Fatalf("claims to have stopped: %q", m.Content)
				}
			}
			stop := k.send("好了不用提醒了", nil, nil)
			k.does(stop, "好", func() { asks(t, k.h, stop, map[string]any{"action": "cancel_wait"}) })
			setTestNow(k.h, k.h.now().Add(time.Hour))
			k.h.tickControls(t.Context())
			k.quiet()
		})
	}
}
