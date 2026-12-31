package hub

import (
	"math/rand/v2"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// atALimit has a turn on one device, and another one that would take it over
// once it has looked into the directory.
func atALimit(t *testing.T) (h *Hub, mac, laptop *stopDevice, cmd protocol.DispatchCommandParams) {
	t.Helper()
	h = newTestHub(t)
	mac, laptop = newStopDevice(t, h, "mac"), newStopDevice(t, h, "laptop")
	laptop.drop()
	laptop.looksUp = make(chan struct{})
	laptop.connect()
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]any{
		{"harness": "fake", "allowed_node_ids": []string{"mac"}}, {"harness": "cc", "allowed_node_ids": []string{"laptop"}}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("set the tier: %d %s", w.Code, w.Body)
	}
	if _, err := h.store.SaveProject(t.Context(), store.Project{Name: "site", Folders: sameRepoAt("/work/site", mac.id, laptop.id)}); err != nil {
		t.Fatal(err)
	}
	mustSend(t, h, map[string]any{"prompt": "整理值班手册", "node": "mac", "tier": "workhorse", "cwd": "/work/site"})
	cmd = mac.dispatched(1)
	mac.works(cmd, "cli-mac")
	return h, mac, laptop, cmd
}

func hitsTheLimit(cmd protocol.DispatchCommandParams) map[string]any {
	return ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429 slow down"})
}

// A turn that hit its limit is over on the first device and not yet begun on the
// next. The owner still sees it running, and pressing stop has to end it.
func TestStopWhileAnotherExecutorTakesOver(t *testing.T) {
	h, mac, laptop, cmd := atALimit(t)
	mac.emit(cmd.SessionID, protocol.EventSessionError, hitsTheLimit(cmd))
	var asked protocol.WorkdirInfo
	laptop.wait(protocol.MethodNodeWorkdirInfo, 1, &asked)
	mustStop(t, h, cmd.ThreadID, "正在停止")
	close(laptop.looksUp)

	waitForCondition(t, 3*time.Second, func() bool { return openThread(t, h, cmd.ThreadID).Thread.Status == "interrupted" }, "the conversation to stop")
	v := openThread(t, h, cmd.ThreadID)
	if n := laptop.count(protocol.MethodDispatchCommand); n != 0 || v.Session.ID != cmd.SessionID || v.Session.Status != domain.SessionInterrupted || v.Stop != "" {
		t.Fatalf("%d turns reached the next device, session %s is %s, note %q", n, v.Session.ID, v.Session.Status, v.Stop)
	}
	if said := v.said(); !strings.HasSuffix(said, "已停止。") || strings.Count(said, "整理值班手册") != 1 || strings.Contains(said, "接着做") {
		t.Fatalf("the conversation says\n%s", said)
	}
	mustStop(t, h, cmd.ThreadID, "没有在跑")

	// The limit is still on, so the next sentence is for the other device.
	mustSend(t, h, map[string]any{"prompt": "接着整理", "thread_id": cmd.ThreadID, "tier": "workhorse", "node": "laptop"})
	if next := laptop.dispatched(1); next.UserPrompt != "接着整理" || !strings.Contains(next.LedgerBlock, "被用户停止") {
		t.Fatalf("went on with %q\n%s", next.UserPrompt, next.LedgerBlock)
	}
}

// The button looks for a turn that took over in the meantime. Here it has looked
// before that one was written down.
func TestStopJustBeforeTheNextTurnIsQueued(t *testing.T) {
	h, mac, laptop, cmd := atALimit(t)
	mac.emit(cmd.SessionID, protocol.EventSessionError, hitsTheLimit(cmd))
	var asked protocol.WorkdirInfo
	laptop.wait(protocol.MethodNodeWorkdirInfo, 1, &asked)
	h.mu.Lock() // the next turn picks its directory under it
	close(laptop.looksUp)
	waiting := regexp.MustCompile(`sync\.\(\*Mutex\)\.Lock\(.*\n.*\n.*\(\*Hub\)\.startTurn\(`)
	prepared := func() bool {
		stacks := make([]byte, 4<<20)
		return waiting.Match(stacks[:runtime.Stack(stacks, true)])
	}
	for end := time.Now().Add(3 * time.Second); !prepared() && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	ready := prepared()
	unsent, err := h.store.RequestStop(t.Context(), cmd.CommandID, time.Now())
	h.mu.Unlock()
	if err != nil || unsent || !ready {
		t.Fatalf("the stop did not land in between: %v %v", unsent, err)
	}
	waitForCondition(t, 3*time.Second, func() bool {
		v := openThread(t, h, cmd.ThreadID)
		return v.Thread.Status == "interrupted" && v.Session.Status == domain.SessionInterrupted && v.Stop == ""
	}, "the conversation to stop")
	if v := openThread(t, h, cmd.ThreadID); laptop.count(protocol.MethodDispatchCommand) != 0 || strings.Count(v.said(), "已停止") != 1 {
		t.Fatalf("%d turns reached the next device\n%s", laptop.count(protocol.MethodDispatchCommand), v.said())
	}
}

// Wherever between the two executors the stop lands, nothing is left working.
func TestStopRacingTheNextExecutor(t *testing.T) {
	for range 20 {
		h, mac, laptop, cmd := atALimit(t)
		close(laptop.looksUp)
		pause := time.Duration(rand.IntN(12)) * time.Millisecond
		mac.emit(cmd.SessionID, protocol.EventSessionError, hitsTheLimit(cmd))
		time.Sleep(pause)
		mustStop(t, h, cmd.ThreadID, "停止")
		ended := false
		waitForCondition(t, 3*time.Second, func() bool {
			if !ended && laptop.count(protocol.MethodDispatchCommand)*laptop.count(protocol.MethodInterruptTurn) > 0 {
				ended = true
				laptop.killed(laptop.dispatched(1))
			}
			v := openThread(t, h, cmd.ThreadID)
			return v.Thread.Status == "interrupted" && v.Session.Status == domain.SessionInterrupted && v.Stop == ""
		}, "stopped either way, "+pause.String()+" after the limit")
		v := openThread(t, h, cmd.ThreadID)
		if n := strings.Count(v.said(), "已停止"); n != 1 {
			t.Fatalf("told %d times\n%s", n, v.said())
		}
		if st := h.slots.Status(v.Session.NodeID); st.Active+st.Queued != 0 {
			t.Fatalf("slot leaked: %+v", st)
		}
	}
}

// A turn that a lost connection cut off goes on by itself once its device is
// back. Here the stop lands right after the device's report was looked through
// for stops.
func TestStopWhileACutTurnIsContinued(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "跑一个长任务", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1", "checkpoint_ready": true})
	h.rememberDisconnect(t.Context(), mac.id)
	if _, err := h.store.RequestStop(t.Context(), cmd.CommandID, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.reconcileDeliveries(t.Context(), mac.id, nil)
	time.Sleep(50 * time.Millisecond)
	v := openThread(t, h, res.ThreadID)
	if n := mac.count(protocol.MethodDispatchCommand); n != 1 || v.Thread.Status != "interrupted" || !strings.HasSuffix(v.said(), "已停止。") {
		t.Fatalf("%d turns sent, the conversation is %s\n%s", n, v.Thread.Status, v.said())
	}
}

func TestPictureGoesAlongAtALimit(t *testing.T) {
	h, mac := ownerDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "agy"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "这个报错是什么意思", "tier": "workhorse", "permission_mode": "plan", "asset_ids": []string{picture(t, h)}}, viaLocal); w.Code != 200 {
		t.Fatal(w.Body)
	}
	mac.event(mac.dispatched(1).SessionID, protocol.EventSessionError, hitsTheLimit(mac.dispatched(1)))
	// It is what the sentence is about, so the turn is not to begin without it.
	if next := mac.dispatched(2); next.Harness != domain.HarnessAgy || len(next.Attachments) != 1 || next.Attachments[0].Earlier {
		t.Fatalf("%s got %+v", next.Harness, next.Attachments)
	}
}

func picture(t *testing.T, h *Hub) string {
	t.Helper()
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
	asset, err := h.store.CreateAsset(t.Context(), domain.Asset{ID: "ast_1", Name: "报错.png", ContentType: "image/png", SizeBytes: 3, SHA256: "x", StoragePath: "x"})
	if err != nil {
		t.Fatal(err)
	}
	return asset.ID
}
