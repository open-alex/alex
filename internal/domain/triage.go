package domain

import (
	"fmt"
	"strings"
	"time"
)

// TriageMode controls how Front-Desk classifies unanchored user input on the main Thread.
type TriageMode string

// TriageMode values allow explicit privacy and fallback control per Hub or Space.
const (
	TriageModeAuto        TriageMode = "auto"          // use Jev when configured, else local small model, else heuristic
	TriageModeJevAndLocal TriageMode = "jev_and_local" // Jev System-1 classification + local small model text helpers
	TriageModeLocalOnly   TriageMode = "local_only"    // strictly local OpenAI-compatible model (no cloud calls)
	TriageModeOff         TriageMode = "off"           // disable automatic triage (direct send on main thread)
)

// ValidateTriageMode checks whether m is a supported TriageMode.
func ValidateTriageMode(m TriageMode) error {
	switch m {
	case "", TriageModeAuto, TriageModeJevAndLocal, TriageModeLocalOnly, TriageModeOff:
		return nil
	default:
		return ErrInvalidInput
	}
}

// TriageLane identifies which of the Front-Desk execution lanes handled an inbound message.
type TriageLane string

// TriageLane values define the deterministic five-lane + Layer-0 direct-route outcomes.
const (
	TriageLaneDirectRoute   TriageLane = "direct_route"    // Layer 0: explicit @topic target (0ms, bypasses classifier)
	TriageLaneDirectAnswer  TriageLane = "direct_answer"   // Lane 1: lightweight Q&A answered inline without creating a stream
	TriageLaneReadStatus    TriageLane = "read_status"     // Lane 2: status inquiry answered from snapshot without waking worker
	TriageLaneOneShotLookup TriageLane = "one_shot_lookup" // Lane 3: ephemeral read-only lookup posted inline (not in sidebar)
	TriageLaneRouteStream   TriageLane = "route_stream"    // Lane 4a: high-confidence follow-up routed to an existing stream
	TriageLaneDisambiguate  TriageLane = "disambiguate"    // Lane 4b: high-entropy match paused for 1-click user choice
	TriageLaneSpawnStreams  TriageLane = "spawn_streams"   // Lane 5: 1..N concurrent living streams spawned in background
	TriageLaneCrystallize   TriageLane = "crystallize"     // Auto-crystallized after 3 focused turns in Front-Desk
)

// TriageRuleMatchKind defines how a Layer-0 custom rule matches inbound Front-Desk input.
type TriageRuleMatchKind string

// TriageRuleMatchKind values support deterministic 0ms matching before any LLM call.
const (
	TriageRuleMatchKeywordAny    TriageRuleMatchKind = "keyword_any"
	TriageRuleMatchPrefix        TriageRuleMatchKind = "prefix"
	TriageRuleMatchSourceChannel TriageRuleMatchKind = "source_channel"
)

// TriageRuleAction defines the deterministic routing action taken when a custom rule matches.
type TriageRuleAction string

// TriageRuleAction values govern Layer-0 custom routing outcomes.
const (
	TriageRuleActionRouteThread         TriageRuleAction = "route_thread"
	TriageRuleActionDirectAnswer        TriageRuleAction = "direct_answer"
	TriageRuleActionForceSpaceReadOnly  TriageRuleAction = "force_space_readonly"
	TriageRuleActionSpawnWithCapability TriageRuleAction = "spawn_with_capability"
)

// TriageRule is a user-editable 0ms Layer-0 rule evaluated in order before System-1 models.
type TriageRule struct {
	ID                 string              `json:"id" toml:"id"`
	Name               string              `json:"name,omitempty" toml:"name,omitempty"`
	Enabled            bool                `json:"enabled" toml:"enabled"`
	MatchKind          TriageRuleMatchKind `json:"match_kind" toml:"match_kind"`
	MatchValue         string              `json:"match_value" toml:"match_value"`
	Action             TriageRuleAction    `json:"action" toml:"action"`
	TargetThread       string              `json:"target_thread,omitempty" toml:"target_thread,omitempty"`
	TargetSpace        string              `json:"target_space,omitempty" toml:"target_space,omitempty"`
	TargetCapabilityID string              `json:"target_capability_id,omitempty" toml:"target_capability_id,omitempty"`
}

// ValidateTriageRule ensures a custom Layer-0 rule has valid match/action semantics.
func ValidateTriageRule(r TriageRule) error {
	switch r.MatchKind {
	case TriageRuleMatchKeywordAny, TriageRuleMatchPrefix, TriageRuleMatchSourceChannel:
	default:
		return fmt.Errorf("invalid triage rule match_kind %q: %w", r.MatchKind, ErrInvalidInput)
	}
	if strings.TrimSpace(r.MatchValue) == "" {
		return fmt.Errorf("triage rule match_value is required: %w", ErrInvalidInput)
	}
	switch r.Action {
	case TriageRuleActionRouteThread:
		if strings.TrimSpace(r.TargetThread) == "" {
			return fmt.Errorf("route_thread rule requires target_thread: %w", ErrInvalidInput)
		}
	case TriageRuleActionDirectAnswer:
	case TriageRuleActionForceSpaceReadOnly:
		if strings.TrimSpace(r.TargetSpace) == "" {
			return fmt.Errorf("force_space_readonly rule requires target_space: %w", ErrInvalidInput)
		}
	case TriageRuleActionSpawnWithCapability:
		if strings.TrimSpace(r.TargetCapabilityID) == "" {
			return fmt.Errorf("spawn_with_capability rule requires target_capability_id: %w", ErrInvalidInput)
		}
	default:
		return fmt.Errorf("invalid triage rule action %q: %w", r.Action, ErrInvalidInput)
	}
	return nil
}

// TriageConfig holds non-secret Front-Desk System-1, helper fast-model, and Layer-0 rule settings.
// API keys (JEV_API_KEY, LOCAL_LLM_API_KEY) are stored exclusively in Vault SecretStore.
type TriageConfig struct {
	Mode                  TriageMode            `json:"mode" toml:"mode"`
	JevURL                string                `json:"jev_url,omitempty" toml:"jev_url,omitempty"`
	JevModel              string                `json:"jev_model,omitempty" toml:"jev_model,omitempty"`
	LocalURL              string                `json:"local_url,omitempty" toml:"local_url,omitempty"`
	LocalModel            string                `json:"local_model,omitempty" toml:"local_model,omitempty"`
	TimeoutMS             int                   `json:"timeout_ms,omitempty" toml:"timeout_ms,omitempty"`
	DisambiguateThreshold float64               `json:"disambiguate_threshold,omitempty" toml:"disambiguate_threshold,omitempty"`
	AutoCrystallizeTurns  *int                  `json:"auto_crystallize_turns,omitempty" toml:"auto_crystallize_turns,omitempty"`
	AutoSedimentDisabled  bool                  `json:"auto_sediment_disabled,omitempty" toml:"auto_sediment_disabled,omitempty"`
	Rules                 []TriageRule          `json:"rules,omitempty" toml:"rules,omitempty"`
	SpaceModes            map[string]TriageMode `json:"space_modes,omitempty" toml:"space_modes,omitempty"`
}

// EffectiveDisambiguateThreshold returns the configured high-confidence routing floor (default 0.65).
func (c TriageConfig) EffectiveDisambiguateThreshold() float64 {
	if c.DisambiguateThreshold >= 0.40 && c.DisambiguateThreshold <= 0.95 {
		return c.DisambiguateThreshold
	}
	return 0.65
}

// EffectiveAutoCrystallizeTurns returns the consecutive direct-turn threshold for auto-crystallization.
// Returns 0 when explicitly disabled; defaults to 3 when unset.
func (c TriageConfig) EffectiveAutoCrystallizeTurns() int {
	if c.AutoCrystallizeTurns == nil {
		return 3
	}
	if *c.AutoCrystallizeTurns <= 0 {
		return 0
	}
	return *c.AutoCrystallizeTurns
}

// EffectiveMode returns the effective TriageMode for spaceID.
func (c TriageConfig) EffectiveMode(spaceID string) TriageMode {
	if spaceID != "" && len(c.SpaceModes) > 0 {
		if m, ok := c.SpaceModes[spaceID]; ok && m != "" {
			return m
		}
	}
	if c.Mode != "" {
		return c.Mode
	}
	return TriageModeAuto
}

// TriageProbability represents one calibrated probability score surfaced in the collapsed trace drawer.
type TriageProbability struct {
	Label string  `json:"label"`
	Prob  float64 `json:"prob"`
}

// TriageTrace captures auditable System-1 classification telemetry (collapsed by default in UI).
type TriageTrace struct {
	Layer          string              `json:"layer"`
	Backend        string              `json:"backend"`
	LatencyMS      int64               `json:"latency_ms"`
	Decision       string              `json:"decision"`
	Probs          []TriageProbability `json:"probs,omitempty"`
	FallbackReason string              `json:"fallback_reason,omitempty"`
}

// TriageDisambiguationOption represents one selectable destination for a high-entropy prompt.
type TriageDisambiguationOption struct {
	ThreadID string  `json:"thread_id"` // "__new__" spawns a fresh living stream
	Label    string  `json:"label"`
	Prob     float64 `json:"prob,omitempty"`
}

// DisambiguationStatus tracks the lifecycle of a pending Front-Desk disambiguation prompt.
type DisambiguationStatus string

// DisambiguationStatus values govern idempotent resolution.
const (
	DisambiguationStatusOpen     DisambiguationStatus = "open"
	DisambiguationStatusResolved DisambiguationStatus = "resolved"
	DisambiguationStatusCanceled DisambiguationStatus = "canceled"
)

// FrontDeskDisambiguation persists a pending high-entropy routing prompt so reloads/mobile stay consistent.
type FrontDeskDisambiguation struct {
	ID               string
	TenantID         string
	MainThreadID     string
	TurnID           string
	OriginalPrompt   string
	Attachments      []InputAttachment
	Options          []TriageDisambiguationOption
	Trace            *TriageTrace
	Status           DisambiguationStatus
	ResolvedThreadID string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// TurnTriageMeta stores compact Front-Desk routing metadata on a Turn for inline anchor rows,
// 1-click reassignment, one-shot promotion, and collapsed System-1 trace inspection.
type TurnTriageMeta struct {
	GoalPendingGate         string                       `json:"goal_pending_gate,omitempty"`
	GoalResultRunID         string                       `json:"goal_result_run_id,omitempty"`
	RoutedTurnID            string                       `json:"routed_turn_id,omitempty"`
	RoutedInboxID           string                       `json:"routed_inbox_id,omitempty"`
	GoalRefs                []string                     `json:"goal_refs,omitempty"`
	Lane                    TriageLane                   `json:"lane,omitempty"`
	ExplicitTargetTitle     string                       `json:"explicit_target_title,omitempty"`
	RoutedThreadID          string                       `json:"routed_thread_id,omitempty"`
	SpawnedThreadIDs        []string                     `json:"spawned_thread_ids,omitempty"`
	DisambiguationID        string                       `json:"disambiguation_id,omitempty"`
	DisambiguationOptions   []TriageDisambiguationOption `json:"disambiguation_options,omitempty"`
	ResolvedThreadID        string                       `json:"resolved_thread_id,omitempty"`
	ResolvedThreadTitle     string                       `json:"resolved_thread_title,omitempty"`
	OneShotPromotedThreadID string                       `json:"one_shot_promoted_thread_id,omitempty"`
	Trace                   *TriageTrace                 `json:"trace,omitempty"`
}
