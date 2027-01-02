package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// deskRig is a Hub whose front desk is in use, with one device.
type deskRig struct {
	*testing.T
	h    *Hub
	mac  *stopDevice
	desk domain.ThreadID
}

func newDeskRig(t *testing.T, runs ...domain.HarnessKind) *deskRig {
	t.Helper()
	h := newTestHub(t)
	r := &deskRig{T: t, h: h}
	r.mac = newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) { d.runs = runs })
	if w := webCall(t, h, "PUT", "/api/v1/desk", map[string]any{"on": true}, viaLocal); w.Code != 200 {
		t.Fatalf("switch it on: %d %s", w.Code, w.Body)
	}
	return r
}

// says is what the owner says on the home page, pointing nowhere.
func (r *deskRig) says(words string, more map[string]any) SendResult {
	r.Helper()
	body := map[string]any{"prompt": words, "tier": "workhorse", "external_msg_id": "web_" + domain.NewID("n")}
	for k, v := range more {
		body[k] = v
	}
	w := webCall(r.T, r.h, "POST", "/api/v1/intake/send", body, viaLocal)
	var res SendResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		r.Fatalf("%v: %d %s", body, w.Code, w.Body)
	}
	if r.desk == "" {
		r.desk = res.ThreadID
	}
	return res
}

// turns are those of one conversation that the device was sent.
func (r *deskRig) turns(tid domain.ThreadID) []protocol.DispatchCommandParams {
	return slices.DeleteFunc(r.mac.begun(), func(p protocol.DispatchCommandParams) bool { return p.ThreadID != tid })
}

// work is the n-th turn of a conversation, once the device has it. What begins a
// conversation comes back before the device has been told.
func (r *deskRig) work(tid domain.ThreadID, n int) protocol.DispatchCommandParams {
	r.Helper()
	waitForCondition(r.T, 30*time.Second, func() bool { return len(r.turns(tid)) >= n }, fmt.Sprintf("turn %d of %s", n, tid))
	return r.turns(tid)[n-1]
}

func (r *deskRig) turn(n int) protocol.DispatchCommandParams {
	r.Helper()
	waitForCondition(r.T, 30*time.Second, func() bool { return len(r.turns(r.desk)) >= n }, fmt.Sprintf("turn %d of the desk", n))
	cmd := r.turns(r.desk)[n-1]
	if !cmd.Desk {
		r.Fatal("the desk has none of its tools")
	}
	return cmd
}

func (r *deskRig) quiet(n int) {
	r.Helper()
	time.Sleep(400 * time.Millisecond)
	tendDesk(r.Context(), r.h)
	if got := len(r.turns(r.desk)); got != n {
		r.Fatalf("the desk had %d turns, want %d: %s", got, n, r.turns(r.desk)[got-1].LedgerBlock)
	}
}

// uses is a tool call of a model.
func (r *deskRig) uses(cmd protocol.DispatchCommandParams, tool string, args any) (map[string]any, string) {
	r.Helper()
	raw, _ := json.Marshal(args)
	res := r.h.gateway.Handle(r.Context(), protocol.MCPProxyRequest{SessionID: cmd.SessionID, NodeID: r.mac.id, ToolName: tool, Arguments: raw})
	var out map[string]any
	_ = json.Unmarshal(res.Result, &out)
	return out, res.Reason
}

func (r *deskRig) starts(cmd protocol.DispatchCommandParams, event string, part int, what string) domain.ThreadID {
	r.Helper()
	out, why := r.uses(cmd, protocol.DeskStartTool, map[string]any{"event_id": event, "part": part, "title": what, "task": what, "done_when": what + "写好了"})
	id, _ := out["thread_id"].(string)
	if id == "" {
		r.Fatalf("%s was not begun: %s", what, why)
	}
	return domain.ThreadID(id)
}

func (r *deskRig) settles(cmd protocol.DispatchCommandParams, as, note string, events ...string) {
	r.Helper()
	var items []map[string]any
	for _, id := range events {
		items = append(items, map[string]any{"event_id": id, "as": as, "note": note})
	}
	out, why := r.uses(cmd, protocol.DeskSettleTool, map[string]any{"items": items})
	raw, _ := json.Marshal(out)
	if why != "" || strings.Contains(string(raw), `"error"`) {
		r.Fatalf("settle %v: %s %s", events, why, raw)
	}
}

func (r *deskRig) ends(cmd protocol.DispatchCommandParams, answer string) {
	r.Helper()
	r.mac.ran(cmd, answer)
}

func (r *deskRig) told(cmd protocol.DispatchCommandParams, want ...string) {
	r.Helper()
	for _, s := range want {
		if !strings.Contains(cmd.LedgerBlock, s) {
			r.Fatalf("not told %q:\n%s", s, cmd.LedgerBlock)
		}
	}
}

func (r *deskRig) state(id string) store.DeskState {
	r.Helper()
	e, err := r.h.store.DeskEventBy(r.Context(), id)
	if err != nil {
		r.Fatal(err)
	}
	return e.State
}

var eventID = regexp.MustCompile(`evt_\w+`)

// eventAbout is the number under which a turn hears of something.
func eventAbout(t *testing.T, cmd protocol.DispatchCommandParams, about string) string {
	t.Helper()
	for _, row := range strings.Split(cmd.LedgerBlock, "\n- ")[1:] {
		if strings.Contains(row, about) {
			if id := eventID.FindString(row); id != "" {
				return id
			}
		}
	}
	t.Fatalf("nothing about %q in\n%s", about, cmd.LedgerBlock)
	return ""
}

// One sentence with three things in it begins three conversations, and the desk hears of
// the end of each.
func TestDeskHandsOutThreeThingsAndHearsOfEach(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex, domain.HarnessCC)
	res := r.says("这三件分别做掉，做完告诉我：手册、账单、海报", nil)
	first := r.turn(1)
	daily := primaryTier(r.h.GetModelTiers(t.Context())).Candidates[0]
	if first.Harness != daily.Harness || first.Model != daily.Model || first.Effort != daily.Effort {
		t.Fatalf("%s %s sits at the desk", first.Harness, first.Effort)
	}
	r.told(first, "你是本人的总台", "就是这一轮的这句")
	said := eventAbout(t, first, "这三件")
	var tasks []domain.ThreadID
	for i, what := range []string{"写手册", "对账单", "画海报"} {
		tasks = append(tasks, r.starts(first, said, i+1, what))
	}
	if again := r.starts(first, said, 2, "再说一遍对账单"); again != tasks[1] {
		t.Fatal("the same piece of work was handed out twice")
	}
	r.settles(first, "todo", "派了三件，等结果", said)
	r.ends(first, "已经分成三件派出去了")
	r.quiet(1)
	for i, tid := range tasks {
		cmd := r.work(tid, 1)
		if cmd.Desk || !strings.Contains(cmd.UserPrompt, "这三件分别做掉") {
			t.Fatalf("a task was told %q, with the tools of the desk %v", cmd.UserPrompt, cmd.Desk)
		}
		if from, err := r.h.store.Origins(t.Context(), []domain.ThreadID{tid}); err != nil || from[tid] != store.ByOwner {
			t.Fatalf("it counts as part of another matter: %+v %v", from, err)
		}
		if cmd.PermissionMode != first.PermissionMode {
			t.Fatalf("it works with %s", cmd.PermissionMode)
		}
		r.ends(cmd, fmt.Sprintf("第 %d 件的结论", i+1))
		next := r.turn(i + 2)
		r.told(next, "派出的任务做完了", fmt.Sprintf("第 %d 件的结论", i+1))
		if strings.Contains(next.LedgerBlock, "你是本人的总台") {
			t.Fatal("told once more what it is there for")
		}
		r.settles(next, "done", "", eventAbout(t, next, "做完了"))
		if i == 2 {
			r.settles(next, "done", "", said)
		}
		r.ends(next, fmt.Sprintf("第 %d 件做完了", i+1))
	}
	r.quiet(4)
	page := openThread(t, r.h, res.ThreadID).said()
	for i := range 3 {
		if !strings.Contains(page, fmt.Sprintf("assistant: 第 %d 件做完了", i+1)) {
			t.Fatalf("the desk did not report %d:\n%s", i+1, page)
		}
	}
	// What he says next goes to the same conversation, also at the domain.
	if next := r.says("还有别的吗", nil); next.ThreadID != res.ThreadID {
		t.Fatal("the desk is another conversation now")
	}
}

// What comes close together goes into one turn.
// 返工发回原来那条对话做，做完总台照样听得到；每一轮都带着“动手的事派出去”这条。
func TestDeskHearsOfWhatItSentBack(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex, domain.HarnessCC)
	r.says("把手册写掉", nil)
	first := r.turn(1)
	said := eventAbout(t, first, "手册")
	task := r.starts(first, said, 1, "写手册")
	r.settles(first, "done", "", said)
	r.ends(first, "派出去了")
	r.ends(r.work(task, 1), "初稿")
	heard := r.turn(2)
	r.told(heard, "初稿", "不重做、不整套重跑")
	desk, err := r.h.store.GetSession(t.Context(), heard.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	at, err := r.h.store.GetLatestSessionByThread(t.Context(), task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.h.gateway.sender()(t.Context(), desk, at.ID, "补上目录", false); err != nil {
		t.Fatal(err)
	}
	again := r.work(task, 2)
	r.settles(heard, "done", "", eventAbout(t, heard, "做完了"))
	r.ends(heard, "发回去补了")
	r.ends(again, "目录补上了")
	r.told(r.turn(3), "派出的任务做完了", "目录补上了")
}

func TestDeskHearsOfSeveralAtOnce(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r.says("手册和账单都弄一下", nil)
	first := r.turn(1)
	said := eventAbout(t, first, "手册和账单")
	a, b := r.starts(first, said, 1, "写手册"), r.starts(first, said, 2, "对账单")
	r.ends(r.work(a, 1), "手册好了")
	r.ends(r.work(b, 1), "账单好了")
	r.settles(first, "done", "", said)
	r.ends(first, "派了")
	next := r.turn(2)
	r.told(next, "这一轮有 2 件", "手册好了", "账单好了", "每一件的结果都写进最后一条")
	r.settles(next, "done", "", eventAbout(t, next, "手册好了"), eventAbout(t, next, "账单好了"))
	r.ends(next, "都好了")
	r.quiet(2)
	// What was handed out has no row of its own there, so what the desk says of it is the
	// only place where he reads how it went. This still holds after the desk changes hands.
	if !strings.Contains(openThread(t, r.h, r.desk).said(), "都好了") {
		t.Fatal("lost the inbox reply in the original conversation")
	}
	check := func() {
		t.Helper()
		rows := timelineOf(t, r.h, "").Rows
		if len(rows) != 3 || rows[0].Text != "手册和账单都弄一下" || rows[1].Text != "派了" || rows[2].Text != "都好了" || rows[2].AtDesk || rows[2].Matter != nil {
			t.Fatalf("what the desk said of the work: %s", reads(rows))
		}
	}
	check()
	if err := leaveSeat(t.Context(), r.h, r.desk); err != nil {
		t.Fatal(err)
	}
	check()
}

// Even an explicit request for steer never implicitly authorizes a stop.
func TestCuttingInAtTheDesk(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCC)
	r.says("把上周的会议纪要逐条整理好", nil)
	first := r.turn(1)
	r.mac.begins(first)
	got := r.says("先告诉我明天几点出发", map[string]any{"urgent": true})
	if !got.Held || got.StatusText != noCutIn || r.mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatalf("urgent: %+v", got)
	}
	r.settles(first, "done", "", eventAbout(t, first, "会议纪要"))
	r.ends(first, "纪要整理好了")
	next := r.turn(2)
	r.told(next, "先告诉我明天几点出发")
	if r.mac.count(protocol.MethodInterruptTurn) != 0 || r.mac.count(protocol.MethodSteerTurn) != 0 {
		t.Fatal("a turn was interrupted")
	}
}

// An executor that hears what is said while it works is not stopped for it.
func TestCuttingInWithoutAStop(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("把上周的会议纪要逐条整理好", nil)
	first := r.turn(1)
	r.mac.begins(first)
	r.says("先告诉我明天几点出发", map[string]any{"urgent": true})
	var p protocol.SteerTurnParams
	r.mac.wait(protocol.MethodSteerTurn, 1, &p)
	urgent := eventID.FindString(p.Prompt)
	if !strings.Contains(p.Prompt, "插队") || urgent == "" || r.mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatalf("it heard %q", p.Prompt)
	}
	r.settles(first, "done", "", urgent)
	r.ends(first, "八点出发")
	r.told(r.turn(2), "会议纪要", "送来过")
}

// A new session knows what is not done yet.
func TestDeskGoesOnInANewSession(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("手册写完再对账单", nil)
	first := r.turn(1)
	said := eventAbout(t, first, "手册")
	r.starts(first, said, 1, "写手册")
	r.settles(first, "todo", "手册派出去了，账单还没开始", said)
	r.uses(first, protocol.DeskNoteTool, map[string]any{"text": "下一步对账单"})
	r.ends(first, "先写手册")
	tell(t, r.h, r.desk, "现在到哪了", map[string]any{"force_new_session": true})
	next := r.turn(2)
	if next.SessionID == first.SessionID || next.ResumeRef != "" {
		t.Fatal("it is the same session")
	}
	r.told(next, "你是本人的总台", said, "手册派出去了，账单还没开始", "派出去还在做的 1 件", "写手册", "下一步对账单", "现在到哪了")
}

// The end of a piece of work that nobody heard of yet outlasts a restart of Alex.
func TestDeskHearsAfterARestart(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("写手册", nil)
	first := r.turn(1)
	said := eventAbout(t, first, "写手册")
	task := r.starts(first, said, 1, "写手册")
	r.settles(first, "done", "", said)
	r.mac.begins(first)
	r.ends(r.work(task, 1), "手册在 docs 里")
	deskNews(t.Context(), r.h, r.desk) // it is written down, and the desk is still busy
	r.mac.drop()
	r.h = restarted(t, r.h)
	r.mac.serve(r.h)
	r.mac.connect(first.SessionID)
	r.ends(first, "派了")
	next := r.turn(2)
	r.told(next, "派出的任务做完了", "手册在 docs 里")
	r.settles(next, "done", "", eventAbout(t, next, "手册在 docs 里"))
	r.ends(next, "手册好了")
	r.quiet(2)
}

// Work that failed comes back, and can be handed out once more under what told of it.
func TestDeskHandsOutAgainWhatFailed(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("写手册", nil)
	first := r.turn(1)
	said := eventAbout(t, first, "写手册")
	task := r.starts(first, said, 1, "写手册")
	r.settles(first, "todo", "等手册", said)
	r.ends(first, "派了")
	r.mac.fails(r.work(task, 1), domain.ErrProtocol, "stream closed")
	next := r.turn(2)
	r.told(next, "派出的任务没做成", "没做完")
	failed := eventAbout(t, next, "没做成")
	again := r.starts(next, failed, 1, "写手册")
	if again == task || !strings.Contains(r.work(again, 1).UserPrompt, "本人的原话（里面别的事不归你）：「写手册」") {
		t.Fatalf("handed out again as %s: %s", again, r.work(again, 1).UserPrompt)
	}
	r.settles(next, "done", "", failed)
	r.ends(next, "手册那条断了，重派了一次")
	r.quiet(2) // the first event is put off, but there is work under way for it
	if got := deskRows(t, r.h); len(got) != 1 || got[0].State != resultDoing || got[0].Thread != again {
		t.Fatalf("retry: %+v", got)
	}
	r.ends(r.work(again, 1), "手册好了")
	if got := deskRows(t, r.h); len(got) != 1 || got[0].State != "replied" {
		t.Fatalf("stale failure after retry: %+v", got)
	}
}

// What the model says nothing about is brought up once more, and then the owner sees it.
func TestOwnerSeesWhatTheDeskLeftLying(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("查一下发票抬头", nil)
	first := r.turn(1)
	said := eventAbout(t, first, "发票抬头")
	r.ends(first, "好的")
	next := r.turn(2)
	r.told(next, said, "送来过")
	r.ends(next, "好的")
	waitForCondition(t, 30*time.Second, func() bool { return r.state(said) == store.DeskUnhandled }, "the desk to give it up")
	r.quiet(2)
	if page := openThread(t, r.h, r.desk).said(); !strings.Contains(page, "这几件我没处理") || !strings.Contains(page, "发票抬头") {
		t.Fatalf("the page reads\n%s", page)
	}
	w := webCall(t, r.h, "GET", "/api/v1/desk", nil, viaLocal)
	var view deskView
	if json.Unmarshal(w.Body.Bytes(), &view) != nil || len(view.Items) != 1 || view.Items[0].ID != said || !strings.Contains(view.Items[0].Line, "发票抬头") {
		t.Fatalf("the list reads %s", w.Body)
	}
	if w := webCall(t, r.h, "DELETE", "/api/v1/desk/events/"+said, nil, viaLocal); w.Code != 200 || r.state(said) != store.DeskDismissed {
		t.Fatalf("take it away: %d %s", w.Code, w.Body)
	}
}

// What was put off gets two more turns once the inbox is empty, and then waits for him.
func TestDeskIsWokenTwiceForWhatItPutOff(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("整理发票", nil)
	first := r.turn(1)
	said := eventAbout(t, first, "整理发票")
	r.settles(first, "todo", "还差三张", said)
	r.ends(first, "先放着")
	for n := 2; n <= 3; n++ {
		next := r.turn(n)
		r.told(next, "放着没做完的", said, "差三张")
		r.settles(next, "todo", "还是差三张", said)
		r.ends(next, "还是差三张")
	}
	waitForCondition(t, 30*time.Second, func() bool { return r.state(said) == store.DeskWaiting }, "the desk to leave it to him")
	r.quiet(3)
	if page := openThread(t, r.h, r.desk).said(); !strings.Contains(page, "没有进展") {
		t.Fatalf("the page reads\n%s", page)
	}
}

// Where he points, a new conversation he asks for and a device that is too old go past the
// desk. It is told only of the second.
func TestWhatGoesPastTheDesk(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("你好", nil)
	first := r.turn(1)
	r.settles(first, "done", "", eventAbout(t, first, "你好"))
	r.ends(first, "你好")
	apart := r.says("单独写一份周报", map[string]any{"force_new_session": true})
	if apart.ThreadID == r.desk {
		t.Fatal("it went to the desk")
	}
	r.ends(r.work(apart.ThreadID, 1), "周报好了")
	if to := r.says("接着写", map[string]any{"thread_id": apart.ThreadID}); to.ThreadID != apart.ThreadID {
		t.Fatal("the open conversation did not get it")
	}
	if out, why := r.uses(r.work(apart.ThreadID, 2), protocol.DeskInboxTool, map[string]any{}); why == "" {
		t.Fatalf("another conversation read the inbox: %v", out)
	}
	r.quiet(1) // that alone is no reason to wake it
	r.says("我刚才另开了什么", nil)
	r.told(r.turn(2), "本人自己另开了一条对话", "单独写一份周报")

	if w := webCall(t, r.h, "PUT", "/api/v1/desk", map[string]any{"on": false}, viaLocal); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if off := r.says("关掉以后说的话", nil); off.ThreadID == r.desk {
		t.Fatal("it still goes to the desk")
	}
}

func TestDeskNeedsADeviceThatKnowsIt(t *testing.T) {
	h := newTestHub(t)
	old := newStopDevice(t, h, "old", func(d *stopDevice, _ *domain.Node) { d.old, d.runs = true, []domain.HarnessKind{domain.HarnessCodex} })
	r := &deskRig{T: t, h: h, mac: old}
	if w := webCall(t, h, "PUT", "/api/v1/desk", map[string]any{"on": true}, viaLocal); w.Code != 200 {
		t.Fatal(w.Body)
	}
	r.says("写手册", nil)
	if cmd := old.dispatched(1); cmd.Desk || strings.Contains(cmd.LedgerBlock, "总台") {
		t.Fatalf("an old device was sent %+v", cmd)
	}
	if d := readDesk(t.Context(), h); d.Thread != "" {
		t.Fatal("a desk was set up that nobody can sit at")
	}
}

// What he had put off at the desk is in its inbox when the time has come, whether it goes
// on there or is only said.
func TestDeskHearsThatATimeHasCome(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("一分钟后再看一眼构建", nil)
	first := r.turn(1)
	r.mac.begins(first)
	asks(t, r.h, first, map[string]any{"action": "wait", "until": "time", "seconds": 60, "then": "再看一眼构建"})
	r.settles(first, "done", "", eventAbout(t, first, "再看一眼"))
	r.ends(first, "好的。")
	r.quiet(1)
	r.h.SetClock(func() time.Time { return time.Now().Add(61 * time.Second) })
	r.h.TickTriggers(t.Context())
	r.h.tickControls(t.Context())
	r.h.drainPendingMissions(t.Context())
	next := r.turn(2)
	r.told(next, "到点的", "再看一眼构建")
	due := eventAbout(t, next, "到点的")
	r.settles(next, "done", "", due)
	r.ends(next, "构建过了")
	r.quiet(2)
	th, err := r.h.store.GetThread(t.Context(), r.desk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.h.store.AppendMessage(t.Context(), domain.Message{ID: "news-1", ChatID: th.ChatID, ThreadID: th.ID, SenderType: "system", SenderID: store.NewsSender, Direction: "internal", Content: "「早报」的结果：一切正常"}); err != nil {
		t.Fatal(err)
	}
	tendDesk(t.Context(), r.h)
	last := r.turn(3)
	r.told(last, "早报", "一切正常")
	r.settles(last, "done", "", eventAbout(t, last, "早报"))
	r.ends(last, "早报没有要办的")
	r.quiet(3)

	// A reminder he has read already takes no turn of the model.
	r.says("一分钟后提醒我喝水", nil)
	cmd := r.turn(4)
	r.mac.begins(cmd)
	asks(t, r.h, cmd, map[string]any{"action": "schedule", "what": "remind", "seconds": 60, "then": "喝水"})
	r.settles(cmd, "done", "", eventAbout(t, cmd, "提醒我喝水"))
	r.ends(cmd, "好的。")
	r.h.SetClock(func() time.Time { return time.Now().Add(3 * time.Minute) })
	r.h.TickTriggers(t.Context())
	waitForCondition(t, 30*time.Second, func() bool { return strings.Contains(openThread(t, r.h, r.desk).said(), "提醒你：喝水") }, "the reminder")
	r.quiet(4)
	r.says("刚才提醒了吗", nil)
	r.told(r.turn(5), "提醒到点了", "不要再说一遍")
}

// Work that stops for him is told of once for each question. After he has stopped the desk
// himself, nothing begins there until he or the work says something new.
func TestDeskHearsThatWorkAsksHimAndRestsAfterAStop(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("发一版", nil)
	first := r.turn(1)
	said := eventAbout(t, first, "发一版")
	task := r.starts(first, said, 1, "发一版")
	r.mac.begins(first)
	pressStop(t, r.h, r.desk)
	r.mac.killed(first)
	r.quiet(1)
	if r.state(said) != store.DeskOpen {
		t.Fatal("what it was at is gone")
	}
	work := r.work(task, 1)
	r.mac.begins(work)
	r.mac.event(work.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "kind": "tool_perm", "payload": `{"kind":"command","command":"git push"}`})
	tendDesk(t.Context(), r.h)
	next := r.turn(2)
	r.told(next, "派出的任务在等本人", "等你批准", said)
	out, _ := r.uses(next, protocol.DeskTaskTool, map[string]any{"thread_id": task})
	if out["state"] != "在等本人" || out["waits_for_him"] != true {
		t.Fatalf("the task reads %v", out)
	}
	r.settles(next, "waiting", "等本人批准推送", eventAbout(t, next, "在等本人"), said)
	r.ends(next, "发版在等你批准")
	r.quiet(2)
}

// What the desk hands out has no more room than the sentence it is for, the turn that
// hands it out and what the settings allow by then. What Alex begins there by itself goes
// by the conversation. No program gets to the desk or switches it on.
func TestDeskKeepsToTheTiers(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCC)
	setTier := func(tier domain.PermissionMode) {
		t.Helper()
		cfg := r.h.GetRuntimeConfig(t.Context())
		cfg.DefaultPermission = string(tier)
		if _, err := r.h.UpdateRuntimeConfig(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
	}
	setTier(domain.PermAuto)
	n := 0
	turn := func() protocol.DispatchCommandParams {
		n++
		cmd := r.turn(n)
		r.mac.begins(cmd)
		return cmd
	}
	for _, picked := range []domain.PermissionMode{"", domain.PermDefault, domain.PermAuto} {
		more := map[string]any{}
		if picked != "" {
			more["permission_mode"] = picked
		}
		words := "写第 " + string(picked) + " 份手册"
		r.says(words, more)
		cmd, want := turn(), domain.PermAuto
		if picked == domain.PermDefault {
			want = picked
		}
		said := eventAbout(t, cmd, "就是这一轮的这句")
		task := r.work(r.starts(cmd, said, 1, "写手册"+string(picked)), 1)
		if cmd.PermissionMode != want || task.PermissionMode != want {
			t.Fatalf("picked %q: the desk works with %s and the task with %s", picked, cmd.PermissionMode, task.PermissionMode)
		}
		r.settles(cmd, "todo", "等结果", said)
		r.ends(cmd, "派了")
		r.ends(task, "好了")
		news := turn()
		if news.PermissionMode != domain.PermAuto {
			t.Fatalf("the desk was woken with %s", news.PermissionMode)
		}
		if picked == domain.PermAuto { // he allows less by now
			setTier(domain.PermDefault)
			again := r.work(r.starts(news, eventAbout(t, news, "做完了"), 1, "再核对一遍"), 1)
			if again.PermissionMode != domain.PermDefault {
				t.Fatalf("handed out later with %s", again.PermissionMode)
			}
		}
		r.settles(news, "done", "", eventAbout(t, news, "做完了"), said)
		r.ends(news, "好了")
	}

	program := func(req *http.Request) {
		req.Header.Del("X-Alex-Web")
		req.Header.Del("Origin")
		req.Header.Del("Sec-Fetch-Site")
	}
	if w := webCall(t, r.h, "PUT", "/api/v1/desk", map[string]any{"on": false}, program); w.Code == 200 || !readDesk(t.Context(), r.h).On {
		t.Fatalf("a program switched it off: %d", w.Code)
	}
	var res SendResult
	w := webCall(t, r.h, "POST", "/api/v1/intake/send", map[string]any{"prompt": "程序说的话"}, program)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.ThreadID == r.desk {
		t.Fatalf("a program spoke to the desk: %d %s", w.Code, w.Body)
	}
	last, err := r.h.store.GetLatestSessionByThread(t.Context(), r.desk)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.h.store.SetSystemState(t.Context(), tierKey(r.desk), string(domain.PermPlan))
	r.says("只看不动手", nil)
	if cmd := turn(); cmd.PermissionMode != domain.PermPlan {
		t.Fatalf("it works with %s", cmd.PermissionMode)
	} else if out, _ := r.uses(cmd, protocol.DeskStartTool, map[string]any{"event_id": eventAbout(t, cmd, "这一轮的这句"), "part": 1, "title": "动手", "task": "动手", "done_when": "动了"}); out["thread_id"] != nil {
		t.Fatalf("a turn that only reads handed out work in %s: %v", last.ID, out)
	}
}

// openQuestion is what the desk asks him right now.
func (r *deskRig) openQuestion() store.Choice {
	r.Helper()
	c, err := openChoice(r.Context(), r.h, r.desk)
	if err != nil {
		r.Fatalf("nothing is asked: %v", err)
	}
	return c
}

func (r *deskRig) picks(c store.Choice, name string) {
	r.Helper()
	i := slices.IndexFunc(c.Options, func(o store.ChoiceOption) bool { return o.Name == name })
	if i < 0 {
		r.Fatalf("no button says %q: %+v", name, c.Options)
	}
	if w := webCall(r.T, r.h, "POST", "/api/v1/choices/"+c.ID+"/pick", map[string]any{"option": i}, viaLocal); w.Code != 200 {
		r.Fatalf("pick: %d %s", w.Code, w.Body)
	}
}

// threeAtWork has the desk hand out three things, which all run.
func (r *deskRig) threeAtWork() (said string, tasks []protocol.DispatchCommandParams) {
	r.Helper()
	r.says("手册、账单、海报分别做掉", nil)
	first := r.turn(1)
	said = eventAbout(r.T, first, "手册、账单、海报")
	for i, what := range []string{"写手册", "对账单", "画海报"} {
		task := r.work(r.starts(first, said, i+1, what), 1)
		r.mac.begins(task)
		tasks = append(tasks, task)
	}
	r.settles(first, "todo", "派了三件", said)
	r.ends(first, "派了")
	return said, tasks
}

// Of three things the one he means is stopped, and only once he has pressed the button.
// The desk hears what came of it, and is not told that the work failed.
func TestDeskStopsTheOneHeConfirms(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	_, tasks := r.threeAtWork()
	r.says("第二件不做了，停掉", nil)
	next := r.turn(2)
	r.mac.begins(next)
	words := eventAbout(t, next, "第二件不做了")
	out, why := r.uses(next, protocol.DeskStopTool, map[string]any{"thread_ids": []domain.ThreadID{tasks[1].ThreadID}})
	if out["status"] != "asked" {
		t.Fatalf("%v %s", out, why)
	}
	r.settles(next, "waiting", "等他点", words)
	r.ends(next, "请点一下确认")
	c := r.openQuestion()
	if !strings.Contains(c.Question, "《对账单》") || len(c.Options) != 2 || c.Recommended >= 0 {
		t.Fatalf("asked %+v", c)
	}
	r.quiet(2)
	if n := r.mac.count(protocol.MethodInterruptTurn); n != 0 {
		t.Fatalf("%d were stopped before he pressed", n)
	}
	r.picks(c, "停掉《对账单》")
	if p := r.mac.stopped(1); p.SessionID != tasks[1].SessionID {
		t.Fatalf("stopped %s", p.SessionID)
	}
	r.mac.killed(tasks[1])
	told := r.turn(3)
	if !strings.Contains(told.UserPrompt, "Alex 已经照办：《对账单》") || strings.Contains(told.UserPrompt, "这是在选做法") {
		t.Fatalf("the desk heard %q", told.UserPrompt)
	}
	r.settles(told, "done", "", eventAbout(t, told, "停掉《对账单》"), words)
	r.ends(told, "账单那件停了，另外两件照常")
	r.quiet(3) // that it was stopped is no news to wake the desk for
	if n := r.mac.count(protocol.MethodInterruptTurn); n != 1 {
		t.Fatalf("%d were stopped", n)
	}
	for _, i := range []int{0, 2} {
		if live, err := r.h.store.LiveTurns(t.Context(), tasks[i].ThreadID); err != nil || len(live) != 1 || live[0].Item.StopAt != nil {
			t.Fatalf("task %d does not go on: %+v %v", i+1, live, err)
		}
	}
	r.ends(tasks[0], "手册好了")
	last := r.turn(4)
	r.told(last, "手册好了", "本人让这件停下了", "不要重派")
}

// Unsure which he means, the desk lists them. He can leave all of it as it is.
func TestDeskListsWhatHeMayMean(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	_, tasks := r.threeAtWork()
	r.says("那个停了吧", nil)
	next := r.turn(2)
	r.mac.begins(next)
	ask := func(args map[string]any) (map[string]any, string) { return r.uses(next, protocol.DeskStopTool, args) }
	if out, why := ask(map[string]any{"thread_ids": []domain.ThreadID{r.desk}}); why == "" {
		t.Fatalf("it would stop itself: %v", out)
	}
	if out, why := ask(map[string]any{"thread_ids": []domain.ThreadID{tasks[2].ThreadID, tasks[0].ThreadID}, "together": true}); why != "" || len(r.openQuestion().Options) != 2 || r.openQuestion().Options[0].Name != "2 件都停" {
		t.Fatalf("both at once: %v %s", out, why)
	}
	if out, why := ask(map[string]any{"thread_ids": []domain.ThreadID{tasks[2].ThreadID, tasks[0].ThreadID}}); why != "" {
		t.Fatalf("%v %s", out, why)
	}
	c := r.openQuestion()
	if len(c.Options) != 3 || c.Options[0].Name != "停掉《画海报》" || c.Options[1].Name != "停掉《写手册》" || c.Options[2].Name != "先不停" {
		t.Fatalf("listed %+v", c.Options)
	}
	r.picks(c, "先不停")
	r.settles(next, "done", "", eventAbout(t, next, "那个停了吧"))
	r.ends(next, "好")
	if n := r.mac.count(protocol.MethodInterruptTurn); n != 0 {
		t.Fatalf("%d were stopped", n)
	}
}

// A button that he presses late stops what it was about and nothing that he had begun there
// since. Work of others is not on it, and no other question can carry a stop.
func TestALateConfirmationStopsNothingElse(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	_, tasks := r.threeAtWork()
	r.says("停掉手册", nil)
	next := r.turn(2)
	r.mac.begins(next)
	if _, why := r.uses(next, protocol.DeskStopTool, map[string]any{"thread_ids": []domain.ThreadID{tasks[0].ThreadID}}); why != "" {
		t.Fatal(why)
	}
	c := r.openQuestion()
	r.ends(tasks[0], "手册好了")
	tell(t, r.h, tasks[0].ThreadID, "再加一页目录", nil)
	waitForCondition(t, 30*time.Second, func() bool { return len(r.turns(tasks[0].ThreadID)) == 2 }, "his own words to begin a turn")
	r.picks(c, "停掉《写手册》")
	time.Sleep(200 * time.Millisecond)
	if n := r.mac.count(protocol.MethodInterruptTurn); n != 0 {
		t.Fatal("what he asked for since was stopped")
	}

	raw := `{"question":"先发哪版？","options":[{"name":"甲","result":"今天","stops":"` + string(tasks[1].ThreadID) + `:x"},{"name":"乙","result":"明天"}]}`
	made, err := readChoice(json.RawMessage(raw))
	if err != nil || made.Options[0].Stops != "" {
		t.Fatalf("a model put a stop behind its own question: %+v %v", made, err)
	}
	w := webCall(t, r.h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "别人的活"}, func(req *http.Request) {
		req.Header.Del("X-Alex-Web")
		req.Header.Del("Origin")
		req.Header.Del("Sec-Fetch-Site")
	})
	var theirs SendResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &theirs) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if err := r.h.store.MarkSaidBy(t.Context(), r.message(theirs.ThreadID), "principal:ops"); err != nil {
		t.Fatal(err)
	}
	if out, why := r.uses(next, protocol.DeskStopTool, map[string]any{"thread_ids": []domain.ThreadID{theirs.ThreadID}}); !strings.Contains(why, "不是本人的任务") {
		t.Fatalf("work of others: %v %s", out, why)
	}
}

func (r *deskRig) message(tid domain.ThreadID) domain.MessageID {
	r.Helper()
	list, err := r.h.store.ListMessages(r.Context(), tid, 1)
	if err != nil || len(list) == 0 {
		r.Fatal(err)
	}
	return list[0].ID
}
