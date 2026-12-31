package hub

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// PrivateWeb protects the complete production site, including read requests,
// SSE and previews. Trusted hops attest transport only, never identity.
type PrivateWeb struct {
	origin  string
	host    string
	proxies []netip.Prefix
	access  *store.WebAccess
	limiter *rateLimiter
}

func NewPrivateWeb(access *store.WebAccess, origin, proxies string) (*PrivateWeb, error) {
	u, err := url.Parse(origin)
	if access == nil || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || origin != "https://"+u.Host {
		return nil, errors.New("provide an HTTPS origin without credentials or path")
	}
	g := &PrivateWeb{access: access, origin: origin, host: u.Host, limiter: newRateLimiter()}
	for _, item := range strings.Split(proxies, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		p, e := netip.ParsePrefix(item)
		if e != nil || p.Bits() != p.Addr().BitLen() {
			return nil, errors.New("each trusted reverse proxy must be one exact /32 or /128 peer")
		}
		g.proxies = append(g.proxies, p)
	}
	return g, nil
}

type webOwnerKey struct{}

func isWebOwner(r *http.Request) bool { return r.Context().Value(webOwnerKey{}) == true }

func directWeb(r *http.Request) bool {
	if !isLoopbackRemoteAddr(r.RemoteAddr) || r.RemoteAddr == "" {
		return false
	}
	for _, k := range []string{"Forwarded", "X-Forwarded-Host", "X-Forwarded-For", "X-Real-IP", "X-Forwarded-Proto"} {
		if r.Header.Get(k) != "" {
			return false
		}
	}
	host := (&url.URL{Host: r.Host}).Hostname()
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || (err == nil && ip.Unmap().IsLoopback())
}
func (g *PrivateWeb) secure(r *http.Request) bool {
	if !strings.EqualFold(r.Host, g.host) {
		return false
	}
	if r.TLS != nil {
		return true
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || r.Header.Get("X-Forwarded-Proto") != "https" {
		return false
	}
	for _, p := range g.proxies {
		if p.Contains(peer.Addr().Unmap()) {
			return true
		}
	}
	return false
}

// stillIn is asked again while a request goes on for long.
func (g *PrivateWeb) stillIn(r *http.Request) bool {
	if directWeb(r) {
		return true
	}
	now := time.Now()
	if token := extractBearer(r.Header.Get("Authorization")); token != "" && g.access.Token(r.Context(), token, now) != "" {
		return true
	}
	cookie, err := r.Cookie(ownerCookieName)
	return err == nil && g.access.Session(r.Context(), cookie.Value, now)
}

const ownerCookieName = "alex_session"

// Check the exact endpoint, including the TCP peer, before accepting cookies.
// Local CLI access, node exchanges and the minimal probe remain independent.
func (g *PrivateWeb) check(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	p := r.URL.Path
	if p == "/healthz" || p == "/ws/node" || p == "/api/v1/nodes/pair/exchange" || p == "/api/v1/nodes/pair/install.sh" || strings.HasPrefix(p, "/api/v1/nodes/pair/binary/") {
		return r, true
	}
	w.Header().Set("Cache-Control", "no-store, private")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	if directWeb(r) {
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host {
			http.Error(w, "origin rejected", http.StatusForbidden)
			return nil, false
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || (site == "same-site" && r.Method != http.MethodGet) {
			http.Error(w, "request blocked", http.StatusForbidden)
			return nil, false
		}
		return r, true
	}
	if !g.secure(r) {
		http.Error(w, "private Alex endpoint requires the configured HTTPS origin", http.StatusUnauthorized)
		return nil, false
	}
	now := time.Now()
	origin := r.Header.Get("Origin")
	if origin != "" && origin != g.origin {
		http.Error(w, "invalid origin", http.StatusForbidden)
		return nil, false
	}
	if p == "/api/v1/auth/login" {
		g.login(w, r, now)
		return nil, false
	}
	if token := extractBearer(r.Header.Get("Authorization")); token != "" && g.access.Token(r.Context(), token, now) != "" {
		return r.WithContext(context.WithValue(r.Context(), webOwnerKey{}, true)), true
	}
	cookie, err := r.Cookie(ownerCookieName)
	if err != nil || !g.access.Session(r.Context(), cookie.Value, now) {
		if r.Method == http.MethodGet && (p == "/" || (!strings.HasPrefix(p, "/api/") && strings.Contains(r.Header.Get("Accept"), "text/html"))) {
			if loginView.MatchString(r.URL.RawQuery) {
				p += "?" + r.URL.RawQuery
			}
			g.loginScreen(w, http.StatusOK, false, p)
		} else {
			w.Header().Set("X-Alex-Access", "session-expired")
			http.Error(w, "please sign in", http.StatusUnauthorized)
		}
		return nil, false
	}
	if !isRemoteReadRequest(r) && (origin != g.origin || r.Header.Get("X-Alex-Web") != "1") {
		http.Error(w, "same-origin web request required", http.StatusForbidden)
		return nil, false
	}
	if p == "/api/v1/auth/logout" {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return nil, false
		}
		if err = g.access.End(r.Context(), cookie.Value); err != nil {
			http.Error(w, "logout failed", http.StatusInternalServerError)
			return nil, false
		}
		http.SetCookie(w, &http.Cookie{Name: ownerCookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
		w.WriteHeader(http.StatusNoContent)
		return nil, false
	}
	return r.WithContext(context.WithValue(r.Context(), webOwnerKey{}, true)), true
}

// One record on a page that has them. Without dots, slashes, percent signs or
// colons in the ID, the match can neither leave this origin nor climb a path.
var loginRecord = regexp.MustCompile(`^/(c|missions|projects|nodes|plans)/[A-Za-z0-9_-]+$`)

// What the page was showing, under the same rule for the value: a settings section,
// a proposal to confirm, one reply, one repository or one kind of progress.
var loginView = regexp.MustCompile(`^(section|draft|reply|repo|show)=[A-Za-z0-9_-]+$`)

// Keep login redirects to known pages. Never echo arbitrary URLs or queries.
func loginDestination(to string) string {
	path, view, ok := strings.Cut(to, "?")
	if ok && !loginView.MatchString(view) {
		return "/"
	}
	switch path {
	case "/knowledge", "/settings", "/c", "/projects", "/repositories", "/progress", "/missions", "/automations", "/channels", "/nodes", "/models", "/telemetry":
		return to
	}
	if loginRecord.MatchString(path) {
		return to
	}
	return "/"
}

func (g *PrivateWeb) login(w http.ResponseWriter, r *http.Request, now time.Time) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Origin") != g.origin || r.URL.RawQuery != "" {
		http.Error(w, "same-origin login required", http.StatusForbidden)
		return
	}
	if !g.limiter.allow("interactive", now) {
		http.Error(w, say.T("操作频繁，请稍后再试。"), http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if r.ParseForm() != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	destination := loginDestination(r.PostForm.Get("return_to"))
	id := g.access.Token(r.Context(), strings.TrimSpace(r.PostForm.Get("access_token")), now)
	if id == "" {
		g.loginScreen(w, http.StatusUnauthorized, true, destination)
		return
	}
	tok, err := randomPrefixedToken("alex_ses_")
	if err != nil || g.access.Start(r.Context(), id, tok, now.Add(12*time.Hour)) != nil {
		http.Error(w, "unable to start session", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: ownerCookieName, Value: tok, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, destination, http.StatusSeeOther)
}

func (g *PrivateWeb) loginScreen(w http.ResponseWriter, status int, failed bool, destination string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
	w.WriteHeader(status)
	hint := say.T("使用你已有的 Alex 访问令牌登录。")
	if failed {
		hint = say.T("令牌无效或已经过期，请核对后重试。")
	}
	_, _ = w.Write([]byte(`<!doctype html><html lang="` + cmp.Or(say.Language(), "zh-CN") + `"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>` + say.T("登录 Alex") + `</title><style>
 :root{color-scheme:light dark}*{box-sizing:border-box}body{margin:0;min-height:100dvh;display:grid;place-items:center;font:15px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:light-dark(#f6f7f8,#17171a);color:light-dark(#18191c,#efeff2)}form{width:min(390px,90%);padding:32px;border:1px solid #9994;border-radius:18px;background:light-dark(white,#202024)}h1{font-size:22px;margin:0}p,label{font-size:14px}p{opacity:.8;margin:6px 0 22px}button,input{border-radius:9px;padding:12px;width:100%;font:inherit}input{border:1px solid #9997;margin:6px 0 16px}button{border:0;cursor:pointer;background:light-dark(#18191c,#efeff2);color:light-dark(white,#151619);font-weight:600}
 </style><form method="post" action="/api/v1/auth/login"><input type="hidden" name="return_to" value="` + loginDestination(destination) + `"><h1>` + say.T("登录 Alex") + `</h1><p>` + hint + `</p><label>` + say.T("访问令牌") + `<input type="password" autocomplete="off" name="access_token" maxlength="4096" required></label><button>` + say.T("登录") + `</button></form></html>`))
}
