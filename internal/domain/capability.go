package domain

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// CapabilityProfile describes a persona-free execution rule (optional Node scope + Harness + Model + Effort)
// stored on Hub and matched fail-closed against live online Node HarnessDescriptors during scheduling.
type CapabilityProfile struct {
	ID                string    `json:"id"`
	TenantID          string    `json:"tenant_id"`
	Name              string    `json:"name"`
	NodeID            string    `json:"node_id,omitempty"`
	HarnessInstanceID string    `json:"harness_instance_id"`
	Model             string    `json:"model,omitempty"`
	ReasoningEffort   string    `json:"reasoning_effort,omitempty"`
	Tags              []string  `json:"tags"`
	WhenToUse         string    `json:"when_to_use,omitempty"`
	CostTier          string    `json:"cost_tier"`
	SpeedTier         string    `json:"speed_tier"`
	SupportsVision    bool      `json:"supports_vision"`
	FallbackIDs       []string  `json:"fallback_ids"`
	Priority          int       `json:"priority"`
	IsDefault         bool      `json:"is_default"`
	Enabled           bool      `json:"enabled"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// CapabilityProfileRepo persists tenant-scoped CapabilityProfile catalog entries.
type CapabilityProfileRepo interface {
	ListCapabilityProfiles(ctx context.Context, scope AuthScope) ([]CapabilityProfile, error)
	GetCapabilityProfile(ctx context.Context, scope AuthScope, id string) (CapabilityProfile, error)
	CreateCapabilityProfile(ctx context.Context, scope AuthScope, p CapabilityProfile) error
	UpdateCapabilityProfile(ctx context.Context, scope AuthScope, p CapabilityProfile) error
	DeleteCapabilityProfile(ctx context.Context, scope AuthScope, id string) error
}

// ValidateCapabilityID validates a URL-safe slug identifying a CapabilityProfile.
func ValidateCapabilityID(id string) error {
	clean := strings.TrimSpace(id)
	if clean == "" {
		return fmt.Errorf("capability id is required: %w", ErrInvalidInput)
	}
	if len(clean) > 64 {
		return fmt.Errorf("capability id too long (max 64): %w", ErrInvalidInput)
	}
	for i := range len(clean) {
		c := clean[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok || (i == 0 && (c == '-' || c == '_')) {
			return fmt.Errorf("capability id %q must start with [a-z0-9] and contain only [a-z0-9_-]: %w", clean, ErrInvalidInput)
		}
	}
	return nil
}

// NormalizeCapabilityTags lowercases, trims, deduplicates, and caps soft capability tags.
func NormalizeCapabilityTags(raw []string) []string {
	if len(raw) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		tag := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(item, "#")))
		if tag == "" || len(tag) > 32 {
			continue
		}
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
		if len(out) >= 12 {
			break
		}
	}
	return out
}

// ValidateCostTier verifies cost_tier is one of low | medium | high (empty defaults to medium).
func ValidateCostTier(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "medium":
		return "medium", nil
	case "low":
		return "low", nil
	case "high":
		return "high", nil
	default:
		return "", fmt.Errorf("invalid cost_tier %q (want low|medium|high): %w", v, ErrInvalidInput)
	}
}

// ValidateSpeedTier verifies speed_tier is one of fast | medium | slow (empty defaults to medium).
func ValidateSpeedTier(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "medium":
		return "medium", nil
	case "fast":
		return "fast", nil
	case "slow":
		return "slow", nil
	default:
		return "", fmt.Errorf("invalid speed_tier %q (want fast|medium|slow): %w", v, ErrInvalidInput)
	}
}

func visibilityRank(v Visibility) int {
	switch v {
	case VisibilityExternalSafe:
		return 1
	case VisibilitySpace:
		return 2
	case VisibilityPrivate, "":
		return 3
	default:
		return 1
	}
}

// StricterVisibility enforces monotonic visibility attenuation (external_safe < space < private).
func StricterVisibility(a, b Visibility) Visibility {
	if a == "" {
		if b == "" {
			return VisibilityPrivate
		}
		return b
	}
	if b == "" {
		return a
	}
	if visibilityRank(a) <= visibilityRank(b) {
		return a
	}
	return b
}

// AttenuateAllowedTools intersects parent and child MCP tool allowlists so delegated sub-runs
// never escalate beyond their parent run or channel mask tool ceiling.
func AttenuateAllowedTools(parentRestricted bool, parentTools []string, childRestricted bool, childTools []string) (restricted bool, tools []string) {
	pActive := parentRestricted || len(parentTools) > 0
	cActive := childRestricted || len(childTools) > 0
	switch {
	case !pActive && !cActive:
		return false, nil
	case pActive && !cActive:
		out := dedupSortedStrings(parentTools)
		return true, out
	case !pActive && cActive:
		out := dedupSortedStrings(childTools)
		return true, out
	default:
		allow := make(map[string]struct{}, len(parentTools))
		for _, t := range parentTools {
			if clean := strings.TrimSpace(t); clean != "" {
				allow[clean] = struct{}{}
			}
		}
		var out []string
		for _, t := range childTools {
			clean := strings.TrimSpace(t)
			if clean == "" {
				continue
			}
			if _, ok := allow[clean]; ok {
				out = append(out, clean)
			}
		}
		return true, dedupSortedStrings(out)
	}
}

func dedupSortedStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if clean := strings.TrimSpace(s); clean != "" {
			out = append(out, clean)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
