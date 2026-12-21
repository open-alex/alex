package hub

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/store"
)

func privateTestHub(t *testing.T) *Hub {
	t.Helper()
	h := stagingHub(t)
	dir := t.TempDir()
	d, err := sql.Open("sqlite", filepath.Join(dir, "fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	_, err = d.ExecContext(t.Context(), `CREATE TABLE users(id,tenant_id,role);
 INSERT INTO users VALUES('u','local','owner');
 CREATE TABLE access_tokens(id,token_hash,scopes_json,expires_at,revoked_at,run_id,matter_id,thread_id,turn_id,space_id,agent_id,user_id,tenant_id,name);
 CREATE TABLE sessions(session_hash,access_token_id,expires_at,revoked_at,user_id,tenant_id);`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, scope, run   string
		expires, revoked any
	}{
		{"primary", "api:full", "", nil, nil}, {"root", "*", "", nil, nil},
		{"automation", "channel:bridge", "", nil, nil}, {"run", "api:full", "run1", nil, nil},
		{"old", "api:full", "", int64(1), nil}, {"off", "*", "", nil, int64(1)},
	} {
		_, err = d.ExecContext(t.Context(), `INSERT INTO access_tokens VALUES(?,?,?,?,?,?,'','','','','','u','local','interactive')`, tc.id, store.HashToken("test-"+tc.id), `["`+tc.scope+`"]`, tc.expires, tc.revoked, tc.run)
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.ExecContext(t.Context(), `INSERT INTO sessions VALUES(?,?,?,NULL,'u','local')`, store.HashToken("session-"+tc.id), tc.id, time.Now().Add(time.Hour).UnixNano())
		if err != nil {
			t.Fatal(err)
		}
	}
	n, s, e := store.ImportWebAccess(t.Context(), d, dir)
	if e != nil || n != 2 || s != 2 {
		t.Fatalf("wrong login scope: %d %d %v", n, s, e)
	}
	if _, _, e = store.ImportWebAccess(t.Context(), d, dir); e == nil {
		t.Fatal("overwrote current owner permissions")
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
	h.cfg.History = &history.Archive{Threads: []history.Thread{{ID: "old", Title: "archived text"}}}
	return h
}
func TestPrivateWebProtectsOwnerAndHistory(t *testing.T) {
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
	for _, path := range []string{"/api/v1/threads", "/api/v1/nodes", "/api/v1/progress", "/api/v1/events", "/api/v1/history", "/api/v1/history/files/one", "/p/opaque", "/api/v1/search?q=archived"} {
		w := send("GET", path, "", "", nil)
		if w.Code != 401 || strings.Contains(w.Body.String(), "archived text") {
			t.Fatalf("unauthorized %s: %d", path, w.Code)
		}
	}
	if r := send("GET", "/", "", "", nil); r.Code != 200 || !strings.Contains(r.Body.String(), "登录 Alex") || !strings.Contains(r.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("sign in unavailable")
	}
	if w := send("GET", "/api/v1/history", "", "session-primary", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "archived text") {
		t.Fatal("existing session missing", w.Code)
	}
	if w := send("GET", "/api/v1/history", "", "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer test-root") }); w.Code != 200 {
		t.Fatal("owner token missing")
	}
	for _, name := range []string{"automation", "run", "old", "off"} {
		w := send("GET", "/api/v1/history", "", "session-"+name, nil)
		if w.Code != 401 {
			t.Fatal("invalid old session", name, w.Code)
		}
		w = send("GET", "/api/v1/history", "", "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer test-"+name) })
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

func TestHistoryNeverExposedToSpectators(t *testing.T) {
	h := stagingHub(t)
	h.cfg.History = &history.Archive{Threads: []history.Thread{{ID: "old", Title: "archived text"}}}
	for _, p := range []string{"/api/v1/history", "/api/v1/history/records", "/api/v1/search?q=archived"} {
		w := peerCall(h, "GET", p, "", remotePeer, func(r *http.Request) { r.Header.Set("X-Alex-Web", "1") })
		if strings.Contains(w.Body.String(), "archived text") {
			t.Error("archive exposed", p)
		}
	}
	if w := peerCall(h, "POST", "/api/v1/history/threads/old", "", loopbackPeer, nil); w.Code != 405 {
		t.Fatal("archive is writable")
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
	for _, to := range []string{"/knowledge", "/settings", "https://other.example.org/", "//other.example.org", "/api/v1/settings", "/\\other.example.org", "/knowledge?return=https://other.example.org"} {
		form := url.Values{"access_token": {"test-primary"}, "return_to": {to}}
		w := call("POST", "/api/v1/auth/login", form.Encode(), "", func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") })
		want := "/"
		if to == "/knowledge" || to == "/settings" {
			want = to
		}
		if w.Code != 303 || w.Header().Get("Location") != want {
			t.Errorf("login for %q returned %d %s", to, w.Code, w.Header().Get("Location"))
		}
	}
}
