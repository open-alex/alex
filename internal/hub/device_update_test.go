package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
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
		for _, action := range []string{"plan", "download", "install", "cancel", "command"} {
			if got := webCall(t, h, "POST", path, upgradeRequest{Action: action}, edit); got.Code != http.StatusForbidden {
				t.Fatalf("untrusted %s caller %d %s", action, got.Code, got.Body)
			}
		}
	}
	if mac.count(protocol.MethodDeviceUpdate) != 0 || mac.count(protocol.MethodDispatchCommand) != 0 {
		t.Fatal("plan or untrusted request reached the device")
	}
	if got := webCall(t, h, "POST", path, map[string]string{"action": "install", "path": "/tmp/test"}, viaLocal); got.Code != 400 {
		t.Fatalf("accepted client path %d", got.Code)
	}
}

// The token for the one line fetches the program and nothing else.
func TestDeviceUpgradeCommandTokenOnlyFetches(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	ctx := context.Background()
	n, err := h.store.GetNode(ctx, mac.id)
	if err != nil {
		t.Fatal(err)
	}
	got := httptest.NewRecorder()
	writeUpdateToken(ctx, h, got, n, upgradePlan{State: "manual"})
	var said map[string]string
	if err := json.Unmarshal(got.Body.Bytes(), &said); err != nil || got.Code != http.StatusCreated {
		t.Fatalf("%d %s", got.Code, got.Body)
	}
	if err := h.store.VerifyBootstrapToken(ctx, store.HashToken(said["bootstrap_token"]), h.now()); err != nil {
		t.Fatalf("it does not fetch: %v", err)
	}
	if err := h.store.VerifyBootstrapToken(ctx, store.HashToken(said["bootstrap_token"]), h.now().Add(updateTokenTTL+time.Second)); err == nil {
		t.Fatal("it does not expire")
	}
	if strings.Contains(got.Body.String(), "alex_pair_") {
		t.Fatalf("a token that pairs was told: %s", got.Body)
	}
	current := httptest.NewRecorder()
	writeUpdateToken(ctx, h, current, n, upgradePlan{State: "current"})
	if current.Code != http.StatusConflict {
		t.Fatalf("a device that is up to date got one: %d", current.Code)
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
	current := version.Info{Version: "3.0.2211", Commit: strings.Repeat("b", 40)}
	old := strings.Repeat("a", 40)
	targets := []resolvedBootstrapTarget{{meta: domain.BootstrapTarget{GOOS: "linux", GOARCH: "arm64", Version: current.Version, Commit: current.Commit}}}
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
		{"3.0.2211", current.Commit, "linux/arm64", "current"},
		{"3.0.2220", old, "linux/arm64", "newer"},
	} {
		h.nodes.mu.Lock()
		c.version, c.commit, c.updatePlatform = tc.v, tc.commit, tc.arch
		h.nodes.mu.Unlock()
		plan, _ := h.planUpgrade(ctx, n, targets, current)
		if plan.State != tc.want {
			t.Errorf("%+v got %+v", tc, plan)
		}
	}
	h.nodes.mu.Lock()
	c.version, c.commit = "3.0.2200", old
	c.reportedActive = []domain.SessionID{"one"}
	h.nodes.mu.Unlock()
	if plan, _ := h.planUpgrade(ctx, n, targets, current); plan.State != "busy" {
		t.Fatal(plan)
	}
	h.nodes.mu.Lock()
	c.reportedActive = nil
	c.transferring = true
	h.nodes.mu.Unlock()
	if plan, _ := h.planUpgrade(ctx, n, targets, current); plan.State != "installing" {
		t.Fatal(plan)
	}
	h.nodes.mu.Lock()
	c.transferring = false
	c.updatePlatform = ""
	h.nodes.mu.Unlock()
	// A label can say what a device is, never that it may be upgraded. It only picks
	// which packages are shown: a Linux box is not handed the one macOS file at hand.
	n.Labels = map[string]string{"local": "true", "os": "darwin", "arch": "amd64", "update_platform": "linux/arm64"}
	if plan, _ := h.planUpgrade(ctx, n, targets, current); plan.State != "unknown" || plan.Platform != "" || plan.Hint != "darwin/amd64" || len(plan.Packages) != 0 || plan.Remote != "old" {
		t.Fatal("labels of another platform still got a package:", plan)
	}
	n.Labels = map[string]string{"os": "Linux", "arch": "aarch64"}
	if plan, _ := h.planUpgrade(ctx, n, targets, current); plan.State != "unknown" || plan.Platform != "" || plan.Hint != "linux/arm64" || len(plan.Packages) != 1 {
		t.Fatal("labels of this platform lost their package:", plan)
	}
	for _, labels := range []map[string]string{nil, {"os": "plan9", "arch": "amd64"}, {"os": "linux"}} {
		n.Labels = labels
		// Nothing usable to go by: show every package there is, each named by its platform.
		if plan, _ := h.planUpgrade(ctx, n, targets, current); plan.State != "unknown" || plan.Hint != "" || len(plan.Packages) != 1 {
			t.Fatalf("labels %v: %+v", labels, plan)
		}
	}
	h.nodes.mu.Lock()
	c.programPlatform = "linux/arm64"
	h.nodes.mu.Unlock()
	if plan, _ := h.planUpgrade(ctx, n, targets, current); plan.State != "manual" || plan.Platform != "linux/arm64" || plan.Remote != "off" {
		t.Fatal(plan)
	}
	h.nodes.mu.Lock()
	c.updatePlatform = "linux/arm64"
	c.version, c.commit = "3.0.2200", old
	h.nodes.mu.Unlock()
	if plan, _ := h.planUpgrade(ctx, n, targets, current); plan.State != "ready" || plan.Remote != "on" {
		t.Fatal(plan)
	}
	h.nodes.mu.Lock()
	c.updatePlatform = ""
	h.nodes.mu.Unlock()
	h.nodes.mu.Lock()
	c.inHub = true
	c.updatePlatform = "linux/arm64"
	h.nodes.mu.Unlock()
	if plan, _ := h.planUpgrade(ctx, n, targets, current); plan.State != "local" {
		t.Fatal(plan)
	}
	mac.drop()
	if plan, conn := h.planUpgrade(ctx, n, targets, current); plan.State != "offline" || conn != nil {
		t.Fatal(plan)
	}
}

// Hold the committing block in flight, rather than sleeping and hoping to hit
// the narrow gap between replacement and reconnect. A capacity edit cannot
// admit the new turn to the retiring socket.
func TestDeviceUpgradeQueuesAcrossSwitch(t *testing.T) {
	for _, outcome := range []string{"confirmed", "refused", "lost"} {
		t.Run(outcome, func(t *testing.T) {
			h := newMeasuredHub(t)
			ctx := t.Context()
			final := make(chan string, 1)
			mac := newStopDevice(t, h, "studio", func(d *stopDevice, _ *domain.Node) {
				d.resources = domain.NodeResources{CPUMillis: 2000, MemoryBytes: 8 << 30}
				d.answer = func(msg protocol.WireMessage) any {
					if msg.Method != protocol.MethodDeviceUpdate {
						return nil
					}
					var q protocol.DeviceUpdate
					if json.Unmarshal(msg.Params, &q) != nil {
						return &protocol.WireError{Code: -32602}
					}
					if len(q.Block) == 0 && !q.Cancel {
						final <- msg.ID
						return laterOn{}
					}
					return map[string]bool{"ok": true}
				}
			})
			first := h.nodes.conn(mac.id)
			from := strings.Repeat("a", 40)
			h.nodes.mu.Lock()
			first.version, first.commit, first.updatePlatform = "3.0.1", from, "linux/arm64"
			h.nodes.mu.Unlock()
			reply := make(chan error, 1)
			go func() {
				reply <- h.pushProgram(ctx, mac.id, first, domain.BootstrapTarget{Version: "3.0.2", Commit: strings.Repeat("b", 40), GOOS: "linux", GOARCH: "arm64", SizeBytes: 3}, from, strings.NewReader("abc"),
					&upgradeRun{tell: func() {}, view: domain.NodeUpgrade{State: domain.UpgradeRunning, Step: domain.UpgradeDownload}}, nil)
			}()
			var id string
			select {
			case id = <-final:
			case err := <-reply:
				t.Fatal("upgrade ended before committing", err)
			case <-time.After(4 * time.Second):
				t.Fatal("no commit request")
			}
			firstTurn := chat(t, h, "第一条", map[string]string{"node": "studio"})
			second := chat(t, h, "第二条", map[string]string{"node": "studio", "permission_mode": "default"})
			if !firstTurn.Queued || !second.Queued || firstTurn.QueuePos != 1 || second.QueuePos != 2 {
				t.Fatalf("not queued: %+v %+v", firstTurn, second)
			}
			if err := setDeviceTurns(ctx, h, mac.id, 4); err != nil {
				t.Fatal(err)
			}
			if m := h.slots.Status(mac.id); m.Active != 0 || m.Queued != 2 || m.SlotCap != 4 || mac.count(protocol.MethodDispatchCommand) != 0 {
				t.Fatalf("ran during update: %+v", m)
			}
			switch outcome {
			case "refused":
				// An older program says only that it is busy, so it is asked a few times more.
				for range blindTries + 1 {
					mac.send(protocol.WireMessage{ID: id, Error: &protocol.WireError{Code: protocol.CodeBusy}}, nil)
					select {
					case id = <-final:
						continue
					case err := <-reply:
						reply <- err
					case <-time.After(6 * time.Second):
						t.Fatal("neither asked again nor given up")
					}
				}
			case "confirmed":
				mac.send(protocol.WireMessage{ID: id, Result: json.RawMessage(`{"ok":true}`)}, nil)
			case "lost":
				mac.drop()
			}
			err := <-reply
			if outcome == "refused" {
				if !errors.Is(err, errUpdateBusy) {
					t.Fatal("lost refusal", err)
				}
			} else {
				if outcome == "confirmed" && err != nil || outcome == "lost" && !errors.Is(err, errNoReply) {
					t.Fatal("wrong receipt", err)
				}
				waitForCondition(t, 4*time.Second, func() bool { return !h.nodes.IsOnline(mac.id) }, "retiring socket closed")
				if mac.count(protocol.MethodDispatchCommand) != 0 {
					t.Fatal("sent to old program")
				}
				mac.resources = domain.NodeResources{CPUMillis: 6000, MemoryBytes: 16 << 30}
				mac.connect()
				n := domain.Node{ID: mac.id}
				h.slots.describe(&n)
				if n.SlotCap != 4 || n.AutoSlotCap != 3 || n.SlotSource != "manual" {
					t.Fatalf("registration lost limit: %+v", n)
				}
			}
			one, two := mac.dispatched(1), mac.dispatched(2)
			if one.ThreadID != firstTurn.ThreadID || two.ThreadID != second.ThreadID {
				t.Fatal("switch changed the order or destination of queued turns")
			}
			if one.By != protocol.ByOwner || two.By != protocol.ByOwner {
				t.Fatalf("switch changed owner provenance: %q, %q", one.By, two.By)
			}
			wantTurn(t, one, "第一条", domain.PermBypass)
			wantTurn(t, two, "第二条", domain.PermDefault)
			if plan, _ := planRestart(ctx, h, mac.id); plan.State == "ready" {
				t.Fatal("accepted update while running")
			}
			mac.noMore(2)
		})
	}
}
