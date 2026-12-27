package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestWaitOrigin(t *testing.T) {
	for _, recalled := range []bool{false, true} {
		t.Run(map[bool]string{false: "present", true: "recalled"}[recalled], func(t *testing.T) {
			h, cmds := ownerSite(t)
			ctx := t.Context()
			const said = "两分钟后只整理海棠发布记录，不要发出去。"
			const action = "整理发布记录并写到共享区"
			tellFeishu(t, h, "om_take_back", said)
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": action})
			th := mustThread(t, h, cmd.ThreadID)
			finishReply(t, h, cmd)
			c, err := h.store.Control(ctx, th.MissionID)
			if err != nil || c.WaitID == "" {
				t.Fatal(c, err)
			}
			id, _, _, err := h.store.WaitAsked(ctx, c.WaitID)
			if err != nil || id == "" {
				t.Fatal(id, err)
			}
			var receipt domain.MessageID
			for _, m := range messagesIn(t, h, th.ID) {
				if m.SenderID == receiptSender && strings.Contains(m.Content, action) {
					receipt = m.ID
				}
			}
			if receipt == "" {
				t.Fatal("missing action in the receipt")
			}
			if recalled {
				if _, err := h.HandleFeishuRecall(ctx, "om_take_back"); err != nil {
					t.Fatal(err)
				}
			}
			for name, via := range map[string]func(*http.Request){"owner": viaDomain, "other": noOwner} {
				page := webCall(t, h, "GET", "/api/v1/progress", nil, via)
				var p Progress
				if recalled && strings.Contains(page.Body.String(), said) {
					t.Error("recalled text still on the progress page")
				}
				if page.Code != 200 || json.Unmarshal(page.Body.Bytes(), &p) != nil {
					t.Fatalf("%s progress: %d %s", name, page.Code, page.Body)
				}
				found := false
				for _, w := range p.Conditions {
					if w.ID != c.WaitID {
						continue
					}
					found = true
					o := w.Origin
					if name == "other" {
						if o != nil {
							t.Error("observer got the original request")
						}
						continue
					}
					if w.Target != clock(h.now(), h.now().Add(2*time.Minute)) || o == nil || o.Message != id || o.Receipt != receipt || o.Action != action || o.Recalled != recalled || !recalled && o.Text != said || recalled && o.Text != "" {
						t.Errorf("missing actual wait and original: %q %+v", w.Target, o)
					}
				}
				if !found {
					t.Errorf("missing wait in %s progress", name)
				}
			}
			setTestNow(h, h.now().Add(3*time.Minute))
			h.tickControls(ctx)
			wake := nextDispatch(t, cmds)
			has(t, wake.UserPrompt, action)
			if recalled {
				has(t, wake.UserPrompt, "原话已撤回")
				if strings.Contains(wake.UserPrompt+wake.LedgerBlock, said) {
					t.Error("recalled words reached the device")
				}
			} else {
				has(t, wake.UserPrompt, "以本人原话为准")
				has(t, wake.LedgerBlock, said)
				if strings.Contains(wake.UserPrompt, said) {
					t.Error("the original words are context, not a new command")
				}
			}
			if wake.ThreadID != th.ID || wake.PermissionMode != domain.PermAuto {
				t.Fatal("wait changed destination or permission")
			}
		})
	}
}

func TestWaitOriginPageFormHasNoSentence(t *testing.T) {
	h, dep, goal, _ := controlPair(t)
	w := webCall(t, h, "POST", "/api/v1/missions/"+string(goal)+"/wait", map[string]any{"kind": "mission", "mission_id": dep, "instruction": "整理验收结果"}, nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var p Progress
	read := webCall(t, h, "GET", "/api/v1/progress", nil, nil)
	if read.Code != 200 || json.Unmarshal(read.Body.Bytes(), &p) != nil || len(p.Conditions) != 1 || p.Conditions[0].Origin != nil || p.Conditions[0].Action != "整理验收结果" {
		t.Fatalf("form didn't have an original sentence: %s", read.Body)
	}
}

func TestWaitOriginConversationWake(t *testing.T) {
	r := newAfterRig(t)
	first := r.begins("依赖升级")
	const said = "等依赖升级结束后只给我一份发布草案，不要发送。"
	const action = "撰写并发送发布说明"
	next := r.after(first.ThreadID, said, action)
	r.waits(next)
	r.finish(first)
	r.polls(time.Minute)
	wake := nextDispatch(t, r.to)
	if wake.ThreadID != next.ThreadID {
		t.Fatal("wrong thread")
	}
	has(t, wake.UserPrompt, action, "以本人原话为准")
	has(t, wake.LedgerBlock, said)
}

// The condition is already met, but the device is busy when the message
// is recalled. Nothing containing that sentence should reach the device.
func TestWaitOriginRecalledInQueue(t *testing.T) {
	k := newTimer(t)
	const words = "两分钟后把合并记录交给我，内部代号松石。"
	tellFeishu(t, k.h, "om_queue_wait", words)
	first := k.heard()
	k.does(first, "好", func() { k.later(first, map[string]any{"then": "整理合并记录"}) })
	k.h.slots.SetCaps(map[domain.NodeID]int{"nod_test": 1})
	k.tid = ""
	busy := k.send("另一件事", nil, nil)
	k.tid = first.ThreadID
	setTestNow(k.h, k.h.now().Add(3*time.Minute))
	k.h.tickControls(t.Context())
	k.quiet()
	if it := missionItem(t, k.h, mustThread(t, k.h, first.ThreadID).MissionID); it.Status != "in_flight" {
		t.Fatalf("not queued: %+v", it)
	}
	if _, err := k.h.HandleFeishuRecall(t.Context(), "om_queue_wait"); err != nil {
		t.Fatal(err)
	}
	k.does(busy, "好了", nil)
	wake := k.heard()
	has(t, wake.UserPrompt, "原话已撤回", "整理合并记录")
	if strings.Contains(wake.UserPrompt+wake.LedgerBlock, "松石") {
		t.Error("queued wake kept recalled words")
	}
}
