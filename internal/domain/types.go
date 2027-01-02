package domain

import (
	"crypto/rand"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
)

var (
	entropyMu sync.Mutex
	entropy   = ulid.Monotonic(rand.Reader, 0)
)

// NewID generates a time-ordered ULID string with an entity prefix (e.g., "agt_...").
func NewID(prefix string) string {
	entropyMu.Lock()
	defer entropyMu.Unlock()
	id := ulid.MustNew(ulid.Timestamp(time.Now().UTC()), entropy)
	if prefix == "" {
		return id.String()
	}
	return prefix + "_" + id.String()
}

type (
	AgentID    string
	PersonaID  string
	NodeID     string
	WorkdirID  string
	ChatID     string
	ThreadID   string
	SessionID  string
	MissionID  string
	RevisionID string
	TaskID     string
	ApprovalID string
	TriggerID  string
	MessageID  string
	OutboxID   string
)

type HarnessKind string

const (
	HarnessCC    HarnessKind = "cc"
	HarnessCodex HarnessKind = "codex"
	HarnessAgy   HarnessKind = "agy"
	HarnessPi    HarnessKind = "pi"
	HarnessFake  HarnessKind = "fake"
)

type PermissionMode string

// The owner chooses among the first three. PermPlan is what Alex uses by itself
// where nothing may change: in groups, for planning, for a single question.
const (
	PermDefault PermissionMode = "default" // 询问
	PermAuto    PermissionMode = "auto"    // 自动
	PermBypass  PermissionMode = "bypass"  // 完全放开
	PermPlan    PermissionMode = "plan"
)

// NormalizePermissionMode maps camelCase/alias permission mode strings onto canonical values.
// What it does not know asks first.
func NormalizePermissionMode(raw PermissionMode) PermissionMode {
	switch strings.ToLower(strings.TrimSpace(string(raw))) {
	case "auto", "accept_edits", "acceptedits", "accept-edits", "auto_edit", "auto-edit", "edit":
		return PermAuto
	case "plan", "readonly", "read-only", "read_only":
		return PermPlan
	case "bypass", "bypasspermissions", "bypass_permissions", "bypass-permissions", "full_access", "full-access", "yolo", "full_auto", "full-auto", "danger-full-access":
		return PermBypass
	default:
		return PermDefault
	}
}

// Narrower is the one of two permissions that allows less.
func Narrower(a, b PermissionMode) PermissionMode {
	order := []PermissionMode{PermPlan, PermDefault, PermAuto, PermBypass}
	return order[min(slices.Index(order, NormalizePermissionMode(a)), slices.Index(order, NormalizePermissionMode(b)))]
}

type SessionStatus string

const (
	SessionStarting         SessionStatus = "starting"
	SessionRunning          SessionStatus = "running"
	SessionWaitingApproval  SessionStatus = "waiting_approval"
	SessionPausedQuota      SessionStatus = "paused_quota"
	SessionCompleted        SessionStatus = "completed"
	SessionFailed           SessionStatus = "failed"
	SessionInterrupted      SessionStatus = "interrupted"
	SessionOutcomeUnknown   SessionStatus = "outcome_unknown"
	SessionDetachedExternal SessionStatus = "detached_external"
)

// UnderWay tells whether a turn has yet to end.
func (s SessionStatus) UnderWay() bool {
	return s == SessionStarting || s == SessionRunning || s == SessionWaitingApproval
}

type SlotState string

const (
	SlotIdle            SlotState = "idle"
	SlotActive          SlotState = "active"
	SlotWaitingApproval SlotState = "waiting_approval"
	SlotQueued          SlotState = "queued"
	SlotReleased        SlotState = "released"
)

type MissionStatus string

const (
	MissionDraft     MissionStatus = "draft"
	MissionActive    MissionStatus = "active"
	MissionBlocked   MissionStatus = "blocked"
	MissionCompleted MissionStatus = "completed"
	MissionArchived  MissionStatus = "archived"
)

type TaskStatus string

const (
	TaskPending         TaskStatus = "pending"
	TaskInProgress      TaskStatus = "in_progress"
	TaskWaitingApproval TaskStatus = "waiting_approval"
	TaskDone            TaskStatus = "done"
	TaskFailed          TaskStatus = "failed"
	TaskBlocked         TaskStatus = "blocked"
)

type ApprovalKind string

const (
	ApprovalToolPerm     ApprovalKind = "tool_perm"
	ApprovalPlanConfirm  ApprovalKind = "plan_confirm"
	ApprovalSecretAccess ApprovalKind = "secret_access"
)

type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalDenied   ApprovalStatus = "denied"
	ApprovalExpired  ApprovalStatus = "expired"
)

type ErrorClass string

// Limited tells whether somebody else could go on where this account cannot.
func (c ErrorClass) Limited() bool {
	return c == ErrRateLimit || c == ErrQuotaExhaust || c == ErrNoCredit
}

// Elsewhere tells whether another executor could do what this one failed at. That is
// so for whatever is wrong with its account, its model or the way there, and not for
// what is wrong with the work or the device.
func (c ErrorClass) Elsewhere() bool {
	return c.Limited() || c == ErrAuthInvalid || c == ErrAPI5xx || c == ErrModel || c == ErrUnreachable
}

const (
	ErrNone          ErrorClass = "none"
	ErrRateLimit     ErrorClass = "rate_limit"
	ErrQuotaExhaust  ErrorClass = "quota_exhausted"
	ErrNoCredit      ErrorClass = "no_credit" // paid by use, and nothing is left. Waiting does not help
	ErrAuthInvalid   ErrorClass = "auth_invalid"
	ErrAPI5xx        ErrorClass = "api_5xx"
	ErrUnreachable   ErrorClass = "unreachable"       // the model did not answer, however often it was asked
	ErrModel         ErrorClass = "model_unavailable" // this account cannot use the model
	ErrImageTooLarge ErrorClass = "image_too_large"
	ErrTooLarge      ErrorClass = "request_too_large" // what the conversation holds is more than the model is sent at once. Asking again does not help
	ErrProtocol      ErrorClass = "protocol_error"
	ErrNotRun        ErrorClass = "not_run"    // the executor's program never got to run
	ErrNoWorkdir     ErrorClass = "no_workdir" // the directory it was to work in is not there
	ErrNotReady      ErrorClass = "not_ready"  // the device could not get things ready for it, and says why
	ErrTimeout       ErrorClass = "timeout"
	ErrPolicyBlocked ErrorClass = "policy_blocked"
)

type NodeStatus string

const (
	NodeOnline  NodeStatus = "online"
	NodeOffline NodeStatus = "offline"
)

const (
	IsolationL0 = "L0"
	IsolationL1 = "L1"
)

const (
	TrustDomainOwner = "owner"
)

// ExternalTrustDomain returns the immutable trust domain for an external chat.
func ExternalTrustDomain(chatID string) string {
	return "ext:" + strings.TrimSpace(chatID)
}

// IsExternalTrustDomain reports whether td belongs to an external (non-owner) trust domain.
func IsExternalTrustDomain(td string) bool {
	return strings.HasPrefix(strings.TrimSpace(td), "ext:")
}

const (
	VisibilityExternalSafe = 0
	VisibilityInternal     = 1
	VisibilityPrivate      = 2
)

// NormalizeVisibilityRank clamps unknown/invalid visibility ranks Fail-Closed to VisibilityPrivate.
func NormalizeVisibilityRank(rank int) int {
	switch rank {
	case VisibilityExternalSafe, VisibilityInternal, VisibilityPrivate:
		return rank
	default:
		return VisibilityPrivate
	}
}

const (
	HealthHealthy     = "healthy"
	HealthDegraded    = "degraded"
	HealthNeedsAuth   = "needs_auth"
	HealthRateLimited = "rate_limited"
	HealthUnavailable = "unavailable"
	HealthHalfOpen    = "half_open"
)

type VCSType string

const (
	VCSGit  VCSType = "git"
	VCSNone VCSType = "none"
)

type Agent struct {
	ID               AgentID
	Name             string
	SystemPrompt     string
	DefaultPersonaID PersonaID
	DefaultModel     string
	CreatedAt        time.Time
}

type Persona struct {
	ID                   PersonaID
	Name                 string
	StylePrompt          string
	ToolAllow            []string
	ResponseBudgetTokens int
	CreatedAt            time.Time
}

// Refusal tells the owner why a connection of a device was turned away.
type Refusal struct {
	Why      string
	Stranger bool // it came without the credentials of the device, which may be fine
}

type Node struct {
	ID              NodeID
	Name            string
	Labels          map[string]string
	Isolation       string // "L0" (default) | "L1" (isolated)
	Version         string // last reported by the device; empty when it runs a program that does not report one
	Commit          string
	AuthTokenHash   string `json:"-"` // credential verifier; never serialized to API/CLI output
	Status          NodeStatus
	Refused         *Refusal          `json:",omitempty"` // not stored
	Upgrade         *NodeUpgrade      `json:",omitempty"` // likewise
	InHub           bool              `json:",omitempty"` // runs inside the Hub's process; this and the next two while it is connected
	Restarts        bool              `json:",omitempty"` // its program can be restarted from the page
	Service         string            `json:",omitempty"` // what keeps its program running, see protocol.ServiceNone
	Doing           []NodeWork        `json:",omitempty"` // what it is at apart from turns
	Partial         bool              `json:",omitempty"` // its program is too old to tell all of that
	Follow          bool              `json:",omitempty"` // it takes each new release by itself once it is idle
	GivesWay        bool              `json:"-"`          // it waits to be upgraded or restarted, so others are chosen before it
	Ways            map[string]string `json:",omitempty"` // how the owner can connect to it, see protocol.WayOpen; likewise
	LastSeenAt      time.Time
	LastHubEventSeq int64
	Harnesses       []NodeHarness
	ActiveSlots     int
	SlotCap         int
	Load            float64       `json:",omitempty"` // of its processors, 1 is all of them; only where a device is chosen
	LastGiven       time.Time     `json:"-"`          // when it was last given a session; only where a device is chosen
	AutoSlotCap     int           `json:",omitempty"`
	SlotSource      string        `json:",omitempty"`
	Resources       NodeResources `json:",omitzero"`
	StartedAt       time.Time     `json:",omitzero"` // when the program there was, as it said when it came last; not stored here
	BootedAt        time.Time     `json:",omitzero"` // when the computer was, likewise
	CreatedAt       time.Time
}

// NodeWork is one kind of work that a device does aside from its turns.
type NodeWork struct {
	Kind   string    `json:"kind"`
	Name   string    `json:"name"`
	Detail string    `json:"detail,omitempty"`
	Holds  bool      `json:"holds,omitempty"` // it is waited for. Any other is cut off and done again
	Count  int       `json:"count"`
	Since  time.Time `json:"since"` // the one of them that began first
}

// How an upgrade started from the page is going. Cancelled means that the device
// still has the program it had. Waiting is one that begins when the device is idle.
const (
	UpgradeWaiting   = "waiting"
	UpgradeRunning   = "running"
	UpgradeDone      = "done"
	UpgradeFailed    = "failed"
	UpgradeTimeout   = "timeout"
	UpgradeCancelled = "cancelled"
)

// The steps in their order. Checking and replacing are one: the device does both
// on a single frame, and nothing can come between them.
const (
	UpgradeDownload  = "download"
	UpgradeSettle    = "settle" // what must not be cut off comes to its end
	UpgradeInstall   = "install"
	UpgradeRestart   = "restart"
	UpgradeReconnect = "reconnect"
)

type NodeUpgrade struct {
	State         string `json:"state"`
	Step          string `json:"step"`
	Reason        string `json:"reason,omitempty"` // a word the page has a sentence for
	Detail        string `json:"detail,omitempty"` // what the device said when it refused
	Version       string `json:"version"`          // the one it is to get
	Sent          int64  `json:"sent"`
	Size          int64  `json:"size"`
	Restart       bool   `json:"restart,omitempty"`    // the same program is only started again
	Interrupts    bool   `json:"interrupts,omitempty"` // he agreed to have the turns there cut off by it
	Auto          bool   `json:"auto,omitempty"`       // the device follows each release, nobody asked for this one
	Left          int    `json:"left,omitempty"`       // while it waits: what has to end first
	Asks          bool   `json:"asks,omitempty"`       // while it waits: one of these waits for his approval
	ElapsedMillis int64  `json:"elapsed_ms"`           // by the Hub's clock, up to the end if it has ended
}

type ModelOption struct {
	ID               string   `json:"id"`
	Label            string   `json:"label"`
	Description      string   `json:"description,omitempty"`
	IsDefault        bool     `json:"is_default,omitempty"`
	DefaultEffort    string   `json:"default_effort,omitempty"`
	SupportedEfforts []string `json:"supported_efforts"` // null if unknown, empty if it has no choice of them
}

type HarnessCatalog struct {
	DefaultModel     string        `json:"default_model,omitempty"`
	DefaultEffort    string        `json:"default_effort,omitempty"`
	SupportedEfforts []string      `json:"supported_efforts,omitempty"`
	Models           []ModelOption `json:"models,omitempty"`
	Source           string        `json:"source,omitempty"`
	UpdatedAt        string        `json:"updated_at,omitempty"`
}

type RuntimeConfig struct {
	DefaultNode       string `json:"default_node,omitempty"`
	DefaultHarness    string `json:"default_harness,omitempty"`
	DefaultModel      string `json:"default_model,omitempty"`
	DefaultEffort     string `json:"default_effort,omitempty"`
	DefaultPermission string `json:"default_permission,omitempty"`
	PublicHubURL      string `json:"public_hub_url,omitempty"`
	Language          string `json:"language,omitempty"` // "en", or empty for Chinese
}

// PairingTokenRecord stores hashed one-time pairing and optional read-only bootstrap tokens.
type PairingTokenRecord struct {
	TokenHash          string
	BootstrapTokenHash string
	NodeName           string
	NodeIDHint         string
	Replaces           NodeID // the known device whose place the owner gave to this one
	ExpiresAt          time.Time
	ConsumedAt         time.Time
	ConsumedNodeID     string
	CreatedAt          time.Time
}

// BootstrapTarget describes a verified local release binary served during node pairing.
type BootstrapTarget struct {
	GOOS      string `json:"goos"`
	GOARCH    string `json:"goarch"`
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

type ModelCandidate struct {
	InheritedNodeIDs []NodeID    `json:"inherited_node_ids,omitempty"` // resolved scope, never written back
	Follow           string      `json:"follow,omitempty"`             // default or executor; empty keeps the original choice
	Listed           bool        `json:"listed,omitempty"`             // picked from a device catalog, not a custom ID
	Harness          HarnessKind `json:"harness"`
	Model            string      `json:"model,omitempty"`
	Effort           string      `json:"effort,omitempty"`
	AllowedNodeIDs   []NodeID    `json:"allowed_node_ids,omitempty"`
}

type ModelTier struct {
	// If a purpose-specific tier is also the default, changing the daily
	// model must leave that purpose (especially independent review) alone.
	Daily      *ModelCandidate `json:"daily,omitempty"`
	References bool            `json:"references,omitempty"`
	// Shared settings live once, on workhorse, even if another tier is the default.
	ExecutorModels map[HarnessKind]string `json:"executor_models,omitempty"`
	DeskTier       string                 `json:"desk_tier,omitempty"`
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	Description    string                 `json:"description"`
	IsDefault      bool                   `json:"is_default"`
	Candidates     []ModelCandidate       `json:"candidates"`
}

type HarnessHealth struct {
	State      string     `json:"state"` // "healthy" | "rate_limited" | "unavailable" | "half_open"
	Note       string     `json:"note,omitempty"`
	CooldownAt *time.Time `json:"cooldown_at,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type HarnessUsage struct {
	Harness      HarnessKind `json:"harness"`
	Runs         int64       `json:"runs"`
	InputTokens  int64       `json:"input_tokens"`
	CachedTokens int64       `json:"cached_tokens"`
	OutputTokens int64       `json:"output_tokens"`
	CostUSD      float64     `json:"cost_usd"`
	CostReports  int64       `json:"cost_reports"`
}

type NodeHarness struct {
	NodeID       NodeID
	Harness      HarnessKind
	Version      string
	Capabilities map[string]any
	Catalog      *HarnessCatalog `json:"-"` // the models in Capabilities, of a device read from the database; shared, so read only
	Status       string
	Health       *HarnessHealth
}

type Workdir struct {
	ID        WorkdirID
	NodeID    NodeID
	AbsPath   string
	GitRoot   string
	VCSType   VCSType
	Label     string
	CreatedAt time.Time
}

type Chat struct {
	ID             ChatID
	Channel        string
	ExternalChatID string
	AgentID        AgentID
	PersonaID      PersonaID
	ActiveThreadID ThreadID
	TrustDomain    string   // "owner" | "ext:<chat_id>" (immutable once ext:*)
	PersonaTools   []string // optional strict tool ceiling for external chats
	CreatedAt      time.Time
}

type KnowledgeItem struct {
	ID             string    `json:"id"`
	AgentID        AgentID   `json:"agent_id"`
	Title          string    `json:"title"`
	Content        string    `json:"content"`
	VisibilityRank int       `json:"visibility_rank"` // 0=external_safe | 1=internal | 2=private
	TrustOrigin    string    `json:"trust_origin"`    // "owner" | "external"
	SourceRef      string    `json:"source_ref,omitempty"`
	Status         string    `json:"status"` // "active" | "archived"
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type Asset struct {
	ID             string    `json:"id"`
	SessionID      SessionID `json:"session_id,omitempty"`
	NodeID         NodeID    `json:"node_id,omitempty"`
	Name           string    `json:"name"`
	ContentType    string    `json:"content_type"`
	SizeBytes      int64     `json:"size_bytes"`
	SHA256         string    `json:"sha256"`
	VisibilityRank int       `json:"visibility_rank"` // 0=external_safe | 1=internal | 2=private
	StoragePath    string    `json:"-"`
	CreatedAt      time.Time `json:"created_at"`
}

type Thread struct {
	ID           ThreadID
	ChatID       ChatID
	AgentID      AgentID
	PersonaID    PersonaID
	MissionID    MissionID
	TargetNodeID NodeID
	WorkdirID    WorkdirID
	Title        string
	Status       string
	SlotState    SlotState
	QueueRank    int
	CreatedAt    time.Time
	UpdatedAt    time.Time
	Unread       bool // Alex said something here by itself that the owner has not seen
}

type Session struct {
	FollowsDefault       bool `json:"FollowsDefault,omitempty"` // filled for the conversation view
	ID                   SessionID
	ThreadID             ThreadID
	NodeID               NodeID
	Harness              HarnessKind
	Model                string
	Effort               string
	Tier                 string
	HandoffFromSessionID SessionID
	PermissionMode       PermissionMode
	CWD                  string
	WorktreePath         string
	ScopeRoots           []string
	Status               SessionStatus
	CLISessionRef        string
	CLIResumeCmd         string
	PrefixHash           string
	ToolsHash            string
	Ledger               WorkingStateLedger
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// MessageAttachment describes an immutable Asset attached to a chat message.
type MessageAttachment struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	URL         string `json:"url"`
}

// Compaction contains only what the executor reported at a successful boundary.
// A missing count differs from an explicit zero.
type Compaction struct {
	PreTokens  *int64 `json:"pre_tokens,omitempty"`
	PostTokens *int64 `json:"post_tokens,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

type Message struct {
	HasCompaction bool        `json:"HasCompaction,omitempty"`
	Compaction    *Compaction `json:"-"` // only on the owner's full timeline row
	ID            MessageID
	ChatID        ChatID
	ThreadID      ThreadID
	SessionID     SessionID
	SenderType    string // "user", "assistant", "system"
	SenderID      string
	Direction     string // "inbound", "outbound", "internal"
	Content       string
	Attachments   []MessageAttachment
	ExternalMsgID string
	Recalled      bool
	Truncated     bool
	Unfinished    bool // the turn ended before the executor had said all of it
	TranscriptRef string
	TokenEstimate int
	CreatedAt     time.Time
}

type Mission struct {
	ID                MissionID
	AgentID           AgentID
	Title             string
	Status            MissionStatus
	CurrentRevisionNo int
	CurrentRevisionID RevisionID
	Ledger            WorkingStateLedger
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

type MissionRevision struct {
	ID          RevisionID
	MissionID   MissionID
	RevisionNo  int
	Goal        string
	Constraints []string
	Milestones  []string
	AuthorID    string
	Reason      string
	CreatedAt   time.Time
}

type Task struct {
	ID                 TaskID
	MissionID          MissionID
	ParentTaskID       TaskID
	ThreadID           ThreadID
	Title              string
	AcceptanceCriteria string
	Status             TaskStatus
	OwnerNodeID        NodeID
	ReportSummary      string
	TranscriptRef      string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

type Approval struct {
	ID         ApprovalID
	SessionID  SessionID
	ThreadID   ThreadID
	NodeID     NodeID
	Kind       ApprovalKind
	Payload    string
	Status     ApprovalStatus
	Resolver   string
	ExpiresAt  time.Time
	CreatedAt  time.Time
	ResolvedAt *time.Time
	Heard      bool `json:"-"` // the device has confirmed the answer
}

// StepScope identifies a branch within a turn. Its first step (ID == Agent)
// carries the lifecycle. Ordinary steps repeat the parent and label so a
// partial window can still group them. An empty Agent means the main thread.
type StepScope struct {
	Agent      string `json:"agent,omitempty"`
	Parent     string `json:"parent,omitempty"`
	Name       string `json:"name,omitempty"`
	Task       string `json:"task,omitempty"`
	Background bool   `json:"background,omitempty"`
	Calls      int64  `json:"calls,omitempty"` // workflow agents can report a count without individual calls
}

// ToolRun persists a bounded, redacted execution trace entry for command, file,
// MCP, search, or reasoning steps within a session turn.
type ToolRun struct {
	Scope          StepScope  `json:"scope,omitzero"`
	ProgressBefore string     `json:"progress_before,omitempty"` // public assistant text preceding this action
	LegacyProgress bool       `json:"-"`                         // historical row created before progress capture
	ID             string     `json:"id"`
	SessionID      SessionID  `json:"session_id"`
	ThreadID       ThreadID   `json:"thread_id"`
	MessageID      MessageID  `json:"message_id,omitempty"`
	InputID        MessageID  `json:"-"`    // the sentence it was done for, as far as a ThreadWindow knows
	Kind           string     `json:"kind"` // "command" | "file" | "mcp" | "search" | "thinking"
	Tool           string     `json:"tool"`
	Target         string     `json:"target,omitempty"`
	InputPreview   string     `json:"input_preview,omitempty"`
	OutputPreview  string     `json:"output_preview,omitempty"`
	Status         string     `json:"status"` // "running" | "ok" | "error" | "denied" by the owner | "refused" by a rule, unasked | "blocked" by the auto tier | "pending"
	DurationMS     int64      `json:"duration_ms,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	Pictures       []Picture  `json:"pictures,omitempty"` // what it looked at, kept on the device
}

// Picture is one that a step looked at, as it was then. The device keeps it.
type Picture struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"` // of the file, if it was one
}

type Trigger struct {
	ID              TriggerID  `json:"id"`
	AgentID         AgentID    `json:"agent_id"`
	MissionID       MissionID  `json:"mission_id,omitempty"`
	Name            string     `json:"name"`
	Kind            string     `json:"kind"` // "cron", "once", "event", "interval"
	ScheduleExpr    string     `json:"schedule_expr"`
	EventTopic      string     `json:"event_topic,omitempty"`
	Prompt          string     `json:"prompt"`
	Tier            string     `json:"tier,omitempty"`
	TargetNode      string     `json:"target_node,omitempty"`
	Mode            string     `json:"mode,omitempty"` // "new_session" | "enqueue"
	CoalesceKey     string     `json:"coalesce_key,omitempty"`
	ProjectID       string     `json:"project_id,omitempty"` // where it works, if it matters
	Report          string     `json:"report,omitempty"`     // where its answer goes: "web" (or empty) | "feishu" | ReportBack
	Enabled         bool       `json:"enabled"`
	PausedByRestore bool       `json:"paused_by_restore"`
	LastError       string     `json:"last_error,omitempty"`
	RunCount        int        `json:"run_count"`
	CoalescedCount  int        `json:"coalesced_count"`
	NextRunAt       time.Time  `json:"next_run_at"`
	LastRunAt       *time.Time `json:"last_run_at,omitempty"`

	Action   string    `json:"action,omitempty"`    // Remind, or empty to have the prompt carried out
	NewsOnly bool      `json:"news_only,omitempty"` // it reports back only if there is something to tell
	AskedIn  MessageID `json:"asked_in,omitempty"`  // the sentence in which the owner asked for it, if he did not set it up on the page
	Said     string    `json:"said,omitempty"`      // that sentence
	Thread   ThreadID  `json:"thread_id,omitempty"` // and where he said it

	State TriggerState `json:"-"`
}

const (
	Remind     = "remind" // tells the owner the prompt, no executor takes part
	NothingNew = "没有新情况"  // the exact reply requested of a news-only schedule
	ReportBack = "back"   // to the conversation in which the owner asked for it
)

// QuietResult follows the same rule for the home page and the original conversation.
func (tr Trigger) QuietResult(text string) bool {
	return tr.NewsOnly && strings.Trim(strings.TrimSpace(text), " 。.\n") == NothingNew
}

// TriggerState is what Alex keeps about a scheduled task between its runs. It
// marks a point in time by the row of the message the last run began with, which
// no clock can move.
type TriggerState struct {
	Counted int64 `json:"counted,omitempty"` // failures up to here are over and done with
	Anew    int64 `json:"anew,omitempty"`    // conversations from before are not gone on with
	Told    int64 `json:"told,omitempty"`    // answers from before do not go to Feishu

	Waits   string        `json:"waits,omitempty"`   // why it has not begun yet although it is time
	Skipped int           `json:"skipped,omitempty"` // times in a row that it was due while a run was in its way
	Held    time.Time     `json:"held,omitzero"`     // since when another task has been in its way
	Fault   *TriggerFault `json:"fault,omitempty"`

	Retry TriggerRetry  `json:"retry,omitzero"`
	Left  TriggerTraces `json:"left,omitzero"`

	Permission PermissionMode `json:"permission,omitempty"` // what the turn could do in which the owner asked for it
	Unproved   bool           `json:"unproved,omitempty"`   // or nobody can tell whether a model had a hand in it
}

// TriggerRetry is what was settled about trying one run again. A reminder whose run met
// a limit is on again for that run and nothing else. Once that is over it stays so,
// whatever becomes of the conversation.
type TriggerRetry struct {
	Run  MessageID `json:"run,omitempty"` // the message it began with
	Over bool      `json:"over,omitempty"`
}

// TriggerTraces is what a run puts into a conversation until it is on record there. If
// it does not get that far, this is taken out again, and nothing else is.
type TriggerTraces struct {
	Thread  ThreadID  `json:"thread"`
	New     bool      `json:"new,omitempty"`
	Session SessionID `json:"session"` // if it does not go on in the last one
	Message MessageID `json:"message"`
}

// TriggerFault is a time a task came due for and did not run. There is no
// conversation that says so. It lasts until the task runs or is changed; that a
// task was stopped lasts until it is turned on again.
type TriggerFault struct {
	Kind  string    `json:"kind"`  // "missed": nothing could take it for a day; "refused": it cannot run like this; "stopped": it failed too often
	Why   string    `json:"why"`   // in words
	First time.Time `json:"first"` // the first such time of several in a row
	At    time.Time `json:"at"`    // when Alex gave up on the last one
	Times int       `json:"times"`
	Ran   bool      `json:"ran,omitempty"` // it did run, and a conversation says how that went
}

// FeishuConfig configures the Feishu IM Connector.
type FeishuConfig struct {
	Enabled           bool               `json:"enabled"`
	Mode              string             `json:"mode"`            // "ws" (default) | "lark_cli" | "http"
	Brand             string             `json:"brand,omitempty"` // "feishu" | "lark"
	DisplayName       string             `json:"display_name,omitempty"`
	AppID             string             `json:"app_id,omitempty"`
	OwnerOpenID       string             `json:"owner_open_id,omitempty"`
	BaseURL           string             `json:"base_url,omitempty"`
	BotOpenID         string             `json:"bot_open_id,omitempty"`
	ContextWindow     int                `json:"context_window,omitempty"`
	DefaultTier       string             `json:"default_tier,omitempty"`
	AllowedChatIDs    []string           `json:"allowed_chat_ids,omitempty"`
	ShowProcess       *bool              `json:"show_process,omitempty"`
	PrivateNotices    *bool              `json:"private_notices,omitempty"` // nil means on
	NoticePreferences *NoticePreferences `json:"notice_preferences,omitempty"`
	VerificationTok   string             `json:"-"`
	HasAppSecret      bool               `json:"has_app_secret,omitempty"`
}

// ShowProcessEnabled reports whether Feishu renders streaming process TurnCards (defaults to false).
func (c FeishuConfig) ShowProcessEnabled() bool {
	return c.ShowProcess != nil && *c.ShowProcess
}

// PrivateNoticesOn reports whether the owner wants a private card when something needs them.
func (c FeishuConfig) PrivateNoticesOn() bool {
	return c.PrivateNotices == nil || *c.PrivateNotices
}

type OutboxEntry struct {
	ID             OutboxID
	Channel        string
	ChatID         ChatID
	ThreadID       ThreadID
	IdempotencyKey string
	PayloadJSON    string
	Status         string // "pending", "sent", "failed", "needs_review", "canceled"
	RetryCount     int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// UsageEvent is one report of an executor, in its own way of counting. What a turn
// added to its conversation is store.TurnUsage.
type UsageEvent struct {
	ID                string
	SessionID         SessionID
	ThreadID          ThreadID
	MissionID         MissionID
	NodeID            NodeID
	Harness           HarnessKind
	Model             string
	InputTokens       int64
	CachedInputTokens int64
	CacheWriteTokens  int64
	OutputTokens      int64
	CostUSD           float64
	CostReported      bool   // an explicit zero is a price, too
	CostScope         string // opaque identity of a cumulative counter within this session
	PrefixReused      bool
	ContextTokens     int64 // all that went into the last request, 0 if not known
	ContextWindow     int64 // the most it can take, 0 if not known
	CommandID         string
	CreatedAt         time.Time
}

type SecretEntry struct {
	Name       string
	Scope      string
	Ciphertext []byte
	Nonce      []byte
	UpdatedAt  time.Time
}

// PrefixSnapshot locks the static system prompt and sorted MCP tools manifest hash
// within a session so prompt caches remain byte-identical across turns.
type PrefixSnapshot struct {
	SessionID  SessionID `json:"session_id"`
	SystemText string    `json:"system_text"`
	ToolsHash  string    `json:"tools_hash"`
	PrefixHash string    `json:"prefix_hash"`
}
