package server

import (
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
)

func (s *Server) handleGetMatterDetail(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	id := r.PathValue("id")
	m, err := s.store.Matters().GetMatter(r.Context(), scope, id)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	steps, err := s.store.Runs().ListStepsByMatter(r.Context(), scope, id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	runs, err := s.store.Runs().ListRunsByMatter(r.Context(), scope, id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	gates, err := s.store.Gates().ListGatesByMatter(r.Context(), scope, id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	stepDTOs := make([]openapi.StepDTO, 0, len(steps))
	for _, st := range steps {
		stepDTOs = append(stepDTOs, toStepDTO(st))
	}
	runDTOs := make([]openapi.RunDTO, 0, len(runs))
	for _, run := range runs {
		runDTOs = append(runDTOs, toRunDTO(run))
	}
	gateDTOs := make([]openapi.GateDTO, 0, len(gates))
	for _, g := range gates {
		gateDTOs = append(gateDTOs, toGateDTO(g))
	}
	events, evErr := s.store.Events().QueryEvents(r.Context(), scope, domain.EventQuery{
		MatterID: id,
		Limit:    500,
	})
	var eventDTOs []openapi.EventDTO
	if evErr == nil {
		eventDTOs = make([]openapi.EventDTO, 0, len(events))
		for _, ev := range events {
			eventDTOs = append(eventDTOs, toEventDTO(ev))
		}
	}
	matterDTO := toMatterDTO(m)
	applyMatterRunSummary(&matterDTO, runs)
	writeJSON(w, http.StatusOK, openapi.MatterDetailResponse{
		Matter: matterDTO,
		Steps:  stepDTOs,
		Runs:   runDTOs,
		Gates:  gateDTOs,
		Events: &eventDTOs,
	})
}

func (s *Server) handlePinDirective(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var body struct {
		Text      string `json:"text"`
		SourceRef string `json:"source_ref"`
	}
	if err := readJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	pack, err := s.engine.PinDirective(r.Context(), scope, r.PathValue("id"), body.Text, body.SourceRef)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pack)
}

func (s *Server) handleRecordPitfall(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var body domain.Pitfall
	if err := readJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	pack, err := s.engine.RecordPitfall(r.Context(), scope, r.PathValue("id"), body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pack)
}

func (s *Server) handleDesignConfirm(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var body struct {
		DraftTitle   string `json:"draft_title"`
		DraftSummary string `json:"draft_summary"`
	}
	if err := readJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	g, err := s.engine.RequestDesignConfirm(r.Context(), scope, r.PathValue("id"), body.DraftTitle, body.DraftSummary)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	sourceChannel := ""
	if m, mErr := s.store.Matters().GetMatter(r.Context(), scope, g.MatterID); mErr == nil {
		sourceChannel = m.SourceChannel
	}
	targetChannel := sourceChannel
	if isUnboundSourceChannel(targetChannel) {
		targetChannel = s.resolveSystemDefaultChannelTag(r.Context(), scope)
	}
	s.broker.Publish(scope.TenantID, "gate.opened", map[string]any{
		"gate":                toGateDTO(g),
		"source_channel":      sourceChannel,
		"target_channel":      targetChannel,
		"escalate_external":   true,
		"owner_only_delivery": domain.IsSensitiveGateKind(g.Kind),
	})
	writeJSON(w, http.StatusCreated, toGateDTO(g))
}

func (s *Server) handleCompleteMatter(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CompleteMatterRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	summary := ""
	if req.Summary != nil {
		summary = *req.Summary
	}
	m, err := s.engine.CompleteMatter(r.Context(), scope, r.PathValue("id"), summary)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		} else if errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrInvalidTransition) {
			code = http.StatusConflict
		}
		writeJSONError(w, code, err.Error())
		return
	}
	s.broker.Publish(scope.TenantID, "matter.completed", toMatterDTO(m))
	s.writeMovedMatter(w, r, scope, m)
}

func (s *Server) handleCancelMatter(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CancelMatterRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	reason := ""
	if req.Reason != nil {
		reason = *req.Reason
	}
	m, err := s.engine.CancelMatter(r.Context(), scope, r.PathValue("id"), reason)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		} else if errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrInvalidTransition) {
			code = http.StatusConflict
		}
		writeJSONError(w, code, err.Error())
		return
	}
	s.broker.Publish(scope.TenantID, "matter.canceled", toMatterDTO(m))
	s.writeMovedMatter(w, r, scope, m)
}

func (s *Server) handleUpdateContextPack(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.UpdateContextPackRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	pack, err := s.engine.UpdateMatterContextPack(r.Context(), scope, r.PathValue("id"), engine.ContextPackPatch{
		Intent:             req.Intent,
		AcceptanceCriteria: req.AcceptanceCriteria,
		NonGoals:           req.NonGoals,
	})
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toContextPackDTO(pack))
}

func (s *Server) handleListMatters(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	matters, err := s.store.Matters().ListMatters(r.Context(), scope, domain.MatterFilter{Limit: 100, Before: r.URL.Query().Get("before")})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	matterIDs := make([]string, 0, len(matters))
	for _, m := range matters {
		matterIDs = append(matterIDs, m.ID)
	}
	runsByMatter := make(map[string][]domain.Run, len(matters))
	allRuns, rErr := s.store.Runs().ListRunsByMatters(r.Context(), scope, matterIDs)
	if rErr != nil {
		writeJSONError(w, http.StatusInternalServerError, "无法读取执行状态")
		return
	}
	for _, run := range allRuns {
		runsByMatter[run.MatterID] = append(runsByMatter[run.MatterID], run)
	}
	out := make([]openapi.MatterDTO, 0, len(matters))
	for _, m := range matters {
		dto := toMatterDTO(m)
		applyMatterRunSummary(&dto, runsByMatter[m.ID])
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateMatter(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CreateMatterRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var spaceID, projectID, intent, sourceChannel, sourceActor, sourceRef string
	var mode domain.MatterMode
	var maxBudget float64
	if req.SpaceId != nil {
		spaceID = *req.SpaceId
	}
	if req.ProjectId != nil {
		projectID = *req.ProjectId
	}
	if req.Mode != nil {
		mode = domain.MatterMode(*req.Mode)
	}
	if req.Intent != nil {
		intent = *req.Intent
	}
	if req.SourceChannel != nil {
		sourceChannel = *req.SourceChannel
	}
	if req.SourceActor != nil {
		sourceActor = *req.SourceActor
	}
	if req.SourceRef != nil {
		sourceRef = *req.SourceRef
	}
	if req.MaxBudgetUsd != nil {
		maxBudget = *req.MaxBudgetUsd
	}
	var kind domain.MatterKind
	if req.Kind != nil {
		kind = domain.MatterKind(*req.Kind)
	}
	var matterRepoIDs []string
	if req.RepoIds != nil {
		matterRepoIDs = *req.RepoIds
	}
	m, err := s.engine.CreateMatter(r.Context(), scope, engine.CreateMatterInput{
		SpaceID:       spaceID,
		ProjectID:     projectID,
		RepoIDs:       matterRepoIDs,
		Title:         req.Title,
		Kind:          kind,
		Mode:          mode,
		Intent:        intent,
		SourceChannel: sourceChannel,
		SourceActor:   sourceActor,
		SourceRef:     sourceRef,
		MaxBudgetUSD:  maxBudget,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toMatterDTO(m))
}

func (s *Server) handleDispatchRun(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	matterID := r.PathValue("id")
	var req openapi.DispatchRunRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := engine.DispatchRunInput{
		StepName: req.StepName,
		Prompt:   req.Prompt,
	}
	if req.HarnessInstanceId != nil {
		in.HarnessInstanceID = *req.HarnessInstanceId
	}
	if req.Model != nil {
		in.Model = *req.Model
	}
	if req.ReasoningEffort != nil {
		in.ReasoningEffort = *req.ReasoningEffort
	}
	if req.Workdir != nil {
		in.Workdir = *req.Workdir
	}
	if req.RepoDir != nil {
		in.RepoDir = *req.RepoDir
	}
	if req.RepoIds != nil {
		in.RepoIDs = *req.RepoIds
	}
	if req.RepoAccessMode != nil {
		in.RepoAccessMode = domain.RepoAccessMode(*req.RepoAccessMode)
	}
	if req.ExplicitNodeId != nil {
		in.ExplicitNodeID = *req.ExplicitNodeId
	}
	if req.PreferredNodeId != nil {
		in.PreferredNodeID = *req.PreferredNodeId
	}
	if req.BaseRef != nil {
		in.BaseRef = *req.BaseRef
	}
	if req.Readonly != nil {
		in.ReadOnly = *req.Readonly
	}
	if req.FallbackHarnesses != nil {
		in.FallbackHarnesses = *req.FallbackHarnesses
	}
	if req.Requires != nil {
		in.Selector.Requires = *req.Requires
	}
	if req.Prefers != nil {
		in.Selector.Prefers = *req.Prefers
	}
	run, _, err := s.engine.DispatchRun(r.Context(), scope, matterID, in)
	if err != nil {
		if errors.Is(err, domain.ErrBudgetExceeded) {
			writeJSONError(w, http.StatusPaymentRequired, err.Error())
			return
		}
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, toRunDTO(run))
}

func (s *Server) handlePlanSteps(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	matterID := r.PathValue("id")
	var req openapi.PlanStepsRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	specs := make([]engine.PlannedStepSpec, 0, len(req.Steps))
	for _, item := range req.Steps {
		sp := engine.PlannedStepSpec{
			Name:   item.Name,
			Prompt: item.Prompt,
		}
		if item.HarnessInstanceId != nil {
			sp.HarnessInstanceID = *item.HarnessInstanceId
		}
		if item.Model != nil {
			sp.Model = *item.Model
		}
		if item.ReasoningEffort != nil {
			sp.ReasoningEffort = *item.ReasoningEffort
		}
		if item.Workdir != nil {
			sp.Workdir = *item.Workdir
		}
		if item.RepoDir != nil {
			sp.RepoDir = *item.RepoDir
		}
		if item.RepoIds != nil {
			sp.RepoIDs = *item.RepoIds
		}
		if item.RepoAccessMode != nil {
			sp.RepoAccessMode = domain.RepoAccessMode(*item.RepoAccessMode)
		}
		if item.BaseRef != nil {
			sp.BaseRef = *item.BaseRef
		}
		if item.Readonly != nil {
			sp.ReadOnly = *item.Readonly
		}
		if item.DependsOn != nil {
			sp.DependsOn = *item.DependsOn
		}
		if item.FallbackHarnesses != nil {
			sp.FallbackHarnesses = *item.FallbackHarnesses
		}
		if item.Requires != nil {
			sp.Selector.Requires = *item.Requires
		}
		if item.Prefers != nil {
			sp.Selector.Prefers = *item.Prefers
		}
		specs = append(specs, sp)
	}
	res, err := s.engine.PlanSteps(r.Context(), scope, matterID, specs)
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, domain.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, domain.ErrInvalidInput):
			code = http.StatusBadRequest
		case errors.Is(err, domain.ErrConflict):
			code = http.StatusConflict
		}
		writeJSONError(w, code, err.Error())
		return
	}
	stepDTOs := make([]openapi.StepDTO, 0, len(res.Steps))
	for _, st := range res.Steps {
		stepDTOs = append(stepDTOs, toStepDTO(st))
	}
	runDTOs := make([]openapi.RunDTO, 0, len(res.DispatchedRuns))
	for _, run := range res.DispatchedRuns {
		runDTOs = append(runDTOs, toRunDTO(run))
	}
	writeJSON(w, http.StatusCreated, openapi.PlanStepsResponse{
		Steps:          stepDTOs,
		DispatchedRuns: runDTOs,
	})
}

func (s *Server) handleResumeMatterPlan(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	matterID := r.PathValue("id")
	res, err := s.engine.ResumeMatterPlan(r.Context(), scope, matterID)
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, domain.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, domain.ErrInvalidInput):
			code = http.StatusBadRequest
		case errors.Is(err, domain.ErrInvalidTransition), errors.Is(err, domain.ErrConflict):
			code = http.StatusConflict
		}
		writeJSONError(w, code, err.Error())
		return
	}
	stepDTOs := make([]openapi.StepDTO, 0, len(res.Steps))
	for _, st := range res.Steps {
		stepDTOs = append(stepDTOs, toStepDTO(st))
	}
	runDTOs := make([]openapi.RunDTO, 0, len(res.DispatchedRuns))
	for _, run := range res.DispatchedRuns {
		runDTOs = append(runDTOs, toRunDTO(run))
	}
	writeJSON(w, http.StatusOK, openapi.PlanStepsResponse{
		Steps:          stepDTOs,
		DispatchedRuns: runDTOs,
	})
}

func (s *Server) handleSkipStep(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	st, err := s.engine.SkipStep(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, domain.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, domain.ErrInvalidTransition), errors.Is(err, domain.ErrConflict):
			code = http.StatusConflict
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toStepDTO(st))
}

func (s *Server) handleMergeMatter(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	matterID := r.PathValue("id")
	var req openapi.MergeMatterRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := engine.MergeInput{
		TargetBranch: req.TargetBranch,
		Push:         req.Push,
	}
	if req.UpstreamIntent != nil {
		in.UpstreamIntent = *req.UpstreamIntent
	}
	if req.FallbackHarnesses != nil {
		in.FallbackHarnesses = *req.FallbackHarnesses
	}
	res, err := s.engine.RequestMerge(r.Context(), scope, matterID, in)
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, domain.ErrNodeNotOnline):
			code = http.StatusServiceUnavailable
		case errors.Is(err, domain.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, domain.ErrInvalidInput):
			code = http.StatusBadRequest
		}
		writeJSONError(w, code, err.Error())
		return
	}
	resp := openapi.MergeMatterResponse{
		Status: res.Status,
	}
	if res.QueuePosition > 0 {
		pos := res.QueuePosition
		resp.QueuePosition = &pos
	}
	if res.HeadSHA != "" {
		sha := res.HeadSHA
		resp.HeadSha = &sha
	}
	if len(res.ConflictFiles) > 0 {
		cf := res.ConflictFiles
		resp.ConflictFiles = &cf
	}
	if res.Gate != nil {
		g := toGateDTO(*res.Gate)
		resp.Gate = &g
	}
	if res.ResolveRun != nil {
		runDTO := toRunDTO(*res.ResolveRun)
		resp.ResolveRun = &runDTO
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCancelRun(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		if !cp.isVerifiedOwner(r.Header.Get("X-Alex-Operator-ID")) {
			s.metrics.SecurityDenials.WithLabelValues("channel_cancel_operator").Inc()
			writeJSONError(w, http.StatusForbidden, "仅主人可中断任务")
			return
		}
	}
	run, err := s.engine.CancelRun(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, domain.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, domain.ErrConflict):
			code = http.StatusConflict
		case errors.Is(err, domain.ErrNodeNotOnline):
			code = http.StatusServiceUnavailable
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, toRunDTO(run))
}

func (s *Server) handleRollbackRun(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.RollbackRunRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	run, ref, err := s.engine.RollbackRunCheckpoint(r.Context(), scope, r.PathValue("id"), req.CheckpointRef)
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, domain.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, domain.ErrInvalidInput):
			code = http.StatusBadRequest
		case errors.Is(err, domain.ErrNodeNotOnline):
			code = http.StatusServiceUnavailable
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, openapi.RollbackRunResponse{
		RunId:         run.ID,
		CheckpointRef: ref,
		WorktreePath:  run.WorktreePath,
	})
}

func (s *Server) handleInspectRun(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	runID := r.PathValue("id")
	run, events, err := s.engine.InspectRun(r.Context(), scope, runID)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	evDTOs := make([]openapi.EventDTO, 0, len(events))
	for _, ev := range events {
		evDTOs = append(evDTOs, toEventDTO(ev))
	}
	writeJSON(w, http.StatusOK, openapi.InspectRunResponse{
		Run:    toRunDTO(run),
		Events: evDTOs,
	})
}

func (s *Server) handleGetRunTranscript(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	runID := r.PathValue("id")
	run, err := s.store.Runs().GetRun(r.Context(), scope, runID)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		owns := false
		if run.ThreadID != "" {
			if ok, oErr := s.channelOwnsThread(r.Context(), scope, cp.SourceTag, run.ThreadID); oErr != nil {
				writeJSONError(w, http.StatusInternalServerError, "failed to verify run ownership")
				return
			} else if ok {
				owns = true
			}
		}
		if !owns && run.MatterID != "" {
			if ok, oErr := s.channelOwnsMatter(r.Context(), scope, cp.SourceTag, run.MatterID); oErr != nil {
				writeJSONError(w, http.StatusInternalServerError, "failed to verify run ownership")
				return
			} else if ok {
				owns = true
			}
		}
		if !owns {
			s.metrics.SecurityDenials.WithLabelValues("channel_transcript_ownership").Inc()
			writeJSONError(w, http.StatusForbidden, "channel bridge token does not own this run transcript")
			return
		}
	}
	if s.hubRoot == nil {
		writeJSONError(w, http.StatusNotFound, "transcript storage unavailable")
		return
	}
	ts := run.CreatedAt.UTC()
	relPath := filepath.Join("blobs", "transcripts", ts.Format("2006"), ts.Format("01"), run.ID+".ndjson")
	data, err := s.hubRoot.ReadTranscript(relPath, fsroot.MaxTranscriptReadBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed to read transcript")
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(data); err != nil {
		obs.Logger(r.Context()).Debug("write run transcript failed", "run_id", run.ID, "err", err)
	}
}

func (s *Server) handleListOpenGates(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	gates, err := s.store.Gates().ListOpenGates(r.Context(), scope, r.URL.Query().Get("space_id"), -1)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]openapi.GateDTO, 0, len(gates))
	now := time.Now()
	for _, g := range gates {
		if g.ExpiresAt != nil && !g.ExpiresAt.After(now) {
			continue
		}
		out = append(out, toGateDTO(g))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleResolveGate(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	gateID := r.PathValue("id")
	var req openapi.ResolveGateRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var note string
	if req.Note != nil {
		note = *req.Note
	}
	resolveCtx := r.Context()
	if cp := channelPrincipalFromCtx(resolveCtx); cp != nil {
		operatorID := strings.TrimSpace(optStr(req.OperatorId))
		if !cp.isVerifiedOwner(operatorID) {
			s.metrics.SecurityDenials.WithLabelValues("channel_gate_operator").Inc()
			writeJSONError(w, http.StatusForbidden, "仅主人可处理审批")
			return
		}
		resolveCtx = engine.WithGateResolutionAudit(resolveCtx, "channel:"+cp.SourceTag, operatorID)
	} else {
		resolveCtx = engine.WithGateResolutionAudit(resolveCtx, "web", scope.UserID)
	}
	g, err := s.engine.ResolveGate(resolveCtx, scope, gateID, req.ChosenOption, note)
	// Merge or delivery can fail after the decision itself has been committed.
	if g.State == domain.GateStateResolved && s.broker != nil {
		s.broker.Publish(scope.TenantID, "gate.resolved", map[string]any{"gate_id": g.ID, "space_id": g.SpaceID, "thread_id": g.ThreadID, "matter_id": g.MatterID})
	}
	if err != nil {
		if g.State == domain.GateStateResolved {
			writeJSON(w, http.StatusConflict, map[string]string{"code": "decision_recorded", "error": "决定已记录，后续执行失败。请查看执行详情，无需重复提交。"})
			return
		}
		if errors.Is(err, domain.ErrForbidden) {
			writeJSONError(w, http.StatusForbidden, "无权处理这项审批")
			return
		}
		if errors.Is(err, domain.ErrInvalidInput) {
			writeJSONError(w, http.StatusBadRequest, "此选项不属于当前审批")
			return
		}
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrAlreadyResolved) || errors.Is(err, domain.ErrConflict) {
			code = http.StatusConflict
		} else if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toGateDTO(g))
}

func (s *Server) handleDeferGate(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	gateID := r.PathValue("id")
	var req openapi.DeferGateRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	mins := 60
	if req.SnoozeMinutes != nil && *req.SnoozeMinutes > 0 {
		mins = *req.SnoozeMinutes
	}
	var note string
	if req.Note != nil {
		note = *req.Note
	}
	g, err := s.engine.DeferGate(r.Context(), scope, gateID, mins, note)
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, domain.ErrForbidden):
			code = http.StatusForbidden
		case errors.Is(err, domain.ErrAlreadyResolved), errors.Is(err, domain.ErrConflict):
			code = http.StatusConflict
		case errors.Is(err, domain.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, domain.ErrInvalidInput):
			code = http.StatusBadRequest
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toGateDTO(g))
}

func (s *Server) writeMovedMatter(w http.ResponseWriter, r *http.Request, scope domain.AuthScope, m domain.Matter) {
	runs, err := s.store.Runs().ListRunsByMatter(r.Context(), scope, m.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "事项已更新，执行状态读取失败，请刷新核对")
		return
	}
	dto := toMatterDTO(m)
	applyMatterRunSummary(&dto, runs)
	writeJSON(w, http.StatusOK, dto)
}
