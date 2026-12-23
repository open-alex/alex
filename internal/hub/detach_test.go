package hub

import (
	"cmp"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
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
			th, err := h.store.CreateThread(t.Context(), domain.Thread{ID: "thr"})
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
// on in a terminal. It must neither start there later nor hold anything up.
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
	mac.done(busy)
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), other.ThreadID) }, "the other one to end")
	if v := mustBeInTerminal(t, h, res.ThreadID, "the slot was free"); !h.AtRest(t.Context(), res.ThreadID) || !strings.Contains(v.said(), "还没开始") {
		t.Fatalf("still in the queue:\n%s", v.said())
	}
	if n := mac.count(protocol.MethodDispatchCommand); n != 2 {
		t.Fatalf("started in the terminal: %q", mac.dispatched(n).UserPrompt)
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
