package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const retryProcessing = "正在处理中，完成后将自动更新卡片…"

// Other info toasts mean the work was held, or someone had already tapped.
// Neither is evidence that this tap started a turn.
func retryAccepted(resp *callback.CardActionTriggerResponse) bool {
	if resp == nil || resp.Toast == nil {
		return false
	}
	toast := resp.Toast
	return toast.Type == "success" && toast.Content == "已重新派发任务" ||
		toast.Type == "info" && toast.Content == retryProcessing
}

// retried: is written before Send. Wait for the new turn to be associated
// with this particular card, then match it to the real device command.
func retryDispatch(t *testing.T, h *Hub, mac *stopDevice, number int, thread domain.ThreadID, key, card string) protocol.DispatchCommandParams {
	t.Helper()
	ctx := t.Context()
	var msg domain.Message
	waitForCondition(t, 5*time.Second, func() bool {
		ext, err := h.store.GetSystemState(ctx, "retried:"+key)
		if err != nil || ext == "" {
			return false
		}
		row, err := h.store.OutboxByKey(ctx, "feishu-reply-"+ext)
		if err != nil {
			return false
		}
		var p OutboxPayload
		if err := json.Unmarshal([]byte(row.PayloadJSON), &p); err != nil {
			t.Fatal(err)
		}
		if p.Shown.Turn == "" || !h.feishuLive.holds(row.ID) {
			return false
		}
		msg, err = h.store.GetMessageByExternalID(ctx, ext)
		if err != nil || msg.ThreadID != thread || p.Shown.Turn != msg.ID || p.ReplyTo != card {
			t.Fatalf("retry %s did not link its message to %s in %s: %v", ext, card, thread, err)
		}
		return true
	}, "retry to start under "+card)
	cmd := mac.dispatched(number)
	turn, _, err := h.store.TurnFor(ctx, msg.ID)
	if err != nil || turn.Item.ID != cmd.CommandID || turn.Item.SessionID != cmd.SessionID || cmd.ThreadID != thread {
		t.Fatalf("retry turn %s/%s did not dispatch %s/%s: %v", turn.Item.ID, turn.Item.SessionID, cmd.CommandID, cmd.SessionID, err)
	}
	session, err := h.store.GetSession(ctx, cmd.SessionID)
	if err != nil || session.PermissionMode != cmd.PermissionMode {
		t.Fatalf("retry stored %s, dispatched %s: %v", session.PermissionMode, cmd.PermissionMode, err)
	}
	return cmd
}

func TestFeishuRetryReceipt(t *testing.T) {
	for _, mode := range []string{"sync", "async"} {
		t.Run(mode, func(t *testing.T) {
			d := newRefusedDesk(t, true, false).begins()
			first := d.mac.taken(1)
			if first.PermissionMode != domain.PermBypass {
				t.Fatalf("expected an initially unrestricted turn, got %s", first.PermissionMode)
			}
			d.mac.fails(first, domain.ErrorClass("other"), "boom")
			d.reads("om_a", "ERROR", "重试")
			inSettings(t, d.h, string(domain.PermDefault))
			button := d.mock.buttons("retry")[0]
			var resp *callback.CardActionTriggerResponse
			if mode == "sync" {
				resp = tap(t, d.h, "om_card", button)
				if resp == nil || resp.Toast == nil || resp.Toast.Type != "success" || resp.Toast.Content != "已重新派发任务" {
					t.Fatalf("expected synchronous success, got %+v", resp)
				}
			} else {
				// Keep the original message locked while the short callback budget
				// expires. The handler must continue independently after replying.
				_, release := once(t.Context(), d.h, "retry:om_a")
				var err error
				resp, err = d.h.handleFeishuCardActionWithBudget(t.Context(), nil, &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
					Operator: &callback.Operator{OpenID: "ou_owner"},
					Context:  &callback.Context{OpenMessageID: "om_card", OpenChatID: "oc_dm"},
					Action:   &callback.CallBackAction{Value: button},
				}}, 20*time.Millisecond)
				seen := d.mac.count(protocol.MethodDispatchCommand)
				release()
				if err != nil || resp == nil || resp.Toast == nil || resp.Toast.Type != "info" || resp.Toast.Content != retryProcessing || seen != 1 {
					t.Fatalf("expected only a processing receipt, got %+v, turns %d: %v", resp, seen, err)
				}
			}
			if !retryAccepted(resp) {
				t.Fatalf("unexpected receipt: %+v", resp)
			}
			cmd := retryDispatch(t, d.h, d.mac, 2, d.thread, "om_a", "om_card")
			if cmd.PermissionMode != domain.PermDefault || cmd.CommandID == first.CommandID || !strings.HasPrefix(cmd.UserPrompt, "整理值班手册") {
				t.Fatalf("wrong retry: %s %s %q", cmd.CommandID, cmd.PermissionMode, cmd.UserPrompt)
			}
			d.mac.answers(cmd, "手册分三章")
			d.reads("om_card", "DONE", "手册分三章")
			d.closed()
			if n := d.mac.count(protocol.MethodDispatchCommand); n != 2 {
				t.Fatalf("%d turns", n)
			}
		})
	}
	for _, toast := range []*callback.Toast{
		nil,
		{Type: "info", Content: "已重新派发任务"},
		{Type: "info", Content: "已经在重做了。"},
		{Type: "info", Content: "等它做完就发"},
		{Type: "error", Content: retryProcessing},
	} {
		if retryAccepted(&callback.CardActionTriggerResponse{Toast: toast}) {
			t.Errorf("unexpected toast accepted: %+v", toast)
		}
	}
}
