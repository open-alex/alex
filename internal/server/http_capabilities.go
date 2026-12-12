package server

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/mcp"
)

func strPtrNonEmpty(v string) *string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	cp := v
	return &cp
}

func (s *Server) handleListCapabilities(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	views, err := s.engine.ListCapabilityViews(r.Context(), scope)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	out := make([]openapi.CapabilityProfileDTO, 0, len(views))
	for _, v := range views {
		out = append(out, toCapabilityProfileDTO(v))
	}
	writeJSON(w, http.StatusOK, out)
}

func toDomainCandidates(raw *[]openapi.CapabilityCandidateDTO) []domain.CapabilityCandidate {
	if raw == nil {
		return nil
	}
	out := make([]domain.CapabilityCandidate, 0, len(*raw))
	for _, c := range *raw {
		out = append(out, domain.CapabilityCandidate{
			HarnessInstanceID: c.HarnessInstanceId,
			Model:             optStr(c.Model),
			ReasoningEffort:   optStr(c.ReasoningEffort),
			AllowedNodeIDs:    slices.Clone(c.AllowedNodeIds),
		})
	}
	return out
}

func toCandidateDTOs(raw []domain.CapabilityCandidate) []openapi.CapabilityCandidateDTO {
	out := make([]openapi.CapabilityCandidateDTO, 0, len(raw))
	for _, c := range raw {
		nodes := slices.Clone(c.AllowedNodeIDs)
		if nodes == nil {
			nodes = []string{}
		}
		out = append(out, openapi.CapabilityCandidateDTO{
			HarnessInstanceId: c.HarnessInstanceID,
			Model:             strPtrNonEmpty(c.Model),
			ReasoningEffort:   strPtrNonEmpty(c.ReasoningEffort),
			AllowedNodeIds:    nodes,
		})
	}
	return out
}

func (s *Server) handleCreateCapability(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CreateCapabilityProfileRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := engine.CreateCapabilityInput{
		ID:                 req.Id,
		Name:               optStr(req.Name),
		HarnessInstanceID:  optStr(req.HarnessInstanceId),
		Model:              optStr(req.Model),
		ReasoningEffort:    optStr(req.ReasoningEffort),
		Candidates:         toDomainCandidates(req.Candidates),
		FollowCapabilityID: optStr(req.FollowCapabilityId),
		Tier:               optStr(req.Tier),
		WhenToUse:          optStr(req.WhenToUse),
		CostTier:           optStr(req.CostTier),
		SpeedTier:          optStr(req.SpeedTier),
		SupportsVision:     req.SupportsVision != nil && *req.SupportsVision,
		IsDefault:          req.IsDefault != nil && *req.IsDefault,
		Enabled:            req.Enabled,
	}
	if req.AllowedNodeIds != nil {
		in.AllowedNodeIDs = *req.AllowedNodeIds
	}
	if req.Tags != nil {
		in.Tags = *req.Tags
	}
	if req.FallbackIds != nil {
		in.FallbackIDs = *req.FallbackIds
	}
	if req.Priority != nil {
		in.Priority = *req.Priority
	}
	created, err := s.engine.CreateCapabilityProfile(r.Context(), scope, in)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, s.resolveCapabilityDTO(r.Context(), scope, created))
}

func (s *Server) handleUpdateCapability(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.UpdateCapabilityProfileRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var candsPtr *[]domain.CapabilityCandidate
	if req.Candidates != nil {
		c := toDomainCandidates(req.Candidates)
		candsPtr = &c
	}
	updated, err := s.engine.UpdateCapabilityProfile(r.Context(), scope, r.PathValue("id"), engine.UpdateCapabilityInput{
		Name:               req.Name,
		AllowedNodeIDs:     req.AllowedNodeIds,
		HarnessInstanceID:  req.HarnessInstanceId,
		Model:              req.Model,
		ReasoningEffort:    req.ReasoningEffort,
		Candidates:         candsPtr,
		FollowCapabilityID: req.FollowCapabilityId,
		Tier:               req.Tier,
		Tags:               req.Tags,
		WhenToUse:          req.WhenToUse,
		CostTier:           req.CostTier,
		SpeedTier:          req.SpeedTier,
		SupportsVision:     req.SupportsVision,
		FallbackIDs:        req.FallbackIds,
		Priority:           req.Priority,
		IsDefault:          req.IsDefault,
		Enabled:            req.Enabled,
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.resolveCapabilityDTO(r.Context(), scope, updated))
}

func (s *Server) handleDeleteCapability(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if err := s.engine.DeleteCapabilityProfile(r.Context(), scope, r.PathValue("id")); err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleGetModelCatalog(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	q := r.URL.Query()
	refresh := q.Get("refresh") == "true" || q.Get("refresh") == "1"
	var extra []string
	if m := strings.TrimSpace(q.Get("model")); m != "" {
		extra = append(extra, m)
	}
	snap, err := s.engine.GetModelCatalogSnapshot(r.Context(), scope, extra, refresh)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	models := make(map[string]openapi.ModelIntelDTO, len(snap.Models))
	for k, v := range snap.Models {
		dto := openapi.ModelIntelDTO{
			Model:                v.Model,
			FoundInCatalog:       v.FoundInCatalog,
			MatchedId:            strPtrNonEmpty(v.MatchedID),
			Source:               v.Source,
			DisplayName:          strPtrNonEmpty(v.DisplayName),
			Description:          strPtrNonEmpty(v.Description),
			Family:               strPtrNonEmpty(v.Family),
			SupportsVision:       v.SupportsVision,
			SupportsReasoning:    v.SupportsReasoning,
			RecommendedRoles:     v.RecommendedRoles,
			RecommendedTags:      v.RecommendedTags,
			RecommendedCostTier:  v.RecommendedCostTier,
			RecommendedSpeedTier: v.RecommendedSpeedTier,
			RecommendedEffort:    strPtrNonEmpty(v.RecommendedEffort),
			RecommendedWhenToUse: v.RecommendedWhenToUse,
		}
		if v.ContextLimit > 0 {
			cl := v.ContextLimit
			dto.ContextLimit = &cl
		}
		if v.OutputLimit > 0 {
			ol := v.OutputLimit
			dto.OutputLimit = &ol
		}
		if v.CostInputPerM > 0 {
			ci := float32(v.CostInputPerM)
			dto.CostInputPerM = &ci
		}
		if v.CostOutputPerM > 0 {
			co := float32(v.CostOutputPerM)
			dto.CostOutputPerM = &co
		}
		if len(v.SupportedEfforts) > 0 {
			se := slices.Clone(v.SupportedEfforts)
			dto.SupportedEfforts = &se
		}
		models[k] = dto
	}
	localStats := make(map[string]openapi.LocalModelStatsDTO, len(snap.LocalStats))
	for k, v := range snap.LocalStats {
		localStats[k] = openapi.LocalModelStatsDTO{
			Key:               v.Key,
			NodeId:            v.NodeID,
			HarnessInstanceId: v.HarnessID,
			Model:             v.Model,
			Runs30d:           v.Runs30d,
			Succeeded30d:      v.Succeeded30d,
			SuccessRate:       float32(v.SuccessRate),
			AvgDurationSec:    float32(v.AvgDurationSec),
			AvgCostUsd:        float32(v.AvgCostUSD),
		}
	}
	writeJSON(w, http.StatusOK, openapi.ModelCatalogResponse{
		SyncedAt:         snap.SyncedAt,
		CatalogAvailable: snap.CatalogAvailable,
		CatalogSource:    snap.CatalogSource,
		Models:           models,
		LocalStats:       localStats,
	})
}

func (s *Server) handleListCapabilityRecommendations(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	templateID := strings.TrimSpace(r.URL.Query().Get("template"))
	recs, err := s.engine.SuggestStarterCapabilities(r.Context(), scope, templateID)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	out := make([]openapi.StarterCapabilityRecommendationDTO, 0, len(recs))
	for _, rec := range recs {
		tags := slices.Clone(rec.Tags)
		if tags == nil {
			tags = []string{}
		}
		fbs := slices.Clone(rec.FallbackIDs)
		if fbs == nil {
			fbs = []string{}
		}
		allowedNodes := slices.Clone(rec.AllowedNodeIDs)
		if allowedNodes == nil {
			allowedNodes = []string{}
		}
		out = append(out, openapi.StarterCapabilityRecommendationDTO{
			Id:                 rec.ID,
			Name:               rec.Name,
			AllowedNodeIds:     allowedNodes,
			HarnessInstanceId:  rec.HarnessInstanceID,
			Model:              strPtrNonEmpty(rec.Model),
			ReasoningEffort:    strPtrNonEmpty(rec.ReasoningEffort),
			Candidates:         toCandidateDTOs(rec.Candidates),
			FollowCapabilityId: strPtrNonEmpty(rec.FollowCapabilityID),
			Tier:               strPtrNonEmpty(rec.Tier),
			Tags:               tags,
			WhenToUse:          rec.WhenToUse,
			CostTier:           rec.CostTier,
			SpeedTier:          rec.SpeedTier,
			SupportsVision:     rec.SupportsVision,
			FallbackIds:        fbs,
			Priority:           rec.Priority,
			IsDefault:          rec.IsDefault,
			Reason:             rec.Reason,
			Playbook:           strPtrNonEmpty(rec.Playbook),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSimulateSchedule(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.SimulateScheduleRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := engine.SimulateScheduleInput{
		SpaceID:          optStr(req.SpaceId),
		ProjectID:        optStr(req.ProjectId),
		Prompt:           optStr(req.Prompt),
		CapabilityID:     optStr(req.CapabilityId),
		HarnessOverride:  optStr(req.HarnessInstanceId),
		ModelOverride:    optStr(req.Model),
		ExplicitNodeID:   optStr(req.ExplicitNodeId),
		PreferredNodeID:  optStr(req.PreferredNodeId),
		NeedsAttachments: req.NeedsAttachments != nil && *req.NeedsAttachments,
		NeedsVision:      req.NeedsVision != nil && *req.NeedsVision,
		ReadOnly:         req.Readonly != nil && *req.Readonly,
	}
	if req.RepoIds != nil {
		in.RepoIDs = *req.RepoIds
	}
	if req.PreferTags != nil {
		in.PreferTags = *req.PreferTags
	}
	if req.NodeRequires != nil {
		in.Selector.Requires = maps.Clone(*req.NodeRequires)
	}
	if req.NodePrefers != nil {
		in.Selector.Prefers = maps.Clone(*req.NodePrefers)
	}
	res, err := s.engine.SimulateJointSchedule(r.Context(), scope, in)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	decisions := make([]openapi.JointCandidateDecisionDTO, 0, len(res.Decisions))
	for _, d := range res.Decisions {
		item := openapi.JointCandidateDecisionDTO{
			NodeId:            d.NodeID,
			NodeName:          d.NodeName,
			CapabilityId:      d.CapabilityID,
			HarnessInstanceId: d.HarnessID,
			Model:             strPtrNonEmpty(d.Model),
			Eligible:          d.Eligible,
			Reason:            strPtrNonEmpty(d.Reason),
		}
		if d.IsFallback {
			fb := true
			item.IsFallback = &fb
		}
		if d.Eligible {
			sc := d.Score
			item.Score = &sc
		}
		decisions = append(decisions, item)
	}
	dto := openapi.SimulateScheduleResponse{
		ChosenNodeId:      strPtrNonEmpty(res.ChosenNodeID),
		CapabilityId:      strPtrNonEmpty(res.CapabilityID),
		HarnessInstanceId: strPtrNonEmpty(res.ResolvedHarness),
		Model:             strPtrNonEmpty(res.ResolvedModel),
		ReasoningEffort:   strPtrNonEmpty(res.ResolvedEffort),
		UsedFallback:      res.UsedFallback,
		FallbackReason:    strPtrNonEmpty(res.FallbackReason),
		Decisions:         decisions,
	}
	writeJSON(w, http.StatusOK, dto)
}

func (s *Server) resolveCapabilityDTO(ctx context.Context, scope domain.AuthScope, p domain.CapabilityProfile) openapi.CapabilityProfileDTO {
	if views, err := s.engine.ListCapabilityViews(ctx, scope); err == nil {
		for _, v := range views {
			if v.ID == p.ID {
				return toCapabilityProfileDTO(v)
			}
		}
	}
	return toCapabilityProfileDTO(engine.CapabilityProfileView{
		CapabilityProfile: p,
		OnlineNodes:       []string{},
		CoolingNodes:      []string{},
	})
}

func toCapabilityProfileDTO(v engine.CapabilityProfileView) openapi.CapabilityProfileDTO {
	tags := slices.Clone(v.Tags)
	if tags == nil {
		tags = []string{}
	}
	fallbacks := slices.Clone(v.FallbackIDs)
	if fallbacks == nil {
		fallbacks = []string{}
	}
	online := slices.Clone(v.OnlineNodes)
	if online == nil {
		online = []string{}
	}
	cooling := slices.Clone(v.CoolingNodes)
	if cooling == nil {
		cooling = []string{}
	}
	allowedNodes := slices.Clone(v.AllowedNodeIDs)
	if allowedNodes == nil {
		allowedNodes = []string{}
	}
	return openapi.CapabilityProfileDTO{
		Id:                 v.ID,
		Name:               v.Name,
		AllowedNodeIds:     allowedNodes,
		HarnessInstanceId:  v.HarnessInstanceID,
		Model:              strPtrNonEmpty(v.Model),
		ReasoningEffort:    strPtrNonEmpty(v.ReasoningEffort),
		Candidates:         toCandidateDTOs(v.EffectiveCandidates()),
		FollowCapabilityId: strPtrNonEmpty(v.FollowCapabilityID),
		Tier:               strPtrNonEmpty(v.Tier),
		Tags:               tags,
		WhenToUse:          v.WhenToUse,
		CostTier:           v.CostTier,
		SpeedTier:          v.SpeedTier,
		SupportsVision:     v.SupportsVision,
		FallbackIds:        fallbacks,
		Priority:           v.Priority,
		IsDefault:          v.IsDefault,
		Enabled:            v.Enabled,
		OnlineNodes:        online,
		CoolingNodes:       cooling,
		CreatedAt:          v.CreatedAt,
		UpdatedAt:          v.UpdatedAt,
	}
}

type mcpCapabilityListerAdapter struct {
	eng   *engine.Service
	store domain.Store
}

func (a mcpCapabilityListerAdapter) ListCapabilityCatalog(ctx context.Context, scope domain.AuthScope, spaceID string) (mcp.CapabilityCatalog, error) {
	if a.eng == nil || a.store == nil {
		return mcp.CapabilityCatalog{}, errors.New("capability catalog unavailable")
	}
	resolvedSpaceID := strings.TrimSpace(spaceID)
	if resolvedSpaceID == "" {
		resolvedSpaceID = a.eng.ResolveDefaultSpaceID(ctx, scope)
	}
	defaultNodeID := ""
	if sp, err := a.store.Spaces().GetSpace(ctx, scope, resolvedSpaceID); err == nil {
		defaultNodeID = strings.TrimSpace(sp.DefaultNodeID)
	}
	views, err := a.eng.ListCapabilityViews(ctx, scope)
	if err != nil {
		return mcp.CapabilityCatalog{}, err
	}
	slices.SortFunc(views, func(x, y engine.CapabilityProfileView) int {
		if x.IsDefault != y.IsDefault {
			if x.IsDefault {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(x.Priority, y.Priority); c != 0 {
			return c
		}
		return cmp.Compare(x.ID, y.ID)
	})
	caps := make([]mcp.CapabilitySummary, 0, len(views))
	for _, v := range views {
		if !v.Enabled {
			continue
		}
		tags := slices.Clone(v.Tags)
		if tags == nil {
			tags = []string{}
		}
		slices.Sort(tags)
		online := slices.Clone(v.OnlineNodes)
		if online == nil {
			online = []string{}
		}
		slices.Sort(online)
		cooling := slices.Clone(v.CoolingNodes)
		slices.Sort(cooling)
		caps = append(caps, mcp.CapabilitySummary{
			ID:                v.ID,
			Name:              v.Name,
			HarnessInstanceID: v.HarnessInstanceID,
			Model:             v.Model,
			ReasoningEffort:   v.ReasoningEffort,
			Tags:              tags,
			WhenToUse:         v.WhenToUse,
			CostTier:          v.CostTier,
			SpeedTier:         v.SpeedTier,
			SupportsVision:    v.SupportsVision,
			FallbackIDs:       slices.Clone(v.FallbackIDs),
			IsDefault:         v.IsDefault,
			OnlineNodes:       online,
			CoolingNodes:      cooling,
		})
	}
	nodes, err := a.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return mcp.CapabilityCatalog{}, err
	}
	onlineNodes := make([]mcp.OnlineNodeBrief, 0, len(nodes))
	for _, n := range nodes {
		if !domain.CanScheduleOnNode(n.State) {
			continue
		}
		harnesses := slices.Clone(n.HarnessInstances)
		slices.Sort(harnesses)
		nodeCaps := slices.Clone(n.Capabilities)
		slices.Sort(nodeCaps)
		onlineNodes = append(onlineNodes, mcp.OnlineNodeBrief{
			ID:               n.ID,
			Name:             n.Name,
			State:            n.State,
			ActiveSlots:      n.ActiveSlots,
			CapacitySlots:    n.CapacitySlots,
			HarnessInstances: harnesses,
			Capabilities:     nodeCaps,
			Labels:           maps.Clone(n.Labels),
		})
	}
	slices.SortFunc(onlineNodes, func(x, y mcp.OnlineNodeBrief) int {
		return cmp.Compare(x.ID, y.ID)
	})
	return mcp.CapabilityCatalog{
		SpaceID:       resolvedSpaceID,
		DefaultNodeID: defaultNodeID,
		Capabilities:  caps,
		OnlineNodes:   onlineNodes,
	}, nil
}
