package hub

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const (
	// A new program that has not signed in by then is reported as missing. It
	// still counts when it comes later.
	upgradeReturn = time.Minute
	// How long the page goes on telling of an upgrade that needs nothing more.
	upgradeNews = 10 * time.Minute
)

// upgradeRun is one upgrade, or one restart, the owner started from the page. It belongs to the Hub
// and not to the request, so that a reloaded page finds it again. It is not stored:
// a Hub that restarts breaks off the transfer, and the device keeps its program.
type upgradeRun struct {
	fullOnly bool      // sender only: do not displace a resumed full stream by reoffering a rejected delta
	old      *nodeConn // whoever registers on another socket has restarted or reconnected
	target   domain.BootstrapTarget
	since    time.Time // when the program to be restarted was started, by the clock of the device
	cancel   context.CancelFunc
	tell     func()        // the pages, never under mu
	kept     bool          // the Hub began it by itself, as the owner had decided, see upkeep
	silent   bool          // under mu: it ended as if it had never begun
	done     chan struct{} // closed once nothing more is sent to the device

	mu        sync.Mutex
	view      domain.NodeUpgrade
	stopped   bool // by the owner
	started   time.Time
	restarted time.Time
	ended     time.Time
}

func carrying(step string) bool {
	return step == domain.UpgradeDownload || step == domain.UpgradeSettle
}

type upgradeRuns struct {
	keep     upkeeps
	programs func() []resolvedBootstrapTarget // those of a test, in place of the built ones

	mu sync.Mutex
	on map[domain.NodeID]*upgradeRun
}

func (u *upgradeRuns) of(id domain.NodeID) *upgradeRun {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.on[id]
}

// begin refuses a second upgrade while one is still under way.
func (u *upgradeRuns) begin(id domain.NodeID, run *upgradeRun) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if before := u.on[id]; before != nil && before.state() == domain.UpgradeRunning {
		return false
	}
	if u.on == nil {
		u.on = make(map[domain.NodeID]*upgradeRun)
	}
	u.on[id] = run
	return true
}

func (r *upgradeRun) state() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.view.State
}

func (r *upgradeRun) sent(bytes int64) {
	r.mu.Lock()
	r.view.Sent = bytes
	r.mu.Unlock()
}

// commit is the point of no return: either he has cancelled before it, or he no
// longer can. The device replaces its program on the very next frame.
func (r *upgradeRun) commit() bool {
	r.mu.Lock()
	ok := !r.stopped && r.view.State == domain.UpgradeRunning
	if ok {
		r.view.Step = domain.UpgradeInstall
	}
	r.mu.Unlock()
	if ok {
		r.tell()
	}
	return ok
}

// at moves on to another step before that point, and returns the one before.
func (r *upgradeRun) at(step string) (was string) {
	r.mu.Lock()
	was, r.view.Step = r.view.Step, step
	r.mu.Unlock()
	r.tell()
	return was
}

// reopen goes back to before that point: the device did not take the last frame yet.
func (r *upgradeRun) reopen() { r.at(domain.UpgradeSettle) }

// giveUp is a stop that is not worth telling of.
func (r *upgradeRun) giveUp() {
	if r.stop() {
		r.mu.Lock()
		r.silent = true
		r.mu.Unlock()
	}
}

func (r *upgradeRun) stop() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.view.State != domain.UpgradeRunning || !carrying(r.view.Step) {
		return false
	}
	r.stopped = true
	r.cancel()
	return true
}

// finish takes in how the transfer went. The device may have been back before.
func (r *upgradeRun) finish(err error, connected bool, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.view.State != domain.UpgradeRunning {
		return
	}
	committed := !carrying(r.view.Step)
	if err == nil || committed && errors.Is(err, errNoReply) {
		r.view.Step, r.restarted = domain.UpgradeRestart, now
		if err != nil {
			r.view.Reason = "unconfirmed"
		}
		return
	}
	r.ended = now
	if r.stopped {
		r.view.State = domain.UpgradeCancelled
		return
	}
	r.view.State, r.view.Reason = domain.UpgradeFailed, "failed"
	var refused *protocol.WireError
	switch {
	case errors.Is(err, errUpdateBusy):
		r.view.Reason = "busy"
		r.silent = r.silent || r.view.Auto
	case errors.Is(err, errUpdateJobs):
		r.view.Reason = "jobs"
	case errors.Is(err, errUpdateChanged):
		r.view.Reason = "changed"
	case errors.As(err, &refused):
		r.view.Reason = "refused"
		r.view.Detail = strings.TrimPrefix(strings.TrimPrefix(refused.Message, protocol.UpdateRejected), ": ")
	case !connected:
		r.view.Reason = "offline"
	case errors.Is(err, errNoReply), errors.Is(err, context.DeadlineExceeded):
		r.view.Reason = "slow"
	}
}

// upgradeKept says that nobody is asking for it at this moment: he decided to have it once
// the device is idle, or auto, with each release.
type upgradeKept struct{ auto, kept bool }

// startUpgrade returns at once. What becomes of it is on the device from then on.
func (h *Hub) startUpgrade(ctx context.Context, id domain.NodeID, c *nodeConn, meta domain.BootstrapTarget, from string, program io.ReadCloser, agreed map[string]bool, by upgradeKept) bool {
	run := &upgradeRun{old: c, target: meta, kept: by.kept, view: domain.NodeUpgrade{Version: meta.Version, Size: meta.SizeBytes, Interrupts: agreed != nil, Auto: by.auto}}
	return run.begin(ctx, h, id, func(ctx context.Context) error {
		defer func() { _ = program.Close() }()
		err := h.pushProgram(ctx, id, c, meta, from, program, run, agreed)
		// Only an idle-device transfer may follow a short break, and only
		// before committing. Never replay consent to interrupt a turn.
		file, ok := program.(io.Seeker)
		if err == nil || agreed != nil || !ok || ctx.Err() != nil || h.nodes.conn(id) == c && !errors.Is(err, errNodeOffline) {
			return err
		}
		next := run.reconnected(ctx, h.nodes, id, from)
		if next == nil {
			return err
		}
		if h.upgradeBusy(ctx, id) {
			return errUpdateBusy
		}
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		return h.pushProgram(ctx, id, next, meta, from, program, run, nil)
	})
}

// Permit one retry on the same authenticated device. Another installation,
// a new key, unregistered capabilities or cancellation invalidates it.
func (run *upgradeRun) reconnected(ctx context.Context, nh *NodeHub, id domain.NodeID, from string) *nodeConn {
	run.mu.Lock()
	allowed := !run.stopped && carrying(run.view.Step)
	run.mu.Unlock()
	if !allowed {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		nh.mu.Lock()
		old, next := run.old, nh.conns[id]
		if !old.updateStream || old.key == "" || next != nil && (!next.registered || !next.updateStream || next.key != old.key || next.commit != from || !next.started.Equal(old.started)) {
			nh.mu.Unlock()
			return nil
		}
		if next != nil && next != old {
			run.old = next // upgradeOf must wait for a registration after this one
			nh.mu.Unlock()
			return next
		}
		nh.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// begin does the work in the background, unless something else is under way there.
func (run *upgradeRun) begin(ctx context.Context, h *Hub, id domain.NodeID, work func(context.Context) error) bool {
	lastUpgrade(h, id) // the one before may have ended with nobody looking
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	run.cancel, run.started, run.done = cancel, h.now(), make(chan struct{})
	run.tell = func() { h.bus.Publish("node.updated", map[string]any{"node_id": id}) }
	run.view.State, run.view.Step = domain.UpgradeRunning, domain.UpgradeDownload
	if !h.upgrades.begin(id, run) {
		cancel()
		return false
	}
	run.tell()
	go func() {
		defer cancel()
		err := work(ctx)
		run.finish(err, h.nodes.conn(id) == run.old, h.now())
		close(run.done)
		run.tell()
	}()
	return true
}

// cancelUpgrade returns once the device was told to drop what it had received.
func (h *Hub) cancelUpgrade(ctx context.Context, id domain.NodeID) bool {
	run := h.upgrades.of(id)
	if run == nil || !run.stop() {
		return false
	}
	select {
	case <-run.done:
	case <-ctx.Done():
	}
	return true
}

// upgradeOf is what the page shows of it: one that waits for its turn, or the last one.
func (h *Hub) upgradeOf(ctx context.Context, id domain.NodeID) *domain.NodeUpgrade {
	return waitingUpgrade(ctx, h, id, lastUpgrade(h, id))
}

// lastUpgrade is how far the last upgrade of a device has come. Only a program that
// registers anew with the promised build ends it well, or for a restart one that was
// started since.
func lastUpgrade(h *Hub, id domain.NodeID) *domain.NodeUpgrade {
	r := h.upgrades.of(id)
	if r == nil {
		return nil
	}
	now := h.now()
	var back, updated bool
	var since time.Time
	h.nodes.mu.RLock()
	if c := h.nodes.conns[id]; c != nil && c.registered && c != r.old {
		back, updated, since = true, c.version == r.target.Version && c.commit == r.target.Commit, c.since
		if r.view.Restart { // never changes
			updated = c.started.After(r.since)
		}
	}
	h.nodes.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	committed := !carrying(r.view.Step)
	waiting := r.view.State == domain.UpgradeRunning || r.view.State == domain.UpgradeTimeout
	switch {
	case back && updated && !committed && r.view.State != domain.UpgradeRunning:
		return nil // somebody updated it by hand since
	case back && updated && committed && r.view.State != domain.UpgradeDone:
		r.view.State, r.view.Step, r.ended = domain.UpgradeDone, domain.UpgradeReconnect, since
		r.view.Reason, r.view.Detail = "", ""
	case back && !updated && committed && waiting:
		r.view.State, r.view.Step, r.view.Reason, r.ended = domain.UpgradeFailed, domain.UpgradeReconnect, "old", since
	case r.view.State == domain.UpgradeRunning && r.view.Step == domain.UpgradeRestart && now.Sub(r.restarted) >= upgradeReturn:
		r.view.State, r.view.Step, r.ended = domain.UpgradeTimeout, domain.UpgradeReconnect, r.restarted.Add(upgradeReturn)
	}
	if r.silent && r.view.State != domain.UpgradeRunning {
		return nil
	}
	out, until := r.view, r.ended
	if out.State == domain.UpgradeRunning {
		until = now
	} else if (out.State == domain.UpgradeDone || out.State == domain.UpgradeCancelled) && now.Sub(r.ended) > upgradeNews {
		return nil
	}
	out.ElapsedMillis = max(0, until.Sub(r.started).Milliseconds())
	return &out
}
