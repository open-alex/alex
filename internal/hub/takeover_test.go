package hub

import (
	"cmp"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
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
