package sqlite

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) ListProjectsBySpace(ctx context.Context, scope domain.AuthScope, spaceID string, includeArchived bool) ([]domain.Project, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Where("tenant_id = ? AND space_id = ?", scope.TenantID, strings.TrimSpace(spaceID))
	if !includeArchived {
		q = q.Where("status <> ?", string(domain.ProjectStatusArchived))
	}
	var rows []projectRow
	if err := q.Order("CASE WHEN status = 'active' THEN 0 ELSE 1 END ASC, created_at ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Project, 0, len(rows))
	for _, r := range rows {
		p, err := mapProject(r)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (b *repoBundle) GetProject(ctx context.Context, scope domain.AuthScope, id string) (domain.Project, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Project{}, err
	}
	var row projectRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		First(&row).Error; err != nil {
		return domain.Project{}, b.store.classifyErr(err)
	}
	return mapProject(row)
}

func (b *repoBundle) UpdateProject(ctx context.Context, scope domain.AuthScope, p domain.Project) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	status := p.Status
	if status == "" {
		status = domain.ProjectStatusActive
	}
	mode := p.NodePolicyMode
	if mode == "" {
		mode = domain.NodePolicyInherit
	}
	req := p.DefaultRequires
	if req == nil {
		req = map[string]string{}
	}
	reqJSON, err := marshalJSONString(req)
	if err != nil {
		return err
	}
	updated := p.UpdatedAt.UTC().UnixNano()
	if p.UpdatedAt.IsZero() {
		updated = time.Now().UTC().UnixNano()
	}
	res := b.w.WithContext(ctx).Model(&projectRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(p.ID)).
		Updates(map[string]any{
			"title":                 p.Title,
			"description":           p.Description,
			"brain_path":            p.BrainPath,
			"status":                string(status),
			"node_policy_mode":      string(mode),
			"default_requires_json": reqJSON,
			"updated_at":            updated,
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) DeleteProject(ctx context.Context, scope domain.AuthScope, id string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		Delete(&projectRow{})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) ListProjectNodeBindings(ctx context.Context, scope domain.AuthScope, projectID string) ([]string, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []projectNodeBindingRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND project_id = ?", scope.TenantID, strings.TrimSpace(projectID)).
		Order("node_id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.NodeID)
	}
	return out, nil
}

func (b *repoBundle) ListSpaceProjectNodeBindings(ctx context.Context, scope domain.AuthScope, spaceID string) (map[string][]string, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []projectNodeBindingRow
	err = b.r.WithContext(ctx).
		Table("project_node_bindings AS b").
		Select("b.tenant_id, b.project_id, b.node_id, b.created_at").
		Joins("JOIN projects AS p ON p.id = b.project_id AND p.tenant_id = b.tenant_id").
		Where("b.tenant_id = ? AND p.space_id = ?", scope.TenantID, strings.TrimSpace(spaceID)).
		Order("b.project_id ASC, b.node_id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make(map[string][]string)
	for _, r := range rows {
		out[r.ProjectID] = append(out[r.ProjectID], r.NodeID)
	}
	return out, nil
}

func (b *repoBundle) ReplaceProjectNodeBindings(ctx context.Context, scope domain.AuthScope, projectID string, nodeIDs []string, now time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	cleanProj := strings.TrimSpace(projectID)
	if err := b.w.WithContext(ctx).
		Where("tenant_id = ? AND project_id = ?", scope.TenantID, cleanProj).
		Delete(&projectNodeBindingRow{}).Error; err != nil {
		return b.store.classifyErr(err)
	}
	ts := now.UTC().UnixNano()
	if now.IsZero() {
		ts = time.Now().UTC().UnixNano()
	}
	dedup := dedupSortedStrings(nodeIDs)
	for _, nid := range dedup {
		row := projectNodeBindingRow{
			TenantID:  scope.TenantID,
			ProjectID: cleanProj,
			NodeID:    nid,
			CreatedAt: ts,
		}
		if err := b.w.WithContext(ctx).Create(&row).Error; err != nil {
			return b.store.classifyErr(err)
		}
	}
	return nil
}

func (b *repoBundle) LinkProjectRepository(ctx context.Context, scope domain.AuthScope, link domain.ProjectRepositoryLink) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	created := link.CreatedAt.UTC().UnixNano()
	if link.CreatedAt.IsZero() {
		created = time.Now().UTC().UnixNano()
	}
	row := projectRepositoryRow{
		TenantID:     scope.TenantID,
		ProjectID:    strings.TrimSpace(link.ProjectID),
		RepositoryID: strings.TrimSpace(link.RepositoryID),
		Alias:        strings.TrimSpace(link.Alias),
		IsPrimary:    boolToInt(link.IsPrimary),
		CreatedAt:    created,
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&row).Error)
}

func (b *repoBundle) UnlinkProjectRepository(ctx context.Context, scope domain.AuthScope, projectID, repositoryID string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).
		Where("tenant_id = ? AND project_id = ? AND repository_id = ?",
			scope.TenantID, strings.TrimSpace(projectID), strings.TrimSpace(repositoryID)).
		Delete(&projectRepositoryRow{})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) ListProjectRepositories(ctx context.Context, scope domain.AuthScope, projectID string) ([]domain.ProjectRepositoryLink, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []projectRepositoryRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND project_id = ?", scope.TenantID, strings.TrimSpace(projectID)).
		Order("is_primary DESC, alias ASC, repository_id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ProjectRepositoryLink, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapProjectRepositoryLink(r))
	}
	return out, nil
}

func (b *repoBundle) ListSpaceProjectRepositories(ctx context.Context, scope domain.AuthScope, spaceID string) (map[string][]domain.ProjectRepositoryLink, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []projectRepositoryRow
	err = b.r.WithContext(ctx).
		Table("project_repositories AS pr").
		Select("pr.tenant_id, pr.project_id, pr.repository_id, pr.alias, pr.is_primary, pr.created_at").
		Joins("JOIN projects AS p ON p.id = pr.project_id AND p.tenant_id = pr.tenant_id").
		Where("pr.tenant_id = ? AND p.space_id = ?", scope.TenantID, strings.TrimSpace(spaceID)).
		Order("pr.project_id ASC, pr.is_primary DESC, pr.alias ASC").
		Find(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make(map[string][]domain.ProjectRepositoryLink)
	for _, r := range rows {
		out[r.ProjectID] = append(out[r.ProjectID], mapProjectRepositoryLink(r))
	}
	return out, nil
}

func (b *repoBundle) CountProjectsForRepository(ctx context.Context, scope domain.AuthScope, repositoryID string) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	var count int64
	if err := b.r.WithContext(ctx).Model(&projectRepositoryRow{}).
		Where("tenant_id = ? AND repository_id = ?", scope.TenantID, strings.TrimSpace(repositoryID)).
		Count(&count).Error; err != nil {
		return 0, b.store.classifyErr(err)
	}
	return count, nil
}

func (b *repoBundle) ListRepositoriesBySpace(ctx context.Context, scope domain.AuthScope, spaceID string) ([]domain.Repository, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []repositoryRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND space_id = ?", scope.TenantID, strings.TrimSpace(spaceID)).
		Order("slug ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Repository, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapRepository(r))
	}
	return out, nil
}

func (b *repoBundle) ListAllRepositories(ctx context.Context, scope domain.AuthScope) ([]domain.Repository, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []repositoryRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ?", scope.TenantID).
		Order("space_id ASC, slug ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Repository, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapRepository(r))
	}
	return out, nil
}

func (b *repoBundle) GetRepository(ctx context.Context, scope domain.AuthScope, id string) (domain.Repository, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Repository{}, err
	}
	var row repositoryRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		First(&row).Error; err != nil {
		return domain.Repository{}, b.store.classifyErr(err)
	}
	return mapRepository(row), nil
}

func (b *repoBundle) FindRepositoryByNormalizedRemote(ctx context.Context, scope domain.AuthScope, spaceID, normalizedRemote string) (domain.Repository, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Repository{}, false, err
	}
	norm := strings.TrimSpace(normalizedRemote)
	if norm == "" {
		return domain.Repository{}, false, nil
	}
	var row repositoryRow
	err = b.r.WithContext(ctx).
		Where("tenant_id = ? AND space_id = ? AND normalized_remote = ?", scope.TenantID, strings.TrimSpace(spaceID), norm).
		Order("created_at ASC, id ASC").
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.Repository{}, false, nil
		}
		return domain.Repository{}, false, b.store.classifyErr(err)
	}
	return mapRepository(row), true, nil
}

func (b *repoBundle) CreateRepository(ctx context.Context, scope domain.AuthScope, r domain.Repository) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if r.ID == "" {
		r.ID = domain.NewID()
	}
	owner := strings.TrimSpace(r.OwnerUserID)
	if owner == "" {
		owner = scope.UserID
	}
	vcs := strings.TrimSpace(r.VCSType)
	if vcs == "" {
		vcs = "git"
	}
	now := time.Now().UTC().UnixNano()
	created, updated := now, now
	if !r.CreatedAt.IsZero() {
		created = r.CreatedAt.UTC().UnixNano()
	}
	if !r.UpdatedAt.IsZero() {
		updated = r.UpdatedAt.UTC().UnixNano()
	}
	tagsJSON := "[]"
	if len(r.ProfileTags) > 0 {
		if raw, mErr := json.Marshal(dedupSortedStrings(r.ProfileTags)); mErr == nil {
			tagsJSON = string(raw)
		}
	}
	row := repositoryRow{
		ID:                  r.ID,
		TenantID:            scope.TenantID,
		SpaceID:             strings.TrimSpace(r.SpaceID),
		OwnerUserID:         owner,
		Slug:                strings.TrimSpace(r.Slug),
		Name:                strings.TrimSpace(r.Name),
		VCSType:             vcs,
		RemoteURL:           strings.TrimSpace(r.RemoteURL),
		NormalizedRemote:    strings.TrimSpace(r.NormalizedRemote),
		DefaultBranch:       strings.TrimSpace(r.DefaultBranch),
		ProfilePath:         strings.TrimSpace(r.ProfilePath),
		ProfileTagsJSON:     tagsJSON,
		ProfileSummary:      strings.TrimSpace(r.ProfileSummary),
		ProfileRevision:     strings.TrimSpace(r.ProfileRevision),
		ProfileNodeID:       strings.TrimSpace(r.ProfileNodeID),
		AutoFetchEnabled:    1,
		LastFetchedAt:       int64PtrFromTime(r.LastFetchedAt),
		LastProfiledAt:      int64PtrFromTime(r.LastProfiledAt),
		LastProfileError:    strings.TrimSpace(r.LastProfileError),
		DeepProfileRevision: strings.TrimSpace(r.DeepProfileRevision),
		DeepProfileStatus:   strings.TrimSpace(r.DeepProfileStatus),
		DeepProfileMatterID: strings.TrimSpace(r.DeepProfileMatterID),
		DeepProfiledAt:      int64PtrFromTime(r.DeepProfiledAt),
		CreatedAt:           created,
		UpdatedAt:           updated,
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&row).Error)
}

func (b *repoBundle) UpdateRepository(ctx context.Context, scope domain.AuthScope, r domain.Repository) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	updated := r.UpdatedAt.UTC().UnixNano()
	if r.UpdatedAt.IsZero() {
		updated = time.Now().UTC().UnixNano()
	}
	vcsType := strings.TrimSpace(r.VCSType)
	if vcsType == "" {
		vcsType = string(domain.RepoVCSGit)
	}
	res := b.w.WithContext(ctx).Model(&repositoryRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(r.ID)).
		Updates(map[string]any{
			"name":              strings.TrimSpace(r.Name),
			"vcs_type":          vcsType,
			"remote_url":        strings.TrimSpace(r.RemoteURL),
			"normalized_remote": strings.TrimSpace(r.NormalizedRemote),
			"default_branch":    strings.TrimSpace(r.DefaultBranch),
			"updated_at":        updated,
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) UpdateRepositoryProfile(ctx context.Context, scope domain.AuthScope, id string, upd domain.RepoProfileUpdate) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	updated := upd.UpdatedAt.UTC().UnixNano()
	if upd.UpdatedAt.IsZero() {
		updated = time.Now().UTC().UnixNano()
	}
	cols := map[string]any{
		"updated_at": updated,
	}
	if upd.ProfilePath != nil {
		cols["profile_path"] = strings.TrimSpace(*upd.ProfilePath)
	}
	if upd.HasProfileTags {
		tags := dedupSortedStrings(upd.ProfileTags)
		raw, mErr := json.Marshal(tags)
		if mErr != nil {
			return fmt.Errorf("sqlite.update_repo_profile.marshal_tags: %w", mErr)
		}
		cols["profile_tags_json"] = string(raw)
	}
	if upd.ProfileSummary != nil {
		cols["profile_summary"] = strings.TrimSpace(*upd.ProfileSummary)
	}
	if upd.ProfileRevision != nil {
		cols["profile_revision"] = strings.TrimSpace(*upd.ProfileRevision)
	}
	if upd.ProfileNodeID != nil {
		cols["profile_node_id"] = strings.TrimSpace(*upd.ProfileNodeID)
	}
	if upd.AutoFetchEnabled != nil {
		cols["auto_fetch_enabled"] = boolToInt(*upd.AutoFetchEnabled)
	}
	if upd.LastFetchedAt != nil {
		ts := upd.LastFetchedAt.UTC().UnixNano()
		cols["last_fetched_at"] = ts
	}
	if upd.LastProfiledAt != nil {
		ts := upd.LastProfiledAt.UTC().UnixNano()
		cols["last_profiled_at"] = ts
	}
	if upd.LastProfileError != nil {
		cols["last_profile_error"] = strings.TrimSpace(*upd.LastProfileError)
	}
	if upd.DeepProfileRevision != nil {
		cols["deep_profile_revision"] = strings.TrimSpace(*upd.DeepProfileRevision)
	}
	if upd.DeepProfileStatus != nil {
		cols["deep_profile_status"] = strings.TrimSpace(*upd.DeepProfileStatus)
	}
	if upd.DeepProfileMatterID != nil {
		cols["deep_profile_matter_id"] = strings.TrimSpace(*upd.DeepProfileMatterID)
	}
	if upd.DeepProfiledAt != nil {
		ts := upd.DeepProfiledAt.UTC().UnixNano()
		cols["deep_profiled_at"] = ts
	}
	res := b.w.WithContext(ctx).Model(&repositoryRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		Updates(cols)
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) DeleteRepository(ctx context.Context, scope domain.AuthScope, id string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		Delete(&repositoryRow{})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) ListRepoNodeBindings(ctx context.Context, scope domain.AuthScope, repositoryID string) ([]domain.RepoNodeBinding, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []repoNodeBindingRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND repository_id = ?", scope.TenantID, strings.TrimSpace(repositoryID)).
		Order("node_id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.RepoNodeBinding, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapRepoNodeBinding(r))
	}
	return out, nil
}

func (b *repoBundle) ListSpaceRepoNodeBindings(ctx context.Context, scope domain.AuthScope, spaceID string) (map[string][]domain.RepoNodeBinding, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []repoNodeBindingRow
	err = b.r.WithContext(ctx).
		Table("repo_node_bindings AS b").
		Select("b.*").
		Joins("JOIN repositories AS r ON r.id = b.repository_id AND r.tenant_id = b.tenant_id").
		Where("b.tenant_id = ? AND r.space_id = ?", scope.TenantID, strings.TrimSpace(spaceID)).
		Order("b.repository_id ASC, b.node_id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make(map[string][]domain.RepoNodeBinding)
	for _, r := range rows {
		out[r.RepositoryID] = append(out[r.RepositoryID], mapRepoNodeBinding(r))
	}
	return out, nil
}

func (b *repoBundle) GetRepoNodeBinding(ctx context.Context, scope domain.AuthScope, repositoryID, nodeID string) (domain.RepoNodeBinding, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.RepoNodeBinding{}, false, err
	}
	var row repoNodeBindingRow
	err = b.r.WithContext(ctx).
		Where("tenant_id = ? AND repository_id = ? AND node_id = ?",
			scope.TenantID, strings.TrimSpace(repositoryID), strings.TrimSpace(nodeID)).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.RepoNodeBinding{}, false, nil
		}
		return domain.RepoNodeBinding{}, false, b.store.classifyErr(err)
	}
	return mapRepoNodeBinding(row), true, nil
}

func (b *repoBundle) UpsertRepoNodeBinding(ctx context.Context, scope domain.AuthScope, binding domain.RepoNodeBinding) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if binding.ID == "" {
		binding.ID = domain.NewID()
	}
	access := binding.AccessMode
	if access == "" {
		access = domain.RepoAccessReadWrite
	}
	status := binding.VerifyStatus
	if status == "" {
		status = domain.RepoVerifyPending
	}
	now := time.Now().UTC().UnixNano()
	created, updated := now, now
	if !binding.CreatedAt.IsZero() {
		created = binding.CreatedAt.UTC().UnixNano()
	}
	if !binding.UpdatedAt.IsZero() {
		updated = binding.UpdatedAt.UTC().UnixNano()
	}
	row := repoNodeBindingRow{
		ID:                    binding.ID,
		TenantID:              scope.TenantID,
		RepositoryID:          strings.TrimSpace(binding.RepositoryID),
		NodeID:                strings.TrimSpace(binding.NodeID),
		MountMode:             string(binding.MountMode),
		LocalPath:             strings.TrimSpace(binding.LocalPath),
		AccessMode:            string(access),
		VerifyStatus:          string(status),
		ResolvedDefaultBranch: strings.TrimSpace(binding.ResolvedDefaultBranch),
		LastError:             binding.LastError,
		VerifiedAt:            int64PtrFromTime(binding.VerifiedAt),
		CreatedAt:             created,
		UpdatedAt:             updated,
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "repository_id"}, {Name: "node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"mount_mode", "local_path", "access_mode", "verify_status",
			"resolved_default_branch", "last_error", "verified_at", "updated_at",
		}),
	}).Create(&row).Error)
}

func (b *repoBundle) DeleteRepoNodeBinding(ctx context.Context, scope domain.AuthScope, repositoryID, nodeID string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).
		Where("tenant_id = ? AND repository_id = ? AND node_id = ?",
			scope.TenantID, strings.TrimSpace(repositoryID), strings.TrimSpace(nodeID)).
		Delete(&repoNodeBindingRow{})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) MarkRepoBindingsFailedForNode(ctx context.Context, scope domain.AuthScope, nodeID, reason string, updatedAt time.Time) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	ts := updatedAt.UTC().UnixNano()
	if updatedAt.IsZero() {
		ts = time.Now().UTC().UnixNano()
	}
	res := b.w.WithContext(ctx).Model(&repoNodeBindingRow{}).
		Where("tenant_id = ? AND node_id = ?", scope.TenantID, strings.TrimSpace(nodeID)).
		Updates(map[string]any{
			"verify_status": string(domain.RepoVerifyFailed),
			"last_error":    reason,
			"updated_at":    ts,
		})
	if res.Error != nil {
		return 0, b.store.classifyErr(res.Error)
	}
	return res.RowsAffected, nil
}

func (b *repoBundle) CreateArtifact(ctx context.Context, scope domain.AuthScope, a domain.Artifact) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if a.ID == "" {
		a.ID = domain.NewID()
	}
	vis := a.Visibility
	if vis == "" {
		vis = domain.VisibilityPrivate
	}
	mt := strings.TrimSpace(a.MediaType)
	if mt == "" {
		mt = "application/octet-stream"
	}
	created := a.CreatedAt.UTC().UnixNano()
	if a.CreatedAt.IsZero() {
		created = time.Now().UTC().UnixNano()
	}
	row := artifactRow{
		ID:          a.ID,
		TenantID:    scope.TenantID,
		SpaceID:     strings.TrimSpace(a.SpaceID),
		ProjectID:   strings.TrimSpace(a.ProjectID),
		MatterID:    strings.TrimSpace(a.MatterID),
		RunID:       strings.TrimSpace(a.RunID),
		Visibility:  string(vis),
		Name:        strings.TrimSpace(a.Name),
		MediaType:   mt,
		BlobRelPath: strings.TrimSpace(a.BlobRelPath),
		SHA256:      strings.TrimSpace(a.SHA256),
		SizeBytes:   a.SizeBytes,
		CreatedAt:   created,
		ExpiresAt:   int64PtrFromTime(a.ExpiresAt),
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&row).Error)
}

func (b *repoBundle) GetArtifact(ctx context.Context, scope domain.AuthScope, id string) (domain.Artifact, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Artifact{}, err
	}
	var row artifactRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		First(&row).Error; err != nil {
		return domain.Artifact{}, b.store.classifyErr(err)
	}
	return mapArtifact(row), nil
}

func (b *repoBundle) ListArtifactsByMatter(ctx context.Context, scope domain.AuthScope, matterID string, limit int) ([]domain.Artifact, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []artifactRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND matter_id = ?", scope.TenantID, strings.TrimSpace(matterID)).
		Order("created_at DESC, id DESC").
		Limit(normalizeLimit(limit)).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Artifact, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapArtifact(r))
	}
	return out, nil
}

func (b *repoBundle) AddArtifactRefs(ctx context.Context, scope domain.AuthScope, ownerKind, ownerID string, artifactIDs []string, createdAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	kind := strings.TrimSpace(ownerKind)
	oid := strings.TrimSpace(ownerID)
	if kind == "" || oid == "" || len(artifactIDs) == 0 {
		return nil
	}
	ts := createdAt.UTC().UnixNano()
	if createdAt.IsZero() {
		ts = time.Now().UTC().UnixNano()
	}
	seen := make(map[string]struct{}, len(artifactIDs))
	for _, raw := range artifactIDs {
		aid := strings.TrimSpace(raw)
		if aid == "" {
			continue
		}
		if _, dup := seen[aid]; dup {
			continue
		}
		seen[aid] = struct{}{}
		if err := b.w.WithContext(ctx).Exec(
			`INSERT OR IGNORE INTO artifact_refs (artifact_id, tenant_id, owner_kind, owner_id, created_at) VALUES (?, ?, ?, ?, ?)`,
			aid, scope.TenantID, kind, oid, ts,
		).Error; err != nil {
			return b.store.classifyErr(err)
		}
	}
	return nil
}

func (b *repoBundle) HasArtifactRef(ctx context.Context, scope domain.AuthScope, ownerKind, ownerID, artifactID string) (bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return false, err
	}
	var cnt int64
	if err := b.r.WithContext(ctx).Raw(
		`SELECT count(1) FROM artifact_refs WHERE tenant_id = ? AND owner_kind = ? AND owner_id = ? AND artifact_id = ?`,
		scope.TenantID, strings.TrimSpace(ownerKind), strings.TrimSpace(ownerID), strings.TrimSpace(artifactID),
	).Scan(&cnt).Error; err != nil {
		return false, b.store.classifyErr(err)
	}
	return cnt > 0, nil
}

func (b *repoBundle) ClearArtifactExpiry(ctx context.Context, scope domain.AuthScope, artifactIDs []string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	clean := make([]string, 0, len(artifactIDs))
	for _, raw := range artifactIDs {
		if id := strings.TrimSpace(raw); id != "" {
			clean = append(clean, id)
		}
	}
	if len(clean) == 0 {
		return nil
	}
	return b.store.classifyErr(b.w.WithContext(ctx).
		Model(&artifactRow{}).
		Where("tenant_id = ? AND id IN ?", scope.TenantID, clean).
		Update("expires_at", nil).Error)
}

func (b *repoBundle) ListExpiredUnreferencedArtifacts(ctx context.Context, now time.Time, limit int) ([]domain.Artifact, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var rows []artifactRow
	if err := b.r.WithContext(ctx).Raw(
		`SELECT a.* FROM artifacts a
		 WHERE a.matter_id = ''
		   AND a.expires_at IS NOT NULL
		   AND a.expires_at <= ?
		   AND NOT EXISTS (SELECT 1 FROM artifact_refs r WHERE r.artifact_id = a.id)
		 ORDER BY a.expires_at ASC
		 LIMIT ?`,
		now.UTC().UnixNano(), limit,
	).Scan(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Artifact, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapArtifact(r))
	}
	return out, nil
}

func (b *repoBundle) DeleteArtifact(ctx context.Context, scope domain.AuthScope, id string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	return b.store.classifyErr(b.w.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		Delete(&artifactRow{}).Error)
}

func mapProject(r projectRow) (domain.Project, error) {
	req := make(map[string]string)
	raw := strings.TrimSpace(r.DefaultRequiresJSON)
	if raw != "" && raw != "null" {
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			return domain.Project{}, fmt.Errorf("sqlite.project.unmarshal_requires %q: %w", r.ID, err)
		}
	}
	status := domain.ProjectStatus(r.Status)
	if status == "" {
		status = domain.ProjectStatusActive
	}
	mode := domain.NodePolicyMode(r.NodePolicyMode)
	if mode == "" {
		mode = domain.NodePolicyInherit
	}
	return domain.Project{
		ID:              r.ID,
		TenantID:        r.TenantID,
		SpaceID:         r.SpaceID,
		OwnerUserID:     r.OwnerUserID,
		Slug:            r.Slug,
		Title:           r.Title,
		Description:     r.Description,
		BrainPath:       r.BrainPath,
		Status:          status,
		NodePolicyMode:  mode,
		DefaultRequires: req,
		CreatedAt:       time.Unix(0, r.CreatedAt).UTC(),
		UpdatedAt:       time.Unix(0, r.UpdatedAt).UTC(),
	}, nil
}

func mapProjectRepositoryLink(r projectRepositoryRow) domain.ProjectRepositoryLink {
	return domain.ProjectRepositoryLink{
		TenantID:     r.TenantID,
		ProjectID:    r.ProjectID,
		RepositoryID: r.RepositoryID,
		Alias:        r.Alias,
		IsPrimary:    r.IsPrimary != 0,
		CreatedAt:    time.Unix(0, r.CreatedAt).UTC(),
	}
}

func mapRepository(r repositoryRow) domain.Repository {
	var tags []string
	if strings.TrimSpace(r.ProfileTagsJSON) != "" {
		if uErr := json.Unmarshal([]byte(r.ProfileTagsJSON), &tags); uErr != nil {
			tags = nil
		}
	}
	return domain.Repository{
		ID:                  r.ID,
		TenantID:            r.TenantID,
		SpaceID:             r.SpaceID,
		OwnerUserID:         r.OwnerUserID,
		Slug:                r.Slug,
		Name:                r.Name,
		VCSType:             r.VCSType,
		RemoteURL:           r.RemoteURL,
		NormalizedRemote:    r.NormalizedRemote,
		DefaultBranch:       r.DefaultBranch,
		ProfilePath:         r.ProfilePath,
		ProfileTags:         tags,
		ProfileSummary:      r.ProfileSummary,
		ProfileRevision:     r.ProfileRevision,
		ProfileNodeID:       r.ProfileNodeID,
		AutoFetchEnabled:    r.AutoFetchEnabled != 0,
		LastFetchedAt:       timePtrFromInt64Ptr(r.LastFetchedAt),
		LastProfiledAt:      timePtrFromInt64Ptr(r.LastProfiledAt),
		LastProfileError:    r.LastProfileError,
		DeepProfileRevision: r.DeepProfileRevision,
		DeepProfileStatus:   r.DeepProfileStatus,
		DeepProfileMatterID: r.DeepProfileMatterID,
		DeepProfiledAt:      timePtrFromInt64Ptr(r.DeepProfiledAt),
		CreatedAt:           time.Unix(0, r.CreatedAt).UTC(),
		UpdatedAt:           time.Unix(0, r.UpdatedAt).UTC(),
	}
}

func mapRepoNodeBinding(r repoNodeBindingRow) domain.RepoNodeBinding {
	return domain.RepoNodeBinding{
		ID:                    r.ID,
		TenantID:              r.TenantID,
		RepositoryID:          r.RepositoryID,
		NodeID:                r.NodeID,
		MountMode:             domain.RepoMountMode(r.MountMode),
		LocalPath:             r.LocalPath,
		AccessMode:            domain.RepoAccessMode(r.AccessMode),
		VerifyStatus:          domain.RepoVerifyStatus(r.VerifyStatus),
		ResolvedDefaultBranch: r.ResolvedDefaultBranch,
		LastError:             r.LastError,
		VerifiedAt:            timePtrFromInt64Ptr(r.VerifiedAt),
		CreatedAt:             time.Unix(0, r.CreatedAt).UTC(),
		UpdatedAt:             time.Unix(0, r.UpdatedAt).UTC(),
	}
}

func mapArtifact(r artifactRow) domain.Artifact {
	return domain.Artifact{
		ID:          r.ID,
		TenantID:    r.TenantID,
		SpaceID:     r.SpaceID,
		ProjectID:   r.ProjectID,
		MatterID:    r.MatterID,
		RunID:       r.RunID,
		Visibility:  domain.Visibility(r.Visibility),
		Name:        r.Name,
		MediaType:   r.MediaType,
		BlobRelPath: r.BlobRelPath,
		SHA256:      r.SHA256,
		SizeBytes:   r.SizeBytes,
		CreatedAt:   time.Unix(0, r.CreatedAt).UTC(),
		ExpiresAt:   timePtrFromInt64Ptr(r.ExpiresAt),
	}
}

func dedupSortedStrings(items []string) []string {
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
	slices.Sort(out)
	return out
}
