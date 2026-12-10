package domain

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// AgentRole distinguishes lightweight always-on entry Routers from heavy isolated Workers.
type AgentRole string

// AgentRole values control default read-only posture, system delegation guidance, and tool scoping.
const (
	AgentRoleRouter AgentRole = "router"
	AgentRoleWorker AgentRole = "worker"
)

// ValidateAgentID verifies that an AgentProfile slug/ID is filesystem-safe for brain/agents/<id>/.
func ValidateAgentID(id string) error {
	clean := strings.TrimSpace(id)
	if clean == "" {
		return fmt.Errorf("agent id is required: %w", ErrInvalidInput)
	}
	if len(clean) > 64 {
		return fmt.Errorf("agent id too long (max 64): %w", ErrInvalidInput)
	}
	for i := range len(clean) {
		c := clean[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok || (i == 0 && (c == '-' || c == '_')) {
			return fmt.Errorf("agent id %q must start with [a-z0-9] and contain only [a-z0-9_-]: %w", clean, ErrInvalidInput)
		}
	}
	return nil
}

// ValidateAgentRole ensures role is one of the canonical AgentRole values.
func ValidateAgentRole(role AgentRole) error {
	switch role {
	case AgentRoleRouter, AgentRoleWorker:
		return nil
	default:
		return fmt.Errorf("invalid agent role %q: %w", role, ErrInvalidInput)
	}
}

// AgentProfile unifies persona (brain/agents/<id>/soul.md + MEMORY.md), router/worker role,
// default Harness/Model/Effort, optional MCP tool allowlist, and default Node/Workspace affinity.
type AgentProfile struct {
	ID                     string
	TenantID               string
	SpaceID                string
	OwnerUserID            string
	Name                   string
	Role                   AgentRole
	Description            string
	DefaultHarness         string
	DefaultModel           string
	DefaultEffort          string
	DefaultNodeID          string
	DefaultWorkdir         string
	DelegateWorkerID       string
	Selector               NodeSelector
	AllowedToolsRestricted bool
	AllowedTools           []string
	ReadOnlyDefault        bool
	Enabled                bool
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

// AgentSoulBrainPath returns the canonical Brain relative path for an AgentProfile's persona.
func AgentSoulBrainPath(agentID string) string {
	return "agents/" + strings.TrimSpace(agentID) + "/soul.md"
}

// AgentMemoryBrainPath returns the canonical Brain relative path for an AgentProfile's thin memory index.
func AgentMemoryBrainPath(agentID string) string {
	return "agents/" + strings.TrimSpace(agentID) + "/MEMORY.md"
}

// AgentProfileRepo persists AgentProfile records inside the Hub database.
type AgentProfileRepo interface {
	CreateAgentProfile(ctx context.Context, scope AuthScope, profile AgentProfile) error
	GetAgentProfile(ctx context.Context, scope AuthScope, id string) (AgentProfile, error)
	ListAgentProfiles(ctx context.Context, scope AuthScope, spaceID string) ([]AgentProfile, error)
	UpdateAgentProfile(ctx context.Context, scope AuthScope, profile AgentProfile) error
	DeleteAgentProfile(ctx context.Context, scope AuthScope, id string) error
}
