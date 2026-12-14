package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// ProjectRepoSummary pairs a Project-to-Repository link with its logical Repository and bindings.
type ProjectRepoSummary struct {
	Link       domain.ProjectRepositoryLink
	Repository domain.Repository
	Bindings   []domain.RepoNodeBinding
}

// ProjectView bundles a Project with its resolved Node bindings and linked Repositories.
type ProjectView struct {
	Project      domain.Project
	NodeBinding  domain.ResolvedNodeBinding
	Repositories []ProjectRepoSummary
}

// ProjectMutationResult returns an updated ProjectView together with any ancestor auto-expansion diff.
type ProjectMutationResult struct {
	Project      ProjectView
	AutoExpanded []domain.TopologyAutoExpansion
}

// CreateProjectInput defines parameters for creating a Space-scoped Project.
type CreateProjectInput struct {
	SpaceID             string
	Slug                string
	Title               string
	Description         string
	BrainPath           string
	NodePolicyMode      domain.NodePolicyMode
	ExplicitNodeIDs     []string
	DefaultRequires     map[string]string
	InitialRepositories []LinkProjectRepositoryInput
}

// UpdateProjectInput carries partial updates to mutable Project metadata and status.
type UpdateProjectInput struct {
	Title           *string
	Description     *string
	BrainPath       *string
	Status          *domain.ProjectStatus
	DefaultRequires map[string]string // non-nil replaces map
}

// UpdateProjectNodePolicyInput replaces a Project's declared execution Node policy.
type UpdateProjectNodePolicyInput struct {
	NodePolicyMode   domain.NodePolicyMode
	ExplicitNodeIDs  []string
	HasExplicitNodes bool
}

// LinkProjectRepositoryInput binds an existing Space-scoped Repository into a Project.
type LinkProjectRepositoryInput struct {
	RepositoryID string
	Alias        string
	IsPrimary    bool
}

// LinkedProjectSummary describes one Project referencing a Space-scoped Repository.
type LinkedProjectSummary struct {
	ProjectID string
	Title     string
	Slug      string
	Alias     string
	IsPrimary bool
}

// RepositoryView combines a logical Repository with its per-Node bindings and linked Projects.
type RepositoryView struct {
	Repository         domain.Repository
	Bindings           []domain.RepoNodeBinding
	LinkedProjectCount int64
	LinkedProjects     []LinkedProjectSummary
}

// RepositoryMutationResult returns a RepositoryView with any Space/Project upward expansion diffs.
type RepositoryMutationResult struct {
	Repository   RepositoryView
	Reused       bool
	AutoExpanded []domain.TopologyAutoExpansion
}

// RepoBindingSpec specifies one Node binding to attach to a Repository.
type RepoBindingSpec struct {
	NodeID       string
	MountMode    domain.RepoMountMode
	LocalPath    string
	AccessMode   domain.RepoAccessMode
	AllowPending bool
}

// CreateRepositoryInput registers a Space-owned Repository (requiring at least one Node binding).
type CreateRepositoryInput struct {
	SpaceID                     string
	Slug                        string
	Name                        string
	VCSType                     string // "" (auto-detect for attached) | "git" | "directory"
	RemoteURL                   string
	DefaultBranch               string
	InitialBindings             []RepoBindingSpec
	ReuseIfRemoteExists         bool
	ProjectID                   string // optional one-step link inside the same Space
	Alias                       string
	IsPrimary                   bool
	DisallowWritableDirectories bool // enforced for MCP-originated registrations so agents cannot self-open host write paths
}

// UnbindRepositoryNodeResult reports updated Repository state after removing one Node binding.
type UnbindRepositoryNodeResult struct {
	Repository     RepositoryView
	CleanupOutcome *CleanupWorkspaceOutcome
	CleanupWarning string
}

type spaceTopologySnapshot struct {
	space         domain.Space
	spaceExplicit []string
	projects      []domain.Project
	projExplicit  map[string][]string
	projLinks     map[string][]domain.ProjectRepositoryLink
	repos         []domain.Repository
	repoBindings  map[string][]domain.RepoNodeBinding
	allNodeIDs    []string
	resolution    domain.TopologyNodeResolution
}

func (s *Service) loadSpaceTopology(
	ctx context.Context,
	repos domain.Repos,
	scope domain.AuthScope,
	space domain.Space,
	allNodeIDs []string,
	overrideSpaceExplicit []string,
	useOverrideSpaceExplicit bool,
) (spaceTopologySnapshot, error) {
	if allNodeIDs == nil {
		var err error
		allNodeIDs, err = s.listTenantNodeIDs(ctx, repos, scope)
		if err != nil {
			return spaceTopologySnapshot{}, err
		}
	}
	spaceExplicit := overrideSpaceExplicit
	if !useOverrideSpaceExplicit {
		var err error
		spaceExplicit, err = repos.Spaces().ListSpaceNodeBindings(ctx, scope, space.ID)
		if err != nil {
			return spaceTopologySnapshot{}, err
		}
	}
	projects, err := repos.Projects().ListProjectsBySpace(ctx, scope, space.ID, true)
	if err != nil {
		return spaceTopologySnapshot{}, err
	}
	projExplicit, err := repos.Projects().ListSpaceProjectNodeBindings(ctx, scope, space.ID)
	if err != nil {
		return spaceTopologySnapshot{}, err
	}
	projLinks, err := repos.Projects().ListSpaceProjectRepositories(ctx, scope, space.ID)
	if err != nil {
		return spaceTopologySnapshot{}, err
	}
	repoList, err := repos.Repositories().ListRepositoriesBySpace(ctx, scope, space.ID)
	if err != nil {
		return spaceTopologySnapshot{}, err
	}
	repoBindings, err := repos.Repositories().ListSpaceRepoNodeBindings(ctx, scope, space.ID)
	if err != nil {
		return spaceTopologySnapshot{}, err
	}
	input := buildTopologyNodeInput(allNodeIDs, space, spaceExplicit, projects, projExplicit, projLinks, repoList, repoBindings)
	return spaceTopologySnapshot{
		space:         space,
		spaceExplicit: spaceExplicit,
		projects:      projects,
		projExplicit:  projExplicit,
		projLinks:     projLinks,
		repos:         repoList,
		repoBindings:  repoBindings,
		allNodeIDs:    allNodeIDs,
		resolution:    domain.ResolveTopologyNodeBindings(input),
	}, nil
}

func buildTopologyNodeInput(
	allNodeIDs []string,
	space domain.Space,
	spaceExplicit []string,
	projects []domain.Project,
	projExplicit map[string][]string,
	projLinks map[string][]domain.ProjectRepositoryLink,
	repos []domain.Repository,
	repoBindings map[string][]domain.RepoNodeBinding,
) domain.TopologyNodeInput {
	projInputs := make([]domain.ProjectNodePolicyInput, 0, len(projects))
	for _, p := range projects {
		links := projLinks[p.ID]
		rids := make([]string, 0, len(links))
		for _, l := range links {
			rids = append(rids, l.RepositoryID)
		}
		projInputs = append(projInputs, domain.ProjectNodePolicyInput{
			ID:              p.ID,
			Title:           p.Title,
			Archived:        p.Status == domain.ProjectStatusArchived,
			Mode:            p.NodePolicyMode,
			ExplicitNodeIDs: projExplicit[p.ID],
			RepositoryIDs:   rids,
		})
	}
	repoInputs := make([]domain.RepositoryNodePolicyInput, 0, len(repos))
	for _, r := range repos {
		bs := repoBindings[r.ID]
		nids := make([]string, 0, len(bs))
		for _, b := range bs {
			nids = append(nids, b.NodeID)
		}
		repoInputs = append(repoInputs, domain.RepositoryNodePolicyInput{
			ID:           r.ID,
			Slug:         r.Slug,
			BoundNodeIDs: nids,
		})
	}
	return domain.TopologyNodeInput{
		AllNodeIDs: allNodeIDs,
		Space: domain.SpaceNodePolicyInput{
			ID:               space.ID,
			Mode:             space.NodePolicyMode,
			LockNodeBoundary: space.LockNodeBoundary,
			ExplicitNodeIDs:  spaceExplicit,
		},
		Projects:     projInputs,
		Repositories: repoInputs,
	}
}

func (s *Service) emitAutoExpandedAudit(ctx context.Context, tx domain.Repos, scope domain.AuthScope, spaceID string, expanded []domain.TopologyAutoExpansion, now time.Time) error {
	if len(expanded) == 0 {
		return nil
	}
	return appendSpaceAuditEvent(ctx, tx, scope, spaceID, "decision.topology.auto_expanded",
		fmt.Sprintf("space %q topology auto-expanded (%d entity update(s))", spaceID, len(expanded)),
		map[string]any{"auto_expanded": expanded}, now)
}

func assembleProjectView(p domain.Project, snap spaceTopologySnapshot) ProjectView {
	repoByID := make(map[string]domain.Repository, len(snap.repos))
	for _, r := range snap.repos {
		repoByID[r.ID] = r
	}
	links := snap.projLinks[p.ID]
	summaries := make([]ProjectRepoSummary, 0, len(links))
	for _, l := range links {
		r, ok := repoByID[l.RepositoryID]
		if !ok {
			continue
		}
		bs := snap.repoBindings[r.ID]
		if bs == nil {
			bs = []domain.RepoNodeBinding{}
		}
		summaries = append(summaries, ProjectRepoSummary{
			Link:       l,
			Repository: r,
			Bindings:   bs,
		})
	}
	return ProjectView{
		Project:      p,
		NodeBinding:  snap.resolution.Projects[p.ID],
		Repositories: summaries,
	}
}

// ListProjects lists Projects within a Space along with resolved Node bindings and linked Repositories.
func (s *Service) ListProjects(ctx context.Context, scope domain.AuthScope, spaceID string, includeArchived bool) ([]ProjectView, error) {
	cleanSpace := strings.TrimSpace(spaceID)
	sp, err := s.store.Spaces().GetSpace(ctx, scope, cleanSpace)
	if err != nil {
		return nil, err
	}
	snap, err := s.loadSpaceTopology(ctx, s.store, scope, sp, nil, nil, false)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectView, 0, len(snap.projects))
	for _, p := range snap.projects {
		if !includeArchived && p.Status == domain.ProjectStatusArchived {
			continue
		}
		out = append(out, assembleProjectView(p, snap))
	}
	return out, nil
}

// GetProject fetches one Project with resolved Node bindings and linked Repositories.
func (s *Service) GetProject(ctx context.Context, scope domain.AuthScope, id string) (ProjectView, error) {
	p, err := s.store.Projects().GetProject(ctx, scope, strings.TrimSpace(id))
	if err != nil {
		return ProjectView{}, err
	}
	sp, err := s.store.Spaces().GetSpace(ctx, scope, p.SpaceID)
	if err != nil {
		return ProjectView{}, err
	}
	snap, err := s.loadSpaceTopology(ctx, s.store, scope, sp, nil, nil, false)
	if err != nil {
		return ProjectView{}, err
	}
	return assembleProjectView(p, snap), nil
}

// CreateProject creates a Space-scoped Project, enforcing Space boundary lock and recording auto-expansion diffs.
func (s *Service) CreateProject(ctx context.Context, scope domain.AuthScope, in CreateProjectInput) (ProjectMutationResult, error) {
	spaceID := strings.TrimSpace(in.SpaceID)
	slug := strings.TrimSpace(in.Slug)
	if err := domain.ValidateEntitySlug(slug, "slug"); err != nil {
		return ProjectMutationResult{}, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" || utf8.RuneCountInString(title) > 120 {
		return ProjectMutationResult{}, fmt.Errorf("%w: project title must be 1..120 characters", domain.ErrInvalidInput)
	}
	desc := strings.TrimSpace(in.Description)
	if utf8.RuneCountInString(desc) > 1000 {
		return ProjectMutationResult{}, fmt.Errorf("%w: project description must be at most 1000 characters", domain.ErrInvalidInput)
	}
	mode := in.NodePolicyMode
	if mode == "" {
		mode = domain.NodePolicyInherit
	}
	if err := domain.ValidateProjectNodePolicyMode(mode); err != nil {
		return ProjectMutationResult{}, err
	}
	reqMap, err := sanitizeLabelMap(in.DefaultRequires)
	if err != nil {
		return ProjectMutationResult{}, err
	}
	now := s.now()
	projID := domain.NewID()
	var autoExpanded []domain.TopologyAutoExpansion
	err = s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		sp, gErr := tx.Spaces().GetSpace(txCtx, scope, spaceID)
		if gErr != nil {
			return gErr
		}
		explicit, vErr := validateExplicitNodeIDs(txCtx, tx, scope, in.ExplicitNodeIDs)
		if vErr != nil {
			return vErr
		}
		before, bErr := s.loadSpaceTopology(txCtx, tx, scope, sp, nil, nil, false)
		if bErr != nil {
			return bErr
		}
		proj := domain.Project{
			ID:              projID,
			TenantID:        scope.TenantID,
			SpaceID:         spaceID,
			OwnerUserID:     scope.UserID,
			Slug:            slug,
			Title:           title,
			Description:     desc,
			BrainPath:       strings.TrimSpace(in.BrainPath),
			Status:          domain.ProjectStatusActive,
			NodePolicyMode:  mode,
			DefaultRequires: reqMap,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if cErr := tx.Matters().CreateProject(txCtx, scope, proj); cErr != nil {
			return cErr
		}
		if len(explicit) > 0 {
			if rErr := tx.Projects().ReplaceProjectNodeBindings(txCtx, scope, projID, explicit, now); rErr != nil {
				return rErr
			}
		}
		if len(in.InitialRepositories) > 0 {
			seenRepos := make(map[string]struct{}, len(in.InitialRepositories))
			seenAliases := make(map[string]struct{}, len(in.InitialRepositories))
			primaryAssigned := false
			for _, initRepo := range in.InitialRepositories {
				repoID := strings.TrimSpace(initRepo.RepositoryID)
				if repoID == "" {
					return fmt.Errorf("%w: initial_repositories.repository_id is required", domain.ErrInvalidInput)
				}
				if _, dup := seenRepos[repoID]; dup {
					return fmt.Errorf("%w: duplicate repository_id %q in initial_repositories", domain.ErrInvalidInput, repoID)
				}
				seenRepos[repoID] = struct{}{}
				repo, rErr := tx.Repositories().GetRepository(txCtx, scope, repoID)
				if rErr != nil {
					return rErr
				}
				if repo.SpaceID != spaceID {
					return fmt.Errorf("%w: cannot link repository from space %q into project in space %q", domain.ErrForbidden, repo.SpaceID, spaceID)
				}
				alias := strings.TrimSpace(initRepo.Alias)
				if alias == "" {
					alias = repo.Slug
				}
				if vErr := domain.ValidateEntitySlug(alias, "alias"); vErr != nil {
					return vErr
				}
				if _, dup := seenAliases[alias]; dup {
					return fmt.Errorf("%w: duplicate alias %q in initial_repositories", domain.ErrInvalidInput, alias)
				}
				seenAliases[alias] = struct{}{}
				isPrimary := initRepo.IsPrimary && !primaryAssigned
				if isPrimary {
					primaryAssigned = true
				}
				if lErr := tx.Projects().LinkProjectRepository(txCtx, scope, domain.ProjectRepositoryLink{
					TenantID:     scope.TenantID,
					ProjectID:    projID,
					RepositoryID: repo.ID,
					Alias:        alias,
					IsPrimary:    isPrimary,
					CreatedAt:    now,
				}); lErr != nil {
					return lErr
				}
				if evErr := appendSpaceAuditEvent(txCtx, tx, scope, spaceID, "decision.project.repo_linked",
					fmt.Sprintf("repository %q linked to project %q as %q", repo.Slug, slug, alias),
					map[string]any{"project_id": projID, "repository_id": repo.ID, "alias": alias}, now); evErr != nil {
					return evErr
				}
			}
		}
		after, aErr := s.loadSpaceTopology(txCtx, tx, scope, sp, before.allNodeIDs, before.spaceExplicit, true)
		if aErr != nil {
			return aErr
		}
		if lErr := domain.CheckSpaceBoundaryLock(after.resolution); lErr != nil {
			return lErr
		}
		autoExpanded = domain.ComputeTopologyAutoExpansions(before.resolution, after.resolution)
		if evErr := appendSpaceAuditEvent(txCtx, tx, scope, spaceID, "decision.project.created",
			fmt.Sprintf("project %q (%s) created in space %q", title, slug, spaceID),
			map[string]any{"project_id": projID, "slug": slug, "node_policy_mode": mode}, now); evErr != nil {
			return evErr
		}
		return s.emitAutoExpandedAudit(txCtx, tx, scope, spaceID, autoExpanded, now)
	})
	if err != nil {
		return ProjectMutationResult{}, err
	}
	view, err := s.GetProject(ctx, scope, projID)
	if err != nil {
		return ProjectMutationResult{}, err
	}
	return ProjectMutationResult{Project: view, AutoExpanded: nonNilAutoExpansions(autoExpanded)}, nil
}

// UpdateProject updates mutable Project metadata or toggles active/archived lifecycle status.
func (s *Service) UpdateProject(ctx context.Context, scope domain.AuthScope, id string, in UpdateProjectInput) (ProjectMutationResult, error) {
	cleanID := strings.TrimSpace(id)
	now := s.now()
	var autoExpanded []domain.TopologyAutoExpansion
	err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		cur, gErr := tx.Projects().GetProject(txCtx, scope, cleanID)
		if gErr != nil {
			return gErr
		}
		sp, sErr := tx.Spaces().GetSpace(txCtx, scope, cur.SpaceID)
		if sErr != nil {
			return sErr
		}
		if in.Title != nil {
			t := strings.TrimSpace(*in.Title)
			if t == "" || utf8.RuneCountInString(t) > 120 {
				return fmt.Errorf("%w: project title must be 1..120 characters", domain.ErrInvalidInput)
			}
			cur.Title = t
		}
		if in.Description != nil {
			d := strings.TrimSpace(*in.Description)
			if utf8.RuneCountInString(d) > 1000 {
				return fmt.Errorf("%w: project description must be at most 1000 characters", domain.ErrInvalidInput)
			}
			cur.Description = d
		}
		if in.BrainPath != nil {
			cur.BrainPath = strings.TrimSpace(*in.BrainPath)
		}
		if in.Status != nil {
			if vErr := domain.ValidateProjectStatus(*in.Status); vErr != nil {
				return vErr
			}
			cur.Status = *in.Status
		}
		if in.DefaultRequires != nil {
			reqMap, rErr := sanitizeLabelMap(in.DefaultRequires)
			if rErr != nil {
				return rErr
			}
			cur.DefaultRequires = reqMap
		}
		before, bErr := s.loadSpaceTopology(txCtx, tx, scope, sp, nil, nil, false)
		if bErr != nil {
			return bErr
		}
		cur.UpdatedAt = now
		if uErr := tx.Projects().UpdateProject(txCtx, scope, cur); uErr != nil {
			return uErr
		}
		after, aErr := s.loadSpaceTopology(txCtx, tx, scope, sp, before.allNodeIDs, before.spaceExplicit, true)
		if aErr != nil {
			return aErr
		}
		if lErr := domain.CheckSpaceBoundaryLock(after.resolution); lErr != nil {
			return lErr
		}
		autoExpanded = domain.ComputeTopologyAutoExpansions(before.resolution, after.resolution)
		if evErr := appendSpaceAuditEvent(txCtx, tx, scope, cur.SpaceID, "decision.project.updated",
			fmt.Sprintf("project %q updated (status=%s)", cur.Slug, cur.Status),
			map[string]any{"project_id": cur.ID, "status": cur.Status}, now); evErr != nil {
			return evErr
		}
		return s.emitAutoExpandedAudit(txCtx, tx, scope, cur.SpaceID, autoExpanded, now)
	})
	if err != nil {
		return ProjectMutationResult{}, err
	}
	view, err := s.GetProject(ctx, scope, cleanID)
	if err != nil {
		return ProjectMutationResult{}, err
	}
	return ProjectMutationResult{Project: view, AutoExpanded: nonNilAutoExpansions(autoExpanded)}, nil
}

// DeleteProject removes a Project when no active Matters still anchor to it.
func (s *Service) DeleteProject(ctx context.Context, scope domain.AuthScope, id string) error {
	cleanID := strings.TrimSpace(id)
	now := s.now()
	return s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		cur, gErr := tx.Projects().GetProject(txCtx, scope, cleanID)
		if gErr != nil {
			return gErr
		}
		matters, mErr := tx.Matters().ListMatters(txCtx, scope, domain.MatterFilter{
			SpaceID:   cur.SpaceID,
			ProjectID: cur.ID,
			Limit:     50,
		})
		if mErr != nil {
			return mErr
		}
		for _, m := range matters {
			if m.State != domain.MatterStateDone && m.State != domain.MatterStateCanceled {
				return fmt.Errorf("%w: cannot delete project %q while active matter %q remains", domain.ErrConflict, cur.Slug, m.ID)
			}
		}
		if dErr := tx.Projects().DeleteProject(txCtx, scope, cur.ID); dErr != nil {
			return dErr
		}
		return appendSpaceAuditEvent(txCtx, tx, scope, cur.SpaceID, "decision.project.deleted",
			fmt.Sprintf("project %q deleted", cur.Slug),
			map[string]any{"project_id": cur.ID, "slug": cur.Slug}, now)
	})
}

// UpdateProjectNodePolicy updates a Project's declared Node policy and explicit bindings,
// honoring Space boundary lock and auditing any automatic ancestor widening.
func (s *Service) UpdateProjectNodePolicy(ctx context.Context, scope domain.AuthScope, projectID string, in UpdateProjectNodePolicyInput) (ProjectMutationResult, error) {
	cleanID := strings.TrimSpace(projectID)
	if err := domain.ValidateProjectNodePolicyMode(in.NodePolicyMode); err != nil {
		return ProjectMutationResult{}, err
	}
	now := s.now()
	var autoExpanded []domain.TopologyAutoExpansion
	err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		cur, gErr := tx.Projects().GetProject(txCtx, scope, cleanID)
		if gErr != nil {
			return gErr
		}
		sp, sErr := tx.Spaces().GetSpace(txCtx, scope, cur.SpaceID)
		if sErr != nil {
			return sErr
		}
		var explicit []string
		if in.HasExplicitNodes {
			var vErr error
			explicit, vErr = validateExplicitNodeIDs(txCtx, tx, scope, in.ExplicitNodeIDs)
			if vErr != nil {
				return vErr
			}
		}
		before, bErr := s.loadSpaceTopology(txCtx, tx, scope, sp, nil, nil, false)
		if bErr != nil {
			return bErr
		}
		cur.NodePolicyMode = in.NodePolicyMode
		cur.UpdatedAt = now
		if uErr := tx.Projects().UpdateProject(txCtx, scope, cur); uErr != nil {
			return uErr
		}
		if in.HasExplicitNodes {
			if rErr := tx.Projects().ReplaceProjectNodeBindings(txCtx, scope, cur.ID, explicit, now); rErr != nil {
				return rErr
			}
		}
		after, aErr := s.loadSpaceTopology(txCtx, tx, scope, sp, before.allNodeIDs, before.spaceExplicit, true)
		if aErr != nil {
			return aErr
		}
		if lErr := domain.CheckSpaceBoundaryLock(after.resolution); lErr != nil {
			return lErr
		}
		autoExpanded = domain.ComputeTopologyAutoExpansions(before.resolution, after.resolution)
		resolved := after.resolution.Projects[cur.ID]
		if evErr := appendSpaceAuditEvent(txCtx, tx, scope, cur.SpaceID, "decision.topology.node_policy_updated",
			fmt.Sprintf("project %q node policy updated to %s (effective=%d)", cur.Slug, cur.NodePolicyMode, len(resolved.EffectiveNodeIDs)),
			map[string]any{
				"project_id":         cur.ID,
				"node_policy_mode":   cur.NodePolicyMode,
				"explicit_node_ids":  resolved.ExplicitNodeIDs,
				"derived_node_ids":   resolved.DerivedNodeIDs,
				"effective_node_ids": resolved.EffectiveNodeIDs,
			}, now); evErr != nil {
			return evErr
		}
		return s.emitAutoExpandedAudit(txCtx, tx, scope, cur.SpaceID, autoExpanded, now)
	})
	if err != nil {
		return ProjectMutationResult{}, err
	}
	view, err := s.GetProject(ctx, scope, cleanID)
	if err != nil {
		return ProjectMutationResult{}, err
	}
	return ProjectMutationResult{Project: view, AutoExpanded: nonNilAutoExpansions(autoExpanded)}, nil
}

// LinkProjectRepository links a Repository to a Project inside the exact same Space under a unique alias.
func (s *Service) LinkProjectRepository(ctx context.Context, scope domain.AuthScope, projectID string, in LinkProjectRepositoryInput) (ProjectMutationResult, error) {
	cleanProj := strings.TrimSpace(projectID)
	cleanRepo := strings.TrimSpace(in.RepositoryID)
	now := s.now()
	var autoExpanded []domain.TopologyAutoExpansion
	err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		proj, pErr := tx.Projects().GetProject(txCtx, scope, cleanProj)
		if pErr != nil {
			return pErr
		}
		repo, rErr := tx.Repositories().GetRepository(txCtx, scope, cleanRepo)
		if rErr != nil {
			return rErr
		}
		if proj.SpaceID != repo.SpaceID {
			return fmt.Errorf("%w: cannot link repository from space %q into project in space %q", domain.ErrForbidden, repo.SpaceID, proj.SpaceID)
		}
		alias := strings.TrimSpace(in.Alias)
		if alias == "" {
			alias = repo.Slug
		}
		if vErr := domain.ValidateEntitySlug(alias, "alias"); vErr != nil {
			return vErr
		}
		sp, sErr := tx.Spaces().GetSpace(txCtx, scope, proj.SpaceID)
		if sErr != nil {
			return sErr
		}
		before, bErr := s.loadSpaceTopology(txCtx, tx, scope, sp, nil, nil, false)
		if bErr != nil {
			return bErr
		}
		if lErr := tx.Projects().LinkProjectRepository(txCtx, scope, domain.ProjectRepositoryLink{
			TenantID:     scope.TenantID,
			ProjectID:    proj.ID,
			RepositoryID: repo.ID,
			Alias:        alias,
			IsPrimary:    in.IsPrimary,
			CreatedAt:    now,
		}); lErr != nil {
			return lErr
		}
		after, aErr := s.loadSpaceTopology(txCtx, tx, scope, sp, before.allNodeIDs, before.spaceExplicit, true)
		if aErr != nil {
			return aErr
		}
		if lErr := domain.CheckSpaceBoundaryLock(after.resolution); lErr != nil {
			return lErr
		}
		autoExpanded = domain.ComputeTopologyAutoExpansions(before.resolution, after.resolution)
		if evErr := appendSpaceAuditEvent(txCtx, tx, scope, proj.SpaceID, "decision.project.repo_linked",
			fmt.Sprintf("repository %q linked to project %q as %q", repo.Slug, proj.Slug, alias),
			map[string]any{"project_id": proj.ID, "repository_id": repo.ID, "alias": alias}, now); evErr != nil {
			return evErr
		}
		return s.emitAutoExpandedAudit(txCtx, tx, scope, proj.SpaceID, autoExpanded, now)
	})
	if err != nil {
		return ProjectMutationResult{}, err
	}
	view, err := s.GetProject(ctx, scope, cleanProj)
	if err != nil {
		return ProjectMutationResult{}, err
	}
	return ProjectMutationResult{Project: view, AutoExpanded: nonNilAutoExpansions(autoExpanded)}, nil
}

// UnlinkProjectRepository detaches a Repository from a Project (automatically retracting derived Nodes no longer required).
func (s *Service) UnlinkProjectRepository(ctx context.Context, scope domain.AuthScope, projectID, repositoryID string) (ProjectView, error) {
	cleanProj := strings.TrimSpace(projectID)
	cleanRepo := strings.TrimSpace(repositoryID)
	now := s.now()
	if err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		proj, pErr := tx.Projects().GetProject(txCtx, scope, cleanProj)
		if pErr != nil {
			return pErr
		}
		if uErr := tx.Projects().UnlinkProjectRepository(txCtx, scope, proj.ID, cleanRepo); uErr != nil {
			return uErr
		}
		return appendSpaceAuditEvent(txCtx, tx, scope, proj.SpaceID, "decision.project.repo_unlinked",
			fmt.Sprintf("repository %q unlinked from project %q", cleanRepo, proj.Slug),
			map[string]any{"project_id": proj.ID, "repository_id": cleanRepo}, now)
	}); err != nil {
		return ProjectView{}, err
	}
	return s.GetProject(ctx, scope, cleanProj)
}

// ListRepositories lists all Repositories owned by a Space alongside their per-Node bindings and project link counts.
func (s *Service) ListRepositories(ctx context.Context, scope domain.AuthScope, spaceID string) ([]RepositoryView, error) {
	cleanSpace := strings.TrimSpace(spaceID)
	if _, err := s.store.Spaces().GetSpace(ctx, scope, cleanSpace); err != nil {
		return nil, err
	}
	repos, err := s.store.Repositories().ListRepositoriesBySpace(ctx, scope, cleanSpace)
	if err != nil {
		return nil, err
	}
	bindingsByRepo, err := s.store.Repositories().ListSpaceRepoNodeBindings(ctx, scope, cleanSpace)
	if err != nil {
		return nil, err
	}
	linkedByRepo, err := buildLinkedProjectsByRepo(ctx, s.store, scope, cleanSpace)
	if err != nil {
		return nil, err
	}
	out := make([]RepositoryView, 0, len(repos))
	for _, r := range repos {
		bs := bindingsByRepo[r.ID]
		if bs == nil {
			bs = []domain.RepoNodeBinding{}
		}
		linked := linkedByRepo[r.ID]
		if linked == nil {
			linked = []LinkedProjectSummary{}
		}
		out = append(out, RepositoryView{
			Repository:         r,
			Bindings:           bs,
			LinkedProjectCount: int64(len(linked)),
			LinkedProjects:     linked,
		})
	}
	return out, nil
}

// GetRepository returns one Repository with its per-Node bindings and linked Projects.
func (s *Service) GetRepository(ctx context.Context, scope domain.AuthScope, id string) (RepositoryView, error) {
	r, err := s.store.Repositories().GetRepository(ctx, scope, strings.TrimSpace(id))
	if err != nil {
		return RepositoryView{}, err
	}
	bs, err := s.store.Repositories().ListRepoNodeBindings(ctx, scope, r.ID)
	if err != nil {
		return RepositoryView{}, err
	}
	if bs == nil {
		bs = []domain.RepoNodeBinding{}
	}
	linkedByRepo, err := buildLinkedProjectsByRepo(ctx, s.store, scope, r.SpaceID)
	if err != nil {
		return RepositoryView{}, err
	}
	linked := linkedByRepo[r.ID]
	if linked == nil {
		linked = []LinkedProjectSummary{}
	}
	return RepositoryView{
		Repository:         r,
		Bindings:           bs,
		LinkedProjectCount: int64(len(linked)),
		LinkedProjects:     linked,
	}, nil
}

func buildLinkedProjectsByRepo(ctx context.Context, store domain.Store, scope domain.AuthScope, spaceID string) (map[string][]LinkedProjectSummary, error) {
	projects, err := store.Projects().ListProjectsBySpace(ctx, scope, spaceID, true)
	if err != nil {
		return nil, err
	}
	projByID := make(map[string]domain.Project, len(projects))
	for _, p := range projects {
		projByID[p.ID] = p
	}
	linksByProj, err := store.Projects().ListSpaceProjectRepositories(ctx, scope, spaceID)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]LinkedProjectSummary)
	for projID, links := range linksByProj {
		p, ok := projByID[projID]
		if !ok {
			continue
		}
		for _, l := range links {
			out[l.RepositoryID] = append(out[l.RepositoryID], LinkedProjectSummary{
				ProjectID: p.ID,
				Title:     p.Title,
				Slug:      p.Slug,
				Alias:     l.Alias,
				IsPrimary: l.IsPrimary,
			})
		}
	}
	for repoID := range out {
		slices.SortFunc(out[repoID], func(a, b LinkedProjectSummary) int {
			if c := cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)); c != 0 {
				return c
			}
			return cmp.Compare(a.ProjectID, b.ProjectID)
		})
	}
	return out, nil
}

func singleNodeOnlyErr(vcsType, remoteURL string) error {
	vt := strings.TrimSpace(vcsType)
	if vt == string(domain.RepoVCSDirectory) {
		return &domain.SingleNodeOnlyError{
			VCSType: vt,
			Reason:  "plain directories can only be bound to a single node",
		}
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(remoteURL)), "file://") {
		return &domain.SingleNodeOnlyError{
			VCSType: string(domain.RepoVCSGit),
			Reason:  "Git repository with a local file:// origin can only be bound to a single node; configure an SSH or HTTPS remote and re-verify",
		}
	}
	return &domain.SingleNodeOnlyError{
		VCSType: string(domain.RepoVCSGit),
		Reason:  "Git repository without an SSH or HTTPS remote can only be bound to a single node; configure origin and re-verify",
	}
}

func (s *Service) checkDuplicateAttachedPath(ctx context.Context, tx domain.Repos, scope domain.AuthScope, spaceID, excludeRepoID, nodeID, localPath string) error {
	cleanPath := filepath.Clean(strings.TrimSpace(localPath))
	if cleanPath == "" || cleanPath == "." {
		return nil
	}
	repos, err := tx.Repositories().ListRepositoriesBySpace(ctx, scope, spaceID)
	if err != nil {
		return err
	}
	for _, existing := range repos {
		if existing.ID == excludeRepoID {
			continue
		}
		b, ok, bErr := tx.Repositories().GetRepoNodeBinding(ctx, scope, existing.ID, nodeID)
		if bErr != nil {
			return bErr
		}
		if ok && b.MountMode == domain.RepoMountAttached && filepath.Clean(strings.TrimSpace(b.LocalPath)) == cleanPath {
			return fmt.Errorf("%w: directory %q on node %q is already registered as %q in this space", domain.ErrConflict, cleanPath, nodeID, existing.Slug)
		}
	}
	return nil
}

// InspectNodePath runs a read-only non-mutating probe on an online Node to detect whether localPath is a
// shared Git repository, a local-only Git repository, or a plain directory.
func (s *Service) InspectNodePath(ctx context.Context, scope domain.AuthScope, nodeID, localPath string, accessMode domain.RepoAccessMode) (VerifyRepoAccessOutcome, error) {
	cleanNode := strings.TrimSpace(nodeID)
	cleanPath := strings.TrimSpace(localPath)
	if cleanNode == "" || cleanPath == "" {
		return VerifyRepoAccessOutcome{}, fmt.Errorf("%w: node_id and local_path are required", domain.ErrInvalidInput)
	}
	if accessMode == "" {
		accessMode = domain.RepoAccessReadWrite
	}
	if err := domain.ValidateRepoAccessMode(accessMode); err != nil {
		return VerifyRepoAccessOutcome{}, err
	}
	node, err := s.store.Nodes().GetNode(ctx, scope, cleanNode)
	if err != nil {
		return VerifyRepoAccessOutcome{}, err
	}
	if node.State != domain.NodeStateOnline || s.commander == nil {
		return VerifyRepoAccessOutcome{}, fmt.Errorf("%w: node %q is %s", domain.ErrNodeNotOnline, cleanNode, node.State)
	}
	return s.commander.VerifyRepoAccess(ctx, cleanNode, VerifyRepoAccessInput{
		MountMode:      domain.RepoMountAttached,
		VCSType:        "",
		LocalPath:      cleanPath,
		AccessMode:     accessMode,
		TimeoutSeconds: 15,
		TenantID:       scope.TenantID,
	})
}

// ProbeRepoRemote runs a non-mutating host-side Git reachability probe (git ls-remote) on an online Node
// outside the agent OS sandbox so agents can verify SSH/HTTPS remotes without exposing host ~/.ssh keys.
func (s *Service) ProbeRepoRemote(ctx context.Context, scope domain.AuthScope, nodeID, remoteURL string, accessMode domain.RepoAccessMode) (VerifyRepoAccessOutcome, error) {
	cleanNode := strings.TrimSpace(nodeID)
	cleanRemote := strings.TrimSpace(remoteURL)
	if cleanNode == "" || cleanRemote == "" {
		return VerifyRepoAccessOutcome{}, fmt.Errorf("%w: node_id and remote_url are required", domain.ErrInvalidInput)
	}
	if _, err := domain.NormalizeGitRemote(cleanRemote); err != nil {
		return VerifyRepoAccessOutcome{}, fmt.Errorf("%w: %w", domain.ErrInvalidInput, err)
	}
	if accessMode == "" {
		accessMode = domain.RepoAccessReadOnly
	}
	if err := domain.ValidateRepoAccessMode(accessMode); err != nil {
		return VerifyRepoAccessOutcome{}, err
	}
	node, err := s.store.Nodes().GetNode(ctx, scope, cleanNode)
	if err != nil {
		return VerifyRepoAccessOutcome{}, err
	}
	if node.State != domain.NodeStateOnline || s.commander == nil {
		return VerifyRepoAccessOutcome{}, fmt.Errorf("%w: node %q is %s", domain.ErrNodeNotOnline, cleanNode, node.State)
	}
	return s.commander.VerifyRepoAccess(ctx, cleanNode, VerifyRepoAccessInput{
		MountMode:      domain.RepoMountManaged,
		VCSType:        string(domain.RepoVCSGit),
		RemoteURL:      cleanRemote,
		AccessMode:     accessMode,
		TimeoutSeconds: 15,
		TenantID:       scope.TenantID,
	})
}

func (s *Service) probeBindingOutsideTx(
	ctx context.Context,
	scope domain.AuthScope,
	spaceSlug, repoSlug, vcsType, remoteURL, normalizedRemote string,
	spec RepoBindingSpec,
	now time.Time,
) (domain.RepoNodeBinding, VerifyRepoAccessOutcome, error) {
	nodeID := strings.TrimSpace(spec.NodeID)
	if nodeID == "" {
		return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, fmt.Errorf("%w: node_id is required", domain.ErrInvalidInput)
	}
	if err := domain.ValidateRepoMountMode(spec.MountMode); err != nil {
		return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, err
	}
	if err := domain.ValidateRepoVCSType(vcsType); err != nil {
		return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, err
	}
	if spec.MountMode == domain.RepoMountManaged && strings.TrimSpace(vcsType) == string(domain.RepoVCSDirectory) {
		return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, fmt.Errorf("%w: plain directory requires attached mount_mode", domain.ErrInvalidInput)
	}
	access := spec.AccessMode
	if access == "" {
		access = domain.RepoAccessReadWrite
	}
	if err := domain.ValidateRepoAccessMode(access); err != nil {
		return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, err
	}
	localPath := strings.TrimSpace(spec.LocalPath)
	if spec.MountMode == domain.RepoMountAttached && localPath == "" {
		return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, fmt.Errorf("%w: attached binding requires local_path", domain.ErrInvalidInput)
	}
	if spec.MountMode == domain.RepoMountManaged && strings.TrimSpace(remoteURL) == "" {
		return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, fmt.Errorf("%w: managed binding requires remote_url", domain.ErrInvalidInput)
	}
	node, err := s.store.Nodes().GetNode(ctx, scope, nodeID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, fmt.Errorf("%w: unknown node_id %q", domain.ErrInvalidInput, nodeID)
		}
		return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, err
	}
	if spec.AllowPending && (node.State != domain.NodeStateOnline || s.commander == nil) {
		return domain.RepoNodeBinding{
			ID:           domain.NewID(),
			TenantID:     scope.TenantID,
			NodeID:       nodeID,
			MountMode:    spec.MountMode,
			LocalPath:    localPath,
			AccessMode:   access,
			VerifyStatus: domain.RepoVerifyPending,
			LastError:    "node offline at binding time; re-verify when online",
			CreatedAt:    now,
			UpdatedAt:    now,
		}, VerifyRepoAccessOutcome{}, nil
	}
	if node.State != domain.NodeStateOnline || s.commander == nil {
		return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, fmt.Errorf("%w: node %q is %s (pass allow_pending=true to bind while offline)", domain.ErrNodeNotOnline, nodeID, node.State)
	}
	outcome, pErr := s.commander.VerifyRepoAccess(ctx, nodeID, VerifyRepoAccessInput{
		MountMode:        spec.MountMode,
		VCSType:          strings.TrimSpace(vcsType),
		RemoteURL:        remoteURL,
		NormalizedRemote: normalizedRemote,
		LocalPath:        localPath,
		AccessMode:       access,
		TimeoutSeconds:   20,
		TenantID:         scope.TenantID,
		SpaceSlug:        spaceSlug,
		RepoSlug:         repoSlug,
	})
	if pErr != nil {
		if spec.AllowPending {
			return domain.RepoNodeBinding{
				ID:           domain.NewID(),
				TenantID:     scope.TenantID,
				NodeID:       nodeID,
				MountMode:    spec.MountMode,
				LocalPath:    localPath,
				AccessMode:   access,
				VerifyStatus: domain.RepoVerifyPending,
				LastError:    pErr.Error(),
				CreatedAt:    now,
				UpdatedAt:    now,
			}, VerifyRepoAccessOutcome{}, nil
		}
		if errors.Is(pErr, domain.ErrNodeNotOnline) {
			return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, pErr
		}
		return domain.RepoNodeBinding{}, VerifyRepoAccessOutcome{}, fmt.Errorf("%w: %w", domain.ErrInvalidInput, pErr)
	}
	if !outcome.OK {
		code := outcome.ErrorCode
		if code == "" {
			code = string(outcome.VerifyStatus)
		}
		return domain.RepoNodeBinding{}, outcome, fmt.Errorf("%w: verification failed on node %q (%s): %s", domain.ErrInvalidInput, nodeID, code, outcome.Message)
	}
	effectivePath := localPath
	if spec.MountMode == domain.RepoMountAttached && strings.TrimSpace(outcome.CanonicalPath) != "" {
		effectivePath = filepath.Clean(strings.TrimSpace(outcome.CanonicalPath))
	}
	verifiedAt := now
	return domain.RepoNodeBinding{
		ID:                    domain.NewID(),
		TenantID:              scope.TenantID,
		NodeID:                nodeID,
		MountMode:             spec.MountMode,
		LocalPath:             effectivePath,
		AccessMode:            access,
		VerifyStatus:          outcome.VerifyStatus,
		ResolvedDefaultBranch: outcome.ResolvedDefaultBranch,
		LastError:             "",
		VerifiedAt:            &verifiedAt,
		CreatedAt:             now,
		UpdatedAt:             now,
	}, outcome, nil
}

// CreateRepository validates, probes at least one Node binding via real Git transport outside SQLite's write lock,
// persists the logical Repository (or reuses an existing same-Space remote when ReuseIfRemoteExists is true),
// enforces Space boundary locks, and optionally links the Repository to a Project atomically.
func (s *Service) CreateRepository(ctx context.Context, scope domain.AuthScope, in CreateRepositoryInput) (RepositoryMutationResult, error) {
	spaceID := strings.TrimSpace(in.SpaceID)
	if _, err := s.store.Spaces().GetSpace(ctx, scope, spaceID); err != nil {
		return RepositoryMutationResult{}, err
	}
	if err := domain.ValidateRepoVCSType(in.VCSType); err != nil {
		return RepositoryMutationResult{}, err
	}
	requestedVCS := strings.TrimSpace(in.VCSType)
	remoteURL := strings.TrimSpace(in.RemoteURL)
	normRemote, err := domain.NormalizeGitRemote(remoteURL)
	if err != nil {
		return RepositoryMutationResult{}, err
	}
	if requestedVCS == string(domain.RepoVCSDirectory) && remoteURL != "" {
		return RepositoryMutationResult{}, fmt.Errorf("%w: plain directory cannot declare remote_url", domain.ErrInvalidInput)
	}
	if requestedVCS == string(domain.RepoVCSDirectory) && len(in.InitialBindings) > 1 {
		return RepositoryMutationResult{}, singleNodeOnlyErr(requestedVCS, "")
	}
	reuseByRemote := func(targetNorm string) (RepositoryMutationResult, bool, error) {
		if !in.ReuseIfRemoteExists || targetNorm == "" {
			return RepositoryMutationResult{}, false, nil
		}
		existing, found, fErr := s.store.Repositories().FindRepositoryByNormalizedRemote(ctx, scope, spaceID, targetNorm)
		if fErr != nil || !found {
			return RepositoryMutationResult{}, false, fErr
		}
		var allExpanded []domain.TopologyAutoExpansion
		curBindings, lbErr := s.store.Repositories().ListRepoNodeBindings(ctx, scope, existing.ID)
		if lbErr != nil {
			return RepositoryMutationResult{}, false, lbErr
		}
		boundNodes := make(map[string]bool, len(curBindings))
		for _, b := range curBindings {
			boundNodes[b.NodeID] = true
		}
		for _, spec := range in.InitialBindings {
			if boundNodes[strings.TrimSpace(spec.NodeID)] {
				continue
			}
			res, bErr := s.BindRepositoryNode(ctx, scope, existing.ID, spec)
			if bErr != nil {
				return RepositoryMutationResult{}, false, bErr
			}
			allExpanded = append(allExpanded, res.AutoExpanded...)
		}
		if strings.TrimSpace(in.ProjectID) != "" {
			lRes, lErr := s.LinkProjectRepository(ctx, scope, in.ProjectID, LinkProjectRepositoryInput{
				RepositoryID: existing.ID,
				Alias:        in.Alias,
				IsPrimary:    in.IsPrimary,
			})
			if lErr != nil && !errors.Is(lErr, domain.ErrConflict) {
				return RepositoryMutationResult{}, false, lErr
			}
			allExpanded = append(allExpanded, lRes.AutoExpanded...)
		}
		view, gErr := s.GetRepository(ctx, scope, existing.ID)
		if gErr != nil {
			return RepositoryMutationResult{}, false, gErr
		}
		return RepositoryMutationResult{Repository: view, Reused: true, AutoExpanded: nonNilAutoExpansions(allExpanded)}, true, nil
	}
	if reusedRes, didReuse, rErr := reuseByRemote(normRemote); rErr != nil {
		return RepositoryMutationResult{}, rErr
	} else if didReuse {
		return reusedRes, nil
	}
	slug := strings.TrimSpace(in.Slug)
	if err := domain.ValidateEntitySlug(slug, "slug"); err != nil {
		return RepositoryMutationResult{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = slug
	}
	if utf8.RuneCountInString(name) > 120 {
		return RepositoryMutationResult{}, fmt.Errorf("%w: repository name must be at most 120 characters", domain.ErrInvalidInput)
	}
	if len(in.InitialBindings) == 0 {
		return RepositoryMutationResult{}, fmt.Errorf("%w: repository must bind at least one node", domain.ErrInvalidInput)
	}
	// Probe attached bindings before managed ones so auto-detected vcs_type/origin populate before extra managed nodes.
	orderedSpecs := make([]RepoBindingSpec, 0, len(in.InitialBindings))
	for _, spec := range in.InitialBindings {
		if spec.MountMode == domain.RepoMountAttached {
			orderedSpecs = append(orderedSpecs, spec)
		}
	}
	for _, spec := range in.InitialBindings {
		if spec.MountMode != domain.RepoMountAttached {
			orderedSpecs = append(orderedSpecs, spec)
		}
	}
	seenNode := make(map[string]struct{}, len(orderedSpecs))
	now := s.now()
	probed := make([]domain.RepoNodeBinding, 0, len(orderedSpecs))
	resolvedBranch := strings.TrimSpace(in.DefaultBranch)
	resolvedVCS := requestedVCS
	for i, spec := range orderedSpecs {
		nid := strings.TrimSpace(spec.NodeID)
		if _, dup := seenNode[nid]; dup {
			return RepositoryMutationResult{}, fmt.Errorf("%w: duplicate binding for node %q", domain.ErrInvalidInput, nid)
		}
		seenNode[nid] = struct{}{}
		if i > 0 {
			checkVCS := resolvedVCS
			if checkVCS == "" {
				checkVCS = string(domain.RepoVCSGit)
			}
			if !domain.RepoAllowsMultiNode(checkVCS, remoteURL) {
				return RepositoryMutationResult{}, singleNodeOnlyErr(checkVCS, remoteURL)
			}
		}
		probeVCS := resolvedVCS
		if spec.MountMode == domain.RepoMountManaged && probeVCS == "" {
			probeVCS = string(domain.RepoVCSGit)
		}
		b, outcome, pErr := s.probeBindingOutsideTx(ctx, scope, spaceID, slug, probeVCS, remoteURL, normRemote, spec, now)
		if pErr != nil {
			return RepositoryMutationResult{}, pErr
		}
		if resolvedVCS == "" && outcome.VCSType != "" {
			resolvedVCS = outcome.VCSType
		}
		if resolvedVCS == string(domain.RepoVCSGit) && remoteURL == "" && outcome.DetectedRemoteURL != "" {
			if norm, nErr := domain.NormalizeGitRemote(outcome.DetectedRemoteURL); nErr == nil && norm != "" {
				remoteURL = outcome.DetectedRemoteURL
				normRemote = norm
				if i == 0 {
					if reusedRes, didReuse, rErr := reuseByRemote(normRemote); rErr != nil {
						return RepositoryMutationResult{}, rErr
					} else if didReuse {
						return reusedRes, nil
					}
				}
			}
		}
		if resolvedBranch == "" && b.ResolvedDefaultBranch != "" {
			resolvedBranch = b.ResolvedDefaultBranch
		}
		probed = append(probed, b)
	}
	if resolvedVCS == "" {
		resolvedVCS = string(domain.RepoVCSGit)
	}
	if len(probed) > 1 && !domain.RepoAllowsMultiNode(resolvedVCS, remoteURL) {
		return RepositoryMutationResult{}, singleNodeOnlyErr(resolvedVCS, remoteURL)
	}
	if resolvedVCS == string(domain.RepoVCSDirectory) {
		if in.DisallowWritableDirectories {
			for _, b := range probed {
				if b.AccessMode != domain.RepoAccessReadOnly {
					return RepositoryMutationResult{}, fmt.Errorf("%w: writable plain directory mounts require explicit owner registration via Web UI or CLI", domain.ErrForbidden)
				}
			}
		}
		remoteURL = ""
		normRemote = ""
		resolvedBranch = ""
	}

	repoID := domain.NewID()
	var autoExpanded []domain.TopologyAutoExpansion
	err = s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		sp, sErr := tx.Spaces().GetSpace(txCtx, scope, spaceID)
		if sErr != nil {
			return sErr
		}
		for _, b := range probed {
			if b.MountMode == domain.RepoMountAttached {
				if dErr := s.checkDuplicateAttachedPath(txCtx, tx, scope, spaceID, "", b.NodeID, b.LocalPath); dErr != nil {
					return dErr
				}
			}
		}
		before, bErr := s.loadSpaceTopology(txCtx, tx, scope, sp, nil, nil, false)
		if bErr != nil {
			return bErr
		}
		repo := domain.Repository{
			ID:               repoID,
			TenantID:         scope.TenantID,
			SpaceID:          spaceID,
			OwnerUserID:      scope.UserID,
			Slug:             slug,
			Name:             name,
			VCSType:          resolvedVCS,
			RemoteURL:        remoteURL,
			NormalizedRemote: normRemote,
			DefaultBranch:    resolvedBranch,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if cErr := tx.Repositories().CreateRepository(txCtx, scope, repo); cErr != nil {
			return cErr
		}
		for _, b := range probed {
			b.RepositoryID = repoID
			if uErr := tx.Repositories().UpsertRepoNodeBinding(txCtx, scope, b); uErr != nil {
				return uErr
			}
		}
		if pid := strings.TrimSpace(in.ProjectID); pid != "" {
			proj, pErr := tx.Projects().GetProject(txCtx, scope, pid)
			if pErr != nil {
				return pErr
			}
			if proj.SpaceID != spaceID {
				return fmt.Errorf("%w: target project %q belongs to another space", domain.ErrForbidden, pid)
			}
			alias := strings.TrimSpace(in.Alias)
			if alias == "" {
				alias = slug
			}
			if vErr := domain.ValidateEntitySlug(alias, "alias"); vErr != nil {
				return vErr
			}
			if lErr := tx.Projects().LinkProjectRepository(txCtx, scope, domain.ProjectRepositoryLink{
				TenantID:     scope.TenantID,
				ProjectID:    proj.ID,
				RepositoryID: repoID,
				Alias:        alias,
				IsPrimary:    in.IsPrimary,
				CreatedAt:    now,
			}); lErr != nil {
				return lErr
			}
		}
		after, aErr := s.loadSpaceTopology(txCtx, tx, scope, sp, before.allNodeIDs, before.spaceExplicit, true)
		if aErr != nil {
			return aErr
		}
		if lErr := domain.CheckSpaceBoundaryLock(after.resolution); lErr != nil {
			return lErr
		}
		autoExpanded = domain.ComputeTopologyAutoExpansions(before.resolution, after.resolution)
		if evErr := appendSpaceAuditEvent(txCtx, tx, scope, spaceID, "decision.repository.created",
			fmt.Sprintf("repository %q registered in space %q with %d node binding(s)", slug, spaceID, len(probed)),
			map[string]any{"repository_id": repoID, "slug": slug, "normalized_remote": normRemote, "binding_count": len(probed)}, now); evErr != nil {
			return evErr
		}
		return s.emitAutoExpandedAudit(txCtx, tx, scope, spaceID, autoExpanded, now)
	})
	if err != nil {
		return RepositoryMutationResult{}, err
	}
	view, err := s.GetRepository(ctx, scope, repoID)
	if err != nil {
		return RepositoryMutationResult{}, err
	}
	s.ScheduleRepositoryProfile(scope, repoID)
	return RepositoryMutationResult{Repository: view, AutoExpanded: nonNilAutoExpansions(autoExpanded)}, nil
}

// BindRepositoryNode verifies and adds/updates a per-Node binding for an existing Repository.
func (s *Service) BindRepositoryNode(ctx context.Context, scope domain.AuthScope, repositoryID string, spec RepoBindingSpec) (RepositoryMutationResult, error) {
	repo, err := s.store.Repositories().GetRepository(ctx, scope, strings.TrimSpace(repositoryID))
	if err != nil {
		return RepositoryMutationResult{}, err
	}
	existingBindings, err := s.store.Repositories().ListRepoNodeBindings(ctx, scope, repo.ID)
	if err != nil {
		return RepositoryMutationResult{}, err
	}
	targetNode := strings.TrimSpace(spec.NodeID)
	updatingExisting := false
	for _, eb := range existingBindings {
		if eb.NodeID == targetNode {
			updatingExisting = true
			break
		}
	}
	if !updatingExisting && len(existingBindings) >= 1 && !domain.RepoAllowsMultiNode(repo.VCSType, repo.RemoteURL) {
		return RepositoryMutationResult{}, singleNodeOnlyErr(repo.VCSType, repo.RemoteURL)
	}
	now := s.now()
	binding, _, err := s.probeBindingOutsideTx(ctx, scope, repo.SpaceID, repo.Slug, repo.VCSType, repo.RemoteURL, repo.NormalizedRemote, spec, now)
	if err != nil {
		return RepositoryMutationResult{}, err
	}
	binding.RepositoryID = repo.ID
	var autoExpanded []domain.TopologyAutoExpansion
	err = s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		sp, sErr := tx.Spaces().GetSpace(txCtx, scope, repo.SpaceID)
		if sErr != nil {
			return sErr
		}
		curBindings, cbErr := tx.Repositories().ListRepoNodeBindings(txCtx, scope, repo.ID)
		if cbErr != nil {
			return cbErr
		}
		existsNow := false
		for _, cb := range curBindings {
			if cb.NodeID == binding.NodeID {
				existsNow = true
				break
			}
		}
		if !existsNow && len(curBindings) >= 1 && !domain.RepoAllowsMultiNode(repo.VCSType, repo.RemoteURL) {
			return singleNodeOnlyErr(repo.VCSType, repo.RemoteURL)
		}
		if binding.MountMode == domain.RepoMountAttached {
			if dErr := s.checkDuplicateAttachedPath(txCtx, tx, scope, repo.SpaceID, repo.ID, binding.NodeID, binding.LocalPath); dErr != nil {
				return dErr
			}
		}
		before, bErr := s.loadSpaceTopology(txCtx, tx, scope, sp, nil, nil, false)
		if bErr != nil {
			return bErr
		}
		if uErr := tx.Repositories().UpsertRepoNodeBinding(txCtx, scope, binding); uErr != nil {
			return uErr
		}
		if repo.DefaultBranch == "" && binding.ResolvedDefaultBranch != "" {
			repo.DefaultBranch = binding.ResolvedDefaultBranch
			repo.UpdatedAt = now
			if uErr := tx.Repositories().UpdateRepository(txCtx, scope, repo); uErr != nil {
				return uErr
			}
		}
		after, aErr := s.loadSpaceTopology(txCtx, tx, scope, sp, before.allNodeIDs, before.spaceExplicit, true)
		if aErr != nil {
			return aErr
		}
		if lErr := domain.CheckSpaceBoundaryLock(after.resolution); lErr != nil {
			return lErr
		}
		autoExpanded = domain.ComputeTopologyAutoExpansions(before.resolution, after.resolution)
		if evErr := appendSpaceAuditEvent(txCtx, tx, scope, repo.SpaceID, "decision.repository.node_bound",
			fmt.Sprintf("repository %q bound to node %q (%s, status=%s)", repo.Slug, binding.NodeID, binding.MountMode, binding.VerifyStatus),
			map[string]any{
				"repository_id": repo.ID,
				"node_id":       binding.NodeID,
				"mount_mode":    binding.MountMode,
				"verify_status": binding.VerifyStatus,
			}, now); evErr != nil {
			return evErr
		}
		return s.emitAutoExpandedAudit(txCtx, tx, scope, repo.SpaceID, autoExpanded, now)
	})
	if err != nil {
		return RepositoryMutationResult{}, err
	}
	view, err := s.GetRepository(ctx, scope, repo.ID)
	if err != nil {
		return RepositoryMutationResult{}, err
	}
	s.ScheduleRepositoryProfile(scope, repo.ID)
	return RepositoryMutationResult{Repository: view, AutoExpanded: nonNilAutoExpansions(autoExpanded)}, nil
}

// VerifyRepositoryNodeBinding re-runs the live Git access probe for an existing binding and persists the result snapshot.
func (s *Service) VerifyRepositoryNodeBinding(ctx context.Context, scope domain.AuthScope, repositoryID, nodeID string) (domain.RepoNodeBinding, error) {
	repo, err := s.store.Repositories().GetRepository(ctx, scope, strings.TrimSpace(repositoryID))
	if err != nil {
		return domain.RepoNodeBinding{}, err
	}
	cur, ok, err := s.store.Repositories().GetRepoNodeBinding(ctx, scope, repo.ID, strings.TrimSpace(nodeID))
	if err != nil {
		return domain.RepoNodeBinding{}, err
	}
	if !ok {
		return domain.RepoNodeBinding{}, domain.ErrNotFound
	}
	if s.commander == nil {
		return domain.RepoNodeBinding{}, fmt.Errorf("%w: node commander unavailable", domain.ErrNodeNotOnline)
	}
	probeVCS := repo.VCSType
	if cur.MountMode == domain.RepoMountAttached && !domain.RepoAllowsMultiNode(repo.VCSType, repo.RemoteURL) {
		probeVCS = "" // allow seamless in-place upgrade after git init or adding SSH/HTTPS origin
	}
	now := s.now()
	outcome, pErr := s.commander.VerifyRepoAccess(ctx, cur.NodeID, VerifyRepoAccessInput{
		MountMode:        cur.MountMode,
		VCSType:          probeVCS,
		RemoteURL:        repo.RemoteURL,
		NormalizedRemote: repo.NormalizedRemote,
		LocalPath:        cur.LocalPath,
		AccessMode:       cur.AccessMode,
		TimeoutSeconds:   20,
		TenantID:         scope.TenantID,
		SpaceSlug:        repo.SpaceID,
		RepoSlug:         repo.Slug,
	})
	if pErr != nil {
		if errors.Is(pErr, domain.ErrNodeNotOnline) {
			return domain.RepoNodeBinding{}, pErr
		}
		cur.VerifyStatus = domain.RepoVerifyFailed
		cur.LastError = pErr.Error()
		cur.UpdatedAt = now
	} else {
		cur.VerifyStatus = outcome.VerifyStatus
		if cur.VerifyStatus == "" {
			if outcome.OK {
				cur.VerifyStatus = domain.RepoVerifyOKRW
			} else {
				cur.VerifyStatus = domain.RepoVerifyFailed
			}
		}
		if outcome.ResolvedDefaultBranch != "" {
			cur.ResolvedDefaultBranch = outcome.ResolvedDefaultBranch
		}
		if cur.MountMode == domain.RepoMountAttached && strings.TrimSpace(outcome.CanonicalPath) != "" {
			cur.LocalPath = filepath.Clean(strings.TrimSpace(outcome.CanonicalPath))
		}
		cur.LastError = outcome.Message
		verifiedAt := now
		cur.VerifiedAt = &verifiedAt
		cur.UpdatedAt = now
	}
	if err := s.store.Repositories().UpsertRepoNodeBinding(ctx, scope, cur); err != nil {
		return domain.RepoNodeBinding{}, err
	}
	repoChanged := false
	if pErr == nil && outcome.OK && cur.MountMode == domain.RepoMountAttached && outcome.VCSType == string(domain.RepoVCSGit) {
		if repo.VCSType != string(domain.RepoVCSGit) {
			repo.VCSType = string(domain.RepoVCSGit)
			repoChanged = true
		}
		if !domain.IsShareableGitRemote(repo.RemoteURL) && outcome.DetectedRemoteURL != "" {
			if norm, nErr := domain.NormalizeGitRemote(outcome.DetectedRemoteURL); nErr == nil && norm != "" {
				existing, found, fErr := s.store.Repositories().FindRepositoryByNormalizedRemote(ctx, scope, repo.SpaceID, norm)
				if fErr != nil {
					return cur, fErr
				}
				if found && existing.ID != repo.ID {
					return cur, fmt.Errorf("%w: detected remote %q is already registered as %q in this space", domain.ErrConflict, norm, existing.Slug)
				}
				repo.RemoteURL = outcome.DetectedRemoteURL
				repo.NormalizedRemote = norm
				repoChanged = true
			}
		}
	}
	if repo.DefaultBranch == "" && cur.ResolvedDefaultBranch != "" {
		repo.DefaultBranch = cur.ResolvedDefaultBranch
		repoChanged = true
	}
	if repoChanged {
		repo.UpdatedAt = now
		if uErr := s.store.Repositories().UpdateRepository(ctx, scope, repo); uErr != nil {
			obs.Logger(ctx).Warn("update repository metadata after verify failed", "repo_id", repo.ID, "err", uErr)
		}
	}
	if pErr == nil && outcome.OK {
		s.ScheduleRepositoryProfile(scope, repo.ID)
	}
	return cur, nil
}

// UnbindRepositoryNode removes a single Node binding while guaranteeing at least one binding remains.
func (s *Service) UnbindRepositoryNode(ctx context.Context, scope domain.AuthScope, repositoryID, nodeID string, cleanupManaged bool) (UnbindRepositoryNodeResult, error) {
	cleanRepo := strings.TrimSpace(repositoryID)
	cleanNode := strings.TrimSpace(nodeID)
	now := s.now()
	var (
		repo    domain.Repository
		removed domain.RepoNodeBinding
	)
	err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		var rErr error
		repo, rErr = tx.Repositories().GetRepository(txCtx, scope, cleanRepo)
		if rErr != nil {
			return rErr
		}
		bindings, lErr := tx.Repositories().ListRepoNodeBindings(txCtx, scope, repo.ID)
		if lErr != nil {
			return lErr
		}
		found := false
		for _, b := range bindings {
			if b.NodeID == cleanNode {
				removed = b
				found = true
				break
			}
		}
		if !found {
			return domain.ErrNotFound
		}
		if len(bindings) <= 1 {
			return fmt.Errorf("%w: repository %q must keep at least one node binding; delete the repository instead", domain.ErrConflict, repo.Slug)
		}
		if dErr := tx.Repositories().DeleteRepoNodeBinding(txCtx, scope, repo.ID, cleanNode); dErr != nil {
			return dErr
		}
		return appendSpaceAuditEvent(txCtx, tx, scope, repo.SpaceID, "decision.repository.node_unbound",
			fmt.Sprintf("repository %q unbound from node %q", repo.Slug, cleanNode),
			map[string]any{"repository_id": repo.ID, "node_id": cleanNode, "cleanup_managed": cleanupManaged}, now)
	})
	if err != nil {
		return UnbindRepositoryNodeResult{}, err
	}
	out := UnbindRepositoryNodeResult{}
	if cleanupManaged && removed.MountMode == domain.RepoMountManaged && s.commander != nil {
		rel := path.Join("repos", scope.TenantID, repo.SpaceID, repo.Slug+".git")
		cRes, cErr := s.commander.CleanupWorkspace(ctx, cleanNode, CleanupWorkspaceInput{
			Kind:          "repo_mirror",
			TargetRelPath: rel,
		})
		if cErr != nil {
			obs.Logger(ctx).Warn("cleanup managed repo mirror failed after unbind", "repo_id", repo.ID, "node_id", cleanNode, "err", cErr)
			out.CleanupWarning = cErr.Error()
		} else {
			out.CleanupOutcome = &cRes
		}
	}
	view, err := s.GetRepository(ctx, scope, repo.ID)
	if err != nil {
		return UnbindRepositoryNodeResult{}, err
	}
	out.Repository = view
	return out, nil
}

// DeleteRepository removes a logical Repository once unlinked from all Projects.
func (s *Service) DeleteRepository(ctx context.Context, scope domain.AuthScope, id string, cleanupManaged bool) error {
	cleanID := strings.TrimSpace(id)
	now := s.now()
	var (
		repo     domain.Repository
		bindings []domain.RepoNodeBinding
	)
	err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		var rErr error
		repo, rErr = tx.Repositories().GetRepository(txCtx, scope, cleanID)
		if rErr != nil {
			return rErr
		}
		cnt, cErr := tx.Projects().CountProjectsForRepository(txCtx, scope, repo.ID)
		if cErr != nil {
			return cErr
		}
		if cnt > 0 {
			return fmt.Errorf("%w: repository %q is still linked to %d project(s); unlink it first", domain.ErrConflict, repo.Slug, cnt)
		}
		var lbErr error
		bindings, lbErr = tx.Repositories().ListRepoNodeBindings(txCtx, scope, repo.ID)
		if lbErr != nil {
			return lbErr
		}
		if dErr := tx.Repositories().DeleteRepository(txCtx, scope, repo.ID); dErr != nil {
			return dErr
		}
		return appendSpaceAuditEvent(txCtx, tx, scope, repo.SpaceID, "decision.repository.deleted",
			fmt.Sprintf("repository %q deleted", repo.Slug),
			map[string]any{"repository_id": repo.ID, "slug": repo.Slug}, now)
	})
	if err != nil {
		return err
	}
	if cleanupManaged && s.commander != nil {
		rel := path.Join("repos", scope.TenantID, repo.SpaceID, repo.Slug+".git")
		for _, b := range bindings {
			if b.MountMode != domain.RepoMountManaged {
				continue
			}
			if _, cErr := s.commander.CleanupWorkspace(ctx, b.NodeID, CleanupWorkspaceInput{
				Kind:          "repo_mirror",
				TargetRelPath: rel,
			}); cErr != nil {
				obs.Logger(ctx).Warn("best-effort mirror cleanup failed on repository delete", "repo_id", repo.ID, "node_id", b.NodeID, "err", cErr)
			}
		}
	}
	return nil
}

func nonNilAutoExpansions(in []domain.TopologyAutoExpansion) []domain.TopologyAutoExpansion {
	if in == nil {
		return []domain.TopologyAutoExpansion{}
	}
	return slices.Clone(in)
}
