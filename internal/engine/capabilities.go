package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// CapabilityProfileView enriches a Hub-managed CapabilityProfile with its live intersection across
// currently online Nodes and Harness circuit-breaker state.
type CapabilityProfileView struct {
	domain.CapabilityProfile
	OnlineNodes  []string `json:"online_nodes"`
	CoolingNodes []string `json:"cooling_nodes"`
}

// CreateCapabilityInput creates a new persona-free Harness + Model capability profile.
type CreateCapabilityInput struct {
	ID                string
	Name              string
	NodeID            string
	HarnessInstanceID string
	Model             string
	ReasoningEffort   string
	Tags              []string
	WhenToUse         string
	CostTier          string
	SpeedTier         string
	SupportsVision    bool
	FallbackIDs       []string
	Priority          int
	IsDefault         bool
	Enabled           *bool
}

// UpdateCapabilityInput mutates fields of an existing CapabilityProfile when pointers are non-nil.
type UpdateCapabilityInput struct {
	Name              *string
	NodeID            *string
	HarnessInstanceID *string
	Model             *string
	ReasoningEffort   *string
	Tags              *[]string
	WhenToUse         *string
	CostTier          *string
	SpeedTier         *string
	SupportsVision    *bool
	FallbackIDs       *[]string
	Priority          *int
	IsDefault         *bool
	Enabled           *bool
}

// SimulateScheduleInput evaluates ScheduleJoint without creating any Turn, Matter, or Run.
type SimulateScheduleInput struct {
	SpaceID          string
	ProjectID        string
	RepoIDs          []string
	Prompt           string
	CapabilityID     string
	PreferTags       []string
	HarnessOverride  string
	ModelOverride    string
	ExplicitNodeID   string
	PreferredNodeID  string
	Selector         domain.NodeSelector
	NeedsAttachments bool
	NeedsVision      bool
	ReadOnly         bool
}

// ListCapabilityViews returns all CapabilityProfiles paired with currently eligible/cooling online nodes.
func (s *Service) ListCapabilityViews(ctx context.Context, scope domain.AuthScope) ([]CapabilityProfileView, error) {
	profiles, err := s.store.Capabilities().ListCapabilityProfiles(ctx, scope)
	if err != nil {
		return nil, err
	}
	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return nil, err
	}
	health, err := s.store.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil {
		return nil, err
	}
	now := s.now()
	hMap := indexHealth(health)
	pCool := coolingPools(health, now)
	out := make([]CapabilityProfileView, 0, len(profiles))
	for _, p := range profiles {
		online := make([]string, 0)
		cooling := make([]string, 0)
		pinnedNode := strings.TrimSpace(p.NodeID)
		for _, n := range nodes {
			if pinnedNode != "" && n.ID != pinnedNode {
				continue
			}
			if !domain.CanScheduleOnNode(n.State) {
				continue
			}
			if len(n.HarnessInstances) > 0 && !slices.Contains(n.HarnessInstances, p.HarnessInstanceID) {
				continue
			}
			if !nodeSupportsProfileModel(n, p.HarnessInstanceID, p.Model) {
				continue
			}
			if hh, ok := hMap[n.ID+"|"+p.HarnessInstanceID]; ok && (isCooling(hh, now) || (hh.QuotaPool != "" && pCool[hh.QuotaPool])) {
				cooling = append(cooling, n.ID)
				continue
			}
			online = append(online, n.ID)
		}
		slices.Sort(online)
		slices.Sort(cooling)
		out = append(out, CapabilityProfileView{
			CapabilityProfile: p,
			OnlineNodes:       online,
			CoolingNodes:      cooling,
		})
	}
	return out, nil
}

// CreateCapabilityProfile validates and persists a new CapabilityProfile.
func (s *Service) CreateCapabilityProfile(ctx context.Context, scope domain.AuthScope, in CreateCapabilityInput) (domain.CapabilityProfile, error) {
	id := strings.ToLower(strings.TrimSpace(in.ID))
	if err := domain.ValidateCapabilityID(id); err != nil {
		return domain.CapabilityProfile{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = id
	}
	harness := strings.TrimSpace(in.HarnessInstanceID)
	if harness == "" {
		return domain.CapabilityProfile{}, fmt.Errorf("harness_instance_id is required: %w", domain.ErrInvalidInput)
	}
	model := strings.TrimSpace(in.Model)
	if err := domain.ValidateModelName(model); err != nil {
		return domain.CapabilityProfile{}, err
	}
	effort := strings.TrimSpace(in.ReasoningEffort)
	if err := domain.ValidateReasoningEffort(effort); err != nil {
		return domain.CapabilityProfile{}, err
	}
	cost, err := domain.ValidateCostTier(in.CostTier)
	if err != nil {
		return domain.CapabilityProfile{}, err
	}
	speed, err := domain.ValidateSpeedTier(in.SpeedTier)
	if err != nil {
		return domain.CapabilityProfile{}, err
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	priority := in.Priority
	if priority <= 0 {
		priority = 100
	}
	now := s.now()
	p := domain.CapabilityProfile{
		ID:                id,
		TenantID:          scope.TenantID,
		Name:              name,
		NodeID:            strings.TrimSpace(in.NodeID),
		HarnessInstanceID: harness,
		Model:             model,
		ReasoningEffort:   effort,
		Tags:              domain.NormalizeCapabilityTags(in.Tags),
		WhenToUse:         strings.TrimSpace(in.WhenToUse),
		CostTier:          cost,
		SpeedTier:         speed,
		SupportsVision:    in.SupportsVision,
		FallbackIDs:       cleanFallbackIDs(id, in.FallbackIDs),
		Priority:          priority,
		IsDefault:         in.IsDefault,
		Enabled:           enabled,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := s.store.Capabilities().CreateCapabilityProfile(ctx, scope, p); err != nil {
		return domain.CapabilityProfile{}, err
	}
	return p, nil
}

// UpdateCapabilityProfile patches an existing CapabilityProfile after validation.
func (s *Service) UpdateCapabilityProfile(ctx context.Context, scope domain.AuthScope, id string, in UpdateCapabilityInput) (domain.CapabilityProfile, error) {
	cur, err := s.store.Capabilities().GetCapabilityProfile(ctx, scope, id)
	if err != nil {
		return domain.CapabilityProfile{}, err
	}
	if in.Name != nil {
		if n := strings.TrimSpace(*in.Name); n != "" {
			cur.Name = n
		}
	}
	if in.NodeID != nil {
		cur.NodeID = strings.TrimSpace(*in.NodeID)
	}
	if in.HarnessInstanceID != nil {
		h := strings.TrimSpace(*in.HarnessInstanceID)
		if h == "" {
			return domain.CapabilityProfile{}, fmt.Errorf("harness_instance_id cannot be empty: %w", domain.ErrInvalidInput)
		}
		cur.HarnessInstanceID = h
	}
	if in.Model != nil {
		m := strings.TrimSpace(*in.Model)
		if err := domain.ValidateModelName(m); err != nil {
			return domain.CapabilityProfile{}, err
		}
		cur.Model = m
	}
	if in.ReasoningEffort != nil {
		e := strings.TrimSpace(*in.ReasoningEffort)
		if err := domain.ValidateReasoningEffort(e); err != nil {
			return domain.CapabilityProfile{}, err
		}
		cur.ReasoningEffort = e
	}
	if in.Tags != nil {
		cur.Tags = domain.NormalizeCapabilityTags(*in.Tags)
	}
	if in.WhenToUse != nil {
		cur.WhenToUse = strings.TrimSpace(*in.WhenToUse)
	}
	if in.CostTier != nil {
		c, cErr := domain.ValidateCostTier(*in.CostTier)
		if cErr != nil {
			return domain.CapabilityProfile{}, cErr
		}
		cur.CostTier = c
	}
	if in.SpeedTier != nil {
		sp, sErr := domain.ValidateSpeedTier(*in.SpeedTier)
		if sErr != nil {
			return domain.CapabilityProfile{}, sErr
		}
		cur.SpeedTier = sp
	}
	if in.SupportsVision != nil {
		cur.SupportsVision = *in.SupportsVision
	}
	if in.FallbackIDs != nil {
		cur.FallbackIDs = cleanFallbackIDs(cur.ID, *in.FallbackIDs)
	}
	if in.Priority != nil && *in.Priority > 0 {
		cur.Priority = *in.Priority
	}
	if in.IsDefault != nil {
		cur.IsDefault = *in.IsDefault
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	cur.UpdatedAt = s.now()
	if err := s.store.Capabilities().UpdateCapabilityProfile(ctx, scope, cur); err != nil {
		return domain.CapabilityProfile{}, err
	}
	return cur, nil
}

// DeleteCapabilityProfile removes a CapabilityProfile by ID.
func (s *Service) DeleteCapabilityProfile(ctx context.Context, scope domain.AuthScope, id string) error {
	return s.store.Capabilities().DeleteCapabilityProfile(ctx, scope, id)
}

// SimulateJointSchedule performs a read-only dry run of ScheduleJoint for the Settings UI previewer.
func (s *Service) SimulateJointSchedule(ctx context.Context, scope domain.AuthScope, in SimulateScheduleInput) (JointScheduleResult, error) {
	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return JointScheduleResult{}, err
	}
	health, err := s.store.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil {
		return JointScheduleResult{}, err
	}
	profiles, err := s.store.Capabilities().ListCapabilityProfiles(ctx, scope)
	if err != nil {
		return JointScheduleResult{}, err
	}
	spaceID := strings.TrimSpace(in.SpaceID)
	if spaceID == "" {
		spaceID = s.ResolveDefaultSpaceID(ctx, scope)
	}
	preferred := strings.TrimSpace(in.PreferredNodeID)
	if preferred == "" && len(in.RepoIDs) == 0 && strings.TrimSpace(in.ExplicitNodeID) == "" && strings.TrimSpace(in.Prompt) != "" {
		preferred = MatchUniqueOnlineNodeMention(in.Prompt, nodes)
	}
	plan, err := s.prepareTopologySchedule(ctx, scope, nodes, topologyScheduleInput{
		SpaceID:           spaceID,
		ProjectID:         in.ProjectID,
		RepoIDs:           in.RepoIDs,
		ReadOnly:          in.ReadOnly,
		HarnessInstanceID: in.HarnessOverride,
		Selector:          in.Selector,
		ExplicitNodeID:    in.ExplicitNodeID,
		PreferredNodeID:   preferred,
		Now:               s.now(),
	})
	if err != nil {
		return JointScheduleResult{}, err
	}
	res, schedErr := ScheduleJoint(nodes, health, profiles, plan.req, JointScheduleIntent{
		CapabilityID:     in.CapabilityID,
		PreferTags:       in.PreferTags,
		HarnessOverride:  in.HarnessOverride,
		ModelOverride:    in.ModelOverride,
		NeedsAttachments: in.NeedsAttachments,
		NeedsVision:      in.NeedsVision,
	})
	if schedErr != nil && res.FallbackReason == "" {
		res.FallbackReason = schedErr.Error()
	}
	return res, nil
}

func cleanFallbackIDs(selfID string, raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := map[string]bool{strings.TrimSpace(selfID): true}
	for _, item := range raw {
		clean := strings.TrimSpace(item)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
		if len(out) >= 8 {
			break
		}
	}
	return out
}
