package hub

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// A conversation in a directory that no project looks after waits for the CI of what is
// checked out there.
func TestCIIsWaitedForWithoutAProject(t *testing.T) {
	const repo = "/work/site"
	sha := strings.Repeat("ab12", 10)
	h, mac := newerDesk(t)
	var refusal atomic.Pointer[protocol.WireError]
	refusal.Store(&protocol.WireError{Code: -32002, Message: "这台设备没有安装 GitHub CLI（gh），查不了 CI", Ours: true})
	var state atomic.Value
	state.Store(protocol.ProbeResult{Detail: "还在运行"})
	mac.answer = func(msg protocol.WireMessage) any {
		switch msg.Method {
		case protocol.MethodFindCI:
			if no := refusal.Load(); no != nil {
				return no
			}
			return protocol.CIPlace{Repository: repo, Commit: sha, Subject: "the change"}
		case protocol.MethodProjectProbe:
			var q protocol.ProjectProbe
			_ = json.Unmarshal(msg.Params, &q)
			if q.Kind == protocol.ProbeCI && q.Repository == repo && q.Commit == sha {
				return state.Load()
			}
		}
		return nil
	}
	res := chat(t, h, "等 CI 过了再发", map[string]string{"harness": "cc", "cwd": repo})
	cmd := mac.dispatched(1)
	wait := map[string]any{"action": "wait", "until": "ci", "then": "发布"}
	if _, no := calls(t, h, cmd, "alex_owner_request", wait); !strings.Contains(no, "没有登记") || !strings.Contains(no, "没有安装 GitHub CLI") {
		t.Fatal(no)
	}
	refusal.Store(nil)
	wait["commit"] = "fffffff"
	if _, no := calls(t, h, cmd, "alex_owner_request", wait); !strings.Contains(no, "不是 fffffff") {
		t.Fatal(no)
	}
	if mid := mustThread(t, h, res.ThreadID).MissionID; mid != "" {
		t.Fatalf("a refused wait left mission %s", mid)
	}
	delete(wait, "commit")
	if receipt := asks(t, h, cmd, wait)["receipt"].(string); !strings.Contains(receipt, "「the change」（ab12ab12a）的 CI 通过") {
		t.Fatal(receipt)
	}
	mac.answers(cmd, "登记好了。")
	mid := mustThread(t, h, res.ThreadID).MissionID
	if p := must(h.progress(t.Context())); len(p.Conditions) != 1 || p.Conditions[0].Target != "「the change」（ab12ab12a）的 CI 通过" {
		t.Fatalf("%+v", p.Conditions)
	}
	now := h.now()
	for _, step := range []struct {
		after        time.Duration
		says         protocol.ProbeResult
		asked, begun bool
	}{
		{after: 2 * time.Minute, says: protocol.ProbeResult{Idle: true, Detail: "还没有开始"}},
		{after: 4 * time.Minute, says: protocol.ProbeResult{Detail: "还在运行"}},
		{after: 6 * time.Minute, says: protocol.ProbeResult{Failed: true, Detail: "没有通过"}, asked: true},
		{after: 8 * time.Minute, says: protocol.ProbeResult{Ready: true, Detail: "已通过"}, begun: true}, // it was run again
	} {
		state.Store(step.says)
		setTestNow(h, now.Add(step.after))
		h.tickControls(t.Context())
		if c, err := h.store.Control(t.Context(), mid); err != nil || c.Asked != step.asked || (c.WaitID == "") != step.begun {
			t.Fatalf("%+v: %+v %v", step.says, c, err)
		}
	}
}

// A branch that the CI leaves out would be waited for until the wait stalls.
func TestCIThatNeverBeginsIsAskedAbout(t *testing.T) {
	h, mac := newerDesk(t)
	mac.answer = func(msg protocol.WireMessage) any {
		switch msg.Method {
		case protocol.MethodFindCI:
			return protocol.CIPlace{Repository: "/work/site", Commit: strings.Repeat("a", 40)}
		case protocol.MethodProjectProbe:
			return protocol.ProbeResult{Idle: true, Detail: "还没有开始"}
		}
		return nil
	}
	res := chat(t, h, "等 CI 过了再发", map[string]string{"harness": "cc", "cwd": "/work/site"})
	asks(t, h, mac.dispatched(1), map[string]any{"action": "wait", "until": "ci", "then": "发布"})
	mac.answers(mac.dispatched(1), "登记好了。")
	now := h.now()
	for _, late := range []bool{false, true} {
		if setTestNow(h, now.Add(5*time.Minute)); late {
			setTestNow(h, now.Add(ciStart+time.Minute))
		}
		h.tickControls(t.Context())
		if c, err := h.store.Control(t.Context(), mustThread(t, h, res.ThreadID).MissionID); err != nil || c.Asked != late || c.WaitID == "" {
			t.Fatalf("late %v: %+v %v", late, c, err)
		}
	}
}
