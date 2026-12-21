package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestOwnerWebHandoffIncludesOnlyLastVisibleAnswer(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		force, remote, recalled, want bool
	}{
		{name: "model switch", want: true}, {name: "start fresh", force: true}, {name: "not a local owner", remote: true}, {name: "withdrawn", recalled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			commands := make(chan protocol.DispatchCommandParams, 3)
			h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, commands)
			defer h.StopFeishu(context.Background())
			send := func(req SendRequest) protocol.DispatchCommandParams {
				req.Channel = "web"
				req.NodeName = "TestNode"
				req.Harness = domain.HarnessCodex
				if !tc.remote {
					req.ownerBinding = localWebBinding
				}
				if _, err := h.Send(ctx, req); err != nil {
					t.Fatal(err)
				}
				select {
				case cmd := <-commands:
					return cmd
				case <-time.After(2 * time.Second):
					t.Fatal("dispatch timeout")
				}
				return protocol.DispatchCommandParams{}
			}
			first := send(SendRequest{Prompt: "生成一个代号", Model: "model-one"})
			for _, m := range []domain.Message{
				{SenderType: "assistant", Content: "older response must not travel"},
				{SenderType: "assistant", Content: "72 星河52 sk-exampleexampleexample", Recalled: tc.recalled},
				{SenderType: "system", Content: "private system data"},
			} {
				m.ThreadID = first.ThreadID
				m.SessionID = first.SessionID
				m.Direction = "outbound"
				if _, err := h.store.AppendMessage(ctx, m); err != nil {
					t.Fatal(err)
				}
			}
			h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: first.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage("{}")})
			second := send(SendRequest{ThreadID: first.ThreadID, Prompt: "把上一条回答中的数字翻倍", Model: "model-two", ForceNewSession: tc.force})
			if strings.Contains(second.LedgerBlock, "72 星河52") != tc.want {
				t.Fatal("wrong previous answer at handoff")
			}
			for _, bad := range []string{"older response", "private system data", "sk-example"} {
				if strings.Contains(second.LedgerBlock, bad) {
					t.Fatalf("unexpected data %s", bad)
				}
			}
			session, err := h.store.GetSession(ctx, second.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal([]any{session.Ledger, second.PrefixBlock, second.UserPrompt})
			if strings.Contains(string(data), "星河52") {
				t.Fatal("previous reply leaked outside transient delta")
			}
		})
	}
}
