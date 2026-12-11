package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

type topologySchedulePlan struct {
	spaceSlug      string
	projectSlug    string
	repoAccessMode domain.RepoAccessMode
	req            ScheduleRequest
	snap           *spaceTopologySnapshot
	repoIDs        []string
	projectID      string
}

type topologyScheduleInput struct {
	SpaceID            string
	ProjectID          string
	RepoIDs            []string
	RepoAccessMode     domain.RepoAccessMode
	ReadOnly           bool
	HasLegacyRepoDir   bool
	HarnessInstanceID  string
	Selector           domain.NodeSelector
	ExplicitNodeID     string
	PreferredNodeID    string
	AgentDefaultNodeID string
	WarmSessionNodeID  string
	Now                time.Time
}

func (s *Service) prepareTopologySchedule(ctx context.Context, scope domain.AuthScope, nodes []domain.Node, in topologyScheduleInput) (topologySchedulePlan, error) {
	accessMode := in.RepoAccessMode
	if accessMode == "" {
		if in.ReadOnly {
			accessMode = domain.RepoAccessReadOnly
		} else {
			accessMode = domain.RepoAccessReadWrite
		}
	}
	if err := domain.ValidateRepoAccessMode(accessMode); err != nil {
		return topologySchedulePlan{}, err
	}
	cleanSpace := strings.TrimSpace(in.SpaceID)
	cleanProject := strings.TrimSpace(in.ProjectID)
	cleanRepos := dedupNonEmpty(in.RepoIDs)

	req := ScheduleRequest{
		HarnessInstanceID:  in.HarnessInstanceID,
		Selector:           cloneNodeSelector(in.Selector),
		ExplicitNodeID:     strings.TrimSpace(in.ExplicitNodeID),
		PreferredNodeID:    strings.TrimSpace(in.PreferredNodeID),
		AgentDefaultNodeID: strings.TrimSpace(in.AgentDefaultNodeID),
		WarmSessionNodeID:  strings.TrimSpace(in.WarmSessionNodeID),
		RequiresRepoDisk:   in.HasLegacyRepoDir || len(cleanRepos) > 0,
		Now:                in.Now,
	}
	plan := topologySchedulePlan{
		spaceSlug:      cleanSpace,
		repoAccessMode: accessMode,
		req:            req,
		repoIDs:        cleanRepos,
		projectID:      cleanProject,
	}
	if cleanSpace == "" {
		if cleanProject != "" || len(cleanRepos) > 0 {
			return topologySchedulePlan{}, fmt.Errorf("%w: space_id is required when project_id or repo_ids are specified", domain.ErrInvalidInput)
		}
		return plan, nil
	}
	sp, err := s.store.Spaces().GetSpace(ctx, scope, cleanSpace)
	if err != nil {
		// Permit legacy synthetic tests that create Matters in unseeded spaces only when no Project/Repo is referenced.
		if errors.Is(err, domain.ErrNotFound) && cleanProject == "" && len(cleanRepos) == 0 {
			return plan, nil
		}
		return topologySchedulePlan{}, err
	}
	allNodeIDs := make([]string, 0, len(nodes))
	for _, n := range nodes {
		allNodeIDs = append(allNodeIDs, n.ID)
	}
	slices.Sort(allNodeIDs)
	snap, err := s.loadSpaceTopology(ctx, s.store, scope, sp, allNodeIDs, nil, false)
	if err != nil {
		return topologySchedulePlan{}, err
	}
	plan.snap = &snap
	plan.req.SpaceDefaultNodeID = strings.TrimSpace(sp.DefaultNodeID)
	plan.req.EnforceSpaceNodes = true
	plan.req.SpaceEffectiveNodes = snap.resolution.Space.EffectiveNodeIDs

	var projRequires map[string]string
	if cleanProject != "" {
		var proj domain.Project
		found := false
		for _, p := range snap.projects {
			if p.ID == cleanProject {
				proj = p
				found = true
				break
			}
		}
		if !found {
			return topologySchedulePlan{}, fmt.Errorf("%w: project %q not found in space %q", domain.ErrNotFound, cleanProject, cleanSpace)
		}
		plan.projectSlug = proj.Slug
		projRequires = proj.DefaultRequires
		resolvedProj := snap.resolution.Projects[proj.ID]
		plan.req.EnforceProjectNodes = true
		plan.req.ProjectEffectiveNodes = resolvedProj.EffectiveNodeIDs
		plan.req.ProjectMinNodeIDs = resolvedProj.MinNodeIDs
	}

	mergedReq, err := MergeRequiredLabels(sp.DefaultRequires, projRequires, in.Selector.Requires)
	if err != nil {
		return topologySchedulePlan{}, err
	}
	plan.req.Selector.Requires = mergedReq

	if len(cleanRepos) > 0 {
		repoByID := make(map[string]domain.Repository, len(snap.repos))
		for _, r := range snap.repos {
			repoByID[r.ID] = r
		}
		reqs := make([]RepoScheduleRequirement, 0, len(cleanRepos))
		for _, rid := range cleanRepos {
			r, ok := repoByID[rid]
			if !ok {
				return topologySchedulePlan{}, fmt.Errorf("%w: repository %q not found in space %q", domain.ErrNotFound, rid, cleanSpace)
			}
			bMap := make(map[string]domain.RepoNodeBinding, len(snap.repoBindings[rid]))
			for _, b := range snap.repoBindings[rid] {
				bMap[b.NodeID] = b
			}
			reqs = append(reqs, RepoScheduleRequirement{
				RepositoryID: r.ID,
				Slug:         r.Slug,
				CacheKey:     domain.RepoCacheKey(sp.ID, r.Slug),
				AccessMode:   accessMode,
				Bindings:     bMap,
			})
		}
		if err := CheckDisjointRepoNodes(reqs); err != nil {
			return topologySchedulePlan{}, err
		}
		plan.req.RequiredRepos = reqs
	}
	return plan, nil
}

func (p topologySchedulePlan) resolveRunMounts(chosenNodeID, baseRef string) ([]domain.MountedRepoSpec, []domain.RemoteRepoHint) {
	if p.snap == nil || len(p.repoIDs) == 0 {
		return nil, nil
	}
	aliasByRepo := make(map[string]string)
	var projectLinks []domain.ProjectRepositoryLink
	if p.projectID != "" {
		projectLinks = p.snap.projLinks[p.projectID]
		for _, l := range projectLinks {
			aliasByRepo[l.RepositoryID] = l.Alias
		}
	}
	repoByID := make(map[string]domain.Repository, len(p.snap.repos))
	for _, r := range p.snap.repos {
		repoByID[r.ID] = r
	}
	mountedSet := make(map[string]bool, len(p.repoIDs))
	mounts := make([]domain.MountedRepoSpec, 0, len(p.repoIDs))
	for _, rid := range p.repoIDs {
		r, ok := repoByID[rid]
		if !ok {
			continue
		}
		var chosenBinding *domain.RepoNodeBinding
		for i := range p.snap.repoBindings[rid] {
			if p.snap.repoBindings[rid][i].NodeID == chosenNodeID {
				chosenBinding = &p.snap.repoBindings[rid][i]
				break
			}
		}
		if chosenBinding == nil {
			continue
		}
		alias := aliasByRepo[rid]
		if alias == "" {
			alias = r.Slug
		}
		defBranch := r.DefaultBranch
		if defBranch == "" {
			defBranch = chosenBinding.ResolvedDefaultBranch
		}
		mountedSet[rid] = true
		mounts = append(mounts, domain.MountedRepoSpec{
			RepositoryID:  r.ID,
			Slug:          r.Slug,
			Alias:         alias,
			VCSType:       r.VCSType,
			MountMode:     chosenBinding.MountMode,
			RemoteURL:     r.RemoteURL,
			LocalPath:     chosenBinding.LocalPath,
			DefaultBranch: defBranch,
			BaseRef:       baseRef,
		})
	}
	var remotes []domain.RemoteRepoHint
	for _, l := range projectLinks {
		if mountedSet[l.RepositoryID] {
			continue
		}
		var hosts []string
		for _, b := range p.snap.repoBindings[l.RepositoryID] {
			if domain.RepoVerifyAllowsAccess(b.VerifyStatus, domain.RepoAccessReadOnly) {
				hosts = append(hosts, b.NodeID)
			}
		}
		if len(hosts) == 0 {
			for _, b := range p.snap.repoBindings[l.RepositoryID] {
				hosts = append(hosts, b.NodeID)
			}
		}
		slices.Sort(hosts)
		remotes = append(remotes, domain.RemoteRepoHint{
			RepositoryID: l.RepositoryID,
			Alias:        l.Alias,
			HostNodeIDs:  hosts,
		})
	}
	return mounts, remotes
}

func (s *Service) checkDelegationDepth(ctx context.Context, scope domain.AuthScope, spaceID, parentMatterID string) error {
	curID := strings.TrimSpace(parentMatterID)
	if curID == "" {
		return nil
	}
	visited := make(map[string]bool, domain.MaxDelegationDepth+2)
	depth := 0
	for curID != "" {
		if visited[curID] {
			return fmt.Errorf("%w: delegation hierarchy cycle detected at matter %q", domain.ErrForbidden, curID)
		}
		visited[curID] = true
		m, err := s.store.Matters().GetMatter(ctx, scope, curID)
		if err != nil {
			return err
		}
		if depth == 0 && spaceID != "" && m.SpaceID != spaceID {
			return fmt.Errorf("%w: cross-space matter delegation denied (%q -> %q)", domain.ErrForbidden, m.SpaceID, spaceID)
		}
		depth++
		if depth > domain.MaxDelegationDepth {
			return fmt.Errorf("%w: async delegation depth exceeds maximum of %d", domain.ErrForbidden, domain.MaxDelegationDepth)
		}
		curID = strings.TrimSpace(m.ParentMatterID)
	}
	return nil
}

func cloneNodeSelector(sel domain.NodeSelector) domain.NodeSelector {
	return domain.NodeSelector{
		Requires: maps.Clone(sel.Requires),
		Prefers:  maps.Clone(sel.Prefers),
	}
}

func dedupNonEmpty(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
