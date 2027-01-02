package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

const (
	requestTime = iota
	pushTime
	writeWaitTime
	clickTime
	metrics
	minutesPerDay = 1440
	minutePrefix  = "health-minute:"
)

// Epoch minutes, in the Hub clock. Only observations are kept. A missing minute
// or a missing series within a minute must remain a gap in every chart.
type healthPoint struct {
	Minute         int64
	Online, Active *int
	Load           map[domain.NodeID]float64 `json:",omitempty"`
	Turns          map[domain.NodeID]int     `json:",omitempty"` // running or queued there, what placement goes by
	Drops          map[domain.NodeID]int     `json:",omitempty"`
	Latency        [metrics]*float64
	Slow           string `json:",omitempty"` // the device whose page got its news latest
}
type healthBucket struct {
	values [metrics][]float64
	drops  map[domain.NodeID]int
	pages  map[string][]float64 // the pushes again, by where the page is open
}
type healthMonitor struct {
	changed chan struct{}
	mu      sync.Mutex
	buckets map[int64]*healthBucket
	latest  *healthReport
	excused []excusedDrop // see excuseRestart
	// Owned by watchHealth, never mutated after publication.
	past       map[int64]healthPoint
	gap        bool
	feishuDown time.Time
}

func (m *healthMonitor) bucket(minute int64) *healthBucket {
	if m.buckets == nil {
		m.buckets = make(map[int64]*healthBucket)
	}
	if m.buckets[minute] == nil {
		for old := range m.buckets {
			if old < minute-1 {
				delete(m.buckets, old)
			}
		}
		m.buckets[minute] = &healthBucket{drops: map[domain.NodeID]int{}, pages: map[string][]float64{}}
	}
	return m.buckets[minute]
}
func (m *healthMonitor) disconnected(id domain.NodeID, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bucket(now.Unix() / 60).drops[id]++
}
func (m *healthMonitor) observe(kind int, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.bucket(time.Now().Unix() / 60)
	// Bound the hot path, including when there is no reader.
	if len(b.values[kind]) < 16384 {
		b.values[kind] = append(b.values[kind], float64(d.Microseconds())/1000)
	}
}
func (m *healthMonitor) timings(p *healthPoint) {
	m.mu.Lock()
	b := m.buckets[p.Minute]
	if b == nil {
		m.mu.Unlock()
		return
	}
	var v [metrics][]float64
	for i := range v {
		v[i] = slices.Clone(b.values[i])
	}
	p.Drops = make(map[domain.NodeID]int, len(b.drops))
	for k, n := range b.drops {
		p.Drops[k] = n
	}
	p.Slow = b.slowest()
	m.mu.Unlock()
	for i, list := range v {
		if len(list) == 0 {
			continue
		}
		pct := 95
		if i == clickTime {
			pct = 75
		}
		x := percentile(list, pct)
		p.Latency[i] = &x
	}
}

func healthRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/health/timing", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Push, Click []float64
			Idle        *int64
		}
		if !h.ownerWorkspace(r) || r.Header.Get("X-Alex-Web") != "1" {
			w.WriteHeader(403)
			return
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&b) != nil || len(b.Push)+len(b.Click) > 256 {
			w.WriteHeader(400)
			return
		}
		took := func(list []float64) (out []time.Duration) {
			for _, ms := range list {
				if ms >= 0 && ms <= 60000 {
					out = append(out, time.Duration(ms*1e6))
				}
			}
			return out
		}
		for _, d := range took(b.Click) {
			h.health.observe(clickTime, d)
		}
		if late := took(b.Push); len(late) > 0 {
			h.health.pushed(pageFrom(h, r), b.Idle, late)
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, time.Now().UnixMilli())
	})
	mux.HandleFunc("GET /api/v1/health/turns", turnTimes(h))
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		h.health.mu.Lock()
		report := h.health.latest
		h.health.mu.Unlock()
		if report == nil {
			w.WriteHeader(503)
			return
		}
		writeJSON(w, 200, report)
	})
}

// wake has a sample taken now. Do not let the snapshot taken before local registration
// stand for the first ten seconds. Never block reconciliation on sampling.
func (m *healthMonitor) wake() {
	select {
	case m.changed <- struct{}{}:
	default:
	}
}

func watchHealth(ctx context.Context, h *Hub) {
	h.store.ObserveWriteWait(func(d time.Duration) { h.health.observe(writeWaitTime, d) })
	m := &h.health
	m.past = map[int64]healthPoint{}
	saved, err := h.store.SystemStates(ctx, minutePrefix)
	m.gap = err != nil
	for _, raw := range saved {
		var p healthPoint
		if json.Unmarshal([]byte(raw), &p) == nil {
			m.past[p.Minute] = p
			if p.Minute == h.now().Unix()/60 {
				m.mu.Lock()
				b := m.bucket(p.Minute)
				for id, n := range p.Drops {
					b.drops[id] += n
				}
				m.mu.Unlock()
			}
		} else {
			m.gap = true
		}
	}
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		collectHealth(ctx, h, h.now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-m.changed:
			// Coalesce a burst of devices reconnecting after a Hub restart.
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			select {
			case <-m.changed:
			default:
			}
		}
	}
}

// The rolling set of 1440 keys doubles as a read-after-write database probe.
// Re-reading an open minute replaces its partial summary instead of adding it.
func persistPoint(ctx context.Context, st *store.Store, p healthPoint) bool {
	key := fmt.Sprintf("%s%04d", minutePrefix, p.Minute%minutesPerDay)
	raw, err := json.Marshal(p)
	if err != nil || st.SetSystemState(ctx, key, string(raw)) != nil {
		return false
	}
	got, err := st.GetSystemState(ctx, key)
	return err == nil && got == string(raw)
}

func collectHealth(parent context.Context, h *Hub, now time.Time) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	m := &h.health
	minute := now.Unix() / 60
	r := &healthReport{At: now.Unix(), HistoryGap: m.gap}
	p := healthPoint{Minute: minute}
	sampleDevices(ctx, h, now, r, &p)
	m.forgive(ctx, h.store, minute)
	m.timings(&p)
	if old, ok := m.past[minute]; ok {
		// Preserve measurements made before a restart until this process
		// has a measurement of its own for that series.
		for i, v := range old.Latency {
			if p.Latency[i] == nil {
				p.Latency[i] = v
				if i == pushTime {
					p.Slow = old.Slow
				}
			}
		}
		for id, n := range old.Drops {
			if p.Drops == nil {
				p.Drops = map[domain.NodeID]int{}
			}
			p.Drops[id] = max(p.Drops[id], n)
		}
	}
	if last, ok := m.past[minute-1]; ok && m.latest != nil && m.latest.At/60 == minute-1 {
		m.timings(&last)
		m.past[minute-1] = last
		if !persistPoint(ctx, h.store, last) {
			r.HistoryGap = true
		}
	}
	m.past[minute] = p
	r.DB = persistPoint(ctx, h.store, p)
	for k := range m.past {
		if k <= minute-minutesPerDay || k > minute {
			delete(m.past, k)
		}
	}
	for k := minute - minutesPerDay + 1; k <= minute; k++ {
		if row, ok := m.past[k]; ok {
			r.History = append(r.History, row)
			for i := range r.Devices {
				r.Devices[i].Drops += row.Drops[r.Devices[i].ID]
			}
		}
	}
	sampleServices(ctx, h, now, r)
	m.mu.Lock()
	m.latest = r
	m.mu.Unlock()
}
