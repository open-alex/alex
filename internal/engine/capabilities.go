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

// CreateCapabilityInput creates a new user-defined Dispatch Role (CapabilityProfile).
type CreateCapabilityInput struct {
	ID                 string
	Name               string
	AllowedNodeIDs     []string
	HarnessInstanceID  string
	Model              string
	ReasoningEffort    string
	Candidates         []domain.CapabilityCandidate
	FollowCapabilityID string
	Tier               string
	Tags               []string
	WhenToUse          string
	CostTier           string
	SpeedTier          string
	SupportsVision     bool
	FallbackIDs        []string
	Priority           int
	IsDefault          bool
	Enabled            *bool
}

// UpdateCapabilityInput mutates fields of an existing CapabilityProfile when pointers are non-nil.
type UpdateCapabilityInput struct {
	Name               *string
	AllowedNodeIDs     *[]string
	HarnessInstanceID  *string
	Model              *string
	ReasoningEffort    *string
	Candidates         *[]domain.CapabilityCandidate
	FollowCapabilityID *string
	Tier               *string
	Tags               *[]string
	WhenToUse          *string
	CostTier           *string
	SpeedTier          *string
	SupportsVision     *bool
	FallbackIDs        *[]string
	Priority           *int
	IsDefault          *bool
	Enabled            *bool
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
	byID := make(map[string]domain.CapabilityProfile, len(profiles))
	for _, p := range profiles {
		byID[p.ID] = p
	}
	out := make([]CapabilityProfileView, 0, len(profiles))
	for _, p := range profiles {
		effCands := resolveRoleCandidates(p, byID)
		onlineSet := make(map[string]struct{})
		coolingSet := make(map[string]struct{})
		for _, n := range nodes {
			if !domain.CanScheduleOnNode(n.State) {
				continue
			}
			nodeOnline := false
			nodeCooling := false
			for _, cand := range effCands {
				if len(cand.AllowedNodeIDs) > 0 && !slices.Contains(cand.AllowedNodeIDs, n.ID) {
					continue
				}
				if len(n.HarnessInstances) > 0 && !slices.Contains(n.HarnessInstances, cand.HarnessInstanceID) {
					continue
				}
				if !nodeSupportsProfileModel(n, cand.HarnessInstanceID, cand.Model) {
					continue
				}
				if hh, ok := hMap[n.ID+"|"+cand.HarnessInstanceID]; ok && (isCooling(hh, now) || (hh.QuotaPool != "" && pCool[hh.QuotaPool])) {
					nodeCooling = true
					continue
				}
				nodeOnline = true
				break
			}
			if nodeOnline {
				onlineSet[n.ID] = struct{}{}
			} else if nodeCooling {
				coolingSet[n.ID] = struct{}{}
			}
		}
		online := make([]string, 0, len(onlineSet))
		for id := range onlineSet {
			online = append(online, id)
		}
		cooling := make([]string, 0, len(coolingSet))
		for id := range coolingSet {
			cooling = append(cooling, id)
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
	followID := strings.ToLower(strings.TrimSpace(in.FollowCapabilityID))
	if followID == id {
		return domain.CapabilityProfile{}, fmt.Errorf("follow_capability_id cannot reference self: %w", domain.ErrInvalidInput)
	}
	if followID != "" && in.IsDefault {
		return domain.CapabilityProfile{}, fmt.Errorf("default role cannot follow another role: %w", domain.ErrInvalidInput)
	}
	cands, err := normalizeAndValidateCandidates(in.Candidates, in.HarnessInstanceID, in.Model, in.ReasoningEffort, in.AllowedNodeIDs)
	if err != nil {
		return domain.CapabilityProfile{}, err
	}
	if followID == "" && len(cands) == 0 {
		return domain.CapabilityProfile{}, fmt.Errorf("harness_instance_id or candidates is required: %w", domain.ErrInvalidInput)
	}
	tier, err := domain.ValidateCapabilityTier(in.Tier)
	if err != nil {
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
	var primaryHarness, primaryModel, primaryEffort string
	var primaryNodes []string
	if len(cands) > 0 {
		primaryHarness = cands[0].HarnessInstanceID
		primaryModel = cands[0].Model
		primaryEffort = cands[0].ReasoningEffort
		primaryNodes = cands[0].AllowedNodeIDs
	} else {
		primaryNodes = []string{}
	}
	now := s.now()
	p := domain.CapabilityProfile{
		ID:                 id,
		TenantID:           scope.TenantID,
		Name:               name,
		AllowedNodeIDs:     primaryNodes,
		HarnessInstanceID:  primaryHarness,
		Model:              primaryModel,
		ReasoningEffort:    primaryEffort,
		Candidates:         cands,
		FollowCapabilityID: followID,
		Tier:               tier,
		Tags:               domain.NormalizeCapabilityTags(in.Tags),
		WhenToUse:          strings.TrimSpace(in.WhenToUse),
		CostTier:           cost,
		SpeedTier:          speed,
		SupportsVision:     in.SupportsVision,
		FallbackIDs:        cleanFallbackIDs(id, in.FallbackIDs),
		Priority:           priority,
		IsDefault:          in.IsDefault,
		Enabled:            enabled,
		CreatedAt:          now,
		UpdatedAt:          now,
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
	if in.FollowCapabilityID != nil {
		f := strings.ToLower(strings.TrimSpace(*in.FollowCapabilityID))
		if f == cur.ID {
			return domain.CapabilityProfile{}, fmt.Errorf("follow_capability_id cannot reference self: %w", domain.ErrInvalidInput)
		}
		cur.FollowCapabilityID = f
	}
	if in.Tier != nil {
		t, tErr := domain.ValidateCapabilityTier(*in.Tier)
		if tErr != nil {
			return domain.CapabilityProfile{}, tErr
		}
		cur.Tier = t
	}
	if in.Candidates != nil {
		cands, cErr := normalizeAndValidateCandidates(*in.Candidates, "", "", "", nil)
		if cErr != nil {
			return domain.CapabilityProfile{}, cErr
		}
		cur.Candidates = cands
		if len(cands) > 0 {
			cur.HarnessInstanceID = cands[0].HarnessInstanceID
			cur.Model = cands[0].Model
			cur.ReasoningEffort = cands[0].ReasoningEffort
			cur.AllowedNodeIDs = cands[0].AllowedNodeIDs
		} else {
			cur.HarnessInstanceID = ""
			cur.Model = ""
			cur.ReasoningEffort = ""
			cur.AllowedNodeIDs = []string{}
		}
	} else {
		primaryTouched := false
		if in.AllowedNodeIDs != nil {
			cur.AllowedNodeIDs = domain.NormalizeAllowedNodeIDs(*in.AllowedNodeIDs)
			primaryTouched = true
		}
		if in.HarnessInstanceID != nil {
			h := strings.TrimSpace(*in.HarnessInstanceID)
			if h == "" && cur.FollowCapabilityID == "" {
				return domain.CapabilityProfile{}, fmt.Errorf("harness_instance_id cannot be empty: %w", domain.ErrInvalidInput)
			}
			cur.HarnessInstanceID = h
			primaryTouched = true
		}
		if in.Model != nil {
			m := strings.TrimSpace(*in.Model)
			if err := domain.ValidateModelName(m); err != nil {
				return domain.CapabilityProfile{}, err
			}
			cur.Model = m
			primaryTouched = true
		}
		if in.ReasoningEffort != nil {
			e := strings.TrimSpace(*in.ReasoningEffort)
			if err := domain.ValidateReasoningEffort(e); err != nil {
				return domain.CapabilityProfile{}, err
			}
			cur.ReasoningEffort = e
			primaryTouched = true
		}
		if primaryTouched {
			switch {
			case cur.HarnessInstanceID == "":
				cur.Candidates = []domain.CapabilityCandidate{}
			case len(cur.Candidates) == 0:
				cur.Candidates = []domain.CapabilityCandidate{{
					HarnessInstanceID: cur.HarnessInstanceID,
					Model:             cur.Model,
					ReasoningEffort:   cur.ReasoningEffort,
					AllowedNodeIDs:    cur.AllowedNodeIDs,
				}}
			default:
				cur.Candidates[0] = domain.CapabilityCandidate{
					HarnessInstanceID: cur.HarnessInstanceID,
					Model:             cur.Model,
					ReasoningEffort:   cur.ReasoningEffort,
					AllowedNodeIDs:    cur.AllowedNodeIDs,
				}
			}
		}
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
	if cur.IsDefault && cur.FollowCapabilityID != "" {
		return domain.CapabilityProfile{}, fmt.Errorf("default role cannot follow another role: %w", domain.ErrInvalidInput)
	}
	if cur.FollowCapabilityID == "" && len(cur.EffectiveCandidates()) == 0 {
		return domain.CapabilityProfile{}, fmt.Errorf("at least one candidate is required when not following another role: %w", domain.ErrInvalidInput)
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

func normalizeAndValidateCandidates(
	raw []domain.CapabilityCandidate,
	fallbackHarness, fallbackModel, fallbackEffort string,
	fallbackNodes []string,
) ([]domain.CapabilityCandidate, error) {
	source := raw
	if len(source) == 0 && strings.TrimSpace(fallbackHarness) != "" {
		source = []domain.CapabilityCandidate{{
			HarnessInstanceID: fallbackHarness,
			Model:             fallbackModel,
			ReasoningEffort:   fallbackEffort,
			AllowedNodeIDs:    fallbackNodes,
		}}
	}
	if len(source) == 0 {
		return []domain.CapabilityCandidate{}, nil
	}
	if len(source) > 12 {
		return nil, fmt.Errorf("too many candidates (max 12): %w", domain.ErrInvalidInput)
	}
	out := make([]domain.CapabilityCandidate, 0, len(source))
	for _, c := range source {
		h := strings.TrimSpace(c.HarnessInstanceID)
		if h == "" {
			return nil, fmt.Errorf("candidate harness_instance_id is required: %w", domain.ErrInvalidInput)
		}
		m := strings.TrimSpace(c.Model)
		if err := domain.ValidateModelName(m); err != nil {
			return nil, err
		}
		e := strings.TrimSpace(c.ReasoningEffort)
		if err := domain.ValidateReasoningEffort(e); err != nil {
			return nil, err
		}
		out = append(out, domain.CapabilityCandidate{
			HarnessInstanceID: h,
			Model:             m,
			ReasoningEffort:   e,
			AllowedNodeIDs:    domain.NormalizeAllowedNodeIDs(c.AllowedNodeIDs),
		})
	}
	return out, nil
}

// resolveRoleCandidates resolves a role's effective ordered candidate list, safely following
// FollowCapabilityID (with cycle guard) when configured.
func resolveRoleCandidates(p domain.CapabilityProfile, byID map[string]domain.CapabilityProfile) []domain.CapabilityCandidate {
	cur := p
	visited := map[string]bool{cur.ID: true}
	for {
		fid := strings.TrimSpace(cur.FollowCapabilityID)
		if fid == "" || visited[fid] {
			break
		}
		target, ok := byID[fid]
		if !ok || !target.Enabled {
			break
		}
		visited[fid] = true
		cur = target
	}
	return cur.EffectiveCandidates()
}
