package engine

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	// DefaultRepoProfileInterval is the periodic background git-fetch & profiling cadence (6 hours).
	DefaultRepoProfileInterval = 6 * time.Hour

	repoProfileCooldown       = 10 * time.Minute
	repoProfileAsyncTimeout   = 45 * time.Second
	repoProfileNodeTimeoutSec = 30
	repoProfileLLMTimeout     = 12 * time.Second
	repoProfileBaseBackoff    = 15 * time.Minute
	repoProfileMaxBackoff     = 6 * time.Hour

	autoFactsStartFence   = "<!-- alex:auto-facts:start -->"
	autoFactsEndFence     = "<!-- alex:auto-facts:end -->"
	autoSummaryStartFence = "<!-- alex:auto-summary:start -->"
	autoSummaryEndFence   = "<!-- alex:auto-summary:end -->"
	defaultManualSection  = "## 人工备注与隐性约定\n\n_在此补充模块职责、发布约束或隐性依赖；自动刷新不会覆盖本节内容。_"
)

// RefreshRepositoryProfileOptions controls a single repository/directory profile refresh.
type RefreshRepositoryProfileOptions struct {
	Force       bool // bypass 10m cooldown and revision-unchanged short-circuit
	FetchRemote bool // run non-interactive git fetch --prune before profiling
}

// RefreshRepositoryProfileResult summarizes the outcome of profiling one repository/directory.
type RefreshRepositoryProfileResult struct {
	RepositoryID string    `json:"repository_id"`
	Slug         string    `json:"slug"`
	NodeID       string    `json:"node_id,omitempty"`
	ProfilePath  string    `json:"profile_path,omitempty"`
	Revision     string    `json:"revision,omitempty"`
	Tags         []string  `json:"tags,omitempty"`
	Summary      string    `json:"summary,omitempty"`
	Skipped      bool      `json:"skipped,omitempty"`
	SkipReason   string    `json:"skip_reason,omitempty"`
	Unchanged    bool      `json:"unchanged,omitempty"`
	Fetched      bool      `json:"fetched,omitempty"`
	UsedLLM      bool      `json:"used_llm,omitempty"`
	Relations    int       `json:"relations"`
	Error        string    `json:"error,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ProjectMetaQuery filters the fast read-only project/repository metadata lookup.
type ProjectMetaQuery struct {
	SpaceID   string
	ProjectID string
	RepoID    string
}

// ProjectMetaRepoItem summarizes one profiled repository for zero-shell Agent consumption.
type ProjectMetaRepoItem struct {
	RepositoryID     string                 `json:"repository_id"`
	Slug             string                 `json:"slug"`
	Name             string                 `json:"name"`
	Alias            string                 `json:"alias,omitempty"`
	VCSType          string                 `json:"vcs_type"`
	DefaultBranch    string                 `json:"default_branch,omitempty"`
	RemoteURL        string                 `json:"remote_url,omitempty"`
	ProfilePath      string                 `json:"profile_path,omitempty"`
	ProfileRevision  string                 `json:"profile_revision,omitempty"`
	ProfileNodeID    string                 `json:"profile_node_id,omitempty"`
	ProfileSummary   string                 `json:"profile_summary,omitempty"`
	Tags             []string               `json:"tags,omitempty"`
	LastFetchedAt    *time.Time             `json:"last_fetched_at,omitempty"`
	LastProfiledAt   *time.Time             `json:"last_profiled_at,omitempty"`
	LastProfileError string                 `json:"last_profile_error,omitempty"`
	DirectRelations  []domain.BrainRelation `json:"direct_relations,omitempty"`
}

// ProjectMetaProjectItem summarizes one Project and its linked repositories.
type ProjectMetaProjectItem struct {
	ProjectID   string                `json:"project_id"`
	Slug        string                `json:"slug"`
	Name        string                `json:"name"`
	Description string                `json:"description,omitempty"`
	Status      domain.ProjectStatus  `json:"status"`
	ProfilePath string                `json:"profile_path,omitempty"`
	Repos       []ProjectMetaRepoItem `json:"repos,omitempty"`
}

// ProjectMetaResult is returned by Engine.GetProjectMeta and MCP alex_get_project_meta.
type ProjectMetaResult struct {
	SpaceID      string                   `json:"space_id"`
	Projects     []ProjectMetaProjectItem `json:"projects"`
	UnlinkedRepo []ProjectMetaRepoItem    `json:"unlinked_repos,omitempty"`
}

// ScheduleRepositoryProfile asynchronously triggers a single-repo profile build (deduplicated per repo ID).
func (s *Service) ScheduleRepositoryProfile(scope domain.AuthScope, repositoryID string) {
	cleanID := strings.TrimSpace(repositoryID)
	if cleanID == "" || s.brain == nil || s.commander == nil {
		return
	}
	bgCtx := s.bgCtx
	if bgCtx == nil || bgCtx.Err() != nil {
		return
	}
	if !s.tryAcquireProfileInFlight(cleanID) {
		return
	}
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		defer s.releaseProfileInFlight(cleanID)
		pCtx, cancel := context.WithTimeout(bgCtx, repoProfileAsyncTimeout)
		defer cancel()
		if _, err := s.refreshRepositoryProfileUnlocked(pCtx, scope, cleanID, RefreshRepositoryProfileOptions{
			Force:       false,
			FetchRemote: true,
		}); err != nil {
			obs.Logger(pCtx).Warn("async repository profile failed", "repository_id", cleanID, "err", err)
		}
	}()
}

// RefreshRepositoryProfile runs source profiling for one repository (single-node dedup, cooldown, SHA gating).
func (s *Service) RefreshRepositoryProfile(ctx context.Context, scope domain.AuthScope, repositoryID string, opts RefreshRepositoryProfileOptions) (RefreshRepositoryProfileResult, error) {
	cleanID := strings.TrimSpace(repositoryID)
	if cleanID == "" {
		return RefreshRepositoryProfileResult{}, fmt.Errorf("%w: repository_id is required", domain.ErrInvalidInput)
	}
	if !s.tryAcquireProfileInFlight(cleanID) {
		return RefreshRepositoryProfileResult{
			RepositoryID: cleanID,
			Skipped:      true,
			SkipReason:   "in_flight",
			UpdatedAt:    s.now(),
		}, nil
	}
	defer s.releaseProfileInFlight(cleanID)
	return s.refreshRepositoryProfileUnlocked(ctx, scope, cleanID, opts)
}

// SweepRepositoryProfiles iterates over all auto-fetch-enabled repositories and refreshes stale profiles.
func (s *Service) SweepRepositoryProfiles(ctx context.Context, scope domain.AuthScope) (refreshed, skipped, failed int) {
	if s.store == nil || s.brain == nil || s.commander == nil {
		return 0, 0, 0
	}
	repos, err := s.store.Repositories().ListAllRepositories(ctx, scope)
	if err != nil {
		obs.Logger(ctx).Warn("sweep repository profiles list failed", "err", err)
		return 0, 0, 0
	}
	now := s.now()
	for _, repo := range repos {
		if ctx.Err() != nil {
			break
		}
		if !repo.AutoFetchEnabled {
			skipped++
			continue
		}
		if s.isRepoProfileBackedOff(repo.ID, now) {
			skipped++
			continue
		}
		res, rErr := s.RefreshRepositoryProfile(ctx, scope, repo.ID, RefreshRepositoryProfileOptions{
			Force:       false,
			FetchRemote: true,
		})
		if rErr != nil {
			failed++
			obs.Logger(ctx).Warn("periodic repository profile failed", "repository_id", repo.ID, "slug", repo.Slug, "err", rErr)
			continue
		}
		if res.Skipped {
			skipped++
		} else {
			refreshed++
		}
	}
	return refreshed, skipped, failed
}

func (s *Service) refreshRepositoryProfileUnlocked(
	ctx context.Context,
	scope domain.AuthScope,
	repositoryID string,
	opts RefreshRepositoryProfileOptions,
) (RefreshRepositoryProfileResult, error) {
	now := s.now()
	if s.store == nil || s.brain == nil {
		return RefreshRepositoryProfileResult{}, errors.New("repository profiler requires store and brain")
	}
	if s.commander == nil {
		return RefreshRepositoryProfileResult{}, fmt.Errorf("%w: node commander unavailable", domain.ErrNodeNotOnline)
	}
	repo, err := s.store.Repositories().GetRepository(ctx, scope, repositoryID)
	if err != nil {
		return RefreshRepositoryProfileResult{}, err
	}
	if !opts.Force && repo.LastProfiledAt != nil && now.Sub(*repo.LastProfiledAt) < repoProfileCooldown && repo.LastProfileError == "" {
		return RefreshRepositoryProfileResult{
			RepositoryID: repo.ID,
			Slug:         repo.Slug,
			NodeID:       repo.ProfileNodeID,
			ProfilePath:  repo.ProfilePath,
			Revision:     repo.ProfileRevision,
			Tags:         repo.ProfileTags,
			Summary:      repo.ProfileSummary,
			Skipped:      true,
			SkipReason:   "cooldown",
			UpdatedAt:    now,
		}, nil
	}

	binding, pickErr := s.pickBestProfileBinding(ctx, scope, repo.ID)
	if pickErr != nil {
		s.recordRepoProfileFailure(ctx, scope, repo.ID, pickErr.Error(), now)
		return RefreshRepositoryProfileResult{
			RepositoryID: repo.ID,
			Slug:         repo.Slug,
			Error:        pickErr.Error(),
			UpdatedAt:    now,
		}, pickErr
	}

	knownRev := repo.ProfileRevision
	if opts.Force || repo.ProfilePath == "" {
		knownRev = ""
	}
	defaultBranch := repo.DefaultBranch
	if defaultBranch == "" {
		defaultBranch = binding.ResolvedDefaultBranch
	}
	fetchRemote := opts.FetchRemote && repo.VCSType != string(domain.RepoVCSDirectory)

	snap, callErr := s.commander.ProfileRepository(ctx, binding.NodeID, ProfileRepositoryInput{
		MountMode:      binding.MountMode,
		VCSType:        repo.VCSType,
		RemoteURL:      repo.RemoteURL,
		LocalPath:      binding.LocalPath,
		DefaultBranch:  defaultBranch,
		TenantID:       scope.TenantID,
		SpaceSlug:      repo.SpaceID,
		RepoSlug:       repo.Slug,
		FetchRemote:    fetchRemote,
		KnownRevision:  knownRev,
		TimeoutSeconds: repoProfileNodeTimeoutSec,
	})
	if callErr != nil {
		s.recordRepoProfileFailure(ctx, scope, repo.ID, callErr.Error(), now)
		return RefreshRepositoryProfileResult{
			RepositoryID: repo.ID,
			Slug:         repo.Slug,
			NodeID:       binding.NodeID,
			Error:        callErr.Error(),
			UpdatedAt:    now,
		}, callErr
	}
	if !snap.OK {
		msg := strings.TrimSpace(snap.Message)
		if msg == "" {
			msg = snap.ErrorCode
		}
		if msg == "" {
			msg = "node profile_repository failed"
		}
		s.recordRepoProfileFailure(ctx, scope, repo.ID, msg, now)
		return RefreshRepositoryProfileResult{
			RepositoryID: repo.ID,
			Slug:         repo.Slug,
			NodeID:       binding.NodeID,
			Error:        msg,
			UpdatedAt:    now,
		}, errors.New(msg)
	}

	// SHA / hash unchanged -> update fetch/profile timestamps and skip Brain rewrite + LLM call!
	if snap.Unchanged && repo.ProfilePath != "" {
		s.clearRepoProfileFailure(repo.ID)
		errText := strings.TrimSpace(snap.FetchError)
		upd := domain.RepoProfileUpdate{
			ProfileNodeID:    &binding.NodeID,
			LastProfiledAt:   &now,
			LastProfileError: &errText,
			UpdatedAt:        now,
		}
		if snap.Fetched {
			upd.LastFetchedAt = &now
		}
		if uErr := s.store.Repositories().UpdateRepositoryProfile(ctx, scope, repo.ID, upd); uErr != nil {
			obs.Logger(ctx).Warn("update unchanged repo profile metadata failed", "repo_id", repo.ID, "err", uErr)
		}
		return RefreshRepositoryProfileResult{
			RepositoryID: repo.ID,
			Slug:         repo.Slug,
			NodeID:       binding.NodeID,
			ProfilePath:  repo.ProfilePath,
			Revision:     snap.RevisionKey,
			Tags:         repo.ProfileTags,
			Summary:      repo.ProfileSummary,
			Unchanged:    true,
			Fetched:      snap.Fetched,
			Error:        errText,
			UpdatedAt:    now,
		}, nil
	}

	// Build relations, deterministic facts, and optional fast-LLM semantic summary/tags/soft deps.
	profileSlug := "repo-" + repo.Slug
	readPath := strings.TrimSpace(repo.ProfilePath)
	if readPath == "" {
		readPath = fmt.Sprintf("spaces/%s/knowledge/%s.md", repo.SpaceID, profileSlug)
	}
	var existingDoc domain.BrainDoc
	if readDoc, rErr := s.brain.ReadDoc(ctx, scope, readPath, domain.VisibilityPrivate); rErr == nil {
		existingDoc = readDoc
	}

	linkedProjects, siblingRepos, siblingAliases := s.loadSpaceProfileContext(ctx, scope, repo)
	detRelations := buildDeterministicRepoRelations(repo, snap, linkedProjects, siblingRepos, siblingAliases)
	detTags := buildDeterministicRepoTags(repo, snap)
	detSummary := buildDeterministicRepoSummary(repo, snap, detTags)

	finalTags := detTags
	finalSummary := detSummary
	var inferredRelations []domain.BrainRelation
	usedLLM := false

	if enricher, allowed := s.resolveProfileEnricher(ctx, scope); allowed && enricher != nil {
		brainCtx := s.collectRelatedBrainContextForRepo(ctx, scope, repo)
		enrichIn := buildRepoEnrichInput(repo, snap, siblingRepos, brainCtx)
		llmCtx, cancel := context.WithTimeout(ctx, repoProfileLLMTimeout)
		enriched, eErr := enricher.EnrichRepoProfile(llmCtx, enrichIn)
		cancel()
		if eErr == nil {
			s.sag2Mu.Lock()
			s.sag2LLMCB.recordSuccess()
			s.sag2Mu.Unlock()
			usedLLM = true
			if enriched.Summary != "" {
				finalSummary = enriched.Summary
			}
			if len(enriched.Tags) > 0 {
				finalTags = mergeNormalizedTags(detTags, enriched.Tags, 12)
			}
			inferredRelations = filterInferredRelations(repo.Slug, siblingRepos, enriched.InferredRelations)
		} else {
			s.sag2Mu.Lock()
			s.sag2LLMCB.recordFailure(now)
			s.sag2Mu.Unlock()
			obs.Logger(ctx).Warn("repo profile llm enrichment failed; using deterministic profile", "repo_id", repo.ID, "err", eErr)
		}
	}

	manualRelations := extractManualRelations(existingDoc.Relations)
	mergedRelations := mergeBrainRelations(detRelations, manualRelations, inferredRelations)

	aliases := buildRepoAliases(repo, snap)
	factsBlock := renderRepoFactsSection(repo, binding, snap, mergedRelations, now)
	summaryBlock := renderRepoSummarySection(finalSummary, finalTags, usedLLM)
	body := mergeFencedProfileBody(existingDoc.Body, repo.Name, factsBlock, summaryBlock)

	written, wErr := s.brain.WriteDoc(ctx, scope, domain.BrainDoc{
		SpaceID:    repo.SpaceID,
		Category:   "knowledge",
		Slug:       profileSlug,
		Title:      fmt.Sprintf("%s 仓库画像", repo.Name),
		Visibility: domain.VisibilitySpace,
		EntityID:   "repo:" + repo.Slug,
		EntityType: "repository",
		Revision:   snap.RevisionKey,
		Tags:       finalTags,
		Aliases:    aliases,
		Relations:  mergedRelations,
		Body:       body,
	})
	if wErr != nil {
		s.recordRepoProfileFailure(ctx, scope, repo.ID, wErr.Error(), now)
		return RefreshRepositoryProfileResult{
			RepositoryID: repo.ID,
			Slug:         repo.Slug,
			NodeID:       binding.NodeID,
			Error:        wErr.Error(),
			UpdatedAt:    now,
		}, wErr
	}

	s.clearRepoProfileFailure(repo.ID)
	errText := strings.TrimSpace(snap.FetchError)
	upd := domain.RepoProfileUpdate{
		ProfilePath:      &written.Path,
		ProfileTags:      finalTags,
		HasProfileTags:   true,
		ProfileSummary:   &finalSummary,
		ProfileRevision:  &snap.RevisionKey,
		ProfileNodeID:    &binding.NodeID,
		LastProfiledAt:   &now,
		LastProfileError: &errText,
		UpdatedAt:        now,
	}
	if snap.Fetched {
		upd.LastFetchedAt = &now
	}
	if uErr := s.store.Repositories().UpdateRepositoryProfile(ctx, scope, repo.ID, upd); uErr != nil {
		return RefreshRepositoryProfileResult{}, fmt.Errorf("engine.repo_profile.persist: %w", uErr)
	}

	// Best-effort refresh of linked Project overview cards in spaces/<space>/projects/<slug>.md.
	for _, proj := range linkedProjects {
		if pErr := s.refreshProjectOverviewDoc(ctx, scope, proj, now); pErr != nil {
			obs.Logger(ctx).Warn("refresh project overview doc failed", "project_id", proj.ID, "err", pErr)
		}
	}

	return RefreshRepositoryProfileResult{
		RepositoryID: repo.ID,
		Slug:         repo.Slug,
		NodeID:       binding.NodeID,
		ProfilePath:  written.Path,
		Revision:     snap.RevisionKey,
		Tags:         finalTags,
		Summary:      finalSummary,
		Fetched:      snap.Fetched,
		UsedLLM:      usedLLM,
		Relations:    len(mergedRelations),
		Error:        errText,
		UpdatedAt:    now,
	}, nil
}

// GetProjectMeta returns fast read-only project and repository metadata (zero remote shell calls).
func (s *Service) GetProjectMeta(ctx context.Context, scope domain.AuthScope, q ProjectMetaQuery, callerVis domain.Visibility) (ProjectMetaResult, error) {
	spaceID := strings.TrimSpace(q.SpaceID)
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	projects, err := s.store.Projects().ListProjectsBySpace(ctx, scope, spaceID, false)
	if err != nil {
		return ProjectMetaResult{}, err
	}
	repos, err := s.store.Repositories().ListRepositoriesBySpace(ctx, scope, spaceID)
	if err != nil {
		return ProjectMetaResult{}, err
	}
	projLinks, err := s.store.Projects().ListSpaceProjectRepositories(ctx, scope, spaceID)
	if err != nil {
		return ProjectMetaResult{}, err
	}

	repoByID := make(map[string]domain.Repository, len(repos))
	for _, r := range repos {
		repoByID[r.ID] = r
	}

	wantProj := strings.TrimSpace(q.ProjectID)
	wantRepo := strings.TrimSpace(q.RepoID)

	toRepoItem := func(r domain.Repository, alias string) ProjectMetaRepoItem {
		item := ProjectMetaRepoItem{
			RepositoryID:     r.ID,
			Slug:             r.Slug,
			Name:             r.Name,
			Alias:            alias,
			VCSType:          r.VCSType,
			DefaultBranch:    r.DefaultBranch,
			RemoteURL:        r.RemoteURL,
			ProfilePath:      r.ProfilePath,
			ProfileRevision:  r.ProfileRevision,
			ProfileNodeID:    r.ProfileNodeID,
			ProfileSummary:   r.ProfileSummary,
			Tags:             r.ProfileTags,
			LastFetchedAt:    r.LastFetchedAt,
			LastProfiledAt:   r.LastProfiledAt,
			LastProfileError: r.LastProfileError,
		}
		if s.brain != nil && r.ProfilePath != "" {
			if doc, dErr := s.brain.ReadDoc(ctx, scope, r.ProfilePath, callerVis); dErr == nil {
				item.DirectRelations = doc.Relations
			}
		}
		return item
	}

	linkedRepoIDs := make(map[string]struct{})
	outProjects := make([]ProjectMetaProjectItem, 0, len(projects))
	for _, p := range projects {
		if wantProj != "" && p.ID != wantProj && !strings.EqualFold(p.Slug, wantProj) {
			continue
		}
		links := projLinks[p.ID]
		repoItems := make([]ProjectMetaRepoItem, 0, len(links))
		for _, lk := range links {
			linkedRepoIDs[lk.RepositoryID] = struct{}{}
			r, ok := repoByID[lk.RepositoryID]
			if !ok {
				continue
			}
			if wantRepo != "" && r.ID != wantRepo && !strings.EqualFold(r.Slug, wantRepo) && !strings.EqualFold(lk.Alias, wantRepo) {
				continue
			}
			repoItems = append(repoItems, toRepoItem(r, lk.Alias))
		}
		if wantRepo != "" && len(repoItems) == 0 {
			continue
		}
		projProfilePath := fmt.Sprintf("spaces/%s/projects/%s.md", spaceID, p.Slug)
		if s.brain != nil {
			if _, rErr := s.brain.ReadDoc(ctx, scope, projProfilePath, callerVis); rErr != nil {
				projProfilePath = ""
			}
		} else {
			projProfilePath = ""
		}
		outProjects = append(outProjects, ProjectMetaProjectItem{
			ProjectID:   p.ID,
			Slug:        p.Slug,
			Name:        p.Title,
			Description: p.Description,
			Status:      p.Status,
			ProfilePath: projProfilePath,
			Repos:       repoItems,
		})
	}

	var unlinked []ProjectMetaRepoItem
	if wantProj == "" {
		for _, r := range repos {
			if _, linked := linkedRepoIDs[r.ID]; linked {
				continue
			}
			if wantRepo != "" && r.ID != wantRepo && !strings.EqualFold(r.Slug, wantRepo) {
				continue
			}
			unlinked = append(unlinked, toRepoItem(r, ""))
		}
	}

	return ProjectMetaResult{
		SpaceID:      spaceID,
		Projects:     outProjects,
		UnlinkedRepo: unlinked,
	}, nil
}

func (s *Service) pickBestProfileBinding(ctx context.Context, scope domain.AuthScope, repositoryID string) (domain.RepoNodeBinding, error) {
	bindings, err := s.store.Repositories().ListRepoNodeBindings(ctx, scope, repositoryID)
	if err != nil {
		return domain.RepoNodeBinding{}, err
	}
	if len(bindings) == 0 {
		return domain.RepoNodeBinding{}, fmt.Errorf("%w: repository has no node bindings", domain.ErrInvalidInput)
	}
	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return domain.RepoNodeBinding{}, err
	}
	nodeByID := make(map[string]domain.Node, len(nodes))
	for _, n := range nodes {
		nodeByID[n.ID] = n
	}

	type candidate struct {
		binding domain.RepoNodeBinding
		score   int
	}
	cands := make([]candidate, 0, len(bindings))
	for _, b := range bindings {
		n, ok := nodeByID[b.NodeID]
		if !ok || n.State != domain.NodeStateOnline {
			continue
		}
		score := 0
		if slices.Contains(n.Capabilities, domain.NodeCapRepoProfile) {
			score += 100
		}
		if b.MountMode == domain.RepoMountManaged {
			score += 30
		} else {
			score += 10
		}
		if domain.RepoVerifyAllowsAccess(b.VerifyStatus, domain.RepoAccessReadOnly) {
			score += 20
		}
		cands = append(cands, candidate{binding: b, score: score})
	}
	if len(cands) == 0 {
		return domain.RepoNodeBinding{}, fmt.Errorf("%w: no online node hosts repository %s", domain.ErrNodeNotOnline, repositoryID)
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].binding.NodeID < cands[j].binding.NodeID
	})
	return cands[0].binding, nil
}

func (s *Service) loadSpaceProfileContext(
	ctx context.Context,
	scope domain.AuthScope,
	repo domain.Repository,
) ([]domain.Project, []domain.Repository, map[string][]string) {
	var linkedProjects []domain.Project
	if projects, err := s.store.Projects().ListProjectsBySpace(ctx, scope, repo.SpaceID, false); err == nil {
		if linksByProj, lErr := s.store.Projects().ListSpaceProjectRepositories(ctx, scope, repo.SpaceID); lErr == nil {
			for _, p := range projects {
				for _, lk := range linksByProj[p.ID] {
					if lk.RepositoryID == repo.ID {
						linkedProjects = append(linkedProjects, p)
						break
					}
				}
			}
		}
	}
	siblings, sibErr := s.store.Repositories().ListRepositoriesBySpace(ctx, scope, repo.SpaceID)
	if sibErr != nil {
		obs.Logger(ctx).Warn("load sibling repositories for profile context failed", "space_id", repo.SpaceID, "err", sibErr)
		siblings = nil
	}
	aliasesBySlug := make(map[string][]string, len(siblings))
	for _, sib := range siblings {
		if sib.ID == repo.ID {
			continue
		}
		if s.brain != nil && sib.ProfilePath != "" {
			if doc, dErr := s.brain.ReadDoc(ctx, scope, sib.ProfilePath, domain.VisibilityPrivate); dErr == nil {
				aliasesBySlug[sib.Slug] = doc.Aliases
			}
		}
	}
	return linkedProjects, siblings, aliasesBySlug
}

func buildDeterministicRepoRelations(
	repo domain.Repository,
	snap domain.SourceProfileSnapshot,
	projects []domain.Project,
	siblings []domain.Repository,
	siblingAliases map[string][]string,
) []domain.BrainRelation {
	rels := make([]domain.BrainRelation, 0, len(projects)+4)
	for _, p := range projects {
		rels = append(rels, domain.BrainRelation{
			Type:     "belongs_to",
			Target:   "project:" + p.Slug,
			Source:   "deterministic",
			Evidence: "project_repositories",
		})
	}
	// Match raw manifest dependencies against sibling repositories in the same Space.
	for _, dep := range snap.RawDeps {
		depTarget := strings.ToLower(strings.TrimSpace(dep.Target))
		if depTarget == "" {
			continue
		}
		for _, sib := range siblings {
			if sib.ID == repo.ID {
				continue
			}
			if siblingMatchesDep(sib, siblingAliases[sib.Slug], depTarget) {
				rels = append(rels, domain.BrainRelation{
					Type:     "depends_on",
					Target:   "repo:" + sib.Slug,
					Source:   "deterministic",
					Evidence: dep.Evidence,
				})
				break
			}
		}
	}
	return rels
}

func siblingMatchesDep(sib domain.Repository, aliases []string, depTargetLower string) bool {
	if norm := strings.ToLower(strings.TrimSpace(sib.NormalizedRemote)); norm != "" {
		if depTargetLower == norm || strings.HasPrefix(depTargetLower, norm+"/") || strings.Contains(depTargetLower, norm) {
			return true
		}
	}
	for _, al := range aliases {
		a := strings.ToLower(strings.TrimSpace(al))
		if len(a) < 3 {
			continue
		}
		if depTargetLower == a || strings.HasPrefix(depTargetLower, a+"/") || strings.HasSuffix(depTargetLower, "/"+a) {
			return true
		}
	}
	slug := strings.ToLower(strings.TrimSpace(sib.Slug))
	if len(slug) >= 4 {
		base := path.Base(depTargetLower)
		base = strings.TrimSuffix(base, ".proto")
		if depTargetLower == slug || base == slug || strings.HasSuffix(depTargetLower, "/"+slug) {
			return true
		}
	}
	return false
}

func buildDeterministicRepoTags(repo domain.Repository, snap domain.SourceProfileSnapshot) []string {
	tags := make([]string, 0, 10)
	if repo.VCSType == string(domain.RepoVCSDirectory) {
		tags = append(tags, "directory")
	}
	// Sort languages by file count descending.
	type langCount struct {
		name  string
		count int
	}
	lcs := make([]langCount, 0, len(snap.Languages))
	for k, v := range snap.Languages {
		if k == "markdown" || k == "yaml" {
			continue
		}
		lcs = append(lcs, langCount{name: k, count: v})
	}
	sort.Slice(lcs, func(i, j int) bool {
		if lcs[i].count != lcs[j].count {
			return lcs[i].count > lcs[j].count
		}
		return lcs[i].name < lcs[j].name
	})
	for i, lc := range lcs {
		if i >= 4 {
			break
		}
		tags = append(tags, lc.name)
	}
	// Infer common framework tags from manifests/deps.
	for _, dep := range snap.RawDeps {
		low := strings.ToLower(dep.Target)
		switch {
		case low == "react" || strings.HasPrefix(low, "react-"):
			tags = append(tags, "react")
		case low == "vite":
			tags = append(tags, "vite")
		case strings.Contains(low, "sqlite"):
			tags = append(tags, "sqlite")
		case strings.Contains(low, "postgres") || strings.Contains(low, "pgx"):
			tags = append(tags, "postgres")
		case strings.Contains(low, "modelcontextprotocol"):
			tags = append(tags, "mcp")
		case strings.Contains(low, "protobuf") || dep.Kind == "proto":
			tags = append(tags, "protobuf")
		case dep.Kind == "docker":
			tags = append(tags, "docker")
		}
	}
	return mergeNormalizedTags(tags, nil, 10)
}

func mergeNormalizedTags(primary, extra []string, limit int) []string {
	out := make([]string, 0, min(len(primary)+len(extra), limit))
	seen := make(map[string]struct{})
	add := func(list []string) {
		for _, raw := range list {
			v := strings.ToLower(strings.TrimSpace(raw))
			v = strings.ReplaceAll(v, " ", "-")
			if v == "" || len(v) > 32 {
				continue
			}
			if _, dup := seen[v]; dup {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
			if len(out) >= limit {
				return
			}
		}
	}
	add(primary)
	if len(out) < limit {
		add(extra)
	}
	return out
}

func buildDeterministicRepoSummary(repo domain.Repository, snap domain.SourceProfileSnapshot, tags []string) string {
	var parts []string
	kind := "Git 仓库"
	if repo.VCSType == string(domain.RepoVCSDirectory) {
		kind = "本地目录"
	}
	if len(tags) > 0 {
		parts = append(parts, fmt.Sprintf("%s（%s），技术栈/标签：%s，共采样 %d 个文件。", repo.Name, kind, strings.Join(tags, ", "), snap.TotalFiles))
	} else {
		parts = append(parts, fmt.Sprintf("%s（%s），共采样 %d 个文件。", repo.Name, kind, snap.TotalFiles))
	}
	if len(snap.TopEntries) > 0 {
		show := snap.TopEntries
		if len(show) > 8 {
			show = show[:8]
		}
		parts = append(parts, "顶层结构："+strings.Join(show, ", ")+"。")
	}
	if len(snap.DocExcerpts) > 0 && len(snap.DocExcerpts[0].Headings) > 0 {
		h := snap.DocExcerpts[0].Headings
		if len(h) > 4 {
			h = h[:4]
		}
		parts = append(parts, fmt.Sprintf("核心文档（%s）章节：%s。", snap.DocExcerpts[0].Path, strings.Join(h, " / ")))
	}
	return strings.Join(parts, " ")
}

func buildRepoAliases(repo domain.Repository, snap domain.SourceProfileSnapshot) []string {
	raw := make([]string, 0, 4+len(snap.ModuleNames))
	raw = append(raw, repo.Slug, repo.Name)
	if repo.NormalizedRemote != "" {
		raw = append(raw, repo.NormalizedRemote)
	}
	raw = append(raw, snap.ModuleNames...)
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		v := strings.TrimSpace(item)
		if v == "" {
			continue
		}
		k := strings.ToLower(v)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, v)
		if len(out) >= 12 {
			break
		}
	}
	return out
}

func (s *Service) resolveProfileEnricher(ctx context.Context, scope domain.AuthScope) (RepoProfileEnricher, bool) {
	_, helper, _, _ := s.resolveSAG2Providers(ctx, scope)
	if helper == nil {
		return nil, false
	}
	enricher, ok := helper.(RepoProfileEnricher)
	if !ok {
		return nil, false
	}
	s.sag2Mu.Lock()
	allowed := s.sag2LLMCB.allow(s.now())
	s.sag2Mu.Unlock()
	return enricher, allowed
}

func (s *Service) collectRelatedBrainContextForRepo(ctx context.Context, scope domain.AuthScope, repo domain.Repository) string {
	res, err := s.SearchSAG2(ctx, scope, repo.SpaceID, repo.Slug+" "+repo.Name, domain.VisibilitySpace, 4)
	if err != nil || len(res.Hits) == 0 {
		return ""
	}
	var b strings.Builder
	for _, h := range res.Hits {
		if strings.HasSuffix(h.Path, "/repo-"+repo.Slug+".md") {
			continue
		}
		fmt.Fprintf(&b, "- [%s] %s: %s\n", h.Path, h.Title, truncateRunes(h.Snippet, 280))
	}
	return b.String()
}

func buildRepoEnrichInput(repo domain.Repository, snap domain.SourceProfileSnapshot, siblings []domain.Repository, brainCtx string) RepoProfileEnrichInput {
	sibs := make([]string, 0, len(siblings))
	for _, sib := range siblings {
		if sib.ID == repo.ID {
			continue
		}
		sibs = append(sibs, sib.Slug)
	}
	commits := make([]string, 0, len(snap.RecentCommits))
	for _, c := range snap.RecentCommits {
		commits = append(commits, fmt.Sprintf("%s %s %s", c.ShortSHA, c.Date, c.Subject))
	}
	var docBuf strings.Builder
	for _, d := range snap.DocExcerpts {
		fmt.Fprintf(&docBuf, "### %s\n%s\n\n", d.Path, d.Excerpt)
	}
	return RepoProfileEnrichInput{
		RepoSlug:      repo.Slug,
		RepoName:      repo.Name,
		VCSType:       repo.VCSType,
		TopEntries:    snap.TopEntries,
		Languages:     snap.Languages,
		Manifests:     snap.Manifests,
		DocSummary:    docBuf.String(),
		RecentCommits: commits,
		SiblingRepos:  sibs,
		BrainContext:  brainCtx,
	}
}

func filterInferredRelations(selfSlug string, siblings []domain.Repository, raw []domain.BrainRelation) []domain.BrainRelation {
	validTargets := make(map[string]struct{}, len(siblings))
	for _, sib := range siblings {
		if sib.Slug == selfSlug {
			continue
		}
		validTargets["repo:"+strings.ToLower(sib.Slug)] = struct{}{}
	}
	out := make([]domain.BrainRelation, 0, len(raw))
	for _, rel := range raw {
		rt := strings.ToLower(strings.TrimSpace(rel.Type))
		tg := strings.ToLower(strings.TrimSpace(rel.Target))
		ev := strings.TrimSpace(rel.Evidence)
		if rt == "" || tg == "" || ev == "" {
			continue
		}
		if _, ok := validTargets[tg]; !ok {
			continue
		}
		conf := rel.Confidence
		if conf <= 0 || conf > 1 {
			conf = 0.65
		}
		out = append(out, domain.BrainRelation{
			Type:       rt,
			Target:     tg,
			Source:     "inferred",
			Confidence: conf,
			Evidence:   ev,
		})
	}
	return out
}

func extractManualRelations(existing []domain.BrainRelation) []domain.BrainRelation {
	out := make([]domain.BrainRelation, 0)
	for _, rel := range existing {
		if strings.EqualFold(strings.TrimSpace(rel.Source), "manual") {
			out = append(out, rel)
		}
	}
	return out
}

// mergeBrainRelations enforces strict precedence: deterministic > manual > inferred.
// Inferred edges NEVER overwrite deterministic or manual edges on the same (type, target).
func mergeBrainRelations(det, manual, inferred []domain.BrainRelation) []domain.BrainRelation {
	out := make([]domain.BrainRelation, 0, len(det)+len(manual)+len(inferred))
	seen := make(map[string]struct{})
	add := func(list []domain.BrainRelation) {
		for _, r := range list {
			rt := strings.ToLower(strings.TrimSpace(r.Type))
			tg := strings.TrimSpace(r.Target)
			if rt == "" || tg == "" {
				continue
			}
			key := rt + "|" + strings.ToLower(tg)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			r.Type = rt
			r.Target = tg
			out = append(out, r)
		}
	}
	add(det)
	add(manual)
	add(inferred)
	return out
}

func renderRepoFactsSection(
	repo domain.Repository,
	binding domain.RepoNodeBinding,
	snap domain.SourceProfileSnapshot,
	relations []domain.BrainRelation,
	now time.Time,
) string {
	var sb strings.Builder
	sb.WriteString("## 自动采集事实\n\n")
	fmt.Fprintf(&sb, "- **VCS 类型**: `%s` | **挂载模式**: `%s` | **采样节点**: `%s`\n", repo.VCSType, binding.MountMode, binding.NodeID)
	if snap.DefaultBranch != "" {
		fmt.Fprintf(&sb, "- **默认分支**: `%s`", snap.DefaultBranch)
		if snap.RevisionKey != "" {
			shortRev := snap.RevisionKey
			if len(shortRev) > 12 {
				shortRev = shortRev[:12]
			}
			fmt.Fprintf(&sb, " | **Revision**: `%s`", shortRev)
		}
		sb.WriteString("\n")
	} else if snap.RevisionKey != "" {
		fmt.Fprintf(&sb, "- **Revision**: `%s`\n", snap.RevisionKey)
	}
	if repo.RemoteURL != "" {
		fmt.Fprintf(&sb, "- **远端地址**: `%s`\n", repo.RemoteURL)
	}
	fmt.Fprintf(&sb, "- **文件数**: %d | **更新时间**: %s\n", snap.TotalFiles, now.UTC().Format(time.RFC3339))

	if len(snap.Languages) > 0 {
		keys := make([]string, 0, len(snap.Languages))
		for k := range snap.Languages {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if snap.Languages[keys[i]] != snap.Languages[keys[j]] {
				return snap.Languages[keys[i]] > snap.Languages[keys[j]]
			}
			return keys[i] < keys[j]
		})
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s (%d)", k, snap.Languages[k]))
		}
		fmt.Fprintf(&sb, "- **语言/文件分布**: %s\n", strings.Join(parts, ", "))
	}
	if len(snap.TopEntries) > 0 {
		fmt.Fprintf(&sb, "- **顶层目录与文件**: `%s`\n", strings.Join(snap.TopEntries, "`, `"))
	}
	if len(snap.Manifests) > 0 {
		fmt.Fprintf(&sb, "- **清单文件**: `%s`\n", strings.Join(snap.Manifests, "`, `"))
	}
	if len(snap.ModuleNames) > 0 {
		fmt.Fprintf(&sb, "- **声明模块/包名**: `%s`\n", strings.Join(snap.ModuleNames, "`, `"))
	}
	if len(relations) > 0 {
		sb.WriteString("\n### 关联与依赖边\n\n")
		for _, rel := range relations {
			fmt.Fprintf(&sb, "- `%s` -> `%s` (`%s`, evidence: `%s`)\n", rel.Type, rel.Target, rel.Source, rel.Evidence)
		}
	}
	if len(snap.RecentCommits) > 0 {
		sb.WriteString("\n### 最近提交\n\n")
		for _, c := range snap.RecentCommits {
			fmt.Fprintf(&sb, "- `%s` (%s) %s\n", c.ShortSHA, c.Date, c.Subject)
		}
	}
	return strings.TrimSpace(sb.String())
}

func renderRepoSummarySection(summary string, tags []string, usedLLM bool) string {
	var sb strings.Builder
	sb.WriteString("## 自动摘要\n\n")
	sb.WriteString(strings.TrimSpace(summary) + "\n")
	if len(tags) > 0 {
		fmt.Fprintf(&sb, "\n- **标签**: `%s`\n", strings.Join(tags, "`, `"))
	}
	mode := "deterministic"
	if usedLLM {
		mode = "llm+deterministic"
	}
	fmt.Fprintf(&sb, "- **生成模式**: `%s`\n", mode)
	return strings.TrimSpace(sb.String())
}

// mergeFencedProfileBody updates only the fenced auto-generated blocks while preserving any manual
// user notes (e.g. "## 人工备注与隐性约定") outside the fences.
func mergeFencedProfileBody(existingBody, title, factsContent, summaryContent string) string {
	factsBlock := autoFactsStartFence + "\n" + factsContent + "\n" + autoFactsEndFence
	summaryBlock := autoSummaryStartFence + "\n" + summaryContent + "\n" + autoSummaryEndFence

	if strings.TrimSpace(existingBody) == "" {
		return fmt.Sprintf("# %s\n\n%s\n\n%s\n\n%s\n", title, summaryBlock, factsBlock, defaultManualSection)
	}

	updated := existingBody
	replacedSummary := false
	if next, ok := replaceFenceRange(updated, autoSummaryStartFence, autoSummaryEndFence, summaryBlock); ok {
		updated = next
		replacedSummary = true
	}
	replacedFacts := false
	if next, ok := replaceFenceRange(updated, autoFactsStartFence, autoFactsEndFence, factsBlock); ok {
		updated = next
		replacedFacts = true
	}
	if !replacedSummary && !replacedFacts {
		// Preserve existing manual body completely by prepending the fenced auto blocks.
		return fmt.Sprintf("# %s\n\n%s\n\n%s\n\n%s\n", title, summaryBlock, factsBlock, strings.TrimSpace(existingBody))
	}
	if !replacedSummary {
		updated = summaryBlock + "\n\n" + updated
	}
	if !replacedFacts {
		updated = updated + "\n\n" + factsBlock
	}
	return strings.TrimSpace(updated) + "\n"
}

func replaceFenceRange(body, startFence, endFence, replacement string) (string, bool) {
	sIdx := strings.Index(body, startFence)
	if sIdx < 0 {
		return body, false
	}
	afterStart := body[sIdx+len(startFence):]
	eRel := strings.Index(afterStart, endFence)
	if eRel < 0 {
		return body, false
	}
	eEnd := sIdx + len(startFence) + eRel + len(endFence)
	return body[:sIdx] + replacement + body[eEnd:], true
}

func (s *Service) refreshProjectOverviewDoc(ctx context.Context, scope domain.AuthScope, proj domain.Project, now time.Time) error {
	links, err := s.store.Projects().ListProjectRepositories(ctx, scope, proj.ID)
	if err != nil {
		return err
	}
	repos, err := s.store.Repositories().ListRepositoriesBySpace(ctx, scope, proj.SpaceID)
	if err != nil {
		return err
	}
	repoByID := make(map[string]domain.Repository, len(repos))
	for _, r := range repos {
		repoByID[r.ID] = r
	}

	docPath := fmt.Sprintf("spaces/%s/projects/%s.md", proj.SpaceID, proj.Slug)
	var existing domain.BrainDoc
	if readDoc, rErr := s.brain.ReadDoc(ctx, scope, docPath, domain.VisibilityPrivate); rErr == nil {
		existing = readDoc
	}

	var facts strings.Builder
	facts.WriteString("## 关联仓库清单\n\n")
	if proj.Description != "" {
		fmt.Fprintf(&facts, "> %s\n\n", strings.TrimSpace(proj.Description))
	}
	rels := make([]domain.BrainRelation, 0, len(links))
	allTags := make([]string, 0, len(links)*3)
	for _, lk := range links {
		r, ok := repoByID[lk.RepositoryID]
		if !ok {
			continue
		}
		rels = append(rels, domain.BrainRelation{
			Type:     "contains",
			Target:   "repo:" + r.Slug,
			Source:   "deterministic",
			Evidence: "project_repositories",
		})
		allTags = append(allTags, r.ProfileTags...)
		rev := r.ProfileRevision
		if len(rev) > 10 {
			rev = rev[:10]
		}
		tagStr := ""
		if len(r.ProfileTags) > 0 {
			tagStr = " [" + strings.Join(r.ProfileTags, ", ") + "]"
		}
		fmt.Fprintf(&facts, "- **`%s`** (`[[repo:%s]]`, rev `%s`)%s: %s\n", r.Slug, r.Slug, rev, tagStr, truncateRunes(r.ProfileSummary, 160))
	}
	fmt.Fprintf(&facts, "\n- **刷新时间**: %s\n", now.UTC().Format(time.RFC3339))

	summaryText := fmt.Sprintf("项目 **%s** 共关联 %d 个仓库/目录。", proj.Title, len(rels))
	if proj.Description != "" {
		summaryText = strings.TrimSpace(proj.Description) + " " + summaryText
	}
	normTags := mergeNormalizedTags(allTags, nil, 10)
	body := mergeFencedProfileBody(existing.Body, proj.Title, strings.TrimSpace(facts.String()), renderRepoSummarySection(summaryText, normTags, false))
	mergedRels := mergeBrainRelations(rels, extractManualRelations(existing.Relations), nil)

	_, err = s.brain.WriteDoc(ctx, scope, domain.BrainDoc{
		SpaceID:    proj.SpaceID,
		Category:   "projects",
		Slug:       proj.Slug,
		Title:      fmt.Sprintf("%s 项目概览", proj.Title),
		Visibility: domain.VisibilitySpace,
		EntityID:   "project:" + proj.Slug,
		EntityType: "project",
		Tags:       normTags,
		Aliases:    []string{proj.Slug, proj.Title},
		Relations:  mergedRels,
		Body:       body,
	})
	return err
}

func (s *Service) tryAcquireProfileInFlight(repoID string) bool {
	s.repoProfileMu.Lock()
	defer s.repoProfileMu.Unlock()
	if s.repoProfileInFlight == nil {
		s.repoProfileInFlight = make(map[string]struct{})
	}
	if _, busy := s.repoProfileInFlight[repoID]; busy {
		return false
	}
	s.repoProfileInFlight[repoID] = struct{}{}
	return true
}

func (s *Service) releaseProfileInFlight(repoID string) {
	s.repoProfileMu.Lock()
	delete(s.repoProfileInFlight, repoID)
	s.repoProfileMu.Unlock()
}

func (s *Service) isRepoProfileBackedOff(repoID string, now time.Time) bool {
	s.repoProfileMu.Lock()
	defer s.repoProfileMu.Unlock()
	st, ok := s.repoProfileFailures[repoID]
	return ok && now.Before(st.nextRetryAt)
}

func (s *Service) clearRepoProfileFailure(repoID string) {
	s.repoProfileMu.Lock()
	delete(s.repoProfileFailures, repoID)
	s.repoProfileMu.Unlock()
}

func (s *Service) recordRepoProfileFailure(ctx context.Context, scope domain.AuthScope, repoID, msg string, now time.Time) {
	cleanMsg := truncateRunes(strings.TrimSpace(msg), 320)
	s.repoProfileMu.Lock()
	if s.repoProfileFailures == nil {
		s.repoProfileFailures = make(map[string]repoProfileBackoffState)
	}
	st := s.repoProfileFailures[repoID]
	st.consecutiveFailures++
	shift := min(st.consecutiveFailures-1, 5)
	delay := min(repoProfileBaseBackoff<<shift, repoProfileMaxBackoff)
	st.nextRetryAt = now.Add(delay)
	s.repoProfileFailures[repoID] = st
	s.repoProfileMu.Unlock()

	if s.store != nil {
		if uErr := s.store.Repositories().UpdateRepositoryProfile(ctx, scope, repoID, domain.RepoProfileUpdate{
			LastProfileError: &cleanMsg,
			UpdatedAt:        now,
		}); uErr != nil {
			obs.Logger(ctx).Warn("persist repository profile error failed", "repo_id", repoID, "err", uErr)
		}
	}
}
