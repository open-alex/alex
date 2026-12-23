package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
)

// The owner asks for it in Feishu, and that is where Claude's question turns up
// and is answered. Hub, device program and adapter are the real ones.
func TestClaudeAsksTheOwnerInFeishu(t *testing.T) {
	t.Parallel()
	for decision, want := range map[string]string{"approve": `{"behavior":"allow"`, "deny": `{"behavior":"deny","message":"本人没有同意`} {
		t.Run(decision, func(t *testing.T) {
			t.Parallel()
			s := newResumeSite(t, "飞书", domain.HarnessCC)
			s.mood("busy")
			work := s.say("", "跑一下测试")
			s.busyWith(1)
			told := make(chan string, 1)
			go func() {
				told <- string(s.claude.Ask(t.Context(), work.SessionID, "/work", json.RawMessage(`{"tool_name":"Bash","input":{"command":"go test ./...","description":"跑测试"}}`)))
			}()

			var card string
			waitForCondition(t, 10*time.Second, func() bool {
				for _, c := range s.mock.snapshotCalls() {
					if strings.Contains(c.Body, "approval_resolve") {
						card = c.Body
					}
				}
				return card != ""
			}, "the question to reach Feishu")
			for _, says := range []string{"go test ./...", "跑测试"} {
				if !strings.Contains(card, says) {
					t.Errorf("the card does not say %q:\n%s", says, card)
				}
			}
			h := s.hub.Load()
			s.ends(work.ThreadID, domain.SessionWaitingApproval)
			waiting, err := h.store.ListApprovals(t.Context(), string(domain.ApprovalPending))
			if err != nil || len(waiting) != 1 {
				t.Fatalf("%+v %v", waiting, err)
			}
			resp, err := h.handleFeishuCardAction(t.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
				Operator: &callback.Operator{OpenID: "ou_owner"},
				Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": string(waiting[0].ID), "decision": decision}},
			}})
			if err != nil || resp.Toast == nil || resp.Toast.Type != "success" {
				t.Fatalf("%+v %v", resp, err)
			}
			select {
			case got := <-told:
				if !strings.HasPrefix(got, want) {
					t.Fatalf("Claude was told %s", got)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the answer never reached Claude")
			}
			s.ends(work.ThreadID, domain.SessionRunning)
		})
	}
}
