package hub

import (
	"cmp"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// A device has no sign-in of the owner. It may tell that one of its own
// conversations goes on in a terminal there, and nothing about any other.
func TestADeviceTellsThatItsConversationGoesOnInATerminal(t *testing.T) {
	const theirs = "Bearer device-laptop"
	domainName := func(r *http.Request) {
		r.Host = "alex.example.org"
		r.Header.Set("X-Forwarded-Proto", "https")
	}
	for name, at := range map[string]struct {
		hub  func(*testing.T) *Hub
		peer string
		edit func(*http.Request)
	}{
		"address of the Hub": {stagingHub, remotePeer, func(*http.Request) {}},
		"domain":             {privateTestHub, "192.0.2.10:8443", domainName},
	} {
		t.Run(name, func(t *testing.T) {
			h := at.hub(t)
			for _, id := range []domain.NodeID{"laptop", "studio", "bare"} {
				hash := store.HashToken("device-" + string(id))
				if id == "bare" {
					hash = ""
				}
				if err := h.store.UpsertNode(t.Context(), domain.Node{ID: id, Name: string(id), AuthTokenHash: hash}); err != nil {
					t.Fatal(err)
				}
			}
			th, err := h.store.CreateThread(t.Context(), domain.Thread{ID: "thr"}, store.ByOwner)
			if err != nil {
				t.Fatal(err)
			}
			for sid, id := range map[domain.SessionID]domain.NodeID{"ses": "laptop", "ses_bare": "bare"} {
				if _, err := h.store.CreateSession(t.Context(), domain.Session{ID: sid, ThreadID: th.ID, NodeID: id, Harness: domain.HarnessCC, Status: domain.SessionCompleted}); err != nil {
					t.Fatal(err)
				}
			}
			call := func(method, path, auth string) int {
				return peerCall(h, method, path, `{"reason":"alex node resume"}`, at.peer, func(r *http.Request) {
					at.edit(r)
					if auth != "" {
						r.Header.Set("Authorization", auth)
					}
				}).Code
			}
			state := func(sid domain.SessionID) domain.SessionStatus {
				sess, err := h.store.GetSession(t.Context(), sid)
				if err != nil {
					t.Fatal(err)
				}
				return sess.Status
			}
			const path = "/api/v1/sessions/ses/detach"
			for _, c := range []struct{ method, path, auth string }{
				{"POST", path, ""}, {"POST", path, "Bearer "}, {"POST", path, "Bearer device-studio"}, {"POST", path, "device-laptop"},
				{"POST", "/api/v1/sessions/ses_bare/detach", "Bearer "}, {"POST", "/api/v1/sessions/ses_none/detach", theirs},
				{"POST", "/api/v1/sessions/ses/handback", theirs}, {"POST", "/api/v1/sessions/ses/undo", theirs}, {"POST", "/api/v1/sessions/ses/worktree/clean", theirs}, {"POST", "/api/v1/threads/thr/detach", theirs},
			} {
				if code := call(c.method, c.path, c.auth); code != http.StatusForbidden && code != http.StatusUnauthorized {
					t.Errorf("%s %s with %q: %d", c.method, c.path, cmp.Or(c.auth, "nothing"), code)
				}
			}
			if got := state("ses"); got != domain.SessionCompleted {
				t.Fatalf("taken over by a stranger: %s", got)
			}
			for range 2 { // the page may have done it before the command runs
				if code := call("POST", path, theirs); code != http.StatusOK {
					t.Fatalf("the device was not heard: %d", code)
				}
			}
			if got := state("ses"); got != domain.SessionDetachedExternal {
				t.Fatalf("not taken over: %s", got)
			}
			said, err := h.store.ListMessages(t.Context(), th.ID, 10)
			if err != nil || len(said) != 1 || !strings.Contains(said[0].Content, "终端") {
				t.Fatalf("said about it: %+v %v", said, err)
			}
		})
	}
}

// inTerminal takes a conversation over, by the button on the page or by the
// command on its device.
func inTerminal(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, mac *stopDevice) {
	t.Helper()
	path := "/api/v1/sessions/" + string(cmd.SessionID) + "/detach"
	edit := func(r *http.Request) { r.Header.Set("Authorization", "Bearer token-"+deviceName(mac.id)) }
	w := func() *httptest.ResponseRecorder {
		if mac == nil {
			return webCall(t, h, "POST", path, map[string]string{}, nil)
		}
		return peerCall(h, "POST", path, `{"reason":"alex node resume"}`, remotePeer, edit)
	}()
	if w.Code != http.StatusOK {
		t.Fatalf("not taken over: %d %s", w.Code, w.Body)
	}
}

func mustBeInTerminal(t *testing.T, h *Hub, tid domain.ThreadID, after string) stopView {
	t.Helper()
	v := openThread(t, h, tid)
	if v.Session.Status != domain.SessionDetachedExternal || v.Thread.Status != "detached_external" || v.Thread.SlotState != domain.SlotReleased {
		t.Fatalf("no longer in the terminal after %s: session %s, conversation %s, slot %s", after, v.Session.Status, v.Thread.Status, v.Thread.SlotState)
	}
	return v
}

// The turn that runs when the owner goes on in a terminal reports to the end.
func TestATurnInItsMiddleLeavesTheConversationToTheTerminal(t *testing.T) {
	for how, last := range map[string]struct {
		kind string
		more map[string]any
	}{
		"done":  {protocol.EventSessionCompleted, map[string]any{}},
		"limit": {protocol.EventSessionError, map[string]any{"error_class": domain.ErrRateLimit, "message": "limit"}},
	} {
		t.Run(how, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			studio := newStopDevice(t, h, "studio") // goes on with what hits a limit on the other
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != http.StatusOK {
				t.Fatalf("set the tier: %d %s", w.Code, w.Body)
			}
			res := chat(t, h, "整理目录", map[string]string{"harness": "", "tier": "workhorse"})
			if res.NodeID == studio.id {
				mac, studio = studio, mac
			}
			cmd := mac.dispatched(1)
			inTerminal(t, h, cmd, nil)
			mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1", "cli_resume_cmd": "claude --resume ref-1"}))
			if v := mustBeInTerminal(t, h, res.ThreadID, "its start"); v.Session.CLISessionRef != "ref-1" {
				t.Fatalf("what the terminal needs to open it got lost: %+v", v.Session)
			}
			mac.event(cmd.SessionID, protocol.EventApprovalRequested, ending(cmd, map[string]any{"approval_id": "apr_late", "kind": "tool_perm", "payload": `{"command":"rm old"}`}))
			mustBeInTerminal(t, h, res.ThreadID, "a question")
			if a, err := h.lookupApproval(t.Context(), "apr_late"); err != nil || a.Status != domain.ApprovalExpired {
				t.Fatalf("left with a question nobody can answer: %+v %v", a, err)
			}
			var answer protocol.ResolveApprovalParams
			if mac.wait(protocol.MethodResolveApproval, 1, &answer); answer.ApprovalID != "apr_late" || answer.Approved {
				t.Fatalf("the executor still waits for an answer: %+v", answer)
			}
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "整理好了"}))
			mac.event(cmd.SessionID, last.kind, ending(cmd, last.more))
			waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the end to be recorded")
			if v := mustBeInTerminal(t, h, res.ThreadID, "its end"); !strings.Contains(v.said(), "整理好了") {
				t.Fatalf("the answer got lost:\n%s", v.said())
			}
			w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]string{"prompt": "再来一句", "thread_id": string(res.ThreadID)}, nil)
			if w.Code == http.StatusOK || mac.count(protocol.MethodDispatchCommand) != 1 || studio.count(protocol.MethodDispatchCommand) != 0 {
				t.Fatalf("Alex went on with it: %d %s", w.Code, w.Body)
			}
			if why := failureReason(t.Context(), h, errors.New(strings.TrimSpace(w.Body.String()))); !strings.Contains(why, "交还给 Alex") || strings.Contains(why, "detached") {
				t.Fatalf("does not tell the owner what to do: %s", why)
			}
		})
	}
}

func TestWordsThatWaitedAreNotSaidIntoTheTerminal(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理目录", map[string]string{"harness": "agy"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
	if next := chat(t, h, "接着删掉旧的", map[string]string{"harness": "", "thread_id": string(res.ThreadID)}); !next.Held {
		t.Fatalf("did not wait: %+v", next)
	}
	inTerminal(t, h, cmd, mac)
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	wantWaiting(t, h, res.ThreadID, "unsent", "已经转到终端", "接着删掉旧的")
	mustBeInTerminal(t, h, res.ThreadID, "its end")
	if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
		t.Fatalf("said into the terminal: %q", mac.dispatched(n).UserPrompt)
	}
}

// The command finds the turn over on its device, and the Hub has yet to hear so.
func TestAnEndHeardLateLeavesTheConversationToTheTerminal(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
	mac.drop()
	inTerminal(t, h, cmd, mac)
	mac.seq += 2 // what its journal holds by now
	mac.connect()
	mac.seq -= 2
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "整理好了"}))
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the end to be recorded")
	if v := mustBeInTerminal(t, h, res.ThreadID, "its end"); !strings.Contains(v.said(), "整理好了") {
		t.Fatalf("the answer got lost:\n%s", v.said())
	}
}

// A turn that waits for a slot has not reached its executor when the owner goes
// on in a terminal. It must neither start there later nor hold anything up, and
// goes on once the conversation is back.
func TestATurnInTheQueueDoesNotStartInTheTerminal(t *testing.T) {
	h := newTestHub(t)
	oneAtATime(t, h)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	mac.done(first)
	other := chat(t, h, "别的事", nil)
	busy := mac.dispatched(2)
	if next := chat(t, h, "接着删掉旧的", map[string]string{"harness": "", "thread_id": string(res.ThreadID)}); !next.Queued {
		t.Fatalf("not queued: %+v", next)
	}
	inTerminal(t, h, first, mac)
	wantWaiting(t, h, res.ThreadID, "held", "交还给 Alex", "接着删掉旧的")
	mac.done(busy)
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), other.ThreadID) }, "the other one to end")
	if v := mustBeInTerminal(t, h, res.ThreadID, "the slot was free"); !h.AtRest(t.Context(), res.ThreadID) || strings.Contains(v.said(), "已停止") {
		t.Fatalf("still in the queue, or called stopped:\n%s", v.said())
	}
	if n := mac.count(protocol.MethodDispatchCommand); n != 2 {
		t.Fatalf("started in the terminal: %q", mac.dispatched(n).UserPrompt)
	}
	pressHandBack(t, h, first.SessionID)
	if next := mac.dispatched(3); next.UserPrompt != "接着删掉旧的" || next.SessionID != first.SessionID {
		t.Fatalf("%+v", next)
	}
}

func pressHandBack(t *testing.T, h *Hub, sid domain.SessionID) {
	t.Helper()
	if w := webCall(t, h, "POST", "/api/v1/sessions/"+string(sid)+"/handback", map[string]string{}, nil); w.Code != http.StatusOK {
		t.Fatalf("not handed back: %d %s", w.Code, w.Body)
	}
}

func TestAConversationHandedBackGoesOnWhereTheTerminalLeftIt(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.done(cmd)
	inTerminal(t, h, cmd, mac)
	pressHandBack(t, h, cmd.SessionID)
	pressHandBack(t, h, cmd.SessionID) // a second click
	v := openThread(t, h, res.ThreadID)
	if v.Session.Status != domain.SessionCompleted || v.Thread.Status != "completed" || strings.Count(v.said(), "交还给 Alex 了") != 1 {
		t.Fatalf("session %s, conversation %s\n%s", v.Session.Status, v.Thread.Status, v.said())
	}
	if next := chat(t, h, "再来一句", map[string]string{"harness": "", "thread_id": string(res.ThreadID)}); next.SessionID != cmd.SessionID {
		t.Fatalf("went on somewhere else: %+v", next)
	}
	if next := mac.dispatched(2); next.ResumeRef != "cli-"+string(cmd.SessionID) {
		t.Fatalf("does not go on from the record of the terminal: %q", next.ResumeRef)
	}
}

// Whoever goes on with a turn in a terminal has not been answered here by it.
func TestWhatIsHandedBackCountsAsAnsweredOnlyIfItWas(t *testing.T) {
	for name, tc := range map[string]struct {
		ends func(*testing.T, *Hub, *stopDevice, protocol.DispatchCommandParams)
		lane []string
	}{
		"answered": {func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) { mac.done(cmd) }, []string{"刚完成"}},
		"failed": {func(t *testing.T, h *Hub, _ *stopDevice, cmd protocol.DispatchCommandParams) {
			fails(t, h, cmd, domain.ErrAPI5xx, "503")
			if lanes, _ := placed(t, h, inThread(cmd.ThreadID)); !slices.Equal(lanes, []string{"等你"}) {
				t.Fatalf("a failure is in %v", lanes)
			}
		}, nil},
		"at it": {func(*testing.T, *Hub, *stopDevice, protocol.DispatchCommandParams) {}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
			tc.ends(t, h, mac, cmd)
			inTerminal(t, h, cmd, mac)
			if name == "at it" {
				mac.stopped(1)
				mac.killed(cmd)
			}
			pressHandBack(t, h, cmd.SessionID)
			if lanes, it := placed(t, h, inThread(res.ThreadID)); !slices.Equal(lanes, tc.lane) {
				t.Fatalf("in %v, want %v: %+v", lanes, tc.lane, it)
			}
			if next := chat(t, h, "接着做", map[string]string{"harness": "", "thread_id": string(res.ThreadID)}); next.SessionID != cmd.SessionID {
				t.Fatalf("went on somewhere else: %+v", next)
			}
			if next := mac.dispatched(2); next.UserPrompt != "接着做" || next.ResumeRef == "" {
				t.Fatalf("does not go on from the record of the terminal: %q %q", next.UserPrompt, next.ResumeRef)
			}
		})
	}
}

// The turn it was taken over from may still run. What is said then waits for it.
func TestAConversationHandedBackInTheMiddleOfATurnWaitsForIt(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理目录", map[string]string{"harness": "agy"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
	inTerminal(t, h, cmd, nil)
	pressHandBack(t, h, cmd.SessionID)
	if v := openThread(t, h, res.ThreadID); v.Session.Status != domain.SessionRunning || v.Thread.Status != "running" {
		t.Fatalf("session %s, conversation %s", v.Session.Status, v.Thread.Status)
	}
	if next := chat(t, h, "接着删掉旧的", map[string]string{"harness": "", "thread_id": string(res.ThreadID)}); !next.Held {
		t.Fatalf("a second program in one conversation: %+v", next)
	}
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	if next := mac.dispatched(2); next.SessionID != cmd.SessionID || next.UserPrompt != "接着删掉旧的" {
		t.Fatalf("%+v", next)
	}
}

const nowInTerminal = "转到终端里继续了，Alex 不再往里写"

// Two programs must not write one conversation. Whoever takes it over stops the
// turn that runs, and learns that the terminal can begin only once it has ended.
func TestTakingOverStopsTheTurnThatRuns(t *testing.T) {
	for name, at := range map[string]struct {
		page, asks bool
		end        func(*stopDevice, protocol.DispatchCommandParams)
		want       string
	}{
		"page":              {true, false, (*stopDevice).killed, "已停下"},
		"device":            {false, false, (*stopDevice).killed, "已停下"},
		"asks for approval": {true, true, (*stopDevice).killed, "已停下"},
		"was done anyway":   {true, false, (*stopDevice).done, "刚好做完"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			oneAtATime(t, h)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
			if at.asks {
				mac.event(cmd.SessionID, protocol.EventApprovalRequested, ending(cmd, map[string]any{"approval_id": "apr_1", "kind": "tool_perm", "payload": `{"command":"rm old"}`}))
			}
			from := mac
			if at.page {
				from = nil
			}
			inTerminal(t, h, cmd, from)
			var stop protocol.InterruptTurnParams
			if mac.wait(protocol.MethodInterruptTurn, 1, &stop); stop.SessionID != cmd.SessionID {
				t.Fatalf("stopped another one: %+v", stop)
			}
			if v := mustBeInTerminal(t, h, res.ThreadID, "the takeover"); v.Stop != "正在停止。" || strings.Contains(v.said(), nowInTerminal) {
				t.Fatalf("called stopped before it was: %q\n%s", v.Stop, v.said())
			}
			mustStop(t, h, res.ThreadID, "正在停止") // the owner may ask again
			if at.asks {
				at.end(mac, cmd)
				return
			}
			other := chat(t, h, "别的事", nil)
			if !other.Queued {
				t.Fatal("the device does two things at once: the turn there has not ended")
			}
			at.end(mac, cmd)
			waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the end to be recorded")
			v := mustBeInTerminal(t, h, res.ThreadID, "its end")
			if last := v.Messages[len(v.Messages)-1].Content; v.Stop != "" || !strings.Contains(last, at.want) || !strings.Contains(last, nowInTerminal) {
				t.Fatalf("does not say that the terminal can begin: %q\n%s", v.Stop, v.said())
			}
			mac.dispatched(2)
		})
	}
}

func TestTakingOverWhileTheDeviceIsAwayStopsTheTurnOnceItIsBack(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
	mac.drop()
	inTerminal(t, h, cmd, nil)
	if v := mustBeInTerminal(t, h, res.ThreadID, "the takeover"); v.Stop != "设备 mac 不在线，等设备回来再停。" || strings.Contains(v.said(), nowInTerminal) {
		t.Fatalf("%q\n%s", v.Stop, v.said())
	}
	mac.connect(cmd.SessionID)
	mac.wait(protocol.MethodInterruptTurn, 1, new(protocol.InterruptTurnParams))
	mac.killed(cmd)
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the end to be recorded")
	if v := mustBeInTerminal(t, h, res.ThreadID, "its end"); v.Stop != "" || !strings.Contains(v.said(), nowInTerminal) {
		t.Fatalf("%q\n%s", v.Stop, v.said())
	}
}

// A turn that does not stop is still Alex's, with all it asks.
func TestATurnThatDoesNotStopIsNotTakenOver(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) { d.refuse = "结束不了这个程序" })
	res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, ending(cmd, map[string]any{"approval_id": "apr_1", "kind": "tool_perm", "payload": `{"command":"rm old"}`}))
	before := openThread(t, h, res.ThreadID)
	w := webCall(t, h, "POST", "/api/v1/threads/"+string(res.ThreadID)+"/detach", map[string]string{}, nil)
	if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "结束不了这个程序") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	after := openThread(t, h, res.ThreadID)
	if after.Session.Status != before.Session.Status || after.Thread.Status != before.Thread.Status || after.Thread.SlotState != before.Thread.SlotState || strings.Contains(after.said(), "终端") {
		t.Fatalf("session %s, conversation %s, slot %s\n%s", after.Session.Status, after.Thread.Status, after.Thread.SlotState, after.said())
	}
	if w := webCall(t, h, "POST", "/api/v1/approvals/apr_1/resolve", map[string]any{"approved": true}, nil); w.Code != http.StatusOK {
		t.Fatalf("the question got lost: %d %s", w.Code, w.Body)
	}
	mac.done(cmd)
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the end to be recorded")
	if v := openThread(t, h, res.ThreadID); v.Session.Status != domain.SessionCompleted {
		t.Fatalf("%s\n%s", v.Session.Status, v.said())
	}
}

// atThatMoment changes the records right after something else is written there.
func atThatMoment(t *testing.T, h *Hub, sql string) (over func()) {
	t.Helper()
	write := func(sql string) {
		if _, err := h.store.Writer().ExecContext(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	write("CREATE TRIGGER that_moment AFTER UPDATE OF " + sql)
	return func() { write("DROP TRIGGER that_moment") }
}

// The terminal takes over after Alex has looked and before the sentence leaves.
func TestASentenceThatMeetsTheTakeoverWaitsUntilItIsHandedBack(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.done(cmd)
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the first turn to end")
	over := atThatMoment(t, h, `delivery ON instructions WHEN NEW.delivery='queued'
 BEGIN UPDATE sessions SET status='detached_external' WHERE id=NEW.session_id; END`)

	const words = "再把标题改短"
	next := chat(t, h, words, map[string]string{"harness": "", "thread_id": string(res.ThreadID), "external_msg_id": "web_2"})
	over()
	if !next.Held || !strings.Contains(next.StatusText, "交还给 Alex") {
		t.Fatalf("not told that it waits: %+v", next)
	}
	mac.noMore(1)
	wantWaiting(t, h, res.ThreadID, "held", "交还给 Alex", words)
	if v := openThread(t, h, res.ThreadID); strings.Contains(v.said(), words) {
		t.Fatalf("stands there twice:\n%s", v.said())
	}
	if turns, _ := h.store.OpenDeliveries(t.Context()); len(turns) != 0 || !h.AtRest(t.Context(), res.ThreadID) || h.slots.Status(mac.id).Active != 0 {
		t.Fatalf("holds something up: %+v %+v", turns, h.slots.Status(mac.id))
	}
	sendWaiting(t.Context(), h) // a look at what waits, while the terminal still has it
	if again := chat(t, h, words, map[string]string{"harness": "", "thread_id": string(res.ThreadID), "external_msg_id": "web_2"}); !again.Held {
		t.Fatalf("the page asks again and hears something else: %+v", again)
	}
	if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "再加一章", "thread_id": res.ThreadID}, nil); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "交还给 Alex") {
		t.Fatalf("said into the terminal: %d %s", w.Code, w.Body)
	}
	wantWaiting(t, h, res.ThreadID, "held", "交还给 Alex", words)
	pressHandBack(t, h, cmd.SessionID)
	if last := mac.dispatched(2); last.UserPrompt != words || last.SessionID != cmd.SessionID {
		t.Fatalf("%+v", last)
	}
	mac.noMore(2)
}

func TestTheFirstSentenceThatMeetsTheTakeoverStaysInItsConversation(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	over := atThatMoment(t, h, `delivery ON instructions WHEN NEW.delivery='queued'
 BEGIN UPDATE sessions SET status='detached_external' WHERE id=NEW.session_id; END`)
	res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
	over()
	wantWaiting(t, h, res.ThreadID, "held", "交还给 Alex", "整理目录")
	pressHandBack(t, h, res.SessionID)
	if next := mac.dispatched(1); next.ThreadID != res.ThreadID || next.SessionID != res.SessionID || next.UserPrompt != "整理目录" {
		t.Fatalf("begun in %s, said in %s: %q", next.ThreadID, res.ThreadID, next.UserPrompt)
	}
}

// Reconciliation can see a new conversation between the two writes in
// setAside. Its first sentence belongs to the turn that never left.
func TestAReconcileDuringTakeoverKeepsTheFirstSentence(t *testing.T) {
	const text = "整理目录"
	for name, req := range map[string]*SendRequest{
		"on its way":   {Prompt: text, Harness: domain.HarnessCC},
		"in the queue": nil,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, h := t.Context(), newTestHub(t)
			oneAtATime(t, h)
			mac := newStopDevice(t, h, "mac")
			chat(t, h, "先跑这个", nil)
			mac.dispatched(1)
			res := chat(t, h, text, map[string]string{"harness": "cc"})
			sess, err := h.store.GetSession(ctx, res.SessionID)
			if err != nil || !res.Queued {
				t.Fatalf("not queued: %+v %v", res, err)
			}
			turns, err := h.store.TakeOver(ctx, sess)
			if err != nil || len(turns) != 1 || turns[0].State != "queued" {
				t.Fatalf("could not take over the queued turn: %+v %v", turns, err)
			}
			it := turns[0].Item
			words, err := begunWith(ctx, h, it, req)
			if err != nil {
				t.Fatal(err)
			}
			goOn(ctx, h, res.ThreadID, "") // sendWaiting reached this thread
			waitAgain(ctx, h, it, words)
			wantWaiting(t, h, res.ThreadID, "held", "交还给 Alex", text)
		})
	}
}

// What waits for the terminal goes out as it was asked for.
func TestASentenceSetAsideKeepsItsPictureAndItsSettings(t *testing.T) {
	for name, queued := range map[string]bool{"on its way": false, "in the queue": true} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
			asset, err := h.store.CreateAsset(t.Context(), domain.Asset{ID: "ast_1", Name: "标题.png", ContentType: "image/png", SizeBytes: 3, SHA256: "x", StoragePath: "x"})
			if err != nil {
				t.Fatal(err)
			}
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc", "model": "haiku", "effort": "low"}}, "is_default": true}, nil); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
			mac.done(mac.dispatched(1))
			waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the first turn to end")
			turns := 1
			var meets func()
			if queued {
				oneAtATime(t, h)
				chat(t, h, "别的事", nil)
				busy := mac.dispatched(2)
				turns, meets = 2, func() { mac.done(busy) }
			} else {
				meets = atThatMoment(t, h, `delivery ON instructions WHEN NEW.delivery='queued'
 BEGIN UPDATE sessions SET status='detached_external' WHERE id=NEW.session_id; END`)
			}
			tell(t, h, res.ThreadID, "标题照这张图来", map[string]any{"tier": "workhorse", "model": "opus", "effort": "high", "permission_mode": "plan", "asset_ids": []string{asset.ID}})
			sid := openThread(t, h, res.ThreadID).Session.ID
			if queued {
				inTerminal(t, h, protocol.DispatchCommandParams{SessionID: sid}, mac)
			}
			meets()
			wantWaiting(t, h, res.ThreadID, "held", "交还给 Alex", "标题照这张图来")
			// Whoever does the work of the tier by then is to get it.
			if kept, err := h.store.Followups(t.Context(), res.ThreadID); err != nil || unpack(kept[0]).Tier != "workhorse" {
				t.Errorf("waits for no tier: %+v %v", kept, err)
			}
			pressHandBack(t, h, sid)
			next := mac.dispatched(turns + 1)
			if next.SessionID != sid || next.Model != "opus" || next.Effort != "high" || next.PermissionMode != domain.PermPlan {
				t.Errorf("in %s, not %s, with %q %q %q", next.SessionID, sid, next.Model, next.Effort, next.PermissionMode)
			}
			if len(next.Attachments) != 1 || next.Attachments[0].ID != asset.ID {
				t.Errorf("went out with %+v", next.Attachments)
			}
		})
	}
}

// Whatever is just being taken in for the conversation comes first.
func TestHandingBackWaitsItsTurn(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.done(cmd)
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the first turn to end")
	inTerminal(t, h, cmd, mac)
	_, release := hold(t.Context(), h, res.ThreadID)
	back := make(chan int)
	go func() {
		back <- webCall(t, h, "POST", "/api/v1/sessions/"+string(cmd.SessionID)+"/handback", map[string]string{}, nil).Code
	}()
	select {
	case <-back:
		t.Error("handed back in the middle of something else")
	case <-time.After(200 * time.Millisecond):
		mustBeInTerminal(t, h, res.ThreadID, "the button was pressed")
		defer func() {
			if code := <-back; code != http.StatusOK {
				t.Errorf("not handed back: %d", code)
			}
		}()
	}
	release()
}

// The same without a fixed moment. A sentence is refused, or it was on its way
// before the takeover and gets stopped, or it waits. None gets lost.
func TestSentencesAndTakeoversAtTheSameTime(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	turns, stops, kept := 0, 0, 0
	for round := range 10 {
		res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
		turns++
		mac.done(mac.dispatched(turns))
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the first turn to end")
		said := make(chan *httptest.ResponseRecorder)
		go func() {
			said <- webCall(t, h, "POST", "/api/v1/chat/send", map[string]string{"prompt": "再来一句", "thread_id": string(res.ThreadID)}, nil)
		}()
		time.Sleep(time.Duration(round) * 800 * time.Microsecond)
		inTerminal(t, h, protocol.DispatchCommandParams{SessionID: res.SessionID}, mac)
		w := <-said
		time.Sleep(15 * time.Millisecond)
		mustBeInTerminal(t, h, res.ThreadID, "the sentence")
		if now := mac.count(protocol.MethodDispatchCommand); now > turns {
			turns++
			if stops++; mac.count(protocol.MethodInterruptTurn) != stops {
				t.Fatalf("round %d: runs on in the terminal's conversation", round)
			}
			mac.killed(mac.dispatched(turns))
			continue
		}
		if w.Code != http.StatusOK {
			continue // whoever said it still has it
		}
		kept++
		wantWaiting(t, h, res.ThreadID, "held", "交还给 Alex", "再来一句")
		pressHandBack(t, h, res.SessionID)
		turns++
		mac.done(mac.dispatched(turns))
	}
	t.Logf("of 10 sentences %d were stopped and %d waited", stops, kept)
}

// Handed back while the turn it was taken over from ends.
func TestHandingBackMeetsTheEndOfTheTurn(t *testing.T) {
	for name, meets := range map[string]func(*testing.T, *Hub, domain.ThreadID, func()){
		// Its end is being recorded, and the turn is still on the books.
		"being recorded": func(_ *testing.T, h *Hub, tid domain.ThreadID, press func()) {
			ending := func(n int) {
				h.mu.Lock()
				defer h.mu.Unlock()
				h.ending.now[tid] += n
			}
			ending(1)
			press()
			ending(-1)
		},
		// It is over between the look and what is written after it.
		"right after the look": func(t *testing.T, h *Hub, _ domain.ThreadID, press func()) {
			atThatMoment(t, h, `status ON sessions WHEN OLD.status='detached_external' AND NEW.status='running'
 BEGIN UPDATE instructions SET delivery='interrupted' WHERE session_id=NEW.id; END`)
			press()
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
			inTerminal(t, h, cmd, mac)
			meets(t, h, res.ThreadID, func() { pressHandBack(t, h, cmd.SessionID) })
			if v := openThread(t, h, res.ThreadID); v.Session.Status != domain.SessionInterrupted || v.Thread.Status != "interrupted" || v.Thread.SlotState != domain.SlotReleased {
				t.Fatalf("runs for ever: session %s, conversation %s, slot %s", v.Session.Status, v.Thread.Status, v.Thread.SlotState)
			}
		})
	}
}

// Until its end the turn takes its place on the device, whoever has the conversation.
func TestATurnTakenOverKeepsItsPlaceOnTheDeviceUntilItsEnd(t *testing.T) {
	for _, back := range []bool{false, true} {
		h := newTestHub(t)
		oneAtATime(t, h)
		mac := newStopDevice(t, h, "mac")
		res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
		cmd := mac.dispatched(1)
		mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
		inTerminal(t, h, cmd, mac)
		if back {
			pressHandBack(t, h, cmd.SessionID)
			if v := openThread(t, h, res.ThreadID); v.Session.Status != domain.SessionRunning || v.Thread.Status != "running" || v.Stop != "正在停止。" {
				t.Fatalf("handed back: session %s, conversation %s, %q", v.Session.Status, v.Thread.Status, v.Stop)
			}
		}
		if other := chat(t, h, "别的事", nil); !other.Queued {
			t.Fatalf("handed back %v: a second turn where there is room for one", back)
		}
		mac.killed(cmd)
		if next := mac.dispatched(2); next.UserPrompt != "别的事" {
			t.Fatalf("%q", next.UserPrompt)
		}
		waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the end to be recorded")
		if s := h.slots.Status(mac.id); s.Active != 1 || s.WaitingApproval != 0 || s.Queued != 0 {
			t.Fatalf("handed back %v: its place is not free: %+v", back, s)
		}
	}
}

// It asked, the device dropped off, and the owner went on in a terminal.
func TestADeviceThatComesBackHearsThatNobodyAnswersItsQuestion(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理目录", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, ending(cmd, map[string]any{"approval_id": "apr_1", "kind": "tool_perm", "payload": `{"command":"rm old"}`}))
	mac.drop()
	inTerminal(t, h, cmd, nil)
	mac.connect(cmd.SessionID)
	var answer protocol.ResolveApprovalParams
	if mac.wait(protocol.MethodResolveApproval, 1, &answer); answer.ApprovalID != "apr_1" || answer.Approved {
		t.Fatalf("%+v", answer)
	}
	mac.killed(cmd)
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the end to be recorded")
	mac.drop()
	mac.connect()
	mac.heartbeat()
	time.Sleep(150 * time.Millisecond)
	if n := mac.count(protocol.MethodResolveApproval); n != 1 {
		t.Fatalf("told %d times", n)
	}
	mustBeInTerminal(t, h, res.ThreadID, "its end")
}

// Whoever said it in Feishu hears that it waits, and gets the answer there in the end.
func TestASentenceFromFeishuThatMeetsTheTakeoverIsAnsweredThere(t *testing.T) {
	const waits = "交还给 Alex 后就发"
	inTheQueue := func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) int {
		oneAtATime(t, h)
		chat(t, h, "别的事占着", map[string]string{"harness": "cc"})
		busy := mac.dispatched(2)
		tellFeishu(t, h, "om_b", "再把标题改短 #"+string(cmd.ThreadID))
		inTerminal(t, h, cmd, mac)
		mac.answers(busy, "占完了")
		return 2
	}
	for name, meets := range map[string]func(*testing.T, *Hub, *stopDevice, protocol.DispatchCommandParams) (turns int){
		"on its way": func(t *testing.T, h *Hub, _ *stopDevice, cmd protocol.DispatchCommandParams) int {
			over := atThatMoment(t, h, `delivery ON instructions WHEN NEW.delivery='queued'
 BEGIN UPDATE sessions SET status='detached_external' WHERE id=NEW.session_id; END`)
			tellFeishu(t, h, "om_b", "再把标题改短 #"+string(cmd.ThreadID))
			over()
			return 1
		},
		"in the queue":                  inTheQueue,
		"in the queue across a restart": inTheQueue,
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			// Said anywhere else it would have to begin a new session.
			if w := webCall(t, h, "PUT", "/api/v1/settings/instructions", map[string]any{"revision": 0, "markdown": "回答尽量短", "on": true}, nil); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			tellFeishu(t, h, "om_a", "整理值班手册")
			cmd := mac.dispatched(1)
			mac.answers(cmd, "手册分三章")
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the first answer")
			turns := meets(t, h, mac, cmd)
			if strings.HasSuffix(name, "restart") {
				waitForCondition(t, 5*time.Second, func() bool { return keepsCard(t, h, "om_b") }, "the card")
				h = rebootHub(t, h, mac)
				h.StartOutboxWorker(t.Context())
				t.Cleanup(h.StopOutboxWorker)
			}
			waitForCondition(t, 12*time.Second, func() bool {
				return strings.Contains(mock.under("om_b"), waits) || slices.ContainsFunc(mock.snapshotCalls(), func(c mockFeishuCall) bool {
					return c.Path == "/open-apis/cardkit/v1/cards" && strings.Contains(cardWords(c.Body), waits) // the card opened with it
				})
			}, "Feishu to say that it waits")
			mac.noMore(turns)
			// A card that opens only now would show the answer to the sentence before.
			kept, err := h.store.Followups(t.Context(), cmd.ThreadID)
			if err != nil || len(kept) != 1 {
				t.Fatalf("%+v %v", kept, err)
			}
			if turn, _, err := turnOf(t.Context(), h, cmd.SessionID, true); err != nil || turn.ID != kept[0].Message {
				t.Fatalf("answers %q, not %q: %v", turn.ID, kept[0].Message, err)
			}
			pressHandBack(t, h, cmd.SessionID)
			next := mac.dispatched(turns + 1)
			if !strings.HasPrefix(next.UserPrompt, "再把标题改短") || next.SessionID != cmd.SessionID {
				t.Fatalf("%s %s", next.UserPrompt, next.SessionID)
			}
			mac.answers(next, "标题改成了值班手册")
			waitForCondition(t, 5*time.Second, func() bool {
				return mock.mark("om_b") == "DONE" && strings.Contains(mock.under("om_b"), "标题改成了值班手册")
			}, "the answer")
		})
	}
}

// It shows on one card from the queue to the terminal and back. A second one, or
// one left open, would take the answer to what is said next.
func TestASentenceFromFeishuSetAsideKeepsItsCard(t *testing.T) {
	inTheQueue := func(d *refusedDesk) protocol.DispatchCommandParams {
		first := d.mac.dispatched(1)
		d.mac.answers(first, "手册分三章")
		d.reads("om_a", "DONE", "手册分三章")
		oneAtATime(d.T, d.h)
		chat(d.T, d.h, "别的事占着", map[string]string{"harness": "cc"})
		busy := d.mac.dispatched(2)
		d.says("om_b", "把标题改短")
		waitForCondition(d.T, 5*time.Second, func() bool { return keepsCard(d.T, d.h, "om_b") }, "the card of om_b")
		inTerminal(d.T, d.h, first, d.mac)
		d.mac.answers(busy, "占完了")
		waitForCondition(d.T, 5*time.Second, func() bool { return d.h.slots.Status(d.mac.id).Active == 0 }, "room on the device")
		return first
	}
	for name, goes := range map[string]func(d *refusedDesk) (turns int){
		"handed back": func(d *refusedDesk) int {
			pressHandBack(d.T, d.h, inTheQueue(d).SessionID)
			d.mac.answers(d.mac.dispatched(3), "标题改短了")
			d.reads("om_b", "DONE", "标题改短了")
			return 3
		},
		"after it had waited behind another": func(d *refusedDesk) int {
			oneAtATime(d.T, d.h)
			first := d.mac.dispatched(1)
			d.says("om_b", "把标题改短")
			chat(d.T, d.h, "别的事占着", map[string]string{"harness": "cc"})
			d.mac.answers(first, "手册分三章")
			busy := d.mac.dispatched(2)
			if busy.UserPrompt != "别的事占着" {
				d.Fatalf("wrong fixture: %q", busy.UserPrompt)
			}
			waitForCondition(d.T, 5*time.Second, func() bool { return d.h.feishuLive.holds(d.row("om_b")) }, "the card of om_b")
			inTerminal(d.T, d.h, first, d.mac)
			d.mac.answers(busy, "占完了")
			pressHandBack(d.T, d.h, first.SessionID)
			d.mac.answers(d.mac.dispatched(3), "标题改短了")
			d.reads("om_b", "DONE", "标题改短了")
			return 3
		},
		"deleted before it is handed back": func(d *refusedDesk) int {
			first := inTheQueue(d)
			d.deleted("om_b")
			pressHandBack(d.T, d.h, first.SessionID)
			return 2
		},
		"begun anew on the page": func(d *refusedDesk) int {
			first := inTheQueue(d)
			if w := webCall(d.T, d.h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "重新来过", "thread_id": d.thread, "force_new_session": true}, nil); w.Code != http.StatusOK {
				d.Fatalf("%d %s", w.Code, w.Body)
			}
			d.mac.answers(d.mac.dispatched(3), "重新开始了")
			next := d.mac.dispatched(4)
			if next.SessionID == first.SessionID {
				d.Fatal("wrong fixture: the same session")
			}
			d.mac.answers(next, "标题改短了")
			d.reads("om_b", "DONE", "标题改短了")
			return 4
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newRefusedDesk(t, true, false)
			d.goesOnAfter(goes(d))
		})
	}
}

// Alex's own step has nobody who could say it again. It ends as if it was stopped.
func TestAStepOfAGoalThatMeetsTheTakeoverIsStopped(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: "整理手册", AgentID: ag.ID}, "整理手册", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	over := atThatMoment(t, h, `delivery ON instructions WHEN NEW.delivery='queued'
 BEGIN UPDATE sessions SET status='detached_external' WHERE id=NEW.session_id; END`)
	_, err = h.InstructMission(t.Context(), m.ID, MissionInstructRequest{Instruction: "先写目录", Harness: domain.HarnessFake})
	over()
	box, e := h.store.ListMissionMailbox(t.Context(), m.ID)
	if e != nil || len(box) != 1 || box[0].Status != "interrupted" {
		t.Fatalf("%v %v %+v", err, e, box)
	}
	mac.noMore(0)
	if open, _ := h.store.OpenDeliveries(t.Context()); len(open) != 0 || h.slots.Status(mac.id).Active != 0 {
		t.Fatalf("holds something up: %+v", open)
	}
}
