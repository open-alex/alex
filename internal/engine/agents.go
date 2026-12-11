package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	maxAgentSoulRunes   = 6000
	maxAgentMemoryRunes = 4000
)

// AgentProfileWithDocs bundles persisted AgentProfile metadata with its Brain-backed
// soul.md persona and thin MEMORY.md index.
type AgentProfileWithDocs struct {
	Profile        domain.AgentProfile
	SoulMarkdown   string
	MemoryMarkdown string
}

// CreateAgentProfileInput configures creating a new AgentProfile and optional Brain docs.
type CreateAgentProfileInput struct {
	ID               string
	SpaceID          string
	Name             string
	Role             domain.AgentRole
	Description      string
	DefaultHarness   string
	DefaultModel     string
	DefaultEffort    string
	DefaultNodeID    string
	DefaultWorkdir   string
	DelegateWorkerID string
	Selector         domain.NodeSelector
	AllowedTools     []string
	ReadOnlyDefault  bool
	Enabled          *bool
	SoulMarkdown     string
	MemoryMarkdown   string
}

// UpdateAgentProfileInput applies mutable updates to an AgentProfile and optional Brain docs.
type UpdateAgentProfileInput struct {
	SpaceID          *string
	Name             *string
	Role             *domain.AgentRole
	Description      *string
	DefaultHarness   *string
	DefaultModel     *string
	DefaultEffort    *string
	DefaultNodeID    *string
	DefaultWorkdir   *string
	DelegateWorkerID *string
	Selector         *domain.NodeSelector
	AllowedTools     *[]string
	ReadOnlyDefault  *bool
	Enabled          *bool
	SoulMarkdown     *string
	MemoryMarkdown   *string
}

// CreateAgentProfile creates a new AgentProfile and seeds its optional soul.md and MEMORY.md files in brain/.
func (s *Service) CreateAgentProfile(ctx context.Context, scope domain.AuthScope, in CreateAgentProfileInput) (AgentProfileWithDocs, error) {
	if err := domain.ValidateAgentID(in.ID); err != nil {
		return AgentProfileWithDocs{}, err
	}
	role := in.Role
	if role == "" {
		role = domain.AgentRoleRouter
	}
	if err := domain.ValidateAgentRole(role); err != nil {
		return AgentProfileWithDocs{}, err
	}
	if err := domain.ValidateModelName(in.DefaultModel); err != nil {
		return AgentProfileWithDocs{}, err
	}
	if err := domain.ValidateReasoningEffort(in.DefaultEffort); err != nil {
		return AgentProfileWithDocs{}, err
	}
	spaceID := strings.TrimSpace(in.SpaceID)
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := s.now()
	profile := domain.AgentProfile{
		ID:               strings.TrimSpace(in.ID),
		TenantID:         scope.TenantID,
		SpaceID:          spaceID,
		OwnerUserID:      scope.UserID,
		Name:             strings.TrimSpace(in.Name),
		Role:             role,
		Description:      strings.TrimSpace(in.Description),
		DefaultHarness:   strings.TrimSpace(in.DefaultHarness),
		DefaultModel:     strings.TrimSpace(in.DefaultModel),
		DefaultEffort:    strings.TrimSpace(in.DefaultEffort),
		DefaultNodeID:    strings.TrimSpace(in.DefaultNodeID),
		DefaultWorkdir:   strings.TrimSpace(in.DefaultWorkdir),
		DelegateWorkerID: strings.TrimSpace(in.DelegateWorkerID),
		Selector:         in.Selector,
		AllowedTools:     in.AllowedTools,
		ReadOnlyDefault:  in.ReadOnlyDefault,
		Enabled:          enabled,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.store.Agents().CreateAgentProfile(ctx, scope, profile); err != nil {
		return AgentProfileWithDocs{}, fmt.Errorf("engine.create_agent(%s): %w", profile.ID, err)
	}
	if err := s.writeAgentBrainDoc(ctx, scope, spaceID, domain.AgentSoulBrainPath(profile.ID), profile.Name+" Soul", in.SoulMarkdown); err != nil {
		return AgentProfileWithDocs{}, err
	}
	if err := s.writeAgentBrainDoc(ctx, scope, spaceID, domain.AgentMemoryBrainPath(profile.ID), profile.Name+" Memory", in.MemoryMarkdown); err != nil {
		return AgentProfileWithDocs{}, err
	}
	return s.GetAgentProfileWithDocs(ctx, scope, profile.ID)
}

// GetAgentProfileWithDocs returns one AgentProfile alongside its soul.md and MEMORY.md contents.
func (s *Service) GetAgentProfileWithDocs(ctx context.Context, scope domain.AuthScope, id string) (AgentProfileWithDocs, error) {
	profile, err := s.store.Agents().GetAgentProfile(ctx, scope, id)
	if err != nil {
		return AgentProfileWithDocs{}, err
	}
	return AgentProfileWithDocs{
		Profile:        profile,
		SoulMarkdown:   s.readAgentBrainDoc(ctx, scope, domain.AgentSoulBrainPath(profile.ID)),
		MemoryMarkdown: s.readAgentBrainDoc(ctx, scope, domain.AgentMemoryBrainPath(profile.ID)),
	}, nil
}

// ListAgentProfilesWithDocs returns all AgentProfiles in scope (optionally filtered by spaceID)
// together with their Brain-backed soul.md and MEMORY.md text.
func (s *Service) ListAgentProfilesWithDocs(ctx context.Context, scope domain.AuthScope, spaceID string) ([]AgentProfileWithDocs, error) {
	profiles, err := s.store.Agents().ListAgentProfiles(ctx, scope, spaceID)
	if err != nil {
		return nil, err
	}
	out := make([]AgentProfileWithDocs, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, AgentProfileWithDocs{
			Profile:        p,
			SoulMarkdown:   s.readAgentBrainDoc(ctx, scope, domain.AgentSoulBrainPath(p.ID)),
			MemoryMarkdown: s.readAgentBrainDoc(ctx, scope, domain.AgentMemoryBrainPath(p.ID)),
		})
	}
	return out, nil
}

// UpdateAgentProfile updates mutable metadata and optional Brain-backed soul.md / MEMORY.md files.
func (s *Service) UpdateAgentProfile(ctx context.Context, scope domain.AuthScope, id string, in UpdateAgentProfileInput) (AgentProfileWithDocs, error) {
	cur, err := s.store.Agents().GetAgentProfile(ctx, scope, id)
	if err != nil {
		return AgentProfileWithDocs{}, err
	}
	if in.SpaceID != nil && strings.TrimSpace(*in.SpaceID) != "" {
		cur.SpaceID = strings.TrimSpace(*in.SpaceID)
	}
	if in.Name != nil {
		cur.Name = strings.TrimSpace(*in.Name)
	}
	if in.Role != nil {
		if err := domain.ValidateAgentRole(*in.Role); err != nil {
			return AgentProfileWithDocs{}, err
		}
		cur.Role = *in.Role
	}
	if in.Description != nil {
		cur.Description = strings.TrimSpace(*in.Description)
	}
	if in.DefaultHarness != nil {
		cur.DefaultHarness = strings.TrimSpace(*in.DefaultHarness)
	}
	if in.DefaultModel != nil {
		if err := domain.ValidateModelName(*in.DefaultModel); err != nil {
			return AgentProfileWithDocs{}, err
		}
		cur.DefaultModel = strings.TrimSpace(*in.DefaultModel)
	}
	if in.DefaultEffort != nil {
		if err := domain.ValidateReasoningEffort(*in.DefaultEffort); err != nil {
			return AgentProfileWithDocs{}, err
		}
		cur.DefaultEffort = strings.TrimSpace(*in.DefaultEffort)
	}
	if in.DefaultNodeID != nil {
		cur.DefaultNodeID = strings.TrimSpace(*in.DefaultNodeID)
	}
	if in.DefaultWorkdir != nil {
		cur.DefaultWorkdir = strings.TrimSpace(*in.DefaultWorkdir)
	}
	if in.DelegateWorkerID != nil {
		cur.DelegateWorkerID = strings.TrimSpace(*in.DelegateWorkerID)
	}
	if in.Selector != nil {
		cur.Selector = *in.Selector
	}
	if in.AllowedTools != nil {
		cur.AllowedTools = *in.AllowedTools
	}
	if in.ReadOnlyDefault != nil {
		cur.ReadOnlyDefault = *in.ReadOnlyDefault
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	cur.UpdatedAt = s.now()
	if err := s.store.Agents().UpdateAgentProfile(ctx, scope, cur); err != nil {
		return AgentProfileWithDocs{}, fmt.Errorf("engine.update_agent(%s): %w", id, err)
	}
	if in.SoulMarkdown != nil {
		if err := s.writeAgentBrainDoc(ctx, scope, cur.SpaceID, domain.AgentSoulBrainPath(cur.ID), cur.Name+" Soul", *in.SoulMarkdown); err != nil {
			return AgentProfileWithDocs{}, err
		}
	}
	if in.MemoryMarkdown != nil {
		if err := s.writeAgentBrainDoc(ctx, scope, cur.SpaceID, domain.AgentMemoryBrainPath(cur.ID), cur.Name+" Memory", *in.MemoryMarkdown); err != nil {
			return AgentProfileWithDocs{}, err
		}
	}
	return s.GetAgentProfileWithDocs(ctx, scope, cur.ID)
}

// DeleteAgentProfile removes an AgentProfile metadata record.
func (s *Service) DeleteAgentProfile(ctx context.Context, scope domain.AuthScope, id string) error {
	return s.store.Agents().DeleteAgentProfile(ctx, scope, id)
}

func (s *Service) writeAgentBrainDoc(ctx context.Context, scope domain.AuthScope, spaceID, relPath, title, body string) error {
	if s.brain == nil || strings.TrimSpace(body) == "" {
		return nil
	}
	_, err := s.brain.WriteDoc(ctx, scope, domain.BrainDoc{
		Path:       relPath,
		SpaceID:    spaceID,
		Category:   "agents",
		Visibility: domain.VisibilityPrivate,
		Title:      title,
		Body:       body,
	})
	if err != nil {
		return fmt.Errorf("engine.write_agent_brain(%s): %w", relPath, err)
	}
	return nil
}

func (s *Service) readAgentBrainDoc(ctx context.Context, scope domain.AuthScope, relPath string) string {
	if s.brain == nil {
		return ""
	}
	doc, err := s.brain.ReadDoc(ctx, scope, relPath, domain.VisibilityPrivate)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			obs.Logger(ctx).Debug("read agent brain doc failed", "path", relPath, "err", err)
		}
		return ""
	}
	return strings.TrimSpace(doc.Body)
}

// BuildAgentSystemPreamble constructs a bounded cold-start persona, thin memory index, and
// role policy prefix for an AgentProfile.
func BuildAgentSystemPreamble(profile domain.AgentProfile, soulMarkdown, memoryMarkdown string) string {
	var sections []string
	if clean := strings.TrimSpace(soulMarkdown); clean != "" {
		sections = append(sections, "[Agent Soul: "+profile.Name+"]\n"+truncateRunes(clean, maxAgentSoulRunes))
	}
	if clean := strings.TrimSpace(memoryMarkdown); clean != "" {
		sections = append(sections, "[Agent Memory Index]\n"+truncateRunes(clean, maxAgentMemoryRunes))
	}
	if profile.Role == domain.AgentRoleRouter {
		var b strings.Builder
		b.WriteString("[Router Role Policy]\n")
		b.WriteString("You are a lightweight always-on entry Router. Answer quick questions and status lookups directly.\n")
		b.WriteString("To inspect enabled Harness+Model capability profiles (tags, when_to_use, live online/cooling nodes) and workspace default_node_id on demand, call `alex_list_capabilities` (or `alex_list_nodes` for raw slot/version health).\n")
		b.WriteString("To inspect or manage this Space's projects, directories/repositories, node path probes, or redacted DM channel routing (when allowed for this profile), use `alex_list_projects`, `alex_list_repositories`, `alex_inspect_node_path`, `alex_create_project`, `alex_register_repository`, `alex_link_project_repository`, `alex_unlink_project_repository`, `alex_verify_repo_binding`, `alex_list_channels`, and `alex_update_channel_routing`.\n")
		b.WriteString("For multi-step, cross-node, or long-running work, call `alex_open_matter` (and `alex_plan_steps` for heterogeneous multi-stage DAGs) passing `capability_id` or `prefer_tags` plus optional `preferred_node_id`, `node_requires`, `node_prefers`, `repo_ids`, and `readonly`. Keep small single-node subtasks inside your harness's native subagents.\n")
		b.WriteString("When waiting on external events or periodic checks, call `alex_schedule_wakeup` instead of polling.\n")
		b.WriteString("When a reply naturally splits into separate chat messages (e.g. concise context first, followed by an approval card or second segment), call `alex_post_update` and avoid repeating that exact text in your final response.")
		if len(profile.AllowedTools) > 0 {
			fmt.Fprintf(&b, "\nAllowed MCP tools for this profile: %s", strings.Join(profile.AllowedTools, ", "))
		}
		sections = append(sections, b.String())
	} else {
		var b strings.Builder
		b.WriteString("[Worker Autonomy Policy]\n")
		b.WriteString("Protect the owner's attention: own the task end-to-end and only escalate when a human decision is genuinely required or the goal is complete/blocked.\n")
		b.WriteString("- For multi-stage or complex Matter work, call `alex_plan_steps` to declare a verifiable step plan so progress is tracked and downstream steps advance automatically.\n")
		b.WriteString("- When an async external check is still in flight (e.g. GitHub Actions CI, remote build, or PR review), do NOT exit and leave the human to poll — call `alex_schedule_wakeup` (`mark_waiting_external: true`) to wake yourself up, verify the outcome, fix failures if any, and report back once green or blocked.\n")
		b.WriteString("- When applying a verified code fix inside an isolated repository worktree, commit your changes on the worktree branch (and open a PR when appropriate for the request) rather than stopping with uncommitted edits unless the user asked for a draft or dry-run.")
		if len(profile.AllowedTools) > 0 {
			fmt.Fprintf(&b, "\nAllowed MCP tools for this profile: %s", strings.Join(profile.AllowedTools, ", "))
		}
		sections = append(sections, b.String())
	}
	return strings.Join(sections, "\n\n")
}

func (s *Service) resolveThreadAgent(ctx context.Context, scope domain.AuthScope, agentID string) (*AgentProfileWithDocs, error) {
	clean := strings.TrimSpace(agentID)
	if clean == "" {
		return nil, nil
	}
	withDocs, err := s.GetAgentProfileWithDocs(ctx, scope, clean)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if !withDocs.Profile.Enabled {
		return nil, nil
	}
	return &withDocs, nil
}
