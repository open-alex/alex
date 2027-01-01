package node

import (
	"context"
	"encoding/json"
	"math/bits"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// watchStarts ends the turns of a CLI that never got going, and keeps such a CLI
// out of use for as long as it does not answer.
func (d *Daemon) watchStarts(ctx context.Context) {
	silent, stuck := time.NewTicker(d.recheck/4), time.NewTicker(d.recheck)
	defer silent.Stop()
	defer stuck.Stop()
	var tries uint
	for {
		select {
		case <-ctx.Done():
			return
		case <-silent.C:
			for _, sid := range d.watchdog.PollExpired() {
				d.endUnlessItStarts(ctx, sid)
			}
		case <-stuck.C:
			d.tryStuckAgain(ctx)
			if d.lacksModels() { // after one minute, two, four and so on
				if tries++; bits.OnesCount(tries) == 1 {
					d.refreshHarnesses(ctx)
					d.tellHarnesses(ctx)
				}
			} else {
				tries = 0
			}
		}
	}
}

// A CLI that is only slow is left alone, so that nothing it has begun is lost.
func (d *Daemon) endUnlessItStarts(ctx context.Context, sid domain.SessionID) {
	d.mu.Lock()
	kind := d.access[sid].harness
	ad := d.cfg.Adapters[kind]
	d.mu.Unlock()
	if ad == nil || adapter.Answers(ctx, adapter.Binary(ad), d.startLimit) {
		d.watchdog.SetStatus(sid, domain.SessionRunning)
		return
	}
	if !slices.Contains(d.watchdog.PollExpired(), sid) { // it spoke, or ended, meanwhile
		return
	}
	d.mu.Lock()
	if a, running := d.access[sid]; running {
		a.stuck = true
		d.access[sid] = a
	}
	d.cfg.Harnesses = slices.Clone(d.cfg.Harnesses)
	for i := range d.cfg.Harnesses {
		if d.cfg.Harnesses[i].Harness == kind {
			d.cfg.Harnesses[i].Status = adapter.Stuck
		}
	}
	d.mu.Unlock()
	Log.Printf("%q ended %s: %s does not start", d.cfg.NodeName, sid, kind)
	d.tellHarnesses(ctx)
	_ = ad.Interrupt(ctx, sid)
}

// ending puts the reason in place of what a CLI that was cut off leaves behind.
// It also sees each turn begin, and says there how to go on with it in a terminal, and
// notes how far the turn has come.
func (d *Daemon) ending(ev protocol.AdapterEvent) protocol.AdapterEvent {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.access[ev.SessionID].marks.hear(ev)
	if _, known := natives[d.access[ev.SessionID].harness]; known && ev.Kind == "started" {
		ev.CLIResumeCmd = takeoverCommand(d.cfg.NodeDir, ev.SessionID)
	}
	if !d.access[ev.SessionID].stuck || ev.Kind != "completed" && ev.Kind != "error" {
		return ev
	}
	return protocol.AdapterEvent{
		SessionID: ev.SessionID, Kind: "error", ErrorClass: domain.ErrNotRun,
		ErrorMessage: say.T("执行器启动没反应，这一轮没有开始。这台设备先不再派给它，它恢复后会自动用回来"),
	}
}

func (d *Daemon) tryStuckAgain(ctx context.Context) {
	stuck := map[domain.HarnessKind]string{}
	d.mu.Lock()
	for _, h := range d.cfg.Harnesses {
		if h.Status == adapter.Stuck {
			stuck[h.Harness] = adapter.Binary(d.cfg.Adapters[h.Harness])
		}
	}
	d.mu.Unlock()
	back := false
	for kind, binary := range stuck {
		if adapter.Answers(ctx, binary, d.startLimit) {
			back = true
			Log.Printf("%q can use %s again", d.cfg.NodeName, kind)
		}
	}
	if back {
		d.refreshHarnesses(ctx)
		d.tellHarnesses(ctx)
	}
}

// lacksModels tells whether a CLI did not list its models when it was asked.
func (d *Daemon) lacksModels() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.ContainsFunc(d.cfg.Harnesses, func(h domain.NodeHarness) bool { return h.Status == domain.HealthDegraded })
}

// refreshHarnesses looks again at what this device has to work with.
func (d *Daemon) refreshHarnesses(ctx context.Context) {
	if d.cfg.RefreshAdapters == nil {
		return
	}
	ads, hs := d.cfg.RefreshAdapters(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cfg.Adapters == nil {
		d.cfg.Adapters = make(map[domain.HarnessKind]protocol.HarnessAdapter)
	}
	for kind, ad := range ads {
		if _, known := d.cfg.Adapters[kind]; known {
			continue
		}
		d.cfg.Adapters[kind] = ad
		if d.runCtx != nil {
			go d.pumpAdapterEvents(d.runCtx, ad) //nolint:contextcheck // the adapter lives as long as the device
		}
	}
	if len(hs) > 0 || len(d.cfg.Adapters) == 0 {
		d.cfg.Harnesses = hs
	}
}

// Whatever the Hub misses here it learns from the next registration.
func (d *Daemon) tellHarnesses(ctx context.Context) {
	d.mu.Lock()
	c, hs := d.conn, d.cfg.Harnesses
	d.mu.Unlock()
	if c == nil {
		return
	}
	raw, _ := json.Marshal(protocol.RefreshCatalogResult{Harnesses: d.availableHarnesses(hs)})
	_ = d.writeWire(ctx, c, protocol.WireMessage{Method: protocol.MethodNodeHarnesses, Params: raw})
}
