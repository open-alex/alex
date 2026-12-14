// Package mcp implements Alex's unified /mcp gateway on top of the official
// github.com/modelcontextprotocol/go-sdk with physical visibility isolation,
// built-in Brain/Context/HTML/Vault tools, and external MCP server proxy routing.
package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const maxMCPBodyBytes = 4 * 1024 * 1024

// DirectivePinner is the narrow Engine port used by alex_context_pin.
type DirectivePinner interface {
	PinDirective(ctx context.Context, scope domain.AuthScope, matterID, text, sourceRef string) (domain.ContextPack, error)
}

// PitfallRecorder is the narrow Engine port used by alex_context_pitfall.
type PitfallRecorder interface {
	RecordPitfall(ctx context.Context, scope domain.AuthScope, matterID string, p domain.Pitfall) (domain.ContextPack, error)
}

// StepPlanInput describes one step proposed by an Agent via alex_plan_steps.
type StepPlanInput struct {
	Name              string
	CapabilityID      string
	PreferTags        []string
	PreferredNodeID   string
	NodeRequires      map[string]string
	NodePrefers       map[string]string
	RepoIDs           []string
	HarnessInstanceID string
	Model             string
	ReasoningEffort   string
	Prompt            string
	RepoDir           string
	BaseRef           string
	ReadOnly          bool
	DependsOn         []string
}

// StepPlanner is the narrow Engine port allowing Agents to propose multi-step DAGs via /mcp.
type StepPlanner interface {
	PlanAgentSteps(ctx context.Context, scope domain.AuthScope, matterID string, specs []StepPlanInput) (stepsCreated int, runsDispatched int, err error)
}

// SecretGrantOpener opens a human approval Gate when an Agent requests a Vault secret via alex_secret_use.
type SecretGrantOpener interface {
	RequestSecretGrant(ctx context.Context, scope domain.AuthScope, matterID, spaceID, secretName, reason string) (domain.Gate, error)
}

// RunContext identifies the active Thread/Turn/Matter bound to an authenticated per-run MCP token.
type RunContext struct {
	toolAccess             map[string]bool
	ThreadID               string
	TurnID                 string
	MatterID               string
	RunID                  string
	NodeID                 string
	SpaceID                string
	MaskID                 string
	ToolProfile            string
	ReadOnly               bool
	AllowedToolsRestricted bool
	AllowedTools           []string
	BrainWritePrefix       string   // optional hard path prefix jail (e.g. "spaces/default/repos/alex/")
	BrainWriteDenyFiles    []string // optional forbidden basenames inside BrainWritePrefix (e.g. "notes.md")
}

type runContextKey struct{}

// WithRunContext attaches authenticated execution provenance to an incoming MCP HTTP request context.
func WithRunContext(ctx context.Context, rc RunContext) context.Context {
	return context.WithValue(ctx, runContextKey{}, rc)
}

func runContextFromContext(ctx context.Context) RunContext {
	if rc, ok := ctx.Value(runContextKey{}).(RunContext); ok {
		return rc
	}
	return RunContext{}
}

// OpenMatterInput describes a deterministic Matter created or forked by an Agent via alex_open_matter.
type OpenMatterInput struct {
	ThreadID              string
	OriginTurnID          string
	ParentMatterID        string
	SpaceID               string
	ProjectID             string
	RepoIDs               []string
	CapabilityID          string
	PreferTags            []string
	PreferredNodeID       string
	NodeRequires          map[string]string
	NodePrefers           map[string]string
	ReadOnly              bool
	CallerVisibility      domain.Visibility
	CallerToolsRestricted bool
	CallerAllowedTools    []string
	Title                 string
	Intent                string
	Kind                  domain.MatterKind
	Mode                  domain.MatterMode
	MaxBudgetUSD          float64
}

// ArtifactPutRequest describes a Hub-mediated cross-node transfer artifact stored via MCP.
type ArtifactPutRequest struct {
	SpaceID    string
	ProjectID  string
	MatterID   string
	RunID      string
	Visibility domain.Visibility
	Name       string
	MediaType  string
	Body       io.Reader
}

// ArtifactPort is the narrow Engine port backing the private alex_artifact_put / alex_artifact_get tools.
type ArtifactPort interface {
	PutArtifact(ctx context.Context, scope domain.AuthScope, in ArtifactPutRequest) (domain.Artifact, error)
	GetArtifact(ctx context.Context, scope domain.AuthScope, id, callerSpaceID string, maxVis domain.Visibility) (domain.Artifact, []byte, error)
}

// MatterOpener is the narrow Engine port used by the private alex_open_matter tool.
type MatterOpener interface {
	OpenAgentMatter(ctx context.Context, scope domain.AuthScope, in OpenMatterInput) (domain.Matter, domain.Thread, error)
}

// ScheduleWakeupInput describes a persistent cancelable wakeup timer (one-shot or recurring Cron) requested by an Agent.
type ScheduleWakeupInput struct {
	ReadOnly            bool
	SourceSpaceID       string
	ThreadID            string
	Prompt              string
	Reason              string
	DelaySeconds        int64
	FireAt              *time.Time
	CronExpr            string
	Timezone            string
	MaxRuns             int
	CancelOnKey         string
	MarkWaitingExternal bool
	CreatedByRunID      string
}

// ScheduledTimerSummary describes one active scheduled wakeup timer returned by alex_list_timers.
type ScheduledTimerSummary struct {
	TimerID     string    `json:"timer_id"`
	ThreadID    string    `json:"thread_id"`
	MatterID    string    `json:"matter_id,omitempty"`
	FireAt      time.Time `json:"fire_at"`
	CronExpr    string    `json:"cron_expr,omitempty"`
	Timezone    string    `json:"timezone,omitempty"`
	MaxRuns     int       `json:"max_runs,omitempty"`
	RunCount    int       `json:"run_count,omitempty"`
	CancelOnKey string    `json:"cancel_on_key,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	Prompt      string    `json:"prompt"`
}

// MatterReader is the narrow read-only port used to verify Matter Space ownership.
type MatterReader interface {
	GetMatter(ctx context.Context, scope domain.AuthScope, id string) (domain.Matter, error)
}

// TimerScheduler is the narrow Engine port used by the private wakeup timer MCP tools.
type TimerScheduler interface {
	ScheduleWakeup(ctx context.Context, scope domain.AuthScope, in ScheduleWakeupInput) (domain.Timer, error)
	CancelTimers(ctx context.Context, scope domain.AuthScope, spaceID, timerID, cancelOnKey string) (int64, error)
	ListTimers(ctx context.Context, scope domain.AuthScope, threadID string) ([]ScheduledTimerSummary, error)
}

// ThreadUpdateInput describes one channel-agnostic progress/narrative message segment emitted by an Agent.
type ThreadUpdateInput struct {
	ThreadID  string
	TurnID    string
	RunID     string
	SpaceID   string
	MatterID  string
	Title     string
	Markdown  string
	LinkURL   string
	LinkLabel string
}

// ThreadUpdateResult summarizes a delivered thread update segment.
type ThreadUpdateResult struct {
	EventID  string `json:"event_id"`
	ThreadID string `json:"thread_id"`
	Seq      int    `json:"seq"`
}

// ThreadUpdatePoster is the narrow Hub port backing alex_post_update for multi-segment delivery.
type ThreadUpdatePoster interface {
	PostThreadUpdate(ctx context.Context, scope domain.AuthScope, in ThreadUpdateInput) (ThreadUpdateResult, error)
}

// KnowledgeSearcher is the narrow SAG2 multi-hop search port used by alex_context_search.
type KnowledgeSearcher interface {
	SearchSAG2(ctx context.Context, scope domain.AuthScope, spaceID, query string, vis domain.Visibility, limit int) (domain.SAG2SearchResult, error)
}

// GraphQuerier is the narrow derived knowledge-graph port backing alex_graph_neighbors.
type GraphQuerier interface {
	QueryGraphNeighbors(ctx context.Context, scope domain.AuthScope, q domain.SAG2GraphQuery) (domain.SAG2GraphSubgraph, error)
}

// NodeInspector is the narrow read-only Hub port backing alex_list_nodes.
type NodeInspector interface {
	ListNodes(ctx context.Context, scope domain.AuthScope) ([]domain.Node, error)
	ListHarnessHealth(ctx context.Context, scope domain.AuthScope) ([]domain.HarnessHealth, error)
}

// CapabilitySummary is the prompt-friendly projection of a Hub-managed CapabilityProfile.
type CapabilitySummary struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	HarnessInstanceID string   `json:"harness_instance_id"`
	Model             string   `json:"model,omitempty"`
	ReasoningEffort   string   `json:"reasoning_effort,omitempty"`
	Tags              []string `json:"tags"`
	WhenToUse         string   `json:"when_to_use,omitempty"`
	CostTier          string   `json:"cost_tier"`
	SpeedTier         string   `json:"speed_tier"`
	SupportsVision    bool     `json:"supports_vision"`
	FallbackIDs       []string `json:"fallback_ids,omitempty"`
	IsDefault         bool     `json:"is_default,omitempty"`
	OnlineNodes       []string `json:"online_nodes"`
	CoolingNodes      []string `json:"cooling_nodes,omitempty"`
}

// OnlineNodeBrief is a compact summary of one currently online compute node.
type OnlineNodeBrief struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	State            domain.NodeState  `json:"state"`
	ActiveSlots      int               `json:"active_slots"`
	CapacitySlots    int               `json:"capacity_slots"`
	HarnessInstances []string          `json:"harness_instances"`
	Capabilities     []string          `json:"capabilities,omitempty"`
	Labels           map[string]string `json:"labels,omitempty"`
}

// CapabilityCatalog is returned by alex_list_capabilities for on-demand dynamic routing.
type CapabilityCatalog struct {
	SpaceID       string              `json:"space_id,omitempty"`
	DefaultNodeID string              `json:"default_node_id,omitempty"`
	Capabilities  []CapabilitySummary `json:"capabilities"`
	OnlineNodes   []OnlineNodeBrief   `json:"online_nodes"`
}

// CapabilityLister is the narrow read-only Hub port backing alex_list_capabilities.
type CapabilityLister interface {
	ListCapabilityCatalog(ctx context.Context, scope domain.AuthScope, spaceID string) (CapabilityCatalog, error)
}

// ProjectMetaRepoDTO exposes one profiled repository's cached summary, tags, revision, and relations.
type ProjectMetaRepoDTO struct {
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
	DeepProfiledAt      string                 `json:"deep_profiled_at,omitempty"`
	LastFetchedAt       string                 `json:"last_fetched_at,omitempty"`
	LastProfiledAt      string                 `json:"last_profiled_at,omitempty"`
	LastProfileError    string                 `json:"last_profile_error,omitempty"`
	DirectRelations     []domain.BrainRelation `json:"direct_relations,omitempty"`
}

// ProjectMetaProjectDTO exposes one Project and its linked repositories.
type ProjectMetaProjectDTO struct {
	ProjectID   string               `json:"project_id"`
	Slug        string               `json:"slug"`
	Name        string               `json:"name"`
	Description string               `json:"description,omitempty"`
	Status      string               `json:"status"`
	ProfilePath string               `json:"profile_path,omitempty"`
	Repos       []ProjectMetaRepoDTO `json:"repos,omitempty"`
}

// ProjectMetaCatalog is returned by alex_get_project_meta for zero-shell project/repo orientation.
type ProjectMetaCatalog struct {
	SpaceID       string                  `json:"space_id"`
	Projects      []ProjectMetaProjectDTO `json:"projects"`
	UnlinkedRepos []ProjectMetaRepoDTO    `json:"unlinked_repos,omitempty"`
}

// ProjectMetaProvider is the narrow read-only Hub port backing alex_get_project_meta.
type ProjectMetaProvider interface {
	GetProjectMeta(ctx context.Context, scope domain.AuthScope, spaceID, projectID, repoID string, vis domain.Visibility) (ProjectMetaCatalog, error)
}

// Deps supplies narrow domain ports to the unified MCP Gateway.
type Deps struct {
	Access interface {
		ToolPolicies(context.Context, domain.AuthScope, string) ([]domain.ToolPolicy, error)
	}
	Events         domain.EventRepo
	Matters        MatterReader
	Nodes          NodeInspector
	Capabilities   CapabilityLister
	ProjectMeta    ProjectMetaProvider
	Admin          HubAdminPort
	Brain          domain.BrainStore
	Knowledge      KnowledgeSearcher
	Graph          GraphQuerier
	Secrets        domain.SecretStore
	Pinner         DirectivePinner
	Pitfalls       PitfallRecorder
	Planner        StepPlanner
	MatterOpener   MatterOpener
	TimerScheduler TimerScheduler
	Updates        ThreadUpdatePoster
	SecretGrants   SecretGrantOpener
	Artifacts      ArtifactPort
	Metrics        *obs.Metrics
	WriteHTML      func(relPath string, data []byte) error
	AllowStdioMCP  bool
}

// ExternalServerConfig configures one upstream external MCP server proxied through /mcp.
type ExternalServerConfig struct {
	Name         string   `json:"name" toml:"name"`
	URL          string   `json:"url,omitempty" toml:"url,omitempty"`
	BearerToken  string   `json:"bearer_token,omitempty" toml:"bearer_token,omitempty"`
	Command      string   `json:"command,omitempty" toml:"command,omitempty"`
	Args         []string `json:"args,omitempty" toml:"args,omitempty"`
	ExternalSafe bool     `json:"external_safe" toml:"external_safe"`
}

// ExternalServerInfo summarizes a registered external MCP server (never leaking credentials).
type ExternalServerInfo struct {
	PolicyKey    string   `json:"policy_key"`
	Name         string   `json:"name"`
	URL          string   `json:"url,omitempty"`
	Command      string   `json:"command,omitempty"`
	ExternalSafe bool     `json:"external_safe"`
	Tools        []string `json:"tools"`
}

type externalConn struct {
	policyKey string
	cfg       ExternalServerConfig
	session   *sdkmcp.ClientSession
	tools     []*sdkmcp.Tool
}

type reqAuthKey struct{}

type reqAuth struct {
	scope domain.AuthScope
	vis   domain.Visibility
}

// Gateway serves Streamable HTTP MCP requests via the official Go MCP SDK with
// physically separated private and external_safe tool registries.
type Gateway struct {
	deps       Deps
	md         goldmark.Markdown
	handler    *sdkmcp.StreamableHTTPHandler
	lifeCtx    context.Context
	lifeCancel context.CancelFunc

	mu          sync.RWMutex // guards privateSrv, standardSrv, externalSrv, and externals
	privateSrv  *sdkmcp.Server
	standardSrv *sdkmcp.Server
	externalSrv *sdkmcp.Server
	externals   map[string]*externalConn
}

// NewGateway constructs a unified MCP Gateway backed by the official MCP Go SDK.
func NewGateway(deps Deps) *Gateway {
	if deps.Metrics == nil {
		deps.Metrics = obs.NewMetrics()
	}
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	g := &Gateway{
		deps:       deps,
		md:         goldmark.New(goldmark.WithExtensions(extension.GFM)),
		lifeCtx:    lifeCtx,
		lifeCancel: lifeCancel,
		externals:  make(map[string]*externalConn),
	}
	g.rebuildServersLocked()
	g.handler = sdkmcp.NewStreamableHTTPHandler(func(r *http.Request) *sdkmcp.Server {
		auth := authFromContext(r.Context())
		rc := runContextFromContext(r.Context())
		g.mu.RLock()
		defer g.mu.RUnlock()
		externalOnly := auth.vis == domain.VisibilityExternalSafe
		includeAdmin := rc.ToolProfile != domain.ToolProfileStandard
		if rc.AllowedToolsRestricted || len(rc.AllowedTools) > 0 || rc.toolAccess != nil && len(g.externals) != 0 {
			return g.buildServerLocked(externalOnly, rc.AllowedToolsRestricted || len(rc.AllowedTools) > 0, rc.AllowedTools, rc.toolAccess, includeAdmin)
		}
		if externalOnly {
			return g.externalSrv
		}
		if !includeAdmin {
			return g.standardSrv
		}
		return g.privateSrv
	}, &sdkmcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: maxMCPBodyBytes,
	})
	return g
}

// Close closes all connected external MCP server sessions.
func (g *Gateway) Close() error {
	if g.lifeCancel != nil {
		g.lifeCancel()
	}
	g.mu.Lock()
	conns := make([]*externalConn, 0, len(g.externals))
	for _, c := range g.externals {
		conns = append(conns, c)
	}
	clear(g.externals)
	g.mu.Unlock()

	var errs []error
	for _, c := range conns {
		if c.session != nil {
			if err := c.session.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// RegisterExternalServer connects to an external Streamable HTTP (or opted-in stdio) MCP server,
// discovers its tools, and mounts them under `<name>__<tool>` on the Hub gateway.
func (g *Gateway) RegisterExternalServer(ctx context.Context, cfg ExternalServerConfig) (ExternalServerInfo, error) {
	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.URL = strings.TrimSpace(cfg.URL)
	cfg.Command = strings.TrimSpace(cfg.Command)
	if cfg.Name == "" || (cfg.URL == "" && cfg.Command == "") {
		return ExternalServerInfo{}, fmt.Errorf("name and either url or command required: %w", domain.ErrInvalidInput)
	}
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "alex-mcp-proxy", Version: "0.2.0"}, nil)
	var transport sdkmcp.Transport
	if cfg.URL != "" {
		parsed, err := url.Parse(cfg.URL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
			return ExternalServerInfo{}, fmt.Errorf("mcp.proxy.url requires an HTTP(S) endpoint without credentials or fragment: %w", domain.ErrInvalidInput)
		}
		httpClient := http.DefaultClient
		if cfg.BearerToken != "" {
			httpClient = &http.Client{
				Transport: bearerRoundTripper{base: http.DefaultTransport, token: cfg.BearerToken},
				// A bearer credential is only intended for the configured endpoint.
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
		}
		transport = &sdkmcp.StreamableClientTransport{
			Endpoint:             cfg.URL,
			HTTPClient:           httpClient,
			DisableStandaloneSSE: true,
		}
		// The transport keeps query options, the shared directory only needs the endpoint.
		parsed.RawQuery, parsed.ForceQuery = "", false
		cfg.URL = parsed.String()
		cfg.BearerToken = ""
	} else {
		if !g.deps.AllowStdioMCP {
			g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_stdio_disabled").Inc()
			return ExternalServerInfo{}, fmt.Errorf("stdio MCP execution is disabled on Hub (use Streamable HTTP URL or explicitly enable --allow-stdio-mcp): %w", domain.ErrForbidden)
		}
		// Bind stdio child lifecycle to Gateway lifetime (g.Close()), never to an HTTP request context.
		// #nosec G204 -- explicitly enabled by Hub owner via AllowStdioMCP.
		transport = &sdkmcp.CommandTransport{
			Command: exec.CommandContext(g.lifeCtx, cfg.Command, cfg.Args...),
		}
	}
	sess, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return ExternalServerInfo{}, fmt.Errorf("mcp.proxy.connect(%s): %w", cfg.Name, err)
	}
	listRes, err := sess.ListTools(ctx, nil)
	if err != nil {
		if closeErr := sess.Close(); closeErr != nil {
			obs.Logger(ctx).Warn("close failed external mcp session", "name", cfg.Name, "err", closeErr)
		}
		return ExternalServerInfo{}, fmt.Errorf("mcp.proxy.list_tools(%s): %w", cfg.Name, err)
	}

	toolNames := make([]string, 0, len(listRes.Tools))
	for _, t := range listRes.Tools {
		toolNames = append(toolNames, cfg.Name+"__"+t.Name)
	}

	// Names are reusable. A new server with an old name must not inherit
	// authorization for an earlier endpoint, tool set or credential.
	policyKey := "mcp:" + domain.NewID()
	var replaced *externalConn
	g.mu.Lock()
	if old, ok := g.externals[cfg.Name]; ok {
		replaced = old
	}
	g.externals[cfg.Name] = &externalConn{
		policyKey: policyKey,
		cfg:       cfg,
		session:   sess,
		tools:     listRes.Tools,
	}
	g.rebuildServersLocked()
	g.mu.Unlock()

	if replaced != nil && replaced.session != nil {
		if closeErr := replaced.session.Close(); closeErr != nil {
			obs.Logger(ctx).Warn("close replaced external mcp session", "name", cfg.Name, "err", closeErr)
		}
	}

	return ExternalServerInfo{
		PolicyKey:    policyKey,
		Name:         cfg.Name,
		URL:          cfg.URL,
		Command:      cfg.Command,
		ExternalSafe: cfg.ExternalSafe,
		Tools:        toolNames,
	}, nil
}

// ListExternalServers returns metadata for all mounted external MCP servers.
func (g *Gateway) ListExternalServers() []ExternalServerInfo {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]ExternalServerInfo, 0, len(g.externals))
	for _, c := range g.externals {
		names := make([]string, 0, len(c.tools))
		for _, t := range c.tools {
			names = append(names, c.cfg.Name+"__"+t.Name)
		}
		out = append(out, ExternalServerInfo{
			PolicyKey:    c.policyKey,
			Name:         c.cfg.Name,
			URL:          c.cfg.URL,
			Command:      c.cfg.Command,
			ExternalSafe: c.cfg.ExternalSafe,
			Tools:        names,
		})
	}
	return out
}

// ServeMCP serves one Streamable HTTP MCP request under the caller's AuthScope and Visibility.
func (g *Gateway) ServeMCP(w http.ResponseWriter, r *http.Request, scope domain.AuthScope, visibility domain.Visibility) {
	switch visibility {
	case domain.VisibilityPrivate, domain.VisibilitySpace, domain.VisibilityExternalSafe:
	default:
		// Fail closed to external_safe if caller passed an empty or unknown visibility.
		visibility = domain.VisibilityExternalSafe
	}
	rc := runContextFromContext(r.Context())
	if g.deps.Access != nil && rc.RunID != "" {
		if rc.SpaceID == "" {
			http.Error(w, "missing run scope", http.StatusForbidden)
			return
		}
		policies, err := g.deps.Access.ToolPolicies(r.Context(), scope, rc.SpaceID)
		if err != nil {
			http.Error(w, "policy unavailable", http.StatusServiceUnavailable)
			return
		}
		rc.toolAccess = make(map[string]bool, len(policies))
		for _, p := range policies {
			rc.toolAccess[p.Key] = p.Enabled && (len(p.Nodes) == 0 || slices.Contains(p.Nodes, rc.NodeID))
		}
		r = r.WithContext(WithRunContext(r.Context(), rc))
	}
	req := r.Clone(context.WithValue(r.Context(), reqAuthKey{}, reqAuth{
		scope: scope,
		vis:   visibility,
	}))
	if acc := req.Header.Get("Accept"); acc == "" || acc == "*/*" {
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	g.handler.ServeHTTP(w, req)
}

func (g *Gateway) rebuildServersLocked() {
	g.privateSrv = g.buildServerLocked(false, false, nil, nil, true)
	g.standardSrv = g.buildServerLocked(false, false, nil, nil, false)
	g.externalSrv = g.buildServerLocked(true, false, nil, nil, false)
}

func (g *Gateway) buildServerLocked(externalOnly, restricted bool, allowedTools []string, toolAccess map[string]bool, includeAdmin bool) *sdkmcp.Server {
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{
		Name:    "alex-mcp",
		Version: "0.2.0",
	}, nil)

	var allowSet map[string]struct{}
	if restricted || len(allowedTools) > 0 {
		allowSet = make(map[string]struct{}, len(allowedTools))
		for _, name := range allowedTools {
			if clean := strings.TrimSpace(name); clean != "" {
				allowSet[clean] = struct{}{}
			}
		}
	}
	isAllowed := func(toolName string) bool {
		if allowSet == nil {
			return true
		}
		_, ok := allowSet[toolName]
		return ok
	}

	// 1. Always-safe tools (enforcing visibility internally).
	if isAllowed("alex_context_search") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_context_search",
			Description: "Search Alex normalized events (SQLite FTS5) AND brain/ Markdown knowledge base with Space & Visibility enforcement.",
		}, g.toolContextSearch)
	}

	if isAllowed("alex_brain_read") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_brain_read",
			Description: "Read a Markdown knowledge/ADR/postmortem/skill document from brain/ by relative path.",
		}, g.toolBrainRead)
	}

	if g.deps.Graph != nil && isAllowed("alex_graph_neighbors") {
		sdkmcp.AddTool(srv, &sdkmcp.Tool{
			Name:        "alex_graph_neighbors",
			Description: "Query 1-2 hop typed neighbors (depends_on, calls, belongs_to, contains, documents, references) and provenance evidence in the Space knowledge graph.",
		}, g.toolGraphNeighbors)
	}

	// 2. Private-only built-in tools (physically absent from external_safe server and disallowed profiles).
	if !externalOnly {
		if isAllowed("alex_brain_write") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_brain_write",
				Description: "Write or update a Markdown knowledge/ADR/postmortem/project/skill document in brain/ (auto-committed to Git).",
			}, g.toolBrainWrite)
		}

		if isAllowed("alex_context_pin") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_context_pin",
				Description: "Pin a mandatory user directive or constraint onto a Matter's live ContextPack so it is never dropped across handoffs.",
			}, g.toolContextPin)
		}

		if isAllowed("alex_context_pitfall") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_context_pitfall",
				Description: "Record a failed approach or dead-end onto a Matter's ContextPack so future runs and cross-harness handoffs avoid repeating it.",
			}, g.toolContextPitfall)
		}

		if isAllowed("alex_open_matter") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_open_matter",
				Description: "Explicitly create or fork a tracked Matter (entering Focus and Kanban board) for cross-node handoffs, heterogeneous capability delegation, or genuinely parallel workstreams; inherits a snapshot of recent turns when invoked inside a conversation Thread. NEVER call this to re-delegate the same task onto the SAME node when you are already running inside a tracked Matter — execute the work directly in the current Matter (or use alex_plan_steps for staged steps).",
			}, g.toolOpenMatter)
		}

		if isAllowed("alex_post_update") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_post_update",
				Description: "Send a standalone natural message segment to the current conversation channel immediately (e.g., report background/conclusions before opening an approval Gate or sending a multi-part update). Channel-agnostic; avoid repeating the exact same text in your final response.",
			}, g.toolPostUpdate)
		}

		if isAllowed("alex_schedule_wakeup") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_schedule_wakeup",
				Description: "Schedule a persistent cancelable wakeup timer on a Thread — either one-shot (delay_seconds or fire_at, e.g. re-check CI in 15m) or recurring Cron (cron_expr like '0 9 * * *' with optional timezone and max_runs for daily briefings/patrols). Optionally moves the backing Matter into waiting_external until the timer fires.",
			}, g.toolScheduleWakeup)
		}

		if isAllowed("alex_cancel_timer") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_cancel_timer",
				Description: "Cancel one scheduled wakeup timer by timer_id or all timers sharing a cancel_on_key.",
			}, g.toolCancelTimer)
		}

		if isAllowed("alex_list_timers") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_list_timers",
				Description: "List active scheduled wakeup timers for the current Thread (or across the workspace when all_threads=true).",
			}, g.toolListTimers)
		}

		if g.deps.Capabilities != nil && (isAllowed("alex_list_capabilities") || isAllowed("alex_list_nodes")) {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_list_capabilities",
				Description: "List enabled Harness+Model capability profiles (tags, when_to_use, cost/speed tiers, vision support, live online/cooling nodes) together with online nodes and the workspace default_node_id for dynamic routing.",
			}, g.toolListCapabilities)
		}

		if g.deps.ProjectMeta != nil && isAllowed("alex_get_project_meta") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_get_project_meta",
				Description: "Fast read-only lookup of Space projects and profiled repositories (summary, tags, revision, last_fetched_at, direct relations) without shelling out to remote nodes.",
			}, g.toolGetProjectMeta)
		}

		if g.deps.Nodes != nil && isAllowed("alex_list_nodes") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_list_nodes",
				Description: "List registered compute nodes (online/offline state, slot usage, versions, labels, available harnesses) and harness circuit-breaker/quota health.",
			}, g.toolListNodes)
		}

		if isAllowed("alex_plan_steps") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_plan_steps",
				Description: "Propose and schedule an acyclic multi-step execution plan (Step DAG) for a Matter; root steps dispatch immediately and downstream steps advance deterministically.",
			}, g.toolPlanSteps)
		}

		if isAllowed("alex_publish_html") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_publish_html",
				Description: "Render Markdown into a polished immutable shareable HTML page served under /p/{id}.",
			}, g.toolPublishHTML)
		}

		if isAllowed("alex_secret_list") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_secret_list",
				Description: "List Vault secret names and descriptions for a Space (plaintext values are never returned).",
			}, g.toolSecretList)
		}

		if isAllowed("alex_secret_use") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_secret_use",
				Description: "Request owner approval (via a secret_grant Gate) for one-time Node injection of a Vault secret; never returns plaintext to model context.",
			}, g.toolSecretUse)
		}

		if isAllowed("alex_artifact_put") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_artifact_put",
				Description: "Store a Space-scoped cross-node transfer artifact (patch, report, JSON bundle; UTF-8 or base64, up to 16 MiB) on the Hub and return its artifact_id and SHA-256.",
			}, g.toolArtifactPut)
		}

		if isAllowed("alex_artifact_get") {
			sdkmcp.AddTool(srv, &sdkmcp.Tool{
				Name:        "alex_artifact_get",
				Description: "Fetch a Space-scoped Hub transfer artifact by artifact_id with SHA-256 integrity verification (strictly confined to the caller's Space and visibility ceiling).",
			}, g.toolArtifactGet)
		}

		if includeAdmin {
			g.registerAdminTools(srv, isAllowed)
		}
	}

	// 3. External proxied MCP servers (sorted deterministically by server name then tool name
	// so `tools/list` produces a byte-stable tool schema order for Prefix Prompt Cache).
	extNames := slices.Sorted(maps.Keys(g.externals))
	for _, extName := range extNames {
		conn := g.externals[extName]
		if toolAccess != nil && !toolAccess[conn.policyKey] || externalOnly && !conn.cfg.ExternalSafe {
			continue
		}
		sortedTools := slices.Clone(conn.tools)
		slices.SortFunc(sortedTools, func(a, b *sdkmcp.Tool) int {
			return strings.Compare(a.Name, b.Name)
		})
		for _, upTool := range sortedTools {
			proxyName := conn.cfg.Name + "__" + upTool.Name
			if !isAllowed(proxyName) {
				continue
			}
			cloned := *upTool
			cloned.Name = proxyName
			if cloned.Description != "" {
				cloned.Description = "[" + conn.cfg.Name + "] " + cloned.Description
			}
			upstreamName := upTool.Name
			session := conn.session
			srv.AddTool(&cloned, func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
				// Check the current request even if the SDK retains a handler.
				if access := runContextFromContext(ctx).toolAccess; access != nil && !access[conn.policyKey] {
					return nil, domain.ErrForbidden
				}
				auth := authFromContext(ctx)
				start := time.Now()
				var args any
				if req.Params != nil && len(req.Params.Arguments) > 0 {
					var m map[string]any
					if err := json.Unmarshal(req.Params.Arguments, &m); err == nil {
						args = m
					}
				}
				res, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
					Name:      upstreamName,
					Arguments: args,
				})
				status := "ok"
				if err != nil {
					status = "error"
				}
				if res != nil && res.IsError {
					status = "error"
				}
				g.recordCall(ctx, auth.scope, "mcp:"+conn.cfg.Name, upstreamName, status == "ok")
				g.deps.Metrics.MCPToolCalls.WithLabelValues(proxyName, string(auth.vis), status).Inc()
				g.deps.Metrics.MCPToolDuration.WithLabelValues(proxyName).Observe(time.Since(start).Seconds())
				return res, err
			})
		}
	}
	return srv
}

type contextSearchInput struct {
	Query   string `json:"query" jsonschema:"Search keywords across events and brain/ Markdown docs"`
	SpaceID string `json:"space_id,omitempty" jsonschema:"Optional logical space filter (e.g. work, personal)"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Maximum number of results per source (default 10)"`
}

type contextSearchOutput struct {
	BrainHits    []brainHitDTO `json:"brain_hits"`
	Events       []eventHitDTO `json:"events"`
	SearchLevel  int           `json:"search_level,omitempty"`
	SearchEngine string        `json:"search_engine,omitempty"`
	Hops         int           `json:"hops,omitempty"`
	RelatedPaths []string      `json:"related_paths,omitempty"`
}

type brainHitDTO struct {
	Path          string  `json:"path"`
	SpaceID       string  `json:"space_id"`
	Category      string  `json:"category"`
	Title         string  `json:"title"`
	Heading       string  `json:"heading,omitempty"`
	Visibility    string  `json:"visibility"`
	Snippet       string  `json:"snippet"`
	EvidenceScore float64 `json:"evidence_score,omitempty"`
	Hop           int     `json:"hop,omitempty"`
}

type eventHitDTO struct {
	ID         string `json:"id"`
	SpaceID    string `json:"space_id"`
	Visibility string `json:"visibility"`
	Kind       string `json:"kind"`
	Summary    string `json:"summary"`
	OccurredAt string `json:"occurred_at"`
}

func (g *Gateway) toolContextSearch(ctx context.Context, _ *sdkmcp.CallToolRequest, in contextSearchInput) (*sdkmcp.CallToolResult, contextSearchOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	limit := in.Limit
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	spaceID, err := enforceReadableSpace(rc, in.SpaceID)
	if err != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_context_search", auth.vis, "denied", start)
		return nil, contextSearchOutput{}, err
	}

	out := contextSearchOutput{
		BrainHits: make([]brainHitDTO, 0),
		Events:    make([]eventHitDTO, 0),
	}

	if g.deps.Knowledge != nil {
		sRes, err := g.deps.Knowledge.SearchSAG2(ctx, auth.scope, spaceID, in.Query, auth.vis, limit)
		if err != nil {
			g.recordToolMetric("alex_context_search", auth.vis, "error", start)
			return nil, out, err
		}
		out.SearchLevel = sRes.Level
		out.SearchEngine = sRes.Backend
		out.Hops = sRes.Hops
		out.RelatedPaths = sRes.RelatedPaths
		for _, h := range sRes.Hits {
			out.BrainHits = append(out.BrainHits, brainHitDTO{
				Path:          h.Path,
				SpaceID:       h.SpaceID,
				Category:      h.Category,
				Title:         h.Title,
				Heading:       h.Heading,
				Visibility:    string(h.Visibility),
				Snippet:       h.Snippet,
				EvidenceScore: h.EvidenceScore,
				Hop:           h.Hop,
			})
		}
	} else if g.deps.Brain != nil {
		bHits, err := g.deps.Brain.SearchDocs(ctx, auth.scope, spaceID, in.Query, auth.vis, limit)
		if err != nil {
			g.recordToolMetric("alex_context_search", auth.vis, "error", start)
			return nil, out, err
		}
		for _, h := range bHits {
			out.BrainHits = append(out.BrainHits, brainHitDTO{
				Path:       h.Path,
				SpaceID:    h.SpaceID,
				Category:   h.Category,
				Title:      h.Title,
				Visibility: string(h.Visibility),
				Snippet:    h.Snippet,
			})
		}
	}

	if g.deps.Events != nil {
		q := domain.EventQuery{
			SpaceID:       spaceID,
			MaxVisibility: auth.vis,
			SearchText:    in.Query,
			Limit:         limit,
		}
		evHits, err := g.deps.Events.QueryEvents(ctx, auth.scope, q)
		if err != nil {
			g.recordToolMetric("alex_context_search", auth.vis, "error", start)
			return nil, out, err
		}
		for _, ev := range evHits {
			out.Events = append(out.Events, eventHitDTO{
				ID:         ev.ID,
				SpaceID:    ev.SpaceID,
				Visibility: string(ev.Visibility),
				Kind:       ev.Kind,
				Summary:    ev.Summary,
				OccurredAt: ev.OccurredAt.UTC().Format(time.RFC3339),
			})
		}
	}

	g.recordToolMetric("alex_context_search", auth.vis, "ok", start)
	return nil, out, nil
}

type brainReadInput struct {
	Path string `json:"path" jsonschema:"Relative path under brain/ (e.g. spaces/work/adrs/001-storage.md)"`
}

type brainReadOutput struct {
	Path       string `json:"path"`
	SpaceID    string `json:"space_id"`
	Category   string `json:"category"`
	Title      string `json:"title"`
	Visibility string `json:"visibility"`
	Body       string `json:"body"`
}

func (g *Gateway) toolBrainRead(ctx context.Context, _ *sdkmcp.CallToolRequest, in brainReadInput) (*sdkmcp.CallToolResult, brainReadOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Brain == nil {
		g.recordToolMetric("alex_brain_read", auth.vis, "error", start)
		return nil, brainReadOutput{}, errors.New("brain store unavailable")
	}
	if err := enforceBrainReadPath(rc, auth.vis, in.Path, ""); err != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_brain_read", auth.vis, "denied", start)
		return nil, brainReadOutput{}, err
	}
	doc, err := g.deps.Brain.ReadDoc(ctx, auth.scope, in.Path, auth.vis)
	if err != nil {
		if errors.Is(err, domain.ErrForbidden) {
			g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_brain_visibility").Inc()
		}
		g.recordToolMetric("alex_brain_read", auth.vis, "error", start)
		return nil, brainReadOutput{}, err
	}
	if err := enforceBrainReadPath(rc, auth.vis, doc.Path, doc.SpaceID); err != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_brain_read", auth.vis, "denied", start)
		return nil, brainReadOutput{}, err
	}
	if doc.Category == "skills" {
		key := "skill:" + doc.Path
		if enabled, configured := rc.toolAccess[key]; configured && !enabled {
			g.recordToolMetric("alex_brain_read", auth.vis, "denied", start)
			return nil, brainReadOutput{}, domain.ErrForbidden
		}
		g.recordCall(ctx, auth.scope, key, "alex_brain_read", true)
	}
	g.recordToolMetric("alex_brain_read", auth.vis, "ok", start)
	return nil, brainReadOutput{
		Path:       doc.Path,
		SpaceID:    doc.SpaceID,
		Category:   doc.Category,
		Title:      doc.Title,
		Visibility: string(doc.Visibility),
		Body:       doc.Body,
	}, nil
}

type brainWriteInput struct {
	Path       string                 `json:"path,omitempty" jsonschema:"Optional explicit relative path (required for repos/<repo_slug>/<doc>.md or replace_text/delete_text modes; me/ and masks/ are forbidden at runtime)"`
	SpaceID    string                 `json:"space_id,omitempty" jsonschema:"Target space (defaults to the active Space; use shared for shared skills)"`
	Category   string                 `json:"category,omitempty" jsonschema:"One of: knowledge, repos, adrs, postmortems, projects, skills, archive"`
	Slug       string                 `json:"slug,omitempty" jsonschema:"Filename slug without .md"`
	Title      string                 `json:"title" jsonschema:"Document title"`
	Visibility string                 `json:"visibility,omitempty" jsonschema:"private, space, or external_safe"`
	EntityID   string                 `json:"entity_id,omitempty" jsonschema:"Optional canonical graph entity ID (e.g. repo:alex, repo:alex/architecture)"`
	EntityType string                 `json:"entity_type,omitempty" jsonschema:"Optional entity type (e.g. repository, architecture, modules, contracts)"`
	Tags       []string               `json:"tags,omitempty" jsonschema:"Optional lowercase search/domain tags"`
	Aliases    []string               `json:"aliases,omitempty" jsonschema:"Optional search aliases"`
	Relations  []domain.BrainRelation `json:"relations,omitempty" jsonschema:"Optional typed graph relations with provenance evidence"`
	Mode       string                 `json:"mode,omitempty" jsonschema:"Write mode: overwrite (default), replace_text (replace old_text with body), or delete_text (remove old_text)"`
	OldText    string                 `json:"old_text,omitempty" jsonschema:"Exact substring to replace or delete when mode is replace_text or delete_text"`
	Body       string                 `json:"body" jsonschema:"Markdown body content (or replacement text for replace_text)"`
}

type brainWriteOutput struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updated_at"`
}

func (g *Gateway) toolBrainWrite(ctx context.Context, _ *sdkmcp.CallToolRequest, in brainWriteInput) (*sdkmcp.CallToolResult, brainWriteOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Brain == nil {
		g.recordToolMetric("alex_brain_write", auth.vis, "error", start)
		return nil, brainWriteOutput{}, errors.New("brain store unavailable")
	}
	if rc.ReadOnly && strings.TrimSpace(rc.BrainWritePrefix) == "" {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric("alex_brain_write", auth.vis, "denied", start)
		return nil, brainWriteOutput{}, fmt.Errorf("alex_brain_write denied in read-only run: %w", domain.ErrForbidden)
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "overwrite"
	}
	finalBody := in.Body
	finalTitle := in.Title
	finalSpace := in.SpaceID
	finalCat := in.Category
	finalSlug := in.Slug
	finalVis := domain.Visibility(in.Visibility)
	finalPath := strings.TrimSpace(in.Path)
	if finalCat == "" && finalPath != "" {
		cleanP := normalizeRelBrainPath(finalPath)
		if strings.HasPrefix(cleanP, "spaces/") && brainPathSegment(cleanP, 2) == "repos" {
			finalCat = "repos"
		}
	}
	// Check Space/prefix/category write boundary BEFORE any ReadDoc so replace_text/delete_text
	// can never act as a cross-space existence or content oracle.
	if _, preErr := enforceBrainWriteBoundary(rc, finalPath, finalSpace, finalCat); preErr != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_brain_write", auth.vis, "denied", start)
		return nil, brainWriteOutput{}, preErr
	}

	if mode == "replace_text" || mode == "delete_text" {
		if finalPath == "" || strings.TrimSpace(in.OldText) == "" {
			g.recordToolMetric("alex_brain_write", auth.vis, "error", start)
			return nil, brainWriteOutput{}, errors.New("path and old_text are required for replace_text/delete_text mode")
		}
		existing, err := g.deps.Brain.ReadDoc(ctx, auth.scope, finalPath, auth.vis)
		if err != nil {
			g.recordToolMetric("alex_brain_write", auth.vis, "error", start)
			return nil, brainWriteOutput{}, err
		}
		// Re-check boundary against the loaded document's frontmatter space/category before inspecting body.
		if _, postErr := enforceBrainWriteBoundary(rc, finalPath, existing.SpaceID, existing.Category); postErr != nil {
			g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
			g.recordToolMetric("alex_brain_write", auth.vis, "denied", start)
			return nil, brainWriteOutput{}, postErr
		}
		if !strings.Contains(existing.Body, in.OldText) {
			g.recordToolMetric("alex_brain_write", auth.vis, "error", start)
			return nil, brainWriteOutput{}, errors.New("old_text not found in existing document")
		}
		replacement := in.Body
		if mode == "delete_text" {
			replacement = ""
		}
		finalBody = strings.Replace(existing.Body, in.OldText, replacement, 1)
		if finalTitle == "" {
			finalTitle = existing.Title
		}
		if finalSpace == "" {
			finalSpace = existing.SpaceID
		}
		if finalCat == "" {
			finalCat = existing.Category
		}
		if finalSlug == "" {
			finalSlug = existing.Slug
		}
		if finalVis == "" {
			finalVis = existing.Visibility
		}
	}

	if finalVis == "" {
		if auth.vis == domain.VisibilityExternalSafe {
			finalVis = domain.VisibilityExternalSafe
		} else {
			finalVis = domain.VisibilitySpace
		}
	}
	if !domain.VisibilityAllows(auth.vis, finalVis) {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_brain_visibility").Inc()
		g.recordToolMetric("alex_brain_write", auth.vis, "denied", start)
		return nil, brainWriteOutput{}, fmt.Errorf("visibility %q exceeds caller ceiling %q: %w", finalVis, auth.vis, domain.ErrForbidden)
	}
	scopedSpace, sErr := enforceBrainWriteBoundary(rc, finalPath, finalSpace, finalCat)
	if sErr != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_brain_write", auth.vis, "denied", start)
		return nil, brainWriteOutput{}, sErr
	}
	finalSpace = scopedSpace

	doc, err := g.deps.Brain.WriteDoc(ctx, auth.scope, domain.BrainDoc{
		Path:       finalPath,
		SpaceID:    finalSpace,
		Category:   finalCat,
		Slug:       finalSlug,
		Title:      finalTitle,
		Visibility: finalVis,
		EntityID:   strings.TrimSpace(in.EntityID),
		EntityType: strings.TrimSpace(in.EntityType),
		Tags:       in.Tags,
		Aliases:    in.Aliases,
		Relations:  in.Relations,
		Body:       finalBody,
	})
	if err != nil {
		g.recordToolMetric("alex_brain_write", auth.vis, "error", start)
		return nil, brainWriteOutput{}, err
	}
	g.recordToolMetric("alex_brain_write", auth.vis, "ok", start)
	return nil, brainWriteOutput{
		Path:      doc.Path,
		Title:     doc.Title,
		UpdatedAt: doc.UpdatedAt.UTC().Format(time.RFC3339),
	}, nil
}

type contextPinInput struct {
	MatterID  string `json:"matter_id" jsonschema:"Target Matter ID"`
	Text      string `json:"text" jsonschema:"Pinned user requirement or constraint"`
	SourceRef string `json:"source_ref,omitempty" jsonschema:"Optional provenance reference"`
}

type contextPinOutput struct {
	MatterID string `json:"matter_id"`
	Version  int    `json:"version"`
	Total    int    `json:"total_directives"`
}

func (g *Gateway) toolContextPin(ctx context.Context, _ *sdkmcp.CallToolRequest, in contextPinInput) (*sdkmcp.CallToolResult, contextPinOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Pinner == nil {
		g.recordToolMetric("alex_context_pin", auth.vis, "error", start)
		return nil, contextPinOutput{}, errors.New("context pinner unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric("alex_context_pin", auth.vis, "denied", start)
		return nil, contextPinOutput{}, fmt.Errorf("alex_context_pin denied in read-only run: %w", domain.ErrForbidden)
	}
	matterID := strings.TrimSpace(in.MatterID)
	if matterID == "" {
		matterID = strings.TrimSpace(rc.MatterID)
	}
	if err := g.enforceMatterSpace(ctx, auth.scope, rc, matterID); err != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_context_pin", auth.vis, "denied", start)
		return nil, contextPinOutput{}, err
	}
	pack, err := g.deps.Pinner.PinDirective(ctx, auth.scope, matterID, in.Text, in.SourceRef)
	if err != nil {
		g.recordToolMetric("alex_context_pin", auth.vis, "error", start)
		return nil, contextPinOutput{}, err
	}
	g.recordToolMetric("alex_context_pin", auth.vis, "ok", start)
	return nil, contextPinOutput{
		MatterID: matterID,
		Version:  pack.Version,
		Total:    len(pack.Directives),
	}, nil
}

type publishHTMLInput struct {
	Title string `json:"title" jsonschema:"Page title"`
	Body  string `json:"body" jsonschema:"Markdown document body to render into a standalone shareable HTML page"`
}

type publishHTMLOutput struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

func (g *Gateway) toolPublishHTML(ctx context.Context, _ *sdkmcp.CallToolRequest, in publishHTMLInput) (*sdkmcp.CallToolResult, publishHTMLOutput, error) {
	auth := authFromContext(ctx)
	start := time.Now()
	if g.deps.WriteHTML == nil {
		g.recordToolMetric("alex_publish_html", auth.vis, "error", start)
		return nil, publishHTMLOutput{}, errors.New("html publisher unavailable")
	}
	if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Body) == "" {
		g.recordToolMetric("alex_publish_html", auth.vis, "error", start)
		return nil, publishHTMLOutput{}, errors.New("title and body required")
	}
	doc, err := g.RenderPublishedHTML(in.Title, in.Body)
	if err != nil {
		g.recordToolMetric("alex_publish_html", auth.vis, "error", start)
		return nil, publishHTMLOutput{}, err
	}
	pubID := domain.NewID()
	relPath := filepath.Join("blobs", "published", pubID, "index.html")
	if err := g.deps.WriteHTML(relPath, doc); err != nil {
		g.recordToolMetric("alex_publish_html", auth.vis, "error", start)
		return nil, publishHTMLOutput{}, err
	}
	g.recordToolMetric("alex_publish_html", auth.vis, "ok", start)
	return nil, publishHTMLOutput{
		ID:   pubID,
		Path: "/p/" + pubID,
	}, nil
}

// RenderPublishedHTML converts Markdown safely into a clean, styled standalone HTML page.
func (g *Gateway) RenderPublishedHTML(title, markdownBody string) ([]byte, error) {
	var bodyBuf bytes.Buffer
	if err := g.md.Convert([]byte(markdownBody), &bodyBuf); err != nil {
		return nil, fmt.Errorf("mcp.render_markdown: %w", err)
	}
	safeTitle := html.EscapeString(strings.TrimSpace(title))
	doc := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>%s — Alex</title>
  <style>
    :root { color-scheme: light dark; --bg: #fafaf9; --fg: #18181b; --muted: #71717a; --surface: #ffffff; --border: #e4e4e7; --accent: #2563eb; --code: #f4f4f5; }
    @media (prefers-color-scheme: dark) {
      :root { --bg: #09090b; --fg: #f4f4f5; --muted: #a1a1aa; --surface: #111113; --border: #27272a; --accent: #60a5fa; --code: #18181b; }
    }
    * { box-sizing: border-box; }
    body { margin: 0; background: var(--bg); color: var(--fg); font-family: -apple-system, BlinkMacSystemFont, "Inter", "Segoe UI", sans-serif; line-height: 1.7; padding: 40px 20px; }
    main { max-width: 820px; margin: 0 auto; background: var(--surface); border: 1px solid var(--border); border-radius: 14px; padding: 36px 40px; }
    header { border-bottom: 1px solid var(--border); padding-bottom: 16px; margin-bottom: 24px; }
    h1 { margin: 0 0 6px; font-size: 28px; line-height: 1.25; letter-spacing: -0.02em; }
    .meta { color: var(--muted); font-size: 13px; }
    article h2 { margin-top: 28px; font-size: 20px; border-bottom: 1px solid var(--border); padding-bottom: 6px; }
    article h3 { margin-top: 22px; font-size: 16px; }
    article pre { background: var(--code); border: 1px solid var(--border); border-radius: 8px; padding: 14px; overflow-x: auto; font-size: 13px; }
    article code { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 0.9em; background: var(--code); padding: 2px 5px; border-radius: 4px; }
    article pre code { background: transparent; padding: 0; }
    article table { width: 100%%; border-collapse: collapse; margin: 16px 0; font-size: 14px; }
    article th, article td { border: 1px solid var(--border); padding: 8px 12px; text-align: left; }
    article th { background: var(--code); }
    article blockquote { margin: 16px 0; padding: 4px 16px; border-left: 3px solid var(--accent); color: var(--muted); }
  </style>
</head>
<body>
  <main>
    <header>
      <h1>%s</h1>
      <div class="meta">Published by Alex · %s</div>
    </header>
    <article>%s</article>
  </main>
</body>
</html>`, safeTitle, safeTitle, time.Now().UTC().Format("2006-01-02 15:04 UTC"), bodyBuf.String())
	return []byte(doc), nil
}

type secretListInput struct {
	SpaceID string `json:"space_id,omitempty" jsonschema:"Optional space filter"`
}

type secretListOutput struct {
	Secrets []secretMetaDTO `json:"secrets"`
}

type secretMetaDTO struct {
	SpaceID     string `json:"space_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

func (g *Gateway) toolSecretList(ctx context.Context, _ *sdkmcp.CallToolRequest, in secretListInput) (*sdkmcp.CallToolResult, secretListOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Secrets == nil {
		g.recordToolMetric("alex_secret_list", auth.vis, "ok", start)
		return nil, secretListOutput{Secrets: make([]secretMetaDTO, 0)}, nil
	}
	spaceID, err := enforceStrictSpace(rc, in.SpaceID)
	if err != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_secret_list", auth.vis, "denied", start)
		return nil, secretListOutput{}, err
	}
	if domain.IsReservedSecretSpace(spaceID) {
		g.recordToolMetric("alex_secret_list", auth.vis, "ok", start)
		return nil, secretListOutput{Secrets: make([]secretMetaDTO, 0)}, nil
	}
	list, err := g.deps.Secrets.ListSecrets(ctx, auth.scope, spaceID)
	if err != nil {
		g.recordToolMetric("alex_secret_list", auth.vis, "error", start)
		return nil, secretListOutput{}, err
	}
	out := secretListOutput{Secrets: make([]secretMetaDTO, 0, len(list))}
	for _, s := range list {
		if domain.IsReservedSecretSpace(s.SpaceID) {
			continue
		}
		out.Secrets = append(out.Secrets, secretMetaDTO{
			SpaceID:     s.SpaceID,
			Name:        s.Name,
			Description: s.Description,
		})
	}
	g.recordToolMetric("alex_secret_list", auth.vis, "ok", start)
	return nil, out, nil
}

type contextPitfallInput struct {
	MatterID      string `json:"matter_id" jsonschema:"Target Matter ID"`
	Tried         string `json:"tried" jsonschema:"Approach or command that was tried"`
	FailedBecause string `json:"failed_because" jsonschema:"Why it failed"`
	DoNotRepeat   string `json:"do_not_repeat,omitempty" jsonschema:"Concrete guidance for future runs to avoid repeating this dead end"`
}

type contextPitfallOutput struct {
	MatterID string `json:"matter_id"`
	Version  int    `json:"version"`
	Total    int    `json:"total_pitfalls"`
}

func (g *Gateway) toolContextPitfall(ctx context.Context, _ *sdkmcp.CallToolRequest, in contextPitfallInput) (*sdkmcp.CallToolResult, contextPitfallOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Pitfalls == nil {
		g.recordToolMetric("alex_context_pitfall", auth.vis, "error", start)
		return nil, contextPitfallOutput{}, errors.New("pitfall recorder unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric("alex_context_pitfall", auth.vis, "denied", start)
		return nil, contextPitfallOutput{}, fmt.Errorf("alex_context_pitfall denied in read-only run: %w", domain.ErrForbidden)
	}
	matterID := strings.TrimSpace(in.MatterID)
	if matterID == "" {
		matterID = strings.TrimSpace(rc.MatterID)
	}
	if err := g.enforceMatterSpace(ctx, auth.scope, rc, matterID); err != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_context_pitfall", auth.vis, "denied", start)
		return nil, contextPitfallOutput{}, err
	}
	doNotRepeat := strings.TrimSpace(in.DoNotRepeat)
	if doNotRepeat == "" {
		doNotRepeat = strings.TrimSpace(in.FailedBecause)
	}
	pack, err := g.deps.Pitfalls.RecordPitfall(ctx, auth.scope, matterID, domain.Pitfall{
		Tried:         strings.TrimSpace(in.Tried),
		FailedBecause: strings.TrimSpace(in.FailedBecause),
		DoNotRepeat:   doNotRepeat,
	})
	if err != nil {
		g.recordToolMetric("alex_context_pitfall", auth.vis, "error", start)
		return nil, contextPitfallOutput{}, err
	}
	g.recordToolMetric("alex_context_pitfall", auth.vis, "ok", start)
	return nil, contextPitfallOutput{
		MatterID: matterID,
		Version:  pack.Version,
		Total:    len(pack.Pitfalls),
	}, nil
}

type planStepDTO struct {
	Name              string            `json:"name" jsonschema:"Unique step name within the plan"`
	CapabilityID      string            `json:"capability_id,omitempty" jsonschema:"Optional CapabilityProfile ID selected from alex_list_capabilities (recommended over hardcoding harness)"`
	PreferTags        []string          `json:"prefer_tags,omitempty" jsonschema:"Optional capability tags used to jointly rank matching harness+model profiles (e.g. coding, review, docs)"`
	PreferredNodeID   string            `json:"preferred_node_id,omitempty" jsonschema:"Optional soft-preferred Node ID (hard-checked against topology/repos)"`
	NodeRequires      map[string]string `json:"node_requires,omitempty" jsonschema:"Optional hard node label requirements"`
	NodePrefers       map[string]string `json:"node_prefers,omitempty" jsonschema:"Optional soft node label preferences"`
	RepoIDs           []string          `json:"repo_ids,omitempty" jsonschema:"Optional Repository IDs required by this step"`
	HarnessInstanceID string            `json:"harness_instance_id,omitempty" jsonschema:"Optional target harness instance ID (e.g. claude-code, codex, agy; used only when overriding capability routing)"`
	Model             string            `json:"model,omitempty" jsonschema:"Optional model override"`
	ReasoningEffort   string            `json:"reasoning_effort,omitempty" jsonschema:"Optional reasoning effort (low|medium|high|xhigh|max)"`
	Prompt            string            `json:"prompt" jsonschema:"Concrete task instruction for this step"`
	RepoDir           string            `json:"repo_dir,omitempty" jsonschema:"Optional repository directory for worktree isolation"`
	BaseRef           string            `json:"base_ref,omitempty" jsonschema:"Optional base git ref (default main)"`
	ReadOnly          bool              `json:"readonly,omitempty" jsonschema:"Run step in strict read-only sandbox (always forced true if parent run is readonly)"`
	DependsOn         []string          `json:"depends_on,omitempty" jsonschema:"Names or IDs of prerequisite steps"`
}

type planStepsInput struct {
	MatterID string        `json:"matter_id,omitempty" jsonschema:"Optional target Matter ID (defaults to active run's Matter automatically)"`
	Steps    []planStepDTO `json:"steps" jsonschema:"Ordered or DAG-linked steps to schedule on this Matter"`
}

type planStepsOutput struct {
	MatterID       string `json:"matter_id"`
	StepsCreated   int    `json:"steps_created"`
	RunsDispatched int    `json:"runs_dispatched"`
	Note           string `json:"note,omitempty"`
}

func (g *Gateway) toolPlanSteps(ctx context.Context, _ *sdkmcp.CallToolRequest, in planStepsInput) (*sdkmcp.CallToolResult, planStepsOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Planner == nil {
		g.recordToolMetric("alex_plan_steps", auth.vis, "error", start)
		return nil, planStepsOutput{}, errors.New("step planner unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric("alex_plan_steps", auth.vis, "denied", start)
		return nil, planStepsOutput{}, fmt.Errorf("alex_plan_steps denied in read-only run: %w", domain.ErrForbidden)
	}
	matterID := strings.TrimSpace(in.MatterID)
	if matterID == "" {
		matterID = strings.TrimSpace(rc.MatterID)
	}
	if matterID == "" {
		g.recordToolMetric("alex_plan_steps", auth.vis, "error", start)
		return nil, planStepsOutput{}, errors.New("matter_id is required (call alex_open_matter first if running in a plain topic thread)")
	}
	if err := g.enforceMatterSpace(ctx, auth.scope, rc, matterID); err != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_plan_steps", auth.vis, "denied", start)
		return nil, planStepsOutput{}, err
	}
	specs := make([]StepPlanInput, 0, len(in.Steps))
	for _, s := range in.Steps {
		spec := StepPlanInput(s)
		if rc.ReadOnly {
			spec.ReadOnly = true
		}
		specs = append(specs, spec)
	}
	created, dispatched, err := g.deps.Planner.PlanAgentSteps(ctx, auth.scope, matterID, specs)
	if err != nil {
		g.recordToolMetric("alex_plan_steps", auth.vis, "error", start)
		return nil, planStepsOutput{}, err
	}
	g.recordToolMetric("alex_plan_steps", auth.vis, "ok", start)
	note := ""
	if dispatched > 0 {
		note = "Root step(s) have already been dispatched asynchronously by the Hub scheduler. Do not duplicate step execution in this turn; briefly confirm the plan and end this turn."
	}
	return nil, planStepsOutput{
		MatterID:       matterID,
		StepsCreated:   created,
		RunsDispatched: dispatched,
		Note:           note,
	}, nil
}

type openMatterInput struct {
	Title           string            `json:"title" jsonschema:"Concise human-readable title for the Matter"`
	Intent          string            `json:"intent,omitempty" jsonschema:"Clear outcome or goal statement (defaults to title)"`
	Kind            string            `json:"kind,omitempty" jsonschema:"Optional work kind: general|todo|coding|design|incident"`
	Mode            string            `json:"mode,omitempty" jsonschema:"Optional execution mode: auto|design"`
	MaxBudgetUSD    float64           `json:"max_budget_usd,omitempty" jsonschema:"Optional USD budget cap for this Matter"`
	ThreadID        string            `json:"thread_id,omitempty" jsonschema:"Optional origin Thread ID to fork from (defaults to the active run Thread automatically)"`
	SpaceID         string            `json:"space_id,omitempty" jsonschema:"Optional Space ID (must match caller run Space when bound)"`
	ProjectID       string            `json:"project_id,omitempty" jsonschema:"Optional Project ID inside the same Space"`
	RepoIDs         []string          `json:"repo_ids,omitempty" jsonschema:"Optional Repository IDs inside the same Space for the delegated child Matter"`
	CapabilityID    string            `json:"capability_id,omitempty" jsonschema:"Optional CapabilityProfile ID for the child Matter initial run"`
	PreferTags      []string          `json:"prefer_tags,omitempty" jsonschema:"Optional capability tags for the child Matter initial run"`
	PreferredNodeID string            `json:"preferred_node_id,omitempty" jsonschema:"Optional preferred execution Node ID inside the resolved topology scope"`
	NodeRequires    map[string]string `json:"node_requires,omitempty" jsonschema:"Optional hard node label requirements for the child Matter initial run"`
	NodePrefers     map[string]string `json:"node_prefers,omitempty" jsonschema:"Optional soft node label preferences for the child Matter initial run"`
	ReadOnly        bool              `json:"readonly,omitempty" jsonschema:"Lock child Matter initial execution to read-only sandbox (always forced true if parent run is readonly)"`
}

type openMatterOutput struct {
	MatterID       string `json:"matter_id"`
	ThreadID       string `json:"thread_id"`
	OriginThreadID string `json:"origin_thread_id,omitempty"`
	OriginTurnID   string `json:"origin_turn_id,omitempty"`
	Title          string `json:"title"`
	State          string `json:"state"`
	WebPath        string `json:"web_path"`
}

func (g *Gateway) toolOpenMatter(ctx context.Context, _ *sdkmcp.CallToolRequest, in openMatterInput) (*sdkmcp.CallToolResult, openMatterOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.MatterOpener == nil {
		g.recordToolMetric("alex_open_matter", auth.vis, "error", start)
		return nil, openMatterOutput{}, errors.New("matter opener unavailable")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		g.recordToolMetric("alex_open_matter", auth.vis, "error", start)
		return nil, openMatterOutput{}, errors.New("title is required")
	}
	threadID := strings.TrimSpace(in.ThreadID)
	originTurnID := ""
	if threadID == "" && rc.ThreadID != "" {
		threadID = rc.ThreadID
		originTurnID = rc.TurnID
	} else if threadID != "" && threadID == rc.ThreadID {
		originTurnID = rc.TurnID
	}
	spaceID := strings.TrimSpace(in.SpaceID)
	if rc.SpaceID != "" && spaceID != "" && spaceID != rc.SpaceID {
		g.recordToolMetric("alex_open_matter", auth.vis, "error", start)
		return nil, openMatterOutput{}, fmt.Errorf("%w: cross-space matter creation denied (%q != %q)", domain.ErrForbidden, spaceID, rc.SpaceID)
	}
	if spaceID == "" {
		spaceID = rc.SpaceID
	}
	prefNode := strings.TrimSpace(in.PreferredNodeID)
	capID := strings.TrimSpace(in.CapabilityID)
	// Prevent matryoshka self-delegation loops: when an agent is already executing inside a tracked
	// Matter on Node X, refuse redundant same-node forks that neither cross nodes nor switch capability/selectors.
	if strings.TrimSpace(rc.MatterID) != "" && strings.TrimSpace(rc.NodeID) != "" {
		sameNode := prefNode == "" || prefNode == rc.NodeID
		noNewRouting := capID == "" && len(in.PreferTags) == 0 && len(in.NodeRequires) == 0 && len(in.NodePrefers) == 0 && (!in.ReadOnly || rc.ReadOnly)
		if sameNode && noNewRouting {
			g.recordToolMetric("alex_open_matter", auth.vis, "denied", start)
			return nil, openMatterOutput{}, fmt.Errorf(
				"%w: redundant same-node delegation denied — you are already running inside tracked Matter %s on node %q; execute the task directly in this Matter (or use alex_plan_steps for staged steps) instead of forking a child Matter on the same node",
				domain.ErrForbidden, rc.MatterID, rc.NodeID,
			)
		}
	}
	matter, thread, err := g.deps.MatterOpener.OpenAgentMatter(ctx, auth.scope, OpenMatterInput{
		ThreadID:              threadID,
		OriginTurnID:          originTurnID,
		ParentMatterID:        rc.MatterID,
		SpaceID:               spaceID,
		ProjectID:             strings.TrimSpace(in.ProjectID),
		RepoIDs:               in.RepoIDs,
		CapabilityID:          capID,
		PreferTags:            in.PreferTags,
		PreferredNodeID:       prefNode,
		NodeRequires:          maps.Clone(in.NodeRequires),
		NodePrefers:           maps.Clone(in.NodePrefers),
		ReadOnly:              in.ReadOnly || rc.ReadOnly,
		CallerVisibility:      auth.vis,
		CallerToolsRestricted: rc.AllowedToolsRestricted,
		CallerAllowedTools:    slices.Clone(rc.AllowedTools),
		Title:                 title,
		Intent:                strings.TrimSpace(in.Intent),
		Kind:                  domain.MatterKind(strings.TrimSpace(in.Kind)),
		Mode:                  domain.MatterMode(strings.TrimSpace(in.Mode)),
		MaxBudgetUSD:          in.MaxBudgetUSD,
	})
	if err != nil {
		g.recordToolMetric("alex_open_matter", auth.vis, "error", start)
		return nil, openMatterOutput{}, err
	}
	g.recordToolMetric("alex_open_matter", auth.vis, "ok", start)
	return nil, openMatterOutput{
		MatterID:       matter.ID,
		ThreadID:       thread.ID,
		OriginThreadID: matter.OriginThreadID,
		OriginTurnID:   matter.OriginTurnID,
		Title:          matter.Title,
		State:          string(matter.State),
		WebPath:        "/?t=" + thread.ID,
	}, nil
}

type artifactPutInput struct {
	Name       string `json:"name" jsonschema:"Filename or label (1..200 chars, no path separators)"`
	MediaType  string `json:"media_type,omitempty" jsonschema:"Optional MIME type (default text/plain; charset=utf-8 or application/octet-stream)"`
	Content    string `json:"content" jsonschema:"Payload text (encoding=utf8) or base64-encoded bytes (encoding=base64)"`
	Encoding   string `json:"encoding,omitempty" jsonschema:"Payload encoding: utf8 (default) or base64"`
	SpaceID    string `json:"space_id,omitempty" jsonschema:"Optional Space ID when outside a bound run context (must match run Space if bound)"`
	ProjectID  string `json:"project_id,omitempty" jsonschema:"Optional Project ID in the same Space"`
	MatterID   string `json:"matter_id,omitempty" jsonschema:"Optional Matter ID (defaults to active run Matter)"`
	Visibility string `json:"visibility,omitempty" jsonschema:"Optional visibility (private|space|external_safe), bounded by caller ceiling"`
}

type artifactPutOutput struct {
	ArtifactID string `json:"artifact_id"`
	SpaceID    string `json:"space_id"`
	Name       string `json:"name"`
	MediaType  string `json:"media_type"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
}

func (g *Gateway) toolArtifactPut(ctx context.Context, _ *sdkmcp.CallToolRequest, in artifactPutInput) (*sdkmcp.CallToolResult, artifactPutOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Artifacts == nil {
		g.recordToolMetric("alex_artifact_put", auth.vis, "error", start)
		return nil, artifactPutOutput{}, errors.New("artifact store unavailable")
	}
	spaceID := strings.TrimSpace(in.SpaceID)
	if rc.SpaceID != "" {
		if spaceID != "" && spaceID != rc.SpaceID {
			g.recordToolMetric("alex_artifact_put", auth.vis, "error", start)
			return nil, artifactPutOutput{}, fmt.Errorf("%w: cross-space artifact write denied", domain.ErrForbidden)
		}
		spaceID = rc.SpaceID
	}
	if spaceID == "" {
		g.recordToolMetric("alex_artifact_put", auth.vis, "error", start)
		return nil, artifactPutOutput{}, errors.New("space_id is required")
	}
	vis := auth.vis
	if rawVis := strings.TrimSpace(in.Visibility); rawVis != "" {
		candidate := domain.Visibility(rawVis)
		if !domain.VisibilityAllows(auth.vis, candidate) {
			g.recordToolMetric("alex_artifact_put", auth.vis, "error", start)
			return nil, artifactPutOutput{}, fmt.Errorf("%w: requested visibility %q exceeds caller ceiling %q", domain.ErrForbidden, candidate, auth.vis)
		}
		vis = candidate
	}
	enc := strings.ToLower(strings.TrimSpace(in.Encoding))
	var payload []byte
	mediaType := strings.TrimSpace(in.MediaType)
	switch enc {
	case "", "utf8", "utf-8":
		payload = []byte(in.Content)
		if mediaType == "" {
			mediaType = "text/plain; charset=utf-8"
		}
	case "base64":
		decoded, err := base64.StdEncoding.DecodeString(in.Content)
		if err != nil {
			g.recordToolMetric("alex_artifact_put", auth.vis, "error", start)
			return nil, artifactPutOutput{}, fmt.Errorf("invalid base64 content: %w", err)
		}
		payload = decoded
		if mediaType == "" {
			mediaType = "application/octet-stream"
		}
	default:
		g.recordToolMetric("alex_artifact_put", auth.vis, "error", start)
		return nil, artifactPutOutput{}, fmt.Errorf("unsupported encoding %q (use utf8 or base64)", enc)
	}
	matterID := strings.TrimSpace(in.MatterID)
	if matterID == "" {
		matterID = rc.MatterID
	}
	art, err := g.deps.Artifacts.PutArtifact(ctx, auth.scope, ArtifactPutRequest{
		SpaceID:    spaceID,
		ProjectID:  strings.TrimSpace(in.ProjectID),
		MatterID:   matterID,
		RunID:      rc.RunID,
		Visibility: vis,
		Name:       in.Name,
		MediaType:  mediaType,
		Body:       bytes.NewReader(payload),
	})
	if err != nil {
		g.recordToolMetric("alex_artifact_put", auth.vis, "error", start)
		return nil, artifactPutOutput{}, err
	}
	g.recordToolMetric("alex_artifact_put", auth.vis, "ok", start)
	return nil, artifactPutOutput{
		ArtifactID: art.ID,
		SpaceID:    art.SpaceID,
		Name:       art.Name,
		MediaType:  art.MediaType,
		SHA256:     art.SHA256,
		SizeBytes:  art.SizeBytes,
	}, nil
}

type artifactGetInput struct {
	ArtifactID string `json:"artifact_id" jsonschema:"Identifier of the transfer artifact to fetch"`
	Encoding   string `json:"encoding,omitempty" jsonschema:"Optional forced output encoding: utf8 or base64"`
}

type artifactGetOutput struct {
	ArtifactID string `json:"artifact_id"`
	SpaceID    string `json:"space_id"`
	Name       string `json:"name"`
	MediaType  string `json:"media_type"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	Encoding   string `json:"encoding"`
	Content    string `json:"content"`
}

func (g *Gateway) toolArtifactGet(ctx context.Context, _ *sdkmcp.CallToolRequest, in artifactGetInput) (*sdkmcp.CallToolResult, artifactGetOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Artifacts == nil {
		g.recordToolMetric("alex_artifact_get", auth.vis, "error", start)
		return nil, artifactGetOutput{}, errors.New("artifact store unavailable")
	}
	art, data, err := g.deps.Artifacts.GetArtifact(ctx, auth.scope, strings.TrimSpace(in.ArtifactID), rc.SpaceID, auth.vis)
	if err != nil {
		g.recordToolMetric("alex_artifact_get", auth.vis, "error", start)
		return nil, artifactGetOutput{}, err
	}
	enc := "utf8"
	content := ""
	if strings.EqualFold(strings.TrimSpace(in.Encoding), "base64") || !utf8.Valid(data) {
		enc = "base64"
		content = base64.StdEncoding.EncodeToString(data)
	} else {
		content = string(data)
	}
	g.recordToolMetric("alex_artifact_get", auth.vis, "ok", start)
	return nil, artifactGetOutput{
		ArtifactID: art.ID,
		SpaceID:    art.SpaceID,
		Name:       art.Name,
		MediaType:  art.MediaType,
		SHA256:     art.SHA256,
		SizeBytes:  art.SizeBytes,
		Encoding:   enc,
		Content:    content,
	}, nil
}

type postUpdateToolInput struct {
	ThreadID  string `json:"thread_id,omitempty"`
	Title     string `json:"title,omitempty"`
	Markdown  string `json:"markdown"`
	LinkURL   string `json:"link_url,omitempty"`
	LinkLabel string `json:"link_label,omitempty"`
}

func (g *Gateway) toolPostUpdate(ctx context.Context, _ *sdkmcp.CallToolRequest, in postUpdateToolInput) (*sdkmcp.CallToolResult, ThreadUpdateResult, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Updates == nil {
		g.recordToolMetric("alex_post_update", auth.vis, "error", start)
		return nil, ThreadUpdateResult{}, errors.New("thread update poster unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric("alex_post_update", auth.vis, "denied", start)
		return nil, ThreadUpdateResult{}, fmt.Errorf("alex_post_update denied in read-only run: %w", domain.ErrForbidden)
	}
	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" {
		threadID = rc.ThreadID
	}
	if threadID == "" {
		g.recordToolMetric("alex_post_update", auth.vis, "error", start)
		return nil, ThreadUpdateResult{}, errors.New("thread_id is required when not running inside a thread")
	}
	markdown := strings.TrimSpace(in.Markdown)
	if markdown == "" {
		g.recordToolMetric("alex_post_update", auth.vis, "error", start)
		return nil, ThreadUpdateResult{}, errors.New("markdown content is required")
	}
	res, err := g.deps.Updates.PostThreadUpdate(ctx, auth.scope, ThreadUpdateInput{
		ThreadID:  threadID,
		TurnID:    rc.TurnID,
		RunID:     rc.RunID,
		SpaceID:   rc.SpaceID,
		MatterID:  rc.MatterID,
		Title:     strings.TrimSpace(in.Title),
		Markdown:  markdown,
		LinkURL:   strings.TrimSpace(in.LinkURL),
		LinkLabel: strings.TrimSpace(in.LinkLabel),
	})
	if err != nil {
		g.recordToolMetric("alex_post_update", auth.vis, "error", start)
		return nil, ThreadUpdateResult{}, err
	}
	g.recordToolMetric("alex_post_update", auth.vis, "ok", start)
	return nil, res, nil
}

type scheduleWakeupToolInput struct {
	ThreadID            string `json:"thread_id,omitempty"`
	Prompt              string `json:"prompt"`
	Reason              string `json:"reason,omitempty"`
	DelaySeconds        int64  `json:"delay_seconds,omitempty"`
	FireAt              string `json:"fire_at,omitempty"`
	CronExpr            string `json:"cron_expr,omitempty"`
	Timezone            string `json:"timezone,omitempty"`
	MaxRuns             int    `json:"max_runs,omitempty"`
	CancelOnKey         string `json:"cancel_on_key,omitempty"`
	MarkWaitingExternal bool   `json:"mark_waiting_external,omitempty"`
}

type scheduleWakeupToolOutput struct {
	TimerID     string `json:"timer_id"`
	ThreadID    string `json:"thread_id"`
	FireAt      string `json:"fire_at"`
	CronExpr    string `json:"cron_expr,omitempty"`
	Timezone    string `json:"timezone,omitempty"`
	CancelOnKey string `json:"cancel_on_key"`
}

func (g *Gateway) toolScheduleWakeup(ctx context.Context, _ *sdkmcp.CallToolRequest, in scheduleWakeupToolInput) (*sdkmcp.CallToolResult, scheduleWakeupToolOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.TimerScheduler == nil {
		g.recordToolMetric("alex_schedule_wakeup", auth.vis, "error", start)
		return nil, scheduleWakeupToolOutput{}, errors.New("timer scheduler unavailable")
	}
	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" {
		threadID = rc.ThreadID
	}
	if threadID == "" {
		g.recordToolMetric("alex_schedule_wakeup", auth.vis, "error", start)
		return nil, scheduleWakeupToolOutput{}, errors.New("thread_id is required when not running inside a thread")
	}
	var fireAtPtr *time.Time
	if raw := strings.TrimSpace(in.FireAt); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			g.recordToolMetric("alex_schedule_wakeup", auth.vis, "error", start)
			return nil, scheduleWakeupToolOutput{}, fmt.Errorf("invalid fire_at RFC3339 timestamp: %w", err)
		}
		fireAtPtr = &parsed
	}
	tm, err := g.deps.TimerScheduler.ScheduleWakeup(ctx, auth.scope, ScheduleWakeupInput{
		ThreadID:            threadID,
		Prompt:              in.Prompt,
		Reason:              in.Reason,
		DelaySeconds:        in.DelaySeconds,
		FireAt:              fireAtPtr,
		CronExpr:            strings.TrimSpace(in.CronExpr),
		Timezone:            strings.TrimSpace(in.Timezone),
		MaxRuns:             in.MaxRuns,
		CancelOnKey:         in.CancelOnKey,
		MarkWaitingExternal: in.MarkWaitingExternal,
		CreatedByRunID:      rc.RunID,
		ReadOnly:            rc.ReadOnly,
		SourceSpaceID:       rc.SpaceID,
	})
	if err != nil {
		g.recordToolMetric("alex_schedule_wakeup", auth.vis, "error", start)
		return nil, scheduleWakeupToolOutput{}, err
	}
	g.recordToolMetric("alex_schedule_wakeup", auth.vis, "ok", start)
	return nil, scheduleWakeupToolOutput{
		TimerID:     tm.ID,
		ThreadID:    threadID,
		FireAt:      tm.FireAt.UTC().Format(time.RFC3339),
		CronExpr:    strings.TrimSpace(in.CronExpr),
		Timezone:    strings.TrimSpace(in.Timezone),
		CancelOnKey: tm.CancelOnKey,
	}, nil
}

type cancelTimerToolInput struct {
	TimerID     string `json:"timer_id,omitempty"`
	CancelOnKey string `json:"cancel_on_key,omitempty"`
}

type cancelTimerToolOutput struct {
	Canceled int64 `json:"canceled"`
}

func (g *Gateway) toolCancelTimer(ctx context.Context, _ *sdkmcp.CallToolRequest, in cancelTimerToolInput) (*sdkmcp.CallToolResult, cancelTimerToolOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.TimerScheduler == nil {
		g.recordToolMetric("alex_cancel_timer", auth.vis, "error", start)
		return nil, cancelTimerToolOutput{}, errors.New("timer scheduler unavailable")
	}
	if rc.ReadOnly {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_readonly_write").Inc()
		g.recordToolMetric("alex_cancel_timer", auth.vis, "denied", start)
		return nil, cancelTimerToolOutput{}, fmt.Errorf("alex_cancel_timer denied in read-only run: %w", domain.ErrForbidden)
	}
	n, err := g.deps.TimerScheduler.CancelTimers(ctx, auth.scope, strings.TrimSpace(rc.SpaceID), in.TimerID, in.CancelOnKey)
	if err != nil {
		status := "error"
		if errors.Is(err, domain.ErrForbidden) {
			g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
			status = "denied"
		}
		g.recordToolMetric("alex_cancel_timer", auth.vis, status, start)
		return nil, cancelTimerToolOutput{}, err
	}
	g.recordToolMetric("alex_cancel_timer", auth.vis, "ok", start)
	return nil, cancelTimerToolOutput{Canceled: n}, nil
}

type listTimersToolInput struct {
	ThreadID   string `json:"thread_id,omitempty"`
	AllThreads bool   `json:"all_threads,omitempty"`
}

type listTimersToolOutput struct {
	Timers []ScheduledTimerSummary `json:"timers"`
}

func (g *Gateway) toolListTimers(ctx context.Context, _ *sdkmcp.CallToolRequest, in listTimersToolInput) (*sdkmcp.CallToolResult, listTimersToolOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.TimerScheduler == nil {
		g.recordToolMetric("alex_list_timers", auth.vis, "error", start)
		return nil, listTimersToolOutput{}, errors.New("timer scheduler unavailable")
	}
	threadID := strings.TrimSpace(in.ThreadID)
	if !in.AllThreads && threadID == "" {
		threadID = rc.ThreadID
	}
	items, err := g.deps.TimerScheduler.ListTimers(ctx, auth.scope, threadID)
	if err != nil {
		g.recordToolMetric("alex_list_timers", auth.vis, "error", start)
		return nil, listTimersToolOutput{}, err
	}
	g.recordToolMetric("alex_list_timers", auth.vis, "ok", start)
	return nil, listTimersToolOutput{Timers: items}, nil
}

type listNodesToolInput struct {
	NodeID string `json:"node_id,omitempty" jsonschema:"Optional node ID to filter results to a single node"`
}

type nodeSummaryDTO struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	State            domain.NodeState  `json:"state"`
	ActiveSlots      int               `json:"active_slots"`
	CapacitySlots    int               `json:"capacity_slots"`
	HarnessInstances []string          `json:"harness_instances"`
	Labels           map[string]string `json:"labels,omitempty"`
	NodeVersion      string            `json:"node_version,omitempty"`
	NodeCommit       string            `json:"node_commit,omitempty"`
	LastHeartbeatAt  *time.Time        `json:"last_heartbeat_at,omitempty"`
}

type harnessHealthDTO struct {
	NodeID            string              `json:"node_id"`
	HarnessInstanceID string              `json:"harness_instance_id"`
	QuotaPool         string              `json:"quota_pool,omitempty"`
	State             domain.CircuitState `json:"state"`
	CooldownUntil     *time.Time          `json:"cooldown_until,omitempty"`
	LastReason        string              `json:"last_reason,omitempty"`
	UpdatedAt         time.Time           `json:"updated_at"`
}

type listNodesToolOutput struct {
	Nodes         []nodeSummaryDTO   `json:"nodes"`
	HarnessHealth []harnessHealthDTO `json:"harness_health"`
}

type listCapabilitiesToolInput struct {
	SpaceID string `json:"space_id,omitempty" jsonschema:"Optional Space ID (defaults to active run Space)"`
}

func (g *Gateway) toolListCapabilities(ctx context.Context, _ *sdkmcp.CallToolRequest, in listCapabilitiesToolInput) (*sdkmcp.CallToolResult, CapabilityCatalog, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Capabilities == nil {
		g.recordToolMetric("alex_list_capabilities", auth.vis, "error", start)
		return nil, CapabilityCatalog{}, errors.New("capability catalog unavailable")
	}
	spaceID, err := enforceReadableSpace(rc, in.SpaceID)
	if err != nil {
		g.recordToolMetric("alex_list_capabilities", auth.vis, "error", start)
		return nil, CapabilityCatalog{}, err
	}
	catalog, err := g.deps.Capabilities.ListCapabilityCatalog(ctx, auth.scope, spaceID)
	if err != nil {
		g.recordToolMetric("alex_list_capabilities", auth.vis, "error", start)
		return nil, CapabilityCatalog{}, err
	}
	g.recordToolMetric("alex_list_capabilities", auth.vis, "ok", start)
	return nil, catalog, nil
}

type projectMetaInput struct {
	SpaceID   string `json:"space_id,omitempty" jsonschema:"Optional target space (defaults to active Space)"`
	ProjectID string `json:"project_id,omitempty" jsonschema:"Optional project ID or slug filter; leave empty to list all Space projects"`
	RepoID    string `json:"repo_id,omitempty" jsonschema:"Optional repository ID, slug, or alias filter"`
}

func (g *Gateway) toolGetProjectMeta(ctx context.Context, _ *sdkmcp.CallToolRequest, in projectMetaInput) (*sdkmcp.CallToolResult, ProjectMetaCatalog, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.ProjectMeta == nil {
		g.recordToolMetric("alex_get_project_meta", auth.vis, "error", start)
		return nil, ProjectMetaCatalog{}, errors.New("project meta provider unavailable")
	}
	spaceID, err := enforceStrictSpace(rc, in.SpaceID)
	if err != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_get_project_meta", auth.vis, "denied", start)
		return nil, ProjectMetaCatalog{}, err
	}
	catalog, err := g.deps.ProjectMeta.GetProjectMeta(ctx, auth.scope, spaceID, in.ProjectID, in.RepoID, auth.vis)
	if err != nil {
		g.recordToolMetric("alex_get_project_meta", auth.vis, "error", start)
		return nil, ProjectMetaCatalog{}, err
	}
	g.recordToolMetric("alex_get_project_meta", auth.vis, "ok", start)
	return nil, catalog, nil
}

type graphNeighborsInput struct {
	SpaceID   string   `json:"space_id,omitempty" jsonschema:"Optional target space (defaults to active Space)"`
	EntityID  string   `json:"entity_id" jsonschema:"Canonical entity ID (e.g. repo:alex, project:platform, adr:adr-001, doc:slug)"`
	RelTypes  []string `json:"rel_types,omitempty" jsonschema:"Optional relation type filter (e.g. depends_on, calls, belongs_to, references)"`
	Direction string   `json:"direction,omitempty" jsonschema:"Traversal direction: in, out, or both (default both)"`
	Depth     int      `json:"depth,omitempty" jsonschema:"Traversal hop depth: 1 (default) or 2"`
}

func (g *Gateway) toolGraphNeighbors(ctx context.Context, _ *sdkmcp.CallToolRequest, in graphNeighborsInput) (*sdkmcp.CallToolResult, domain.SAG2GraphSubgraph, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Graph == nil {
		g.recordToolMetric("alex_graph_neighbors", auth.vis, "error", start)
		return nil, domain.SAG2GraphSubgraph{}, errors.New("knowledge graph unavailable")
	}
	if strings.TrimSpace(in.EntityID) == "" {
		g.recordToolMetric("alex_graph_neighbors", auth.vis, "error", start)
		return nil, domain.SAG2GraphSubgraph{}, fmt.Errorf("entity_id is required: %w", domain.ErrInvalidInput)
	}
	spaceID, err := enforceStrictSpace(rc, in.SpaceID)
	if err != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_graph_neighbors", auth.vis, "denied", start)
		return nil, domain.SAG2GraphSubgraph{}, err
	}
	sub, err := g.deps.Graph.QueryGraphNeighbors(ctx, auth.scope, domain.SAG2GraphQuery{
		SpaceID:    spaceID,
		EntityID:   in.EntityID,
		RelTypes:   in.RelTypes,
		Direction:  in.Direction,
		Depth:      in.Depth,
		Visibility: auth.vis,
	})
	if err != nil {
		g.recordToolMetric("alex_graph_neighbors", auth.vis, "error", start)
		return nil, domain.SAG2GraphSubgraph{}, err
	}
	g.recordToolMetric("alex_graph_neighbors", auth.vis, "ok", start)
	return nil, sub, nil
}

func (g *Gateway) toolListNodes(ctx context.Context, _ *sdkmcp.CallToolRequest, in listNodesToolInput) (*sdkmcp.CallToolResult, listNodesToolOutput, error) {
	auth := authFromContext(ctx)
	start := time.Now()
	if g.deps.Nodes == nil {
		g.recordToolMetric("alex_list_nodes", auth.vis, "error", start)
		return nil, listNodesToolOutput{}, errors.New("node inspector unavailable")
	}
	nodes, err := g.deps.Nodes.ListNodes(ctx, auth.scope)
	if err != nil {
		g.recordToolMetric("alex_list_nodes", auth.vis, "error", start)
		return nil, listNodesToolOutput{}, err
	}
	health, err := g.deps.Nodes.ListHarnessHealth(ctx, auth.scope)
	if err != nil {
		g.recordToolMetric("alex_list_nodes", auth.vis, "error", start)
		return nil, listNodesToolOutput{}, err
	}
	filterID := strings.TrimSpace(in.NodeID)
	out := listNodesToolOutput{
		Nodes:         make([]nodeSummaryDTO, 0, len(nodes)),
		HarnessHealth: make([]harnessHealthDTO, 0, len(health)),
	}
	for _, n := range nodes {
		if filterID != "" && n.ID != filterID {
			continue
		}
		out.Nodes = append(out.Nodes, nodeSummaryDTO{
			ID:               n.ID,
			Name:             n.Name,
			State:            n.State,
			ActiveSlots:      n.ActiveSlots,
			CapacitySlots:    n.CapacitySlots,
			HarnessInstances: slices.Clone(n.HarnessInstances),
			Labels:           maps.Clone(n.Labels),
			NodeVersion:      n.NodeVersion,
			NodeCommit:       n.NodeCommit,
			LastHeartbeatAt:  n.LastHeartbeatAt,
		})
	}
	for _, h := range health {
		if filterID != "" && h.NodeID != filterID {
			continue
		}
		out.HarnessHealth = append(out.HarnessHealth, harnessHealthDTO{
			NodeID:            h.NodeID,
			HarnessInstanceID: h.HarnessInstanceID,
			QuotaPool:         h.QuotaPool,
			State:             h.State,
			CooldownUntil:     h.CooldownUntil,
			LastReason:        h.LastReason,
			UpdatedAt:         h.UpdatedAt,
		})
	}
	g.recordToolMetric("alex_list_nodes", auth.vis, "ok", start)
	return nil, out, nil
}

type secretUseInput struct {
	MatterID string `json:"matter_id,omitempty" jsonschema:"Optional Matter ID requesting the secret"`
	SpaceID  string `json:"space_id,omitempty" jsonschema:"Logical space holding the secret (default personal)"`
	Name     string `json:"name" jsonschema:"Secret name registered in Alex Vault"`
	Reason   string `json:"reason,omitempty" jsonschema:"Brief explanation of why this secret is required"`
}

type secretUseOutput struct {
	GateID  string `json:"gate_id"`
	Status  string `json:"status"`
	SpaceID string `json:"space_id"`
	Name    string `json:"name"`
}

func (g *Gateway) toolSecretUse(ctx context.Context, _ *sdkmcp.CallToolRequest, in secretUseInput) (*sdkmcp.CallToolResult, secretUseOutput, error) {
	auth := authFromContext(ctx)
	rc := runContextFromContext(ctx)
	start := time.Now()
	if g.deps.Secrets == nil || g.deps.SecretGrants == nil {
		g.recordToolMetric("alex_secret_use", auth.vis, "error", start)
		return nil, secretUseOutput{}, errors.New("vault secret grant workflow unavailable")
	}
	spaceID, err := enforceStrictSpace(rc, in.SpaceID)
	if err != nil {
		g.deps.Metrics.SecurityDenials.WithLabelValues("mcp_space_boundary").Inc()
		g.recordToolMetric("alex_secret_use", auth.vis, "denied", start)
		return nil, secretUseOutput{}, err
	}
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	if domain.IsReservedSecretSpace(spaceID) {
		g.recordToolMetric("alex_secret_use", auth.vis, "denied", start)
		return nil, secretUseOutput{}, fmt.Errorf("reserved internal secret space %q: %w", spaceID, domain.ErrForbidden)
	}
	name := strings.TrimSpace(in.Name)
	// Verify the secret exists in the caller's tenant/space without exposing plaintext.
	metas, err := g.deps.Secrets.ListSecrets(ctx, auth.scope, spaceID)
	if err != nil {
		g.recordToolMetric("alex_secret_use", auth.vis, "error", start)
		return nil, secretUseOutput{}, err
	}
	found := false
	for _, m := range metas {
		if m.Name == name {
			found = true
			break
		}
	}
	if !found {
		g.recordToolMetric("alex_secret_use", auth.vis, "error", start)
		return nil, secretUseOutput{}, fmt.Errorf("secret %s/%s: %w", spaceID, name, domain.ErrNotFound)
	}
	gate, err := g.deps.SecretGrants.RequestSecretGrant(ctx, auth.scope, in.MatterID, spaceID, name, in.Reason)
	if err != nil {
		g.recordToolMetric("alex_secret_use", auth.vis, "error", start)
		return nil, secretUseOutput{}, err
	}
	g.recordToolMetric("alex_secret_use", auth.vis, "ok", start)
	return nil, secretUseOutput{
		GateID:  gate.ID,
		Status:  "awaiting_approval",
		SpaceID: spaceID,
		Name:    name,
	}, nil
}

func (g *Gateway) recordToolMetric(name string, vis domain.Visibility, status string, start time.Time) {
	g.deps.Metrics.MCPToolCalls.WithLabelValues(name, string(vis), status).Inc()
	g.deps.Metrics.MCPToolDuration.WithLabelValues(name).Observe(time.Since(start).Seconds())
}

func authFromContext(ctx context.Context) reqAuth {
	if v, ok := ctx.Value(reqAuthKey{}).(reqAuth); ok {
		return v
	}
	// Fail closed: never grant default tenant or private visibility without explicit auth context.
	return reqAuth{
		vis: domain.VisibilityExternalSafe,
	}
}

type bearerRoundTripper struct {
	base  http.RoundTripper
	token string
}

func (t bearerRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+t.token)
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}

func enforceReadableSpace(rc RunContext, requested string) (string, error) {
	bound := strings.TrimSpace(rc.SpaceID)
	req := strings.TrimSpace(requested)
	if bound == "" {
		return req, nil
	}
	if req == "" {
		return bound, nil
	}
	if req != bound && req != domain.SharedSpaceID {
		return "", fmt.Errorf("cross-space read %q denied for run bound to space %q: %w", req, bound, domain.ErrForbidden)
	}
	return req, nil
}

func enforceStrictSpace(rc RunContext, requested string) (string, error) {
	bound := strings.TrimSpace(rc.SpaceID)
	req := strings.TrimSpace(requested)
	if bound == "" {
		return req, nil
	}
	if req == "" {
		return bound, nil
	}
	if req != bound {
		return "", fmt.Errorf("cross-space access %q denied for run bound to space %q: %w", req, bound, domain.ErrForbidden)
	}
	return req, nil
}

func (g *Gateway) enforceMatterSpace(ctx context.Context, scope domain.AuthScope, rc RunContext, matterID string) error {
	bound := strings.TrimSpace(rc.SpaceID)
	if bound == "" {
		return nil
	}
	matterID = strings.TrimSpace(matterID)
	if matterID == "" {
		return fmt.Errorf("matter_id required: %w", domain.ErrInvalidInput)
	}
	if g.deps.Matters == nil {
		if strings.TrimSpace(rc.MatterID) != "" && matterID == strings.TrimSpace(rc.MatterID) {
			return nil
		}
		return fmt.Errorf("cross-space matter verification unavailable: %w", domain.ErrForbidden)
	}
	m, err := g.deps.Matters.GetMatter(ctx, scope, matterID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(m.SpaceID) != bound {
		return fmt.Errorf("cross-space matter access %q (space %q != %q) denied: %w", matterID, m.SpaceID, bound, domain.ErrForbidden)
	}
	return nil
}

func normalizeRelBrainPath(raw string) string {
	clean := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"), "/")
	parts := strings.Split(clean, "/")
	stack := make([]string, 0, len(parts))
	for _, p := range parts {
		switch p {
		case "", ".":
		case "..":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		default:
			stack = append(stack, p)
		}
	}
	return strings.Join(stack, "/")
}

func brainPathSegment(cleanPath string, idx int) string {
	parts := strings.Split(cleanPath, "/")
	if idx < 0 || idx >= len(parts) {
		return ""
	}
	return strings.TrimSpace(parts[idx])
}

func enforceBrainReadPath(rc RunContext, vis domain.Visibility, rawPath, docSpace string) error {
	bound := strings.TrimSpace(rc.SpaceID)
	if bound == "" {
		return nil
	}
	clean := normalizeRelBrainPath(rawPath)
	switch {
	case strings.HasPrefix(clean, "me/"):
		if vis == domain.VisibilityExternalSafe {
			return fmt.Errorf("owner profile read denied at external_safe visibility: %w", domain.ErrForbidden)
		}
		return nil
	case strings.HasPrefix(clean, "masks/"):
		slug := brainPathSegment(clean, 1)
		if rc.MaskID != "" && slug != "" && slug != rc.MaskID {
			return fmt.Errorf("cross-mask brain read %q denied for mask %q: %w", clean, rc.MaskID, domain.ErrForbidden)
		}
		return nil
	case strings.HasPrefix(clean, "spaces/"):
		seg := brainPathSegment(clean, 1)
		if seg != "" && seg != bound && seg != domain.SharedSpaceID {
			return fmt.Errorf("cross-space brain read %q denied for space %q: %w", clean, bound, domain.ErrForbidden)
		}
	case strings.HasPrefix(clean, "shared/"):
		return nil
	}
	if s := strings.TrimSpace(docSpace); s != "" && s != bound && s != domain.SharedSpaceID {
		return fmt.Errorf("cross-space brain doc in %q denied for space %q: %w", s, bound, domain.ErrForbidden)
	}
	return nil
}

func enforceBrainWriteBoundary(rc RunContext, rawPath, requestedSpace, category string) (string, error) {
	cleanCat := strings.ToLower(strings.TrimSpace(category))
	switch cleanCat {
	case "me":
		return "", fmt.Errorf("direct write to owner L0 category %q is forbidden; use sedimentation suggestions: %w", cleanCat, domain.ErrForbidden)
	case "masks", "agents":
		return "", fmt.Errorf("direct runtime write to category %q is forbidden; update roles via Hub settings/API: %w", cleanCat, domain.ErrForbidden)
	}
	clean := normalizeRelBrainPath(rawPath)
	if clean != "" {
		switch {
		case strings.HasPrefix(clean, "me/"):
			return "", fmt.Errorf("direct write to owner L0 profile %q is forbidden; use sedimentation suggestions: %w", clean, domain.ErrForbidden)
		case strings.HasPrefix(clean, "masks/"), strings.HasPrefix(clean, "agents/"):
			return "", fmt.Errorf("direct runtime write to role document %q is forbidden; update roles via Hub settings/API: %w", clean, domain.ErrForbidden)
		}
	}
	if prefix := normalizeRelBrainPath(rc.BrainWritePrefix); prefix != "" {
		if !strings.HasSuffix(prefix, "/") {
			prefix += "/"
		}
		if clean == "" || !strings.HasPrefix(clean, prefix) {
			return "", fmt.Errorf("brain write restricted to prefix %q (got path=%q): %w", prefix, rawPath, domain.ErrForbidden)
		}
		base := strings.ToLower(filepath.Base(clean))
		for _, denied := range rc.BrainWriteDenyFiles {
			if base == strings.ToLower(strings.TrimSpace(denied)) {
				return "", fmt.Errorf("brain write to protected file %q is forbidden: %w", base, domain.ErrForbidden)
			}
		}
	}
	bound := strings.TrimSpace(rc.SpaceID)
	if bound == "" {
		return strings.TrimSpace(requestedSpace), nil
	}
	if clean != "" {
		switch {
		case strings.HasPrefix(clean, "spaces/"):
			seg := brainPathSegment(clean, 1)
			if seg != "" && seg != bound {
				return "", fmt.Errorf("cross-space brain write %q denied for space %q: %w", clean, bound, domain.ErrForbidden)
			}
		case strings.HasPrefix(clean, "shared/"):
			if bound != domain.SharedSpaceID {
				return "", fmt.Errorf("shared brain write %q denied for space %q: %w", clean, bound, domain.ErrForbidden)
			}
		}
	}
	return enforceStrictSpace(rc, requestedSpace)
}

func (g *Gateway) recordCall(ctx context.Context, scope domain.AuthScope, key, name string, ok bool) {
	rc := runContextFromContext(ctx)
	if g.deps.Events == nil || rc.RunID == "" || rc.SpaceID == "" {
		return
	}
	raw, err := json.Marshal(map[string]any{"key": key, "action": name, "ok": ok})
	if err != nil {
		obs.Logger(ctx).Warn("encode capability receipt", "err", err)
		return
	}
	if err := g.deps.Events.AppendEvent(ctx, scope, domain.Event{ID: domain.NewID(), SpaceID: rc.SpaceID, ActorUserID: scope.UserID, Visibility: domain.VisibilityPrivate, Identity: domain.IdentitySystem, Source: "gateway", Kind: "tool.invoked", RunID: rc.RunID, MatterID: rc.MatterID, ThreadID: rc.ThreadID, NodeID: rc.NodeID, OccurredAt: time.Now().UTC(), TraceID: obs.GetCorrelation(ctx).TraceID, Summary: "能力调用记录", PayloadJSON: raw}); err != nil {
		obs.Logger(ctx).Warn("record capability receipt", "run_id", rc.RunID, "err", err)
	}
}
