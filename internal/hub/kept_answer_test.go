package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Claude had answered before its account ran out. The page keeps the answer,
// whether or not somebody else takes over. So does Feishu if nobody does: a card
// there has room for one answer, and whoever takes over gives his.
func TestAnswerStaysWhenTheAccountRunsOutAfterwards(t *testing.T) {
	const answer = "手册改好了：第一章重写，第二章补了表。"
	for _, other := range []bool{false, true} {
		t.Run(map[bool]string{false: "nobody else", true: "somebody else"}[other], func(t *testing.T) {
			h, mac, mock := feishuDesk(t)
			list := []map[string]string{{"harness": "cc"}}
			if other {
				list = append(list, map[string]string{"harness": "fake"})
			}
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": list, "is_default": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			res := tellFeishu(t, h, "om_a", "整理值班手册")
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventAssistantDelta, ending(cmd, map[string]any{"text": answer}))
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": answer}))
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			if other {
				next := mac.dispatched(2)
				if !strings.Contains(next.LedgerBlock, answer) {
					t.Errorf("whoever takes over is not told the answer:\n%s", next.LedgerBlock)
				}
				mac.event(next.SessionID, protocol.EventAssistantMessage, ending(next, map[string]any{"text": "都做完了"}))
				mac.event(next.SessionID, protocol.EventSessionCompleted, ending(next, map[string]any{}))
			}
			page := func() string { return openThread(t, h, res.ThreadID).said() }
			waitForCondition(t, 10*time.Second, func() bool {
				return strings.Count(page(), answer) == 1 && (!other || strings.Contains(page(), "都做完了"))
			}, "the page keeps the answer once")
			shown := answer
			if other {
				shown = "都做完了"
			}
			waitForCondition(t, 10*time.Second, func() bool { return strings.Contains(mock.under("om_a"), shown) }, "Feishu shows "+shown)
		})
	}
}
