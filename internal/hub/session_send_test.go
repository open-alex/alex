package hub

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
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
	if w := webCall(t, h, "PUT", "/api/v1/settings", map[string]any{"revision": "new", "name": "小林", "on": true}, nil); w.Code != 200 {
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

// What the owner says may be passed on twice. Two conversations that answer each other
// stop there, also when the words had to wait, until he speaks himself.
func TestWordsArePassedOnTwiceAtMost(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	desk := newStopDevice(t, h, "desk")
	send := func(tid domain.ThreadID, text string) {
		t.Helper()
		if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": tid, "prompt": text, "node": "desk", "harness": "fake"}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	pass := func(from, to protocol.DispatchCommandParams, text string) string {
		t.Helper()
		_, refused := calls(t, h, from, "alex_session_send", map[string]any{"thread_id": to.ThreadID, "message": text})
		return refused
	}
	send("", "查接口")
	one := desk.dispatched(1)
	desk.works(one, "native-one")
	desk.answers(one, "好")
	send("", "改页面")
	two := desk.dispatched(2)
	desk.works(two, "native-two")

	if why := pass(two, one, "接口要改三处"); why != "" {
		t.Fatal(why)
	}
	first := desk.dispatched(3)
	desk.works(first, "native-one")
	desk.answers(two, "等它")
	if why := pass(first, two, "改完了"); why != "" {
		t.Fatal(why)
	}
	second := desk.dispatched(4)
	desk.works(second, "native-two")
	if why := pass(second, one, "再看一遍"); !strings.Contains(why, "转了 2 次") {
		t.Fatalf("it goes round for ever: %q", why)
	}
	desk.answers(second, "停在这")
	desk.answers(first, "好")
	if n := len(desk.begun()); n != 4 {
		t.Fatalf("%d turns began", n)
	}

	// He takes it up himself, and it counts from there.
	send(two.ThreadID, "再让它看一遍")
	again := desk.dispatched(5)
	desk.works(again, "native-two")
	if why := pass(again, one, "再看一遍"); why != "" {
		t.Fatal(why)
	}
	third := desk.dispatched(6)
	desk.works(third, "native-one")
	if why := pass(third, two, "看完了"); why != "" { // it waits for his turn to end
		t.Fatal(why)
	}
	if why := pass(again, one, "还有一处"); why != "" {
		t.Fatalf("what waits there is no part of his turn: %q", why)
	}
	desk.answers(again, "好")
	fourth := desk.dispatched(7)
	if why := pass(fourth, one, "再来"); fourth.ThreadID != two.ThreadID || !strings.Contains(why, "转了 2 次") {
		t.Fatalf("words that waited count anew: %q", why)
	}
}

// Words that join a turn of the owner's count as well, or two such turns could keep each
// other going.
func TestWordsThatJoinHisTurnCount(t *testing.T) {
	h := newTestHub(t)
	desk := newStopDevice(t, h, "desk")
	var turns []protocol.DispatchCommandParams
	for i, text := range []string{"查接口", "改页面"} {
		chat(t, h, text, nil)
		turns = append(turns, desk.dispatched(i+1))
		desk.begins(turns[i])
	}
	out, refused := calls(t, h, turns[0], "alex_session_send", map[string]any{"thread_id": turns[1].ThreadID, "message": "接口要改三处"})
	if refused != "" || out["steered"] != true {
		t.Fatalf("%v %s", out, refused)
	}
	hops := func() int {
		t.Helper()
		n, err := h.store.TurnHops(t.Context(), turns[1].SessionID, theOwner)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := hops(); n != 1 {
		t.Fatalf("it is at %d", n)
	}
	tell(t, h, turns[1].ThreadID, "照它说的改", nil)
	waitForCondition(t, 5*time.Second, func() bool { return hops() == 0 }, "his own words to count from the start")
}
