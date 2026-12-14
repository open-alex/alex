package engine

import (
	"context"
	"encoding/hex"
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
	// DefaultRepoProfileInterval is the periodic background git-fetch & drift-check cadence (6 hours).
	DefaultRepoProfileInterval = 6 * time.Hour

	repoProfileCooldown       = 10 * time.Minute
	repoProfileAsyncTimeout   = 105 * time.Second
	repoProfileNodeTimeoutSec = 30
	// Large initial managed clones or explicit index retries get the node protocol's 90-second ceiling.
	repoIndexRetryTimeoutSec = 90
	repoProfileBaseBackoff   = 15 * time.Minute
	repoProfileMaxBackoff    = 6 * time.Hour

	autoFactsStartFence = "<!-- alex:auto-facts:start -->"
	autoFactsEndFence   = "<!-- alex:auto-facts:end -->"
)

// RepoProfileMode selects how RefreshRepositoryProfile executes.
const (
	RepoProfileModeSync = "sync" // 0-token deterministic fetch + facts + drift check only
	RepoProfileModeAuto = "auto" // deterministic sync; auto-launch 2-step Agent deep profile if absent or structural drift
	RepoProfileModeDeep = "deep" // explicit analysis; still requires a distinct revision and usable baseline
)

// RefreshRepositoryProfileOptions controls a single repository/directory profile refresh.
type RefreshRepositoryProfileOptions struct {
	Mode        string // sync | auto | deep (default sync)
	Force       bool   // bypass 10m cooldown and revision-unchanged short-circuit
	FetchRemote bool   // run non-interactive git fetch --prune before profiling
}

// RefreshRepositoryProfileResult summarizes the outcome of syncing/profiling one repository/directory.
type RefreshRepositoryProfileResult struct {
	RepositoryID        string    `json:"repository_id"`
	Slug                string    `json:"slug"`
	NodeID              string    `json:"node_id,omitempty"`
	ProfilePath         string    `json:"profile_path,omitempty"`
	Revision            string    `json:"revision,omitempty"`
	Tags                []string  `json:"tags,omitempty"`
	Summary             string    `json:"summary,omitempty"`
	Skipped             bool      `json:"skipped,omitempty"`
	SkipReason          string    `json:"skip_reason,omitempty"`
	Unchanged           bool      `json:"unchanged,omitempty"`
	Fetched             bool      `json:"fetched,omitempty"`
	StructuralDrift     bool      `json:"structural_drift,omitempty"`
	DeepProfileStatus   string    `json:"deep_profile_status,omitempty"`
	DeepProfileMatterID string    `json:"deep_profile_matter_id,omitempty"`
	DeepCapabilityID    string    `json:"deep_capability_id,omitempty"`
	Relations           int       `json:"relations"`
	Error               string    `json:"error,omitempty"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// ProjectMetaQuery filters the fast read-only project/repository metadata lookup.
type ProjectMetaQuery struct {
	SpaceID   string
	ProjectID string
	RepoID    string
}

// ProjectMetaRepoItem summarizes one profiled repository and its 2-layer Brain docs for zero-shell Agent orientation.
type ProjectMetaRepoItem struct {
	RepositoryID        string                 `json:"repository_id"`
	Slug                string                 `json:"slug"`
	Name                string                 `json:"name"`
	Alias               string                 `json:"alias,omitempty"`
	VCSType             string                 `json:"vcs_type"`
	DefaultBranch       string                 `json:"default_branch,omitempty"`
	RemoteURL           string                 `json:"remote_url,omitempty"`
	ProfilePath         string                 `json:"profile_path,omitempty"`
	ProfileDocs         []string               `json:"profile_docs,omitempty"`
	ProfileRevision     string                 `json:"profile_revision,omitempty"`
	ProfileNodeID       string                 `json:"profile_node_id,omitempty"`
	ProfileSummary      string                 `json:"profile_summary,omitempty"`
	Tags                []string               `json:"tags,omitempty"`
	DeepProfileRevision string                 `json:"deep_profile_revision,omitempty"`
	DeepProfileStatus   string                 `json:"deep_profile_status,omitempty"`
	DeepProfileMatterID string                 `json:"deep_profile_matter_id,omitempty"`
	DeepProfiledAt      *time.Time             `json:"deep_profiled_at,omitempty"`
	LastFetchedAt       *time.Time             `json:"last_fetched_at,omitempty"`
	LastProfiledAt      *time.Time             `json:"last_profiled_at,omitempty"`
	LastProfileError    string                 `json:"last_profile_error,omitempty"`
	DirectRelations     []domain.BrainRelation `json:"direct_relations,omitempty"`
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

// RepoProfileIndexPath returns the canonical Layer-1 Brain path for a repository (`spaces/<space>/repos/<slug>/index.md`).
func RepoProfileIndexPath(spaceID, repoSlug string) string {
	return fmt.Sprintf("spaces/%s/repos/%s/index.md", strings.TrimSpace(spaceID), strings.TrimSpace(repoSlug))
}

// ScheduleRepositoryProfile asynchronously triggers a single-repo auto sync (+ initial deep profile if absent).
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
	s.bgWG.Go(func() {
		defer s.releaseProfileInFlight(cleanID)
		pCtx, cancel := context.WithTimeout(bgCtx, repoProfileAsyncTimeout)
		defer cancel()
		if _, err := s.refreshRepositoryProfileUnlocked(pCtx, scope, cleanID, RefreshRepositoryProfileOptions{
			Mode:        RepoProfileModeAuto,
			Force:       false,
			FetchRemote: true,
		}); err != nil {
			obs.Logger(pCtx).Warn("async repository profile failed", "repository_id", cleanID, "err", err)
		}
	})
}

// RefreshRepositoryProfile runs 0-token deterministic source sync and (in auto/deep mode) triggers
// the authorized-Harness 2-step read-only Agent deep profiler without ever making direct LLM API calls.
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

// SweepRepositoryProfiles iterates over all auto-fetch-enabled repositories every 6h:
// runs 0-token deterministic fetch + drift detection, and triggers incremental deep profiling only on structural drift.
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
		if !repo.AutoFetchEnabled || repo.OwnerUserID != scope.UserID {
			skipped++
			continue
		}
		if s.isRepoProfileBackedOff(repo.ID, now) {
			skipped++
			continue
		}
		res, rErr := s.RefreshRepositoryProfile(ctx, scope, repo.ID, RefreshRepositoryProfileOptions{
			Mode:        RepoProfileModeAuto,
			Force:       false,
			FetchRemote: true,
		})
		if rErr != nil || res.Error != "" {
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

func normalizeRepoProfileMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RepoProfileModeDeep:
		return RepoProfileModeDeep
	case RepoProfileModeAuto:
		return RepoProfileModeAuto
	default:
		return RepoProfileModeSync
	}
}

func (s *Service) refreshRepositoryProfileUnlocked(
	ctx context.Context,
	scope domain.AuthScope,
	repositoryID string,
	opts RefreshRepositoryProfileOptions,
) (RefreshRepositoryProfileResult, error) {
	now := s.now()
	mode := normalizeRepoProfileMode(opts.Mode)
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
	if repo.OwnerUserID != scope.UserID {
		return RefreshRepositoryProfileResult{}, domain.ErrForbidden
	}
	if mode == RepoProfileModeAuto && !repo.AutoFetchEnabled {
		return RefreshRepositoryProfileResult{RepositoryID: repo.ID, Skipped: true, SkipReason: "disabled"}, nil
	}
	if repo.DeepProfileStatus == "rebuilding" && mode != RepoProfileModeSync {
		return RefreshRepositoryProfileResult{RepositoryID: repo.ID, Skipped: true, SkipReason: "rebuilding"}, nil
	}
	if repo.DeepProfileMatterID != "" {
		m, err := s.store.Matters().GetMatter(ctx, scope, repo.DeepProfileMatterID)
		if err != nil {
			return RefreshRepositoryProfileResult{}, err
		}
		if m.State != domain.MatterStateCanceled && m.State != domain.MatterStateDone {
			return RefreshRepositoryProfileResult{RepositoryID: repo.ID, Revision: repo.ProfileRevision, Skipped: true, SkipReason: "already_pending", DeepProfileMatterID: m.ID, DeepProfileStatus: repo.DeepProfileStatus}, nil
		}
		if repo.DeepProfileStatus == "running" || repo.DeepProfileStatus == "awaiting_approval" {
			repo.DeepProfileStatus = profilePartial
		}
	}
	if !opts.Force && mode != RepoProfileModeDeep && repo.LastProfiledAt != nil && now.Sub(*repo.LastProfiledAt) < repoProfileCooldown && repo.LastProfileError == "" {
		return RefreshRepositoryProfileResult{
			RepositoryID:        repo.ID,
			Slug:                repo.Slug,
			NodeID:              repo.ProfileNodeID,
			ProfilePath:         repo.ProfilePath,
			Revision:            repo.ProfileRevision,
			Tags:                repo.ProfileTags,
			Summary:             repo.ProfileSummary,
			DeepProfileStatus:   repo.DeepProfileStatus,
			DeepProfileMatterID: repo.DeepProfileMatterID,
			Skipped:             true,
			SkipReason:          "cooldown",
			UpdatedAt:           now,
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

	canonicalIndexPath := RepoProfileIndexPath(repo.SpaceID, repo.Slug)
	previous := repo.ProfileRevision
	knownRev := previous
	deepBase := repo.DeepProfileRevision
	if deepBase == "" && repo.DeepProfileMatterID != "" {
		// Interrupted legacy analyses have drafts, not an attested deep revision.
		// Never repeat a whole scan just because verification was interrupted.
		deepBase = previous
	}
	if opts.Force || repo.ProfilePath != canonicalIndexPath {
		knownRev = ""
	}
	defaultBranch := repo.DefaultBranch
	if defaultBranch == "" {
		defaultBranch = binding.ResolvedDefaultBranch
	}
	fetchRemote := opts.FetchRemote && repo.VCSType != string(domain.RepoVCSDirectory)

	timeoutSec := repoProfileNodeTimeoutSec
	if fetchRemote && ((mode == RepoProfileModeSync && opts.Force && repo.LastProfileError != "") || (binding.MountMode == domain.RepoMountManaged && repo.ProfileRevision == "")) {
		timeoutSec = repoIndexRetryTimeoutSec
	}
	snap, callErr := s.commander.ProfileRepository(ctx, binding.NodeID, ProfileRepositoryInput{
		MountMode:        binding.MountMode,
		VCSType:          repo.VCSType,
		RemoteURL:        repo.RemoteURL,
		LocalPath:        binding.LocalPath,
		DefaultBranch:    defaultBranch,
		TenantID:         scope.TenantID,
		SpaceSlug:        repo.SpaceID,
		RepoSlug:         repo.Slug,
		FetchRemote:      fetchRemote,
		KnownRevision:    knownRev,
		DeepBaseRevision: deepBase,
		TimeoutSeconds:   timeoutSec,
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

	if fetchRemote && (snap.FetchError != "" || !snap.Fetched || !profileCommit(snap.RevisionKey) || (defaultBranch != "" && snap.DefaultBranch != defaultBranch && !snap.Unchanged)) {
		// Stale local refs must not advance the comparison point.
		reason := strings.TrimSpace(snap.FetchError)
		if reason == "" {
			reason = "remote revision unavailable"
		}
		s.recordRepoProfileFailure(ctx, scope, repo.ID, reason, now)
		return RefreshRepositoryProfileResult{RepositoryID: repo.ID, Revision: previous, Skipped: true, SkipReason: "remote_unverified", Error: reason}, nil
	}
	var res RefreshRepositoryProfileResult
	if snap.Unchanged && repo.ProfilePath == canonicalIndexPath {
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
		res = RefreshRepositoryProfileResult{
			RepositoryID:        repo.ID,
			Slug:                repo.Slug,
			NodeID:              binding.NodeID,
			ProfilePath:         repo.ProfilePath,
			Revision:            snap.RevisionKey,
			Tags:                repo.ProfileTags,
			Summary:             repo.ProfileSummary,
			Unchanged:           true,
			Fetched:             snap.Fetched,
			StructuralDrift:     snap.StructuralDrift,
			DeepProfileStatus:   repo.DeepProfileStatus,
			DeepProfileMatterID: repo.DeepProfileMatterID,
			Error:               errText,
			UpdatedAt:           now,
		}
	} else {
		writtenRes, wErr := s.writeDeterministicRepoIndex(ctx, scope, repo, binding, snap, now)
		if wErr != nil {
			return RefreshRepositoryProfileResult{
				RepositoryID: repo.ID,
				Slug:         repo.Slug,
				NodeID:       binding.NodeID,
				Error:        wErr.Error(),
				UpdatedAt:    now,
			}, wErr
		}
		res = writtenRes
		// Refresh repo snapshot after deterministic write so deep profiler sees updated ProfileRevision/ProfilePath.
		refreshedRepo, gErr := s.store.Repositories().GetRepository(ctx, scope, repo.ID)
		if gErr != nil {
			return res, gErr
		}
		repo = refreshedRepo
	}

	if mode != RepoProfileModeSync {
		decision := profileAnalysis(repo, previous, deepBase, snap, mode)
		if decision != "" {
			res.SkipReason = decision
			return res, nil
		}
		// Only pass the baseline for this attempt. A partial draft does not
		// become an approved revision until both steps finish.
		repo.DeepProfileRevision = deepBase
		deepRes, err := s.triggerDeepRepoProfile(ctx, scope, repo, snap)
		if err != nil {
			return res, fmt.Errorf("profile.launch(%s): %w", repo.ID, err)
		}
		res.DeepProfileStatus, res.DeepProfileMatterID, res.DeepCapabilityID = deepRes.Status, deepRes.MatterID, deepRes.CapabilityID
	}
	return res, nil
}

const profilePartial = "partial"

func profileCommit(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && strings.Trim(s, "0") != ""
}

// profileAnalysis decides whether a remote snapshot warrants model work.
// A forced sync may refresh local facts, never duplicate work for the same SHA.
func profileAnalysis(repo domain.Repository, previous, base string, snap domain.SourceProfileSnapshot, mode string) string {
	if repo.VCSType != string(domain.RepoVCSGit) || !snap.Fetched || snap.FetchError != "" || !profileCommit(snap.RevisionKey) {
		return "remote_unverified"
	}
	if repo.DefaultBranch != "" && repo.DefaultBranch != snap.DefaultBranch {
		return "branch_mismatch"
	}
	if repo.DeepProfileStatus == "rebuilding" || repo.DeepProfileStatus == "running" || repo.DeepProfileStatus == "awaiting_approval" {
		return "already_running"
	}
	if strings.EqualFold(base, snap.RevisionKey) {
		return "already_analyzed"
	}
	if base == "" && repo.DeepProfileMatterID == "" && !snap.Unchanged && (previous == "" || !strings.EqualFold(previous, snap.RevisionKey) || mode == RepoProfileModeDeep && repo.DeepProfileStatus == "") {
		return ""
	}
	if snap.Unchanged || strings.EqualFold(previous, snap.RevisionKey) {
		return "no_new_push"
	}
	if !profileCommit(base) || snap.DiffCommitsCount <= 0 || snap.DiffFilesChanged <= 0 || strings.TrimSpace(snap.DiffStatSummary) == "" {
		return "missing_delta"
	}
	if !snap.StructuralDrift && mode != RepoProfileModeDeep {
		return "facts_only"
	}
	return ""
}

func (s *Service) writeDeterministicRepoIndex(
	ctx context.Context,
	scope domain.AuthScope,
	repo domain.Repository,
	binding domain.RepoNodeBinding,
	snap domain.SourceProfileSnapshot,
	now time.Time,
) (RefreshRepositoryProfileResult, error) {
	indexPath := RepoProfileIndexPath(repo.SpaceID, repo.Slug)
	var existingDoc domain.BrainDoc
	if readDoc, rErr := s.brain.ReadDoc(ctx, scope, indexPath, domain.VisibilityPrivate); rErr == nil {
		existingDoc = readDoc
	} else if !errors.Is(rErr, domain.ErrNotFound) {
		return RefreshRepositoryProfileResult{}, fmt.Errorf("profile.read_existing(%s): %w", repo.ID, rErr)
	}

	linkedProjects, siblingRepos, siblingAliases := s.loadSpaceProfileContext(ctx, scope, repo)
	detRelations := buildDeterministicRepoRelations(repo, snap, linkedProjects, siblingRepos, siblingAliases)
	detTags := buildDeterministicRepoTags(repo, snap)
	detSummary := buildDeterministicRepoSummary(repo, snap, detTags)

	// Preserve existing deep-profiled tags, summary, and non-deterministic relations if already present.
	finalTags := mergeNormalizedTags(existingDoc.Tags, detTags, 12)
	finalSummary := repo.ProfileSummary
	if strings.TrimSpace(finalSummary) == "" || repo.DeepProfileStatus != "ready" {
		finalSummary = detSummary
	}

	manualRelations := extractManualRelations(existingDoc.Relations)
	inferredRelations := extractInferredRelations(existingDoc.Relations)
	mergedRelations := mergeBrainRelations(detRelations, manualRelations, inferredRelations)
	aliases := buildRepoAliases(repo, snap)

	factsContent := renderRepoFactsSection(repo, binding, snap, mergedRelations, now)
	body := mergeAutoFactsBlock(existingDoc.Body, repo.Name, detSummary, factsContent)

	written, wErr := s.brain.WriteDoc(ctx, scope, domain.BrainDoc{
		Path:       indexPath,
		SpaceID:    repo.SpaceID,
		Category:   "repos",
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
		return RefreshRepositoryProfileResult{}, wErr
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
	if repo.DeepProfileStatus == "rebuilding" || repo.DeepProfileStatus == "refresh_failed" {
		// Publish the final badge with the facts so project overviews never retain an interim state.
		repo.DeepProfileStatus = profilePartial
		upd.DeepProfileStatus = &repo.DeepProfileStatus
	}
	if uErr := s.store.Repositories().UpdateRepositoryProfile(ctx, scope, repo.ID, upd); uErr != nil {
		return RefreshRepositoryProfileResult{}, fmt.Errorf("engine.repo_profile.persist: %w", uErr)
	}

	for _, proj := range linkedProjects {
		if pErr := s.refreshProjectOverviewDoc(ctx, scope, proj, now); pErr != nil {
			obs.Logger(ctx).Warn("refresh project overview doc failed", "project_id", proj.ID, "err", pErr)
		}
	}

	return RefreshRepositoryProfileResult{
		RepositoryID:        repo.ID,
		Slug:                repo.Slug,
		NodeID:              binding.NodeID,
		ProfilePath:         written.Path,
		Revision:            snap.RevisionKey,
		Tags:                finalTags,
		Summary:             finalSummary,
		Fetched:             snap.Fetched,
		StructuralDrift:     snap.StructuralDrift,
		DeepProfileStatus:   repo.DeepProfileStatus,
		DeepProfileMatterID: repo.DeepProfileMatterID,
		Relations:           len(mergedRelations),
		Error:               errText,
		UpdatedAt:           now,
	}, nil
}

// GetProjectMeta returns fast read-only project and repository metadata (zero remote shell calls),
// including each repository's 2-layer Brain doc paths (index.md, architecture.md, modules.md, contracts.md, notes.md).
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

	// Pre-index visible Brain docs under spaces/<space>/repos/<slug>/ for zero extra FS walks.
	repoDocsBySlug := make(map[string][]string)
	if s.brain != nil {
		if docs, lErr := s.brain.ListDocs(ctx, scope, spaceID, callerVis); lErr == nil {
			prefix := "spaces/" + spaceID + "/repos/"
			for _, d := range docs {
				if after, ok := strings.CutPrefix(d.Path, prefix); ok {
					rest := after
					if slug, _, ok := strings.Cut(rest, "/"); ok && slug != "" {
						repoDocsBySlug[slug] = append(repoDocsBySlug[slug], d.Path)
					}
				}
			}
			for slug := range repoDocsBySlug {
				slices.Sort(repoDocsBySlug[slug])
			}
		}
	}

	wantProj := strings.TrimSpace(q.ProjectID)
	wantRepo := strings.TrimSpace(q.RepoID)

	toRepoItem := func(r domain.Repository, alias string) ProjectMetaRepoItem {
		item := ProjectMetaRepoItem{
			RepositoryID:        r.ID,
			Slug:                r.Slug,
			Name:                r.Name,
			Alias:               alias,
			VCSType:             r.VCSType,
			DefaultBranch:       r.DefaultBranch,
			RemoteURL:           r.RemoteURL,
			ProfilePath:         r.ProfilePath,
			ProfileDocs:         repoDocsBySlug[r.Slug],
			ProfileRevision:     r.ProfileRevision,
			ProfileNodeID:       r.ProfileNodeID,
			ProfileSummary:      r.ProfileSummary,
			Tags:                r.ProfileTags,
			DeepProfileRevision: r.DeepProfileRevision,
			DeepProfileStatus:   r.DeepProfileStatus,
			DeepProfileMatterID: r.DeepProfileMatterID,
			DeepProfiledAt:      r.DeepProfiledAt,
			LastFetchedAt:       r.LastFetchedAt,
			LastProfiledAt:      r.LastProfiledAt,
			LastProfileError:    r.LastProfileError,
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
		base = strings.TrimSuffix(base, ".thrift")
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
	for _, dep := range snap.RawDeps {
		low := strings.ToLower(dep.Target)
		switch {
		case low == "react" || strings.HasPrefix(low, "react-"):
			tags = append(tags, "react")
		case low == "vite":
			tags = append(tags, "vite")
		case low == "django" || strings.HasPrefix(low, "django"):
			tags = append(tags, "django")
		case strings.Contains(low, "sqlite"):
			tags = append(tags, "sqlite")
		case strings.Contains(low, "postgres") || strings.Contains(low, "pgx"):
			tags = append(tags, "postgres")
		case strings.Contains(low, "modelcontextprotocol"):
			tags = append(tags, "mcp")
		case strings.Contains(low, "protobuf") || dep.Kind == "proto":
			tags = append(tags, "protobuf")
		case dep.Kind == "thrift":
			tags = append(tags, "thrift")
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
		parts = append(parts, fmt.Sprintf("%s（%s），标签：%s，共 %d 文件。", repo.Name, kind, strings.Join(tags, ", "), snap.TotalFiles))
	} else {
		parts = append(parts, fmt.Sprintf("%s（%s），共 %d 文件。", repo.Name, kind, snap.TotalFiles))
	}
	if len(snap.BuildCommands) > 0 {
		show := snap.BuildCommands
		if len(show) > 5 {
			show = show[:5]
		}
		parts = append(parts, "常用命令："+strings.Join(show, " / ")+"。")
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

func extractManualRelations(existing []domain.BrainRelation) []domain.BrainRelation {
	out := make([]domain.BrainRelation, 0)
	for _, rel := range existing {
		if strings.EqualFold(strings.TrimSpace(rel.Source), "manual") {
			out = append(out, rel)
		}
	}
	return out
}

func extractInferredRelations(existing []domain.BrainRelation) []domain.BrainRelation {
	out := make([]domain.BrainRelation, 0)
	for _, rel := range existing {
		if strings.EqualFold(strings.TrimSpace(rel.Source), "inferred") {
			out = append(out, rel)
		}
	}
	return out
}

// mergeBrainRelations enforces strict precedence: deterministic > manual > inferred.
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
	sb.WriteString("## 自动同步事实（0-token 确定性采集）\n\n")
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
	fmt.Fprintf(&sb, "- **文件数**: %d | **同步时间**: %s\n", snap.TotalFiles, now.UTC().Format(time.RFC3339))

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
		fmt.Fprintf(&sb, "- **语言分布**: %s\n", strings.Join(parts, ", "))
	}
	if len(snap.BuildCommands) > 0 {
		fmt.Fprintf(&sb, "- **检测到的构建/测试命令**: `%s`\n", strings.Join(snap.BuildCommands, "`, `"))
	}
	if len(snap.DirTreeSummary) > 0 {
		show := snap.DirTreeSummary
		if len(show) > 20 {
			show = show[:20]
		}
		fmt.Fprintf(&sb, "- **二级目录热点**: `%s`\n", strings.Join(show, "`, `"))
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

// mergeAutoFactsBlock refreshes only the deterministic facts fence inside index.md while leaving
// deep-profiled narrative/architecture sections completely untouched.
func mergeAutoFactsBlock(existingBody, title, fallbackSummary, factsContent string) string {
	factsBlock := autoFactsStartFence + "\n" + factsContent + "\n" + autoFactsEndFence
	if strings.TrimSpace(existingBody) == "" {
		return fmt.Sprintf("# %s\n\n%s\n\n> 人工补充备注请写入同目录 `notes.md`（画像 Agent 物理禁写 `notes.md`）。\n\n%s\n", title, fallbackSummary, factsBlock)
	}
	if next, ok := replaceFenceRange(existingBody, autoFactsStartFence, autoFactsEndFence, factsBlock); ok {
		return strings.TrimSpace(next) + "\n"
	}
	return strings.TrimSpace(existingBody) + "\n\n" + factsBlock + "\n"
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
		deepBadge := r.DeepProfileStatus
		if deepBadge == "" {
			deepBadge = "sync_only"
		}
		fmt.Fprintf(&facts, "- **`%s`** (`[[repo:%s]]`, rev `%s`, deep `%s`)%s: %s\n",
			r.Slug, r.Slug, rev, deepBadge, tagStr, truncateRunes(r.ProfileSummary, 200))
	}
	fmt.Fprintf(&facts, "\n- **刷新时间**: %s\n", now.UTC().Format(time.RFC3339))

	summaryText := fmt.Sprintf("项目 **%s** 共关联 %d 个仓库/目录。", proj.Title, len(rels))
	if proj.Description != "" {
		summaryText = strings.TrimSpace(proj.Description) + " " + summaryText
	}
	normTags := mergeNormalizedTags(allTags, nil, 10)
	body := mergeAutoFactsBlock(existing.Body, proj.Title, summaryText, strings.TrimSpace(facts.String()))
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
