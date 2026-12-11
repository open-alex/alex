package server

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/mcp"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestMCPAdminAdapterEndToEndAndIsolation(t *testing.T) {
	ctx := context.Background()
	metrics := obs.NewMetrics()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), metrics)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := engine.NewService(st, metrics)
	srv := &Server{store: st, engine: eng}
	adapter := &mcpAdminAdapter{srv: srv}
	scope := domain.AuthScope{TenantID: domain.DefaultTenantID, UserID: domain.DefaultOwnerUserID}
	now := time.Now().UTC()

	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:            "node-a",
		Name:          "Node A",
		State:         domain.NodeStateOffline,
		CapacitySlots: 2,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	for _, sp := range []string{"space-a", "space-b"} {
		if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
			ID:             sp,
			Name:           sp,
			NodePolicyMode: domain.NodePolicyAll,
		}); err != nil {
			t.Fatalf("CreateSpace(%s): %v", sp, err)
		}
	}

	reg, err := adapter.RegisterRepository(ctx, scope, mcp.AdminRegisterRepoRequest{
		SpaceID:   "space-a",
		Slug:      "core-api",
		Name:      "Core API",
		RemoteURL: "https://example.com/org/core-api.git",
		Bindings: []mcp.AdminRepoBindingInput{
			{NodeID: "node-a", MountMode: domain.RepoMountManaged, AllowPending: true},
		},
	})
	if err != nil {
		t.Fatalf("RegisterRepository: %v", err)
	}
	if len(reg.Repository.Bindings) != 1 || reg.Repository.Bindings[0].EffectivePathHint == "" {
		t.Fatalf("expected managed effective_path_hint, got %+v", reg.Repository.Bindings)
	}

	proj, err := adapter.CreateProject(ctx, scope, mcp.AdminCreateProjectRequest{
		SpaceID: "space-a",
		Slug:    "platform",
		Title:   "Platform",
		InitialRepositories: []mcp.AdminInitialRepoLink{
			{RepositoryID: reg.Repository.ID, Alias: "api", IsPrimary: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if len(proj.Repositories) != 1 {
		t.Fatalf("expected 1 linked repo, got %d", len(proj.Repositories))
	}

	// Cross-space link/unlink denied.
	if _, err := adapter.UnlinkProjectRepository(ctx, scope, "space-b", proj.ID, reg.Repository.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden on cross-space unlink, got %v", err)
	}
	if _, err := adapter.UnlinkProjectRepository(ctx, scope, "space-a", proj.ID, reg.Repository.ID); err != nil {
		t.Fatalf("UnlinkProjectRepository: %v", err)
	}
	if _, err := adapter.LinkProjectRepository(ctx, scope, "space-a", proj.ID, reg.Repository.ID, "api", true); err != nil {
		t.Fatalf("LinkProjectRepository: %v", err)
	}

	// Channel listing is space-scoped and redacted; group chats cannot mutate channel routing.
	if err := st.Masks().CreateChannelMask(ctx, scope, domain.ChannelMask{
		ID:             "mask-a",
		TenantID:       scope.TenantID,
		DefaultSpaceID: "space-a",
		DisplayName:    "Mask A",
		Visibility:     domain.VisibilityPrivate,
		Enabled:        true,
		CreatedAt:      now,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("CreateChannelMask: %v", err)
	}
	if err := st.Channels().CreateChannelInstance(ctx, domain.ChannelInstance{
		ID:          "ch-a",
		TenantID:    scope.TenantID,
		OwnerUserID: scope.UserID,
		PluginID:    "feishu",
		InstanceKey: "bot-a",
		DisplayName: "Bot A",
		Mode:        domain.ChannelModeManaged,
		Enabled:     true,
		MaskID:      "mask-a",
		ConfigJSON:  []byte(`{"default_space_id":"space-a","p2p_mode":"dedicated","app_id":"cli_test"}`),
		Status:      domain.ChannelStatusConnected,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("CreateChannelInstance: %v", err)
	}
	groupTh, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: "space-a", Title: "Group"})
	if err != nil {
		t.Fatalf("CreateThread(group): %v", err)
	}
	if err := st.Routing().UpsertChannelBinding(ctx, scope, domain.ChannelBinding{
		TenantID:       scope.TenantID,
		Channel:        "feishu:bot-a",
		SessionKey:     "oc_grp",
		ChatID:         "oc_grp",
		ChatType:       "group",
		ActiveThreadID: groupTh.ID,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("UpsertChannelBinding(group): %v", err)
	}
	if err := st.Routing().UpsertChannelBinding(ctx, scope, domain.ChannelBinding{
		TenantID:       scope.TenantID,
		Channel:        "feishu:bot-a",
		SessionKey:     "oc_dm",
		ChatID:         "oc_dm",
		ChatType:       "p2p",
		ActiveThreadID: groupTh.ID,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("UpsertChannelBinding(p2p): %v", err)
	}

	chsB, err := adapter.ListChannels(ctx, scope, "space-b")
	if err != nil {
		t.Fatalf("ListChannels(space-b): %v", err)
	}
	if len(chsB) != 0 {
		t.Fatalf("expected 0 channels visible to space-b, got %+v", chsB)
	}

	modeMain := "main"
	if _, err := adapter.UpdateChannelRouting(ctx, scope, "space-a", groupTh.ID, mcp.AdminUpdateChannelRoutingRequest{
		InstanceID: "ch-a",
		P2PMode:    &modeMain,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden updating channel routing from group thread, got %v", err)
	}

	updated, err := adapter.UpdateChannelRouting(ctx, scope, "space-a", "", mcp.AdminUpdateChannelRoutingRequest{
		InstanceID: "ch-a",
		P2PMode:    &modeMain,
	})
	if err != nil {
		t.Fatalf("UpdateChannelRouting: %v", err)
	}
	if updated.P2PMode != "main" {
		t.Fatalf("p2p_mode = %q, want main", updated.P2PMode)
	}
	if _, found, err := st.Routing().GetChannelBinding(ctx, scope, "feishu:bot-a", "oc_dm"); err != nil || found {
		t.Fatalf("expected p2p binding cleared after UpdateChannelRouting, found=%v err=%v", found, err)
	}
}
