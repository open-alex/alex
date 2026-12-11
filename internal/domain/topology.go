package domain

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// NodePolicyMode declares how a Space or Project builds its own requested execution Node set.
type NodePolicyMode string

const (
	// NodePolicyAll allows execution on every registered Node in the tenant.
	NodePolicyAll NodePolicyMode = "all"
	// NodePolicyExplicit limits declared Nodes to the entity's explicit binding set.
	NodePolicyExplicit NodePolicyMode = "explicit"
	// NodePolicyInherit inherits the parent Space's declared Node set (Project-only).
	NodePolicyInherit NodePolicyMode = "inherit"
)

// SpaceSubscriptionState controls how a subscribed Space appears in a user's workspace views.
type SpaceSubscriptionState string

// SpaceSubscriptionState values define sidebar presentation and attention filtering per user.
const (
	SpaceSubActive SpaceSubscriptionState = "active"
	SpaceSubMuted  SpaceSubscriptionState = "muted"
	SpaceSubHidden SpaceSubscriptionState = "hidden"
)

// SpaceNotifyMode governs outbound notification verbosity for a user's subscription to a Space.
type SpaceNotifyMode string

// SpaceNotifyMode values filter outbound channel notifications for a subscribed Space.
const (
	SpaceNotifyAll              SpaceNotifyMode = "all"
	SpaceNotifyDeliverablesOnly SpaceNotifyMode = "deliverables_only"
	SpaceNotifyMentionsOnly     SpaceNotifyMode = "mentions_only"
)

// DefaultSpaceTone is the neutral visual palette token assigned to new Spaces.
const DefaultSpaceTone = "accent"

// ValidateSpaceNodePolicyMode validates a Space-level node_policy_mode.
func ValidateSpaceNodePolicyMode(mode NodePolicyMode) error {
	switch mode {
	case NodePolicyAll, NodePolicyExplicit:
		return nil
	case NodePolicyInherit:
		return fmt.Errorf("%w: space node_policy_mode cannot be %q", ErrInvalidInput, mode)
	default:
		return fmt.Errorf("%w: invalid space node_policy_mode %q", ErrInvalidInput, mode)
	}
}

// ValidateProjectNodePolicyMode validates a Project-level node_policy_mode.
func ValidateProjectNodePolicyMode(mode NodePolicyMode) error {
	switch mode {
	case NodePolicyInherit, NodePolicyAll, NodePolicyExplicit:
		return nil
	default:
		return fmt.Errorf("%w: invalid project node_policy_mode %q", ErrInvalidInput, mode)
	}
}

// ValidateSpaceTone checks that tone belongs to the explicit UI badge palette.
func ValidateSpaceTone(tone string) error {
	switch tone {
	case "accent", "emerald", "amber", "violet", "rose", "slate":
		return nil
	default:
		return fmt.Errorf("%w: invalid space tone %q", ErrInvalidInput, tone)
	}
}

// ValidateSpaceSubscriptionState validates a user subscription visibility state.
func ValidateSpaceSubscriptionState(state SpaceSubscriptionState) error {
	switch state {
	case SpaceSubActive, SpaceSubMuted, SpaceSubHidden:
		return nil
	default:
		return fmt.Errorf("%w: invalid subscription state %q", ErrInvalidInput, state)
	}
}

// ValidateSpaceNotifyMode validates a user subscription outbound notification filter.
func ValidateSpaceNotifyMode(mode SpaceNotifyMode) error {
	switch mode {
	case SpaceNotifyAll, SpaceNotifyDeliverablesOnly, SpaceNotifyMentionsOnly:
		return nil
	default:
		return fmt.Errorf("%w: invalid notify_mode %q", ErrInvalidInput, mode)
	}
}

// ValidateSpaceSlug checks the immutable filesystem-safe slug format `^[a-z0-9][a-z0-9_-]{0,63}$`.
func ValidateSpaceSlug(id string) error {
	if len(id) == 0 || len(id) > 64 {
		return fmt.Errorf("%w: space id must be 1..64 characters", ErrInvalidInput)
	}
	for i := range len(id) {
		c := id[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLower && !isDigit {
			return fmt.Errorf("%w: space id must start with [a-z0-9]", ErrInvalidInput)
		}
		if !isLower && !isDigit && c != '_' && c != '-' {
			return fmt.Errorf("%w: space id may only contain [a-z0-9_-]", ErrInvalidInput)
		}
	}
	return nil
}

// IsReservedSpaceID reports whether id is reserved by internal Brain/Vault namespaces or seeding.
func IsReservedSpaceID(id string) bool {
	trimmed := strings.TrimSpace(id)
	if IsReservedSecretSpace(trimmed) {
		return true
	}
	switch trimmed {
	case SharedSpaceID, SeedDefaultSpaceID, "me", "agents", "masks", "system":
		return true
	default:
		return false
	}
}

// ValidateNewSpaceID validates an immutable Space ID requested by user creation APIs.
func ValidateNewSpaceID(id string) error {
	if err := ValidateSpaceSlug(id); err != nil {
		return err
	}
	if IsReservedSpaceID(id) {
		return fmt.Errorf("%w: space id %q is reserved", ErrInvalidInput, id)
	}
	return nil
}

// UserSpaceSubscription captures one user's attention & notification preferences for a Space.
type UserSpaceSubscription struct {
	TenantID     string
	UserID       string
	SpaceID      string
	State        SpaceSubscriptionState
	Pinned       bool
	SortOrder    int
	NotifyMode   SpaceNotifyMode
	LastViewedAt *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// SpaceUsageCounts reports persisted entities currently anchored to a Space for safe deletion checks.
type SpaceUsageCounts struct {
	Projects         int64
	Repositories     int64
	ActiveMatters    int64
	OpenThreads      int64
	Agents           int64
	ChannelInstances int64
	Secrets          int64
}

// BlockingReasons lists human-readable non-zero entity counters that prevent deleting a Space.
func (c SpaceUsageCounts) BlockingReasons() []string {
	var reasons []string
	if c.Projects > 0 {
		reasons = append(reasons, fmt.Sprintf("%d project(s)", c.Projects))
	}
	if c.Repositories > 0 {
		reasons = append(reasons, fmt.Sprintf("%d repository(ies)", c.Repositories))
	}
	if c.ActiveMatters > 0 {
		reasons = append(reasons, fmt.Sprintf("%d active matter(s)", c.ActiveMatters))
	}
	if c.Agents > 0 {
		reasons = append(reasons, fmt.Sprintf("%d agent(s)", c.Agents))
	}
	if c.ChannelInstances > 0 {
		reasons = append(reasons, fmt.Sprintf("%d channel instance(s)", c.ChannelInstances))
	}
	if c.Secrets > 0 {
		reasons = append(reasons, fmt.Sprintf("%d vault secret(s)", c.Secrets))
	}
	return reasons
}

// TopologyDerivedReason traces why a Node was automatically pulled into an ancestor's effective set.
type TopologyDerivedReason struct {
	NodeID      string `json:"node_id"`
	SourceType  string `json:"source_type"` // "project" | "repository"
	SourceID    string `json:"source_id"`
	SourceLabel string `json:"source_label,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
}

// ResolvedNodeBinding is the deterministic expansion of one Space's or Project's execution Nodes.
type ResolvedNodeBinding struct {
	EntityType       string                  `json:"entity_type"` // "space" | "project"
	EntityID         string                  `json:"entity_id"`
	Mode             NodePolicyMode          `json:"mode"`
	DeclaredNodeIDs  []string                `json:"declared_node_ids"`
	ExplicitNodeIDs  []string                `json:"explicit_node_ids"`
	MinNodeIDs       []string                `json:"min_node_ids"`
	DerivedNodeIDs   []string                `json:"derived_node_ids"`
	EffectiveNodeIDs []string                `json:"effective_node_ids"`
	DerivedReasons   []TopologyDerivedReason `json:"derived_reasons"`
	ExpandedToAll    bool                    `json:"expanded_to_all"`
}

// SpaceNodePolicyInput describes the Space root fed into ResolveTopologyNodeBindings.
type SpaceNodePolicyInput struct {
	ID               string
	Mode             NodePolicyMode
	LockNodeBoundary bool
	ExplicitNodeIDs  []string
}

// ProjectNodePolicyInput describes one Project inside the Space.
// Archived projects are resolved for display but excluded from upward expansion into Space.Min.
type ProjectNodePolicyInput struct {
	ID              string
	Title           string
	Archived        bool
	Mode            NodePolicyMode
	ExplicitNodeIDs []string
	RepositoryIDs   []string
}

// RepositoryNodePolicyInput describes one Repository owned by the Space.
type RepositoryNodePolicyInput struct {
	ID           string
	Slug         string
	BoundNodeIDs []string
}

// TopologyNodeInput is the self-contained snapshot evaluated by ResolveTopologyNodeBindings.
type TopologyNodeInput struct {
	AllNodeIDs   []string
	Space        SpaceNodePolicyInput
	Projects     []ProjectNodePolicyInput
	Repositories []RepositoryNodePolicyInput
}

// TopologyNodeResolution holds deterministic effective Node sets preserving Eff(Space) ⊇ Eff(Project) ⊇ Eff(Repository).
type TopologyNodeResolution struct {
	LockNodeBoundary bool
	Space            ResolvedNodeBinding
	Projects         map[string]ResolvedNodeBinding
}

// TopologyAutoExpansion reports ancestor widening produced when moving from one binding snapshot to another.
type TopologyAutoExpansion struct {
	EntityType    string                  `json:"entity_type"` // "space" | "project"
	EntityID      string                  `json:"entity_id"`
	AddedNodeIDs  []string                `json:"added_node_ids"`
	ExpandedToAll bool                    `json:"expanded_to_all"`
	Reasons       []TopologyDerivedReason `json:"reasons"`
}

// NodeBoundaryLockedError wraps ErrNodeBoundaryLocked with the offending upward derivations.
type NodeBoundaryLockedError struct {
	SpaceID        string
	DerivedNodeIDs []string
	ExpandedToAll  bool
	Reasons        []TopologyDerivedReason
}

func (e *NodeBoundaryLockedError) Error() string {
	if e.ExpandedToAll {
		return fmt.Sprintf("%s: space %q would expand to all nodes", ErrNodeBoundaryLocked, e.SpaceID)
	}
	return fmt.Sprintf("%s: space %q rejects upward derivation of node(s) %s", ErrNodeBoundaryLocked, e.SpaceID, strings.Join(e.DerivedNodeIDs, ", "))
}

func (e *NodeBoundaryLockedError) Unwrap() error {
	return ErrNodeBoundaryLocked
}

// ResolveTopologyNodeBindings deterministically separates explicit declarations from child-derived
// requirements using strict bottom-up monotonic evaluation so Eff(Space) ⊇ Eff(Project) ⊇ Eff(Repo).
func ResolveTopologyNodeBindings(in TopologyNodeInput) TopologyNodeResolution {
	universe := normalizeNodeSet(in.AllNodeIDs)
	spaceMode := in.Space.Mode
	if spaceMode == "" {
		spaceMode = NodePolicyAll
	}
	spaceExplicit := normalizeNodeSet(in.Space.ExplicitNodeIDs)
	var spaceDecl []string
	if spaceMode == NodePolicyAll {
		spaceDecl = slices.Clone(universe)
	} else {
		spaceDecl = slices.Clone(spaceExplicit)
	}
	spaceDeclSet := toStringSet(spaceDecl)

	reposByID := make(map[string]RepositoryNodePolicyInput, len(in.Repositories))
	repoBound := make(map[string][]string, len(in.Repositories))
	linkedRepos := make(map[string]bool, len(in.Repositories))
	for _, r := range in.Repositories {
		reposByID[r.ID] = r
		repoBound[r.ID] = normalizeNodeSet(r.BoundNodeIDs)
	}

	projects := slices.Clone(in.Projects)
	slices.SortFunc(projects, func(a, b ProjectNodePolicyInput) int {
		return cmp.Compare(a.ID, b.ID)
	})

	resolvedProjects := make(map[string]ResolvedNodeBinding, len(projects))
	spaceMinSet := make(map[string]bool)
	var spaceAllReasons []TopologyDerivedReason
	spaceExpandedToAll := false

	for _, p := range projects {
		pMode := p.Mode
		if pMode == "" {
			pMode = NodePolicyInherit
		}
		pExplicit := normalizeNodeSet(p.ExplicitNodeIDs)
		var pDecl []string
		switch pMode {
		case NodePolicyAll:
			pDecl = slices.Clone(universe)
		case NodePolicyExplicit:
			pDecl = slices.Clone(pExplicit)
		case NodePolicyInherit:
			pDecl = slices.Clone(spaceDecl)
		default:
			pDecl = slices.Clone(spaceDecl)
		}
		pDeclSet := toStringSet(pDecl)

		pMinSet := make(map[string]bool)
		var pReasons []TopologyDerivedReason
		seenRepo := make(map[string]bool, len(p.RepositoryIDs))
		for _, rid := range p.RepositoryIDs {
			if seenRepo[rid] {
				continue
			}
			seenRepo[rid] = true
			linkedRepos[rid] = true
			r, ok := reposByID[rid]
			if !ok {
				continue
			}
			for _, nid := range repoBound[rid] {
				pMinSet[nid] = true
				reason := TopologyDerivedReason{
					NodeID:      nid,
					SourceType:  "repository",
					SourceID:    r.ID,
					SourceLabel: r.Slug,
					ProjectID:   p.ID,
				}
				if !pDeclSet[nid] {
					pReasons = append(pReasons, reason)
				}
				if !p.Archived {
					spaceMinSet[nid] = true
					spaceAllReasons = append(spaceAllReasons, reason)
				}
			}
		}

		pMin := sortedKeys(pMinSet)
		pDerived := diffSorted(pMin, pDeclSet)
		pEffective := unionSorted(pDecl, pMin)
		sortDerivedReasons(pReasons)
		resolvedProjects[p.ID] = ResolvedNodeBinding{
			EntityType:       "project",
			EntityID:         p.ID,
			Mode:             pMode,
			DeclaredNodeIDs:  nonNilSlice(pDecl),
			ExplicitNodeIDs:  nonNilSlice(pExplicit),
			MinNodeIDs:       nonNilSlice(pMin),
			DerivedNodeIDs:   nonNilSlice(pDerived),
			EffectiveNodeIDs: nonNilSlice(pEffective),
			DerivedReasons:   nonNilReasons(pReasons),
		}

		if p.Archived {
			continue
		}
		switch pMode {
		case NodePolicyInherit:
			// Repository requirements were already propagated above via spaceMinSet.
		case NodePolicyExplicit:
			for _, nid := range pExplicit {
				spaceMinSet[nid] = true
				spaceAllReasons = append(spaceAllReasons, TopologyDerivedReason{
					NodeID:      nid,
					SourceType:  "project",
					SourceID:    p.ID,
					SourceLabel: p.Title,
					ProjectID:   p.ID,
				})
			}
		case NodePolicyAll:
			if spaceMode == NodePolicyExplicit {
				spaceExpandedToAll = true
			}
			for _, nid := range universe {
				spaceMinSet[nid] = true
				spaceAllReasons = append(spaceAllReasons, TopologyDerivedReason{
					NodeID:      nid,
					SourceType:  "project",
					SourceID:    p.ID,
					SourceLabel: p.Title,
					ProjectID:   p.ID,
				})
			}
		}
	}

	// Unlinked repositories owned directly by the Space still uphold Eff(Space) ⊇ Eff(Repository).
	for _, r := range in.Repositories {
		if linkedRepos[r.ID] {
			continue
		}
		for _, nid := range repoBound[r.ID] {
			spaceMinSet[nid] = true
			spaceAllReasons = append(spaceAllReasons, TopologyDerivedReason{
				NodeID:      nid,
				SourceType:  "repository",
				SourceID:    r.ID,
				SourceLabel: r.Slug,
			})
		}
	}

	spaceMin := sortedKeys(spaceMinSet)
	spaceDerived := diffSorted(spaceMin, spaceDeclSet)
	spaceDerivedSet := toStringSet(spaceDerived)
	spaceReasons := make([]TopologyDerivedReason, 0, len(spaceAllReasons))
	for _, reason := range spaceAllReasons {
		if spaceDerivedSet[reason.NodeID] {
			spaceReasons = append(spaceReasons, reason)
		}
	}
	sortDerivedReasons(spaceReasons)
	spaceEffective := unionSorted(spaceDecl, spaceMin)

	return TopologyNodeResolution{
		LockNodeBoundary: in.Space.LockNodeBoundary,
		Space: ResolvedNodeBinding{
			EntityType:       "space",
			EntityID:         in.Space.ID,
			Mode:             spaceMode,
			DeclaredNodeIDs:  nonNilSlice(spaceDecl),
			ExplicitNodeIDs:  nonNilSlice(spaceExplicit),
			MinNodeIDs:       nonNilSlice(spaceMin),
			DerivedNodeIDs:   nonNilSlice(spaceDerived),
			EffectiveNodeIDs: nonNilSlice(spaceEffective),
			DerivedReasons:   nonNilReasons(spaceReasons),
			ExpandedToAll:    spaceExpandedToAll,
		},
		Projects: resolvedProjects,
	}
}

// ComputeTopologyAutoExpansions lists every Space or Project whose effective binding widened.
func ComputeTopologyAutoExpansions(before, after TopologyNodeResolution) []TopologyAutoExpansion {
	var out []TopologyAutoExpansion
	if exp, ok := diffBindingExpansion(before.Space, after.Space); ok {
		out = append(out, exp)
	}
	projectIDs := make([]string, 0, len(after.Projects))
	for pid := range after.Projects {
		projectIDs = append(projectIDs, pid)
	}
	slices.Sort(projectIDs)
	for _, pid := range projectIDs {
		prev, existed := before.Projects[pid]
		if !existed {
			continue
		}
		if exp, ok := diffBindingExpansion(prev, after.Projects[pid]); ok {
			out = append(out, exp)
		}
	}
	if out == nil {
		return []TopologyAutoExpansion{}
	}
	return out
}

// CheckSpaceBoundaryLock rejects resolutions where a locked Space would widen beyond its declaration.
func CheckSpaceBoundaryLock(res TopologyNodeResolution) error {
	if !res.LockNodeBoundary {
		return nil
	}
	if len(res.Space.DerivedNodeIDs) == 0 && !res.Space.ExpandedToAll {
		return nil
	}
	return &NodeBoundaryLockedError{
		SpaceID:        res.Space.EntityID,
		DerivedNodeIDs: slices.Clone(res.Space.DerivedNodeIDs),
		ExpandedToAll:  res.Space.ExpandedToAll,
		Reasons:        slices.Clone(res.Space.DerivedReasons),
	}
}

func diffBindingExpansion(before, after ResolvedNodeBinding) (TopologyAutoExpansion, bool) {
	prevSet := toStringSet(before.EffectiveNodeIDs)
	added := diffSorted(after.EffectiveNodeIDs, prevSet)
	widenedToAll := !before.ExpandedToAll && after.ExpandedToAll
	if len(added) == 0 && !widenedToAll {
		return TopologyAutoExpansion{}, false
	}
	addedSet := toStringSet(added)
	reasons := make([]TopologyDerivedReason, 0, len(after.DerivedReasons))
	for _, r := range after.DerivedReasons {
		if addedSet[r.NodeID] {
			reasons = append(reasons, r)
		}
	}
	return TopologyAutoExpansion{
		EntityType:    after.EntityType,
		EntityID:      after.EntityID,
		AddedNodeIDs:  nonNilSlice(added),
		ExpandedToAll: widenedToAll,
		Reasons:       nonNilReasons(reasons),
	}, true
}

func normalizeNodeSet(ids []string) []string {
	if len(ids) == 0 {
		return []string{}
	}
	set := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id != "" {
			set[id] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func toStringSet(ids []string) map[string]bool {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k, v := range set {
		if v {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func diffSorted(sorted []string, exclude map[string]bool) []string {
	out := make([]string, 0)
	for _, id := range sorted {
		if !exclude[id] {
			out = append(out, id)
		}
	}
	return out
}

func unionSorted(a, b []string) []string {
	set := make(map[string]bool, len(a)+len(b))
	for _, id := range a {
		set[id] = true
	}
	for _, id := range b {
		set[id] = true
	}
	return sortedKeys(set)
}

func sortDerivedReasons(reasons []TopologyDerivedReason) {
	slices.SortFunc(reasons, func(a, b TopologyDerivedReason) int {
		if c := cmp.Compare(a.NodeID, b.NodeID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.SourceType, b.SourceType); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ProjectID, b.ProjectID); c != 0 {
			return c
		}
		return cmp.Compare(a.SourceID, b.SourceID)
	})
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilReasons(r []TopologyDerivedReason) []TopologyDerivedReason {
	if r == nil {
		return []TopologyDerivedReason{}
	}
	return r
}
