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
	asOwner(req)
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
		parkDecision(t.Context(), r.h, r.turn(id)) // the Hub saw the device leave while the turn still ran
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

// turn is what the Hub holds in hand while it passes an answer on.
func (r *approvalRig) turn(id domain.ApprovalID) QueuedTurn {
	r.Helper()
	a := r.approval(id)
	return QueuedTurn{ThreadID: r.th.ID, SessionID: r.sess.ID, NodeID: r.sess.NodeID, Approval: &a}
}

// A turn ends between the moment the Hub looks at it and the moment it writes
// down how the turn goes on. The page must not show it as running for good.
func TestAnswerDoesNotReopenAFinishedTurn(t *testing.T) {
	late := map[string]func(*approvalRig, QueuedTurn){
		"the answer goes out":     func(r *approvalRig, turn QueuedTurn) { sendDecision(r.Context(), r.h, turn) },
		"the device dropped off":  func(r *approvalRig, turn QueuedTurn) { parkDecision(r.Context(), r.h, turn) },
		"a slot came free for it": func(r *approvalRig, turn QueuedTurn) { resumeTurn(r.Context(), r.h, turn) },
	}
	ends := map[domain.SessionStatus]func(*approvalRig){
		domain.SessionCompleted: func(r *approvalRig) {
			r.event(protocol.EventSessionCompleted, map[string]any{"command_id": "cmd_push"})
		},
		domain.SessionFailed: func(r *approvalRig) {
			r.event(protocol.EventSessionError, map[string]string{"error_class": "protocol", "message": "gone"})
		},
	}
	for name, goOn := range late {
		for ended, end := range ends {
			t.Run(name+"/"+string(ended), func(t *testing.T) {
				r := newApprovalRig(t)
				d := r.connect(r.sess.ID)
				id := r.ask("apr_ended")
				if err := r.h.store.ResolveApprovalAt(r.Context(), id, domain.ApprovalApproved, "web", r.now); err != nil {
					t.Fatal(err)
				}
				turn := r.turn(id)
				end(r)
				r.h.slots.ResumeAfterApproval(turn)
				next := QueuedTurn{ThreadID: r.th.ID, SessionID: r.sess.ID, NodeID: r.sess.NodeID, Dispatch: protocol.DispatchCommandParams{CommandID: "cmd_next"}}
				r.h.slots.on(r.sess.NodeID).queue = []QueuedTurn{next}
				r.h.slots.away = func(domain.NodeID) bool { return true } // so that it stays there

				goOn(r, turn)
				th, err := r.h.store.GetThread(r.Context(), r.th.ID)
				if err != nil {
					t.Fatal(err)
				}
				if got := r.session().Status; got != ended || th.Status != string(ended) || th.SlotState != domain.SlotReleased {
					t.Errorf("the turn had ended as %s and is now %s, its conversation %s (%s)", ended, got, th.Status, th.SlotState)
				}
				if s := r.h.slots.Status(r.sess.NodeID); s.Active != 0 || s.WaitingApproval != 0 || s.Queued != 1 {
					t.Errorf("slots after an ended turn: %+v", s)
				}
				if got := d.decisions(); ended == domain.SessionCompleted && len(got) != 1 {
					t.Errorf("the device was asked %d times whether it carried the step out", len(got))
				}
			})
		}
	}
}

// Claude asks over another line than the one it reports on, so the owner may be
// asked before the device tells that the session is open.
func TestLateReportLeavesTheTurnAsItStands(t *testing.T) {
	stands := map[domain.SessionStatus]func(*approvalRig){
		domain.SessionWaitingApproval: func(r *approvalRig) { r.ask("apr_first") },
		domain.SessionCompleted: func(r *approvalRig) {
			r.event(protocol.EventSessionCompleted, map[string]any{"command_id": "cmd_push"})
		},
		domain.SessionInterrupted: func(r *approvalRig) {
			r.event(protocol.EventSessionError, map[string]any{"command_id": "cmd_push", "stopped": true})
		},
	}
	for want, reach := range stands {
		t.Run(string(want), func(t *testing.T) {
			r := newApprovalRig(t)
			reach(r)
			before := r.waiting()
			r.event(protocol.EventSessionStarted, map[string]any{"command_id": "cmd_push", "cli_session_ref": "claude-1"})
			if got := r.session(); got.Status != want || got.CLISessionRef != "claude-1" {
				t.Errorf("the turn stood at %s and is now %s, open as %q", want, got.Status, got.CLISessionRef)
			}
			if want == domain.SessionWaitingApproval {
				return
			}
			r.event(protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_after", "payload": `{"command":"git push origin main"}`})
			if got := r.session().Status; got != want || r.waiting() != before {
				t.Errorf("a request after the end left the turn at %s with %d waiting for the owner", got, r.waiting())
			}
		})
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
			if _, err = h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: "先写目录", Harness: domain.HarnessFake, ownerEntry: "web"}); err != nil {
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
				if len(box) != 1 || !strings.Contains(said, "已把这句话加进正在做的那一轮") {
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

// Once a step is void, a long command says little to whoever reads the line.
func TestAVoidStepIsNamedInWords(t *testing.T) {
	long := "for d in $(find /srv/work -maxdepth 2 -name .git -prune); do git -C $d status --short | wc -l; done"
	for want, args := range map[string]map[string]any{
		"git push origin main": {"command": "git push  origin main", "description": "推送"},
		"一条命令（Claude 的说明：数一数各仓库没提交的改动）":                  {"command": long, "description": "数一数各仓库没提交的改动"},
		"一条命令：for d in $(find /srv/work -maxdepth 2 -n…": {"command": long},
	} {
		raw, _ := json.Marshal(map[string]any{"tool": "Bash", "args": args})
		if got := stepInWords(domain.Approval{Payload: string(raw)}); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	raw, _ := json.Marshal(map[string]any{"tool": "Edit", "args": map[string]any{"file_path": "/srv/work/todo.mjs", "old_string": "a", "new_string": "b"}})
	if got := stepInWords(domain.Approval{Payload: string(raw)}); !strings.Contains(got, "todo.mjs") {
		t.Error(got)
	}
}

// asksLate is a helper of a turn that wants something. The device has let go of
// the turn by then and cannot tell any more which command it was.
func (d *stopDevice) asksLate(sid domain.SessionID, id string) {
	d.t.Helper()
	d.event(sid, protocol.EventApprovalRequested, map[string]any{"approval_id": id, "kind": "tool_perm", "payload": `{"kind":"command","command":"touch appendix.md"}`})
}

func (d *stopDevice) heardNo(id string) {
	d.t.Helper()
	var p protocol.ResolveApprovalParams
	d.wait(protocol.MethodResolveApproval, 1, &p)
	if string(p.ApprovalID) != id || p.Approved {
		d.t.Fatalf("the device heard %+v", p)
	}
}

// Device programs from before 2026-12-23 pass on what a helper asks after they
// reported the turn as over. The conversation then ran for good and kept its
// place on the device, and no button let go of it.
func TestApprovalAfterTheTurnIsOver(t *testing.T) {
	for name, end := range map[string]struct {
		how    func(*testing.T, *Hub, *stopDevice, protocol.DispatchCommandParams)
		status domain.SessionStatus
	}{
		"done": {func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) { mac.done(cmd) }, domain.SessionCompleted},
		"failed": {func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "broken"}))
		}, domain.SessionFailed},
		"used up": {func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit"}))
		}, domain.SessionPausedQuota},
		"in a terminal": {func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			if _, err := h.DetachSession(t.Context(), cmd.SessionID, ""); err != nil {
				t.Fatal(err)
			}
			mac.killed(cmd)
			waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), cmd.ThreadID) }, "the end")
		}, domain.SessionDetachedExternal},
		"device was gone for a day": {func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.drop()
			sess, _ := h.store.GetSession(t.Context(), cmd.SessionID)
			if !h.reconcileSingleOrphan(t.Context(), sess, orphanLost) {
				t.Fatal("not given up")
			}
			mac.connect()
		}, domain.SessionOutcomeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			oneAtATime(t, h)
			mac := newStopDevice(t, h, "mac", runs(domain.HarnessCodex))
			res := mustSend(t, h, map[string]any{"prompt": "整理值班手册", "harness": "codex"})
			cmd := mac.dispatched(1)
			end.how(t, h, mac, cmd)
			before := openThread(t, h, res.ThreadID)
			if before.Session.Status != end.status {
				t.Fatalf("it ended as %s", before.Session.Status)
			}
			mac.asksLate(cmd.SessionID, "apr_late")
			mac.heardNo("apr_late")
			v := openThread(t, h, res.ThreadID)
			if v.Thread.Status != before.Thread.Status || v.Session.Status != end.status || v.Thread.SlotState != domain.SlotReleased {
				t.Errorf("the conversation became %s, %s, %s", v.Thread.Status, v.Session.Status, v.Thread.SlotState)
			}
			if said := strings.TrimPrefix(v.said(), before.said()); !strings.Contains(said, "touch appendix.md") || !strings.Contains(said, "没有执行") {
				t.Errorf("the owner does not know what was left out: %q", said)
			}
			if err := h.ResolveApproval(t.Context(), "apr_late", true, "owner", ""); err == nil {
				t.Error("it can still be approved")
			}
			if other := mustSend(t, h, map[string]any{"prompt": "另一件事", "harness": "codex"}); other.Queued {
				t.Error("the device is still held up")
			}
		})
	}
}

// Alex gave the turn up, but the device came back with it. It is as good as any.
func TestApprovalOfATurnGivenUpTooEarly(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac", runs(domain.HarnessCodex))
	res := mustSend(t, h, map[string]any{"prompt": "整理值班手册", "harness": "codex"})
	cmd := mac.dispatched(1)
	mac.drop()
	sess, _ := h.store.GetSession(t.Context(), cmd.SessionID)
	if !h.reconcileSingleOrphan(t.Context(), sess, orphanLost) {
		t.Fatal("not given up")
	}
	mac.connect(cmd.SessionID)
	mac.asksLate(cmd.SessionID, "apr_back")
	if v := openThread(t, h, res.ThreadID); v.Thread.Status != "waiting_approval" {
		t.Fatalf("the conversation is %s", v.Thread.Status)
	}
	if err := h.ResolveApproval(t.Context(), "apr_back", true, "owner", ""); err != nil {
		t.Fatal(err)
	}
	var p protocol.ResolveApprovalParams
	if mac.wait(protocol.MethodResolveApproval, 1, &p); !p.Approved {
		t.Fatalf("the device heard %+v", p)
	}
}

// A conversation that an older Alex left running or waiting with nothing behind
// it. The only button there is stop.
func TestStopLetsGoOfATurnNobodyRuns(t *testing.T) {
	for _, status := range []domain.SessionStatus{domain.SessionRunning, domain.SessionWaitingApproval} {
		t.Run(string(status), func(t *testing.T) {
			h := newTestHub(t)
			oneAtATime(t, h)
			mac := newStopDevice(t, h, "mac", runs(domain.HarnessCodex))
			res := mustSend(t, h, map[string]any{"prompt": "整理值班手册", "harness": "codex"})
			cmd := mac.dispatched(1)
			mac.done(cmd)
			waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the end")
			_ = h.store.UpdateSessionStatus(t.Context(), cmd.SessionID, status, "", "", "")
			_ = h.store.UpdateThreadState(t.Context(), cmd.SessionID, domain.SlotActive, string(status))
			h.slots.restore(mac.id, cmd.SessionID, "", false)
			other := mustSend(t, h, map[string]any{"prompt": "另一件事", "harness": "codex"})
			if !other.Queued {
				t.Fatal("the place is not taken")
			}
			mustStop(t, h, res.ThreadID, "已停止")
			if v := openThread(t, h, res.ThreadID); v.Thread.Status != "interrupted" || v.Session.Status != domain.SessionInterrupted {
				t.Errorf("the conversation is %s, %s", v.Thread.Status, v.Session.Status)
			}
			if next := mac.dispatched(2); next.ThreadID != other.ThreadID {
				t.Errorf("the device got %q", next.UserPrompt)
			}
			mustStop(t, h, res.ThreadID, "没有在跑")
		})
	}
}
