package hub

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func sendOnConversationPage(t *testing.T, h *Hub, tid domain.ThreadID, text string) SendResult {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": tid, "prompt": text, "harness": "cc", "from_chat_page": true}, viaDomain)
	var res SendResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		t.Fatal(w.Code, w.Body)
	}
	return res
}

func unreadReply(t *testing.T, h *Hub, tid domain.ThreadID) string {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(tid), nil, viaDomain)
	var page struct {
		UnreadReply string `json:"unread_reply"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatal(w.Code, w.Body)
	}
	return page.UnreadReply
}

func TestUnreadReplyIsScopedToTheAnswerSeen(t *testing.T) {
	h, mac := ownerDesk(t)
	id := sendOnConversationPage(t, h, "", "核对值班表").ThreadID
	if unreadReply(t, h, id) != "" {
		t.Fatal("还在运行就显示未读")
	}
	mac.answers(mac.dispatched(1), "还缺周六的安排")
	first := unreadReply(t, h, id)
	if first == "" {
		t.Fatal("普通答复未标未读")
	}
	if calls, err := h.store.AwaitedTurns(t.Context(), tellWhenDone); err != nil || len(calls) != 0 {
		t.Fatal("普通答复不应登记对外提醒", err)
	}
	if n, err := h.store.UnreadThreads(t.Context()); err != nil || n != 0 {
		t.Fatal("改变了提醒计数", n, err)
	}
	sendOnConversationPage(t, h, id, "再看一遍")
	mac.answers(mac.dispatched(2), "周六已补全")
	second := unreadReply(t, h, id)
	if second == "" || second == first {
		t.Fatal("新回答没有自己的阅读凭据")
	}
	seen := func(reply string, via func(*http.Request)) int {
		return webCall(t, h, "POST", "/api/v1/threads/"+string(id)+"/seen?reply="+reply, nil, via).Code
	}
	if seen(first, viaLocal) != 200 || seen(second, noOwner) < 400 || unreadReply(t, h, id) != second {
		t.Fatal("旧回执或外部来源清除了新的未读")
	}
	if _, err := h.store.SetUnread(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if seen(second, viaLocal) != 200 || unreadReply(t, h, id) != "" || !mustThread(t, h, id).Unread {
			t.Fatal("没有只清除普通未读")
		}
	}
}

func TestUnreadReplyOnlyForOrdinaryFinishedAnswers(t *testing.T) {
	for _, kind := range []string{"没答", "按停", "设备报告已停", "只在首页说", "明确提醒", "登记定时", "失败"} {
		t.Run(kind, func(t *testing.T) {
			h, mac := ownerDesk(t)
			var res SendResult
			if kind == "只在首页说" {
				res = atHome(t, h, "检查清单", withCC(nil))
			} else {
				res = sendOnConversationPage(t, h, "", "检查清单")
			}
			cmd := mac.dispatched(1)
			answer := func() {
				mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "检查了一部分"}))
			}
			switch kind {
			case "没答":
				mac.rest(1)
			case "按停":
				answer()
				mustStop(t, h, res.ThreadID, "")
				mac.killed(cmd)
			case "设备报告已停":
				answer()
				mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{"stopped": true}))
			case "失败":
				answer()
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "unavailable"}))
			case "明确提醒":
				asks(t, h, cmd, map[string]any{"action": "tell_when_done"})
				mac.answers(cmd, "检查完了")
			case "登记定时":
				asks(t, h, cmd, map[string]any{"action": "schedule", "what": "remind", "then": "检查清单", "seconds": 7200})
				mac.answers(cmd, "到时提醒")
			default:
				mac.answers(cmd, "检查完了")
			}
			if got := unreadReply(t, h, res.ThreadID); got != "" {
				t.Fatalf("不应该出现普通回复未读 %s", got)
			}
		})
	}
}

func TestUnreadReplyOnlyPinsTheOwnerList(t *testing.T) {
	h, mac := ownerDesk(t)
	id := sendOnConversationPage(t, h, "", "昨天的清单").ThreadID
	mac.answers(mac.dispatched(1), "已核对")
	later := chat(t, h, "另一件事", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(2), "另一个回答")
	for _, tc := range []struct {
		name  string
		via   func(*http.Request)
		owner bool
	}{{"本人", viaDomain, true}, {"其他来源", noOwner, false}} {
		w := webCall(t, h, "GET", "/api/v1/threads?limit=1", nil, tc.via)
		var v struct{ Threads []threadListItem }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Threads) == 0 || v.Threads[0].ID != later {
			t.Fatal(w.Code, w.Body)
		}
		if tc.owner {
			if len(v.Threads) != 2 || v.Threads[1].ID != id || !v.Threads[1].Unread {
				t.Fatal("早先的未读回答没有留在本人列表", v.Threads)
			}
		} else if len(v.Threads) != 1 {
			t.Fatal(tc.name, "不应看出本人哪条对话还没读", len(v.Threads))
		}
	}
}
