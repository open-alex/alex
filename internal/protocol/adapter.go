package protocol

import (
	"context"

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
}

type AdapterStartRequest struct {
	OneShot        bool // answers once from the prompt alone: no tools, nothing kept
	ChatNetwork    bool
	Grant          *WorkspaceGrant
	SessionID      domain.SessionID
	Harness        domain.HarnessKind
	Model          string
	Effort         string
	PermissionMode domain.PermissionMode
	CWD            string
	ScopeRoots     []string
	ResumeRef      string
	PrefixBlock    string
	LedgerBlock    string
	UserPrompt     string
	Attachments    []StagedAttachment
	MCPSocketPath  string
	CleanEnv       []string
}

type AdapterEvent struct {
	SessionID      domain.SessionID
	Kind           string // "started", "delta", "message", "tool_started", "tool_completed", "activity", "approval", "usage", "compacted", "completed", "error"
	Text           string
	Part           string // which of its answers a "delta" belongs to; another one begins a new paragraph
	GoesOn         bool   // a "message" that is not the last: the owner cut in
	Unfinished     bool   // such a "message" stops halfway
	LastAnswer     int    // how much of a "message", from its end, is the last of several answers
	CLISessionID   string
	CLIResumeCmd   string
	ToolCallID     string
	ToolKind       string // "command", "file", "mcp", "search", "thinking"
	ToolName       string
	ToolTarget     string
	ToolInput      string
	ToolOutput     string
	ToolStatus     string // "running", "ok", "error", "denied"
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
	ContextTokens  int64 // what the last call of the model was given to read; the others are sums
	ContextWindow  int64 // the most this model takes, 0 if it does not say
	CostUSD        float64
	PrefixReused   bool
	ErrorClass     domain.ErrorClass
	ErrorMessage   string
	Cut            []CutShort // what ran in the background when the turn was stopped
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
	Steer(ctx context.Context, sessionID domain.SessionID, prompt string) error
	Interrupt(ctx context.Context, sessionID domain.SessionID) error
	ResolveApproval(ctx context.Context, sessionID domain.SessionID, approvalID domain.ApprovalID, approved bool) error
	Events() <-chan AdapterEvent
	Close(ctx context.Context) error
}
