package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// begins has a device say that a turn is under way.
func (d *stopDevice) begins(cmd protocol.DispatchCommandParams) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-" + string(cmd.SessionID)})
}

// Claude hears nothing while it works. What cannot wait stops the turn, and goes on in
// the same session with it, before whatever else waits.
func TestWordsThatCannotWaitStopTheTurn(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	tell(t, h, res.ThreadID, "再加一个日期", map[string]any{"effort": "high"})
	tell(t, h, res.ThreadID, "先别动标题", nil)
	now := func(id string) int { return webCall(t, h, "POST", "/api/v1/followups/"+id+"/now", nil, nil).Code }
	list := waitingIn(t, h, res.ThreadID)
	if now(list[1].ID) == 200 {
		t.Fatal("stopped a turn that cannot be gone on with yet")
	}
	mac.begins(first)
	if code := now(list[1].ID); code != 200 {
		t.Fatalf("now: %d", code)
	}
	if p := mac.stopped(1); p.SessionID != first.SessionID {
		t.Fatalf("stopped %s", p.SessionID)
	}
	if got := waitingIn(t, h, res.ThreadID)[1].Note; !strings.Contains(got, "正在停下手头这一步") {
		t.Fatalf("it says %q", got)
	}
	if code := now(list[1].ID); code != 200 {
		t.Fatalf("tapped twice: %d", code)
	}
	mac.noMore(1)
	mac.killed(first)
	next := mac.dispatched(2)
	if next.SessionID != first.SessionID || next.ResumeRef == "" || !strings.HasPrefix(next.UserPrompt, "先别动标题") || !strings.Contains(next.UserPrompt, "没做完的接着做完") {
		t.Fatalf("went on in %s (%q) with %q", next.SessionID, next.ResumeRef, next.UserPrompt)
	}
	wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "再加一个日期")
	said := openThread(t, h, res.ThreadID).said()
	if !strings.Contains(said, "已停下手头这一步") || !strings.Contains(said, "user: 先别动标题") || strings.Contains(said, "Alex 的记录") {
		t.Fatalf("the conversation reads\n%s", said)
	}
	mac.done(next)
	if last := mac.dispatched(3); last.UserPrompt != "再加一个日期" {
		t.Fatalf("then came %q", last.UserPrompt)
	}
}

// Codex takes them in without a stop, although others wait before them.
func TestWordsThatCannotWaitAreHeard(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", nil)
	first := mac.dispatched(1)
	mac.begins(first)
	tell(t, h, res.ThreadID, "想仔细一点", map[string]any{"effort": "high"})
	tell(t, h, res.ThreadID, "先别动标题", nil)
	list := wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "想仔细一点", "先别动标题")
	if w := webCall(t, h, "POST", "/api/v1/followups/"+list[1].ID+"/now", nil, nil); w.Code != 200 {
		t.Fatalf("now: %d %s", w.Code, w.Body)
	}
	var p protocol.SteerTurnParams
	if mac.wait(protocol.MethodSteerTurn, 1, &p); p.Prompt != "先别动标题" || mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatalf("%+v", p)
	}
	wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "想仔细一点")
}

// Put behind work it has nothing to do with, a sentence begins its own conversation. The
// work goes on, and the sentence is done once.
func TestWaitingWordsBeginAConversationOfTheirOwn(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	tell(t, h, res.ThreadID, "查一下明天的天气", map[string]any{"external_msg_id": "w-1"})
	id := waitingIn(t, h, res.ThreadID)[0].ID
	w := webCall(t, h, "POST", "/api/v1/followups/"+id+"/apart", nil, nil)
	var out SendResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ThreadID == "" || out.ThreadID == res.ThreadID {
		t.Fatalf("apart: %d %s", w.Code, w.Body)
	}
	next := mac.dispatched(2)
	if next.SessionID == first.SessionID || !strings.HasPrefix(next.UserPrompt, "查一下明天的天气") || !strings.Contains(next.UserPrompt, "整理值班手册") {
		t.Fatalf("%s got %q", next.SessionID, next.UserPrompt)
	}
	if mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatal("the running turn was touched")
	}
	wantWaiting(t, h, res.ThreadID, "", "")
	if said := openThread(t, h, out.ThreadID).said(); said != "user: 查一下明天的天气" {
		t.Fatalf("the new one reads\n%s", said)
	}
	if s := openThread(t, h, res.ThreadID).Session.Status; s != domain.SessionRunning && s != domain.SessionStarting {
		t.Fatalf("the old one is %s", s)
	}
	if w := webCall(t, h, "POST", "/api/v1/followups/"+id+"/apart", nil, nil); w.Code == 200 {
		t.Fatal("begun twice")
	}
	mac.done(first)
	mac.noMore(2)
}
