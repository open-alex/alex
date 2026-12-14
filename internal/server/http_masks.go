package server

import (
	"context"
	"encoding/json/v2"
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
		ReadOnly:            in.ReadOnly,
		SourceSpaceID:       in.SourceSpaceID,
	})
}

func (a mcpTimerSchedulerAdapter) CancelTimers(ctx context.Context, scope domain.AuthScope, spaceID, timerID, cancelOnKey string) (int64, error) {
	return a.eng.CancelThreadTimersInSpace(ctx, scope, spaceID, timerID, cancelOnKey)
}

func (a mcpTimerSchedulerAdapter) ListTimers(ctx context.Context, scope domain.AuthScope, threadID string) ([]mcp.ScheduledTimerSummary, error) {
	views, err := a.eng.ListThreadTimers(ctx, scope, threadID)
	if err != nil {
		return nil, err
	}
	out := make([]mcp.ScheduledTimerSummary, 0, len(views))
	for _, v := range views {
		if v.Timer.State == domain.TimerStatePaused {
			continue
		}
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

func (s *Server) handleListChannelMasks(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	items, err := s.engine.ListChannelMasksWithDocs(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]openapi.ChannelMaskDTO, 0, len(items))
	for _, it := range items {
		out = append(out, toChannelMaskDTO(it))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateChannelMask(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CreateChannelMaskRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var vis domain.Visibility
	if req.Visibility != nil {
		vis = domain.Visibility(*req.Visibility)
	}
	var tools []string
	if req.AllowedTools != nil {
		tools = *req.AllowedTools
	}
	created, err := s.engine.CreateChannelMask(r.Context(), scope, engine.CreateChannelMaskInput{
		ID:                     req.Id,
		DisplayName:            req.DisplayName,
		Description:            optStr(req.Description),
		Visibility:             vis,
		ReadOnlyDefault:        req.ReadonlyDefault != nil && *req.ReadonlyDefault,
		AllowedToolsRestricted: req.AllowedToolsRestricted,
		AllowedTools:           tools,
		DefaultSpaceID:         optStr(req.DefaultSpaceId),
		DefaultCapabilityID:    optStr(req.DefaultCapabilityId),
		PassRulesToSteps:       req.PassRulesToSteps,
		Enabled:                req.Enabled,
		SoulMarkdown:           optStr(req.SoulMarkdown),
		AgentsMarkdown:         optStr(req.AgentsMarkdown),
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toChannelMaskDTO(created))
}

func (s *Server) handleGetChannelMask(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	item, err := s.engine.GetChannelMaskWithDocs(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toChannelMaskDTO(item))
}

func (s *Server) handleUpdateChannelMask(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.UpdateChannelMaskRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var vis *domain.Visibility
	if req.Visibility != nil {
		v := domain.Visibility(*req.Visibility)
		vis = &v
	}
	updated, err := s.engine.UpdateChannelMask(r.Context(), scope, r.PathValue("id"), engine.UpdateChannelMaskInput{
		DisplayName:            req.DisplayName,
		Description:            req.Description,
		Visibility:             vis,
		ReadOnlyDefault:        req.ReadonlyDefault,
		AllowedToolsRestricted: req.AllowedToolsRestricted,
		AllowedTools:           req.AllowedTools,
		DefaultSpaceID:         req.DefaultSpaceId,
		DefaultCapabilityID:    req.DefaultCapabilityId,
		PassRulesToSteps:       req.PassRulesToSteps,
		Enabled:                req.Enabled,
		SoulMarkdown:           req.SoulMarkdown,
		AgentsMarkdown:         req.AgentsMarkdown,
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toChannelMaskDTO(updated))
}

func (s *Server) handleDeleteChannelMask(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if err := s.engine.DeleteChannelMask(r.Context(), scope, r.PathValue("id")); err != nil {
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
		ThreadID: req.ThreadId, Delivery: req.Delivery, SourceSpaceID: req.SpaceId,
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
	var payload engine.ThreadWakeupPayload
	if err := json.Unmarshal(tm.PayloadJSON, &payload); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "跟进已保存，请刷新检查")
		return
	}
	writeJSON(w, http.StatusCreated, toScheduledTimerDTO(engine.ThreadTimerView{Timer: tm, Payload: payload}))
}

func (s *Server) handleChangeTimerSchedule(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var input openapi.TimerScheduleChange
	if err := readJSON(w, r, &input); err != nil || !input.Action.Valid() || input.UpdatedAt.IsZero() || input.SpaceId == "" {
		writeJSONError(w, 400, "请指定跟进、操作和当前版本")
		return
	}
	view, err := s.engine.ChangeTimerSchedule(r.Context(), scope, input.SpaceId, r.PathValue("id"), input.Action == openapi.Pause, input.UpdatedAt)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "跟进已经变化或当前无法操作，请刷新后确认。")
		return
	}
	writeJSON(w, http.StatusOK, toScheduledTimerDTO(view))
}

func (s *Server) handleCancelScheduledTimer(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	n, err := s.engine.CancelThreadTimers(r.Context(), scope, r.PathValue("id"), "")
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"canceled": n})
}

func toChannelMaskDTO(item engine.ChannelMaskWithDocs) openapi.ChannelMaskDTO {
	m := item.Mask
	soulPath := domain.MaskSoulBrainPath(m.ID)
	agentsPath := domain.MaskAgentsBrainPath(m.ID)
	tools := domain.NormalizeMaskTools(m.AllowedTools)
	dto := openapi.ChannelMaskDTO{
		Id:                     m.ID,
		DisplayName:            m.DisplayName,
		Visibility:             openapi.ChannelMaskDTOVisibility(m.Visibility),
		ReadonlyDefault:        m.ReadOnlyDefault,
		AllowedToolsRestricted: m.AllowedToolsRestricted,
		AllowedTools:           tools,
		PassRulesToSteps:       m.PassRulesToSteps,
		Enabled:                m.Enabled,
		SoulPath:               &soulPath,
		AgentsPath:             &agentsPath,
		CreatedAt:              m.CreatedAt,
		UpdatedAt:              m.UpdatedAt,
	}
	dto.Description = strPtrNonEmpty(m.Description)
	dto.DefaultSpaceId = strPtrNonEmpty(m.DefaultSpaceID)
	dto.DefaultCapabilityId = strPtrNonEmpty(m.DefaultCapabilityID)
	dto.SoulMarkdown = strPtrNonEmpty(item.SoulMarkdown)
	dto.AgentsMarkdown = strPtrNonEmpty(item.AgentsMarkdown)
	return dto
}

func toScheduledTimerDTO(v engine.ThreadTimerView) openapi.ScheduledTimerDTO {
	dto := openapi.ScheduledTimerDTO{
		UpdatedAt: v.Timer.UpdatedAt,
		Id:        v.Timer.ID,
		Kind:      v.Timer.Kind,
		State:     string(v.Timer.State),
		ThreadId:  v.Payload.ThreadID, Delivery: v.Payload.Delivery, SpaceId: v.Payload.SpaceID,
		Prompt:    v.Payload.Prompt,
		FireAt:    v.Timer.FireAt,
		CreatedAt: v.Timer.CreatedAt,
	}
	if v.Payload.MatterID != "" {
		s := v.Payload.MatterID
		dto.MatterId = &s
	}
	if v.Payload.Reason != "" {
		s := v.Payload.Reason
		dto.Reason = &s
	}
	if v.Payload.CronExpr != "" {
		s := v.Payload.CronExpr
		dto.CronExpr = &s
	}
	if v.Payload.Timezone != "" {
		s := v.Payload.Timezone
		dto.Timezone = &s
	}
	if v.Payload.MaxRuns > 0 {
		n := v.Payload.MaxRuns
		dto.MaxRuns = &n
	}
	if v.Payload.RunCount > 0 {
		n := v.Payload.RunCount
		dto.RunCount = &n
	}
	if v.Timer.CancelOnKey != "" {
		s := v.Timer.CancelOnKey
		dto.CancelOnKey = &s
	}
	return dto
}
