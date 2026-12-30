package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// roomTalk is what the group reads like, in the way Feishu lists it: the newest first.
type roomTalk struct {
	g     *groupTown
	n     int
	lines []map[string]any
}

// says has somebody say something without a mention.
func (t *roomTalk) says(who, text string, ago time.Duration, change ...func(*saying)) string {
	t.g.t.Helper()
	a := saying{who: who, text: text, silent: true, sent: time.Now().Add(-ago)}
	for _, f := range change {
		f(&a)
	}
	t.n++
	a.id = fmt.Sprint("om_t", t.n)
	content, _ := json.Marshal(map[string]string{"text": text})
	t.lines = append([]map[string]any{{"message_id": a.id, "chat_id": "oc_release", "msg_type": "text", "create_time": fmt.Sprint(a.sent.UnixMilli()), "root_id": a.root, "thread_id": a.topic,
		"sender": map[string]any{"id": who, "sender_type": "user"}, "body": map[string]any{"content": string(content)}}}, t.lines...)
	t.g.reads(t.lines...)
	return t.g.ask(a)
}

func (g *groupTown) waitsFor(d time.Duration) {
	g.h.groups.mu.Lock()
	defer g.h.groups.mu.Unlock()
	g.h.groups.patience = d
}

func (g *groupTown) unasked(on bool) {
	g.t.Helper()
	if w := webCall(g.t, g.h, "POST", "/api/v1/groups/unasked", map[string]any{"profile_id": g.id, "chat_id": "oc_release", "on": on}, nil); w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf(`"unasked":%t`, on)) {
		g.t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// newRoomTalk is a group in which the bot may speak up by itself.
func newRoomTalk(t *testing.T, answer func(protocol.OutsiderParams) protocol.OutsiderResult) *roomTalk {
	t.Helper()
	g := newGroupTown(t, answer)
	g.watch.answers, g.watch.chat = []string{"我来看"}, []string{"中午吃"}
	g.isPut(putIn, "oc_release", "ou_colleague")
	waitForCondition(t, 5*time.Second, func() bool { return len(g.saidTo("oc_release")) == 1 }, "the bot to greet")
	g.unasked(true)
	return &roomTalk{g: g}
}

func TestWithoutTheSwitchOnlyAMentionIsAnswered(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.waitsFor(time.Millisecond)
	g.isPut(putIn, "oc_release", "ou_colleague")
	room := &roomTalk{g: g}
	id := room.says("ou_a", "发布卡住了怎么办", 10*time.Minute)
	g.under(g.ask(saying{text: "谁负责网关"})) // comes after it and is through
	if a := g.states(id); a.ID != "" || g.count(id) != 0 {
		t.Fatalf("heard %+v", a)
	}
}

func TestAQuestionNobodyAnswersIsTakenUpAfterThreeMinutes(t *testing.T) {
	room := newRoomTalk(t, repeats)
	g := room.g
	early := room.says("ou_a", "灰度到第几批了", time.Minute)
	chat := room.says("ou_b", "中午吃什么", 4*time.Minute)
	id := room.says("ou_c", "发布卡住了怎么办", 4*time.Minute)
	g.hears(id, "答：发布卡住了怎么办")
	g.comesTo(id, domain.AskAnswered)
	if a := g.comesTo(chat, domain.AskPassed); a.Question != "" {
		t.Fatalf("small talk is kept: %+v", a)
	}
	if a := g.states(early); a.State != domain.AskHeard || g.count(early)+g.count(chat) != 0 {
		t.Fatalf("it did not wait: %+v", a)
	}
	if q := g.question(1); !strings.Contains(q.Turn.UserPrompt, staysOut) || q.Turn.PermissionMode != domain.PermPlan || q.Asked.By != protocol.ByOutsider {
		t.Fatalf("it may do more than for a mention: %+v", q)
	}

	// Once in a topic is enough, unless somebody mentions it.
	again := room.says("ou_c", "那第二批呢", 4*time.Minute, func(s *saying) { s.root = id })
	g.comesTo(again, domain.AskPassed)
	g.hears(g.ask(saying{text: "第三批呢", root: id}), "答：第三批呢")

	// Switched off, it forgets what it was waiting with.
	g.unasked(false)
	if a := g.states(early); a.State != domain.AskPassed || a.Question != "" {
		t.Fatalf("still there: %+v", a)
	}
	g.quiet()
}

func TestItKeepsOutOfWhatSomebodySeesTo(t *testing.T) {
	room := newRoomTalk(t, repeats)
	g := room.g
	g.waitsFor(time.Hour)
	helped := room.says("ou_a", "发布卡住了怎么办", 20*time.Minute)
	room.says("ou_b", "我来看", 18*time.Minute)
	his := room.says("ou_a", "网关连不上", 10*time.Minute)
	room.says("ou_me_dev1", "收到", 9*time.Minute)
	inTopic := room.says("ou_a", "预发登不上", 8*time.Minute)
	room.lines[0]["thread_id"] = "omt_1"
	back := room.says("ou_a", "说错了", 7*time.Minute)
	room.lines = room.lines[1:] // taken back, and the bot was not told
	g.reads(room.lines...)
	g.waitsFor(time.Minute)
	// What Feishu does not give back holds up nothing else.
	lost := room.says("ou_a", "谁有权限", 7*time.Minute, func(s *saying) { s.root, s.topic = "om_far", "omt_far" })
	room.says("ou_b", "我来看", 6*time.Minute, func(s *saying) { s.root, s.topic = inTopic, "omt_1" })
	for _, id := range []string{helped, his, inTopic, back} {
		g.comesTo(id, domain.AskPassed)
		if g.count(id) != 0 {
			t.Errorf("it broke in on %s", id)
		}
	}
	if a := g.states(lost); a.State != domain.AskHeard {
		t.Errorf("it is given up at once: %+v", a)
	}
	if n := g.mac.count(protocol.MethodAnswerOutsider); n != 0 {
		t.Errorf("%d were worked on", n)
	}
}

// Somebody answers while the bot is looking things up, or it finds nothing.
func TestItMayStillKeepQuiet(t *testing.T) {
	begun, goOn := make(chan string, 8), make(chan struct{})
	room := newRoomTalk(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		if strings.Contains(q.Turn.UserPrompt, "没有头绪") {
			return protocol.OutsiderResult{Text: staysOut}
		}
		if strings.Contains(q.Turn.UserPrompt, "没有登录") {
			return protocol.OutsiderResult{Failed: "MARK-WHY 本机没有登录", Class: domain.ErrAuthInvalid}
		}
		begun <- wordsOf(q)
		<-goOn
		return repeats(q)
	})
	g := room.g
	id := room.says("ou_a", "发布卡住了怎么办", 4*time.Minute)
	soon(t, begun)
	room.says("ou_b", "我来看", time.Minute)
	close(goOn)
	g.comesTo(id, domain.AskPassed)
	room.lines = nil // another day
	none := room.says("ou_c", "没有头绪", 4*time.Minute)
	g.comesTo(none, domain.AskPassed)
	if n := g.mac.count(protocol.MethodAnswerOutsider); n != 2 {
		t.Fatalf("%d were worked on", n)
	}
	failed := room.says("ou_c", "没有登录", 4*time.Minute)
	if a := g.comesTo(failed, domain.AskFailed); !strings.Contains(a.Why, "MARK-WHY") {
		t.Fatalf("the owner is not told why: %+v", a)
	}
	if g.count(id)+g.count(none)+g.count(failed) != 0 {
		t.Fatalf("it spoke: %+v", g.mock.posted())
	}
}

func TestWhatNobodyAskedForIsCheckedToo(t *testing.T) {
	room := newRoomTalk(t, func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "秦悠住院了"}
	})
	g := room.g
	id := room.says("ou_a", "发布找谁", 4*time.Minute)
	if a := g.comesTo(id, domain.AskUnsure); a.Draft != "秦悠住院了" {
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
}

func TestWhatWaitsForOthersSurvivesARestart(t *testing.T) {
	room := newRoomTalk(t, repeats)
	g := room.g
	id := room.says("ou_a", "发布卡住了怎么办", 0)
	g.comesTo(id, domain.AskHeard)
	g.h.StopFeishu(t.Context())
	next := restarted(t, g.h)
	next.feishuMgr.openBaseURL = g.mock.srv.URL
	next.gateway.SetSAG2(g.h.gateway.sag2())
	t.Cleanup(func() { next.StopFeishu(context.WithoutCancel(t.Context())) })
	g.mac.drop()
	g.h = next
	g.mac.serve(next)
	g.mac.connect()
	g.waitsFor(2 * time.Second)
	if err := next.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.hears(id, "答：发布卡住了怎么办")
	if n := g.count(id); n != 1 {
		t.Fatalf("%d answers", n)
	}
}

// Whoever forgot the mention adds it while the bot still waits for others.
func TestAMentionAddedLaterDoesNotWait(t *testing.T) {
	room := newRoomTalk(t, repeats)
	g := room.g
	g.looksOften()
	id := room.says("ou_a", "怎么发布", time.Second)
	g.comesTo(id, domain.AskHeard)
	g.reads(asEdited(id, "user", "@_user_1 怎么发布呢", time.Now().Add(-time.Second), true))
	g.hears(id, "答：怎么发布呢")
	if a := g.comesTo(id, domain.AskAnswered); a.Unasked {
		t.Fatalf("%+v", a)
	}
}

func TestFeishuOrTheClassifierDoesNotAnswer(t *testing.T) {
	room := newRoomTalk(t, repeats)
	g := room.g
	setClassifier(t, g.h, false, nil)
	id := room.says("ou_a", "发布卡住了怎么办", 4*time.Minute)
	waitForCondition(t, 5*time.Second, func() bool {
		g.h.groups.mu.Lock()
		defer g.h.groups.mu.Unlock()
		return !g.h.groups.looking && len(g.h.groups.trouble) == 1
	}, "it to be looked at in vain")
	if a := g.states(id); a.State != domain.AskHeard {
		t.Fatalf("it is lost: %+v", a)
	}
	judges(t, g.h, g.watch)
	g.h.SetClock(func() time.Time { return time.Now().Add(2 * unaskedAgain) })
	g.h.groups.heed(t.Context(), g.h)
	g.hears(id, "答：发布卡住了怎么办")
	if !slices.Contains([]domain.AskState{domain.AskWorking, domain.AskAnswered}, g.states(id).State) {
		t.Fatal(g.states(id))
	}
}
