package engine_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestSendThreadTurnNodeMentionFastPathAndNoCrossHostWorkdir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, eng, _, scope := openTopologyTestEnv(t)
	now := time.Now().UTC()

	for _, n := range []domain.Node{
		{
			ID:               "alpha-host",
			TenantID:         scope.TenantID,
			Name:             "Alpha",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"agy", "claude-code", "codex"},
			Capabilities:     []string{domain.NodeCapInputAttachments},
			LastHeartbeatAt:  &now,
			CreatedAt:        now,
			UpdatedAt:        now,
		},
		{
			ID:               "beta-host",
			TenantID:         scope.TenantID,
			Name:             "Beta",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"agy", "claude-code", "codex"},
			Capabilities:     []string{domain.NodeCapInputAttachments},
			LastHeartbeatAt:  &now,
			CreatedAt:        now,
			UpdatedAt:        now,
		},
	} {
		if err := st.Nodes().UpsertNode(ctx, scope, n); err != nil {
			t.Fatalf("UpsertNode %s: %v", n.ID, err)
		}
	}

	defNode := "alpha-host"
	defaultSpace := eng.ResolveDefaultSpaceID(ctx, scope)
	if _, err := eng.UpdateSpace(ctx, scope, defaultSpace, engine.UpdateSpaceInput{
		DefaultNodeID: &defNode,
	}); err != nil {
		t.Fatalf("UpdateSpace default_node_id: %v", err)
	}

	if err := st.Agents().CreateAgentProfile(ctx, scope, domain.AgentProfile{
		ID:             "entry-mask",
		TenantID:       scope.TenantID,
		SpaceID:        defaultSpace,
		Name:           "Entry",
		Role:           domain.AgentRoleRouter,
		DefaultNodeID:  "alpha-host",
		DefaultWorkdir: "/opt/alpha-only",
		Enabled:        true,
		CreatedAt:      now,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("CreateAgentProfile: %v", err)
	}

	th, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: defaultSpace,
		Title:   "Cross-host check",
		AgentID: "entry-mask",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	res, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt: "请在 beta-host 上查看磁盘使用率",
	})
	if err != nil {
		t.Fatalf("SendThreadTurn: %v", err)
	}
	if res.Run == nil {
		t.Fatalf("expected dispatched run")
	}
	if res.Run.NodeID != "beta-host" {
		t.Fatalf("expected prompt node mention fast path to choose beta-host, got %q", res.Run.NodeID)
	}
	if res.Run.Workdir != "" || res.Run.RepoDir != "" {
		t.Fatalf("must not drag alpha-host default workdir onto beta-host, got workdir=%q repo_dir=%q", res.Run.Workdir, res.Run.RepoDir)
	}
	if res.Run.HarnessInstanceID != "agy" {
		t.Fatalf("expected default capability profile to resolve harness agy, got %q", res.Run.HarnessInstanceID)
	}
}

func TestHeterogeneousDAGDispatchAndMonotonicAttenuation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, eng, _, scope := openTopologyTestEnv(t)
	now := time.Now().UTC()

	for _, n := range []domain.Node{
		{
			ID:               "docs-node",
			TenantID:         scope.TenantID,
			Name:             "Docs Node",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"agy"},
			Capabilities:     []string{domain.NodeCapInputAttachments},
			LastHeartbeatAt:  &now,
			CreatedAt:        now,
			UpdatedAt:        now,
		},
		{
			ID:               "code-node",
			TenantID:         scope.TenantID,
			Name:             "Code Node",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"claude-code", "codex"},
			Capabilities:     []string{domain.NodeCapInputAttachments},
			LastHeartbeatAt:  &now,
			CreatedAt:        now,
			UpdatedAt:        now,
		},
	} {
		if err := st.Nodes().UpsertNode(ctx, scope, n); err != nil {
			t.Fatalf("UpsertNode %s: %v", n.ID, err)
		}
	}

	defaultSpace := eng.ResolveDefaultSpaceID(ctx, scope)
	parent, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID:               defaultSpace,
		Title:                 "Parent external investigation",
		CallerVisibility:      domain.VisibilitySpace,
		ReadOnly:              true,
		CallerToolsRestricted: true,
		CallerAllowedTools:    []string{"alex_list_capabilities", "alex_open_matter", "alex_plan_steps"},
	})
	if err != nil {
		t.Fatalf("CreateMatter parent: %v", err)
	}
	child, err := eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
		SpaceID:               defaultSpace,
		ParentMatterID:        parent.ID,
		Title:                 "Child subtask",
		CallerVisibility:      domain.VisibilityPrivate, // attempt privilege escalation
		ReadOnly:              false,                    // attempt write escalation
		CallerToolsRestricted: true,
		CallerAllowedTools:    []string{"alex_list_capabilities", "alex_secret_use"},
	})
	if err != nil {
		t.Fatalf("CreateMatter child: %v", err)
	}
	if child.RootMatterID != parent.ID {
		t.Fatalf("expected root_matter_id=%s, got %s", parent.ID, child.RootMatterID)
	}
	if child.VisibilityCeiling != domain.VisibilitySpace {
		t.Fatalf("expected stricter visibility ceiling space, got %s", child.VisibilityCeiling)
	}
	if !child.ReadOnlyLocked {
		t.Fatalf("expected child matter readonly_locked=true")
	}
	if !child.AllowedToolsRestricted || !slices.Equal(child.AllowedTools, []string{"alex_list_capabilities"}) {
		t.Fatalf("expected attenuated allowed tools [alex_list_capabilities], got restricted=%v tools=%v", child.AllowedToolsRestricted, child.AllowedTools)
	}

	planRes, err := eng.PlanSteps(ctx, scope, child.ID, []engine.PlannedStepSpec{
		{
			Name:       "write-spec",
			PreferTags: []string{"docs"},
			Prompt:     "Draft design document",
			ReadOnly:   false, // must be forced true by child.ReadOnlyLocked
		},
		{
			Name:         "implement",
			CapabilityID: "deep-coding",
			Prompt:       "Implement backend changes",
			ReadOnly:     false,
		},
		{
			Name:       "review",
			PreferTags: []string{"review"},
			Prompt:     "Audit edge cases",
			ReadOnly:   false,
		},
	})
	if err != nil {
		t.Fatalf("PlanSteps heterogeneous: %v", err)
	}
	if len(planRes.DispatchedRuns) != 3 {
		t.Fatalf("expected 3 dispatched root runs, got %d", len(planRes.DispatchedRuns))
	}
	stepByID := make(map[string]string, len(planRes.Steps))
	for _, stp := range planRes.Steps {
		stepByID[stp.ID] = stp.Name
	}
	got := make(map[string]string, 3)
	for _, r := range planRes.DispatchedRuns {
		if !r.ReadOnly {
			t.Fatalf("expected run for step %s to be forced read-only by matter ceiling", stepByID[r.StepID])
		}
		got[stepByID[r.StepID]] = r.NodeID + "/" + r.HarnessInstanceID
	}
	if got["write-spec"] != "docs-node/agy" || got["implement"] != "code-node/claude-code" || got["review"] != "code-node/codex" {
		t.Fatalf("unexpected heterogeneous routing assignments: %+v", got)
	}
}
