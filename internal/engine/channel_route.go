package engine

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	maxChannelRouteCandidates = 8
	channelRouteLookback      = 14 * 24 * time.Hour
	shortFollowUpMaxRunes     = 12
	shortFollowUpIdleWindow   = 15 * time.Minute
	singleTurnIdleArchiveAge  = 24 * time.Hour
	maxCandidateUserExcerpt   = 120
)

type topicRouteKind string

const (
	topicRouteAmbiguous topicRouteKind = "ambiguous"
	topicRouteCandidate topicRouteKind = "candidate"
	topicRouteNewTopic  topicRouteKind = "new_topic"
	topicRouteOneShot   topicRouteKind = "one_shot"
	topicRouteUncertain topicRouteKind = "uncertain"
)

type topicRouteDecision struct {
	Kind      topicRouteKind
	Top1ID    string
	Top1Prob  float64
	Top2ID    string
	Top2Prob  float64
	HighFloor float64
}

func effectiveTriageHighFloor(cfg domain.TriageConfig) float64 {
	highConfFloor := max(triageHighConfidenceThreshold, cfg.EffectiveDisambiguateThreshold())
	// Honor explicit user-configured thresholds within safe [0.40, 0.95] bounds.
	if cfg.DisambiguateThreshold >= 0.40 && cfg.DisambiguateThreshold <= 0.95 {
		highConfFloor = cfg.DisambiguateThreshold
	}
	return highConfFloor
}

// decideTopicRoute is the single pure System-1 classification decision function shared by
// Web Front-Desk triage and IM single-bot multi-thread routing so both surfaces apply identical
// confidence/margin/ambiguity thresholds (0.78 / 0.15 / 0.35).
func decideTopicRoute(clsOut ClassifierOutput, candidates []TriageCandidate, highConfFloor float64) topicRouteDecision {
	top1ID, top1Prob, top2ID, top2Prob := topTwoCandidateProbs(clsOut, candidates)
	dec := topicRouteDecision{
		Top1ID:    top1ID,
		Top1Prob:  top1Prob,
		Top2ID:    top2ID,
		Top2Prob:  top2Prob,
		HighFloor: highConfFloor,
	}
	// High-entropy ambiguity: two active candidates >= 0.35 and either margin < 0.15 or top1 < highFloor.
	if top1ID != "" && top2ID != "" &&
		top1Prob >= triageAmbiguousFloor && top2Prob >= triageAmbiguousFloor &&
		((top1Prob-top2Prob) < triageConfidenceMargin || top1Prob < highConfFloor) {
		dec.Kind = topicRouteAmbiguous
		return dec
	}
	// High-confidence hit on an existing candidate.
	if top1ID != "" && top1Prob >= highConfFloor && (top1Prob-top2Prob) >= triageConfidenceMargin {
		dec.Kind = topicRouteCandidate
		return dec
	}
	// Lightweight / one-shot Q&A: never spawn a brand new persistent topic thread.
	if clsOut.NeedsHeavyTools < triageHeavyToolsThreshold ||
		clsOut.IsOneShotLookup >= triageOneShotThreshold ||
		clsOut.TargetChoice == choiceEphemeral {
		dec.Kind = topicRouteOneShot
		return dec
	}
	// Only create a new topic when the classifier explicitly selected __new_stream__ with heavy work.
	if clsOut.TargetChoice == choiceNewStream {
		dec.Kind = topicRouteNewTopic
		return dec
	}
	dec.Kind = topicRouteUncertain
	return dec
}

func compactUserExcerpt(raw string, maxRunes int) string {
	clean := strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(raw))
	if clean == "" {
		return ""
	}
	// Collapse repeated whitespace cleanly and enforce a strict rune ceiling (including ellipsis).
	clean = strings.Join(strings.Fields(clean), " ")
	runes := []rune(clean)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return clean
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

var shortAckPhrases = map[string]struct{}{
	"继续": {}, "好的": {}, "可以": {}, "行": {}, "好": {}, "收到": {}, "嗯": {}, "是的": {}, "对": {},
	"继续吧": {}, "好的继续": {}, "可以的": {}, "没问题": {}, "就这样": {}, "按这个做": {}, "确认": {},
	"再看看": {}, "算了": {}, "不用了": {}, "谢谢": {}, "ok": {}, "okay": {}, "yes": {}, "yep": {}, "go": {}, "go ahead": {}, "continue": {},
}

func isShortFollowUpOrAck(cleanText string, hasAttachments bool) bool {
	if cleanText == "" {
		return hasAttachments
	}
	if len([]rune(cleanText)) <= shortFollowUpMaxRunes {
		return true
	}
	normalized := strings.ToLower(strings.TrimRight(strings.TrimSpace(cleanText), "。！？.!?,，~～"))
	_, ok := shortAckPhrases[normalized]
	return ok
}

type channelRouteAudit struct {
	Rule           string  `json:"rule"`
	Channel        string  `json:"channel"`
	SessionKey     string  `json:"session_key"`
	ActiveThreadID string  `json:"active_thread_id"`
	ChosenThreadID string  `json:"chosen_thread_id"`
	CreatedNew     bool    `json:"created_new,omitempty"`
	Backend        string  `json:"backend,omitempty"`
	FallbackReason string  `json:"fallback_reason,omitempty"`
	Top1ID         string  `json:"top1_id,omitempty"`
	Top1Prob       float64 `json:"top1_prob,omitempty"`
	Top2ID         string  `json:"top2_id,omitempty"`
	Top2Prob       float64 `json:"top2_prob,omitempty"`
	CandidateCount int     `json:"candidate_count,omitempty"`
	LatencyMS      int64   `json:"latency_ms,omitempty"`
}

func (s *Service) recordChannelRouteDecision(ctx context.Context, scope domain.AuthScope, spaceID string, audit channelRouteAudit) {
	raw, err := json.Marshal(audit)
	if err != nil {
		return
	}
	now := s.now()
	summary := fmt.Sprintf("channel route [%s] -> %s", audit.Rule, audit.ChosenThreadID)
	if audit.Backend != "" {
		summary += " (" + audit.Backend + ")"
	}
	if err := s.store.Events().AppendEvent(ctx, scope, domain.Event{
		ID:          domain.NewID(),
		TenantID:    scope.TenantID,
		SpaceID:     fallbackTitleStr(spaceID, domain.DefaultSpaceID),
		Visibility:  domain.VisibilityPrivate,
		Admission:   domain.EventAdmissionAmbient,
		Source:      "engine.channel_router",
		Kind:        "decision.channel.route",
		ActorUserID: scope.UserID,
		ThreadID:    audit.ChosenThreadID,
		TraceID:     obs.GetCorrelation(ctx).TraceID,
		Summary:     summary,
		PayloadJSON: raw,
		OccurredAt:  now,
	}); err != nil {
		obs.Logger(ctx).Debug("append channel route decision event failed", "rule", audit.Rule, "err", err)
	}
}

type channelCandidatePool struct {
	candidates    []TriageCandidate
	threadsByID   map[string]domain.Thread
	membersByID   map[string]domain.ChannelBindingThread
	activeRuns    map[string][]domain.Run
	defaultThread *domain.Thread
}

// loadChannelRouteCandidates loads up to maxChannelRouteCandidates (8) isolated open candidate
// threads for (tenant, owner, space, channel, session_key, origin_mask_id) within the 14-day window
// using constant batched SQL queries (zero N+1).
func (s *Service) loadChannelRouteCandidates(
	ctx context.Context,
	scope domain.AuthScope,
	channel, sessionKey, spaceID, effectiveMaskID string,
	activeThread domain.Thread,
	now time.Time,
) (channelCandidatePool, error) {
	pool := channelCandidatePool{
		threadsByID: make(map[string]domain.Thread),
		membersByID: make(map[string]domain.ChannelBindingThread),
		activeRuns:  make(map[string][]domain.Run),
	}
	members, err := s.store.Routing().ListChannelBindingThreads(ctx, scope, channel, sessionKey, 32)
	if err != nil {
		return pool, err
	}
	// Ensure activeThread has a membership record (backfills pre-existing bindings lazily).
	hasActiveMember := false
	hasDefaultMember := false
	for _, m := range members {
		pool.membersByID[m.ThreadID] = m
		if m.ThreadID == activeThread.ID {
			hasActiveMember = true
		}
		if m.Role == domain.ChannelBindingThreadDefault {
			hasDefaultMember = true
		}
	}
	if !hasActiveMember {
		role := domain.ChannelBindingThreadCandidate
		if !hasDefaultMember {
			role = domain.ChannelBindingThreadDefault
		}
		seed := domain.ChannelBindingThread{
			TenantID:     scope.TenantID,
			Channel:      channel,
			SessionKey:   sessionKey,
			ThreadID:     activeThread.ID,
			Role:         role,
			LastRoutedAt: activeThread.UpdatedAt,
			CreatedAt:    activeThread.CreatedAt,
		}
		if err := s.store.Routing().UpsertChannelBindingThread(ctx, scope, seed); err == nil {
			members = append([]domain.ChannelBindingThread{seed}, members...)
			pool.membersByID[seed.ThreadID] = seed
		}
	}

	memberIDs := make([]string, 0, len(members))
	for _, m := range members {
		memberIDs = append(memberIDs, m.ThreadID)
	}
	if len(memberIDs) == 0 {
		return pool, nil
	}

	// Batch 1: load open owner-visible threads in this Space.
	openThreads, err := s.store.Threads().ListThreads(ctx, scope, domain.ThreadFilter{
		IDs:     memberIDs,
		SpaceID: spaceID,
		State:   domain.ThreadStateOpen,
		Limit:   len(memberIDs),
	})
	if err != nil {
		return pool, err
	}
	openIDs := make([]string, 0, len(openThreads))
	for _, th := range openThreads {
		openIDs = append(openIDs, th.ID)
	}
	if len(openIDs) == 0 {
		return pool, nil
	}

	// Batch 2: filter out threads whose linked Matter is already terminal (done / canceled).
	mattersByThread, mErr := s.store.Matters().ListMattersByThreads(ctx, scope, openIDs)
	if mErr != nil {
		mattersByThread = nil
	}

	cutoff := now.Add(-channelRouteLookback)
	type eligibleEntry struct {
		th           domain.Thread
		member       domain.ChannelBindingThread
		lastActivity time.Time
	}
	eligible := make([]eligibleEntry, 0, len(openThreads))
	for _, th := range openThreads {
		if m, ok := mattersByThread[th.ID]; ok {
			if m.State == domain.MatterStateDone || m.State == domain.MatterStateCanceled {
				continue
			}
		}
		if strings.TrimSpace(th.OriginMaskID) != effectiveMaskID {
			continue
		}
		mem := pool.membersByID[th.ID]
		pool.threadsByID[th.ID] = th
		if mem.Role == domain.ChannelBindingThreadDefault {
			cp := th
			pool.defaultThread = &cp
		}
		lastAct := th.UpdatedAt
		if mem.LastRoutedAt.After(lastAct) {
			lastAct = mem.LastRoutedAt
		}
		if lastAct.Before(cutoff) && th.ID != activeThread.ID {
			continue
		}
		eligible = append(eligible, eligibleEntry{th: th, member: mem, lastActivity: lastAct})
	}
	slices.SortFunc(eligible, func(a, b eligibleEntry) int {
		if a.lastActivity.After(b.lastActivity) {
			return -1
		}
		if a.lastActivity.Before(b.lastActivity) {
			return 1
		}
		return strings.Compare(a.th.ID, b.th.ID)
	})
	if len(eligible) > maxChannelRouteCandidates {
		eligible = eligible[:maxChannelRouteCandidates]
	}

	candIDs := make([]string, 0, len(eligible)+1)
	candMatterIDs := make([]string, 0, len(eligible))
	hasActiveInBatch := false
	for _, e := range eligible {
		candIDs = append(candIDs, e.th.ID)
		if e.th.ID == activeThread.ID {
			hasActiveInBatch = true
		}
		if m, ok := mattersByThread[e.th.ID]; ok {
			candMatterIDs = append(candMatterIDs, m.ID)
		}
	}
	runQueryIDs := candIDs
	if !hasActiveInBatch && activeThread.ID != "" {
		runQueryIDs = append(slices.Clone(candIDs), activeThread.ID)
	}

	// Batch 3–5: active runs, latest turns (for 120-char excerpt), and open gates in constant queries.
	if activeRuns, rErr := s.store.Runs().ListActiveRunsByThreads(ctx, scope, runQueryIDs); rErr == nil {
		pool.activeRuns = activeRuns
	}
	var latestTurns map[string]domain.Turn
	if len(candIDs) > 0 {
		if lt, tErr := s.store.Threads().ListLatestTurnsByThreads(ctx, scope, candIDs); tErr == nil {
			latestTurns = lt
		}
	}
	var openGatesByMatter map[string][]domain.Gate
	if len(candMatterIDs) > 0 {
		if og, gErr := s.store.Gates().ListOpenGatesByMatters(ctx, scope, candMatterIDs); gErr == nil {
			openGatesByMatter = og
		}
	}

	pool.candidates = make([]TriageCandidate, 0, len(eligible))
	for _, e := range eligible {
		var matterPtr *domain.Matter
		var openGates []domain.Gate
		if m, ok := mattersByThread[e.th.ID]; ok {
			matterPtr = &m
			openGates = openGatesByMatter[m.ID]
		}
		var latestTurnPtr *domain.Turn
		excerpt := ""
		if lt, ok := latestTurns[e.th.ID]; ok {
			latestTurnPtr = &lt
			excerpt = compactUserExcerpt(lt.UserText, maxCandidateUserExcerpt)
		}
		group, status := deriveStreamGroupAndStatus(e.th, matterPtr, openGates, pool.activeRuns[e.th.ID], latestTurnPtr)
		pool.candidates = append(pool.candidates, TriageCandidate{
			ThreadID:        e.th.ID,
			Title:           fallbackTitleStr(e.th.Title, "未命名话题"),
			StatusLine:      status,
			Group:           group,
			LastUserExcerpt: excerpt,
		})
	}
	return pool, nil
}

// resolveExistingBindingRoute executes the deterministic priority stack for an existing open binding:
// 0) slash command -> 1) native topic thread -> 3) group chat no-split -> feature flag check ->
// 4) short follow-up / 15m ack guard -> 5) active-run guard -> 6) single-candidate guard ->
// 7) shared System-1 classifier decision -> 8) fallback to current active thread.
func (s *Service) resolveExistingBindingRoute(
	ctx context.Context,
	scope domain.AuthScope,
	in RouteInboundChannelInput,
	spaceID, effectiveMaskID string,
	binding domain.ChannelBinding,
	activeThread domain.Thread,
) (RouteInboundChannelResult, error) {
	channel := strings.TrimSpace(in.Channel)
	sessionKey := strings.TrimSpace(in.SessionKey)
	cleanText := strings.TrimSpace(in.MessageText)
	now := s.now()

	multiThreadOn := binding.Prefs.MultiThreadEnabled != nil && *binding.Prefs.MultiThreadEnabled
	stay := func(matchedBy, rule, note string, audit channelRouteAudit) (RouteInboundChannelResult, error) {
		audit.Rule = rule
		audit.Channel = channel
		audit.SessionKey = sessionKey
		audit.ActiveThreadID = activeThread.ID
		audit.ChosenThreadID = activeThread.ID
		if multiThreadOn && !in.IsSlashCommand && (cleanText != "" || in.HasAttachments) {
			s.recordChannelRouteDecision(ctx, scope, spaceID, audit)
		}
		res := s.buildRouteResult(ctx, scope, activeThread, binding, matchedBy)
		res.DecisionRule = rule
		res.RoutingNote = note
		return res, nil
	}

	// Rule 0: Slash commands bypass multi-thread routing deterministically.
	if in.IsSlashCommand || strings.HasPrefix(cleanText, "/") {
		matched := "channel_binding"
		if in.ThreadKey != "" {
			matched = "thread_binding"
		}
		res := s.buildRouteResult(ctx, scope, activeThread, binding, matched)
		res.DecisionRule = "slash_command"
		return res, nil
	}

	// Rule 1: Native platform topic threads always stay 1:1 with their thread binding.
	if strings.TrimSpace(in.ThreadKey) != "" {
		return stay("thread_binding", "thread_binding", "", channelRouteAudit{})
	}

	// Rule 3: Group chats never split across semantic threads (members would cross-pollute context).
	if !strings.EqualFold(strings.TrimSpace(in.ChatType), "p2p") {
		return stay("channel_binding", "group_chat", "", channelRouteAudit{})
	}

	// Per-binding gradual rollout feature flag (default false until enabled on binding).
	if !multiThreadOn {
		res := s.buildRouteResult(ctx, scope, activeThread, binding, "channel_binding")
		res.DecisionRule = "feature_disabled"
		return res, nil
	}
	if cleanText == "" && !in.HasAttachments {
		return stay("channel_binding", "empty_message", "", channelRouteAudit{})
	}
	// Pure attachment-only messages never invoke the text classifier regardless of idle window (Opus P2-4).
	if cleanText == "" && in.HasAttachments {
		return stay("channel_binding", "attachment_only_guard", "", channelRouteAudit{})
	}

	// Rule 4: Short follow-up / 15-minute ack guard (0ms, zero classifier call).
	lastActiveAt := activeThread.UpdatedAt
	if binding.UpdatedAt.After(lastActiveAt) {
		lastActiveAt = binding.UpdatedAt
	}
	if isShortFollowUpOrAck(cleanText, in.HasAttachments) && now.Sub(lastActiveAt) <= shortFollowUpIdleWindow {
		return stay("channel_binding", "short_followup_guard", "", channelRouteAudit{})
	}

	pool, err := s.loadChannelRouteCandidates(ctx, scope, channel, sessionKey, spaceID, effectiveMaskID, activeThread, now)
	if err != nil {
		obs.Logger(ctx).Warn("load channel route candidates failed; staying on active thread", "channel", channel, "session_key", sessionKey, "err", err)
		return stay("channel_binding", "candidate_load_fallback", "", channelRouteAudit{FallbackReason: err.Error()})
	}

	// Resolve effective triage mode, forcing local_only for external_safe visitor masks so
	// third-party Jev never receives external visitor content (design §4.4).
	// Fail closed (stay on activeThread without calling Jev) if the configured mask cannot be loaded (Opus P1-2).
	cfg := s.TriageConfig()
	effectiveMode := cfg.EffectiveMode(spaceID)
	if effectiveMode == domain.TriageModeOff {
		return stay("channel_binding", "triage_mode_off", "", channelRouteAudit{})
	}
	if effectiveMaskID != "" {
		mask, mErr := s.store.Masks().GetChannelMask(ctx, scope, effectiveMaskID)
		if mErr != nil {
			obs.Logger(ctx).Warn("resolve channel mask for routing failed; staying on active thread", "mask_id", effectiveMaskID, "err", mErr)
			return stay("channel_binding", "mask_lookup_failed", "", channelRouteAudit{FallbackReason: mErr.Error()})
		}
		if mask.Visibility == domain.VisibilityExternalSafe {
			effectiveMode = domain.TriageModeLocalOnly
		}
	}

	start := time.Now()
	clsOut, fallbackReason := s.runClassifier(ctx, scope, effectiveMode, cfg, cleanText, pool.candidates, 0)
	latencyMS := time.Since(start).Milliseconds()
	highFloor := effectiveTriageHighFloor(cfg)
	dec := decideTopicRoute(clsOut, pool.candidates, highFloor)

	baseAudit := channelRouteAudit{
		Backend:        clsOut.Backend,
		FallbackReason: fallbackReason,
		Top1ID:         dec.Top1ID,
		Top1Prob:       dec.Top1Prob,
		Top2ID:         dec.Top2ID,
		Top2Prob:       dec.Top2Prob,
		CandidateCount: len(pool.candidates),
		LatencyMS:      latencyMS,
	}

	// Rule 8: IM multi-thread routing only trusts genuine model-based classifiers; any heuristic
	// fallback (timeout, error, unconfigured classifier, or external_safe with no local LLM) stays
	// safely on activeThread so keyword heuristics never split or bounce conversations (Opus P1-1).
	if strings.HasPrefix(clsOut.Backend, "heuristic") {
		return stay("channel_binding", "classifier_fallback", "", baseAudit)
	}

	// Rule 5: Active-run guard — only split out of a running thread for a high-confidence new heavy topic.
	if len(pool.activeRuns[activeThread.ID]) > 0 {
		if dec.Kind == topicRouteNewTopic && clsOut.TargetConfidence >= highFloor {
			return s.spawnAndRouteChannelThread(ctx, scope, in, spaceID, effectiveMaskID, binding, activeThread, cleanText, baseAudit, now)
		}
		return stay("channel_binding", "active_run_guard", "", baseAudit)
	}

	otherCandidates := 0
	for _, c := range pool.candidates {
		if c.ThreadID != activeThread.ID {
			otherCandidates++
		}
	}

	// Rule 6 & 7: Apply shared System-1 routing decision.
	switch dec.Kind {
	case topicRouteCandidate:
		target, ok := pool.threadsByID[dec.Top1ID]
		if !ok {
			return stay("channel_binding", "classifier_fallback", "", baseAudit)
		}
		if target.ID == activeThread.ID {
			rule := "classifier_matched"
			if otherCandidates == 0 {
				rule = "single_candidate"
			}
			s.touchBindingThreadBestEffort(ctx, scope, channel, sessionKey, target.ID, pool.membersByID[target.ID], now)
			return stay("channel_binding", rule, "", baseAudit)
		}
		return s.switchBindingThread(ctx, scope, binding, activeThread, target, pool.membersByID[target.ID], "multi_thread_match", "classifier_matched", baseAudit, now)

	case topicRouteNewTopic:
		return s.spawnAndRouteChannelThread(ctx, scope, in, spaceID, effectiveMaskID, binding, activeThread, cleanText, baseAudit, now)

	case topicRouteOneShot:
		// One-shot Q&A never creates a new thread; route to the binding's canonical default thread.
		if pool.defaultThread != nil && pool.defaultThread.ID != activeThread.ID {
			return s.switchBindingThread(ctx, scope, binding, activeThread, *pool.defaultThread, pool.membersByID[pool.defaultThread.ID], "multi_thread_default", "classifier_one_shot_default", baseAudit, now)
		}
		rule := "classifier_one_shot_default"
		if otherCandidates == 0 {
			rule = "single_candidate"
		}
		s.touchBindingThreadBestEffort(ctx, scope, channel, sessionKey, activeThread.ID, pool.membersByID[activeThread.ID], now)
		return stay("channel_binding", rule, "", baseAudit)

	case topicRouteAmbiguous:
		// Never interrupt IM chat with a disambiguation card; stay on activeThread and attach a 1-line hint.
		title := fallbackTitleStr(activeThread.Title, "当前话题")
		note := fmt.Sprintf("已归入《%s》，如不对请引用对应消息回复或发 `/new`", title)
		return stay("channel_binding", "classifier_ambiguous_stay", note, baseAudit)

	case topicRouteUncertain:
		rule := "classifier_uncertain_stay"
		if otherCandidates == 0 {
			rule = "single_candidate"
		}
		return stay("channel_binding", rule, "", baseAudit)

	default:
		return stay("channel_binding", "classifier_uncertain_stay", "", baseAudit)
	}
}

func (s *Service) touchBindingThreadBestEffort(ctx context.Context, scope domain.AuthScope, channel, sessionKey, threadID string, existing domain.ChannelBindingThread, now time.Time) {
	role := existing.Role
	if role == "" {
		role = domain.ChannelBindingThreadCandidate
	}
	if err := s.store.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
		Channel:      channel,
		SessionKey:   sessionKey,
		ThreadID:     threadID,
		Role:         role,
		AutoCreated:  existing.AutoCreated,
		LastRoutedAt: now,
		CreatedAt:    existing.CreatedAt,
	}); err != nil {
		obs.Logger(ctx).Debug("touch channel_binding_thread failed", "thread_id", threadID, "err", err)
	}
}

func (s *Service) switchBindingThread(
	ctx context.Context,
	scope domain.AuthScope,
	binding domain.ChannelBinding,
	prevActive, target domain.Thread,
	member domain.ChannelBindingThread,
	matchedBy, rule string,
	audit channelRouteAudit,
	now time.Time,
) (RouteInboundChannelResult, error) {
	binding.ActiveThreadID = target.ID
	binding.UpdatedAt = now
	if err := s.store.Routing().UpsertChannelBinding(ctx, scope, binding); err != nil {
		return RouteInboundChannelResult{}, fmt.Errorf("engine.route.switch_binding: %w", err)
	}
	s.touchBindingThreadBestEffort(ctx, scope, binding.Channel, binding.SessionKey, target.ID, member, now)
	audit.Rule = rule
	audit.Channel = binding.Channel
	audit.SessionKey = binding.SessionKey
	audit.ActiveThreadID = prevActive.ID
	audit.ChosenThreadID = target.ID
	s.recordChannelRouteDecision(ctx, scope, target.SpaceID, audit)
	res := s.buildRouteResult(ctx, scope, target, binding, matchedBy)
	res.DecisionRule = rule
	return res, nil
}

func (s *Service) spawnAndRouteChannelThread(
	ctx context.Context,
	scope domain.AuthScope,
	in RouteInboundChannelInput,
	spaceID, effectiveMaskID string,
	binding domain.ChannelBinding,
	prevActive domain.Thread,
	cleanText string,
	audit channelRouteAudit,
	now time.Time,
) (RouteInboundChannelResult, error) {
	created, err := s.CreateThread(ctx, scope, CreateThreadInput{
		SpaceID:       spaceID,
		Title:         deriveConciseTitle(cleanText),
		TitleLocked:   false,
		TitleUnlocked: true,
		OriginMaskID:  effectiveMaskID,
		SourceChannel: strings.TrimSpace(in.Channel),
		SourceActor:   in.SourceActor,
	})
	if err != nil {
		return RouteInboundChannelResult{}, fmt.Errorf("engine.route.spawn_thread: %w", err)
	}
	binding.ActiveThreadID = created.ID
	binding.UpdatedAt = now
	if err := s.store.Routing().UpsertChannelBinding(ctx, scope, binding); err != nil {
		return RouteInboundChannelResult{}, fmt.Errorf("engine.route.spawn_upsert_binding: %w", err)
	}
	if err := s.store.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
		Channel:      binding.Channel,
		SessionKey:   binding.SessionKey,
		ThreadID:     created.ID,
		Role:         domain.ChannelBindingThreadCandidate,
		AutoCreated:  true,
		LastRoutedAt: now,
		CreatedAt:    now,
	}); err != nil {
		obs.Logger(ctx).Warn("upsert spawned channel_binding_thread failed", "thread_id", created.ID, "err", err)
	}
	s.scheduleAsyncTitleSummary(scope, created.ID, cleanText)
	audit.Rule = "classifier_new_topic"
	audit.Channel = binding.Channel
	audit.SessionKey = binding.SessionKey
	audit.ActiveThreadID = prevActive.ID
	audit.ChosenThreadID = created.ID
	audit.CreatedNew = true
	s.recordChannelRouteDecision(ctx, scope, spaceID, audit)
	res := s.buildRouteResult(ctx, scope, created, binding, "multi_thread_new")
	res.DecisionRule = "classifier_new_topic"
	res.CreatedNewThread = true
	return res, nil
}

// ChannelBindingThreadSummary presents one open thread participating in an IM chat for `/threads`.
type ChannelBindingThreadSummary struct {
	ThreadID     string                          `json:"thread_id"`
	Role         domain.ChannelBindingThreadRole `json:"role"`
	Title        string                          `json:"title"`
	StatusLine   string                          `json:"status_line"`
	LastRoutedAt time.Time                       `json:"last_routed_at"`
	Active       bool                            `json:"active"`
}

// ListChannelBindingThreadSummaries returns the open threads belonging to (channel, sessionKey)
// along with whether multi-thread routing is currently enabled on that binding.
func (s *Service) ListChannelBindingThreadSummaries(
	ctx context.Context,
	scope domain.AuthScope,
	channel, sessionKey string,
) ([]ChannelBindingThreadSummary, bool, error) {
	channel = strings.TrimSpace(channel)
	sessionKey = strings.TrimSpace(sessionKey)
	if channel == "" || sessionKey == "" {
		return nil, false, fmt.Errorf("channel and session_key required: %w", domain.ErrInvalidInput)
	}
	binding, hasBinding, err := s.store.Routing().GetChannelBinding(ctx, scope, channel, sessionKey)
	if err != nil {
		return nil, false, err
	}
	enabled := hasBinding && binding.Prefs.MultiThreadEnabled != nil && *binding.Prefs.MultiThreadEnabled
	members, err := s.store.Routing().ListChannelBindingThreads(ctx, scope, channel, sessionKey, 32)
	if err != nil {
		return nil, enabled, err
	}
	if len(members) == 0 && hasBinding && binding.ActiveThreadID != "" {
		members = []domain.ChannelBindingThread{{
			Channel:      channel,
			SessionKey:   sessionKey,
			ThreadID:     binding.ActiveThreadID,
			Role:         domain.ChannelBindingThreadDefault,
			LastRoutedAt: binding.UpdatedAt,
		}}
	}
	if len(members) == 0 {
		return nil, enabled, nil
	}
	ids := make([]string, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.ThreadID)
	}
	threads, err := s.store.Threads().ListThreads(ctx, scope, domain.ThreadFilter{
		IDs:   ids,
		State: domain.ThreadStateOpen,
		Limit: len(ids),
	})
	if err != nil {
		return nil, enabled, err
	}
	openIDs := make([]string, 0, len(threads))
	for _, th := range threads {
		openIDs = append(openIDs, th.ID)
	}
	mattersByThread, mErr := s.store.Matters().ListMattersByThreads(ctx, scope, openIDs)
	if mErr != nil {
		mattersByThread = nil
	}
	byID := make(map[string]domain.Thread, len(threads))
	for _, th := range threads {
		if m, ok := mattersByThread[th.ID]; ok && (m.State == domain.MatterStateDone || m.State == domain.MatterStateCanceled) {
			continue
		}
		byID[th.ID] = th
	}
	out := make([]ChannelBindingThreadSummary, 0, len(members))
	for _, m := range members {
		th, ok := byID[m.ThreadID]
		if !ok {
			continue
		}
		out = append(out, ChannelBindingThreadSummary{
			ThreadID:     th.ID,
			Role:         m.Role,
			Title:        fallbackTitleStr(th.Title, "未命名话题"),
			StatusLine:   strings.TrimSpace(th.StatusLine),
			LastRoutedAt: m.LastRoutedAt,
			Active:       hasBinding && binding.ActiveThreadID == th.ID,
		})
	}
	return out, enabled, nil
}

// ArchiveIdleSingleTurnChannelThreads archives open single-turn candidate IM threads that have
// been idle for over 24 hours without triggering Brain sedimentation (W6.B1 anti-clutter rule).
func (s *Service) ArchiveIdleSingleTurnChannelThreads(ctx context.Context, scope domain.AuthScope, now time.Time) (int, error) {
	if now.IsZero() {
		now = s.now()
	}
	cutoff := now.Add(-singleTurnIdleArchiveAge)
	ids, err := s.store.Routing().ListSingleTurnIdleChannelCandidates(ctx, scope, cutoff, 50)
	if err != nil {
		return 0, err
	}
	archived := 0
	archivedState := domain.ThreadStateArchived
	for _, id := range ids {
		if _, uErr := s.UpdateThread(ctx, scope, id, UpdateThreadInput{
			State:            &archivedState,
			SkipAutoSediment: true,
		}); uErr != nil {
			obs.Logger(ctx).Debug("auto-archive idle single-turn channel candidate failed", "thread_id", id, "err", uErr)
			continue
		}
		archived++
	}
	return archived, nil
}
