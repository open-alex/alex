package hub

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

func (w *feishuWire) reaction(t *testing.T, card, event, app, kind, by, emoji string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"schema": "2.0", "header": map[string]string{"event_id": event, "app_id": app, "event_type": "im.message.reaction.created_v1"}, "event": map[string]any{
		"message_id": card, "operator_type": kind, "user_id": map[string]string{"open_id": by}, "reaction_type": map[string]string{"emoji_type": emoji}, "action_time": "1700000000000",
	}})
	if err := w.deliver(t, string(body)); err != nil {
		t.Fatal(err)
	}
}

func TestFeishuOKGoesToTheActualReplyOnce(t *testing.T) {
	for _, show := range []bool{false, true} {
		t.Run(map[bool]string{true: "card", false: "reply"}[show], func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			showProcess(t, h, show)
			first := tellFeishu(t, h, "om_first", "核对登录流程")
			cmd := mac.dispatched(1)
			if show {
				waitForCondition(t, 5*time.Second, func() bool { return keepsCard(t, h, "om_first") }, "the process card")
			}
			mac.answers(cmd, "整理了登录步骤")
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_first") == "DONE" && len(pendingRows(t, h)) == 0 }, "the final reply")
			// Another thread now has the most recent answer.
			chat(t, h, "无关的对话", map[string]string{"harness": "cc"})
			mac.answers(mac.dispatched(2), "另一份文档")
			h = rebootHub(t, h, mac)
			inSettings(t, h, string(domain.PermBypass))
			conn := connectFeishu(t, h)
			const card = "om_srv_1"
			conn.reaction(t, card, "evt-other", "cli_test", "user", "ou_else", "OK")
			conn.reaction(t, card, "evt-bot", "cli_test", "app", "ou_owner", "OK")
			conn.reaction(t, card, "evt-app", "other", "user", "ou_owner", "OK")
			conn.reaction(t, card, "evt-other-emoji", "cli_test", "user", "ou_owner", "SMILE")
			conn.reaction(t, "om_group", "evt-group", "cli_test", "user", "ou_owner", "OK")
			mac.noMore(2)
			conn.reaction(t, card, "evt-ok", "cli_test", "user", "ou_owner", "OK")
			ack := mac.dispatched(3)
			if ack.ThreadID != first.ThreadID || ack.PermissionMode != domain.PermPlan || !strings.Contains(ack.UserPrompt, "点了 OK") || !strings.Contains(ack.UserPrompt, "整理了登录步骤") {
				t.Fatalf("%+v", ack)
			}
			if _, why := calls(t, h, ack, ownerRequestTool, map[string]any{"action": "later", "goal": "审批不应通过"}); why == "" {
				t.Fatal("an emoji counted as an owner's instruction")
			}
			mac.answers(ack, "收到")
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under(card), "收到") }, "answer under the right card")
			h = rebootHub(t, h, mac)
			conn = connectFeishu(t, h)
			conn.reaction(t, card, "evt-ok", "cli_test", "user", "ou_owner", "OK")
			mac.noMore(3)
		})
	}
}

func TestFeishuOKCannotApprove(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	showProcess(t, h, false)
	tellFeishu(t, h, "om_first", "请检查构建命令")
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, ending(cmd, map[string]any{"approval_id": "apr_ok", "payload": `{"command":"go test ./..."}`}))
	waitForCondition(t, 5*time.Second, func() bool {
		row, err := h.store.OutboxByKey(t.Context(), noticePrefix+"apr_ok")
		return err == nil && row.Status == "sent" && strings.Contains(mock.under("om_first"), "go test")
	}, "the approval card")
	conn := connectFeishu(t, h)
	conn.reaction(t, "om_srv_1", "evt-ok", "cli_test", "user", "ou_owner", "OK")
	if !strings.Contains(mock.under("om_srv_1"), "批准") {
		t.Fatalf("approval advice missing: %q", mock.under("om_srv_1"))
	}
	list, err := h.store.ListApprovals(t.Context(), "pending")
	if err != nil || len(list) != 1 || list[0].ID != "apr_ok" || mac.count(protocol.MethodResolveApproval) != 0 {
		t.Fatalf("changed approval: %+v %v", list, err)
	}
	mac.noMore(1)
}

func TestFeishuOKSubscription(t *testing.T) {
	addons := feishu.DefaultALEXBotAddons()
	if !slices.Contains(addons.Scopes.Tenant, "im:message.reactions:read") || !slices.Contains(addons.Events.Items.Tenant, "im.message.reaction.created_v1") {
		t.Fatalf("cannot receive OK: %+v", addons)
	}
}
