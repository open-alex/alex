package hub

import (
	"cmp"
	"net/http"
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
				{"POST", "/api/v1/sessions/ses/undo", theirs}, {"POST", "/api/v1/sessions/ses/worktree/clean", theirs}, {"POST", "/api/v1/threads/thr/detach", theirs},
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
			if err != nil || len(said) != 1 || !strings.Contains(said[0].Content, "alex node resume") {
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
	w := webCall(t, h, "POST", path, map[string]string{"reason": "user takeover"}, nil)
	if mac != nil {
		w = peerCall(h, "POST", path, `{"reason":"alex node resume"}`, remotePeer, func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer token-"+deviceName(mac.id))
		})
	}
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
