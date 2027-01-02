package hub

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
	hostproc "github.com/shirou/gopsutil/v4/process"
)

type healthReport struct {
	At         int64
	Started    int64
	History    []healthPoint
	HistoryGap bool
	Devices    []deviceHealth
	Assigned   map[domain.NodeID]map[int64]int // by minute, see store.AssignedSessions
	HubVersion string
	DB         bool
	RSS        *uint64
	Size       *int64
	Backup     *int64
	Feishu     *channelHealth
	Messages   *messageHealth
	Schedules  []scheduleHealth
}
type deviceHealth struct {
	ID                                domain.NodeID
	Name, Version                     string
	Hub, Online, Incompatible, Behind bool
	Lag                               *int64
	Seen                              int64
	Active, Queued, Waiting, Drops    int
	Unfinished                        *int
	Resources                         *protocol.ResourceSample
	Work                              []workHealth
	Executors                         []executorHealth
}
type workHealth struct {
	Thread domain.ThreadID
	Title  string
	Usage  *protocol.ProcessSample
}
type executorHealth struct{ Name, State string }
type channelHealth struct {
	Enabled, Checked bool
	Connected        *bool
	Mode             string
	Since            int64
	Missing          []string
}
type messageHealth struct {
	Sent, Failed, Pending, Review, Canceled int
	FailedAt                                []int64
	Failures                                map[int64]int
	Oldest                                  int64
	ByMinute                                map[int64]int
}
type scheduleHealth struct {
	Name, State       string
	Failures, Skipped int
	Last              int64
}

func sampleDevices(ctx context.Context, h *Hub, now time.Time, r *healthReport, p *healthPoint) {
	r.HubVersion = version.Version
	r.Started = h.startedAt.Unix()
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return
	}
	r.Devices = []deviceHealth{}
	p.Online, p.Active = new(int), new(int)
	p.Load, p.Turns = map[domain.NodeID]float64{}, map[domain.NodeID]int{}
	r.Assigned, _ = h.store.AssignedSessions(ctx, now.Add(-minutesPerDay*time.Minute))
	allowed, availabilityErr := h.nodes.availability(ctx)
	open, openErr := h.store.OpenDeliveries(ctx)
	for _, n := range nodes {
		h.enrichNode(ctx, &n)
		slots := h.slots.Status(n.ID)
		d := deviceHealth{
			ID: n.ID, Name: n.Name, Version: n.Version, Seen: n.LastSeenAt.Unix(),
			Queued: slots.Queued, Waiting: slots.WaitingApproval,
			Incompatible: n.Refused != nil && !n.Refused.Stranger,
			Behind:       version.Advances(n.Version, version.Version),
		}
		var built string
		var workSamples map[domain.SessionID]protocol.ProcessSample
		h.nodes.mu.RLock()
		if c := h.nodes.conns[n.ID]; c != nil && c.registered {
			d.Online, d.Hub, built = true, c.inHub, c.built
			if c.sample != nil && now.Sub(c.sampled) < 75*time.Second {
				s := *c.sample
				workSamples = s.Work
				s.Work = nil // only expose counters for sessions verified below
				d.Resources = &s
			}
		}
		h.nodes.mu.RUnlock()
		if d.Behind {
			a, e := time.Parse(time.RFC3339, built)
			b, f := time.Parse(time.RFC3339, version.BuildDate)
			if e == nil && f == nil && b.After(a) {
				seconds := int64(b.Sub(a).Seconds())
				d.Lag = &seconds
			}
		}
		if d.Online {
			d.Active = slots.Active
			*p.Online++
			*p.Active += d.Active
			p.Turns[n.ID] = slots.Active + slots.Queued
			if d.Resources != nil && d.Resources.Load != nil {
				p.Load[n.ID] = *d.Resources.Load
			}
		}
		if openErr == nil {
			count := 0
			for _, turn := range open {
				if turn.Item.NodeID != n.ID {
					continue
				}
				count++
				if turn.State != "sent" || !d.Online {
					continue
				}
				work := workHealth{Thread: turn.Item.ThreadID}
				if th, e := h.store.GetThread(ctx, work.Thread); e == nil {
					work.Title = th.Title
				}
				if usage, ok := workSamples[turn.Item.SessionID]; ok {
					work.Usage = &usage
				}
				d.Work = append(d.Work, work)
			}
			if left, e := h.store.LeftTurns(ctx, n.ID); e == nil {
				count += len(left)
				count = max(count, slots.Active+slots.Queued+slots.WaitingApproval)
				d.Unfinished = &count
			}
		}
		if availabilityErr == nil {
			d.Executors = []executorHealth{}
			for _, a := range n.Harnesses {
				name := string(a.Harness)
				if slices.Contains(allowed.Harnesses, harnessID(name)) {
					continue
				}
				state := a.Health.State
				if !IsHarnessReady(n, a.Harness) && state == "healthy" {
					state = "unavailable"
				}
				windows, e := quotasOf(ctx, h, a.Harness)
				if e != nil && state == "healthy" {
					state = "unknown"
				}
				for _, q := range windows {
					if q.For == "" && q.Used != nil && *q.Used >= 1 && q.ResetsAt != nil && q.ResetsAt.After(now) {
						state = "quota"
					}
				}
				if !d.Online {
					state = "offline"
				}
				d.Executors = append(d.Executors, executorHealth{name, state})
			}
		}
		r.Devices = append(r.Devices, d)
	}
}

func sampleServices(ctx context.Context, h *Hub, now time.Time, r *healthReport) {
	if proc, e := hostproc.NewProcessWithContext(ctx, int32(os.Getpid())); e == nil {
		if info, e := proc.MemoryInfoWithContext(ctx); e == nil {
			r.RSS = &info.RSS
		}
	}
	if info, e := os.Stat(h.store.Path()); e == nil {
		size := info.Size()
		r.Size = &size
	}
	home := filepath.Dir(h.store.Path())
	if raw, e := os.ReadFile(filepath.Join(home, ".last-release-snapshot")); e == nil {
		if path := string(raw); filepath.IsAbs(path) && filepath.Base(path) == "before.zip" {
			if info, e := os.Stat(path); e == nil && info.Mode().IsRegular() && info.Size() > 0 {
				at := info.ModTime().Unix()
				r.Backup = &at
			}
		}
	}
	if cfg, e := readFeishuConfig(ctx, h); e == nil {
		h.feishuMgr.mu.Lock()
		f := &channelHealth{Enabled: cfg.Enabled, Mode: cfg.Mode}
		// HTTP and CLI listeners have no upstream connection handshake.
		// A running listener alone cannot confirm that messages will arrive.
		if f.Enabled && (!h.feishuMgr.running || f.Mode == "ws") {
			connected := h.feishuMgr.running && h.feishuMgr.healthConnected
			f.Connected = &connected
		}
		if f.Enabled && f.Mode == "ws" && h.feishuMgr.healthChecked {
			f.Checked = true
			f.Missing = slices.Clone(h.feishuMgr.lacks)
		}
		h.feishuMgr.mu.Unlock()
		if f.Connected != nil && !*f.Connected {
			if h.health.feishuDown.IsZero() {
				h.health.feishuDown = now
			}
			f.Since = h.health.feishuDown.Unix()
		} else {
			h.health.feishuDown = time.Time{}
		}
		r.Feishu = f
	}
	r.Messages = sampleMessages(ctx, h.store, now)
	sampleSchedules(ctx, h, now, r)
}

func sampleSchedules(ctx context.Context, h *Hub, now time.Time, r *healthReport) {
	st := h.store
	silent := map[domain.TriggerID]bool{}
	if runs, e := silentRuns(ctx, h); e == nil {
		for _, run := range runs {
			silent[run.task.ID] = true
		}
	}
	if list, e := st.ListTriggers(ctx); e == nil {
		r.Schedules = []scheduleHealth{}
		for _, tr := range list {
			if tr.Kind == "event" || (!tr.Enabled && tr.State.Fault == nil && tr.LastError == "" && (tr.Kind != "once" || tr.RunCount == 0)) {
				continue
			}
			s := scheduleHealth{Name: tr.Name, State: "unknown", Skipped: tr.State.Skipped}
			if tr.LastRunAt != nil {
				s.Last = tr.LastRunAt.Unix()
			}
			if runs, e := st.TriggerRuns(ctx, tr.ID); e == nil {
				for _, run := range runs {
					// He tried it again, by the button or in the conversation of the run,
					// and that went well: there is nothing left to see to.
					if run.Status != "done" && run.Status != "in_flight" {
						if mended, e := st.RunMended(ctx, run); e == nil && mended {
							run.Status = "done"
						}
					}
					if run.Trial && run.Status != "done" {
						continue
					}
					if s.Failures == 0 {
						s.State = run.Status
						s.Last = run.At.Unix()
					}
					if run.Status != "failed" {
						break
					}
					s.Failures++
				}
			}
			if tr.Action == domain.Remind && tr.RunCount > 0 && tr.LastError == "" {
				s.State = "done"
			}
			if tr.LastError != "" {
				s.State = "failed"
				s.Failures = max(1, s.Failures)
			}
			if f := tr.State.Fault; f != nil {
				s.State = f.Kind
				s.Failures = max(s.Failures, f.Times)
				s.Last = f.At.Unix()
			} else if tr.Enabled && !tr.NextRunAt.IsZero() && now.Sub(tr.NextRunAt) > time.Minute {
				s.State = "overdue"
			}
			if silent[tr.ID] {
				s.State = "silent"
			}
			r.Schedules = append(r.Schedules, s)
		}
	}
}

func sampleMessages(ctx context.Context, st *store.Store, now time.Time) *messageHealth {
	m := &messageHealth{ByMinute: map[int64]int{}, Failures: map[int64]int{}}
	// The denominator is terminal outcomes only. Count the distribution by
	// completion time, independently of how often the dashboard is refreshed.
	rows, err := st.Reader().QueryContext(ctx, `SELECT status,count(*),min(unixepoch(created_at)),
 CASE WHEN status IN ('sent','failed') AND unixepoch(updated_at)>=? THEN unixepoch(updated_at)/60 ELSE 0 END AS minute
 FROM outbox WHERE channel='feishu' AND status IN ('sent','failed','pending','needs_review','canceled','cancelled') GROUP BY status,minute`, now.Add(-24*time.Hour).Unix())
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var status string
		var count int
		var oldest, minute int64
		if rows.Scan(&status, &count, &oldest, &minute) != nil {
			return nil
		}
		switch status {
		case "pending":
			m.Pending = count
			m.Oldest = oldest
		case "needs_review":
			m.Review = count
		case "canceled", "cancelled":
			m.Canceled += count
		case "sent":
			m.Sent += count
		case "failed":
			m.Failed += count
			if minute > 0 {
				m.Failures[minute] = count
			}
		}
		if minute > 0 {
			m.ByMinute[minute] += count
		}
	}
	if rows.Err() != nil {
		return nil
	}
	if m.Failed > 0 {
		failed, e := st.Reader().QueryContext(ctx, `SELECT unixepoch(updated_at) FROM outbox WHERE channel='feishu' AND status='failed' ORDER BY updated_at DESC LIMIT 10`)
		if e == nil {
			defer func() { _ = failed.Close() }()
			for failed.Next() {
				var sec int64
				if failed.Scan(&sec) == nil {
					m.FailedAt = append(m.FailedAt, sec)
				}
			}
		}
	}
	return m
}
