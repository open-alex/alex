package server

import (
	"net/http"
	"strings"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func (s *Server) handleListSpaces(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	includeHidden := true
	if raw := strings.TrimSpace(r.URL.Query().Get("include_hidden")); raw != "" {
		includeHidden = !strings.EqualFold(raw, "false") && raw != "0"
	}
	views, err := s.engine.ListSpaces(r.Context(), scope, includeHidden)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	out := make([]openapi.SpaceDTO, 0, len(views))
	for _, v := range views {
		out = append(out, toSpaceDTO(v))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateSpace(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CreateSpaceRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := engine.CreateSpaceInput{
		ID:               req.Id,
		Name:             req.Name,
		Description:      optStr(req.Description),
		LockNodeBoundary: req.LockNodeBoundary != nil && *req.LockNodeBoundary,
		IsDefault:        req.IsDefault != nil && *req.IsDefault,
		Pinned:           req.Pinned != nil && *req.Pinned,
	}
	if req.Tone != nil {
		in.Tone = string(*req.Tone)
	}
	if req.DefaultRequires != nil {
		in.DefaultRequires = *req.DefaultRequires
	}
	if req.NodePolicyMode != nil {
		in.NodePolicyMode = domain.NodePolicyMode(*req.NodePolicyMode)
	}
	if req.ExplicitNodeIds != nil {
		in.ExplicitNodeIDs = *req.ExplicitNodeIds
	}
	if req.SortOrder != nil {
		in.SortOrder = *req.SortOrder
	}
	if req.NotifyMode != nil {
		in.NotifyMode = domain.SpaceNotifyMode(*req.NotifyMode)
	}
	created, err := s.engine.CreateSpace(r.Context(), scope, in)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toSpaceDTO(created))
}

func (s *Server) handleGetSpace(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	view, err := s.engine.GetSpace(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toSpaceDTO(view))
}

func (s *Server) handleUpdateSpace(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.UpdateSpaceRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := engine.UpdateSpaceInput{
		Name:          req.Name,
		Description:   req.Description,
		DefaultNodeID: req.DefaultNodeId,
		IsDefault:     req.IsDefault,
	}
	if req.Tone != nil {
		t := string(*req.Tone)
		in.Tone = &t
	}
	if req.DefaultRequires != nil {
		in.DefaultRequires = *req.DefaultRequires
	}
	updated, err := s.engine.UpdateSpace(r.Context(), scope, r.PathValue("id"), in)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toSpaceDTO(updated))
}

func (s *Server) handleUpdateSpaceNodePolicy(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.UpdateSpaceNodePolicyRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := engine.UpdateSpaceNodePolicyInput{
		NodePolicyMode:   domain.NodePolicyMode(req.NodePolicyMode),
		LockNodeBoundary: req.LockNodeBoundary,
		HasExplicitNodes: req.ExplicitNodeIds != nil,
	}
	if req.ExplicitNodeIds != nil {
		in.ExplicitNodeIDs = *req.ExplicitNodeIds
	}
	res, err := s.engine.UpdateSpaceNodePolicy(r.Context(), scope, r.PathValue("id"), in)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	exps := make([]openapi.TopologyAutoExpansionDTO, 0, len(res.AutoExpanded))
	for _, exp := range res.AutoExpanded {
		exps = append(exps, openapi.TopologyAutoExpansionDTO{
			EntityType:    exp.EntityType,
			EntityId:      exp.EntityID,
			AddedNodeIds:  exp.AddedNodeIDs,
			ExpandedToAll: exp.ExpandedToAll,
			Reasons:       toDerivedReasonDTOs(exp.Reasons),
		})
	}
	writeJSON(w, http.StatusOK, openapi.UpdateSpaceNodePolicyResponse{
		Space:        toSpaceDTO(res.Space),
		AutoExpanded: exps,
	})
}

func (s *Server) handleUpdateSpaceSubscription(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.UpdateSpaceSubscriptionRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := engine.UpdateSpaceSubscriptionInput{
		Pinned:     req.Pinned,
		SortOrder:  req.SortOrder,
		MarkViewed: req.MarkViewed != nil && *req.MarkViewed,
	}
	if req.State != nil {
		st := domain.SpaceSubscriptionState(*req.State)
		in.State = &st
	}
	if req.NotifyMode != nil {
		nm := domain.SpaceNotifyMode(*req.NotifyMode)
		in.NotifyMode = &nm
	}
	updated, err := s.engine.UpdateSpaceSubscription(r.Context(), scope, r.PathValue("id"), in)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toSpaceDTO(updated))
}

func (s *Server) handleDeleteSpace(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if err := s.engine.DeleteSpace(r.Context(), scope, r.PathValue("id")); err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func toSpaceDTO(v engine.SpaceView) openapi.SpaceDTO {
	reqLabels := v.Space.DefaultRequires
	if reqLabels == nil {
		reqLabels = map[string]string{}
	}
	dto := openapi.SpaceDTO{
		Id:               v.Space.ID,
		Name:             v.Space.Name,
		Description:      v.Space.Description,
		Tone:             openapi.SpaceDTOTone(v.Space.Tone),
		IsDefault:        v.Space.IsDefault,
		NodePolicyMode:   openapi.SpaceDTONodePolicyMode(v.Space.NodePolicyMode),
		LockNodeBoundary: v.Space.LockNodeBoundary,
		DefaultNodeId:    strPtrNonEmpty(v.Space.DefaultNodeID),
		DefaultRequires:  reqLabels,
		Subscription: openapi.SpaceSubscriptionDTO{
			SpaceId:      v.Subscription.SpaceID,
			State:        openapi.SpaceSubscriptionDTOState(v.Subscription.State),
			Pinned:       v.Subscription.Pinned,
			SortOrder:    v.Subscription.SortOrder,
			NotifyMode:   openapi.SpaceSubscriptionDTONotifyMode(v.Subscription.NotifyMode),
			LastViewedAt: v.Subscription.LastViewedAt,
		},
		NodeBinding: openapi.ResolvedNodeBindingDTO{
			Mode:             openapi.ResolvedNodeBindingDTOMode(v.NodeBinding.Mode),
			ExplicitNodeIds:  v.NodeBinding.ExplicitNodeIDs,
			DerivedNodeIds:   v.NodeBinding.DerivedNodeIDs,
			EffectiveNodeIds: v.NodeBinding.EffectiveNodeIDs,
			DerivedReasons:   toDerivedReasonDTOs(v.NodeBinding.DerivedReasons),
			ExpandedToAll:    v.NodeBinding.ExpandedToAll,
		},
		CreatedAt: v.Space.CreatedAt,
		UpdatedAt: v.Space.UpdatedAt,
	}
	if v.Usage != nil {
		repos := v.Usage.Repositories
		dto.Usage = &openapi.SpaceUsageCountsDTO{
			Projects:         v.Usage.Projects,
			Repositories:     &repos,
			ActiveMatters:    v.Usage.ActiveMatters,
			OpenThreads:      v.Usage.OpenThreads,
			Agents:           v.Usage.Agents,
			ChannelInstances: v.Usage.ChannelInstances,
			Secrets:          v.Usage.Secrets,
		}
	}
	return dto
}

func toDerivedReasonDTOs(reasons []domain.TopologyDerivedReason) []openapi.TopologyDerivedReasonDTO {
	out := make([]openapi.TopologyDerivedReasonDTO, 0, len(reasons))
	for _, r := range reasons {
		item := openapi.TopologyDerivedReasonDTO{
			NodeId:     r.NodeID,
			SourceType: r.SourceType,
			SourceId:   r.SourceID,
		}
		if r.SourceLabel != "" {
			lbl := r.SourceLabel
			item.SourceLabel = &lbl
		}
		if r.ProjectID != "" {
			pid := r.ProjectID
			item.ProjectId = &pid
		}
		out = append(out, item)
	}
	return out
}
