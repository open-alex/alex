package domain

import (
	"strings"
	"time"
	"uuid"
)

// DefaultRunStallTimeout is the maximum quiet period before requesting a decision.
const DefaultRunStallTimeout = 15 * time.Minute

const (
	// DefaultTenantID is used in single-tenant mode while keeping multi-tenant schema intact.
	DefaultTenantID = "default"
	// DefaultOwnerUserID is the initial owner user ID in single-tenant mode.
	DefaultOwnerUserID = "owner"
	// DefaultSpaceID is the legacy fallback isolation space ID kept for compatibility when
	// callers omit space_id outside a Space lookup (upgraded instances keep personal as default).
	DefaultSpaceID = "personal"
	// SeedDefaultSpaceID is the neutral default space ID seeded on brand-new installations.
	SeedDefaultSpaceID = "default"
	// SharedSpaceID holds cross-space reusable skills and shared knowledge docs.
	SharedSpaceID = "shared"
)

// NewID generates a time-ordered RFC 9562 UUIDv7 string for B-tree index locality.
func NewID() string {
	return uuid.NewV7().String()
}

// AuthScope carries tenant and user context through every repository and engine call.
type AuthScope struct {
	TenantID string
	UserID   string
}

// DefaultAuthScope returns the single-tenant owner scope.
func DefaultAuthScope() AuthScope {
	return AuthScope{
		TenantID: DefaultTenantID,
		UserID:   DefaultOwnerUserID,
	}
}

// Visibility controls physical access boundaries across MCP and memory queries.
type Visibility string

// Visibility levels enforced across MCP and memory queries.
const (
	VisibilityPrivate      Visibility = "private"
	VisibilitySpace        Visibility = "space"
	VisibilityExternalSafe Visibility = "external_safe"
)

// AllowedVisibilities returns the hierarchical set of visibility tiers visible to caller.
func AllowedVisibilities(caller Visibility) []Visibility {
	switch caller {
	case VisibilityPrivate:
		return []Visibility{VisibilityPrivate, VisibilitySpace, VisibilityExternalSafe}
	case VisibilitySpace:
		return []Visibility{VisibilitySpace, VisibilityExternalSafe}
	case VisibilityExternalSafe:
		return []Visibility{VisibilityExternalSafe}
	default:
		return nil
	}
}

// VisibilityAllows reports whether a caller with ceiling visibility caller may read or emit target.
func VisibilityAllows(caller, target Visibility) bool {
	switch caller {
	case VisibilityPrivate:
		return target == VisibilityPrivate || target == VisibilitySpace || target == VisibilityExternalSafe
	case VisibilitySpace:
		return target == VisibilitySpace || target == VisibilityExternalSafe
	case VisibilityExternalSafe:
		return target == VisibilityExternalSafe
	default:
		return false
	}
}

// IdentityMode distinguishes bot actions from owner-delegated self-account signals.
type IdentityMode string

// IdentityMode values classify event and channel actors.
const (
	IdentitySystem IdentityMode = "system"
	IdentityOwner  IdentityMode = "owner"
	IdentityBot    IdentityMode = "bot"
	IdentitySelf   IdentityMode = "self"
)

// Space is a generic logical isolation boundary without fixed business semantics.
type Space struct {
	ID               string
	TenantID         string
	OwnerUserID      string
	Name             string
	Description      string
	Tone             string
	IsDefault        bool
	NodePolicyMode   NodePolicyMode
	LockNodeBoundary bool
	DefaultNodeID    string
	DefaultRequires  map[string]string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// Project is an optional long-horizon container (OKR / initiative) inside a Space that aggregates
// Matters, links Space-scoped Repositories (M:N), and participates in Node policy inheritance.
type Project struct {
	ID              string
	TenantID        string
	SpaceID         string
	OwnerUserID     string
	Slug            string
	Title           string
	Description     string
	BrainPath       string
	Status          ProjectStatus
	NodePolicyMode  NodePolicyMode
	DefaultRequires map[string]string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// MatterKind classifies a human work unit.
type MatterKind string

// MatterKind values classify work units (open-ended; defaults to general).
const (
	MatterKindGeneral  MatterKind = "general"
	MatterKindTodo     MatterKind = "todo"
	MatterKindCoding   MatterKind = "coding"
	MatterKindDesign   MatterKind = "design"
	MatterKindIncident MatterKind = "incident"
)

// MatterMode distinguishes autonomous execution from interactive Design Mode.
type MatterMode string

// MatterMode values control execution vs interactive alignment.
const (
	MatterModeAuto   MatterMode = "auto"
	MatterModeDesign MatterMode = "design"
)

// Directive is a user-pinned requirement or constraint that must never be dropped on handoff.
type Directive struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	SourceRef string `json:"source_ref,omitempty"`
	Pinned    bool   `json:"pinned"`
}

// Pitfall records a failed attempt or dead end so subsequent harnesses avoid repeating it.
type Pitfall struct {
	Tried         string `json:"tried"`
	FailedBecause string `json:"failed_because"`
	DoNotRepeat   string `json:"do_not_repeat"`
}

// ProgressFacts captures deterministic, code-extracted execution state.
type ProgressFacts struct {
	Completed    []string `json:"completed,omitempty"`
	Remaining    []string `json:"remaining,omitempty"`
	ChangedFiles []string `json:"changed_files,omitempty"`
	TestStatus   string   `json:"test_status,omitempty"`
	Artifacts    []string `json:"artifacts,omitempty"`
}

// ContextPack is the harness-agnostic structured handoff document for a Matter.
type ContextPack struct {
	Version            int           `json:"version"`
	Intent             string        `json:"intent"`
	Background         string        `json:"background,omitempty"`
	AcceptanceCriteria []string      `json:"acceptance_criteria,omitempty"`
	NonGoals           []string      `json:"non_goals,omitempty"`
	Directives         []Directive   `json:"directives,omitempty"`
	Pitfalls           []Pitfall     `json:"pitfalls,omitempty"`
	Progress           ProgressFacts `json:"progress"`
	Pointers           []string      `json:"pointers,omitempty"`
}

// Matter is the unified human-facing work unit (from a lightweight todo to multi-stage delivery).
type Matter struct {
	ID                     string
	TenantID               string
	SpaceID                string
	ProjectID              string
	ParentMatterID         string
	RootMatterID           string
	ThreadID               string
	OriginThreadID         string
	OriginTurnID           string
	OwnerUserID            string
	Kind                   MatterKind
	Mode                   MatterMode
	State                  MatterState
	Title                  string
	SourceChannel          string
	SourceActor            string
	SourceRef              string
	DedupKey               string
	ContextPack            ContextPack
	VisibilityCeiling      Visibility
	Audience               Audience
	ReadOnlyLocked         bool
	AllowedToolsRestricted bool
	AllowedTools           []string
	MaxBudgetUSD           float64
	SpentUSD               float64
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

// NodeSelector expresses K8s-lite hard label requirements and soft scheduling preferences.
type NodeSelector struct {
	Requires map[string]string `json:"requires,omitempty"`
	Prefers  map[string]string `json:"prefers,omitempty"`
}

// Step represents one planned stage inside a Matter's DAG.
type Step struct {
	ID                string
	TenantID          string
	MatterID          string
	Name              string
	State             StepState
	CapabilityProfile string
	CapabilityID      string
	PreferTags        []string
	PreferredNodeID   string
	Model             string
	ReasoningEffort   string
	Prompt            string
	Workdir           string
	RepoDir           string
	BaseRef           string
	RepoIDs           []string
	RepoAccessMode    RepoAccessMode
	ReadOnly          bool
	FallbackHarnesses []string
	NodeSelector      NodeSelector
	DependsOn         []string
	MaxHandoffs       int
	HandoffCount      int
	MaxAutoFixRounds  int
	AutoFixCount      int
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// Run represents a single execution attempt of either a planned Matter Step or a conversational Thread Turn.
type Run struct {
	StopRequested     bool
	ID                string
	TenantID          string
	MatterID          string
	StepID            string
	ThreadID          string
	TurnID            string
	NodeID            string
	HarnessInstanceID string
	Model             string
	ReasoningEffort   string
	State             RunState
	ParkedSessionID   string
	Workdir           string
	RepoDir           string
	BaseRef           string
	WorktreePath      string
	LastCheckpointRef string
	ReadOnly          bool
	FallbackHarnesses []string
	LastAckedSeq      int64
	TraceID           string
	Prompt            string
	Attachments       []InputAttachment
	Summary           string
	ErrorCode         string
	ErrorMessage      string
	CacheReadTokens   *int64
	CacheWriteTokens  *int64
	ResumeRequested   *bool
	UsageBasis        string
	UsageBaseID       string
	CostSource        string
	WorktreeScope     string
	MaskFingerprint   string
	ToolProfile       string
	ColdRetry         bool
	ReportedInput     *int64
	ReportedOutput    *int64
	ReportedRead      *int64
	ReportedWrite     *int64
	ReportedCost      *float64
	SessionWorkspace  string
	TokensIn          int64
	TokensOut         int64
	CostUSD           float64
	StartedAt         *time.Time
	FinishedAt        *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// IsTurnRun reports whether this Run executes a conversational Thread Turn rather than a Matter DAG Step.
func (r Run) IsTurnRun() bool { return r.TurnID != "" }

// IsStepRun reports whether this Run executes a planned Matter DAG Step.
func (r Run) IsStepRun() bool { return r.StepID != "" }

// GateKind categorizes human-in-the-loop approval or confirmation gates.
type GateKind string

// GateKind values classify human approval and decision prompts.
const (
	GateKindMitigation        GateKind = "mitigation_approval"
	GateKindDesignConfirm     GateKind = "design_confirm"
	GateKindCodeMerge         GateKind = "code_merge"
	GateKindOutboundSend      GateKind = "outbound_send"
	GateKindSecretGrant       GateKind = "secret_grant"
	GateKindHighRiskTool      GateKind = "high_risk_tool"
	GateKindPermissionRequest GateKind = "permission_request"
	GateKindHumanQuestion     GateKind = "human_question"
	GateKindExternalInquiry   GateKind = "external_inquiry"
	GateKindBudgetCap         GateKind = "budget_cap"
)

// GatePriority controls presence-aware notification escalation.
type GatePriority string

// GatePriority values govern presence-aware escalation.
const (
	GatePriorityNormal GatePriority = "normal"
	GatePriorityUrgent GatePriority = "urgent"
)

// GateOption defines a single actionable choice shown in Web UI or IM cards.
type GateOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Style string `json:"style,omitempty"`
}

// Gate is the unified human decision inbox unit.
type Gate struct {
	ID             string
	TenantID       string
	SpaceID        string
	ThreadID       string
	MatterID       string
	StepID         string
	RunID          string
	OwnerUserID    string
	Kind           GateKind
	Priority       GatePriority
	State          GateState
	Title          string
	Summary        string
	EvidenceRefs   []string
	Options        []GateOption
	IdempotencyKey string
	ChosenOption   string
	DecisionNote   string
	ActorUserID    string
	DeferredUntil  *time.Time
	ExpiresAt      *time.Time
	ResolvedAt     *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// SharedScope defines whether a Node is personal or team-shared.
type SharedScope string

// SharedScope values distinguish personal and team-shared Nodes.
const (
	SharedScopePersonal SharedScope = "personal"
	SharedScopeTeam     SharedScope = "team"
)

// HarnessDescriptor advertises a Node's concrete harness vendor kind, models, and reasoning effort levels.
type HarnessDescriptor struct {
	ID               string   `json:"id"`
	Kind             string   `json:"kind"`
	DefaultModel     string   `json:"default_model,omitempty"`
	AvailableModels  []string `json:"available_models,omitempty"`
	SupportedEfforts []string `json:"supported_efforts,omitempty"`
	DefaultEffort    string   `json:"default_effort,omitempty"`
	ModelsProbed     bool     `json:"models_probed,omitempty"`
	ProbeSource      string   `json:"probe_source,omitempty"`
}

// ValidateModelName rejects empty-unsafe or CLI-flag-like model identifiers.
// Empty string is valid and denotes the harness default model.
func ValidateModelName(model string) error {
	if model == "" {
		return nil
	}
	if len(model) > 128 || model[0] == '-' {
		return ErrInvalidInput
	}
	for i := range len(model) {
		c := model[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		isSafeSym := c == '.' || c == '_' || c == '-' || c == ':' || c == '/' || c == '@'
		if !isAlpha && !isDigit && !isSafeSym {
			return ErrInvalidInput
		}
	}
	return nil
}

// ValidateReasoningEffort validates an optional reasoning/thinking effort level.
// Empty string is valid and denotes the harness default.
func ValidateReasoningEffort(effort string) error {
	switch effort {
	case "", "low", "medium", "high", "xhigh", "max":
		return nil
	default:
		return ErrInvalidInput
	}
}

// ModelHasEffortSuffix reports whether model already embeds a trailing reasoning-effort tier
// (e.g. "gemini-4-carbon-low", "claude-sonnet-5-5-high") so default effort fallbacks are not
// injected alongside a self-describing model identifier.
func ModelHasEffortSuffix(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	for _, suffix := range [5]string{"-low", "-medium", "-high", "-xhigh", "-max"} {
		if strings.HasSuffix(lower, suffix) && len(lower) > len(suffix) {
			return true
		}
	}
	return false
}

// Node represents a local or remote execution host connected via outbound WSS.
type Node struct {
	ID                 string
	TenantID           string
	OwnerUserID        string
	SharedScope        SharedScope
	Name               string
	State              NodeState
	Labels             map[string]string
	HarnessInstances   []string
	HarnessDescriptors []HarnessDescriptor
	CachedRepoKeys     []string
	CapacitySlots      int
	ActiveSlots        int
	CPUUsage           float64
	MemFreeBytes       int64
	MemTotalBytes      int64
	DiskFreeBytes      int64
	DiskTotalBytes     int64
	Hostname           string
	OSVersion          string
	Arch               string
	CPUCores           int
	NodeVersion        string
	NodeCommit         string
	Capabilities       []string
	ProtocolVersion    int
	LastHeartbeatAt    *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// HarnessHealth tracks circuit-breaker state for a (node_id, harness_instance_id) or quota pool.
type HarnessHealth struct {
	TenantID          string
	NodeID            string
	HarnessInstanceID string
	QuotaPool         string
	State             CircuitState
	CooldownUntil     *time.Time
	LastReason        string
	UpdatedAt         time.Time
}

// Event is an immutable normalized signal or internal state transition record.
type Event struct {
	ID          string
	TenantID    string
	SpaceID     string
	Visibility  Visibility
	Admission   EventAdmission
	Source      string
	Identity    IdentityMode
	Kind        string
	ActorUserID string
	ThreadID    string
	MatterID    string
	StepID      string
	RunID       string
	NodeID      string
	GateID      string
	TraceID     string
	DedupKey    string
	Summary     string
	PayloadJSON []byte
	OccurredAt  time.Time
}

// OutboxTask represents a transactional side effect queued for idempotent EffectWorker dispatch.
type OutboxTask struct {
	ID             string
	TenantID       string
	Topic          string
	State          OutboxState
	PayloadJSON    []byte
	IdempotencyKey string
	TraceID        string
	RunAt          time.Time
	LeasedUntil    *time.Time
	Attempts       int
	MaxAttempts    int
	LastError      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Timer is a persistent cancelable timer managed by the Reactor.
type Timer struct {
	ID          string
	TenantID    string
	Kind        string
	State       TimerState
	Key         string
	CancelOnKey string
	PayloadJSON []byte
	TraceID     string
	FireAt      time.Time
	LeasedUntil *time.Time
	Attempts    int
	MaxAttempts int
	LastError   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ExternalMCPServer persists one tenant-scoped upstream external MCP server registration.
// Upstream bearer tokens are never stored in SQLite; they live encrypted in Vault via BearerSecretRef.
type ExternalMCPServer struct {
	ID              string
	TenantID        string
	OwnerUserID     string
	Name            string
	PolicyKey       string
	URL             string
	Command         string
	Args            []string
	BearerSecretRef string
	ToolsSHA256     string
	ExternalSafe    bool
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// ApprovedSecretGrant persists one owner-approved one-time Vault secret injection grant for a Matter.
// Grants are created atomically with Gate resolution, reserved atomically before WebSocket dispatch,
// and consumed at-most-once on send (released only on pre-send abort or explicit Node rejection).
type ApprovedSecretGrant struct {
	ID              string
	TenantID        string
	ActorUserID     string
	MatterID        string
	SpaceID         string
	SecretName      string
	GrantedByGateID string
	ReservedByRunID string
	ConsumedByRunID string
	ConsumedAt      *time.Time
	CreatedAt       time.Time
}

// WorktreeLease tracks Node-side git worktree lifecycle for GC and dirty preservation.
type WorktreeLease struct {
	ID            string
	HubRef        string
	TenantID      string
	UserID        string
	RepoHash      string
	MatterID      string
	State         WorktreeState
	Path          string
	HeadRef       string
	CheckpointRef string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// RunMCPCapability binds an ephemeral per-run MCP access token to immutable provenance
// and isolation boundaries persisted alongside the hashed token record.
type RunMCPCapability struct {
	RunID                  string
	ThreadID               string
	TurnID                 string
	MatterID               string
	SpaceID                string
	MaskID                 string
	Visibility             Visibility
	AllowedToolsRestricted bool
	AllowedTools           []string
}

// AccessTokenRecord stores only the irreversible SHA-256 hash of an access token and,
// for per-run MCP tokens, its immutable execution capability snapshot.
type AccessTokenRecord struct {
	ID            string
	TenantID      string
	UserID        string
	Name          string
	TokenHash     string
	Scopes        []string
	RunCapability *RunMCPCapability
	ExpiresAt     *time.Time
	RevokedAt     *time.Time
	CreatedAt     time.Time
}

// SessionRecord stores only the SHA-256 hash of a browser session cookie.
type SessionRecord struct {
	ID            string
	TenantID      string
	UserID        string
	AccessTokenID string
	SessionHash   string
	CSRFToken     string
	UserAgent     string
	ClientIP      string
	ExpiresAt     time.Time
	RevokedAt     *time.Time
	CreatedAt     time.Time
}

// NodeCredential stores a per-node revocable Ed25519 public key or token hash.
type NodeCredential struct {
	ID        string
	TenantID  string
	NodeID    string
	PublicKey []byte
	TokenHash string
	RevokedAt *time.Time
	CreatedAt time.Time
}

// PairingToken is a single-use short-lived token used to enroll a Node.
type PairingToken struct {
	ID         string
	TenantID   string
	UserID     string
	TokenHash  string
	NodeName   string
	ExpiresAt  time.Time
	ConsumedAt *time.Time
	CreatedAt  time.Time
}

// BrainRelation records one typed directed edge declared in a Brain document's YAML frontmatter.
type BrainRelation struct {
	Type       string  `json:"type"`                 // belongs_to | depends_on | calls | documents | references
	Target     string  `json:"target"`               // canonical entity_id (e.g. project:alex, repo:shared-proto)
	Source     string  `json:"source,omitempty"`     // deterministic | inferred | manual
	Confidence float64 `json:"confidence,omitempty"` // 0..1 (primarily for inferred edges)
	Evidence   string  `json:"evidence,omitempty"`   // manifest path, ADR path, or table provenance
}

// BrainDoc is a transparent Markdown knowledge, ADR, postmortem, project note, or Skill stored under brain/.
type BrainDoc struct {
	Path       string
	SpaceID    string
	Category   string // knowledge | adrs | postmortems | projects | skills
	Slug       string
	Title      string
	Visibility Visibility
	EntityID   string
	EntityType string
	Revision   string
	Tags       []string
	Aliases    []string
	Relations  []BrainRelation
	Body       string
	UpdatedAt  time.Time
}

// BrainSearchHit represents a matched document snippet from brain/.
type BrainSearchHit struct {
	Path       string
	SpaceID    string
	Category   string
	Title      string
	Visibility Visibility
	Snippet    string
	Score      int
	UpdatedAt  time.Time
}

// SecretMetadata exposes non-sensitive Vault secret inventory without ever leaking plaintext.
type SecretMetadata struct {
	TenantID    string
	SpaceID     string
	Name        string
	Description string
	UpdatedAt   time.Time
}

// MergeQueueState represents the persistent lifecycle of a serialized (repo, target_branch) merge lease.
type MergeQueueState string

// MergeQueueState values govern persistent FIFO merge serialization.
const (
	MergeQueueStateQueued   MergeQueueState = "queued"
	MergeQueueStateActive   MergeQueueState = "active"
	MergeQueueStateDone     MergeQueueState = "done"
	MergeQueueStateCanceled MergeQueueState = "canceled"
)

// MergeQueueEntry represents one Matter's persistent position/lease in the per-(repo, branch) MergeQueue.
type MergeQueueEntry struct {
	ID             string
	TenantID       string
	RepoDir        string
	TargetBranch   string
	MatterID       string
	NodeID         string
	WorktreePath   string
	UpstreamIntent string
	State          MergeQueueState
	HeadSHA        string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// IsToolStartSummary reports whether a normalized tool_call event summary represents
// an in-flight start marker rather than a completed tool invocation.
func IsToolStartSummary(summary string) bool {
	lower := strings.ToLower(strings.TrimSpace(summary))
	return strings.Contains(lower, "[start]") ||
		strings.Contains(lower, "[active]") ||
		strings.Contains(lower, "[in_progress]") ||
		strings.Contains(lower, "[running]") ||
		strings.Contains(lower, "[pending]")
}
