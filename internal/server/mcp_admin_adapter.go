package server

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/mcp"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
)

type mcpAdminAdapter struct {
	srv *Server
}

func (a *mcpAdminAdapter) hubID() string {
	if a.srv != nil {
		return a.srv.effectiveHubID()
	}
	return fsroot.DefaultHubID
}

func (a *mcpAdminAdapter) ready() (*Server, error) {
	if a.srv == nil || a.srv.engine == nil || a.srv.store == nil {
		return nil, errors.New("hub admin service unavailable")
	}
	return a.srv, nil
}

func (a *mcpAdminAdapter) ListProjects(ctx context.Context, scope domain.AuthScope, spaceID string, includeArchived bool) ([]mcp.AdminProjectSummary, error) {
	s, err := a.ready()
	if err != nil {
		return nil, err
	}
	views, err := s.engine.ListProjects(ctx, scope, spaceID, includeArchived)
	if err != nil {
		return nil, err
	}
	hubID := a.hubID()
	out := make([]mcp.AdminProjectSummary, 0, len(views))
	for _, v := range views {
		out = append(out, toMCPProjectSummary(hubID, v))
	}
	return out, nil
}

func (a *mcpAdminAdapter) ListRepositories(ctx context.Context, scope domain.AuthScope, spaceID string) ([]mcp.AdminRepositorySummary, error) {
	s, err := a.ready()
	if err != nil {
		return nil, err
	}
	views, err := s.engine.ListRepositories(ctx, scope, spaceID)
	if err != nil {
		return nil, err
	}
	hubID := a.hubID()
	out := make([]mcp.AdminRepositorySummary, 0, len(views))
	for _, v := range views {
		out = append(out, toMCPRepoSummary(hubID, v))
	}
	return out, nil
}

func (a *mcpAdminAdapter) InspectNodePath(ctx context.Context, scope domain.AuthScope, nodeID, localPath string, accessMode domain.RepoAccessMode) (mcp.AdminInspectPathResult, error) {
	s, err := a.ready()
	if err != nil {
		return mcp.AdminInspectPathResult{}, err
	}
	mode := accessMode
	if mode == "" {
		mode = domain.RepoAccessReadOnly
	}
	res, err := s.engine.InspectNodePath(ctx, scope, nodeID, localPath, mode)
	if err != nil {
		return mcp.AdminInspectPathResult{}, err
	}
	return mcp.AdminInspectPathResult{
		OK:                    res.OK,
		VerifyStatus:          res.VerifyStatus,
		VCSType:               res.VCSType,
		DetectedRemoteURL:     res.DetectedRemoteURL,
		CanonicalPath:         res.CanonicalPath,
		Shareable:             res.Shareable,
		ResolvedDefaultBranch: res.ResolvedDefaultBranch,
		ErrorCode:             res.ErrorCode,
		Message:               res.Message,
	}, nil
}

func (a *mcpAdminAdapter) ProbeRepoRemote(ctx context.Context, scope domain.AuthScope, nodeID, remoteURL string, accessMode domain.RepoAccessMode) (mcp.AdminProbeRepoRemoteResult, error) {
	s, err := a.ready()
	if err != nil {
		return mcp.AdminProbeRepoRemoteResult{}, err
	}
	mode := accessMode
	if mode == "" {
		mode = domain.RepoAccessReadOnly
	}
	res, err := s.engine.ProbeRepoRemote(ctx, scope, nodeID, remoteURL, mode)
	if err != nil {
		return mcp.AdminProbeRepoRemoteResult{}, err
	}
	return mcp.AdminProbeRepoRemoteResult{
		OK:                    res.OK,
		VerifyStatus:          res.VerifyStatus,
		NormalizedOrigin:      res.NormalizedOrigin,
		ResolvedDefaultBranch: res.ResolvedDefaultBranch,
		ErrorCode:             res.ErrorCode,
		Message:               res.Message,
	}, nil
}

func (a *mcpAdminAdapter) ListChannels(ctx context.Context, scope domain.AuthScope, callerSpaceID string) ([]mcp.AdminChannelSummary, error) {
	s, err := a.ready()
	if err != nil {
		return nil, err
	}
	items, err := s.store.Channels().ListChannelInstances(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := make([]mcp.AdminChannelSummary, 0, len(items))
	for _, inst := range items {
		sp := s.resolveChannelInstanceSpace(ctx, scope, inst)
		if callerSpaceID != "" && sp != callerSpaceID {
			continue
		}
		out = append(out, s.toMCPChannelSummary(inst, sp))
	}
	return out, nil
}

func (a *mcpAdminAdapter) CreateProject(ctx context.Context, scope domain.AuthScope, in mcp.AdminCreateProjectRequest) (mcp.AdminProjectSummary, error) {
	s, err := a.ready()
	if err != nil {
		return mcp.AdminProjectSummary{}, err
	}
	initRepos := make([]engine.LinkProjectRepositoryInput, 0, len(in.InitialRepositories))
	for _, ir := range in.InitialRepositories {
		initRepos = append(initRepos, engine.LinkProjectRepositoryInput{
			RepositoryID: ir.RepositoryID,
			Alias:        ir.Alias,
			IsPrimary:    ir.IsPrimary,
		})
	}
	res, err := s.engine.CreateProject(ctx, scope, engine.CreateProjectInput{
		SpaceID:             in.SpaceID,
		Slug:                in.Slug,
		Title:               in.Title,
		Description:         in.Description,
		NodePolicyMode:      in.NodePolicyMode,
		ExplicitNodeIDs:     in.ExplicitNodeIDs,
		InitialRepositories: initRepos,
	})
	if err != nil {
		return mcp.AdminProjectSummary{}, err
	}
	return toMCPProjectSummary(a.hubID(), res.Project), nil
}

func (a *mcpAdminAdapter) RegisterRepository(ctx context.Context, scope domain.AuthScope, in mcp.AdminRegisterRepoRequest) (mcp.AdminRegisterRepoResult, error) {
	s, err := a.ready()
	if err != nil {
		return mcp.AdminRegisterRepoResult{}, err
	}
	isDirReq := strings.TrimSpace(in.VCSType) == string(domain.RepoVCSDirectory)
	bindings := make([]engine.RepoBindingSpec, 0, len(in.Bindings))
	for _, b := range in.Bindings {
		mode := b.AccessMode
		if isDirReq {
			if mode == domain.RepoAccessReadWrite {
				return mcp.AdminRegisterRepoResult{}, fmt.Errorf("%w: writable plain directory mounts require explicit owner registration via Web UI or CLI", domain.ErrForbidden)
			}
			mode = domain.RepoAccessReadOnly
		} else if mode == "" {
			mode = domain.RepoAccessReadWrite
		}
		bindings = append(bindings, engine.RepoBindingSpec{
			NodeID:       b.NodeID,
			MountMode:    b.MountMode,
			LocalPath:    b.LocalPath,
			AccessMode:   mode,
			AllowPending: b.AllowPending,
		})
	}
	res, err := s.engine.CreateRepository(ctx, scope, engine.CreateRepositoryInput{
		SpaceID:                     in.SpaceID,
		Slug:                        in.Slug,
		Name:                        in.Name,
		VCSType:                     in.VCSType,
		RemoteURL:                   in.RemoteURL,
		DefaultBranch:               in.DefaultBranch,
		InitialBindings:             bindings,
		ReuseIfRemoteExists:         in.ReuseIfRemoteExists,
		ProjectID:                   in.ProjectID,
		Alias:                       in.Alias,
		IsPrimary:                   in.IsPrimary,
		DisallowWritableDirectories: true,
	})
	if err != nil {
		return mcp.AdminRegisterRepoResult{}, err
	}
	return mcp.AdminRegisterRepoResult{
		Repository: toMCPRepoSummary(a.hubID(), res.Repository),
		Reused:     res.Reused,
	}, nil
}

func (a *mcpAdminAdapter) LinkProjectRepository(ctx context.Context, scope domain.AuthScope, callerSpaceID, projectID, repositoryID, alias string, isPrimary bool) (mcp.AdminProjectSummary, error) {
	s, err := a.ready()
	if err != nil {
		return mcp.AdminProjectSummary{}, err
	}
	proj, err := s.store.Projects().GetProject(ctx, scope, strings.TrimSpace(projectID))
	if err != nil {
		return mcp.AdminProjectSummary{}, err
	}
	if callerSpaceID != "" && proj.SpaceID != callerSpaceID {
		return mcp.AdminProjectSummary{}, fmt.Errorf("%w: cross-space project modification denied", domain.ErrForbidden)
	}
	res, err := s.engine.LinkProjectRepository(ctx, scope, proj.ID, engine.LinkProjectRepositoryInput{
		RepositoryID: repositoryID,
		Alias:        alias,
		IsPrimary:    isPrimary,
	})
	if err != nil {
		return mcp.AdminProjectSummary{}, err
	}
	return toMCPProjectSummary(a.hubID(), res.Project), nil
}

func (a *mcpAdminAdapter) UnlinkProjectRepository(ctx context.Context, scope domain.AuthScope, callerSpaceID, projectID, repositoryID string) (mcp.AdminProjectSummary, error) {
	s, err := a.ready()
	if err != nil {
		return mcp.AdminProjectSummary{}, err
	}
	proj, err := s.store.Projects().GetProject(ctx, scope, strings.TrimSpace(projectID))
	if err != nil {
		return mcp.AdminProjectSummary{}, err
	}
	if callerSpaceID != "" && proj.SpaceID != callerSpaceID {
		return mcp.AdminProjectSummary{}, fmt.Errorf("%w: cross-space project modification denied", domain.ErrForbidden)
	}
	view, err := s.engine.UnlinkProjectRepository(ctx, scope, proj.ID, repositoryID)
	if err != nil {
		return mcp.AdminProjectSummary{}, err
	}
	return toMCPProjectSummary(a.hubID(), view), nil
}

func (a *mcpAdminAdapter) VerifyRepoBinding(ctx context.Context, scope domain.AuthScope, callerSpaceID, repositoryID, nodeID string) (mcp.AdminBindingSummary, error) {
	s, err := a.ready()
	if err != nil {
		return mcp.AdminBindingSummary{}, err
	}
	repo, err := s.store.Repositories().GetRepository(ctx, scope, strings.TrimSpace(repositoryID))
	if err != nil {
		return mcp.AdminBindingSummary{}, err
	}
	if callerSpaceID != "" && repo.SpaceID != callerSpaceID {
		return mcp.AdminBindingSummary{}, fmt.Errorf("%w: cross-space repository verification denied", domain.ErrForbidden)
	}
	binding, err := s.engine.VerifyRepositoryNodeBinding(ctx, scope, repo.ID, nodeID)
	if err != nil {
		return mcp.AdminBindingSummary{}, err
	}
	return toMCPBindingSummary(a.hubID(), repo, binding), nil
}

func (a *mcpAdminAdapter) UpdateChannelRouting(ctx context.Context, scope domain.AuthScope, callerSpaceID, callerThreadID string, in mcp.AdminUpdateChannelRoutingRequest) (mcp.AdminChannelSummary, error) {
	s, err := a.ready()
	if err != nil {
		return mcp.AdminChannelSummary{}, err
	}
	if callerThreadID != "" {
		bindings, bErr := s.store.Routing().ListChannelBindingsByThread(ctx, scope, callerThreadID)
		if bErr != nil {
			return mcp.AdminChannelSummary{}, bErr
		}
		for _, b := range bindings {
			if strings.EqualFold(strings.TrimSpace(b.ChatType), "group") {
				return mcp.AdminChannelSummary{}, fmt.Errorf("%w: channel routing cannot be modified from a group chat", domain.ErrForbidden)
			}
		}
	}
	inst, err := s.store.Channels().GetChannelInstance(ctx, scope, strings.TrimSpace(in.InstanceID))
	if err != nil {
		return mcp.AdminChannelSummary{}, err
	}
	instSpace := s.resolveChannelInstanceSpace(ctx, scope, inst)
	if callerSpaceID != "" && instSpace != callerSpaceID {
		return mcp.AdminChannelSummary{}, fmt.Errorf("%w: cross-space channel modification denied", domain.ErrForbidden)
	}
	cfg := make(map[string]any)
	if len(inst.ConfigJSON) > 0 {
		if uErr := json.Unmarshal(inst.ConfigJSON, &cfg); uErr != nil {
			cfg = make(map[string]any)
		}
	}
	prevP2PMode := normalizedChannelP2PMode(cfg)
	nextP2PMode := prevP2PMode
	if in.P2PMode != nil {
		raw := strings.ToLower(strings.TrimSpace(*in.P2PMode))
		if raw != "main" && raw != "dedicated" {
			return mcp.AdminChannelSummary{}, fmt.Errorf("%w: p2p_mode must be 'main' or 'dedicated'", domain.ErrInvalidInput)
		}
		cfg["p2p_mode"] = raw
		nextP2PMode = raw
	}
	if in.Enabled != nil {
		inst.Enabled = *in.Enabled
	}
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		return mcp.AdminChannelSummary{}, fmt.Errorf("encode channel config: %w", err)
	}
	inst.ConfigJSON = cfgBytes
	inst.UpdatedAt = time.Now().UTC()
	if err := s.store.Channels().UpdateChannelInstance(ctx, scope, inst); err != nil {
		return mcp.AdminChannelSummary{}, err
	}
	effectivePrev := prevP2PMode
	if in.ResetP2PBindings && prevP2PMode == nextP2PMode {
		effectivePrev = ""
	}
	s.reconcileChannelP2PRoutingOnUpdate(ctx, scope, inst, instSpace, inst.MaskID, effectivePrev, nextP2PMode)
	if s.channels != nil {
		if inst.Mode == domain.ChannelModeManaged && inst.Enabled {
			if syncErr := s.channels.SyncInstance(ctx, inst); syncErr != nil {
				s.recordChannelStateBestEffort(ctx, scope, inst.ID, domain.ChannelStatusError, syncErr.Error())
				inst.Status = domain.ChannelStatusError
				inst.LastError = syncErr.Error()
			}
		} else if stopErr := s.channels.StopInstance(ctx, inst.ID); stopErr != nil {
			obs.Logger(ctx).Warn("stop channel instance via mcp failed", "instance_id", inst.ID, "err", stopErr)
		} else {
			s.recordChannelStateBestEffort(ctx, scope, inst.ID, domain.ChannelStatusStopped, "")
			inst.Status = domain.ChannelStatusStopped
			inst.LastError = ""
		}
	}
	return s.toMCPChannelSummary(inst, instSpace), nil
}

func (s *Server) toMCPChannelSummary(inst domain.ChannelInstance, spaceID string) mcp.AdminChannelSummary {
	var cfg map[string]any
	if len(inst.ConfigJSON) > 0 {
		if err := json.Unmarshal(inst.ConfigJSON, &cfg); err != nil {
			cfg = nil
		}
	}
	return mcp.AdminChannelSummary{
		ID:          inst.ID,
		PluginID:    inst.PluginID,
		InstanceKey: inst.InstanceKey,
		DisplayName: inst.DisplayName,
		MaskID:      inst.MaskID,
		SpaceID:     spaceID,
		P2PMode:     normalizedChannelP2PMode(cfg),
		Mode:        inst.Mode,
		Enabled:     inst.Enabled,
		Status:      inst.Status,
		LastError:   inst.LastError,
	}
}

func toMCPBindingSummary(hubID string, repo domain.Repository, b domain.RepoNodeBinding) mcp.AdminBindingSummary {
	return mcp.AdminBindingSummary{
		NodeID:                b.NodeID,
		MountMode:             b.MountMode,
		LocalPath:             b.LocalPath,
		EffectivePathHint:     domain.EffectiveRepoBindingPathHint(hubID, repo, b),
		AccessMode:            b.AccessMode,
		VerifyStatus:          b.VerifyStatus,
		ResolvedDefaultBranch: b.ResolvedDefaultBranch,
		LastError:             b.LastError,
	}
}

func toMCPRepoSummary(hubID string, v engine.RepositoryView) mcp.AdminRepositorySummary {
	bindings := make([]mcp.AdminBindingSummary, 0, len(v.Bindings))
	for _, b := range v.Bindings {
		bindings = append(bindings, toMCPBindingSummary(hubID, v.Repository, b))
	}
	linked := make([]mcp.AdminLinkedProjectSummary, 0, len(v.LinkedProjects))
	for _, lp := range v.LinkedProjects {
		linked = append(linked, mcp.AdminLinkedProjectSummary{
			ProjectID: lp.ProjectID,
			Title:     lp.Title,
			Slug:      lp.Slug,
			Alias:     lp.Alias,
			IsPrimary: lp.IsPrimary,
		})
	}
	return mcp.AdminRepositorySummary{
		ID:               v.Repository.ID,
		SpaceID:          v.Repository.SpaceID,
		Slug:             v.Repository.Slug,
		Name:             v.Repository.Name,
		VCSType:          v.Repository.VCSType,
		RemoteURL:        v.Repository.RemoteURL,
		NormalizedRemote: v.Repository.NormalizedRemote,
		DefaultBranch:    v.Repository.DefaultBranch,
		Bindings:         bindings,
		LinkedProjects:   linked,
	}
}

func toMCPProjectSummary(hubID string, v engine.ProjectView) mcp.AdminProjectSummary {
	repos := make([]mcp.AdminProjectRepoSummary, 0, len(v.Repositories))
	for _, r := range v.Repositories {
		bs := make([]mcp.AdminBindingSummary, 0, len(r.Bindings))
		for _, b := range r.Bindings {
			bs = append(bs, toMCPBindingSummary(hubID, r.Repository, b))
		}
		repos = append(repos, mcp.AdminProjectRepoSummary{
			RepositoryID: r.Link.RepositoryID,
			Slug:         r.Repository.Slug,
			Name:         r.Repository.Name,
			Alias:        r.Link.Alias,
			VCSType:      r.Repository.VCSType,
			IsPrimary:    r.Link.IsPrimary,
			RemoteURL:    r.Repository.RemoteURL,
			Bindings:     bs,
		})
	}
	return mcp.AdminProjectSummary{
		ID:               v.Project.ID,
		SpaceID:          v.Project.SpaceID,
		Slug:             v.Project.Slug,
		Title:            v.Project.Title,
		Description:      v.Project.Description,
		Status:           v.Project.Status,
		NodePolicyMode:   v.Project.NodePolicyMode,
		EffectiveNodeIDs: nonNilStrSlice(v.NodeBinding.EffectiveNodeIDs),
		Repositories:     repos,
	}
}
