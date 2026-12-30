package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func waitForSession(t *testing.T, h *Hub, tid domain.ThreadID, want domain.SessionStatus) {
	t.Helper()
	waitForCondition(t, 10*time.Second, func() bool { return openThread(t, h, tid).Session.Status == want }, "the turn to be "+string(want))
}

// Denying a step does not consent to steering the entire queue.
func TestWordsKeepTheirOrderAfterARefusal(t *testing.T) {
	for _, kind := range []string{"cc", "fake"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "总结一下这个项目", map[string]string{"harness": kind})
			first := mac.dispatched(1)
			mac.event(first.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "kind": "tool_permission", "body": `{"command":"ls ~/Agents"}`, "command_id": first.CommandID})
			waitForSession(t, h, res.ThreadID, domain.SessionWaitingApproval)
			tell(t, h, res.ThreadID, "别翻 Agents，只看当前目录 ./Alex", nil)
			tell(t, h, res.ThreadID, "再快一点", nil)
			wantWaiting(t, h, res.ThreadID, "held", "请先点那张批准卡片", "别翻 Agents，只看当前目录 ./Alex", "再快一点")
			if w := webCall(t, h, "POST", "/api/v1/approvals/apr_1/resolve", map[string]any{"approved": false}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			waitForCondition(t, 10*time.Second, func() bool { return mac.count(protocol.MethodResolveApproval) == 1 }, "the answer")
			if mac.count(protocol.MethodSteerTurn) != 0 {
				t.Fatal("denial steered ordinary requests")
			}
			mac.done(first)
			for i, words := range []string{"别翻 Agents，只看当前目录 ./Alex", "再快一点"} {
				next := mac.dispatched(i + 2)
				if next.UserPrompt != words {
					t.Fatal(next.UserPrompt)
				}
				mac.done(next)
			}
			mac.noMore(3)
		})
	}
}

// An approval is no reason to send them, and what only fits the next turn waits.
func TestOtherWordsStillWait(t *testing.T) {
	for name, tc := range map[string]struct {
		approved bool
		more     map[string]any
		deaf     *protocol.WireError
	}{
		"approved":            {approved: true},
		"another executor":    {more: map[string]any{"harness": "fake"}},
		"the device does not": {deaf: &protocol.WireError{Code: -32003, Message: "queued for next turn"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			mac.deaf = tc.deaf
			res := chat(t, h, "总结一下这个项目", map[string]string{"harness": "cc"})
			first := mac.dispatched(1)
			mac.event(first.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "kind": "tool_permission", "body": `{"command":"ls ~/Agents"}`, "command_id": first.CommandID})
			waitForSession(t, h, res.ThreadID, domain.SessionWaitingApproval)
			tell(t, h, res.ThreadID, "只看当前目录", tc.more)
			if w := webCall(t, h, "POST", "/api/v1/approvals/apr_1/resolve", map[string]any{"approved": tc.approved}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			waitForCondition(t, 10*time.Second, func() bool { return mac.count(protocol.MethodResolveApproval) == 1 }, "the answer")
			if mac.count(protocol.MethodResolveApproval) != 1 || tc.deaf == nil && mac.count(protocol.MethodSteerTurn) != 0 {
				t.Fatalf("%d answers, %d words", mac.count(protocol.MethodResolveApproval), mac.count(protocol.MethodSteerTurn))
			}
			wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "只看当前目录")
			mac.done(first)
			if next := mac.dispatched(2); next.UserPrompt != "只看当前目录" {
				t.Fatalf("%+v", next)
			}
		})
	}
}

// The device takes its time with the words. He stops the turn meanwhile, and
// nothing brings it back: not the answer, and not what is said of it.
func TestStopWhileARefusalIsOnItsWay(t *testing.T) {
	t.Parallel()
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "总结一下这个项目", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "kind": "tool_permission", "body": `{"command":"ls ~/Agents"}`, "command_id": first.CommandID})
	waitForSession(t, h, res.ThreadID, domain.SessionWaitingApproval)
	sorted(t, h).mind("别翻 Agents", .99)
	mac.mu.Lock()
	mac.mute = true
	mac.mu.Unlock()
	refused := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		refused <- webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": res.ThreadID, "prompt": "别翻 Agents"}, viaLocal)
	}()
	var words protocol.SteerTurnParams
	mac.wait(protocol.MethodSteerTurn, 1, &words)

	mustStop(t, h, res.ThreadID, "停")
	mac.mu.Lock()
	id := mac.got[slices.IndexFunc(mac.got, func(m protocol.WireMessage) bool { return m.Method == protocol.MethodSteerTurn })].ID
	mac.mu.Unlock()
	mac.send(protocol.WireMessage{ID: id, Result: json.RawMessage(`{"ok":true}`)}, nil)
	select {
	case w := <-refused:
		if w.Code != http.StatusOK {
			t.Errorf("he is told %d %s", w.Code, w.Body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the refusal is still on its way")
	}
	if got := openThread(t, h, res.ThreadID).Session.Status; got == domain.SessionRunning {
		t.Error("the page says that it runs again")
	}
	mac.killed(first)
	waitForSession(t, h, res.ThreadID, domain.SessionInterrupted)
	if n := mac.count(protocol.MethodResolveApproval); n != 0 {
		t.Errorf("a stopped turn got %d answers", n)
	}
}
