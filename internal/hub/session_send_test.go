package hub

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// What another conversation passes on goes into the session that is there. It is
// not shown as something the owner typed, and nothing only he may ask for comes
// of it.
func TestWordsFromAnotherConversationKeepTheSession(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	desk := newStopDevice(t, h, "desk")
	send := func(tid domain.ThreadID, text string) {
		t.Helper()
		if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": tid, "prompt": text, "node": "desk", "harness": "fake"}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if w := webCall(t, h, "PUT", "/api/v1/settings", map[string]any{"revision": "new", "name": "小林", "web_enabled": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	send("", "盯着天气站的发布")
	first := desk.dispatched(1)
	desk.works(first, "native-first")
	desk.answers(first, "好")
	send("", "查一下接口")
	other := desk.dispatched(2)
	desk.works(other, "native-other")

	if _, refused := calls(t, h, other, "alex_session_send", map[string]any{"session_id": first.SessionID, "message": "接口已经查完，三处要改"}); refused != "" {
		t.Fatal(refused)
	}
	got := desk.dispatched(3)
	if got.ThreadID != first.ThreadID || got.SessionID != first.SessionID || got.ResumeRef != "native-first" {
		t.Fatalf("it went to another session: %+v", got)
	}
	if got.UserPrompt != "接口已经查完，三处要改" || !strings.Contains(got.LedgerBlock, "查一下接口") || !strings.Contains(got.LedgerBlock, "不是本人说的") {
		t.Fatalf("the model cannot tell whose words these are: %q, told %q", got.UserPrompt, got.LedgerBlock)
	}
	page := openThread(t, h, first.ThreadID)
	i := slices.IndexFunc(page.Messages, func(m domain.Message) bool { return strings.Contains(m.Content, "三处要改") })
	if i < 0 || page.Messages[i].SenderType != "system" || strings.Contains(page.said(), "新会话") {
		t.Fatalf("the page shows\n%s", page.said())
	}
	if _, refused := calls(t, h, got, "alex_owner_request", map[string]any{"action": "goal", "goal": "改完三处"}); refused == "" {
		t.Fatal("another model's words were taken for the owner's")
	}

	// While it is busy, the words wait or are added, and stay what they are.
	if _, refused := calls(t, h, other, "alex_session_send", map[string]any{"session_id": first.SessionID, "message": "还有一处"}); refused != "" {
		t.Fatal(refused)
	}
	desk.answers(got, "知道了")
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(openThread(t, h, first.ThreadID).said(), "还有一处") }, "the second message")
	for _, m := range openThread(t, h, first.ThreadID).Messages {
		if strings.Contains(m.Content, "还有一处") && m.SenderType != "system" {
			t.Fatalf("shown as %s", m.SenderType)
		}
	}
}
