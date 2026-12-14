package engine

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

const (
	scoreWeightCapabilityPrimary    = 30.0
	scoreWeightCapabilityFallback   = 18.0
	scoreWeightCapabilityDefault    = 10.0
	scoreWeightVisionMatch          = 15.0
	scoreWeightPriorityTieMax       = 5.0
	scoreWeightAllowedNodeOrder     = 6.0
	scoreWeightSessionHarnessWarmth = 18.0
	scoreWeightSessionModelWarmth   = 2.0
	maxJointAuditDecisions          = 32
)

// JointScheduleIntent declares execution requirements without forcing callers to pick a single
// concrete (node, harness, model) tuple ahead of time.
type JointScheduleIntent struct {
	CapabilityID         string
	PreferTags           []string
	HarnessOverride      string
	ModelOverride        string
	EffortOverride       string
	WarmSessionHarnessID string
	WarmSessionModel     string
	NeedsAttachments     bool
	NeedsVision          bool
}

// JointCandidateDecision captures the Filter outcome or combined Score for one (node, profile) pair.
type JointCandidateDecision struct {
	NodeID       string  `json:"node_id"`
	NodeName     string  `json:"node_name"`
	CapabilityID string  `json:"capability_id"`
	HarnessID    string  `json:"harness_instance_id"`
	Model        string  `json:"model,omitempty"`
	IsFallback   bool    `json:"is_fallback,omitempty"`
	Eligible     bool    `json:"eligible"`
	Reason       string  `json:"reason,omitempty"`
	Score        float64 `json:"score,omitempty"`
}

// JointScheduleResult reports the winning (node, profile) tuple and bounded audit decisions.
type JointScheduleResult struct {
	ChosenNode      *domain.Node              `json:"-"`
	ChosenProfile   *domain.CapabilityProfile `json:"-"`
	ChosenNodeID    string                    `json:"chosen_node_id,omitempty"`
	CapabilityID    string                    `json:"capability_id,omitempty"`
	ResolvedHarness string                    `json:"harness_instance_id,omitempty"`
	ResolvedModel   string                    `json:"model,omitempty"`
	ResolvedEffort  string                    `json:"reasoning_effort,omitempty"`
	UsedFallback    bool                      `json:"used_fallback,omitempty"`
	FallbackReason  string                    `json:"fallback_reason,omitempty"`
	Decisions       []JointCandidateDecision  `json:"decisions"`
}

type rankedCandidateProfile struct {
	profile    domain.CapabilityProfile
	capScore   float64
	isFallback bool
	order      int
}

// ScheduleJoint performs deterministic two-phase Filter + Score joint scheduling across the
// Cartesian product of candidate Nodes and Hub-managed CapabilityProfiles.
func ScheduleJoint(
	nodes []domain.Node,
	health []domain.HarnessHealth,
	profiles []domain.CapabilityProfile,
	baseReq ScheduleRequest,
	intent JointScheduleIntent,
) (JointScheduleResult, error) {
	candidates := expandCapabilityCandidates(profiles, baseReq.HarnessInstanceID, intent)
	if len(candidates) == 0 {
		return JointScheduleResult{}, domain.ErrNodeNotOnline
	}

	healthMap := indexHealth(health)
	poolCooling := coolingPools(health, baseReq.Now)

	sortedRepos := slices.Clone(baseReq.RequiredRepos)
	slices.SortFunc(sortedRepos, func(a, b RepoScheduleRequirement) int {
		if c := cmp.Compare(a.Slug, b.Slug); c != 0 {
			return c
		}
		return cmp.Compare(a.RepositoryID, b.RepositoryID)
	})
	baseReq.RequiredRepos = sortedRepos
	if intent.NeedsAttachments {
		baseReq.NeedsAttachments = true
	}
	sortedReqKeys := slices.Sorted(maps.Keys(baseReq.Selector.Requires))

	var (
		res           JointScheduleResult
		bestNode      *domain.Node
		bestCand      *rankedCandidateProfile
		bestScore     = -1.0
		primaryFailed []string
		wantCapID     = strings.TrimSpace(intent.CapabilityID)
	)
	res.Decisions = make([]JointCandidateDecision, 0, min(maxJointAuditDecisions, len(nodes)*len(candidates)))

	for ci := range candidates {
		cand := candidates[ci]
		req := baseReq
		// ScheduleJoint applies warm-session affinity exclusively per (node, harness) match below;
		// clear node-only WarmSessionNodeID so scoreNode never inflates mismatched harnesses or fallback tiers.
		warmNodeID := baseReq.WarmSessionNodeID
		req.WarmSessionNodeID = ""
		req.HarnessInstanceID = cand.profile.HarnessInstanceID
		req.Model = cand.profile.Model
		req.AllowUnprobedModel = strings.HasPrefix(cand.profile.ID, "_override:")
		allowedNodes := domain.NormalizeAllowedNodeIDs(cand.profile.AllowedNodeIDs)
		for ni := range nodes {
			n := nodes[ni]
			var reason string
			allowedIdx := -1
			if len(allowedNodes) > 0 {
				allowedIdx = slices.Index(allowedNodes, n.ID)
				if allowedIdx < 0 {
					reason = "not_in_allowed_nodes:" + strings.Join(allowedNodes, ",")
				}
			}
			if reason == "" {
				reason = filterNode(n, req, sortedReqKeys, healthMap, poolCooling, baseReq.Now)
			}
			if reason != "" {
				if wantCapID != "" && !cand.isFallback && len(primaryFailed) < 4 {
					primaryFailed = append(primaryFailed, n.ID+":"+reason)
				}
				if len(res.Decisions) < maxJointAuditDecisions {
					res.Decisions = append(res.Decisions, JointCandidateDecision{
						NodeID:       n.ID,
						NodeName:     n.Name,
						CapabilityID: cand.profile.ID,
						HarnessID:    cand.profile.HarnessInstanceID,
						Model:        cand.profile.Model,
						IsFallback:   cand.isFallback,
						Eligible:     false,
						Reason:       reason,
					})
				}
				continue
			}
			total := scoreNode(n, req) + cand.capScore + allowedNodeOrderBonus(allowedIdx, len(allowedNodes)) + warmSessionCandidateBonus(n.ID, cand, warmNodeID, intent)
			if len(res.Decisions) < maxJointAuditDecisions {
				res.Decisions = append(res.Decisions, JointCandidateDecision{
					NodeID:       n.ID,
					NodeName:     n.Name,
					CapabilityID: cand.profile.ID,
					HarnessID:    cand.profile.HarnessInstanceID,
					Model:        cand.profile.Model,
					IsFallback:   cand.isFallback,
					Eligible:     true,
					Score:        total,
				})
			}
			better := total > bestScore
			if total == bestScore && bestNode != nil && bestCand != nil {
				if cand.order != bestCand.order {
					better = cand.order < bestCand.order
				} else {
					better = n.ID < bestNode.ID
				}
			}
			if better || bestNode == nil {
				bestScore = total
				nCopy := n
				cCopy := cand
				bestNode = &nCopy
				bestCand = &cCopy
			}
		}
	}

	slices.SortStableFunc(res.Decisions, func(a, b JointCandidateDecision) int {
		if a.Eligible != b.Eligible {
			if a.Eligible {
				return -1
			}
			return 1
		}
		if a.Eligible {
			return cmp.Compare(b.Score, a.Score)
		}
		if c := cmp.Compare(a.NodeID, b.NodeID); c != 0 {
			return c
		}
		return cmp.Compare(a.CapabilityID, b.CapabilityID)
	})

	if bestNode == nil || bestCand == nil {
		return res, domain.ErrNodeNotOnline
	}
	res.ChosenNode = bestNode
	pCopy := bestCand.profile
	res.ChosenProfile = &pCopy
	res.ChosenNodeID = bestNode.ID
	if !strings.HasPrefix(pCopy.ID, "_override:") {
		res.CapabilityID = pCopy.ID
	}
	res.ResolvedHarness = pCopy.HarnessInstanceID
	res.ResolvedModel = strings.TrimSpace(intent.ModelOverride)
	if res.ResolvedModel == "" {
		res.ResolvedModel = pCopy.Model
	}
	res.ResolvedEffort = strings.TrimSpace(intent.EffortOverride)
	if res.ResolvedEffort == "" {
		res.ResolvedEffort = pCopy.ReasoningEffort
	}
	if bestCand.isFallback {
		res.UsedFallback = true
		if len(primaryFailed) > 0 {
			res.FallbackReason = wantCapID + " unavailable (" + strings.Join(primaryFailed, ", ") + ")"
		} else {
			res.FallbackReason = wantCapID + " unavailable"
		}
	}
	return res, nil
}

func expandCapabilityCandidates(profiles []domain.CapabilityProfile, baseHarness string, intent JointScheduleIntent) []rankedCandidateProfile {
	overrideHarness := strings.TrimSpace(intent.HarnessOverride)
	if overrideHarness != "" {
		return []rankedCandidateProfile{{
			profile: domain.CapabilityProfile{
				ID:                "_override:" + overrideHarness,
				HarnessInstanceID: overrideHarness,
				Model:             strings.TrimSpace(intent.ModelOverride),
				ReasoningEffort:   strings.TrimSpace(intent.EffortOverride),
			},
			capScore: scoreWeightCapabilityPrimary,
		}}
	}

	byID := make(map[string]domain.CapabilityProfile, len(profiles))
	enabled := make([]domain.CapabilityProfile, 0, len(profiles))
	for _, p := range profiles {
		if !p.Enabled {
			continue
		}
		if len(p.EffectiveCandidates()) == 0 && strings.TrimSpace(p.FollowCapabilityID) == "" {
			continue
		}
		byID[p.ID] = p
		enabled = append(enabled, p)
	}
	slices.SortFunc(enabled, func(a, b domain.CapabilityProfile) int {
		if c := cmp.Compare(a.Priority, b.Priority); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	materializeRole := func(p domain.CapabilityProfile, primaryBonus float64, startOrder int, forceFallback bool) []rankedCandidateProfile {
		cands := resolveRoleCandidates(p, byID)
		if len(cands) == 0 {
			return nil
		}
		list := make([]rankedCandidateProfile, 0, len(cands))
		for idx, c := range cands {
			cp := p
			cp.HarnessInstanceID = c.HarnessInstanceID
			cp.Model = c.Model
			cp.ReasoningEffort = c.ReasoningEffort
			cp.AllowedNodeIDs = c.AllowedNodeIDs
			isFB := forceFallback || idx > 0
			bonus := primaryBonus
			if idx > 0 {
				bonus = max(scoreWeightCapabilityFallback-float64(min(idx-1, 4)), 4.0)
				if intent.NeedsVision && p.SupportsVision {
					bonus += scoreWeightVisionMatch
				}
			}
			list = append(list, rankedCandidateProfile{
				profile:    cp,
				capScore:   bonus,
				isFallback: isFB,
				order:      startOrder + idx,
			})
		}
		return list
	}

	wantID := strings.TrimSpace(intent.CapabilityID)
	if wantID != "" {
		var out []rankedCandidateProfile
		seen := make(map[string]bool)
		if primary, ok := byID[wantID]; ok {
			seen[primary.ID] = true
			bonus := scoreWeightCapabilityPrimary
			if intent.NeedsVision && primary.SupportsVision {
				bonus += scoreWeightVisionMatch
			}
			out = append(out, materializeRole(primary, bonus, 0, false)...)
			queue := slices.Clone(primary.FallbackIDs)
			for len(queue) > 0 {
				fid := strings.TrimSpace(queue[0])
				queue = queue[1:]
				if fid == "" || seen[fid] {
					continue
				}
				fb, exists := byID[fid]
				if !exists {
					continue
				}
				seen[fb.ID] = true
				fbBonus := scoreWeightCapabilityFallback - float64(min(len(out), 4))
				if intent.NeedsVision && fb.SupportsVision {
					fbBonus += scoreWeightVisionMatch
				}
				out = append(out, materializeRole(fb, fbBonus, len(out), true)...)
				queue = append(queue, fb.FallbackIDs...)
			}
			return out
		}
		// Graceful compatibility if caller placed a raw harness instance ID into capability_id.
		return []rankedCandidateProfile{{
			profile: domain.CapabilityProfile{
				ID:                "_override:" + wantID,
				HarnessInstanceID: wantID,
				Model:             strings.TrimSpace(intent.ModelOverride),
				ReasoningEffort:   strings.TrimSpace(intent.EffortOverride),
			},
			capScore: scoreWeightCapabilityPrimary,
		}}
	}

	wantTags := domain.NormalizeCapabilityTags(intent.PreferTags)
	if len(enabled) == 0 {
		h := strings.TrimSpace(baseHarness)
		if h == "" {
			return nil
		}
		return []rankedCandidateProfile{{
			profile: domain.CapabilityProfile{
				ID:                "_override:" + h,
				HarnessInstanceID: h,
				Model:             strings.TrimSpace(intent.ModelOverride),
				ReasoningEffort:   strings.TrimSpace(intent.EffortOverride),
			},
			capScore: scoreWeightCapabilityDefault,
		}}
	}

	out := make([]rankedCandidateProfile, 0, len(enabled)*2)
	for i, p := range enabled {
		cands := resolveRoleCandidates(p, byID)
		if len(cands) == 0 {
			continue
		}
		bonus := priorityTieBonus(i, len(enabled))
		if len(wantTags) > 0 {
			hits := 0
			pTags := domain.NormalizeCapabilityTags(p.Tags)
			for _, wt := range wantTags {
				if slices.Contains(pTags, wt) {
					hits++
				}
			}
			bonus += scoreWeightCapabilityPrimary * (float64(hits) / float64(len(wantTags)))
		} else {
			if p.IsDefault {
				bonus += scoreWeightCapabilityDefault
			}
			if baseHarness != "" && cands[0].HarnessInstanceID == baseHarness {
				bonus += scoreWeightCapabilityDefault * 0.6
			}
		}
		if intent.NeedsVision && p.SupportsVision {
			bonus += scoreWeightVisionMatch
		}
		for ci, c := range cands {
			cp := p
			cp.HarnessInstanceID = c.HarnessInstanceID
			cp.Model = c.Model
			cp.ReasoningEffort = c.ReasoningEffort
			cp.AllowedNodeIDs = c.AllowedNodeIDs
			candBonus := bonus - float64(ci)*4.0
			out = append(out, rankedCandidateProfile{
				profile:    cp,
				capScore:   candBonus,
				isFallback: ci > 0,
				order:      i*16 + ci,
			})
		}
	}
	return out
}

func allowedNodeOrderBonus(idx, total int) float64 {
	if idx < 0 || total <= 1 {
		return 0
	}
	ratio := float64(total-1-idx) / float64(total-1)
	return scoreWeightAllowedNodeOrder * ratio
}

// warmSessionCandidateBonus rewards keeping an already-eligible primary/non-fallback (node, harness, model)
// tuple warm within capability-allowed candidates without ever letting a fallback outrank an eligible primary.
func warmSessionCandidateBonus(nodeID string, cand rankedCandidateProfile, warmNodeID string, intent JointScheduleIntent) float64 {
	if cand.isFallback || warmNodeID == "" || intent.WarmSessionHarnessID == "" {
		return 0
	}
	if !strings.EqualFold(nodeID, warmNodeID) || cand.profile.HarnessInstanceID != intent.WarmSessionHarnessID {
		return 0
	}
	bonus := scoreWeightSessionHarnessWarmth
	if wantModel := strings.TrimSpace(intent.WarmSessionModel); wantModel != "" && strings.EqualFold(strings.TrimSpace(cand.profile.Model), wantModel) {
		bonus += scoreWeightSessionModelWarmth
	}
	return bonus
}

func priorityTieBonus(index, total int) float64 {
	if total <= 1 {
		return scoreWeightPriorityTieMax
	}
	ratio := float64(total-1-index) / float64(total-1)
	return scoreWeightPriorityTieMax * ratio
}

func nodeSupportsProfileModel(n domain.Node, harnessID, model string) bool {
	return nodeSupportsProfileModelWithPolicy(n, harnessID, model, false)
}

func nodeSupportsProfileModelWithPolicy(n domain.Node, harnessID, model string, allowUnprobed bool) bool {
	cleanModel := strings.TrimSpace(model)
	if cleanModel == "" || strings.TrimSpace(harnessID) == "" {
		return true
	}
	// Fail-closed for CapabilityProfiles: a concrete model requires the target Node's harness
	// descriptor to explicitly advertise that model. Explicit caller/sticky overrides may proceed
	// only when the target Node has no probed model list at all.
	for _, desc := range n.HarnessDescriptors {
		if desc.ID != harnessID {
			continue
		}
		if len(desc.AvailableModels) == 0 {
			return allowUnprobed
		}
		return slices.Contains(desc.AvailableModels, cleanModel)
	}
	return allowUnprobed
}

// MatchUniqueOnlineNodeMention returns the matching online Node ID when prompt unambiguously
// references exactly one online node by ID using ASCII word boundaries (e.g. "on worker-1 ...").
func MatchUniqueOnlineNodeMention(prompt string, nodes []domain.Node) string {
	lowerPrompt := strings.ToLower(strings.TrimSpace(prompt))
	if lowerPrompt == "" || len(nodes) == 0 {
		return ""
	}
	var matched string
	for _, n := range nodes {
		if !domain.CanScheduleOnNode(n.State) {
			continue
		}
		id := strings.TrimSpace(n.ID)
		if len(id) < 3 {
			continue
		}
		if containsNodeToken(lowerPrompt, strings.ToLower(id)) {
			if matched != "" && matched != id {
				return ""
			}
			matched = id
		}
	}
	return matched
}

func containsNodeToken(lowerText, lowerToken string) bool {
	offset := 0
	for {
		idx := strings.Index(lowerText[offset:], lowerToken)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(lowerToken)
		leftOK := start == 0 || !isNodeIdentByte(lowerText[start-1])
		rightOK := end == len(lowerText) || !isNodeIdentByte(lowerText[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isNodeIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-' || b == '/' || b == '.'
}

// hasEnabledCapabilityProfiles reports whether at least one enabled CapabilityProfile has
// concrete candidates (direct or via FollowCapabilityID).
func hasEnabledCapabilityProfiles(profiles []domain.CapabilityProfile) bool {
	byID := enabledProfilesByID(profiles)
	for _, p := range byID {
		if len(resolveRoleCandidates(p, byID)) > 0 {
			return true
		}
	}
	return false
}

// hasConfiguredRoleModels reports whether at least one enabled CapabilityProfile declares an
// explicit non-empty model. Used to distinguish user-configured Dispatch Roles from bare
// legacy/test profiles whose model is empty.
func hasConfiguredRoleModels(profiles []domain.CapabilityProfile) bool {
	byID := enabledProfilesByID(profiles)
	for _, p := range byID {
		for _, c := range resolveRoleCandidates(p, byID) {
			if strings.TrimSpace(c.Model) != "" {
				return true
			}
		}
	}
	return false
}

// matchProfileIDForFailedRun resolves the enabled CapabilityProfile ID that best matches a
// failed Run so quota handoff stays strictly inside that role's candidate/fallback chain.
func matchProfileIDForFailedRun(profiles []domain.CapabilityProfile, failedRun domain.Run, preferredCapID string) string {
	byID := enabledProfilesByID(profiles)
	if len(byID) == 0 {
		return ""
	}
	cleanHarness := strings.TrimSpace(failedRun.HarnessInstanceID)
	cleanModel := strings.TrimSpace(failedRun.Model)
	matchesCandidate := func(p domain.CapabilityProfile, exactModel bool) bool {
		for _, c := range resolveRoleCandidates(p, byID) {
			if c.HarnessInstanceID != cleanHarness {
				continue
			}
			if exactModel {
				if cleanModel != "" && strings.TrimSpace(c.Model) == cleanModel {
					return true
				}
			} else {
				return true
			}
		}
		return false
	}

	if pref := strings.TrimSpace(preferredCapID); pref != "" {
		if p, ok := byID[pref]; ok && matchesCandidate(p, true) {
			return p.ID
		}
	}
	enabled := make([]domain.CapabilityProfile, 0, len(byID))
	var defaultID string
	for _, p := range byID {
		enabled = append(enabled, p)
		if p.IsDefault && defaultID == "" {
			defaultID = p.ID
		}
	}
	slices.SortFunc(enabled, func(a, b domain.CapabilityProfile) int {
		if a.IsDefault != b.IsDefault {
			if a.IsDefault {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.Priority, b.Priority); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if cleanModel != "" {
		for _, p := range enabled {
			if matchesCandidate(p, true) {
				return p.ID
			}
		}
	}
	if pref := strings.TrimSpace(preferredCapID); pref != "" {
		if _, ok := byID[pref]; ok {
			return pref
		}
	}
	if defaultID != "" {
		return defaultID
	}
	for _, p := range enabled {
		if matchesCandidate(p, false) {
			return p.ID
		}
	}
	return ""
}

func enabledProfilesByID(profiles []domain.CapabilityProfile) map[string]domain.CapabilityProfile {
	byID := make(map[string]domain.CapabilityProfile, len(profiles))
	for _, p := range profiles {
		if !p.Enabled {
			continue
		}
		if len(p.EffectiveCandidates()) == 0 && strings.TrimSpace(p.FollowCapabilityID) == "" {
			continue
		}
		byID[p.ID] = p
	}
	return byID
}
