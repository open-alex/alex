package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/open-alex/alex/internal/domain"
)

// AdminBindingSummary describes one Repository-to-Node binding returned by self-admin MCP tools.
type AdminBindingSummary struct {
	NodeID                string                  `json:"node_id"`
	MountMode             domain.RepoMountMode    `json:"mount_mode"`
	LocalPath             string                  `json:"local_path,omitempty"`
	EffectivePathHint     string                  `json:"effective_path_hint,omitempty"`
	AccessMode            domain.RepoAccessMode   `json:"access_mode"`
	VerifyStatus          domain.RepoVerifyStatus `json:"verify_status"`
	ResolvedDefaultBranch string                  `json:"resolved_default_branch,omitempty"`
	LastError             string                  `json:"last_error,omitempty"`
}

// AdminLinkedProjectSummary identifies one Project referencing a Repository.
type AdminLinkedProjectSummary struct {
	ProjectID string `json:"project_id"`
	Title     string `json:"title"`
	Slug      string `json:"slug"`
	Alias     string `json:"alias"`
	IsPrimary bool   `json:"is_primary"`
}

// AdminRepositorySummary is the structured Repository view exposed over self-admin MCP tools.
type AdminRepositorySummary struct {
	ID               string                      `json:"id"`
	SpaceID          string                      `json:"space_id"`
	Slug             string                      `json:"slug"`
	Name             string                      `json:"name"`
	VCSType          string                      `json:"vcs_type"`
	RemoteURL        string                      `json:"remote_url,omitempty"`
	NormalizedRemote string                      `json:"normalized_remote,omitempty"`
	DefaultBranch    string                      `json:"default_branch,omitempty"`
	Bindings         []AdminBindingSummary       `json:"bindings"`
	LinkedProjects   []AdminLinkedProjectSummary `json:"linked_projects"`
}

// AdminProjectRepoSummary summarizes one Repository linked inside a Project.
type AdminProjectRepoSummary struct {
	RepositoryID string                `json:"repository_id"`
	Slug         string                `json:"slug"`
	Name         string                `json:"name"`
	Alias        string                `json:"alias"`
	VCSType      string                `json:"vcs_type"`
	IsPrimary    bool                  `json:"is_primary"`
	RemoteURL    string                `json:"remote_url,omitempty"`
	Bindings     []AdminBindingSummary `json:"bindings"`
}

// AdminProjectSummary is the structured Project view exposed over self-admin MCP tools.
type AdminProjectSummary struct {
	ID               string                    `json:"id"`
	SpaceID          string                    `json:"space_id"`
	Slug             string                    `json:"slug"`
	Title            string                    `json:"title"`
	Description      string                    `json:"description,omitempty"`
	Status           domain.ProjectStatus      `json:"status"`
	NodePolicyMode   domain.NodePolicyMode     `json:"node_policy_mode"`
	EffectiveNodeIDs []string                  `json:"effective_node_ids"`
	Repositories     []AdminProjectRepoSummary `json:"repositories"`
}

// AdminInspectPathResult reports the non-mutating probe outcome for a Node local directory.
type AdminInspectPathResult struct {
	OK                    bool                    `json:"ok"`
	VerifyStatus          domain.RepoVerifyStatus `json:"verify_status"`
	VCSType               string                  `json:"vcs_type,omitempty"`
	DetectedRemoteURL     string                  `json:"detected_remote_url,omitempty"`
	CanonicalPath         string                  `json:"canonical_path,omitempty"`
	Shareable             bool                    `json:"shareable,omitempty"`
	ResolvedDefaultBranch string                  `json:"resolved_default_branch,omitempty"`
	ErrorCode             string                  `json:"error_code,omitempty"`
	Message               string                  `json:"message,omitempty"`
}

// AdminChannelSummary describes one channel plugin instance without exposing any secret or credential.
type AdminChannelSummary struct {
	ID          string               `json:"id"`
	PluginID    string               `json:"plugin_id"`
	InstanceKey string               `json:"instance_key"`
	DisplayName string               `json:"display_name"`
	MaskID      string               `json:"mask_id,omitempty"`
	SpaceID     string               `json:"space_id"`
	P2PMode     string               `json:"p2p_mode"`
	Mode        domain.ChannelMode   `json:"mode"`
	Enabled     bool                 `json:"enabled"`
	Status      domain.ChannelStatus `json:"status"`
	LastError   string               `json:"last_error,omitempty"`
}

// AdminInitialRepoLink specifies one initial Repository link during project creation.
type AdminInitialRepoLink struct {
	RepositoryID string `json:"repository_id" jsonschema:"Repository ID inside the same Space."`
	Alias        string `json:"alias,omitempty" jsonschema:"Optional project-unique alias (defaults to repository slug)."`
	IsPrimary    bool   `json:"is_primary,omitempty" jsonschema:"Marks this repository as primary for the project."`
}

// AdminCreateProjectRequest defines parameters for alex_create_project.
type AdminCreateProjectRequest struct {
	SpaceID             string                 `json:"space_id,omitempty" jsonschema:"Target Space ID (defaults to current run Space; cross-space access is rejected)."`
	Slug                string                 `json:"slug" jsonschema:"Immutable lowercase URL-safe project slug."`
	Title               string                 `json:"title" jsonschema:"Human-readable project title (1..120 chars)."`
	Description         string                 `json:"description,omitempty" jsonschema:"Optional project description."`
	NodePolicyMode      domain.NodePolicyMode  `json:"node_policy_mode,omitempty" jsonschema:"Node policy: inherit (default), all, or explicit."`
	ExplicitNodeIDs     []string               `json:"explicit_node_ids,omitempty" jsonschema:"Node IDs when node_policy_mode is explicit."`
	InitialRepositories []AdminInitialRepoLink `json:"initial_repositories,omitempty" jsonschema:"Optional existing same-space repositories to link atomically."`
}

// AdminRepoBindingInput defines one Node binding when registering a Repository via MCP.
type AdminRepoBindingInput struct {
	NodeID       string                `json:"node_id" jsonschema:"Registered target compute node ID."`
	MountMode    domain.RepoMountMode  `json:"mount_mode" jsonschema:"attached (existing host path) or managed (Hub-managed bare mirror clone)."`
	LocalPath    string                `json:"local_path,omitempty" jsonschema:"Absolute host path when mount_mode is attached."`
	AccessMode   domain.RepoAccessMode `json:"access_mode,omitempty" jsonschema:"read_write (default) or read_only."`
	AllowPending bool                  `json:"allow_pending,omitempty" jsonschema:"Allow saving as pending when the node is offline or lacks verify support."`
}

// AdminRegisterRepoRequest defines parameters for alex_register_repository.
type AdminRegisterRepoRequest struct {
	SpaceID             string                  `json:"space_id,omitempty" jsonschema:"Target Space ID (defaults to current run Space; cross-space access is rejected)."`
	Slug                string                  `json:"slug" jsonschema:"Lowercase slug unique within the Space."`
	Name                string                  `json:"name,omitempty" jsonschema:"Display name (defaults to slug)."`
	VCSType             string                  `json:"vcs_type,omitempty" jsonschema:"Optional: git, directory, or empty to auto-detect on attached bindings."`
	RemoteURL           string                  `json:"remote_url,omitempty" jsonschema:"SSH or HTTPS Git remote URL without embedded credentials."`
	DefaultBranch       string                  `json:"default_branch,omitempty" jsonschema:"Optional default branch override."`
	Bindings            []AdminRepoBindingInput `json:"bindings" jsonschema:"At least one compute node binding."`
	ReuseIfRemoteExists bool                    `json:"reuse_if_remote_exists,omitempty" jsonschema:"Reuse an existing repository in the same Space matching remote_url."`
	ProjectID           string                  `json:"project_id,omitempty" jsonschema:"Optional same-space project ID to link atomically."`
	Alias               string                  `json:"alias,omitempty" jsonschema:"Optional alias inside project_id (defaults to slug)."`
	IsPrimary           bool                    `json:"is_primary,omitempty" jsonschema:"Marks the link as primary inside project_id."`
}

// AdminRegisterRepoResult returns the registered (or reused) Repository and whether reuse occurred.
type AdminRegisterRepoResult struct {
	Repository AdminRepositorySummary `json:"repository"`
	Reused     bool                   `json:"reused"`
}

// AdminUpdateChannelRoutingRequest defines non-secret routing updates for alex_update_channel_routing.
type AdminUpdateChannelRoutingRequest struct {
	InstanceID       string  `json:"instance_id" jsonschema:"Channel instance ID (from alex_list_channels)."`
	P2PMode          *string `json:"p2p_mode,omitempty" jsonschema:"Optional DM routing mode: main or dedicated."`
	ResetP2PBindings bool    `json:"reset_p2p_bindings,omitempty" jsonschema:"When true, clear existing root (non-threaded) DM bindings so the next message rebinds cleanly."`
	Enabled          *bool   `json:"enabled,omitempty" jsonschema:"Optional toggle to enable or pause this channel instance."`
}

// HubAdminPort supplies Space-scoped, non-destructive Hub self-management operations for private MCP tools.
// Destructive deletion and secret read/write endpoints are intentionally excluded.
type HubAdminPort interface {
	ListProjects(ctx context.Context, scope domain.AuthScope, spaceID string, includeArchived bool) ([]AdminProjectSummary, error)
	ListRepositories(ctx context.Context, scope domain.AuthScope, spaceID string) ([]AdminRepositorySummary, error)
	InspectNodePath(ctx context.Context, scope domain.AuthScope, nodeID, localPath string, accessMode domain.RepoAccessMode) (AdminInspectPathResult, error)
	ProbeRepoRemote(ctx context.Context, scope domain.AuthScope, nodeID, remoteURL string, accessMode domain.RepoAccessMode) (AdminProbeRepoRemoteResult, error)
	ListChannels(ctx context.Context, scope domain.AuthScope, callerSpaceID string) ([]AdminChannelSummary, error)
	CreateProject(ctx context.Context, scope domain.AuthScope, in AdminCreateProjectRequest) (AdminProjectSummary, error)
	RegisterRepository(ctx context.Context, scope domain.AuthScope, in AdminRegisterRepoRequest) (AdminRegisterRepoResult, error)
	LinkProjectRepository(ctx context.Context, scope domain.AuthScope, callerSpaceID, projectID, repositoryID, alias string, isPrimary bool) (AdminProjectSummary, error)
	UnlinkProjectRepository(ctx context.Context, scope domain.AuthScope, callerSpaceID, projectID, repositoryID string) (AdminProjectSummary, error)
	VerifyRepoBinding(ctx context.Context, scope domain.AuthScope, callerSpaceID, repositoryID, nodeID string) (AdminBindingSummary, error)
	UpdateChannelRouting(ctx context.Context, scope domain.AuthScope, callerSpaceID, callerThreadID string, in AdminUpdateChannelRoutingRequest) (AdminChannelSummary, error)
}

func (g *Gateway) registerAdminTools(srv *sdkmcp.Server, isAllowed func(string) bool) {
	if g.deps.Admin == nil {
		return
	}
	if isAllowed("alex_list_projects") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_list_projects",
			Description: "List Projects in the current Space together with their node policies and linked directories/repositories.",
		}, g.toolListProjects)
	}
	if isAllowed("alex_list_repositories") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_list_repositories",
			Description: "List registered directories and Git repositories in the current Space, including per-node bindings, effective_path_hint, and linked projects.",
		}, g.toolListRepositories)
	}
	if isAllowed("alex_inspect_node_path") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_inspect_node_path",
			Description: "Non-mutating probe of an absolute host path on a compute node to detect whether it is a Git repo (with optional remote/branch) or a plain directory.",
		}, g.toolInspectNodePath)
	}
	if isAllowed("alex_probe_repo_remote") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_probe_repo_remote",
			Description: "Non-mutating host-side Git remote reachability probe (git ls-remote) executed outside the agent OS sandbox on an online compute node. ALWAYS use this (or alex_verify_repo_binding) instead of shell git ls-remote when verifying SSH/HTTPS repository access, because agent sandboxes physically mask ~/.ssh and Git credentials.",
		}, g.toolProbeRepoRemote)
	}
	if isAllowed("alex_list_channels") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_list_channels",
			Description: "List redacted IM channel instances visible to the current Space (including p2p_mode, bound mask_id, enabled flag, and status; secrets are never returned).",
		}, g.toolListChannels)
	}
	if isAllowed("alex_create_project") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_create_project",
			Description: "Create a new Project in the current Space and optionally link existing same-space directories/repositories atomically.",
		}, g.toolCreateProject)
	}
	if isAllowed("alex_register_repository") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_register_repository",
			Description: "Register a directory or Git repository in the current Space with one or more node bindings (attached local path or managed bare mirror), optionally linking it to a same-space Project. Verification runs on the target Node host outside the agent sandbox (with real host SSH keys); do not rely on in-sandbox shell git ls-remote.",
		}, g.toolRegisterRepository)
	}
	if isAllowed("alex_link_project_repository") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_link_project_repository",
			Description: "Link an existing directory or repository from the current Space pool into a same-space Project under a unique alias.",
		}, g.toolLinkProjectRepository)
	}
	if isAllowed("alex_unlink_project_repository") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_unlink_project_repository",
			Description: "Unlink a directory or repository from a same-space Project (keeps the entry in the Space pool and never deletes host files).",
		}, g.toolUnlinkProjectRepository)
	}
	if isAllowed("alex_verify_repo_binding") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_verify_repo_binding",
			Description: "Re-verify access, default branch, and remote origin for one repository binding on a target compute node in the current Space (runs on the Node host outside the agent sandbox with host SSH keys).",
		}, g.toolVerifyRepoBinding)
	}
	if isAllowed("alex_update_channel_routing") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_update_channel_routing",
			Description: "Update non-secret routing settings (p2p_mode, reset_p2p_bindings, enabled) for a channel instance bound to the current Space. Denied in group chats; cannot modify tokens or secrets.",
		}, g.toolUpdateChannelRouting)
	}
}

func resolveAdminSpace(rc RunContext, requested string) (string, error) {
	spaceID, err := enforceStrictSpace(rc, requested)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(spaceID) == "" {
		return domain.DefaultSpaceID, nil
	}
	return spaceID, nil
}

type listProjectsToolInput struct {
	SpaceID         string `json:"space_id,omitempty"`
	IncludeArchived bool   `json:"include_archived,omitempty"`
}

type listProjectsToolOutput struct {
	Projects []AdminProjectSummary `json:"projects"`
}

func (g *Gateway) toolListProjects(ctx context.Context, _ *sdkmcp.CallToolRequest, in listProjectsToolInput) (*sdkmcp.CallToolResult, listProjectsToolOutput, error) {
	const name = "alex_list_projects"
	auth, rc, start := authFromContext(ctx), runContextFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, listProjectsToolOutput{}, errors.New("hub admin port unavailable")
	}
	spaceID, err := resolveAdminSpace(rc, in.SpaceID)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "denied", start)
		return nil, listProjectsToolOutput{}, err
	}
	items, err := g.deps.Admin.ListProjects(ctx, auth.scope, spaceID, in.IncludeArchived)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, listProjectsToolOutput{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, listProjectsToolOutput{Projects: items}, nil
}

type listReposToolInput struct {
	SpaceID string `json:"space_id,omitempty"`
}

type listReposToolOutput struct {
	Repositories []AdminRepositorySummary `json:"repositories"`
}

func (g *Gateway) toolListRepositories(ctx context.Context, _ *sdkmcp.CallToolRequest, in listReposToolInput) (*sdkmcp.CallToolResult, listReposToolOutput, error) {
	const name = "alex_list_repositories"
	auth, rc, start := authFromContext(ctx), runContextFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, listReposToolOutput{}, errors.New("hub admin port unavailable")
	}
	spaceID, err := resolveAdminSpace(rc, in.SpaceID)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "denied", start)
		return nil, listReposToolOutput{}, err
	}
	items, err := g.deps.Admin.ListRepositories(ctx, auth.scope, spaceID)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, listReposToolOutput{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, listReposToolOutput{Repositories: items}, nil
}

type inspectNodePathToolInput struct {
	NodeID     string                `json:"node_id"`
	LocalPath  string                `json:"local_path"`
	AccessMode domain.RepoAccessMode `json:"access_mode,omitempty"`
}

func (g *Gateway) toolInspectNodePath(ctx context.Context, _ *sdkmcp.CallToolRequest, in inspectNodePathToolInput) (*sdkmcp.CallToolResult, AdminInspectPathResult, error) {
	const name = "alex_inspect_node_path"
	auth, start := authFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminInspectPathResult{}, errors.New("hub admin port unavailable")
	}
	res, err := g.deps.Admin.InspectNodePath(ctx, auth.scope, in.NodeID, in.LocalPath, in.AccessMode)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminInspectPathResult{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, res, nil
}

// AdminProbeRepoRemoteResult summarizes a host-side non-mutating Git remote probe on a compute node.
type AdminProbeRepoRemoteResult struct {
	OK                    bool                    `json:"ok"`
	VerifyStatus          domain.RepoVerifyStatus `json:"verify_status"`
	NormalizedOrigin      string                  `json:"normalized_origin,omitempty"`
	ResolvedDefaultBranch string                  `json:"resolved_default_branch,omitempty"`
	ErrorCode             string                  `json:"error_code,omitempty"`
	Message               string                  `json:"message,omitempty"`
}

type probeRepoRemoteToolInput struct {
	NodeID     string                `json:"node_id"`
	RemoteURL  string                `json:"remote_url"`
	AccessMode domain.RepoAccessMode `json:"access_mode,omitempty"`
}

func (g *Gateway) toolProbeRepoRemote(ctx context.Context, _ *sdkmcp.CallToolRequest, in probeRepoRemoteToolInput) (*sdkmcp.CallToolResult, AdminProbeRepoRemoteResult, error) {
	const name = "alex_probe_repo_remote"
	auth, start := authFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminProbeRepoRemoteResult{}, errors.New("hub admin port unavailable")
	}
	res, err := g.deps.Admin.ProbeRepoRemote(ctx, auth.scope, in.NodeID, in.RemoteURL, in.AccessMode)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminProbeRepoRemoteResult{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, res, nil
}

type listChannelsToolInput struct{}

type listChannelsToolOutput struct {
	Channels []AdminChannelSummary `json:"channels"`
}

func (g *Gateway) toolListChannels(ctx context.Context, _ *sdkmcp.CallToolRequest, _ listChannelsToolInput) (*sdkmcp.CallToolResult, listChannelsToolOutput, error) {
	const name = "alex_list_channels"
	auth, rc, start := authFromContext(ctx), runContextFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, listChannelsToolOutput{}, errors.New("hub admin port unavailable")
	}
	items, err := g.deps.Admin.ListChannels(ctx, auth.scope, strings.TrimSpace(rc.SpaceID))
	if err != nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, listChannelsToolOutput{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, listChannelsToolOutput{Channels: items}, nil
}

func (g *Gateway) toolCreateProject(ctx context.Context, _ *sdkmcp.CallToolRequest, in AdminCreateProjectRequest) (*sdkmcp.CallToolResult, AdminProjectSummary, error) {
	const name = "alex_create_project"
	auth, rc, start := authFromContext(ctx), runContextFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminProjectSummary{}, errors.New("hub admin port unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric(name, auth.vis, "denied", start)
		return nil, AdminProjectSummary{}, fmt.Errorf("%s denied in read-only run: %w", name, domain.ErrForbidden)
	}
	spaceID, err := resolveAdminSpace(rc, in.SpaceID)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "denied", start)
		return nil, AdminProjectSummary{}, err
	}
	in.SpaceID = spaceID
	out, err := g.deps.Admin.CreateProject(ctx, auth.scope, in)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminProjectSummary{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, out, nil
}

func (g *Gateway) toolRegisterRepository(ctx context.Context, _ *sdkmcp.CallToolRequest, in AdminRegisterRepoRequest) (*sdkmcp.CallToolResult, AdminRegisterRepoResult, error) {
	const name = "alex_register_repository"
	auth, rc, start := authFromContext(ctx), runContextFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminRegisterRepoResult{}, errors.New("hub admin port unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric(name, auth.vis, "denied", start)
		return nil, AdminRegisterRepoResult{}, fmt.Errorf("%s denied in read-only run: %w", name, domain.ErrForbidden)
	}
	spaceID, err := resolveAdminSpace(rc, in.SpaceID)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "denied", start)
		return nil, AdminRegisterRepoResult{}, err
	}
	if len(in.Bindings) == 0 {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminRegisterRepoResult{}, fmt.Errorf("%w: bindings must contain at least one node binding", domain.ErrInvalidInput)
	}
	in.SpaceID = spaceID
	out, err := g.deps.Admin.RegisterRepository(ctx, auth.scope, in)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminRegisterRepoResult{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, out, nil
}

type linkProjectRepoToolInput struct {
	ProjectID    string `json:"project_id"`
	RepositoryID string `json:"repository_id"`
	Alias        string `json:"alias,omitempty"`
	IsPrimary    bool   `json:"is_primary,omitempty"`
}

func (g *Gateway) toolLinkProjectRepository(ctx context.Context, _ *sdkmcp.CallToolRequest, in linkProjectRepoToolInput) (*sdkmcp.CallToolResult, AdminProjectSummary, error) {
	const name = "alex_link_project_repository"
	auth, rc, start := authFromContext(ctx), runContextFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminProjectSummary{}, errors.New("hub admin port unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric(name, auth.vis, "denied", start)
		return nil, AdminProjectSummary{}, fmt.Errorf("%s denied in read-only run: %w", name, domain.ErrForbidden)
	}
	out, err := g.deps.Admin.LinkProjectRepository(ctx, auth.scope, strings.TrimSpace(rc.SpaceID), in.ProjectID, in.RepositoryID, in.Alias, in.IsPrimary)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminProjectSummary{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, out, nil
}

type unlinkProjectRepoToolInput struct {
	ProjectID    string `json:"project_id"`
	RepositoryID string `json:"repository_id"`
}

func (g *Gateway) toolUnlinkProjectRepository(ctx context.Context, _ *sdkmcp.CallToolRequest, in unlinkProjectRepoToolInput) (*sdkmcp.CallToolResult, AdminProjectSummary, error) {
	const name = "alex_unlink_project_repository"
	auth, rc, start := authFromContext(ctx), runContextFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminProjectSummary{}, errors.New("hub admin port unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric(name, auth.vis, "denied", start)
		return nil, AdminProjectSummary{}, fmt.Errorf("%s denied in read-only run: %w", name, domain.ErrForbidden)
	}
	out, err := g.deps.Admin.UnlinkProjectRepository(ctx, auth.scope, strings.TrimSpace(rc.SpaceID), in.ProjectID, in.RepositoryID)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminProjectSummary{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, out, nil
}

type verifyRepoBindingToolInput struct {
	RepositoryID string `json:"repository_id"`
	NodeID       string `json:"node_id"`
}

func (g *Gateway) toolVerifyRepoBinding(ctx context.Context, _ *sdkmcp.CallToolRequest, in verifyRepoBindingToolInput) (*sdkmcp.CallToolResult, AdminBindingSummary, error) {
	const name = "alex_verify_repo_binding"
	auth, rc, start := authFromContext(ctx), runContextFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminBindingSummary{}, errors.New("hub admin port unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric(name, auth.vis, "denied", start)
		return nil, AdminBindingSummary{}, fmt.Errorf("%s denied in read-only run: %w", name, domain.ErrForbidden)
	}
	out, err := g.deps.Admin.VerifyRepoBinding(ctx, auth.scope, strings.TrimSpace(rc.SpaceID), in.RepositoryID, in.NodeID)
	if err != nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminBindingSummary{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, out, nil
}

func (g *Gateway) toolUpdateChannelRouting(ctx context.Context, _ *sdkmcp.CallToolRequest, in AdminUpdateChannelRoutingRequest) (*sdkmcp.CallToolResult, AdminChannelSummary, error) {
	const name = "alex_update_channel_routing"
	auth, rc, start := authFromContext(ctx), runContextFromContext(ctx), time.Now()
	if g.deps.Admin == nil {
		g.recordToolMetric(name, auth.vis, "error", start)
		return nil, AdminChannelSummary{}, errors.New("hub admin port unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric(name, auth.vis, "denied", start)
		return nil, AdminChannelSummary{}, fmt.Errorf("%s denied in read-only run: %w", name, domain.ErrForbidden)
	}
	out, err := g.deps.Admin.UpdateChannelRouting(ctx, auth.scope, strings.TrimSpace(rc.SpaceID), strings.TrimSpace(rc.ThreadID), in)
	if err != nil {
		status := "error"
		if errors.Is(err, domain.ErrForbidden) {
			status = "denied"
		}
		g.recordToolMetric(name, auth.vis, status, start)
		return nil, AdminChannelSummary{}, err
	}
	g.recordToolMetric(name, auth.vis, "ok", start)
	return nil, out, nil
}
