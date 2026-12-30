package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

var cutTo = domain.BootstrapTarget{Version: "3.0.2", Commit: strings.Repeat("b", 40), GOOS: "linux", GOARCH: "arm64", SizeBytes: 3}

// cutDesk is a device that can be upgraded while it is at work. What it says to the
// program comes from takes.
func cutDesk(t *testing.T, tier string, takes func(protocol.DeviceUpdate) any) (*Hub, *stopDevice) {
	t.Helper()
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) {
		d.answer = func(msg protocol.WireMessage) any {
			var q protocol.DeviceUpdate
			if msg.Method != protocol.MethodDeviceUpdate || json.Unmarshal(msg.Params, &q) != nil {
				return nil
			}
			if takes != nil && !q.Cancel {
				if out := takes(q); out != nil {
					return out
				}
			}
			return map[string]bool{"ok": true}
		}
	})
	inSettings(t, h, tier)
	c := h.nodes.conn(mac.id)
	h.nodes.mu.Lock()
	c.version, c.commit, c.updatePlatform, c.interrupts = "3.0.1", strings.Repeat("a", 40), "linux/arm64", true
	h.nodes.mu.Unlock()
	return h, mac
}

func cutPlan(t *testing.T, h *Hub, mac *stopDevice) upgradePlan {
	t.Helper()
	n, err := h.store.GetNode(t.Context(), mac.id)
	if err != nil {
		t.Fatal(err)
	}
	plan, _ := h.planUpgrade(t.Context(), n, []resolvedBootstrapTarget{{meta: cutTo}}, version.Info{Version: cutTo.Version, Commit: cutTo.Commit})
	if plan.State != "busy" || plan.Interrupt == nil {
		t.Fatalf("the device is at work, and the plan is %+v", plan)
	}
	return plan
}

func agreedOn(plan upgradePlan) map[string]bool {
	agreed := map[string]bool{}
	for _, turn := range plan.Interrupt.Turns {
		agreed[turn.ID] = turn.GoesOn
	}
	return agreed
}

func cutNow(t *testing.T, h *Hub, mac *stopDevice, agreed map[string]bool) error {
	t.Helper()
	return h.pushProgram(t.Context(), mac.id, h.nodes.conn(mac.id), cutTo, strings.Repeat("a", 40), strings.NewReader("abc"),
		&upgradeRun{tell: func() {}, view: domain.NodeUpgrade{State: domain.UpgradeRunning, Step: domain.UpgradeDownload}}, agreed)
}

// He agrees to cut off what runs. What comes in meanwhile waits, and the turn goes on in
// its own session once the device is back.
func TestUpgradeCutsOffWhatHeAgreedTo(t *testing.T) {
	var asked atomic.Int32
	h, mac := cutDesk(t, "bypass", func(q protocol.DeviceUpdate) any {
		if !q.Interrupt {
			t.Error("the device is not told that he agreed")
		}
		if asked.Add(1) == 1 {
			return laterOn{}
		}
		return nil
	})
	res := chat(t, h, "跑一遍数据", nil)
	cmd := mac.dispatched(1)
	mac.opens(cmd)
	pushStep(mac, cmd, protocol.EventToolStarted, "one", "running")
	waitForCondition(t, 5*time.Second, func() bool { runs, _ := h.store.OpenToolRuns(t.Context(), cmd.SessionID); return len(runs) == 1 }, "the step")
	plan := cutPlan(t, h, mac)
	if turns := plan.Interrupt.Turns; !plan.Interrupt.Offer || len(turns) != 1 || !turns[0].GoesOn || turns[0].Thread != res.ThreadID || len(turns[0].Steps) != 1 || turns[0].Steps[0] != "git push origin main" {
		t.Fatalf("he is shown %+v", plan.Interrupt)
	}
	for what, agreed := range map[string]map[string]bool{"nothing": {}, "another turn": {"cmd_other": true}} {
		if err := cutNow(t, h, mac, agreed); !errors.Is(err, errUpdateChanged) || asked.Load() != 0 {
			t.Fatalf("agreed to %s: %v, and the device was asked %d times", what, err, asked.Load())
		}
	}
	done := make(chan error, 1)
	go func() { done <- cutNow(t, h, mac, agreedOn(plan)) }()
	waitForCondition(t, 5*time.Second, func() bool { return asked.Load() == 1 }, "the first block")
	later := chat(t, h, "再看一眼", map[string]string{"node": "mac"})
	if !later.Queued {
		t.Error("a turn began while the program was on its way")
	}
	mac.takesBlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 5*time.Second, func() bool { return !h.nodes.IsOnline(mac.id) }, "the old program to be let go")
	mac.connect()
	next := mac.dispatched(2)
	if next.PriorCommandID != cmd.CommandID || next.SessionID != cmd.SessionID || next.ResumeRef != "cli-1" {
		t.Fatalf("goes on as %+v", next)
	}
	if other := mac.dispatched(3); other.ThreadID != later.ThreadID {
		t.Fatalf("then comes %+v", other)
	}
}

// Something else begins while the program is on its way, or the device is at something
// that nobody goes on with. Then nothing is cut off, and what waited begins.
func TestUpgradeThatDoesNotCutOff(t *testing.T) {
	for _, why := range []string{"asks him", "jobs"} {
		var h *Hub
		var mac *stopDevice
		var cmd protocol.DispatchCommandParams
		var waits SendResult
		h, mac = cutDesk(t, "auto", func(q protocol.DeviceUpdate) any {
			if len(q.Block) == 0 {
				t.Errorf("%s: the program was replaced", why)
			}
			if why == "jobs" {
				return &protocol.WireError{Code: protocol.CodeInUse}
			}
			return laterOn{}
		})
		chat(t, h, "跑一遍数据", nil)
		cmd = mac.dispatched(1)
		mac.opens(cmd)
		waitForCondition(t, 5*time.Second, func() bool { return cutPlan(t, h, mac).Interrupt.Turns[0].GoesOn }, "it to begin")
		agreed := agreedOn(cutPlan(t, h, mac))
		if why == "jobs" {
			if err := cutNow(t, h, mac, agreed); !errors.Is(err, errUpdateJobs) {
				t.Fatalf("the device refused: %v", err)
			}
		} else {
			done := make(chan error, 1)
			go func() { done <- cutNow(t, h, mac, agreed) }()
			waitForCondition(t, 5*time.Second, func() bool { return mac.count(protocol.MethodDeviceUpdate) == 1 }, "the first block")
			if waits = chat(t, h, "再看一眼", map[string]string{"node": "mac"}); !waits.Queued {
				t.Error("a turn began while the program was on its way")
			}
			asksToPush(mac, cmd)
			waitForCondition(t, 5*time.Second, func() bool { return cutsBlocked(t, h, mac) != "" }, "it to ask")
			mac.takesBlock()
			if err := <-done; !errors.Is(err, errUpdateChanged) {
				t.Fatalf("it asks for approval now: %v", err)
			}
			if next := mac.dispatched(2); next.ThreadID != waits.ThreadID {
				t.Errorf("what waited did not begin: %+v", next)
			}
		}
		if !h.nodes.IsOnline(mac.id) || h.slots.Status(mac.id).Queued != 0 {
			t.Errorf("%s: online %v, %+v", why, h.nodes.IsOnline(mac.id), h.slots.Status(mac.id))
		}
	}
}

// takesBlock answers the last block, which was held back.
func (d *stopDevice) takesBlock() {
	d.t.Helper()
	var id string
	d.mu.Lock()
	for _, msg := range d.got {
		if msg.Method == protocol.MethodDeviceUpdate {
			id = msg.ID
		}
	}
	d.mu.Unlock()
	d.send(protocol.WireMessage{ID: id, Result: json.RawMessage(`{"ok":true}`)}, nil)
}

func asksToPush(mac *stopDevice, cmd protocol.DispatchCommandParams) {
	mac.t.Helper()
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"command_id": cmd.CommandID, "approval_id": "apr_1", "kind": domain.ApprovalToolPerm, "payload": `{"command":"git push"}`})
}

func cutsBlocked(t *testing.T, h *Hub, mac *stopDevice) string {
	t.Helper()
	out, err := interrupts(t.Context(), h, mac.id, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range out.Turns {
		if turn.Blocks != "" {
			return turn.Blocks
		}
	}
	return ""
}

// He is told before he agrees what will not go on, and what has to be settled first.
func TestWhatAnUpgradeWouldCutOff(t *testing.T) {
	for _, c := range []struct {
		name, tier    string
		then          func(*testing.T, *Hub, *stopDevice, protocol.DispatchCommandParams)
		why           string
		asks, blocks  string
		offer, goesOn bool
	}{
		{name: "it has not begun", tier: "bypass", why: "还没真正开始", offer: true},
		{name: "it runs", tier: "bypass", then: func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) { mac.opens(cmd) }, offer: true, goesOn: true},
		{name: "he stopped it", tier: "bypass", then: func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.opens(cmd)
			mac.ignores = true
			pressStop(t, h, cmd.ThreadID)
		}, why: "你已经叫停", offer: true},
		{name: "a bounded round", tier: "bypass", then: func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.opens(cmd)
			if _, err := h.store.Writer().ExecContext(t.Context(), `UPDATE instructions SET item=json_set(item,'$.bounded_round',1) WHERE id=?`, cmd.CommandID); err != nil {
				t.Fatal(err)
			}
		}, why: "限定轮次", offer: true},
		{name: "the budget is used up", tier: "bypass", then: func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.opens(cmd)
			spendAll(t, h)
		}, why: "预算暂停", offer: true},
		{name: "every step is asked for", tier: "default", then: func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.opens(cmd)
			asksToPush(mac, cmd)
		}, asks: "git push", offer: true, goesOn: true},
		{name: "the executor may decide otherwise", tier: "auto", then: func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.opens(cmd)
			asksToPush(mac, cmd)
		}, blocks: "先批准或拒绝再升级", goesOn: true},
		{name: "it asks him something", tier: "bypass", then: func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.opens(cmd)
			sess, err := h.store.GetSession(t.Context(), cmd.SessionID)
			th, e := h.store.GetThread(t.Context(), cmd.ThreadID)
			if err = errors.Join(err, e); err == nil {
				_, err = askChoice(t.Context(), h, sess, th, json.RawMessage(`{"question":"发哪一版？","options":[{"name":"新的","result":"发新的"},{"name":"旧的","result":"留旧的"}]}`))
			}
			if err != nil {
				t.Fatal(err)
			}
		}, blocks: "正在问你一件事", goesOn: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, mac := cutDesk(t, c.tier, nil)
			chat(t, h, "跑一遍数据", nil)
			cmd := mac.dispatched(1)
			if c.then != nil {
				c.then(t, h, mac, cmd)
			}
			var got cutTurn
			var offer bool
			ok := func() bool {
				cut := cutPlan(t, h, mac).Interrupt
				if len(cut.Turns) != 1 {
					t.Fatalf("%+v", cut)
				}
				got, offer = cut.Turns[0], cut.Offer
				return offer == c.offer && got.GoesOn == c.goesOn && (got.Why != "") == (c.why != "") && strings.Contains(got.Why, c.why) &&
					(got.Asks != "") == (c.asks != "") && strings.Contains(got.Asks, c.asks) && (got.Blocks != "") == (c.blocks != "") && strings.Contains(got.Blocks, c.blocks)
			}
			for until := time.Now().Add(3 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(until) {
					t.Fatalf("offered %v, and he is shown %+v", offer, got)
				}
			}
			h.nodes.mu.Lock()
			h.nodes.conns[mac.id].interrupts = false
			h.nodes.mu.Unlock()
			if cut := cutPlan(t, h, mac).Interrupt; cut.Offer || !cut.Old {
				t.Errorf("an older program is offered to be cut off: %+v", cut)
			}
			if err := cutNow(t, h, mac, map[string]bool{got.ID: got.GoesOn}); !errors.Is(err, errUpdateBusy) || mac.count(protocol.MethodDeviceUpdate) != 0 {
				t.Errorf("an older program was sent what it does not know: %v", err)
			}
		})
	}
}

// While the program is on its way he can cancel, and nothing has been cut off: the turn
// runs, also past an approval, and only what is new waits. Once he cannot any more, the
// turn is cut off along with the old program.
func TestTurnsRunUntilTheUpgradeCannotBeCancelled(t *testing.T) {
	r := newUpgradeRig(t, "block")
	inSettings(t, r.h, "default")
	allow := func() {
		r.h.nodes.mu.Lock()
		r.h.nodes.conns[r.mac.id].interrupts = true
		r.h.nodes.mu.Unlock()
	}
	allow()
	chat(t, r.h, "跑一遍数据", nil)
	cmd := r.mac.dispatched(1)
	r.mac.opens(cmd)
	asksToPush(r.mac, cmd)
	waitForCondition(t, 5*time.Second, func() bool { return r.h.slots.Status(r.mac.id).WaitingApproval == 1 }, "it to ask")
	r.agreed = map[string]bool{cmd.CommandID: true}
	if !r.start() {
		t.Fatal("not started")
	}
	r.waits()
	if got := r.shows(domain.UpgradeRunning, domain.UpgradeDownload, ""); !got.Interrupts {
		t.Errorf("the page is not told that it cuts something off: %+v", got)
	}
	later := chat(t, r.h, "再看一眼", map[string]string{"node": "studio"})
	if !later.Queued {
		t.Error("a turn began while the program was on its way")
	}
	if err := r.h.ResolveApproval(t.Context(), "apr_1", true, "owner", ""); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 5*time.Second, func() bool { return r.mac.count(protocol.MethodResolveApproval) == 1 }, "his answer to reach the turn")
	if code := r.cancel(); code != http.StatusOK {
		t.Fatal(code)
	}
	r.shows(domain.UpgradeCancelled, domain.UpgradeDownload, "")
	next := r.mac.dispatched(2)
	if sess, err := r.h.store.GetSession(t.Context(), cmd.SessionID); err != nil || sess.Status != domain.SessionRunning || next.ThreadID != later.ThreadID || !r.h.nodes.IsOnline(r.mac.id) || r.mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatalf("cancelling was felt: %+v, then came %+v, %v", sess.Status, next, err)
	}
	for len(r.frames) > 0 {
		if <-r.frames == "commit" {
			t.Fatal("the program was replaced")
		}
	}

	r.mac.opens(next)
	waitForCondition(t, 5*time.Second, func() bool {
		cut, _ := interrupts(t.Context(), r.h, r.mac.id, nil)
		return len(cut.Turns) == 2 && cut.Turns[0].GoesOn && cut.Turns[1].GoesOn
	}, "both to run")
	r.hold, r.agreed = "commit", map[string]bool{cmd.CommandID: true, next.CommandID: true}
	if !r.start() {
		t.Fatal("cannot start again")
	}
	id := r.waits()
	r.shows(domain.UpgradeRunning, domain.UpgradeInstall, "")
	if code := r.cancel(); code != http.StatusConflict {
		t.Fatal("cancelled too late", code)
	}
	r.mac.send(protocol.WireMessage{ID: id, Result: json.RawMessage(`{"ok":true}`)}, nil)
	r.shows(domain.UpgradeRunning, domain.UpgradeRestart, "")
	waitForCondition(t, 5*time.Second, func() bool { return !r.h.nodes.IsOnline(r.mac.id) }, "the old program to be let go")
	r.returns("3.0.2", upgradeNew)
	r.shows(domain.UpgradeDone, domain.UpgradeReconnect, "")
	prior := []string{r.mac.dispatched(3).PriorCommandID, r.mac.dispatched(4).PriorCommandID}
	if !slices.Contains(prior, cmd.CommandID) || !slices.Contains(prior, next.CommandID) {
		t.Fatalf("they do not go on: %v", prior)
	}
}

// The page says why a program was not replaced although he agreed.
func TestUpgradeSaysWhatWasInTheWay(t *testing.T) {
	r := newUpgradeRig(t, "commit")
	r.h.nodes.mu.Lock()
	r.h.nodes.conns[r.mac.id].interrupts = true
	r.h.nodes.mu.Unlock()
	r.agreed = map[string]bool{}
	r.start()
	r.mac.send(protocol.WireMessage{ID: r.waits(), Error: &protocol.WireError{Code: protocol.CodeInUse}}, nil)
	r.shows(domain.UpgradeFailed, domain.UpgradeInstall, "jobs")
	chat(t, r.h, "跑一遍数据", nil)
	r.mac.dispatched(1)
	r.start()
	r.shows(domain.UpgradeFailed, domain.UpgradeDownload, "changed")
}
