package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/version"
)

const (
	upkeepKey   = "device-upkeep"
	upkeepTick  = 5 * time.Second
	followQuiet = 2 * time.Minute // he may be about to answer the turn that has just ended
	waitTold    = 2 * time.Hour   // then he hears once that it still waits
	slowTries   = 5               // in a row that broke off on the way
)

// upkeep is what the owner has decided for the program of one device. It is stored, so
// that it holds when the Hub itself is replaced meanwhile.
type upkeep struct {
	Follow bool        `json:"follow,omitempty"`
	Skip   string      `json:"skip,omitempty"` // the release that it does not take by itself
	Wait   *deviceWait `json:"wait,omitempty"`
}

// deviceWait is an upgrade or a restart that begins as soon as nothing is cut off by it.
// An upgrade is to whatever release is the newest then.
type deviceWait struct {
	Restart bool      `json:"restart,omitempty"`
	Since   time.Time `json:"since"`
	Started time.Time `json:"started,omitzero"` // when the program to be restarted was, by its own clock
}

// upkeepTry is how it has gone so far. It begins anew with the Hub.
type upkeepTry struct {
	judged *upgradeRun
	slow   int
	next   time.Time
	quiet  time.Time // since when nothing was seen to run there
}

type upkeeps struct {
	mu     sync.Mutex
	loaded bool
	on     map[domain.NodeID]upkeep
	wake   chan struct{}

	turn  sync.Mutex // one look at the devices at a time
	tried map[domain.NodeID]upkeepTry
}

func (k *upkeeps) load(ctx context.Context, h *Hub) error {
	if k.loaded {
		return nil
	}
	raw, err := h.store.GetSystemState(ctx, upkeepKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	on := map[domain.NodeID]upkeep{}
	if raw != "" {
		if err = json.Unmarshal([]byte(raw), &on); err != nil {
			return err
		}
	}
	k.on, k.loaded, k.wake = on, true, make(chan struct{}, 1)
	for id, one := range on {
		h.slots.setWaits(id, one.Wait != nil)
	}
	return nil
}

func keepOf(ctx context.Context, h *Hub, id domain.NodeID) upkeep {
	k := &h.upgrades.keep
	k.mu.Lock()
	defer k.mu.Unlock()
	_ = k.load(context.WithoutCancel(ctx), h)
	return k.on[id]
}

// changeKeep puts down a decision of the owner, or that it has been carried out.
func changeKeep(ctx context.Context, h *Hub, id domain.NodeID, how func(*upkeep)) error {
	ctx = context.WithoutCancel(ctx)
	k := &h.upgrades.keep
	k.mu.Lock()
	err := k.load(ctx, h)
	if err == nil {
		now, all := k.on[id], maps.Clone(k.on)
		how(&now)
		if now == (upkeep{}) {
			delete(all, id)
		} else {
			all[id] = now
		}
		var raw []byte
		if raw, err = json.Marshal(all); err == nil {
			err = h.store.SetSystemState(ctx, upkeepKey, string(raw))
		}
		if err == nil {
			k.on = all
			h.slots.setWaits(id, now.Wait != nil)
			select {
			case k.wake <- struct{}{}:
			default:
			}
		}
	}
	k.mu.Unlock()
	if err != nil {
		return err
	}
	h.bus.Publish("node.updated", map[string]any{"node_id": id})
	if h.nodes.IsOnline(id) {
		startQueued(ctx, h, id) // what was kept back for it
	}
	return nil
}

func watchUpkeep(ctx context.Context, h *Hub) {
	keepOf(ctx, h, "")
	tick := time.NewTicker(upkeepTick)
	defer tick.Stop()
	for {
		tendUpkeep(ctx, h)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-h.upgrades.keep.wake:
		}
	}
}

// tendUpkeep looks at each device that waits for its upgrade or follows the releases.
func tendUpkeep(ctx context.Context, h *Hub) {
	k := &h.upgrades.keep
	k.turn.Lock()
	defer k.turn.Unlock()
	k.mu.Lock()
	_ = k.load(ctx, h)
	all := k.on // never changed in place
	k.mu.Unlock()
	if k.tried == nil {
		k.tried = map[domain.NodeID]upkeepTry{}
	}
	programs := sync.OnceValue(h.upgradePrograms)
	for id, one := range all {
		if one.Wait == nil && !one.Follow || ctx.Err() != nil {
			continue
		}
		try := k.tried[id]
		if err := tendDevice(ctx, h, id, one, &try, programs); err != nil {
			log.Printf("alex hub: upkeep of node %q: %v", id, err)
		}
		k.tried[id] = try
	}
}

func tendDevice(ctx context.Context, h *Hub, id domain.NodeID, k upkeep, try *upkeepTry, programs func() []resolvedBootstrapTarget) error {
	n, err := h.store.GetNode(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return changeKeep(ctx, h, id, func(k *upkeep) { *k = upkeep{} })
	}
	if err != nil {
		return err
	}
	done := func() error { return changeKeep(ctx, h, id, func(k *upkeep) { k.Wait = nil }) }
	last, run := lastUpgrade(h, id), h.upgrades.of(id)
	if last != nil && last.State == domain.UpgradeRunning {
		if last.Auto && k.Wait == nil && h.slots.wanted(id) {
			run.giveUp() // nobody asked for it, and now somebody waits for an answer
		}
		return nil
	}
	if run != nil && run != try.judged && run.kept {
		try.judged = run
		if last != nil && last.State == domain.UpgradeTimeout {
			try.judged = nil // it can still come back
			return nil
		}
		if over := try.judge(h.now(), run); over {
			log.Printf("alex hub: upkeep of node %q gives up on %s", id, run.target.Version)
			*try = upkeepTry{judged: run}
			if k.Wait != nil {
				return done()
			}
			return changeKeep(ctx, h, id, func(k *upkeep) { k.Skip = run.target.Commit })
		}
	}
	if !h.nodes.isRegistered(id) || h.now().Before(try.next) {
		try.quiet = time.Time{}
		return nil
	}
	if k.Wait != nil && k.Wait.Restart {
		plan, c := planRestart(ctx, h, id)
		switch {
		case plan.State == "local" || plan.State == "old" || c != nil && !startOf(h, c).Equal(k.Wait.Started):
			return done()
		case plan.State == "ready":
			startRestart(ctx, h, id, c, nil, true)
		}
		return nil
	}
	target := version.Current()
	if k.Wait == nil && (k.Skip == target.Commit || n.Commit == target.Commit) {
		return nil
	}
	targets := programs()
	plan, c := h.planUpgrade(ctx, n, targets, target)
	switch plan.State {
	case "current", "newer", "local", "manual", "unknown": // there is nothing left to wait for
		if k.Wait != nil {
			return done()
		}
	case "ready":
		if k.Wait == nil {
			if try.quiet.IsZero() {
				try.quiet = h.now()
			}
			if h.now().Sub(try.quiet) < followQuiet {
				return nil
			}
		}
		one, f, err := openPackage(targets, plan, plan.Packages[0].SHA256)
		if err != nil {
			return err
		}
		if !h.startUpgrade(ctx, id, c, one, plan.Commit, f, nil, upgradeKept{auto: k.Wait == nil, kept: true}) {
			_ = f.Close()
		}
		return nil
	}
	try.quiet = time.Time{}
	return nil
}

// judge takes in how one try has ended, and tells whether there is no use in another.
func (t *upkeepTry) judge(now time.Time, run *upgradeRun) (over bool) {
	run.mu.Lock()
	state, reason, auto := run.view.State, run.view.Reason, run.view.Auto
	run.mu.Unlock()
	pause := 2 * upkeepTick
	if auto {
		pause = followQuiet
	}
	switch {
	case state == domain.UpgradeDone:
		t.slow = 0
		return false
	case state != domain.UpgradeFailed:
	case reason == "refused" || reason == "old":
		return true
	case reason == "busy" || reason == "jobs" || reason == "changed":
	default:
		if t.slow++; t.slow >= slowTries {
			return true
		}
		pause = time.Duration(t.slow) * time.Minute
	}
	t.next = now.Add(pause)
	return false
}

func startOf(h *Hub, c *nodeConn) time.Time {
	h.nodes.mu.RLock()
	defer h.nodes.mu.RUnlock()
	return c.started
}

// waitFor has an upgrade or a restart begin when what runs there has ended.
func waitFor(ctx context.Context, h *Hub, id domain.NodeID, c *nodeConn, restart bool) error {
	wait := deviceWait{Restart: restart, Since: h.now()}
	if restart {
		wait.Started = startOf(h, c)
	}
	h.upgrades.keep.forget(id)
	return changeKeep(ctx, h, id, func(k *upkeep) { k.Wait = &wait })
}

// forget has a new decision begin with a clean sheet.
func (k *upkeeps) forget(id domain.NodeID) {
	k.turn.Lock()
	defer k.turn.Unlock()
	if try, ok := k.tried[id]; ok {
		k.tried[id] = upkeepTry{judged: try.judged}
	}
}

// callOffUpgrade ends the wait and what may have begun of it. It tells whether there was anything,
// and that it could still be stopped.
func callOffUpgrade(ctx context.Context, h *Hub, id domain.NodeID) bool {
	waits := keepOf(ctx, h, id).Wait != nil
	if run := h.upgrades.of(id); run != nil && run.state() == domain.UpgradeRunning {
		if !h.cancelUpgrade(ctx, id) {
			return false
		}
		if run.view.Auto { // never changes
			_ = changeKeep(ctx, h, id, func(k *upkeep) { k.Skip = run.target.Commit })
		}
		waits = true
	}
	if !waits {
		return false
	}
	return changeKeep(ctx, h, id, func(k *upkeep) { k.Wait = nil }) == nil
}

// waitingUpgrade is what the page shows of it.
func waitingUpgrade(ctx context.Context, h *Hub, id domain.NodeID, last *domain.NodeUpgrade) *domain.NodeUpgrade {
	k := keepOf(ctx, h, id)
	if k.Wait == nil || last != nil && (last.State == domain.UpgradeRunning || last.State == domain.UpgradeTimeout) {
		return last
	}
	if last != nil && last.State == domain.UpgradeDone && !h.upgrades.of(id).started.Before(k.Wait.Since) {
		return last // that was it, and the wait is about to be cleared away
	}
	s := h.slots.Status(id)
	out := domain.NodeUpgrade{State: domain.UpgradeWaiting, Restart: k.Wait.Restart, Version: version.Version,
		Left: s.Active + s.WaitingApproval, Asks: s.WaitingApproval > 0, ElapsedMillis: h.now().Sub(k.Wait.Since).Milliseconds()}
	for _, w := range h.nodes.holding(id) {
		out.Left += w.Count
	}
	if last != nil && last.State == domain.UpgradeFailed {
		out.Reason = last.Reason
	}
	return &out
}

// longWaits tells him once of each device that waits for hours.
func longWaits(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		w := keepOf(ctx, h, n.ID).Wait
		if w == nil || h.now().Sub(w.Since) < waitTold || w.Since.Add(waitTold).Before(since) {
			continue
		}
		c := notice{kind: noticeWait, id: fmt.Sprintf("upkeep-%s-%d", n.ID, w.Since.UnixNano()), destination: "/nodes/" + string(n.ID),
			title: n.Name, label: say.T("还没升级"), why: say.T("等了两小时，上面一直有事在做"), next: say.T("它会接着等，不会打断任何事。要现在升级或取消，%s")}
		if w.Restart {
			c.label, c.next = say.T("还没重启"), say.T("它会接着等，不会打断任何事。要现在重启或取消，%s")
		}
		if h.slots.Status(n.ID).WaitingApproval > 0 {
			c.why = say.T("等了两小时，上面有一步在等你批准")
		}
		if !h.nodes.IsOnline(n.ID) {
			c.why = say.T("等了两小时，这台设备没有连着")
		}
		out = append(out, c)
	}
	return out, nil
}
