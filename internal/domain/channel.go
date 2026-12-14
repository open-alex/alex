package domain

import (
	"context"
	"strings"
	"time"
)

// ReservedChannelSecretSpace isolates encrypted channel plugin credentials inside Vault
// so agent MCP tools (alex_secret_list / alex_secret_use) and general Vault listings never expose them.
const ReservedChannelSecretSpace = "_system_channels"

// ReservedMCPSecretSpace isolates encrypted external MCP upstream credentials (bearer tokens / query auth)
// inside Vault so neither SQLite nor agent Vault tools can ever access them.
const ReservedMCPSecretSpace = "_system_mcp"

// MCPSecretName builds the Vault secret name for an external MCP server's encrypted credentials.
func MCPSecretName(serverID string) string {
	return "mcp." + strings.TrimSpace(serverID) + ".auth"
}

// IsReservedSecretSpace reports whether spaceID is reserved for internal Hub credentials.
func IsReservedSecretSpace(spaceID string) bool {
	return strings.HasPrefix(strings.TrimSpace(spaceID), "_")
}

// ChannelSecretName builds the Vault secret name for a channel plugin instance field.
func ChannelSecretName(pluginID, instanceKey, fieldKey string) string {
	return strings.TrimSpace(pluginID) + "." + strings.TrimSpace(instanceKey) + "." + strings.TrimSpace(fieldKey)
}

// ChannelHubTokenSecretKey is the reserved field key storing the instance's encrypted Hub Bearer token.
const ChannelHubTokenSecretKey = "_hub_token"

// ChannelMode determines whether a channel plugin instance is hosted inside Alex Hub's
// built-in plugin supervisor or connected remotely as an external bridge process.
type ChannelMode string

const (
	// ChannelModeManaged runs a built-in plugin via pkg/plugin.Runtime supervised by the Hub binary.
	ChannelModeManaged ChannelMode = "managed"
	// ChannelModeExternal connects a standalone remote bridge process over HTTP/SSE with an issued token.
	ChannelModeExternal ChannelMode = "external"
)

// ChannelStatus reflects the live connectivity state of a channel plugin instance.
type ChannelStatus string

// Lifecycle status constants for channel plugin instances.
const (
	ChannelStatusStopped   ChannelStatus = "stopped"
	ChannelStatusStarting  ChannelStatus = "starting"
	ChannelStatusConnected ChannelStatus = "connected"
	ChannelStatusError     ChannelStatus = "error"
)

// ChannelAccessPolicy controls how a channel instance treats non-owner inbound messages.
type ChannelAccessPolicy string

const (
	// ChannelAccessOwnerOnly (default, fail-closed) only allows the verified instance owner.
	ChannelAccessOwnerOnly ChannelAccessPolicy = "owner_only"
	// ChannelAccessWhitelistAssistant enables controlled whitelist assistant replies for non-owners (A11).
	ChannelAccessWhitelistAssistant ChannelAccessPolicy = "whitelist_assistant"
)

// NormalizeChannelAccessPolicy normalizes and defaults unknown/empty policies fail-closed to owner_only.
func NormalizeChannelAccessPolicy(raw ChannelAccessPolicy) ChannelAccessPolicy {
	switch ChannelAccessPolicy(strings.ToLower(strings.TrimSpace(string(raw)))) {
	case ChannelAccessWhitelistAssistant:
		return ChannelAccessWhitelistAssistant
	case ChannelAccessOwnerOnly:
		return ChannelAccessOwnerOnly
	default:
		return ChannelAccessOwnerOnly
	}
}

// SenderTrust records Hub-authoritative speaker verification for a turn or execution.
type SenderTrust string

const (
	// SenderTrustOwner marks turns verified by Hub as originating from the workspace owner.
	SenderTrustOwner SenderTrust = "owner"
	// SenderTrustExternal marks turns originating from a non-owner external channel speaker.
	SenderTrustExternal SenderTrust = "external"
	// SenderTrustSystem marks turns generated deterministically by Hub internal flows (timers, gates, delegation).
	SenderTrustSystem SenderTrust = "system"
)

// Audience records the visibility audience of the chat/surface receiving replies for a turn or matter.
type Audience string

const (
	// AudienceOwnerPrivate indicates a private 1:1 owner surface (Web, Owner P2P, or owner-only group).
	AudienceOwnerPrivate Audience = "owner_private"
	// AudienceSharedGroup indicates a multi-member group chat visible to non-owners.
	AudienceSharedGroup Audience = "shared_group"
	// AudienceExternalPerson indicates a 1:1 chat with an external non-owner speaker.
	AudienceExternalPerson Audience = "external_person"
)

// NormalizeAudience normalizes audience values; empty defaults to AudienceOwnerPrivate only for internal callers.
func NormalizeAudience(raw Audience) Audience {
	switch Audience(strings.ToLower(strings.TrimSpace(string(raw)))) {
	case AudienceSharedGroup:
		return AudienceSharedGroup
	case AudienceExternalPerson:
		return AudienceExternalPerson
	case AudienceOwnerPrivate:
		return AudienceOwnerPrivate
	default:
		return ""
	}
}

// IsSensitiveGateKind reports whether a Gate kind carries privileged authorization (secrets,
// high-risk tools, permissions, merges, budgets, or external sends) that must ONLY be delivered
// to the verified Owner's private DM and never into shared group or non-owner chats.
func IsSensitiveGateKind(kind GateKind) bool {
	switch kind {
	case GateKindSecretGrant,
		GateKindHighRiskTool,
		GateKindPermissionRequest,
		GateKindCodeMerge,
		GateKindBudgetCap,
		GateKindOutboundSend,
		GateKindMitigation:
		return true
	case GateKindDesignConfirm,
		GateKindHumanQuestion,
		GateKindExternalInquiry:
		return false
	default:
		return false
	}
}

// ChannelInstance persists vendor-agnostic configuration and runtime status for one channel bot instance.
// Multiple instances may share the same PluginID (e.g. personal and work bots) via unique InstanceKey.
// Sensitive fields (such as app_secret) are never stored in ConfigJSON; they live encrypted in Vault.
type ChannelInstance struct {
	ID                string
	TenantID          string
	OwnerUserID       string
	PluginID          string
	InstanceKey       string
	DisplayName       string
	MaskID            string
	Mode              ChannelMode
	Enabled           bool
	OwnerExternalID   string
	AccessPolicy      ChannelAccessPolicy
	NonOwnerReplyText string
	ConfigJSON        []byte
	HubTokenID        string
	Status            ChannelStatus
	LastError         string
	LastHeartbeatAt   *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// SourceChannelTag returns the canonical provenance tag persisted on Matters and Gate SSE events.
func (c ChannelInstance) SourceChannelTag() string {
	if strings.TrimSpace(c.InstanceKey) == "" {
		return strings.TrimSpace(c.PluginID)
	}
	return strings.TrimSpace(c.PluginID) + ":" + strings.TrimSpace(c.InstanceKey)
}

// ChannelFieldOption describes one selectable option for an enum plugin config field.
type ChannelFieldOption struct {
	Value string
	Label string
}

// ChannelFieldSpec declaratively describes one configurable field of a channel plugin.
type ChannelFieldSpec struct {
	Key         string
	Label       string
	Kind        string // text | secret | select | bool
	Required    bool
	Placeholder string
	Description string
	Default     string
	Options     []ChannelFieldOption
}

// ChannelPluginDescriptor advertises a registered built-in channel plugin without leaking vendor code into core.
type ChannelPluginDescriptor struct {
	ID             string
	Name           string
	Version        string
	Description    string
	Builtin        bool
	SupportsWizard bool
	Capabilities   []string
	Fields         []ChannelFieldSpec
}

// ChannelWizardSession carries an active one-click/QR bot registration session.
type ChannelWizardSession struct {
	SessionID   string
	PluginID    string
	CreateURL   string
	UserCode    string
	ExpiresAt   time.Time
	IntervalSec int
}

// ChannelWizardPollResult represents one non-blocking poll check against an external registration endpoint.
// Secret values stay strictly server-side and are sealed directly into Vault by the server/controller.
type ChannelWizardPollResult struct {
	Status     string // pending | completed | expired | error
	Message    string
	Config     map[string]any
	Secrets    map[string]string
	BotName    string
	BotOpenID  string
	InstanceID string
}

// ChannelTestResult summarizes a connectivity / preview-card check for a channel instance.
type ChannelTestResult struct {
	OK        bool
	BotName   string
	BotOpenID string
	MessageID string
	Detail    string
}

// ChannelLiveStats overlays live in-memory metrics for a managed built-in plugin instance.
type ChannelLiveStats struct {
	Status        ChannelStatus
	LastError     string
	BindingCount  int
	LastHeartbeat *time.Time
}

// ChannelController is a narrow composition-root port injected into internal/server by cmd/alex
// so the Hub kernel never imports bridges/* or pkg/plugin directly.
type ChannelController interface {
	ListPlugins() []ChannelPluginDescriptor
	HasPlugin(pluginID string) bool
	PluginIcon(pluginID, variant string) (contentType string, data []byte, ok bool)
	InstanceIconVariant(pluginID string, cfg map[string]any) string
	LiveStats(instanceID string) (ChannelLiveStats, bool)
	SyncInstance(ctx context.Context, inst ChannelInstance) error
	StopInstance(ctx context.Context, instanceID string) error
	TestInstance(ctx context.Context, inst ChannelInstance, sendPreview bool, targetOpenID string) (ChannelTestResult, error)
	StartWizard(ctx context.Context, pluginID, botName string) (ChannelWizardSession, error)
	PollWizard(ctx context.Context, pluginID, sessionID string) (ChannelWizardPollResult, error)
	SecretKeys(pluginID string) []string
	SetDefaultWebURL(webURL string)
}

// HubSettingsPersister updates non-secret runtime settings in config.toml atomically.
type HubSettingsPersister interface {
	SaveRuntimeSettings(publicWebURL string, maxRun, maxMatter, maxDaily float64) error
	SaveTriageConfig(cfg TriageConfig) error
	SaveMediaConfig(cfg MediaConfig) error
}
