package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Claude had answered before its account ran out. The page and Feishu keep the
// answer, whether or not somebody else takes over.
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
			waitForCondition(t, 10*time.Second, func() bool {
				got := mock.under("om_a")
				return strings.Contains(got, answer) && (!other || strings.Contains(got, "都做完了"))
			}, "Feishu shows all that was answered")
		})
	}
}

// Whatever becomes of whoever takes over, the message in Feishu keeps what the
// first one had answered, above what comes later and only once.
func TestFeishuKeepsTheAnswerFromBeforeATakeover(t *testing.T) {
	const first, second = "手册改好了：第一章重写，第二章补了表。", "测试也过了"
	for _, shows := range []bool{true, false} {
		for _, tc := range []struct {
			name, last, mark string
			restart          bool
			end              func(mac *stopDevice, cmd protocol.DispatchCommandParams)
		}{
			{"answers", second, "DONE", false, func(mac *stopDevice, cmd protocol.DispatchCommandParams) { mac.answers(cmd, second) }},
			{"answers after a restart of the Hub", second, "DONE", true, func(mac *stopDevice, cmd protocol.DispatchCommandParams) { mac.answers(cmd, second) }},
			{"fails", "没做完", "ERROR", false, func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
			}},
			{"breaks off in the middle", "先跑一遍", "ERROR", false, func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
				mac.event(cmd.SessionID, protocol.EventAssistantDelta, ending(cmd, map[string]any{"text": "先跑一遍"}))
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
			}},
		} {
			t.Run(tc.name+map[bool]string{true: ", process shown"}[shows], func(t *testing.T) {
				h, mac, mock := feishuDesk(t)
				showProcess(t, h, shows)
				if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				tellFeishu(t, h, "om_a", "整理值班手册")
				cmd := mac.dispatched(1)
				waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_a") == "OnIt" && (!shows || keepsCard(t, h, "om_a")) }, "the work to show")
				mac.event(cmd.SessionID, protocol.EventAssistantDelta, ending(cmd, map[string]any{"text": first}))
				mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": first}))
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
				next := mac.dispatched(2)
				if tc.restart {
					h = rebootHub(t, h, mac, next.SessionID)
					h.StartOutboxWorker(t.Context())
					t.Cleanup(h.StopOutboxWorker)
				}
				if shows {
					mac.event(next.SessionID, protocol.EventAssistantDelta, ending(next, map[string]any{"text": "我接着做，"}))
					waitForCondition(t, 5*time.Second, func() bool {
						got := mock.shows("card_ck_1")
						return strings.Contains(got, first) && strings.Contains(got, "我接着做") && !strings.Contains(got, first+"我接着做")
					}, "the card to show both while the second one is at work")
				}
				tc.end(mac, next)
				waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_a") == tc.mark }, "the end of the turn")
				got := mock.under("om_a")
				if a, b := strings.Index(got, first), strings.LastIndex(got, tc.last); a < 0 || b < a || strings.Count("\n"+got+"\n", "\n"+first+"\n") != 1 {
					t.Errorf("under the message: %s", got)
				}
			})
		}
	}
}
