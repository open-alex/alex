package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

func TestWebChatNetwork(t *testing.T) {
	for _, tc := range []struct {
		name, extra                 string
		remote, authenticated, want bool
	}{
		{name: "local owner", want: true},
		{name: "HTTPS owner", remote: true, authenticated: true, want: true},
		{name: "unverified", remote: true},
		{name: "plan", extra: `,"permission_mode":"plan"`},
		{name: "forged channel", extra: `,"channel":"web","chat_network":true`},
		{name: "custom scope", extra: `,"scope_roots":["/project"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commands := make(chan protocol.DispatchCommandParams, 1)
			h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, commands)
			inSettings(t, h, "auto")
			defer h.StopFeishu(context.Background())
			r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/chat/send", strings.NewReader(`{"prompt":"查一下今天的公开报价","node":"TestNode","harness":"codex"`+tc.extra+`}`))
			r.RemoteAddr = "127.0.0.1:1234"
			r.Header.Set("Origin", "http://127.0.0.1")
			r.Header.Set("X-Alex-Web", "1")
			if tc.remote {
				h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
				r.Header.Set("X-Forwarded-Proto", "https")
				r.RemoteAddr = "192.0.2.10:1234"
				r.Host = "alex.example.org"
				r.Header.Set("Origin", "https://alex.example.org")
			}
			if tc.authenticated {
				r.AddCookie(&http.Cookie{Name: ownerCookieName, Value: "session-primary"})
			}
			w := httptest.NewRecorder()
			h.Handler().ServeHTTP(w, r)
			if tc.remote && !tc.authenticated {
				if w.Code != 401 {
					t.Fatalf("unauthenticated web: %d", w.Code)
				}
				return
			}
			if w.Code != 200 {
				t.Fatalf("send: %d %s", w.Code, w.Body.String())
			}
			select {
			case cmd := <-commands:
				if cmd.ChatNetwork != tc.want {
					t.Fatalf("network=%v, want %v", cmd.ChatNetwork, tc.want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no dispatch")
			}
		})
	}
}

func TestChatNetworkCannotSteerOrResumeAcrossPolicy(t *testing.T) {
	commands := make(chan protocol.DispatchCommandParams, 2)
	h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, commands)
	defer h.StopFeishu(context.Background())
	h.nodes.mu.Lock()
	h.nodes.conns["nod_test"].turnRights = true
	h.nodes.mu.Unlock()
	ctx := t.Context()
	req := SendRequest{Prompt: "查一下今天的公开报价", NodeName: "TestNode", Harness: "codex", Channel: "web", ownerBinding: webOwner}
	first, err := h.Send(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: first.SessionID, EventType: protocol.EventSessionStarted, Payload: []byte(`{"cli_session_ref":"native-chat"}`)})
	req.ThreadID = first.ThreadID
	req.ownerBinding = ""
	if held, err := h.Send(ctx, req); err != nil || !held.Held {
		t.Fatalf("steering: %+v %v", held, err)
	}
	nextDispatch(t, commands)
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: first.SessionID, EventType: protocol.EventSessionCompleted, Payload: []byte("{}")})
	next := nextDispatch(t, commands)
	if next.SessionID == first.SessionID || next.ChatNetwork {
		t.Fatalf("unexpected reuse: %+v", next)
	}
	// Nor does the owner go on in what somebody else began.
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: next.SessionID, EventType: protocol.EventSessionCompleted, Payload: []byte("{}")})
	req.ownerBinding = webOwner
	if _, err = h.Send(ctx, req); err != nil {
		t.Fatal(err)
	}
	if again := nextDispatch(t, commands); again.SessionID == next.SessionID || !again.ChatNetwork {
		t.Fatalf("unexpected reuse: %+v", again)
	}
}
