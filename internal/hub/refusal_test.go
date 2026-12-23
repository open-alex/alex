package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func waitForSession(t *testing.T, h *Hub, tid domain.ThreadID, want domain.SessionStatus) {
	t.Helper()
	waitForCondition(t, 10*time.Second, func() bool { return openThread(t, h, tid).Session.Status == want }, "the turn to be "+string(want))
}

// What the owner writes while a step waits for him says why he turns it down. It
// used to reach the executor a turn later.
func TestWordsGoAlongWithARefusal(t *testing.T) {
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
			wantWaiting(t, h, res.ThreadID, "held", "点「拒绝」会一起带给它", "别翻 Agents，只看当前目录 ./Alex", "再快一点")
			if w := webCall(t, h, "POST", "/api/v1/approvals/apr_1/resolve", map[string]any{"approved": false}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			waitForCondition(t, 10*time.Second, func() bool { return mac.count(protocol.MethodResolveApproval) == 1 }, "the answer")
			var order []string
			mac.mu.Lock()
			for _, msg := range mac.got {
				switch msg.Method {
				case protocol.MethodSteerTurn:
					var p protocol.SteerTurnParams
					_ = json.Unmarshal(msg.Params, &p)
					order = append(order, p.Prompt)
				case protocol.MethodResolveApproval:
					order = append(order, "answer")
				}
			}
			mac.mu.Unlock()
			if got := strings.Join(order, "|"); got != "别翻 Agents，只看当前目录 ./Alex|再快一点|answer" {
				t.Fatalf("the device heard %q", got)
			}
			wantWaiting(t, h, res.ThreadID, "", "")
			mac.done(first)
			mac.noMore(1)
			if said := openThread(t, h, res.ThreadID).said(); strings.Count(said, "别翻 Agents") != 1 {
				t.Fatalf("the conversation reads\n%s", said)
			}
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
