package hub

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
