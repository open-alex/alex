package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestConversationIsNamedAfterItsFirstAnswer(t *testing.T) {
	h := newTestHub(t)
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: "nod_mac", Name: "mac", AuthTokenHash: store.HashToken("t"), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	defer srv.Close()
	d, err := node.NewDaemon(t.Context(), node.DaemonConfig{NodeID: "nod_mac", NodeName: "mac", NodeDir: t.TempDir(), BearerToken: "t",
		HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), Harnesses: []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}, {Harness: domain.HarnessCC, Status: "ready"}, {Harness: domain.HarnessCodex, Status: "ready"}, {Harness: domain.HarnessPi, Status: "ready"}},
		Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: adapter.NewFakeAdapter(""), domain.HarnessCC: adapter.NewFakeAdapter(""), domain.HarnessCodex: adapter.NewFakeAdapter(""), domain.HarnessPi: adapter.NewFakeAdapter("")}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.WithoutCancel(t.Context())) }()
	go func() { _ = d.Run(t.Context()) }()
	if err := d.WaitConnected(t.Context()); err != nil {
		t.Fatal(err)
	}

	const said = "这啥意思 [FAKE:TITLE:报税退回的原因]"
	named := func(th domain.Thread, words ...string) string {
		t.Helper()
		if th.Title == "" {
			th.Title = titleFrom(words[0])
		}
		th, err := h.store.CreateThread(t.Context(), th, store.ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		// In turns: his words, then the answer after which the title is looked for.
		// Without an answer, that turn failed or was still going on. Without words,
		// Alex went on by itself.
		for i, text := range words {
			if text == "" {
				continue
			}
			m := domain.Message{ThreadID: th.ID, SenderType: []string{"user", "assistant"}[i%2], Direction: "inbound", Content: text}
			if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
				t.Fatal(err)
			}
			if i%2 == 1 {
				nameThread(t.Context(), h, th.ID)
			}
		}
		if th, err = h.store.GetThread(t.Context(), th.ID); err != nil {
			t.Fatal(err)
		}
		return th.Title
	}

	asked := func() (n int) {
		t.Helper()
		if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT count(*) FROM usage_events WHERE session_id=? AND input_tokens>0`, titleKey).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	codex, fake := domain.ModelCandidate{Harness: domain.HarnessCodex}, domain.ModelCandidate{Harness: domain.HarnessFake}
	gone := fake
	gone.AllowedNodeIDs = []domain.NodeID{"nod_gone"}
	for _, c := range []struct {
		why   string
		fast  []domain.ModelCandidate // none: as it came
		named bool
	}{
		{"the tier has someone for it as it comes", nil, true},
		{"Codex costs too much for a title", []domain.ModelCandidate{codex}, false},
		{"it is passed over, not asked first", []domain.ModelCandidate{codex, fake}, true},
		{"nobody knows what Pi costs", []domain.ModelCandidate{{Harness: domain.HarnessPi}}, false},
		{"one without a device costs nothing", []domain.ModelCandidate{gone, fake}, true},
	} {
		if c.fast != nil {
			if _, err := h.UpdateModelTier(t.Context(), "fast", domain.ModelTier{Candidates: c.fast}); err != nil {
				t.Fatal(err)
			}
		}
		before := asked()
		if got := named(domain.Thread{}, said, "税号填错了。"); (got == "报税退回的原因") != c.named || !c.named && got != titleFrom(said) {
			t.Errorf("%s, yet it is called %q", c.why, got)
		}
		if n := asked() - before; (n == 1) != c.named || n > 1 {
			t.Errorf("%s, yet %d questions are on record", c.why, n)
		}
	}
	const fails = "[FAKE:503]" // not for want of an allowance, or nobody would be asked for a while
	for _, c := range []struct {
		why   string
		words []string
		want  string
		asked int
	}{
		{"it is about nothing until he comes to it", []string{"在吗", "在。", said, "税号填错了。"}, "报税退回的原因", 2},
		{"he went on before the first answer", []string{"在吗", "", said, "税号填错了。"}, "报税退回的原因", 1},
		{"it has its title", []string{said, "税号填错了。", "那怎么改", "重新填一次。"}, "报税退回的原因", 1},
		{"three questions are enough", []string{"在吗", "在。", "", "还在。", "", "一直在。", said, "税号填错了。"}, "在吗", 3},
		{"a question that failed is one of them", []string{fails, "在。", "", "还在。", "", "一直在。", said, "税号填错了。"}, fails, 3},
		{"the third thing he says may be what it is about", []string{"在吗", "", "忙吗", "", said, "税号填错了。"}, "报税退回的原因", 1},
		{"more of what he said is not sent anywhere for a title", []string{"在吗", "", "忙吗", "", "那好", "", said, "税号填错了。"}, "在吗", 0},
	} {
		before := asked()
		if got := named(domain.Thread{}, c.words...); got != c.want {
			t.Errorf("%s, yet it is called %q", c.why, got)
		}
		if n := asked() - before; n != c.asked {
			t.Errorf("%s, yet %d questions were asked", c.why, n)
		}
	}
	// The same turn may end twice, as after a restart.
	idle, err := h.store.CreateThread(t.Context(), domain.Thread{Title: "在吗"}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []domain.Message{{SenderType: "user", Content: "在吗"}, {SenderType: "assistant", Content: "在。"}} {
		m.ThreadID, m.Direction = idle.ID, "inbound"
		if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	before := asked()
	nameThread(t.Context(), h, idle.ID)
	nameThread(t.Context(), h, idle.ID)
	if n := asked() - before; n != 1 {
		t.Errorf("asked %d times about the same words", n)
	}
	// What he takes back is not to live on in a name made of it.
	const back = "这张不对 [FAKE:TITLE:发票抬头重开]"
	th, err := h.store.CreateThread(t.Context(), domain.Thread{Title: titleFrom(back)}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []domain.Message{{SenderType: "user", Direction: "inbound", Content: back, ExternalMsgID: "om_1"}, {SenderType: "assistant", Direction: "outbound", Content: "抬头少了两个字。"}} {
		m.ThreadID = th.ID
		if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	nameThread(t.Context(), h, th.ID)
	if th, _ = h.store.GetThread(t.Context(), th.ID); th.Title != "发票抬头重开" {
		t.Fatalf("called %q", th.Title)
	}
	if _, err := h.HandleFeishuRecall(t.Context(), "om_1"); err != nil {
		t.Fatal(err)
	}
	if th, _ = h.store.GetThread(t.Context(), th.ID); th.Title == "发票抬头重开" {
		t.Fatal("still called after words that were taken back")
	}
	// Nor in one made of the answer to them.
	if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: idle.ID, SenderType: "user", Direction: "inbound", Content: "税号是 110 [FAKE:TITLE:税号 110]", ExternalMsgID: "om_2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.HandleFeishuRecall(t.Context(), "om_2"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: idle.ID, SenderType: "assistant", Direction: "outbound", Content: "110 是对的。"}); err != nil {
		t.Fatal(err)
	}
	before = asked()
	if nameThread(t.Context(), h, idle.ID); asked() != before {
		t.Error("asked for a title after words that were taken back")
	}
	var kept int
	if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT count(*) FROM system_state WHERE value LIKE '%发票抬头重开%'`).Scan(&kept); err != nil || kept > 0 {
		t.Fatalf("kept %d times, %v", kept, err)
	}
	before = asked()
	for what, got := range map[string]string{
		"a title he gave":       named(domain.Thread{Title: "今年的税"}, said, "税号填错了。"),
		"a mission's":           named(domain.Thread{Title: said, MissionID: "mis_tax"}, said, "税号填错了。"),
		"one without an answer": named(domain.Thread{Title: said}, said),
	} {
		if want := map[string]string{"a title he gave": "今年的税"}[what]; got != want && (want != "" || got != said) {
			t.Errorf("%s became %q", what, got)
		}
	}
	if n := asked() - before; n != 0 {
		t.Errorf("%d questions for titles nobody wants", n)
	}
}

// What Alex opened for a change in a conversation goes by the first words there, and
// gets the name of the conversation with it. What comes later there is about something
// else, and goes by its commit. A goal that he set keeps its own.
func TestASmallThingGoesByTheNameOfItsConversation(t *testing.T) {
	const said, name = "新开一个对话：把登录按钮改大一点", "登录按钮加高"
	s := newSite(t)
	asked := make(chan string, 9)
	s.mu.Lock()
	s.small = func(prompt string) string {
		if strings.Contains(prompt, "git 提交说明") {
			return `{"title":"标题收成一行"}`
		}
		if !strings.Contains(prompt, "起个标题") {
			return ""
		}
		asked <- prompt
		return `{"title":"` + name + `"}`
	}
	s.mu.Unlock()
	called := func(tid domain.ThreadID) (string, string) {
		th, err := s.h.store.GetThread(t.Context(), tid)
		if err != nil {
			t.Fatal(err)
		}
		m, _, _ := s.h.store.GetMission(t.Context(), th.MissionID)
		return th.Title, m.Title
	}
	tid, _, his := s.goal(said, said)
	s.edit("title.go", "2")
	s.ends(his, "done")
	small := another(t, s.h, said, nil).ThreadID
	s.settle()
	turn := s.running()
	s.edit("login.go", "2")
	s.ends(turn, "done")
	comesToBe := func(id domain.ThreadID) {
		t.Helper()
		for range 100 {
			if a, b := called(id); a == name && b == name {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		a, b := called(id)
		t.Errorf("对话叫「%s」，事项叫「%s」", a, b)
	}
	comesToBe(small)
	s.checks("passed")
	s.settle()
	_, turn = s.says(small, "再把标题改短一点", nil)
	s.edit("title.go", "短")
	s.ends(turn, "done")
	s.settle()
	if a, b := called(small); a != name || b != "标题收成一行" {
		t.Errorf("接着改的：对话叫「%s」，事项叫「%s」", a, b)
	}
	if a, b := called(tid); a != said && a != name || b != said { // the conversation may have its name before he sets the goal
		t.Errorf("他定的目标：对话叫「%s」，事项叫「%s」", a, b)
	}
	if len(asked) > 2 {
		t.Errorf("问了 %d 次", len(asked))
	}
	// What is to begin once that is done has a goal, which is not what he said.
	next := another(t, s.h, "等标题那件做完，再把图标换掉", nil)
	s.settle()
	turn = s.running()
	s.says(small, "再加个阴影", nil)
	asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": small, "then": "换掉登录页的图标"})
	s.ends(turn, "done")
	comesToBe(next.ThreadID)
}

// What comes out of a look back goes by its own name and has its own goal, however many
// questions about the past came before it. The conversation is called after it too.
func TestWhatComesOutOfALookBackIsNotNamedAfterIt(t *testing.T) {
	const back, work, name = "今天做了什么", "那就把标题收成一行", "标题收成一行"
	for _, more := range [][]string{nil, {"昨天呢"}, {"昨天呢", "前天呢", "上周呢"}} {
		t.Run(fmt.Sprint(len(more)), func(t *testing.T) {
			s := newSite(t)
			asked := make(chan string, 9)
			s.mu.Lock()
			s.small = func(prompt string) string {
				if !strings.Contains(prompt, "起个标题") {
					return ""
				}
				asked <- prompt
				return `{"title":"` + name + `"}`
			}
			s.mu.Unlock()
			sorted(t, s.h).knows(map[string][2]string{back: {decide.Recap}})
			tid := atHome(t, s.h, back, nil).ThreadID
			s.settle()
			s.ends(s.running(), "done")
			for _, words := range more {
				_, turn := s.says(tid, words, nil)
				s.ends(turn, "done")
			}
			_, turn := s.says(tid, work, nil)
			s.edit("title.go", "短")
			s.ends(turn, "done")
			var goal string
			waitForCondition(t, 5*time.Second, func() bool {
				th := mustThread(t, s.h, tid)
				m, r, err := s.h.store.GetMission(t.Context(), th.MissionID)
				if len(r) == 1 {
					goal = r[0].Goal
				}
				return err == nil && th.Title == name && m.Title == name
			}, "both names")
			if goal != work {
				t.Errorf("what is to be done is %q", goal)
			}
			if prompt := <-asked; len(asked) > 0 || !strings.Contains(prompt, work) || strings.Contains(prompt, back) || strings.Contains(prompt, "昨天") {
				t.Errorf("asked %d times more, first with\n%s", len(asked), prompt)
			}
		})
	}
}

// He pastes a log and asks at the end of it. What is asked must reach whoever
// makes the title, whichever of his sentences it stands in. The name of a file
// must not, for it tells more than a title needs.
func TestTitleIsAskedForWithWhatHeAsks(t *testing.T) {
	log := strings.Repeat("2026-12-24 10:00:01 INFO worker 7 heartbeat ok, queue=0, lag=0ms\n", 60)
	const asks = "为什么发票导出总是超时"
	for name, said := range map[string][]string{
		"at the end of the only one": {log + asks},
		"at the start of it":         {asks + "\n" + log},
		"after two logs":             {log, log, asks},
		"between two logs":           {log, log + asks, log},
	} {
		t.Run(name, func(t *testing.T) {
			h, old := ownerDesk(t)
			old.drop()
			mac := newStopDevice(t, h, "study", func(d *stopDevice, _ *domain.Node) { d.repos = []protocol.RepositoryIdentity{} })
			th, err := h.store.CreateThread(t.Context(), domain.Thread{Title: titleFrom(said[0])}, store.ByOwner)
			if err != nil {
				t.Fatal(err)
			}
			for _, words := range said {
				m := domain.Message{ThreadID: th.ID, SenderType: "user", Direction: "inbound", Content: words, Attachments: []domain.MessageAttachment{{ID: "ast_1", Name: "张三 体检.pdf"}}}
				if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
					t.Fatal(err)
				}
				// Another executor went on with it.
				m.SenderID, m.Attachments = "handoff", nil
				if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: th.ID, SenderType: "assistant", Direction: "outbound", Content: "看过了。"}); err != nil {
				t.Fatal(err)
			}
			go nameThread(t.Context(), h, th.ID)
			var p protocol.AskOnceParams
			mac.wait(protocol.MethodAskOnce, 1, &p)
			if !strings.Contains(p.Prompt, asks) {
				t.Errorf("not told what he asks:\n%s", p.Prompt)
			}
			if n := len([]rune(p.Prompt)); n > 4000 {
				t.Errorf("%d characters", n)
			}
			if strings.Contains(p.Prompt, "体检") {
				t.Error("told the name of a file")
			}
		})
	}
}

// What he takes back is in no title any more, whether the conversation was still
// called by it or by a name made of it. Nobody finds it by those words, and no
// later turn is told them.
func TestNothingIsCalledByWhatHeTookBack(t *testing.T) {
	const (
		secret = "密码是 778899，存一下，回头换电脑的时候要用到它，家里那台和办公室那台都要改成一样的，改完告诉我一声"
		plain  = "周报也写一下"
		name   = "保存密码"
	)
	if titleFrom(secret) == secret {
		t.Fatal("a title is to be shorter than what he said")
	}
	for what, c := range map[string]struct {
		said []string
		of   int // sentences its name was made of
		back int
		want string // or the time it was taken back
	}{
		"called by it":                       {[]string{secret}, 0, 0, ""},
		"called by it, and he went on":       {[]string{secret, plain}, 0, 0, plain},
		"called by what he said before":      {[]string{plain, secret}, 0, 1, plain},
		"named after it":                     {[]string{secret}, 1, 0, ""},
		"named after it, and he went on":     {[]string{secret, plain}, 1, 0, plain},
		"named after it and the one before":  {[]string{plain, secret}, 2, 1, plain},
		"named after the one before it only": {[]string{plain, secret}, 1, 1, name},
	} {
		t.Run(what, func(t *testing.T) {
			h, mac := ownerDesk(t)
			var id domain.ThreadID
			var of []domain.MessageID
			for i, words := range c.said {
				id = chat(t, h, words, map[string]string{"thread_id": string(id), "external_msg_id": fmt.Sprintf("om_%d", i)}).ThreadID
				mac.answers(mac.dispatched(i+1), "好的")
				// Another executor went on with it and all before it.
				if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: id, SenderType: "user", SenderID: "handoff", Direction: "inbound", Content: strings.Join(c.said[:i+1], "\n\n")}); err != nil {
					t.Fatal(err)
				}
				m, err := h.store.GetMessageByExternalID(t.Context(), fmt.Sprintf("om_%d", i))
				if err != nil {
					t.Fatal(err)
				}
				of = append(of, m.ID)
			}
			if c.of > 0 {
				if ok, err := h.store.NameThread(t.Context(), id, of[:c.of], titleFrom(c.said[0]), name); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			if _, err := h.HandleFeishuRecall(t.Context(), fmt.Sprintf("om_%d", c.back)); err != nil {
				t.Fatal(err)
			}
			th, err := h.store.GetThread(t.Context(), id)
			if err != nil || th.Title != c.want && (c.want != "" || !strings.HasPrefix(th.Title, "已撤回 · ")) {
				t.Errorf("called %q, %v", th.Title, err)
			}
			for _, path := range []string{"/api/v1/threads", "/api/v1/threads?q=778899", "/api/v1/threads/" + string(id)} {
				if w := webCall(t, h, "GET", path, nil, nil); w.Code != 200 || strings.Contains(w.Body.String(), "密码是") || strings.Contains(path, "q=") && strings.Contains(w.Body.String(), string(id)) {
					t.Errorf("%s: %d %s", path, w.Code, w.Body)
				}
			}
			chat(t, h, "接着说", map[string]string{"thread_id": string(id)})
			next := mac.dispatched(len(c.said) + 1)
			if told := next.UserPrompt + next.LedgerBlock; strings.Contains(told, "密码是") {
				t.Errorf("the next turn is told %s", told)
			}
			var kept int
			if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM sessions WHERE ledger_json LIKE '%778899%')+(SELECT count(*) FROM system_state WHERE key LIKE 'named-after:%')`).Scan(&kept); err != nil {
				t.Fatal(err)
			}
			if named := c.want == name; kept != map[bool]int{true: 1}[named] {
				t.Errorf("kept in %d places", kept)
			}
		})
	}
}

// What was said in a group is not sent anywhere for the sake of a title, either.
func TestOnlyTheOwnersOwnConversationsAskForATitle(t *testing.T) {
	h, old := ownerDesk(t)
	old.drop()
	mac := newStopDevice(t, h, "study", func(d *stopDevice, _ *domain.Node) { d.repos = []protocol.RepositoryIdentity{} })
	mac.answersOthers(repeats)
	n, titles := 0, 0
	asked := func(where string) {
		t.Helper()
		titles++
		waitForCondition(t, 3*time.Second, func() bool { return mac.count(protocol.MethodAskOnce) == titles }, "a title for what he said "+where)
	}
	asks := func(where string, res SendResult) {
		t.Helper()
		asked(where) // at once, and this device does not come up with one
		if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: res.ThreadID, SenderType: "assistant", Direction: "outbound", Content: "看过了。"}); err != nil {
			t.Fatal(err)
		}
		n++
		if cmd := mac.rest(n); cmd.ThreadID != res.ThreadID {
			t.Fatalf("%s: %+v", where, res)
		}
		asked(where + ", and once it is answered")
	}
	asks("on the page", chat(t, h, "税单怎么退回来了", nil))
	asks("in Feishu", tellFeishu(t, h, "om_dm", "/new 税单怎么退回来了"))
	if group, _ := inGroup(t, h, "ou_owner", "群里问的报销单"); group.State != domain.AskAnswered {
		t.Fatalf("%+v", group)
	}
	time.Sleep(100 * time.Millisecond)
	if got := mac.count(protocol.MethodAskOnce); got != titles {
		t.Errorf("asked in a group, %d times in all", got)
	}
	for i := range titles {
		var p protocol.AskOnceParams
		if mac.wait(protocol.MethodAskOnce, i+1, &p); strings.Contains(p.Prompt, "报销单") {
			t.Errorf("told what was said in a group:\n%s", p.Prompt)
		}
	}
}

// A short turn may be over before its title has come. The answer to that question is
// waited for, since a second one would cost as much and name nothing.
func TestAShortTurnAsksForItsTitleOnce(t *testing.T) {
	h, old := ownerDesk(t)
	old.drop()
	asked := make(chan string, 9)
	mac := newStopDevice(t, h, "study", func(d *stopDevice, _ *domain.Node) {
		d.repos = []protocol.RepositoryIdentity{}
		d.answer = func(msg protocol.WireMessage) any {
			if msg.Method != protocol.MethodAskOnce {
				return nil
			}
			asked <- msg.ID
			return laterOn{}
		}
	})
	res := chat(t, h, "税单怎么退回来了", nil)
	first := <-asked
	mac.ran(mac.dispatched(1), "税号填错了。")
	rests(t, h, res.ThreadID)
	select {
	case <-asked:
		t.Fatal("asked again before the first answer")
	case <-time.After(200 * time.Millisecond):
	}
	raw, _ := json.Marshal(protocol.AskOnceResult{Text: `{"title":"报税退回的原因"}`, Input: 20, Output: 5})
	mac.send(protocol.WireMessage{ID: first, Result: raw}, nil)
	waitForCondition(t, 3*time.Second, func() bool { return mustThread(t, h, res.ThreadID).Title == "报税退回的原因" }, "the title")
	select {
	case <-asked:
		t.Fatal("asked again although it has its title")
	case <-time.After(200 * time.Millisecond):
	}
}

// An executor that thinks past its time has spent as much as one that answers.
func TestQuestionWithoutAReplyIsOnRecord(t *testing.T) {
	h, old := ownerDesk(t)
	old.drop()
	newStopDevice(t, h, "study", func(d *stopDevice, _ *domain.Node) { d.repos, d.silent = []protocol.RepositoryIdentity{}, true })
	c := ClassifierCandidate{ModelCandidate: domain.ModelCandidate{Harness: domain.HarnessCC, Model: "small"}}
	for node, want := range map[domain.NodeID]int64{"nod_study": 1500, "nod_mac": 0} {
		purpose := domain.SessionID("for-" + node)
		if _, err := askExecutor(t.Context(), h, node, c, purpose, "税单怎么退回来了", 50*time.Millisecond); err == nil {
			t.Fatal("no answer, no error")
		}
		var spent int64
		if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT COALESCE(sum(input_tokens),0) FROM usage_events WHERE session_id=? AND model='small'`, string(purpose)).Scan(&spent); err != nil || spent < want || want == 0 && spent != 0 {
			t.Errorf("%s: %d on record, %v", node, spent, err)
		}
	}
}

// Each question is a program of its own, so none is a running total of the one before,
// whatever it was for. What it read from a cache is on record as well.
func TestEveryQuestionCostsWhatItSaid(t *testing.T) {
	h, old := ownerDesk(t)
	old.drop()
	cost := 0.02
	newStopDevice(t, h, "study", func(d *stopDevice, _ *domain.Node) {
		d.repos = []protocol.RepositoryIdentity{}
		d.answer = func(msg protocol.WireMessage) any {
			if msg.Method != protocol.MethodAskOnce {
				return nil
			}
			return protocol.AskOnceResult{Text: "好", Input: 20, Cached: 80, Output: 5, CostUSD: &cost}
		}
	})
	c := ClassifierCandidate{ModelCandidate: domain.ModelCandidate{Harness: domain.HarnessCC, Model: "small"}}
	for i, purpose := range []domain.SessionID{classifierKey, titleKey, "feishu-archive"} {
		for range 2 {
			if _, err := askExecutor(t.Context(), h, "nod_study", c, purpose, "税单怎么退回来了", 3*time.Second); err != nil {
				t.Fatal(err)
			}
		}
		n := int64(i+1) * 2
		sum, err := h.store.GetTelemetrySummary(t.Context())
		if err != nil || sum.EventCount != n || math.Abs(sum.TotalCostUSD-float64(n)*cost) > 1e-9 || sum.PrefixReuseRate != 1 {
			t.Errorf("%s: %+v, %v", purpose, sum, err)
		}
	}
	rep, err := h.store.GetTelemetryUsage(t.Context(), "7d", h.now())
	if err != nil || rep.Totals.Runs != 6 || rep.Totals.First.Records+rep.Totals.Subsequent.Records != 0 {
		t.Errorf("none of them is a turn of a conversation: %+v, %v", rep.Totals, err)
	}
}

func TestReadTitle(t *testing.T) {
	for reply, want := range map[string]string{
		`{"title":"报税退回的原因"}`:                            "报税退回的原因",
		"好的\n```json\n{\"title\": \" 周报 [初稿]\\n\"}\n```": "周报 ［初稿］",
		"报税退回的原因":                                        "",
		`{"title":""}`:                                   "",
		`{"title":`:                                      "",
		`} {`:                                            "",
		`{"title":"` + strings.Repeat("长", 49) + `"}`: "",
	} {
		if got := readTitle(reply); got != want {
			t.Errorf("%q: %q", reply, got)
		}
	}
}

// A long task is not called by his whole sentence until it is done, and what does not
// fit in the list is asked for once more.
func TestConversationIsNamedWhileTheWorkGoesOn(t *testing.T) {
	const said = "这个地方的标签期望做得像浏览器的标签一样，能拖能关"
	s := newSite(t)
	var mu sync.Mutex
	var asked []string
	s.mu.Lock()
	s.small = func(prompt string) string {
		if !strings.Contains(prompt, "起个标题") {
			return ""
		}
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, prompt)
		if strings.Contains(prompt, "太长") {
			return `{"title":"标签可拖动"}`
		}
		return `{"title":"会话标签做成浏览器标签那样可以拖动"}`
	}
	s.mu.Unlock()
	tid := another(t, s.h, said, nil).ThreadID
	title := func() string {
		th, err := s.h.store.GetThread(t.Context(), tid)
		if err != nil {
			t.Fatal(err)
		}
		return th.Title
	}
	for range 300 {
		if title() == "标签可拖动" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := title(); got != "标签可拖动" || len(asked) != 2 {
		t.Fatalf("still at work it is called %q after %d questions", got, len(asked))
	}
}

func TestShortTitleWithoutAnExecutor(t *testing.T) {
	h := newTestHub(t)
	for _, tt := range []struct{ first, next, want string }{
		{"~/src/shop/main.go 帮我排查退款超时。再看看其他订单。", "", "帮我排查退款超时"},
		{"核对七月账单，然后逐项检查退款记录和手续费，最后给出表格。", "", "核对七月账单"},
		{"hi", "", "新对话"},
		{"hi", "查一下上月库存", "查一下上月库存"},
		{"等依赖升级做完再核对文档 [日志数据和其他上下文]", "", "等依赖升级做完再核对文档"},
		{"设置页改版，上次失败了 [附加数据]", "", "设置页改版，上次失败了"},
	} {
		th, err := h.store.CreateThread(t.Context(), domain.Thread{Title: titleFrom(tt.first)}, store.ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{tt.first, tt.next} {
			if text == "" {
				continue
			}
			for _, m := range []domain.Message{{SenderType: "user", Content: text}, {SenderType: "assistant", Content: "收到"}} {
				m.ThreadID, m.Direction = th.ID, "inbound"
				if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
					t.Fatal(err)
				}
			}
			nameThread(t.Context(), h, th.ID)
		}
		if got := mustThread(t, h, th.ID).Title; got != tt.want {
			t.Errorf("%q -> %q, want %q", tt.first, got, tt.want)
		}
	}
}

// A slow catalog is no reason to replace the owner's first naming model
// with another candidate. The restrictions of both references still apply.
func TestTitleCandidateOrderAndLimits(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	a := newStopDevice(t, h, "one", runs(domain.HarnessCC, domain.HarnessFake))
	b := newStopDevice(t, h, "two", runs(domain.HarnessCC, domain.HarnessFake))
	a.unlists(domain.HarnessCC)
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc", Model: "first", AllowedNodeIDs: []domain.NodeID{a.id}})
	first := domain.ModelCandidate{Harness: "cc", Follow: "default", AllowedNodeIDs: []domain.NodeID{"one", "two"}}
	second := domain.ModelCandidate{Harness: "fake", Model: "second", AllowedNodeIDs: []domain.NodeID{b.id}}
	tierHas(t, h, "fast", first, second)
	check := func(id domain.NodeID, model string) {
		t.Helper()
		c, n, ok := titleCandidate(ctx, h)
		if ok != (id != "") || n != id || c.Model != model {
			t.Fatalf("got %v %s %s, want %s %s", ok, n, c.Model, id, model)
		}
	}
	check(a.id, "first")
	first.AllowedNodeIDs = []domain.NodeID{b.id}
	tierHas(t, h, "fast", first, second)
	check(b.id, "second")
	first.AllowedNodeIDs = nil
	tierHas(t, h, "fast", first, second)
	h.circuit.RecordFailure(a.id, domain.HarnessCC, domain.ErrRateLimit, "429")
	check(b.id, "second")
	h.circuit.RecordFailure(b.id, domain.HarnessFake, domain.ErrRateLimit, "429")
	check("", "")
	h.circuit.RecordSuccess(a.id, domain.HarnessCC)
	noteModel(ctx, h, domain.Session{NodeID: a.id, Harness: "cc", Model: "first"}, true)
	check("", "")
}
