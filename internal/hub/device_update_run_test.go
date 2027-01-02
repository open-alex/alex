package hub

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// upgradeRig has a device that takes a program in two blocks, and holds back
// whatever answer the test wants to give itself.
type upgradeRig struct {
	t      *testing.T
	h      *Hub
	mac    *stopDevice
	hold   string          // "block" or "commit"
	agreed map[string]bool // to cut off, see upgradeRequest.Interrupt
	held   chan string
	frames chan string
}

var upgradeOld, upgradeNew = strings.Repeat("a", 40), strings.Repeat("b", 40)

func newUpgradeRig(t *testing.T, hold string) *upgradeRig {
	r := &upgradeRig{t: t, h: newTestHub(t), hold: hold, held: make(chan string, 4), frames: make(chan string, 32)}
	r.mac = newStopDevice(t, r.h, "studio", func(d *stopDevice, _ *domain.Node) {
		d.version, d.commit = "3.0.1", upgradeOld
		d.answer = func(msg protocol.WireMessage) any {
			if msg.Method != protocol.MethodDeviceUpdate {
				return nil
			}
			var q protocol.DeviceUpdate
			_ = json.Unmarshal(msg.Params, &q)
			if len(q.Block) > programBlock {
				t.Errorf("a block of %d bytes is too much for a slow link", len(q.Block))
			}
			kind := "block"
			if q.Cancel {
				kind = "cancel"
			} else if len(q.Block) == 0 {
				kind = "commit"
			}
			r.frames <- kind
			if kind == r.hold && (kind == "commit" || q.Offset > 0) {
				r.held <- msg.ID
				return laterOn{}
			}
			return map[string]bool{"ok": true}
		}
	})
	return r
}

func (r *upgradeRig) start() bool {
	r.t.Helper()
	size := int64(programBlock + 5)
	c := r.h.nodes.conn(r.mac.id)
	r.h.nodes.mu.Lock()
	c.updatePlatform = "linux/arm64"
	r.h.nodes.mu.Unlock()
	return r.h.startUpgrade(r.t.Context(), r.mac.id, c, domain.BootstrapTarget{Version: "3.0.2", Commit: upgradeNew, GOOS: "linux", GOARCH: "arm64", SizeBytes: size},
		upgradeOld, io.NopCloser(strings.NewReader(strings.Repeat("x", int(size)))), r.agreed, upgradeKept{})
}

func (r *upgradeRig) waits() string {
	r.t.Helper()
	select {
	case id := <-r.held:
		return id
	case <-time.After(4 * time.Second):
		r.t.Fatal("the device was not asked")
		return ""
	}
}

func (r *upgradeRig) cancel() int {
	r.t.Helper()
	return webCall(r.t, r.h, "POST", "/api/v1/nodes/"+string(r.mac.id)+"/upgrade", map[string]string{"action": "cancel"}, viaLocal).Code
}

// shows reads it the way the page does.
func (r *upgradeRig) shows(state, step, reason string) domain.NodeUpgrade {
	r.t.Helper()
	var last *domain.NodeUpgrade
	defer func() {
		if r.t.Failed() {
			r.t.Logf("last: %+v", last)
		}
	}()
	waitForCondition(r.t, 4*time.Second, func() bool {
		var got struct{ Nodes []domain.Node }
		if json.Unmarshal(webCall(r.t, r.h, "GET", "/api/v1/nodes", nil, viaLocal).Body.Bytes(), &got) != nil {
			return false
		}
		last = nil
		for _, n := range got.Nodes {
			if n.ID == r.mac.id {
				last = n.Upgrade
			}
		}
		return last != nil && last.State == state && last.Step == step && last.Reason == reason
	}, "upgrade "+state+" "+step+" "+reason)
	return *last
}

func (r *upgradeRig) later(by time.Duration) {
	r.h.mu.Lock()
	r.h.nowFn = func() time.Time { return time.Now().Add(by) }
	r.h.mu.Unlock()
}

func (r *upgradeRig) returns(version, commit string) {
	r.mac.version, r.mac.commit = version, commit
	r.mac.connect()
}

func TestUpgradeCancelledBeforeReplacing(t *testing.T) {
	r := newUpgradeRig(t, "block")
	if r.cancel() != http.StatusConflict {
		t.Fatal("cancelled what never began")
	}
	before := r.h.nodes.conn(r.mac.id)
	if !r.start() {
		t.Fatal("not started")
	}
	r.waits()
	if got := r.shows(domain.UpgradeRunning, domain.UpgradeDownload, ""); got.Sent != programBlock || got.Size != programBlock+5 || got.Version != "3.0.2" {
		t.Fatalf("%+v", got)
	}
	if r.start() {
		t.Fatal("two at a time")
	}
	if code := r.cancel(); code != http.StatusOK {
		t.Fatal(code)
	}
	r.shows(domain.UpgradeCancelled, domain.UpgradeDownload, "")
	for _, want := range []string{"block", "block", "cancel"} {
		if got := <-r.frames; got != want {
			t.Fatalf("device got %s, not %s", got, want)
		}
	}
	if len(r.frames) != 0 || r.h.nodes.conn(r.mac.id) != before {
		t.Fatal("the device was touched after the cancellation")
	}

	// It can be started again on the same connection, and goes through.
	r.hold = ""
	if !r.start() {
		t.Fatal("cannot start again")
	}
	r.shows(domain.UpgradeRunning, domain.UpgradeRestart, "")
	r.returns("3.0.2", upgradeNew)
	r.shows(domain.UpgradeDone, domain.UpgradeReconnect, "")
	r.later(upgradeNews + time.Minute)
	if got := r.h.upgradeOf(t.Context(), r.mac.id); got != nil {
		t.Fatalf("still news: %+v", got)
	}
}

func TestUpgradeCannotBeCancelledWhileReplacing(t *testing.T) {
	r := newUpgradeRig(t, "commit")
	r.start()
	id := r.waits()
	r.shows(domain.UpgradeRunning, domain.UpgradeInstall, "")
	if code := r.cancel(); code != http.StatusConflict {
		t.Fatal("cancelled too late", code)
	}
	// The code is the one of a busy device: that is how devices answer this.
	r.mac.send(protocol.WireMessage{ID: id, Error: &protocol.WireError{Code: protocol.CodeBusy, Message: protocol.UpdateRejected + ": no space left on device"}}, nil)
	if got := r.shows(domain.UpgradeFailed, domain.UpgradeInstall, "refused"); got.Detail != "no space left on device" {
		t.Fatalf("%+v", got)
	}
}

func TestUpgradeThatDoesNotComeBack(t *testing.T) {
	r := newUpgradeRig(t, "")
	r.start()
	r.shows(domain.UpgradeRunning, domain.UpgradeRestart, "")
	r.later(upgradeReturn + time.Second)
	late := r.shows(domain.UpgradeTimeout, domain.UpgradeReconnect, "")
	r.later(upgradeReturn + time.Hour)
	if again := r.shows(domain.UpgradeTimeout, domain.UpgradeReconnect, ""); again.ElapsedMillis != late.ElapsedMillis {
		t.Fatal("the clock goes on after the end")
	}
	r.returns("3.0.2", upgradeNew) // late, but there
	r.shows(domain.UpgradeDone, domain.UpgradeReconnect, "")
}

func TestUpgradeThatComesBackOld(t *testing.T) {
	r := newUpgradeRig(t, "commit")
	r.start()
	r.waits()
	r.mac.drop() // nobody knows whether it took the last frame
	r.shows(domain.UpgradeRunning, domain.UpgradeRestart, "unconfirmed")
	r.returns("3.0.1", upgradeOld)
	r.shows(domain.UpgradeFailed, domain.UpgradeReconnect, "old")
}

func TestUpgradeBrokenOffByTheDevice(t *testing.T) {
	r := newUpgradeRig(t, "block")
	r.start()
	r.waits()
	r.mac.drop()
	r.shows(domain.UpgradeFailed, domain.UpgradeDownload, "offline")
	r.returns("3.0.2", upgradeNew) // updated by hand
	if got := r.h.upgradeOf(t.Context(), r.mac.id); got != nil {
		t.Fatalf("%+v", got)
	}
}

// A block has to get through a link of a few dozen KB a second, as base64 in one frame.
func TestAProgramBlockFitsASlowLink(t *testing.T) {
	frame := programBlock*4/3 + 1024
	if got := writeTime(frame); got < time.Duration(frame/(10<<10))*time.Second {
		t.Fatalf("a block may only take %s to leave", got)
	}
	if writeTime(100) != 10*time.Second || writeTime(64<<20) != 90*time.Second {
		t.Fatal("small frames keep 10 seconds, and none waits for ever")
	}
}

func TestUpgradeWindowCancelsWithOutstandingReceipts(t *testing.T) {
	r := newUpgradeRig(t, "block")
	c := r.h.nodes.conn(r.mac.id)
	r.h.nodes.mu.Lock()
	c.updatePlatform = "linux/arm64"
	r.h.nodes.mu.Unlock()
	size := int64(10 * programBlock)
	if !r.h.startUpgrade(t.Context(), r.mac.id, c, domain.BootstrapTarget{Version: "3.0.2", Commit: upgradeNew, GOOS: "linux", GOARCH: "arm64", SizeBytes: size}, upgradeOld, io.NopCloser(strings.NewReader(strings.Repeat("x", int(size)))), nil, upgradeKept{}) {
		t.Fatal("start")
	}
	accept := func(id string) { r.mac.send(protocol.WireMessage{ID: id, Result: json.RawMessage(`{"ok":true}`)}, nil) }
	for range 3 {
		accept(r.waits())
	}
	ids := make([]string, programWindow)
	for i := range ids {
		ids[i] = r.waits()
	}
	accept(ids[3])
	accept(ids[2])
	if got := r.shows(domain.UpgradeRunning, domain.UpgradeDownload, ""); got.Sent != 4*programBlock {
		t.Fatal(got)
	}
	if code := r.cancel(); code != http.StatusOK {
		t.Fatal(code)
	}
	r.shows(domain.UpgradeCancelled, domain.UpgradeDownload, "")
	for range 8 {
		if kind := <-r.frames; kind != "block" {
			t.Fatal(kind)
		}
	}
	if kind := <-r.frames; kind != "cancel" {
		t.Fatal(kind)
	}
	r.h.nodes.mu.RLock()
	defer r.h.nodes.mu.RUnlock()
	if len(r.h.nodes.pendingRPC) != 0 || c.meter.bytes.Load() < size {
		t.Fatal("leaked pending RPC or no frame accounting")
	}
}
