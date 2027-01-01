package hub

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// Who may call the web address at all: which hosts, which origins, which devices.

func (h *Hub) isValidNodeBearer(r *http.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	tok := strings.TrimPrefix(auth, "Bearer ")
	nodeIDHdr := strings.TrimSpace(r.Header.Get("X-Alex-Node-ID"))
	nodeName := strings.TrimSpace(r.Header.Get("X-Alex-Node-Name"))
	if tok == "" || auth == tok || (nodeIDHdr == "" && nodeName == "") {
		return false
	}
	var (
		n   domain.Node
		err error
	)
	if nodeIDHdr != "" {
		n, err = h.store.GetNode(r.Context(), domain.NodeID(nodeIDHdr))
	}
	if (err != nil || nodeIDHdr == "") && nodeName != "" {
		n, err = h.store.GetNodeByName(r.Context(), nodeName)
	}
	if err != nil || n.AuthTokenHash == "" {
		return false
	}
	got := store.HashToken(tok)
	return subtle.ConstantTimeCompare([]byte(got), []byte(n.AuthTokenHash)) == 1
}

func (h *Hub) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/assets/") && h.isValidNodeBearer(r) || h.fromItsDevice(r, detaches(r)) {
			next.ServeHTTP(w, r)
			return
		}
		host := r.Host
		if hOnly, _, err := net.SplitHostPort(host); err == nil {
			host = hOnly
		}
		if !h.isAllowedHost(host) {
			http.Error(w, fmt.Sprintf("host %q rejected (anti-DNS-rebinding)", r.Host), http.StatusForbidden)
			return
		}
		if orig := r.Header.Get("Origin"); orig != "" {
			if !h.isAllowedOrigin(orig, host) {
				http.Error(w, fmt.Sprintf("origin %q rejected", orig), http.StatusForbidden)
				return
			}
		}
		if servePlanVisitor(h, w, r, next) {
			return
		}
		if g := h.cfg.PrivateWeb; g != nil {
			checked, ok := g.check(w, r)
			if !ok {
				return
			}
			r = checked
		}
		if err := h.authorizeRemoteRequest(r); err != nil {
			w.Header().Set("X-Alex-Access", "login-required")
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if r = r.WithContext(context.WithValue(r.Context(), asked{}, whoSends(h, r))); atTheDoor(h, w, r) {
			if strings.HasPrefix(r.URL.Path, "/api/v1/") && r.URL.Path != "/api/v1/events" && !strings.HasPrefix(r.URL.Path, "/api/v1/health") {
				start := time.Now()
				defer func() { h.health.observe(requestTime, time.Since(start)) }()
			}
			next.ServeHTTP(w, r)
		}
	})
}

func (h *Hub) isAllowedOrigin(orig, reqHost string) bool {
	u, err := url.Parse(orig)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	origHost := u.Hostname()
	if isLoopbackBindHost(origHost) {
		return true
	}
	if pub := h.getPublicHubURL(); pub != "" {
		if pu, pErr := url.Parse(pub); pErr == nil && pu.Host != "" {
			if strings.EqualFold(u.Scheme, pu.Scheme) && strings.EqualFold(origHost, pu.Hostname()) {
				return true
			}
		}
	}
	if reqHost != "" && strings.EqualFold(origHost, reqHost) && h.isAllowedHost(origHost) {
		return true
	}
	return false
}

func (h *Hub) isAllowedHost(host string) bool {
	if gate := h.cfg.PrivateWeb; gate != nil && strings.EqualFold(host, (&url.URL{Host: gate.host}).Hostname()) {
		return true
	}
	if host == "" {
		return true
	}
	for _, allowed := range h.cfg.AllowedHosts {
		if strings.EqualFold(host, allowed) {
			return true
		}
	}
	if pub := h.getPublicHubURL(); pub != "" {
		if pu, err := url.Parse(pub); err == nil && strings.EqualFold(host, pu.Hostname()) {
			return true
		}
	}
	if h.isNonLoopbackListener() {
		if parsed, err := netip.ParseAddr(host); err == nil {
			parsed = parsed.Unmap()
			for _, localIP := range LocalInterfaceIPs() {
				if localIP == parsed {
					return true
				}
			}
		}
	}
	return false
}
