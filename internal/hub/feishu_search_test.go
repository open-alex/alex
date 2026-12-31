package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// oneChat is the connection of Alex's own, with what was said lately in a chat.
type oneChat struct{ *feishu.OpenLarkClient }

func (oneChat) ListRecentMessages(_ context.Context, chat string, _ int) ([]feishu.Message, string, error) {
	return []feishu.Message{{MessageID: "om_1", ChatID: chat, SenderID: "ou_1", Content: "下周二彩排"}}, "live", nil
}

func TestSearchAcrossChatsSaysThatItCannot(t *testing.T) {
	h := newTestHub(t)
	ag, per, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	th := ownerToolThread(t, h, ag, per)
	sess, err := h.store.CreateSession(t.Context(), domain.Session{ThreadID: th.ID, NodeID: "node", Harness: domain.HarnessFake})
	if err != nil {
		t.Fatal(err)
	}
	h.SetFeishuClient(oneChat{feishu.NewOpenLarkClientWithBaseURL("feishu", "cli_test", "sec_test", "http://127.0.0.1:1")})
	search := func(args string) string {
		t.Helper()
		got := h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{NodeID: sess.NodeID, SessionID: sess.ID, ToolName: "alex_im_search", Arguments: json.RawMessage(args)})
		if !got.Allowed { // the device would call that a missing permission
			t.Fatalf("%s: %s", args, got.Reason)
		}
		return string(got.Result)
	}
	for _, args := range []string{`{"query":"彩排"}`, `{"query":"彩排","chat_id":" "}`} {
		if said := search(args); !strings.Contains(said, `"searched":false`) || !strings.Contains(said, "没有跨会话搜索能力") || !strings.Contains(said, "chat_id") || strings.Contains(said, `"count"`) {
			t.Errorf("%s looks like nothing was found: %s", args, said)
		}
	}
	if said := search(`{"query":"彩排","chat_id":"oc_1"}`); !strings.Contains(said, "下周二彩排") || strings.Contains(said, "searched") {
		t.Errorf("in one chat: %s", said)
	}
}
