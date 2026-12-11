package engine_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func openSpaceTestEnv(t *testing.T) (*sqlite.Store, *engine.Service, *vault.FileSecretStore) {
	t.Helper()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	t.Cleanup(func() {
		if cErr := hubRoot.Close(); cErr != nil {
			t.Errorf("close hubRoot: %v", cErr)
		}
	})
	metrics := obs.NewMetrics()
	st, err := sqlite.Open(context.Background(), filepath.Join(hubRoot.BasePath, "db", "alex.db"), metrics)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() {
		if cErr := st.Close(); cErr != nil {
			t.Errorf("close store: %v", cErr)
		}
	})
	secVault, err := vault.OpenFileSecretStoreWithKeychain(hubRoot, nil)
	if err != nil {
		t.Fatalf("OpenFileSecretStoreWithKeychain: %v", err)
	}
	eng := engine.NewService(st, metrics)
	eng.SetSecretStore(secVault)
	return st, eng, secVault
}

func TestFreshSeedNeutralDefaultAndNoOverwriteOnRestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng, _ := openSpaceTestEnv(t)

	spaces, err := eng.ListSpaces(ctx, scope, true)
	if err != nil {
		t.Fatalf("ListSpaces: %v", err)
	}
	if len(spaces) != 1 {
		t.Fatalf("expected 1 neutral default space on fresh install, got %d: %+v", len(spaces), spaces)
	}
	if spaces[0].Space.ID != domain.SeedDefaultSpaceID || !spaces[0].Space.IsDefault || spaces[0].Space.NodePolicyMode != domain.NodePolicyAll {
		t.Fatalf("unexpected fresh default space: %+v", spaces[0].Space)
	}
	if spaces[0].Subscription.State != domain.SpaceSubActive {
		t.Fatalf("expected active owner subscription, got %+v", spaces[0].Subscription)
	}
	if got := eng.ResolveDefaultSpaceID(ctx, scope); got != domain.SeedDefaultSpaceID {
		t.Fatalf("ResolveDefaultSpaceID = %q, want %q", got, domain.SeedDefaultSpaceID)
	}

	renamed := "主隔离域"
	if _, err := eng.UpdateSpace(ctx, scope, domain.SeedDefaultSpaceID, engine.UpdateSpaceInput{Name: &renamed}); err != nil {
		t.Fatalf("UpdateSpace rename: %v", err)
	}
	if err := st.Matters().EnsureDefaultTenantAndOwner(ctx); err != nil {
		t.Fatalf("EnsureDefaultTenantAndOwner rerun: %v", err)
	}
	after, err := eng.GetSpace(ctx, scope, domain.SeedDefaultSpaceID)
	if err != nil {
		t.Fatalf("GetSpace after restart: %v", err)
	}
	if after.Space.Name != renamed {
		t.Fatalf("restart overwrote renamed space name: got %q, want %q", after.Space.Name, renamed)
	}
}

func TestSpaceCRUDNodePolicySubscriptionAndDeleteGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng, secVault := openSpaceTestEnv(t)

	now := time.Now().UTC()
	for _, nid := range []string{"node-a", "node-b"} {
		if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
			ID:            nid,
			TenantID:      scope.TenantID,
			OwnerUserID:   scope.UserID,
			Name:          nid,
			State:         domain.NodeStateOnline,
			CapacitySlots: 2,
			CreatedAt:     now,
			UpdatedAt:     now,
		}); err != nil {
			t.Fatalf("UpsertNode %s: %v", nid, err)
		}
	}

	// Reject reserved space ID and unknown node ID.
	if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: "system", Name: "Bad"}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for reserved id 'system', got %v", err)
	}
	if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
		ID:              "homelab",
		Name:            "HomeLab",
		NodePolicyMode:  domain.NodePolicyExplicit,
		ExplicitNodeIDs: []string{"node-missing"},
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unknown node, got %v", err)
	}

	created, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
		ID:              "homelab",
		Name:            "HomeLab",
		Description:     "OPL infra & automation",
		Tone:            "emerald",
		NodePolicyMode:  domain.NodePolicyExplicit,
		ExplicitNodeIDs: []string{"node-a"},
		DefaultRequires: map[string]string{"env": "lab"},
		Pinned:          true,
	})
	if err != nil {
		t.Fatalf("CreateSpace homelab: %v", err)
	}
	if !slices.Equal(created.NodeBinding.EffectiveNodeIDs, []string{"node-a"}) {
		t.Fatalf("expected effective [node-a], got %v", created.NodeBinding.EffectiveNodeIDs)
	}

	// Switch to all without passing ExplicitNodeIDs preserves stored explicit list when switching back.
	toAll, err := eng.UpdateSpaceNodePolicy(ctx, scope, "homelab", engine.UpdateSpaceNodePolicyInput{
		NodePolicyMode: domain.NodePolicyAll,
	})
	if err != nil {
		t.Fatalf("UpdateSpaceNodePolicy all: %v", err)
	}
	if !slices.Equal(toAll.Space.NodeBinding.EffectiveNodeIDs, []string{"node-a", "node-b"}) {
		t.Fatalf("expected effective [node-a node-b], got %v", toAll.Space.NodeBinding.EffectiveNodeIDs)
	}
	lockTrue := true
	backExplicit, err := eng.UpdateSpaceNodePolicy(ctx, scope, "homelab", engine.UpdateSpaceNodePolicyInput{
		NodePolicyMode:   domain.NodePolicyExplicit,
		LockNodeBoundary: &lockTrue,
	})
	if err != nil {
		t.Fatalf("UpdateSpaceNodePolicy back explicit: %v", err)
	}
	if !slices.Equal(backExplicit.Space.NodeBinding.EffectiveNodeIDs, []string{"node-a"}) || !backExplicit.Space.Space.LockNodeBoundary {
		t.Fatalf("expected preserved explicit [node-a] with lock=true, got %+v", backExplicit.Space)
	}

	// Default space cannot be hidden.
	hidden := domain.SpaceSubHidden
	if _, err := eng.UpdateSpaceSubscription(ctx, scope, domain.SeedDefaultSpaceID, engine.UpdateSpaceSubscriptionInput{
		State: &hidden,
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict hiding default space, got %v", err)
	}

	// Hide non-default space, verify filtering, then promote it to default and confirm it un-hides.
	if _, err := eng.UpdateSpaceSubscription(ctx, scope, "homelab", engine.UpdateSpaceSubscriptionInput{
		State: &hidden,
	}); err != nil {
		t.Fatalf("hide homelab: %v", err)
	}
	visibleOnly, err := eng.ListSpaces(ctx, scope, false)
	if err != nil {
		t.Fatalf("ListSpaces visibleOnly: %v", err)
	}
	if len(visibleOnly) != 1 || visibleOnly[0].Space.ID != domain.SeedDefaultSpaceID {
		t.Fatalf("expected only default space visible, got %+v", visibleOnly)
	}
	makeDefault := true
	promoted, err := eng.UpdateSpace(ctx, scope, "homelab", engine.UpdateSpaceInput{IsDefault: &makeDefault})
	if err != nil {
		t.Fatalf("promote homelab default: %v", err)
	}
	if !promoted.Space.IsDefault || promoted.Subscription.State != domain.SpaceSubActive {
		t.Fatalf("expected promoted default active, got %+v", promoted)
	}
	if err := eng.DeleteSpace(ctx, scope, "homelab"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict deleting default space, got %v", err)
	}

	// Restore default back to seed space so we can test resource deletion guards on homelab.
	if _, err := eng.UpdateSpace(ctx, scope, domain.SeedDefaultSpaceID, engine.UpdateSpaceInput{IsDefault: &makeDefault}); err != nil {
		t.Fatalf("restore default: %v", err)
	}
	if err := secVault.PutSecret(ctx, scope, "homelab", "API_KEY", "test", []byte("dummy-not-real")); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}
	if err := st.Channels().CreateChannelInstance(ctx, domain.ChannelInstance{
		ID:          domain.NewID(),
		TenantID:    scope.TenantID,
		OwnerUserID: scope.UserID,
		PluginID:    "feishu",
		InstanceKey: "lab-bot",
		DisplayName: "Lab Bot",
		Mode:        domain.ChannelModeManaged,
		Enabled:     true,
		ConfigJSON:  []byte(`{"default_space_id":"homelab"}`),
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("CreateChannelInstance: %v", err)
	}
	err = eng.DeleteSpace(ctx, scope, "homelab")
	if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "vault secret") || !strings.Contains(err.Error(), "channel instance") {
		t.Fatalf("expected conflict mentioning secret and channel instance, got %v", err)
	}

	// Clear blockers and verify clean deletion of non-default empty space.
	if err := secVault.DeleteSecret(ctx, scope, "homelab", "API_KEY"); err != nil {
		t.Fatalf("DeleteSecret: %v", err)
	}
	insts, err := st.Channels().ListChannelInstances(ctx, scope)
	if err != nil {
		t.Fatalf("ListChannelInstances: %v", err)
	}
	for _, inst := range insts {
		if err := st.Channels().DeleteChannelInstance(ctx, scope, inst.ID); err != nil {
			t.Fatalf("DeleteChannelInstance: %v", err)
		}
	}
	if err := eng.DeleteSpace(ctx, scope, "homelab"); err != nil {
		t.Fatalf("DeleteSpace empty homelab: %v", err)
	}
	if _, err := eng.GetSpace(ctx, scope, "homelab"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestPromoteThreadWorkerFallbackDoesNotCrossToDefaultSpace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng, _ := openSpaceTestEnv(t)

	if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: "homelab", Name: "HomeLab"}); err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "mock-node",
		TenantID:         scope.TenantID,
		OwnerUserID:      scope.UserID,
		Name:             "Mock Node",
		State:            domain.NodeStateOnline,
		CapacitySlots:    4,
		DiskFreeBytes:    20 << 30,
		HarnessInstances: []string{"mock"},
		CreatedAt:        now,
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	if err := st.Agents().CreateAgentProfile(ctx, scope, domain.AgentProfile{
		ID:             "personal-worker",
		TenantID:       scope.TenantID,
		SpaceID:        domain.DefaultSpaceID,
		Name:           "Personal Worker",
		Role:           domain.AgentRoleWorker,
		DefaultHarness: "mock",
		Enabled:        true,
		CreatedAt:      now,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("CreateAgentProfile personal-worker: %v", err)
	}
	th, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: "homelab",
		Title:   "Homelab maintenance",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	_, promotedThread, err := eng.PromoteThreadToMatter(ctx, scope, th.ID, engine.PromoteThreadInput{
		Title:        "Upgrade router",
		Fork:         true,
		AutoDispatch: true,
	})
	if err != nil {
		t.Fatalf("PromoteThreadToMatter without shared worker: %v", err)
	}
	if promotedThread.AgentID == "personal-worker" {
		t.Fatalf("homelab thread must not inherit worker from legacy default space %q", domain.DefaultSpaceID)
	}

	if err := st.Agents().CreateAgentProfile(ctx, scope, domain.AgentProfile{
		ID:             "shared-worker",
		TenantID:       scope.TenantID,
		SpaceID:        domain.SharedSpaceID,
		Name:           "Shared Worker",
		Role:           domain.AgentRoleWorker,
		DefaultHarness: "mock",
		Enabled:        true,
		CreatedAt:      now,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("CreateAgentProfile shared-worker: %v", err)
	}
	th2, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: "homelab",
		Title:   "Homelab DNS check",
	})
	if err != nil {
		t.Fatalf("CreateThread 2: %v", err)
	}
	_, promotedThread2, err := eng.PromoteThreadToMatter(ctx, scope, th2.ID, engine.PromoteThreadInput{
		Title:        "Audit DNS records",
		Fork:         true,
		AutoDispatch: true,
	})
	if err != nil {
		t.Fatalf("PromoteThreadToMatter with shared worker: %v", err)
	}
	if promotedThread2.AgentID != "" {
		t.Fatalf("expected promoted thread to preserve origin identity without blind worker fallback, got %q", promotedThread2.AgentID)
	}
}
