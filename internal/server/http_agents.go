package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/mcp"
)

type mcpTimerSchedulerAdapter struct {
	eng *engine.Service
}

func (a mcpTimerSchedulerAdapter) ScheduleWakeup(ctx context.Context, scope domain.AuthScope, in mcp.ScheduleWakeupInput) (domain.Timer, error) {
	return a.eng.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{
		ThreadID:            in.ThreadID,
		Prompt:              in.Prompt,
		Reason:              in.Reason,
		DelaySeconds:        in.DelaySeconds,
		FireAt:              in.FireAt,
		CronExpr:            in.CronExpr,
		Timezone:            in.Timezone,
		MaxRuns:             in.MaxRuns,
		CancelOnKey:         in.CancelOnKey,
		MarkWaitingExternal: in.MarkWaitingExternal,
		CreatedByRunID:      in.CreatedByRunID,
	})
}

func (a mcpTimerSchedulerAdapter) CancelTimers(ctx context.Context, scope domain.AuthScope, timerID, cancelOnKey string) (int64, error) {
	return a.eng.CancelThreadTimers(ctx, scope, timerID, cancelOnKey)
}

func (a mcpTimerSchedulerAdapter) ListTimers(ctx context.Context, scope domain.AuthScope, threadID string) ([]mcp.ScheduledTimerSummary, error) {
	views, err := a.eng.ListThreadTimers(ctx, scope, threadID)
	if err != nil {
		return nil, err
	}
	out := make([]mcp.ScheduledTimerSummary, 0, len(views))
	for _, v := range views {
		out = append(out, mcp.ScheduledTimerSummary{
			TimerID:     v.Timer.ID,
			ThreadID:    v.Payload.ThreadID,
			MatterID:    v.Payload.MatterID,
			FireAt:      v.Timer.FireAt,
			CronExpr:    v.Payload.CronExpr,
			Timezone:    v.Payload.Timezone,
			MaxRuns:     v.Payload.MaxRuns,
			RunCount:    v.Payload.RunCount,
			CancelOnKey: v.Timer.CancelOnKey,
			Reason:      v.Payload.Reason,
			Prompt:      v.Payload.Prompt,
		})
	}
	return out, nil
}

func (s *Server) handleListAgentProfiles(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	spaceID := strings.TrimSpace(r.URL.Query().Get("space_id"))
	items, err := s.engine.ListAgentProfilesWithDocs(r.Context(), scope, spaceID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]openapi.AgentProfileDTO, 0, len(items))
	for _, it := range items {
		out = append(out, toAgentProfileDTO(it))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateAgentProfile(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CreateAgentProfileRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var role domain.AgentRole
	if req.Role != nil {
		role = domain.AgentRole(*req.Role)
	}
	var tools []string
	if req.AllowedTools != nil {
		tools = *req.AllowedTools
	}
	created, err := s.engine.CreateAgentProfile(r.Context(), scope, engine.CreateAgentProfileInput{
		ID:               req.Id,
		SpaceID:          optStr(req.SpaceId),
		Name:             req.Name,
		Role:             role,
		Description:      optStr(req.Description),
		DefaultHarness:   optStr(req.DefaultHarness),
		DefaultModel:     optStr(req.DefaultModel),
		DefaultEffort:    optStr(req.DefaultEffort),
		DefaultNodeID:    optStr(req.DefaultNodeId),
		DefaultWorkdir:   optStr(req.DefaultWorkdir),
		DelegateWorkerID: optStr(req.DelegateWorkerId),
		AllowedTools:     tools,
		ReadOnlyDefault:  req.ReadonlyDefault != nil && *req.ReadonlyDefault,
		Enabled:          req.Enabled,
		SoulMarkdown:     optStr(req.SoulMarkdown),
		MemoryMarkdown:   optStr(req.MemoryMarkdown),
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toAgentProfileDTO(created))
}

func (s *Server) handleGetAgentProfile(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	item, err := s.engine.GetAgentProfileWithDocs(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toAgentProfileDTO(item))
}

func (s *Server) handleUpdateAgentProfile(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.UpdateAgentProfileRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var role *domain.AgentRole
	if req.Role != nil {
		v := domain.AgentRole(*req.Role)
		role = &v
	}
	updated, err := s.engine.UpdateAgentProfile(r.Context(), scope, r.PathValue("id"), engine.UpdateAgentProfileInput{
		SpaceID:          req.SpaceId,
		Name:             req.Name,
		Role:             role,
		Description:      req.Description,
		DefaultHarness:   req.DefaultHarness,
		DefaultModel:     req.DefaultModel,
		DefaultEffort:    req.DefaultEffort,
		DefaultNodeID:    req.DefaultNodeId,
		DefaultWorkdir:   req.DefaultWorkdir,
		DelegateWorkerID: req.DelegateWorkerId,
		AllowedTools:     req.AllowedTools,
		ReadOnlyDefault:  req.ReadonlyDefault,
		Enabled:          req.Enabled,
		SoulMarkdown:     req.SoulMarkdown,
		MemoryMarkdown:   req.MemoryMarkdown,
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toAgentProfileDTO(updated))
}

func (s *Server) handleDeleteAgentProfile(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if err := s.engine.DeleteAgentProfile(r.Context(), scope, r.PathValue("id")); err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListScheduledTimers(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	threadID := strings.TrimSpace(r.URL.Query().Get("thread_id"))
	views, err := s.engine.ListThreadTimers(r.Context(), scope, threadID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]openapi.ScheduledTimerDTO, 0, len(views))
	for _, v := range views {
		out = append(out, toScheduledTimerDTO(v))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleScheduleWakeupTimer(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.ScheduleWakeupRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var delaySec int64
	if req.DelaySeconds != nil {
		delaySec = *req.DelaySeconds
	}
	var maxRuns int
	if req.MaxRuns != nil {
		maxRuns = *req.MaxRuns
	}
	tm, err := s.engine.ScheduleThreadWakeup(r.Context(), scope, engine.ScheduleWakeupInput{
		ThreadID:            req.ThreadId,
		Prompt:              req.Prompt,
		Reason:              optStr(req.Reason),
		DelaySeconds:        delaySec,
		FireAt:              req.FireAt,
		CronExpr:            optStr(req.CronExpr),
		Timezone:            optStr(req.Timezone),
		MaxRuns:             maxRuns,
		CancelOnKey:         optStr(req.CancelOnKey),
		MarkWaitingExternal: req.MarkWaitingExternal != nil && *req.MarkWaitingExternal,
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toScheduledTimerDTO(engine.ThreadTimerView{
		Timer: tm,
		Payload: engine.ThreadWakeupPayload{
			ThreadID: req.ThreadId,
			Prompt:   req.Prompt,
			Reason:   optStr(req.Reason),
			CronExpr: optStr(req.CronExpr),
			Timezone: optStr(req.Timezone),
			MaxRuns:  maxRuns,
		},
	}))
}

func (s *Server) handleCancelScheduledTimer(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	n, err := s.engine.CancelThreadTimers(r.Context(), scope, r.PathValue("id"), "")
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"canceled": n})
}

func toAgentProfileDTO(item engine.AgentProfileWithDocs) openapi.AgentProfileDTO {
	p := item.Profile
	soulPath := domain.AgentSoulBrainPath(p.ID)
	memPath := domain.AgentMemoryBrainPath(p.ID)
	dto := openapi.AgentProfileDTO{
		Id:              p.ID,
		SpaceId:         p.SpaceID,
		Name:            p.Name,
		Role:            openapi.AgentProfileDTORole(p.Role),
		ReadonlyDefault: p.ReadOnlyDefault,
		Enabled:         p.Enabled,
		SoulPath:        &soulPath,
		MemoryPath:      &memPath,
		CreatedAt:       p.CreatedAt,
		UpdatedAt:       p.UpdatedAt,
	}
	if p.Description != "" {
		v := p.Description
		dto.Description = &v
	}
	if p.DefaultHarness != "" {
		v := p.DefaultHarness
		dto.DefaultHarness = &v
	}
	if p.DefaultModel != "" {
		v := p.DefaultModel
		dto.DefaultModel = &v
	}
	if p.DefaultEffort != "" {
		v := p.DefaultEffort
		dto.DefaultEffort = &v
	}
	if p.DefaultNodeID != "" {
		v := p.DefaultNodeID
		dto.DefaultNodeId = &v
	}
	if p.DefaultWorkdir != "" {
		v := p.DefaultWorkdir
		dto.DefaultWorkdir = &v
	}
	if p.DelegateWorkerID != "" {
		v := p.DelegateWorkerID
		dto.DelegateWorkerId = &v
	}
	if len(p.AllowedTools) > 0 {
		tools := append([]string(nil), p.AllowedTools...)
		dto.AllowedTools = &tools
	}
	if item.SoulMarkdown != "" {
		v := item.SoulMarkdown
		dto.SoulMarkdown = &v
	}
	if item.MemoryMarkdown != "" {
		v := item.MemoryMarkdown
		dto.MemoryMarkdown = &v
	}
	return dto
}

func toScheduledTimerDTO(v engine.ThreadTimerView) openapi.ScheduledTimerDTO {
	dto := openapi.ScheduledTimerDTO{
		Id:        v.Timer.ID,
		Kind:      v.Timer.Kind,
		State:     string(v.Timer.State),
		ThreadId:  v.Payload.ThreadID,
		Prompt:    v.Payload.Prompt,
		FireAt:    v.Timer.FireAt,
		CreatedAt: v.Timer.CreatedAt,
	}
	if v.Payload.MatterID != "" {
		val := v.Payload.MatterID
		dto.MatterId = &val
	}
	if v.Timer.CancelOnKey != "" {
		val := v.Timer.CancelOnKey
		dto.CancelOnKey = &val
	}
	if v.Payload.Reason != "" {
		val := v.Payload.Reason
		dto.Reason = &val
	}
	if v.Payload.CronExpr != "" {
		val := v.Payload.CronExpr
		dto.CronExpr = &val
	}
	if v.Payload.Timezone != "" {
		val := v.Payload.Timezone
		dto.Timezone = &val
	}
	if v.Payload.MaxRuns > 0 {
		val := v.Payload.MaxRuns
		dto.MaxRuns = &val
	}
	if v.Payload.RunCount > 0 {
		val := v.Payload.RunCount
		dto.RunCount = &val
	}
	return dto
}
