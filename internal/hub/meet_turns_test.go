package hub

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// writes is a meeting at the point where Alex was asked for the draft.
func (f *firstMeeting) writes() (meetView, protocol.DispatchCommandParams) {
	f.Helper()
	f.talked()
	m := f.press(200, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_desk"}})
	f.desk.answers(f.desk.dispatched(2), "- 先说结论。原话「先说结论」")
	draft := f.desk.dispatched(3)
	if draft.OnlyTool != protocol.MeetTool || draft.ThreadID != m.Thread {
		f.Fatalf("not asked for a draft: %+v", draft)
	}
	return m, draft
}

// The turn that writes the draft can do nothing else, so what the owner says
// meanwhile is for the next one.
func TestWhatHeSaysWhileTheDraftIsWrittenWaitsForATurnOfItsOwn(t *testing.T) {
	f := newMeeting(t)
	m, draft := f.writes()
	const wish = "顺便帮我看看今天的日程"
	if res := f.say(m.Thread, wish, nil); !res.Held || res.Steered || f.desk.count(protocol.MethodSteerTurn) != 0 {
		t.Fatalf("put into a turn that has one tool: %+v", res)
	}
	f.tool(f.desk, draft, protocol.MeetTool, map[string]any{"action": "draft", "lines": []map[string]any{{"section": "name", "text": "小林"}}})
	f.desk.answers(draft, "草稿在下面。")
	next := f.desk.dispatched(4)
	if next.UserPrompt != wish || next.OnlyTool != "" || next.ThreadID != m.Thread {
		t.Fatalf("next is %+v", next)
	}
	if m := f.look(); m.State != meetDraft {
		t.Fatalf("the draft is gone: %+v", m)
	}
}

func TestStoppingTheDraftLeavesItToHim(t *testing.T) {
	f := newMeeting(t)
	m, draft := f.writes()
	mustStop(t, f.h, m.Thread, "")
	f.desk.killed(draft)
	f.reaches(meetStuck)
	watchMeeting(t.Context(), f.h)
	if n := f.desk.count(protocol.MethodDispatchCommand); n != 3 {
		t.Fatalf("stopped, and it began again: %d turns", n)
	}
	f.press(200, map[string]any{"action": "write"})
	if again := f.desk.dispatched(4); again.OnlyTool != protocol.MeetTool {
		t.Fatalf("%+v", again)
	}
}

// Another executor takes the turn over as it is: with that one tool, and not as
// something the owner said. One that cannot be held to a tool is passed over.
func TestADraftHandedOverStaysADraft(t *testing.T) {
	f := newMeeting(t)
	f.desk.drop()
	f.laptop.drop()
	all := func(d *stopDevice, _ *domain.Node) {
		d.runs = []domain.HarnessKind{domain.HarnessCodex, domain.HarnessAgy, domain.HarnessCC}
	}
	f.desk = newStopDevice(t, f.h, "desk", all)
	if w := webCall(t, f.h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "codex"}, {"harness": "agy"}, {"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	m := f.press(200, map[string]any{"action": "begin"})
	f.say(m.Thread, "叫我小林就行", map[string]any{"tier": "workhorse"})
	f.desk.works(f.desk.dispatched(1), "native")
	f.desk.answers(f.desk.dispatched(1), "好的，小林。")
	f.press(200, map[string]any{"action": "write"})
	draft := f.desk.dispatched(2)
	f.desk.event(draft.SessionID, protocol.EventSessionError, ending(draft, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	next := f.desk.dispatched(3)
	if next.OnlyTool != protocol.MeetTool || next.Harness != domain.HarnessCC || next.UserPrompt != draft.UserPrompt {
		t.Fatalf("handed over as %+v", next)
	}
	for _, msg := range openThread(t, f.h, m.Thread).Messages {
		if msg.SenderType == "user" && msg.Content != "叫我小林就行" {
			t.Fatalf("passed off as his: %s", msg.Content)
		}
	}
	if m := f.look(); m.State != meetWriting {
		t.Fatalf("gave up meanwhile: %+v", m)
	}
}

// Whoever talks with him may be an executor that cannot be held to a tool.
func TestTheDraftIsWrittenByOneThatCanBeHeldToIt(t *testing.T) {
	f := newMeeting(t)
	f.desk.drop()
	f.laptop.drop()
	f.desk = newStopDevice(t, f.h, "desk", func(d *stopDevice, _ *domain.Node) {
		d.runs = []domain.HarnessKind{domain.HarnessAgy, domain.HarnessCC}
	})
	m := f.press(200, map[string]any{"action": "begin"})
	f.say(m.Thread, "叫我小林就行", map[string]any{"node": "desk", "harness": "agy"})
	f.desk.answers(f.desk.dispatched(1), "好的，小林。")
	f.press(200, map[string]any{"action": "write"})
	if p := f.desk.dispatched(2); p.Harness != domain.HarnessCC || p.OnlyTool != protocol.MeetTool || p.ThreadID != m.Thread {
		t.Fatalf("written by %+v", p)
	}
	p := protocol.DispatchCommandParams{Harness: domain.HarnessAgy, OnlyTool: protocol.MeetTool}
	if err := f.h.nodes.sendMethod(t.Context(), f.desk.id, "x", protocol.MethodDispatchCommand, p); err == nil {
		t.Fatal("run with every tool it has")
	}
}

// Claude Code forgets between two turns what was added to its instructions, so
// it is told each time what the conversation is for, and where they stand.
func TestEverySentenceOfTheMeetingComesWithWhatItIsFor(t *testing.T) {
	f := newMeeting(t)
	m := f.press(200, map[string]any{"action": "begin"})
	var last protocol.DispatchCommandParams
	for i, said := range []string{"叫我小林就行", "我是做后端的", "先帮我看看磁盘还剩多少"} {
		f.say(m.Thread, said, map[string]any{"node": "desk", "harness": "cc"})
		cmd := f.desk.dispatched(i + 1)
		if cmd.By != protocol.ByOwner || cmd.PermissionMode != domain.PermBypass || i > 0 && cmd.SessionID != last.SessionID {
			t.Fatalf("turn %d: %q in %q on %s, previous session %s", i+1, cmd.By, cmd.PermissionMode, cmd.SessionID, last.SessionID)
		}
		last = cmd
		if !strings.Contains(last.LedgerBlock, "【互相认识】") || !strings.Contains(last.LedgerBlock, "末尾") {
			t.Fatalf("%q came with %q", said, last.LedgerBlock)
		}
		f.desk.works(last, "native")
		f.desk.answers(last, "好的。")
	}
	if last.ResumeRef == "" {
		t.Fatal("not the same conversation of the executor")
	}
	f.press(200, map[string]any{"action": "ask"})
	f.say(m.Thread, "周末别打扰我", nil)
	if p := f.desk.dispatched(4); !strings.Contains(p.LedgerBlock, "等本人点") {
		t.Fatalf("does not know that the card is up: %s", p.LedgerBlock)
	}
}

func TestTheGreetingMakesRoomForWork(t *testing.T) {
	// The page asks again whenever it hears of a change, so looking is not one.
	t.Run("looking changes nothing", func(t *testing.T) {
		f := newMeeting(t)
		f.look()
		ch, stop := f.h.bus.Subscribe()
		defer stop()
		f.look()
		f.say("", "帮我整理下载目录", map[string]any{"node": "desk", "harness": "codex"})
		f.look()
		f.look()
		n := 0
		for {
			select {
			case ev := <-ch:
				if ev.Type == "meet.updated" {
					n++
				}
				continue
			case <-time.After(300 * time.Millisecond):
			}
			break
		}
		if n != 1 {
			t.Fatalf("told of %d changes, one was made", n)
		}
		if _, err := changeMeeting(t.Context(), f.h, func(m *meeting) error { *m = meeting{}; return nil }); err != nil {
			t.Fatal(err)
		}
		<-ch
		if m := f.look(); m.State != "" || len(ch) != 0 { // somebody who was here before all this
			t.Fatalf("%+v, %d changes", m, len(ch))
		}
	})
	t.Run("he begins with something else", func(t *testing.T) {
		f := newMeeting(t)
		if m := f.look(); m.State != meetOffered {
			t.Fatalf("%+v", m)
		}
		f.say("", "帮我整理下载目录", map[string]any{"node": "desk", "harness": "codex"})
		if m := f.look(); m.State != meetSkipped {
			t.Fatalf("still greeted: %+v", m)
		}
	})
	t.Run("he puts it away half way", func(t *testing.T) {
		f := newMeeting(t)
		f.press(409, map[string]any{"action": "tuck"})
		f.press(200, map[string]any{"action": "begin"})
		m := f.press(200, map[string]any{"action": "tuck"})
		if m.State != meetTalking || m.Tucked != meetTalking {
			t.Fatalf("%+v", m)
		}
		if m = f.press(200, map[string]any{"action": "ask"}); m.Tucked == m.State {
			t.Fatalf("something waits for him, and he is not shown: %+v", m)
		}
	})
}

// A profile written before all this keeps every line, also those that an earlier
// version had found by itself.
func TestAProfileOfAnEarlierVersionStaysAsItIs(t *testing.T) {
	f := newMeeting(t)
	f.say("", "整理一下桌面", map[string]any{"node": "desk", "harness": "codex"})
	if w := webCall(t, f.h, "PUT", "/api/v1/settings", map[string]any{"revision": "new", "name": "小林", "on": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	const old = `<!-- feishu-owner:  -->
---
focus: |-
    订单系统
    天气站
tools: Codex 和 Claude 都用
generated:
    ask-first: bce746ce655d911ec581bbb9
    topic-x: adf803084e3bf23208bc4e79
excluded:
    - no-emoji
name: 小林
style: |-
    少用术语
    别客套
web_enabled: true
---

回答先给结论
用中文
改库前先问
`
	if err := os.WriteFile(f.h.profilePath(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.h.store.SetSystemState(t.Context(), "native-profile-v1", `{"ID":"j1","Revision":3,"Status":"running","Days":30,"Automatic":true}`); err != nil {
		t.Fatal(err)
	}
	f.h = New(f.h.store, f.h.vault, f.h.cfg)
	whole := func(when, preferences string) personalSettings {
		t.Helper()
		p := f.profile()
		if p.Name != "小林" || p.Preferences != preferences || p.Style != "少用术语\n别客套" || p.Focus != "订单系统\n天气站" || p.Tools != "Codex 和 Claude 都用" || !p.On {
			t.Fatalf("%s: %+v", when, p)
		}
		return p
	}
	const kept = "回答先给结论\n用中文\n改库前先问"
	p := whole("read", kept)
	if m := f.look(); m.State != "" {
		t.Fatalf("greeted like a stranger: %+v", m)
	}
	p.Preferences += "\n周末别打扰"
	if w := webCall(t, f.h, "PUT", "/api/v1/settings", p, nil); w.Code != http.StatusOK {
		t.Fatal(w.Body)
	}
	whole("saved", p.Preferences)
}

// What he said to Alex himself is his word too, once he agreed to have it looked at.
// The conversations of others and what he took back are not.
func TestWhatHeSaidToAlexCountsForThePortrait(t *testing.T) {
	f := newMeeting(t)
	const his = "图表的颜色别太花"
	th := f.say("", his, map[string]any{"node": "desk", "harness": "codex"}).ThreadID
	f.desk.answers(f.desk.dispatched(1), "好的。")
	m := f.press(200, map[string]any{"action": "begin"})
	if got := saidToAlex(t.Context(), f.h, m.meeting); got != "" {
		t.Fatalf("looked at before he agreed: %s", got)
	}
	f.press(200, map[string]any{"action": "ask"})
	f.press(200, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_laptop"}})
	f.laptop.answers(f.laptop.dispatched(1), "没有看到可写的")
	waitForCondition(t, 5*time.Second, func() bool {
		return f.desk.count(protocol.MethodDispatchCommand)+f.laptop.count(protocol.MethodDispatchCommand) == 3
	}, "the draft to be asked for")
	d := f.desk
	if d.count(protocol.MethodDispatchCommand) < 2 {
		d = f.laptop
	}
	draft := d.dispatched(2)
	if !strings.Contains(draft.UserPrompt, "「"+his+"」") {
		t.Fatalf("not among the material: %s", draft.UserPrompt)
	}
	line := func(quote string) map[string]any {
		return map[string]any{"action": "draft", "lines": []map[string]any{{"section": "taste", "text": "配色偏好克制", "stated": true, "basis": []map[string]string{{"quote": quote}}}}}
	}
	if got := f.tool(d, draft, protocol.MeetTool, line("颜色要鲜艳")); got.Allowed {
		t.Fatal("a quote that is nowhere")
	}
	if got := f.tool(d, draft, protocol.MeetTool, line(his)); !got.Allowed {
		t.Fatal(got.Reason)
	}
	if m := f.look(); len(m.Draft) != 1 || m.Draft[0].Basis[0].Quote != his || th == m.Thread {
		t.Fatalf("%+v", m.Draft)
	}
}
