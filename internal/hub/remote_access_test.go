package hub

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	remotePeer   = "100.64.0.12:40000"
	loopbackPeer = "127.0.0.1:54321"
)

// stagingHub mirrors the staging layout: loopback plus one overlay address.
func stagingHub(t *testing.T) *Hub {
	t.Helper()
	h := newTestHub(t)
	h.cfg.ListenAddr = "127.0.0.1:18430"
	h.cfg.ListenAddrs = []string{"127.0.0.1:18430", "100.64.0.10:18430"}
	owner := Principal{ID: "owner", Role: RoleOwner}
	for _, p := range []Principal{
		{ID: "boss", Role: RoleOwner, TokenHash: HashPrincipalToken("boss-token")},
		{ID: "ops", Role: RoleCollaborator, TokenHash: HashPrincipalToken("ops-token")},
		{ID: "watcher", Role: RoleViewer, TokenHash: HashPrincipalToken("watch-token")},
		{ID: "tokenless", Role: RoleCollaborator},
	} {
		if _, err := h.UpsertPrincipal(t.Context(), owner, p); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func peerCall(h *Hub, method, path, body, peer string, edit func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:18430"+path, strings.NewReader(body))
	r.RemoteAddr = peer
	if edit != nil {
		edit(r)
	}
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	return w
}

func asPrincipal(id, token string) func(*http.Request) {
	return func(r *http.Request) {
		r.Header.Set("X-Alex-Principal", id)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
	}
}

func isRemoteGateRefusal(w *httptest.ResponseRecorder) bool {
	return w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "remote")
}

func TestRemotePeerReadsButCannotWriteWithoutToken(t *testing.T) {
	h := stagingHub(t)

	for _, path := range []string{"/healthz", "/api/v1/status", "/api/v1/threads", "/api/v1/nodes", "/api/v1/budget", "/api/v1/approvals", "/"} {
		if w := peerCall(h, http.MethodGet, path, "", remotePeer, nil); w.Code != http.StatusOK {
			t.Errorf("remote GET %s = %d, want 200: %s", path, w.Code, w.Body.String())
		}
	}

	// Every operating route, with whatever verb it takes, stops at the gate.
	writes := []struct{ method, path string }{
		{"POST", "/api/v1/chat/send"},
		{"POST", "/api/v1/intake/send"},
		{"PATCH", "/api/v1/config"},
		{"PUT", "/api/v1/config"},
		{"POST", "/api/v1/nodes/pair"},
		{"POST", "/api/v1/nodes/pair/tokens"},
		{"DELETE", "/api/v1/nodes/nod_x"},
		{"PATCH", "/api/v1/nodes/nod_x"},
		{"POST", "/api/v1/nodes/nod_x/refresh-catalog"},
		{"PUT", "/api/v1/tiers/fast"},
		{"PUT", "/api/v1/classifier"},
		{"POST", "/api/v1/classifier/x/try"},
		{"POST", "/api/v1/routes/rte_x/pick"},
		{"POST", "/api/v1/routes/rte_x/move"},
		{"POST", "/api/v1/sessions/ses_x/detach"},
		{"POST", "/api/v1/triggers"},
		{"DELETE", "/api/v1/triggers/trg_x"},
		{"POST", "/api/v1/triggers/trg_x/fire"},
		{"PUT", "/api/v1/channels/feishu/config"},
		{"DELETE", "/api/v1/channels/feishu/config"},
		{"POST", "/api/v1/channels/feishu/register/start"},
		{"GET", "/api/v1/channels/feishu/register/sess_x"},
		{"POST", "/api/v1/channels/feishu/start"},
		{"POST", "/api/v1/channels/feishu/stop"},
		{"POST", "/api/v1/channels/feishu/webhook"},
		{"POST", "/api/v1/channels/feishu/test-message"},
		{"POST", "/api/v1/channels/feishu/recall"},
		{"POST", "/api/v1/followups/flw_x/resend"},
		{"DELETE", "/api/v1/followups/flw_x"},
		{"POST", "/api/v1/threads/thr_x/interrupt"},
		{"POST", "/api/v1/missions"},
		{"POST", "/api/v1/missions/mis_x/advance"},
		{"POST", "/api/v1/missions/mis_x/instruct"},
		{"POST", "/api/v1/approvals/apr_x/approve"},
		{"POST", "/api/v1/previews"},
		{"POST", "/api/v1/assets"},
		{"POST", "/api/v1/principals"},
		{"POST", "/api/v1/plugins/install"},
		{"PATCH", "/api/v1/budget"},
		{"POST", "/api/v1/budget/resume"},
		{"POST", "/api/v1/rsi/patrol"},
		{"POST", "/api/v1/rsi/proposals/p_x/approve"},
		{"POST", "/api/v1/backup/litestream/config"},
		{"PUT", "/api/v1/settings"},
		{"POST", "/api/v1/projects"},
		{"POST", "/api/v1/not-a-route-yet"},
	}
	for _, c := range writes {
		if w := peerCall(h, c.method, c.path, `{}`, remotePeer, nil); !isRemoteGateRefusal(w) {
			t.Errorf("remote %s %s without token = %d %q, want the read-only refusal", c.method, c.path, w.Code, w.Body.String())
		}
	}

	// The refused budget write left nothing behind, and the same call on loopback still works.
	body := `{"daily_cost_limit_usd":7,"max_consecutive_usage_unknown":3}`
	peerCall(h, http.MethodPatch, "/api/v1/budget", body, remotePeer, nil)
	if got := peerCall(h, http.MethodGet, "/api/v1/budget", "", loopbackPeer, nil).Body.String(); strings.Contains(got, `"daily_cost_limit_usd":7`) {
		t.Fatalf("refused remote write changed the budget: %s", got)
	}
	if w := peerCall(h, http.MethodPatch, "/api/v1/budget", body, loopbackPeer, asOwner); w.Code != http.StatusOK {
		t.Fatalf("loopback write = %d %s, want 200", w.Code, w.Body.String())
	}
	if got := peerCall(h, http.MethodGet, "/api/v1/budget", "", remotePeer, nil).Body.String(); !strings.Contains(got, `"daily_cost_limit_usd":7`) {
		t.Fatalf("loopback write not visible to the remote reader: %s", got)
	}
}

func TestRemotePeerWritesOnlyWithValidPrincipalToken(t *testing.T) {
	h := stagingHub(t)
	body := `{"daily_cost_limit_usd":9,"max_consecutive_usage_unknown":3}`

	refused := map[string]func(*http.Request){
		"token without principal":            func(r *http.Request) { r.Header.Set("Authorization", "Bearer ops-token") },
		"principal without token":            asPrincipal("ops", ""),
		"wrong token":                        asPrincipal("ops", "nope"),
		"another principal token":            asPrincipal("ops", "watch-token"),
		"unknown principal":                  asPrincipal("ghost", "ops-token"),
		"owner by name only":                 asPrincipal("owner", ""),
		"owner with made-up token":           asPrincipal("owner", "ops-token"),
		"principal with no token registered": asPrincipal("tokenless", "anything"),
		"viewer with valid token":            asPrincipal("watcher", "watch-token"),
		"forged forwarding headers": func(r *http.Request) {
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			r.Header.Set("X-Real-IP", "127.0.0.1")
			r.Header.Set("Forwarded", "for=127.0.0.1")
		},
		"token in query": func(r *http.Request) {
			q := r.URL.Query()
			q.Set("token", "ops-token")
			q.Set("principal", "ops")
			r.URL.RawQuery = q.Encode()
		},
	}
	for name, edit := range refused {
		if w := peerCall(h, http.MethodPatch, "/api/v1/budget", body, remotePeer, edit); !isRemoteGateRefusal(w) {
			t.Errorf("%s: remote write = %d %q, want the read-only refusal", name, w.Code, w.Body.String())
		}
	}
	if got := peerCall(h, http.MethodGet, "/api/v1/budget", "", loopbackPeer, nil).Body.String(); strings.Contains(got, `"daily_cost_limit_usd":9`) {
		t.Fatalf("a refused request changed the budget: %s", got)
	}

	// The viewer still reads.
	if w := peerCall(h, http.MethodGet, "/api/v1/budget", "", remotePeer, asPrincipal("watcher", "watch-token")); w.Code != http.StatusOK {
		t.Fatalf("viewer read = %d", w.Code)
	}

	for name, edit := range map[string]func(*http.Request){
		"authorization header": asPrincipal("boss", "boss-token"),
		"principal token header": func(r *http.Request) {
			r.Header.Set("X-Alex-Principal", "boss")
			r.Header.Set("X-Alex-Principal-Token", "boss-token")
		},
	} {
		if w := peerCall(h, http.MethodPatch, "/api/v1/budget", body, remotePeer, edit); w.Code != http.StatusOK {
			t.Errorf("%s: remote write with a valid token = %d %s, want 200", name, w.Code, w.Body.String())
		}
	}
	if got := peerCall(h, http.MethodGet, "/api/v1/budget", "", loopbackPeer, nil).Body.String(); !strings.Contains(got, `"daily_cost_limit_usd":9`) {
		t.Fatalf("token write did not land: %s", got)
	}
	// Operating routes open up too: the request now reaches the handler.
	if w := peerCall(h, http.MethodPost, "/api/v1/budget/resume", "", remotePeer, asPrincipal("boss", "boss-token")); w.Code != http.StatusOK {
		t.Fatalf("remote operate with a valid token = %d %s", w.Code, w.Body.String())
	}
	// A collaborator gets past this gate as well, and Alex itself is still not his to set up.
	if w := peerCall(h, http.MethodPost, "/api/v1/previews", `{"title":"t","body":"b"}`, remotePeer, asPrincipal("ops", "ops-token")); w.Code != http.StatusCreated {
		t.Fatalf("collaborator with a valid token = %d %s", w.Code, w.Body.String())
	}
	if w := peerCall(h, http.MethodPatch, "/api/v1/budget", body, remotePeer, asPrincipal("ops", "ops-token")); w.Code != http.StatusForbidden || isRemoteGateRefusal(w) {
		t.Fatalf("collaborator changes the budget: %d %s", w.Code, w.Body.String())
	}
}

// Routes with their own credential keep working for a machine that has no principal.
func TestRemoteGateLeavesSelfAuthenticatedRoutes(t *testing.T) {
	h := stagingHub(t)
	if w := peerCall(h, http.MethodPost, "/api/v1/nodes/pair/exchange", `{"pairing_token":"alex_pair_bogus","node_id":"nod_x"}`, remotePeer, nil); isRemoteGateRefusal(w) {
		t.Fatalf("pair exchange stopped at the gate: %d %s", w.Code, w.Body.String())
	}
	if w := peerCall(h, http.MethodGet, "/ws/node", "", remotePeer, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("node socket without node credentials = %d, want 401 from its own check", w.Code)
	}
	if w := peerCall(h, http.MethodGet, "/api/v1/nodes/pair/install.sh", "", remotePeer, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("install script without bootstrap token = %d, want 401 from its own check", w.Code)
	}
}

func TestLoopbackBehaviourUnchangedByRemoteGate(t *testing.T) {
	body := `{"daily_cost_limit_usd":5,"max_consecutive_usage_unknown":3}`

	// Loopback peers on a Hub that also listens on an overlay address.
	h := stagingHub(t)
	for _, peer := range []string{loopbackPeer, "[::1]:40000"} {
		onPage := func(r *http.Request) { asOwner(r); r.RemoteAddr = peer }
		if w := peerCall(h, http.MethodPatch, "/api/v1/budget", body, peer, onPage); w.Code != http.StatusOK {
			t.Errorf("loopback peer %s write = %d %s", peer, w.Code, w.Body.String())
		}
		if w := peerCall(h, http.MethodPost, "/api/v1/budget/resume", "", peer, onPage); w.Code != http.StatusOK {
			t.Errorf("loopback peer %s operate = %d %s", peer, w.Code, w.Body.String())
		}
	}

	// A loopback-only Hub has no remote surface and is not gated at all.
	local := newTestHub(t)
	local.cfg.ListenAddrs = []string{"127.0.0.1:18430", "[::1]:18430"}
	if w := peerCall(local, http.MethodPost, "/api/v1/previews", `{"title":"t","body":"b"}`, remotePeer, nil); w.Code != http.StatusCreated {
		t.Errorf("loopback-only hub write = %d %s", w.Code, w.Body.String())
	}

	// Peer addresses that are not plainly loopback count as remote.
	for _, peer := range []string{"0.0.0.0:1", "[fe80::1%en0]:40000", "192.168.0.33:40000", "garbage"} {
		if w := peerCall(h, http.MethodPatch, "/api/v1/budget", body, peer, nil); !isRemoteGateRefusal(w) {
			t.Errorf("peer %q write = %d, want the read-only refusal", peer, w.Code)
		}
	}
}

// Real sockets: the same server reached through its loopback listener and
// through a non-loopback interface address of this machine.
func TestRemoteGateOnRealListeners(t *testing.T) {
	var outside net.Listener
	for _, ip := range LocalInterfaceIPs() {
		if !ip.Is4() {
			continue
		}
		if ln, err := net.Listen("tcp", net.JoinHostPort(ip.String(), "0")); err == nil {
			outside = ln
			break
		}
	}
	if outside == nil {
		t.Skip("no non-loopback IPv4 interface to bind")
	}
	inside, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := stagingHub(t)
	h.cfg.ListenAddrs = []string{inside.Addr().String(), outside.Addr().String()}
	h.cfg.ListenAddr = h.cfg.ListenAddrs[0]
	srv := &http.Server{Handler: h.Handler()}
	go func() { _ = srv.Serve(inside) }()
	go func() { _ = srv.Serve(outside) }()
	t.Cleanup(func() { _ = srv.Close() })

	call := func(method string, addr net.Addr, path, body string, edit func(*http.Request)) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, "http://"+addr.String()+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if edit != nil {
			edit(req)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		buf := new(strings.Builder)
		_, _ = io.Copy(buf, resp.Body)
		return resp.StatusCode, buf.String()
	}
	body := `{"daily_cost_limit_usd":4,"max_consecutive_usage_unknown":3}`

	if code, _ := call("GET", outside.Addr(), "/api/v1/status", "", nil); code != http.StatusOK {
		t.Fatalf("read through the outside address = %d", code)
	}
	if code, msg := call("PATCH", outside.Addr(), "/api/v1/budget", body, nil); code != http.StatusForbidden || !strings.Contains(msg, "remote") {
		t.Fatalf("write through the outside address = %d %q, want the read-only refusal", code, msg)
	}
	if code, msg := call("PATCH", outside.Addr(), "/api/v1/budget", body, asPrincipal("boss", "boss-token")); code != http.StatusOK {
		t.Fatalf("token write through the outside address = %d %q", code, msg)
	}
	if code, msg := call("PATCH", inside.Addr(), "/api/v1/budget", body, func(r *http.Request) { fromHisPage(r) }); code != http.StatusOK {
		t.Fatalf("write through loopback = %d %q", code, msg)
	}
}

func TestRemoteWebIdentityAndRevocation(t *testing.T) {
	h := stagingHub(t)
	const route = "/api/v1/web/access"
	for _, tc := range []struct {
		peer, id, token string
		status          int
		want            string
	}{
		{loopbackPeer, "", "", 200, `"remote":false`},
		{remotePeer, "", "", 200, `"can_write":false`},
		{remotePeer, "ops", "", 401, "身份或令牌无效"},
		{remotePeer, "ops", "wrong", 401, "身份或令牌无效"},
		{remotePeer, "", "ops-token", 401, "身份或令牌无效"},
		{remotePeer, "owner", "guessed", 401, "身份或令牌无效"},
		{remotePeer, "watcher", "watch-token", 200, `"can_write":false`},
		{remotePeer, "ops", "ops-token", 200, `"can_write":true`},
	} {
		w := peerCall(h, "GET", route, "", tc.peer, asPrincipal(tc.id, tc.token))
		body := w.Body.String()
		if w.Code != tc.status || !strings.Contains(body, tc.want) || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(body, "token") || strings.Contains(body, HashPrincipalToken(tc.token)) || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("web access for %s: %d %s", tc.id, w.Code, body)
		}
	}
	alter := func(data string) {
		w := peerCall(h, "POST", "/api/v1/principals", data, loopbackPeer, asOwner)
		if w.Code != 200 || strings.Contains(w.Body.String(), "token_hash") {
			t.Fatalf("save principal %d: %s", w.Code, w.Body)
		}
	}
	access := func(token string) int {
		return peerCall(h, "GET", route, "", remotePeer, asPrincipal("ops", token)).Code
	}
	alter(`{"id":"ops","role":"collaborator","allowed_tools":["sample"]}`)
	if access("ops-token") != 200 {
		t.Fatal("metadata-only update revoked token")
	}
	alter(`{"id":"ops","role":"collaborator","token_hash":"` + HashPrincipalToken("new-ops") + `"}`)
	if access("ops-token") != 401 || access("new-ops") != 200 {
		t.Fatal("rotation not effective")
	}
	alter(`{"id":"ops","role":"collaborator","token_hash":""}`)
	if access("new-ops") != 401 {
		t.Fatal("revocation ignored")
	}
	w := peerCall(h, "POST", "/api/v1/chat/send", "{}", remotePeer, asPrincipal("ops", "new-ops"))
	if w.Code != 403 || w.Header().Get("X-Alex-Access") != "login-required" {
		t.Fatal("revoked token must re-authenticate")
	}
}

func TestRemoteWebTokenDoesNotUnlockPrivateSettings(t *testing.T) {
	h := stagingHub(t)
	owner := Principal{ID: "owner", Role: RoleOwner}
	if _, err := h.UpsertPrincipal(t.Context(), owner, Principal{ID: "remote-owner", Role: RoleOwner, TokenHash: HashPrincipalToken("mock-secret")}); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/api/v1/settings", "/api/v1/settings/memories"} {
		w := peerCall(h, "GET", route, "", remotePeer, func(r *http.Request) {
			asPrincipal("remote-owner", "mock-secret")(r)
			r.Header.Set("X-Alex-Web", "1")
		})
		if w.Code != 403 || w.Header().Get("X-Alex-Access") != "" {
			t.Fatalf("private settings were not kept local: %s %d", route, w.Code)
		}
	}
}
