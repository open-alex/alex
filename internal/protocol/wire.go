package protocol

import (
	"encoding/json"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// MaskScope bounds native labels before journaling and again on receipt.
func MaskScope(s domain.StepScope) domain.StepScope {
	s.Agent, s.Parent = MaskText(s.Agent, 256), MaskText(s.Parent, 256)
	s.Name, s.Task = MaskText(s.Name, 256), MaskText(s.Task, 1024)
	return s
}

const (
	// MaxWSFrameBytes caps inbound Hub<->Node WebSocket frames (coder/websocket defaults to 32 KiB).
	MaxWSFrameBytes int64 = 16 << 20
	// MaxToolEventFieldBytes bounds node-side tool/activity text previews before journaling & WSS send.
	MaxToolEventFieldBytes = 16 * 1024
	// MaxApprovalFieldBytes bounds each field of an approval request. Whoever approves has to be able to read
	// all of it, so this is more than a model writes in one call.
	MaxApprovalFieldBytes = 256 * 1024
)

const (
	MethodNodeRegister       = "node.register"
	MethodNodeHeartbeat      = "node.heartbeat"
	MethodDispatchCommand    = "hub.dispatch_command"
	MethodSteerTurn          = "hub.steer_turn"
	MethodInterruptTurn      = "hub.interrupt_turn"
	MethodResolveApproval    = "hub.resolve_approval"
	MethodAckEvents          = "hub.ack_events"
	MethodNodeRefreshCatalog = "hub.refresh_catalog"
	MethodNodeFSRead         = "hub.fs_read"
	MethodNodeFSWrite        = "hub.fs_write"
	MethodProjectDir         = "hub.project_dir"
	MethodNodeWorkdirInfo    = "hub.workdir_info"
	MethodNodeEvent          = "node.event"
	MethodNodeMCPProxy       = "node.mcp_proxy"
	MethodNodeRegisterAck    = "node.register_ack"
)

const (
	EventSessionStarted    = "session.started"
	EventAssistantDelta    = "assistant.delta"
	EventAssistantMessage  = "assistant.message"
	EventToolStarted       = "tool.started"
	EventToolCompleted     = "tool.completed"
	EventActivityNote      = "session.activity"
	EventApprovalRequested = "approval.requested"
	EventUsageReported     = "usage.reported"
	EventQuotaReported     = "quota.reported"
	EventContextCompacted  = "context.compacted"
	EventSessionCompleted  = "session.completed"
	EventSessionError      = "session.error"
)

// ActivityNotice is the kind of a session.activity that tells the owner why a turn
// is still running. The conversation keeps it.
const ActivityNotice = "notice"

// ActivityHelperFailed is the kind of one that says why a helper did not get
// through after the answer had been written. The turn goes on to its end.
const ActivityHelperFailed = "helper_failed"

// ActivityRetry is the kind of an activity note that says the model has not
// answered and is being asked again. Its text is how many times by now, and 0 once
// it is heard. The turn goes on, so it is no error.
const ActivityRetry = "retry"

// Why it is asked again, given as the number of the note. Older devices give none.
const (
	RetryLimit = "limit" // it is asked too often
	RetryLink  = "link"  // the connection to it broke, or none came about
)

// ActivityBackground is the kind of a note that names the commands an executor
// has left running and waits for. It has said what it had to say.
const ActivityBackground = "background"

// ActivityThinking is the kind of a note that says the model is at it. It may
// come without a word.
const ActivityThinking = "thinking"

// ActivityUnfetched is the kind of a note that names the earlier files a turn
// begins without.
const ActivityUnfetched = "unfetched"

// WireMessage is the canonical JSON-RPC envelope over WSS (Hub <-> Node) and UDS.
type WireMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *WireError      `json:"error,omitempty"`
	// Language is the Hub telling the device what to speak to the owner: "en",
	// or absent for Chinese. An older device does not look at it.
	Language string `json:"language,omitempty"`
}

// CodeUnknownRequest answers a method the receiving program does not have.
const CodeUnknownRequest = -32601

// CodeBusy answers a turn the device cannot begin: it is still at one of that
// session, or it is shutting down. Nothing of the turn was done.
const CodeBusy = -32003

type WireError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Ours    bool   `json:"ours,omitempty"` // the message is meant for the owner, not a program's own error
}

func (e *WireError) Error() string { return e.Message }

// CodeNotRunning answers a stop for a turn the device does not have. Its end
// is on the way, or the device lost it and the next report will show that.
const CodeNotRunning = -32004

// CodeInUse answers what has to leave a directory alone while others are at work
// there. It can be asked again once they are done.
const CodeInUse = -32005

// CodeStays answers for a file that the device does not hand out. Asking once more
// does not get it either.
const CodeStays = -32006

// CodeNotOpened answers for a directory that this device was not opened for, where
// the owner may open it, see ProjectDirRequest.Everything.
const CodeNotOpened = -32007

// CodeNoFiles answers words for a running turn whose files the device could not get.
// The turn did not hear the words either.
const CodeNoFiles = -32010

// CodeOccupied answers for a directory that was to be made and is there with something in it.
const CodeOccupied = -32008

type ProjectDirRequest struct {
	Path        string `json:"path"`
	InspectOnly bool   `json:"inspect_only,omitempty"`
	Hidden      bool   `json:"hidden,omitempty"`
	Filter      string `json:"filter,omitempty"`
	Offset      int    `json:"offset,omitempty"`
	Everything  *bool  `json:"everything,omitempty"` // the owner opens all directories of the device first, or takes that back

	Make  bool `json:"make,omitempty"`  // make the directory if it is not there. One with something in it is refused, see CodeOccupied
	Reuse bool `json:"reuse,omitempty"` // with Make: the owner knows that there is something in it
	Git   bool `json:"git,omitempty"`   // with Make: a new directory becomes a Git repository
	Undo  bool `json:"undo,omitempty"`  // remove what was just made there, if nobody has put anything in it
}
type ProjectDirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}
type ProjectDirResult struct {
	Identity *RepositoryIdentity `json:"identity,omitempty"`
	Path     string              `json:"path"`
	Home     string              `json:"home,omitempty"`
	Roots    []string            `json:"roots"`
	Parent   string              `json:"parent,omitempty"`
	VCS      string              `json:"vcs"`
	GitRoot  string              `json:"git_root,omitempty"`
	Check    string              `json:"check,omitempty"`  // the check that the device allows there, or AnyCheck
	Branch   string              `json:"branch,omitempty"` // and the branch it may be committed to
	Entries  []ProjectDirEntry   `json:"entries"`
	Total    int                 `json:"total"`
	MayOpen  bool                `json:"may_open,omitempty"` // the owner can open and close all directories from his page
	Limited  bool                `json:"limited,omitempty"`  // turns below full access cannot work in this directory, whatever is open here
	NewIn    string              `json:"new_in,omitempty"`   // where a new project's directory goes unless he says otherwise. A device that makes none gives none
	Made     bool                `json:"made,omitempty"`     // Make had to make it
}

// CheckoutState is requested only for a cross-device handoff. Remote is
// the sanitized identity used by the inventory, never a raw URL.
type CheckoutState struct {
	Remote string `json:"remote,omitempty"`
	Branch string `json:"branch,omitempty"`
	Head   string `json:"head,omitempty"`
	Dirty  bool   `json:"dirty,omitempty"`
}

type WorkdirInfo struct {
	Compare   bool           `json:"compare,omitempty"`
	Checkout  *CheckoutState `json:"checkout,omitempty"`
	CheckCopy bool           `json:"check_copy,omitempty"`
	CopyState string         `json:"copy_state,omitempty"` // clean, untracked only, dirty (tracked), or empty if unavailable
	Dir       string         `json:"dir"`
	GitRoot   string         `json:"git_root,omitempty"`
	Exists    *bool          `json:"exists,omitempty"` // left out by a device that does not look
	// Repository is the git directory that all worktrees of a repository share.
	Repository string `json:"repository,omitempty"`
	// Beside asks for what is being changed in the other worktrees of that repository.
	Beside bool         `json:"beside,omitempty"`
	Open   []OpenChange `json:"open,omitempty"`
}

// OpenChange is what a worktree has that the others do not have yet.
type OpenChange struct {
	Dir     string    `json:"dir"`
	Branch  string    `json:"branch,omitempty"`
	Subject string    `json:"subject,omitempty"` // of the latest commit
	Commits int       `json:"commits,omitempty"`
	Files   []string  `json:"files,omitempty"`
	Total   int       `json:"total"` // files, also those left out
	At      time.Time `json:"at"`
}

// Missing tells whether the device looked for the directory and it is not there.
func (w WorkdirInfo) Missing() bool { return w.Exists != nil && !*w.Exists }

type NodeRegisterParams struct {
	Sample           *ResourceSample      `json:"sample,omitempty"`
	BuildDate        string               `json:"build_date,omitempty"`
	InHub            bool                 `json:"in_hub,omitempty"`
	ProgramPlatform  string               `json:"program_platform,omitempty"`  // OS/architecture of the process, independent of editable labels
	UpdatePlatform   string               `json:"update_platform,omitempty"`   // only an opted-in standalone process reports its real target
	UpdateStream     bool                 `json:"update_stream,omitempty"`     // zstd full or block delta over binary frames
	UpdateInterrupts bool                 `json:"update_interrupts,omitempty"` // knows DeviceUpdate.Interrupt
	Restarts         bool                 `json:"restarts,omitempty"`          // knows MethodRestart
	Service          string               `json:"service,omitempty"`           // what starts the program again, see ServiceNone
	Resources        domain.NodeResources `json:"resources,omitzero"`
	Version          string               `json:"version,omitempty"`
	Commit           string               `json:"commit,omitempty"`
	ManagedVersion   int                  `json:"managed_version,omitempty"`
	ManagedCodex     bool                 `json:"managed_codex,omitempty"`
	ProjectDirs      bool                 `json:"project_dirs,omitempty"`
	MakesDirs        bool                 `json:"makes_dirs,omitempty"`
	CommittedCopies  bool                 `json:"committed_copies,omitempty"`
	WorkdirProbe     bool                 `json:"workdir_probe,omitempty"`
	Outsiders        bool                 `json:"outsiders,omitempty"`   // knows MethodAnswerOutsider
	TurnRights       bool                 `json:"turn_rights,omitempty"` // a turn may do less, or more again, than the one before it in its session
	Forks            bool                 `json:"forks,omitempty"`       // knows DispatchCommandParams.Fork
	Terminal         string               `json:"terminal,omitempty"`    // a word of WayOpen and its like, as is the next
	Browser          string               `json:"browser,omitempty"`
	Desktop          string               `json:"desktop,omitempty"`
	Consents         string               `json:"consents,omitempty"`
	Shells           bool                 `json:"shells,omitempty"`         // opens a terminal without a conversation
	Terminals        []TerminalInfo       `json:"terminals,omitempty"`      // those that are there now
	LostTerminals    map[string]string    `json:"lost_terminals,omitempty"` // that were gone when its program started, with LostWithService or its like
	OneTool          bool                 `json:"one_tool,omitempty"`       // keeps to DispatchCommandParams.OnlyTool
	Desk             bool                 `json:"desk,omitempty"`           // knows DispatchCommandParams.Desk
	Wraps            bool                 `json:"wraps,omitempty"`          // its program offers the wrap action of OwnerRequestTool
	SteerFiles       bool                 `json:"steer_files,omitempty"`    // knows SteerTurnParams.Attachments
	ProtocolVersion  int                  `json:"protocol_version"`
	NodeName         string               `json:"node_name"`
	Labels           map[string]string    `json:"labels"`
	Detected         map[string]string    `json:"detected,omitempty"` // labels the device worked out by itself: those of the owner go first, see Hub
	Harnesses        []domain.NodeHarness `json:"harnesses"`
	LastNodeEventSeq int64                `json:"last_node_event_seq"`
	ActiveSessionIDs []domain.SessionID   `json:"active_session_ids,omitempty"`
	TellsActivity    bool                 `json:"tells_activity,omitempty"` // sends MethodNodeActivity, and takes a program while it is at work
	Activities       []Activity           `json:"activities,omitempty"`
	StartedAt        time.Time            `json:"started_at,omitzero"` // when this program was started
	BootedAt         time.Time            `json:"booted_at,omitzero"`  // when the computer was, if that can be told
}

type NodeRegisterResult struct {
	NodeID          domain.NodeID `json:"node_id"`
	HubInstanceID   string        `json:"hub_instance_id"`
	ProtocolVersion int           `json:"protocol_version,omitempty"`
	LastHubAckedSeq int64         `json:"last_hub_acked_seq"`
}

// Samples are optional for older nodes and for unavailable OS counters.
type ResourceSample struct {
	Cores    int                                `json:"cores,omitempty"`
	RAM      uint64                             `json:"ram,omitempty"`
	Capacity uint64                             `json:"capacity,omitempty"`
	Load     *float64                           `json:"load,omitempty"` // five-minute average per logical CPU, independent of scheduling
	Memory   *float64                           `json:"memory,omitempty"`
	Disk     *float64                           `json:"disk,omitempty"`
	Free     *uint64                            `json:"free,omitempty"`
	Work     map[domain.SessionID]ProcessSample `json:"work,omitempty"`
}
type ProcessSample struct {
	CPU float64 `json:"cpu"`
	RSS uint64  `json:"rss"`
}

type NodeHeartbeatParams struct {
	Resources        *ResourceSample    `json:"resources,omitempty"`
	NodeID           domain.NodeID      `json:"node_id"`
	LastNodeEventSeq int64              `json:"last_node_event_seq"`
	ActiveSessions   int                `json:"active_sessions"`
	ActiveSessionIDs []domain.SessionID `json:"active_session_ids,omitempty"`
	Activities       []Activity         `json:"activities,omitempty"`
	Load             float64            `json:"load,omitempty"` // of its processors over the last minute, 1 is all of them
}

// AttachmentRef carries asset metadata from Hub to Node for staging before a turn starts.
type AttachmentRef struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	Earlier     bool   `json:"earlier,omitempty"` // came with an earlier sentence, so the turn can do without
}

// StagedAttachment describes an asset downloaded onto the target Node filesystem.
type StagedAttachment struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	LocalPath   string `json:"local_path"`
}

type DispatchCommandParams struct {
	By             string                `json:"by,omitempty"` // ByOwner or ByTask, and nothing where the Hub does not vouch for that
	Skills         []Skill               `json:"skills,omitempty"`
	SkillDigest    string                `json:"skill_digest,omitempty"`
	ChatNetwork    bool                  `json:"chat_network,omitempty"`
	ObserveRepo    string                `json:"observe_repo,omitempty"`
	ObserveSince   string                `json:"observe_since,omitempty"` // the commit that the files on record are not in
	PriorCommandID string                `json:"prior_command_id,omitempty"`
	CommandID      string                `json:"command_id"`
	SessionID      domain.SessionID      `json:"session_id"`
	ThreadID       domain.ThreadID       `json:"thread_id"`
	Harness        domain.HarnessKind    `json:"harness"`
	Model          string                `json:"model"`
	Effort         string                `json:"effort,omitempty"`
	PermissionMode domain.PermissionMode `json:"permission_mode"`
	CWD            string                `json:"cwd"`
	ScopeRoots     []string              `json:"scope_roots"`
	FromCommit     bool                  `json:"from_commit,omitempty"`
	CopyNotice     string                `json:"copy_notice,omitempty"`
	WorktreeMode   string                `json:"worktree_mode,omitempty"` // "none", "auto"
	ResumeRef      string                `json:"resume_ref,omitempty"`
	Fork           *Fork                 `json:"fork,omitempty"`            // instead of ResumeRef, for a session that begins
	OwnDir         bool                  `json:"own_dir,omitempty"`         // explicitly unbound: ignore previous and startup directories
	EarlierSession domain.SessionID      `json:"earlier_session,omitempty"` // of this conversation on this device, if it is about no directory
	Follows        domain.SessionID      `json:"follows,omitempty"`         // of the same conversation, whose copy of the directory goes over to this one
	Copy           string                `json:"copy,omitempty"`            // where that is, should another one have it after all
	CopyGoesBack   bool                  `json:"copy_goes_back,omitempty"`  // Alex brings what is in it to the owner's directory when this turn is over
	PrefixBlock    string                `json:"prefix_block"`
	LedgerBlock    string                `json:"ledger_block"`
	UserPrompt     string                `json:"user_prompt"`
	Attachments    []AttachmentRef       `json:"attachments,omitempty"`
	ToolsHash      string                `json:"tools_hash"`
	PrefixHash     string                `json:"prefix_hash"`
	ExtRevision    int                   `json:"external_revision,omitempty"`
	OnlyTool       string                `json:"only_tool,omitempty"`    // this turn has no other tool, not even files or commands
	HistoryDays    int                   `json:"history_days,omitempty"` // how far back HistoryTool may look
	Desk           bool                  `json:"desk,omitempty"`         // this turn also has DeskTools
}

type SteerTurnParams struct {
	CommandID string           `json:"command_id"`
	SessionID domain.SessionID `json:"session_id"`
	Prompt    string           `json:"prompt"`

	// Attachments came with the words. A device that does not say SteerFiles drops them.
	Attachments []AttachmentRef `json:"attachments,omitempty"`
}

type InterruptTurnParams struct {
	CommandID string           `json:"command_id"`
	SessionID domain.SessionID `json:"session_id"`
	Reason    string           `json:"reason,omitempty"`
}

type ResolveApprovalParams struct {
	ApprovalID domain.ApprovalID `json:"approval_id"`
	SessionID  domain.SessionID  `json:"session_id"`
	Approved   bool              `json:"approved"`
	Resolver   string            `json:"resolver"`
	Note       string            `json:"note,omitempty"`
}

type NodeEventParams struct {
	NodeID    domain.NodeID    `json:"node_id"`
	Seq       int64            `json:"seq"`
	SessionID domain.SessionID `json:"session_id"`
	EventType string           `json:"event_type"`
	Payload   json.RawMessage  `json:"payload"`
}

type AckEventsParams struct {
	UpToSeq int64 `json:"up_to_seq"`
}

type RefreshCatalogResult struct {
	Harnesses []domain.NodeHarness `json:"harnesses"`
}

type NodeFSReadParams struct {
	SessionID  domain.SessionID `json:"session_id"`
	Path       string           `json:"path"`
	ScopeRoots []string         `json:"scope_roots"`
	MaxBytes   int              `json:"max_bytes,omitempty"`
}

type NodeFSReadResult struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated,omitempty"`
}

type NodeFSWriteParams struct {
	SessionID  domain.SessionID `json:"session_id"`
	Path       string           `json:"path"`
	Content    string           `json:"content"`
	ScopeRoots []string         `json:"scope_roots"`
}

type NodeFSWriteResult struct {
	Path         string `json:"path"`
	BytesWritten int    `json:"bytes_written"`
}

type MCPProxyRequest struct {
	ExtensionCatalog bool             `json:"extension_catalog,omitempty"` // alex_ext bootstrap only, outside model arguments
	SessionID        domain.SessionID `json:"session_id"`
	NodeID           domain.NodeID    `json:"node_id"`
	ToolName         string           `json:"tool_name"`
	Arguments        json.RawMessage  `json:"arguments"`
}

type MCPProxyResponse struct {
	Allowed  bool            `json:"allowed"`
	NeedsAsk bool            `json:"needs_ask,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
}
