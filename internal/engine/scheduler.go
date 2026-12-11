// Package engine implements deterministic Matter/Step/Run orchestration,
// K8s-lite two-phase Node scheduling with decision audit explainability, and Gate resolution.
package engine

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	scoreWeightSessionWarmth   = 25.0
	scoreWeightDataLocality    = 20.0
	scoreWeightUncachedFloor   = 5.0
	scoreWeightProjectLocality = 15.0
	scoreWeightPreferredNode   = 40.0
	scoreWeightAgentDefault    = 10.0
	scoreWeightSpaceDefault    = 10.0
	scoreWeightPrefers         = 15.0
	scoreWeightFreeSlots       = 15.0
	scoreWeightLowCPU          = 10.0

	minDiskFreeBytesDefault = 512 * 1024 * 1024      // 512 MiB soft safety guard for non-repo turns.
	minDiskFreeBytesRepo    = 5 * 1024 * 1024 * 1024 // 5 GiB unified guard matching node.MinDiskFreeBytes.
)

// RepoScheduleRequirement specifies one Repository that a candidate Node must mount and satisfy.
type RepoScheduleRequirement struct {
	RepositoryID string
	Slug         string
	CacheKey     string
	AccessMode   domain.RepoAccessMode
	Bindings     map[string]domain.RepoNodeBinding // keyed by node_id
}

// ScheduleRequest describes constraints and locality hints for selecting an execution Node.
type ScheduleRequest struct {
	HarnessInstanceID     string
	Model                 string
	NeedsAttachments      bool
	Selector              domain.NodeSelector
	ExplicitNodeID        string
	PreferredNodeID       string
	AgentDefaultNodeID    string
	SpaceDefaultNodeID    string
	WarmSessionNodeID     string
	EnforceSpaceNodes     bool
	SpaceEffectiveNodes   []string
	EnforceProjectNodes   bool
	ProjectEffectiveNodes []string
	ProjectMinNodeIDs     []string
	RequiredRepos         []RepoScheduleRequirement
	RequiresRepoDisk      bool
	AllowUnprobedModel    bool
	Now                   time.Time
}

// CandidateDecision captures why a Node was eliminated or how it was scored.
type CandidateDecision struct {
	NodeID   string  `json:"node_id"`
	NodeName string  `json:"node_name"`
	Eligible bool    `json:"eligible"`
	Reason   string  `json:"reason,omitempty"`
	Score    float64 `json:"score,omitempty"`
}

// ScheduleResult contains the chosen Node and full Filter/Score audit breakdown.
type ScheduleResult struct {
	Chosen    *domain.Node        `json:"-"`
	ChosenID  string              `json:"chosen_node_id,omitempty"`
	Decisions []CandidateDecision `json:"decisions"`
}

// MergeRequiredLabels combines layered selector `requires` maps (e.g. Space -> Project -> Task)
// and rejects conflicting non-empty values for the same key with *domain.LabelConflictError.
func MergeRequiredLabels(layers ...map[string]string) (map[string]string, error) {
	merged := make(map[string]string)
	for _, layer := range layers {
		if len(layer) == 0 {
			continue
		}
		for _, k := range slices.Sorted(maps.Keys(layer)) {
			ck := strings.TrimSpace(k)
			cv := strings.TrimSpace(layer[k])
			if ck == "" || cv == "" {
				continue
			}
			if prev, exists := merged[ck]; exists && prev != cv {
				return nil, &domain.LabelConflictError{Key: ck, Left: prev, Right: cv}
			}
			merged[ck] = cv
		}
	}
	return merged, nil
}

// CheckDisjointRepoNodes verifies that when two or more Repositories are jointly requested for
// a single Run/Step (and each individual repo has at least one verified Node), their verified
// Node sets have a non-empty intersection; otherwise it returns *domain.DisjointRepoNodesError.
func CheckDisjointRepoNodes(reqs []RepoScheduleRequirement) error {
	if len(reqs) < 2 {
		return nil
	}
	repoNodes := make(map[string][]string, len(reqs))
	var intersection map[string]bool
	for i, r := range reqs {
		eligible := make([]string, 0, len(r.Bindings))
		for nodeID, b := range r.Bindings {
			if domain.RepoVerifyAllowsAccess(b.VerifyStatus, r.AccessMode) {
				eligible = append(eligible, nodeID)
			}
		}
		slices.Sort(eligible)
		key := r.Slug
		if key == "" {
			key = r.RepositoryID
		}
		repoNodes[key] = eligible
		if len(eligible) == 0 {
			// Single unverified/unbound repo should surface repo_unbound / repo_access_unverified from PickNode.
			return nil
		}
		if i == 0 {
			intersection = make(map[string]bool, len(eligible))
			for _, nid := range eligible {
				intersection[nid] = true
			}
			continue
		}
		next := make(map[string]bool, len(intersection))
		for _, nid := range eligible {
			if intersection[nid] {
				next[nid] = true
			}
		}
		intersection = next
	}
	if len(intersection) == 0 {
		return &domain.DisjointRepoNodesError{RepoNodes: repoNodes}
	}
	return nil
}

// PickNode runs a 100% deterministic two-phase K8s-lite Filter + Score scheduler.
func PickNode(nodes []domain.Node, health []domain.HarnessHealth, req ScheduleRequest) (ScheduleResult, error) {
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	healthMap := indexHealth(health)
	poolCooling := coolingPools(health, now)

	sortedRepos := slices.Clone(req.RequiredRepos)
	slices.SortFunc(sortedRepos, func(a, b RepoScheduleRequirement) int {
		if c := cmp.Compare(a.Slug, b.Slug); c != 0 {
			return c
		}
		return cmp.Compare(a.RepositoryID, b.RepositoryID)
	})
	sortedReqKeys := slices.Sorted(maps.Keys(req.Selector.Requires))
	req.RequiredRepos = sortedRepos

	res := ScheduleResult{
		Decisions: make([]CandidateDecision, 0, len(nodes)),
	}
	var (
		bestNode  *domain.Node
		bestScore = -1.0
	)

	for i := range nodes {
		n := nodes[i]
		if reason := filterNode(n, req, sortedReqKeys, healthMap, poolCooling, now); reason != "" {
			res.Decisions = append(res.Decisions, CandidateDecision{
				NodeID:   n.ID,
				NodeName: n.Name,
				Eligible: false,
				Reason:   reason,
			})
			continue
		}
		score := scoreNode(n, req)
		res.Decisions = append(res.Decisions, CandidateDecision{
			NodeID:   n.ID,
			NodeName: n.Name,
			Eligible: true,
			Score:    score,
		})
		if score > bestScore || (score == bestScore && (bestNode == nil || n.ID < bestNode.ID)) {
			bestScore = score
			nCopy := n
			bestNode = &nCopy
		}
	}

	if bestNode == nil {
		return res, domain.ErrNodeNotOnline
	}
	res.Chosen = bestNode
	res.ChosenID = bestNode.ID
	return res, nil
}

func filterNode(
	n domain.Node,
	req ScheduleRequest,
	sortedReqKeys []string,
	healthMap map[string]domain.HarnessHealth,
	poolCooling map[string]bool,
	now time.Time,
) string {
	if explicit := strings.TrimSpace(req.ExplicitNodeID); explicit != "" {
		if n.ID != explicit {
			return "not_explicit_node"
		}
		if req.EnforceSpaceNodes && !slices.Contains(req.SpaceEffectiveNodes, n.ID) {
			return "explicit_node_outside_scope"
		}
		if req.EnforceProjectNodes && !slices.Contains(req.ProjectEffectiveNodes, n.ID) {
			return "explicit_node_outside_scope"
		}
	}
	if req.EnforceSpaceNodes && !slices.Contains(req.SpaceEffectiveNodes, n.ID) {
		return "outside_space_nodes"
	}
	if req.EnforceProjectNodes && !slices.Contains(req.ProjectEffectiveNodes, n.ID) {
		return "outside_project_nodes"
	}
	for _, repo := range req.RequiredRepos {
		label := repo.Slug
		if label == "" {
			label = repo.RepositoryID
		}
		b, ok := repo.Bindings[n.ID]
		if !ok {
			return "repo_unbound:" + label
		}
		if !domain.RepoVerifyAllowsAccess(b.VerifyStatus, repo.AccessMode) {
			return "repo_access_unverified:" + label + ":" + string(b.VerifyStatus)
		}
	}
	if !domain.CanScheduleOnNode(n.State) {
		return "node_not_online:" + string(n.State)
	}
	if n.CapacitySlots <= 0 || n.ActiveSlots >= n.CapacitySlots {
		return "capacity_full"
	}
	minDisk := int64(minDiskFreeBytesDefault)
	if req.RequiresRepoDisk || len(req.RequiredRepos) > 0 {
		minDisk = minDiskFreeBytesRepo
	}
	if n.DiskFreeBytes > 0 && n.DiskFreeBytes < minDisk {
		return "low_disk_space"
	}
	for _, k := range sortedReqKeys {
		want := req.Selector.Requires[k]
		if got, ok := n.Labels[k]; !ok || got != want {
			return "missing_label:" + k + "=" + want
		}
	}
	if req.HarnessInstanceID != "" && len(n.HarnessInstances) > 0 {
		if !slices.Contains(n.HarnessInstances, req.HarnessInstanceID) {
			return "missing_harness:" + req.HarnessInstanceID
		}
	}
	if req.NeedsAttachments && !slices.Contains(n.Capabilities, domain.NodeCapInputAttachments) {
		return "missing_capability:" + domain.NodeCapInputAttachments
	}
	if !nodeSupportsProfileModelWithPolicy(n, req.HarnessInstanceID, req.Model, req.AllowUnprobedModel) {
		return "missing_model:" + strings.TrimSpace(req.Model)
	}
	if req.HarnessInstanceID != "" {
		if hh, ok := healthMap[n.ID+"|"+req.HarnessInstanceID]; ok {
			if isCooling(hh, now) {
				return "harness_cooling:" + string(hh.State)
			}
			if hh.QuotaPool != "" && poolCooling[hh.QuotaPool] {
				return "quota_pool_cooling:" + hh.QuotaPool
			}
		}
	}
	return ""
}

func scoreNode(n domain.Node, req ScheduleRequest) float64 {
	var score float64
	// 1. Session warmth (25 pts).
	if req.WarmSessionNodeID != "" && strings.EqualFold(n.ID, req.WarmSessionNodeID) {
		score += scoreWeightSessionWarmth
	}
	// 2. Data locality (20 pts for repo tasks, 5 pt uncached floor; 15 pts for Project Min(P) on non-repo tasks).
	if len(req.RequiredRepos) > 0 {
		perRepo := 0.0
		for _, repo := range req.RequiredRepos {
			b, ok := repo.Bindings[n.ID]
			if !ok {
				continue
			}
			if b.MountMode == domain.RepoMountAttached || (repo.CacheKey != "" && slices.Contains(n.CachedRepoKeys, repo.CacheKey)) {
				perRepo += scoreWeightDataLocality
			} else {
				perRepo += scoreWeightUncachedFloor
			}
		}
		score += perRepo / float64(len(req.RequiredRepos))
	} else if len(req.ProjectMinNodeIDs) > 0 && slices.Contains(req.ProjectMinNodeIDs, n.ID) {
		score += scoreWeightProjectLocality
	}
	// 3. Explicit soft affinity / default node (40 pts preferred so explicit node mentions beat warm session + space default, else 10 pts space/agent default).
	switch {
	case req.PreferredNodeID != "" && strings.EqualFold(n.ID, req.PreferredNodeID):
		score += scoreWeightPreferredNode
	case req.SpaceDefaultNodeID != "" && strings.EqualFold(n.ID, req.SpaceDefaultNodeID):
		score += scoreWeightSpaceDefault
	case req.AgentDefaultNodeID != "" && strings.EqualFold(n.ID, req.AgentDefaultNodeID):
		score += scoreWeightAgentDefault
	}
	// 4. Preferred labels (15 pts).
	if len(req.Selector.Prefers) > 0 {
		matched := 0
		for k, want := range req.Selector.Prefers {
			if n.Labels[k] == want {
				matched++
			}
		}
		score += scoreWeightPrefers * (float64(matched) / float64(len(req.Selector.Prefers)))
	} else {
		score += scoreWeightPrefers
	}
	// 5. Free slot headroom (15 pts).
	freeRatio := float64(n.CapacitySlots-n.ActiveSlots) / float64(n.CapacitySlots)
	if freeRatio < 0 {
		freeRatio = 0
	}
	score += scoreWeightFreeSlots * freeRatio
	// 6. Low CPU pressure (10 pts).
	cpuIdle := 1.0 - n.CPUUsage
	if cpuIdle < 0 {
		cpuIdle = 0
	}
	if cpuIdle > 1 {
		cpuIdle = 1
	}
	score += scoreWeightLowCPU * cpuIdle
	return score
}

func indexHealth(list []domain.HarnessHealth) map[string]domain.HarnessHealth {
	out := make(map[string]domain.HarnessHealth, len(list))
	for _, h := range list {
		out[h.NodeID+"|"+h.HarnessInstanceID] = h
	}
	return out
}

func coolingPools(list []domain.HarnessHealth, now time.Time) map[string]bool {
	out := make(map[string]bool)
	for _, h := range list {
		if h.QuotaPool != "" && isCooling(h, now) {
			out[h.QuotaPool] = true
		}
	}
	return out
}

func isCooling(h domain.HarnessHealth, now time.Time) bool {
	switch h.State {
	case domain.CircuitStateRateLimited, domain.CircuitStateQuotaExhausted:
		return h.CooldownUntil == nil || now.Before(*h.CooldownUntil)
	case domain.CircuitStateHealthy, domain.CircuitStateHalfOpen:
		return false
	default:
		return false
	}
}
