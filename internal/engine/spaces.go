package engine

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// SpaceView combines a generic Space with the caller's subscription state, resolved Node policy,
// and optional live usage counts (populated by GetSpace for safe deletion UX).
type SpaceView struct {
	Space        domain.Space
	Subscription domain.UserSpaceSubscription
	NodeBinding  domain.ResolvedNodeBinding
	Usage        *domain.SpaceUsageCounts
}

// CreateSpaceInput describes a new generic isolation Space.
type CreateSpaceInput struct {
	ID               string
	Name             string
	Description      string
	Tone             string
	DefaultRequires  map[string]string
	NodePolicyMode   domain.NodePolicyMode
	LockNodeBoundary bool
	ExplicitNodeIDs  []string
	IsDefault        bool
	Pinned           bool
	SortOrder        int
	NotifyMode       domain.SpaceNotifyMode
}

// UpdateSpaceInput carries mutable Space metadata changes (nil pointer leaves the field unchanged).
type UpdateSpaceInput struct {
	Name            *string
	Description     *string
	Tone            *string
	DefaultNodeID   *string
	DefaultRequires map[string]string // non-nil replaces the map
	IsDefault       *bool
}

// UpdateSpaceNodePolicyInput updates a Space's declared execution Node policy.
type UpdateSpaceNodePolicyInput struct {
	NodePolicyMode   domain.NodePolicyMode
	LockNodeBoundary *bool
	ExplicitNodeIDs  []string // non-nil replaces space_node_bindings
	HasExplicitNodes bool
}

// UpdateSpaceNodePolicyResult returns the updated Space alongside any upward expansion diff.
type UpdateSpaceNodePolicyResult struct {
	Space        SpaceView
	AutoExpanded []domain.TopologyAutoExpansion
}

// UpdateSpaceSubscriptionInput updates the caller's visibility and notification subscription for a Space.
type UpdateSpaceSubscriptionInput struct {
	State      *domain.SpaceSubscriptionState
	Pinned     *bool
	SortOrder  *int
	NotifyMode *domain.SpaceNotifyMode
	MarkViewed bool
}

// ResolveDefaultSpaceID returns the tenant's active default Space ID (e.g. "personal" on upgraded
// instances or "default" on brand-new installations), falling back to domain.DefaultSpaceID.
func (s *Service) ResolveDefaultSpaceID(ctx context.Context, scope domain.AuthScope) string {
	if s == nil || s.store == nil || s.store.Spaces() == nil {
		return domain.DefaultSpaceID
	}
	sp, ok, err := s.store.Spaces().GetDefaultSpace(ctx, scope)
	if err != nil || !ok || strings.TrimSpace(sp.ID) == "" {
		return domain.DefaultSpaceID
	}
	return sp.ID
}

// ListSpaces lists Spaces visible to scope sorted by pinned, default status, sort_order, and creation time.
func (s *Service) ListSpaces(ctx context.Context, scope domain.AuthScope, includeHidden bool) ([]SpaceView, error) {
	spaces, err := s.store.Spaces().ListSpaces(ctx, scope)
	if err != nil {
		return nil, fmt.Errorf("spaces.list: %w", err)
	}
	subs, err := s.store.Spaces().ListUserSpaceSubscriptions(ctx, scope)
	if err != nil {
		return nil, fmt.Errorf("spaces.list_subs: %w", err)
	}
	subBySpace := make(map[string]domain.UserSpaceSubscription, len(subs))
	for _, sub := range subs {
		subBySpace[sub.SpaceID] = sub
	}
	bindingsBySpace, err := s.store.Spaces().ListAllSpaceNodeBindings(ctx, scope)
	if err != nil {
		return nil, fmt.Errorf("spaces.list_bindings: %w", err)
	}
	allNodeIDs, err := s.listTenantNodeIDs(ctx, s.store, scope)
	if err != nil {
		return nil, fmt.Errorf("spaces.list_nodes: %w", err)
	}

	out := make([]SpaceView, 0, len(spaces))
	for _, sp := range spaces {
		sub, ok := subBySpace[sp.ID]
		if !ok {
			sub = defaultSubscriptionForSpace(scope, sp)
		}
		if !includeHidden && sub.State == domain.SpaceSubHidden {
			continue
		}
		snap, tErr := s.loadSpaceTopology(ctx, s.store, scope, sp, allNodeIDs, bindingsBySpace[sp.ID], true)
		if tErr != nil {
			return nil, fmt.Errorf("spaces.list.topology(%s): %w", sp.ID, tErr)
		}
		out = append(out, SpaceView{
			Space:        sp,
			Subscription: sub,
			NodeBinding:  snap.resolution.Space,
		})
	}
	slices.SortFunc(out, compareSpaceViews)
	return out, nil
}

// GetSpace loads one Space with the caller's subscription, resolved Node policy, and deletion usage counts.
func (s *Service) GetSpace(ctx context.Context, scope domain.AuthScope, id string) (SpaceView, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return SpaceView{}, fmt.Errorf("%w: space id is required", domain.ErrInvalidInput)
	}
	sp, err := s.store.Spaces().GetSpace(ctx, scope, cleanID)
	if err != nil {
		return SpaceView{}, err
	}
	view, err := s.hydrateSpaceView(ctx, s.store, scope, sp, true)
	if err != nil {
		return SpaceView{}, err
	}
	return view, nil
}

// CreateSpace validates and atomically creates a new generic Space with an active creator subscription.
func (s *Service) CreateSpace(ctx context.Context, scope domain.AuthScope, in CreateSpaceInput) (SpaceView, error) {
	id := strings.TrimSpace(in.ID)
	if err := domain.ValidateNewSpaceID(id); err != nil {
		return SpaceView{}, err
	}
	name, err := validateSpaceName(in.Name)
	if err != nil {
		return SpaceView{}, err
	}
	desc, err := validateSpaceDescription(in.Description)
	if err != nil {
		return SpaceView{}, err
	}
	tone := strings.TrimSpace(in.Tone)
	if tone == "" {
		tone = domain.DefaultSpaceTone
	}
	if err := domain.ValidateSpaceTone(tone); err != nil {
		return SpaceView{}, err
	}
	mode := in.NodePolicyMode
	if mode == "" {
		mode = domain.NodePolicyAll
	}
	if err := domain.ValidateSpaceNodePolicyMode(mode); err != nil {
		return SpaceView{}, err
	}
	notifyMode := in.NotifyMode
	if notifyMode == "" {
		notifyMode = domain.SpaceNotifyDeliverablesOnly
	}
	if err := domain.ValidateSpaceNotifyMode(notifyMode); err != nil {
		return SpaceView{}, err
	}
	reqLabels, err := sanitizeLabelMap(in.DefaultRequires)
	if err != nil {
		return SpaceView{}, err
	}
	now := s.now()
	var created domain.Space
	err = s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		explicitIDs, nErr := validateExplicitNodeIDs(txCtx, tx, scope, in.ExplicitNodeIDs)
		if nErr != nil {
			return nErr
		}
		created = domain.Space{
			ID:               id,
			TenantID:         scope.TenantID,
			OwnerUserID:      scope.UserID,
			Name:             name,
			Description:      desc,
			Tone:             tone,
			IsDefault:        false,
			NodePolicyMode:   mode,
			LockNodeBoundary: in.LockNodeBoundary,
			DefaultRequires:  reqLabels,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if cErr := tx.Spaces().CreateSpace(txCtx, scope, created); cErr != nil {
			return cErr
		}
		if len(explicitIDs) > 0 {
			if bErr := tx.Spaces().ReplaceSpaceNodeBindings(txCtx, scope, id, explicitIDs, now); bErr != nil {
				return bErr
			}
		}
		if in.IsDefault {
			if dErr := tx.Spaces().SetDefaultSpace(txCtx, scope, id, now); dErr != nil {
				return dErr
			}
			created.IsDefault = true
		}
		sub := domain.UserSpaceSubscription{
			TenantID:   scope.TenantID,
			UserID:     scope.UserID,
			SpaceID:    id,
			State:      domain.SpaceSubActive,
			Pinned:     in.Pinned,
			SortOrder:  in.SortOrder,
			NotifyMode: notifyMode,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if sErr := tx.Spaces().UpsertUserSpaceSubscription(txCtx, scope, sub); sErr != nil {
			return sErr
		}
		return appendSpaceAuditEvent(txCtx, tx, scope, id, "decision.space.created",
			fmt.Sprintf("space %q (%s) created (mode=%s)", name, id, mode),
			map[string]any{
				"space_id":           id,
				"name":               name,
				"tone":               tone,
				"is_default":         created.IsDefault,
				"node_policy_mode":   mode,
				"lock_node_boundary": in.LockNodeBoundary,
				"explicit_node_ids":  explicitIDs,
			}, now)
	})
	if err != nil {
		return SpaceView{}, err
	}
	return s.GetSpace(ctx, scope, created.ID)
}

// UpdateSpace patches mutable display fields, default_requires, or promotes the Space to tenant default.
func (s *Service) UpdateSpace(ctx context.Context, scope domain.AuthScope, id string, in UpdateSpaceInput) (SpaceView, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return SpaceView{}, fmt.Errorf("%w: space id is required", domain.ErrInvalidInput)
	}
	now := s.now()
	err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		cur, gErr := tx.Spaces().GetSpace(txCtx, scope, cleanID)
		if gErr != nil {
			return gErr
		}
		if in.Name != nil {
			name, vErr := validateSpaceName(*in.Name)
			if vErr != nil {
				return vErr
			}
			cur.Name = name
		}
		if in.Description != nil {
			desc, vErr := validateSpaceDescription(*in.Description)
			if vErr != nil {
				return vErr
			}
			cur.Description = desc
		}
		if in.Tone != nil {
			tone := strings.TrimSpace(*in.Tone)
			if vErr := domain.ValidateSpaceTone(tone); vErr != nil {
				return vErr
			}
			cur.Tone = tone
		}
		if in.DefaultNodeID != nil {
			cleanNode := strings.TrimSpace(*in.DefaultNodeID)
			if cleanNode != "" {
				if _, nErr := tx.Nodes().GetNode(txCtx, scope, cleanNode); nErr != nil {
					return fmt.Errorf("default_node_id %q: %w", cleanNode, nErr)
				}
			}
			cur.DefaultNodeID = cleanNode
		}
		if in.DefaultRequires != nil {
			labels, vErr := sanitizeLabelMap(in.DefaultRequires)
			if vErr != nil {
				return vErr
			}
			cur.DefaultRequires = labels
		}
		cur.UpdatedAt = now
		if uErr := tx.Spaces().UpdateSpace(txCtx, scope, cur); uErr != nil {
			return uErr
		}
		if in.IsDefault != nil {
			if !*in.IsDefault {
				if cur.IsDefault {
					return fmt.Errorf("%w: cannot unset default space directly; set another space as default instead", domain.ErrInvalidInput)
				}
			} else if !cur.IsDefault {
				if dErr := tx.Spaces().SetDefaultSpace(txCtx, scope, cleanID, now); dErr != nil {
					return dErr
				}
				// Ensure the newly promoted default space is never hidden for the caller.
				sub, ok, sErr := tx.Spaces().GetUserSpaceSubscription(txCtx, scope, cleanID)
				if sErr != nil {
					return sErr
				}
				if !ok {
					sub = defaultSubscriptionForSpace(scope, cur)
					sub.CreatedAt = now
				}
				if sub.State == domain.SpaceSubHidden {
					sub.State = domain.SpaceSubActive
				}
				sub.UpdatedAt = now
				if uErr := tx.Spaces().UpsertUserSpaceSubscription(txCtx, scope, sub); uErr != nil {
					return uErr
				}
			}
		}
		return appendSpaceAuditEvent(txCtx, tx, scope, cleanID, "decision.space.updated",
			fmt.Sprintf("space %q (%s) updated", cur.Name, cleanID),
			map[string]any{
				"space_id":   cleanID,
				"name":       cur.Name,
				"tone":       cur.Tone,
				"is_default": in.IsDefault,
			}, now)
	})
	if err != nil {
		return SpaceView{}, err
	}
	return s.GetSpace(ctx, scope, cleanID)
}

// UpdateSpaceNodePolicy atomically updates a Space's execution Node policy and records topology audit diffs.
func (s *Service) UpdateSpaceNodePolicy(ctx context.Context, scope domain.AuthScope, id string, in UpdateSpaceNodePolicyInput) (UpdateSpaceNodePolicyResult, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return UpdateSpaceNodePolicyResult{}, fmt.Errorf("%w: space id is required", domain.ErrInvalidInput)
	}
	if err := domain.ValidateSpaceNodePolicyMode(in.NodePolicyMode); err != nil {
		return UpdateSpaceNodePolicyResult{}, err
	}
	now := s.now()
	var autoExpanded []domain.TopologyAutoExpansion
	err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		cur, gErr := tx.Spaces().GetSpace(txCtx, scope, cleanID)
		if gErr != nil {
			return gErr
		}
		prevExplicit, bErr := tx.Spaces().ListSpaceNodeBindings(txCtx, scope, cleanID)
		if bErr != nil {
			return bErr
		}
		allNodeIDs, nErr := s.listTenantNodeIDs(txCtx, tx, scope)
		if nErr != nil {
			return nErr
		}
		nextExplicit := prevExplicit
		if in.HasExplicitNodes {
			validated, vErr := validateExplicitNodeIDs(txCtx, tx, scope, in.ExplicitNodeIDs)
			if vErr != nil {
				return vErr
			}
			nextExplicit = validated
		}
		nextLock := cur.LockNodeBoundary
		if in.LockNodeBoundary != nil {
			nextLock = *in.LockNodeBoundary
		}
		beforeSnap, tErr := s.loadSpaceTopology(txCtx, tx, scope, cur, allNodeIDs, prevExplicit, true)
		if tErr != nil {
			return tErr
		}
		candidateSpace := cur
		candidateSpace.NodePolicyMode = in.NodePolicyMode
		candidateSpace.LockNodeBoundary = nextLock
		before := beforeSnap.resolution
		after := domain.ResolveTopologyNodeBindings(buildTopologyNodeInput(
			allNodeIDs,
			candidateSpace,
			nextExplicit,
			beforeSnap.projects,
			beforeSnap.projExplicit,
			beforeSnap.projLinks,
			beforeSnap.repos,
			beforeSnap.repoBindings,
		))
		if lErr := domain.CheckSpaceBoundaryLock(after); lErr != nil {
			return lErr
		}
		cur.NodePolicyMode = in.NodePolicyMode
		cur.LockNodeBoundary = nextLock
		cur.UpdatedAt = now
		if uErr := tx.Spaces().UpdateSpace(txCtx, scope, cur); uErr != nil {
			return uErr
		}
		if in.HasExplicitNodes {
			if rErr := tx.Spaces().ReplaceSpaceNodeBindings(txCtx, scope, cleanID, nextExplicit, now); rErr != nil {
				return rErr
			}
		}
		autoExpanded = domain.ComputeTopologyAutoExpansions(before, after)
		if aErr := appendSpaceAuditEvent(txCtx, tx, scope, cleanID, "decision.topology.node_policy_updated",
			fmt.Sprintf("space %q node policy updated to %s (effective=%d)", cleanID, cur.NodePolicyMode, len(after.Space.EffectiveNodeIDs)),
			map[string]any{
				"space_id":           cleanID,
				"node_policy_mode":   cur.NodePolicyMode,
				"lock_node_boundary": cur.LockNodeBoundary,
				"explicit_node_ids":  after.Space.ExplicitNodeIDs,
				"derived_node_ids":   after.Space.DerivedNodeIDs,
				"effective_node_ids": after.Space.EffectiveNodeIDs,
			}, now); aErr != nil {
			return aErr
		}
		if len(autoExpanded) > 0 && len(after.Space.DerivedNodeIDs) > 0 {
			if eErr := appendSpaceAuditEvent(txCtx, tx, scope, cleanID, "decision.topology.auto_expanded",
				fmt.Sprintf("space %q effective node set expanded", cleanID),
				map[string]any{"auto_expanded": autoExpanded}, now); eErr != nil {
				return eErr
			}
		}
		return nil
	})
	if err != nil {
		return UpdateSpaceNodePolicyResult{}, err
	}
	view, err := s.GetSpace(ctx, scope, cleanID)
	if err != nil {
		return UpdateSpaceNodePolicyResult{}, err
	}
	if autoExpanded == nil {
		autoExpanded = []domain.TopologyAutoExpansion{}
	}
	return UpdateSpaceNodePolicyResult{
		Space:        view,
		AutoExpanded: autoExpanded,
	}, nil
}

// UpdateSpaceSubscription upserts the caller's attention state, pin/order, and notification filter.
func (s *Service) UpdateSpaceSubscription(ctx context.Context, scope domain.AuthScope, id string, in UpdateSpaceSubscriptionInput) (SpaceView, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return SpaceView{}, fmt.Errorf("%w: space id is required", domain.ErrInvalidInput)
	}
	now := s.now()
	err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		sp, gErr := tx.Spaces().GetSpace(txCtx, scope, cleanID)
		if gErr != nil {
			return gErr
		}
		sub, ok, sErr := tx.Spaces().GetUserSpaceSubscription(txCtx, scope, cleanID)
		if sErr != nil {
			return sErr
		}
		if !ok {
			sub = defaultSubscriptionForSpace(scope, sp)
			sub.CreatedAt = now
		}
		if in.State != nil {
			if vErr := domain.ValidateSpaceSubscriptionState(*in.State); vErr != nil {
				return vErr
			}
			if *in.State == domain.SpaceSubHidden && sp.IsDefault {
				return fmt.Errorf("%w: default space %q cannot be hidden; set another active space as default first", domain.ErrConflict, sp.ID)
			}
			sub.State = *in.State
		}
		if in.Pinned != nil {
			sub.Pinned = *in.Pinned
		}
		if in.SortOrder != nil {
			sub.SortOrder = *in.SortOrder
		}
		if in.NotifyMode != nil {
			if vErr := domain.ValidateSpaceNotifyMode(*in.NotifyMode); vErr != nil {
				return vErr
			}
			sub.NotifyMode = *in.NotifyMode
		}
		if in.MarkViewed {
			ts := now
			sub.LastViewedAt = &ts
		}
		sub.UpdatedAt = now
		return tx.Spaces().UpsertUserSpaceSubscription(txCtx, scope, sub)
	})
	if err != nil {
		return SpaceView{}, err
	}
	return s.GetSpace(ctx, scope, cleanID)
}

// DeleteSpace safely deletes an empty, non-default, non-reserved Space without cascading user data.
func (s *Service) DeleteSpace(ctx context.Context, scope domain.AuthScope, id string) error {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return fmt.Errorf("%w: space id is required", domain.ErrInvalidInput)
	}
	if domain.IsReservedSpaceID(cleanID) {
		return fmt.Errorf("%w: reserved space %q cannot be deleted", domain.ErrConflict, cleanID)
	}
	var secretCount int64
	if s.secretStore != nil {
		secrets, sErr := s.secretStore.ListSecrets(ctx, scope, cleanID)
		if sErr != nil {
			return fmt.Errorf("spaces.delete.list_secrets: %w", sErr)
		}
		secretCount = int64(len(secrets))
	}
	now := s.now()
	return s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		sp, gErr := tx.Spaces().GetSpace(txCtx, scope, cleanID)
		if gErr != nil {
			return gErr
		}
		if sp.IsDefault {
			return fmt.Errorf("%w: default space %q cannot be deleted; set another space as default first", domain.ErrConflict, sp.ID)
		}
		counts, cErr := tx.Spaces().GetSpaceUsageCounts(txCtx, scope, cleanID)
		if cErr != nil {
			return cErr
		}
		counts.Secrets = secretCount
		if reasons := counts.BlockingReasons(); len(reasons) > 0 {
			return fmt.Errorf("%w: space %q cannot be deleted while holding %s", domain.ErrConflict, sp.ID, strings.Join(reasons, ", "))
		}
		if dErr := tx.Spaces().DeleteSpace(txCtx, scope, cleanID); dErr != nil {
			return dErr
		}
		auditSpace := domain.DefaultSpaceID
		if defSp, ok, err := tx.Spaces().GetDefaultSpace(txCtx, scope); err == nil && ok {
			auditSpace = defSp.ID
		}
		return appendSpaceAuditEvent(txCtx, tx, scope, auditSpace, "decision.space.deleted",
			fmt.Sprintf("space %q (%s) deleted", sp.Name, cleanID),
			map[string]any{"deleted_space_id": cleanID, "name": sp.Name}, now)
	})
}

func (s *Service) hydrateSpaceView(ctx context.Context, repos domain.Repos, scope domain.AuthScope, sp domain.Space, withUsage bool) (SpaceView, error) {
	sub, ok, err := repos.Spaces().GetUserSpaceSubscription(ctx, scope, sp.ID)
	if err != nil {
		return SpaceView{}, err
	}
	if !ok {
		sub = defaultSubscriptionForSpace(scope, sp)
	}
	explicitIDs, err := repos.Spaces().ListSpaceNodeBindings(ctx, scope, sp.ID)
	if err != nil {
		return SpaceView{}, err
	}
	allNodeIDs, err := s.listTenantNodeIDs(ctx, repos, scope)
	if err != nil {
		return SpaceView{}, err
	}
	snap, err := s.loadSpaceTopology(ctx, repos, scope, sp, allNodeIDs, explicitIDs, true)
	if err != nil {
		return SpaceView{}, err
	}
	resolved := snap.resolution
	view := SpaceView{
		Space:        sp,
		Subscription: sub,
		NodeBinding:  resolved.Space,
	}
	if withUsage {
		counts, uErr := repos.Spaces().GetSpaceUsageCounts(ctx, scope, sp.ID)
		if uErr != nil {
			return SpaceView{}, uErr
		}
		if s.secretStore != nil {
			secrets, sErr := s.secretStore.ListSecrets(ctx, scope, sp.ID)
			if sErr != nil {
				return SpaceView{}, fmt.Errorf("spaces.usage.list_secrets: %w", sErr)
			}
			counts.Secrets = int64(len(secrets))
		}
		view.Usage = &counts
	}
	return view, nil
}

func (s *Service) listTenantNodeIDs(ctx context.Context, repos domain.Repos, scope domain.AuthScope) ([]string, error) {
	nodes, err := repos.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	slices.Sort(ids)
	return ids, nil
}

func validateExplicitNodeIDs(ctx context.Context, repos domain.Repos, scope domain.AuthScope, raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	nodes, err := repos.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return nil, err
	}
	known := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		known[n.ID] = struct{}{}
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		nid := strings.TrimSpace(item)
		if nid == "" {
			continue
		}
		if _, ok := known[nid]; !ok {
			return nil, fmt.Errorf("%w: unknown node_id %q", domain.ErrInvalidInput, nid)
		}
		if _, dup := seen[nid]; dup {
			continue
		}
		seen[nid] = struct{}{}
		out = append(out, nid)
	}
	slices.Sort(out)
	return out, nil
}

func validateSpaceName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("%w: space name is required", domain.ErrInvalidInput)
	}
	if utf8.RuneCountInString(name) > 80 {
		return "", fmt.Errorf("%w: space name must be at most 80 characters", domain.ErrInvalidInput)
	}
	return name, nil
}

func validateSpaceDescription(raw string) (string, error) {
	desc := strings.TrimSpace(raw)
	if utf8.RuneCountInString(desc) > 500 {
		return "", fmt.Errorf("%w: space description must be at most 500 characters", domain.ErrInvalidInput)
	}
	return desc, nil
}

func sanitizeLabelMap(in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for rawK, rawV := range in {
		k := strings.TrimSpace(rawK)
		v := strings.TrimSpace(rawV)
		if k == "" || v == "" {
			return nil, fmt.Errorf("%w: default_requires keys and values must be non-empty", domain.ErrInvalidInput)
		}
		if len(k) > 64 || len(v) > 128 {
			return nil, fmt.Errorf("%w: default_requires entry %q exceeds length limit", domain.ErrInvalidInput, k)
		}
		out[k] = v
	}
	return out, nil
}

func defaultSubscriptionForSpace(scope domain.AuthScope, sp domain.Space) domain.UserSpaceSubscription {
	order := 10
	if sp.IsDefault {
		order = 0
	}
	return domain.UserSpaceSubscription{
		TenantID:   scope.TenantID,
		UserID:     scope.UserID,
		SpaceID:    sp.ID,
		State:      domain.SpaceSubActive,
		Pinned:     false,
		SortOrder:  order,
		NotifyMode: domain.SpaceNotifyDeliverablesOnly,
		CreatedAt:  sp.CreatedAt,
		UpdatedAt:  sp.UpdatedAt,
	}
}

func compareSpaceViews(a, b SpaceView) int {
	if a.Subscription.Pinned != b.Subscription.Pinned {
		if a.Subscription.Pinned {
			return -1
		}
		return 1
	}
	if a.Space.IsDefault != b.Space.IsDefault {
		if a.Space.IsDefault {
			return -1
		}
		return 1
	}
	if c := cmp.Compare(a.Subscription.SortOrder, b.Subscription.SortOrder); c != 0 {
		return c
	}
	if !a.Space.CreatedAt.Equal(b.Space.CreatedAt) {
		if a.Space.CreatedAt.Before(b.Space.CreatedAt) {
			return -1
		}
		return 1
	}
	return cmp.Compare(a.Space.ID, b.Space.ID)
}

func appendSpaceAuditEvent(ctx context.Context, tx domain.Repos, scope domain.AuthScope, spaceID, kind, summary string, payload map[string]any, now time.Time) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("spaces.audit.marshal: %w", err)
	}
	return tx.Events().AppendEvent(ctx, scope, domain.Event{
		ID:          domain.NewID(),
		SpaceID:     spaceID,
		Visibility:  domain.VisibilitySpace,
		Source:      "engine",
		Identity:    domain.IdentityOwner,
		Kind:        kind,
		TraceID:     obs.GetCorrelation(ctx).TraceID,
		Summary:     summary,
		PayloadJSON: raw,
		OccurredAt:  now,
	})
}
