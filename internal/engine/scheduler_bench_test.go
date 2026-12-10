package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func BenchmarkSchedulerPickNode(b *testing.B) {
	now := time.Now().UTC()
	nodes := make([]domain.Node, 64)
	for i := range nodes {
		state := domain.NodeStateOnline
		if i%11 == 0 {
			state = domain.NodeStateDraining
		}
		nodes[i] = domain.Node{
			ID:            fmt.Sprintf("node-%02d", i),
			Name:          fmt.Sprintf("Worker %02d", i),
			State:         state,
			CapacitySlots: 8,
			ActiveSlots:   i % 7,
			CPUUsage:      float64(i%10) * 0.08,
			MemFreeBytes:  8 << 30,
			DiskFreeBytes: 40 << 30,
			Labels: map[string]string{
				"os":   "linux",
				"arch": "amd64",
				"zone": fmt.Sprintf("z%d", i%3),
			},
			HarnessInstances: []string{"claude-code", "codex", "agy"},
		}
	}
	health := []domain.HarnessHealth{
		{
			NodeID:            "node-01",
			HarnessInstanceID: "claude-code",
			State:             domain.CircuitStateRateLimited,
			CooldownUntil:     ptrTime(now.Add(5 * time.Minute)),
		},
	}
	req := ScheduleRequest{
		HarnessInstanceID: "claude-code",
		Selector: domain.NodeSelector{
			Requires: map[string]string{"os": "linux"},
			Prefers:  map[string]string{"zone": "z1"},
		},
		PreferredNodeID: "node-07",
		Now:             now,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		res, err := PickNode(nodes, health, req)
		if err != nil || res.Chosen == nil {
			b.Fatalf("PickNode failed: %v", err)
		}
	}
}

func ptrTime(t time.Time) *time.Time { return &t }
