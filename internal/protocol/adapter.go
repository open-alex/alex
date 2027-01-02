package protocol

import (
	"context"
	"math"

	"github.com/open-alex/alex/internal/domain"
)

// WorkspaceGrant is process-local. No Hub command can set this field.
type WorkspaceGrant struct {
	AcceptanceTests string              `json:"acceptance_tests,omitempty"`
	Verification    string              `json:"verification,omitempty"`
	TargetBranch    string              `json:"target_branch,omitempty"`
	StagingRoot     string              `json:"staging_root,omitempty"`
	Probes          map[string][]string `json:"probes,omitempty"`
	Checkout        string              `json:"checkout,omitempty"`
	Work            string              `json:"work_root"`
	Scratch         string              `json:"scratch_root"`
	ReadOnly        []string            `json:"read_only,omitempty"`
	ChatNetwork     bool                `json:"chat_network,omitempty"`
	Loopback        bool                `json:"loopback,omitempty"`

	// ClaudeUnrestricted is the owner's word that the directories above do not hold
	// Claude while it works for him. It then goes by the tier alone, as on a device
	// without a grant: it runs commands, searches the web and sees all that his account
	// does. Nobody else gets more by it.
	ClaudeUnrestricted bool `json:"claude_unrestricted,omitempty"`
	// FullAccess is his word that a turn in full access is held by nothing here either,
	// whoever carries it out for him. Without it the device refuses that tier.
	FullAccess bool `json:"full_access,omitempty"`

	GitConfig string `json:"-"` // says whose commits they are, written by the device for one session
}

// ClaudeEdits is the one directory in which Claude may change files under this
// grant, and empty if it may only read. Someone has to check what it changed.
func (g *WorkspaceGrant) ClaudeEdits() string {
	if g.Verification == "" {
		return ""
	}
	return g.Checkout
}

// OwnCopy is a copy of a repository that Alex has made for one conversation, by the
// records of the device: no path tells it by its looks.
type OwnCopy struct {
	Dir string
	Of  string // the owner's checkout, which is not to be written to from there

	Index string // of the copy alone, if it is known, though it is among what is Git's in Of
}

type AdapterStartRequest struct {
	OneShot        bool   // answers once from the prompt alone: no tools, nothing kept
	OnlyTool       string // the turn may use this tool of Alex and nothing else
	Desk           bool   // it also has the tools of the front desk
	ChatNetwork    bool
	Grant          *WorkspaceGrant
	Copy           *OwnCopy  // what the turn works in, if it is one
	Outsider       *Boundary // all that it may touch, where the turn is for somebody else
	SessionID      domain.SessionID
	Harness        domain.HarnessKind
	Model          string
	Effort         string
	PermissionMode domain.PermissionMode
	CWD            string
	ScopeRoots     []string
	ResumeRef      string
	Fork           *Fork // instead of ResumeRef, for a session that begins
	PrefixBlock    string
	LedgerBlock    string
	UserPrompt     string
	Attachments    []StagedAttachment
	ExtRevision    int
	MCPSocketPath  string
	BrowserDir     string          // where the device keeps its browser, "" if this turn gets none
	BrowserOf      domain.ThreadID // the conversation whose pages it sees there
	CleanEnv       []string
}

// TierUnreviewed is why a turn asks the owner although it was to go by itself:
// nothing answered for the reviewer of the program's auto mode.
const TierUnreviewed = "unreviewed"

// TierUnreported distinguishes a missing confirmation from an explicit
// report that only a device workspace grant applies.
const TierUnreported = "unreported"

// TierOff is why as well, where the settings of the program on the device
// forbid the tier. The files that do follow, one a line, if they were found.
const TierOff = "off"

type AdapterEvent struct {
	SessionID      domain.SessionID
	Kind           string // "started", "delta", "message", "tool_started", "tool_completed", "activity", "approval", "usage", "quota", "compacted", "completed", "error"
	Text           string
	Part           string // which of its answers a "delta" belongs to; another one begins a new paragraph
	GoesOn         bool   // a "message" that is not the last: the owner cut in
	Unfinished     bool   // such a "message" stops halfway
	Turn           string // of the "message" that ends a turn: where Fork.At can cut the session off after it
	LastAnswer     int    // how much of a "message", from its end, is the last of several answers
	CLISessionID   string
	CLIResumeCmd   string
	PermissionMode domain.PermissionMode // of "started": what the program says it works with, empty if it does not say
	PermissionWhy  string                // and why it is not the tier asked for, if the device knows
	Scope          domain.StepScope
	ToolCallID     string
	ToolKind       string // "command", "file", "mcp", "search", "thinking"
	ToolName       string
	ToolTarget     string
	ToolInput      string
	ToolOutput     string
	Pictures       []Picture // what the step looked at
	ToolStatus     string    // "running", "ok", "error", "denied" by the owner, "blocked" by the program itself in the auto tier, "outcome_unknown"
	DurationMS     int64
	ApprovalID     domain.ApprovalID
	ApprovalKind   domain.ApprovalKind
	ApprovalBody   string
	ApprovalMethod string
	Model          string
	InputTokens    int64
	CachedTokens   int64
	CacheWrite     int64
	OutputTokens   int64
	CostUSD        float64
	CostReported   bool  // distinguishes an explicitly reported zero from a missing price
	ContextTokens  int64 // of "usage": all that went into the last request, 0 if not known
	ContextWindow  int64 // of "usage": the most this model takes, 0 if not known
	Compaction     *domain.Compaction
	PrefixReused   bool
	ErrorClass     domain.ErrorClass
	ErrorMessage   string
	ResetsAt       int64  // when a used up quota is there again, Unix seconds. 0 if the executor did not say
	ResetsFor      string // the models that quota is for, if it is not for all of them
	Quota          []QuotaWindow
	Cut            []CutShort // what ran in the background when the turn was stopped
}

// UsageCost accepts only a finite, nonnegative JSON number. Native formats
// report zero directly. Older nodes always sent cost_usd, so a zero on the
// wire needs the additional cost_reported flag.
func UsageCost(value any, explicitZero bool) (float64, bool) {
	usd, ok := value.(float64)
	if !ok || usd < 0 || math.IsInf(usd, 0) || math.IsNaN(usd) {
		return 0, false
	}
	return usd, usd > 0 || explicitZero
}

// QuotaWindow is how far one quota of an account was used up when its executor last
// said so. It says what it wants to, and nothing here is worked out from other numbers.
type QuotaWindow struct {
	Name     string   `json:"name"`                // the executor's own word for it
	Minutes  int64    `json:"minutes,omitempty"`   // how long it runs
	For      string   `json:"for,omitempty"`       // the models it is for, if it is not for all of them
	Used     *float64 `json:"used,omitempty"`      // 0 to 1, nil if it did not say
	ResetsAt int64    `json:"resets_at,omitempty"` // Unix seconds
}

// CutShort is a command that went on by itself and ended with its turn.
type CutShort struct {
	What  string `json:"what"`
	RanMS int64  `json:"ran_ms,omitempty"`
	Last  string `json:"last,omitempty"` // the last line it wrote
}

// HarnessAdapter abstracts official CLI SDKs / app-server / stream-json protocols cleanly
// without re-implementing an agent loop in Go.
type HarnessAdapter interface {
	Kind() domain.HarnessKind
	StartOrResume(ctx context.Context, req AdapterStartRequest) error
	// Steer hands words and the files that came with them to the running turn. It
	// fails if the turn does not take in all of it.
	Steer(ctx context.Context, sessionID domain.SessionID, prompt string, files ...StagedAttachment) error
	Interrupt(ctx context.Context, sessionID domain.SessionID) error
	ResolveApproval(ctx context.Context, sessionID domain.SessionID, approvalID domain.ApprovalID, approved bool) error
	Events() <-chan AdapterEvent
	Close(ctx context.Context) error
}
