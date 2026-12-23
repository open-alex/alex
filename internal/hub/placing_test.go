package hub

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// hostedDesk is a desk whose page opens new conversations in a default project.
func hostedDesk(t *testing.T) (*Hub, *stopDevice) {
	t.Helper()
	h, mac := ownerDesk(t)
	id, err := h.store.SaveProject(t.Context(), store.Project{Name: "app", Folders: []store.ProjectFolder{{NodeID: mac.id, Path: hostedRepo, VCS: "git"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.SetProjectPolicy(t.Context(), id, &store.ProjectPolicy{NodeID: mac.id, Repository: hostedRepo, Check: "regression", Finish: "commit", Branch: "main", Default: true}); err != nil {
		t.Fatal(err)
	}
	return h, mac
}

// atHome says something on the home page, which sends its own tier and
// permission along whether the owner touched them or not.
func atHome(t *testing.T, h *Hub, text string, more map[string]string) SendResult {
	t.Helper()
	body := map[string]string{"prompt": text, "tier": "workhorse", "permission_mode": "default"}
	for k, v := range more {
		body[k] = v
	}
	return speak(t, h, "/api/v1/intake/send", body, viaLocal)
}

func TestSentenceTakesOnWhatItsConversationHas(t *testing.T) {
	h, mac := hostedDesk(t)
	d := sorted(t, h)
	// A tier that would run on another program than the conversation does.
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "pi"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc", "cwd": "/work/notes", "permission_mode": "plan"})
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.95)
	res := atHome(t, h, "再加一节交接", nil)
	next := mac.dispatched(2)
	if res.ThreadID != a.ThreadID || next.SessionID != a.SessionID || next.CWD != "/work/notes" || next.PermissionMode != domain.PermPlan || next.ObserveRepo != "" {
		t.Fatalf("%+v", next)
	}
	mac.rest(2)
	// What is new does open there.
	d.says(decide.New, "", 0.95)
	atHome(t, h, "起草发布说明", nil)
	if fresh := mac.dispatched(3); fresh.CWD != hostedRepo || fresh.Harness != domain.HarnessPi {
		t.Fatalf("%+v", fresh)
	}
	mac.rest(3)
	// What the owner sets for this very sentence holds.
	b := chat(t, h, "核对发布清单", map[string]string{"harness": "cc", "cwd": "/work/notes"})
	mac.rest(4)
	d.says(decide.Say, "核对发布清单", 0.95)
	res = atHome(t, h, "只看不改，还差哪几条", map[string]string{"permission_mode": "plan"})
	if only := mac.dispatched(5); res.ThreadID != b.ThreadID || only.PermissionMode != domain.PermPlan || only.CWD != "/work/notes" || only.Harness != domain.HarnessCC {
		t.Fatalf("%+v", only)
	}
}

func TestSentenceReachesTheTurnThatRuns(t *testing.T) {
	h, mac := hostedDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", nil)
	mac.dispatched(1)
	d.says(decide.Say, "整理值班手册", 0.95)
	if res := atHome(t, h, "再加一节交接", nil); res.ThreadID != a.ThreadID || !res.Steered {
		t.Fatalf("%+v", res)
	}
	if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
		t.Fatalf("%d turns run in one conversation", n)
	}
}

// Without approvals, a wrong guess would act before anybody sees it.
func TestNoGuessLeadsWhereNothingIsApproved(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc", "permission_mode": "bypass"})
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.95)
	w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]string{"prompt": "把旧的都删了", "permission_mode": "default"}, viaLocal)
	if w.Code == 200 || !strings.Contains(w.Body.String(), "「整理值班手册」设成了不用审批") || mac.count(protocol.MethodDispatchCommand) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestClassifierNeverHearsOfGroups(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	openFeishuGroup(t, h, "oc_ops")
	group, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_g", ChatID: "oc_ops", ChatType: "group", SenderID: "ou_colleague", MsgType: "text", Text: "工资条里的税怎么算", IsMention: true})
	if err != nil || group.ThreadID == "" {
		t.Fatalf("%+v %v", group, err)
	}
	mac.dispatched(1)
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	d.says(decide.Say, "工资条里的税怎么算", 0.99)
	mine := atHome(t, h, "我的底薪是三万，帮我算税", nil)
	if code, _, body := move(t, h, routeOf(t, h, mine.ThreadID, "我的底薪是三万，帮我算税"), group.ThreadID); code != 409 || !strings.Contains(body, "别人也看得到") {
		t.Errorf("%d %s", code, body)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.state) != 1 || strings.Contains(d.state[0], "工资条") || !strings.Contains(d.state[0], "整理值班手册") {
		t.Fatal(d.state)
	}
	if v := openThread(t, h, group.ThreadID); strings.Contains(v.said(), "底薪") {
		t.Fatal("the owner's words went into the group's conversation")
	}
}

func TestMoveHappensOnce(t *testing.T) {
	h, mac := hostedDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc", "cwd": "/work/notes"})
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.95)
	atHome(t, h, "起草发布说明", nil)
	mac.rest(2)
	id := routeOf(t, h, a.ThreadID, "起草发布说明")
	codes := make([]int, 3)
	var all sync.WaitGroup
	for i := range codes {
		all.Go(func() { codes[i], _, _ = move(t, h, id, "") })
	}
	all.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409, 409}) {
		t.Fatal(codes)
	}
	// A new conversation begins where every other new one does.
	if cmd := mac.dispatched(3); cmd.CWD != hostedRepo {
		t.Fatalf("%+v", cmd)
	}
	time.Sleep(50 * time.Millisecond)
	if n := mac.count(protocol.MethodDispatchCommand); n != 3 {
		t.Fatalf("%d turns", n)
	}
}

func TestMoveNeverSendsHalfASentence(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.95)
	long := longWords()
	atHome(t, h, long, nil)
	if cmd := mac.rest(2); !strings.HasPrefix(cmd.UserPrompt, long) {
		t.Fatalf("sent %d of %d bytes", len(cmd.UserPrompt), len(long))
	}
	id := routeOf(t, h, a.ThreadID, long)
	// Earlier versions kept only the beginning and the end.
	if _, err := h.store.Writer().Exec(`UPDATE messages SET truncated=1 WHERE thread_id=? AND content=?`, a.ThreadID, long); err != nil {
		t.Fatal(err)
	}
	if code, _, body := move(t, h, id, ""); code != 409 || !strings.Contains(body, "只留了开头和结尾") || mac.count(protocol.MethodDispatchCommand) != 2 {
		t.Fatalf("%d %s", code, body)
	}
	if _, err := h.store.Writer().Exec(`UPDATE messages SET truncated=0`); err != nil {
		t.Fatal(err)
	}
	code, res, body := move(t, h, id, "")
	if cmd := mac.dispatched(3); code != 200 || cmd.ThreadID != res.ThreadID || !strings.HasPrefix(cmd.UserPrompt, long) {
		t.Fatalf("%d %s, sent %d of %d bytes", code, body, len(cmd.UserPrompt), len(long))
	}
}

// longWords is what someone pastes, over twice as long as a report may be. Each
// line is different, so a missing one shows.
func longWords() string {
	var b strings.Builder
	b.WriteString("对照这份记录补全：")
	for i := range 1200 {
		fmt.Fprintf(&b, "\n第%d天九点交接。", i+1)
	}
	return b.String()
}

// Words that waited in line go out in full after a restart, and the
// conversation shows them in full. An answer is still bounded.
func TestLongWordsStayWhole(t *testing.T) {
	h, mac := ownerDesk(t)
	if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
		t.Fatal(err)
	}
	long := longWords()
	chat(t, h, "别的事占着", map[string]string{"harness": "cc"})
	busy := mac.dispatched(1)
	a := chat(t, h, long, map[string]string{"harness": "cc"})
	h = rebootHub(t, h, mac, busy.SessionID)
	mac.rest(1)
	cmd := mac.dispatched(2)
	if cmd.ThreadID != a.ThreadID || cmd.UserPrompt != long {
		t.Fatalf("sent %d of %d bytes", len(cmd.UserPrompt), len(long))
	}
	mac.answers(cmd, long)
	said, answered := false, false
	for _, m := range messagesIn(t, h, a.ThreadID) {
		said = said || m.SenderType == "user" && m.Content == long && !m.Truncated
		answered = answered || m.SenderType == "assistant" && m.Truncated && len(m.Content) < len(long)
	}
	if !said || !answered {
		t.Fatalf("the owner's words are whole: %v, the answer is bounded: %v", said, answered)
	}
}

// Taken for a question about all of the work, a task is answered by Alex itself.
func TestTaskTakenForAQuestionCanBeMoved(t *testing.T) {
	h, mac := ownerDesk(t)
	const said = "把所有工作的进度做成表格发给老板"
	progressAsked(t, h, said)
	res := atHome(t, h, said, nil)
	if mac.count(protocol.MethodDispatchCommand) != 0 {
		t.Fatalf("%+v", res)
	}
	code, moved, body := move(t, h, routeOf(t, h, res.ThreadID, said), "")
	if code != 200 || moved.ThreadID == res.ThreadID {
		t.Fatalf("%d %s", code, body)
	}
	if cmd := mac.dispatched(1); cmd.UserPrompt != said {
		t.Fatalf("%+v", cmd)
	}
}

func TestRecalledSentenceNoLongerWaits(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.5)
	q := tellFeishu(t, h, "om_slip", "密码是八个八").Asking
	if msg, err := h.HandleFeishuRecall(t.Context(), "om_slip"); err != nil || !msg.Recalled {
		t.Fatalf("%+v %v", msg, err)
	}
	if list := waitingOnPage(t, h, viaLocal); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
	if log, err := h.store.RouteByID(t.Context(), q.ID); err != nil || log.Waiting != "" {
		t.Fatalf("still kept: %+v %v", log, err)
	}
	if code, body := pick(t, h, q.ID, decide.New, viaLocal); code != 409 || mac.count(protocol.MethodDispatchCommand) != 1 {
		t.Fatalf("%d %s", code, body)
	}
}

// A question may be answered hours later. Stopping is about what ran when Alex
// asked, not about what runs by then.
func TestOldQuestionStopsNothingNew(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	b := chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
	mac.dispatched(2)
	d.says(decide.StopAll, "", 0.9)
	every := atHome(t, h, "先别弄了", nil).Asking
	d.says(decide.Stop, "整理值班手册", 0.9)
	one := atHome(t, h, "手册先别弄了", nil).Asking
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 1)
	atHome(t, h, "再加一节交接", nil)
	mac.dispatched(3)

	code, body := pick(t, h, one.ID, labelled(t, one, "停掉「整理值班手册」"), viaLocal)
	if code != 200 || !strings.Contains(body, "那一轮已经结束了") || mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatalf("%d %s", code, body)
	}
	if code, body = pick(t, h, every.ID, labelled(t, every, "2 件全部停下"), viaLocal); code != 200 || !strings.Contains(body, "核对发布清单") {
		t.Fatalf("%d %s", code, body)
	}
	if p := mac.stopped(1); p.SessionID != b.SessionID || p.SessionID == a.SessionID {
		t.Fatalf("stopped %s", p.SessionID)
	}
	time.Sleep(50 * time.Millisecond)
	if n := mac.count(protocol.MethodInterruptTurn); n != 1 {
		t.Fatalf("stopped %d", n)
	}
}

// The Hub may go away between the owner's tap and the sentence arriving.
func TestPickedSentenceSurvivesARestart(t *testing.T) {
	for name, arrived := range map[string]bool{"没送到": false, "已经送到": true} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			mac.rest(1)
			d.says(decide.Say, "整理值班手册", 0.5)
			q := atHome(t, h, "再加一节交接", nil).Asking
			choice := labelled(t, q, "接着说「整理值班手册」")
			log, err := h.store.RouteByID(t.Context(), q.ID)
			if err != nil {
				t.Fatal(err)
			}
			log.Picked = choice
			if err = h.store.SaveRoute(t.Context(), log); err != nil {
				t.Fatal(err)
			}
			if arrived {
				if _, err = h.store.AppendMessage(t.Context(), domain.Message{ThreadID: a.ThreadID, SenderType: "user", Content: "再加一节交接", ExternalMsgID: log.Message}); err != nil {
					t.Fatal(err)
				}
			}
			h = rebootHub(t, h, mac)
			mac.serve(h)
			mac.connect()
			if list := waitingOnPage(t, h, viaLocal); len(list) != 1 {
				t.Fatalf("lost: %+v", list)
			}
			code, body := pick(t, h, q.ID, choice, viaLocal)
			if arrived {
				if code != 409 || !strings.Contains(body, "已经处理过") || mac.count(protocol.MethodDispatchCommand) != 1 {
					t.Fatalf("%d %s", code, body)
				}
			} else if next := mac.dispatched(2); code != 200 || next.UserPrompt != "再加一节交接" {
				t.Fatalf("%d %s", code, body)
			}
			if list := waitingOnPage(t, h, viaLocal); len(list) != 0 {
				t.Fatalf("still asks: %+v", list)
			}
		})
	}
}

// The classifier takes a moment. The second message comes in before it knows
// about the first.
func TestTwoMessagesInARowStayTogether(t *testing.T) {
	h, _ := ownerDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	d := sorted(t, h)
	d.mu.Lock()
	d.hang = make(chan struct{})
	d.pick = func(means map[string]string, _ string) (string, float64) {
		return option(means, decide.Say, "帮我看看登录页"), 0.99
	}
	d.mu.Unlock()
	got := make([]SendResult, 2)
	var all sync.WaitGroup
	for i, text := range []string{"帮我看看登录页", "按钮错位了"} {
		all.Go(func() { got[i] = tellFeishu(t, h, []string{"om_1", "om_2"}[i], text) })
		waitForCondition(t, 3*time.Second, func() bool { return len(d.questions()) > 0 }, "the first message to be read")
	}
	close(d.hang)
	all.Wait()
	if got[0].ThreadID == "" || got[0].ThreadID != got[1].ThreadID {
		t.Fatalf("%s and %s", got[0].ThreadID, got[1].ThreadID)
	}
}

// By the time the next message may be read, the first is known to have begun a
// conversation here and which turn answers it, and its card is there.
func TestAConversationIsKnownBeforeTheNextMessageIsRead(t *testing.T) {
	h, _ := ownerDesk(t)
	cfg := h.GetFeishuConfig(t.Context())
	ev := FeishuInboundEvent{MessageID: "om_1", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "帮我看看登录页", ownerBinding: feishuOwnerBinding(cfg)}
	reply, err := takeFeishuReply(t.Context(), h, cfg, ev)
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.startFromFeishu(t.Context(), cfg, ev, reply)
	if err != nil {
		t.Fatal(err)
	}
	here, err := saidHere(t.Context(), h, &reply.route, 20)
	if err != nil || len(here) != 1 || here[0].ID != res.ThreadID {
		t.Fatalf("%s is not among %v: %v", res.ThreadID, here, err)
	}
	var noted domain.MessageID
	turn, _, err := turnOf(t.Context(), h, res.SessionID, true)
	if err == nil {
		err = h.store.Reader().QueryRow(`SELECT json_extract(payload_json,'$.shown.turn') FROM outbox WHERE id=?`, reply.id).Scan(&noted)
	}
	if err != nil || noted != turn.ID {
		t.Fatalf("answered by the turn %q, not %q: %v", noted, turn.ID, err)
	}
	if card := h.feishuLive.running(res.SessionID); card == nil || card.outboxID != reply.id {
		t.Fatal("no card yet")
	}
}

// slowCards is a connection that takes its time over the first card.
type slowCards struct {
	*OpenLarkFeishuClient
	begun *atomic.Bool
	pause func()
}

func (c slowCards) Brand() string {
	if c.begun.CompareAndSwap(false, true) {
		c.pause()
	}
	return c.OpenLarkFeishuClient.Brand()
}

// The next sentence comes in while the card of the first is being set up. Each
// answer goes under the message it belongs to, and so does every later one.
func TestAnswersStayUnderTheirMessages(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	setting := make(chan struct{})
	h.SetFeishuClient(slowCards{h.getFeishuClient(t.Context()).(*OpenLarkFeishuClient), new(atomic.Bool), func() {
		close(setting)
		time.Sleep(200 * time.Millisecond)
	}})
	var a SendResult
	var first sync.WaitGroup
	first.Go(func() { a = tellFeishu(t, h, "om_a", "整理值班手册") })
	<-setting
	b := tellFeishu(t, h, "om_b", "顺便把日期补全")
	first.Wait()
	if a.ThreadID == "" || b.ThreadID != a.ThreadID || !b.Steered {
		t.Fatalf("wrong fixture: %+v then %+v", a, b)
	}
	for i, turn := range []struct{ id, answer string }{{"om_b", "手册分三章"}, {"om_c", "第二章是值班表"}, {"om_d", "第三章是交接"}} {
		if i > 0 {
			tellFeishu(t, h, turn.id, "再说说后面一章")
		}
		mac.answers(mac.dispatched(i+1), turn.answer)
		waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark(turn.id) == "DONE" }, "the answer to "+turn.id)
		if got := mock.under(turn.id); !strings.Contains(got, turn.answer) || timesTold(mock, turn.answer) != 1 {
			t.Errorf("under %s: %s", turn.id, got)
		}
	}
	if got := mock.under("om_a"); mock.mark("om_a") != "" || strings.Contains(got, "手册分三章") {
		t.Errorf("under the first message: %s %s", mock.mark("om_a"), got)
	}
}

// One that always says "something new" stops nothing wrongly, and understands nothing.
func TestClassifierThatUnderstandsNothingMayNotStop(t *testing.T) {
	h, _ := ownerDesk(t)
	d := newDecider(t)
	d.says(decide.New, "", 1)
	v := setClassifier(t, h, true, nil, d.candidate())
	got := tried(t, h, v.Candidates[0].ID).Candidates[0]
	if got.Trial.WrongStops != 0 || got.Trial.Right == 0 || got.mayStop() {
		t.Fatalf("%+v", got.Trial)
	}
}

// Work begun from the private site may do less, whichever page it was said on.
func TestMissionRemembersWhereItWasTold(t *testing.T) {
	for want, via := range map[string]func(*http.Request){entryWeb: viaLocal, entryRemote: viaDomain} {
		h, _ := ownerSite(t)
		missions, err := h.store.ListMissions(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		mid := missions[0].ID
		if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/instruct", map[string]string{"instruction": "核对发布清单"}, via); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		items, err := h.store.ListMissionMailbox(t.Context(), mid)
		if err != nil || len(items) != 1 || items[0].OwnerEntry != want {
			t.Fatalf("%+v %v, want %s", items, err, want)
		}
	}
}
