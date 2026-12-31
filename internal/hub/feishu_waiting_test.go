package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/protocol"
)

func TestFeishuWaitingButtons(t *testing.T) {
	for _, action := range []string{waitingNow, waitingApart, "recall", "next"} {
		t.Run(action, func(t *testing.T) {
			harness := "fake"
			if action == waitingApart {
				harness = "cc"
			}
			d := newRefusedDesk(t, false, false, harness).begins()
			first := d.mac.taken(1)
			d.mac.works(first, "cli-1")
			if action == "next" {
				d.says("om_a2", "先写第一章")
			}
			res := d.says("om_b", "把标题改短")
			row, err := d.h.store.OutboxByKey(t.Context(), "feishu-reply-om_b")
			var p OutboxPayload
			if err != nil || json.Unmarshal([]byte(row.PayloadJSON), &p) != nil || p.Card == "" || !res.Held {
				t.Fatalf("no waiting card: %+v %v", res, err)
			}
			button := func(key string) map[string]any {
				for _, b := range d.mock.buttons(key) {
					if b["followup"] == res.heldID {
						return b
					}
				}
				return nil
			}
			now, apart := button(waitingNow), button(waitingApart)
			if apart == nil || (now != nil) != (harness == "fake") {
				t.Fatalf("wrong buttons: %s", d.mock.under("om_b"))
			}
			check := func(b map[string]any, content string) {
				t.Helper()
				resp := tap(t, d.h, p.Card, b)
				if resp.Toast == nil || !strings.Contains(resp.Toast.Content, content) {
					t.Fatalf("want %q, got %+v", content, resp.Toast)
				}
			}
			switch action {
			case waitingNow:
				resp, err := d.h.handleFeishuCardAction(t.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
					Operator: &callback.Operator{OpenID: "ou_other"}, Action: &callback.CallBackAction{Value: now},
					Context: &callback.Context{OpenMessageID: p.Card, OpenChatID: "oc_dm"},
				}})
				if err != nil || resp.Toast == nil || !strings.Contains(resp.Toast.Content, "仅应用所有者") {
					t.Fatalf("wrong owner: %+v %v", resp, err)
				}
				check(now, "已插话")
				check(now, "已经送出")
				check(apart, "已经送出")
				var steer protocol.SteerTurnParams
				d.mac.wait(protocol.MethodSteerTurn, 1, &steer)
				if !strings.HasPrefix(steer.Prompt, "把标题改短") || d.mac.count(protocol.MethodSteerTurn) != 1 {
					t.Fatal(steer)
				}
				d.mac.answers(first, "标题已缩短")
			case waitingApart:
				check(apart, "已另开对话")
				check(apart, "已经另开")
				second := d.mac.taken(2)
				if second.ThreadID == d.thread || !strings.HasPrefix(second.UserPrompt, "把标题改短") {
					t.Fatal(second)
				}
				d.mac.answers(second, "标题已缩短")
				d.mac.answers(first, "手册分三章")
			case "recall":
				if _, err := d.h.HandleFeishuRecall(t.Context(), "om_b"); err != nil {
					t.Fatal(err)
				}
				check(now, "撤回")
				check(apart, "撤回")
				d.mac.answers(first, "手册分三章")
			case "next":
				d.mac.answers(first, "手册分三章")
				second := d.mac.taken(2)
				d.mac.works(second, "cli-1")
				check(now, "已结束")
				check(apart, "已结束")
				d.mac.answers(second, "第一章")
				third := d.mac.taken(3)
				check(now, "已经送出")
				d.mac.answers(third, "标题已缩短")
			}
			if d.mac.count(protocol.MethodInterruptTurn) != 0 {
				t.Fatal("interrupted the original turn")
			}
			waitForCondition(t, 4*time.Second, func() bool {
				var frames []json.RawMessage
				for _, c := range d.mock.snapshotCalls() {
					if !strings.HasSuffix(c.Path, "/om_b/reply") && !strings.HasSuffix(c.Path, "/messages/"+p.Card) {
						continue
					}
					var wire struct{ Content string }
					if json.Unmarshal([]byte(c.Body), &wire) == nil && json.Valid([]byte(wire.Content)) {
						frames = append(frames, json.RawMessage(wire.Content))
					}
				}
				if len(frames) < 2 {
					return false
				}
				if !strings.Contains(string(frames[0]), "另开对话") || strings.Contains(string(frames[0]), "现在就说") != (now != nil) || strings.Contains(string(frames[1]), "followup_") {
					t.Fatalf("wrong card transition: %s", frames)
				}
				data, _ := json.MarshalIndent(frames, "", "  ")
				motionEvidence(t, "waiting-"+action+".json", data)
				return true
			}, "waiting buttons to leave the card")
		})
	}
}
