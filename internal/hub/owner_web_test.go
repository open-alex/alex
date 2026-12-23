package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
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

type sayFunc func(t *testing.T, h *Hub, thread domain.ThreadID, text string) SendResult

func sayOnWeb(via func(*http.Request)) sayFunc {
	return func(t *testing.T, h *Hub, thread domain.ThreadID, text string) SendResult {
		t.Helper()
		path := "/api/v1/intake/send"
		if thread != "" {
			path = "/api/v1/chat/send"
		}
		return say(t, h, path, map[string]string{"prompt": text, "thread_id": string(thread)}, via)
	}
}

func sayInFeishu(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
	t.Helper()
	res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{
		MessageID: domain.NewID("om"), ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text,
		ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context())),
	})
	if err != nil {
		t.Fatal(text, err)
	}
	return res
}

var ownerEntries = map[string]sayFunc{"本机": sayOnWeb(viaLocal), "域名": sayOnWeb(viaDomain), "飞书": sayInFeishu}

// finishReply lets the model answer, so the next sentence has a free slot.
func finishReply(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams) {
	t.Helper()
	for _, ev := range []protocol.NodeEventParams{
		{EventType: protocol.EventSessionStarted, Payload: json.RawMessage(`{"cli_session_ref":"native-` + string(cmd.SessionID) + `"}`)},
		{EventType: protocol.EventAssistantMessage, Payload: json.RawMessage(`{"text":"好的","command_id":"` + cmd.CommandID + `"}`)},
		{EventType: protocol.EventSessionCompleted, Payload: json.RawMessage(`{"command_id":"` + cmd.CommandID + `"}`)},
	} {
		ev.SessionID = cmd.SessionID
		h.handleNodeEvent(t.Context(), ev)
	}
}

func messagesIn(t *testing.T, h *Hub, id domain.ThreadID) []domain.Message {
	t.Helper()
	msgs, err := h.store.ListMessages(t.Context(), id, 50)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func addMission(t *testing.T, h *Hub, title string) domain.MissionID {
	t.Helper()
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: title, AgentID: ag.ID}, title, nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	return m.ID
}

// Work that happens to mention progress, waiting or being done is still work.
// It reaches the model in the owner's words and stays in the conversation.
func TestWorkIsNotMistakenForAQuestionAboutProgress(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addMission(t, h, "登录页")
			addMission(t, h, "支付改造")
			var last domain.ThreadID
			heard := func(thread domain.ThreadID, text string) {
				t.Run(text, func(t *testing.T) {
					res := tell(t, h, thread, text)
					if res.SessionID == "" {
						t.Fatalf("never reached the model: %s", res.StatusText)
					}
					cmd := nextDispatch(t, cmds)
					if msgs := messagesIn(t, h, res.ThreadID); cmd.UserPrompt != text || msgs[len(msgs)-1].Content != text {
						t.Errorf("model got %q", cmd.UserPrompt)
					}
					finishReply(t, h, cmd)
					last = res.ThreadID
				})
			}
			for _, text := range []string{
				"写一份本周项目进展周报",
				"看一下 status 接口为什么返回 500",
				"登录页修好了吗？另外看下支付页的报错",
				"从哪能看到任务整体进度",
				"把告警、慢查询等事项整理成一份清单",
				"给登录页等三个事项各写一句说明",
				"把 circle 图标等素材整理好，再写一份说明",
				"等一下再弄",
				"任务做完了吗",
				"上次为什么改",
				"把会话有效期延长 7 天，再补个测试",
				"把 token 过期时间延长 30 天，之后再补测试",
				"把会话过期时间延长 2 小时，再加个提示",
				"把重试间隔改成等 3 秒后再试",
				"实现订单超时：等 30 分钟后自动取消",
			} {
				heard("", text)
			}
			if name != "飞书" {
				heard(last, "看看哪些还没做，按优先级排一下")
				heard(last, "把哪些还没完成的接口补上文档")
			}
		})
	}
}

// The code may be told to wait, and so may Alex. The latter still parks the work.
func TestAskingAlexToWaitStillParksTheWork(t *testing.T) {
	for _, text := range []string{
		"等一小时后再整理日志", "接口超时，等 10 分钟后再试", "实现登录页，等 1 小时后再部署", "改好了：等 2 小时后再发布",
		"推迟 2 小时再发布", "发布改成等一小时后再做", "发布等一小时后再做", "有效期延长 7 天的改动，等两小时后再合并",
	} {
		h, _ := ownerSite(t)
		if res := say(t, h, "/api/v1/intake/send", map[string]string{"prompt": text}, viaLocal); res.SessionID != "" || !strings.HasPrefix(res.StatusText, "已登记等待") {
			t.Errorf("%s was started at once: %+v", text, res)
		}
	}
}

// Inside a conversation a short question is about the work there, which Alex
// cannot describe. Only a question that names the whole is answered in place.
func TestShortQuestionsStayInTheirConversation(t *testing.T) {
	for name, tell := range map[string]sayFunc{"本机": ownerEntries["本机"], "域名": ownerEntries["域名"]} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			id := tell(t, h, "", "把日志采样率调低").ThreadID
			finishReply(t, h, nextDispatch(t, cmds))
			for _, text := range []string{"好了吗", "怎么样了", "跑完了吗？", "跑完没", "还在跑吗", "状态", "status", "有什么要我确认的吗", "这个任务做完了吗", "任务完成了吗", "上次为什么改"} {
				if res := tell(t, h, id, text); res.ThreadID != id || res.SessionID == "" {
					t.Fatalf("%s was answered over the conversation's head: %s", text, res.StatusText)
				}
				if cmd := nextDispatch(t, cmds); cmd.ThreadID != id || cmd.UserPrompt != text {
					t.Fatalf("%s: %+v", text, cmd)
				} else {
					finishReply(t, h, cmd)
				}
			}
			for _, text := range []string{"现在在做什么，哪些做了，哪些还没做", "整体进度", "有没有需要我处理的"} {
				if res := tell(t, h, id, text); res.ThreadID != id || res.SessionID != "" || !strings.Contains(res.StatusText, privateGoal) {
					t.Fatalf("%s: %+v", text, res)
				}
			}
			// Nothing ran in these two, so there is no work of their own to ask about.
			day := tell(t, h, "", "进展如何").ThreadID
			if res := tell(t, h, day, "怎么样了"); res.ThreadID != day || res.SessionID != "" || !strings.Contains(res.StatusText, privateGoal) {
				t.Fatalf("the day's answers: %+v", res)
			}
			wait := tell(t, h, "", "等一小时后再继续整理日志").ThreadID
			if res := tell(t, h, wait, "怎么样了"); res.ThreadID != wait || res.SessionID != "" {
				t.Fatalf("asking about a wait started the work: %+v", res)
			}
		})
	}
}

// Without anything to tie the sentence to, answering "no linked mission" or
// refusing the wait only loses it.
func TestSentencesAlexCannotPlaceGoToTheModel(t *testing.T) {
	for name, via := range map[string]func(*http.Request){"本机": viaLocal, "域名": viaDomain} {
		t.Run(name, func(t *testing.T) {
			cmds := make(chan protocol.DispatchCommandParams, 8)
			h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, cmds)
			t.Cleanup(func() { h.StopFeishu(context.Background()) })
			h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
			for _, text := range []string{"任务做完了吗", "等 CI 过了接着做", "等前一件发完版再开始", "等 0 分钟后再开始"} {
				res := say(t, h, "/api/v1/intake/send", map[string]string{"prompt": text}, via)
				if res.SessionID == "" {
					t.Fatalf("%q: %+v", text, res)
				}
				finishReply(t, h, nextDispatch(t, cmds))
			}
		})
	}
	t.Run("一件事项加一条无关的对话", func(t *testing.T) {
		h, cmds := ownerSite(t)
		say(t, h, "/api/v1/intake/send", map[string]string{"prompt": "整理值班手册"}, viaLocal)
		nextDispatch(t, cmds)
		if res := say(t, h, "/api/v1/intake/send", map[string]string{"prompt": "任务做完了吗"}, viaLocal); res.SessionID == "" {
			t.Fatalf("answered about an unrelated mission: %s", res.StatusText)
		}
	})
	t.Run("那条无关的对话已经结束", func(t *testing.T) {
		h, cmds := ownerSite(t)
		say(t, h, "/api/v1/intake/send", map[string]string{"prompt": "整理值班手册"}, viaLocal)
		finishReply(t, h, nextDispatch(t, cmds))
		for _, text := range []string{"这个任务做完了吗", "任务完成了吗", "上次为什么改"} {
			res := say(t, h, "/api/v1/intake/send", map[string]string{"prompt": text}, viaLocal)
			if res.SessionID == "" {
				t.Fatalf("%s was answered about an unrelated mission: %s", text, res.StatusText)
			}
			finishReply(t, h, nextDispatch(t, cmds))
		}
	})
	t.Run("前一件有好几件", func(t *testing.T) {
		h, _ := ownerSite(t)
		addMission(t, h, "支付改造")
		addMission(t, h, "登录改造")
		text := "等支付改造和登录改造这两个事项完成后再发版"
		res := say(t, h, "/api/v1/intake/send", map[string]string{"prompt": text}, viaLocal)
		msgs := messagesIn(t, h, res.ThreadID)
		if res.SessionID != "" || len(msgs) != 2 || msgs[0].Content != text || !strings.Contains(msgs[1].Content, "支付改造") || !strings.Contains(msgs[1].Content, "登录改造") {
			t.Fatalf("a sentence that says to wait must not start: %+v %+v", res, msgs)
		}
	})
}

// The question and the answer can be found again, in one conversation per day
// for the web and one for Feishu, and neither turns into work.
func TestProgressQuestionsAreKeptOnePerDay(t *testing.T) {
	h, cmds := ownerSite(t)
	ask := ownerEntries
	first := ask["本机"](t, h, "", "现在在做什么")
	msgs := messagesIn(t, h, first.ThreadID)
	if len(msgs) != 2 || msgs[0].Content != "现在在做什么" || msgs[0].SenderID != "web" || !strings.Contains(msgs[1].Content, first.StatusText) || !strings.HasPrefix(msgs[1].Content, "截至 "+h.now().Local().Format("01-02 15:04")) {
		t.Fatalf("not kept: %+v", msgs)
	}
	if again := ask["域名"](t, h, "", "进度怎么样了？"); again.ThreadID != first.ThreadID || len(messagesIn(t, h, first.ThreadID)) != 4 {
		t.Fatalf("a second question opened another conversation: %+v", again)
	}
	dm := ask["飞书"](t, h, "", "现在在做什么")
	if msgs := messagesIn(t, h, dm.ThreadID); dm.ThreadID == first.ThreadID || len(msgs) != 2 || msgs[0].SenderID != "feishu" || msgs[0].ExternalMsgID == "" {
		t.Fatalf("Feishu: %+v %+v", dm, msgs)
	}
	if again := ask["飞书"](t, h, "", "进展如何"); again.ThreadID != dm.ThreadID {
		t.Fatal("Feishu opened another conversation")
	}
	threads, err := h.store.ListThreads(t.Context(), 10)
	if err != nil || len(threads) != 2 || threads[0].ID != dm.ThreadID {
		t.Fatalf("%+v %v", threads, err)
	}
	// The one from Feishu opens on the web with the owner's own access.
	if !h.localProfileAllowed(t.Context(), threads[0]) {
		t.Fatal("the owner is a stranger in their own Feishu conversation")
	}

	// Work started in that conversation takes it over.
	ask["本机"](t, h, first.ThreadID, "把日志采样率调低")
	finishReply(t, h, nextDispatch(t, cmds))
	second := ask["本机"](t, h, "", "现在在做什么")
	if second.ThreadID == first.ThreadID {
		t.Fatal("a question was filed under a task")
	}
	setTestNow(h, h.now().Add(24*time.Hour))
	if next := ask["本机"](t, h, "", "现在在做什么"); next.ThreadID == second.ThreadID {
		t.Fatal("yesterday's conversation is still growing")
	}
	select {
	case cmd := <-cmds:
		t.Fatalf("a question woke the model: %q", cmd.UserPrompt)
	default:
	}
}

// With nothing running, the answer still says so in plain words, names what
// finished last, and never lists its own earlier answers as work.
func TestProgressAnswerWhenNothingRuns(t *testing.T) {
	entries := maps.Clone(ownerEntries)
	entries["命令行"] = func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
		t.Helper()
		return say(t, h, "/api/v1/intake/send", map[string]string{"prompt": text, "channel": "cli"}, func(r *http.Request) {
			r.Header.Del("X-Alex-Web")
			r.Header.Del("Origin")
		})
	}
	entries["飞书 lark-cli"] = func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
		t.Helper()
		cfg := h.GetFeishuConfig(t.Context())
		cfg.Mode = "lark_cli"
		if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: domain.NewID("om"), ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for name, ask := range entries {
		t.Run(name, func(t *testing.T) {
			cmds := make(chan protocol.DispatchCommandParams, 8)
			h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, cmds)
			t.Cleanup(func() { h.StopFeishu(context.Background()) })
			h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
			ask(t, h, "", "整理值班手册")
			finishReply(t, h, nextDispatch(t, cmds))
			ask(t, h, "", "现在在做什么")
			res := ask(t, h, "", "现在在做什么")
			if res.SessionID != "" || !strings.Contains(res.StatusText, "现在没有在") || !strings.Contains(res.StatusText, "整理值班手册 · 已结束") || strings.Contains(res.StatusText, "槽位") || strings.Contains(res.StatusText, "问进度") {
				t.Fatalf("%+v", res)
			}
			if owner := !strings.Contains(name, "行") && !strings.Contains(name, "cli"); owner != strings.Contains(res.StatusText, "也没有在等你的") {
				t.Fatalf("only the owner's answer covers what waits for the owner: %s", res.StatusText)
			}
			if len(messagesIn(t, h, res.ThreadID)) != 4 {
				t.Fatal("not kept")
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
	openFeishuGroup(t, h, "oc_group")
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
		at := ""
		if tc.ev.IsMention {
			at = "@_user_1 " // what Feishu puts where a group mentions the bot
		}
		tc.ev.MessageID, tc.ev.MsgType, tc.ev.Text = "om_"+tc.name, "text", at+"怎么样了"
		res, e := h.HandleFeishuInbound(ctx, tc.ev)
		if tc.ev.SenderID != "ou_owner" {
			if e != nil || res.StatusText != "" || res.ThreadID != "" {
				t.Errorf("%s: %+v %v", tc.name, res, e)
			}
			continue
		}
		if e != nil || res.StatusText == "" || strings.Contains(res.StatusText, privateGoal) != tc.want {
			t.Errorf("%s: %+v %v", tc.name, res, e)
		}
		tc.ev.MessageID, tc.ev.Text = tc.ev.MessageID+"2", at+"新任务，整理一下日志"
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
