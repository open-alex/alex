package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func webCall(t *testing.T, h *Hub, method, path string, payload any, edit func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, "http://127.0.0.1:9740"+path, strings.NewReader(string(raw)))
	r.RemoteAddr = "127.0.0.1:12345"
	r.Header.Set("X-Alex-Web", "1")
	r.Header.Set("Origin", "http://127.0.0.1:9740")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if edit != nil {
		edit(r)
	}
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	return w
}

// asOwner makes a request come from the owner's page on this machine.
func asOwner(r *http.Request) {
	r.RemoteAddr = "127.0.0.1:12345"
	r.Header.Set("X-Alex-Web", "1")
	r.Header.Set("Origin", "http://"+r.Host)
}

func TestSettingsOnlyDirectLocalWeb(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	for name, edit := range map[string]func(*http.Request){
		"network client":         func(r *http.Request) { r.RemoteAddr = "192.0.2.2:5000" },
		"proxy":                  func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.2") },
		"other origin":           func(r *http.Request) { r.Header.Set("Origin", "http://localhost:5178") },
		"other port":             func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:5178") },
		"missing browser header": func(r *http.Request) { r.Header.Del("X-Alex-Web") },
		"cross site":             func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		t.Run(name, func(t *testing.T) {
			for _, path := range []string{"/api/v1/settings", "/api/v1/settings/memories", "/api/v1/settings/instructions", "/api/v1/settings/knowledge", "/api/v1/settings/knowledge/patrol", "/api/v1/settings/skills", "/api/v1/settings/skills/preview", "/api/v1/settings/connectors", "/api/v1/settings/extensions", "/api/v1/settings/meet", "/api/v1/settings/look", "/api/v1/settings/layout", "/api/v1/settings/versions"} {
				for _, method := range []string{"GET", "PUT", "POST", "DELETE"} {
					want := http.StatusForbidden
					if _, listed := doors[method+" "+path]; !listed && method != "GET" {
						want = http.StatusMethodNotAllowed // there is no such request, for anybody
					}
					w := webCall(t, h, method, path, nil, edit)
					if w.Code != want {
						t.Fatalf("%s %s accepted: %d", method, path, w.Code)
					}
				}
			}
		})
	}
	if _, err := os.Stat(h.profilePath()); !os.IsNotExist(err) {
		t.Fatal("untrusted request wrote a profile")
	}
}

func TestSettingsFeishuToLocalWeb(t *testing.T) {
	ctx := t.Context()
	commands := make(chan protocol.DispatchCommandParams, 6)
	h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, commands)
	defer h.StopFeishu(context.Background())
	h.cfg.HomeDir = t.TempDir()
	th, prev := seedWarmDM(t, h, domain.SessionCompleted, 2*time.Minute)
	defer func() { _ = h.gateway.sag2().Close() }()
	n, err := h.store.GetNode(ctx, prev.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	n.Harnesses = append(n.Harnesses, domain.NodeHarness{Harness: domain.HarnessCC, Status: "ready"})
	if err = h.store.UpsertNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	binding := feishuOwnerBinding(h.GetFeishuConfig(ctx))
	putTestProfile(t, h.cfg.HomeDir, binding, "# 本人确认的称呼与沟通偏好\n\n- 我的称呼是小林。自然称呼。\n- 中文交流。")
	settings := func(method string, payload any) personalSettings {
		w := webCall(t, h, method, "/api/v1/settings", payload, nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), binding) {
			t.Fatalf("settings read or write failed: %d", w.Code)
		}
		var p personalSettings
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := settings("GET", nil)
	if old.Name != "小林" || old.Web || !old.Feishu || !strings.Contains(old.Preferences, "中文交流") {
		t.Fatal("legacy profile was not imported correctly")
	}
	old.Web = true
	old.Style = "独立思考"
	saved := settings("PUT", old)
	if !saved.Web || saved.Style != old.Style || !strings.Contains(h.ownerProfile(binding), "小林") {
		t.Fatal("profile binding lost")
	}
	if webCall(t, h, "PUT", "/api/v1/settings", old, nil).Code != 409 {
		t.Fatal("stale settings overwrite")
	}
	w := webCall(t, h, "POST", "/api/v1/settings/memories", map[string]string{"title": "蓝鸟项目", "content": "蓝鸟项目星期五交付"}, nil)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	send := func(path string, thread domain.ThreadID, edit func(*http.Request)) protocol.DispatchCommandParams {
		t.Helper()
		r := webCall(t, h, "POST", path, map[string]any{"prompt": "你知道我是谁吗，蓝鸟项目什么时候交付？", "thread_id": thread, "force_new_session": thread == "", "node": n.Name, "harness": "cc", "ownerBinding": webOwner}, edit)
		if r.Code != 200 {
			t.Fatalf("send: %d %s", r.Code, r.Body.String())
		}
		select {
		case cmd := <-commands:
			h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionStarted, Payload: json.RawMessage(`{"cli_session_ref":"qa-claude"}`)})
			h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage(`{}`)})
			return cmd
		case <-time.After(3 * time.Second):
			t.Fatal("missing dispatch")
		}
		return protocol.DispatchCommandParams{}
	}
	check := func(cmd protocol.DispatchCommandParams, want bool) {
		t.Helper()
		for _, v := range []string{"小林", "星期五", "独立思考"} {
			if strings.Contains(cmd.LedgerBlock, v) != want || strings.Contains(cmd.PrefixBlock, v) || strings.Contains(cmd.UserPrompt, v) {
				t.Fatalf("profile scope error for %s", v)
			}
		}
	}
	first := send("/api/v1/chat/send", th.ID, nil)
	if first.Harness != domain.HarnessCC || first.ThreadID != th.ID || first.SessionID == prev.ID {
		t.Fatal("not the expected Codex-to-Claude switch")
	}
	check(first, true)
	check(send("/api/v1/chat/send", th.ID, func(r *http.Request) { r.RemoteAddr = "192.0.2.3:2345" }), false)
	// He is back in his own session, which knows his profile and is not told again.
	next := send("/api/v1/chat/send", th.ID, nil)
	check(next, false)
	if next.SessionID != first.SessionID || next.ResumeRef == "" {
		t.Fatalf("goes on in %s, not %s", next.SessionID, first.SessionID)
	}
	check(send("/api/v1/intake/send", "", nil), true)
	saved.Web = false
	settings("PUT", saved)
	disabled := send("/api/v1/chat/send", th.ID, nil)
	check(disabled, false)
	if disabled.SessionID == next.SessionID || disabled.ResumeRef != "" {
		t.Fatal("disabled profile was retained by native session")
	}
	if !strings.Contains(h.ownerProfile(binding), "小林") {
		t.Fatal("disabling web also disabled Feishu")
	}
}
