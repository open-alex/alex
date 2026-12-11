package mcp

import (
	"context"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

type fakeNodeInspector struct {
	nodes  []domain.Node
	health []domain.HarnessHealth
}

func (f fakeNodeInspector) ListNodes(context.Context, domain.AuthScope) ([]domain.Node, error) {
	return f.nodes, nil
}

func (f fakeNodeInspector) ListHarnessHealth(context.Context, domain.AuthScope) ([]domain.HarnessHealth, error) {
	return f.health, nil
}

func TestToolListNodesAndFilter(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	gw := NewGateway(Deps{
		Metrics: obs.NewMetrics(),
		Nodes: fakeNodeInspector{
			nodes: []domain.Node{
				{ID: "n-1", Name: "Node 1", State: domain.NodeStateOnline, CapacitySlots: 8, ActiveSlots: 1, HarnessInstances: []string{"codex"}, LastHeartbeatAt: &now},
				{ID: "n-2", Name: "Node 2", State: domain.NodeStateOffline, CapacitySlots: 4, ActiveSlots: 0, HarnessInstances: []string{"agy"}, LastHeartbeatAt: &now},
			},
			health: []domain.HarnessHealth{
				{NodeID: "n-2", HarnessInstanceID: "agy", State: domain.CircuitStateQuotaExhausted, LastReason: "quota reached", UpdatedAt: now},
			},
		},
	})
	ctx := context.WithValue(t.Context(), reqAuthKey{}, reqAuth{scope: domain.DefaultAuthScope(), vis: domain.VisibilityPrivate})
	_, all, err := gw.toolListNodes(ctx, nil, listNodesToolInput{})
	if err != nil {
		t.Fatalf("toolListNodes(all): %v", err)
	}
	if len(all.Nodes) != 2 || len(all.HarnessHealth) != 1 {
		t.Fatalf("unexpected output: %+v", all)
	}
	_, filtered, err := gw.toolListNodes(ctx, nil, listNodesToolInput{NodeID: "n-2"})
	if err != nil {
		t.Fatalf("toolListNodes(filtered): %v", err)
	}
	if len(filtered.Nodes) != 1 || filtered.Nodes[0].ID != "n-2" || len(filtered.HarnessHealth) != 1 {
		t.Fatalf("unexpected filtered output: %+v", filtered)
	}
}
