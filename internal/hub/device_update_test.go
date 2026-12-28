package hub

import (
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/version"
)

func TestDeviceUpgradeRequiresOwnerPage(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	path := "/api/v1/nodes/" + string(mac.id) + "/upgrade"
	if got := webCall(t, h, "POST", path, map[string]string{"action": "plan"}, viaLocal); got.Code != 200 {
		t.Fatalf("owner %d %s", got.Code, got.Body)
	}
	for _, edit := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set(fromTheCommandLine, "1") },
		func(r *http.Request) { r.Header.Del("X-Alex-Web") },
		func(r *http.Request) { r.Header.Set("Origin", "https://someone.invalid") },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.12:4920" },
	} {
		if got := webCall(t, h, "POST", path, map[string]string{"action": "install"}, edit); got.Code != 403 {
			t.Fatalf("untrusted caller %d %s", got.Code, got.Body)
		}
	}
	if got := webCall(t, h, "POST", path, map[string]string{"action": "install", "path": "/tmp/test"}, viaLocal); got.Code != 400 {
		t.Fatalf("accepted client path %d", got.Code)
	}
}

func TestDeviceUpgradeNeedsLiveConsent(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	ctx := t.Context()
	n, err := h.store.GetNode(ctx, mac.id)
	if err != nil {
		t.Fatal(err)
	}
	initial := version.Current()
	version.Version, version.Commit = "3.0.2211", strings.Repeat("b", 40)
	defer func() { version.Version, version.Commit = initial.Version, initial.Commit }()
	old := strings.Repeat("a", 40)
	targets := []resolvedBootstrapTarget{{meta: domain.BootstrapTarget{GOOS: "linux", GOARCH: "arm64", Version: version.Version, Commit: version.Commit}}}
	c := h.nodes.conn(mac.id)
	if c == nil {
		t.Fatal("no connection")
	}
	for _, tc := range []struct{ v, commit, arch, want string }{
		{"", "", "linux/arm64", "manual"},
		{"3.0.2200", "dev", "linux/arm64", "manual"},
		{"3.0.2200", old, "linux/arm64", "ready"},
		{"3.0.2200", old, "darwin/amd64", "unavailable"},
		{"3.0.2211", old, "linux/arm64", "manual"},
		{"3.0.2211", version.Commit, "linux/arm64", "current"},
		{"3.0.2220", old, "linux/arm64", "newer"},
	} {
		h.nodes.mu.Lock()
		c.version, c.commit, c.updatePlatform = tc.v, tc.commit, tc.arch
		h.nodes.mu.Unlock()
		plan, _ := h.planUpgrade(ctx, n, targets)
		if plan.State != tc.want {
			t.Errorf("%+v got %+v", tc, plan)
		}
	}
	h.nodes.mu.Lock()
	c.version, c.commit = "3.0.2200", old
	c.reportedActive = []domain.SessionID{"one"}
	h.nodes.mu.Unlock()
	if plan, _ := h.planUpgrade(ctx, n, targets); plan.State != "busy" {
		t.Fatal(plan)
	}
	h.nodes.mu.Lock()
	c.reportedActive = nil
	c.transferring = true
	h.nodes.mu.Unlock()
	if plan, _ := h.planUpgrade(ctx, n, targets); plan.State != "installing" {
		t.Fatal(plan)
	}
	h.nodes.mu.Lock()
	c.transferring = false
	c.updatePlatform = ""
	h.nodes.mu.Unlock()
	n.Labels = map[string]string{"os": "linux", "arch": "arm64"}
	if plan, _ := h.planUpgrade(ctx, n, targets); plan.State != "manual" {
		t.Fatal(plan)
	}
	mac.drop()
	if plan, conn := h.planUpgrade(ctx, n, targets); plan.State != "offline" || conn != nil {
		t.Fatal(plan)
	}
}
