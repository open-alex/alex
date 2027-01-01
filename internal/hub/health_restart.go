package hub

import (
	"context"
	"maps"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// bootSlack is how far apart two readings of when one computer was started may be: it
// is worked out from a clock that is put right now and then.
const bootSlack = time.Minute

// excusedDrop is a disconnect that turned out to be a restart somebody wanted.
type excusedDrop struct {
	node     domain.NodeID
	from, to int64 // the minutes it can have happened in
}

// excuseRestart looks at a device that registers on a new socket, before what was known of it
// is overwritten. Why a socket closed is only known now: one that comes with another
// build or from a computer that was started again had been updated or restarted, which is
// no trouble with its connection. A program that ends by itself and starts again, still
// the same build, goes on being counted.
func excuseRestart(h *Hub, was domain.Node, before store.NodeSince, p protocol.NodeRegisterParams) {
	updated := was.Commit != "" && p.Commit != "" && was.Commit != p.Commit
	booted := !before.Computer.IsZero() && p.BootedAt.Sub(before.Computer) > bootSlack
	if !updated && !booted && !restartedByOrder(h, was.ID, before.Program, p.StartedAt) {
		return
	}
	// The Hub wrote down when the device left. Without that limit an older disconnect would
	// be taken for this one when the device was updated while the Hub was down.
	now := h.now().Unix() / 60
	h.health.mu.Lock()
	h.health.excused = append(h.health.excused, excusedDrop{was.ID, min(was.LastSeenAt.Unix()/60, now) - 1, now})
	h.health.mu.Unlock()
}

// restartedByOrder tells whether the owner had Alex restart that program.
func restartedByOrder(h *Hub, id domain.NodeID, before, started time.Time) bool {
	r := h.upgrades.of(id)
	if r == nil || before.Equal(started) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.view.Restart && r.view.Step != domain.UpgradeDownload && r.since.Equal(before)
}

// forgive takes back what was counted for them. It belongs to watchHealth, like past. A
// point that was published is never changed, so each gets a map of its own.
func (m *healthMonitor) forgive(ctx context.Context, st *store.Store, minute int64) {
	var changed []healthPoint
	m.mu.Lock()
	list := m.excused
	m.excused = nil
	for _, x := range list {
		for k := x.to; k >= x.from; k-- {
			p, kept := m.past[k]
			n := p.Drops[x.node]
			b := m.buckets[k]
			if b != nil {
				n = max(n, b.drops[x.node])
			}
			if n == 0 {
				continue
			}
			if b != nil {
				b.drops[x.node] = n - 1
			}
			if kept {
				if p.Drops = maps.Clone(p.Drops); p.Drops == nil {
					p.Drops = map[domain.NodeID]int{}
				}
				p.Drops[x.node] = n - 1
				m.past[k] = p
				if k < minute {
					changed = append(changed, p)
				}
			}
			break
		}
	}
	m.mu.Unlock()
	for _, p := range changed { // every write is timed, and that takes the lock
		persistPoint(ctx, st, p)
	}
}
