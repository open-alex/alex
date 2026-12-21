package hub

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// ErrNoCapable is returned when no online Node satisfies the task's hard constraints
// (such as isolation=L1, required ready harness, or labels).
var ErrNoCapable = errors.New("[NO_CAPABLE]")

// SelectionRequest defines hard filtering rules for choosing an execution Node.
type SelectionRequest struct {
	PreferredNode domain.NodeID
	Harness       domain.HarnessKind
	Labels        map[string]string
	Isolation     string // "" (any) | "L0" | "L1" (Fail-Closed: never falls back to L0)
}

// EffectiveNodeIsolation returns a node's effective isolation level ("L0" or "L1").
func EffectiveNodeIsolation(n domain.Node) string {
	if strings.EqualFold(strings.TrimSpace(n.Isolation), domain.IsolationL1) {
		return domain.IsolationL1
	}
	if n.Isolation == "" && n.Labels != nil && strings.EqualFold(strings.TrimSpace(n.Labels["isolation"]), domain.IsolationL1) {
		return domain.IsolationL1
	}
	return domain.IsolationL0
}

// IsHarnessReady reports whether node n exposes harness h in a routable ready state.
// Unauthenticated ("needs_auth"), degraded ("degraded"), or unavailable harnesses are skipped.
func IsHarnessReady(n domain.Node, h domain.HarnessKind) bool {
	for _, nh := range n.Harnesses {
		if nh.Harness != h {
			continue
		}
		if nh.Status != "" && nh.Status != "ready" {
			return false
		}
		if nh.Health != nil {
			switch nh.Health.State {
			case domain.HealthNeedsAuth, domain.HealthDegraded, domain.HealthUnavailable:
				return false
			}
		}
		return true
	}
	return false
}

// SelectNodeForTask chooses an online Node matching all hard constraints.
// Isolation L1 is strictly Fail-Closed: if no online L1 node qualifies, ErrNoCapable is returned
// and L0 nodes are never selected as fallback.
func SelectNodeForTask(nodes []domain.Node, isOnline func(domain.NodeID) bool, req SelectionRequest) (domain.Node, error) {
	wantIso := strings.TrimSpace(req.Isolation)
	if wantIso == "" && req.Labels != nil {
		wantIso = strings.TrimSpace(req.Labels["isolation"])
	}
	wantIso = strings.ToUpper(wantIso)
	if wantIso != "" && wantIso != domain.IsolationL0 && wantIso != domain.IsolationL1 {
		return domain.Node{}, fmt.Errorf("%w unknown isolation %q", ErrNoCapable, wantIso)
	}
	requireL1 := wantIso == domain.IsolationL1

	var candidates []domain.Node
	onlineCount := 0
	for _, n := range nodes {
		if isOnline != nil && !isOnline(n.ID) {
			continue
		}
		onlineCount++
		if req.PreferredNode != "" && n.ID != req.PreferredNode && domain.NodeID(n.Name) != req.PreferredNode {
			continue
		}
		if wantIso != "" && EffectiveNodeIsolation(n) != wantIso {
			continue
		}
		if req.Harness != "" && !IsHarnessReady(n, req.Harness) {
			continue
		}
		if !labelsMatch(n.Labels, req.Labels) {
			continue
		}
		candidates = append(candidates, n)
	}

	if len(candidates) == 0 {
		if onlineCount == 0 {
			return domain.Node{}, fmt.Errorf("%w no online nodes available", ErrNoCapable)
		}
		if requireL1 {
			return domain.Node{}, fmt.Errorf("%w no online isolation=L1 node matches harness=%q labels=%v", ErrNoCapable, req.Harness, req.Labels)
		}
		return domain.Node{}, fmt.Errorf("%w no online node matches preferred=%q harness=%q labels=%v", ErrNoCapable, req.PreferredNode, req.Harness, req.Labels)
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].ActiveSlots != candidates[j].ActiveSlots {
			return candidates[i].ActiveSlots < candidates[j].ActiveSlots
		}
		return candidates[i].Name < candidates[j].Name
	})
	return candidates[0], nil
}
