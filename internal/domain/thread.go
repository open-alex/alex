package domain

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"strings"
	"time"
)

// ThreadKind differentiates the persistent Space main conversation, standalone/channel topic
// conversations, and the canonical 1:1 discussion thread attached to a tracked Matter.
type ThreadKind string

// ThreadKind values govern lifecycle visibility and IM card chrome.
const (
	ThreadKindMain   ThreadKind = "main"
	ThreadKindTopic  ThreadKind = "topic"
	ThreadKindMatter ThreadKind = "matter"
)

// ThreadState represents the minimal two-state lifecycle of a conversational Thread.
type ThreadState string

// ThreadState values for Thread archiving.
const (
	ThreadStateOpen     ThreadState = "open"
	ThreadStateArchived ThreadState = "archived"
)

// Fixed MCP tool profile names attached deterministically to runs and parked sessions.
const (
	ToolProfileStandard = "standard"
	ToolProfileAdmin    = "admin"
)

// TurnStatus tracks the execution outcome of one linear user -> assistant Turn inside a Thread.
type TurnStatus string

// TurnStatus values mirror the terminal/active phase of a Turn's latest Run.
const (
	TurnStatusRunning   TurnStatus = "running"
	TurnStatusSucceeded TurnStatus = "succeeded"
	TurnStatusFailed    TurnStatus = "failed"
	TurnStatusCanceled  TurnStatus = "canceled"
)

// ThreadInboxStatus tracks the lifecycle of a queued inbound message waiting for a Thread's
// active Run to finish before being batch-consumed into the next Turn.
type ThreadInboxStatus string

// ThreadInboxStatus values govern per-thread inbox queue consumption.
const (
	ThreadInboxStatusQueued   ThreadInboxStatus = "queued"
	ThreadInboxStatusConsumed ThreadInboxStatus = "consumed"
	ThreadInboxStatusCanceled ThreadInboxStatus = "canceled"
)

// QuotedMessage captures structured metadata and excerpt of an upstream message
// quoted/replied to by the user (e.g. Feishu parent_id reply), kept separate from
// UserText so slash-command parsing and previews stay clean.
type QuotedMessage struct {
	MessageID         string `json:"message_id,omitempty"`
	Sender            string `json:"sender,omitempty"`
	Timestamp         string `json:"timestamp,omitempty"`
	MsgType           string `json:"msg_type,omitempty"`
	Text              string `json:"text,omitempty"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

// IsEmpty reports whether the quoted message holds no displayable reference data.
func (q *QuotedMessage) IsEmpty() bool {
	if q == nil {
		return true
	}
	return strings.TrimSpace(q.MessageID) == "" &&
		strings.TrimSpace(q.Sender) == "" &&
		strings.TrimSpace(q.Text) == "" &&
		strings.TrimSpace(q.UnavailableReason) == ""
}

// MarshalQuotedJSON encodes a QuotedMessage into compact JSON or empty string when nil/empty.
func MarshalQuotedJSON(q *QuotedMessage) string {
	if q.IsEmpty() {
		return ""
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return ""
	}
	return string(raw)
}

// UnmarshalQuotedJSON decodes a persisted quoted_json column back into *QuotedMessage.
func UnmarshalQuotedJSON(raw string) *QuotedMessage {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" || raw == "{}" {
		return nil
	}
	var q QuotedMessage
	if err := json.Unmarshal([]byte(raw), &q); err != nil || q.IsEmpty() {
		return nil
	}
	return &q
}

// ThreadInboxItem persists a user/channel prompt queued while a Thread already has an active
// Turn Run, eliminating concurrent --resume races and enabling FIFO batch coalescing.
type ThreadInboxItem struct {
	ID                string
	TenantID          string
	ThreadID          string
	SourceChannel     string
	SourceActor       string
	SourceActorID     string
	SourceMessageID   string
	Origin            string
	SenderTrust       SenderTrust
	Audience          Audience
	Prompt            string
	Quoted            *QuotedMessage
	Attachments       []InputAttachment
	HarnessInstanceID string
	Model             string
	ReasoningEffort   string
	Workdir           string
	RepoDir           string
	BaseRef           string
	ReadOnly          bool
	ShowProcess       *bool
	PreferredNodeID   string
	Selector          NodeSelector
	FallbackHarnesses []string
	Status            ThreadInboxStatus
	ConsumedTurnID    string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// Thread is a linear human-Agent dialogue context independent of Matter deliverable lifecycles.
type Thread struct {
	Topic         string
	ID            string
	TenantID      string
	SpaceID       string
	ProjectID     string
	RepoIDs       []string
	OwnerUserID   string
	Kind          ThreadKind
	State         ThreadState
	Title         string
	TitleLocked   bool
	StatusLine    string
	OriginMaskID  string
	SourceChannel string
	SourceActor   string
	WorktreeScope string
	LastTurnAt    *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// EmptyFrontDeskTarget identifies a destination with no recorded first turn.
// Callers must also check for pending inputs before inferring dispatch failure.
func (t Thread) EmptyFrontDeskTarget() bool {
	return t.Kind == ThreadKindTopic && t.SourceChannel == "frontdesk" && t.LastTurnAt == nil
}

// Turn captures a single user prompt and Agent reply pair inside a Thread.
// Unlike Step (a planned DAG stage inside a Matter), a Turn never advances Matter FSM state
// and never writes casual dialogue text into Matter.ContextPack.Progress.
type Turn struct {
	ID              string
	TenantID        string
	ThreadID        string
	Seq             int64
	SourceChannel   string
	SourceActor     string
	SourceActorID   string
	SourceMessageID string
	Origin          string // "web" | "channel" | "api" | "system"
	SenderTrust     SenderTrust
	Audience        Audience
	UserText        string
	Quoted          *QuotedMessage
	Attachments     []InputAttachment
	AssistantText   string
	ActiveRunID     string
	Status          TurnStatus
	ShowProcess     *bool
	TriageMetaJSON  string
	CreatedAt       time.Time
	CompletedAt     *time.Time
	UpdatedAt       time.Time
}

// ThreadSession stores the parked native CLI/SDK session handle scoped strictly to
// (tenant, thread, mask_id, node, harness_instance, workdir_key) so Prompt Cache and multi-turn
// continuity persist without ever flipping an outward ChannelMask persona mid-session.
type ThreadSession struct {
	TenantID          string
	ThreadID          string
	MaskID            string
	NodeID            string
	HarnessInstanceID string
	WorkdirKey        string
	NativeSessionID   string
	MaskFingerprint   string
	ToolProfile       string
	UpdatedAt         time.Time
}

// WorkspaceKey normalizes the execution working directory tuple used to key native CLI sessions.
func WorkspaceKey(workdir, repoDir string) string {
	if clean := strings.TrimSpace(repoDir); clean != "" {
		return "repo:" + clean
	}
	if clean := strings.TrimSpace(workdir); clean != "" {
		return "dir:" + clean
	}
	return ""
}

// ChannelBindingPrefs persists per-channel conversational defaults inside Hub SQLite.
type ChannelBindingPrefs struct {
	Harness            string `json:"harness,omitempty"`
	Model              string `json:"model,omitempty"`
	ShowProcess        *bool  `json:"show_process,omitempty"`
	MultiThreadEnabled *bool  `json:"multi_thread_enabled,omitempty"`
}

// ChannelBindingThreadRole classifies a thread's membership role within a single IM chat binding.
type ChannelBindingThreadRole string

// ChannelBindingThreadRole values distinguish the canonical default thread from routed candidate threads.
const (
	ChannelBindingThreadDefault   ChannelBindingThreadRole = "default"
	ChannelBindingThreadCandidate ChannelBindingThreadRole = "candidate"
)

// ChannelBindingThread links an IM chat locus (channel, session_key) to one of its participating Threads.
type ChannelBindingThread struct {
	TenantID     string
	OwnerUserID  string
	Channel      string
	SessionKey   string
	ThreadID     string
	Role         ChannelBindingThreadRole
	AutoCreated  bool
	LastRoutedAt time.Time
	CreatedAt    time.Time
}

// ChannelBinding maps a vendor-agnostic external conversation locus (channel instance tag + session_key)
// to its currently active Thread in Hub SQLite, serving as the single source of truth across restarts.
type ChannelBinding struct {
	TenantID       string
	Channel        string
	SessionKey     string
	ChatID         string
	ThreadKey      string
	ChatType       string
	ActiveThreadID string
	MaskIDOverride string
	Prefs          ChannelBindingPrefs
	UpdatedAt      time.Time
}

// ChannelMessageRef links an inbound or outbound external message/card ID to the owning Thread and Turn
// so replying to or quoting any historical IM card routes accurately back to that exact conversation.
type ChannelMessageRef struct {
	TenantID          string
	Channel           string
	ExternalMessageID string
	ThreadID          string
	TurnID            string
	CreatedAt         time.Time
}

// LiveCardSubjectKind identifies the domain entity tracked by a persisted channel live card.
type LiveCardSubjectKind string

// LiveCardSubjectKind values separate single-turn reply cards from derived-matter handoff cards.
const (
	LiveCardSubjectTurn   LiveCardSubjectKind = "turn"
	LiveCardSubjectMatter LiveCardSubjectKind = "matter"
)

// ChannelLiveCard persists an active, platform-agnostic external IM card handle in Hub SQLite so
// channel plugins recover running/finished cards cleanly across Hub restarts without core FSM coupling.
type ChannelLiveCard struct {
	ID                  string
	TenantID            string
	OwnerUserID         string
	Channel             string
	SessionKey          string
	ChatID              string
	ThreadKey           string
	ChatType            string
	SubjectKind         LiveCardSubjectKind
	ThreadID            string
	TurnID              string
	MatterID            string
	OriginMessageID     string
	CurrentRunID        string
	ShowProcess         bool
	Title               string
	NodeID              string
	Harness             string
	Model               string
	WebURL              string
	RenderStateJSON     string
	LastRenderedVersion int64
	StartedAt           time.Time
	SettledAt           *time.Time
	UpdatedAt           time.Time
}

// ChannelLiveCardPatch carries partial mutable updates to a persisted ChannelLiveCard.
type ChannelLiveCardPatch struct {
	CurrentRunID        *string
	NodeID              *string
	Harness             *string
	Model               *string
	RenderStateJSON     *string
	LastRenderedVersion *int64
	SettledAt           *time.Time
}

// TopicEntry records only material the owner explicitly shared from a thread.
type TopicEntry struct {
	ID, SpaceID, Topic, ThreadID, Kind, Body, MatterID string
	CreatedAt                                          time.Time
}

// ThreadFilter constrains Thread list queries.
type ThreadFilter struct {
	FrontDesk       bool // Include outstanding work outside the recent conversation window.
	IDs             []string
	Catalog         bool
	IncludeSystem   bool
	ExcludeArchived bool
	Cursor          string
	Topic           string
	Search          string
	SpaceID         string
	Kind            ThreadKind
	State           ThreadState
	Limit           int
}

// ThreadRepo persists Threads, Turns, and per-harness native ThreadSessions.
type ThreadRepo interface {
	WorkspaceActivity(context.Context, AuthScope, string, time.Time) ([]WorkspaceActivity, error)
	// RoutedReplies resolves only owner-visible receipts in the same space.
	RoutedReplies(context.Context, AuthScope, string, string, []string) (map[string]RoutedReply, error)
	// ActiveThreadRuns returns only activity metadata for a visible conversation.
	ActiveThreadRuns(context.Context, AuthScope, string) ([]Run, error)
	ExecutionHints(context.Context, AuthScope, string, []string) (map[string]ExecutionHint, error)
	AddTopicEntry(ctx context.Context, scope AuthScope, entry TopicEntry) (bool, error)
	TopicQuestions(context.Context, AuthScope, string, string, []string) ([]TopicEntry, error)
	ListTopicEntries(ctx context.Context, scope AuthScope, spaceID, topic, cursor string) ([]TopicEntry, error)
	CreateThread(ctx context.Context, scope AuthScope, t Thread) error
	GetThread(ctx context.Context, scope AuthScope, id string) (Thread, error)
	GetMainThread(ctx context.Context, scope AuthScope, spaceID string) (Thread, error)
	ListThreads(ctx context.Context, scope AuthScope, filter ThreadFilter) ([]Thread, error)
	UpdateThread(ctx context.Context, scope AuthScope, t Thread) error
	SetThreadWorktreeScopeIfEmpty(ctx context.Context, scope AuthScope, threadID, worktreeScope string) error
	CreateTurn(ctx context.Context, scope AuthScope, turn Turn) (Turn, error)
	GetTurn(ctx context.Context, scope AuthScope, id string) (Turn, error)
	ListTurnsByIDs(ctx context.Context, scope AuthScope, ids []string) (map[string]Turn, error)
	// ListTurnsByThread returns the latest limit turns in chronological order.
	ListTurnsByThread(ctx context.Context, scope AuthScope, threadID string, limit int) ([]Turn, error)
	// ListLatestTurnsByThreads returns the latest turn per threadID in one batched query.
	ListLatestTurnsByThreads(ctx context.Context, scope AuthScope, threadIDs []string) (map[string]Turn, error)
	LatestCompletedRunID(ctx context.Context, scope AuthScope, threadID string) (string, error)
	// LastDialogueTurn ignores only trusted matter receipts. Failed and in-progress turns are boundaries.
	LastDialogueTurn(ctx context.Context, scope AuthScope, threadID string) (Turn, bool, error)
	ListRecentCompletedTurns(ctx context.Context, scope AuthScope, threadID string, limit int) ([]Turn, error)
	UpdateTurnRun(ctx context.Context, scope AuthScope, turnID, runID string, status TurnStatus, updatedAt time.Time) error
	CompleteTurn(ctx context.Context, scope AuthScope, turnID string, status TurnStatus, assistantText string, completedAt time.Time) error
	UpsertThreadSession(ctx context.Context, scope AuthScope, sess ThreadSession) error
	GetThreadSession(ctx context.Context, scope AuthScope, threadID, agentID, nodeID, harnessID, workdirKey string) (ThreadSession, bool, error)
	ListThreadSessions(ctx context.Context, scope AuthScope, threadID string) ([]ThreadSession, error)
	DeleteThreadSession(ctx context.Context, scope AuthScope, threadID, agentID, nodeID, harnessID, workdirKey string) error
	EnqueueThreadInbox(ctx context.Context, scope AuthScope, item ThreadInboxItem) (ThreadInboxItem, error)
	ListQueuedThreadInbox(ctx context.Context, scope AuthScope, threadID string, limit int) ([]ThreadInboxItem, error)
	ConsumeThreadInboxItems(ctx context.Context, scope AuthScope, ids []string, consumedTurnID string, updatedAt time.Time) error
	CancelThreadInboxItems(ctx context.Context, scope AuthScope, threadID string, ids []string, updatedAt time.Time) (int64, error)
	UpdateThreadStatusLine(ctx context.Context, scope AuthScope, threadID, statusLine string, updatedAt time.Time) error
	UpdateTurnTriageMeta(ctx context.Context, scope AuthScope, turnID, triageMetaJSON string, updatedAt time.Time) error
	UpdateTurnAttachments(ctx context.Context, scope AuthScope, turnID string, attachments []InputAttachment, updatedAt time.Time) error
	CreateDisambiguation(ctx context.Context, scope AuthScope, d FrontDeskDisambiguation) error
	GetDisambiguation(ctx context.Context, scope AuthScope, id string) (FrontDeskDisambiguation, error)
	ListOpenDisambiguations(ctx context.Context, scope AuthScope, mainThreadID string) ([]FrontDeskDisambiguation, error)
	ResolveDisambiguation(ctx context.Context, scope AuthScope, id string, status DisambiguationStatus, resolvedThreadID string, updatedAt time.Time) error
}

// ChannelRoutingRepo persists external channel-to-thread bindings and message-reference lookup indices.
type ChannelRoutingRepo interface {
	AgentDirectoryRepo
	ListInbox(context.Context, AuthScope, string, InboxFilter) (InboxPage, error)
	SaveInboxChoice(context.Context, AuthScope, string, InboxMessage, int) error
	SaveInboxReadState(ctx context.Context, scope AuthScope, space, turnID string, read bool) error
	MarkAllInboxRead(ctx context.Context, scope AuthScope, space, matterID string) (int64, error)
	UpsertChannelBinding(ctx context.Context, scope AuthScope, binding ChannelBinding) error
	GetChannelBinding(ctx context.Context, scope AuthScope, channel, sessionKey string) (ChannelBinding, bool, error)
	ListChannelBindingsByThread(ctx context.Context, scope AuthScope, threadID string) ([]ChannelBinding, error)
	ListChannelBindingsByChannel(ctx context.Context, scope AuthScope, channel string) ([]ChannelBinding, error)
	DeleteChannelBinding(ctx context.Context, scope AuthScope, channel, sessionKey string) error
	UpsertChannelBindingThread(ctx context.Context, scope AuthScope, member ChannelBindingThread) error
	ListChannelBindingThreads(ctx context.Context, scope AuthScope, channel, sessionKey string, limit int) ([]ChannelBindingThread, error)
	ListSingleTurnIdleChannelCandidates(ctx context.Context, scope AuthScope, cutoff time.Time, limit int) ([]string, error)
	ClaimChannelMessageRef(ctx context.Context, scope AuthScope, ref ChannelMessageRef) (ChannelMessageRef, bool, error)
	RecordChannelMessageRef(ctx context.Context, scope AuthScope, ref ChannelMessageRef) error
	LookupChannelMessageRef(ctx context.Context, scope AuthScope, channel, externalMessageID string) (ChannelMessageRef, bool, error)
	PruneChannelMessageRefs(ctx context.Context, olderThan time.Time) (int64, error)
	UpsertChannelLiveCard(ctx context.Context, scope AuthScope, card ChannelLiveCard) (ChannelLiveCard, error)
	GetChannelLiveCard(ctx context.Context, scope AuthScope, id string) (ChannelLiveCard, error)
	UpdateChannelLiveCard(ctx context.Context, scope AuthScope, id string, patch ChannelLiveCardPatch, now time.Time) (ChannelLiveCard, error)
	ListActiveChannelLiveCards(ctx context.Context, scope AuthScope, channel string) ([]ChannelLiveCard, error)
	PruneSettledChannelLiveCards(ctx context.Context, olderThan time.Time) (int64, error)
}

// NativeWorkspaceKey is frozen at scheduling so parking and eviction use the same mount identity.
func (r Run) NativeWorkspaceKey() string {
	if r.SessionWorkspace != "" {
		return r.SessionWorkspace
	}
	return WorkspaceKey(r.Workdir, r.RepoDir)
}

// EffectiveActorKey returns the stable external actor identifier when present,
// falling back to the legacy actor label for internal/API callers.
func EffectiveActorKey(actorID, actor string) string {
	if clean := strings.TrimSpace(actorID); clean != "" {
		return clean
	}
	return strings.TrimSpace(actor)
}

// ActorWorkspaceKey partitions channel participants without persisting raw actor identifiers in keys.
func ActorWorkspaceKey(key, channel, actor string) string {
	if strings.TrimSpace(actor) == "" {
		return key
	}
	return fmt.Sprintf("%s:actor:%x", key, sha256.Sum256([]byte(strings.TrimSpace(channel)+"\x00"+strings.TrimSpace(actor))))
}

// RoutedReply binds a receipt to its exact run, including consumed inbox items.
type RoutedReply struct {
	Text, RunID, ThreadID, State string
}

// ExecutionHint contains only allowlisted event metadata, never event summaries.
type ExecutionHint struct {
	ThreadID, RunID, State, StepID, MatterState, Activity string
	Successor                                             bool
	ActivityAt, FinishedAt                                *time.Time
}

// InboxFilter limits a workspace's channel messages without changing routing.
type InboxFilter struct{ Before, Channel, Matter, Filter, Message string }

// InboxMessage is a user-visible projection of a message or system receipt.
type InboxMessage struct {
	ID, Channel, Sender, Subject, Preview, Kind, Thread, Matter, Body string
	ReplyPreview, ReplyStatus                                         string
	Quoted                                                            *QuotedMessage
	Read, Reference, Manual, Masked                                   bool
	Version                                                           int
	Received                                                          time.Time
}

// InboxPage keeps counts separate from user actions on the related matter.
type InboxPage struct {
	Links           []InboxLink
	Messages        []InboxMessage
	Unread, Pending int
	Next            string
	Channels        []string
}

// InboxLink counts distinct messages filed against one task.
type InboxLink struct {
	Matter, Channel string
	Count           int
}

// WorkspaceActivity describes execution in one visible conversation without reading message bodies.
type WorkspaceActivity struct {
	ID, Kind, Title, State, Phases, Latest string
	Background, Approval, Queued           bool
	LastUpdate                             int64
}
