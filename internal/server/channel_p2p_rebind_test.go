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
	if err := st.Masks().CreateChannelMask(ctx, scope, domain.ChannelMask{
		ID:             "work-mask",
		TenantID:       scope.TenantID,
		DefaultSpaceID: "work",
		DisplayName:    "Work Mask",
		Visibility:     domain.VisibilityPrivate,
		Enabled:        true,
		CreatedAt:      now,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("CreateChannelMask: %v", err)
	}
	if err := st.Masks().CreateChannelMask(ctx, scope, domain.ChannelMask{
		ID:             "second-mask",
		TenantID:       scope.TenantID,
		DefaultSpaceID: "work",
		DisplayName:    "Second Mask",
		Visibility:     domain.VisibilityPrivate,
		Enabled:        true,
		CreatedAt:      now,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("CreateChannelMask(second): %v", err)
	}

	dedicatedTh, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID:      "work",
		Title:        "Dedicated Bot",
		OriginMaskID: "work-mask",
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
		MaskID:      "work-mask",
		ConfigJSON:  []byte(`{"default_space_id":"work"}`),
	}
	srv.reconcileChannelP2PRoutingOnUpdate(ctx, scope, inst, "work", "work-mask", "dedicated", "main")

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
	if mainTh.OriginMaskID != "work-mask" {
		t.Fatalf("main thread origin_mask_id = %q, want %q", mainTh.OriginMaskID, "work-mask")
	}

	// Subsequent second bot switching to main must not hijack an existing main origin_mask_id.
	inst2 := domain.ChannelInstance{
		PluginID:    "feishu",
		InstanceKey: "bot2",
		MaskID:      "second-mask",
		ConfigJSON:  []byte(`{"default_space_id":"work"}`),
	}
	srv.reconcileChannelP2PRoutingOnUpdate(ctx, scope, inst2, "work", "second-mask", "dedicated", "main")
	mainThAfter, err := eng.EnsureMainThread(ctx, scope, "work")
	if err != nil {
		t.Fatalf("EnsureMainThread after bot2: %v", err)
	}
	if mainThAfter.OriginMaskID != "work-mask" {
		t.Fatalf("main thread origin_mask_id overwritten to %q, want %q", mainThAfter.OriginMaskID, "work-mask")
	}

	// Next inbound P2P message with p2p_mode=main routes directly into work main thread.
	routed, err := eng.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:    channelTag,
		ChatID:     "oc_p2p",
		ChatType:   "p2p",
		SpaceID:    "work",
		MaskID:     "work-mask",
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
	if err := st.Masks().CreateChannelMask(ctx, scope, domain.ChannelMask{
		ID:             "ops-mask",
		TenantID:       scope.TenantID,
		DefaultSpaceID: "ops",
		DisplayName:    "Ops Mask",
		Visibility:     domain.VisibilityPrivate,
		Enabled:        true,
		CreatedAt:      now,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("CreateChannelMask(ops): %v", err)
	}
	opsRouted, err := eng.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:    "feishu:ops",
		ChatID:     "oc_ops",
		ChatType:   "p2p",
		SpaceID:    "ops",
		MaskID:     "ops-mask",
		P2PMode:    "main",
		SessionKey: "oc_ops",
	})
	if err != nil {
		t.Fatalf("ResolveInboundRoute(ops): %v", err)
	}
	if opsRouted.Thread.OriginMaskID != "ops-mask" {
		t.Fatalf("ops main thread origin_mask_id = %q, want ops-mask", opsRouted.Thread.OriginMaskID)
	}
}
