package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// stop is the owner pressing the stop button on the page.
func (r *approvalRig) stop() {
	r.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/threads/"+string(r.th.ID)+"/interrupt", strings.NewReader("{}"))
	req.RemoteAddr = "127.0.0.1:9000"
	w := httptest.NewRecorder()
	r.h.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		r.Fatalf("stop: %d %s", w.Code, w.Body)
	}
}

func (r *approvalRig) fillSlots() {
	r.Helper()
	r.h.slots.cap = 2
	for _, other := range []domain.SessionID{"ses_a", "ses_b"} {
		if ok, _ := r.h.slots.TryAcquire(QueuedTurn{NodeID: r.sess.NodeID, SessionID: other, ThreadID: "thr_other"}); !ok {
			r.Fatal("slot not free")
		}
	}
}

func (r *approvalRig) freeSlot() {
	r.Helper()
	for _, next := range r.h.slots.Complete(r.sess.NodeID, "ses_a") {
		r.h.dispatchPromoted(r.Context(), next)
	}
}

// From the moment the owner stops a turn, nothing it asked for may be done.
func TestStopVoidsWhatTheTurnAsked(t *testing.T) {
	for _, away := range []bool{false, true} {
		r := newApprovalRig(t)
		d := r.connect(r.sess.ID)
		id := r.ask("apr_stop")
		if away {
			d.leave()
		}
		r.stop()
		if got := r.approval(id).Status; got != domain.ApprovalExpired || r.waiting() != 0 {
			t.Errorf("away %v: the request is still %s after the stop", away, got)
		}
		r.wantSaid("等你批准的「git push origin main」没有执行")
		if code, body := r.click(id, true); code != http.StatusGone || !strings.Contains(body, "已经停止") || !strings.Contains(body, "没有执行") {
			t.Errorf("away %v: approving after the stop: %d %s", away, code, body)
		}
		// Raised before the stop got there, so it arrives after it.
		r.event(protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_late", "payload": `{"command":"rm -rf build"}`})
		if r.waiting() != 0 {
			t.Errorf("away %v: a stopped turn asks the owner once more", away)
		}
		if away {
			d = r.connect(r.sess.ID)
		}
		if got := d.decisions(); len(got) != 0 {
			t.Errorf("away %v: the device heard %+v", away, got)
		}
	}
}

func TestStopTakesBackAnApprovalOnItsWay(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	id := r.ask("apr_early")
	d.leave()
	if code, body := r.click(id, true); code != http.StatusOK {
		t.Fatalf("approve: %d %s", code, body)
	}
	r.stop()
	if got := r.connect(r.sess.ID).decisions(); len(got) != 0 {
		t.Fatalf("sent after the stop: %+v", got)
	}
	r.wantSaid("「git push origin main」可能没有执行，请先核对")
	if got := r.approval(id).Status; got != domain.ApprovalExpired {
		t.Fatalf("approval is %s", got)
	}
}

// The whole way, with the real device program and adapter: the owner is on the
// phone while the laptop is out of reach, and changes his mind.
func TestStopOutranksApprovalOnTheWayToClaude(t *testing.T) {
	t.Parallel()
	for name, stopFirst := range map[string]bool{"stop, then approve": true, "approve, then stop": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newResumeSite(t, "网页", domain.HarnessCC)
			s.mood("busy")
			work := s.say("", "发一个版本")
			s.busyWith(1)
			told := make(chan string, 1)
			go func() {
				told <- string(s.claude.Ask(work.SessionID, "/work", json.RawMessage(`{"tool_name":"Bash","input":{"command":"git push origin main"}}`)))
			}()
			s.ends(work.ThreadID, domain.SessionWaitingApproval)
			h := s.hub.Load()
			waiting, err := h.store.ListApprovals(t.Context(), string(domain.ApprovalPending))
			if err != nil || len(waiting) != 1 {
				t.Fatalf("%+v %v", waiting, err)
			}
			s.shut.Store(true)
			h.nodes.DisconnectNode("nod_mac")
			approve := func() { _ = h.ResolveApproval(t.Context(), waiting[0].ID, true, "owner", "") }
			if !stopFirst {
				approve()
			}
			mustStop(t, h, work.ThreadID, "停")
			if stopFirst {
				approve()
			}
			s.shut.Store(false)
			select {
			case got := <-told:
				if strings.Contains(got, `"allow"`) {
					t.Fatalf("the command would run although the turn was stopped: %s", got)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("Claude still waits")
			}
			s.ends(work.ThreadID, domain.SessionInterrupted)
		})
	}
}

// An answer is owed until its device confirms it, whatever is asked meanwhile.
func TestEveryAnswerReachesTheDevice(t *testing.T) {
	hears := func(d *device, want ...domain.ApprovalID) {
		d.r.Helper()
		heard := map[domain.ApprovalID]int{}
		for _, p := range d.decisions() {
			if !p.Approved {
				d.r.Errorf("%s arrived as a refusal", p.ApprovalID)
			}
			heard[p.ApprovalID]++
		}
		for _, id := range want {
			if heard[id] != 1 {
				d.r.Errorf("%s was sent %d times", id, heard[id])
			}
		}
		if len(heard) != len(want) {
			d.r.Errorf("the device heard %v, want %v", heard, want)
		}
	}
	t.Run("asked again while the device was away", func(t *testing.T) {
		r := newApprovalRig(t)
		d := r.connect(r.sess.ID)
		one := r.ask("apr_one")
		d.leave()
		r.click(one, true)
		r.now = r.now.Add(time.Minute)
		two := r.ask("apr_two")
		d = r.connect(r.sess.ID)
		hears(d, one)
		r.click(two, true)
		hears(d, two)
	})
	t.Run("asked again while waiting for a slot", func(t *testing.T) {
		r := newApprovalRig(t)
		d := r.connect(r.sess.ID)
		one, two := r.ask("apr_one"), r.ask("apr_two")
		r.fillSlots()
		r.click(one, true)
		r.click(two, true)
		r.now = r.now.Add(time.Minute)
		three := r.ask("apr_three")
		r.freeSlot()
		hears(d, one, two)
		r.click(three, true)
		hears(d, three)
	})
	t.Run("the confirmation was lost", func(t *testing.T) {
		r := newApprovalRig(t)
		d := r.connect(r.sess.ID)
		id := r.ask("apr_lost")
		d.asleep.Store(true)
		r.click(id, true)
		hears(d, id)
		hears(d) // not again on the same connection
		d.leave()
		d = r.connect(r.sess.ID)
		hears(d, id)
		d.leave()
		hears(r.connect(r.sess.ID))
	})
}

// Between the click and the device's reply nothing is known to happen yet.
func TestAnAnswerOnItsWaySaysSo(t *testing.T) {
	for approve, want := range map[bool]string{true: "已批准，等设备确认", false: "已拒绝，等设备确认"} {
		r := newApprovalRig(t)
		d := r.connect(r.sess.ID)
		d.asleep.Store(true)
		id := r.ask("apr_on_its_way")
		r.click(id, approve)
		if state, text := whereOnPage(t, r.h, r.th.ID); state != "answered" || text != want {
			t.Errorf("the page says %q %q, want %q", state, text, want)
		}
		events, leave := r.h.bus.Subscribe()
		d.asleep.Store(false)
		d.leave()
		d = r.connect(r.sess.ID)
		d.decisions()
		if state, _ := whereOnPage(t, r.h, r.th.ID); state != "running" {
			t.Errorf("the device has confirmed it, and the page says %q", state)
		}
		leave()
		told := false
		for e := range events {
			told = told || e.Type == "approval.resolved"
		}
		if !told {
			t.Error("the page is not told to look again")
		}
	}
}

// Nobody refused a step that ran out of time.
func TestARequestThatRanOutIsNoRefusal(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	d.asleep.Store(true)
	r.ask("apr_late")
	r.now = r.now.Add(48 * time.Hour)
	r.h.expireApprovals(t.Context())
	if state, text := whereOnPage(t, r.h, r.th.ID); state != "answered" || text != "请求已过期，等设备确认" {
		t.Errorf("the page says %q %q", state, text)
	}
}

// The device had given up on the step. The owner believes it was done.
func TestAnswerTheDeviceTurnsDown(t *testing.T) {
	r := newApprovalRig(t)
	r.deaf = &protocol.WireError{Code: -32003, Message: "claude is not waiting for approval"}
	d := r.connect(r.sess.ID)
	id := r.ask("apr_gone")
	r.click(id, true)
	waitForCondition(t, 3*time.Second, func() bool { return r.approval(id).Status == domain.ApprovalExpired }, "the approval to be taken back")
	r.wantSaid("你批准的「git push origin main」没有执行，设备那边已经不在等这一步")
	d.decisions()
	d.leave()
	if got := r.connect(r.sess.ID).decisions(); len(got) != 0 {
		t.Fatalf("asked the device again: %+v", got)
	}
}

// Alex's own tools ask and end their turn. What the device asked has nobody
// waiting for it any more once the turn is over.
func TestFinishedTurnVoidsWhatTheDeviceAsked(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	mine, err := r.h.store.CreateApproval(t.Context(), domain.Approval{ID: "ask_merge", SessionID: r.sess.ID, ThreadID: r.th.ID, NodeID: "nod_laptop", Kind: domain.ApprovalPlanConfirm, Payload: "要不要现在合并", CreatedAt: r.now})
	if err != nil {
		t.Fatal(err)
	}
	id := r.ask("apr_left")
	r.event(protocol.EventSessionCompleted, map[string]any{})
	r.h.expireApprovals(t.Context())
	if a, b := r.approval(id).Status, r.approval(mine.ID).Status; a != domain.ApprovalExpired || b != domain.ApprovalPending {
		t.Fatalf("the device's request is %s, Alex's own is %s", a, b)
	}
	r.wantSaid("这一轮已经结束，等你批准的「git push origin main」没有执行")
	if code, body := r.click(id, true); code != http.StatusGone || !strings.Contains(body, "没有执行") {
		t.Fatalf("approving it now: %d %s", code, body)
	}
	if code, body := r.click(mine.ID, true); code != http.StatusOK {
		t.Fatalf("answering Alex's own: %d %s", code, body)
	}
	if got := d.decisions(); len(got) != 0 {
		t.Fatalf("the device heard %+v", got)
	}
}

// The connection broke after the approval and before its confirmation, and by
// the time the device is back the turn has finished. Only the device can tell
// whether the step was done.
func TestFinishedTurnStillTellsWhetherItHeard(t *testing.T) {
	for _, done := range []bool{true, false} {
		r := newApprovalRig(t)
		d := r.connect(r.sess.ID)
		id := r.ask("apr_done")
		d.asleep.Store(true)
		r.click(id, true)
		d.decisions()
		d.leave()
		r.event(protocol.EventSessionCompleted, map[string]any{"command_id": "cmd_push"})
		want := domain.ApprovalApproved
		if !done {
			r.deaf, want = &protocol.WireError{Code: protocol.CodeNotRunning}, domain.ApprovalExpired
		}
		if got := r.connect().decisions(); len(got) != 1 {
			t.Fatalf("done %v: the device was asked %d times", done, len(got))
		}
		if got := r.session().Status; got != domain.SessionCompleted {
			t.Fatalf("done %v: the finished turn became %s", done, got)
		}
		if got := r.approval(id).Status; got != want || strings.Contains(r.said(), "没有执行") == done {
			t.Fatalf("done %v: approval is %s\n%s", done, got, r.said())
		}
	}
}

// The turn ends while the words are on their way. They start the next one.
func TestWordsTheRunningTurnDidNotTake(t *testing.T) {
	const words = "标题改短一点"
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	mac.deaf = &protocol.WireError{Code: protocol.CodeNotRunning, Message: "这轮任务没有在这台设备上运行"}
	res := chat(t, h, "整理值班手册", nil)
	first := mac.dispatched(1)
	if more := tell(t, h, res.ThreadID, words, nil); more.Steered || !more.Held {
		t.Fatalf("%+v", more)
	}
	mac.emit(res.SessionID, protocol.EventSessionCompleted, ending(first, map[string]any{}))
	if next := mac.dispatched(2); next.SessionID != res.SessionID || next.UserPrompt != words {
		t.Fatalf("%+v", next)
	}
	if said := openThread(t, h, res.ThreadID).said(); strings.Count(said, words) != 1 || strings.Contains(said, "没有送到") {
		t.Fatalf("%s", said)
	}
}

// The same for work that was taken over by a goal: an instruction the running
// turn did not take waits for the next one.
func TestInstructionTheRunningTurnDidNotTake(t *testing.T) {
	for name, deaf := range map[string]*protocol.WireError{"taken in": nil, "not taken in": {Code: protocol.CodeNotRunning}} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			mac.deaf = deaf
			ctx := t.Context()
			ag, _, err := h.EnsureDefaults(ctx)
			if err != nil {
				t.Fatal(err)
			}
			m, _, err := h.store.CreateMission(ctx, domain.Mission{Title: "整理手册", AgentID: ag.ID}, "整理手册", nil, nil, "owner")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: "先写目录", Harness: domain.HarnessFake}); err != nil {
				t.Fatal(err)
			}
			first := mac.dispatched(1)
			setTestNow(h, time.Now().Add(2*stallInterval)) // long enough for Alex to ask what to do
			c, err := h.store.Control(ctx, m.ID)
			if err != nil {
				t.Fatal(err)
			}
			said, err := h.answerControl(ctx, m.ID, ownerAnswer{Generation: c.Generation, Instruction: "目录只要两级"}, false)
			if err != nil {
				t.Fatal(err)
			}
			box, err := h.store.ListMissionMailbox(ctx, m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if deaf == nil {
				if len(box) != 1 || !strings.Contains(said, "正在执行的原会话") {
					t.Fatalf("%s %+v", said, box)
				}
				return
			}
			if len(box) != 1 || !strings.Contains(said, "等它做完就发") {
				t.Fatalf("%s %+v", said, box)
			}
			mac.event(first.SessionID, protocol.EventSessionCompleted, ending(first, map[string]any{}))
			if next := mac.dispatched(2); !strings.Contains(next.UserPrompt, "目录只要两级") {
				t.Fatalf("%q", next.UserPrompt)
			}
		})
	}
}
