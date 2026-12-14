package domain

import (
	"context"
	"time"
)

// Store is the top-level storage-agnostic repository port consumed by engine, reactor, and mcp.
type Store interface {
	// WithTx executes fn inside an atomic transaction (used for Transactional Outbox writes).
	WithTx(ctx context.Context, fn func(ctx context.Context, tx Repos) error) error
	Repos
	Close() error
}

// Repos aggregates narrow domain repository contracts available both inside and outside a transaction.
type Repos interface {
	Threads() ThreadRepo
	Goals() GoalRepo
	Spaces() SpaceRepo
	Projects() ProjectRepo
	Repositories() RepositoryRepo
	Artifacts() ArtifactRepo
	Routing() ChannelRoutingRepo
	Masks() ChannelMaskRepo
	Capabilities() CapabilityProfileRepo
	Matters() MatterRepo
	Runs() StepRunRepo
	Gates() GateRepo
	Nodes() NodeRepo
	Events() EventRepo
	EventRules() EventRuleRepo
	Outbox() OutboxTimerRepo
	Auth() AuthRepo
	MergeQueue() MergeQueueRepo
	Channels() ChannelRepo
	ExternalMCP() ExternalMCPRepo
}

// SpaceRepo persists generic isolation Spaces, their explicit Node bindings, and user subscriptions.
type SpaceRepo interface {
	ListSpaces(ctx context.Context, scope AuthScope) ([]Space, error)
	GetSpace(ctx context.Context, scope AuthScope, id string) (Space, error)
	GetDefaultSpace(ctx context.Context, scope AuthScope) (Space, bool, error)
	CreateSpace(ctx context.Context, scope AuthScope, s Space) error
	UpdateSpace(ctx context.Context, scope AuthScope, s Space) error
	SetDefaultSpace(ctx context.Context, scope AuthScope, spaceID string, updatedAt time.Time) error
	DeleteSpace(ctx context.Context, scope AuthScope, id string) error
	ListSpaceNodeBindings(ctx context.Context, scope AuthScope, spaceID string) ([]string, error)
	ListAllSpaceNodeBindings(ctx context.Context, scope AuthScope) (map[string][]string, error)
	ReplaceSpaceNodeBindings(ctx context.Context, scope AuthScope, spaceID string, nodeIDs []string, now time.Time) error
	ListUserSpaceSubscriptions(ctx context.Context, scope AuthScope) ([]UserSpaceSubscription, error)
	GetUserSpaceSubscription(ctx context.Context, scope AuthScope, spaceID string) (UserSpaceSubscription, bool, error)
	UpsertUserSpaceSubscription(ctx context.Context, scope AuthScope, sub UserSpaceSubscription) error
	GetSpaceUsageCounts(ctx context.Context, scope AuthScope, spaceID string) (SpaceUsageCounts, error)
}

// ProjectRepo persists Space-scoped Projects, their explicit Node bindings, and Repository links.
type ProjectRepo interface {
	ListProjectsBySpace(ctx context.Context, scope AuthScope, spaceID string, includeArchived bool) ([]Project, error)
	GetProject(ctx context.Context, scope AuthScope, id string) (Project, error)
	UpdateProject(ctx context.Context, scope AuthScope, p Project) error
	DeleteProject(ctx context.Context, scope AuthScope, id string) error
	ListProjectNodeBindings(ctx context.Context, scope AuthScope, projectID string) ([]string, error)
	ListSpaceProjectNodeBindings(ctx context.Context, scope AuthScope, spaceID string) (map[string][]string, error)
	ReplaceProjectNodeBindings(ctx context.Context, scope AuthScope, projectID string, nodeIDs []string, now time.Time) error
	LinkProjectRepository(ctx context.Context, scope AuthScope, link ProjectRepositoryLink) error
	UnlinkProjectRepository(ctx context.Context, scope AuthScope, projectID, repositoryID string) error
	ListProjectRepositories(ctx context.Context, scope AuthScope, projectID string) ([]ProjectRepositoryLink, error)
	ListSpaceProjectRepositories(ctx context.Context, scope AuthScope, spaceID string) (map[string][]ProjectRepositoryLink, error)
	CountProjectsForRepository(ctx context.Context, scope AuthScope, repositoryID string) (int64, error)
}

// RepositoryRepo persists Space-scoped Repositories and their per-Node bindings / Git probe snapshots.
type RepositoryRepo interface {
	ListRepositoriesBySpace(ctx context.Context, scope AuthScope, spaceID string) ([]Repository, error)
	ListAllRepositories(ctx context.Context, scope AuthScope) ([]Repository, error)
	GetRepository(ctx context.Context, scope AuthScope, id string) (Repository, error)
	FindRepositoryByNormalizedRemote(ctx context.Context, scope AuthScope, spaceID, normalizedRemote string) (Repository, bool, error)
	CreateRepository(ctx context.Context, scope AuthScope, r Repository) error
	UpdateRepository(ctx context.Context, scope AuthScope, r Repository) error
	UpdateRepositoryProfile(ctx context.Context, scope AuthScope, id string, upd RepoProfileUpdate) error
	DeleteRepository(ctx context.Context, scope AuthScope, id string) error
	ListRepoNodeBindings(ctx context.Context, scope AuthScope, repositoryID string) ([]RepoNodeBinding, error)
	ListSpaceRepoNodeBindings(ctx context.Context, scope AuthScope, spaceID string) (map[string][]RepoNodeBinding, error)
	GetRepoNodeBinding(ctx context.Context, scope AuthScope, repositoryID, nodeID string) (RepoNodeBinding, bool, error)
	UpsertRepoNodeBinding(ctx context.Context, scope AuthScope, binding RepoNodeBinding) error
	DeleteRepoNodeBinding(ctx context.Context, scope AuthScope, repositoryID, nodeID string) error
	MarkRepoBindingsFailedForNode(ctx context.Context, scope AuthScope, nodeID, reason string, updatedAt time.Time) (int64, error)
}

// ArtifactRepo persists metadata records and ownership links for Hub-mediated artifact blobs.
type ArtifactRepo interface {
	CreateArtifact(ctx context.Context, scope AuthScope, a Artifact) error
	GetArtifact(ctx context.Context, scope AuthScope, id string) (Artifact, error)
	ListArtifactsByMatter(ctx context.Context, scope AuthScope, matterID string, limit int) ([]Artifact, error)
	AddArtifactRefs(ctx context.Context, scope AuthScope, ownerKind, ownerID string, artifactIDs []string, createdAt time.Time) error
	HasArtifactRef(ctx context.Context, scope AuthScope, ownerKind, ownerID, artifactID string) (bool, error)
	ClearArtifactExpiry(ctx context.Context, scope AuthScope, artifactIDs []string) error
	ListExpiredUnreferencedArtifacts(ctx context.Context, now time.Time, limit int) ([]Artifact, error)
	DeleteArtifact(ctx context.Context, scope AuthScope, id string) error
}

// MatterFilter restricts Matter listings.
type MatterFilter struct {
	Before        string
	SourceThreads []string
	SpaceID       string
	ProjectID     string
	State         MatterState
	Limit         int
}

// MatterRepo persists Spaces, Projects, and Matters.
type MatterRepo interface {
	EnsureDefaultTenantAndOwner(ctx context.Context) error
	UpsertSpace(ctx context.Context, scope AuthScope, s Space) error
	CreateProject(ctx context.Context, scope AuthScope, p Project) error
	CreateMatter(ctx context.Context, scope AuthScope, m Matter) error
	GetMatter(ctx context.Context, scope AuthScope, id string) (Matter, error)
	ListMattersByIDs(ctx context.Context, scope AuthScope, ids []string) (map[string]Matter, error)
	GetMatterByThread(ctx context.Context, scope AuthScope, threadID string) (Matter, bool, error)
	ListMattersByThreads(ctx context.Context, scope AuthScope, threadIDs []string) (map[string]Matter, error)
	ListMattersByOriginThread(ctx context.Context, scope AuthScope, originThreadID string) ([]Matter, error)
	ListMatters(ctx context.Context, scope AuthScope, filter MatterFilter) ([]Matter, error)
	FindActiveByDedupKey(ctx context.Context, scope AuthScope, dedupKey string) (Matter, bool, error)
	TransitionMatterState(ctx context.Context, scope AuthScope, id string, from, to MatterState, updatedAt time.Time) error
	MoveMatterState(ctx context.Context, scope AuthScope, id string, from, to MatterState, updatedAt time.Time) error
	UpdateContextPack(ctx context.Context, scope AuthScope, id string, pack ContextPack, updatedAt time.Time) error
	AddMatterSpent(ctx context.Context, scope AuthScope, id string, deltaUSD float64, updatedAt time.Time) error
	UpdateMatterBudget(ctx context.Context, scope AuthScope, id string, maxBudgetUSD float64, updatedAt time.Time) error
	UpdateMatterTitle(ctx context.Context, scope AuthScope, id, title string, updatedAt time.Time) error
}

// StepRunRepo persists Steps and Runs while enforcing the single-active-run-per-step invariant.
type StepRunRepo interface {
	RunAudits(context.Context, AuthScope, []string) ([]RunAudit, error)
	CreateStep(ctx context.Context, scope AuthScope, step Step) error
	GetStep(ctx context.Context, scope AuthScope, id string) (Step, error)
	ListStepsByMatter(ctx context.Context, scope AuthScope, matterID string) ([]Step, error)
	TransitionStepState(ctx context.Context, scope AuthScope, id string, from, to StepState, updatedAt time.Time) error
	IncrementStepHandoff(ctx context.Context, scope AuthScope, id string, updatedAt time.Time) error
	CreateRun(ctx context.Context, scope AuthScope, run Run) error
	GetRun(ctx context.Context, scope AuthScope, id string) (Run, error)
	ListRunsByMatter(ctx context.Context, scope AuthScope, matterID string) ([]Run, error)
	ListRunsByMatters(ctx context.Context, scope AuthScope, matterIDs []string) ([]Run, error)
	ListRunsByTurnIDs(ctx context.Context, scope AuthScope, turnIDs []string) (map[string][]Run, error)
	ListRunsByThread(ctx context.Context, scope AuthScope, threadID string) ([]Run, error)
	ListActiveRunsByThreads(ctx context.Context, scope AuthScope, threadIDs []string) (map[string][]Run, error)
	ListRunsByNodeAndStates(ctx context.Context, scope AuthScope, nodeID string, states []RunState) ([]Run, error)
	ListRunsByStates(ctx context.Context, scope AuthScope, states []RunState) ([]Run, error)
	UsageWindow(context.Context, AuthScope, string, time.Time, time.Time, int) ([]Run, error)
	ListRunsSince(ctx context.Context, scope AuthScope, since time.Time, limit int) ([]Run, error)
	TransitionRunState(ctx context.Context, scope AuthScope, id string, from, to RunState, patch RunPatch) error
	UpdateRunProgress(ctx context.Context, scope AuthScope, id string, prog RunProgress) error
	SumSpentSince(ctx context.Context, scope AuthScope, since time.Time) (float64, error)
}

// RunProgress carries incremental non-FSM progress updates emitted by a Node's Execution Journal.
type RunProgress struct {
	LastAckedSeq      int64
	Summary           string
	ParkedSessionID   string
	WorktreePath      string
	LastCheckpointRef string
	Model             string
	TokensIn          int64
	TokensOut         int64
	CostUSD           float64
	UpdatedAt         time.Time
}

// RunPatch holds optional fields updated alongside a Run state transition.
type RunPatch struct {
	UsageBasis string
	CostSource string

	ReportedInput  *int64
	ReportedOutput *int64
	ReportedRead   *int64
	ReportedWrite  *int64
	ReportedCost   *float64

	Summary           string
	ParkedSessionID   string
	WorktreePath      string
	LastCheckpointRef string
	ErrorCode         string
	ErrorMessage      string
	CacheReadTokens   *int64
	CacheWriteTokens  *int64
	TokensIn          int64
	TokensOut         int64
	CostUSD           float64
	StartedAt         *time.Time
	FinishedAt        *time.Time
	UpdatedAt         time.Time
}

// GateRepo persists human-in-the-loop Gates with idempotent resolution.
type GateRepo interface {
	CreateGate(ctx context.Context, scope AuthScope, g Gate) error
	GetGate(ctx context.Context, scope AuthScope, id string) (Gate, error)
	ListOpenGates(ctx context.Context, scope AuthScope, spaceID string, limit int) ([]Gate, error)
	ListRecentResolvedGates(ctx context.Context, scope AuthScope, spaceID string, limit int) ([]Gate, error)
	LatestDecisions(ctx context.Context, scope AuthScope, spaceID string, matterIDs []string) (map[string]Gate, error)
	ListGatesByMatter(ctx context.Context, scope AuthScope, matterID string) ([]Gate, error)
	ListOpenGatesByMatters(ctx context.Context, scope AuthScope, matterIDs []string) (map[string][]Gate, error)
	ListOpenGatesByThreads(ctx context.Context, scope AuthScope, threadIDs []string) (map[string][]Gate, error)
	ListGatesByThread(ctx context.Context, scope AuthScope, threadID string) ([]Gate, error)
	DeferGate(ctx context.Context, scope AuthScope, id string, deferredUntil time.Time, note string, updatedAt time.Time) error
	TransitionGateState(ctx context.Context, scope AuthScope, id string, from, to GateState, chosenOption, note string, resolvedAt *time.Time, updatedAt time.Time) error
	CreateApprovedSecretGrant(ctx context.Context, scope AuthScope, grant ApprovedSecretGrant) error
	ListPendingSecretGrants(ctx context.Context, scope AuthScope, matterID string) ([]ApprovedSecretGrant, error)
	ReservePendingSecretGrants(ctx context.Context, scope AuthScope, matterID, runID string) ([]ApprovedSecretGrant, error)
	ConsumeReservedSecretGrants(ctx context.Context, scope AuthScope, runID string, consumedAt time.Time) (int64, error)
	ReleaseReservedSecretGrants(ctx context.Context, scope AuthScope, runID string, grantIDs []string) (int64, error)
}

// NodeRepo persists execution Nodes and Harness circuit breakers.
type NodeRepo interface {
	UpsertNode(ctx context.Context, scope AuthScope, n Node) error
	GetNode(ctx context.Context, scope AuthScope, id string) (Node, error)
	ListNodes(ctx context.Context, scope AuthScope) ([]Node, error)
	DeleteNode(ctx context.Context, scope AuthScope, id string) error
	TransitionNodeState(ctx context.Context, scope AuthScope, id string, from, to NodeState, updatedAt time.Time) error
	UpdateNodeVitals(ctx context.Context, scope AuthScope, id string, activeSlots int, cpu float64, memFree, diskFree int64, hb time.Time) error
	UpdateNodeCapacitySlots(ctx context.Context, scope AuthScope, id string, capacitySlots int, updatedAt time.Time) error
	UpdateNodeCapacityTotals(ctx context.Context, scope AuthScope, id string, cpuCores int, memTotal, diskTotal int64, updatedAt time.Time) error
	UpdateNodeCachedRepos(ctx context.Context, scope AuthScope, id string, cachedRepoKeys []string, updatedAt time.Time) error
	UpsertHarnessHealth(ctx context.Context, scope AuthScope, h HarnessHealth) error
	ListHarnessHealth(ctx context.Context, scope AuthScope) ([]HarnessHealth, error)
}

// EventQuery searches the immutable Event timeline.
type EventQuery struct {
	SpaceID       string
	ThreadID      string
	MatterID      string
	RunID         string
	Visibility    Visibility
	MaxVisibility Visibility
	SearchText    string
	Limit         int
	LatestFirst   bool
}

// EventRepo stores and searches normalized Events and Decision Audit records.
type EventRepo interface {
	AppendEvent(ctx context.Context, scope AuthScope, ev Event) error
	QueryEvents(ctx context.Context, scope AuthScope, q EventQuery) ([]Event, error)
}

// OutboxTimerRepo manages transactional Outbox tasks and persistent cancelable Timers.
type OutboxTimerRepo interface {
	EnqueueOutbox(ctx context.Context, scope AuthScope, task OutboxTask) error
	LeaseDueOutbox(ctx context.Context, now time.Time, leaseTTL time.Duration, limit int) ([]OutboxTask, error)
	MarkOutboxFired(ctx context.Context, id string, updatedAt time.Time) error
	RetryOrDeadLetterOutbox(ctx context.Context, id string, nextRunAt time.Time, errMsg string, updatedAt time.Time) (OutboxState, error)
	CountDeadLetters(ctx context.Context, scope AuthScope) (int64, error)
	ScheduleTimer(ctx context.Context, scope AuthScope, timer Timer) error
	GetTimer(ctx context.Context, scope AuthScope, id string) (Timer, error)
	SetTimerPaused(ctx context.Context, scope AuthScope, prior Timer, next TimerState, fireAt, updatedAt time.Time) error
	TimerPending(ctx context.Context, scope AuthScope, id string) (bool, error)
	ListScheduledTimers(ctx context.Context, scope AuthScope, kind string, limit int) ([]Timer, error)
	CancelTimerByID(ctx context.Context, scope AuthScope, id string, updatedAt time.Time) (bool, error)
	CancelMatterTimers(ctx context.Context, scope AuthScope, kind, matterID string, updatedAt time.Time) (int64, error)
	CancelTimersByKey(ctx context.Context, scope AuthScope, cancelOnKey string, updatedAt time.Time) (int64, error)
	LeaseDueTimers(ctx context.Context, now time.Time, leaseTTL time.Duration, limit int) ([]Timer, error)
	MarkTimerFired(ctx context.Context, id string, updatedAt time.Time) error
	RetryOrDeadLetterTimer(ctx context.Context, id string, expectedLeasedUntil *time.Time, nextFireAt time.Time, errMsg string, updatedAt time.Time) (TimerState, error)
	DeferTimerWithoutAttempt(ctx context.Context, id string, expectedLeasedUntil *time.Time, nextFireAt time.Time, maxDeferWindow time.Duration, errMsg string, updatedAt time.Time) (TimerState, error)
	CountDeadLetterTimers(ctx context.Context, scope AuthScope) (int64, error)
}

// AuthRepo manages hashed access tokens, browser sessions, and per-node pairing credentials.
type AuthRepo interface {
	CreateAccessToken(ctx context.Context, rec AccessTokenRecord) error
	GetAccessTokenByID(ctx context.Context, scope AuthScope, tokenID string) (AccessTokenRecord, error)
	GetAccessTokenByHash(ctx context.Context, tokenHash string) (AccessTokenRecord, error)
	ListAccessTokens(ctx context.Context, scope AuthScope, includeEphemeral bool, limit int) ([]AccessTokenRecord, error)
	// PurgeExpiredEphemeralAccessTokens deletes old revoked/expired per-run MCP tokens in bounded batches.
	PurgeExpiredEphemeralAccessTokens(ctx context.Context, scope AuthScope, olderThan time.Time, limit int) (int64, error)
	// RevokeAccessToken revokes tokenID within scope and atomically revokes all active
	// browser sessions issued from that token, returning the number of cascaded sessions.
	RevokeAccessToken(ctx context.Context, scope AuthScope, tokenID string, revokedAt time.Time) (int64, error)
	// RevokeAccessTokenByRunID idempotently revokes active per-run MCP access tokens bound to runID.
	RevokeAccessTokenByRunID(ctx context.Context, scope AuthScope, runID string, revokedAt time.Time) (int64, error)
	// RevokeTerminalRunAccessTokens sweeps any active per-run MCP tokens whose Runs are already terminal.
	RevokeTerminalRunAccessTokens(ctx context.Context, scope AuthScope, revokedAt time.Time) (int64, error)
	CreateSession(ctx context.Context, rec SessionRecord) error
	GetSessionByHash(ctx context.Context, sessionHash string) (SessionRecord, error)
	ListSessions(ctx context.Context, scope AuthScope) ([]SessionRecord, error)
	RevokeSession(ctx context.Context, sessionHash string, revokedAt time.Time) error
	RevokeSessionByID(ctx context.Context, scope AuthScope, sessionID string, revokedAt time.Time) error
	RevokeAllSessions(ctx context.Context, scope AuthScope, exceptSessionHash string, revokedAt time.Time) (int64, error)
	CreatePairingToken(ctx context.Context, rec PairingToken) error
	ConsumePairingToken(ctx context.Context, tokenHash string, now time.Time) (PairingToken, error)
	SaveNodeCredential(ctx context.Context, cred NodeCredential) error
	GetNodeCredentialByHash(ctx context.Context, tokenHash string) (NodeCredential, error)
	RevokeNodeCredential(ctx context.Context, scope AuthScope, nodeID string, revokedAt time.Time) error
	ListRevokedNodeIDs(ctx context.Context, scope AuthScope) (map[string]bool, error)
}

// ChannelRepo manages vendor-agnostic multi-instance channel plugin configurations and status.
type ChannelRepo interface {
	CreateChannelInstance(ctx context.Context, inst ChannelInstance) error
	GetChannelInstance(ctx context.Context, scope AuthScope, id string) (ChannelInstance, error)
	GetChannelInstanceByKey(ctx context.Context, scope AuthScope, pluginID, instanceKey string) (ChannelInstance, error)
	GetChannelInstanceByHubTokenID(ctx context.Context, scope AuthScope, hubTokenID string) (ChannelInstance, error)
	GetSystemDefaultChannelInstance(ctx context.Context, scope AuthScope) (ChannelInstance, bool, error)
	SetSystemDefaultChannelInstance(ctx context.Context, scope AuthScope, instanceID string, updatedAt time.Time) error
	ListChannelInstances(ctx context.Context, scope AuthScope) ([]ChannelInstance, error)
	UpdateChannelInstance(ctx context.Context, scope AuthScope, inst ChannelInstance) error
	UpdateChannelRuntimeState(ctx context.Context, scope AuthScope, id string, status ChannelStatus, lastErr string, heartbeatAt *time.Time) error
	DeleteChannelInstance(ctx context.Context, scope AuthScope, id string) error
	CreateExternalAudit(ctx context.Context, scope AuthScope, audit ChannelExternalAudit) error
	ListExternalAudits(ctx context.Context, scope AuthScope, instanceID string, limit int) ([]ChannelExternalAudit, error)
	ListRecentExternalContext(ctx context.Context, scope AuthScope, sourceChannel, chatID, senderExternalID string, limit int) ([]ChannelExternalAudit, error)
}

// ExternalMCPRepo persists tenant-scoped external MCP upstream server registrations.
type ExternalMCPRepo interface {
	UpsertExternalMCPServer(ctx context.Context, scope AuthScope, srv ExternalMCPServer) error
	GetExternalMCPServer(ctx context.Context, scope AuthScope, name string) (ExternalMCPServer, error)
	ListAllExternalMCPServers(ctx context.Context) ([]ExternalMCPServer, error)
	DeleteExternalMCPServer(ctx context.Context, scope AuthScope, name string) error
}

// BrainStore provides transparent, tenant- and visibility-enforced Markdown+Git knowledge storage under brain/.
type BrainStore interface {
	WriteDoc(ctx context.Context, scope AuthScope, doc BrainDoc) (BrainDoc, error)
	ReadDoc(ctx context.Context, scope AuthScope, relPath string, vis Visibility) (BrainDoc, error)
	ListDocs(ctx context.Context, scope AuthScope, spaceID string, vis Visibility) ([]BrainDoc, error)
	SearchDocs(ctx context.Context, scope AuthScope, spaceID, query string, vis Visibility, limit int) ([]BrainSearchHit, error)
	DeleteDoc(ctx context.Context, scope AuthScope, relPath string) error
}

// SecretStore manages space-scoped AEAD-encrypted secrets without exposing plaintext to prompts/logs.
type SecretStore interface {
	PutSecret(ctx context.Context, scope AuthScope, spaceID, name, description string, plaintext []byte) error
	ListSecrets(ctx context.Context, scope AuthScope, spaceID string) ([]SecretMetadata, error)
	DeleteSecret(ctx context.Context, scope AuthScope, spaceID, name string) error
	ResolveSecret(ctx context.Context, scope AuthScope, spaceID, name string) ([]byte, error)
}

// MergeQueueRepo persists the serialized per-(tenant, repo, target_branch) FIFO merge queue.
type MergeQueueRepo interface {
	// EnqueueOrAcquire atomically acquires the active merge lease for (repo, branch) if free,
	// or enqueues the entry in FIFO order and returns (acquired, queuePosition, entry, err).
	EnqueueOrAcquire(ctx context.Context, scope AuthScope, entry MergeQueueEntry) (bool, int, MergeQueueEntry, error)
	// GetActiveByMatter returns the currently active (or queued) merge entry for matterID if any.
	GetActiveByMatter(ctx context.Context, scope AuthScope, matterID string) (MergeQueueEntry, bool, error)
	// UpdateHeadSHA records the verified rebased HEAD SHA on an active merge entry.
	UpdateHeadSHA(ctx context.Context, scope AuthScope, id, headSHA string, updatedAt time.Time) error
	// ReleaseAndPromote marks the active merge entry for (repo, branch, matterID) as finalState (done|canceled)
	// and atomically promotes the oldest queued waiter to active, returning it if one exists.
	ReleaseAndPromote(ctx context.Context, scope AuthScope, repoDir, targetBranch, matterID string, finalState MergeQueueState, updatedAt time.Time) (*MergeQueueEntry, error)
}
