package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
)

func (s *Server) handleUpsertChannelLiveCard(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.UpsertChannelLiveCardRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now().UTC()
	startedAt := now
	if req.StartedAt != nil && !req.StartedAt.IsZero() {
		startedAt = req.StartedAt.UTC()
	}
	var lastVer int64
	if req.LastRenderedVersion != nil {
		lastVer = *req.LastRenderedVersion
	}
	channel := strings.TrimSpace(req.Channel)
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		channel = cp.SourceTag
	}
	card, err := s.store.Routing().UpsertChannelLiveCard(r.Context(), scope, domain.ChannelLiveCard{
		Channel:             channel,
		SessionKey:          strings.TrimSpace(req.SessionKey),
		ChatID:              optStr(req.ChatId),
		ThreadKey:           optStr(req.ThreadKey),
		ChatType:            optStr(req.ChatType),
		SubjectKind:         domain.LiveCardSubjectKind(req.SubjectKind),
		ThreadID:            optStr(req.ThreadId),
		TurnID:              optStr(req.TurnId),
		MatterID:            optStr(req.MatterId),
		OriginMessageID:     optStr(req.OriginMessageId),
		CurrentRunID:        optStr(req.CurrentRunId),
		ShowProcess:         req.ShowProcess != nil && *req.ShowProcess,
		Title:               optStr(req.Title),
		NodeID:              optStr(req.NodeId),
		Harness:             optStr(req.Harness),
		Model:               optStr(req.Model),
		WebURL:              optStr(req.WebUrl),
		RenderStateJSON:     optStr(req.RenderStateJson),
		LastRenderedVersion: lastVer,
		StartedAt:           startedAt,
		UpdatedAt:           now,
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toChannelLiveCardDTO(card))
}

func (s *Server) handleUpdateChannelLiveCard(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	cardID := r.PathValue("id")
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		existing, gErr := s.store.Routing().GetChannelLiveCard(r.Context(), scope, cardID)
		if gErr != nil {
			writeJSONError(w, statusForDomainErr(gErr), gErr.Error())
			return
		}
		if strings.TrimSpace(existing.Channel) != cp.SourceTag {
			s.metrics.SecurityDenials.WithLabelValues("channel_live_card_ownership").Inc()
			writeJSONError(w, http.StatusForbidden, "channel bridge token does not own this live card")
			return
		}
	}
	var req openapi.UpdateChannelLiveCardRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now().UTC()
	patch := domain.ChannelLiveCardPatch{
		CurrentRunID:        req.CurrentRunId,
		NodeID:              req.NodeId,
		Harness:             req.Harness,
		Model:               req.Model,
		RenderStateJSON:     req.RenderStateJson,
		LastRenderedVersion: req.LastRenderedVersion,
	}
	if req.Settled != nil && *req.Settled {
		patch.SettledAt = &now
	}
	card, err := s.store.Routing().UpdateChannelLiveCard(r.Context(), scope, r.PathValue("id"), patch, now)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toChannelLiveCardDTO(card))
}

type liveCardReconcileBatch struct {
	mattersByID        map[string]domain.Matter
	turnsByID          map[string]domain.Turn
	runsByMatter       map[string][]domain.Run
	runsByTurn         map[string][]domain.Run
	latestTurnByThread map[string]domain.Turn
	openGatesByMatter  map[string][]domain.Gate
	openGatesByThread  map[string][]domain.Gate
}

func (s *Server) handleReconcileChannelLiveCards(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		channel = cp.SourceTag
	}
	if channel == "" {
		writeJSONError(w, http.StatusBadRequest, "channel query parameter is required")
		return
	}
	cards, err := s.store.Routing().ListActiveChannelLiveCards(r.Context(), scope, channel)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	batch, err := s.loadLiveCardReconcileBatch(r.Context(), scope, cards)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]openapi.ReconciledChannelLiveCardDTO, 0, len(cards))
	for _, card := range cards {
		out = append(out, reconcileSingleLiveCard(card, &batch))
	}
	writeJSON(w, http.StatusOK, openapi.ReconcileChannelLiveCardsResponse{
		Cards: out,
	})
}

func (s *Server) loadLiveCardReconcileBatch(ctx context.Context, scope domain.AuthScope, cards []domain.ChannelLiveCard) (liveCardReconcileBatch, error) {
	batch := liveCardReconcileBatch{
		mattersByID:        make(map[string]domain.Matter),
		turnsByID:          make(map[string]domain.Turn),
		runsByMatter:       make(map[string][]domain.Run),
		runsByTurn:         make(map[string][]domain.Run),
		latestTurnByThread: make(map[string]domain.Turn),
		openGatesByMatter:  make(map[string][]domain.Gate),
		openGatesByThread:  make(map[string][]domain.Gate),
	}
	if len(cards) == 0 {
		return batch, nil
	}

	matterSet := make(map[string]struct{})
	turnSet := make(map[string]struct{})
	threadSet := make(map[string]struct{})
	for _, c := range cards {
		if c.MatterID != "" {
			matterSet[c.MatterID] = struct{}{}
		}
		if c.TurnID != "" {
			turnSet[c.TurnID] = struct{}{}
		}
		if c.ThreadID != "" {
			threadSet[c.ThreadID] = struct{}{}
		}
	}

	matterIDs := mapKeysSlice(matterSet)
	turnIDs := mapKeysSlice(turnSet)

	if len(matterIDs) > 0 {
		ms, err := s.store.Matters().ListMattersByIDs(ctx, scope, matterIDs)
		if err != nil {
			return batch, err
		}
		batch.mattersByID = ms
		for _, m := range ms {
			if m.ThreadID != "" {
				threadSet[m.ThreadID] = struct{}{}
			}
		}
		runs, err := s.store.Runs().ListRunsByMatters(ctx, scope, matterIDs)
		if err != nil {
			return batch, err
		}
		for _, r := range runs {
			batch.runsByMatter[r.MatterID] = append(batch.runsByMatter[r.MatterID], r)
		}
		gates, err := s.store.Gates().ListOpenGatesByMatters(ctx, scope, matterIDs)
		if err != nil {
			return batch, err
		}
		batch.openGatesByMatter = gates
	}

	if len(turnIDs) > 0 {
		ts, err := s.store.Threads().ListTurnsByIDs(ctx, scope, turnIDs)
		if err != nil {
			return batch, err
		}
		batch.turnsByID = ts
		for _, t := range ts {
			if t.ThreadID != "" {
				threadSet[t.ThreadID] = struct{}{}
			}
		}
		runsByTurn, err := s.store.Runs().ListRunsByTurnIDs(ctx, scope, turnIDs)
		if err != nil {
			return batch, err
		}
		batch.runsByTurn = runsByTurn
	}

	threadIDs := mapKeysSlice(threadSet)
	if len(threadIDs) > 0 {
		latest, err := s.store.Threads().ListLatestTurnsByThreads(ctx, scope, threadIDs)
		if err != nil {
			return batch, err
		}
		batch.latestTurnByThread = latest
		gates, err := s.store.Gates().ListOpenGatesByThreads(ctx, scope, threadIDs)
		if err != nil {
			return batch, err
		}
		batch.openGatesByThread = gates
	}
	return batch, nil
}

func mapKeysSlice(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}

func reconcileSingleLiveCard(card domain.ChannelLiveCard, batch *liveCardReconcileBatch) openapi.ReconciledChannelLiveCardDTO {
	res := openapi.ReconciledChannelLiveCardDTO{
		Card:         toChannelLiveCardDTO(card),
		Phase:        openapi.ReconciledChannelLiveCardDTOPhaseRunning,
		CurrentRunId: strPtrIfNonEmpty(card.CurrentRunID),
		NodeId:       strPtrIfNonEmpty(card.NodeID),
		Harness:      strPtrIfNonEmpty(card.Harness),
		Model:        strPtrIfNonEmpty(card.Model),
	}
	switch card.SubjectKind {
	case domain.LiveCardSubjectMatter:
		hydrateMatterLiveCard(card, batch, &res)
	case domain.LiveCardSubjectTurn:
		hydrateTurnLiveCard(card, batch, &res)
	}
	return res
}

func hydrateMatterLiveCard(card domain.ChannelLiveCard, batch *liveCardReconcileBatch, out *openapi.ReconciledChannelLiveCardDTO) {
	matter, ok := batch.mattersByID[card.MatterID]
	if !ok {
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseCanceled
		return
	}
	runs := batch.runsByMatter[matter.ID]
	latestRun, hasActive := pickAuthoritativeRun(runs)
	if latestRun != nil {
		applyRunMetaToReconciled(latestRun, out)
	}
	hasOpenGate := hasOpenGateInBatch(batch, matter.ID, matter.ThreadID, "")

	finalText := ""
	if matter.ThreadID != "" {
		if latestTurn, found := batch.latestTurnByThread[matter.ThreadID]; found {
			finalText = strings.TrimSpace(latestTurn.AssistantText)
		}
	}
	if finalText == "" && latestRun != nil {
		finalText = strings.TrimSpace(latestRun.Summary)
	}
	out.FinalText = strPtrIfNonEmpty(finalText)

	// Strictly trust authoritative Matter FSM state for completion so an active Matter whose last
	// run just succeeded (before OnRunTerminal emits matter.milestone) stays "running" instead of
	// triggering a premature duplicate completion reply (Opus P2-4).
	switch {
	case hasOpenGate:
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseWaitingDecision
	case matter.State == domain.MatterStateDone:
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseCompleted
	case matter.State == domain.MatterStateCanceled:
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseCanceled
	case matter.State == domain.MatterStateVerifying:
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseVerifying
	case matter.State == domain.MatterStateWaitingHuman:
		if latestRun != nil && isFailedRunState(latestRun.State) {
			out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseFailed
		} else {
			out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseWaitingDecision
		}
	case hasActive:
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseRunning
	case latestRun != nil && isFailedRunState(latestRun.State):
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseFailed
	case latestRun != nil && latestRun.State == domain.RunStateCanceled:
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseCanceled
	default:
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseRunning
	}
}

func hydrateTurnLiveCard(card domain.ChannelLiveCard, batch *liveCardReconcileBatch, out *openapi.ReconciledChannelLiveCardDTO) {
	turn, ok := batch.turnsByID[card.TurnID]
	if !ok {
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseCanceled
		return
	}
	runs := batch.runsByTurn[card.TurnID]
	latestRun, hasActive := pickAuthoritativeRun(runs)
	if latestRun != nil {
		applyRunMetaToReconciled(latestRun, out)
	}
	finalText := strings.TrimSpace(turn.AssistantText)
	if finalText == "" && latestRun != nil {
		finalText = strings.TrimSpace(latestRun.Summary)
	}
	out.FinalText = strPtrIfNonEmpty(finalText)
	if out.FinishedAt == nil && turn.CompletedAt != nil {
		ts := turn.CompletedAt.UTC()
		out.FinishedAt = &ts
	}

	runIDForGate := ""
	if latestRun != nil {
		runIDForGate = latestRun.ID
	}
	threadID := turn.ThreadID
	if threadID == "" {
		threadID = card.ThreadID
	}
	hasOpenGate := hasOpenGateInBatch(batch, card.MatterID, threadID, runIDForGate)

	switch {
	case hasActive:
		if latestRun != nil && latestRun.State == domain.RunStateAwaitingApproval {
			out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseWaitingDecision
		} else {
			out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseRunning
		}
	case turn.Status == domain.TurnStatusSucceeded || (latestRun != nil && latestRun.State == domain.RunStateSucceeded):
		if hasOpenGate && finalText == "" {
			out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseWaitingDecision
		} else {
			out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseCompleted
		}
	case turn.Status == domain.TurnStatusCanceled || (latestRun != nil && latestRun.State == domain.RunStateCanceled):
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseCanceled
	case turn.Status == domain.TurnStatusFailed || (latestRun != nil && isFailedRunState(latestRun.State)):
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseFailed
	case hasOpenGate:
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseWaitingDecision
	default:
		out.Phase = openapi.ReconciledChannelLiveCardDTOPhaseRunning
	}
}

func pickAuthoritativeRun(runs []domain.Run) (latest *domain.Run, hasActive bool) {
	var latestAct *domain.Run
	for i := range runs {
		r := &runs[i]
		if domain.IsActiveRunState(r.State) {
			hasActive = true
			if latestAct == nil || !r.CreatedAt.Before(latestAct.CreatedAt) {
				latestAct = r
			}
		}
		if latest == nil || !r.CreatedAt.Before(latest.CreatedAt) {
			latest = r
		}
	}
	if latestAct != nil {
		return latestAct, hasActive
	}
	return latest, hasActive
}

func hasOpenGateInBatch(batch *liveCardReconcileBatch, matterID, threadID, runID string) bool {
	if matterID != "" {
		for _, g := range batch.openGatesByMatter[matterID] {
			if g.State == domain.GateStateOpen && (runID == "" || g.RunID == "" || g.RunID == runID) {
				return true
			}
		}
	}
	if threadID != "" {
		for _, g := range batch.openGatesByThread[threadID] {
			if g.State == domain.GateStateOpen && (runID == "" || g.RunID == "" || g.RunID == runID) {
				return true
			}
		}
	}
	return false
}

func applyRunMetaToReconciled(r *domain.Run, out *openapi.ReconciledChannelLiveCardDTO) {
	if r == nil {
		return
	}
	out.CurrentRunId = strPtrIfNonEmpty(r.ID)
	if r.NodeID != "" {
		out.NodeId = strPtrIfNonEmpty(r.NodeID)
	}
	if r.HarnessInstanceID != "" {
		out.Harness = strPtrIfNonEmpty(r.HarnessInstanceID)
	}
	if r.Model != "" {
		out.Model = strPtrIfNonEmpty(r.Model)
	}
	out.ErrorCode = strPtrIfNonEmpty(r.ErrorCode)
	errMsg := strings.TrimSpace(r.ErrorMessage)
	if strings.HasPrefix(strings.ToLower(errMsg), "warning:") && strings.TrimSpace(r.Summary) != "" {
		errMsg = strings.TrimSpace(r.Summary)
	}
	out.ErrorMessage = strPtrIfNonEmpty(errMsg)
	if r.TokensIn > 0 {
		v := r.TokensIn
		out.TokensIn = &v
	}
	if r.TokensOut > 0 {
		v := r.TokensOut
		out.TokensOut = &v
	}
	if r.CostUSD > 0 {
		v := r.CostUSD
		out.CostUsd = &v
	}
	if r.FinishedAt != nil {
		ts := r.FinishedAt.UTC()
		out.FinishedAt = &ts
	}
}

func isFailedRunState(st domain.RunState) bool {
	return st == domain.RunStateFailedFatal || st == domain.RunStateFailedTransient || st == domain.RunStateFailedQuota
}

func toChannelLiveCardDTO(c domain.ChannelLiveCard) openapi.ChannelLiveCardDTO {
	dto := openapi.ChannelLiveCardDTO{
		Id:                  c.ID,
		Channel:             c.Channel,
		SessionKey:          c.SessionKey,
		ChatId:              strPtrIfNonEmpty(c.ChatID),
		ThreadKey:           strPtrIfNonEmpty(c.ThreadKey),
		ChatType:            strPtrIfNonEmpty(c.ChatType),
		SubjectKind:         openapi.ChannelLiveCardDTOSubjectKind(c.SubjectKind),
		ThreadId:            strPtrIfNonEmpty(c.ThreadID),
		TurnId:              strPtrIfNonEmpty(c.TurnID),
		MatterId:            strPtrIfNonEmpty(c.MatterID),
		OriginMessageId:     strPtrIfNonEmpty(c.OriginMessageID),
		CurrentRunId:        strPtrIfNonEmpty(c.CurrentRunID),
		ShowProcess:         c.ShowProcess,
		Title:               strPtrIfNonEmpty(c.Title),
		NodeId:              strPtrIfNonEmpty(c.NodeID),
		Harness:             strPtrIfNonEmpty(c.Harness),
		Model:               strPtrIfNonEmpty(c.Model),
		WebUrl:              strPtrIfNonEmpty(c.WebURL),
		RenderStateJson:     c.RenderStateJSON,
		LastRenderedVersion: c.LastRenderedVersion,
		StartedAt:           c.StartedAt.UTC(),
		UpdatedAt:           c.UpdatedAt.UTC(),
	}
	if c.SettledAt != nil {
		ts := c.SettledAt.UTC()
		dto.SettledAt = &ts
	}
	return dto
}

func strPtrIfNonEmpty(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	cp := s
	return &cp
}
