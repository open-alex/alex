// Package plugin defines Alex's vendor-agnostic Channel Plugin SDK and Bridge Runtime.
// External channel integrations (Feishu, Slack, Telegram, Discord, etc.) implement
// ChannelPlugin and communicate with Alex Hub strictly via Events (HTTP/SSE) and MCP.
package plugin

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"
)

// Capability declares an optional feature supported by a ChannelPlugin.
type Capability string

const (
	// CapabilityStreamingCards indicates the channel supports in-place updating turn cards.
	CapabilityStreamingCards Capability = "streaming_cards"
	// CapabilityInteractiveButtons indicates the channel delivers interactive button/form callbacks.
	CapabilityInteractiveButtons Capability = "interactive_buttons"
	// CapabilityThreads indicates the channel supports threaded replies.
	CapabilityThreads Capability = "threads"
	// CapabilityUserOAuth indicates the channel supports optional user-identity OAuth flows.
	CapabilityUserOAuth Capability = "user_oauth"
	// CapabilityMCPTools indicates the channel exposes outbound tools over Streamable HTTP MCP.
	CapabilityMCPTools Capability = "mcp_tools"
)

// IdentityMode distinguishes bot-level operations from user-delegated operations.
type IdentityMode string

const (
	// IdentityBot represents the application/bot's own tenant identity.
	IdentityBot IdentityMode = "bot"
	// IdentityUser represents a human user's delegated OAuth identity (e.g. for enterprise group creation).
	IdentityUser IdentityMode = "user"
)

// IconSet holds static SVG brand icon assets self-registered by a ChannelPlugin so the Hub
// and Web UI render authentic channel marks without hardcoding vendor artwork in the kernel.
type IconSet struct {
	DefaultSVG      []byte                          `json:"-"`
	Variants        map[string][]byte               `json:"-"`
	VariantSelector func(cfg map[string]any) string `json:"-"`
}

// Resolve returns a cloned copy of the registered SVG bytes for variant, falling back to
// DefaultSVG when variant is empty or has no dedicated override.
func (s IconSet) Resolve(variant string) ([]byte, bool) {
	if variant != "" {
		if raw := s.Variants[variant]; len(raw) > 0 {
			return slices.Clone(raw), true
		}
	}
	if len(s.DefaultSVG) > 0 {
		return slices.Clone(s.DefaultSVG), true
	}
	return nil, false
}

func cloneIconSet(src IconSet) IconSet {
	out := IconSet{
		DefaultSVG:      slices.Clone(src.DefaultSVG),
		VariantSelector: src.VariantSelector,
	}
	if len(src.Variants) > 0 {
		out.Variants = make(map[string][]byte, len(src.Variants))
		for k, v := range src.Variants {
			out.Variants[k] = slices.Clone(v)
		}
	}
	return out
}

func cloneManifest(src Manifest) Manifest {
	src.Capabilities = slices.Clone(src.Capabilities)
	src.Icons = cloneIconSet(src.Icons)
	return src
}

// Manifest describes static metadata, self-registered icon assets, and declared capabilities of a ChannelPlugin.
type Manifest struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	Description  string       `json:"description"`
	Capabilities []Capability `json:"capabilities"`
	Icons        IconSet      `json:"-"`
}

// HasCapability reports whether the manifest declares cap.
func (m Manifest) HasCapability(cap Capability) bool {
	return slices.Contains(m.Capabilities, cap)
}

// ReplyTarget identifies a conversation location inside a channel.
type ReplyTarget struct {
	ChatID           string `json:"chat_id"`
	ThreadID         string `json:"thread_id,omitempty"`
	ReplyToMessageID string `json:"reply_to_message_id,omitempty"`
	ParentMessageID  string `json:"parent_message_id,omitempty"`
	RootMessageID    string `json:"root_message_id,omitempty"`
	ChatType         string `json:"chat_type,omitempty"` // "p2p" | "group" | "topic"
}

// SessionKey returns the stable binding key mapping a channel locus to its Hub-persisted ChannelBinding.
func (t ReplyTarget) SessionKey() string {
	if t.ThreadID != "" {
		return t.ChatID + "#thread:" + t.ThreadID
	}
	return t.ChatID
}

// RawInboundAttachment holds downloaded media bytes produced by a ChannelPlugin before the
// Bridge Runtime streams them into Hub Artifact storage for the routed Thread's Space.
type RawInboundAttachment struct {
	Kind           string   `json:"kind,omitempty"` // optional hint: image | audio | video | file | forward
	Name           string   `json:"name"`
	MediaType      string   `json:"media_type,omitempty"`
	Data           []byte   `json:"-"`
	DurationMS     int64    `json:"duration_ms,omitempty"`
	SourceKey      string   `json:"source_key,omitempty"`
	PosterName     string   `json:"poster_name,omitempty"`
	PosterData     []byte   `json:"-"`
	ForwardCount   int      `json:"forward_count,omitempty"`
	ForwardPreview []string `json:"forward_preview,omitempty"`
}

// QuotedMessage carries structured metadata and excerpt of an upstream message
// quoted/replied to by the user, separate from Text so slash commands stay isolated.
type QuotedMessage struct {
	MessageID         string `json:"message_id,omitempty"`
	Sender            string `json:"sender,omitempty"`
	Timestamp         string `json:"timestamp,omitempty"`
	MsgType           string `json:"msg_type,omitempty"`
	Text              string `json:"text,omitempty"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

// InboundMessage is a normalized human message received from any channel plugin.
type InboundMessage struct {
	Channel           string                 `json:"channel"`
	MessageID         string                 `json:"message_id"`
	Target            ReplyTarget            `json:"target"`
	SenderID          string                 `json:"sender_id"`
	SenderName        string                 `json:"sender_name,omitempty"`
	Text              string                 `json:"text"`
	Quoted            *QuotedMessage         `json:"quoted,omitempty"`
	Attachments       []RawInboundAttachment `json:"attachments,omitempty"`
	QuotedAttachments []RawInboundAttachment `json:"quoted_attachments,omitempty"`
	UnsupportedNotice string                 `json:"unsupported_notice,omitempty"`
	Warnings          []string               `json:"warnings,omitempty"`
	Mentioned         bool                   `json:"mentioned"`
	OccurredAt        time.Time              `json:"occurred_at"`
	Metadata          map[string]any         `json:"metadata,omitempty"`
}

// ActionCallback is a normalized interactive button/form callback from a channel card.
type ActionCallback struct {
	Channel    string         `json:"channel"`
	Action     string         `json:"action"` // "interrupt" | "retry" | "gate_resolve" | custom
	OperatorID string         `json:"operator_id"`
	MessageID  string         `json:"message_id"`
	ChatID     string         `json:"chat_id"`
	RunID      string         `json:"run_id,omitempty"`
	MatterID   string         `json:"matter_id,omitempty"`
	GateID     string         `json:"gate_id,omitempty"`
	Option     string         `json:"option,omitempty"`
	Comment    string         `json:"comment,omitempty"`
	Values     map[string]any `json:"values,omitempty"`
}

// ActionResult carries immediate synchronous feedback for a channel card callback.
type ActionResult struct {
	ToastType   string              `json:"toast_type,omitempty"` // "info" | "success" | "warning" | "error"
	ToastText   string              `json:"toast_text,omitempty"`
	GateUpdated *GateCardResolution `json:"gate_updated,omitempty"`
}

// InboundEnvelope carries platform-verified sender and chat locus facts evaluated BEFORE
// downloading attachments, resolving quoted messages, or ingesting into the Hub Event Bus.
type InboundEnvelope struct {
	Channel       string      `json:"channel"`
	MessageID     string      `json:"message_id"`
	Target        ReplyTarget `json:"target"`
	SenderID      string      `json:"sender_id"`
	MentionedSelf bool        `json:"mentioned_self"`
}

// AdmitDecision reports whether an inbound channel message is admitted for parsing and dispatch.
type AdmitDecision struct {
	Allow     bool
	Reason    string // "owner" | "unpaired_owner" | "non_owner" | "group_not_mentioned"
	AutoReply string // optional static owner-configured notice (at most once per 24h per non-owner sender; never model-generated)
}

// InboundSink receives normalized channel events and callbacks into the generic Bridge Runtime.
type InboundSink interface {
	AdmitInbound(ctx context.Context, env InboundEnvelope) AdmitDecision
	HandleMessage(ctx context.Context, msg InboundMessage) error
	HandleAction(ctx context.Context, cb ActionCallback) (ActionResult, error)
}

// TurnState represents the lifecycle visual state of a single agent turn card.
type TurnState string

const (
	// TurnStateRunning indicates the agent is actively thinking, invoking tools, or streaming text.
	TurnStateRunning TurnState = "running"
	// TurnStateCompleted indicates the turn finished successfully.
	TurnStateCompleted TurnState = "completed"
	// TurnStateFailed indicates the turn terminated with an error.
	TurnStateFailed TurnState = "failed"
	// TurnStateCanceled indicates the turn was interrupted by the user.
	TurnStateCanceled TurnState = "canceled"
)

// ToolActivity captures one tool invocation displayed inside a turn card's collapsible panel.
type ToolActivity struct {
	Name    string        `json:"name"`
	Status  string        `json:"status"` // "running" | "done" | "error"
	Summary string        `json:"summary,omitempty"`
	Input   string        `json:"input,omitempty"`
	Output  string        `json:"output,omitempty"`
	Elapsed time.Duration `json:"elapsed,omitempty"`
}

// TraceGroup models one logical reasoning + tool-execution phase rendered inside a turn trace panel.
type TraceGroup struct {
	Title    string         `json:"title"`
	Thinking []string       `json:"thinking,omitempty"`
	Tools    []ToolActivity `json:"tools,omitempty"`
	Elapsed  time.Duration  `json:"elapsed,omitempty"`
	Status   string         `json:"status,omitempty"` // "running" | "done" | "error" | "partial_error"
}

// TurnCardOpenRequest asks a ChannelPlugin to create a live streaming card for a dispatched Run.
type TurnCardOpenRequest struct {
	Target   ReplyTarget
	Snapshot TurnCardSnapshot
}

// TurnCardSnapshot is the complete, immutable UI state rendered into a channel's single turn card.
type TurnCardSnapshot struct {
	State        TurnState      `json:"state"`
	MatterID     string         `json:"matter_id"`
	RunID        string         `json:"run_id"`
	Title        string         `json:"title"`
	Harness      string         `json:"harness,omitempty"`
	Model        string         `json:"model,omitempty"`
	NodeID       string         `json:"node_id,omitempty"`
	Phase        string         `json:"phase,omitempty"`
	Groups       []TraceGroup   `json:"groups,omitempty"`
	Tools        []ToolActivity `json:"tools,omitempty"`
	Markdown     string         `json:"markdown,omitempty"`
	Elapsed      time.Duration  `json:"elapsed"`
	TokensIn     int64          `json:"tokens_in,omitempty"`
	TokensOut    int64          `json:"tokens_out,omitempty"`
	CostUSD      float64        `json:"cost_usd,omitempty"`
	ErrorMessage string         `json:"error_message,omitempty"`
	WebURL       string         `json:"web_url,omitempty"`
}

// TurnCardSession represents one live channel card that can be updated in place during a Run.
type TurnCardSession interface {
	MessageID() string
	Update(ctx context.Context, snap TurnCardSnapshot) error
}

// PersistableCardSession is an optional capability implemented by streaming TurnCardSessions
// that carry opaque channel-private handles (e.g. Feishu CardKit card_id and sequence high-water)
// so live cards survive Hub/Bridge restarts without sequence rollback.
type PersistableCardSession interface {
	RenderState() string
	SetOnStateChange(fn func(ctx context.Context, renderStateJSON string) error)
}

// ResumableCardPlugin is an optional capability implemented by ChannelPlugins that can
// reconstruct a live TurnCardSession from Hub-persisted opaque render_state_json after a restart.
type ResumableCardPlugin interface {
	ResumeTurnCard(renderStateJSON string) (TurnCardSession, error)
}

// GateOption defines one selectable resolution action on an approval Gate card.
type GateOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Style string `json:"style,omitempty"` // "primary" | "danger" | "default"
}

// GateCardRequest asks a ChannelPlugin to push an interactive Gate approval card.
type GateCardRequest struct {
	Target   ReplyTarget
	GateID   string
	MatterID string
	Kind     string
	Priority string
	Title    string
	Summary  string
	Options  []GateOption
	WebURL   string
}

// GateCardReceipt identifies a sent Gate card so it can be updated when resolved.
type GateCardReceipt struct {
	MessageID string
	ChatID    string
}

// GateCardResolution describes the final locked read-only state of a resolved Gate card.
type GateCardResolution struct {
	GateID     string
	Title      string
	Summary    string
	Option     string
	Note       string
	ResolvedBy string
	ResolvedAt time.Time
	WebURL     string
}

// AuthChallenge represents an interactive OAuth/device link for authorizing optional user identity.
type AuthChallenge struct {
	VerificationURL string        `json:"verification_url"`
	ExpiresIn       time.Duration `json:"expires_in"`
	Hint            string        `json:"hint,omitempty"`
}

// IdentityProvider abstracts bot-identity availability and optional user-delegated OAuth
// (used when enterprise policies restrict bot-only actions like creating/inviting group chats).
type IdentityProvider interface {
	BotReady(ctx context.Context) bool
	UserAuthorized(ctx context.Context, userID string) bool
	StartUserAuth(ctx context.Context, userID string, scopes []string) (AuthChallenge, error)
}

// ChannelPlugin is the core abstraction implemented by every IM/channel bridge (Feishu, Slack, etc.).
type ChannelPlugin interface {
	Manifest() Manifest
	Start(ctx context.Context, sink InboundSink) error
	DefaultOwnerTarget() ReplyTarget
	OpenTurnCard(ctx context.Context, req TurnCardOpenRequest) (TurnCardSession, error)
	SendGateCard(ctx context.Context, req GateCardRequest) (GateCardReceipt, error)
	UpdateGateCard(ctx context.Context, receipt GateCardReceipt, state GateCardResolution) error
	SendText(ctx context.Context, target ReplyTarget, text string) error
}

// ReactionPlugin is an optional capability implemented by channels that support
// subtle emoji reactions on user messages (used as quiet feedback when process display is off).
type ReactionPlugin interface {
	AddWorkingReaction(ctx context.Context, messageID string) (reactionID string, err error)
	RemoveReaction(ctx context.Context, messageID, reactionID string) error
}

// MessageLink is a clickable inline action link attached at the bottom of a RichMessage.
type MessageLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// RichMessage describes a borderless native rich-text message (e.g., Feishu "post" with tag:"md"),
// separating natural human-like narrative updates from interactive action cards.
type RichMessage struct {
	Title       string        `json:"title,omitempty"`
	Markdown    string        `json:"markdown"`
	FooterLinks []MessageLink `json:"footer_links,omitempty"`
}

// RichMessagePlugin is an optional capability implemented by channels that support native
// borderless rich-text messages returning a channel message ID (for quote-reply binding).
type RichMessagePlugin interface {
	SendRichMessage(ctx context.Context, target ReplyTarget, msg RichMessage) (messageID string, err error)
}

// Factory constructs a ChannelPlugin from plugin-specific configuration fields.
type Factory func(cfg map[string]any) (ChannelPlugin, error)

type registryEntry struct {
	manifest Manifest
	factory  Factory
}

// Registry manages registered channel plugin manifests and factories by manifest ID.
type Registry struct {
	mu      sync.RWMutex // guards entries
	entries map[string]registryEntry
}

// NewRegistry returns an empty thread-safe plugin Registry.
func NewRegistry() *Registry {
	return &Registry{
		entries: make(map[string]registryEntry),
	}
}

// Register registers a channel plugin's static manifest (including self-declared icons) and factory.
func (r *Registry) Register(manifest Manifest, factory Factory) error {
	if manifest.ID == "" {
		return fmt.Errorf("plugin registry: empty plugin id")
	}
	if factory == nil {
		return fmt.Errorf("plugin registry: nil factory for %q", manifest.ID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.entries[manifest.ID]; exists {
		return fmt.Errorf("plugin registry: duplicate plugin id %q", manifest.ID)
	}
	r.entries[manifest.ID] = registryEntry{
		manifest: cloneManifest(manifest),
		factory:  factory,
	}
	return nil
}

// Manifest returns a defensive copy of the static manifest registered for id.
func (r *Registry) Manifest(id string) (Manifest, bool) {
	r.mu.RLock()
	entry, ok := r.entries[id]
	r.mu.RUnlock()
	if !ok {
		return Manifest{}, false
	}
	return cloneManifest(entry.manifest), true
}

// Create instantiates the named plugin using cfg.
func (r *Registry) Create(id string, cfg map[string]any) (ChannelPlugin, error) {
	r.mu.RLock()
	entry, ok := r.entries[id]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("plugin registry: unknown plugin %q", id)
	}
	return entry.factory(cfg)
}

// IDs returns all registered plugin identifiers in sorted order.
func (r *Registry) IDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Sorted(maps.Keys(r.entries))
}
