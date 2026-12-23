package hub

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// mustSend is a sentence with whatever else the page sends along.
func mustSend(t *testing.T, h *Hub, body map[string]any) SendResult {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/chat/send", body, viaLocal)
	var res SendResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		t.Fatalf("%v: %d %s", body, w.Code, w.Body)
	}
	return res
}

func (d *stopDevice) works(cmd protocol.DispatchCommandParams, ref string) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": ref})
}

func (d *stopDevice) answers(cmd protocol.DispatchCommandParams, text string) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": text}))
	d.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
}

// Nobody knows when a device that dropped off comes back. Its turn must not
// hold the conversation until then: the owner picks another device, or starts
// over, and goes on there for good, whatever the first device reports later.
func TestGoingOnElsewhereWhileTheDeviceIsAway(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		for _, over := range []bool{false, true} {
			name := map[bool]string{true: "点过停止", false: "只是掉线"}[stopped] + "，" + map[bool]string{true: "强制开新会话", false: "换到另一台"}[over]
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				h := newTestHub(t)
				h.startedAt = time.Now().Add(-time.Minute)
				mac, laptop := newStopDevice(t, h, "mac"), newStopDevice(t, h, "laptop")
				first := mustSend(t, h, map[string]any{"prompt": "整理值班手册", "node": "mac", "harness": "cc"})
				lost := mac.dispatched(1)
				mac.works(lost, "cli-mac")
				mac.drop()
				if stopped {
					mustStop(t, h, first.ThreadID, "等设备回来再停")
				}
				here := map[string]any{"prompt": "继续", "thread_id": first.ThreadID}
				mustSend(t, h, here)
				wantWaiting(t, h, first.ThreadID, "held", "设备 mac 不在线，等它回来再发。急用的话，在网页上换一台在线的设备再发。", "继续")

				moved := mustSend(t, h, map[string]any{"prompt": "接着整理", "thread_id": first.ThreadID, "node": "laptop", "force_new_session": over})
				next := laptop.dispatched(1)
				if moved.ThreadID != first.ThreadID || next.SessionID == lost.SessionID {
					t.Fatalf("went to %+v", moved)
				}
				if told := strings.Contains(next.LedgerBlock, "整理值班手册"); told == over || strings.Contains(next.LedgerBlock, "不要重复做") {
					t.Fatalf("the other device was told %q", next.LedgerBlock)
				}
				if v := openThread(t, h, first.ThreadID); v.Stop != "" || v.Thread.Status != "running" || v.Session.ID != next.SessionID {
					t.Fatalf("while the other device works: %q %s %s", v.Stop, v.Thread.Status, v.Session.ID)
				}
				laptop.works(next, "cli-laptop")
				laptop.answers(next, "整理好了")

				// What waited for the lost device goes on where the conversation is now.
				if again := laptop.dispatched(2); again.SessionID != next.SessionID || again.ResumeRef != "cli-laptop" {
					t.Fatalf("the second sentence went to %s with %q", again.SessionID, again.ResumeRef)
				}
				mac.connect(lost.SessionID)
				if p := mac.stopped(1); p.SessionID != lost.SessionID {
					t.Fatalf("stopped %s", p.SessionID)
				}
				if v := openThread(t, h, first.ThreadID); v.Stop != "" {
					t.Fatalf("shows the stop of a turn it has left: %q", v.Stop)
				}
				mac.killed(lost)
				if v := openThread(t, h, first.ThreadID); v.Thread.Status != "running" || v.Session.ID != next.SessionID || !strings.Contains(v.said(), "之前在 mac 上的那一轮已停止。") {
					t.Fatalf("after the first device is back: %s %s\n%s", v.Thread.Status, v.Session.ID, v.said())
				}
				again := laptop.dispatched(2)
				laptop.answers(again, "继续做完了")
				if v := openThread(t, h, first.ThreadID); v.Thread.Status != "completed" {
					t.Fatalf("ended as %s", v.Thread.Status)
				}
				mustSend(t, h, here)
				if third := laptop.dispatched(3); third.SessionID != next.SessionID {
					t.Fatalf("moved back to %s", third.SessionID)
				}
			})
		}
	}
}

// A goal is a sentence too.
func TestAGoalGoesElsewhereWhileTheDeviceIsAway(t *testing.T) {
	h := newTestHub(t)
	h.startedAt = time.Now().Add(-time.Minute)
	mac, laptop := newStopDevice(t, h, "mac"), newStopDevice(t, h, "laptop")
	first := mustSend(t, h, map[string]any{"prompt": "整理值班手册", "node": "mac", "harness": "cc"})
	mac.dispatched(1)
	mac.drop()
	mustSend(t, h, map[string]any{"prompt": "帮我把值班手册整理好，负责到底", "thread_id": first.ThreadID, "node": "laptop", "harness": "cc"})
	if next := laptop.dispatched(1); next.ThreadID != first.ThreadID || !strings.Contains(next.UserPrompt, "负责到底") {
		t.Fatalf("%+v", next)
	}
}

// The device finished before it could say so. What it did still belongs to the
// conversation, but no longer decides where that goes on.
func TestLateAnswerDoesNotTakeTheConversationBack(t *testing.T) {
	h := newTestHub(t)
	mac, laptop := newStopDevice(t, h, "mac"), newStopDevice(t, h, "laptop")
	first := mustSend(t, h, map[string]any{"prompt": "整理值班手册", "node": "mac", "harness": "cc"})
	lost := mac.dispatched(1)
	mac.works(lost, "cli-mac")
	mac.drop()
	mustSend(t, h, map[string]any{"prompt": "接着整理", "thread_id": first.ThreadID, "node": "laptop"})
	next := laptop.dispatched(1)
	laptop.works(next, "cli-laptop")
	laptop.answers(next, "整理好了")
	mac.connect(lost.SessionID)
	mac.answers(lost, "原来那台也整理好了")
	v := openThread(t, h, first.ThreadID)
	if v.Thread.Status != "completed" || v.Session.ID != next.SessionID || !strings.Contains(v.said(), "assistant: 原来那台也整理好了") || !strings.Contains(v.said(), "上面这条回答来自之前在 mac 上的那一轮") {
		t.Fatalf("%s %s\n%s", v.Thread.Status, v.Session.ID, v.said())
	}
	mustSend(t, h, map[string]any{"prompt": "继续", "thread_id": first.ThreadID})
	if again := laptop.dispatched(2); again.SessionID != next.SessionID {
		t.Fatalf("moved back to %s", again.SessionID)
	}
}

// The stop button covers everything the conversation still has running, and
// says so for the turn the owner left behind as well.
func TestStopAfterMovingOn(t *testing.T) {
	h := newTestHub(t)
	mac, laptop := newStopDevice(t, h, "mac"), newStopDevice(t, h, "laptop")
	first := mustSend(t, h, map[string]any{"prompt": "整理值班手册", "node": "mac", "harness": "cc"})
	lost := mac.dispatched(1)
	mac.drop()
	mustSend(t, h, map[string]any{"prompt": "接着整理", "thread_id": first.ThreadID, "node": "laptop"})
	next := laptop.dispatched(1)
	mustStop(t, h, first.ThreadID, "正在停止。")
	laptop.stopped(1)
	laptop.killed(next)
	if v := openThread(t, h, first.ThreadID); v.Thread.Status != "interrupted" || v.Stop != "" {
		t.Fatalf("%s %q", v.Thread.Status, v.Stop)
	}
	mustStop(t, h, first.ThreadID, "等设备回来再停")
	mac.connect(lost.SessionID)
	mac.stopped(1)
	mac.killed(lost)
	mustStop(t, h, first.ThreadID, "没有在跑的任务")
	open, err := h.store.OpenDeliveries(t.Context())
	if err != nil || len(open) != 0 {
		t.Fatalf("still open: %+v %v", open, err)
	}
	if said := openThread(t, h, first.ThreadID).said(); slices.Contains(strings.Split(said, "\n"), "system: 已停止。") != strings.Contains(said, "之前在 mac 上的那一轮已停止。") {
		t.Fatalf("does not tell the two apart:\n%s", said)
	}
}

// The turn the owner left ends while the next one is being shown in Feishu.
// The card there belongs to the next one.
func TestTurnLeftBehindDoesNotEndTheCardOfTheNext(t *testing.T) {
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, false)
	t.Cleanup(func() { h.StopFeishu(context.Background()) })
	h.nodes.DisconnectNode("nod_test")
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac := newStopDevice(t, h, "mac")
	first := sayInFeishu(t, h, "", "新任务，整理值班手册")
	lost := mac.dispatched(1)
	laptop := newStopDevice(t, h, "laptop")
	mac.drop()
	mustSend(t, h, map[string]any{"prompt": "接着整理", "thread_id": first.ThreadID, "node": "laptop"})
	next := laptop.dispatched(1)
	laptop.works(next, "cli-laptop")
	laptop.answers(next, "整理好了")
	if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_next", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "继续",
		ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}); err != nil {
		t.Fatal(err)
	}
	again := laptop.dispatched(2)
	mac.connect(lost.SessionID)
	mac.stopped(1)
	mac.killed(lost)
	time.Sleep(100 * time.Millisecond)
	if cards, _ := mock.repliesTo("om_next"); len(cards) != 0 {
		t.Fatalf("answered by the turn that was left behind: %s", cards)
	}
	laptop.answers(again, "手册整理完了")
	waitForCondition(t, 3*time.Second, func() bool {
		cards, _ := mock.repliesTo("om_next")
		return len(cards) == 1 && strings.Contains(cards[0], "手册整理完了")
	}, "the answer in Feishu")
}

// Claude is at its limit and stays until its command in the background is done.
// Without a word about that the owner only sees a turn that does not move.
func TestWhyATurnIsStillRunning(t *testing.T) {
	const why = "额度用完了，在等后台命令结束。"
	h, mac, mock := feishuDesk(t)
	showProcess(t, h, true)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	res := tellFeishu(t, h, "om_work", "部署值班手册")
	first := mac.dispatched(1)
	mac.works(first, "cli-1")
	mac.event(first.SessionID, protocol.EventActivityNote, ending(first, map[string]any{"kind": "notice", "text": why}))
	if v := openThread(t, h, res.ThreadID); v.Thread.Status != "running" || strings.Count(v.said(), why) != 1 {
		t.Errorf("%s: %s", v.Thread.Status, v.said())
	}
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_1"), why) }, "the card to say why")
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	second := mac.dispatched(2)
	mac.answers(second, "部署好了")
	waitForCondition(t, 8*time.Second, func() bool { return mock.mark("om_work") == "DONE" }, "the end of the turn")
	if got := mock.shows("card_ck_1"); strings.Contains(got, why) || !strings.Contains(got, "部署好了") {
		t.Errorf("the card ends with %s", got)
	}
}
