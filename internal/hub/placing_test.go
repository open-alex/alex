package hub

import (
	"encoding/json"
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

// atHome says something on the home page, which sends its own model tier along
// whether the owner touched it or not.
func atHome(t *testing.T, h *Hub, text string, more map[string]string) SendResult {
	t.Helper()
	body := map[string]string{"prompt": text, "tier": "workhorse"}
	for k, v := range more {
		body[k] = v
	}
	return speak(t, h, "/api/v1/intake/send", body, viaLocal)
}

// another is atHome after he has chosen to begin anew.
func another(t *testing.T, h *Hub, text string, more map[string]string) (res SendResult) {
	t.Helper()
	body := map[string]any{"prompt": text, "tier": "workhorse", "force_new_session": true}
	for k, v := range more {
		body[k] = v
	}
	if w := webCall(t, h, "POST", "/api/v1/intake/send", body, viaLocal); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		t.Fatalf("%s: %d %s", text, w.Code, w.Body)
	}
	return res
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

// Without approvals, a wrong guess would act before anybody sees it. So what is
// said on the home page gets no more there than the home page shows.
func TestNoGuessLeadsToFullAccess(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	free := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
	tell(t, h, free.ThreadID, "放开做", map[string]any{"permission_mode": "bypass"})
	mac.rest(2)
	d.says(decide.Say, "整理值班手册", 0.95)
	res := atHome(t, h, "把旧的都删了", nil)
	wantTurn(t, mac.dispatched(3), "把旧的都删了", domain.PermAuto)
	const line = "这一轮按「自动」执行，这条对话仍是「完全放开」。"
	if v := openThread(t, h, res.ThreadID); !strings.Contains(v.said(), "system: "+line) || !strings.Contains(res.Notice, line) {
		t.Errorf("nothing says so: %q\n%s", res.Notice, v.said())
	}
	wantTier(t, h, res.ThreadID, "bypass")
}

func TestClassifierNeverHearsOfGroups(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	mac.answersOthers(repeats)
	group, _ := inGroup(t, h, "ou_colleague", "工资条里的税怎么算")
	if group.State != domain.AskAnswered {
		t.Fatalf("%+v", group)
	}
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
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

// Taking one sentence away ends the turn it began, not what was said after it.
func TestMoveLeavesWhatWaitsBehindIt(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.95)
	atHome(t, h, "起草发布说明", nil)
	mac.dispatched(2)
	d.says(decide.New, "", 1) // no order to stop
	chat(t, h, "再加一节交接", map[string]string{"thread_id": string(a.ThreadID)})
	code, res, body := move(t, h, routeOf(t, h, a.ThreadID, "起草发布说明"), "")
	if code != 200 || res.ThreadID == a.ThreadID {
		t.Fatalf("%d %s", code, body)
	}
	mac.stopped(1)
	mac.killed(mac.dispatched(2))
	mac.dispatched(4)
	where := map[domain.ThreadID]string{}
	for n := 3; n <= 4; n++ {
		cmd := mac.dispatched(n)
		where[cmd.ThreadID] = cmd.UserPrompt
	}
	if !strings.Contains(where[a.ThreadID], "再加一节交接") || !strings.Contains(where[res.ThreadID], "起草发布说明") {
		t.Fatalf("%q", where)
	}
	if v := openThread(t, h, a.ThreadID); strings.Contains(v.said(), "没有送到") {
		t.Fatal(v.said())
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
	whole := map[string]bool{}
	for _, m := range messagesIn(t, h, a.ThreadID) {
		whole[m.SenderType] = whole[m.SenderType] || m.Content == long && !m.Truncated
	}
	if !whole["user"] || !whole["assistant"] {
		t.Fatalf("whole: %v", whole)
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

// A search also finds conversations in which nothing ever ran.
func TestSentenceMovesToWhereAlexAnsweredItself(t *testing.T) {
	h, mac := ownerDesk(t)
	const asked = "所有工作现在到哪了"
	progressAsked(t, h, asked)
	talk := atHome(t, h, asked, nil)
	work := atHome(t, h, "整理值班手册", nil)
	mac.rest(1)
	code, moved, body := move(t, h, routeOf(t, h, work.ThreadID, "整理值班手册"), talk.ThreadID)
	if code != 200 || moved.ThreadID != talk.ThreadID {
		t.Fatalf("%d %s", code, body)
	}
	if cmd := mac.dispatched(2); cmd.ThreadID != talk.ThreadID || cmd.UserPrompt != "整理值班手册" {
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
	first, _, err := hearFeishu(t.Context(), h, ev)
	if err != nil {
		t.Fatal(err)
	}
	<-first.done // what the next one waits for
	res, reply := first.res, first.reply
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

// What the owner adds on a mission's page is his word, wherever he opened it.
func TestMissionRemembersThatTheOwnerSaidIt(t *testing.T) {
	for _, via := range []func(*http.Request){viaLocal, viaDomain} {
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
		if err != nil || len(items) != 1 || items[0].OwnerEntry != "web" {
			t.Fatalf("%+v %v", items, err)
		}
	}
}

// A goal that is done does not keep the owner from talking on. What waited in
// line goes out after a restart, as it would have without one.
func TestWordsInLineAfterTheGoalIsClosed(t *testing.T) {
	for _, tc := range []struct {
		status domain.MissionStatus
		before bool // it was closed before they were said
		goes   bool
	}{{domain.MissionCompleted, true, true}, {domain.MissionArchived, true, true}, {domain.MissionCompleted, false, true}, {domain.MissionBlocked, false, false}} {
		t.Run(fmt.Sprint(tc.status, tc.before), func(t *testing.T) {
			t.Parallel()
			h, mac := ownerDesk(t)
			if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
				t.Fatal(err)
			}
			a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			mac.done(mac.dispatched(1))
			th, err := h.store.GetThread(t.Context(), a.ThreadID)
			if err != nil {
				t.Fatal(err)
			}
			m, _, err := h.store.CreateLinkedMission(t.Context(), domain.Mission{AgentID: th.AgentID, Title: "值班手册"}, "值班手册", nil, nil, "owner", "", a.ThreadID)
			if err != nil {
				t.Fatal(err)
			}
			turn := func() {
				if err := h.store.UpdateMissionStatus(t.Context(), m.ID, tc.status); err != nil {
					t.Fatal(err)
				}
			}
			if tc.before {
				turn()
			}
			chat(t, h, "别的事占着", map[string]string{"harness": "cc"})
			busy := mac.dispatched(2)
			if res := tell(t, h, a.ThreadID, "再说说排班的规矩", nil); !res.Queued {
				t.Fatalf("not in line: %+v", res)
			}
			if !tc.before {
				turn()
			}
			h = rebootHub(t, h, mac, busy.SessionID)
			mac.rest(2)
			if !tc.goes {
				waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), a.ThreadID) }, "the words to be given up")
				mac.noMore(2)
				return
			}
			if cmd := mac.dispatched(3); cmd.ThreadID != a.ThreadID || cmd.UserPrompt != "再说说排班的规矩" {
				t.Fatalf("%+v", cmd)
			}
		})
	}
}

// What a scheduled task was to do for a goal is not done once that is closed,
// whether it stands in line by then or only comes due after that.
func TestAScheduledTaskOfAClosedGoalDoesNotRun(t *testing.T) {
	for _, status := range []domain.MissionStatus{domain.MissionCompleted, domain.MissionArchived} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprint(status, restart), func(t *testing.T) {
				t.Parallel()
				h, mac := ownerDesk(t)
				if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
					t.Fatal(err)
				}
				a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
				mac.done(mac.dispatched(1))
				th, err := h.store.GetThread(t.Context(), a.ThreadID)
				if err != nil {
					t.Fatal(err)
				}
				m, _, err := h.store.CreateLinkedMission(t.Context(), domain.Mission{AgentID: th.AgentID, Title: "值班手册"}, "值班手册", nil, nil, "owner", "", a.ThreadID)
				if err != nil {
					t.Fatal(err)
				}
				chat(t, h, "别的事占着", map[string]string{"harness": "cc"})
				busy := mac.dispatched(2)
				task, err := h.store.CreateTrigger(t.Context(), domain.Trigger{MissionID: m.ID, AgentID: th.AgentID, Name: "巡检", Kind: "event", EventTopic: "x", Prompt: "把手册发出去", Tier: "workhorse", CoalesceKey: "手册", Enabled: true})
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := h.FireTriggerByID(t.Context(), task.ID); err != nil {
					t.Fatal(err)
				}
				runs, err := h.store.LiveTurns(t.Context(), "")
				if err != nil || len(runs) != 2 || runs[1].State != "queued" {
					t.Fatalf("not in line: %+v %v", runs, err)
				}
				run := runs[1].Item.ThreadID
				counted := func(want int) {
					t.Helper()
					if tr, err := h.store.GetTrigger(t.Context(), task.ID); err != nil || tr.RunCount != want {
						t.Errorf("it says it ran %d times, want %d (%v)", tr.RunCount, want, err)
					}
				}
				counted(1)
				if err := h.store.UpdateMissionStatus(t.Context(), m.ID, status); err != nil {
					t.Fatal(err)
				}
				if restart {
					h = rebootHub(t, h, mac, busy.SessionID)
				}
				mac.rest(2)
				mac.done(busy)
				waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), run) }, "the run to be settled")
				if v := openThread(t, h, run); v.Thread.Status != "interrupted" || !strings.Contains(v.said(), "「值班手册」已经结束，这一轮没有做") {
					t.Errorf("%s: %s", v.Thread.Status, v.said())
				}
				counted(0)

				before := threadCount(t, h)
				_, waits, err := h.FireTriggerByID(t.Context(), task.ID)
				if waits || err == nil || !strings.Contains(err.Error(), "「值班手册」已经结束，它的定时任务不再执行") {
					t.Errorf("fired after that: %v, waits: %v", err, waits)
				}
				if after := threadCount(t, h); after != before {
					t.Errorf("%d conversations, %d before", after, before)
				}
				counted(0)
				// The owner himself may talk on there.
				if res := tell(t, h, run, "那就这样", nil); res.Queued {
					t.Fatalf("%+v", res)
				}
				if cmd := mac.dispatched(3); cmd.UserPrompt != "那就这样" {
					t.Fatalf("%q reached the device", cmd.UserPrompt)
				}
			})
		}
	}
}

// Nor does it count if the owner stops it while it waits in line.
func TestAScheduledTaskStoppedInLineDoesNotCount(t *testing.T) {
	t.Parallel()
	h, mac := ownerDesk(t)
	if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
		t.Fatal(err)
	}
	a := chat(t, h, "别的事占着", map[string]string{"harness": "cc"})
	busy := mac.dispatched(1)
	th, err := h.store.GetThread(t.Context(), a.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	task, err := h.store.CreateTrigger(t.Context(), domain.Trigger{AgentID: th.AgentID, Name: "巡检", Kind: "event", EventTopic: "x", Prompt: "看一遍值班手册", Tier: "workhorse", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	counts := func(want int) {
		t.Helper()
		if tr, err := h.store.GetTrigger(t.Context(), task.ID); err != nil || tr.RunCount != want {
			t.Errorf("it says it ran %d times, want %d (%v)", tr.RunCount, want, err)
		}
	}
	for ran := range 2 {
		if _, _, err := h.FireTriggerByID(t.Context(), task.ID); err != nil {
			t.Fatal(err)
		}
		counts(ran + 1)
		runs, err := h.store.LiveTurns(t.Context(), "")
		if err != nil || len(runs) != 2 || runs[1].State != "queued" {
			t.Fatalf("not in line: %+v %v", runs, err)
		}
		if ran == 0 {
			mac.done(busy)
			first := mac.dispatched(2) // which stays counted
			mac.done(first)
			settled(t, h, first.ThreadID)
			chat(t, h, "又有别的事占着", map[string]string{"harness": "cc"})
			mac.dispatched(3)
			continue
		}
		run := runs[1].Item.ThreadID
		mustStop(t, h, run, "")
		counts(1)
		// What the owner says there himself is no run.
		if res := tell(t, h, run, "那就明天再看", nil); !res.Queued {
			t.Fatalf("%+v", res)
		}
		mustStop(t, h, run, "")
		counts(1)
		mac.noMore(3)
	}
}

// A scheduled task was at work until the limit of its account. Whoever takes over
// waits in line and never gets to it. The task ran once all the same.
func TestAScheduledTaskCountsAlthoughNobodyFinishesIt(t *testing.T) {
	t.Parallel()
	h, mac := ownerDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
		t.Fatal(err)
	}
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	task, err := h.store.CreateTrigger(t.Context(), domain.Trigger{AgentID: ag.ID, Name: "巡检", Kind: "event", EventTopic: "x", Prompt: "看一遍值班手册", Tier: "workhorse", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.FireTriggerByID(t.Context(), task.ID); err != nil {
		t.Fatal(err)
	}
	run := mac.dispatched(1)
	mac.works(run, "cli-1")
	chat(t, h, "别的事排着", map[string]string{"harness": "cc"}) // gets the free place first
	mac.event(run.SessionID, protocol.EventSessionError, ending(run, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	waitForCondition(t, 3*time.Second, func() bool {
		turns, err := h.store.LiveTurns(t.Context(), run.ThreadID)
		return err == nil && len(turns) == 1 && turns[0].State == "queued" && turns[0].Item.SessionID != run.SessionID
	}, "somebody else to wait in line with it")
	mustStop(t, h, run.ThreadID, "")
	if tr, err := h.store.GetTrigger(t.Context(), task.ID); err != nil || tr.RunCount != 1 {
		t.Errorf("it says it ran %d times (%v)", tr.RunCount, err)
	}
}

// What comes out of a look back is work in the project, wherever it is said, and goes on
// in the same conversation. The look back itself and another one are not.
func TestWorkThatComesOutOfALookBack(t *testing.T) {
	for name, tell := range map[string]sayFunc{"首页": sayOnWeb(viaLocal), "域名": sayOnWeb(viaDomain), "飞书": sayInFeishu, "对话里": func(t *testing.T, h *Hub, in domain.ThreadID, text string) SendResult {
		if in == "" {
			return sayOnWeb(viaDomain)(t, h, "", text)
		}
		last, err := h.store.GetLatestSessionByThread(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		// The page says each time what the conversation runs on.
		return speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": string(in), "node": string(last.NodeID), "harness": string(last.Harness), "cwd": last.CWD}, viaDomain)
	}} {
		t.Run(name, func(t *testing.T) {
			h, mac := hostedDesk(t)
			d := sorted(t, h)
			d.knows(map[string][2]string{"今天做了什么": {decide.Recap}, "昨天呢": {decide.Recap}, "输出顺序那个也改了吧": {decide.Say, "今天做了什么"}, "再加个用例": {decide.Say, "今天做了什么"}})
			asked := tell(t, h, "", "今天做了什么")
			if cmd := mac.rest(1); cmd.CWD != "." || cmd.ObserveRepo != "" {
				t.Fatalf("%+v", cmd)
			}
			if again := tell(t, h, "", "昨天呢"); again.ThreadID != asked.ThreadID {
				t.Fatalf("%+v", again)
			}
			if cmd := mac.rest(2); cmd.CWD != "." || cmd.ObserveRepo != "" {
				t.Fatalf("%+v", cmd)
			}
			in := domain.ThreadID("")
			if name == "对话里" {
				in = asked.ThreadID
			}
			res := tell(t, h, in, "输出顺序那个也改了吧")
			cmd := mac.dispatched(3)
			if res.ThreadID != asked.ThreadID || cmd.CWD != hostedRepo || cmd.ObserveRepo != hostedRepo || !strings.Contains(cmd.LedgerBlock+cmd.UserPrompt, "今天做了什么") {
				t.Fatalf("%+v\n%+v", res, cmd)
			}
			if said := openThread(t, h, asked.ThreadID).said(); !strings.Contains(said, "原因是这件事要到「app」的目录里做") {
				t.Fatal(said)
			}
			mac.answers(cmd, "改好了。")
			if res = tell(t, h, in, "再加个用例"); res.ThreadID != asked.ThreadID {
				t.Fatalf("%+v", res)
			}
			if next := mac.dispatched(4); next.CWD != hostedRepo || next.SessionID != cmd.SessionID {
				t.Fatalf("%+v", next)
			}
		})
	}
}

func TestWorkOutOfALookBackGoesToTheProjectsDevice(t *testing.T) {
	h, mac := hostedDesk(t)
	far := newStopDevice(t, h, "macbook-pro")
	sorted(t, h).says(decide.Recap, "", 0.99)
	asked := atHome(t, h, "今天做了什么", map[string]string{"node": string(far.id)})
	far.rest(1)
	chat(t, h, "那个也改了吧", map[string]string{"thread_id": string(asked.ThreadID), "node": string(far.id), "harness": "cc", "cwd": "."})
	if cmd := mac.dispatched(1); cmd.CWD != hostedRepo || cmd.ObserveRepo != hostedRepo {
		t.Fatalf("%+v", cmd)
	}
}
