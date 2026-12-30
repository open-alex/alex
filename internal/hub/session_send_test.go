package hub

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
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
	mustSteer(t, h, tell(t, h, turns[1].ThreadID, "照它说的改", nil))
	waitForCondition(t, 5*time.Second, func() bool { return hops() == 0 }, "his own words to count from the start")
}

// A second hop has no proof of the owner's word. It cannot steer a running
// full-access turn, even when the device accepts full access for the owner.
func TestCarriedWordsWaitForAuto(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	letHimIn(t, h)
	desk := newStopDevice(t, h, "desk", runs(domain.HarnessCodex), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	desk.can(domain.HarnessCodex, "full_access", true)
	free := newStopDevice(t, h, "free")
	send := func(text, node, harness string) {
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "node": node, "harness": harness, "permission_mode": "bypass"}, viaDomain)
	}
	send("改页面", "desk", "codex")
	target := desk.dispatched(1)
	desk.begins(target)
	send("核对接口", "free", "fake")
	first := free.dispatched(1)
	free.done(first)
	send("查文档", "free", "fake")
	other := free.dispatched(2)
	free.begins(other)
	pass := func(from, to protocol.DispatchCommandParams, words string) (map[string]any, string) {
		return calls(t, h, from, "alex_session_send", map[string]any{"thread_id": to.ThreadID, "message": words})
	}
	if _, why := pass(other, first, "看看这两处"); why != "" {
		t.Fatal(why)
	}
	relay := free.dispatched(3)
	free.begins(relay)
	const words = "接口改名了"
	if out, why := pass(relay, target, words); why != "" || out["steered"] != false {
		t.Fatalf("sender got %v, %q", out, why)
	}
	desk.noMore(1)
	desk.answers(target, "好")
	got := desk.dispatched(2)
	if got.PermissionMode != domain.PermAuto || got.By != "" || got.UserPrompt != words || got.SkillDigest == "" {
		t.Fatalf("second hop ran as %q in %s: %q", got.By, got.PermissionMode, got.UserPrompt)
	}
	desk.done(got)
	settled(t, h, target.ThreadID)
	wantTier(t, h, target.ThreadID, "bypass")
	wantDirectoryNotice(t, h, target.ThreadID)
	if rows := waitingIn(t, h, target.ThreadID); len(rows) != 0 {
		t.Fatalf("left waiting: %+v", rows)
	}
}

// Old refusals still require one deliberate click per message.
func TestPreviouslyRefusedCarriedWordsStayUnsent(t *testing.T) {
	h := newTestHub(t)
	letHimIn(t, h)
	desk := newStopDevice(t, h, "desk", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	desk.can(domain.HarnessCC, "full_access", true)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "改页面", "node": "desk", "harness": "cc", "permission_mode": "bypass"}, viaDomain)
	target := desk.dispatched(1)
	const words = "接口改名了"
	for _, text := range []string{words, "还有一处"} {
		req := SendRequest{ThreadID: target.ThreadID, Channel: sessionSend, controlNotice: "别的对话带来的话", Prompt: text, modelPrompt: text,
			by: speaker{Name: "model", Hops: 2}, ownerBinding: webOwner, placed: true, PermissionMode: domain.PermBypass}
		f := store.Followup{ID: domain.NewID("flw"), ThreadID: target.ThreadID, Message: domain.MessageID(domain.NewID("msg")),
			Text: text, At: h.now(), Status: store.FollowupUnsent, Why: carriedRefusal, Request: pack(req)}
		if err := h.store.AddFollowup(t.Context(), f); err != nil {
			t.Fatal(err)
		}
	}
	desk.done(target)
	settled(t, h, target.ThreadID)
	rows := waitingIn(t, h, target.ThreadID)
	if len(rows) != 2 || rows[0].Status != "unsent" || !strings.Contains(rows[0].Note, "别的对话") {
		t.Fatalf("old refusals: %+v", rows)
	}
	if got := pageUnsent(t, h, target.ThreadID); len(got) != 2 || !got[0].Auto || got[0].ID != rows[0].ID || got[0].Note != rows[0].Note {
		t.Fatalf("wrong carried action: %+v", got)
	}
	path := "/api/v1/followups/" + rows[0].ID + "/resend"
	for _, suffix := range []string{"", "?mode=auto"} {
		if w := webCall(t, h, "POST", path+suffix, nil, notThePage); w.Code == 200 {
			t.Fatal("a program released the message")
		}
	}
	if w := webCall(t, h, "POST", path, nil, viaDomain); w.Code == 200 {
		t.Fatalf("ordinary resend was accepted, rows after retry: %+v", waitingIn(t, h, target.ThreadID))
	}
	desk.noMore(1)
	if w := webCall(t, h, "POST", path+"?mode=auto", nil, viaDomain); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	got := desk.dispatched(2)
	if got.PermissionMode != domain.PermAuto || got.By != "" || got.UserPrompt != words || got.ThreadID != target.ThreadID {
		t.Fatalf("wrong turn: %+v", got)
	}
	if w := webCall(t, h, "POST", path+"?mode=auto", nil, viaDomain); w.Code == 200 {
		t.Fatal("sent twice")
	}
	desk.done(got)
	settled(t, h, target.ThreadID)
	wantTier(t, h, target.ThreadID, "bypass")
	if page := openThread(t, h, target.ThreadID); !strings.Contains(page.said(), "这一轮按「自动」执行，这条对话仍是「完全放开」。") {
		t.Fatal(page.said())
	}
	if left := waitingIn(t, h, target.ThreadID); len(left) != 1 || left[0].Status != "unsent" || !strings.Contains(left[0].Text, "还有一处") {
		t.Fatalf("one click released the other message: %+v", left)
	}
	desk.noMore(2)
}

// The coordinator wakes when the other conversation finishes. Its access to
// the destination profile is not proof that the owner asked it to speak now.
func TestCarriedWordsFromAConditionWake(t *testing.T) {
	k := newTimer(t)
	desk := newStopDevice(t, k.h, "desk", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	desk.can(domain.HarnessCC, "full_access", true)
	speak(t, k.h, "/api/v1/chat/send", map[string]string{"prompt": "核对接口", "node": "desk", "harness": "cc", "permission_mode": "bypass"}, viaDomain)
	target := desk.dispatched(1)
	desk.begins(target)
	first := k.send("等核对接口做完再告诉它结果", map[string]any{"permission_mode": "bypass"}, viaDomain)
	k.does(first, "好", func() {
		asks(t, k.h, first, map[string]any{"action": "wait", "until": "conversation", "thread_id": target.ThreadID, "then": "告诉它结果"})
	})
	desk.answers(target, "核对好了")
	settled(t, k.h, target.ThreadID)
	wake := k.due()
	if wake.PermissionMode != domain.PermBypass {
		t.Fatalf("wake in %s", wake.PermissionMode)
	}
	k.does(wake, "已转告", func() {
		out, why := calls(t, k.h, wake, "alex_session_send", map[string]any{"session_id": target.SessionID, "message": "接口改名了"})
		if why != "" {
			t.Fatalf("condition wake got %v, %q", out, why)
		}
	})
	got := desk.dispatched(2)
	if got.PermissionMode != domain.PermAuto || got.By != "" || got.UserPrompt != "接口改名了" {
		t.Fatalf("condition wake ran as %q in %s: %q", got.By, got.PermissionMode, got.UserPrompt)
	}
	desk.done(got)
	settled(t, k.h, target.ThreadID)
	wantTier(t, k.h, target.ThreadID, "bypass")
	wantDirectoryNotice(t, k.h, target.ThreadID)
}
