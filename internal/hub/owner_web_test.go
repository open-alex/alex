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
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func privateTestHub(t *testing.T) *Hub {
	t.Helper()
	h := stagingHub(t)
	letHimIn(t, h)
	return h
}

// letHimIn has a Hub know the owner on the page he opens from outside.
func letHimIn(t *testing.T, h *Hub) {
	t.Helper()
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
	h, _, cmds := phoneSite(t)
	return h, cmds
}

// phoneSite is ownerSite with what Feishu gets to see.
func phoneSite(t *testing.T) (*Hub, *mockFeishuOpenAPI, <-chan protocol.DispatchCommandParams) {
	t.Helper()
	ctx := t.Context()
	mock := newMockFeishuOpenAPI(t)
	cmds := make(chan protocol.DispatchCommandParams, 8)
	h, _ := setupFeishuHubWithDispatch(t, mock, false, cmds)
	inSettings(t, h, "auto")
	t.Cleanup(func() { h.StopFeishu(context.Background()) })
	h.cfg.HomeDir = t.TempDir()
	h.nodes.patience = 20 * time.Millisecond // nobody is there to answer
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
	return h, mock, cmds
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
	case <-time.After(patient(3 * time.Second)):
		t.Fatal("nothing reached the model")
	}
	return protocol.DispatchCommandParams{}
}

func speak(t *testing.T, h *Hub, path string, body map[string]string, via func(*http.Request)) SendResult {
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

// The same request must get the same answer and leave the same records, whether
// the owner types it on this machine or signs in from a phone.
func TestDomainOwnerIsAnsweredLikeLocalOwner(t *testing.T) {
	const status, request = "alex_mission_status", ownerRequestTool
	for _, tc := range []struct {
		text, tool    string
		args          map[string]any
		answer, trace string
	}{
		{"现在在做什么", status, map[string]any{"all": true}, privateGoal, ""},
		{"怎么样了", status, nil, privateGoal, ""},
		{"新建项目，名为支付改造", request, map[string]any{"action": "create_project", "name": "支付改造"}, "已创建项目 [支付改造](/projects/", "项目 支付改造"},
		{"等一小时后再继续整理日志", request, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "继续整理日志"}, "10:00 接着做：继续整理日志", "事项 等一小时后再继续整理日志@app waiting"},
		{"等 CI 过了接着做", request, map[string]any{"action": "wait", "until": "ci", "then": "接着做"}, "当前提交的本机完整回归通过", "事项 等 CI 过了接着做@app waiting"},
		{"cover 所有未完成的事项", request, map[string]any{"action": "take_over"}, "没完成的有 1 件", ""},
		{"这个事项做完了吗", status, map[string]any{"mission_id": "唯一的事项"}, privateGoal, ""},
	} {
		t.Run(tc.text, func(t *testing.T) {
			hear := func(via func(*http.Request)) (string, string) {
				h, cmds := ownerSite(t)
				before := ownerTrace(t, h)
				speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": tc.text}, via)
				cmd := nextDispatch(t, cmds)
				if trace := ownerTrace(t, h); trace != before || cmd.UserPrompt != tc.text {
					t.Errorf("Alex acted before the model understood %q: %s", cmd.UserPrompt, trace)
				}
				args := maps.Clone(tc.args)
				if args["mission_id"] != nil {
					missions, err := h.store.ListMissions(t.Context(), 1)
					if err != nil {
						t.Fatal(err)
					}
					args["mission_id"] = missions[0].ID
				}
				out, refused := calls(t, h, cmd, tc.tool, args)
				if refused != "" {
					t.Fatal(refused)
				}
				trace := ownerTrace(t, h)
				if tc.trace == "" && trace != before || !strings.Contains(trace, tc.trace) {
					t.Errorf("records: %s", trace)
				}
				return generatedID.ReplaceAllString(fmt.Sprint(out["report"], out["receipt"]), "$1"), trace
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
		return speak(t, h, path, map[string]string{"prompt": text, "thread_id": string(thread)}, via)
	}
}

// newOnWeb says something on the home page after he has chosen to begin anew.
func newOnWeb(via func(*http.Request)) sayFunc {
	return func(t *testing.T, h *Hub, thread domain.ThreadID, text string) SendResult {
		t.Helper()
		if thread != "" {
			return sayOnWeb(via)(t, h, thread, text)
		}
		w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]any{"prompt": text, "force_new_session": true}, via)
		var res SendResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatalf("%s: %d %s", text, w.Code, w.Body)
		}
		return res
	}
}

// newEntries say something that he begins anew with.
var newEntries = map[string]sayFunc{"本机": newOnWeb(viaLocal), "域名": newOnWeb(viaDomain), "飞书": func(t *testing.T, h *Hub, thread domain.ThreadID, text string) SendResult {
	t.Helper()
	return sayInFeishu(t, h, thread, "/new "+text)
}}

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
	answers(t, h, cmd, "好的")
}

func answers(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, text string) {
	t.Helper()
	end, err := json.Marshal(struct {
		Command string `json:"command_id"`
		protocol.ProjectReport
	}{cmd.CommandID, unchanged(h, cmd)})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []protocol.NodeEventParams{
		{EventType: protocol.EventSessionStarted, Payload: json.RawMessage(`{"cli_session_ref":"native-` + string(cmd.SessionID) + `"}`)},
		{EventType: protocol.EventAssistantMessage, Payload: json.RawMessage(`{"text":"` + text + `","command_id":"` + cmd.CommandID + `"}`)},
		{EventType: protocol.EventSessionCompleted, Payload: end},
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

// What a sentence means is up to the model, whatever words are in it. Every one of
// these reaches it as it was said, in its conversation, and Alex does nothing on
// its own. Each used to be answered or carried out by the Hub, or nearly so.
func TestWordsAreLeftToTheModel(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			t.Parallel() // some hundred turns for each entry
			h, cmds := ownerSite(t)
			addMission(t, h, "登录页")
			addMission(t, h, "支付改造")
			before := ownerTrace(t, h)
			var last domain.ThreadID
			heard := func(thread domain.ThreadID, text string) {
				res := tell(t, h, thread, text)
				if res.SessionID == "" || thread != "" && res.ThreadID != thread {
					t.Fatalf("%q never reached the model: %+v", text, res)
				}
				cmd := nextDispatch(t, cmds)
				if msgs := messagesIn(t, h, res.ThreadID); cmd.UserPrompt != text || msgs[len(msgs)-1].Content != text {
					t.Errorf("model got %q", cmd.UserPrompt)
				}
				finishReply(t, h, cmd)
				last = res.ThreadID
			}
			for _, text := range ownerSentences {
				heard("", text)
			}
			if name != "飞书" {
				heard(last, "看看哪些还没做，按优先级排一下")
				for _, text := range ownerSentences {
					heard(last, text)
					if strings.Contains(text, "进度") {
						heard("", text) // a page keeps to the last conversation, so begin another now and then
					}
				}
			}
			if after := ownerTrace(t, h); after != before {
				t.Errorf("Alex acted on the words alone\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

var ownerSentences = []string{
	// 干活的话，里面恰好有“进度”“等”“完成”
	"写一份本周项目进展周报", "看一下 status 接口为什么返回 500", "登录页修好了吗？另外看下支付页的报错", "从哪能看到任务整体进度",
	"把告警、慢查询等事项整理成一份清单", "给登录页等三个事项各写一句说明", "把 circle 图标等素材整理好，再写一份说明", "等一下再弄",
	"把会话有效期延长 7 天，再补个测试", "把 token 过期时间延长 30 天，之后再补测试", "把会话过期时间延长 2 小时，再加个提示",
	"把重试间隔改成等 3 秒后再试", "实现订单超时：等 30 分钟后自动取消", "把哪些还没完成的接口补上文档", "写个进度条组件",
	"继续帮我把这句话翻译成法语", "不要继续推进", "列出「持续推进」的同义词", "这个版本需要推进到哪里？", "先不推进这个任务",
	"不要帮我 cover 所有没完成的任务", "解释一下“接手所有任务”", "这个事项是完结了吗，没完成就接着做", "上次为什么改？帮我再改回去",
	"请等 CI 跑完再继续", "正在修复进度展示的错误", "进度更新一下文档", "给个进度条", "昨晚的构建怎么样了", "这个状态是什么",
	// 问进度、问做完没有、问为什么
	"任务做完了吗", "上次为什么改", "任务完成了吗", "进度怎么样了", "跑完了吗", "好了吗", "有没有需要我处理的", "当前任务进度", "整体进度",
	// 交代目标、等待、接手、建项目
	"继续帮我把这个项目做好", "持续推进本期任务", "请帮我跟进发版", "这件事负责到底",
	"帮我 cover 现在所有没完成的任务吧，我要睡觉了", "接手全部未完成的事项", "请照看剩下的任务",
	"等一小时后再整理日志", "接口超时，等 10 分钟后再试", "实现登录页，等 1 小时后再部署", "改好了：等 2 小时后再发布",
	"推迟 2 小时再发布", "发布改成等一小时后再做", "有效期延长 7 天的改动，等两小时后再合并",
	"再等 2 小时", "继续等30分钟", "取消等待", "等 CI 过了接着做", "等 abc1234 合入 main 后再验收", "等前一件发完版再开始", "等 0 分钟后再开始",
	"新建项目，名为支付改造", "开始做一个新任务，先帮我创建一个项目",
}

// Inside a conversation a short question is about the work there. Its model
// answers, and can look up what the whole stands like.
func TestShortQuestionsStayInTheirConversation(t *testing.T) {
	for name, tell := range map[string]sayFunc{"本机": newEntries["本机"], "域名": newEntries["域名"]} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			id := tell(t, h, "", "把日志采样率调低").ThreadID
			finishReply(t, h, nextDispatch(t, cmds))
			asked := func(id domain.ThreadID, text string) protocol.DispatchCommandParams {
				t.Helper()
				if res := tell(t, h, id, text); res.ThreadID != id || res.SessionID == "" {
					t.Fatalf("%s was answered over the conversation's head: %s", text, res.StatusText)
				}
				cmd := nextDispatch(t, cmds)
				if cmd.ThreadID != id || cmd.UserPrompt != text {
					t.Fatalf("%s: %+v", text, cmd)
				}
				return cmd
			}
			for _, text := range []string{"好了吗", "怎么样了", "跑完了吗？", "跑完没", "还在跑吗", "状态", "status", "有什么要我确认的吗", "这个任务做完了吗", "任务完成了吗", "上次为什么改"} {
				finishReply(t, h, asked(id, text))
			}
			for _, text := range []string{"现在在做什么，哪些做了，哪些还没做", "整体进度", "有没有需要我处理的"} {
				cmd := asked(id, text)
				if out, refused := calls(t, h, cmd, "alex_mission_status", map[string]any{"all": true}); refused != "" || !strings.Contains(out["report"].(string), privateGoal) {
					t.Fatalf("%s: %v %s", text, out, refused)
				}
				finishReply(t, h, cmd)
			}
			// Asking about a wait must not end it.
			wait := tell(t, h, "", "等一小时后再继续整理日志").ThreadID
			cmd := nextDispatch(t, cmds)
			if wait == id {
				t.Fatal("the wait landed in another conversation")
			}
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "继续整理日志"})
			finishReply(t, h, cmd)
			cmd = asked(wait, "怎么样了")
			if out, refused := calls(t, h, cmd, "alex_mission_status", nil); refused != "" || !strings.Contains(out["report"].(string), "等待") {
				t.Fatalf("%v %s", out, refused)
			}
			finishReply(t, h, cmd)
			if c, err := h.store.Control(t.Context(), mustThread(t, h, wait).MissionID); err != nil || c.WaitID == "" || c.Phase != "waiting" {
				t.Fatalf("asking about a wait ended it: %+v %v", c, err)
			}
		})
	}
}

// If two things could be meant, nothing is registered for either of them. The
// model gets both names to ask with.
func TestWaitForOneOfTwoAsksWhich(t *testing.T) {
	h, cmds := ownerSite(t)
	addMission(t, h, "支付改造")
	addMission(t, h, "登录改造")
	speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "等支付改造和登录改造这两个事项完成后再发版"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	before := ownerTrace(t, h)
	if _, refused := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wait", "until": "mission", "then": "发版"}); !strings.Contains(refused, "mission_id") {
		t.Fatal(refused)
	}
	out, _ := calls(t, h, cmd, "alex_mission_status", map[string]any{"all": true})
	ids := map[string]string{}
	for _, row := range out["list"].([]any) {
		row := row.(map[string]any)
		ids[row["title"].(string)], _ = row["mission_id"].(string)
	}
	if !strings.HasPrefix(ids["支付改造"], "mis_") || !strings.HasPrefix(ids["登录改造"], "mis_") {
		t.Fatal(out)
	}
	if after := ownerTrace(t, h); after != before {
		t.Fatalf("left behind:\n%s", after)
	}
}

// The question and the answer can be found again, in one conversation for all
// entries and all days, and neither turns into work.
func TestProgressQuestionsAreKeptInOneConversation(t *testing.T) {
	h, cmds := ownerSite(t)
	progressAsked(t, h, "现在在做什么", "进度怎么样了？", "进展如何")
	ask := ownerEntries
	first := ask["本机"](t, h, "", "现在在做什么")
	msgs := messagesIn(t, h, first.ThreadID)
	if len(msgs) != 2 || msgs[0].Content != "现在在做什么" || msgs[0].SenderID != "web" || !strings.Contains(msgs[1].Content, first.StatusText) || !strings.HasSuffix(msgs[1].Content, "\n\n截至 "+h.now().Local().Format("01-02 15:04")) {
		t.Fatalf("not kept: %+v", msgs)
	}
	if first.StatusText != msgs[1].Content {
		t.Fatalf("the page shows the answer without its time: %q", first.StatusText)
	}
	if again := ask["域名"](t, h, "", "进度怎么样了？"); again.ThreadID != first.ThreadID || len(messagesIn(t, h, first.ThreadID)) != 4 {
		t.Fatalf("a second question opened another conversation: %+v", again)
	}
	dm := ask["飞书"](t, h, "", "现在在做什么")
	if msgs := messagesIn(t, h, dm.ThreadID); dm.ThreadID != first.ThreadID || len(msgs) != 6 || msgs[4].SenderID != "feishu" || msgs[4].ExternalMsgID == "" {
		t.Fatalf("Feishu: %+v %+v", dm, msgs)
	}
	setTestNow(h, h.now().Add(50*time.Hour))
	if again := ask["飞书"](t, h, "", "进展如何"); again.ThreadID != first.ThreadID {
		t.Fatal("two days later Feishu opened another conversation")
	}
	threads, err := h.store.ListThreads(t.Context(), 10)
	if err != nil || len(threads) != 1 || threads[0].Title != "问进度" {
		t.Fatalf("%+v %v", threads, err)
	}
	// It opens on the web with the owner's own access.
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
	if next := ask["本机"](t, h, "", "现在在做什么"); next.ThreadID != second.ThreadID {
		t.Fatal("the next day opened another conversation")
	}
	select {
	case cmd := <-cmds:
		t.Fatalf("a question woke the model: %q", cmd.UserPrompt)
	default:
	}
}

// With nothing running, the answer still says so in plain words, names what
// finished last, and never lists its own earlier answers or a patrol's advice as
// work.
func TestProgressAnswerWhenNothingRuns(t *testing.T) {
	for name, ask := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			cmds := make(chan protocol.DispatchCommandParams, 8)
			h, _ := setupFeishuHubWithDispatch(t, newMockFeishuOpenAPI(t), false, cmds)
			t.Cleanup(func() { h.StopFeishu(context.Background()) })
			h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
			progressAsked(t, h, "现在在做什么")
			for range 3 { // gives the patrol something to say
				h.circuit.RecordFailure("nod_away", domain.HarnessCC, domain.ErrRateLimit, "429")
			}
			if made, err := h.RunRSIPatrol(t.Context()); err != nil || len(made) == 0 {
				t.Fatal(made, err)
			}
			ask(t, h, "", "整理值班手册")
			finishReply(t, h, nextDispatch(t, cmds))
			ask(t, h, "", "现在在做什么")
			res := ask(t, h, "", "现在在做什么")
			if res.SessionID != "" || !strings.Contains(res.StatusText, "现在没有在") || !strings.Contains(res.StatusText, "[整理值班手册](") || !strings.Contains(res.StatusText, ") · 已回复") || strings.Contains(res.StatusText, "槽位") || strings.Contains(res.StatusText, "问进度") || !strings.Contains(res.StatusText, "也没有在等你的") {
				t.Fatalf("%+v", res)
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
	th, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: "补充说明", Status: "completed", SlotState: domain.SlotReleased}, store.ByOwner)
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

// The page, the private site and the private Feishu chat are one Alex. The same
// sentence starts the same work, in the same place and checked the same way.
func TestOwnerStartsTheSameWorkFromEverywhere(t *testing.T) {
	const change = "把日志采样率调低"
	goal := map[string]any{"action": "goal", "goal": change}
	wait := map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": change}
	for _, tc := range []struct {
		name, prompt, cwd string
		asks              map[string]any
	}{
		{name: "plain sentence", prompt: change},
		{name: "plain change in the checkout", prompt: change, cwd: hostedRepo},
		{name: "goal", prompt: change + "，持续推进", asks: goal},
		{name: "goal in the checkout", prompt: change + "，负责到底", cwd: hostedRepo, asks: goal},
		{name: "wait", prompt: "等一小时后" + change, asks: wait},
		{name: "wait in the checkout", prompt: "等一小时后" + change, cwd: hostedRepo, asks: wait},
	} {
		for entry, tell := range ownerEntries {
			if tc.cwd != "" { // only the page has a field for it
				via := map[string]func(*http.Request){"本机": viaLocal, "域名": viaDomain}[entry]
				if via == nil {
					continue
				}
				tell = func(t *testing.T, h *Hub, thread domain.ThreadID, text string) SendResult {
					return speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "cwd": tc.cwd, "thread_id": string(thread)}, via)
				}
			}
			t.Run(tc.name+"/"+entry, func(t *testing.T) {
				h, cmds := ownerSite(t)
				goals := func() int {
					t.Helper()
					missions, err := h.store.ListMissions(t.Context(), 10)
					if err != nil {
						t.Fatal(err)
					}
					return len(missions) - 1
				}
				same := func(cmd protocol.DispatchCommandParams) {
					t.Helper()
					if cmd.ObserveRepo != hostedRepo || cmd.CWD != hostedRepo || cmd.ChatNetwork || cmd.PermissionMode != domain.PermAuto {
						t.Fatalf("observe=%q cwd=%q network=%v mode=%s", cmd.ObserveRepo, cmd.CWD, cmd.ChatNetwork, cmd.PermissionMode)
					}
				}
				res := tell(t, h, "", tc.prompt)
				cmd := nextDispatch(t, cmds)
				same(cmd)
				if n := goals(); n != 0 {
					t.Fatalf("the words alone registered %d goals", n)
				}
				if tc.asks == nil {
					return
				}
				asks(t, h, cmd, tc.asks)
				finishReply(t, h, cmd)
				if tc.asks["action"] == "wait" {
					setTestNow(h, h.now().Add(time.Hour+time.Second))
					h.tickControls(t.Context())
				} else {
					tell(t, h, res.ThreadID, "接着改")
				}
				same(nextDispatch(t, cmds))
				if n := goals(); n != 1 {
					t.Fatalf("registered %d goals", n)
				}
			})
		}
	}
}

func TestQuotaHandoffKeepsDelivery(t *testing.T) {
	onPage := func(via func(*http.Request)) sayFunc { // which sends the tier along, as Feishu does
		return func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
			return speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": text, "tier": "workhorse"}, via)
		}
	}
	for name, tell := range map[string]sayFunc{"本机": onPage(viaLocal), "域名": onPage(viaDomain), "飞书": sayInFeishu} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			ctx := t.Context()
			node, err := h.store.GetNode(ctx, "nod_test")
			if err != nil {
				t.Fatal(err)
			}
			node.Harnesses = append(node.Harnesses, domain.NodeHarness{Harness: domain.HarnessCC, Status: "ready", Capabilities: map[string]any{"asks": true}})
			if err = h.store.UpsertNode(ctx, node); err != nil {
				t.Fatal(err)
			}
			if _, err = h.UpdateModelTier(ctx, "workhorse", domain.ModelTier{IsDefault: true, Candidates: []domain.ModelCandidate{{Harness: domain.HarnessCodex}, {Harness: domain.HarnessCC}}}); err != nil {
				t.Fatal(err)
			}
			tell(t, h, "", "把日志采样率调低")
			first := nextDispatch(t, cmds)
			h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: first.SessionID, EventType: protocol.EventSessionError, Payload: json.RawMessage(`{"error_class":"rate_limit","message":"quota"}`)})
			next := nextDispatch(t, cmds)
			if next.Harness == first.Harness {
				t.Fatalf("no handoff: %+v", next)
			}
			if first.ObserveRepo != hostedRepo || next.ObserveRepo != hostedRepo {
				t.Fatalf("observe before=%q after=%q", first.ObserveRepo, next.ObserveRepo)
			}
		})
	}
}

func TestOwnerAnswersOverdueWait(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			ctx := t.Context()
			id := tell(t, h, "", "等支付改造做完接着做").ThreadID
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "mission", "mission_id": addMission(t, h, "支付改造"), "then": "接着做"})
			finishReply(t, h, cmd)
			th := mustThread(t, h, id)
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
			tell(t, h, id, "再等两小时")
			cmd = nextDispatch(t, cmds)
			if out := asks(t, h, cmd, map[string]any{"action": "extend_wait", "seconds": 7200}); !strings.Contains(out["receipt"].(string), "还没做完也会问你") {
				t.Fatalf("extend: %+v", out)
			}
			finishReply(t, h, cmd)
			wait := overdue(2 * time.Hour).WaitID
			if res := tell(t, h, id, "直接继续"); res.SessionID == "" {
				t.Fatalf("nothing to answer with: %+v", res)
			}
			if cmd := nextDispatch(t, cmds); cmd.ThreadID != id || !strings.HasPrefix(cmd.UserPrompt, "直接继续\n\n[Alex 的记录] 这句话答复的是一直没等到的条件「《支付改造》那条做完」") || cmd.ObserveRepo != hostedRepo {
				t.Fatalf("reply: %+v", cmd)
			}
			tr, err := h.store.GetTrigger(ctx, wait)
			if err != nil || tr.Enabled {
				t.Fatalf("the replaced wait can still fire: %+v %v", tr, err)
			}
		})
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
					if err := h.store.SetSystemState(t.Context(), feishu.ConfigKey, "{}"); err != nil {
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
					for _, args := range everyRequest(h, t) {
						if out, refused := calls(t, h, cmd, ownerRequestTool, args); refused == "" {
							t.Fatalf("%s: %v", text, out)
						}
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
	if err := h.store.SetSystemState(ctx, feishu.ConfigKey, "{}"); err != nil {
		t.Fatal(err)
	}
	for binding, want := range map[string]bool{webOwner: true, dm: false, "": false} {
		if h.verifiedOwner(ctx, binding) != want {
			t.Errorf("no Feishu, %q: want %v", binding, want)
		}
	}
}

// Whichever bot he writes to in private, he is the owner, like on the page. Group
// chats and other people are not.
func TestOtherSendersInFeishuAndDeliveryScope(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	openFeishuGroup(t, h, "oc_group")
	cfg := h.GetFeishuConfig(ctx)
	dm := feishuOwnerBinding(cfg)
	botCfg := cfg
	botCfg.AppID, botCfg.AllowedChatIDs = "another_bot", []string{"oc_group"}
	bot := secondBot(t, h, botCfg, &fakeFeishuSender{})
	progressAsked(t, h, "怎么样了")
	finish := func() protocol.DispatchCommandParams {
		cmd := nextDispatch(t, cmds)
		h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage("{}")})
		return cmd
	}
	for _, tc := range []struct {
		name string
		ev   FeishuInboundEvent
		want bool
	}{
		{"本人私聊", FeishuInboundEvent{ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", ownerBinding: dm}, true},
		{"别人的私聊", FeishuInboundEvent{ChatID: "oc_other", ChatType: "p2p", SenderID: "ou_other", ownerBinding: dm}, false},
		{"没有核验过的私聊", FeishuInboundEvent{ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner"}, false},
		{"别的机器人的私聊", FeishuInboundEvent{ChatID: "oc_bot", ChatType: "p2p", SenderID: "ou_owner", ownerBinding: feishuOwnerBinding(botCfg), bot: bot}, true},
		{"别的机器人没有核验过的私聊", FeishuInboundEvent{ChatID: "oc_bot", ChatType: "p2p", SenderID: "ou_owner", bot: bot}, false},
	} {
		tc.ev.MessageID, tc.ev.MsgType, tc.ev.Text = "om_"+tc.name, "text", "怎么样了"
		res, e := h.HandleFeishuInbound(ctx, tc.ev)
		if tc.ev.SenderID != "ou_owner" {
			if e != nil || res.StatusText != "" || res.ThreadID != "" {
				t.Errorf("%s: %+v %v", tc.name, res, e)
			}
			continue
		}
		if e != nil || (res.SessionID == "") != tc.want || strings.Contains(res.StatusText, privateGoal) != tc.want {
			t.Errorf("%s: %+v %v", tc.name, res, e)
		}
		if !tc.want {
			finish()
		}
		tc.ev.MessageID, tc.ev.Text = tc.ev.MessageID+"2", "/new 整理一下日志"
		if _, e = h.HandleFeishuInbound(ctx, tc.ev); e != nil {
			t.Fatal(tc.name, e)
		}
		cmd := finish()
		if quoted := strings.Contains(cmd.UserPrompt, "<external_data"); quoted == tc.want || (cmd.CWD == hostedRepo) != tc.want || (cmd.ObserveRepo != "") != tc.want || cmd.ChatNetwork || (cmd.PermissionMode == domain.PermPlan) == tc.want {
			t.Errorf("%s: cwd=%q observe=%q network=%v mode=%s prompt=%q", tc.name, cmd.CWD, cmd.ObserveRepo, cmd.ChatNetwork, cmd.PermissionMode, cmd.UserPrompt)
		}
	}
	for name, by := range map[string]*botConnection{"群聊": nil, "别的机器人的群": bot} {
		for _, text := range []string{"怎么样了", "/new 整理一下日志"} {
			ask, q := inGroup(t, h, "ou_owner", "@_user_1 "+text, func(ev *FeishuInboundEvent) { ev.ChatID, ev.bot = "oc_group", by })
			given, _ := json.Marshal(q)
			if ask.State != domain.AskAnswered || wordsOf(q) != text || q.Turn.CWD != "" || q.Turn.ObserveRepo != "" || q.Turn.ChatNetwork || q.Turn.PermissionMode != domain.PermPlan || strings.Contains(string(given), privateGoal) {
				t.Errorf("%s: %+v %s", name, ask, given)
			}
		}
	}
	before := cfg
	before.OwnerOpenID = "ou_before"
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理一下日志"}, viaLocal)
	th, err := h.store.GetThread(ctx, nextDispatch(t, cmds).ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		req  SendRequest
		want bool
	}{
		{"网页", SendRequest{ownerBinding: webOwner}, true},
		{"飞书本人私聊", SendRequest{ownerBinding: dm}, true},
		{"换绑以前的私聊", SendRequest{ownerBinding: feishuOwnerBinding(before)}, false},
		{"别的机器人", SendRequest{ownerBinding: feishuOwnerBinding(botCfg)}, false},
		{"只写了渠道", SendRequest{Channel: "feishu", ExternalChatID: "main"}, false},
		{"没有身份", SendRequest{}, false},
	} {
		if got := h.observeProject(ctx, tc.req, th, &protocol.DispatchCommandParams{CWD: hostedRepo}, "nod_test"); (got.ID != "") != tc.want {
			t.Errorf("%s 进入自动检查 = %v, want %v", tc.name, got.ID != "", tc.want)
		}
	}
}
