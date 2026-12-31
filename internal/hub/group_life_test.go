package hub

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// isPut is somebody putting the bot into a group, or taking it out.
func (g *groupTown) isPut(kind, chat, who string) {
	g.t.Helper()
	g.n++
	g.town.happens(g.t, g.app, domain.NewID("ev"), "im.chat."+kind+"_v1", map[string]any{"chat_id": chat, "operator_id": map[string]any{"open_id": who}, "external": false, "name": "发布值班"})
}

const (
	putIn  = "member.bot.added"
	putOut = "member.bot.deleted"
	over   = "disbanded"
)

// saidTo lists what the bot said to a whole group, under nobody's message.
func (g *groupTown) saidTo(chat string) (said []string) {
	for _, p := range g.mock.posted() {
		if p.to == chat {
			said = append(said, p.text)
		}
	}
	return said
}

func (g *groupTown) groups() groupsView {
	g.t.Helper()
	w := webCall(g.t, g.h, "GET", "/api/v1/groups", nil, nil)
	var v groupsView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		g.t.Fatalf("%d %s", w.Code, w.Body)
	}
	return v
}

func (g *groupTown) posts(path string, body any) {
	g.t.Helper()
	if w := webCall(g.t, g.h, "POST", "/api/v1/groups/"+path, body, nil); w.Code != 200 {
		g.t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
}

func TestABotIntroducesItselfOnce(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.isPut(putIn, "oc_release", "ou_colleague")
	waitForCondition(t, 10*time.Second, func() bool { return len(g.saidTo("oc_release")) == 1 }, "a word to the group")
	if said := g.saidTo("oc_release")[0]; said != "大家好，我是「发布答疑」，管这些：回答发布答疑。有问题 @ 我就行。" {
		t.Fatalf("it says %q", said)
	}
	list := g.groups().Groups
	if len(list) != 1 || list[0].Name != "发布值班" || list[0].AddedBy != "colleague" || !list[0].Open || list[0].By != "发布答疑" {
		t.Fatalf("listed as %+v", list)
	}
	// Feishu says it again, or somebody asks at once.
	g.isPut(putIn, "oc_release", "ou_colleague")
	g.under(g.ask(saying{text: "怎么继续发布"}))
	time.Sleep(200 * time.Millisecond)
	if n := len(g.saidTo("oc_release")); n != 1 {
		t.Fatalf("introduced %d times", n)
	}

	// Nobody is told of a group it was already asked in.
	g.under(g.ask(saying{text: "在吗", chat: "oc_other"}))
	if said := g.saidTo("oc_other"); len(said) != 0 {
		t.Fatalf("it says %q", said)
	}
	// Out and in again is a group of its own.
	g.isPut(putOut, "oc_release", "ou_me_dev1")
	waitForCondition(t, 10*time.Second, func() bool {
		return !slices.ContainsFunc(g.groups().Groups, func(v groupView) bool { return v.Chat == "oc_release" })
	}, "the group to be gone")
	g.isPut(putIn, "oc_release", "ou_me_dev1")
	waitForCondition(t, 10*time.Second, func() bool { return len(g.saidTo("oc_release")) == 2 }, "another word to the group")
	if list = g.groups().Groups; list[0].AddedBy != "you" {
		t.Fatalf("listed as %+v", list[0])
	}
	g.quiet()
}

func TestAnIntroductionGivesNothingAway(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.watch.private = []string{"回答"}
	g.isPut(putIn, "oc_release", "ou_colleague")
	waitForCondition(t, 10*time.Second, func() bool { return len(g.saidTo("oc_release")) == 1 }, "a word to the group")
	if said := g.saidTo("oc_release")[0]; said != "大家好，我来帮忙答疑。有问题 @ 我就行。" {
		t.Fatalf("it says %q", said)
	}
	if n := g.mac.count(protocol.MethodAnswerOutsider); n != 0 {
		t.Fatalf("%d turns for a greeting", n)
	}
	// It cannot answer there now, so it does not promise to.
	setClassifier(t, g.h, false, nil)
	g.isPut(putIn, "oc_mute", "ou_colleague")
	waitForCondition(t, 5*time.Second, func() bool { return len(g.groups().Groups) == 2 }, "the other group")
	time.Sleep(200 * time.Millisecond)
	if said := g.saidTo("oc_mute"); len(said) != 0 {
		t.Fatalf("it says %q", said)
	}
	if v := g.groups(); !strings.Contains(v.Problem, "分类器") {
		t.Fatalf("the page does not say why nothing is answered: %+v", v)
	}
}

// A bot that cannot answer keeps silent in its groups, where nobody knows why.
// The owner is told how to change that, once, and then the groups hear from it.
func TestTheOwnerIsToldThatNoGroupIsAnswered(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.under(g.ask(saying{text: "以前就问过", chat: "oc_before"}))
	setClassifier(t, g.h, false, nil)
	g.isPut(putIn, "oc_release", "ou_colleague")
	told := func() (list []posted) {
		for _, p := range g.mock.posted() {
			if p.to == "ou_me_dev1" {
				list = append(list, p)
			}
		}
		return list
	}
	waitForCondition(t, 10*time.Second, func() bool { return len(told()) == 1 }, "a word to the owner")
	word := told()[0]
	if !strings.Contains(word.text, "我在群「发布值班」里，但是不会回答：本机的分类器没有开") || !strings.Contains(word.body, "%2Fmodels") {
		t.Fatalf("he is told %s", word.body)
	}
	off := g.ask(saying{text: "怎么继续发布"})
	g.isPut(putIn, "oc_more", "ou_me_dev1")
	g.isPut(putIn, "oc_shut", "ou_me_dev1")
	g.isPut(putIn, "oc_left", "ou_me_dev1")
	waitForCondition(t, 5*time.Second, func() bool { return len(g.groups().Groups) == 5 }, "all the groups")
	g.isPut(putOut, "oc_left", "ou_me_dev1")
	g.posts("switch", map[string]any{"profile_id": g.id, "chat_id": "oc_shut", "open": false})
	time.Sleep(200 * time.Millisecond)
	if n := len(told()); n != 1 || g.count(off) != 0 {
		t.Fatalf("he is told %d times, and the group %d times", n, g.count(off))
	}

	judges(t, g.h, g.watch)
	for _, chat := range []string{"oc_release", "oc_more"} {
		waitForCondition(t, 10*time.Second, func() bool { return len(g.saidTo(chat)) == 1 }, "a word to "+chat)
	}
	judges(t, g.h, g.watch)
	time.Sleep(200 * time.Millisecond)
	for chat, n := range map[string]int{"oc_release": 1, "oc_more": 1, "oc_shut": 0, "oc_left": 0, "oc_before": 0} {
		if said := g.saidTo(chat); len(said) != n {
			t.Fatalf("%s hears %q", chat, said)
		}
	}
	g.under(g.ask(saying{text: "现在呢"}))

	// Off again, it is worth another word.
	setClassifier(t, g.h, false, nil)
	g.ask(saying{text: "还在吗"})
	waitForCondition(t, 10*time.Second, func() bool { return len(told()) == 2 }, "another word to the owner")
	g.quiet()
}

func TestThePageTellsWhoseClaudeIsForHimAlone(t *testing.T) {
	g := newGroupTown(t, repeats)
	newStopDevice(t, g.h, "书房", func(d *stopDevice, _ *domain.Node) {
		d.runs, d.rooms, d.alone = []domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex}, repeats, true
	})
	if got := g.groups().HisAlone; !slices.Equal(got, []string{"书房"}) {
		t.Fatalf("it names %v", got)
	}
	g.h.nodes.DisconnectNode("nod_书房")
	if got := g.groups().HisAlone; len(got) != 0 {
		t.Fatalf("it names %v", got)
	}
}

// The main bot is the owner's own. It only speaks where he has let it.
func TestTheMainBotWaitsForItsOwner(t *testing.T) {
	g := newGroupTown(t, repeats)
	for _, chat := range []string{"oc_ops", "oc_new"} {
		if chat == "oc_ops" {
			openFeishuGroup(t, g.h, chat)
		}
		if err := joinGroup(t.Context(), g.h, nil, chat, "群 "+chat, "ou_colleague"); err != nil {
			t.Fatal(err)
		}
	}
	waitForCondition(t, 10*time.Second, func() bool { return len(g.saidTo("oc_ops")) == 1 }, "a word to the group")
	time.Sleep(100 * time.Millisecond)
	if said := g.saidTo("oc_new"); len(said) != 0 {
		t.Fatalf("it says %q", said)
	}
	open := map[string]bool{}
	for _, v := range g.groups().Groups {
		open[v.Chat] = v.Open
	}
	if !open["oc_ops"] || open["oc_new"] || len(open) != 2 {
		t.Fatalf("listed as %v", open)
	}
}

func TestABotThatIsOutOfAGroupStops(t *testing.T) {
	for _, how := range []string{putOut, over, "refused"} {
		t.Run(how, func(t *testing.T) {
			begun, goOn := make(chan string, 8), make(chan struct{})
			g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
				if strings.Contains(wordsOf(q), "谁请假") {
					return protocol.OutsiderResult{Text: "秦悠住院了"}
				}
				begun <- q.Turn.CommandID
				<-goOn
				return repeats(q)
			})
			unsure := g.ask(saying{text: "谁请假了"})
			g.under(unsure)
			g.comesTo(unsure, domain.AskUnsure)
			id := g.ask(saying{text: "怎么继续发布"})
			soon(t, begun)
			if how == "refused" {
				g.mock.mu.Lock()
				g.mock.replyErrByMsgID[id] = 230002
				g.mock.mu.Unlock()
			} else {
				g.isPut(how, "oc_release", "ou_colleague")
				g.comesTo(id, domain.AskStopped)
			}
			close(goOn)
			g.comesTo(id, domain.AskStopped)
			waitForCondition(t, 5*time.Second, func() bool { return len(g.groups().Groups) == 0 && len(g.forOwner()) == 0 }, "nothing to be left of it")
			a := g.states(unsure)
			if a.State != domain.AskStopped || a.Draft != "" {
				t.Fatalf("kept %+v", a)
			}
			for _, thread := range []domain.ThreadID{a.ThreadID, g.states(id).ThreadID} {
				waitForCondition(t, 5*time.Second, func() bool {
					for i := range g.mac.count(protocol.MethodLeaveOutsider) {
						var left protocol.LeaveOutsiderParams
						if g.mac.wait(protocol.MethodLeaveOutsider, i+1, &left); left.Close && left.ThreadID == thread {
							return true
						}
					}
					return false
				}, "the device to forget the conversation")
				if n := rows(t, g.h, "SELECT count(*) FROM threads WHERE id=? AND archived_at<>''", string(thread)); n != 1 {
					t.Errorf("%s is not put away", thread)
				}
			}
			if how != "refused" && g.count(id) != 0 {
				t.Error("the answer went out")
			}
		})
	}
}

func TestTheOwnerClosesAGroup(t *testing.T) {
	begun, goOn := make(chan string, 8), make(chan struct{})
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		begun <- q.Turn.CommandID
		<-goOn
		return repeats(q)
	})
	id := g.ask(saying{text: "怎么继续发布"})
	soon(t, begun)
	g.posts("switch", map[string]any{"profile_id": g.id, "chat_id": "oc_release", "open": false})
	g.comesTo(id, domain.AskStopped)
	close(goOn)
	silent := func(when string) {
		t.Helper()
		if list := g.groups().Groups; len(list) != 1 || list[0].Open {
			t.Fatalf("%s: listed as %+v", when, list)
		}
		n := len(g.mock.posted())
		again := g.ask(saying{text: "在吗"})
		time.Sleep(200 * time.Millisecond)
		if g.states(again).ID != "" || len(g.mock.posted()) != n {
			t.Fatalf("%s: it goes on", when)
		}
	}
	silent("closed")
	g.h.StopFeishu(t.Context())
	if err := g.h.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.waits("发布答疑", feishu.BotConnected)
	waitForCondition(t, 10*time.Second, func() bool { return g.town.connected(g.app) }, "the bot to be connected")
	silent("after a restart")
	// It was put in again, and what he decided holds.
	g.isPut(putOut, "oc_release", "ou_colleague")
	waitForCondition(t, 5*time.Second, func() bool { return len(g.groups().Groups) == 0 }, "the group to be gone")
	g.isPut(putIn, "oc_release", "ou_colleague")
	waitForCondition(t, 5*time.Second, func() bool { return len(g.groups().Groups) == 1 }, "the group to be back")
	silent("put in again")
	if said := g.saidTo("oc_release"); len(said) != 0 {
		t.Fatalf("it says %q", said)
	}

	g.posts("switch", map[string]any{"profile_id": g.id, "chat_id": "oc_release", "open": true})
	id = g.ask(saying{text: "怎么继续发布"})
	g.hears(id, "答：怎么继续发布")
	g.quiet()
}

func TestTheOwnerClosesAllGroups(t *testing.T) {
	g := newGroupTown(t, repeats)
	openFeishuGroup(t, g.h, "oc_ops")
	g.under(g.ask(saying{text: "在吗"}))
	g.under(g.ask(saying{text: "在吗", chat: "oc_other"}))
	main := sayInGroup(t, g.h, "ou_colleague", "在吗")
	untilSettled(t, g.h, main)
	if list := g.groups().Groups; len(list) != 3 || slices.ContainsFunc(list, func(v groupView) bool { return !v.Open }) {
		t.Fatalf("listed as %+v", list)
	}
	g.posts("close-all", nil)
	if list := g.groups().Groups; len(list) != 3 || slices.ContainsFunc(list, func(v groupView) bool { return v.Open }) {
		t.Fatalf("listed as %+v", list)
	}
	if open := g.h.GetFeishuConfig(t.Context()).AllowedChatIDs; len(open) != 0 {
		t.Fatalf("the main bot still answers in %v", open)
	}
	n := g.mac.count(protocol.MethodAnswerOutsider)
	g.ask(saying{text: "在吗"})
	g.ask(saying{text: "在吗", chat: "oc_other"})
	time.Sleep(200 * time.Millisecond)
	if g.mac.count(protocol.MethodAnswerOutsider) != n {
		t.Fatal("it goes on")
	}
}

// The main bot has the same page, whichever way its settings are changed.
func TestClosingAGroupOfTheMainBotStopsWhatRuns(t *testing.T) {
	g := newGroupTown(t, repeats)
	ask, _, letGo := inTheMiddle(t, g.h, "ou_colleague", "怎么继续发布")
	cfg := g.h.GetFeishuConfig(t.Context())
	cfg.AllowedChatIDs = nil
	if _, err := g.h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	letGo()
	if ask = untilSettled(t, g.h, ask); ask.State != domain.AskStopped {
		t.Fatalf("%+v", ask)
	}
}

func TestThePageCountsWhatAGroupUsed(t *testing.T) {
	g := newGroupTown(t, repeats)
	now := time.Now()
	at := func(when time.Time) {
		g.h.SetClock(func() time.Time { return when })
		id := g.ask(saying{text: "怎么继续发布"})
		g.under(id)
		g.comesTo(id, domain.AskAnswered)
	}
	at(now.Add(-8 * 24 * time.Hour))
	at(now.Add(-3 * 24 * time.Hour))
	at(now)
	v := g.groups().Groups
	if len(v) != 1 || v[0].Today != (store.GroupUse{Answered: 1, Tokens: 15}) || v[0].Week != (store.GroupUse{Answered: 2, Tokens: 30}) {
		t.Fatalf("%+v", v)
	}
	g.h.SetClock(nil)
	// The bot is switched off with its profile, and the page says so.
	g.do("PUT", "/"+g.id+"/enabled", false, nil)
	if v = g.groups().Groups; len(v) != 1 || !v[0].Off {
		t.Fatalf("%+v", v)
	}
}
