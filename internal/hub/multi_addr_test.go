package hub

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// Loopback plus an overlay address is the staging layout. The loopback entry
// comes first, so reading only the primary address would treat the Hub as
// local-only and wave remote peers through.
func TestMultiAddrRemotePeerStillNeedsToken(t *testing.T) {
	h := newTestHub(t)
	h.cfg.ListenAddr = "127.0.0.1:18430"
	h.cfg.ListenAddrs = []string{"127.0.0.1:18430", "100.64.0.10:18430"}
	ctx := t.Context()

	if !h.isNonLoopbackListener() {
		t.Fatal("a loopback+overlay Hub must count as a non-loopback listener")
	}

	local := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18430/api/v1/principals", nil)
	local.RemoteAddr = "127.0.0.1:54321"
	if p, err := h.ResolveRequestPrincipal(ctx, local); err != nil || p.Role != RoleOwner {
		t.Fatalf("loopback owner should stay seamless, got %+v err=%v", p, err)
	}

	remote := httptest.NewRequest(http.MethodGet, "http://100.64.0.10:18430/api/v1/principals", nil)
	remote.RemoteAddr = "100.64.0.12:40000"
	if _, err := h.ResolveRequestPrincipal(ctx, remote); !errors.Is(err, ErrPrincipalForbidden) {
		t.Fatalf("remote peer without a token must be refused, got err=%v", err)
	}
	remote.Header.Set("X-Alex-Principal", "owner")
	if _, err := h.ResolveRequestPrincipal(ctx, remote); !errors.Is(err, ErrPrincipalForbidden) {
		t.Fatalf("remote peer claiming owner without a token must be refused, got err=%v", err)
	}
}

func TestListenAddrsFallbackAndLoopbackOnly(t *testing.T) {
	h := newTestHub(t)
	if got := h.listenAddrs(); len(got) != 0 {
		t.Fatalf("no address configured, got %v", got)
	}
	if h.isNonLoopbackListener() {
		t.Fatal("unconfigured Hub must not count as non-loopback")
	}
	h.cfg.ListenAddr = "127.0.0.1:9740"
	if got := h.listenAddrs(); !reflect.DeepEqual(got, []string{"127.0.0.1:9740"}) {
		t.Fatalf("single-address fallback = %v", got)
	}
	h.cfg.ListenAddrs = []string{"127.0.0.1:9740", "[::1]:9740"}
	if h.isNonLoopbackListener() {
		t.Fatal("two loopback addresses are still loopback only")
	}
	h.cfg.ListenAddrs = []string{"127.0.0.1:9740", " ", "0.0.0.0:9740"}
	if got := h.listenAddrs(); !reflect.DeepEqual(got, []string{"127.0.0.1:9740", "0.0.0.0:9740"}) {
		t.Fatalf("blank entries should be dropped, got %v", got)
	}
	if !h.isNonLoopbackListener() {
		t.Fatal("a wildcard bind is non-loopback")
	}
}

func TestDetectListenURLs(t *testing.T) {
	// Specific binds advertise exactly what is bound, overlay first, and never
	// the LAN address the Hub is not listening on.
	urls, loopback := DetectListenURLs([]string{"127.0.0.1:18430", "192.168.0.33:18431", "100.64.0.10:18430"})
	if loopback {
		t.Fatal("loopback+overlay must not report loopback-only")
	}
	if want := []string{"http://100.64.0.10:18430", "http://192.168.0.33:18431"}; !reflect.DeepEqual(urls, want) {
		t.Fatalf("urls = %v, want %v", urls, want)
	}

	urls, loopback = DetectListenURLs([]string{"127.0.0.1:18430", "100.64.0.10:18430"})
	if loopback || !reflect.DeepEqual(urls, []string{"http://100.64.0.10:18430"}) {
		t.Fatalf("staging layout: urls=%v loopback=%v", urls, loopback)
	}

	if _, loopback := DetectListenURLs([]string{"127.0.0.1:18430", "[::1]:18430"}); !loopback {
		t.Fatal("only loopback addresses must report loopback-only")
	}
	if _, loopback := DetectListenURLs(nil); !loopback {
		t.Fatal("no address defaults to loopback-only")
	}

	// Single-address wrapper keeps its contract.
	one, oneLoop := DetectHostURLs("100.64.0.10:18430")
	if oneLoop || !reflect.DeepEqual(one, []string{"http://100.64.0.10:18430"}) {
		t.Fatalf("DetectHostURLs: urls=%v loopback=%v", one, oneLoop)
	}
}
