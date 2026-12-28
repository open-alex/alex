package hub

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const devicesNote = "时间都是本人所在时区。program_started 是那台设备上 Alex 程序这次启动的时间，computer_started 是机器开机的时间，两个分开说。" +
	"没有上报的照实说，不要用命令去查：命令只看得到你自己那台。"

// deviceList describes every device to the executor that asks about them.
func deviceList(ctx context.Context, h *Hub, asking domain.Session) (map[string]any, error) {
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	available, err := h.nodes.availability(ctx)
	if err != nil {
		return nil, err
	}
	live, err := h.store.LiveTurns(ctx, "")
	if err != nil {
		return nil, err
	}
	now := h.now()
	rows := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		h.enrichNode(ctx, &n)
		online := n.Status == domain.NodeOnline
		row := map[string]any{"name": n.Name, "online": online, "version": cmp.Or(n.Version, "没有上报")}
		if n.ID == asking.NodeID {
			row["you_are_here"] = true
		}
		switch {
		case n.Refused != nil:
			row["refused"] = n.Refused.Why
		case !online && n.LastSeenAt.IsZero():
			row["last_seen"] = "还没连过"
		case !online:
			row["last_seen"] = agoToo(n.LastSeenAt, now)
		}
		since, err := h.store.GetNodeSince(ctx, n.ID)
		if err != nil {
			return nil, err
		}
		missing := "没有上报"
		if since.Program.IsZero() {
			missing = "没有上报，这台的 Alex 程序太旧，更新后才有"
		}
		row["program_started"], row["computer_started"] = missing, missing
		if !since.Program.IsZero() {
			row["program_started"] = agoToo(since.Program, now)
		}
		if !since.Computer.IsZero() {
			row["computer_started"] = agoToo(since.Computer, now)
		}
		var executors []map[string]any
		for _, x := range n.Harnesses {
			one := map[string]any{"name": feishuFriendlyHarnessName(string(x.Harness)), "usable": online && !available.removed(x.Harness) && IsHarnessReady(n, x.Harness)}
			if x.Version != "" {
				one["version"] = x.Version
			}
			if x.Health != nil && x.Health.State != domain.HealthHealthy {
				one["state"], one["why"] = x.Health.State, x.Health.Note
			}
			executors = append(executors, one)
		}
		row["executors"] = executors
		doing, waiting := []string{}, 0
		var seen []domain.ThreadID
		for _, d := range live {
			if d.Item.NodeID != n.ID || d.Item.ThreadID == asking.ThreadID || slices.Contains(seen, d.Item.ThreadID) {
				continue
			}
			seen = append(seen, d.Item.ThreadID)
			if d.State == "queued" {
				waiting++
				continue
			}
			th, _ := h.store.GetThread(ctx, d.Item.ThreadID)
			doing = append(doing, plainLabel(cleanThreadTitle(th.Title), 40))
		}
		row["doing"], row["doing_count"], row["waiting_count"] = doing[:min(len(doing), 8)], len(doing), waiting
		rows = append(rows, row)
	}
	return map[string]any{"now": dayAndTime(now), "devices": rows, "note": devicesNote}, nil
}

func agoToo(t, now time.Time) string {
	return dayAndTime(t) + "（" + howLong(now.Sub(t)) + "前）"
}

func howLong(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", max(int(d.Minutes()), 0))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天", int(d.Hours()/24))
	}
}
