package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// asksAgain is an executor whose model does not answer. It never calls that a failure.
func (r *relay) asksAgain(times string) {
	r.Helper()
	r.mac.event(r.cmd.SessionID, protocol.EventActivityNote, map[string]any{"command_id": r.cmd.CommandID, "kind": protocol.ActivityRetry, "id": protocol.RetryLink, "text": times})
}

func (r *relay) after(d time.Duration) {
	r.Helper()
	at := time.Now().Add(d)
	r.h.SetClock(func() time.Time { return at })
	leaveUnanswered(r.Context(), r.h)
}

func (r *relay) cutOff() {
	r.Helper()
	r.mac.event(r.cmd.SessionID, protocol.EventSessionError, ending(r.cmd, map[string]any{"stopped": true, "error_class": domain.ErrProtocol, "message": "Codex interrupted"}))
}

func (r *relay) interrupts(want int) {
	r.Helper()
	if n := r.mac.count(protocol.MethodInterruptTurn); n != want {
		r.Fatalf("it was broken off %d times, want %d", n, want)
	}
}

// He watched "reconnecting" for twenty minutes, stopped it, said "go on" and got the same
// again. Now whoever comes next in the tier does it, and the conversation says why.
func TestAnotherExecutorGoesOnWhenTheModelStaysSilent(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	r.asksAgain("1")
	r.after(unansweredMost / 2)
	r.interrupts(0)
	r.asksAgain("4")
	r.after(unansweredMost + time.Second)
	r.interrupts(1)
	r.after(unansweredMost + 20*time.Second) // it is on its way, and not told twice
	r.interrupts(1)
	r.cutOff()
	took := r.mac.dispatched(2)
	if took.Harness != domain.HarnessCC || took.UserPrompt != "整理值班手册" {
		t.Fatalf("%s got %q", took.Harness, took.UserPrompt)
	}
	said := openThread(t, r.h, r.res.ThreadID).said()
	for _, want := range []string{"Codex（mac）连不上模型，改由 Claude Code（mac）接着做", "重试了 4 次，模型一直没有回应"} {
		if !strings.Contains(said, want) {
			t.Errorf("it does not say %q\n%s", want, said)
		}
	}
	if strings.Contains(said, "已停止") {
		t.Errorf("it says that he stopped it\n%s", said)
	}
	r.mac.done(took)
	if v := openThread(t, r.h, r.res.ThreadID); v.Thread.Status != "completed" {
		t.Fatal(v.Thread.Status)
	}
}

// The device stopped it, and the word of that got lost. It is no stop of his all the same.
func TestAStopWithoutAReplyIsNotTakenForHis(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	r.asksAgain("1")
	r.mac.ignores = true
	r.after(unansweredMost + time.Second)
	r.interrupts(1)
	r.cutOff()
	if took := r.mac.dispatched(2); took.Harness != domain.HarnessCC {
		t.Fatal(took.Harness)
	}
}

// Whatever is lost by breaking it off must be worth it: with nobody to go on, in the
// middle of a step or once the model is heard, it is left alone.
func TestASilentModelIsLeftOnlyForSomebodyElse(t *testing.T) {
	for name, c := range map[string]struct {
		then []map[string]any
		do   func(*relay)
		says string
	}{
		"nobody else": {nil, func(*relay) {}, "还在继续重连。现在没有别的执行器能接手"},
		"not his own": {[]map[string]any{{"harness": "cc"}}, func(r *relay) { r.step("trn_1", "agent", "Task", "查资料", "ok") }, "没有自动换执行器：这一轮还派了别的助手去做"},
		"half a step": {[]map[string]any{{"harness": "cc"}}, func(r *relay) {
			r.step("trn_1", "command", "shell", "make deploy", "running")
			r.asksAgain("2")
		}, ""},
		"heard again": {[]map[string]any{{"harness": "cc"}}, func(r *relay) { r.asksAgain("0") }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRelay(t, c.then...)
			r.begin(nil)
			r.asksAgain("1")
			c.do(r)
			r.asksAgain("7")
			if name == "heard again" {
				r.asksAgain("0")
			}
			r.after(time.Hour)
			r.after(time.Hour + time.Minute)
			r.interrupts(0)
			said := openThread(t, r.h, r.res.ThreadID).said()
			if c.says != "" && strings.Count(said, c.says) != 1 || c.says == "" && strings.Contains(said, "重试了") {
				t.Errorf("want %q once\n%s", c.says, said)
			}
			if v := openThread(t, r.h, r.res.ThreadID); v.Thread.Status != "running" {
				t.Fatal(v.Thread.Status)
			}
		})
	}
}

// A laptop that slept for the night has not waited for the model all that time.
func TestASleepingDeviceStartsToWaitAnew(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	r.asksAgain("1")
	r.mac.drop()
	waitForCondition(t, 3*time.Second, func() bool { return !r.h.nodes.IsOnline("nod_mac") }, "the device to leave")
	r.after(8 * time.Hour)
	r.mac.connect(r.cmd.SessionID)
	r.after(8*time.Hour + unansweredMost/2)
	r.interrupts(0)
}

// He stopped it in the same moment. Then nobody goes on.
func TestHisStopCountsMoreThanASilentModel(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	r.asksAgain("1")
	r.after(time.Hour)
	if _, err := r.h.InterruptThread(t.Context(), r.res.ThreadID, "owner"); err != nil {
		t.Fatal(err)
	}
	r.cutOff()
	waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), r.res.ThreadID) }, "the turn to end")
	r.mac.noMore(1)
	if v := openThread(t, r.h, r.res.ThreadID); v.Thread.Status != "interrupted" {
		t.Fatalf("%s\n%s", v.Thread.Status, v.said())
	}
}

// Not only a used up quota keeps an account from answering.
func TestWhateverIsWrongWithTheAccountSomebodyElseGoesOn(t *testing.T) {
	for class, why := range map[domain.ErrorClass]string{
		domain.ErrAuthInvalid: "的登录失效了，改由 Claude Code",
		domain.ErrAPI5xx:      "连不上模型，改由 Claude Code",
		domain.ErrModel:       "用不了所选的模型，改由 Claude Code",
	} {
		t.Run(string(class), func(t *testing.T) {
			r := newRelay(t, map[string]any{"harness": "cc"})
			r.begin(nil)
			r.mac.failed(r.cmd, class)
			if took := r.mac.dispatched(2); took.Harness != domain.HarnessCC || took.UserPrompt != "整理值班手册" {
				t.Fatalf("%s got %q", took.Harness, took.UserPrompt)
			}
			if said := openThread(t, r.h, r.res.ThreadID).said(); !strings.Contains(said, why) {
				t.Fatalf("it does not say %q\n%s", why, said)
			}
		})
	}
}

// What is wrong with the work or the device is no better with somebody else.
func TestOtherFailuresStayWhereTheyAre(t *testing.T) {
	for _, class := range []domain.ErrorClass{domain.ErrPolicyBlocked, domain.ErrTooLarge, domain.ErrProtocol} {
		r := newRelay(t, map[string]any{"harness": "cc"})
		r.begin(nil)
		r.mac.failed(r.cmd, class)
		waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), r.res.ThreadID) }, "the turn to end")
		r.mac.noMore(1)
	}
}

// He named this one, and wants the work done all the same when it cannot be used. What he
// says next stays with the one that took over, and that one is no choice of his.
func TestAnExecutorHeNamedIsReplacedWhenItCannotBeUsed(t *testing.T) {
	for name, breaks := range map[string]func(*relay){
		"signed out": func(r *relay) { r.mac.failed(r.cmd, domain.ErrAuthInvalid) },
		"silent": func(r *relay) {
			r.asksAgain("4")
			r.after(unansweredMost + time.Second)
			r.interrupts(1)
			r.cutOff()
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRelay(t, map[string]any{"harness": "cc"}, map[string]any{"harness": "agy"})
			r.begin(map[string]any{"tier": "", "harness": "codex"})
			if v := openThread(t, r.h, r.res.ThreadID); v.Session.Tier != "" {
				t.Fatalf("it is not named, but of %q", v.Session.Tier)
			}
			breaks(r)
			took := r.mac.dispatched(2)
			if took.Harness != domain.HarnessCC || took.UserPrompt != "整理值班手册" {
				t.Fatalf("%s got %q", took.Harness, took.UserPrompt)
			}
			if said := openThread(t, r.h, r.res.ThreadID).said(); !strings.Contains(said, "改由 Claude Code（mac）接着做，想用回 Codex 随时可以再选它") {
				t.Fatal(said)
			}
			r.mac.done(took)
			waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), r.res.ThreadID) }, "the turn to end")
			tell(t, r.h, r.res.ThreadID, "再补一节", nil)
			next := r.mac.dispatched(3)
			if next.Harness != domain.HarnessCC {
				t.Fatalf("what he said next went to %s", next.Harness)
			}
			r.mac.failed(next, domain.ErrQuotaExhaust)
			if last := r.mac.dispatched(4); last.Harness != domain.HarnessAgy {
				t.Fatalf("%s went on", last.Harness)
			}
		})
	}
}

// A used up quota comes back at a known time, so there he still decides himself.
func TestAnExecutorHeNamedStaysAtItsLimit(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(map[string]any{"tier": "", "harness": "codex"})
	r.limit()
	r.stays("")
}

// An instruction on a goal goes on as well, on the same receipt.
func TestAGoalGoesOnWithSomebodyElse(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "cc"})
	mid := missionIn(t, d.h, project(t, d.h, "对账工具"))
	item := instruct(t, d.h, mid, "核对四月流水")
	first := d.mac.dispatched(1)
	d.mac.failed(first, domain.ErrAuthInvalid)
	second := d.mac.dispatched(2)
	if second.Harness != domain.HarnessCC {
		t.Fatal(second.Harness)
	}
	d.mac.answers(second, "四月流水相符")
	items, err := d.h.store.ListMissionMailbox(t.Context(), mid)
	if err != nil || len(items) != 1 || items[0].ID != item.ID || items[0].Status != "done" || items[0].SessionID != second.SessionID {
		t.Fatalf("%+v %v", items, err)
	}
}

// The conversation in the picture: it only reads the history, and its device has nobody
// else who can. The first turn ends, so that the meeting goes on without that device. What
// he says there himself goes on asking, and he reads why.
func TestReadingTheHistoryDoesNotWaitForASilentModel(t *testing.T) {
	f := newMeeting(t)
	f.talked()
	f.press(200, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_desk"}})
	silent := func(cmd protocol.DispatchCommandParams) {
		t.Helper()
		f.desk.event(cmd.SessionID, protocol.EventActivityNote, map[string]any{"command_id": cmd.CommandID, "kind": protocol.ActivityRetry, "id": protocol.RetryLink, "text": "3"})
		f.passed.Add(int64(unansweredMost + time.Second))
		leaveUnanswered(t.Context(), f.h)
	}
	first := f.desk.dispatched(2)
	silent(first)
	f.desk.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"stopped": true}))
	second := f.desk.dispatched(3)
	if second.ThreadID != first.ThreadID || second.Harness == first.Harness || second.OnlyTool != protocol.HistoryTool {
		t.Fatalf("the other program was not asked the same: %+v", second)
	}
	mustStop(t, f.h, second.ThreadID, "")
	f.desk.killed(second)
	waitForCondition(t, 5*time.Second, func() bool { return f.h.AtRest(t.Context(), second.ThreadID) }, "the stop")
	n := f.desk.count(protocol.MethodInterruptTurn)
	f.say(second.ThreadID, "继续", nil)
	var his protocol.DispatchCommandParams
	waitForCondition(t, 5*time.Second, func() bool {
		for i := range f.desk.count(protocol.MethodDispatchCommand) {
			if cmd := f.desk.dispatched(i + 1); cmd.UserPrompt == "继续" {
				his = cmd
			}
		}
		return his.CommandID != ""
	}, "his words to reach the device")
	silent(his)
	if got := f.desk.count(protocol.MethodInterruptTurn); got != n {
		t.Fatal("his turn was broken off with nobody to go on")
	}
	if said := openThread(t, f.h, his.ThreadID).said(); !strings.Contains(said, "一直连不上模型，还在继续重连。现在没有别的执行器能接手") {
		t.Fatal(said)
	}
}
