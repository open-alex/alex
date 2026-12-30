package node

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
)

// The node directory holds the default workspaces. Other mounted repositories
// may be on a different volume. Never ship the paths or process command lines.
func (d *Daemon) sample(parent context.Context, active []domain.SessionID) *protocol.ResourceSample {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	s := &protocol.ResourceSample{Cores: runtime.NumCPU()}
	if a, e := load.AvgWithContext(ctx); e == nil && a.Load5 >= 0 {
		v := a.Load5 / float64(runtime.NumCPU())
		s.Load = &v
	}
	if m, e := mem.VirtualMemoryWithContext(ctx); e == nil && m.Total > 0 {
		s.Memory = &m.UsedPercent
		s.RAM = m.Total
	}
	if u, e := disk.UsageWithContext(ctx, d.cfg.NodeDir); e == nil && u.Total > 0 {
		used := 100 * (1 - float64(u.Free)/float64(u.Total))
		s.Disk = &used
		s.Free = &u.Free
		s.Capacity = u.Total
	}
	roots := map[int]domain.SessionID{}
	for _, id := range active {
		if a, ok := d.adapterForSession(id).(interface{ SessionPID(domain.SessionID) int }); ok {
			if pid := a.SessionPID(id); pid > 0 {
				roots[pid] = id
			}
		}
	}
	if len(roots) > 0 {
		cmd := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,%cpu=,rss=")
		cmd.Env = append(cmd.Environ(), "LC_ALL=C")
		if raw, e := cmd.Output(); e == nil {
			s.Work = processTotals(roots, string(raw))
		}
	}
	return s
}

// Walk to the nearest tracked ancestor, so nested executors are not counted twice.
func processTotals(roots map[int]domain.SessionID, raw string) map[domain.SessionID]protocol.ProcessSample {
	type row struct {
		parent int
		cpu    float64
		rss    uint64
	}
	rows := map[int]row{}
	for line := range strings.SplitSeq(raw, "\n") {
		f := strings.Fields(line)
		if len(f) != 4 {
			continue
		}
		pid, a := strconv.Atoi(f[0])
		parent, b := strconv.Atoi(f[1])
		cpu, c := strconv.ParseFloat(f[2], 64)
		rss, d := strconv.ParseUint(f[3], 10, 64)
		if a == nil && b == nil && c == nil && d == nil {
			rows[pid] = row{parent, cpu, rss}
		}
	}
	out := map[domain.SessionID]protocol.ProcessSample{}
	for pid, p := range rows {
		for i := 0; pid > 0 && i < len(rows); i++ {
			r, ok := rows[pid]
			if !ok {
				break
			}
			if id, ok := roots[pid]; ok {
				total := out[id]
				total.CPU += p.cpu
				total.RSS += p.rss * 1024
				out[id] = total
				break
			}
			pid = r.parent
		}
	}
	return out
}
