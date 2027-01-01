package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func (d *decider) heard() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.asked) + len(d.seen) + len(d.runs) + len(d.wards) + len(d.back)
}

func (f *firstMeeting) breaks(d *stopDevice, cmd protocol.DispatchCommandParams) {
	f.Helper()
	d.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAuthInvalid, "message": "not logged in"}))
}

// Alex's own steps in the meeting are held to reading, one conversation for each
// device. Nobody judges what is meant by them, and the owner's conversation keeps
// its permission and its session.
func TestTheStepsOfAMeetingReadAndNobodyJudgesThem(t *testing.T) {
	f := newMeeting(t)
	inSettings(t, f.h, "auto")
	judge := sorted(t, f.h)
	m := f.talked()
	talk, before := f.desk.dispatched(1), judge.heard()
	f.press(200, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_desk", "nod_laptop"}})
	reader, other := f.desk.dispatched(2), f.laptop.dispatched(1)
	f.desk.answers(reader, "- 先说结论。原话「先说结论」")
	f.laptop.answers(other, "没有")
	draft := f.desk.dispatched(3)
	if n := judge.heard(); n != before {
		t.Fatalf("the judge was asked %d times about steps of Alex's own", n-before)
	}
	if reader.ThreadID == other.ThreadID || draft.SessionID != talk.SessionID || draft.PermissionMode != domain.PermPlan || talk.PermissionMode != domain.PermAuto {
		t.Fatalf("reader %+v\nother %+v\ndraft %+v", reader, other, draft)
	}
	for tid, want := range map[domain.ThreadID]domain.PermissionMode{m.Thread: domain.PermAuto, reader.ThreadID: domain.PermPlan, other.ThreadID: domain.PermPlan} {
		th, err := f.h.store.GetThread(t.Context(), tid)
		if got := conversationTier(t.Context(), f.h, th); err != nil || got != want {
			t.Fatalf("%q shows %s, not %s: %v", th.Title, got, want, err)
		}
	}
	if sess, err := f.h.store.GetSession(t.Context(), draft.SessionID); err != nil || hearsNow(t.Context(), f.h, sess) {
		t.Fatalf("the page says that he is heard right away: %v", err)
	}
	const line = "这一轮按「只读」执行，这条对话仍是「自动」。"
	for _, tid := range []domain.ThreadID{m.Thread, reader.ThreadID, other.ThreadID} {
		if said := openThread(t, f.h, tid).said(); strings.Contains(said, "这条对话仍是") {
			t.Errorf("he is told of a tier that he did not choose:\n%s", said)
		}
	}
	f.desk.answers(draft, "好的。")
	f.say(m.Thread, "再聊两句", nil)
	if next := f.desk.dispatched(4); next.SessionID != talk.SessionID || next.PermissionMode != domain.PermAuto || next.OnlyTool != "" {
		t.Fatalf("after the draft: %+v", next)
	}
	f.desk.answers(f.desk.dispatched(4), "好的。")
	judge.says(decide.Say, "互相认识", 0.95)
	atHome(t, f.h, "看一眼磁盘还剩多少", map[string]string{"permission_mode": "plan"})
	if his := f.desk.dispatched(5); his.ThreadID != m.Thread || his.PermissionMode != domain.PermPlan || !strings.Contains(openThread(t, f.h, m.Thread).said(), line) {
		t.Fatalf("he chose read-only for one sentence, and nothing says so: %+v\n%s", his, openThread(t, f.h, m.Thread).said())
	}
	// What the owner says in a conversation that reads is read-only as well.
	f.say(reader.ThreadID, "还有别的吗", nil)
	if next := f.desk.dispatched(6); next.OnlyTool != protocol.HistoryTool || next.PermissionMode != domain.PermPlan || next.SessionID != reader.SessionID {
		t.Fatalf("said there: %+v", next)
	}
}

// How the meeting goes on is up to the owner, on its card. When he has Alex take
// over all that is open, only what he asked for is on the list.
func TestTheMeetingIsNoUnfinishedWork(t *testing.T) {
	f := newMeeting(t)
	real := f.say("", "整理值班手册", map[string]any{"node": "laptop", "harness": "cc"})
	f.laptop.failed(f.laptop.dispatched(1), domain.ErrNotRun)
	m := f.talked()
	f.press(200, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_desk", "nod_laptop"}})
	f.desk.answers(f.desk.dispatched(2), "- 先说结论。原话「先说结论」")
	f.breaks(f.laptop, f.laptop.dispatched(2))
	f.breaks(f.laptop, f.laptop.dispatched(3)) // the other program does no better
	f.breaks(f.desk, f.desk.dispatched(3))
	f.reaches(meetStuck)
	here := f.say("", "没完成的都做掉", map[string]any{"node": "desk", "harness": "codex"})
	open := func() (ids []domain.ThreadID) {
		t.Helper()
		work, err := openWork(t.Context(), f.h, here.ThreadID, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range work {
			ids = append(ids, it.Thread)
		}
		return ids
	}
	if ids := open(); len(ids) != 1 || ids[0] != real.ThreadID {
		t.Fatalf("takes up %v, only %s is open. The meeting is in %s", ids, real.ThreadID, m.Thread)
	}
	f.press(200, map[string]any{"action": "skip"})
	if ids := open(); len(ids) != 1 {
		t.Fatalf("he skipped it, and it is taken up: %v", ids)
	}
	f.say(m.Thread, "帮我看看磁盘还剩多少", nil)
	f.breaks(f.desk, f.desk.dispatched(5))
	if ids := open(); len(ids) != 2 {
		t.Fatalf("what he asked for there is left out: %v", ids)
	}
}

// A turn that goes on by itself after its device started again has no more to work
// with than before.
func TestAStepOfTheMeetingGoesOnWithItsOneTool(t *testing.T) {
	f := newMeeting(t)
	f.talked()
	f.press(200, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_desk"}})
	again := func(n int) (was, now protocol.DispatchCommandParams) {
		t.Helper()
		was = f.desk.dispatched(n)
		f.desk.event(was.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": was.CommandID, "cli_session_ref": "native-" + string(was.SessionID), "checkpoint_ready": true})
		f.desk.drop()
		f.desk.connect()
		if now = f.desk.dispatched(n + 1); now.PriorCommandID != was.CommandID || now.OnlyTool != was.OnlyTool || now.HistoryDays != was.HistoryDays || now.PermissionMode != domain.PermPlan {
			t.Fatalf("was held to %q for %d days, goes on with %q for %d as %+v", was.OnlyTool, was.HistoryDays, now.OnlyTool, now.HistoryDays, now)
		}
		return was, now
	}
	_, reader := again(2)
	f.desk.answers(reader, "- 先说结论。原话「先说结论」")
	if was, _ := again(4); was.OnlyTool != protocol.MeetTool {
		t.Fatalf("not the draft: %+v", was)
	}
}
