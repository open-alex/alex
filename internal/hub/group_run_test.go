package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// groupTown is a group with the bot of a profile in it, a classifier on this
// machine and a device that answers for others.
type groupTown struct {
	*profilePage
	id, app string
	watch   *watcher
	mac     *stopDevice
	n       int
}

// saying is what somebody says in a group. What it leaves out is a plain question
// that mentions the bot.
type saying struct {
	id, chat, kind, who, text  string
	root, topic, quotes, type_ string
	silent                     bool // mentions nobody
	sent                       time.Time
}

func newGroupTown(t *testing.T, answer func(protocol.OutsiderParams) protocol.OutsiderResult) *groupTown {
	t.Helper()
	p := newProfilePage(t, nil)
	g := &groupTown{profilePage: p, watch: &watcher{private: []string{"住院"}}}
	judges(t, p.h, g.watch)
	p.h.nodes.DisconnectNode("nod_test")
	g.mac = newStopDevice(t, p.h, "mac", func(d *stopDevice, _ *domain.Node) {
		d.runs, d.rooms, d.version = []domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex}, answer, "test"
	})
	g.id = p.create("发布答疑")
	g.app = p.scan(g.id)
	p.waits("发布答疑", feishu.BotConnected)
	waitForCondition(t, 10*time.Second, func() bool { return p.town.connected(g.app) }, "the bot to be connected")
	return g
}

// repeats is an executor that answers with the question.
func repeats(q protocol.OutsiderParams) protocol.OutsiderResult {
	return protocol.OutsiderResult{Text: "答：" + wordsOf(q), Ref: "ref_" + string(q.Turn.SessionID), Input: 10, Output: 5}
}

var askedInside = regexp.MustCompile(`(?s)<external_data[^>]*>\n?(.*?)\n?</external_data`)

func wordsOf(q protocol.OutsiderParams) string {
	if m := askedInside.FindStringSubmatch(q.Turn.UserPrompt); m != nil {
		return strings.TrimSpace(m[1])
	}
	return q.Turn.UserPrompt
}

func (g *groupTown) ask(a saying) string {
	g.t.Helper()
	g.n++
	a.id, a.who, a.kind = cmp.Or(a.id, fmt.Sprint("om_q", g.n)), cmp.Or(a.who, "ou_colleague"), cmp.Or(a.kind, "group")
	content, _ := json.Marshal(map[string]string{"text": "@_user_1 " + a.text})
	said := map[string]any{"message_id": a.id, "chat_id": cmp.Or(a.chat, "oc_release"), "chat_type": a.kind, "message_type": cmp.Or(a.type_, "text"), "content": string(content),
		"root_id": a.root, "parent_id": cmp.Or(a.quotes, a.root), "thread_id": a.topic, "create_time": fmt.Sprint(cmp.Or(a.sent, time.Now()).UnixMilli())}
	if !a.silent {
		said["mentions"] = []any{map[string]any{"key": "@_user_1", "name": "bot", "id": map[string]any{"open_id": "ou_bot_1"}}}
	}
	g.town.happens(g.t, g.app, a.id, "im.message.receive_v1", map[string]any{"sender": map[string]any{"sender_type": "user", "sender_id": map[string]any{"open_id": a.who}}, "message": said})
	return a.id
}

// posted is a message that went to Feishu.
type posted struct{ app, under, to, text, body string }

func (m *mockFeishuOpenAPI) posted() (list []posted) {
	for _, c := range m.snapshotCalls() {
		p := posted{app: c.App, body: c.Body}
		switch at := strings.TrimPrefix(c.Path, "/open-apis/im/v1/messages"); {
		case c.Method != http.MethodPost || at == c.Path || c.Known:
			continue
		case strings.HasSuffix(at, "/reply"):
			p.under = path.Base(path.Dir(at))
		case at == "":
			var to struct {
				Receive string `json:"receive_id"`
			}
			_ = json.Unmarshal([]byte(c.Body), &to)
			p.to = to.Receive
		default:
			continue
		}
		var body struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal([]byte(c.Body), &body)
		var v any
		_ = json.Unmarshal([]byte(body.Content), &v)
		p.text = strings.Join(textsOf(v), "\n")
		list = append(list, p)
	}
	return list
}

func textsOf(v any) (out []string) {
	switch v := v.(type) {
	case []any:
		for _, one := range v {
			out = append(out, textsOf(one)...)
		}
	case map[string]any:
		delete(v, "summary") // what a list of chats shows of a card
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if s, ok := v[key].(string); ok && (key == "content" || key == "text") {
				out = append(out, s)
			} else {
				out = append(out, textsOf(v[key])...)
			}
		}
	}
	return out
}

// under waits for what the bot says to a message.
func (g *groupTown) under(id string) string {
	g.t.Helper()
	var said string
	waitForCondition(g.t, 10*time.Second, func() bool {
		for _, p := range g.mock.posted() {
			if p.under == id {
				said = p.text
			}
		}
		return said != ""
	}, "an answer under "+id)
	return said
}

func (g *groupTown) hears(id, want string) {
	g.t.Helper()
	if said := g.under(id); said != want {
		a := g.states(id)
		g.t.Fatalf("%s: the bot says %q (%s: %s)", id, said, a.State, a.Why)
	}
}

func (g *groupTown) states(id string) domain.GroupAsk {
	g.t.Helper()
	list, err := g.h.store.AsksIn(g.t.Context(), g.scope(), "oc_release", 100)
	if err != nil {
		g.t.Fatal(err)
	}
	for _, a := range list {
		if a.MessageID == id {
			return a
		}
	}
	return domain.GroupAsk{}
}

func (g *groupTown) scope() string {
	saved, err := g.h.store.GetProfile(g.t.Context(), g.id)
	if err != nil {
		g.t.Fatal(err)
	}
	return feishuOwnerBinding(feishu.BotConfig(saved))
}

func (g *groupTown) comesTo(id string, state domain.AskState) domain.GroupAsk {
	g.t.Helper()
	waitForCondition(g.t, 10*time.Second, func() bool { return g.states(id).State == state }, fmt.Sprintf("%s to be %s", id, state))
	return g.states(id)
}

func soon[T any](t *testing.T, from <-chan T) T {
	t.Helper()
	select {
	case v := <-from:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("nothing came")
		panic("")
	}
}

func (g *groupTown) question(n int) protocol.OutsiderParams {
	g.t.Helper()
	var q protocol.OutsiderParams
	g.mac.wait(protocol.MethodAnswerOutsider, n, &q)
	return q
}

func (g *groupTown) quiet() {
	g.t.Helper()
	time.Sleep(150 * time.Millisecond)
	if n := g.mac.count(protocol.MethodDispatchCommand); n != 0 {
		g.t.Fatalf("%d turns of a group ran in the owner's environment", n)
	}
}

func TestAColleaguesQuestionIsAnsweredInARoom(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.mock.listMessagesItems = []map[string]any{{"message_id": "om_before", "chat_id": "oc_release", "msg_type": "text", "sender": map[string]any{"id": "ou_b"}, "body": map[string]any{"content": `{"text":"灰度卡在第二批"}`}}}
	first := g.ask(saying{text: "怎么继续发布"})
	g.hears(first, "答：怎么继续发布")
	q := g.question(1)
	if q.Asked.By != protocol.ByOutsider || len(q.Asked.Repos) != 0 || q.Turn.PermissionMode != domain.PermPlan || q.Turn.CWD != "" || len(q.Turn.ScopeRoots) != 0 {
		t.Fatalf("it may do more than answer: %+v", q)
	}
	if !strings.Contains(q.Turn.LedgerBlock, "灰度卡在第二批") || !strings.Contains(q.Turn.PrefixBlock, "回答发布答疑") || !strings.Contains(q.Turn.PrefixBlock, "发布答疑的口气") || q.Before != "" {
		t.Fatalf("it does not know its task: %+v", q)
	}
	// Nothing says whose bot this is, where it runs or what else goes on there.
	told, _ := json.Marshal(q)
	for _, private := range []string{"ou_me_", "nod_mac", "[SLOTS]", "alex_task", "HOME", g.h.cfg.HomeDir} {
		if strings.Contains(string(told), private) {
			t.Errorf("it is told %s: %s", private, told)
		}
	}
	a := g.comesTo(first, domain.AskAnswered)
	if a.Tokens != 15 || a.Asker != "ou_colleague" || a.Posted == "" {
		t.Fatalf("recorded %+v", a)
	}

	// The same topic goes on where it was, another one knows nothing of it.
	next := g.ask(saying{text: "然后呢", root: first, who: "ou_other"})
	g.under(next)
	if q2 := g.question(2); q2.Turn.SessionID != q.Turn.SessionID || q2.Turn.ThreadID != q.Turn.ThreadID || q2.Turn.ResumeRef != "ref_"+string(q.Turn.SessionID) || !strings.Contains(q2.Before, "怎么继续发布") || strings.Contains(q2.Before, "然后呢") {
		t.Fatalf("it does not go on: %+v", q2)
	}
	other := g.ask(saying{text: "谁负责网关"})
	g.under(other)
	if q3 := g.question(3); q3.Turn.ThreadID == q.Turn.ThreadID || q3.Turn.ResumeRef != "" || q3.Before != "" || strings.Contains(q3.Turn.PrefixBlock, "怎么继续发布") {
		t.Fatalf("another topic is mixed up with it: %+v", q3)
	}
	g.quiet()
}

// Whatever happens to a question, it stays out of the owner's own environment.
func TestEveryTurnOfAGroupStaysInARoom(t *testing.T) {
	var mu sync.Mutex
	broken := map[domain.HarnessKind]bool{domain.HarnessCodex: true}
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		mu.Lock()
		defer mu.Unlock()
		if broken[q.Turn.Harness] {
			return protocol.OutsiderResult{Failed: "MARK-WHY 本机没有登录", Class: domain.ErrAuthInvalid}
		}
		return repeats(q)
	})
	id := g.ask(saying{text: "怎么继续发布"})
	g.hears(id, "答：怎么继续发布")
	first, second := g.question(1), g.question(2)
	if first.Turn.Harness != domain.HarnessCodex || second.Turn.Harness != domain.HarnessCC || second.Turn.CommandID == first.Turn.CommandID || second.Turn.ThreadID != first.Turn.ThreadID {
		t.Fatalf("the other one was not asked: %+v %+v", first.Turn, second.Turn)
	}
	a := g.comesTo(id, domain.AskAnswered)

	// All that begins a turn in a conversation of his own is shut for this one.
	ctx := t.Context()
	if _, err := g.h.Send(ctx, SendRequest{Prompt: "接着说", Channel: "web", ThreadID: a.ThreadID}); err == nil {
		t.Error("the page went on with it")
	}
	if _, err := g.h.Send(ctx, SendRequest{Prompt: "接着说", Channel: "web", ExternalChatID: "ext:oc_release"}); err == nil {
		t.Error("it began one of a group")
	}
	if err := g.h.nodes.SendDispatch(ctx, g.mac.id, protocol.DispatchCommandParams{CommandID: "turn_1", ThreadID: a.ThreadID, SessionID: a.SessionID}); err == nil {
		t.Error("it was dispatched")
	}
	if w := webCall(t, g.h, "POST", "/api/v1/chat/send", map[string]string{"prompt": "接着说", "thread_id": string(a.ThreadID)}, nil); w.Code == 200 || !strings.Contains(w.Body.String(), "群里的对话") {
		t.Errorf("the page went on with it: %d %s", w.Code, w.Body)
	}

	// Nobody can answer: the group hears one sentence, the owner hears why.
	mu.Lock()
	broken[domain.HarnessCC] = true
	mu.Unlock()
	id = g.ask(saying{text: "谁负责网关"})
	g.hears(id, "现在答不了，请稍后再问。")
	if a = g.comesTo(id, domain.AskFailed); !strings.Contains(a.Why, "MARK-WHY") {
		t.Fatalf("the owner is not told why: %+v", a)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		return slices.ContainsFunc(g.mock.posted(), func(p posted) bool { return p.to == "ou_me_dev1" && strings.Contains(p.text, "MARK-WHY") })
	}, "the owner to be told in private")
	for _, p := range g.mock.posted() {
		if p.to != "ou_me_dev1" && strings.Contains(p.body, "MARK-WHY") {
			t.Fatalf("the group can read it: %+v", p)
		}
	}
	g.quiet()
}

func TestAnOldDeviceDoesNotAnswerAGroup(t *testing.T) {
	g := newGroupTown(t, nil)
	g.h.SetClock(func() time.Time { return time.Now().Add(2 * askReconnect) }) // the one of the rig does not come back
	id := g.ask(saying{text: "怎么继续发布"})
	g.hears(id, "现在答不了，请稍后再问。")
	if a := g.comesTo(id, domain.AskFailed); !strings.Contains(a.Why, "版本太旧") || g.mac.count(protocol.MethodAnswerOutsider) != 0 {
		t.Fatalf("%+v", a)
	}
	g.quiet()
}

func TestAGroupGetsOneAnswerAtATime(t *testing.T) {
	var mu sync.Mutex
	var now, most int
	begun, goOn := make(chan string, 8), make(chan struct{})
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		mu.Lock()
		now++
		most = max(most, now)
		mu.Unlock()
		begun <- wordsOf(q)
		<-goOn
		mu.Lock()
		now--
		mu.Unlock()
		return repeats(q)
	})
	g.ask(saying{text: "甲一"})
	if got := soon(t, begun); got != "甲一" {
		t.Fatal(got)
	}
	g.ask(saying{text: "甲二"})
	g.ask(saying{text: "乙一", chat: "oc_b"})
	if got := soon(t, begun); got != "乙一" {
		t.Fatalf("%s is before the other group", got)
	}
	g.ask(saying{text: "丙一", chat: "oc_c"})
	last := g.ask(saying{text: "甲三"})
	waitForCondition(t, 5*time.Second, func() bool { return g.states(last).State == domain.AskWaiting }, "it to wait")
	select {
	case got := <-begun:
		t.Fatalf("%s began as the third", got)
	case <-time.After(150 * time.Millisecond):
	}
	close(goOn)
	var order []string
	for range 3 {
		order = append(order, soon(t, begun))
	}
	if slices.Index(order, "甲二") > slices.Index(order, "甲三") {
		t.Errorf("out of order: %v", order)
	}
	g.under(last)
	mu.Lock()
	defer mu.Unlock()
	if most != asksAtOnce {
		t.Errorf("%d at once", most)
	}
}

func TestAQuestionSurvivesARestart(t *testing.T) {
	begun, goOn := make(chan string, 8), make(chan struct{})
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		begun <- q.Turn.CommandID
		<-goOn
		return repeats(q)
	})
	id := g.ask(saying{text: "怎么继续发布"})
	before := soon(t, begun)
	g.h.StopFeishu(t.Context())
	if a := g.states(id); a.State != domain.AskWorking {
		t.Fatalf("it is %s", a.State)
	}
	if err := g.h.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	if after := soon(t, begun); after != before {
		t.Fatalf("the device takes it for another question: %s, before %s", after, before)
	}
	close(goOn)
	g.comesTo(id, domain.AskAnswered)
	if n := g.count(id); n != 1 {
		t.Fatalf("%d answers", n)
	}
	// Feishu delivers again what it thinks got lost.
	g.waits("发布答疑", feishu.BotConnected)
	g.ask(saying{id: id, text: "怎么继续发布"})
	time.Sleep(200 * time.Millisecond)
	if n := g.count(id); n != 1 || g.mac.count(protocol.MethodAnswerOutsider) != 2 {
		t.Fatalf("%d answers", n)
	}
}

// Alex is started anew in the middle of an answer, as every release does it. The
// device takes some seconds to notice.
func TestARestartGivesTheDeviceTimeToComeBack(t *testing.T) {
	begun, goOn := make(chan string, 8), make(chan struct{})
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		begun <- q.Turn.CommandID
		<-goOn
		return repeats(q)
	})
	id := g.ask(saying{text: "怎么继续发布"})
	before := soon(t, begun)
	behind := g.ask(saying{text: "那第二批呢"})
	g.comesTo(behind, domain.AskWaiting)
	g.h.StopFeishu(t.Context())
	g.mac.drop()

	next := restarted(t, g.h)
	next.feishuMgr.openBaseURL = g.mock.srv.URL
	next.gateway.SetSAG2(g.h.gateway.sag2())
	t.Cleanup(func() { next.StopFeishu(context.WithoutCancel(t.Context())) })
	if err := next.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.h = next
	g.waits("发布答疑", feishu.BotConnected)
	time.Sleep(1500 * time.Millisecond)
	if a, b := g.states(id), g.states(behind); a.State != domain.AskWorking || b.State != domain.AskWaiting || g.count(id)+g.count(behind) != 0 {
		t.Fatalf("while the device is away: %s (%s), %s", a.State, a.Why, b.State)
	}
	g.mac.serve(next)
	g.mac.connect()
	if after := soon(t, begun); after != before {
		t.Fatalf("the device takes it for another question: %s, before %s", after, before)
	}
	close(goOn)
	g.hears(id, "答：怎么继续发布")
	g.hears(behind, "答：那第二批呢")
	if g.count(id) != 1 || g.count(behind) != 1 {
		t.Error("answered more than once")
	}
}

func TestADeviceThatIsLongGoneIsNotWaitedFor(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.mac.drop()
	g.h.SetClock(func() time.Time { return time.Now().Add(2 * askReconnect) })
	id := g.ask(saying{text: "怎么继续发布"})
	if a := g.comesTo(id, domain.AskFailed); a.Why != "能用的设备都不在线。" {
		t.Fatal(a.Why)
	}
}

func (g *groupTown) count(under string) (n int) {
	for _, p := range g.mock.posted() {
		if p.under == under {
			n++
		}
	}
	return n
}

// The line to the device breaks while it works. It does not start over.
func TestAnAnswerOutlivesTheLine(t *testing.T) {
	begun, goOn := make(chan string, 8), make(chan struct{})
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		begun <- q.Turn.CommandID
		<-goOn
		return repeats(q)
	})
	id := g.ask(saying{text: "怎么继续发布"})
	before := soon(t, begun)
	g.mac.drop()
	g.mac.connect()
	if after := soon(t, begun); after != before {
		t.Fatalf("asked anew: %s, before %s", after, before)
	}
	close(goOn)
	g.hears(id, "答：怎么继续发布")
}

func TestWhatIsTakenBackIsNotAnswered(t *testing.T) {
	begun, goOn := make(chan string, 8), make(chan struct{})
	defer close(goOn)
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		begun <- q.Turn.CommandID
		if strings.Contains(q.Turn.UserPrompt, "MARK") {
			<-goOn
		}
		return repeats(q)
	})
	id, waits := g.ask(saying{text: "MARK-ONE"}), ""
	soon(t, begun)
	waits = g.ask(saying{text: "MARK-TWO"})
	g.comesTo(waits, domain.AskWaiting)
	takeBack := func(id string) {
		g.town.happens(t, g.app, "back_"+id, "im.message.recalled_v1", map[string]any{"message_id": id, "chat_id": "oc_release"})
		if a := g.comesTo(id, domain.AskWithdrawn); a.Question != "" || a.Draft != "" {
			t.Fatalf("its words are kept: %+v", a)
		}
	}
	takeBack(waits)
	takeBack(id)
	waitForCondition(t, 5*time.Second, func() bool { return g.mac.count(protocol.MethodLeaveOutsider) > 0 }, "the device to stop")
	g.under(g.ask(saying{text: "谁负责网关"})) // the next one has its turn
	if g.count(id)+g.count(waits) != 0 {
		t.Fatal("answered all the same")
	}
	if n := rows(t, g.h, "SELECT count(*) FROM messages WHERE content LIKE '%MARK-%'"); n != 0 {
		t.Fatalf("%d messages keep it", n)
	}
}

func TestAGroupMayAskSoMuchAnHour(t *testing.T) {
	g := newGroupTown(t, repeats)
	now := time.Now()
	for i := range asksPerHour - 1 {
		if _, err := g.h.store.TakeAsk(t.Context(), domain.GroupAsk{Key: fmt.Sprint("k", i), Bot: g.scope(), ChatID: "oc_release", MessageID: fmt.Sprint("om_old", i), State: domain.AskAnswered, CreatedAt: now.Add(-time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	g.under(g.ask(saying{text: "第二十个"}))
	g.hears(g.ask(saying{text: "再一个"}), "问的人多，稍后再来。")
	again := g.ask(saying{text: "又一个"}) // he has been told
	g.hears(g.ask(saying{text: "我也问一个", who: "ou_other"}), "问的人多，稍后再来。")
	if g.comesTo(again, domain.AskTooMany); g.count(again) != 0 {
		t.Fatal("told twice")
	}
	g.hears(g.ask(saying{text: "别的群照常", chat: "oc_b"}), "答：别的群照常")
	if n := g.mac.count(protocol.MethodAnswerOutsider); n != 2 {
		t.Fatalf("%d questions were worked on", n)
	}
	// An hour later there is room again.
	g.h.mu.Lock()
	g.h.nowFn = func() time.Time { return now.Add(61 * time.Minute) }
	g.h.mu.Unlock()
	g.under(g.ask(saying{text: "一小时后"}))
}

func TestAGroupIsAnsweredOnlyIfTheAnswerCanBeChecked(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.ask(saying{text: "没有 @", silent: true})
	setClassifier(t, g.h, false, nil)
	off := g.ask(saying{text: "分类器关着"})
	time.Sleep(200 * time.Millisecond)
	if g.count(off) != 0 || len(g.saidTo("oc_release")) != 0 || g.mac.count(protocol.MethodAnswerOutsider) != 0 || g.states(off).ID != "" {
		t.Fatalf("it spoke: %+v", g.mock.posted())
	}
	// Turned off in between, the draft stays with the owner.
	judges(t, g.h, g.watch)
	g.mac.answersOthers(func(q protocol.OutsiderParams) protocol.OutsiderResult {
		setClassifier(t, g.h, false, nil)
		return repeats(q)
	})
	id := g.ask(saying{text: "MARK 答到一半"})
	if said := g.under(id); !strings.Contains(said, "这个我没有把握，请本人看一下，草稿在 Alex 的「等你」里。") || strings.Contains(said, "MARK") {
		t.Fatalf("it says %q", said)
	}
	if a := g.comesTo(id, domain.AskUnsure); a.Draft != "答：MARK 答到一半" || a.Why == "" {
		t.Fatalf("the owner sees %+v", a)
	}
}

// What will not do is put into other words twice, by one that has no tools and
// has heard nothing of the group, and then it is up to the owner.
func TestWhatMayNotBePostedIsLeftToTheOwner(t *testing.T) {
	texts := make(chan string, 8)
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: <-texts, Input: 1}
	})
	texts <- "秦悠住院了"
	texts <- "秦悠这周不在"
	id := g.ask(saying{text: "这个找谁"})
	g.hears(id, "秦悠这周不在")
	turn, again := g.question(1), g.question(2)
	if again.Turn.ThreadID == turn.Turn.ThreadID || len(again.Asked.Tools)+len(again.Asked.Repos) != 0 || again.Turn.ResumeRef != "" || again.Turn.PrefixBlock != "" || again.Limit != rewritePatience || !strings.Contains(again.Turn.UserPrompt, "秦悠住院了") {
		t.Fatalf("rewritten by %+v", again)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		var left protocol.LeaveOutsiderParams
		if g.mac.count(protocol.MethodLeaveOutsider) > 0 {
			g.mac.wait(protocol.MethodLeaveOutsider, 1, &left)
		}
		return left.Close && left.ThreadID == again.Turn.ThreadID
	}, "that room to be cleared")
	a := g.comesTo(id, domain.AskAnswered)
	checks, err := g.h.store.EgressChecks(t.Context(), a.ID)
	if err != nil || len(checks) != 2 || checks[0].CameTo != "rewrite" || checks[1].CameTo != "cleared" || !slices.Contains(checks[0].Found, decide.Privacy) {
		t.Fatalf("recorded %+v %v", checks, err)
	}

	for range 3 {
		texts <- "秦悠住院了"
	}
	id = g.ask(saying{text: "那她什么时候回来", root: id})
	g.under(id)
	a = g.comesTo(id, domain.AskUnsure)
	if a.Draft != "秦悠住院了" || len(a.Found) == 0 {
		t.Fatalf("the owner sees %+v", a)
	}
	for _, p := range g.mock.posted() {
		if strings.Contains(p.body, "住院") {
			t.Fatalf("the draft got out: %+v", p)
		}
		if p.under == id && !strings.Contains(p.body, "ou_me_dev1") {
			t.Fatalf("the owner is not called: %+v", p)
		}
	}
	if n := rows(t, g.h, "SELECT count(*) FROM egress_checks WHERE sure_json||found_json||problem LIKE '%住院%'"); n != 0 {
		t.Fatal("the draft is in the records")
	}
}

// A mention that somebody talks the model into rings at nobody's desk.
func TestAnAnswerMentionsNobody(t *testing.T) {
	g := newGroupTown(t, func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: `好 <at user_id="all"></at> < at id=all></at>`}
	})
	id := g.ask(saying{text: "叫一下所有人"})
	g.under(id)
	for _, p := range g.mock.posted() {
		if m, _ := url.QueryUnescape(p.body); p.under == id && regexp.MustCompile(`(?i)(<|\\u003c)\s*at\b`).MatchString(m) {
			t.Fatalf("it calls somebody: %s", p.body)
		}
	}
}
