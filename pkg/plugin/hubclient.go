package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"
)

const (
	defaultHubHTTPTimeout  = 30 * time.Second
	maxHubResponseBytes    = 8 * 1024 * 1024
	maxSSEScannerLineBytes = 4 * 1024 * 1024
	sseInitialBackoff      = 1 * time.Second
	sseMaxBackoff          = 30 * time.Second
)

// HubAPI is the narrow client contract used by Runtime to communicate with Alex Hub
// strictly through its public Events/REST/SSE and MCP registration endpoints.
type HubAPI interface {
	BaseURL() string
	IngestEvent(ctx context.Context, req IngestEventRequest) error
	RouteInboundChannel(ctx context.Context, req RouteInboundChannelRequest) (RouteInboundChannelResponse, error)
	ResetChannelBinding(ctx context.Context, req ResetChannelBindingRequest) (RouteInboundChannelResponse, error)
	UpdateChannelBindingPrefs(ctx context.Context, req UpdateChannelBindingPrefsRequest) (ChannelBindingInfo, error)
	ListChannelBindings(ctx context.Context, channel string) ([]ChannelBindingInfo, error)
	RecordChannelMessageRef(ctx context.Context, req RecordChannelMessageRefRequest) error
	UploadAttachment(ctx context.Context, req UploadAttachmentRequest) (AttachmentRef, error)
	SendThreadTurn(ctx context.Context, threadID string, req SendThreadTurnRequest) (SendThreadTurnResponse, error)
	PromoteThreadToMatter(ctx context.Context, threadID string, req PromoteThreadRequest) (PromoteThreadResponse, error)
	CancelRun(ctx context.Context, runID, operatorID string) error
	ResolveGate(ctx context.Context, gateID, chosenOption, note, operatorID string) error
	ListNodes(ctx context.Context) ([]NodeSummary, error)
	GetRunTranscript(ctx context.Context, runID string) (string, error)
	RegisterMCPServer(ctx context.Context, req MCPServerRegistration) error
	StreamEvents(ctx context.Context, onEvent func(SSEEvent)) error
}

// IngestEventRequest mirrors POST /api/v1/events.
type IngestEventRequest struct {
	SpaceID    string         `json:"space_id,omitempty"`
	Visibility string         `json:"visibility,omitempty"`
	Source     string         `json:"source"`
	Identity   string         `json:"identity,omitempty"`
	Kind       string         `json:"kind"`
	DedupKey   string         `json:"dedup_key,omitempty"`
	Summary    string         `json:"summary"`
	Payload    map[string]any `json:"payload,omitempty"`
}

// ThreadInfo captures key fields from ThreadDTO.
type ThreadInfo struct {
	ID      string `json:"id"`
	SpaceID string `json:"space_id"`
	Kind    string `json:"kind"` // "main" | "topic" | "matter"
	State   string `json:"state"`
	Title   string `json:"title"`
}

// TurnInfo captures key fields from TurnDTO.
type TurnInfo struct {
	ID            string `json:"id"`
	ThreadID      string `json:"thread_id"`
	Seq           int64  `json:"seq"`
	UserText      string `json:"user_text"`
	AssistantText string `json:"assistant_text"`
	Status        string `json:"status"`
}

// MatterInfo captures key fields from MatterDTO.
type MatterInfo struct {
	ID       string `json:"id"`
	ThreadID string `json:"thread_id"`
	Title    string `json:"title"`
	State    string `json:"state"`
}

// ChannelBindingPrefsInfo carries Hub-persisted per-channel conversational defaults.
type ChannelBindingPrefsInfo struct {
	Harness            string `json:"harness,omitempty"`
	Model              string `json:"model,omitempty"`
	ShowProcess        *bool  `json:"show_process,omitempty"`
	MultiThreadEnabled *bool  `json:"multi_thread_enabled,omitempty"`
}

// ChannelBindingInfo mirrors ChannelBindingDTO returned by Hub SQLite routing endpoints.
type ChannelBindingInfo struct {
	Channel        string                  `json:"channel"`
	SessionKey     string                  `json:"session_key"`
	ChatID         string                  `json:"chat_id,omitempty"`
	ThreadKey      string                  `json:"thread_key,omitempty"`
	ChatType       string                  `json:"chat_type,omitempty"`
	ActiveThreadID string                  `json:"active_thread_id"`
	Prefs          ChannelBindingPrefsInfo `json:"prefs"`
	UpdatedAt      time.Time               `json:"updated_at"`
}

// RouteInboundChannelRequest mirrors POST /api/v1/channels/route.
type RouteInboundChannelRequest struct {
	Channel         string `json:"channel"`
	SessionKey      string `json:"session_key"`
	ChatID          string `json:"chat_id,omitempty"`
	ThreadKey       string `json:"thread_key,omitempty"`
	ChatType        string `json:"chat_type,omitempty"`
	ParentMessageID string `json:"parent_message_id,omitempty"`
	RootMessageID   string `json:"root_message_id,omitempty"`
	SpaceID         string `json:"space_id,omitempty"`
	P2PMode         string `json:"p2p_mode,omitempty"`
	MaskID          string `json:"mask_id,omitempty"`
	DefaultTitle    string `json:"default_title,omitempty"`
	SourceActor     string `json:"source_actor,omitempty"`
	SourceActorID   string `json:"source_actor_id,omitempty"`
	MessageText     string `json:"message_text,omitempty"`
	HasAttachments  bool   `json:"has_attachments,omitempty"`
	IsSlashCommand  bool   `json:"is_slash_command,omitempty"`
}

// RouteInboundChannelResponse mirrors the resolved Thread and binding returned by Hub.
type RouteInboundChannelResponse struct {
	Thread           ThreadInfo         `json:"thread"`
	Matter           *MatterInfo        `json:"matter,omitempty"`
	Binding          ChannelBindingInfo `json:"binding"`
	MatchedBy        string             `json:"matched_by"`
	DecisionRule     string             `json:"decision_rule,omitempty"`
	RoutingNote      string             `json:"routing_note,omitempty"`
	CreatedNewThread bool               `json:"created_new_thread,omitempty"`
}

// ResetChannelBindingRequest mirrors POST /api/v1/channels/bindings/reset.
type ResetChannelBindingRequest struct {
	Channel       string `json:"channel"`
	SessionKey    string `json:"session_key"`
	ChatID        string `json:"chat_id,omitempty"`
	ThreadKey     string `json:"thread_key,omitempty"`
	ChatType      string `json:"chat_type,omitempty"`
	SpaceID       string `json:"space_id,omitempty"`
	TargetMode    string `json:"target_mode"` // "main" | "new_topic"
	Title         string `json:"title,omitempty"`
	SourceActor   string `json:"source_actor,omitempty"`
	SourceActorID string `json:"source_actor_id,omitempty"`
}

// UpdateChannelBindingPrefsRequest mirrors PATCH /api/v1/channels/bindings.
type UpdateChannelBindingPrefsRequest struct {
	Channel            string  `json:"channel"`
	SessionKey         string  `json:"session_key"`
	ChatID             string  `json:"chat_id,omitempty"`
	ThreadKey          string  `json:"thread_key,omitempty"`
	ChatType           string  `json:"chat_type,omitempty"`
	SpaceID            string  `json:"space_id,omitempty"`
	P2PMode            string  `json:"p2p_mode,omitempty"`
	MaskID             string  `json:"mask_id,omitempty"`
	DefaultTitle       string  `json:"default_title,omitempty"`
	SourceActorID      string  `json:"source_actor_id,omitempty"`
	Harness            *string `json:"harness,omitempty"`
	Model              *string `json:"model,omitempty"`
	ShowProcess        *bool   `json:"show_process,omitempty"`
	MultiThreadEnabled *bool   `json:"multi_thread_enabled,omitempty"`
}

// ChannelBindingThreadInfo mirrors ChannelBindingThreadDTO returned by GET /api/v1/channels/bindings/threads.
type ChannelBindingThreadInfo struct {
	ThreadID     string    `json:"thread_id"`
	Role         string    `json:"role"` // "default" | "candidate"
	Title        string    `json:"title"`
	StatusLine   string    `json:"status_line,omitempty"`
	LastRoutedAt time.Time `json:"last_routed_at"`
	Active       bool      `json:"active"`
}

// ChannelBindingThreadsResponse mirrors ListChannelBindingThreadsResponse.
type ChannelBindingThreadsResponse struct {
	MultiThreadEnabled bool                       `json:"multi_thread_enabled"`
	Threads            []ChannelBindingThreadInfo `json:"threads"`
}

// BindingThreadsHubAPI is an optional HubAPI extension used by Runtime for `/threads`.
type BindingThreadsHubAPI interface {
	ListChannelBindingThreads(ctx context.Context, channel, sessionKey string) (ChannelBindingThreadsResponse, error)
}

// RecordChannelMessageRefRequest mirrors POST /api/v1/channels/message-refs.
type RecordChannelMessageRefRequest struct {
	Channel           string `json:"channel"`
	ExternalMessageID string `json:"external_message_id"`
	ThreadID          string `json:"thread_id"`
	TurnID            string `json:"turn_id,omitempty"`
}

// TranscriptMetaRef mirrors TranscriptMeta on InputAttachmentDTO.
type TranscriptMetaRef struct {
	Status     string `json:"status"`
	Text       string `json:"text,omitempty"`
	Language   string `json:"language,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	Model      string `json:"model,omitempty"`
	Error      string `json:"error,omitempty"`
}

// AttachmentRef mirrors InputAttachmentDTO returned by POST /api/v1/attachments and passed into
// SendThreadTurnRequest without importing internal packages from pkg/plugin.
type AttachmentRef struct {
	ArtifactID       string             `json:"artifact_id"`
	Kind             string             `json:"kind"`
	Name             string             `json:"name"`
	MediaType        string             `json:"media_type"`
	SizeBytes        int64              `json:"size_bytes"`
	SHA256           string             `json:"sha256"`
	Width            int                `json:"width,omitempty"`
	Height           int                `json:"height,omitempty"`
	DurationMS       int64              `json:"duration_ms,omitempty"`
	PosterArtifactID string             `json:"poster_artifact_id,omitempty"`
	FrameArtifactIDs []string           `json:"frame_artifact_ids,omitempty"`
	Transcript       *TranscriptMetaRef `json:"transcript,omitempty"`
	SourceKey        string             `json:"source_key,omitempty"`
	Origin           string             `json:"origin,omitempty"`
	ForwardCount     int                `json:"forward_count,omitempty"`
	ForwardPreview   []string           `json:"forward_preview,omitempty"`
}

// UploadAttachmentRequest streams raw inbound attachment bytes to POST /api/v1/attachments.
type UploadAttachmentRequest struct {
	SpaceID      string
	Name         string
	MediaType    string
	Origin       string
	SourceKey    string
	Data         []byte
	DurationMS   int64
	Transcribe   bool
	ProcessVideo bool
}

// SendThreadTurnRequest mirrors POST /api/v1/threads/{id}/turns.
type SendThreadTurnRequest struct {
	Prompt            string          `json:"prompt"`
	Quoted            *QuotedMessage  `json:"quoted,omitempty"`
	Attachments       []AttachmentRef `json:"attachments,omitempty"`
	HarnessInstanceID string          `json:"harness_instance_id,omitempty"`
	Model             string          `json:"model,omitempty"`
	ReasoningEffort   string          `json:"reasoning_effort,omitempty"`
	Workdir           string          `json:"workdir,omitempty"`
	ReadOnly          bool            `json:"readonly,omitempty"`
	SourceChannel     string          `json:"source_channel,omitempty"`
	SourceActor       string          `json:"source_actor,omitempty"`
	SourceActorID     string          `json:"source_actor_id,omitempty"`
	ChatType          string          `json:"chat_type,omitempty"`
	SourceMessageID   string          `json:"source_message_id,omitempty"`
	ParentMessageID   string          `json:"parent_message_id,omitempty"`
	Origin            string          `json:"origin,omitempty"`
	ShowProcess       *bool           `json:"show_process,omitempty"`
	Interrupt         bool            `json:"interrupt,omitempty"`
}

// SendThreadTurnResponse captures the created Turn/Run or queued per-thread inbox status.
type SendThreadTurnResponse struct {
	Queued         bool     `json:"queued,omitempty"`
	QueuedCount    int      `json:"queued_count,omitempty"`
	ActiveRunState string   `json:"active_run_state,omitempty"`
	Turn           TurnInfo `json:"turn"`
	Run            RunInfo  `json:"run"`
}

// PromoteThreadRequest mirrors POST /api/v1/threads/{id}/promote.
type PromoteThreadRequest struct {
	Title      string `json:"title"`
	Intent     string `json:"intent,omitempty"`
	Fork       bool   `json:"fork,omitempty"`
	OperatorID string `json:"-"` // forwarded via X-Alex-Operator-ID for channel-bound bridge tokens
}

// ExternalAssistantReplyRequest mirrors POST /api/v1/channels/assistant/reply.
type ExternalAssistantReplyRequest struct {
	ChatID        string `json:"chat_id"`
	ChatType      string `json:"chat_type,omitempty"`
	SenderID      string `json:"sender_id"`
	SenderDisplay string `json:"sender_display,omitempty"`
	MessageID     string `json:"message_id,omitempty"`
	Text          string `json:"text"`
}

// ExternalAssistantReplyResponse mirrors ExternalAssistantReplyResponse from Hub.
type ExternalAssistantReplyResponse struct {
	AuditID         string `json:"audit_id"`
	ReplyText       string `json:"reply_text"`
	Verdict         string `json:"verdict"`
	InputLatencyMS  int64  `json:"input_latency_ms"`
	OutputLatencyMS int64  `json:"output_latency_ms"`
	ContextTurns    int    `json:"context_turns"`
}

// ExternalAssistantHubAPI is an optional HubAPI extension used by Runtime when a channel instance
// is configured in whitelist_assistant mode for isolated Tier-2 non-owner replies.
type ExternalAssistantHubAPI interface {
	ExternalAssistantReply(ctx context.Context, req ExternalAssistantReplyRequest) (ExternalAssistantReplyResponse, error)
}

// PromoteThreadResponse captures the promoted Matter and its canonical Thread.
type PromoteThreadResponse struct {
	Matter MatterInfo `json:"matter"`
	Thread ThreadInfo `json:"thread"`
}

// RunInfo captures key fields from RunDTO.
type RunInfo struct {
	ID                string `json:"id"`
	ThreadID          string `json:"thread_id"`
	TurnID            string `json:"turn_id"`
	MatterID          string `json:"matter_id"`
	StepID            string `json:"step_id"`
	NodeID            string `json:"node_id"`
	HarnessInstanceID string `json:"harness_instance_id"`
	Model             string `json:"model"`
	State             string `json:"state"`
	ParkedSessionID   string `json:"parked_session_id"`
}

// NodeSummary captures key fields from NodeDTO.
type NodeSummary struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	State            string            `json:"state"`
	ActiveSlots      int               `json:"active_slots"`
	CapacitySlots    int               `json:"capacity_slots"`
	HarnessInstances []string          `json:"harness_instances"`
	Labels           map[string]string `json:"labels"`
}

// MCPServerRegistration mirrors POST /api/v1/mcp/servers.
type MCPServerRegistration struct {
	Name         string `json:"name"`
	URL          string `json:"url"`
	BearerToken  string `json:"bearer_token,omitempty"`
	ExternalSafe bool   `json:"external_safe"`
}

// LiveCardHubAPI is an optional HubAPI extension used by Runtime to persist and reconcile
// active channel live cards across Hub/Bridge restarts.
type LiveCardHubAPI interface {
	UpsertChannelLiveCard(ctx context.Context, req UpsertChannelLiveCardRequest) (ChannelLiveCardInfo, error)
	UpdateChannelLiveCard(ctx context.Context, id string, req UpdateChannelLiveCardRequest) (ChannelLiveCardInfo, error)
	ReconcileChannelLiveCards(ctx context.Context, channel string) ([]ReconciledChannelLiveCard, error)
}

// ChannelLiveCardInfo mirrors ChannelLiveCardDTO returned by Hub live-card endpoints.
type ChannelLiveCardInfo struct {
	ID                  string     `json:"id"`
	Channel             string     `json:"channel"`
	SessionKey          string     `json:"session_key"`
	ChatID              string     `json:"chat_id,omitempty"`
	ThreadKey           string     `json:"thread_key,omitempty"`
	ChatType            string     `json:"chat_type,omitempty"`
	SubjectKind         string     `json:"subject_kind"` // "turn" | "matter"
	ThreadID            string     `json:"thread_id,omitempty"`
	TurnID              string     `json:"turn_id,omitempty"`
	MatterID            string     `json:"matter_id,omitempty"`
	OriginMessageID     string     `json:"origin_message_id,omitempty"`
	CurrentRunID        string     `json:"current_run_id,omitempty"`
	ShowProcess         bool       `json:"show_process"`
	Title               string     `json:"title,omitempty"`
	NodeID              string     `json:"node_id,omitempty"`
	Harness             string     `json:"harness,omitempty"`
	Model               string     `json:"model,omitempty"`
	WebURL              string     `json:"web_url,omitempty"`
	RenderStateJSON     string     `json:"render_state_json"`
	LastRenderedVersion int64      `json:"last_rendered_version"`
	StartedAt           time.Time  `json:"started_at"`
	SettledAt           *time.Time `json:"settled_at,omitempty"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// UpsertChannelLiveCardRequest mirrors POST /api/v1/channels/live-cards.
type UpsertChannelLiveCardRequest struct {
	Channel             string     `json:"channel"`
	SessionKey          string     `json:"session_key"`
	ChatID              string     `json:"chat_id,omitempty"`
	ThreadKey           string     `json:"thread_key,omitempty"`
	ChatType            string     `json:"chat_type,omitempty"`
	SubjectKind         string     `json:"subject_kind"` // "turn" | "matter"
	ThreadID            string     `json:"thread_id,omitempty"`
	TurnID              string     `json:"turn_id,omitempty"`
	MatterID            string     `json:"matter_id,omitempty"`
	OriginMessageID     string     `json:"origin_message_id,omitempty"`
	CurrentRunID        string     `json:"current_run_id,omitempty"`
	ShowProcess         *bool      `json:"show_process,omitempty"`
	Title               string     `json:"title,omitempty"`
	NodeID              string     `json:"node_id,omitempty"`
	Harness             string     `json:"harness,omitempty"`
	Model               string     `json:"model,omitempty"`
	WebURL              string     `json:"web_url,omitempty"`
	RenderStateJSON     string     `json:"render_state_json,omitempty"`
	LastRenderedVersion *int64     `json:"last_rendered_version,omitempty"`
	StartedAt           *time.Time `json:"started_at,omitempty"`
}

// UpdateChannelLiveCardRequest mirrors PATCH /api/v1/channels/live-cards/{id}.
type UpdateChannelLiveCardRequest struct {
	CurrentRunID        *string `json:"current_run_id,omitempty"`
	NodeID              *string `json:"node_id,omitempty"`
	Harness             *string `json:"harness,omitempty"`
	Model               *string `json:"model,omitempty"`
	RenderStateJSON     *string `json:"render_state_json,omitempty"`
	LastRenderedVersion *int64  `json:"last_rendered_version,omitempty"`
	Settled             *bool   `json:"settled,omitempty"`
}

// ReconciledChannelLiveCard mirrors ReconciledChannelLiveCardDTO from GET /api/v1/channels/live-cards/reconcile.
type ReconciledChannelLiveCard struct {
	Card         ChannelLiveCardInfo `json:"card"`
	Phase        string              `json:"phase"` // "running" | "waiting_decision" | "verifying" | "completed" | "failed" | "canceled"
	CurrentRunID string              `json:"current_run_id,omitempty"`
	NodeID       string              `json:"node_id,omitempty"`
	Harness      string              `json:"harness,omitempty"`
	Model        string              `json:"model,omitempty"`
	FinalText    string              `json:"final_text,omitempty"`
	ErrorCode    string              `json:"error_code,omitempty"`
	ErrorMessage string              `json:"error_message,omitempty"`
	TokensIn     int64               `json:"tokens_in,omitempty"`
	TokensOut    int64               `json:"tokens_out,omitempty"`
	CostUSD      float64             `json:"cost_usd,omitempty"`
	FinishedAt   *time.Time          `json:"finished_at,omitempty"`
}

// SSEEvent represents one decoded Server-Sent Event frame from GET /api/v1/events/stream.
type SSEEvent struct {
	Event string         `json:"event"`
	Data  map[string]any `json:"data"`
}

// HubClient implements HubAPI over HTTP and SSE using Bearer token auth.
type HubClient struct {
	baseURL    string
	token      string
	httpClient *http.Client
	sseClient  *http.Client
}

// NewHubClient constructs a HubClient pointing at baseURL (e.g. http://127.0.0.1:9740).
func NewHubClient(baseURL, bearerToken string) *HubClient {
	return &HubClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(bearerToken),
		httpClient: &http.Client{
			Timeout: defaultHubHTTPTimeout,
		},
		sseClient: &http.Client{
			Timeout: 0, // long-lived SSE stream; bounded via request context
		},
	}
}

// BaseURL returns the normalized Hub base URL.
func (c *HubClient) BaseURL() string {
	return c.baseURL
}

// IngestEvent posts a normalized event into the Hub Event Bus.
func (c *HubClient) IngestEvent(ctx context.Context, req IngestEventRequest) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/events", req, nil)
}

// RouteInboundChannel resolves an inbound IM locus to its Hub-managed Thread and binding.
func (c *HubClient) RouteInboundChannel(ctx context.Context, req RouteInboundChannelRequest) (RouteInboundChannelResponse, error) {
	var out RouteInboundChannelResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/channels/route", req, &out)
	return out, err
}

// ResetChannelBinding rebinds a channel locus to the Space main Thread or a fresh topic Thread.
func (c *HubClient) ResetChannelBinding(ctx context.Context, req ResetChannelBindingRequest) (RouteInboundChannelResponse, error) {
	var out RouteInboundChannelResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/channels/bindings/reset", req, &out)
	return out, err
}

// UpdateChannelBindingPrefs persists per-channel harness/model/process preferences on Hub.
func (c *HubClient) UpdateChannelBindingPrefs(ctx context.Context, req UpdateChannelBindingPrefsRequest) (ChannelBindingInfo, error) {
	var out ChannelBindingInfo
	err := c.doJSON(ctx, http.MethodPatch, "/api/v1/channels/bindings", req, &out)
	return out, err
}

// ListChannelBindings fetches Hub-persisted bindings owned by channel.
func (c *HubClient) ListChannelBindings(ctx context.Context, channel string) ([]ChannelBindingInfo, error) {
	var out []ChannelBindingInfo
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/channels/bindings?channel="+url.QueryEscape(channel), nil, &out)
	return out, err
}

// ListChannelBindingThreads lists open threads participating in (channel, sessionKey) for `/threads`.
func (c *HubClient) ListChannelBindingThreads(ctx context.Context, channel, sessionKey string) (ChannelBindingThreadsResponse, error) {
	var out ChannelBindingThreadsResponse
	q := "/api/v1/channels/bindings/threads?channel=" + url.QueryEscape(channel) + "&session_key=" + url.QueryEscape(sessionKey)
	err := c.doJSON(ctx, http.MethodGet, q, nil, &out)
	return out, err
}

// RecordChannelMessageRef stores an external message/card ID mapped to threadID/turnID for citation routing.
func (c *HubClient) RecordChannelMessageRef(ctx context.Context, req RecordChannelMessageRefRequest) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/channels/message-refs", req, nil)
}

// UpsertChannelLiveCard creates or updates an active Hub-persisted channel live-card row.
func (c *HubClient) UpsertChannelLiveCard(ctx context.Context, req UpsertChannelLiveCardRequest) (ChannelLiveCardInfo, error) {
	var out ChannelLiveCardInfo
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/channels/live-cards", req, &out)
	return out, err
}

// UpdateChannelLiveCard patches opaque render state, current run, rendered version, or settlement on a live card.
func (c *HubClient) UpdateChannelLiveCard(ctx context.Context, id string, req UpdateChannelLiveCardRequest) (ChannelLiveCardInfo, error) {
	var out ChannelLiveCardInfo
	path := "/api/v1/channels/live-cards/" + url.PathEscape(id)
	err := c.doJSON(ctx, http.MethodPatch, path, req, &out)
	return out, err
}

// ReconcileChannelLiveCards fetches all unsettled live cards for channel hydrated with authoritative Hub status.
func (c *HubClient) ReconcileChannelLiveCards(ctx context.Context, channel string) ([]ReconciledChannelLiveCard, error) {
	var out struct {
		Cards []ReconciledChannelLiveCard `json:"cards"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/channels/live-cards/reconcile?channel="+url.QueryEscape(channel), nil, &out)
	return out.Cards, err
}

// SendThreadTurn creates a Turn inside threadID and dispatches its Run on Hub.
func (c *HubClient) SendThreadTurn(ctx context.Context, threadID string, req SendThreadTurnRequest) (SendThreadTurnResponse, error) {
	var out SendThreadTurnResponse
	path := "/api/v1/threads/" + url.PathEscape(threadID) + "/turns"
	err := c.doJSON(ctx, http.MethodPost, path, req, &out)
	return out, err
}

// PromoteThreadToMatter promotes or forks threadID into a tracked Matter on Hub.
func (c *HubClient) PromoteThreadToMatter(ctx context.Context, threadID string, req PromoteThreadRequest) (PromoteThreadResponse, error) {
	var out PromoteThreadResponse
	path := "/api/v1/threads/" + url.PathEscape(threadID) + "/promote"
	var headers map[string]string
	if cleanOp := strings.TrimSpace(req.OperatorID); cleanOp != "" {
		headers = map[string]string{"X-Alex-Operator-ID": cleanOp}
	}
	err := c.doJSONWithHeaders(ctx, http.MethodPost, path, headers, req, &out)
	return out, err
}

// ExternalAssistantReply forwards a verified non-owner message to Hub's isolated Tier-2 whitelist
// assistant pipeline (POST /api/v1/channels/assistant/reply).
func (c *HubClient) ExternalAssistantReply(ctx context.Context, req ExternalAssistantReplyRequest) (ExternalAssistantReplyResponse, error) {
	var out ExternalAssistantReplyResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/channels/assistant/reply", req, &out)
	return out, err
}

// CancelRun requests cancellation of an active Run, forwarding verified operatorID for channel-bound tokens.
func (c *HubClient) CancelRun(ctx context.Context, runID, operatorID string) error {
	path := "/api/v1/runs/" + url.PathEscape(runID) + "/cancel"
	var headers map[string]string
	if cleanOp := strings.TrimSpace(operatorID); cleanOp != "" {
		headers = map[string]string{"X-Alex-Operator-ID": cleanOp}
	}
	return c.doJSONWithHeaders(ctx, http.MethodPost, path, headers, nil, nil)
}

// ResolveGate resolves an open human-in-the-loop Gate, forwarding verified operatorID for channel-bound tokens.
func (c *HubClient) ResolveGate(ctx context.Context, gateID, chosenOption, note, operatorID string) error {
	path := "/api/v1/gates/" + url.PathEscape(gateID) + "/resolve"
	body := map[string]string{
		"chosen_option": chosenOption,
		"note":          note,
	}
	if cleanOp := strings.TrimSpace(operatorID); cleanOp != "" {
		body["operator_id"] = cleanOp
	}
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// ListNodes returns registered execution Nodes and their online status.
func (c *HubClient) ListNodes(ctx context.Context) ([]NodeSummary, error) {
	var out []NodeSummary
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/nodes", nil, &out)
	return out, err
}

// GetRunTranscript fetches the raw NDJSON transcript for runID and extracts the last assistant text.
func (c *HubClient) GetRunTranscript(ctx context.Context, runID string) (text string, retErr error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/v1/runs/"+url.PathEscape(runID)+"/transcript", nil)
	if err != nil {
		return "", err
	}
	c.applyAuth(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("hub.transcript(%s): %w", runID, err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("hub.transcript.close(%s): %w", runID, closeErr)
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHubResponseBytes))
	if err != nil {
		return "", fmt.Errorf("hub.transcript.read(%s): %w", runID, err)
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("hub.transcript(%s): status %d: %s", runID, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return extractLastAssistantTextFromTranscript(string(raw)), nil
}

// RegisterMCPServer registers an external Streamable HTTP MCP server onto Hub's /mcp gateway.
func (c *HubClient) RegisterMCPServer(ctx context.Context, req MCPServerRegistration) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/mcp/servers", req, nil)
}

// StreamEvents subscribes to GET /api/v1/events/stream with automatic exponential-backoff reconnection.
func (c *HubClient) StreamEvents(ctx context.Context, onEvent func(SSEEvent)) error {
	backoff := sseInitialBackoff
	connectedOnce := false
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		wasConnected, err := c.streamOnce(ctx, connectedOnce, onEvent)
		if wasConnected {
			connectedOnce = true
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil || wasConnected {
			backoff = sseInitialBackoff
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff = min(backoff*2, sseMaxBackoff)
	}
}

func (c *HubClient) streamOnce(ctx context.Context, isReconnect bool, onEvent func(SSEEvent)) (connected bool, retErr error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/v1/events/stream", nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "text/event-stream")
	c.applyAuth(req)
	resp, err := c.sseClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("hub.sse.connect: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("hub.sse.close: %w", closeErr)
		}
	}()
	if resp.StatusCode != http.StatusOK {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if readErr != nil {
			return false, fmt.Errorf("hub.sse.status %d (body read failed: %w)", resp.StatusCode, readErr)
		}
		return false, fmt.Errorf("hub.sse.status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	connected = true
	reason := "sse_connected"
	if isReconnect {
		reason = "sse_reconnected"
	}
	onEvent(SSEEvent{
		Event: "system.resync",
		Data:  map[string]any{"reason": reason},
	})

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), maxSSEScannerLineBytes)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" {
			continue
		}
		var ev SSEEvent
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			continue
		}
		onEvent(ev)
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return connected, fmt.Errorf("hub.sse.read: %w", err)
	}
	return connected, nil
}

func (c *HubClient) doJSON(ctx context.Context, method, path string, in, out any) error {
	return c.doJSONWithHeaders(ctx, method, path, nil, in, out)
}

func (c *HubClient) doJSONWithHeaders(ctx context.Context, method, path string, headers map[string]string, in, out any) (retErr error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("hub.marshal(%s %s): %w", method, path, err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	c.applyAuth(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("hub.request(%s %s): %w", method, path, err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("hub.close(%s %s): %w", method, path, closeErr)
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHubResponseBytes))
	if err != nil {
		return fmt.Errorf("hub.read(%s %s): %w", method, path, err)
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("hub.%s %s failed (%d): %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("hub.unmarshal(%s %s): %w", method, path, err)
		}
	}
	return nil
}

func (c *HubClient) applyAuth(req *http.Request) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
}

// UploadAttachment uploads one inbound media payload via multipart POST /api/v1/attachments.
func (c *HubClient) UploadAttachment(ctx context.Context, in UploadAttachmentRequest) (out AttachmentRef, retErr error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	writeField := func(k, v string) error {
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return mw.WriteField(k, v)
	}
	if err := writeField("space_id", in.SpaceID); err != nil {
		return out, fmt.Errorf("hub.upload_attachment.field(space_id): %w", err)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "attachment.bin"
	}
	if err := writeField("name", name); err != nil {
		return out, fmt.Errorf("hub.upload_attachment.field(name): %w", err)
	}
	if err := writeField("media_type", in.MediaType); err != nil {
		return out, fmt.Errorf("hub.upload_attachment.field(media_type): %w", err)
	}
	if err := writeField("origin", in.Origin); err != nil {
		return out, fmt.Errorf("hub.upload_attachment.field(origin): %w", err)
	}
	if err := writeField("source_key", in.SourceKey); err != nil {
		return out, fmt.Errorf("hub.upload_attachment.field(source_key): %w", err)
	}
	if in.DurationMS > 0 {
		if err := writeField("duration_ms", fmt.Sprintf("%d", in.DurationMS)); err != nil {
			return out, fmt.Errorf("hub.upload_attachment.field(duration_ms): %w", err)
		}
	}
	partHeader := make(textproto.MIMEHeader)
	safeName := strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(name)
	partHeader.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, safeName))
	ct := strings.TrimSpace(in.MediaType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	partHeader.Set("Content-Type", ct)
	part, err := mw.CreatePart(partHeader)
	if err != nil {
		return out, fmt.Errorf("hub.upload_attachment.part: %w", err)
	}
	if _, err := part.Write(in.Data); err != nil {
		return out, fmt.Errorf("hub.upload_attachment.write: %w", err)
	}
	if err := mw.Close(); err != nil {
		return out, fmt.Errorf("hub.upload_attachment.close_writer: %w", err)
	}

	endpoint := c.baseURL + "/api/v1/attachments"
	q := url.Values{}
	if in.Transcribe {
		q.Set("transcribe", "1")
	}
	if in.ProcessVideo {
		q.Set("process", "1")
	}
	if encoded := q.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	c.applyAuth(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return out, fmt.Errorf("hub.upload_attachment.request: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("hub.upload_attachment.close: %w", closeErr)
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHubResponseBytes))
	if err != nil {
		return out, fmt.Errorf("hub.upload_attachment.read: %w", err)
	}
	if resp.StatusCode >= 300 {
		return out, fmt.Errorf("hub.upload_attachment failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("hub.upload_attachment.unmarshal: %w", err)
	}
	return out, nil
}

func extractLastAssistantTextFromTranscript(raw string) string {
	var last string
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if res, ok := entry["result"].(map[string]any); ok {
			if resp, ok := res["response"].(string); ok && strings.TrimSpace(resp) != "" {
				last = strings.TrimSpace(resp)
				continue
			}
		}
		if resp, ok := entry["result"].(string); ok && strings.TrimSpace(resp) != "" {
			last = strings.TrimSpace(resp)
			continue
		}
		if msg, ok := entry["message"].(map[string]any); ok {
			if blocks, ok := msg["content"].([]any); ok {
				var b strings.Builder
				for _, blk := range blocks {
					m, ok := blk.(map[string]any)
					if !ok || m["type"] != "text" {
						continue
					}
					if s, ok := m["text"].(string); ok && s != "" {
						if b.Len() > 0 {
							b.WriteByte('\n')
						}
						b.WriteString(s)
					}
				}
				if s := strings.TrimSpace(b.String()); s != "" {
					last = s
				}
			}
		}
		if item, ok := entry["item"].(map[string]any); ok {
			if s, ok := item["text"].(string); ok && strings.TrimSpace(s) != "" {
				last = strings.TrimSpace(s)
			}
		}
	}
	return last
}
