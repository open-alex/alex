package engine_test

import (
	"errors"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestPickNodeFilterScoreAndQuotaPoolCooling(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	future := now.Add(10 * time.Minute)

	nodes := []domain.Node{
		{
			ID:               "node-reconciling",
			Name:             "reconciling-box",
			State:            domain.NodeStateReconciling,
			Labels:           map[string]string{"os": "linux", "net": "corp"},
			HarnessInstances: []string{"claude-native"},
			CapacitySlots:    4,
			ActiveSlots:      0,
		},
		{
			ID:               "node-cooling",
			Name:             "cooled-box",
			State:            domain.NodeStateOnline,
			Labels:           map[string]string{"os": "linux", "net": "corp"},
			HarnessInstances: []string{"claude-native"},
			CapacitySlots:    4,
			ActiveSlots:      0,
		},
		{
			ID:               "node-busy",
			Name:             "busy-box",
			State:            domain.NodeStateOnline,
			Labels:           map[string]string{"os": "linux", "net": "corp"},
			HarnessInstances: []string{"claude-native"},
			CapacitySlots:    4,
			ActiveSlots:      3,
			CPUUsage:         0.8,
		},
		{
			ID:               "node-ideal",
			Name:             "ideal-box",
			State:            domain.NodeStateOnline,
			Labels:           map[string]string{"os": "linux", "net": "corp", "region": "home"},
			HarnessInstances: []string{"claude-native"},
			CapacitySlots:    4,
			ActiveSlots:      0,
			CPUUsage:         0.1,
		},
	}
	health := []domain.HarnessHealth{
		{
			NodeID:            "node-cooling",
			HarnessInstanceID: "claude-native",
			State:             domain.CircuitStateQuotaExhausted,
			CooldownUntil:     &future,
		},
	}

	res, err := engine.PickNode(nodes, health, engine.ScheduleRequest{
		HarnessInstanceID: "claude-native",
		Selector: domain.NodeSelector{
			Requires: map[string]string{"os": "linux", "net": "corp"},
			Prefers:  map[string]string{"region": "home"},
		},
		Now: now,
	})
	if err != nil {
		t.Fatalf("PickNode: %v", err)
	}
	if res.ChosenID != "node-ideal" {
		t.Fatalf("expected node-ideal, got %q (decisions=%+v)", res.ChosenID, res.Decisions)
	}
	if len(res.Decisions) != 4 {
		t.Fatalf("expected 4 decision audit records, got %d", len(res.Decisions))
	}

	// Verify missing required label returns ErrNodeNotOnline with clear reason.
	_, err = engine.PickNode(nodes, health, engine.ScheduleRequest{
		HarnessInstanceID: "claude-native",
		Selector:          domain.NodeSelector{Requires: map[string]string{"gpu": "true"}},
		Now:               now,
	})
	if !errors.Is(err, domain.ErrNodeNotOnline) {
		t.Fatalf("expected ErrNodeNotOnline when no node matches, got %v", err)
	}
}
