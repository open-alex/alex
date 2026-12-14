package server

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func (s *Server) handleListThreads(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	q := r.URL.Query()
	filter := domain.ThreadFilter{
		SpaceID: strings.TrimSpace(q.Get("space_id")),
		Kind:    domain.ThreadKind(strings.TrimSpace(q.Get("kind"))),
		State:   domain.ThreadState(strings.TrimSpace(q.Get("state"))),
		Limit:   200,
	}
	threads, err := s.store.Threads().ListThreads(r.Context(), scope, filter)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var masksByID map[string]domain.ChannelMask
	if masks, mErr := s.store.Masks().ListChannelMasks(r.Context(), scope); mErr == nil {
		masksByID = make(map[string]domain.ChannelMask, len(masks))
		for _, mk := range masks {
			masksByID[mk.ID] = mk
		}
	}
	out := make([]openapi.ThreadDTO, 0, len(threads))
	for _, t := range threads {
		out = append(out, s.enrichThreadDTOWithMasks(r.Context(), scope, t, masksByID))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetMainThread(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	spaceID := strings.TrimSpace(r.URL.Query().Get("space_id"))
	t, err := s.engine.EnsureMainThread(r.Context(), scope, spaceID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.writeThreadDetail(r.Context(), w, scope, t)
}

func (s *Server) handleCreateThread(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CreateThreadRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	var createRepoIDs []string
	if req.RepoIds != nil {
		createRepoIDs = *req.RepoIds
	}
	t, err := s.engine.CreateThread(r.Context(), scope, engine.CreateThreadInput{
		Topic:         optStr(req.Topic),
		SpaceID:       optStr(req.SpaceId),
		ProjectID:     optStr(req.ProjectId),
		RepoIDs:       createRepoIDs,
		Title:         optStr(req.Title),
		OriginMaskID:  optStr(req.OriginMaskId),
		SourceChannel: optStr(req.SourceChannel),
		SourceActor:   optStr(req.SourceActor),
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toThreadDTO(t))
}

func (s *Server) handleGetThreadDetail(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	t, err := s.store.Threads().GetThread(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	s.writeThreadDetail(r.Context(), w, scope, t)
}

func (s *Server) writeThreadDetail(ctx context.Context, w http.ResponseWriter, scope domain.AuthScope, t domain.Thread) {
	turns, err := s.store.Threads().ListTurnsByThread(ctx, scope, t.ID, 500)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	runs, err := s.store.Runs().ListRunsByThread(ctx, scope, t.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	gates, err := s.store.Gates().ListGatesByThread(ctx, scope, t.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	bindings, err := s.store.Routing().ListChannelBindingsByThread(ctx, scope, t.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	dto := s.enrichThreadDTO(ctx, scope, t)
	var matterDTO *openapi.MatterDTO
	var stepDTOs []openapi.StepDTO
	if m, found, mErr := s.store.Matters().GetMatterByThread(ctx, scope, t.ID); mErr != nil {
		writeJSONError(w, 500, "无法读取关联事项")
		return
	} else if found {
		md := toMatterDTO(m)
		mRuns, rErr := s.store.Runs().ListRunsByMatter(ctx, scope, m.ID)
		if rErr != nil {
			writeJSONError(w, 500, "无法读取执行状态")
			return
		}
		applyMatterRunSummary(&md, mRuns)
		runs = mergeRunsByID(runs, mRuns)
		matterDTO = &md
		steps, sErr := s.store.Runs().ListStepsByMatter(ctx, scope, m.ID)
		if sErr != nil {
			writeJSONError(w, 500, "无法读取步骤")
			return
		}
		stepDTOs = make([]openapi.StepDTO, 0, len(steps))
		for _, st := range steps {
			stepDTOs = append(stepDTOs, toStepDTO(st))
		}
		mGates, gErr := s.store.Gates().ListGatesByMatter(ctx, scope, m.ID)
		if gErr != nil {
			writeJSONError(w, 500, "无法读取审批")
			return
		}
		gates = mergeGatesByID(gates, mGates)
	}
	var ids []string
	if t.Kind == domain.ThreadKindMain && t.OriginMaskID == "" && t.SourceChannel == "web" {
		for _, turn := range turns {
			if turn.TriageMetaJSON != "" && turn.SourceChannel == "web" && turn.Origin == "web" && turn.SourceActor == "" {
				ids = append(ids, turn.ID)
			}
		}
	}
	replies, err := s.store.Threads().RoutedReplies(ctx, scope, t.SpaceID, t.ID, ids)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	runIDs := make([]string, 0, len(runs)+len(replies))
	for _, run := range runs {
		runIDs = append(runIDs, run.ID)
	}
	for _, reply := range replies {
		if reply.RunID != "" {
			runIDs = append(runIDs, reply.RunID)
		}
	}
	hints, err := s.store.Threads().ExecutionHints(ctx, scope, t.SpaceID, runIDs)
	if err != nil {
		writeJSONError(w, 500, "无法读取运行状态")
		return
	}
	turnDTOs := make([]openapi.TurnDTO, 0, len(turns))
	for _, item := range turns {
		td := toTurnDTO(item)
		if reply, ok := replies[item.ID]; ok {
			if reply.Text != "" || reply.State != "" && reply.RunID != "" {
				td.AssistantText = reply.Text
			}
			if reply.RunID == "" && reply.State != "" {
				td.Execution = executionDTO(domain.ExecutionHint{ThreadID: reply.ThreadID, State: reply.State})
			}
			if h, ok := hints[reply.RunID]; ok && h.ThreadID == reply.ThreadID {
				td.Execution = executionDTO(h)
			}
		}
		turnDTOs = append(turnDTOs, td)
	}
	runDTOs := make([]openapi.RunDTO, 0, len(runs))
	for _, item := range runs {
		rd := toRunDTO(item)
		// Driver stderr and summaries can contain commands. The transcript and
		// dedicated inspection endpoint remain the diagnostic source.
		rd.ErrorMessage = nil
		if domain.IsActiveRunState(item.State) || item.ErrorCode != "" {
			rd.Summary = nil
		}
		if h, ok := hints[item.ID]; ok && h.ThreadID == t.ID && h.State == rd.State {
			rd.Execution = executionDTO(h)
		}
		runDTOs = append(runDTOs, rd)
	}
	gateDTOs := make([]openapi.GateDTO, 0, len(gates))
	for _, item := range gates {
		gateDTOs = append(gateDTOs, toGateDTO(item))
	}
	bindingDTOs := make([]openapi.ChannelBindingDTO, 0, len(bindings))
	for _, item := range bindings {
		bindingDTOs = append(bindingDTOs, toChannelBindingDTO(item))
	}
	var eventDTOs []openapi.EventDTO
	if events, evErr := s.store.Events().QueryEvents(ctx, scope, domain.EventQuery{ThreadID: t.ID, Limit: 500, LatestFirst: true}); evErr == nil {
		eventDTOs = make([]openapi.EventDTO, 0, len(events))
		for _, ev := range events {
			if ev.Kind == "run.progress" || ev.Kind == "run.terminal" {
				ev.PayloadJSON = nil
				ev.Summary = ""
			}
			if ev.Kind == "run.tool_call" || ev.Kind == "run.tool_result" || ev.Kind == "run.tool_error" {
				var meta struct {
					ToolName string `json:"tool_name"`
				}
				_ = json.Unmarshal(ev.PayloadJSON, &meta) //nolint:errcheck // best-effort fallback tool name
				ev.Summary = formatPublicToolLabel(ev.Summary, meta.ToolName)
				ev.PayloadJSON = nil
			}
			eventDTOs = append(eventDTOs, toEventDTO(ev))
		}
	}
	spawnedDTOs, err := s.spawnedMatterSummaries(ctx, scope, t)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "无法读取子事项状态")
		return
	}
	var inboxDTOs []openapi.ThreadInboxItemDTO
	if inboxItems, iErr := s.store.Threads().ListQueuedThreadInbox(ctx, scope, t.ID, 64); iErr == nil && len(inboxItems) > 0 {
		inboxDTOs = make([]openapi.ThreadInboxItemDTO, 0, len(inboxItems))
		for _, it := range inboxItems {
			inboxDTOs = append(inboxDTOs, toThreadInboxItemDTO(it))
		}
	}
	resp := openapi.ThreadDetailResponse{
		Thread:   dto,
		Matter:   matterDTO,
		Turns:    turnDTOs,
		Runs:     runDTOs,
		Gates:    gateDTOs,
		Bindings: bindingDTOs,
		Events:   &eventDTOs,
	}
	if len(inboxDTOs) > 0 {
		resp.Inbox = &inboxDTOs
	}
	if len(spawnedDTOs) > 0 {
		resp.SpawnedMatters = &spawnedDTOs
	}
	if len(stepDTOs) > 0 {
		resp.Steps = &stepDTOs
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUpdateThread(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.UpdateThreadRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var st *domain.ThreadState
	if req.State != nil {
		v := domain.ThreadState(*req.State)
		st = &v
	}
	updated, err := s.engine.UpdateThread(r.Context(), scope, r.PathValue("id"), engine.UpdateThreadInput{
		Topic:        req.Topic,
		Title:        req.Title,
		OriginMaskID: req.OriginMaskId,
		State:        st,
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.enrichThreadDTO(r.Context(), scope, updated))
}

func (s *Server) handleSummarizeThreadTitle(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	updated, err := s.engine.SummarizeThreadTitle(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.enrichThreadDTO(r.Context(), scope, updated))
}

func (s *Server) handleSendThreadTurn(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.SendThreadTurnRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var turnRepoIDs []string
	if req.RepoIds != nil {
		turnRepoIDs = *req.RepoIds
	}
	var turnRepoAccess domain.RepoAccessMode
	if req.RepoAccessMode != nil {
		turnRepoAccess = domain.RepoAccessMode(*req.RepoAccessMode)
	}
	origin := strings.TrimSpace(optStr(req.Origin))
	sourceChannel := strings.TrimSpace(optStr(req.SourceChannel))
	sourceActor := strings.TrimSpace(optStr(req.SourceActor))
	sourceActorID := strings.TrimSpace(optStr(req.SourceActorId))
	var senderTrust domain.SenderTrust
	var audience domain.Audience

	cp := channelPrincipalFromCtx(r.Context())
	if cp != nil {
		// Hub-authoritative channel principal enforcement: overwrite origin & source_channel
		// from the bound ChannelInstance and verify speaker against owner_external_id.
		origin = "channel"
		sourceChannel = cp.SourceTag
		if !cp.isVerifiedOwner(sourceActorID) {
			s.metrics.SecurityDenials.WithLabelValues("channel_untrusted_sender").Inc()
			writeJSONError(w, http.StatusForbidden, "untrusted channel sender")
			return
		}
		senderTrust = domain.SenderTrustOwner
		// Hub-authoritative audience derivation (Opus A10 P2-9): inspect persisted bindings FIRST
		// so a thread bound to a shared group remains AudienceSharedGroup even if a bridge request
		// omits or spoofs chat_type="p2p". An explicit non-p2p request chat_type also never downgrades
		// to owner_private.
		reqChatType := strings.ToLower(strings.TrimSpace(optStr(req.ChatType)))
		bindings, bErr := s.store.Routing().ListChannelBindingsByThread(r.Context(), scope, r.PathValue("id"))
		if bErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to inspect thread channel bindings")
			return
		}
		hasNonP2PBinding := false
		hasOwnP2PBinding := false
		for _, b := range bindings {
			bt := strings.ToLower(strings.TrimSpace(b.ChatType))
			if bt == "" {
				continue
			}
			if bt != "p2p" {
				hasNonP2PBinding = true
			} else if b.Channel == cp.SourceTag {
				hasOwnP2PBinding = true
			}
		}
		switch {
		case hasNonP2PBinding:
			audience = domain.AudienceSharedGroup
		case reqChatType != "" && reqChatType != "p2p":
			audience = domain.AudienceSharedGroup
		case hasOwnP2PBinding || reqChatType == "p2p":
			audience = domain.AudienceOwnerPrivate
		default:
			audience = domain.AudienceSharedGroup
		}
	} else {
		// Unbound tokens / Web sessions cannot inject channel-origin turns (closes N4).
		if strings.EqualFold(origin, "channel") || (origin == "" && sourceChannel != "" && sourceChannel != "web" && sourceChannel != "frontdesk") {
			s.metrics.SecurityDenials.WithLabelValues("unbound_channel_origin").Inc()
			writeJSONError(w, http.StatusForbidden, "channel turns require a channel-bound bridge token")
			return
		}
		senderTrust = domain.SenderTrustOwner
		audience = domain.AudienceOwnerPrivate
	}

	var quoted *domain.QuotedMessage
	if origin == "channel" {
		quoted = fromOpenAPIQuoted(req.Quoted)
	}
	res, err := s.engine.SendThreadTurn(r.Context(), scope, r.PathValue("id"), engine.SendThreadTurnInput{
		Prompt:            optStr(req.Prompt),
		Quoted:            quoted,
		Attachments:       fromOpenAPIAttachments(req.Attachments),
		HarnessInstanceID: optStr(req.HarnessInstanceId),
		Model:             optStr(req.Model),
		ReasoningEffort:   optStr(req.ReasoningEffort),
		Workdir:           optStr(req.Workdir),
		RepoDir:           optStr(req.RepoDir),
		ProjectID:         optStr(req.ProjectId),
		RepoIDs:           turnRepoIDs,
		RepoAccessMode:    turnRepoAccess,
		BaseRef:           optStr(req.BaseRef),
		ReadOnly:          req.Readonly != nil && *req.Readonly,
		ShowProcess:       req.ShowProcess,
		ParkedSessionID:   optStr(req.ParkedSessionId),
		ExplicitNodeID:    optStr(req.ExplicitNodeId),
		PreferredNodeID:   optStr(req.PreferredNodeId),
		SourceChannel:     sourceChannel,
		SourceActor:       sourceActor,
		SourceActorID:     sourceActorID,
		SourceMessageID:   optStr(req.SourceMessageId),
		ParentMessageID:   optStr(req.ParentMessageId),
		Origin:            origin,
		SenderTrust:       senderTrust,
		Audience:          audience,
		Interrupt:         req.Interrupt != nil && *req.Interrupt,
	})
	if err != nil {
		if errors.Is(err, domain.ErrUntrustedSender) {
			s.metrics.SecurityDenials.WithLabelValues("channel_untrusted_sender").Inc()
		}
		writeTopologyErr(w, err)
		return
	}
	if res.Queued {
		queued := true
		cnt := res.QueuedCount
		resp := openapi.SendThreadTurnResponse{
			Queued:      &queued,
			QueuedCount: &cnt,
		}
		if res.ActiveRunState != "" {
			st := string(res.ActiveRunState)
			resp.ActiveRunState = &st
		}
		if res.InboxItem != nil {
			itemDTO := toThreadInboxItemDTO(*res.InboxItem)
			resp.InboxItem = &itemDTO
		}
		writeJSON(w, http.StatusAccepted, resp)
		return
	}
	queued := false
	turnDTO := toTurnDTO(*res.Turn)
	runDTO := toRunDTO(*res.Run)
	writeJSON(w, http.StatusCreated, openapi.SendThreadTurnResponse{
		Queued: &queued,
		Turn:   &turnDTO,
		Run:    &runDTO,
	})
}

func (s *Server) handleCancelThreadInbox(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	threadID := r.PathValue("id")
	var ids []string
	if itemID := strings.TrimSpace(r.URL.Query().Get("item_id")); itemID != "" {
		ids = []string{itemID}
	}
	canceled, err := s.engine.CancelThreadInbox(r.Context(), scope, threadID, ids)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"canceled": canceled})
}

func (s *Server) handlePromoteThread(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.PromoteThreadRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	threadID := r.PathValue("id")
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		opID := strings.TrimSpace(r.Header.Get("X-Alex-Operator-ID"))
		if opID != "" && !cp.isVerifiedOwner(opID) {
			s.metrics.SecurityDenials.WithLabelValues("channel_untrusted_sender").Inc()
			writeJSONError(w, http.StatusForbidden, "untrusted channel operator")
			return
		}
		owns, oErr := s.channelOwnsThread(r.Context(), scope, cp.SourceTag, threadID)
		if oErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to verify thread ownership")
			return
		}
		if !owns {
			s.metrics.SecurityDenials.WithLabelValues("channel_thread_ownership").Inc()
			writeJSONError(w, http.StatusForbidden, "channel bridge token does not own this thread")
			return
		}
	}
	var mode domain.MatterMode
	if req.Mode != nil {
		mode = domain.MatterMode(*req.Mode)
	}
	var maxBudget float64
	if req.MaxBudgetUsd != nil {
		maxBudget = *req.MaxBudgetUsd
	}
	matter, thread, err := s.engine.PromoteThreadToMatter(r.Context(), scope, r.PathValue("id"), engine.PromoteThreadInput{
		Title:        req.Title,
		Kind:         domain.MatterKind(optStr(req.Kind)),
		Mode:         mode,
		Intent:       optStr(req.Intent),
		OriginTurnID: optStr(req.OriginTurnId),
		MaxBudgetUSD: maxBudget,
		Fork:         req.Fork != nil && *req.Fork,
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	if s.broker != nil {
		s.broker.Publish(scope.TenantID, "matter.created", map[string]any{
			"matter_id":        matter.ID,
			"thread_id":        thread.ID,
			"origin_thread_id": matter.OriginThreadID,
			"origin_turn_id":   matter.OriginTurnID,
			"title":            matter.Title,
		})
	}
	writeJSON(w, http.StatusCreated, openapi.PromoteThreadResponse{
		Matter: toMatterDTO(matter),
		Thread: s.enrichThreadDTO(r.Context(), scope, thread),
	})
}

func (s *Server) handleMoveMatter(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.MoveMatterRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	moved, err := s.engine.MoveMatter(r.Context(), scope, r.PathValue("id"), domain.MatterState(req.State), optStr(req.Reason))
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	if s.broker != nil {
		s.broker.Publish(scope.TenantID, "matter.moved", map[string]any{
			"matter_id": moved.ID,
			"thread_id": moved.ThreadID,
			"state":     string(moved.State),
		})
	}
	s.writeMovedMatter(w, r, scope, moved)
}

func (s *Server) handleRouteInboundChannel(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.RouteInboundChannelRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	p2pMode := ""
	if req.P2pMode != nil {
		p2pMode = string(*req.P2pMode)
	}
	channel := req.Channel
	maskID := optStr(req.MaskId)
	spaceID := optStr(req.SpaceId)
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		if !cp.isVerifiedOwner(optStr(req.SourceActorId)) {
			s.metrics.SecurityDenials.WithLabelValues("channel_untrusted_sender").Inc()
			writeJSONError(w, http.StatusForbidden, "untrusted channel sender")
			return
		}
		channel = cp.SourceTag
		maskID = cp.MaskID
		p2pMode = cp.P2PMode
		if spaceID == "" {
			spaceID = cp.DefaultSpaceID
		}
	}
	res, err := s.engine.ResolveInboundRoute(r.Context(), scope, engine.RouteInboundChannelInput{
		Channel:         channel,
		SessionKey:      req.SessionKey,
		ChatID:          optStr(req.ChatId),
		ThreadKey:       optStr(req.ThreadKey),
		ChatType:        optStr(req.ChatType),
		ParentMessageID: optStr(req.ParentMessageId),
		RootMessageID:   optStr(req.RootMessageId),
		SpaceID:         spaceID,
		P2PMode:         p2pMode,
		MaskID:          maskID,
		DefaultTitle:    optStr(req.DefaultTitle),
		SourceActor:     optStr(req.SourceActor),
		MessageText:     optStr(req.MessageText),
		HasAttachments:  req.HasAttachments != nil && *req.HasAttachments,
		IsSlashCommand:  req.IsSlashCommand != nil && *req.IsSlashCommand,
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	resp := openapi.RouteInboundChannelResponse{
		Thread:    toThreadDTO(res.Thread),
		Binding:   toChannelBindingDTO(res.Binding),
		MatchedBy: res.MatchedBy,
	}
	if res.DecisionRule != "" {
		v := res.DecisionRule
		resp.DecisionRule = &v
	}
	if res.RoutingNote != "" {
		v := res.RoutingNote
		resp.RoutingNote = &v
	}
	if res.CreatedNewThread {
		v := true
		resp.CreatedNewThread = &v
	}
	if res.Matter != nil {
		md := toMatterDTO(*res.Matter)
		resp.Matter = &md
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListChannelBindings(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	threadID := strings.TrimSpace(r.URL.Query().Get("thread_id"))
	cp := channelPrincipalFromCtx(r.Context())
	if cp != nil {
		channel = cp.SourceTag
	}
	var (
		items []domain.ChannelBinding
		err   error
	)
	switch {
	case threadID != "":
		items, err = s.store.Routing().ListChannelBindingsByThread(r.Context(), scope, threadID)
	case channel != "":
		items, err = s.store.Routing().ListChannelBindingsByChannel(r.Context(), scope, channel)
	default:
		writeJSONError(w, http.StatusBadRequest, "channel or thread_id query parameter required")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]openapi.ChannelBindingDTO, 0, len(items))
	for _, b := range items {
		if cp != nil && b.Channel != cp.SourceTag {
			continue
		}
		out = append(out, toChannelBindingDTO(b))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateChannelBindingPrefs(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.UpdateChannelBindingPrefsRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	p2pMode := ""
	if req.P2pMode != nil {
		p2pMode = string(*req.P2pMode)
	}
	channel := req.Channel
	maskID := optStr(req.MaskId)
	spaceID := optStr(req.SpaceId)
	chatType := strings.TrimSpace(optStr(req.ChatType))
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		if !cp.isVerifiedOwner(optStr(req.SourceActorId)) {
			s.metrics.SecurityDenials.WithLabelValues("channel_untrusted_sender").Inc()
			writeJSONError(w, http.StatusForbidden, "untrusted channel sender")
			return
		}
		channel = cp.SourceTag
		maskID = cp.MaskID
		p2pMode = cp.P2PMode
		if spaceID == "" {
			spaceID = cp.DefaultSpaceID
		}
		if !strings.EqualFold(chatType, "p2p") {
			if req.ShowProcess != nil && *req.ShowProcess {
				writeJSONError(w, http.StatusForbidden, "process cards cannot be enabled in shared group chats")
				return
			}
			if req.MultiThreadEnabled != nil && *req.MultiThreadEnabled {
				writeJSONError(w, http.StatusForbidden, "multi-thread routing is only supported in direct P2P chats")
				return
			}
		}
	}
	updated, err := s.engine.UpdateChannelBindingPrefs(r.Context(), scope, engine.RouteInboundChannelInput{
		Channel:      channel,
		SessionKey:   req.SessionKey,
		ChatID:       optStr(req.ChatId),
		ThreadKey:    optStr(req.ThreadKey),
		ChatType:     chatType,
		SpaceID:      spaceID,
		P2PMode:      p2pMode,
		MaskID:       maskID,
		DefaultTitle: optStr(req.DefaultTitle),
	}, req.Harness, req.Model, req.ShowProcess, req.MultiThreadEnabled)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toChannelBindingDTO(updated))
}

func (s *Server) handleListChannelBindingThreads(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	sessionKey := strings.TrimSpace(r.URL.Query().Get("session_key"))
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		channel = cp.SourceTag
	}
	if channel == "" || sessionKey == "" {
		writeJSONError(w, http.StatusBadRequest, "channel and session_key query parameters required")
		return
	}
	items, enabled, err := s.engine.ListChannelBindingThreadSummaries(r.Context(), scope, channel, sessionKey)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	out := make([]openapi.ChannelBindingThreadDTO, 0, len(items))
	for _, it := range items {
		dto := openapi.ChannelBindingThreadDTO{
			ThreadId:     it.ThreadID,
			Role:         openapi.ChannelBindingThreadDTORole(it.Role),
			Title:        it.Title,
			LastRoutedAt: it.LastRoutedAt,
			Active:       it.Active,
		}
		if it.StatusLine != "" {
			v := it.StatusLine
			dto.StatusLine = &v
		}
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, openapi.ListChannelBindingThreadsResponse{
		MultiThreadEnabled: enabled,
		Threads:            out,
	})
}

func (s *Server) handleResetChannelBinding(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.ResetChannelBindingRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	channel := req.Channel
	spaceID := optStr(req.SpaceId)
	chatType := optStr(req.ChatType)
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		if !cp.isVerifiedOwner(optStr(req.SourceActorId)) {
			s.metrics.SecurityDenials.WithLabelValues("channel_untrusted_sender").Inc()
			writeJSONError(w, http.StatusForbidden, "untrusted channel sender")
			return
		}
		channel = cp.SourceTag
		if spaceID == "" {
			spaceID = cp.DefaultSpaceID
		}
	}
	t, b, err := s.engine.ResetChannelBinding(
		r.Context(),
		scope,
		channel,
		req.SessionKey,
		optStr(req.ChatId),
		optStr(req.ThreadKey),
		chatType,
		spaceID,
		string(req.TargetMode),
		optStr(req.Title),
		optStr(req.SourceActor),
	)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, openapi.RouteInboundChannelResponse{
		Thread:    toThreadDTO(t),
		Binding:   toChannelBindingDTO(b),
		MatchedBy: string(req.TargetMode),
	})
}

func (s *Server) handleRecordChannelMessageRef(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.RecordChannelMessageRefRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	channel := req.Channel
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		channel = cp.SourceTag
		owns, oErr := s.channelOwnsThread(r.Context(), scope, cp.SourceTag, req.ThreadId)
		if oErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to verify thread ownership")
			return
		}
		if !owns {
			s.metrics.SecurityDenials.WithLabelValues("channel_message_ref_ownership").Inc()
			writeJSONError(w, http.StatusForbidden, "channel bridge token does not own target thread")
			return
		}
	}
	if err := s.engine.RecordChannelMessageRef(r.Context(), scope, domain.ChannelMessageRef{
		Channel:           channel,
		ExternalMessageID: req.ExternalMessageId,
		ThreadID:          req.ThreadId,
		TurnID:            optStr(req.TurnId),
	}); err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) enrichThreadDTO(ctx context.Context, scope domain.AuthScope, t domain.Thread) openapi.ThreadDTO {
	return s.enrichThreadDTOWithMasks(ctx, scope, t, nil)
}

func (s *Server) enrichThreadDTOWithMasks(ctx context.Context, scope domain.AuthScope, t domain.Thread, masksByID map[string]domain.ChannelMask) openapi.ThreadDTO {
	dto := toThreadDTO(t)
	if t.OriginMaskID != "" {
		var (
			mask domain.ChannelMask
			ok   bool
		)
		if masksByID != nil {
			mask, ok = masksByID[t.OriginMaskID]
		} else if loaded, err := s.store.Masks().GetChannelMask(ctx, scope, t.OriginMaskID); err == nil {
			mask, ok = loaded, true
		}
		if ok {
			vis := openapi.ThreadDTOOriginMaskVisibility(mask.Visibility)
			dto.OriginMaskVisibility = &vis
			if name := strings.TrimSpace(mask.DisplayName); name != "" {
				dto.OriginMaskName = &name
			}
		}
	}
	if m, found, err := s.store.Matters().GetMatterByThread(ctx, scope, t.ID); err == nil && found {
		mid := m.ID
		mst := string(m.State)
		dto.MatterId = &mid
		dto.MatterState = &mst
	}
	if turns, err := s.store.Threads().ListTurnsByThread(ctx, scope, t.ID, 500); err == nil {
		cnt := len(turns)
		dto.TurnCount = &cnt
		if cnt > 0 {
			last := turns[cnt-1]
			preview := strings.TrimSpace(last.AssistantText)
			if preview == "" {
				preview = strings.TrimSpace(last.UserText)
			}
			runes := []rune(preview)
			if len(runes) > 120 {
				preview = string(runes[:120]) + "…"
			}
			dto.LastTurnPreview = &preview
			active := last.Status == domain.TurnStatusRunning
			dto.HasActiveRun = &active
		}
	}
	if queued, err := s.store.Threads().ListQueuedThreadInbox(ctx, scope, t.ID, 64); err == nil && len(queued) > 0 {
		qCnt := len(queued)
		dto.QueuedInboxCount = &qCnt
	}
	return dto
}

func toThreadDTO(t domain.Thread) openapi.ThreadDTO {
	dto := openapi.ThreadDTO{
		Topic:         &t.Topic,
		Id:            t.ID,
		SpaceId:       t.SpaceID,
		Kind:          openapi.ThreadDTOKind(t.Kind),
		State:         openapi.ThreadDTOState(t.State),
		Title:         t.Title,
		TitleLocked:   t.TitleLocked,
		SourceChannel: t.SourceChannel,
		LastTurnAt:    t.LastTurnAt,
		CreatedAt:     t.CreatedAt,
		UpdatedAt:     t.UpdatedAt,
	}
	if t.SourceActor != "" {
		v := t.SourceActor
		dto.SourceActor = &v
	}
	if t.OriginMaskID != "" {
		v := t.OriginMaskID
		dto.OriginMaskId = &v
	}
	if t.EmptyFrontDeskTarget() && isTransientDispatchStatusLine(t.StatusLine) {
		t.StatusLine = "没有执行记录"
	}
	if t.StatusLine != "" {
		v := t.StatusLine
		dto.StatusLine = &v
	}
	return dto
}

func toTurnDTO(t domain.Turn) openapi.TurnDTO {
	dto := openapi.TurnDTO{
		Id:            t.ID,
		ThreadId:      t.ThreadID,
		Seq:           t.Seq,
		SourceChannel: t.SourceChannel,
		Origin:        t.Origin,
		UserText:      t.UserText,
		AssistantText: t.AssistantText,
		Status:        openapi.TurnDTOStatus(t.Status),
		CreatedAt:     t.CreatedAt,
		CompletedAt:   t.CompletedAt,
		UpdatedAt:     t.UpdatedAt,
	}
	if t.SourceActor != "" {
		v := t.SourceActor
		dto.SourceActor = &v
	}
	if t.SourceActorID != "" {
		v := t.SourceActorID
		dto.SourceActorId = &v
	}
	if t.SourceMessageID != "" {
		v := t.SourceMessageID
		dto.SourceMessageId = &v
	}
	if t.ActiveRunID != "" {
		v := t.ActiveRunID
		dto.ActiveRunId = &v
	}
	if t.TriageMetaJSON != "" {
		v := t.TriageMetaJSON
		dto.TriageMeta = &v
	}
	if q := toOpenAPIQuoted(t.Quoted); q != nil {
		dto.Quoted = q
	}
	if atts := toOpenAPIAttachments(t.Attachments); len(atts) > 0 {
		dto.Attachments = &atts
	}
	return dto
}

func toThreadInboxItemDTO(it domain.ThreadInboxItem) openapi.ThreadInboxItemDTO {
	dto := openapi.ThreadInboxItemDTO{
		Id:            it.ID,
		ThreadId:      it.ThreadID,
		SourceChannel: it.SourceChannel,
		Origin:        it.Origin,
		Prompt:        it.Prompt,
		Status:        openapi.ThreadInboxItemDTOStatus(it.Status),
		CreatedAt:     it.CreatedAt,
		UpdatedAt:     it.UpdatedAt,
	}
	if q := toOpenAPIQuoted(it.Quoted); q != nil {
		dto.Quoted = q
	}
	if it.SourceActor != "" {
		v := it.SourceActor
		dto.SourceActor = &v
	}
	if it.SourceActorID != "" {
		v := it.SourceActorID
		dto.SourceActorId = &v
	}
	if it.SourceMessageID != "" {
		v := it.SourceMessageID
		dto.SourceMessageId = &v
	}
	if it.HarnessInstanceID != "" {
		v := it.HarnessInstanceID
		dto.HarnessInstanceId = &v
	}
	if it.Model != "" {
		v := it.Model
		dto.Model = &v
	}
	if it.ReasoningEffort != "" {
		v := it.ReasoningEffort
		dto.ReasoningEffort = &v
	}
	if it.ConsumedTurnID != "" {
		v := it.ConsumedTurnID
		dto.ConsumedTurnId = &v
	}
	if atts := toOpenAPIAttachments(it.Attachments); len(atts) > 0 {
		dto.Attachments = &atts
	}
	return dto
}

func truncateHTTPQuotedRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || s == "" {
		return s
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes]) + "…"
}

func fromOpenAPIQuoted(in *openapi.QuotedMessageDTO) *domain.QuotedMessage {
	if in == nil {
		return nil
	}
	q := &domain.QuotedMessage{
		MessageID:         truncateHTTPQuotedRunes(optStr(in.MessageId), 200),
		Sender:            truncateHTTPQuotedRunes(optStr(in.Sender), 200),
		Timestamp:         truncateHTTPQuotedRunes(optStr(in.Timestamp), 100),
		MsgType:           truncateHTTPQuotedRunes(optStr(in.MsgType), 64),
		Text:              truncateHTTPQuotedRunes(optStr(in.Text), 2000),
		UnavailableReason: truncateHTTPQuotedRunes(optStr(in.UnavailableReason), 240),
	}
	if q.IsEmpty() {
		return nil
	}
	return q
}

func toOpenAPIQuoted(in *domain.QuotedMessage) *openapi.QuotedMessageDTO {
	if in.IsEmpty() {
		return nil
	}
	dto := &openapi.QuotedMessageDTO{}
	if in.MessageID != "" {
		v := in.MessageID
		dto.MessageId = &v
	}
	if in.Sender != "" {
		v := in.Sender
		dto.Sender = &v
	}
	if in.Timestamp != "" {
		v := in.Timestamp
		dto.Timestamp = &v
	}
	if in.MsgType != "" {
		v := in.MsgType
		dto.MsgType = &v
	}
	if in.Text != "" {
		v := in.Text
		dto.Text = &v
	}
	if in.UnavailableReason != "" {
		v := in.UnavailableReason
		dto.UnavailableReason = &v
	}
	return dto
}

func fromOpenAPIAttachments(in *[]openapi.InputAttachmentDTO) []domain.InputAttachment {
	if in == nil || len(*in) == 0 {
		return nil
	}
	out := make([]domain.InputAttachment, 0, len(*in))
	for _, item := range *in {
		att := domain.InputAttachment{
			ArtifactID:       strings.TrimSpace(item.ArtifactId),
			Kind:             domain.AttachmentKind(strings.TrimSpace(string(item.Kind))),
			Name:             item.Name,
			MediaType:        item.MediaType,
			SizeBytes:        item.SizeBytes,
			SHA256:           item.Sha256,
			PosterArtifactID: optStr(item.PosterArtifactId),
			SourceKey:        optStr(item.SourceKey),
			Origin:           optStr(item.Origin),
		}
		if item.Width != nil {
			att.Width = *item.Width
		}
		if item.Height != nil {
			att.Height = *item.Height
		}
		if item.DurationMs != nil {
			att.DurationMS = *item.DurationMs
		}
		if item.ForwardCount != nil {
			att.ForwardCount = *item.ForwardCount
		}
		if item.ForwardPreview != nil && len(*item.ForwardPreview) > 0 {
			att.ForwardPreview = append([]string(nil), (*item.ForwardPreview)...)
		}
		if item.FrameArtifactIds != nil && len(*item.FrameArtifactIds) > 0 {
			att.FrameArtifactIDs = append([]string(nil), (*item.FrameArtifactIds)...)
		}
		if item.Transcript != nil {
			tr := &domain.TranscriptMeta{
				Status:   string(item.Transcript.Status),
				Text:     optStr(item.Transcript.Text),
				Language: optStr(item.Transcript.Language),
				Model:    optStr(item.Transcript.Model),
				Error:    optStr(item.Transcript.Error),
			}
			if item.Transcript.DurationMs != nil {
				tr.DurationMS = *item.Transcript.DurationMs
			}
			att.Transcript = tr
		}
		out = append(out, att)
	}
	return out
}

func toOpenAPIAttachments(in []domain.InputAttachment) []openapi.InputAttachmentDTO {
	if len(in) == 0 {
		return nil
	}
	out := make([]openapi.InputAttachmentDTO, 0, len(in))
	for _, item := range in {
		dto := openapi.InputAttachmentDTO{
			ArtifactId: item.ArtifactID,
			Kind:       openapi.InputAttachmentDTOKind(item.Kind),
			Name:       item.Name,
			MediaType:  item.MediaType,
			SizeBytes:  item.SizeBytes,
			Sha256:     item.SHA256,
		}
		if item.Width > 0 {
			v := item.Width
			dto.Width = &v
		}
		if item.Height > 0 {
			v := item.Height
			dto.Height = &v
		}
		if item.DurationMS > 0 {
			v := item.DurationMS
			dto.DurationMs = &v
		}
		if item.PosterArtifactID != "" {
			v := item.PosterArtifactID
			dto.PosterArtifactId = &v
		}
		if len(item.FrameArtifactIDs) > 0 {
			cp := append([]string(nil), item.FrameArtifactIDs...)
			dto.FrameArtifactIds = &cp
		}
		if item.SourceKey != "" {
			v := item.SourceKey
			dto.SourceKey = &v
		}
		if item.Origin != "" {
			v := item.Origin
			dto.Origin = &v
		}
		if item.ForwardCount > 0 {
			v := item.ForwardCount
			dto.ForwardCount = &v
		}
		if len(item.ForwardPreview) > 0 {
			cp := append([]string(nil), item.ForwardPreview...)
			dto.ForwardPreview = &cp
		}
		if item.Transcript != nil {
			tr := &openapi.TranscriptMetaDTO{
				Status: openapi.TranscriptMetaDTOStatus(item.Transcript.Status),
			}
			if item.Transcript.Text != "" {
				v := item.Transcript.Text
				tr.Text = &v
			}
			if item.Transcript.Language != "" {
				v := item.Transcript.Language
				tr.Language = &v
			}
			if item.Transcript.DurationMS > 0 {
				v := item.Transcript.DurationMS
				tr.DurationMs = &v
			}
			if item.Transcript.Model != "" {
				v := item.Transcript.Model
				tr.Model = &v
			}
			if item.Transcript.Error != "" {
				v := item.Transcript.Error
				tr.Error = &v
			}
			dto.Transcript = tr
		}
		out = append(out, dto)
	}
	return out
}

func toChannelBindingDTO(b domain.ChannelBinding) openapi.ChannelBindingDTO {
	prefs := openapi.ChannelBindingPrefsDTO{
		ShowProcess:        b.Prefs.ShowProcess,
		MultiThreadEnabled: b.Prefs.MultiThreadEnabled,
	}
	if b.Prefs.Harness != "" {
		v := b.Prefs.Harness
		prefs.Harness = &v
	}
	if b.Prefs.Model != "" {
		v := b.Prefs.Model
		prefs.Model = &v
	}
	dto := openapi.ChannelBindingDTO{
		Channel:        b.Channel,
		SessionKey:     b.SessionKey,
		ActiveThreadId: b.ActiveThreadID,
		Prefs:          prefs,
		UpdatedAt:      b.UpdatedAt,
	}
	if b.ChatID != "" {
		v := b.ChatID
		dto.ChatId = &v
	}
	if b.ThreadKey != "" {
		v := b.ThreadKey
		dto.ThreadKey = &v
	}
	if b.ChatType != "" {
		v := b.ChatType
		dto.ChatType = &v
	}
	return dto
}

func optStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func statusForDomainErr(err error) int {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrInvalidInput), errors.Is(err, domain.ErrLabelConflict):
		return http.StatusBadRequest
	case errors.Is(err, domain.ErrInvalidTransition), errors.Is(err, domain.ErrConflict),
		errors.Is(err, domain.ErrActiveRunExists), errors.Is(err, domain.ErrAwaitingApproval),
		errors.Is(err, domain.ErrNodeBoundaryLocked), errors.Is(err, domain.ErrDisjointRepoNodes):
		return http.StatusConflict
	case errors.Is(err, domain.ErrNodeNotOnline):
		return http.StatusServiceUnavailable
	case errors.Is(err, domain.ErrUnauthorized):
		return http.StatusUnauthorized
	case errors.Is(err, domain.ErrForbidden), errors.Is(err, domain.ErrUntrustedSender):
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}

func mergeRunsByID(a, b []domain.Run) []domain.Run {
	if len(b) == 0 {
		return a
	}
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]domain.Run, 0, len(a)+len(b))
	for _, r := range a {
		seen[r.ID] = struct{}{}
		out = append(out, r)
	}
	for _, r := range b {
		if _, ok := seen[r.ID]; !ok {
			seen[r.ID] = struct{}{}
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b domain.Run) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func mergeGatesByID(a, b []domain.Gate) []domain.Gate {
	if len(b) == 0 {
		return a
	}
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]domain.Gate, 0, len(a)+len(b))
	for _, g := range a {
		seen[g.ID] = struct{}{}
		out = append(out, g)
	}
	for _, g := range b {
		if _, ok := seen[g.ID]; !ok {
			seen[g.ID] = struct{}{}
			out = append(out, g)
		}
	}
	return out
}

func (s *Server) spawnedMatterSummaries(ctx context.Context, scope domain.AuthScope, t domain.Thread) ([]openapi.MatterDTO, error) {
	children, err := s.store.Matters().ListMattersByOriginThread(ctx, scope, t.ID)
	if err != nil || len(children) == 0 {
		return nil, err
	}
	ids := make([]string, 0, len(children))
	for _, m := range children {
		if m.SpaceID == t.SpaceID && m.OwnerUserID == scope.UserID {
			ids = append(ids, m.ID)
		}
	}
	runs, err := s.store.Runs().ListRunsByMatters(ctx, scope, ids)
	if err != nil {
		return nil, err
	}
	byMatter := make(map[string][]domain.Run, len(ids))
	for _, r := range runs {
		byMatter[r.MatterID] = append(byMatter[r.MatterID], r)
	}
	decisions, err := s.store.Gates().LatestDecisions(ctx, scope, t.SpaceID, ids)
	if err != nil {
		return nil, err
	}
	out := make([]openapi.MatterDTO, 0, len(ids))
	for _, m := range children {
		if m.SpaceID != t.SpaceID || m.OwnerUserID != scope.UserID {
			continue
		}
		dto := toMatterDTO(m)
		applyMatterRunSummary(&dto, byMatter[m.ID])
		if g, ok := decisions[m.ID]; ok {
			decision := toGateDTO(g)
			decision.DecisionNote, decision.EvidenceRefs = nil, nil
			decision.Title, decision.Summary = "", ""
			dto.LatestDecision = &decision
		}
		out = append(out, dto)
	}
	return out, nil
}

func executionDTO(h domain.ExecutionHint) *openapi.ExecutionHint {
	return &openapi.ExecutionHint{ThreadId: h.ThreadID, RunId: h.RunID, State: h.State, StepId: h.StepID, MatterState: h.MatterState, Successor: h.Successor, Activity: h.Activity, ActivityAt: h.ActivityAt, FinishedAt: h.FinishedAt}
}
