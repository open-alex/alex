package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// Work that takes a while says on the phone what it is at, also when the owner
// does not want to see the process. The same card then has the answer. After a
// long wait the answer is a message of its own, for a changed card makes no
// phone ring.
func TestFeishuSaysWhatSlowWorkIsAt(t *testing.T) {
	begin := func(t *testing.T, slow time.Duration) (*Hub, *stopDevice, *mockFeishuOpenAPI, protocol.DispatchCommandParams) {
		h, mac, mock, _ := ownerPhone(t)
		showProcess(t, h, false)
		h.feishuLive.slow = slow
		tellFeishu(t, h, "om_a", "查一下哪个包的测试最慢")
		return h, mac, mock, mac.dispatched(1)
	}
	// goesOn has it run a command while the small card is there.
	goesOn := func(t *testing.T, mac *stopDevice, mock *mockFeishuOpenAPI, cmd protocol.DispatchCommandParams) {
		t.Helper()
		mac.event(cmd.SessionID, protocol.EventToolStarted, map[string]any{"id": "toolu_1", "kind": "command", "tool": "Bash", "target": "go test ./internal/...", "status": "running"})
		mac.event(cmd.SessionID, protocol.EventActivityNote, map[string]any{"id": "toolu_1", "kind": "command", "text": "ok internal/store 71s"})
		waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_1"), "正在运行命令…（第 1 步）") }, "the step")
	}
	t.Run("做完原地换成回答", func(t *testing.T) {
		h, mac, mock, cmd := begin(t, 300*time.Millisecond)
		waitForCondition(t, 5*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the small card")
		goesOn(t, mac, mock, cmd)
		for _, c := range mock.snapshotCalls() {
			for _, word := range []string{"go test", "71s", "Claude", "task_source_badge"} {
				if strings.Contains(c.Body, word) {
					t.Errorf("shows the process: %s", c.Body)
				}
			}
		}
		mac.answers(cmd, "最慢的是 internal/hub。")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
		if now := mock.shows("card_ck_1"); cardsUnder(mock, "om_a") != 1 || !strings.Contains(now, "最慢的是 internal/hub。") || strings.Contains(now, "运行命令") {
			t.Fatalf("%d cards, says %s", cardsUnder(mock, "om_a"), now)
		}
		waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 }, "the message to be settled")
	})
	t.Run("等了很久，中间还重启过，回答另发一条", func(t *testing.T) {
		h, mac, mock, cmd := begin(t, 300*time.Millisecond)
		waitForCondition(t, 5*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the small card")
		h = rebootHub(t, h, mac, cmd.SessionID)
		h.StartOutboxWorker(t.Context())
		t.Cleanup(h.StopOutboxWorker)
		goesOn(t, mac, mock, cmd)
		h.SetClock(func() time.Time { return time.Now().Add(2 * time.Minute) })
		mac.answers(cmd, "最慢的是 internal/hub。")
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
		if now := mock.shows("card_ck_1"); !strings.Contains(now, "结果在下面一条。") || strings.Contains(now, "go test") || strings.Contains(now, "最慢") {
			t.Errorf("the small card says %s", now)
		}
		if n := timesTold(mock, "最慢的是 internal/hub。"); n != 1 {
			t.Errorf("answered %d times", n)
		}
	})
	t.Run("等批准时不另开一张", func(t *testing.T) {
		h, mac, mock, cmd := begin(t, 2*time.Second)
		mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "payload": `{"tool":"Bash","args":{"command":"make"}}`})
		waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "Alarm" }, "the request")
		time.Sleep(3 * time.Second)
		if keepsCard(t, h, "om_a") {
			t.Fatal("a second card next to the approval")
		}
		if _, err := h.resolveApprovalWithSource(t.Context(), "apr_1", true, "owner", "web", "", false); err != nil {
			t.Fatal(err)
		}
		waitForCondition(t, 5*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the small card")
	})
	t.Run("群里不说做到哪了", func(t *testing.T) {
		h, _, _, _ := begin(t, 300*time.Millisecond)
		for _, target := range []FeishuReplyTarget{{ChatType: "group"}, {ChatType: "p2p", Restricted: true}} {
			if h.feishuLive.whenSlow(&feishuLiveTurn{target: target, startedAt: time.Now()}) != nil {
				t.Errorf("%+v", target)
			}
		}
	})
}
