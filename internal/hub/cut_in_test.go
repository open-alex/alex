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

func TestUnsupportedSteerKeepsTheOriginalOrder(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	mac.begins(first)
	tell(t, h, res.ThreadID, "再加一个日期", nil)
	tell(t, h, res.ThreadID, "先别动标题", nil)
	list := waitingIn(t, h, res.ThreadID)
	for range 2 {
		w := webCall(t, h, "POST", "/api/v1/followups/"+list[1].ID+"/now", nil, nil)
		if w.Code != 409 || !strings.Contains(w.Body.String(), noCutIn) {
			t.Fatalf("unsupported: %d %s", w.Code, w.Body)
		}
	}
	if mac.count(protocol.MethodInterruptTurn) != 0 || mac.count(protocol.MethodSteerTurn) != 0 {
		t.Fatal("unsupported click changed the running turn")
	}
	mac.done(first)
	for i, text := range []string{"再加一个日期", "先别动标题"} {
		got := mac.dispatched(i + 2)
		if got.UserPrompt != text {
			t.Fatal(got.UserPrompt)
		}
		mac.done(got)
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
	wantWaiting(t, h, res.ThreadID, "apart", "已另开", "查一下明天的天气")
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
