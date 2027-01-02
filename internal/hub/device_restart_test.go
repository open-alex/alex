package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
)

// slowDevice is a real device program whose executor takes its time and, like the real
// ones, reports an error when it is ended along with the program.
func slowDevice(t *testing.T, h *Hub, dir string) *adapter.FakeAdapter {
	t.Helper()
	cli := adapter.NewFakeAdapter("")
	realDevice(t, h, func(c *node.DaemonConfig) {
		c.NodeDir, c.Adapters = dir, map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: cli}
	})
	return cli
}

func beganFree(t *testing.T, h *Hub, tid domain.ThreadID) {
	t.Helper()
	waitForCondition(t, 5*time.Second, func() bool {
		d, _, err := h.store.LastTurn(t.Context(), tid)
		return err == nil && d.State == "sent" && d.Item.Free
	}, "the turn to begin")
}

func wentAway(t *testing.T, h *Hub) {
	t.Helper()
	waitForCondition(t, 5*time.Second, func() bool { return !h.nodes.IsOnline("nod_mac") }, "the device to leave")
}

// The device program is restarted in the middle of a turn in full access. The turn goes on
// by itself in the executor's own conversation, and is done.
func TestFullAccessGoesOnAfterItsDeviceRestarted(t *testing.T) {
	h, dir := newTestHub(t), t.TempDir()
	inSettings(t, h, "bypass")
	var tid domain.ThreadID
	if !t.Run("before", func(t *testing.T) {
		slowDevice(t, h, dir)
		tid = chat(t, h, "[FAKE:SLOW] 跑一遍数据", nil).ThreadID
		beganFree(t, h, tid)
	}) {
		return
	}
	wentAway(t, h)
	if s := openThread(t, h, tid).Session.Status; s != domain.SessionRunning {
		t.Fatalf("while the device is away it is %s", s)
	}
	slowDevice(t, h, dir)
	waitForCondition(t, 20*time.Second, func() bool { return h.AtRest(t.Context(), tid) }, "the turn to be done")
	d, status, err := h.store.LastTurn(t.Context(), tid)
	said := openThread(t, h, tid).said()
	if err != nil || d.State != "done" || status != string(domain.SessionCompleted) || d.Item.Again == nil {
		t.Fatalf("it ended %s, %s: %v\n%s", d.State, status, err, said)
	}
	if strings.Count(said, "设备重启过，已接着做。") != 1 || !strings.Contains(said, "程序重启过") || strings.Contains(said, "error") {
		t.Errorf("the conversation reads\n%s", said)
	}
}

// What he stopped does not go on, whether the device heard of it or not.
func TestWhatHeStoppedDoesNotGoOnAfterARestart(t *testing.T) {
	h, dir := newTestHub(t), t.TempDir()
	inSettings(t, h, "bypass")
	var tid domain.ThreadID
	if !t.Run("before", func(t *testing.T) {
		slowDevice(t, h, dir)
		tid = chat(t, h, "[FAKE:SLOW] 跑一遍数据", nil).ThreadID
		beganFree(t, h, tid)
	}) {
		return
	}
	wentAway(t, h)
	pressStop(t, h, tid)
	slowDevice(t, h, dir)
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), tid) }, "the stop to be settled")
	if d, _, err := h.store.LastTurn(t.Context(), tid); err != nil || d.Item.Again != nil || strings.Contains(openThread(t, h, tid).said(), "已接着做") {
		t.Fatalf("it went on: %+v %v", d.Item, err)
	}
}

// goesOnDesk has a turn in full access on a device that a test takes away and brings back.
func goesOnDesk(t *testing.T) (*Hub, *stopDevice, SendResult) {
	t.Helper()
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	inSettings(t, h, "bypass")
	return h, mac, chat(t, h, "发一版", nil)
}

func (d *stopDevice) opens(cmd protocol.DispatchCommandParams) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1", "checkpoint_ready": true, "unrestricted": true})
}

func (d *stopDevice) restarts(h *Hub) {
	d.t.Helper()
	d.drop()
	waitForCondition(d.t, 5*time.Second, func() bool { return !h.nodes.IsOnline(d.id) }, "the device to leave")
	d.connect()
}

func pushStep(d *stopDevice, cmd protocol.DispatchCommandParams, event, id, status string) {
	d.t.Helper()
	d.event(cmd.SessionID, event, map[string]any{"command_id": cmd.CommandID, "id": id, "kind": "command", "tool": "shell", "target": "git push origin main", "status": status})
}

// The executor is told which steps nobody has heard the end of, and asked to look first.
func TestGoingOnNamesTheStepsWithoutAnEnd(t *testing.T) {
	h, mac, res := goesOnDesk(t)
	cmd := mac.dispatched(1)
	mac.opens(cmd)
	pushStep(mac, cmd, protocol.EventToolStarted, "one", "running")
	mac.restarts(h)
	next := mac.dispatched(2)
	if next.PriorCommandID != cmd.CommandID || next.ResumeRef != "cli-1" || next.SessionID != cmd.SessionID || next.PermissionMode != domain.PermBypass || next.CWD != cmd.CWD {
		t.Fatalf("goes on as %+v", next)
	}
	has(t, next.UserPrompt, "程序重启过", "已经发生的操作不要重复", "git push origin main", "不要直接重跑", "发一版")
	mac.done(next)
	settled(t, h, res.ThreadID)
	mac.noMore(2)
}

// Something in the turn may be what takes the device down. It goes on as long as it gets
// anywhere, and otherwise three times.
func TestGoingOnEndsWhereItGetsNowhere(t *testing.T) {
	h, mac, res := goesOnDesk(t)
	cmd := mac.dispatched(1)
	mac.opens(cmd)
	for n := 2; n <= 3; n++ {
		mac.restarts(h)
		cmd = mac.dispatched(n)
		mac.opens(cmd)
	}
	pushStep(mac, cmd, protocol.EventToolStarted, "one", "running")
	pushStep(mac, cmd, protocol.EventToolCompleted, "one", "ok") // so it counts anew
	mac.restarts(h)
	mac.dispatched(4)
	for n := 5; n <= 6; n++ { // gone again before it has even begun
		mac.restarts(h)
		if next := mac.dispatched(n); next.PriorCommandID != cmd.CommandID {
			t.Fatalf("goes on from %s, and %s was the last that began", next.PriorCommandID, cmd.CommandID)
		}
	}
	mac.restarts(h)
	waitForCondition(t, 5*time.Second, func() bool {
		return strings.Contains(openThread(t, h, res.ThreadID).said(), "这一轮自动接着做了 3 次，每次都没有进展就又断了")
	}, "it to say why it stops")
	mac.noMore(6)
}

// What he says while the device is away decides, and what he said before that waits.
func TestNewWordsGoBeforeWhatWasCutOff(t *testing.T) {
	for _, away := range []bool{true, false} {
		h, mac, res := goesOnDesk(t)
		cmd := mac.dispatched(1)
		mac.opens(cmd)
		if !away {
			tell(t, h, res.ThreadID, "先别发，改成只看", map[string]any{"new_session": false})
		}
		mac.drop()
		waitForCondition(t, 5*time.Second, func() bool { return !h.nodes.IsOnline(mac.id) }, "the device to leave")
		if away {
			tell(t, h, res.ThreadID, "先别发，改成只看", nil)
		}
		mac.connect()
		next := mac.dispatched(2)
		if goesOn := next.PriorCommandID != ""; goesOn == away || away && !strings.HasPrefix(next.UserPrompt, "先别发，改成只看") {
			t.Errorf("said while it was away: %t, and the device gets %q", away, next.UserPrompt)
		}
	}
}

// A request for approval ends with the program that asked. The turn goes on and asks anew.
func TestWaitingForApprovalGoesOnAfterARestart(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	inSettings(t, h, "default")
	res := chat(t, h, "发一版", nil)
	cmd := mac.dispatched(1)
	mac.opens(cmd)
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"command_id": cmd.CommandID, "approval_id": "apr_1", "kind": domain.ApprovalToolPerm, "payload": `{"command":"git push"}`})
	waitForCondition(t, 5*time.Second, func() bool { return openThread(t, h, res.ThreadID).Session.Status == domain.SessionWaitingApproval }, "it to ask")
	mac.restarts(h)
	next := mac.dispatched(2)
	if list, err := h.store.SessionApprovals(t.Context(), cmd.SessionID); err != nil || len(list) != 1 || list[0].Status != domain.ApprovalExpired || next.PermissionMode != domain.PermDefault {
		t.Fatalf("goes on in %s, and it asks for %+v: %v", next.PermissionMode, list, err)
	}
	// The device has its turn a moment before the Hub has written that down.
	waitForCondition(t, 5*time.Second, func() bool { return openThread(t, h, res.ThreadID).Session.Status == domain.SessionRunning }, "it to run again")
	if v := openThread(t, h, res.ThreadID); v.Session.Status != domain.SessionRunning || h.slots.Status(mac.id).Active != 1 || h.slots.Status(mac.id).WaitingApproval != 0 {
		t.Errorf("it is %s on %+v", v.Session.Status, h.slots.Status(mac.id))
	}
	mac.done(next)
	settled(t, h, res.ThreadID)
}
