package domain_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestResolveTopologyNodeBindings(t *testing.T) {
	t.Parallel()
	universe := []string{"node-a", "node-b", "node-c"}

	t.Run("explicit space auto-expands for child explicit project and shrinks cleanly on detach", func(t *testing.T) {
		t.Parallel()
		before := domain.ResolveTopologyNodeBindings(domain.TopologyNodeInput{
			AllNodeIDs: universe,
			Space:      domain.SpaceNodePolicyInput{ID: "lab", Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-a"}},
			Projects: []domain.ProjectNodePolicyInput{
				{ID: "p1", Title: "Core", Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-a"}},
			},
		})
		after := domain.ResolveTopologyNodeBindings(domain.TopologyNodeInput{
			AllNodeIDs: universe,
			Space:      domain.SpaceNodePolicyInput{ID: "lab", Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-a"}},
			Projects: []domain.ProjectNodePolicyInput{
				{ID: "p1", Title: "Core", Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-a"}},
				{ID: "p2", Title: "Edge", Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-b"}},
			},
		})
		assertStringsEqual(t, "space.explicit", after.Space.ExplicitNodeIDs, []string{"node-a"})
		assertStringsEqual(t, "space.derived", after.Space.DerivedNodeIDs, []string{"node-b"})
		assertStringsEqual(t, "space.effective", after.Space.EffectiveNodeIDs, []string{"node-a", "node-b"})
		if len(after.Space.DerivedReasons) != 1 || after.Space.DerivedReasons[0].SourceID != "p2" {
			t.Fatalf("unexpected derived reasons: %+v", after.Space.DerivedReasons)
		}
		exps := domain.ComputeTopologyAutoExpansions(before, after)
		if len(exps) != 1 || exps[0].EntityType != "space" || !slices.Equal(exps[0].AddedNodeIDs, []string{"node-b"}) {
			t.Fatalf("unexpected auto expansions: %+v", exps)
		}

		// Archiving p2 removes derived node-b with zero sticky residue.
		archived := domain.ResolveTopologyNodeBindings(domain.TopologyNodeInput{
			AllNodeIDs: universe,
			Space:      domain.SpaceNodePolicyInput{ID: "lab", Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-a"}},
			Projects: []domain.ProjectNodePolicyInput{
				{ID: "p1", Title: "Core", Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-a"}},
				{ID: "p2", Title: "Edge", Archived: true, Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-b"}},
			},
		})
		assertStringsEqual(t, "archived space.derived", archived.Space.DerivedNodeIDs, []string{})
		assertStringsEqual(t, "archived space.effective", archived.Space.EffectiveNodeIDs, []string{"node-a"})
	})

	t.Run("default all space with inherit project and single-node repo keeps Eff=U and Min={A}", func(t *testing.T) {
		t.Parallel()
		res := domain.ResolveTopologyNodeBindings(domain.TopologyNodeInput{
			AllNodeIDs: universe,
			Space:      domain.SpaceNodePolicyInput{ID: "default", Mode: domain.NodePolicyAll},
			Projects: []domain.ProjectNodePolicyInput{
				{ID: "p1", Title: "Web", Mode: domain.NodePolicyInherit, RepositoryIDs: []string{"r1"}},
			},
			Repositories: []domain.RepositoryNodePolicyInput{
				{ID: "r1", Slug: "frontend", BoundNodeIDs: []string{"node-a"}},
			},
		})
		assertStringsEqual(t, "space.effective", res.Space.EffectiveNodeIDs, universe)
		p := res.Projects["p1"]
		assertStringsEqual(t, "project.effective", p.EffectiveNodeIDs, universe)
		assertStringsEqual(t, "project.min", p.MinNodeIDs, []string{"node-a"})
		assertStringsEqual(t, "project.derived", p.DerivedNodeIDs, []string{})
	})

	t.Run("removing explicit node still referenced by active repo keeps it derived with provenance", func(t *testing.T) {
		t.Parallel()
		res := domain.ResolveTopologyNodeBindings(domain.TopologyNodeInput{
			AllNodeIDs: universe,
			Space:      domain.SpaceNodePolicyInput{ID: "corp", Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-a"}},
			Projects: []domain.ProjectNodePolicyInput{
				{ID: "p2", Title: "Payments", Mode: domain.NodePolicyInherit, RepositoryIDs: []string{"r2"}},
			},
			Repositories: []domain.RepositoryNodePolicyInput{
				{ID: "r2", Slug: "payments-api", BoundNodeIDs: []string{"node-b"}},
			},
		})
		assertStringsEqual(t, "space.derived", res.Space.DerivedNodeIDs, []string{"node-b"})
		assertStringsEqual(t, "space.effective", res.Space.EffectiveNodeIDs, []string{"node-a", "node-b"})
		if len(res.Space.DerivedReasons) != 1 || res.Space.DerivedReasons[0].SourceType != "repository" || res.Space.DerivedReasons[0].SourceLabel != "payments-api" || res.Space.DerivedReasons[0].ProjectID != "p2" {
			t.Fatalf("unexpected repo provenance: %+v", res.Space.DerivedReasons)
		}
		assertStringsEqual(t, "project.derived", res.Projects["p2"].DerivedNodeIDs, []string{"node-b"})
		assertStringsEqual(t, "project.effective", res.Projects["p2"].EffectiveNodeIDs, []string{"node-a", "node-b"})
	})

	t.Run("archived-only repo does not expand space while unlinked repo does", func(t *testing.T) {
		t.Parallel()
		res := domain.ResolveTopologyNodeBindings(domain.TopologyNodeInput{
			AllNodeIDs: universe,
			Space:      domain.SpaceNodePolicyInput{ID: "lab", Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-a"}},
			Projects: []domain.ProjectNodePolicyInput{
				{ID: "p-old", Archived: true, Mode: domain.NodePolicyInherit, RepositoryIDs: []string{"r-old"}},
			},
			Repositories: []domain.RepositoryNodePolicyInput{
				{ID: "r-old", Slug: "legacy", BoundNodeIDs: []string{"node-b"}},
				{ID: "r-free", Slug: "infra", BoundNodeIDs: []string{"node-c"}},
			},
		})
		assertStringsEqual(t, "space.derived", res.Space.DerivedNodeIDs, []string{"node-c"})
	})

	t.Run("locked space blocks derived node and child project expanded to all", func(t *testing.T) {
		t.Parallel()
		resNode := domain.ResolveTopologyNodeBindings(domain.TopologyNodeInput{
			AllNodeIDs: universe,
			Space: domain.SpaceNodePolicyInput{
				ID:               "prod",
				Mode:             domain.NodePolicyExplicit,
				LockNodeBoundary: true,
				ExplicitNodeIDs:  []string{"node-a"},
			},
			Projects: []domain.ProjectNodePolicyInput{
				{ID: "p1", Mode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-b"}},
			},
		})
		if err := domain.CheckSpaceBoundaryLock(resNode); !errors.Is(err, domain.ErrNodeBoundaryLocked) {
			t.Fatalf("expected ErrNodeBoundaryLocked, got %v", err)
		}

		resAll := domain.ResolveTopologyNodeBindings(domain.TopologyNodeInput{
			AllNodeIDs: []string{"node-a"},
			Space: domain.SpaceNodePolicyInput{
				ID:               "prod",
				Mode:             domain.NodePolicyExplicit,
				LockNodeBoundary: true,
				ExplicitNodeIDs:  []string{"node-a"},
			},
			Projects: []domain.ProjectNodePolicyInput{
				{ID: "p1", Mode: domain.NodePolicyAll},
			},
		})
		if !resAll.Space.ExpandedToAll {
			t.Fatal("expected ExpandedToAll=true when child project sets mode=all under explicit space")
		}
		if err := domain.CheckSpaceBoundaryLock(resAll); !errors.Is(err, domain.ErrNodeBoundaryLocked) {
			t.Fatalf("expected ErrNodeBoundaryLocked for expanded_to_all even when U=={node-a}, got %v", err)
		}
	})
}

func TestValidateNewSpaceID(t *testing.T) {
	t.Parallel()
	valid := []string{"homelab", "team_core-2", "01-lab", "a", strings.Repeat("x", 64)}
	for _, id := range valid {
		if err := domain.ValidateNewSpaceID(id); err != nil {
			t.Errorf("ValidateNewSpaceID(%q) unexpected err: %v", id, err)
		}
	}
	invalid := []string{"", "-lead", "_priv", "_system_channels", "BadCase", "a/b", "../x", strings.Repeat("x", 65), "shared", "default", "me", "agents", "system"}
	for _, id := range invalid {
		if err := domain.ValidateNewSpaceID(id); err == nil {
			t.Errorf("ValidateNewSpaceID(%q) expected error, got nil", id)
		}
	}
}

func assertStringsEqual(t *testing.T, label string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}
