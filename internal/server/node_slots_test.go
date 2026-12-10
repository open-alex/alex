package server_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/vault"
)

func TestNodeDynamicCapacitySlotsLifecycle(t *testing.T) {
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}

	hub := startTestHub(t, home, "127.0.0.1:0")
	defer hub.stop()

	auth := vault.NewAuthService(hub.store.Auth())
	ownerTok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "slot-owner", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	pairResp := doJSON[openapi.CreatePairingTokenResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/nodes/pair/tokens", ownerTok, map[string]any{
		"node_name": "slot-node",
	}, http.StatusCreated)
	exchResp := doJSON[openapi.ExchangePairingTokenResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/nodes/pair/exchange", "", map[string]any{
		"pairing_token": pairResp.PairingToken,
		"node_id":       "slot-node",
	}, http.StatusOK)

	nodeRoot, err := home.OpenNode("slot-node", true)
	if err != nil {
		t.Fatalf("OpenNode: %v", err)
	}
	defer func() { _ = nodeRoot.Close() }()
	hubScope, err := nodeRoot.EnsureHubScope("default")
	if err != nil {
		t.Fatalf("EnsureHubScope: %v", err)
	}
	journal, err := node.OpenJournal(ctx, hubScope.JournalDBPath)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	defer func() { _ = journal.Close() }()

	// CapacitySlots=0 must auto-compute from host hardware instead of hardcoding 4.
	spec := node.ReadHostSpec()
	wantRecommended := domain.RecommendCapacitySlots(spec.CPUCores, spec.MemTotalBytes)

	newAgent := func() *node.Agent {
		return node.NewAgent(node.Config{
			NodeID:            "slot-node",
			NodeName:          "slot-node",
			HubWSURL:          "ws://" + hub.addr + "/ws/node",
			NodeToken:         exchResp.NodeToken,
			HarnessInstances:  []string{"mock"},
			CapacitySlots:     0,
			HeartbeatInterval: 200 * time.Millisecond,
			ReconnectDelay:    100 * time.Millisecond,
		}, journal, map[string]driver.HarnessDriver{"mock": driver.NewMockDriver(1, 20*time.Millisecond)})
	}

	agent1 := newAgent()
	if got := agent1.CapacitySlots(); got != wantRecommended {
		t.Fatalf("auto-computed initial CapacitySlots = %d, want %d", got, wantRecommended)
	}

	nodeCtx1, stopNode1 := context.WithCancel(context.Background())
	nodeDone1 := make(chan struct{})
	go func() {
		defer close(nodeDone1)
		_ = agent1.Run(nodeCtx1)
	}()

	waitUntil(t, 5*time.Second, func() bool {
		n, getErr := hub.store.Nodes().GetNode(ctx, domain.DefaultAuthScope(), "slot-node")
		return getErr == nil && n.State == domain.NodeStateOnline
	})

	// 1. Verify initial list exposes both capacity_slots and recommended_capacity_slots.
	nodes := doJSON[[]openapi.NodeDTO](t, http.MethodGet, "http://"+hub.addr+"/api/v1/nodes", ownerTok, nil, http.StatusOK)
	if len(nodes) != 1 || nodes[0].CapacitySlots != wantRecommended {
		t.Fatalf("unexpected initial nodes: %+v (want capacity_slots=%d)", nodes, wantRecommended)
	}
	if nodes[0].RecommendedCapacitySlots == nil || *nodes[0].RecommendedCapacitySlots != wantRecommended {
		t.Fatalf("expected recommended_capacity_slots=%d, got %v", wantRecommended, nodes[0].RecommendedCapacitySlots)
	}

	// 2. PATCH explicit override (12) -> persists on Hub and pushes live to connected Node.
	overrideSlots := 12
	if overrideSlots == wantRecommended {
		overrideSlots = 11
	}
	patched := doJSON[openapi.NodeDTO](t, http.MethodPatch, "http://"+hub.addr+"/api/v1/nodes/slot-node", ownerTok, map[string]any{
		"capacity_slots": overrideSlots,
	}, http.StatusOK)
	if patched.CapacitySlots != overrideSlots {
		t.Fatalf("PATCH capacity_slots = %d, want %d", patched.CapacitySlots, overrideSlots)
	}
	waitUntil(t, 3*time.Second, func() bool {
		return agent1.CapacitySlots() == overrideSlots
	})

	// 3. Reconnect a fresh agent instance (which starts at recommended slots) -> HubWelcome must restore overrideSlots!
	stopNode1()
	<-nodeDone1

	agent2 := newAgent()
	nodeCtx2, stopNode2 := context.WithCancel(context.Background())
	nodeDone2 := make(chan struct{})
	go func() {
		defer close(nodeDone2)
		_ = agent2.Run(nodeCtx2)
	}()
	defer func() {
		stopNode2()
		<-nodeDone2
	}()

	waitUntil(t, 5*time.Second, func() bool {
		n, getErr := hub.store.Nodes().GetNode(ctx, domain.DefaultAuthScope(), "slot-node")
		return getErr == nil && n.State == domain.NodeStateOnline && agent2.CapacitySlots() == overrideSlots
	})
	if n, err := hub.store.Nodes().GetNode(ctx, domain.DefaultAuthScope(), "slot-node"); err != nil || n.CapacitySlots != overrideSlots {
		t.Fatalf("reconnect clobbered Hub capacity_slots: got %d want %d err=%v", n.CapacitySlots, overrideSlots, err)
	}

	// 4. PATCH capacity_slots=0 resets back to hardware-recommended value and pushes live.
	reset := doJSON[openapi.NodeDTO](t, http.MethodPatch, "http://"+hub.addr+"/api/v1/nodes/slot-node", ownerTok, map[string]any{
		"capacity_slots": 0,
	}, http.StatusOK)
	if reset.CapacitySlots != wantRecommended {
		t.Fatalf("reset capacity_slots = %d, want %d", reset.CapacitySlots, wantRecommended)
	}
	waitUntil(t, 3*time.Second, func() bool {
		return agent2.CapacitySlots() == wantRecommended
	})

	// 5. Out-of-range values are rejected with 400.
	_ = doJSON[map[string]any](t, http.MethodPatch, "http://"+hub.addr+"/api/v1/nodes/slot-node", ownerTok, map[string]any{
		"capacity_slots": 99,
	}, http.StatusBadRequest)
	_ = doJSON[map[string]any](t, http.MethodPatch, "http://"+hub.addr+"/api/v1/nodes/slot-node", ownerTok, map[string]any{
		"capacity_slots": -1,
	}, http.StatusBadRequest)
}
