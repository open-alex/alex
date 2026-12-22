package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func privateTestHub(t *testing.T) *Hub {
	t.Helper()
	h := stagingHub(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "owner-access.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	d, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	_, err = d.ExecContext(t.Context(), `CREATE TABLE owner_tokens(id TEXT PRIMARY KEY,hash TEXT UNIQUE NOT NULL,expires_at INTEGER NOT NULL);
 CREATE TABLE owner_sessions(hash TEXT PRIMARY KEY,token_id TEXT NOT NULL REFERENCES owner_tokens(id),expires_at INTEGER NOT NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"primary", "root", "old"} {
		var expiry int64
		if id == "old" {
			expiry = 1
		}
		if _, err = d.ExecContext(t.Context(), "INSERT INTO owner_tokens VALUES(?,?,?)", id, store.HashToken("test-"+id), expiry); err != nil {
			t.Fatal(err)
		}
		if _, err = d.ExecContext(t.Context(), "INSERT INTO owner_sessions VALUES(?,?,?)", store.HashToken("session-"+id), id, time.Now().Add(time.Hour).UnixNano()); err != nil {
			t.Fatal(err)
		}
	}
	a, e := store.OpenWebAccess(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = a.Close() })
	h.cfg.PrivateWeb, err = NewPrivateWeb(a, "https://alex.example.org", "192.0.2.10/32")
	if err != nil {
		t.Fatal(err)
	}
	return h
}
func TestPrivateWebProtectsOwner(t *testing.T) {
	h := privateTestHub(t)
	const from = "192.0.2.10:8443"
	const origin = "https://alex.example.org"
	send := func(method, path, token, cookie string, edit func(*http.Request)) *httptest.ResponseRecorder {
		return peerCall(h, method, path, url.Values{"access_token": {token}}.Encode(), from, func(r *http.Request) {
			r.Host = "alex.example.org"
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if method != "GET" {
				r.Header.Set("Origin", origin)
				r.Header.Set("X-Alex-Web", "1")
			}
			if cookie != "" {
				r.AddCookie(&http.Cookie{Name: ownerCookieName, Value: cookie})
			}
			if edit != nil {
				edit(r)
			}
		})
	}
	for _, path := range []string{"/api/v1/threads", "/api/v1/nodes", "/api/v1/progress", "/api/v1/events", "/p/opaque", "/api/v1/search?q=example"} {
		w := send("GET", path, "", "", nil)
		if w.Code != 401 {
			t.Fatalf("unauthorized %s: %d", path, w.Code)
		}
	}
	if r := send("GET", "/", "", "", nil); r.Code != 200 || !strings.Contains(r.Body.String(), "登录 Alex") || !strings.Contains(r.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("sign in unavailable")
	}
	if w := send("GET", "/api/v1/threads", "", "session-primary", nil); w.Code != 200 {
		t.Fatal("existing session missing", w.Code)
	}
	if w := send("GET", "/api/v1/threads", "", "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer test-root") }); w.Code != 200 {
		t.Fatal("owner token missing")
	}
	for _, name := range []string{"automation", "run", "old", "off"} {
		w := send("GET", "/api/v1/threads", "", "session-"+name, nil)
		if w.Code != 401 {
			t.Fatal("invalid old session", name, w.Code)
		}
		w = send("GET", "/api/v1/threads", "", "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer test-"+name) })
		if w.Code != 401 {
			t.Fatal("invalid scope", name, w.Code)
		}
	}
	if w := send("GET", "/api/v1/progress", "", "session-root", func(r *http.Request) { r.RemoteAddr = remotePeer }); w.Code != 401 {
		t.Fatal("untrusted reverse proxy accepted")
	}
	if w := send("GET", "/api/v1/progress", "", "session-root", func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "http") }); w.Code != 401 {
		t.Fatal("insecure cookie transport accepted")
	}
	if w := send("POST", "/api/v1/auth/login", "test-automation", "", nil); w.Code != 401 {
		t.Fatal("bridge login accepted")
	}
	w := send("POST", "/api/v1/auth/login", "test-primary", "", nil)
	resp := w.Result()
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 303 || len(resp.Cookies()) != 1 {
		t.Fatal("login failed", w.Code)
	}
	c := resp.Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Value == "test-primary" {
		t.Fatal("insecure cookie")
	}
	for _, edit := range []func(*http.Request){func(r *http.Request) { r.Header.Del("Origin") }, func(r *http.Request) { r.Header.Del("X-Alex-Web") }, func(r *http.Request) { r.Header.Set("Origin", "https://other.example.org") }} {
		if w = send("POST", "/api/v1/auth/logout", "", c.Value, edit); w.Code != 403 {
			t.Fatalf("missing CSRF check %d", w.Code)
		}
	}
	if w = send("GET", "/api/v1/web/access", "", c.Value, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"owner_session":true`) {
		t.Fatalf("login not recognized %d", w.Code)
	}
	if w = send("POST", "/api/v1/auth/logout", "", c.Value, nil); w.Code != 204 {
		t.Fatal("logout", w.Code)
	}
	if w = send("GET", "/api/v1/threads", "", c.Value, nil); w.Code != 401 {
		t.Fatal("logged out session still accepted")
	}
	if w = peerCall(h, "GET", "/api/v1/threads", "", loopbackPeer, nil); w.Code != 200 {
		t.Fatal("direct loopback broken")
	}
	if w = peerCall(h, "GET", "/api/v1/threads", "", loopbackPeer, func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.11") }); w.Code != 401 {
		t.Fatal("forwarded request treated as local")
	}
}

func TestHTTPSOwnerSettings(t *testing.T) {
	h := privateTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	defer func() {
		if idx := h.gateway.sag2(); idx != nil {
			_ = idx.Close()
		}
	}()
	call := func(method, path, body, cookie string, extra func(*http.Request)) *httptest.ResponseRecorder {
		return peerCall(h, method, path, body, "192.0.2.10:443", func(r *http.Request) {
			r.Host = "alex.example.org"
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("X-Forwarded-For", "192.0.2.8")
			r.Header.Set("X-Alex-Web", "1")
			if method != "GET" {
				r.Header.Set("Origin", "https://alex.example.org")
			}
			if cookie != "" {
				r.AddCookie(&http.Cookie{Name: ownerCookieName, Value: cookie})
			}
			if extra != nil {
				extra(r)
			}
		})
	}
	const owner = "session-primary"
	for _, suffix := range []string{"", "/knowledge", "/knowledge/patrol", "/memories", "/instructions", "/skills"} {
		path := "/api/v1/settings" + suffix
		if w := call("GET", path, "", owner, nil); w.Code != 200 {
			t.Errorf("owner GET %s: %d %s", path, w.Code, w.Body.String())
		}
		for _, cookie := range []string{"", "session-automation", "session-old", "session-off"} {
			if w := call("GET", path, "", cookie, nil); w.Code != 401 {
				t.Errorf("invalid session %s: %d", path, w.Code)
			}
		}
		for _, edit := range []func(*http.Request){
			func(r *http.Request) { r.Header.Del("Origin") },
			func(r *http.Request) { r.Header.Set("Origin", "https://other.example.org") },
			func(r *http.Request) { r.Header.Del("X-Alex-Web") },
		} {
			if w := call("POST", path, "{}", owner, edit); w.Code != 403 {
				t.Errorf("unsafe write %s: %d", path, w.Code)
			}
		}
	}
	if w := call("GET", "/knowledge", "", "", func(r *http.Request) { r.Header.Set("Accept", "text/html") }); w.Code != 200 || !strings.Contains(w.Body.String(), `name="return_to" value="/knowledge"`) {
		t.Fatal("deep link lost")
	}
	if w := call("GET", "/api/v1/settings/knowledge", "", owner, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); w.Code != 403 {
		t.Fatal("cross-site read accepted")
	}
	if w := call("POST", "/api/v1/settings/memories", `{"title":"排期","content":"周一发布"}`, owner, nil); w.Code != 200 {
		t.Errorf("save failed: %d", w.Code)
	}
	if w := call("GET", "/api/v1/settings/knowledge", "", owner, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "周一发布") {
		t.Error("owner cannot see knowledge")
	}
	login := func(token, to string) *httptest.ResponseRecorder {
		form := url.Values{"access_token": {token}, "return_to": {to}}
		return call("POST", "/api/v1/auth/login", form.Encode(), "", func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") })
	}
	for _, to := range []string{"/knowledge", "/settings", "/repositories", "/c/thr_01KXYZ", "https://other.example.org/", "//other.example.org", "/api/v1/settings", "/\\other.example.org", "/knowledge?return=https://other.example.org"} {
		want := "/"
		if to == "/knowledge" || to == "/settings" || to == "/repositories" || to == "/c/thr_01KXYZ" {
			want = to
		}
		if w := login("test-primary", to); w.Code != 303 || w.Header().Get("Location") != want {
			t.Errorf("login for %q returned %d %s", to, w.Code, w.Header().Get("Location"))
		}
	}
	if w := login("mistyped", "/c/thr_01KXYZ"); w.Code != 401 || !strings.Contains(w.Body.String(), `name="return_to" value="/c/thr_01KXYZ"`) {
		t.Errorf("a mistyped token must keep the conversation to return to: %d", w.Code)
	}
}

func TestLoginReturnsToTheOpenedRecord(t *testing.T) {
	h := privateTestHub(t)
	screen := func(path string) string {
		w := peerCall(h, "GET", path, "", "192.0.2.10:443", func(r *http.Request) {
			r.Host = "alex.example.org"
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("Accept", "text/html")
		})
		_, rest, _ := strings.Cut(w.Body.String(), `name="return_to" value="`)
		to, _, _ := strings.Cut(rest, `"`)
		return to
	}
	for _, to := range []string{"/c/thr_01KXYZ", "/missions/mis_01KXYZ", "/projects/prj_01KXYZ", "/nodes/nod_01KXYZ", "/c/3f1c-legacy_7",
		"/settings?section=skills", "/projects?draft=5f0c-draft_1", "/c/thr_01KXYZ?reply=msg_01KXYZ", "/repositories?repo=repo_1", "/progress?show=owner"} {
		if got := loginDestination(to); got != to {
			t.Errorf("%s returned to %s", to, got)
		}
		if got := screen(to); got != to {
			t.Errorf("login screen for %s returns to %s", to, got)
		}
	}
	for _, to := range []string{
		"https://other.example.org/c/thr_1", "https:/c/thr_1", "javascript:alert(1)", "/c/javascript:alert(1)",
		"//other.example.org/c/thr_1", "///c/thr_1", "/c//other.example.org", "/c/thr_1//other.example.org",
		"/\\other.example.org", "\\c\\thr_1", "/c/\\other.example.org", "/c\\thr_1",
		"/%2Fother.example.org", "/c/%2F%2Fother.example.org", "/c/%5Cother.example.org", "/c/thr_1%0d%0aLocation:x",
		"/c/..", "/c/../api/v1/settings", "/c/./thr_1", "/c/other.example.org", "/c/a@other.example.org",
		"/c/thr_1?next=https://other.example.org", "/c/thr_1#x", "/c/thr_1;x",
		"//other.example.org?section=skills", "/api/v1/settings?section=skills", "/settings?section=", "/settings?section=skills&section=mcp",
		"/settings?section=//other.example.org", "/settings?section=%2F%2Fother.example.org", "/settings?section=skills#x", "/settings?section=skills\n", `/settings?section="><script>`, "/settings??section=skills", "/settings?SECTION=skills",
		"/c/thr_1\n", "/c/thr_1\r\nSet-Cookie: x=1", "\t/c/thr_1", " /c/thr_1", "/c/thr_1 ", "/c/thr_1\x00",
		"/c/", "/c/thr_1/", "/c/thr_1/x", "/C/thr_1", "/x/c/thr_1", "/api/v1/threads/thr_1", "/repositories/x", "/settings/x",
		`/c/"><script>`, "/c/对话", "/c/ｔｈｒ",
	} {
		if got := loginDestination(to); got != "/" {
			t.Errorf("unsafe or unknown %q returned to %q", to, got)
		}
	}
	// A page still opens without the parts of its address that are not kept.
	for path, want := range map[string]string{
		"/settings?section=skills&token=secret": "/settings", "/missions?q=%E5%8F%91%E5%B8%83": "/missions",
		"/c/thr_1?next=https://other.example.org": "/c/thr_1", "/settings?section=%22%3E%3Cscript%3E": "/settings",
	} {
		if got := screen(path); got != want {
			t.Errorf("login screen for %q returns to %q, want %q", path, got, want)
		}
	}
	// The Hub sees decoded paths, so encoded separators must be refused after decoding.
	for _, path := range []string{"/%2Fother.example.org", "/%5Cother.example.org", "/c/%2F%2Fother.example.org", "/c/%5Cother.example.org", "/c/thr_1%0d%0aSet-Cookie:x", "/c/%2e%2e%2fapi", "/c/%22%3E%3Cscript%3E", "/c/thr_1%3Fnext=x", "/c/%252F%252Fother.example.org"} {
		if got := screen(path); got != "/" {
			t.Errorf("login screen for %q returns to %q", path, got)
		}
	}
}

const hostedRepo = "/work/repo"

// ownerSite serves the local page and the private domain from one Hub with a
// default hosted project. The only project and mission carry a private title.
func ownerSite(t *testing.T) (*Hub, <-chan protocol.DispatchCommandParams) {
	t.Helper()
	ctx := t.Context()
	cmds := make(chan protocol.DispatchCommandParams, 8)
	h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, cmds)
	t.Cleanup(func() { h.StopFeishu(context.Background()) })
	h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	setTestNow(h, time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC))
	id, err := h.store.SaveProject(ctx, store.Project{Name: "app", Folders: []store.ProjectFolder{{NodeID: "nod_test", Path: hostedRepo, VCS: "git"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.SetProjectPolicy(ctx, id, &store.ProjectPolicy{NodeID: "nod_test", Repository: hostedRepo, Check: "regression", CIProbe: "regression", Finish: "commit", Branch: "main", Default: true}); err != nil {
		t.Fatal(err)
	}
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = h.store.CreateMission(ctx, domain.Mission{Title: privateGoal, AgentID: ag.ID}, "核对进度", nil, nil, "owner"); err != nil {
		t.Fatal(err)
	}
	return h, cmds
}

const privateGoal = "仅本人可见的事项"

func setTestNow(h *Hub, now time.Time) { h.SetClock(func() time.Time { return now }) }

func viaLocal(*http.Request) {}

func viaDomain(r *http.Request) {
	r.RemoteAddr = "192.0.2.10:443"
	r.Host = "alex.example.org"
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("Origin", "https://alex.example.org")
	r.AddCookie(&http.Cookie{Name: ownerCookieName, Value: "session-primary"})
}

func nextDispatch(t *testing.T, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
	t.Helper()
	select {
	case cmd := <-cmds:
		return cmd
	case <-time.After(3 * time.Second):
		t.Fatal("nothing reached the model")
	}
	return protocol.DispatchCommandParams{}
}

func say(t *testing.T, h *Hub, path string, body map[string]string, via func(*http.Request)) SendResult {
	t.Helper()
	w := webCall(t, h, "POST", path, body, via)
	var res SendResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		t.Fatalf("%s: %d %s", body["prompt"], w.Code, w.Body)
	}
	return res
}

// ownerTrace lists what a sentence left behind, without generated IDs.
func ownerTrace(t *testing.T, h *Hub) string {
	t.Helper()
	ctx := t.Context()
	var out []string
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, p := range projects {
		names[p.ID] = p.Name
		out = append(out, "项目 "+p.Name)
	}
	missions, err := h.store.ListMissions(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range missions {
		w, e := h.store.MissionWorkspace(ctx, m.ID, m.CurrentRevisionNo)
		c, ce := h.store.Control(ctx, m.ID)
		if e != nil || ce != nil {
			t.Fatal(e, ce)
		}
		out = append(out, fmt.Sprintf("事项 %s@%s %s %s", m.Title, names[w.ProjectID], c.Phase, c.Detail))
	}
	return strings.Join(out, "\n")
}

var generatedID = regexp.MustCompile(`\b(prj|mis|thr|trg)_[0-9A-Za-z-]+`)

// The same sentence must get the same answer and leave the same records,
// whether the owner types it on this machine or signs in from a phone.
func TestDomainOwnerIsAnsweredLikeLocalOwner(t *testing.T) {
	for _, tc := range []struct{ text, answer, trace string }{
		{"现在在做什么", privateGoal, ""},
		{"怎么样了", privateGoal, ""},
		{"新建项目，名为支付改造", "已创建项目 [支付改造](/projects/", "项目 支付改造"},
		{"等一小时后再继续整理日志", "已登记等待，条件是", "事项 等一小时后再继续整理日志@app waiting"},
		{"等 CI 过了接着做", "当前提交的本机完整回归通过", "事项 等 CI 过了接着做@app waiting"},
		{"cover 所有未完成的事项", "共 1 个未完成事项", ""},
		{"这个事项做完了吗", privateGoal, ""},
	} {
		t.Run(tc.text, func(t *testing.T) {
			hear := func(via func(*http.Request)) (string, string) {
				h, _ := ownerSite(t)
				before := ownerTrace(t, h)
				res := say(t, h, "/api/v1/intake/send", map[string]string{"prompt": tc.text}, via)
				if res.SessionID != "" {
					t.Error("a control sentence went to the model")
				}
				trace := ownerTrace(t, h)
				if tc.trace == "" && trace != before || !strings.Contains(trace, tc.trace) {
					t.Errorf("records: %s", trace)
				}
				return generatedID.ReplaceAllString(res.RouteAction+" "+res.StatusText, "$1"), trace
			}
			local, localTrace := hear(viaLocal)
			domain, domainTrace := hear(viaDomain)
			if !strings.Contains(local, tc.answer) || domain != local || domainTrace != localTrace {
				t.Errorf("answers differ\nlocal:  %s\ndomain: %s\nlocal left:\n%s\ndomain left:\n%s", local, domain, localTrace, domainTrace)
			}
		})
	}
}

func TestDomainOwnerLinksConversationToMission(t *testing.T) {
	h, _ := ownerSite(t)
	missions, err := h.store.ListMissions(t.Context(), 1)
	if err != nil || len(missions) != 1 {
		t.Fatal(missions, err)
	}
	ag, per, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	chat, err := h.store.UpsertChat(t.Context(), domain.Chat{Channel: "web", ExternalChatID: "main", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	th, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: "补充说明", Status: "completed", SlotState: domain.SlotReleased})
	if err != nil {
		t.Fatal(err)
	}
	link := func(via func(*http.Request)) *httptest.ResponseRecorder {
		return webCall(t, h, "POST", "/api/v1/missions/"+string(missions[0].ID)+"/threads", map[string]any{"thread_id": th.ID}, via)
	}
	addTestCollaborator(t, h)
	if w := link(asPrincipal("ops", "ops-token")); w.Code != 403 {
		t.Fatalf("collaborator linked a conversation: %d", w.Code)
	}
	if w := link(viaDomain); w.Code != 200 {
		t.Fatalf("domain owner: %d %s", w.Code, w.Body)
	}
}

func addTestCollaborator(t *testing.T, h *Hub) {
	t.Helper()
	owner := Principal{ID: "owner", Role: RoleOwner}
	for _, p := range []Principal{
		{ID: "ops", Role: RoleCollaborator, TokenHash: HashPrincipalToken("ops-token")},
		{ID: "watcher", Role: RoleViewer, TokenHash: HashPrincipalToken("watch-token")},
	} {
		if _, err := h.UpsertPrincipal(t.Context(), owner, p); err != nil {
			t.Fatal(err)
		}
	}
}

// Until a goal stops closing after its first passing step, chat on the private
// site must not reach the automatic check and commit by any route.
func TestDomainChatStaysOutOfHostedDelivery(t *testing.T) {
	const change = "把日志采样率调低"
	for _, tc := range []struct {
		name, prompt, cwd string
		wait              bool
	}{
		{name: "plain sentence", prompt: change},
		{name: "plain change in the checkout", prompt: change, cwd: hostedRepo},
		{name: "goal", prompt: change + "，持续推进"},
		{name: "goal in the checkout", prompt: change + "，负责到底", cwd: hostedRepo},
		{name: "wait", prompt: "等一小时后" + change, wait: true},
		{name: "wait in the checkout", prompt: "等一小时后" + change, cwd: hostedRepo, wait: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := func(via func(*http.Request)) (protocol.DispatchCommandParams, int) {
				h, cmds := ownerSite(t)
				res := say(t, h, "/api/v1/chat/send", map[string]string{"prompt": tc.prompt, "cwd": tc.cwd}, via)
				if tc.wait {
					if res.SessionID != "" {
						t.Fatal("did not wait")
					}
					setTestNow(h, h.now().Add(time.Hour+time.Second))
					h.tickControls(t.Context())
				}
				cmd := nextDispatch(t, cmds)
				missions, err := h.store.ListMissions(t.Context(), 10)
				if err != nil {
					t.Fatal(err)
				}
				return cmd, len(missions) - 1
			}
			local, _ := start(viaLocal)
			if local.ObserveRepo != hostedRepo || local.CWD != hostedRepo {
				t.Fatalf("local owner lost delivery: observe=%q cwd=%q", local.ObserveRepo, local.CWD)
			}
			domain, goals := start(viaDomain)
			if domain.ObserveRepo != "" {
				t.Fatalf("domain chat entered delivery of %s", domain.ObserveRepo)
			}
			if tc.wait != (goals == 1) {
				t.Fatalf("domain chat registered %d goals", goals)
			}
			if tc.wait && domain.CWD != hostedRepo {
				t.Fatalf("wait resumed in %q", domain.CWD)
			}
			if !tc.wait && tc.cwd == "" && (domain.CWD != "." || !domain.ChatNetwork) {
				t.Fatalf("plain sentence moved to %q, network=%v", domain.CWD, domain.ChatNetwork)
			}
		})
	}
}

func TestQuotaHandoffKeepsDomainChatOutOfDelivery(t *testing.T) {
	for name, via := range map[string]func(*http.Request){"local": viaLocal, "domain": viaDomain} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			ctx := t.Context()
			node, err := h.store.GetNode(ctx, "nod_test")
			if err != nil {
				t.Fatal(err)
			}
			node.Harnesses = append(node.Harnesses, domain.NodeHarness{Harness: domain.HarnessCC, Status: "ready"})
			if err = h.store.UpsertNode(ctx, node); err != nil {
				t.Fatal(err)
			}
			if _, err = h.UpdateModelTier(ctx, "workhorse", domain.ModelTier{IsDefault: true, Candidates: []domain.ModelCandidate{{Harness: domain.HarnessCodex}, {Harness: domain.HarnessCC}}}); err != nil {
				t.Fatal(err)
			}
			say(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把日志采样率调低", "cwd": hostedRepo, "tier": "workhorse"}, via)
			first := nextDispatch(t, cmds)
			h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: first.SessionID, EventType: protocol.EventSessionError, Payload: json.RawMessage(`{"error_class":"rate_limit","message":"quota"}`)})
			next := nextDispatch(t, cmds)
			if next.Harness == first.Harness {
				t.Fatalf("no handoff: %+v", next)
			}
			if want := map[string]string{"local": hostedRepo}[name]; first.ObserveRepo != want || next.ObserveRepo != want {
				t.Fatalf("observe before=%q after=%q, want %q", first.ObserveRepo, next.ObserveRepo, want)
			}
		})
	}
}

// An unanswered wait asks the owner. The phone can extend or cancel it, and any
// other reply ends it, so the work cannot run now and again when CI passes.
func TestDomainOwnerAnswersOverdueWait(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	reply := func(thread domain.ThreadID, text string) SendResult {
		t.Helper()
		return say(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": string(thread)}, viaDomain)
	}
	id := reply("", "等 CI 过了接着做").ThreadID
	th, err := h.store.GetThread(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	overdue := func(after time.Duration) store.MissionControl {
		t.Helper()
		setTestNow(h, h.now().Add(after))
		h.tickControls(ctx)
		c, e := h.store.Control(ctx, th.MissionID)
		if e != nil || !c.Asked || c.WaitID == "" {
			t.Fatalf("expected an open question: %+v %v", c, e)
		}
		return c
	}
	overdue(time.Hour)
	if res := reply(id, "再等两小时"); res.SessionID != "" || !strings.Contains(res.StatusText, "已延长等待") {
		t.Fatalf("extend: %+v", res)
	}
	wait := overdue(2 * time.Hour).WaitID
	reply(id, "直接继续")
	if cmd := nextDispatch(t, cmds); cmd.ThreadID != id || cmd.UserPrompt != "直接继续" || cmd.ObserveRepo != "" {
		t.Fatalf("reply: %+v", cmd)
	}
	tr, err := h.store.GetTrigger(ctx, wait)
	if err != nil || tr.Enabled {
		t.Fatalf("the replaced wait can still fire: %+v %v", tr, err)
	}
}

// Every other sender may talk to Alex, or not even that, but no one else gets
// the owner's progress, projects, goals or waits.
func TestOnlyTheOwnerIsHeardAsOwner(t *testing.T) {
	remote := func(id, token string) func(*http.Request) {
		return func(r *http.Request) {
			r.RemoteAddr = remotePeer
			asPrincipal(id, token)(r)
		}
	}
	senders := []struct {
		name    string
		private bool
		body    map[string]string
		edit    func(*http.Request)
		code    int
	}{
		{name: "域名未登录", private: true, code: 401, edit: func(r *http.Request) { viaDomain(r); r.Header.Del("Cookie") }},
		{name: "只读远程", code: 403, edit: remote("watcher", "watch-token")},
		{name: "远程无令牌", code: 403, edit: func(r *http.Request) { r.RemoteAddr = remotePeer }},
		{name: "远程协作者", code: 200, edit: remote("ops", "ops-token")},
		{name: "本机上的协作者", code: 200, edit: asPrincipal("ops", "ops-token")},
		{name: "命令行", code: 200, body: map[string]string{"channel": "cli"}, edit: func(r *http.Request) { r.Header.Del("X-Alex-Web"); r.Header.Del("Origin") }},
		{name: "命令行自称网页", code: 200, body: map[string]string{"channel": "web", "ownerBinding": webOwner}, edit: viaLocal},
	}
	for _, bound := range []bool{true, false} {
		for _, from := range senders {
			t.Run(fmt.Sprintf("%s/飞书已绑定=%v", from.name, bound), func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				if !from.private {
					h.cfg.PrivateWeb = nil
					h.cfg.ListenAddr, h.cfg.ListenAddrs = "127.0.0.1:18430", []string{"127.0.0.1:18430", "100.64.0.10:18430"}
				}
				if !bound {
					if err := h.store.SetSystemState(t.Context(), feishuConfigKey, "{}"); err != nil {
						t.Fatal(err)
					}
				}
				if (feishuOwnerBinding(h.GetFeishuConfig(t.Context())) != "") != bound {
					t.Fatal("wrong fixture")
				}
				before := ownerTrace(t, h)
				for _, text := range []string{"现在在做什么", "怎么样了", "新建项目，名为支付改造", "等一小时后再继续整理日志", "把日志采样率调低，持续推进"} {
					body := map[string]string{"prompt": text, "cwd": hostedRepo}
					for k, v := range from.body {
						body[k] = v
					}
					w := webCall(t, h, "POST", "/api/v1/intake/send", body, from.edit)
					if w.Code != from.code || strings.Contains(w.Body.String(), privateGoal) {
						t.Fatalf("%s: %d %s", text, w.Code, w.Body)
					}
					var res SendResult
					if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.SessionID == "" {
						continue
					}
					cmd := nextDispatch(t, cmds)
					if cmd.ObserveRepo != "" || cmd.ChatNetwork {
						t.Fatalf("%s: ran with owner access", text)
					}
					h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage("{}")})
				}
				if after := ownerTrace(t, h); after != before {
					t.Fatalf("left behind:\n%s", after)
				}
			})
		}
	}
}

func TestVerifiedOwnerBinding(t *testing.T) {
	h, _ := ownerSite(t)
	ctx := t.Context()
	cfg := h.GetFeishuConfig(ctx)
	dm := feishuOwnerBinding(cfg)
	other := cfg
	other.AppID = "another_bot"
	for binding, want := range map[string]bool{
		webOwner: true, dm: true,
		"": false, "web": false, "ou_owner": false, "local-web": false, feishuOwnerBinding(other): false,
	} {
		if h.verifiedOwner(ctx, binding) != want {
			t.Errorf("bound Feishu, %q: want %v", binding, want)
		}
	}
	if err := h.store.SetSystemState(ctx, feishuConfigKey, "{}"); err != nil {
		t.Fatal(err)
	}
	for binding, want := range map[string]bool{webOwner: true, dm: false, "": false} {
		if h.verifiedOwner(ctx, binding) != want {
			t.Errorf("no Feishu, %q: want %v", binding, want)
		}
	}
}

// Group chats, other people and other bots are not the owner. Neither the
// owner's own DM nor the private site may enter delivery yet.
func TestOtherSendersInFeishuAndDeliveryScope(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	cfg := h.GetFeishuConfig(ctx)
	dm := feishuOwnerBinding(cfg)
	_, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	botCfg := cfg
	botCfg.AppID, botCfg.AllowedChatIDs = "another_bot", []string{"oc_group"}
	bot := &botConnection{spec: botSpec{Persona: per.Name}, scope: domain.ComputeHash(feishuOwnerBinding(botCfg), string(per.ID)), cfg: botCfg, client: &fakeFeishuSender{}}
	h.feishuMgr.bots = map[string]*botConnection{bot.scope: bot}
	for _, tc := range []struct {
		name string
		ev   FeishuInboundEvent
		want bool
	}{
		{"本人私聊", FeishuInboundEvent{ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", ownerBinding: dm}, true},
		{"群聊", FeishuInboundEvent{ChatID: "oc_group", ChatType: "group", SenderID: "ou_owner", ownerBinding: dm, IsMention: true}, false},
		{"别人的私聊", FeishuInboundEvent{ChatID: "oc_other", ChatType: "p2p", SenderID: "ou_other", ownerBinding: dm}, false},
		{"没有核验过的私聊", FeishuInboundEvent{ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner"}, false},
		{"别的机器人的私聊", FeishuInboundEvent{ChatID: "oc_bot", ChatType: "p2p", SenderID: "ou_owner", ownerBinding: feishuOwnerBinding(botCfg), bot: bot}, false},
		{"别的机器人的群", FeishuInboundEvent{ChatID: "oc_group", ChatType: "group", SenderID: "ou_owner", ownerBinding: dm, IsMention: true, bot: bot}, false},
	} {
		tc.ev.MessageID, tc.ev.MsgType, tc.ev.Text = "om_"+tc.name, "text", "怎么样了"
		res, e := h.HandleFeishuInbound(ctx, tc.ev)
		if e != nil || res.StatusText == "" || strings.Contains(res.StatusText, privateGoal) != tc.want {
			t.Errorf("%s: %+v %v", tc.name, res, e)
		}
		tc.ev.MessageID, tc.ev.Text = tc.ev.MessageID+"2", "新任务，整理一下日志"
		if _, e = h.HandleFeishuInbound(ctx, tc.ev); e != nil {
			t.Fatal(tc.name, e)
		}
		cmd := nextDispatch(t, cmds)
		if quoted := strings.Contains(cmd.UserPrompt, "<external_data"); quoted == tc.want || cmd.ChatNetwork != tc.want || (cmd.PermissionMode == domain.PermPlan) == tc.want {
			t.Errorf("%s: network=%v mode=%s prompt=%q", tc.name, cmd.ChatNetwork, cmd.PermissionMode, cmd.UserPrompt)
		}
		h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage("{}")})
	}
	say(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理一下日志"}, viaLocal)
	th, err := h.store.GetThread(ctx, nextDispatch(t, cmds).ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		req  SendRequest
		want bool
	}{
		{"本机", SendRequest{ownerBinding: webOwner}, true},
		{"域名", SendRequest{ownerBinding: webOwner, remoteWebOwner: true}, false},
		{"飞书本人私聊", SendRequest{ownerBinding: dm}, false},
		{"没有身份", SendRequest{}, false},
	} {
		if got := h.observeProject(ctx, tc.req, th, &protocol.DispatchCommandParams{CWD: hostedRepo}, "nod_test"); (got.ID != "") != tc.want {
			t.Errorf("%s 进入自动检查 = %v, want %v", tc.name, got.ID != "", tc.want)
		}
	}
}
