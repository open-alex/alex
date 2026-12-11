package domain

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ValidateMaskID verifies that a ChannelMask slug/ID is filesystem-safe for brain/masks/<id>/.
func ValidateMaskID(id string) error {
	clean := strings.TrimSpace(id)
	if clean == "" {
		return fmt.Errorf("mask id is required: %w", ErrInvalidInput)
	}
	if clean == "default" {
		return fmt.Errorf("mask id %q is reserved for the built-in default role: %w", clean, ErrInvalidInput)
	}
	if len(clean) > 64 {
		return fmt.Errorf("mask id too long (max 64): %w", ErrInvalidInput)
	}
	for i := range len(clean) {
		c := clean[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok || (i == 0 && (c == '-' || c == '_')) {
			return fmt.Errorf("mask id %q must start with [a-z0-9] and contain only [a-z0-9_-]: %w", clean, ErrInvalidInput)
		}
	}
	return nil
}

// ValidateMaskVisibility verifies that visibility is a recognized hard boundary tier.
func ValidateMaskVisibility(vis Visibility) error {
	switch vis {
	case VisibilityPrivate, VisibilitySpace, VisibilityExternalSafe:
		return nil
	default:
		return fmt.Errorf("invalid mask visibility %q: %w", vis, ErrInvalidInput)
	}
}

// ChannelMask is a reusable outward persona and hard security boundary worn by Alex at a channel
// ingress/egress boundary. Unmasked channels (mask_id == "") speak directly as Alex.
// Masks deliberately never own execution affinity (no node, workdir, harness, model, or fixed worker).
type ChannelMask struct {
	ID                     string
	TenantID               string
	OwnerUserID            string
	DisplayName            string
	Description            string
	Visibility             Visibility
	ReadOnlyDefault        bool
	AllowedToolsRestricted bool
	AllowedTools           []string
	DefaultSpaceID         string
	DefaultCapabilityID    string
	PassRulesToSteps       bool
	Enabled                bool
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

// NormalizeMaskTools trims, deduplicates, and deterministically sorts an MCP tool allowlist
// so static L0 prompt projections remain byte-identical for Prefix Cache stability.
func NormalizeMaskTools(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		clean := strings.TrimSpace(item)
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	slices.Sort(out)
	return out
}

// MaskSoulBrainPath returns the Brain relative path for a ChannelMask's outward persona/voice (Block 3).
func MaskSoulBrainPath(maskID string) string {
	return "masks/" + strings.TrimSpace(maskID) + "/soul.md"
}

// MaskAgentsBrainPath returns the Brain relative path for a ChannelMask's channel operating rules (Block 2).
// Stored exclusively inside Alex Brain and completely separate from any user code repository AGENTS.md.
func MaskAgentsBrainPath(maskID string) string {
	return "masks/" + strings.TrimSpace(maskID) + "/agents.md"
}

// ChannelMaskRepo persists ChannelMask definitions inside the Hub database.
type ChannelMaskRepo interface {
	CreateChannelMask(ctx context.Context, scope AuthScope, mask ChannelMask) error
	GetChannelMask(ctx context.Context, scope AuthScope, id string) (ChannelMask, error)
	ListChannelMasks(ctx context.Context, scope AuthScope) ([]ChannelMask, error)
	UpdateChannelMask(ctx context.Context, scope AuthScope, mask ChannelMask) error
	DeleteChannelMask(ctx context.Context, scope AuthScope, id string) error
}
