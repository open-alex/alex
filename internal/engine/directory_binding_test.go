package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestDirectoryAndLocalGitSingleNodeGuardAndUpgrade(t *testing.T) {
	ctx := context.Background()
	_, eng, cmd, scope := openTopologyTestEnv(t)
	if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: "dev", Name: "Dev"}); err != nil {
		t.Fatal(err)
	}

	mode := "directory"
	cmd.verifyFn = func(_ string, req engine.VerifyRepoAccessInput) (engine.VerifyRepoAccessOutcome, error) {
		switch mode {
		case "directory":
			return engine.VerifyRepoAccessOutcome{
				OK:            true,
				VerifyStatus:  domain.RepoVerifyOKRW,
				VCSType:       string(domain.RepoVCSDirectory),
				CanonicalPath: req.LocalPath,
				Shareable:     false,
			}, nil
		case "git_local":
			return engine.VerifyRepoAccessOutcome{
				OK:                    true,
				VerifyStatus:          domain.RepoVerifyOKRW,
				VCSType:               string(domain.RepoVCSGit),
				CanonicalPath:         req.LocalPath,
				ResolvedDefaultBranch: "main",
				Shareable:             false,
			}, nil
		default:
			return engine.VerifyRepoAccessOutcome{
				OK:                    true,
				VerifyStatus:          domain.RepoVerifyOKRW,
				VCSType:               string(domain.RepoVCSGit),
				DetectedRemoteURL:     "https://github.com/open-alex/upgraded.git",
				NormalizedOrigin:      "github.com/open-alex/upgraded",
				CanonicalPath:         req.LocalPath,
				ResolvedDefaultBranch: "main",
				Shareable:             true,
			}, nil
		}
	}

	created, err := eng.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID: "dev",
		Slug:    "notes",
		InitialBindings: []engine.RepoBindingSpec{{
			NodeID:     "node-a",
			MountMode:  domain.RepoMountAttached,
			LocalPath:  "/Users/dev/notes",
			AccessMode: domain.RepoAccessReadWrite,
		}},
	})
	if err != nil {
		t.Fatalf("create plain directory failed: %v", err)
	}
	if created.Repository.Repository.VCSType != string(domain.RepoVCSDirectory) {
		t.Fatalf("expected vcs_type=directory, got %q", created.Repository.Repository.VCSType)
	}

	// Duplicate attached path on same node inside same space must be rejected with ErrConflict.
	if _, dupErr := eng.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID: "dev",
		Slug:    "notes-dup",
		InitialBindings: []engine.RepoBindingSpec{{
			NodeID:    "node-a",
			MountMode: domain.RepoMountAttached,
			LocalPath: "/Users/dev/notes",
		}},
	}); !errors.Is(dupErr, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate attached path, got %v", dupErr)
	}

	// Binding a second node to a plain directory returns SingleNodeOnlyError.
	var singleErr *domain.SingleNodeOnlyError
	if _, bErr := eng.BindRepositoryNode(ctx, scope, created.Repository.Repository.ID, engine.RepoBindingSpec{
		NodeID:    "node-b",
		MountMode: domain.RepoMountAttached,
		LocalPath: "/home/dev/notes",
	}); !errors.As(bErr, &singleErr) {
		t.Fatalf("expected SingleNodeOnlyError on plain directory, got %v", bErr)
	}

	// Upgrade to local-only git (still single-node only).
	mode = "git_local"
	if _, vErr := eng.VerifyRepositoryNodeBinding(ctx, scope, created.Repository.Repository.ID, "node-a"); vErr != nil {
		t.Fatalf("verify upgrade to git_local failed: %v", vErr)
	}
	if _, bErr := eng.BindRepositoryNode(ctx, scope, created.Repository.Repository.ID, engine.RepoBindingSpec{
		NodeID:    "node-b",
		MountMode: domain.RepoMountAttached,
		LocalPath: "/home/dev/notes",
	}); !errors.As(bErr, &singleErr) {
		t.Fatalf("expected SingleNodeOnlyError on remote-less git repo, got %v", bErr)
	}

	// Adding an HTTPS remote and re-verifying upgrades metadata and unlocks multi-node binding.
	mode = "git_shared"
	if _, vErr := eng.VerifyRepositoryNodeBinding(ctx, scope, created.Repository.Repository.ID, "node-a"); vErr != nil {
		t.Fatalf("verify upgrade to git_shared failed: %v", vErr)
	}
	bound, err := eng.BindRepositoryNode(ctx, scope, created.Repository.Repository.ID, engine.RepoBindingSpec{
		NodeID:    "node-b",
		MountMode: domain.RepoMountManaged,
	})
	if err != nil {
		t.Fatalf("expected multi-node binding to succeed after upgrade, got %v", err)
	}
	if len(bound.Repository.Bindings) != 2 || bound.Repository.Repository.VCSType != string(domain.RepoVCSGit) {
		t.Fatalf("unexpected upgraded repository view: %+v", bound.Repository)
	}
}
