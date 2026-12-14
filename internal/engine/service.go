package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	// OutboxTopicNodeStartRun is emitted transactionally when a Run is queued for a Node.
	OutboxTopicNodeStartRun = "node.start_run"
	// OutboxTopicGateResolved is emitted transactionally when a Gate reaches resolved.
	OutboxTopicGateResolved = "gate.resolved"
	// OutboxTopicMatterMilestone is emitted transactionally when a derived Matter reaches a milestone state.
	OutboxTopicMatterMilestone = "matter.milestone"
)

// DispatchStartRunPayload is the JSON body stored in OutboxTopicNodeStartRun.
type DispatchStartRunPayload struct {
	FreshCheckout         bool                       `json:"fresh_checkout,omitempty"`
	GoalGateID            string                     `json:"goal_gate_id,omitempty"`
	TenantID              string                     `json:"tenant_id"`
	UserID                string                     `json:"user_id"`
	MatterID              string                     `json:"matter_id,omitempty"`
	StepID                string                     `json:"step_id,omitempty"`
	ThreadID              string                     `json:"thread_id,omitempty"`
	TurnID                string                     `json:"turn_id,omitempty"`
	RunID                 string                     `json:"run_id"`
	NodeID                string                     `json:"node_id"`
	HarnessInstanceID     string                     `json:"harness_instance_id"`
	Model                 string                     `json:"model,omitempty"`
	ReasoningEffort       string                     `json:"reasoning_effort,omitempty"`
	Prompt                string                     `json:"prompt"`
	ContextPackJSON       []byte                     `json:"context_pack_json,omitempty"`
	Workdir               string                     `json:"workdir,omitempty"`
	RepoDir               string                     `json:"repo_dir,omitempty"`
	SpaceSlug             string                     `json:"space_slug,omitempty"`
	ProjectSlug           string                     `json:"project_slug,omitempty"`
	RepoMounts            []domain.MountedRepoSpec   `json:"repo_mounts,omitempty"`
	RemoteRepos           []domain.RemoteRepoHint    `json:"remote_repos,omitempty"`
	RepoAccessMode        domain.RepoAccessMode      `json:"repo_access_mode,omitempty"`
	BaseRef               string                     `json:"base_ref,omitempty"`
	ParkedSessionID       string                     `json:"parked_session_id,omitempty"`
	WorktreeScope         string                     `json:"worktree_scope,omitempty"`
	ExternalAssistant     bool                       `json:"external_assistant,omitempty"`
	AssistantExecMode     string                     `json:"assistant_exec_mode,omitempty"`
	MaskID                string                     `json:"mask_id,omitempty"`
	PrincipalActor        string                     `json:"principal_actor,omitempty"`
	ReadOnly              bool                       `json:"readonly,omitempty"`
	Visibility            domain.Visibility          `json:"visibility,omitempty"`
	StaticContextMarkdown string                     `json:"static_context_markdown,omitempty"`
	InputAttachments      []domain.RunAttachmentSpec `json:"input_attachments,omitempty"`
	Traceparent           string                     `json:"traceparent,omitempty"`
}

// RebaseOutcome carries the result of a Node-side deterministic AutoRebase.
type RebaseOutcome struct {
	Clean         bool     `json:"clean"`
	HeadSHA       string   `json:"head_sha"`
	ConflictFiles []string `json:"conflict_files,omitempty"`
}

// MergeBranchOutcome carries the verified result of a Node-side git merge (and optional push).
type MergeBranchOutcome struct {
	MergedSHA    string `json:"merged_sha"`
	TargetBranch string `json:"target_branch"`
	Pushed       bool   `json:"pushed"`
}

// SecretRef identifies an approved one-time Vault secret reference (never holds plaintext).
type SecretRef struct {
	SpaceID string
	Name    string
}

// VerifyRepoAccessInput instructs an execution Node to probe Git or directory access for a binding.
type VerifyRepoAccessInput struct {
	MountMode        domain.RepoMountMode
	VCSType          string // "" (auto-detect for attached) | git | directory
	RemoteURL        string
	NormalizedRemote string
	LocalPath        string
	AccessMode       domain.RepoAccessMode
	TimeoutSeconds   int
	TenantID         string
	SpaceSlug        string
	RepoSlug         string
}

// VerifyRepoAccessOutcome captures the structured probe returned by a Node inside CommandAck.result_json.
type VerifyRepoAccessOutcome struct {
	OK                    bool                    `json:"ok"`
	VerifyStatus          domain.RepoVerifyStatus `json:"verify_status"`
	VCSType               string                  `json:"vcs_type,omitempty"`
	DetectedRemoteURL     string                  `json:"detected_remote_url,omitempty"`
	CanonicalPath         string                  `json:"canonical_path,omitempty"`
	Shareable             bool                    `json:"shareable,omitempty"`
	ResolvedDefaultBranch string                  `json:"resolved_default_branch,omitempty"`
	NormalizedOrigin      string                  `json:"normalized_origin,omitempty"`
	ErrorCode             string                  `json:"error_code,omitempty"`
	Message               string                  `json:"message,omitempty"`
}

// CleanupWorkspaceInput requests cleanup of a Node-managed bare mirror or run workspace directory.
type CleanupWorkspaceInput struct {
	Kind             string
	TargetRelPath    string
	AttachedRepoPath string
}

// CleanupWorkspaceOutcome reports what the Node removed or pruned.
type CleanupWorkspaceOutcome struct {
	OK      bool   `json:"ok"`
	Removed bool   `json:"removed"`
	Pruned  bool   `json:"pruned"`
	Message string `json:"message,omitempty"`
}

// ProfileRepositoryInput instructs an execution Node to run read-only profiling and optional git fetch.
type ProfileRepositoryInput struct {
	MountMode        domain.RepoMountMode
	VCSType          string
	RemoteURL        string
	LocalPath        string
	DefaultBranch    string
	TenantID         string
	SpaceSlug        string
	RepoSlug         string
	FetchRemote      bool
	KnownRevision    string
	DeepBaseRevision string
	TimeoutSeconds   int
}

// NodeCommander is the narrow transport port Engine uses to send synchronous control commands to a Node.
type NodeCommander interface {
	CancelRun(ctx context.Context, nodeID, runID, subtaskID string) error
	ResolvePermission(ctx context.Context, nodeID, runID, requestID, chosenOption, note string) error
	RollbackCheckpoint(ctx context.Context, nodeID, runID, matterID, worktreeDir, checkpointRef string) error
	RebaseWorktree(ctx context.Context, nodeID, matterID, worktreeDir, targetRef string, abortOnConflict bool) (RebaseOutcome, error)
	MergeWorktree(ctx context.Context, nodeID, matterID, repoDir, worktreeDir, targetRef, expectedHeadSHA string, push bool) (MergeBranchOutcome, error)
	VerifyRepoAccess(ctx context.Context, nodeID string, req VerifyRepoAccessInput) (VerifyRepoAccessOutcome, error)
	ProfileRepository(ctx context.Context, nodeID string, req ProfileRepositoryInput) (domain.SourceProfileSnapshot, error)
	CleanupWorkspace(ctx context.Context, nodeID string, req CleanupWorkspaceInput) (CleanupWorkspaceOutcome, error)
}

// HTMLPublishFunc renders Markdown and writes an immutable page under /p/{id}, returning its path.
type HTMLPublishFunc func(ctx context.Context, title, markdownBody string) (string, error)

// Service coordinates Matters, Steps, Runs, Gates, Budget Guardrails, persistent MergeQueue, and Scheduling.
type Service struct {
	store                domain.Store
	metrics              *obs.Metrics
	now                  func() time.Time
	budgetMu             sync.RWMutex // guards budgetLimits
	budgetLimits         BudgetLimits
	defaultFallbacks     []string
	commander            NodeCommander
	onGateOpened         func(domain.Gate)
	onTurnCreated        func(tenantID string, turn domain.Turn, run domain.Run, linkedMatter *domain.Matter, mergedCount int)
	onTurnTerminal       func(tenantID string, run domain.Run)
	onThreadInboxUpdated func(tenantID, threadID string, queuedCount int)
	onMatterMilestone    func(payload MatterMilestonePayload, turn domain.Turn)
	onThreadUpdated      func(tenantID string, thread domain.Thread)
	publishHTML          HTMLPublishFunc

	bgCtx         context.Context
	bgCancel      context.CancelFunc
	bgWG          sync.WaitGroup
	brain         domain.BrainStore
	secretStore   domain.SecretStore
	artifactStore ArtifactBlobStore

	triageMu         sync.RWMutex // guards triageCfg, mediaCfg, triageClassifier, triageGenerator
	triageCfg        domain.TriageConfig
	mediaCfg         domain.MediaConfig
	triageClassifier TopicClassifier
	triageGenerator  TriageTextGenerator

	sag2Mu      sync.Mutex // guards sag2Index, sag2Scorer, sag2LLM, sag2JevCB, sag2LLMCB
	sag2WriteMu sync.Mutex // serializes incremental SAG2 upserts against full atomic rebuilds
	sag2Index   domain.SAG2Index
	sag2Scorer  EvidenceScorer
	sag2LLM     KnowledgeLLMHelper
	sag2JevCB   sag2CircuitBreaker
	sag2LLMCB   sag2CircuitBreaker

	repoProfileMu       sync.Mutex // guards repoProfileInFlight, repoProfileFailures
	repoProfileInFlight map[string]struct{}
	repoProfileFailures map[string]repoProfileBackoffState

	egressMu             sync.RWMutex // guards onOwnerDMNotice, assistantGuardModel, assistantToolCatalog, assistantExecutor
	onOwnerDMNotice      func(ctx context.Context, scope domain.AuthScope, preferredChannel, title, body, threadID, matterID string)
	assistantGuardModel  AssistantGuardModel
	assistantToolCatalog func(ctx context.Context, scope domain.AuthScope) []AssistantCatalogTool
	assistantExecutor    AssistantRunExecutor

	modelCatalog *ModelCatalog
}

type repoProfileBackoffState struct {
	consecutiveFailures int
	nextRetryAt         time.Time
}

// NewService constructs a core Engine service.
func NewService(store domain.Store, metrics *obs.Metrics) *Service {
	if metrics == nil {
		metrics = obs.NewMetrics()
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	return &Service{
		store:               store,
		metrics:             metrics,
		now:                 func() time.Time { return time.Now().UTC() },
		bgCtx:               bgCtx,
		bgCancel:            bgCancel,
		repoProfileInFlight: make(map[string]struct{}),
		repoProfileFailures: make(map[string]repoProfileBackoffState),
		modelCatalog:        NewModelCatalog(),
		defaultFallbacks:    []string{"claude-code", "codex", "agy"},
	}
}

// PeekApprovedSecrets returns all unreserved, unconsumed owner-approved one-time Vault secret grants
// for matterID without modifying their state.
func (s *Service) PeekApprovedSecrets(ctx context.Context, scope domain.AuthScope, matterID string) ([]domain.ApprovedSecretGrant, error) {
	if scope.TenantID == "" || matterID == "" {
		return nil, nil
	}
	return s.store.Gates().ListPendingSecretGrants(ctx, scope, matterID)
}

// WithBudgetLimits overrides the 3-tier cost hard caps.
func (s *Service) WithBudgetLimits(limits BudgetLimits) *Service {
	s.SetBudgetLimits(limits)
	return s
}

// SetOwnerDMNoticeHook registers the server callback that emits owner.dm_notice SSE frames.
func (s *Service) SetOwnerDMNoticeHook(fn func(ctx context.Context, scope domain.AuthScope, preferredChannel, title, body, threadID, matterID string)) {
	s.egressMu.Lock()
	s.onOwnerDMNotice = fn
	s.egressMu.Unlock()
}

// SetAssistantGuardModel overrides the Jev/LLM guard model (primarily for deterministic testing).
func (s *Service) SetAssistantGuardModel(m AssistantGuardModel) {
	s.egressMu.Lock()
	s.assistantGuardModel = m
	s.egressMu.Unlock()
}

// SetAssistantToolCatalog registers the server callback listing real MCP tools with external_safe metadata.
func (s *Service) SetAssistantToolCatalog(fn func(ctx context.Context, scope domain.AuthScope) []AssistantCatalogTool) {
	s.egressMu.Lock()
	s.assistantToolCatalog = fn
	s.egressMu.Unlock()
}

// SetAssistantExecutor registers an optional scoped executor for Tier-2 assistant runs requiring tools.
func (s *Service) SetAssistantExecutor(fn AssistantRunExecutor) {
	s.egressMu.Lock()
	s.assistantExecutor = fn
	s.egressMu.Unlock()
}

// BudgetLimits returns the active 3-tier cost hard caps safely under read lock.
func (s *Service) BudgetLimits() BudgetLimits {
	s.budgetMu.RLock()
	defer s.budgetMu.RUnlock()
	return s.budgetLimits
}

// SetBudgetLimits updates the active 3-tier cost hard caps safely at runtime.
func (s *Service) SetBudgetLimits(limits BudgetLimits) {
	s.budgetMu.Lock()
	s.budgetLimits = limits
	s.budgetMu.Unlock()
}

// SetCommander binds the live Hub -> Node command transport (implemented by server.NodeHub).
func (s *Service) SetCommander(cmd NodeCommander) {
	s.commander = cmd
}

// SetGateOpenedHook registers a best-effort observer invoked whenever Engine opens a Gate.
func (s *Service) SetGateOpenedHook(fn func(domain.Gate)) {
	s.onGateOpened = fn
}

// SetTurnCreatedHook registers a best-effort observer invoked whenever a Turn Run is created
// (including automatic drains from the per-thread inbox queue).
func (s *Service) SetTurnCreatedHook(fn func(tenantID string, turn domain.Turn, run domain.Run, linkedMatter *domain.Matter, mergedCount int)) {
	s.onTurnCreated = fn
}

// SetTurnTerminalHook registers a best-effort observer invoked when a Turn's final Run terminates
// without an automatic fallback or cold-start retry (used by bridges to settle paused quota cards).
func (s *Service) SetTurnTerminalHook(fn func(tenantID string, run domain.Run)) {
	s.onTurnTerminal = fn
}

// SetThreadInboxHook registers a best-effort observer invoked when a Thread's queued inbox count changes.
func (s *Service) SetThreadInboxHook(fn func(tenantID, threadID string, queuedCount int)) {
	s.onThreadInboxUpdated = fn
}

// SetMatterMilestoneHook registers a best-effort observer invoked after a derived Matter milestone
// receipt Turn is appended to its origin Thread.
func (s *Service) SetMatterMilestoneHook(fn func(payload MatterMilestonePayload, turn domain.Turn)) {
	s.onMatterMilestone = fn
}

// SetThreadUpdatedHook registers a best-effort observer invoked when a Thread's metadata
// (such as an asynchronously summarized title) changes.
func (s *Service) SetThreadUpdatedHook(fn func(tenantID string, thread domain.Thread)) {
	s.onThreadUpdated = fn
}

func (s *Service) notifyThreadUpdated(tenantID string, th domain.Thread) {
	if s.onThreadUpdated != nil {
		s.onThreadUpdated(tenantID, th)
	}
}

// Close cancels and waits for any Service-owned background tasks (such as async title summarization).
func (s *Service) Close() {
	if s.bgCancel != nil {
		s.bgCancel()
	}
	s.bgWG.Wait()
}

// WaitBackground blocks until all currently scheduled Service-owned background tasks finish without canceling them.
func (s *Service) WaitBackground() {
	s.bgWG.Wait()
}

// SetHTMLPublisher binds the built-in HTML renderer used when Design Mode gates select publish_html.
func (s *Service) SetHTMLPublisher(fn HTMLPublishFunc) {
	s.publishHTML = fn
}

// SetClock overrides the service clock (primarily for deterministic TTL tests).
func (s *Service) SetClock(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}

// SetBrainStore attaches the Brain Markdown store so AgentProfiles can load/save soul.md and MEMORY.md.
func (s *Service) SetBrainStore(brain domain.BrainStore) {
	s.brain = brain
}

// CreateMatterInput holds user parameters to open a Matter.
type CreateMatterInput struct {
	SpaceID               string
	ProjectID             string
	ParentMatterID        string
	OriginThreadID        string
	OriginMaskID          string
	RepoIDs               []string
	Title                 string
	TitleUnlocked         bool
	Kind                  domain.MatterKind
	Mode                  domain.MatterMode
	Intent                string
	SourceChannel         string
	SourceActor           string
	SourceRef             string
	ReadOnly              bool
	CallerVisibility      domain.Visibility
	CallerToolsRestricted bool
	CallerAllowedTools    []string
	Audience              domain.Audience
	MaxBudgetUSD          float64
}

// CreateMatter persists a new Matter and appends its intake Event in one transaction.
func (s *Service) CreateMatter(ctx context.Context, scope domain.AuthScope, in CreateMatterInput) (domain.Matter, error) {
	if in.Title == "" {
		return domain.Matter{}, fmt.Errorf("title required: %w", domain.ErrInvalidInput)
	}
	if in.SpaceID == "" {
		in.SpaceID = s.ResolveDefaultSpaceID(ctx, scope)
	}
	if in.Kind == "" {
		in.Kind = domain.MatterKindGeneral
	}
	if in.Mode == "" {
		in.Mode = domain.MatterModeAuto
	}
	if in.SourceChannel == "" {
		in.SourceChannel = "web"
	}
	parentMatterID := strings.TrimSpace(in.ParentMatterID)
	if err := s.checkDelegationDepth(ctx, scope, in.SpaceID, parentMatterID); err != nil {
		return domain.Matter{}, err
	}
	attenIn := attenuationInput{
		ParentMatterID:   parentMatterID,
		CallerVisibility: in.CallerVisibility,
		CallerReadOnly:   in.ReadOnly,
		CallerRestricted: in.CallerToolsRestricted,
		CallerTools:      in.CallerAllowedTools,
	}
	if strings.TrimSpace(in.OriginMaskID) != "" {
		if mCtx, mErr := s.resolveThreadMask(ctx, scope, in.OriginMaskID); mErr == nil && mCtx != nil {
			attenIn.OriginVisibility = mCtx.Mask.Visibility
			attenIn.OriginReadOnly = mCtx.Mask.ReadOnlyDefault
			attenIn.OriginRestricted = mCtx.Mask.AllowedToolsRestricted
			attenIn.OriginTools = mCtx.Mask.AllowedTools
		}
	}
	atten := s.resolveMatterAttenuation(ctx, scope, attenIn)
	aud := domain.NormalizeAudience(in.Audience)
	if parentMatterID != "" {
		if pm, pmErr := s.store.Matters().GetMatter(ctx, scope, parentMatterID); pmErr == nil {
			aud = strictestAudience(aud, pm.Audience)
		}
	}
	if strings.TrimSpace(in.OriginThreadID) != "" {
		if turns, tErr := s.store.Threads().ListTurnsByThread(ctx, scope, strings.TrimSpace(in.OriginThreadID), 20); tErr == nil && len(turns) > 0 {
			for i := len(turns) - 1; i >= 0; i-- {
				if turns[i].Origin == "system" {
					continue
				}
				if turns[i].SenderTrust == domain.SenderTrustExternal {
					return domain.Matter{}, fmt.Errorf("untrusted external thread cannot create matter: %w", domain.ErrUntrustedSender)
				}
				aud = strictestAudience(aud, turns[i].Audience)
				break
			}
		}
	}
	if aud == "" {
		aud = domain.AudienceOwnerPrivate
	}
	in.Audience = aud
	now := s.now()
	thread, m := newMatterRecords(scope, in, atten, now)
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error { return insertMatter(ctx, tx, scope, thread, m) })
	if err != nil {
		return domain.Matter{}, fmt.Errorf("engine.create_matter: %w", err)
	}
	return m, nil
}

func newMatterRecords(scope domain.AuthScope, in CreateMatterInput, atten matterAttenuation, now time.Time) (domain.Thread, domain.Matter) {
	thread := domain.Thread{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		SpaceID:       in.SpaceID,
		ProjectID:     strings.TrimSpace(in.ProjectID),
		RepoIDs:       dedupNonEmpty(in.RepoIDs),
		OriginMaskID:  strings.TrimSpace(in.OriginMaskID),
		OwnerUserID:   scope.UserID,
		Kind:          domain.ThreadKindMatter,
		State:         domain.ThreadStateOpen,
		Title:         in.Title,
		TitleLocked:   !in.TitleUnlocked,
		SourceChannel: in.SourceChannel,
		SourceActor:   in.SourceActor,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	m := domain.Matter{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        in.SpaceID,
		ProjectID:      strings.TrimSpace(in.ProjectID),
		ParentMatterID: strings.TrimSpace(in.ParentMatterID),
		RootMatterID:   atten.RootMatterID,
		ThreadID:       thread.ID,
		OriginThreadID: strings.TrimSpace(in.OriginThreadID),
		OwnerUserID:    scope.UserID,
		Kind:           in.Kind,
		Mode:           in.Mode,
		State:          domain.MatterStateIntake,
		Title:          in.Title,
		SourceChannel:  in.SourceChannel,
		SourceActor:    in.SourceActor,
		SourceRef:      in.SourceRef,
		Audience:       in.Audience,
		ContextPack: domain.ContextPack{
			Version: 1,
			Intent:  in.Intent,
		},
		VisibilityCeiling:      atten.VisibilityCeiling,
		ReadOnlyLocked:         atten.ReadOnlyLocked,
		AllowedToolsRestricted: atten.AllowedToolsRestricted,
		AllowedTools:           atten.AllowedTools,
		MaxBudgetUSD:           in.MaxBudgetUSD,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	return thread, m
}
func insertMatter(ctx context.Context, tx domain.Repos, scope domain.AuthScope, thread domain.Thread, m domain.Matter) error {
	corr := obs.GetCorrelation(ctx)
	now := m.CreatedAt
	if err := tx.Threads().CreateThread(ctx, scope, thread); err != nil {
		return err
	}
	if err := tx.Matters().CreateMatter(ctx, scope, m); err != nil {
		return err
	}
	return tx.Events().AppendEvent(ctx, scope, domain.Event{
		SpaceID:    m.SpaceID,
		Visibility: domain.VisibilitySpace,
		Source:     "engine",
		Identity:   domain.IdentityOwner,
		Kind:       "matter.created",
		ThreadID:   thread.ID,
		MatterID:   m.ID,
		TraceID:    corr.TraceID,
		Summary:    "Created matter: " + m.Title,
		OccurredAt: now,
	})
}

// DispatchRunInput describes a Step + Run to schedule and dispatch to a Node.
type DispatchRunInput struct {
	StepName          string
	HarnessInstanceID string
	Model             string
	ReasoningEffort   string
	Prompt            string
	Workdir           string
	RepoDir           string
	RepoIDs           []string
	RepoAccessMode    domain.RepoAccessMode
	BaseRef           string
	ReadOnly          bool
	ParkedSessionID   string
	FallbackHarnesses []string
	ExplicitNodeID    string
	PreferredNodeID   string
	Selector          domain.NodeSelector
}

// DispatchRun runs the budget guardrail and two-phase scheduler, records a Decision Audit event,
// and atomically creates Step + Run + Event + OutboxTask inside a single DB transaction.
func (s *Service) DispatchRun(ctx context.Context, scope domain.AuthScope, matterID string, in DispatchRunInput) (domain.Run, ScheduleResult, error) {
	if in.StepName == "" || in.Prompt == "" {
		return domain.Run{}, ScheduleResult{}, fmt.Errorf("step_name and prompt required: %w", domain.ErrInvalidInput)
	}
	if err := domain.ValidateModelName(in.Model); err != nil {
		return domain.Run{}, ScheduleResult{}, fmt.Errorf("invalid model: %w", err)
	}
	if err := domain.ValidateReasoningEffort(in.ReasoningEffort); err != nil {
		return domain.Run{}, ScheduleResult{}, fmt.Errorf("invalid reasoning_effort: %w", err)
	}
	if in.HarnessInstanceID == "" {
		in.HarnessInstanceID = "mock"
	}
	matter, err := s.store.Matters().GetMatter(ctx, scope, matterID)
	if err != nil {
		return domain.Run{}, ScheduleResult{}, fmt.Errorf("engine.dispatch_run.get_matter: %w", err)
	}
	if isTopicPlan(matter) {
		return domain.Run{}, ScheduleResult{}, domain.ErrAwaitingApproval
	}
	if matter.State == domain.MatterStateDone || matter.State == domain.MatterStateCanceled {
		return domain.Run{}, ScheduleResult{}, fmt.Errorf("matter %s is %s; reopen before dispatching a step: %w", matter.ID, matter.State, domain.ErrInvalidTransition)
	}

	now := s.now()
	limits, dailySpent, err := s.budgetSnapshot(ctx, scope, now)
	if err != nil {
		return domain.Run{}, ScheduleResult{}, fmt.Errorf("engine.dispatch_run.daily_spent: %w", err)
	}
	if budgetErr := CheckBudget(matter, 0, dailySpent, limits); budgetErr != nil {
		s.metrics.LoopCapHits.WithLabelValues("budget_precheck").Inc()
		if _, gErr := s.openBudgetGate(ctx, scope, matter, domain.Step{}, domain.Run{}, budgetErr.Error()); gErr != nil {
			obs.Logger(ctx).Warn("open pre-dispatch budget gate failed", "matter_id", matter.ID, "err", gErr)
		}
		return domain.Run{}, ScheduleResult{}, fmt.Errorf("engine.dispatch_run.budget: %w", budgetErr)
	}

	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return domain.Run{}, ScheduleResult{}, fmt.Errorf("engine.dispatch_run.list_nodes: %w", err)
	}
	health, err := s.store.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil {
		return domain.Run{}, ScheduleResult{}, fmt.Errorf("engine.dispatch_run.list_health: %w", err)
	}

	// Hard invariant #4: never inject follow-up instructions while a Run on this Matter is awaiting human approval.
	if existingRuns, listErr := s.store.Runs().ListRunsByMatter(ctx, scope, matter.ID); listErr == nil {
		for _, r := range existingRuns {
			if err := domain.CanInjectRunMessage(r.State); errors.Is(err, domain.ErrAwaitingApproval) {
				return domain.Run{}, ScheduleResult{}, fmt.Errorf("run %s is %s: %w", r.ID, r.State, err)
			}
		}
	}

	effectiveRepoIDs := dedupNonEmpty(in.RepoIDs)
	if len(effectiveRepoIDs) == 0 && matter.ThreadID != "" {
		if mThread, tErr := s.store.Threads().GetThread(ctx, scope, matter.ThreadID); tErr == nil {
			effectiveRepoIDs = dedupNonEmpty(mThread.RepoIDs)
		}
	}

	topoPlan, topoErr := s.prepareTopologySchedule(ctx, scope, nodes, topologyScheduleInput{
		SpaceID:           matter.SpaceID,
		ProjectID:         matter.ProjectID,
		RepoIDs:           effectiveRepoIDs,
		RepoAccessMode:    in.RepoAccessMode,
		ReadOnly:          in.ReadOnly,
		HasLegacyRepoDir:  in.RepoDir != "",
		HarnessInstanceID: in.HarnessInstanceID,
		Selector:          in.Selector,
		ExplicitNodeID:    in.ExplicitNodeID,
		PreferredNodeID:   in.PreferredNodeID,
		Now:               now,
	})
	if topoErr != nil {
		return domain.Run{}, ScheduleResult{}, topoErr
	}
	schedRes, schedErr := PickNode(nodes, health, topoPlan.req)
	auditPayload, marshalErr := json.Marshal(schedRes)
	if marshalErr != nil {
		return domain.Run{}, schedRes, fmt.Errorf("engine.dispatch_run.marshal_audit: %w", marshalErr)
	}
	corr := obs.GetCorrelation(ctx)
	if schedErr != nil {
		// Record scheduler failure decision so alex inspect explains why dispatch failed.
		if auditErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:     matter.SpaceID,
			Visibility:  domain.VisibilityPrivate,
			Source:      "scheduler",
			Identity:    domain.IdentitySystem,
			Kind:        "decision.scheduler.rejected",
			MatterID:    matter.ID,
			TraceID:     corr.TraceID,
			Summary:     "Scheduler found no eligible node: " + schedErr.Error(),
			PayloadJSON: auditPayload,
			OccurredAt:  now,
		}); auditErr != nil {
			obs.Logger(ctx).Warn("failed to append scheduler rejection audit", "err", auditErr)
		}
		return domain.Run{}, schedRes, fmt.Errorf("engine.dispatch_run.pick_node: %w", schedErr)
	}
	s.markCircuitHalfOpenIfExpired(ctx, scope, health, schedRes.Chosen.ID, in.HarnessInstanceID, now)

	packJSON, err := json.Marshal(matter.ContextPack)
	if err != nil {
		return domain.Run{}, schedRes, fmt.Errorf("engine.dispatch_run.marshal_pack: %w", err)
	}
	effectivePrompt := BuildRunPrompt(matter.ContextPack, in.Prompt)

	repoMounts, remoteRepos := topoPlan.resolveRunMounts(schedRes.Chosen.ID, in.BaseRef)
	effectiveRepoDir := in.RepoDir
	effectiveBaseRef := in.BaseRef
	if effectiveRepoDir == "" {
		if key, defBase := primaryMountRepoKey(topoPlan.spaceSlug, repoMounts); key != "" {
			effectiveRepoDir = key
			if effectiveBaseRef == "" {
				effectiveBaseRef = defBase
			}
		}
	}
	step := domain.Step{
		ID:                domain.NewID(),
		TenantID:          scope.TenantID,
		MatterID:          matter.ID,
		Name:              in.StepName,
		State:             domain.StepStateReady,
		CapabilityProfile: in.HarnessInstanceID,
		Model:             in.Model,
		ReasoningEffort:   in.ReasoningEffort,
		Prompt:            in.Prompt,
		Workdir:           in.Workdir,
		RepoDir:           effectiveRepoDir,
		RepoIDs:           topoPlan.repoIDs,
		RepoAccessMode:    topoPlan.repoAccessMode,
		BaseRef:           effectiveBaseRef,
		ReadOnly:          in.ReadOnly,
		NodeSelector:      in.Selector,
		MaxHandoffs:       2,
		MaxAutoFixRounds:  2,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	fallbacks := in.FallbackHarnesses
	if fallbacks == nil && in.HarnessInstanceID != "mock" {
		fallbacks = s.defaultFallbacksExcluding(in.HarnessInstanceID)
	}
	if strings.TrimSpace(in.ParkedSessionID) != "" {
		return domain.Run{}, ScheduleResult{}, fmt.Errorf("engine.dispatch_run: caller-supplied parked_session_id is not permitted on step runs: %w", domain.ErrForbidden)
	}
	var matterWorktreeScope, matterMaskID string
	if matter.ThreadID != "" {
		if th, tErr := s.store.Threads().GetThread(ctx, scope, matter.ThreadID); tErr == nil {
			matterWorktreeScope = strings.TrimSpace(th.WorktreeScope)
			matterMaskID = strings.TrimSpace(th.OriginMaskID)
		}
	}
	if matterWorktreeScope == "" && (len(repoMounts) > 0 || effectiveRepoDir != "") {
		matterWorktreeScope = matter.ID
	}
	run := domain.Run{
		ID:                domain.NewID(),
		TenantID:          scope.TenantID,
		MatterID:          matter.ID,
		StepID:            step.ID,
		NodeID:            schedRes.Chosen.ID,
		HarnessInstanceID: in.HarnessInstanceID,
		Model:             in.Model,
		ReasoningEffort:   in.ReasoningEffort,
		State:             domain.RunStateQueued,
		ResumeRequested:   new(false),
		WorktreeScope:     matterWorktreeScope,
		ToolProfile:       domain.ToolProfileStandard,
		Workdir:           in.Workdir,
		RepoDir:           effectiveRepoDir,
		BaseRef:           effectiveBaseRef,
		ReadOnly:          in.ReadOnly,
		FallbackHarnesses: fallbacks,
		TraceID:           corr.TraceID,
		Prompt:            in.Prompt,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	staticL0, finalPrompt := s.prepareMatterL0L3(ctx, scope, matter, run.HarnessInstanceID, run.NodeID, effectivePrompt, now)
	outboxPayload, err := json.Marshal(DispatchStartRunPayload{
		TenantID:              scope.TenantID,
		UserID:                scope.UserID,
		MatterID:              matter.ID,
		StepID:                step.ID,
		ThreadID:              matter.ThreadID,
		RunID:                 run.ID,
		NodeID:                run.NodeID,
		HarnessInstanceID:     run.HarnessInstanceID,
		Model:                 run.Model,
		ReasoningEffort:       run.ReasoningEffort,
		Prompt:                finalPrompt,
		ContextPackJSON:       packJSON,
		Workdir:               run.Workdir,
		RepoDir:               run.RepoDir,
		SpaceSlug:             topoPlan.spaceSlug,
		ProjectSlug:           topoPlan.projectSlug,
		RepoMounts:            repoMounts,
		RemoteRepos:           remoteRepos,
		RepoAccessMode:        topoPlan.repoAccessMode,
		BaseRef:               run.BaseRef,
		ParkedSessionID:       run.ParkedSessionID,
		WorktreeScope:         run.WorktreeScope,
		MaskID:                matterMaskID,
		ReadOnly:              run.ReadOnly,
		StaticContextMarkdown: staticL0,
		Traceparent:           obs.InjectTraceparent(ctx),
	})
	if err != nil {
		return domain.Run{}, schedRes, fmt.Errorf("engine.dispatch_run.marshal_outbox: %w", err)
	}

	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		switch matter.State {
		case domain.MatterStateIntake, domain.MatterStateWaitingHuman, domain.MatterStateVerifying:
			if err := tx.Matters().TransitionMatterState(ctx, scope, matter.ID, matter.State, domain.MatterStateActive, now); err != nil {
				return err
			}
		case domain.MatterStateActive, domain.MatterStateWaitingExternal, domain.MatterStateDone, domain.MatterStateCanceled:
		}
		if err := tx.Runs().CreateStep(ctx, scope, step); err != nil {
			return err
		}
		if err := tx.Runs().TransitionStepState(ctx, scope, step.ID, domain.StepStateReady, domain.StepStateRunning, now); err != nil {
			return err
		}
		if err := tx.Runs().CreateRun(ctx, scope, run); err != nil {
			return err
		}
		if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:     matter.SpaceID,
			Visibility:  domain.VisibilityPrivate,
			Source:      "scheduler",
			Identity:    domain.IdentitySystem,
			Kind:        "decision.scheduler.picked",
			MatterID:    matter.ID,
			StepID:      step.ID,
			RunID:       run.ID,
			NodeID:      run.NodeID,
			TraceID:     corr.TraceID,
			Summary:     fmt.Sprintf("Scheduled run onto node %s (%s)", schedRes.Chosen.ID, schedRes.Chosen.Name),
			PayloadJSON: auditPayload,
			OccurredAt:  now,
		}); err != nil {
			return err
		}
		return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxTopicNodeStartRun,
			PayloadJSON:    outboxPayload,
			IdempotencyKey: "start_run:" + run.ID,
			TraceID:        corr.TraceID,
			RunAt:          now,
			MaxAttempts:    5,
		})
	})
	if err != nil {
		return domain.Run{}, schedRes, fmt.Errorf("engine.dispatch_run.tx: %w", err)
	}
	return run, schedRes, nil
}

// RollbackRunCheckpoint asks the Run's Node to restore its isolated worktree to checkpointRef.
func (s *Service) RollbackRunCheckpoint(ctx context.Context, scope domain.AuthScope, runID, checkpointRef string) (domain.Run, string, error) {
	if s.commander == nil {
		return domain.Run{}, "", fmt.Errorf("node commander not attached: %w", domain.ErrNodeNotOnline)
	}
	run, err := s.store.Runs().GetRun(ctx, scope, runID)
	if err != nil {
		return domain.Run{}, "", fmt.Errorf("engine.rollback(%s): %w", runID, err)
	}
	if run.WorktreePath == "" {
		return domain.Run{}, "", fmt.Errorf("run %s has no isolated worktree: %w", runID, domain.ErrInvalidInput)
	}
	if checkpointRef == "" {
		checkpointRef = run.LastCheckpointRef
	}
	if !strings.HasPrefix(checkpointRef, "refs/alex/checkpoints/") {
		return domain.Run{}, "", fmt.Errorf("valid refs/alex/checkpoints/ ref required: %w", domain.ErrInvalidInput)
	}
	if err := s.commander.RollbackCheckpoint(ctx, run.NodeID, run.ID, run.MatterID, run.WorktreePath, checkpointRef); err != nil {
		return domain.Run{}, "", fmt.Errorf("engine.rollback.node: %w", err)
	}
	now := s.now()
	if err := s.store.Events().AppendEvent(ctx, scope, domain.Event{
		SpaceID:    domain.DefaultSpaceID,
		Visibility: domain.VisibilityPrivate,
		Source:     "engine",
		Identity:   domain.IdentityOwner,
		Kind:       "worktree.rolled_back",
		MatterID:   run.MatterID,
		StepID:     run.StepID,
		RunID:      run.ID,
		NodeID:     run.NodeID,
		TraceID:    obs.GetCorrelation(ctx).TraceID,
		Summary:    "Rolled back worktree to " + checkpointRef,
		OccurredAt: now,
	}); err != nil {
		obs.Logger(ctx).Warn("append rollback audit event failed", "run_id", run.ID, "err", err)
	}
	return run, checkpointRef, nil
}

// CheckActiveRunBudget enforces 3-tier cost hard caps during live Run execution and cancels
// the Run with an urgent Gate if any limit is breached.
func (s *Service) CheckActiveRunBudget(ctx context.Context, scope domain.AuthScope, run domain.Run) error {
	var matter domain.Matter
	if run.MatterID != "" {
		var err error
		matter, err = s.store.Matters().GetMatter(ctx, scope, run.MatterID)
		if err != nil {
			return err
		}
	}
	now := s.now()
	limits, dailySpent, err := s.budgetSnapshot(ctx, scope, now)
	if err != nil {
		return err
	}
	// Run cost has already been accumulated into matter.SpentUSD and dailySpent by the caller;
	// check incremental delta 0 against Matter/Daily caps plus run.CostUSD against per-Run cap.
	budgetErr := CheckBudget(domain.Matter{
		MaxBudgetUSD: matter.MaxBudgetUSD,
		SpentUSD:     matter.SpentUSD - run.CostUSD,
	}, run.CostUSD, dailySpent-run.CostUSD, limits)
	if budgetErr == nil {
		return nil
	}
	s.metrics.LoopCapHits.WithLabelValues("budget_runtime").Inc()
	var step domain.Step
	if run.StepID != "" {
		var stepErr error
		step, stepErr = s.store.Runs().GetStep(ctx, scope, run.StepID)
		if stepErr != nil {
			obs.Logger(ctx).Warn("load step for budget gate failed", "step_id", run.StepID, "err", stepErr)
		}
	}
	if _, gErr := s.openBudgetGate(ctx, scope, matter, step, run, budgetErr.Error()); gErr != nil && !errors.Is(gErr, domain.ErrConflict) {
		obs.Logger(ctx).Warn("open runtime budget gate failed", "run_id", run.ID, "err", gErr)
	}
	if domain.IsActiveRunState(run.State) && run.State != domain.RunStateOutcomeUnknown {
		if _, cErr := s.CancelRun(ctx, scope, run.ID); cErr != nil && !errors.Is(cErr, domain.ErrConflict) {
			obs.Logger(ctx).Warn("cancel over-budget run failed", "run_id", run.ID, "err", cErr)
		}
	}
	return budgetErr
}

// OnRunTerminal handles post-commit side effects when a Run reaches a terminal state:
// circuit recovery (half_open -> healthy), deterministic ContextPack.Progress extraction,
// merge_resolve continuation/cleanup, Step DAG auto-advancement, and quota handoff.
func (s *Service) OnRunTerminal(ctx context.Context, scope domain.AuthScope, run domain.Run, changedFiles []string) {
	s.dismissStaleWatchdogGatesForRun(ctx, scope, run, s.now())
	// Watchdog-terminated runs (whether tripped by Hub Supervisor or Node mid-run hard caps)
	// must surface an urgent Gate and halt automatic continuation/handoff until a human reviews.
	if run.State == domain.RunStateFailedFatal && strings.HasPrefix(run.ErrorCode, "watchdog_") {
		tripCode := strings.TrimPrefix(run.ErrorCode, "watchdog_")
		summary := fallbackTitleStr(strings.TrimSpace(run.ErrorMessage), strings.TrimSpace(run.Summary))
		if summary == "" {
			summary = fmt.Sprintf("Run %s stopped by watchdog (%s).", run.ID, tripCode)
		}
		if _, gErr := s.openWatchdogGate(ctx, scope, run, tripCode, summary, 0); gErr != nil && !errors.Is(gErr, domain.ErrConflict) {
			obs.Logger(ctx).Warn("open watchdog hard-stop gate on terminal failed", "run_id", run.ID, "trip", tripCode, "err", gErr)
		}
		if run.IsTurnRun() {
			s.updateThreadStatusLineOnNonSuccess(ctx, scope, run, s.now())
		}
		return
	}
	if run.IsTurnRun() {
		s.handleTurnRunTerminal(ctx, scope, run)
		return
	}
	// A late receipt is history only once the owner has closed this step.
	if run.IsStepRun() {
		step, err := s.store.Runs().GetStep(ctx, scope, run.StepID)
		if err != nil {
			obs.Logger(ctx).Warn("read terminal step", "run_id", run.ID, "err", err)
			return
		}
		if step.State == domain.StepStateCanceled {
			// A single stopped step must still cancel its pending dependents.
			// A closed matter has no pending steps and never advances.
			if run.State == domain.RunStateCanceled {
				if _, err := s.AdvanceMatterDAG(ctx, scope, run.MatterID); err != nil {
					obs.Logger(ctx).Warn("propagate canceled dependencies", "run_id", run.ID, "err", err)
				}
			}
			return
		}
	}
	if run.State == domain.RunStateFailedFatal && run.ErrorCode == "evaluator_verdict_failed" {
		s.openEvaluatorFailedGate(ctx, scope, run, fallbackTitleStr(strings.TrimSpace(run.ErrorMessage), strings.TrimSpace(run.Summary)))
		return
	}
	if run.State == domain.RunStateSucceeded {
		s.recoverCircuitHealthy(ctx, scope, run.NodeID, run.HarnessInstanceID, s.now())
		s.recordRunProgressFact(ctx, scope, run, changedFiles)
		if st, err := s.store.Runs().GetStep(ctx, scope, run.StepID); err == nil {
			if st.Name == "merge_resolve" {
				s.handleMergeResolveTerminal(ctx, scope, run, true)
				return
			}
		}
		if _, err := s.AdvanceMatterDAG(ctx, scope, run.MatterID); err != nil {
			obs.Logger(ctx).Warn("advance DAG after run succeeded failed", "matter_id", run.MatterID, "run_id", run.ID, "err", err)
		}
		return
	}

	isRateLimit := run.State == domain.RunStateFailedTransient && run.ErrorCode == "rate_limited"
	if run.State != domain.RunStateFailedQuota && !isRateLimit {
		if st, err := s.store.Runs().GetStep(ctx, scope, run.StepID); err == nil && st.Name == "merge_resolve" {
			s.handleMergeResolveTerminal(ctx, scope, run, false)
			return
		}
		if _, err := s.AdvanceMatterDAG(ctx, scope, run.MatterID); err != nil {
			obs.Logger(ctx).Warn("advance DAG after run failure failed", "matter_id", run.MatterID, "run_id", run.ID, "err", err)
		}
		if m, mErr := s.store.Matters().GetMatter(ctx, scope, run.MatterID); mErr == nil && m.SourceChannel == domain.RepoProfilerSourceChannel {
			s.finalizeDeepRepoProfileFailure(ctx, scope, m, false, run.ErrorMessage)
		}
		return
	}
	fallbacks := filterFallbacks(run.FallbackHarnesses, run.HarnessInstanceID)
	cooldown := 15 * time.Minute
	if isRateLimit {
		cooldown = 2 * time.Minute
	}
	if len(fallbacks) == 0 {
		// Caller explicitly opted out of fallback handoff: still trip circuit breaker and fail the Step.
		now := s.now()
		until := now.Add(cooldown)
		cState := domain.CircuitStateQuotaExhausted
		if isRateLimit {
			cState = domain.CircuitStateRateLimited
		}
		if err := s.tripHarnessCircuit(ctx, scope, run.NodeID, run.HarnessInstanceID, cState, &until, run.ErrorMessage, now); err != nil {
			obs.Logger(ctx).Warn("trip circuit without fallback failed", "run_id", run.ID, "err", err)
		}
		if st, err := s.store.Runs().GetStep(ctx, scope, run.StepID); err == nil && st.State == domain.StepStateRunning {
			if tErr := s.store.Runs().TransitionStepState(ctx, scope, st.ID, domain.StepStateRunning, domain.StepStateFailed, now); tErr != nil {
				obs.Logger(ctx).Warn("transition step failed after no-fallback quota error", "step_id", st.ID, "err", tErr)
			}
		}
		if m, mErr := s.store.Matters().GetMatter(ctx, scope, run.MatterID); mErr == nil && m.SourceChannel == domain.RepoProfilerSourceChannel {
			s.finalizeDeepRepoProfileFailure(ctx, scope, m, true, run.ErrorMessage)
			return
		}
		if _, err := s.AdvanceMatterDAG(ctx, scope, run.MatterID); err != nil {
			obs.Logger(ctx).Warn("advance DAG after no-fallback failure", "matter_id", run.MatterID, "err", err)
		}
		return
	}
	res, err := s.HandleQuotaHandoff(ctx, scope, run, fallbacks, cooldown)
	if err != nil {
		obs.Logger(ctx).Warn("automatic quota handoff escalated or failed",
			"run_id", run.ID, "harness", run.HarnessInstanceID, "err", err)
	}
	if res.EscalatedGate != nil {
		if m, mErr := s.store.Matters().GetMatter(ctx, scope, run.MatterID); mErr == nil && m.SourceChannel == domain.RepoProfilerSourceChannel {
			s.finalizeDeepRepoProfileFailure(ctx, scope, m, true, run.ErrorMessage)
			return
		}
		if s.onGateOpened != nil {
			s.onGateOpened(*res.EscalatedGate)
		}
	}
}

func (s *Service) recordRunProgressFact(ctx context.Context, scope domain.AuthScope, run domain.Run, changedFiles []string) {
	matter, err := s.store.Matters().GetMatter(ctx, scope, run.MatterID)
	if err != nil {
		return
	}
	stepName := run.StepID
	if st, stErr := s.store.Runs().GetStep(ctx, scope, run.StepID); stErr == nil && st.Name != "" {
		stepName = st.Name
	}
	pack := matter.ContextPack
	entry := fmt.Sprintf("step %s (%s): %s", stepName, run.HarnessInstanceID, strings.TrimSpace(run.Summary))
	entry = truncateRunes(entry, 180)
	if !slices.Contains(pack.Progress.Completed, entry) {
		pack.Progress.Completed = append(pack.Progress.Completed, entry)
	}
	for _, f := range changedFiles {
		if f != "" && !slices.Contains(pack.Progress.ChangedFiles, f) {
			pack.Progress.ChangedFiles = append(pack.Progress.ChangedFiles, f)
		}
	}
	pack.Version++
	if err := s.store.Matters().UpdateContextPack(ctx, scope, matter.ID, pack, s.now()); err != nil {
		obs.Logger(ctx).Warn("update context pack progress failed", "matter_id", matter.ID, "run_id", run.ID, "err", err)
	}
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteString("...")
	return b.String()
}

// IngestEvent records an external/internal Event with deterministic alert storm dedup_key folding.
// Duplicate alerts sharing a dedup_key fold into the existing active Incident Matter instead of
// spawning concurrent Agents.
func (s *Service) IngestEvent(ctx context.Context, scope domain.AuthScope, ev domain.Event) (domain.Event, bool, error) {
	now := s.now()
	if ev.ID == "" {
		ev.ID = domain.NewID()
	}
	if ev.SpaceID == "" {
		ev.SpaceID = s.ResolveDefaultSpaceID(ctx, scope)
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = now
	}
	if ev.TraceID == "" {
		ev.TraceID = obs.GetCorrelation(ctx).TraceID
	}

	decision, matchedRule := s.EvaluateEventAdmission(ctx, scope, ev)
	ev.Admission = decision.Admission

	var folded bool
	if ev.DedupKey != "" {
		existing, found, err := s.store.Matters().FindActiveByDedupKey(ctx, scope, ev.DedupKey)
		if err != nil {
			return domain.Event{}, false, fmt.Errorf("engine.ingest_event.find_dedup: %w", err)
		}
		if found {
			ev.MatterID = existing.ID
			folded = true
			s.metrics.AlertDedupMerged.Inc()
		} else if decision.Admission == domain.EventAdmissionActionable && decision.Action == domain.EventRuleActionOpenMatter {
			inc := domain.Matter{
				ID:            domain.NewID(),
				TenantID:      scope.TenantID,
				SpaceID:       ev.SpaceID,
				OwnerUserID:   scope.UserID,
				Kind:          domain.MatterKindIncident,
				Mode:          domain.MatterModeAuto,
				State:         domain.MatterStateIntake,
				Title:         ev.Summary,
				SourceChannel: "alert",
				SourceActor:   ev.Source,
				SourceRef:     ev.DedupKey,
				DedupKey:      ev.DedupKey,
				ContextPack: domain.ContextPack{
					Version: 1,
					Intent:  "Investigate alert: " + ev.Summary,
				},
				CreatedAt: now,
				UpdatedAt: now,
			}
			if err := s.store.Matters().CreateMatter(ctx, scope, inc); err != nil {
				return domain.Event{}, false, fmt.Errorf("engine.ingest_event.create_incident: %w", err)
			}
			ev.MatterID = inc.ID
			decision.TargetID = inc.ID
		}
	} else if decision.Admission == domain.EventAdmissionActionable && decision.Action == domain.EventRuleActionOpenMatter {
		inc := domain.Matter{
			ID:            domain.NewID(),
			TenantID:      scope.TenantID,
			SpaceID:       ev.SpaceID,
			OwnerUserID:   scope.UserID,
			Kind:          domain.MatterKindIncident,
			Mode:          domain.MatterModeAuto,
			State:         domain.MatterStateIntake,
			Title:         ev.Summary,
			SourceChannel: ev.Source,
			SourceActor:   extractEventSender(ev),
			ContextPack: domain.ContextPack{
				Version: 1,
				Intent:  "Investigate external event: " + ev.Summary,
			},
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := s.store.Matters().CreateMatter(ctx, scope, inc); err != nil {
			return domain.Event{}, false, fmt.Errorf("engine.ingest_event.create_event_matter: %w", err)
		}
		ev.MatterID = inc.ID
		decision.TargetID = inc.ID
	}

	if !folded && decision.Admission == domain.EventAdmissionActionable && decision.Action == domain.EventRuleActionRouteThread {
		if targetThreadID, rErr := s.routeActionableEventToThread(ctx, scope, ev, matchedRule); rErr != nil {
			obs.Logger(ctx).Warn("route actionable event to thread failed", "event_id", ev.ID, "thread_id", targetThreadID, "err", rErr)
		} else {
			ev.ThreadID = targetThreadID
			decision.TargetID = targetThreadID
		}
	}

	decisionPayload, mErr := json.Marshal(decision)
	if mErr != nil {
		decisionPayload = []byte("{}")
	}

	if err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Events().AppendEvent(ctx, scope, ev); err != nil {
			return err
		}
		if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:     ev.SpaceID,
			Visibility:  domain.VisibilityPrivate,
			Admission:   domain.EventAdmissionAmbient,
			Source:      "reactor",
			Identity:    domain.IdentitySystem,
			Kind:        "decision.event.admission",
			ThreadID:    ev.ThreadID,
			MatterID:    ev.MatterID,
			DedupKey:    ev.DedupKey,
			TraceID:     ev.TraceID,
			Summary:     fmt.Sprintf("Event %s (%s) classified as %s / %s (%s)", ev.Source, ev.Kind, decision.Admission, decision.Action, decision.Reason),
			PayloadJSON: decisionPayload,
			OccurredAt:  now,
		}); err != nil {
			return err
		}
		if folded {
			return tx.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:    ev.SpaceID,
				Visibility: domain.VisibilityPrivate,
				Admission:  domain.EventAdmissionAmbient,
				Source:     "reactor",
				Identity:   domain.IdentitySystem,
				Kind:       "decision.alert.folded",
				MatterID:   ev.MatterID,
				DedupKey:   ev.DedupKey,
				TraceID:    ev.TraceID,
				Summary:    fmt.Sprintf("Folded duplicate event (%s) into active matter %s", ev.DedupKey, ev.MatterID),
				OccurredAt: now,
			})
		}
		return nil
	}); err != nil {
		return domain.Event{}, false, fmt.Errorf("engine.ingest_event.tx: %w", err)
	}
	return ev, folded, nil
}

// OpenStallGate escalates a stalled active Run into an idempotent urgent Gate.
func (s *Service) OpenStallGate(ctx context.Context, scope domain.AuthScope, run domain.Run, idleFor, timeout time.Duration) (domain.Gate, error) {
	return s.openWatchdogGate(
		ctx,
		scope,
		run,
		"stall",
		fmt.Sprintf("Run %s on node %s (%s) emitted no progress for %s.", run.ID, run.NodeID, run.HarnessInstanceID, idleFor.Round(time.Second)),
		timeout,
	)
}

// OpenWatchdogGate escalates any deterministic Watchdog trip (stall, consecutive tool failures,
// or repeated command loop) into an idempotent urgent Gate for either a Matter Run or a Thread Run.
func (s *Service) OpenWatchdogGate(ctx context.Context, scope domain.AuthScope, run domain.Run, tripCode, summary string) (domain.Gate, error) {
	return s.openWatchdogGate(ctx, scope, run, tripCode, summary, domain.DefaultRunStallTimeout)
}

func (s *Service) openWatchdogGate(ctx context.Context, scope domain.AuthScope, run domain.Run, tripCode, summary string, timeout time.Duration) (domain.Gate, error) {
	spaceID := domain.DefaultSpaceID
	titleTarget := "conversation"
	if run.MatterID == "" && run.ThreadID != "" {
		t, err := s.store.Threads().GetThread(ctx, scope, run.ThreadID)
		if err != nil {
			return domain.Gate{}, err
		}
		spaceID = t.SpaceID
		titleTarget = fallbackTitleStr(t.Title, titleTarget)
	}
	var matter domain.Matter
	if run.MatterID != "" {
		m, err := s.store.Matters().GetMatter(ctx, scope, run.MatterID)
		if err != nil {
			return domain.Gate{}, err
		}
		matter = m
		spaceID = m.SpaceID
		titleTarget = m.Title
	}
	now := s.now()
	if tripCode == "" {
		tripCode = "stall"
	}
	isHardTrip := tripCode != "stall"
	opts := []domain.GateOption{
		{ID: "continue", Label: "Keep Waiting"},
		{ID: "abort", Label: "Cancel Matter", Style: "danger"},
	}
	idemKey := fmt.Sprintf("watchdog:%s:%s", tripCode, run.ID)
	if isHardTrip {
		idemKey = fmt.Sprintf("watchdog:hard:%s:%s", tripCode, run.ID)
		opts = []domain.GateOption{
			{ID: "acknowledge", Label: "已确认并保持停止"},
		}
		if run.MatterID != "" {
			opts = append(opts, domain.GateOption{ID: "abort", Label: "取消事项", Style: "danger"})
		}
	}
	g := domain.Gate{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        spaceID,
		ThreadID:       run.ThreadID,
		MatterID:       run.MatterID,
		StepID:         run.StepID,
		RunID:          run.ID,
		OwnerUserID:    scope.UserID,
		Kind:           domain.GateKindHumanQuestion,
		Priority:       domain.GatePriorityUrgent,
		State:          domain.GateStateOpen,
		Title:          fmt.Sprintf("Watchdog (%s): %s", tripCode, titleTarget),
		Summary:        summary,
		IdempotencyKey: idemKey,
		Options:        opts,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		// Revalidate the run snapshot under the same writer transaction as the gate.
		fresh, err := tx.Runs().GetRun(ctx, scope, run.ID)
		if err != nil {
			return err
		}
		if isHardTrip {
			alreadyWatchdog := (fresh.State == domain.RunStateCancelling || fresh.State == domain.RunStateFailedFatal) &&
				strings.HasPrefix(fresh.ErrorCode, "watchdog_")
			if !alreadyWatchdog {
				if fresh.State != domain.RunStateRunning && fresh.State != domain.RunStateDispatching && fresh.State != domain.RunStateAwaitingApproval {
					return domain.ErrConflict
				}
				// Transition to RunStateCancelling (still an active state) so Step/Turn/worktree
				// remain locked against concurrent re-dispatch until Node confirms child termination.
				errCode := "watchdog_" + tripCode
				if err := tx.Runs().TransitionRunState(ctx, scope, fresh.ID, fresh.State, domain.RunStateCancelling, domain.RunPatch{
					Summary:      summary,
					ErrorCode:    errCode,
					ErrorMessage: summary,
					UpdatedAt:    now,
				}); err != nil {
					return err
				}
				if _, revErr := tx.Auth().RevokeAccessTokenByRunID(ctx, scope, fresh.ID, now); revErr != nil {
					return revErr
				}
				if err := EnqueueNodeCancelRunTx(ctx, tx, scope, fresh.NodeID, fresh.ID, "", fresh.TraceID, now); err != nil {
					return err
				}
				if err := tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
					ID:             domain.NewID(),
					Topic:          OutboxWorkspaceChanged,
					PayloadJSON:    []byte("{}"),
					IdempotencyKey: "watchdog.workspace:" + g.ID,
					TraceID:        fresh.TraceID,
					RunAt:          now,
					MaxAttempts:    3,
				}); err != nil && !errors.Is(err, domain.ErrConflict) {
					return err
				}
			}
			if fresh.ThreadID != "" {
				if queued, qErr := tx.Threads().ListQueuedThreadInbox(ctx, scope, fresh.ThreadID, defaultInboxDrainBatchLimit); qErr == nil && len(queued) > 0 {
					g.Summary = strings.TrimSpace(g.Summary) + fmt.Sprintf("（该会话另有 %d 条排队消息，确认此提醒后将继续处理）", len(queued))
				}
			}
		} else {
			if (fresh.State != domain.RunStateRunning && fresh.State != domain.RunStateDispatching) || fresh.LastAckedSeq != run.LastAckedSeq || !fresh.UpdatedAt.Equal(run.UpdatedAt) {
				return domain.ErrConflict
			}
			if timeout <= 0 || now.Sub(fresh.UpdatedAt) < timeout {
				return domain.ErrConflict
			}
			key, err := nextStallKey(ctx, tx, scope, fresh, now, timeout)
			if err != nil {
				return err
			}
			g.IdempotencyKey = key
		}
		if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
			return err
		}
		if matter.ID != "" {
			if curMatter, mErr := tx.Matters().GetMatter(ctx, scope, matter.ID); mErr == nil && curMatter.State == domain.MatterStateActive {
				if err := tx.Matters().TransitionMatterState(ctx, scope, curMatter.ID, domain.MatterStateActive, domain.MatterStateWaitingHuman, now); err != nil {
					return err
				}
				if err := enqueueMatterMilestoneTx(ctx, tx, scope, curMatter, domain.MatterStateActive, domain.MatterStateWaitingHuman, summary, now); err != nil {
					return err
				}
			}
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    spaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "supervisor",
			Identity:   domain.IdentitySystem,
			Kind:       "decision.watchdog.tripped",
			ThreadID:   run.ThreadID,
			MatterID:   run.MatterID,
			StepID:     run.StepID,
			RunID:      run.ID,
			GateID:     g.ID,
			TraceID:    run.TraceID,
			Summary:    summary,
			OccurredAt: now,
		})
	})
	if err == nil && s.onGateOpened != nil {
		s.onGateOpened(g)
	}
	return g, err
}

// A continue decision starts another full quiet window. Derive the next key
// from the persisted decision, so restarts and concurrent sweeps agree on it.
// Human decisions must not update the run's actual last progress timestamp.
func nextStallKey(ctx context.Context, tx domain.Repos, scope domain.AuthScope, run domain.Run, now time.Time, timeout time.Duration) (string, error) {
	var gates []domain.Gate
	var err error
	if run.MatterID != "" {
		gates, err = tx.Gates().ListGatesByMatter(ctx, scope, run.MatterID)
	} else {
		gates, err = tx.Gates().ListGatesByThread(ctx, scope, run.ThreadID)
	}
	if err != nil {
		return "", err
	}
	key := "watchdog:stall:" + run.ID
	var latest *domain.Gate
	for i := range gates {
		g := &gates[i]
		if g.RunID != run.ID || !strings.HasPrefix(g.IdempotencyKey, "watchdog:") {
			continue
		}
		if g.State == domain.GateStateOpen || g.State == domain.GateStateResolving {
			return "", domain.ErrConflict
		}
		if g.ResolvedAt != nil && (latest == nil || g.ResolvedAt.After(*latest.ResolvedAt)) {
			latest = g
		}
	}
	if latest == nil {
		return key, nil
	}
	if latest.ChosenOption != "continue" || now.Sub(*latest.ResolvedAt) < timeout {
		return "", domain.ErrConflict
	}
	return key + ":after:" + latest.ID, nil
}

// dismissStaleWatchdogGatesForRun auto-cancels any open Watchdog ("Keep Waiting / Cancel Matter")
// gates tied to a Run that has already reached a terminal state, and resumes the Matter from
// waiting_human back to active when no other open gates remain so DAG/profile finalization proceeds.
func (s *Service) dismissStaleWatchdogGatesForRun(ctx context.Context, scope domain.AuthScope, run domain.Run, now time.Time) {
	if s.store == nil || run.ID == "" {
		return
	}
	var (
		gates []domain.Gate
		err   error
	)
	switch {
	case run.MatterID != "":
		gates, err = s.store.Gates().ListGatesByMatter(ctx, scope, run.MatterID)
	case run.ThreadID != "":
		gates, err = s.store.Gates().ListGatesByThread(ctx, scope, run.ThreadID)
	default:
		return
	}
	if err != nil || len(gates) == 0 {
		return
	}
	var stale []domain.Gate
	otherOpen := 0
	for _, g := range gates {
		if g.State != domain.GateStateOpen {
			continue
		}
		// Only auto-dismiss soft stall gates; hard-stop gates (watchdog:hard:*) remain open for human review.
		if g.RunID == run.ID && strings.HasPrefix(g.IdempotencyKey, "watchdog:stall:") {
			stale = append(stale, g)
		} else {
			otherOpen++
		}
	}
	if len(stale) == 0 {
		return
	}
	note := fmt.Sprintf("Run %s reached terminal state (%s); watchdog alert auto-dismissed", run.ID, run.State)
	if txErr := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		for _, g := range stale {
			if err := tx.Gates().TransitionGateState(ctx, scope, g.ID, domain.GateStateOpen, domain.GateStateCanceled, "", note, &now, now); err != nil {
				if errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrInvalidTransition) {
					continue
				}
				return err
			}
			if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:    g.SpaceID,
				Visibility: domain.VisibilityPrivate,
				Source:     "engine",
				Identity:   domain.IdentitySystem,
				Kind:       "gate.canceled",
				ThreadID:   g.ThreadID,
				MatterID:   g.MatterID,
				StepID:     g.StepID,
				RunID:      run.ID,
				GateID:     g.ID,
				TraceID:    run.TraceID,
				Summary:    note,
				OccurredAt: now,
			}); err != nil {
				return err
			}
		}
		if run.MatterID != "" && otherOpen == 0 {
			if m, mErr := tx.Matters().GetMatter(ctx, scope, run.MatterID); mErr == nil && m.State == domain.MatterStateWaitingHuman {
				if tErr := tx.Matters().TransitionMatterState(ctx, scope, m.ID, domain.MatterStateWaitingHuman, domain.MatterStateActive, now); tErr != nil && !errors.Is(tErr, domain.ErrConflict) && !errors.Is(tErr, domain.ErrInvalidTransition) {
					return tErr
				}
			}
		}
		return nil
	}); txErr != nil {
		obs.Logger(ctx).Warn("auto-dismiss stale watchdog gates failed", "run_id", run.ID, "err", txErr)
	}
}

func (s *Service) defaultFallbacksExcluding(current string) []string {
	return filterFallbacks(s.defaultFallbacks, current)
}

func filterFallbacks(candidates []string, current string) []string {
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if c != "" && c != current {
			out = append(out, c)
		}
	}
	return out
}

func (s *Service) tripHarnessCircuit(
	ctx context.Context,
	scope domain.AuthScope,
	nodeID, harnessID string,
	state domain.CircuitState,
	until *time.Time,
	reason string,
	now time.Time,
) error {
	var pool string
	if existing, err := s.store.Nodes().ListHarnessHealth(ctx, scope); err == nil {
		for _, h := range existing {
			if h.NodeID == nodeID && h.HarnessInstanceID == harnessID {
				pool = h.QuotaPool
				break
			}
		}
	}
	return s.store.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
		TenantID:          scope.TenantID,
		NodeID:            nodeID,
		HarnessInstanceID: harnessID,
		QuotaPool:         pool,
		State:             state,
		CooldownUntil:     until,
		LastReason:        reason,
		UpdatedAt:         now,
	})
}

// markCircuitHalfOpenIfExpired moves a cooled-down rate_limited/quota_exhausted harness into
// half_open right before dispatching its single probe run.
func (s *Service) markCircuitHalfOpenIfExpired(ctx context.Context, scope domain.AuthScope, health []domain.HarnessHealth, nodeID, harnessID string, now time.Time) {
	for _, h := range health {
		if h.NodeID != nodeID || h.HarnessInstanceID != harnessID {
			continue
		}
		if (h.State == domain.CircuitStateRateLimited || h.State == domain.CircuitStateQuotaExhausted) &&
			h.CooldownUntil != nil && !now.Before(*h.CooldownUntil) {
			if err := s.store.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
				TenantID:          scope.TenantID,
				NodeID:            nodeID,
				HarnessInstanceID: harnessID,
				QuotaPool:         h.QuotaPool,
				State:             domain.CircuitStateHalfOpen,
				LastReason:        "cooldown expired; single probe dispatched",
				UpdatedAt:         now,
			}); err != nil {
				obs.Logger(ctx).Warn("transition harness circuit to half_open failed", "node_id", nodeID, "harness", harnessID, "err", err)
			}
		}
		return
	}
}

// recoverCircuitHealthy transitions a non-healthy harness (e.g. half_open probe) back to healthy
// after a run succeeds cleanly.
func (s *Service) recoverCircuitHealthy(ctx context.Context, scope domain.AuthScope, nodeID, harnessID string, now time.Time) {
	if nodeID == "" || harnessID == "" {
		return
	}
	health, err := s.store.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil {
		return
	}
	for _, h := range health {
		if h.NodeID == nodeID && h.HarnessInstanceID == harnessID {
			if h.State != domain.CircuitStateHealthy {
				if upErr := s.store.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
					TenantID:          scope.TenantID,
					NodeID:            nodeID,
					HarnessInstanceID: harnessID,
					QuotaPool:         h.QuotaPool,
					State:             domain.CircuitStateHealthy,
					CooldownUntil:     nil,
					LastReason:        "",
					UpdatedAt:         now,
				}); upErr != nil {
					obs.Logger(ctx).Warn("recover harness circuit to healthy failed", "node_id", nodeID, "harness", harnessID, "err", upErr)
				}
			}
			return
		}
	}
}

// ContextPackPatch updates editable sections of a Matter's ContextPack.
type ContextPackPatch struct {
	Intent             *string
	AcceptanceCriteria *[]string
	NonGoals           *[]string
	Pointers           *[]string
}

// UpdateMatterContextPack atomically updates Intent, AcceptanceCriteria, NonGoals, and Pointers.
func (s *Service) UpdateMatterContextPack(ctx context.Context, scope domain.AuthScope, matterID string, patch ContextPackPatch) (domain.ContextPack, error) {
	matter, err := s.store.Matters().GetMatter(ctx, scope, matterID)
	if err != nil {
		return domain.ContextPack{}, err
	}
	pack := matter.ContextPack
	if patch.Intent != nil {
		pack.Intent = strings.TrimSpace(*patch.Intent)
	}
	if patch.AcceptanceCriteria != nil {
		cleaned := make([]string, 0, len(*patch.AcceptanceCriteria))
		for _, item := range *patch.AcceptanceCriteria {
			if s := strings.TrimSpace(item); s != "" {
				cleaned = append(cleaned, s)
			}
		}
		pack.AcceptanceCriteria = cleaned
	}
	if patch.NonGoals != nil {
		cleaned := make([]string, 0, len(*patch.NonGoals))
		for _, item := range *patch.NonGoals {
			if s := strings.TrimSpace(item); s != "" {
				cleaned = append(cleaned, s)
			}
		}
		pack.NonGoals = cleaned
	}
	if patch.Pointers != nil {
		pack.Pointers = *patch.Pointers
	}
	pack.Version++
	now := s.now()
	if err := s.store.Matters().UpdateContextPack(ctx, scope, matterID, pack, now); err != nil {
		return domain.ContextPack{}, err
	}
	return pack, nil
}

func (s *Service) openBudgetGate(ctx context.Context, scope domain.AuthScope, matter domain.Matter, step domain.Step, run domain.Run, reason string) (domain.Gate, error) {
	now := s.now()
	keySuffix := run.ID
	if keySuffix == "" {
		keySuffix = matter.ID + ":" + now.Format("2006010215")
	}
	spaceID := matter.SpaceID
	if spaceID == "" && run.ThreadID != "" {
		t, err := s.store.Threads().GetThread(ctx, scope, run.ThreadID)
		if err != nil {
			return domain.Gate{}, err
		}
		spaceID = t.SpaceID
	}
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	g := domain.Gate{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        spaceID,
		ThreadID:       run.ThreadID,
		MatterID:       matter.ID,
		StepID:         step.ID,
		RunID:          run.ID,
		OwnerUserID:    scope.UserID,
		Kind:           domain.GateKindBudgetCap,
		Priority:       domain.GatePriorityUrgent,
		State:          domain.GateStateOpen,
		Title:          "Budget guardrail breached: " + fallbackTitleStr(matter.Title, "conversation"),
		Summary:        reason,
		IdempotencyKey: "budget:" + keySuffix,
		Options: []domain.GateOption{
			{ID: "raise_budget", Label: "Approve & Continue", Style: "primary"},
			{ID: "abort", Label: "Cancel Matter", Style: "danger"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
			return err
		}
		if step.ID != "" && step.State == domain.StepStateRunning {
			if err := tx.Runs().TransitionStepState(ctx, scope, step.ID, domain.StepStateRunning, domain.StepStateBlocked, now); err != nil {
				return err
			}
		}
		if matter.ID != "" {
			if fresh, getErr := tx.Matters().GetMatter(ctx, scope, matter.ID); getErr == nil &&
				(fresh.State == domain.MatterStateActive || fresh.State == domain.MatterStateVerifying) {
				if err := tx.Matters().TransitionMatterState(ctx, scope, matter.ID, fresh.State, domain.MatterStateWaitingHuman, now); err != nil {
					return err
				}
				if err := enqueueMatterMilestoneTx(ctx, tx, scope, fresh, fresh.State, domain.MatterStateWaitingHuman, reason, now); err != nil {
					return err
				}
			}
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    spaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "budget",
			Identity:   domain.IdentitySystem,
			Kind:       "budget.exceeded",
			ThreadID:   run.ThreadID,
			MatterID:   matter.ID,
			StepID:     step.ID,
			RunID:      run.ID,
			GateID:     g.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    reason,
			OccurredAt: now,
		})
	})
	if err == nil && s.onGateOpened != nil {
		s.onGateOpened(g)
	}
	return g, err
}

// budgetSnapshot uses one settings snapshot per decision. Disabled daily limits
// must not make admission or progress depend on aggregating historical runs.
func (s *Service) budgetSnapshot(ctx context.Context, scope domain.AuthScope, now time.Time) (BudgetLimits, float64, error) {
	limits := s.BudgetLimits()
	if limits.MaxDailyCostUSD <= 0 {
		return limits, 0, nil
	}
	spent, err := s.store.Runs().SumSpentSince(ctx, scope, utcDayStart(now))
	return limits, spent, err
}

func utcDayStart(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

// DeferGate snoozes an open Gate without rejecting or resolving it, recording an audit event
// and persisting deferred_until so UI clients distinguish "稍后" from approval/rejection.
func (s *Service) DeferGate(ctx context.Context, scope domain.AuthScope, gateID string, snoozeMinutes int, note string) (domain.Gate, error) {
	if snoozeMinutes <= 0 {
		snoozeMinutes = 60
	}
	if snoozeMinutes > 7*24*60 {
		snoozeMinutes = 7 * 24 * 60
	}
	now := s.now()
	until := now.Add(time.Duration(snoozeMinutes) * time.Minute)
	cleanNote := strings.TrimSpace(note)
	corr := obs.GetCorrelation(ctx)
	var updated domain.Gate
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		current, err := tx.Gates().GetGate(ctx, scope, gateID)
		if err != nil {
			return err
		}
		if current.OwnerUserID != "" && current.OwnerUserID != scope.UserID {
			return domain.ErrForbidden
		}
		if current.State != domain.GateStateOpen || (current.ExpiresAt != nil && !current.ExpiresAt.After(now)) {
			return domain.ErrAlreadyResolved
		}
		if err := tx.Gates().DeferGate(ctx, scope, gateID, until, cleanNote, now); err != nil {
			return err
		}
		g, err := tx.Gates().GetGate(ctx, scope, gateID)
		if err != nil {
			return err
		}
		updated = g
		summary := fmt.Sprintf("Gate deferred %dm until %s", snoozeMinutes, until.Format(time.RFC3339))
		if cleanNote != "" {
			summary += ": " + cleanNote
		}
		if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    g.SpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "gate",
			Identity:   domain.IdentityOwner,
			Kind:       "gate.deferred",
			ThreadID:   g.ThreadID,
			MatterID:   g.MatterID,
			StepID:     g.StepID,
			RunID:      g.RunID,
			GateID:     g.ID,
			TraceID:    corr.TraceID,
			Summary:    summary,
			OccurredAt: now,
		}); err != nil {
			return err
		}
		return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxWorkspaceChanged,
			PayloadJSON:    []byte("{}"),
			TraceID:        corr.TraceID,
			RunAt:          now,
			MaxAttempts:    3,
			IdempotencyKey: "gate.deferred:" + g.ID + ":" + now.Format(time.RFC3339Nano),
		})
	})
	if err != nil {
		return domain.Gate{}, err
	}
	return updated, nil
}

type gateAuditCtxKey struct{}

// GateResolutionAudit records the provenance (e.g. "channel:feishu:personal" or "web") and
// verified external operator ID for a Gate resolution event.
type GateResolutionAudit struct {
	ResolvedVia string `json:"resolved_via,omitempty"`
	OperatorID  string `json:"operator_id,omitempty"`
}

// WithGateResolutionAudit attaches channel/web provenance metadata to ctx for ResolveGate audit logs.
func WithGateResolutionAudit(ctx context.Context, resolvedVia, operatorID string) context.Context {
	return context.WithValue(ctx, gateAuditCtxKey{}, GateResolutionAudit{
		ResolvedVia: strings.TrimSpace(resolvedVia),
		OperatorID:  strings.TrimSpace(operatorID),
	})
}

func gateResolutionAuditFromCtx(ctx context.Context) GateResolutionAudit {
	if v, ok := ctx.Value(gateAuditCtxKey{}).(GateResolutionAudit); ok {
		return v
	}
	return GateResolutionAudit{}
}

// ResolveGate atomically transitions a Gate open -> resolving -> resolved, logs an audit Event,
// and releases any MergeQueue lease or unblocks Matter state as appropriate.
func (s *Service) ResolveGate(ctx context.Context, scope domain.AuthScope, gateID, chosenOption, note string) (domain.Gate, error) {
	if chosenOption == "" {
		return domain.Gate{}, fmt.Errorf("chosen_option required: %w", domain.ErrInvalidInput)
	}
	now := s.now()
	corr := obs.GetCorrelation(ctx)
	var resolved domain.Gate
	var promoted *domain.MergeQueueEntry
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		// Only options issued with this exact gate can trigger a state change.
		current, err := tx.Gates().GetGate(ctx, scope, gateID)
		if err != nil {
			return err
		}
		if current.OwnerUserID != "" && current.OwnerUserID != scope.UserID {
			return domain.ErrForbidden
		}
		if current.State != domain.GateStateOpen || (current.ExpiresAt != nil && !current.ExpiresAt.After(now)) {
			return domain.ErrAlreadyResolved
		}
		if !slices.ContainsFunc(current.Options, func(o domain.GateOption) bool { return o.ID == chosenOption }) {
			return fmt.Errorf("unknown gate option: %w", domain.ErrInvalidInput)
		}
		if err := tx.Gates().TransitionGateState(ctx, scope, gateID, domain.GateStateOpen, domain.GateStateResolving, chosenOption, note, nil, now); err != nil {
			return err
		}
		if err := tx.Gates().TransitionGateState(ctx, scope, gateID, domain.GateStateResolving, domain.GateStateResolved, chosenOption, note, &now, now); err != nil {
			return err
		}
		g, err := tx.Gates().GetGate(ctx, scope, gateID)
		if err != nil {
			return err
		}
		resolved = g
		if isGoalExecutionGate(g) {
			if err := queueGoalResume(ctx, tx, scope, g, now, "decision"); err != nil {
				return err
			}
		} else if g.MatterID != "" {
			if m, mErr := tx.Matters().GetMatter(ctx, scope, g.MatterID); mErr == nil {
				switch {
				case chosenOption == "abort" && (m.State == domain.MatterStateWaitingHuman || m.State == domain.MatterStateActive || m.State == domain.MatterStateVerifying):
					if tErr := tx.Matters().TransitionMatterState(ctx, scope, m.ID, m.State, domain.MatterStateCanceled, now); tErr != nil {
						return tErr
					}
					if mErr := enqueueMatterMilestoneTx(ctx, tx, scope, m, m.State, domain.MatterStateCanceled, fallbackTitleStr(note, "审批选择取消事项"), now); mErr != nil {
						return mErr
					}
					runs, err := tx.Runs().ListRunsByMatter(ctx, scope, m.ID)
					if err != nil {
						return err
					}
					promoted, err = closeMatterTx(ctx, tx, scope, m, runs, domain.MatterStateCanceled, now)
					if err != nil {
						return err
					}
				case m.State == domain.MatterStateWaitingHuman:
					if tErr := tx.Matters().TransitionMatterState(ctx, scope, m.ID, domain.MatterStateWaitingHuman, domain.MatterStateActive, now); tErr != nil {
						return tErr
					}
				}
				if chosenOption == "raise_budget" {
					newCap := max(m.MaxBudgetUSD, m.SpentUSD) + 10.0
					if bErr := tx.Matters().UpdateMatterBudget(ctx, scope, m.ID, newCap, now); bErr != nil {
						return bErr
					}
				}
			}
		}
		// Unblock StepStateBlocked or reset StepStateFailed when user approves raising budget or retrying a step.
		if g.StepID != "" && (chosenOption == "raise_budget" || chosenOption == "retry" || chosenOption == "continue") {
			if st, stErr := tx.Runs().GetStep(ctx, scope, g.StepID); stErr == nil {
				switch st.State {
				case domain.StepStateBlocked:
					if err := tx.Runs().TransitionStepState(ctx, scope, st.ID, domain.StepStateBlocked, domain.StepStateFailed, now); err != nil {
						return err
					}
					if err := tx.Runs().TransitionStepState(ctx, scope, st.ID, domain.StepStateFailed, domain.StepStateReady, now); err != nil {
						return err
					}
				case domain.StepStateFailed:
					if err := tx.Runs().TransitionStepState(ctx, scope, st.ID, domain.StepStateFailed, domain.StepStateReady, now); err != nil {
						return err
					}
				case domain.StepStatePending, domain.StepStateReady, domain.StepStateRunning,
					domain.StepStateSucceeded, domain.StepStateSkipped, domain.StepStateCanceled:
				}
			}
		}
		if g.Kind == domain.GateKindHighRiskTool && g.RunID != "" {
			var reqID, nodeID string
			for _, ref := range g.EvidenceRefs {
				if v, ok := strings.CutPrefix(ref, "perm_req:"); ok {
					reqID = v
				} else if v, ok := strings.CutPrefix(ref, "node_id:"); ok {
					nodeID = v
				}
			}
			if reqID != "" {
				if nodeID == "" {
					if curRun, rErr := tx.Runs().GetRun(ctx, scope, g.RunID); rErr == nil {
						nodeID = curRun.NodeID
					}
				}
				if err := EnqueueNodeResolvePermissionTx(ctx, tx, scope, NodeResolvePermissionPayload{
					GateID:       g.ID,
					NodeID:       nodeID,
					RunID:        g.RunID,
					RequestID:    reqID,
					ChosenOption: chosenOption,
					Note:         note,
				}, corr.TraceID, now); err != nil {
					return err
				}
			}
		}
		if chosenOption == "abort" && g.RunID != "" {
			curRun, err := tx.Runs().GetRun(ctx, scope, g.RunID)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			if err == nil && domain.IsActiveRunState(curRun.State) {
				if err := stopRunTx(ctx, tx, scope, curRun, g.SpaceID, now); err != nil {
					return err
				}
			}
		}
		if g.Kind == domain.GateKindSecretGrant && chosenOption == "approve_once" && g.MatterID != "" {
			for _, ref := range g.EvidenceRefs {
				if rest, ok := strings.CutPrefix(ref, "secret:"); ok {
					spaceID, name, hasSep := strings.Cut(rest, ":")
					if hasSep && spaceID != "" && name != "" {
						if err := tx.Gates().CreateApprovedSecretGrant(ctx, scope, domain.ApprovedSecretGrant{
							ID:              domain.NewID(),
							TenantID:        scope.TenantID,
							ActorUserID:     scope.UserID,
							MatterID:        g.MatterID,
							SpaceID:         spaceID,
							SecretName:      name,
							GrantedByGateID: g.ID,
							CreatedAt:       now,
						}); err != nil && !errors.Is(err, domain.ErrConflict) {
							return err
						}
					}
				}
			}
		}
		audit := gateResolutionAuditFromCtx(ctx)
		if audit.ResolvedVia == "" {
			audit.ResolvedVia = "web"
		}
		summary := fmt.Sprintf("Gate resolved with option %q (via=%s)", chosenOption, audit.ResolvedVia)
		auditPayload, _ := json.Marshal(audit) //nolint:errcheck // simple flat string struct
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:     g.SpaceID,
			Visibility:  domain.VisibilityPrivate,
			Source:      "gate",
			Identity:    domain.IdentityOwner,
			Kind:        "gate.resolved",
			MatterID:    g.MatterID,
			StepID:      g.StepID,
			RunID:       g.RunID,
			GateID:      g.ID,
			TraceID:     corr.TraceID,
			Summary:     summary,
			PayloadJSON: auditPayload,
			OccurredAt:  now,
		})
	})
	if err != nil {
		return domain.Gate{}, fmt.Errorf("engine.resolve_gate(%s): %w", gateID, err)
	}
	if promoted != nil {
		s.advancePromotedEntry(ctx, scope, promoted)
	}
	if resolved.Kind == domain.GateKindCodeMerge {
		if mergeErr := s.executeCodeMergeGateResolution(ctx, scope, resolved, chosenOption); mergeErr != nil {
			return resolved, mergeErr
		}
	}
	if (chosenOption == "raise_budget" || chosenOption == "retry" || chosenOption == "continue") && resolved.MatterID != "" {
		if _, dErr := s.AdvanceMatterDAG(ctx, scope, resolved.MatterID); dErr != nil {
			obs.Logger(ctx).Warn("advance DAG after gate resolution failed", "matter_id", resolved.MatterID, "option", chosenOption, "err", dErr)
		}
	}
	if strings.HasPrefix(resolved.IdempotencyKey, "watchdog:") && resolved.ThreadID != "" &&
		(chosenOption == "acknowledge" || chosenOption == "continue" || chosenOption == "retry") {
		s.drainThreadInbox(ctx, scope, resolved.ThreadID)
	}
	if resolved.Kind == domain.GateKindDesignConfirm && resolved.MatterID != "" {
		s.executeDesignConfirmAction(ctx, scope, resolved, chosenOption)
	}
	if resolved.Kind == domain.GateKindPermissionRequest && resolved.ThreadID != "" {
		s.executePermissionGateResolution(ctx, scope, resolved, chosenOption, note)
	}
	return resolved, nil
}

func (s *Service) executeDesignConfirmAction(ctx context.Context, scope domain.AuthScope, g domain.Gate, chosenOption string) {
	switch chosenOption {
	case "publish_html":
		if s.publishHTML == nil {
			return
		}
		m, err := s.store.Matters().GetMatter(ctx, scope, g.MatterID)
		if err != nil {
			return
		}
		body := AssembleHandoffPrompt(m.ContextPack, nil, defaultHandoffMaxChars)
		if g.Summary != "" {
			body = "## Summary\n\n" + g.Summary + "\n\n" + body
		}
		pubPath, err := s.publishHTML(ctx, m.Title, body)
		if err != nil {
			obs.Logger(ctx).Warn("design confirm publish_html failed", "matter_id", m.ID, "err", err)
			return
		}
		pack := m.ContextPack
		pack.Version++
		if !slices.Contains(pack.Progress.Artifacts, pubPath) {
			pack.Progress.Artifacts = append(pack.Progress.Artifacts, pubPath)
		}
		now := s.now()
		if err := s.store.Matters().UpdateContextPack(ctx, scope, m.ID, pack, now); err != nil {
			obs.Logger(ctx).Warn("save published html artifact to context pack failed", "matter_id", m.ID, "err", err)
		}
		if err := s.store.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    m.SpaceID,
			Visibility: domain.VisibilitySpace,
			Source:     "design_mode",
			Identity:   domain.IdentitySystem,
			Kind:       "design.published_html",
			MatterID:   m.ID,
			GateID:     g.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    "Published design HTML to " + pubPath,
			OccurredAt: now,
		}); err != nil {
			obs.Logger(ctx).Warn("append design.published_html event failed", "matter_id", m.ID, "err", err)
		}
	case "spawn_coding":
		if _, err := s.AdvanceMatterDAG(ctx, scope, g.MatterID); err != nil {
			obs.Logger(ctx).Warn("advance DAG after design spawn_coding failed", "matter_id", g.MatterID, "err", err)
		}
	}
}

// InspectRun returns a Run together with its full causal Event timeline.
func (s *Service) InspectRun(ctx context.Context, scope domain.AuthScope, runID string) (domain.Run, []domain.Event, error) {
	run, err := s.store.Runs().GetRun(ctx, scope, runID)
	if err != nil {
		return domain.Run{}, nil, fmt.Errorf("engine.inspect_run(%s): %w", runID, err)
	}
	events, err := s.store.Events().QueryEvents(ctx, scope, domain.EventQuery{
		RunID:       runID,
		Limit:       500,
		LatestFirst: true,
	})
	if err != nil {
		return domain.Run{}, nil, fmt.Errorf("engine.inspect_run.events(%s): %w", runID, err)
	}
	return run, events, nil
}
