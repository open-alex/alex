package server

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestReconcileChannelP2PRoutingOnUpdate(t *testing.T) {
	ctx := context.Background()
	metrics := obs.NewMetrics()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), metrics)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := engine.NewService(st, metrics)
	srv := &Server{store: st, engine: eng}
	scope := domain.AuthScope{TenantID: domain.DefaultTenantID, UserID: domain.DefaultOwnerUserID}
	now := time.Now().UTC()

	if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
		ID:             "work",
		Name:           "Work",
		NodePolicyMode: domain.NodePolicyAll,
	}); err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	if err := st.Agents().CreateAgentProfile(ctx, scope, domain.AgentProfile{
		ID:        "work-router",
		TenantID:  scope.TenantID,
		SpaceID:   "work",
		Name:      "Work Router",
		Role:      domain.AgentRoleRouter,
		Enabled:   true,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateAgentProfile: %v", err)
	}
	if err := st.Agents().CreateAgentProfile(ctx, scope, domain.AgentProfile{
		ID:        "second-router",
		TenantID:  scope.TenantID,
		SpaceID:   "work",
		Name:      "Second Router",
		Role:      domain.AgentRoleRouter,
		Enabled:   true,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateAgentProfile(second): %v", err)
	}

	dedicatedTh, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: "work",
		Title:   "Dedicated Bot",
		AgentID: "work-router",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	channelTag := "feishu:bot1"
	seedBindings := []domain.ChannelBinding{
		{TenantID: scope.TenantID, Channel: channelTag, SessionKey: "oc_p2p", ChatID: "oc_p2p", ChatType: "p2p", ActiveThreadID: dedicatedTh.ID, UpdatedAt: now},
		{TenantID: scope.TenantID, Channel: channelTag, SessionKey: "oc_p2p#thread:omt_1", ChatID: "oc_p2p", ThreadKey: "omt_1", ChatType: "p2p", ActiveThreadID: dedicatedTh.ID, UpdatedAt: now},
		{TenantID: scope.TenantID, Channel: channelTag, SessionKey: "oc_group", ChatID: "oc_group", ChatType: "group", ActiveThreadID: dedicatedTh.ID, UpdatedAt: now},
	}
	for _, b := range seedBindings {
		if err := st.Routing().UpsertChannelBinding(ctx, scope, b); err != nil {
			t.Fatalf("UpsertChannelBinding(%s): %v", b.SessionKey, err)
		}
	}

	inst := domain.ChannelInstance{
		PluginID:    "feishu",
		InstanceKey: "bot1",
		AgentID:     "work-router",
	}
	srv.reconcileChannelP2PRoutingOnUpdate(ctx, scope, inst, "work-router", "dedicated", "main")

	if _, found, err := st.Routing().GetChannelBinding(ctx, scope, channelTag, "oc_p2p"); err != nil || found {
		t.Fatalf("expected root p2p binding cleared, found=%v err=%v", found, err)
	}
	if _, found, err := st.Routing().GetChannelBinding(ctx, scope, channelTag, "oc_p2p#thread:omt_1"); err != nil || !found {
		t.Fatalf("expected threaded p2p binding preserved, found=%v err=%v", found, err)
	}
	if _, found, err := st.Routing().GetChannelBinding(ctx, scope, channelTag, "oc_group"); err != nil || !found {
		t.Fatalf("expected group binding preserved, found=%v err=%v", found, err)
	}

	mainTh, err := eng.EnsureMainThread(ctx, scope, "work")
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	if mainTh.AgentID != "work-router" {
		t.Fatalf("main thread agent_id = %q, want %q", mainTh.AgentID, "work-router")
	}

	// Subsequent second bot switching to main must not hijack an existing main agent_id.
	inst2 := domain.ChannelInstance{
		PluginID:    "feishu",
		InstanceKey: "bot2",
		AgentID:     "second-router",
	}
	srv.reconcileChannelP2PRoutingOnUpdate(ctx, scope, inst2, "second-router", "dedicated", "main")
	mainThAfter, err := eng.EnsureMainThread(ctx, scope, "work")
	if err != nil {
		t.Fatalf("EnsureMainThread after bot2: %v", err)
	}
	if mainThAfter.AgentID != "work-router" {
		t.Fatalf("main thread agent_id overwritten to %q, want %q", mainThAfter.AgentID, "work-router")
	}

	// Next inbound P2P message with p2p_mode=main routes directly into work main thread.
	routed, err := eng.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:    channelTag,
		ChatID:     "oc_p2p",
		ChatType:   "p2p",
		SpaceID:    "work",
		AgentID:    "work-router",
		P2PMode:    "main",
		SessionKey: "oc_p2p",
	})
	if err != nil {
		t.Fatalf("ResolveInboundRoute: %v", err)
	}
	if routed.Thread.ID != mainTh.ID || routed.MatchedBy != "main_thread" {
		t.Fatalf("routed = (%s, %s), want (%s, main_thread)", routed.Thread.ID, routed.MatchedBy, mainTh.ID)
	}

	// Direct ResolveInboundRoute on a fresh space with empty main thread also backfills agent_id.
	if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
		ID:             "ops",
		Name:           "Ops",
		NodePolicyMode: domain.NodePolicyAll,
	}); err != nil {
		t.Fatalf("CreateSpace(ops): %v", err)
	}
	if err := st.Agents().CreateAgentProfile(ctx, scope, domain.AgentProfile{
		ID:        "ops-router",
		TenantID:  scope.TenantID,
		SpaceID:   "ops",
		Name:      "Ops Router",
		Role:      domain.AgentRoleRouter,
		Enabled:   true,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateAgentProfile(ops): %v", err)
	}
	opsRouted, err := eng.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:    "feishu:ops",
		ChatID:     "oc_ops",
		ChatType:   "p2p",
		SpaceID:    "ops",
		AgentID:    "ops-router",
		P2PMode:    "main",
		SessionKey: "oc_ops",
	})
	if err != nil {
		t.Fatalf("ResolveInboundRoute(ops): %v", err)
	}
	if opsRouted.Thread.AgentID != "ops-router" {
		t.Fatalf("ops main thread agent_id = %q, want ops-router", opsRouted.Thread.AgentID)
	}
}
