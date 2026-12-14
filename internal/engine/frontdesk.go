package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	triageHighConfidenceThreshold = 0.78
	triageConfidenceMargin        = 0.15
	triageAmbiguousFloor          = 0.35
	triageStatusInquiryThreshold  = 0.65
	triageMultiIntentThreshold    = 0.72
	triageHeavyToolsThreshold     = 0.45
	triageOneShotThreshold        = 0.65
	triageCrystallizeThreshold    = 0.75
	maxTriageCandidates           = 12
)

// SendFrontDeskInput carries an unanchored (or explicit @topic-targeted) Front-Desk prompt.
type SendFrontDeskInput struct {
	namedMatter       string // parsed only from explicit Web requests
	SpaceID           string
	Prompt            string
	Attachments       []domain.InputAttachment
	ViewedTurnID      string // Read-only reference, not a dispatch destination.
	TargetThreadID    string // Layer 0: explicit @topic target (0ms, bypasses System-1 classifier)
	HarnessInstanceID string
	Model             string
	ReasoningEffort   string
	Workdir           string
	RepoDir           string
	ProjectID         string
	RepoIDs           []string
	RepoAccessMode    domain.RepoAccessMode
	ReadOnly          bool
	ExplicitNodeID    string
	PreferredNodeID   string
	SourceChannel     string
	SourceActor       string
	SourceMessageID   string
	Origin            string
}

// FrontDeskStreamRef identifies a spawned or routed Stream referenced by a Front-Desk reply.
type FrontDeskStreamRef struct {
	ThreadID   string `json:"thread_id"`
	Title      string `json:"title"`
	StatusLine string `json:"status_line"`
	Group      string `json:"group"`
}

// FrontDeskResult summarizes the immediate, non-blocking outcome of a Front-Desk message.
type FrontDeskResult struct {
	Lane           domain.TriageLane               `json:"lane"`
	MainThreadID   string                          `json:"main_thread_id"`
	Turn           *domain.Turn                    `json:"turn,omitempty"`
	Run            *domain.Run                     `json:"run,omitempty"`
	Queued         bool                            `json:"queued,omitempty"`
	QueuedCount    int                             `json:"queued_count,omitempty"`
	ReplyText      string                          `json:"reply_text,omitempty"`
	RoutedStream   *FrontDeskStreamRef             `json:"routed_stream,omitempty"`
	SpawnedStreams []FrontDeskStreamRef            `json:"spawned_streams,omitempty"`
	Disambiguation *domain.FrontDeskDisambiguation `json:"disambiguation,omitempty"`
	Trace          *domain.TriageTrace             `json:"trace,omitempty"`
}

// TriageBackendTestResult reports live connectivity of the Jev and local small-model backends.
type TriageBackendTestResult struct {
	JevConfigured   bool   `json:"jev_configured"`
	JevOK           bool   `json:"jev_ok"`
	JevLatencyMS    int64  `json:"jev_latency_ms"`
	JevDetail       string `json:"jev_detail"`
	LocalConfigured bool   `json:"local_configured"`
	LocalOK         bool   `json:"local_ok"`
	LocalLatencyMS  int64  `json:"local_latency_ms"`
	LocalDetail     string `json:"local_detail"`
}

// SetSecretStore attaches the Hub's Vault SecretStore so Front-Desk triage resolves API keys on demand.
func (s *Service) SetSecretStore(ss domain.SecretStore) {
	s.triageMu.Lock()
	s.secretStore = ss
	s.triageMu.Unlock()
}

// SetTriageConfig updates live Front-Desk System-1 & local small-model settings without restart.
func (s *Service) SetTriageConfig(cfg domain.TriageConfig) {
	s.triageMu.Lock()
	s.triageCfg = cfg
	s.triageMu.Unlock()
}

// TriageConfig returns the current non-secret Front-Desk triage configuration.
func (s *Service) TriageConfig() domain.TriageConfig {
	s.triageMu.RLock()
	defer s.triageMu.RUnlock()
	cp := s.triageCfg
	if len(s.triageCfg.SpaceModes) > 0 {
		cp.SpaceModes = make(map[string]domain.TriageMode, len(s.triageCfg.SpaceModes))
		maps.Copy(cp.SpaceModes, s.triageCfg.SpaceModes)
	}
	if len(s.triageCfg.Rules) > 0 {
		cp.Rules = append([]domain.TriageRule(nil), s.triageCfg.Rules...)
	}
	if s.triageCfg.AutoCrystallizeTurns != nil {
		v := *s.triageCfg.AutoCrystallizeTurns
		cp.AutoCrystallizeTurns = &v
	}
	return cp
}

// SetTriageTestHooks injects deterministic classifier/generator doubles in unit tests.
func (s *Service) SetTriageTestHooks(cls TopicClassifier, gen TriageTextGenerator) {
	s.triageMu.Lock()
	s.triageClassifier = cls
	s.triageGenerator = gen
	s.triageMu.Unlock()
}

// TriageSecretStatus reports whether JEV_API_KEY and LOCAL_LLM_API_KEY exist in Vault (never returns plaintext).
func (s *Service) TriageSecretStatus(ctx context.Context, scope domain.AuthScope) (jevSet, localSet bool) {
	s.triageMu.RLock()
	ss := s.secretStore
	s.triageMu.RUnlock()
	if ss == nil {
		return false, false
	}
	list, err := ss.ListSecrets(ctx, scope, TriageSecretSpace)
	if err != nil {
		return false, false
	}
	for _, meta := range list {
		switch meta.Name {
		case SecretNameJevAPIKey:
			jevSet = true
		case SecretNameLocalLLMAPIKey:
			localSet = true
		}
	}
	return jevSet, localSet
}

// Natural language may further restrict access. It never grants writes
// or overrides a read-only workspace, routing rule or explicit user choice.
var readOnlyRequest = regexp.MustCompile(`(?i)(?:^|[，。！；,;!])\s*(?:(?:你好|请|麻烦|你|帮我|先|仅|用|以)\s*)*(?:只读|(?:please\s+)?read[ -]?only\b)`)

// SendFrontDeskMessage executes Layer 0 hard rules (0ms @topic routing) followed by calibrated
// Layer 1 System-1 five-lane triage so the Front-Desk stays non-blocking while avoiding both
// single-chat soup and "everything becomes a ticket".
func (s *Service) SendFrontDeskMessage(ctx context.Context, scope domain.AuthScope, in SendFrontDeskInput) (FrontDeskResult, error) {
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" && len(in.Attachments) == 0 {
		return FrontDeskResult{}, fmt.Errorf("prompt or attachments required: %w", domain.ErrInvalidInput)
	}
	spaceID := strings.TrimSpace(in.SpaceID)
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	mainThread, err := s.EnsureMainThread(ctx, scope, spaceID)
	if err != nil {
		return FrontDeskResult{}, err
	}
	if len(in.Attachments) > 0 {
		resolvedAtts, aErr := s.resolveInputAttachments(ctx, s.store, scope, spaceID, in.Attachments)
		if aErr != nil {
			return FrontDeskResult{}, aErr
		}
		in.Attachments = resolvedAtts
		if prompt == "" && allAttachmentsUntranscribedAudio(in.Attachments) {
			now := s.now()
			msg := "已收到语音，但尚未完成转写。请点击语音消息上的「重试转写」，或补充文字后继续。"
			meta := domain.TurnTriageMeta{Lane: domain.TriageLaneDirectAnswer}
			turn, tErr := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, msg, meta, now)
			if tErr != nil {
				return FrontDeskResult{}, tErr
			}
			s.attachReceiptTurnAttachments(ctx, scope, &turn, in.Attachments, now)
			return FrontDeskResult{
				Lane:         domain.TriageLaneDirectAnswer,
				MainThreadID: mainThread.ID,
				Turn:         &turn,
				ReplyText:    msg,
			}, nil
		}
	}
	// Honor explicit read-only requests before every route, including direct
	// replies and newly discovered repositories. This can only narrow access.
	if in.ReadOnly || in.RepoAccessMode == domain.RepoAccessReadOnly || readOnlyRequest.MatchString(prompt) {
		in.ReadOnly = true
		in.RepoAccessMode = domain.RepoAccessReadOnly
	}
	triagePrompt := s.buildFrontDeskTriagePrompt(ctx, scope, prompt, in.Attachments)
	if triagePrompt == "" {
		triagePrompt = domain.DefaultPromptForAttachments(in.Attachments)
	}

	// Layer 0 (0ms): Explicit @topic routing bypasses all classifiers deterministically.
	if targetID := strings.TrimSpace(in.TargetThreadID); targetID != "" && targetID != mainThread.ID {
		res, rErr := s.routeExplicitTarget(ctx, scope, mainThread, targetID, in, prompt)
		if rErr == nil {
			s.attachReceiptTurnAttachments(ctx, scope, res.Turn, in.Attachments, s.now())
		}
		return res, rErr
	}

	cfg := s.TriageConfig()
	mode := cfg.EffectiveMode(spaceID)

	// Layer 0b (0ms): User-editable hard rules evaluated in order before any System-1 model.
	if handled, res, ruleErr := s.applyCustomTriageRules(ctx, scope, &mainThread, &spaceID, &in, &mode, cfg, prompt); ruleErr != nil {
		return FrontDeskResult{}, ruleErr
	} else if handled {
		return res, nil
	}

	if mode == domain.TriageModeOff {
		res, sendErr := s.SendThreadTurn(ctx, scope, mainThread.ID, s.toThreadTurnInput(in, prompt))
		if sendErr != nil {
			return FrontDeskResult{}, sendErr
		}
		return FrontDeskResult{
			Lane:         domain.TriageLaneOneShotLookup,
			MainThreadID: mainThread.ID,
			Turn:         res.Turn,
			Run:          res.Run,
			Queued:       res.Queued,
			QueuedCount:  res.QueuedCount,
		}, nil
	}

	// A named task is already disambiguated. Preserve explicit @ routing,
	// user-defined rules and triage-off mode before taking this path.
	if in.Origin == "web" && in.SourceChannel == "web" {
		if title, body := namedMatterRequest(prompt); title != "" {
			in.namedMatter = title
			// Never infer write access from the task prefix. Without an explicit
			// writable mount, keep this shortcut as restricted as an inline lookup.
			if in.ReadOnly || in.RepoAccessMode != domain.RepoAccessReadWrite || strings.Contains(body, "只读") || readOnlyRequest.MatchString(body) {
				in.ReadOnly = true
				in.RepoAccessMode = domain.RepoAccessReadOnly
			}
			trace := &domain.TriageTrace{Layer: "Layer 0 · 指定独立事项", Backend: "explicit", Decision: "SPAWN_NAMED_MATTER"}
			res, err := s.spawnSingleStream(ctx, scope, mainThread, in, prompt, trace)
			if err == nil {
				s.attachReceiptTurnAttachments(ctx, scope, res.Turn, in.Attachments, s.now())
			}
			return res, err
		}
	}

	goalAllowed := goalWebTurn(scope, mainThread, domain.Turn{ThreadID: mainThread.ID, SourceChannel: in.SourceChannel, Origin: in.Origin, SourceActor: in.SourceActor, Attachments: in.Attachments})
	if goalAllowed {
		if res, handled, err := s.viewedProgress(ctx, scope, mainThread, in, prompt); handled || err != nil {
			return res, err
		}
		if in.TargetThreadID == "" && in.ProjectID == "" && len(in.RepoIDs) == 0 && in.Workdir == "" && in.RepoDir == "" && in.ExplicitNodeID == "" && in.PreferredNodeID == "" && in.HarnessInstanceID == "" && in.Model == "" && queueQuestion(prompt) {
			return s.answerWorkload(ctx, scope, mainThread, prompt)
		}
		if answer, refs, lookupErr := s.goalAnswer(ctx, scope, mainThread, prompt); lookupErr != nil {
			return FrontDeskResult{}, lookupErr
		} else if answer != "" {
			meta := domain.TurnTriageMeta{GoalRefs: refs, Lane: domain.TriageLaneDirectAnswer}
			turn, saveErr := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, answer, meta, s.now())
			return FrontDeskResult{MainThreadID: mainThread.ID, Lane: meta.Lane, Turn: &turn, ReplyText: answer}, saveErr
		}
	}
	candidates, allActive, err := s.loadActiveStreamCandidates(ctx, scope, spaceID, mainThread.ID)
	if err != nil {
		return FrontDeskResult{}, err
	}
	recentEphemeral := s.recentConsecutiveDirectTurns(ctx, scope, mainThread.ID)

	var anchor *goalAnchor
	if goalAllowed && in.RepoDir == "" && in.Workdir == "" && in.ProjectID == "" && len(in.RepoIDs) == 0 {
		anchor, err = s.recentGoal(ctx, scope, mainThread)
		if err != nil {
			return FrontDeskResult{}, err
		}
	}
	choices := candidates
	if anchor != nil {
		choices = append(slices.Clone(candidates), TriageCandidate{ThreadID: goalChoice, Title: "Resume only the previously discussed goal’s existing next step, without changing scope. Exclude new tasks, questions and modifications.", Group: "continuation"})
	}
	start := time.Now()
	clsOut, fallbackReason := s.runClassifier(ctx, scope, mode, cfg, triagePrompt, choices, len(recentEphemeral))
	if anchor != nil && (clsOut.TargetChoice == goalChoice || clsOut.CandidateProbs[goalChoice] >= triageAmbiguousFloor || (strings.HasPrefix(clsOut.Backend, "heuristic") && clsOut.TargetChoice == choiceEphemeral && len(clsOut.CandidateProbs) == 0 && clsOut.IsStatusInquiry == 0 && clsOut.IsOneShotLookup == 0 && clsOut.NeedsHeavyTools > 0)) {
		return s.continueGoal(ctx, scope, mainThread, in, prompt, *anchor, clsOut)
	}
	latencyMS := time.Since(start).Milliseconds()

	gen := s.resolveTextGenerator(ctx, scope, cfg)
	top1ID, top1Prob, top2ID, top2Prob := topTwoCandidateProbs(clsOut, candidates)
	highConfFloor := max(triageHighConfidenceThreshold, cfg.EffectiveDisambiguateThreshold())
	// When user sets a lower threshold (e.g. 0.55) or higher threshold (e.g. 0.80), honor it directly.
	if cfg.DisambiguateThreshold >= 0.40 && cfg.DisambiguateThreshold <= 0.95 {
		highConfFloor = cfg.DisambiguateThreshold
	}

	// Lane 4b (High-Entropy Ambiguity): never guess when two active streams are close or below configured confidence floor.
	if top1ID != "" && top2ID != "" &&
		top1Prob >= triageAmbiguousFloor && top2Prob >= triageAmbiguousFloor &&
		((top1Prob-top2Prob) < triageConfidenceMargin || top1Prob < highConfFloor) {
		trace := buildTriageTrace("Layer 1 · 高熵拦截", clsOut, latencyMS, "AMBIGUOUS_ASK_USER", candidates, fallbackReason)
		res, rErr := s.openFrontDeskDisambiguation(ctx, scope, mainThread, prompt, top1ID, top1Prob, top2ID, top2Prob, candidates, trace)
		if rErr == nil && len(in.Attachments) > 0 {
			now := s.now()
			s.attachReceiptTurnAttachments(ctx, scope, res.Turn, in.Attachments, now)
			if res.Disambiguation != nil {
				res.Disambiguation.Attachments = in.Attachments
				if bErr := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
					return bindAttachmentsTx(txCtx, tx, scope, "disambiguation", res.Disambiguation.ID, in.Attachments, now)
				}); bErr != nil {
					obs.Logger(ctx).Warn("bind disambiguation attachments failed", "id", res.Disambiguation.ID, "err", bErr)
				}
			}
		}
		return res, rErr
	}

	// High-confidence hit on an existing active stream.
	if top1ID != "" && top1Prob >= highConfFloor && (top1Prob-top2Prob) >= triageConfidenceMargin {
		if clsOut.IsStatusInquiry >= triageStatusInquiryThreshold {
			// Lane 2 (Read Status): answer from snapshot without disturbing or waking the worker.
			trace := buildTriageTrace("Layer 1 · 只读快照", clsOut, latencyMS, "READ_STREAM_STATUS", candidates, fallbackReason)
			return s.answerStreamStatusReadOnly(ctx, scope, mainThread, top1ID, prompt, gen, trace)
		}
		// Lane 4a (Route Stream): deliver to matched stream and record 1-line receipt in Front-Desk.
		trace := buildTriageTrace("Layer 1 · 自动归并", clsOut, latencyMS, "ROUTE_EXISTING_STREAM", candidates, fallbackReason)
		res, rErr := s.routeMatchedStream(ctx, scope, mainThread, top1ID, in, prompt, trace)
		if rErr == nil {
			s.attachReceiptTurnAttachments(ctx, scope, res.Turn, in.Attachments, s.now())
		}
		return res, rErr
	}

	// Lane 5 (Multi-Intent Concurrent Split): split composite request into 2-3 concurrent streams.
	if clsOut.IsMultiIntent >= triageMultiIntentThreshold && clsOut.NeedsHeavyTools >= triageHeavyToolsThreshold {
		trace := buildTriageTrace("Layer 1 · 并发拆流", clsOut, latencyMS, "SPLIT_CONCURRENT_STREAMS", candidates, fallbackReason)
		res, rErr := s.spawnMultiIntentStreams(ctx, scope, mainThread, in, prompt, gen, trace)
		if rErr == nil {
			s.attachReceiptTurnAttachments(ctx, scope, res.Turn, in.Attachments, s.now())
		}
		return res, rErr
	}

	// Lane 1 (Lightweight Direct Answer) or Auto-Crystallize after configured focused turns.
	// Guard against blind answers: when unseen non-transcribed attachments are present, try multimodal
	// vision on 1..4 bounded raster images; otherwise escalate cleanly to an execution node.
	if clsOut.NeedsHeavyTools < triageHeavyToolsThreshold {
		if len(in.Attachments) > 0 && !allAttachmentsTranscribedAudio(in.Attachments) {
			if reply, ok := s.tryAnswerQuickWithVision(ctx, scope, spaceID, cfg, prompt, in.Attachments); ok {
				now := s.now()
				trace := buildTriageTrace("Layer 1 · 总台看图直答", clsOut, latencyMS, "DIRECT_ANSWER_VISION", candidates, fallbackReason)
				meta := domain.TurnTriageMeta{Lane: domain.TriageLaneDirectAnswer, Trace: trace}
				turn, tErr := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, reply, meta, now)
				if tErr != nil {
					return FrontDeskResult{}, tErr
				}
				s.attachReceiptTurnAttachments(ctx, scope, &turn, in.Attachments, now)
				return FrontDeskResult{
					Lane:         domain.TriageLaneDirectAnswer,
					MainThreadID: mainThread.ID,
					Turn:         &turn,
					ReplyText:    reply,
					Trace:        trace,
				}, nil
			}
			trace := buildTriageTrace("Layer 1 · 附件转交执行节点", clsOut, latencyMS, "ONE_SHOT_LOOKUP_MEDIA", candidates, fallbackReason)
			return s.dispatchOneShotLookup(ctx, scope, mainThread, in, prompt, trace)
		}
		crystallizeTurns := cfg.EffectiveAutoCrystallizeTurns()
		if crystallizeTurns > 0 && len(recentEphemeral) >= crystallizeTurns-1 && clsOut.ShouldCrystallize >= triageCrystallizeThreshold {
			trace := buildTriageTrace("Layer 1 · 自然结晶", clsOut, latencyMS, "CRYSTALLIZE_TO_STREAM", candidates, fallbackReason)
			res, rErr := s.crystallizeFrontDeskTurns(ctx, scope, mainThread, recentEphemeral, in, prompt, gen, trace)
			if rErr == nil {
				s.attachReceiptTurnAttachments(ctx, scope, res.Turn, in.Attachments, s.now())
			}
			return res, rErr
		}
		trace := buildTriageTrace("Layer 1 · 总台直答", clsOut, latencyMS, "DIRECT_ANSWER", candidates, fallbackReason)
		res, rErr := s.answerFrontDeskDirectly(ctx, scope, mainThread, in, allActive, triagePrompt, gen, trace)
		if rErr == nil {
			s.attachReceiptTurnAttachments(ctx, scope, res.Turn, in.Attachments, s.now())
		}
		return res, rErr
	}

	// Lane 3 (One-Shot Read-Only Lookup): runs inline on Front-Desk without cluttering sidebar.
	if clsOut.IsOneShotLookup >= triageOneShotThreshold {
		trace := buildTriageTrace("Layer 1 · 一次性查证", clsOut, latencyMS, "ONE_SHOT_LOOKUP", candidates, fallbackReason)
		return s.dispatchOneShotLookup(ctx, scope, mainThread, in, prompt, trace)
	}

	// Guard against stray single-keyword IME fragments opening empty background streams.
	if len(in.Attachments) == 0 && isAmbiguousShortFragment(prompt) && clsOut.NeedsHeavyTools < 0.75 {
		trace := buildTriageTrace("Layer 1 · 总台直答（短词澄清）", clsOut, latencyMS, "DIRECT_ANSWER", candidates, fallbackReason)
		return s.answerFrontDeskDirectly(ctx, scope, mainThread, in, allActive, prompt, gen, trace)
	}

	// Lane 5 (Single Heavy Task): spawn a dedicated concurrent Living Stream immediately.
	trace := buildTriageTrace("Layer 1 · 新开并发泳道", clsOut, latencyMS, "SPAWN_STREAM", candidates, fallbackReason)
	res, rErr := s.spawnSingleStream(ctx, scope, mainThread, in, prompt, trace)
	if rErr == nil {
		s.attachReceiptTurnAttachments(ctx, scope, res.Turn, in.Attachments, s.now())
	}
	return res, rErr
}

// ResolveFrontDeskDisambiguation resolves a pending high-entropy disambiguation prompt idempotently.
func (s *Service) ResolveFrontDeskDisambiguation(ctx context.Context, scope domain.AuthScope, disambigID, chosenThreadID string) (FrontDeskResult, error) {
	disambig, err := s.store.Threads().GetDisambiguation(ctx, scope, disambigID)
	if err != nil {
		return FrontDeskResult{}, err
	}
	if disambig.Status != domain.DisambiguationStatusOpen {
		return FrontDeskResult{}, fmt.Errorf("disambiguation %s already %s: %w", disambigID, disambig.Status, domain.ErrConflict)
	}
	mainThread, err := s.store.Threads().GetThread(ctx, scope, disambig.MainThreadID)
	if err != nil {
		return FrontDeskResult{}, err
	}

	now := s.now()
	if err := s.checkTurnBudget(ctx, scope, nil, s.now()); err != nil {
		return FrontDeskResult{}, err
	}
	var targetThread domain.Thread
	var lane domain.TriageLane
	var anchorIn SendFrontDeskInput
	if chosenThreadID == "__new__" {
		s.autoAnchorPromptTopology(ctx, scope, mainThread.SpaceID, disambig.OriginalPrompt, &anchorIn)
		created, cErr := s.CreateThread(ctx, scope, CreateThreadInput{
			SpaceID:       mainThread.SpaceID,
			ProjectID:     anchorIn.ProjectID,
			RepoIDs:       anchorIn.RepoIDs,
			Title:         deriveConciseTitle(disambig.OriginalPrompt),
			TitleLocked:   false,
			TitleUnlocked: true,
			OriginMaskID:  mainThread.OriginMaskID,
			SourceChannel: "frontdesk",
		})
		if cErr != nil {
			return FrontDeskResult{}, cErr
		}
		s.scheduleAsyncTitleSummary(scope, created.ID, disambig.OriginalPrompt)
		targetThread = created
		lane = domain.TriageLaneSpawnStreams
	} else {
		t, gErr := s.frontDeskTarget(ctx, scope, mainThread, chosenThreadID)
		if gErr != nil {
			return FrontDeskResult{}, gErr
		}
		targetThread = t
		lane = domain.TriageLaneRouteStream
	}

	if err := s.store.Threads().ResolveDisambiguation(ctx, scope, disambig.ID, domain.DisambiguationStatusResolved, targetThread.ID, now); err != nil {
		return FrontDeskResult{}, err
	}
	disambigAtts := disambig.Attachments
	if len(disambigAtts) == 0 && disambig.TurnID != "" {
		if dt, dErr := s.store.Threads().GetTurn(ctx, scope, disambig.TurnID); dErr == nil {
			disambigAtts = dt.Attachments
		}
	}
	sendRes, sendErr := s.SendThreadTurn(ctx, scope, targetThread.ID, SendThreadTurnInput{
		Prompt:        disambig.OriginalPrompt,
		ProjectID:     anchorIn.ProjectID,
		RepoIDs:       anchorIn.RepoIDs,
		Attachments:   disambigAtts,
		SourceChannel: "frontdesk",
		Origin:        "web",
	})
	if sendErr != nil {
		return FrontDeskResult{}, sendErr
	}
	s.setThreadStatusLineBestEffort(ctx, scope, targetThread.ID, "已按你的确认收到新指令，推进中…", now)

	if disambig.TurnID != "" {
		meta := domain.TurnTriageMeta{
			Lane:                  domain.TriageLaneDisambiguate,
			DisambiguationID:      disambig.ID,
			DisambiguationOptions: disambig.Options,
			RoutedThreadID:        targetThread.ID,
			ResolvedThreadID:      targetThread.ID,
			ResolvedThreadTitle:   targetThread.Title,
			Trace:                 disambig.Trace,
		}
		bindRoute(&meta, sendRes)
		if raw, mErr := json.Marshal(meta); mErr == nil {
			s.setTurnTriageMetaBestEffort(ctx, scope, disambig.TurnID, string(raw), now)
		}
	}

	ref := FrontDeskStreamRef{
		ThreadID:   targetThread.ID,
		Title:      targetThread.Title,
		StatusLine: "已收到你的指令，正在推进…",
		Group:      "working",
	}
	return FrontDeskResult{
		Lane:         lane,
		MainThreadID: mainThread.ID,
		Turn:         sendRes.Turn,
		Run:          sendRes.Run,
		Queued:       sendRes.Queued,
		QueuedCount:  sendRes.QueuedCount,
		RoutedStream: &ref,
		Trace:        disambig.Trace,
	}, nil
}

// ReassignFrontDeskTurn handles 1-click "改归属" from a Front-Desk routed receipt, sending the
// original prompt to another existing stream or spinning off a fresh stream ("__new__").
func (s *Service) ReassignFrontDeskTurn(ctx context.Context, scope domain.AuthScope, turnID, targetThreadID string) (FrontDeskResult, error) {
	turn, err := s.store.Threads().GetTurn(ctx, scope, turnID)
	if err != nil {
		return FrontDeskResult{}, err
	}
	mainThread, err := s.store.Threads().GetThread(ctx, scope, turn.ThreadID)
	if err != nil {
		return FrontDeskResult{}, err
	}
	var meta domain.TurnTriageMeta
	if turn.TriageMetaJSON != "" {
		if err := json.Unmarshal([]byte(turn.TriageMetaJSON), &meta); err != nil {
			return FrontDeskResult{}, err
		}
	}
	if mainThread.OwnerUserID != scope.UserID || mainThread.Kind != domain.ThreadKindMain || len(meta.GoalRefs) > 0 {
		return FrontDeskResult{}, domain.ErrForbidden
	}
	now := s.now()
	if err := s.checkTurnBudget(ctx, scope, nil, s.now()); err != nil {
		return FrontDeskResult{}, err
	}
	var target domain.Thread
	var anchorIn SendFrontDeskInput
	if targetThreadID == "__new__" {
		s.autoAnchorPromptTopology(ctx, scope, mainThread.SpaceID, turn.UserText, &anchorIn)
		created, cErr := s.CreateThread(ctx, scope, CreateThreadInput{
			SpaceID:       mainThread.SpaceID,
			ProjectID:     anchorIn.ProjectID,
			RepoIDs:       anchorIn.RepoIDs,
			Title:         deriveConciseTitle(turn.UserText),
			TitleLocked:   false,
			TitleUnlocked: true,
			OriginMaskID:  mainThread.OriginMaskID,
			SourceChannel: "frontdesk",
		})
		if cErr != nil {
			return FrontDeskResult{}, cErr
		}
		s.scheduleAsyncTitleSummary(scope, created.ID, turn.UserText)
		target = created
	} else {
		got, gErr := s.frontDeskTarget(ctx, scope, mainThread, targetThreadID)
		if gErr != nil {
			return FrontDeskResult{}, gErr
		}
		target = got
	}

	sendRes, err := s.SendThreadTurn(ctx, scope, target.ID, SendThreadTurnInput{
		Prompt:        turn.UserText,
		ProjectID:     anchorIn.ProjectID,
		RepoIDs:       anchorIn.RepoIDs,
		Attachments:   turn.Attachments,
		SourceChannel: "frontdesk",
		Origin:        "web",
	})
	if err != nil {
		return FrontDeskResult{}, err
	}
	meta.Lane = domain.TriageLaneRouteStream
	meta.RoutedThreadID = target.ID
	bindRoute(&meta, sendRes)
	if raw, mErr := json.Marshal(meta); mErr == nil {
		s.setTurnTriageMetaBestEffort(ctx, scope, turn.ID, string(raw), now)
	}
	ref := FrontDeskStreamRef{
		ThreadID:   target.ID,
		Title:      target.Title,
		StatusLine: "已改归属并收到指令",
		Group:      "working",
	}
	return FrontDeskResult{
		Lane:         domain.TriageLaneRouteStream,
		MainThreadID: mainThread.ID,
		Turn:         sendRes.Turn,
		Run:          sendRes.Run,
		Queued:       sendRes.Queued,
		QueuedCount:  sendRes.QueuedCount,
		RoutedStream: &ref,
	}, nil
}

// PromoteOneShotTurnToStream converts an ephemeral Front-Desk one-shot lookup Turn into a
// dedicated sidebar Stream preserving its Q&A context.
func (s *Service) PromoteOneShotTurnToStream(ctx context.Context, scope domain.AuthScope, turnID string) (domain.Thread, error) {
	turn, err := s.store.Threads().GetTurn(ctx, scope, turnID)
	if err != nil {
		return domain.Thread{}, err
	}
	mainThread, err := s.store.Threads().GetThread(ctx, scope, turn.ThreadID)
	if err != nil {
		return domain.Thread{}, err
	}
	now := s.now()
	targetMaskID := mainThread.OriginMaskID
	created, err := s.CreateThread(ctx, scope, CreateThreadInput{
		SpaceID:       mainThread.SpaceID,
		Title:         deriveConciseTitle(turn.UserText),
		TitleLocked:   false,
		TitleUnlocked: true,
		OriginMaskID:  targetMaskID,
		SourceChannel: "frontdesk",
	})
	if err != nil {
		return domain.Thread{}, err
	}
	s.scheduleAsyncTitleSummary(scope, created.ID, turn.UserText)
	if _, err := s.store.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:            domain.NewID(),
		ThreadID:      created.ID,
		SourceChannel: "frontdesk",
		Origin:        "web",
		UserText:      turn.UserText,
		AssistantText: turn.AssistantText,
		Status:        domain.TurnStatusSucceeded,
		CreatedAt:     now,
		CompletedAt:   &now,
	}); err != nil {
		return domain.Thread{}, err
	}
	s.setThreadStatusLineBestEffort(ctx, scope, created.ID, truncateRunes(strings.TrimSpace(turn.AssistantText), 60), now)

	var meta domain.TurnTriageMeta
	if turn.TriageMetaJSON != "" {
		if uErr := json.Unmarshal([]byte(turn.TriageMetaJSON), &meta); uErr != nil {
			obs.Logger(ctx).Debug("unmarshal turn triage meta failed", "turn_id", turn.ID, "err", uErr)
		}
	}
	meta.OneShotPromotedThreadID = created.ID
	if raw, mErr := json.Marshal(meta); mErr == nil {
		s.setTurnTriageMetaBestEffort(ctx, scope, turn.ID, string(raw), now)
	}
	return created, nil
}

// TestTriageBackends actively probes both Jev and the configured local OpenAI-compatible model.
func (s *Service) TestTriageBackends(ctx context.Context, scope domain.AuthScope) TriageBackendTestResult {
	cfg := s.TriageConfig()
	res := TriageBackendTestResult{}

	jevKey := s.resolveSecretString(ctx, scope, SecretNameJevAPIKey)
	if jevKey != "" {
		res.JevConfigured = true
		jCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		start := time.Now()
		cls := &JevClassifier{Endpoint: cfg.JevURL, Model: cfg.JevModel, APIKey: jevKey}
		out, err := cls.Classify(jCtx, "ping health check", nil, 0)
		cancel()
		res.JevLatencyMS = time.Since(start).Milliseconds()
		if err != nil {
			res.JevDetail = err.Error()
		} else {
			res.JevOK = true
			res.JevDetail = fmt.Sprintf("%s OK (needs_heavy=%.2f)", out.Backend, out.NeedsHeavyTools)
		}
	} else {
		res.JevDetail = "未配置 JEV_API_KEY"
	}

	if strings.TrimSpace(cfg.LocalURL) != "" && strings.TrimSpace(cfg.LocalModel) != "" {
		res.LocalConfigured = true
		lCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		start := time.Now()
		client := &OpenAICompatClient{
			Endpoint: cfg.LocalURL,
			Model:    cfg.LocalModel,
			APIKey:   s.resolveSecretString(ctx, scope, SecretNameLocalLLMAPIKey),
		}
		reply, err := client.GenerateTitle(lCtx, "检查网络连接健康状态")
		cancel()
		res.LocalLatencyMS = time.Since(start).Milliseconds()
		if err != nil {
			res.LocalDetail = err.Error()
		} else {
			res.LocalOK = true
			res.LocalDetail = fmt.Sprintf("%s OK → %q", cfg.LocalModel, reply)
		}
	} else {
		res.LocalDetail = "未配置本地小模型端点或模型名"
	}
	return res
}

// Resolve all direct, suggested and reassigned destinations in the source space.
func (s *Service) frontDeskTarget(ctx context.Context, scope domain.AuthScope, main domain.Thread, id string) (domain.Thread, error) {
	target, err := s.store.Threads().GetThread(ctx, scope, id)
	if err != nil {
		return domain.Thread{}, err
	}
	if main.OwnerUserID != scope.UserID || target.OwnerUserID != scope.UserID || target.SpaceID != main.SpaceID {
		return domain.Thread{}, domain.ErrNotFound
	}
	return target, nil
}

func (s *Service) routeExplicitTarget(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	targetID string,
	in SendFrontDeskInput,
	prompt string,
) (FrontDeskResult, error) {
	target, err := s.frontDeskTarget(ctx, scope, mainThread, targetID)
	if err != nil {
		return FrontDeskResult{}, fmt.Errorf("frontdesk.direct_route: %w", err)
	}
	sendRes, err := s.SendThreadTurn(ctx, scope, target.ID, s.toThreadTurnInput(in, prompt))
	if err != nil {
		return FrontDeskResult{}, err
	}
	now := s.now()
	trace := &domain.TriageTrace{
		Layer:     "Layer 0 · 硬规则（@直达）",
		Backend:   "deterministic",
		LatencyMS: 0,
		Decision:  "DIRECT_ROUTE → " + fallbackTitleStr(target.Title, target.ID),
		Probs:     []domain.TriageProbability{{Label: "bypass_classifier", Prob: 1.0}},
	}
	meta := domain.TurnTriageMeta{
		Lane:                domain.TriageLaneDirectRoute,
		ExplicitTargetTitle: fallbackTitleStr(target.Title, target.ID),
		RoutedThreadID:      target.ID,
		Trace:               trace,
	}
	bindRoute(&meta, sendRes)
	receiptTurn, err := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, fmt.Sprintf("已定向发送至《%s》。", fallbackTitleStr(target.Title, target.ID)), meta, now)
	if err != nil {
		return FrontDeskResult{}, err
	}
	ref := FrontDeskStreamRef{
		ThreadID:   target.ID,
		Title:      fallbackTitleStr(target.Title, target.ID),
		StatusLine: "已收到新指令",
		Group:      "working",
	}
	return FrontDeskResult{
		Lane:         domain.TriageLaneDirectRoute,
		MainThreadID: mainThread.ID,
		Turn:         &receiptTurn,
		Run:          sendRes.Run,
		Queued:       sendRes.Queued,
		QueuedCount:  sendRes.QueuedCount,
		RoutedStream: &ref,
		Trace:        trace,
	}, nil
}

func (s *Service) answerStreamStatusReadOnly(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	targetID string,
	prompt string,
	gen TriageTextGenerator,
	trace *domain.TriageTrace,
) (FrontDeskResult, error) {
	target, err := s.frontDeskTarget(ctx, scope, mainThread, targetID)
	if err != nil {
		return FrontDeskResult{}, err
	}
	turns, tErr := s.store.Threads().ListTurnsByThread(ctx, scope, target.ID, 5)
	if tErr != nil {
		turns = nil
	}
	runs, rErr := s.store.Runs().ListRunsByThread(ctx, scope, target.ID)
	if rErr != nil {
		runs = nil
	}
	group, derivedStatus := s.computeStreamGroupAndStatus(ctx, scope, target, runs, turns)

	var lastReply string
	for _, turn := range slices.Backward(turns) {
		if txt := strings.TrimSpace(turn.AssistantText); txt != "" {
			lastReply = truncateRunes(txt, 500)
			break
		}
	}
	reply := fmt.Sprintf("**《%s》** 当前状态：%s。", fallbackTitleStr(target.Title, target.ID), derivedStatus)
	if lastReply != "" {
		reply += "\n\n最近进展：" + lastReply
	}
	if gen != nil {
		snapshot := fmt.Sprintf("Stream: %s\nGroup: %s\nStatus: %s\nLatest reply:\n%s", target.Title, group, derivedStatus, lastReply)
		if polished, gErr := gen.AnswerQuick(ctx, prompt, snapshot, ""); gErr == nil && strings.TrimSpace(polished) != "" {
			reply = strings.TrimSpace(polished)
		}
	}

	now := s.now()
	meta := domain.TurnTriageMeta{
		Lane:             domain.TriageLaneReadStatus,
		SpawnedThreadIDs: []string{target.ID},
		Trace:            trace,
	}
	turn, err := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, reply, meta, now)
	if err != nil {
		return FrontDeskResult{}, err
	}
	ref := FrontDeskStreamRef{
		ThreadID:   target.ID,
		Title:      fallbackTitleStr(target.Title, target.ID),
		StatusLine: derivedStatus,
		Group:      group,
	}
	return FrontDeskResult{
		Lane:           domain.TriageLaneReadStatus,
		MainThreadID:   mainThread.ID,
		Turn:           &turn,
		ReplyText:      reply,
		RoutedStream:   &ref,
		SpawnedStreams: []FrontDeskStreamRef{ref},
		Trace:          trace,
	}, nil
}

func (s *Service) routeMatchedStream(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	targetID string,
	in SendFrontDeskInput,
	prompt string,
	trace *domain.TriageTrace,
) (FrontDeskResult, error) {
	target, err := s.frontDeskTarget(ctx, scope, mainThread, targetID)
	if err != nil {
		return FrontDeskResult{}, err
	}
	sendRes, err := s.SendThreadTurn(ctx, scope, target.ID, s.toThreadTurnInput(in, prompt))
	if err != nil {
		return FrontDeskResult{}, err
	}
	now := s.now()
	s.setThreadStatusLineBestEffort(ctx, scope, target.ID, "已收到补充指令，推进中…", now)
	meta := domain.TurnTriageMeta{
		Lane:           domain.TriageLaneRouteStream,
		RoutedThreadID: target.ID,
		Trace:          trace,
	}
	bindRoute(&meta, sendRes)
	turn, err := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, fmt.Sprintf("已归入《%s》继续处理。", fallbackTitleStr(target.Title, target.ID)), meta, now)
	if err != nil {
		return FrontDeskResult{}, err
	}
	ref := FrontDeskStreamRef{
		ThreadID:   target.ID,
		Title:      fallbackTitleStr(target.Title, target.ID),
		StatusLine: "已收到补充指令，推进中…",
		Group:      "working",
	}
	return FrontDeskResult{
		Lane:         domain.TriageLaneRouteStream,
		MainThreadID: mainThread.ID,
		Turn:         &turn,
		Run:          sendRes.Run,
		Queued:       sendRes.Queued,
		QueuedCount:  sendRes.QueuedCount,
		RoutedStream: &ref,
		Trace:        trace,
	}, nil
}

func (s *Service) openFrontDeskDisambiguation(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	prompt string,
	top1ID string, top1Prob float64,
	top2ID string, top2Prob float64,
	candidates []TriageCandidate,
	trace *domain.TriageTrace,
) (FrontDeskResult, error) {
	findTitle := func(id string) string {
		for _, c := range candidates {
			if c.ThreadID == id {
				return c.Title
			}
		}
		return id
	}
	opts := []domain.TriageDisambiguationOption{
		{ThreadID: top1ID, Label: findTitle(top1ID), Prob: top1Prob},
		{ThreadID: top2ID, Label: findTitle(top2ID), Prob: top2Prob},
		{ThreadID: "__new__", Label: "新开一个话题"},
	}
	now := s.now()
	disambigID := domain.NewID()
	question := "这句话同时接近两个正在进行的话题，你想发给哪一个？"
	meta := domain.TurnTriageMeta{
		Lane:                  domain.TriageLaneDisambiguate,
		DisambiguationID:      disambigID,
		DisambiguationOptions: opts,
		Trace:                 trace,
	}
	turn, err := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, question, meta, now)
	if err != nil {
		return FrontDeskResult{}, err
	}
	disambig := domain.FrontDeskDisambiguation{
		ID:             disambigID,
		TenantID:       scope.TenantID,
		MainThreadID:   mainThread.ID,
		TurnID:         turn.ID,
		OriginalPrompt: prompt,
		Options:        opts,
		Trace:          trace,
		Status:         domain.DisambiguationStatusOpen,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.store.Threads().CreateDisambiguation(ctx, scope, disambig); err != nil {
		return FrontDeskResult{}, err
	}
	return FrontDeskResult{
		Lane:           domain.TriageLaneDisambiguate,
		MainThreadID:   mainThread.ID,
		Turn:           &turn,
		ReplyText:      question,
		Disambiguation: &disambig,
		Trace:          trace,
	}, nil
}

func (s *Service) spawnMultiIntentStreams(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	in SendFrontDeskInput,
	prompt string,
	gen TriageTextGenerator,
	trace *domain.TriageTrace,
) (FrontDeskResult, error) {
	// A mention can anchor a new stream, never rebind an existing conversation.
	if in.RepoDir == "" && in.Workdir == "" && in.ProjectID == "" && len(in.RepoIDs) == 0 {
		s.autoAnchorPromptTopology(ctx, scope, mainThread.SpaceID, prompt, &in)
	}

	if err := s.checkTurnBudget(ctx, scope, nil, s.now()); err != nil {
		return FrontDeskResult{}, err
	}
	var subtasks []SplitSubtask
	if gen != nil {
		if split, sErr := gen.SplitAndTitle(ctx, prompt); sErr == nil && len(split) >= 2 {
			subtasks = split
		}
	}
	if len(subtasks) < 2 {
		subtasks = splitPromptHeuristically(prompt)
	}
	subtasks = slices.DeleteFunc(subtasks, func(st SplitSubtask) bool { return strings.TrimSpace(st.Prompt) == "" })
	if len(subtasks) < 2 {
		trace.Decision = "SPAWN_STREAM"
		trace.Layer = "Layer 1 · 单会话派发"
		return s.spawnSingleStream(ctx, scope, mainThread, in, prompt, trace)
	}
	if len(subtasks) > 3 {
		subtasks = subtasks[:3]
	}

	now := s.now()
	refs := make([]FrontDeskStreamRef, 0, len(subtasks))
	spawnedIDs := make([]string, 0, len(subtasks))
	var failures []string
	var firstErr error
	for i, st := range subtasks {
		var ref FrontDeskStreamRef
		var err error
		if i > 0 {
			// A prior subtask can exhaust the shared cap while the batch is being dispatched.
			err = s.checkTurnBudget(ctx, scope, nil, s.now())
		}
		if err == nil {
			ref, err = s.dispatchSubtask(ctx, scope, mainThread, in, st)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			failures = append(failures, fmt.Sprintf("第 %d 项未派发（%s）", i+1, dispatchReason(err)))
			continue
		}
		spawnedIDs = append(spawnedIDs, ref.ThreadID)
		refs = append(refs, ref)
	}
	// Fail closed when none were accepted. A partial success must never invite
	// retrying the entire batch, since an accepted run can have side effects.
	if len(refs) == 0 {
		return FrontDeskResult{}, firstErr
	}
	reply := fmt.Sprintf("已派发 %d 项任务。", len(refs))
	if len(failures) > 0 {
		obs.Logger(ctx).Warn("frontdesk partial dispatch", "thread_id", mainThread.ID, "accepted", len(refs), "rejected", len(failures), "reason", dispatchReason(firstErr))
		reply += strings.Join(failures, "，") + "。请只补发未启动的部分。"
	}
	meta := domain.TurnTriageMeta{
		Lane:             domain.TriageLaneSpawnStreams,
		SpawnedThreadIDs: spawnedIDs,
		Trace:            trace,
	}
	turn, err := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, reply, meta, now)
	if err != nil {
		return FrontDeskResult{}, err
	}
	return FrontDeskResult{
		Lane:           domain.TriageLaneSpawnStreams,
		MainThreadID:   mainThread.ID,
		Turn:           &turn,
		ReplyText:      reply,
		SpawnedStreams: refs,
		Trace:          trace,
	}, nil
}

func dispatchReason(err error) string {
	switch {
	case errors.Is(err, domain.ErrBudgetExceeded):
		return "预算已超限"
	case errors.Is(err, domain.ErrCapacityFull):
		return "节点容量已满"
	case errors.Is(err, domain.ErrNodeNotOnline):
		return "节点离线"
	case errors.Is(err, domain.ErrAwaitingApproval):
		return "正在等待审批"
	default:
		return "派发失败"
	}
}

func (s *Service) dispatchSubtask(ctx context.Context, scope domain.AuthScope, main domain.Thread, in SendFrontDeskInput, st SplitSubtask) (FrontDeskStreamRef, error) {
	subIn := in
	if subIn.RepoDir == "" && subIn.Workdir == "" {
		// Re-anchor per subtask when the subtask names its own repository/project cleanly.
		var subAnchor SendFrontDeskInput
		s.autoAnchorPromptTopology(ctx, scope, main.SpaceID, st.Prompt, &subAnchor)
		if len(subAnchor.RepoIDs) > 0 {
			subIn.RepoIDs = subAnchor.RepoIDs
		}
		if subAnchor.ProjectID != "" {
			subIn.ProjectID = subAnchor.ProjectID
		}
	}
	title := strings.TrimSpace(st.Title)
	generated := title != ""
	if !generated {
		title = deriveConciseTitle(st.Prompt)
	}
	id, title, err := s.createSpawnedStreamTarget(ctx, scope, main, subIn, title, generated, st.Prompt, main.OriginMaskID)
	if err != nil {
		return FrontDeskStreamRef{}, err
	}
	result, err := s.dispatchNewStream(ctx, scope, id, s.toThreadTurnInput(subIn, st.Prompt))
	if err != nil {
		return FrontDeskStreamRef{}, err
	}
	if !generated {
		s.scheduleAsyncTitleSummary(scope, id, st.Prompt)
	}
	status := "已派发"
	if result.Queued {
		status = "已排队"
	}
	return FrontDeskStreamRef{ThreadID: id, Title: title, StatusLine: status, Group: "working"}, nil
}

// A thread is a destination, not evidence that an execution was accepted.
func (s *Service) dispatchNewStream(ctx context.Context, scope domain.AuthScope, id string, in SendThreadTurnInput) (SendThreadTurnResult, error) {
	result, err := s.SendThreadTurn(ctx, scope, id, in)
	if err == nil && result.Run == nil && !result.Queued {
		err = fmt.Errorf("missing dispatch acknowledgement: %w", domain.ErrConflict)
	}
	if err != nil {
		s.setThreadStatusLineBestEffort(ctx, scope, id, "未启动 · "+dispatchReason(err), s.now())
	}
	return result, err
}

func (s *Service) spawnSingleStream(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	in SendFrontDeskInput,
	prompt string,
	trace *domain.TriageTrace,
) (FrontDeskResult, error) {
	// A mention can anchor a new stream, never rebind an existing conversation.
	if in.RepoDir == "" && in.Workdir == "" && in.ProjectID == "" && len(in.RepoIDs) == 0 {
		s.autoAnchorPromptTopology(ctx, scope, mainThread.SpaceID, prompt, &in)
	}

	now := s.now()
	if err := s.checkTurnBudget(ctx, scope, nil, s.now()); err != nil {
		return FrontDeskResult{}, err
	}
	targetMaskID := mainThread.OriginMaskID
	title := in.namedMatter
	if title == "" {
		title = deriveConciseTitle(prompt)
	}
	createdID, createdTitle, err := s.createSpawnedStreamTarget(ctx, scope, mainThread, in, title, in.namedMatter != "", prompt, targetMaskID)
	if err != nil {
		return FrontDeskResult{}, err
	}
	sendRes, err := s.dispatchNewStream(ctx, scope, createdID, s.toThreadTurnInput(in, prompt))
	if err != nil {
		return FrontDeskResult{}, err
	}
	if in.namedMatter == "" {
		s.scheduleAsyncTitleSummary(scope, createdID, prompt)
	}
	reply := "已创建事项并派发，进展会同步到总台。"
	if !shouldSpawnAsMatter(in) {
		reply = "已在独立会话中派发。"
	}
	meta := domain.TurnTriageMeta{
		Lane:             domain.TriageLaneSpawnStreams,
		SpawnedThreadIDs: []string{createdID},
		Trace:            trace,
	}
	turn, err := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, reply, meta, now)
	if err != nil {
		return FrontDeskResult{}, err
	}
	ref := FrontDeskStreamRef{
		ThreadID:   createdID,
		Title:      createdTitle,
		StatusLine: "已派发",
		Group:      "working",
	}
	return FrontDeskResult{
		Lane:           domain.TriageLaneSpawnStreams,
		MainThreadID:   mainThread.ID,
		Turn:           &turn,
		Run:            sendRes.Run,
		ReplyText:      reply,
		SpawnedStreams: []FrontDeskStreamRef{ref},
		Trace:          trace,
	}, nil
}

// Only a leading, delimited title and a nonempty instruction opt into
// direct dispatch. A mention or status question stays in normal triage.
func namedMatterRequest(prompt string) (string, string) {
	for _, prefix := range []string{"独立事项「", "独立新事项「", "独立的新事项「"} {
		rest, ok := strings.CutPrefix(prompt, prefix)
		if !ok {
			continue
		}
		title, tail, closed := strings.Cut(rest, "」")
		title = strings.TrimSpace(title)
		if !closed || title == "" || strings.ContainsAny(title, "\r\n") || len([]rune(title)) > 100 {
			return "", ""
		}
		for _, sep := range []string{"。", "：", ":", "\n"} {
			if text, ok := strings.CutPrefix(tail, sep); ok && strings.TrimSpace(text) != "" {
				return title, strings.TrimSpace(text)
			}
		}
	}
	return "", ""
}

func shouldSpawnAsMatter(in SendFrontDeskInput) bool {
	return in.namedMatter != "" || strings.TrimSpace(in.ProjectID) != "" ||
		len(dedupNonEmpty(in.RepoIDs)) > 0 ||
		strings.TrimSpace(in.RepoDir) != ""
}

// createSpawnedStreamTarget creates a tracked Matter (+ 1:1 Thread linked back to mainThread for
// automatic milestone receipts, Step DAG planning, and MergeQueue delivery) whenever the spawned
// work carries a Project or Repository context; otherwise it creates a lightweight topic Thread.
func (s *Service) createSpawnedStreamTarget(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	in SendFrontDeskInput,
	title string,
	titleLocked bool,
	prompt, originMaskID string,
) (threadID, resolvedTitle string, err error) {
	if shouldSpawnAsMatter(in) {
		kind := domain.MatterKindGeneral
		if len(dedupNonEmpty(in.RepoIDs)) > 0 || strings.TrimSpace(in.RepoDir) != "" {
			kind = domain.MatterKindCoding
		}
		m, mErr := s.CreateMatter(ctx, scope, CreateMatterInput{
			SpaceID:        mainThread.SpaceID,
			ProjectID:      strings.TrimSpace(in.ProjectID),
			RepoIDs:        dedupNonEmpty(in.RepoIDs),
			OriginThreadID: mainThread.ID,
			OriginMaskID:   originMaskID,
			Title:          title,
			TitleUnlocked:  !titleLocked,
			Kind:           kind,
			Intent:         prompt,
			SourceChannel:  "frontdesk",
			ReadOnly:       in.ReadOnly || in.RepoAccessMode == domain.RepoAccessReadOnly,
		})
		if mErr != nil {
			return "", "", mErr
		}
		return m.ThreadID, m.Title, nil
	}
	created, cErr := s.CreateThread(ctx, scope, CreateThreadInput{
		SpaceID:       mainThread.SpaceID,
		Title:         title,
		TitleLocked:   titleLocked,
		TitleUnlocked: !titleLocked,
		OriginMaskID:  originMaskID,
		SourceChannel: "frontdesk",
	})
	if cErr != nil {
		return "", "", cErr
	}
	return created.ID, created.Title, nil
}

func (s *Service) answerFrontDeskDirectly(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	in SendFrontDeskInput,
	activeStreams []FrontDeskStreamRef,
	prompt string,
	gen TriageTextGenerator,
	trace *domain.TriageTrace,
) (FrontDeskResult, error) {
	var hubSnap strings.Builder
	var needs, working []string
	for _, st := range activeStreams {
		fmt.Fprintf(&hubSnap, "- [%s] %s: %s\n", st.Group, st.Title, st.StatusLine)
		switch st.Group {
		case "needs_you":
			needs = append(needs, st.Title)
		case "working":
			working = append(working, st.Title)
		}
	}
	s.appendFrontDeskInventorySnapshot(ctx, scope, mainThread.SpaceID, &hubSnap)
	var brainCtx strings.Builder
	if s.brain != nil {
		if docs, bErr := s.brain.SearchDocs(ctx, scope, mainThread.SpaceID, prompt, domain.VisibilityPrivate, 3); bErr == nil {
			for _, d := range docs {
				fmt.Fprintf(&brainCtx, "## %s (%s)\n%s\n\n", d.Title, d.Path, truncateRunes(d.Snippet, 600))
			}
		}
	}

	var reply string
	if gen != nil {
		if ans, aErr := gen.AnswerQuick(ctx, prompt, hubSnap.String(), brainCtx.String()); aErr == nil && strings.TrimSpace(ans) != "" {
			reply = strings.TrimSpace(ans)
		}
	}
	if reply == "" {
		// Deterministic live overview fallback when no local small model is configured yet.
		if len(needs) > 0 || len(working) > 0 {
			reply = fmt.Sprintf("当前有 **%d 件事待拍板**（%s），**%d 件事在后台进行中**（%s）。需要深入了解哪项可以直接点左侧泳道或 `@话题名` 提问。",
				len(needs), fallbackTitleStr(strings.Join(needs, "、"), "无"),
				len(working), fallbackTitleStr(strings.Join(working, "、"), "无"))
		} else {
			// If nothing to summarize and no fast model configured, fall back cleanly to one-shot lookup on the harness.
			return s.dispatchOneShotLookup(ctx, scope, mainThread, in, prompt, trace)
		}
	}

	now := s.now()
	meta := domain.TurnTriageMeta{
		Lane:  domain.TriageLaneDirectAnswer,
		Trace: trace,
	}
	turn, err := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, reply, meta, now)
	if err != nil {
		return FrontDeskResult{}, err
	}
	return FrontDeskResult{
		Lane:         domain.TriageLaneDirectAnswer,
		MainThreadID: mainThread.ID,
		Turn:         &turn,
		ReplyText:    reply,
		Trace:        trace,
	}, nil
}

func (s *Service) crystallizeFrontDeskTurns(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	priorTurns []domain.Turn,
	in SendFrontDeskInput,
	prompt string,
	gen TriageTextGenerator,
	trace *domain.TriageTrace,
) (FrontDeskResult, error) {
	_ = gen
	now := s.now()
	if err := s.checkTurnBudget(ctx, scope, nil, s.now()); err != nil {
		return FrontDeskResult{}, err
	}
	if in.RepoDir == "" && in.Workdir == "" && in.ProjectID == "" && len(in.RepoIDs) == 0 {
		var combined strings.Builder
		for _, pt := range priorTurns {
			if u := strings.TrimSpace(pt.UserText); u != "" {
				combined.WriteString(u)
				combined.WriteByte('\n')
			}
		}
		combined.WriteString(prompt)
		s.autoAnchorPromptTopology(ctx, scope, mainThread.SpaceID, combined.String(), &in)
	}
	targetMaskID := mainThread.OriginMaskID
	created, err := s.CreateThread(ctx, scope, CreateThreadInput{
		SpaceID:       mainThread.SpaceID,
		ProjectID:     in.ProjectID,
		RepoIDs:       in.RepoIDs,
		Title:         deriveConciseTitle(prompt),
		TitleLocked:   false,
		TitleUnlocked: true,
		OriginMaskID:  targetMaskID,
		SourceChannel: "frontdesk",
	})
	if err != nil {
		return FrontDeskResult{}, err
	}
	s.scheduleAsyncTitleSummary(scope, created.ID, prompt)
	for _, pt := range priorTurns {
		if _, ctErr := s.store.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID:            domain.NewID(),
			ThreadID:      created.ID,
			SourceChannel: "frontdesk",
			Origin:        "web",
			UserText:      pt.UserText,
			AssistantText: pt.AssistantText,
			Status:        domain.TurnStatusSucceeded,
			CreatedAt:     pt.CreatedAt,
			CompletedAt:   pt.CompletedAt,
		}); ctErr != nil {
			obs.Logger(ctx).Warn("copy crystallized turn failed", "thread_id", created.ID, "err", ctErr)
		}
	}
	sendRes, err := s.dispatchNewStream(ctx, scope, created.ID, s.toThreadTurnInput(in, prompt))
	if err != nil {
		return FrontDeskResult{}, err
	}
	reply := fmt.Sprintf("这个主题已连续深聊 %d 轮，我已将前文整理成独立话题泳道，你可以切进去继续：", len(priorTurns)+1)
	meta := domain.TurnTriageMeta{
		Lane:             domain.TriageLaneCrystallize,
		SpawnedThreadIDs: []string{created.ID},
		Trace:            trace,
	}
	turn, err := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, reply, meta, now)
	if err != nil {
		return FrontDeskResult{}, err
	}
	ref := FrontDeskStreamRef{
		ThreadID:   created.ID,
		Title:      created.Title,
		StatusLine: "已从总台结晶迁出，推进中…",
		Group:      "working",
	}
	return FrontDeskResult{
		Lane:           domain.TriageLaneCrystallize,
		MainThreadID:   mainThread.ID,
		Turn:           &turn,
		Run:            sendRes.Run,
		ReplyText:      reply,
		SpawnedStreams: []FrontDeskStreamRef{ref},
		Trace:          trace,
	}, nil
}

func (s *Service) dispatchOneShotLookup(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	in SendFrontDeskInput,
	prompt string,
	trace *domain.TriageTrace,
) (FrontDeskResult, error) {
	turnIn := s.toThreadTurnInput(in, prompt)
	turnIn.ReadOnly = true
	turnIn.RepoAccessMode = domain.RepoAccessReadOnly
	sendRes, err := s.SendThreadTurn(ctx, scope, mainThread.ID, turnIn)
	if err != nil {
		return FrontDeskResult{}, err
	}
	if sendRes.Turn != nil {
		meta := domain.TurnTriageMeta{
			Lane:  domain.TriageLaneOneShotLookup,
			Trace: trace,
		}
		if raw, mErr := json.Marshal(meta); mErr == nil {
			s.setTurnTriageMetaBestEffort(ctx, scope, sendRes.Turn.ID, string(raw), s.now())
			sendRes.Turn.TriageMetaJSON = string(raw)
		}
	}
	return FrontDeskResult{
		Lane:         domain.TriageLaneOneShotLookup,
		MainThreadID: mainThread.ID,
		Turn:         sendRes.Turn,
		Run:          sendRes.Run,
		Queued:       sendRes.Queued,
		QueuedCount:  sendRes.QueuedCount,
		Trace:        trace,
	}, nil
}

func (s *Service) createFrontDeskReceiptTurn(
	ctx context.Context,
	scope domain.AuthScope,
	mainThreadID, userText, assistantText string,
	meta domain.TurnTriageMeta,
	now time.Time,
) (domain.Turn, error) {
	raw, err := json.Marshal(meta)
	if err != nil {
		return domain.Turn{}, err
	}
	turn, err := s.store.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:             domain.NewID(),
		ThreadID:       mainThreadID,
		SourceChannel:  "web",
		Origin:         "web",
		UserText:       userText,
		AssistantText:  assistantText,
		Status:         domain.TurnStatusSucceeded,
		TriageMetaJSON: string(raw),
		CreatedAt:      now,
		CompletedAt:    &now,
	})
	if err != nil {
		return domain.Turn{}, err
	}
	if summary := strings.TrimSpace(strings.ReplaceAll(assistantText, "\n", " ")); summary != "" {
		s.setThreadStatusLineBestEffort(ctx, scope, mainThreadID, truncateRunes(summary, 64), now)
	}
	return turn, nil
}

func (s *Service) loadActiveStreamCandidates(ctx context.Context, scope domain.AuthScope, spaceID, mainThreadID string) ([]TriageCandidate, []FrontDeskStreamRef, error) {
	threads, err := s.store.Threads().ListThreads(ctx, scope, domain.ThreadFilter{
		SpaceID: spaceID,
		State:   domain.ThreadStateOpen,
		Limit:   32,
	})
	if err != nil {
		return nil, nil, err
	}
	eligible := make([]domain.Thread, 0, len(threads))
	threadIDs := make([]string, 0, len(threads))
	for _, th := range threads {
		// Do not route follow-ups to an empty target from an unsuccessful dispatch.
		if th.ID == mainThreadID || th.Kind == domain.ThreadKindMain || th.EmptyFrontDeskTarget() {
			continue
		}
		eligible = append(eligible, th)
		threadIDs = append(threadIDs, th.ID)
	}
	if len(eligible) == 0 {
		return nil, nil, nil
	}

	mattersByThread, mErr := s.store.Matters().ListMattersByThreads(ctx, scope, threadIDs)
	if mErr != nil {
		mattersByThread = nil
	}
	matterIDs := make([]string, 0, len(mattersByThread))
	for _, m := range mattersByThread {
		matterIDs = append(matterIDs, m.ID)
	}
	openGatesByMatter, gErr := s.store.Gates().ListOpenGatesByMatters(ctx, scope, matterIDs)
	if gErr != nil {
		openGatesByMatter = nil
	}
	activeRunsByThread, rErr := s.store.Runs().ListActiveRunsByThreads(ctx, scope, threadIDs)
	if rErr != nil {
		activeRunsByThread = nil
	}
	latestTurnsByThread, tErr := s.store.Threads().ListLatestTurnsByThreads(ctx, scope, threadIDs)
	if tErr != nil {
		latestTurnsByThread = nil
	}

	cands := make([]TriageCandidate, 0, min(len(eligible), maxTriageCandidates))
	refs := make([]FrontDeskStreamRef, 0, len(eligible))
	for _, th := range eligible {
		var matterPtr *domain.Matter
		var openGates []domain.Gate
		if m, ok := mattersByThread[th.ID]; ok {
			matterPtr = &m
			openGates = openGatesByMatter[m.ID]
		}
		var latestTurnPtr *domain.Turn
		if t, ok := latestTurnsByThread[th.ID]; ok {
			latestTurnPtr = &t
		}
		group, status := deriveStreamGroupAndStatus(th, matterPtr, openGates, activeRunsByThread[th.ID], latestTurnPtr)
		title := fallbackTitleStr(th.Title, "未命名话题")
		refs = append(refs, FrontDeskStreamRef{
			ThreadID:   th.ID,
			Title:      title,
			StatusLine: status,
			Group:      group,
		})
		if len(cands) < maxTriageCandidates {
			cands = append(cands, TriageCandidate{
				ThreadID:   th.ID,
				Title:      title,
				StatusLine: status,
				Group:      group,
			})
		}
	}
	return cands, refs, nil
}

func (s *Service) computeStreamGroupAndStatus(
	ctx context.Context,
	scope domain.AuthScope,
	th domain.Thread,
	runs []domain.Run,
	turns []domain.Turn,
) (group string, statusLine string) {
	var matterPtr *domain.Matter
	var openGates []domain.Gate
	if th.State != domain.ThreadStateArchived {
		if m, found, mErr := s.store.Matters().GetMatterByThread(ctx, scope, th.ID); mErr == nil && found {
			matterPtr = &m
			if gates, gErr := s.store.Gates().ListGatesByMatter(ctx, scope, m.ID); gErr == nil {
				for _, g := range gates {
					if g.State == domain.GateStateOpen {
						openGates = append(openGates, g)
					}
				}
			}
		}
	}
	var latestTurnPtr *domain.Turn
	if len(turns) > 0 {
		t := turns[len(turns)-1]
		latestTurnPtr = &t
	}
	return deriveStreamGroupAndStatus(th, matterPtr, openGates, runs, latestTurnPtr)
}

func deriveStreamGroupAndStatus(
	th domain.Thread,
	matter *domain.Matter,
	openGates []domain.Gate,
	runs []domain.Run,
	latestTurn *domain.Turn,
) (group string, statusLine string) {
	if th.State == domain.ThreadStateArchived {
		return "archived", fallbackTitleStr(th.StatusLine, "已归档")
	}
	statusLine = strings.TrimSpace(th.StatusLine)
	if matter != nil {
		for _, g := range openGates {
			if g.State == domain.GateStateOpen {
				if statusLine == "" {
					statusLine = "待拍板：" + g.Title
				}
				return "needs_you", statusLine
			}
		}
		if matter.State == domain.MatterStateWaitingHuman {
			if statusLine == "" {
				statusLine = "等待你的确认"
			}
			return "needs_you", statusLine
		}
	}
	for _, run := range slices.Backward(runs) {
		if domain.IsActiveRunState(run.State) {
			if statusLine == "" {
				statusLine = fmt.Sprintf("%s @%s 执行中…", run.HarnessInstanceID, run.NodeID)
			}
			return "working", statusLine
		}
	}
	if th.EmptyFrontDeskTarget() && latestTurn == nil && len(runs) == 0 {
		return "active", "没有执行记录"
	}
	if statusLine == "" && latestTurn != nil {
		if txt := strings.TrimSpace(latestTurn.AssistantText); txt != "" {
			statusLine = truncateRunes(strings.ReplaceAll(txt, "\n", " "), 52)
		}
	}
	if statusLine == "" {
		statusLine = "就绪"
	}
	return "active", statusLine
}

func (s *Service) recentConsecutiveDirectTurns(ctx context.Context, scope domain.AuthScope, mainThreadID string) []domain.Turn {
	turns, err := s.store.Threads().ListRecentCompletedTurns(ctx, scope, mainThreadID, 4)
	if err != nil || len(turns) == 0 {
		return nil
	}
	var streak []domain.Turn
	for _, turn := range slices.Backward(turns) {
		var meta domain.TurnTriageMeta
		if turn.TriageMetaJSON != "" {
			if uErr := json.Unmarshal([]byte(turn.TriageMetaJSON), &meta); uErr != nil {
				obs.Logger(ctx).Debug("unmarshal recent turn triage meta failed", "turn_id", turn.ID, "err", uErr)
			}
		}
		if meta.Lane != domain.TriageLaneDirectAnswer || len(meta.GoalRefs) > 0 {
			break
		}
		streak = append(streak, turn)
	}
	slices.Reverse(streak)
	return streak
}

func (s *Service) runClassifier(
	ctx context.Context,
	scope domain.AuthScope,
	mode domain.TriageMode,
	cfg domain.TriageConfig,
	prompt string,
	candidates []TriageCandidate,
	recentEphemeral int,
) (ClassifierOutput, string) {
	s.triageMu.RLock()
	override := s.triageClassifier
	s.triageMu.RUnlock()
	if override != nil {
		if out, err := override.Classify(ctx, prompt, candidates, recentEphemeral); err == nil {
			return out, ""
		}
	}

	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = DefaultTriageTimeoutMS * time.Millisecond
	}
	var fallbackReason string

	// 1. Try Jev System-1 when allowed by mode and JEV_API_KEY is present in Vault.
	if mode != domain.TriageModeLocalOnly {
		if jevKey := s.resolveSecretString(ctx, scope, SecretNameJevAPIKey); jevKey != "" {
			jCtx, cancel := context.WithTimeout(ctx, timeout)
			cls := &JevClassifier{Endpoint: cfg.JevURL, Model: cfg.JevModel, APIKey: jevKey}
			out, err := cls.Classify(jCtx, prompt, candidates, recentEphemeral)
			cancel()
			if err == nil {
				return out, ""
			}
			fallbackReason = "jev failed: " + err.Error()
			obs.Logger(ctx).Warn("jev classifier failed; falling back", "err", err)
		}
	}

	// 2. Fallback to local OpenAI-compatible small model when configured.
	if strings.TrimSpace(cfg.LocalURL) != "" && strings.TrimSpace(cfg.LocalModel) != "" {
		lCtx, cancel := context.WithTimeout(ctx, max(timeout, 3500*time.Millisecond))
		client := &OpenAICompatClient{
			Endpoint: cfg.LocalURL,
			Model:    cfg.LocalModel,
			APIKey:   s.resolveSecretString(ctx, scope, SecretNameLocalLLMAPIKey),
		}
		out, err := client.Classify(lCtx, prompt, candidates, recentEphemeral)
		cancel()
		if err == nil {
			return out, fallbackReason
		}
		if fallbackReason != "" {
			fallbackReason += "; "
		}
		fallbackReason += "local_llm failed: " + err.Error()
		obs.Logger(ctx).Warn("local llm classifier failed; falling back to heuristic", "err", err)
	}

	// 3. Deterministic 0ms heuristic fallback.
	out, hErr := HeuristicClassifier{}.Classify(ctx, prompt, candidates, recentEphemeral)
	if hErr != nil {
		obs.Logger(ctx).Debug("heuristic classifier returned error", "err", hErr)
	}
	return out, fallbackReason
}

func (s *Service) setThreadStatusLineBestEffort(ctx context.Context, scope domain.AuthScope, threadID, statusLine string, now time.Time) {
	if err := s.store.Threads().UpdateThreadStatusLine(ctx, scope, threadID, statusLine, now); err != nil {
		obs.Logger(ctx).Debug("update thread status_line failed", "thread_id", threadID, "err", err)
	}
}

func (s *Service) setTurnTriageMetaBestEffort(ctx context.Context, scope domain.AuthScope, turnID, raw string, now time.Time) {
	if err := s.store.Threads().UpdateTurnTriageMeta(ctx, scope, turnID, raw, now); err != nil {
		obs.Logger(ctx).Debug("update turn triage_meta failed", "turn_id", turnID, "err", err)
	}
}

const asyncTitleSummaryTimeout = 15 * time.Second

// scheduleAsyncTitleSummary launches a Service-owned background goroutine to summarize an
// unlocked Thread's title via the configured small LLM without blocking Front-Desk Send latency.
func (s *Service) scheduleAsyncTitleSummary(scope domain.AuthScope, threadID, prompt string) {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(prompt) == "" {
		return
	}
	bgCtx := s.bgCtx
	if bgCtx == nil || bgCtx.Err() != nil {
		return
	}
	gen := s.resolveTextGenerator(bgCtx, scope, s.TriageConfig())
	if gen == nil {
		return
	}
	s.bgWG.Go(func() {
		tCtx, cancel := context.WithTimeout(bgCtx, asyncTitleSummaryTimeout)
		defer cancel()
		title, byLLM := s.generateTitleWithFallback(tCtx, gen, prompt)
		if !byLLM || strings.TrimSpace(title) == "" {
			return
		}
		th, err := s.store.Threads().GetThread(tCtx, scope, threadID)
		if err != nil || th.TitleLocked || th.Kind == domain.ThreadKindMain {
			return
		}
		now := s.now()
		th.Title = strings.TrimSpace(title)
		th.TitleLocked = true
		th.UpdatedAt = now
		if err := s.store.Threads().UpdateThread(tCtx, scope, th); err != nil {
			obs.Logger(tCtx).Debug("async thread title update failed", "thread_id", threadID, "err", err)
			return
		}
		if m, ok, mErr := s.store.Matters().GetMatterByThread(tCtx, scope, th.ID); mErr == nil && ok {
			if uErr := s.store.Matters().UpdateMatterTitle(tCtx, scope, m.ID, th.Title, now); uErr != nil {
				obs.Logger(tCtx).Debug("async linked matter title update failed", "matter_id", m.ID, "err", uErr)
			}
		}
		s.notifyThreadUpdated(scope.TenantID, th)
	})
}

const lookupWorkspacePrefix = "lookup:"

// Only a complete repository name can select a checkout for a standalone
// lookup. A project name, pasted fragment or ambiguous match is insufficient.
var qualifiedRepository = regexp.MustCompile("[a-z0-9_.-]+(?:/[a-z0-9_.-]+)+")

func (s *Service) bindLookupRepository(ctx context.Context, scope domain.AuthScope, space, prompt, priorRepoID string, in *SendThreadTurnInput) error {
	names := qualifiedRepository.FindAllString(strings.ToLower(prompt), -1)
	if len(names) == 0 && priorRepoID == "" {
		return nil
	}
	repos, err := s.store.Repositories().ListRepositoriesBySpace(ctx, scope, space)
	if err != nil {
		return fmt.Errorf("读取空间仓库失败: %w", err)
	}
	var selected string
	for _, r := range repos {
		if r.VCSType != string(domain.RepoVCSGit) || r.OwnerUserID != scope.UserID {
			continue
		}
		if priorRepoID != "" && r.ID == priorRepoID {
			selected = r.ID
			break
		}
		path := extractOwnerRepoSlug(strings.ToLower(r.NormalizedRemote))
		if path == "" {
			path = extractOwnerRepoSlug(strings.ToLower(r.RemoteURL))
		}
		if path == "" {
			continue
		}
		for _, name := range names {
			name = strings.TrimSuffix(strings.TrimSuffix(name, "."), ".git")
			remote := strings.TrimSuffix(strings.ToLower(r.NormalizedRemote), ".git")
			if name != path && !strings.HasPrefix(name, path+"/") &&
				(remote == "" || name != remote && !strings.HasPrefix(name, remote+"/")) {
				continue
			}
			if selected != "" && selected != r.ID {
				return fmt.Errorf("匹配到多个仓库，请点「关联目录/仓库」选择本次要查看的仓库: %w", domain.ErrConflict)
			}
			selected = r.ID
		}
	}
	if selected == "" {
		return nil
	}
	links, err := s.store.Projects().ListSpaceProjectRepositories(ctx, scope, space)
	if err != nil {
		return fmt.Errorf("读取仓库所属项目失败: %w", err)
	}
	for project, items := range links {
		if !slices.ContainsFunc(items, func(l domain.ProjectRepositoryLink) bool { return l.RepositoryID == selected }) {
			continue
		}
		if in.ProjectID != "" {
			if priorRepoID != "" {
				in.ProjectID = ""
				return nil
			}
			return fmt.Errorf("仓库关联多个项目，请点「关联目录/仓库」选择本次项目和仓库: %w", domain.ErrConflict)
		}
		in.ProjectID = project
	}
	in.RepoIDs = []string{selected}
	in.RepoAccessMode = domain.RepoAccessReadOnly
	return nil
}

// autoAnchorPromptTopology deterministically matches registered Projects and Repositories in spaceID
// mentioned in prompt when the caller did not manually choose anchors in the UI.
func (s *Service) autoAnchorPromptTopology(ctx context.Context, scope domain.AuthScope, spaceID, prompt string, in *SendFrontDeskInput) {
	if in == nil || strings.TrimSpace(prompt) == "" {
		return
	}
	needProject := strings.TrimSpace(in.ProjectID) == ""
	needRepos := len(dedupNonEmpty(in.RepoIDs)) == 0
	if !needProject && !needRepos {
		return
	}
	lowerPrompt := strings.ToLower(prompt)

	repos, rErr := s.store.Repositories().ListRepositoriesBySpace(ctx, scope, spaceID)
	if rErr != nil {
		repos = nil
	}
	projects, pErr := s.store.Projects().ListProjectsBySpace(ctx, scope, spaceID, false)
	if pErr != nil {
		projects = nil
	}

	// Build project <-> repo link map in one batched query so matching a repo can infer its parent project (and vice versa).
	projToRepos := make(map[string][]string, len(projects))
	repoToProjs := make(map[string][]string, len(repos))
	if linksByProj, lErr := s.store.Projects().ListSpaceProjectRepositories(ctx, scope, spaceID); lErr == nil {
		for _, p := range projects {
			for _, lk := range linksByProj[p.ID] {
				projToRepos[p.ID] = append(projToRepos[p.ID], lk.RepositoryID)
				repoToProjs[lk.RepositoryID] = append(repoToProjs[lk.RepositoryID], p.ID)
			}
		}
	}

	matchedRepoIDs := make([]string, 0, 2)
	if needRepos {
		for _, r := range repos {
			if repoMentionedInPrompt(lowerPrompt, r) {
				matchedRepoIDs = append(matchedRepoIDs, r.ID)
			}
		}
		if len(matchedRepoIDs) > 0 {
			in.RepoIDs = dedupNonEmpty(matchedRepoIDs)
			needRepos = false
		}
	}

	if needProject {
		// 1. Direct project title/slug mention in prompt.
		for _, p := range projects {
			if projectMentionedInPrompt(lowerPrompt, p) {
				in.ProjectID = p.ID
				needProject = false
				break
			}
		}
		// 2. Infer unique parent project from matched repositories.
		if needProject && len(in.RepoIDs) > 0 {
			candProjs := make([]string, 0, 2)
			for _, rid := range in.RepoIDs {
				candProjs = append(candProjs, repoToProjs[rid]...)
			}
			candProjs = dedupNonEmpty(candProjs)
			if len(candProjs) == 1 {
				in.ProjectID = candProjs[0]
				needProject = false
			}
		}
	}

	// 3. If a project matched and has a single linked repository, attach that repository automatically.
	if !needProject && needRepos {
		if linked := dedupNonEmpty(projToRepos[in.ProjectID]); len(linked) == 1 {
			in.RepoIDs = linked
		}
	}
}

func repoMentionedInPrompt(lowerPrompt string, r domain.Repository) bool {
	for _, rawRemote := range []string{r.NormalizedRemote, r.RemoteURL} {
		norm := strings.ToLower(strings.TrimSpace(rawRemote))
		norm = strings.TrimSuffix(norm, ".git")
		if len(norm) >= 6 && strings.Contains(lowerPrompt, norm) {
			return true
		}
		// Extract "owner/repo" suffix from e.g. "github.com/open-alex/alex" or "https://github.com/open-alex/alex".
		if ownerRepo := extractOwnerRepoSlug(norm); len(ownerRepo) >= 3 && strings.Contains(lowerPrompt, ownerRepo) {
			return true
		}
	}
	if name := strings.ToLower(strings.TrimSpace(r.Name)); len(name) >= 3 {
		if strings.Contains(name, "/") && strings.Contains(lowerPrompt, name) {
			return true
		}
	}
	if slug := strings.ToLower(strings.TrimSpace(r.Slug)); len(slug) >= 3 {
		if strings.Contains(slug, "/") && strings.Contains(lowerPrompt, slug) {
			return true
		}
		for _, cue := range []string{slug + "仓库", slug + " 仓库", "仓库 " + slug, "仓库" + slug, "repo " + slug} {
			if strings.Contains(lowerPrompt, cue) {
				return true
			}
		}
		if hasDevRepoCue(lowerPrompt) && containsIdentifierToken(lowerPrompt, slug) {
			return true
		}
	}
	return false
}

func extractOwnerRepoSlug(remote string) string {
	s := strings.TrimSpace(remote)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "ssh://")
	if idx := strings.IndexByte(s, ':'); idx > 0 && strings.Contains(s[:idx], "@") {
		s = s[idx+1:]
	} else if slash := strings.IndexByte(s, '/'); slash > 0 && strings.Contains(s[:slash], ".") {
		s = s[slash+1:]
	}
	s = strings.Trim(strings.TrimSuffix(s, ".git"), "/")
	if strings.Count(s, "/") >= 1 {
		return s
	}
	return ""
}

func projectMentionedInPrompt(lowerPrompt string, p domain.Project) bool {
	title := strings.ToLower(strings.TrimSpace(p.Title))
	if len([]rune(title)) >= 2 {
		cues := []string{
			title + "项目",
			title + " 项目",
			"项目 " + title,
			"项目" + title,
			"project " + title,
			title + " project",
			"在 " + title + " ",
			"在" + title + "里",
			"在" + title + "中",
		}
		for _, cue := range cues {
			if strings.Contains(lowerPrompt, cue) {
				return true
			}
		}
		if len([]rune(title)) >= 3 && hasDevRepoCue(lowerPrompt) && containsIdentifierToken(lowerPrompt, title) {
			return true
		}
	}
	if slug := strings.ToLower(strings.TrimSpace(p.Slug)); len([]rune(slug)) >= 3 {
		if len(slug) >= 4 && strings.Contains(slug, "-") && strings.Contains(lowerPrompt, slug) {
			return true
		}
		if hasDevRepoCue(lowerPrompt) && containsIdentifierToken(lowerPrompt, slug) {
			return true
		}
	}
	return false
}

func (s *Service) appendFrontDeskInventorySnapshot(ctx context.Context, scope domain.AuthScope, spaceID string, b *strings.Builder) {
	if nodes, err := s.store.Nodes().ListNodes(ctx, scope); err == nil && len(nodes) > 0 {
		b.WriteString("\nRegistered Compute Nodes:\n")
		for _, n := range nodes {
			fmt.Fprintf(b, "- %s (%s): state=%s slots=%d/%d harnesses=[%s]",
				n.ID, n.Name, n.State, n.ActiveSlots, n.CapacitySlots, strings.Join(n.HarnessInstances, ","))
			if n.NodeCommit != "" {
				fmt.Fprintf(b, " commit=%s", n.NodeCommit)
			}
			b.WriteByte('\n')
		}
	}
	if health, err := s.store.Nodes().ListHarnessHealth(ctx, scope); err == nil {
		var abnormal []domain.HarnessHealth
		for _, h := range health {
			if h.State != domain.CircuitStateHealthy {
				abnormal = append(abnormal, h)
			}
		}
		if len(abnormal) > 0 {
			b.WriteString("Non-healthy Harnesses:\n")
			for _, h := range abnormal {
				fmt.Fprintf(b, "- %s@%s: state=%s (%s)\n", h.HarnessInstanceID, h.NodeID, h.State, h.LastReason)
			}
		}
	}
	if projects, err := s.store.Projects().ListProjectsBySpace(ctx, scope, spaceID, false); err == nil && len(projects) > 0 {
		b.WriteString("\nRegistered Projects:\n")
		for _, p := range projects {
			fmt.Fprintf(b, "- %s (slug=%s)\n", p.Title, p.Slug)
		}
	}
	if repos, err := s.store.Repositories().ListRepositoriesBySpace(ctx, scope, spaceID); err == nil && len(repos) > 0 {
		b.WriteString("Registered Repositories:\n")
		for _, r := range repos {
			remote := r.NormalizedRemote
			if remote == "" {
				remote = r.Slug
			}
			fmt.Fprintf(b, "- %s (%s)\n", r.Name, remote)
		}
	}
}

// isAmbiguousShortFragment detects stray single ASCII keyword fragments (e.g. "github" submitted
// accidentally during IME composition) so they get a brief Front-Desk clarification instead of
// spawning an empty background stream.
func isAmbiguousShortFragment(prompt string) bool {
	trimmed := strings.TrimSpace(prompt)
	if len(trimmed) == 0 || len(trimmed) > 20 {
		return false
	}
	for i := range len(trimmed) {
		c := trimmed[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func hasDevRepoCue(lowerPrompt string) bool {
	for _, tok := range []string{
		"pr", "issue", "commit", "branch", "merge", "rebase", "diff",
		"ci", "actions", "github", "gitlab", "git", "repo", "bug",
		"fix", "build", "upgrade", "deploy", "test", "lint",
	} {
		if containsIdentifierToken(lowerPrompt, tok) {
			return true
		}
	}
	for _, phrase := range []string{
		"pull request", "代码", "仓库", "分支", "合并", "合一下",
		"提交", "构建", "编译", "升级", "部署", "修复", "报错", "测试", "前端", "后端",
	} {
		if strings.Contains(lowerPrompt, phrase) {
			return true
		}
	}
	return false
}

func containsIdentifierToken(lowerText, lowerToken string) bool {
	if lowerText == "" || lowerToken == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(lowerText[offset:], lowerToken)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(lowerToken)
		leftOK := start == 0 || !isASCIIIdentByte(lowerText[start-1])
		rightOK := end == len(lowerText) || !isASCIIIdentByte(lowerText[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isASCIIIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func (s *Service) generateTitleWithFallback(ctx context.Context, gen TriageTextGenerator, prompt string) (title string, generatedByLLM bool) {
	if gen != nil {
		tCtx, cancel := context.WithTimeout(ctx, asyncTitleSummaryTimeout)
		t, err := gen.GenerateTitle(tCtx, prompt)
		cancel()
		if err == nil && strings.TrimSpace(t) != "" {
			return strings.TrimSpace(t), true
		}
		if err != nil {
			obs.Logger(ctx).Warn("generate stream title via small llm failed; using unlocked fallback", "err", err)
		}
	}
	return deriveConciseTitle(prompt), false
}

func (s *Service) resolveTextGenerator(ctx context.Context, scope domain.AuthScope, cfg domain.TriageConfig) TriageTextGenerator {
	s.triageMu.RLock()
	override := s.triageGenerator
	s.triageMu.RUnlock()
	if override != nil {
		return override
	}
	if strings.TrimSpace(cfg.LocalURL) == "" || strings.TrimSpace(cfg.LocalModel) == "" {
		return nil
	}
	return &OpenAICompatClient{
		Endpoint: cfg.LocalURL,
		Model:    cfg.LocalModel,
		APIKey:   s.resolveSecretString(ctx, scope, SecretNameLocalLLMAPIKey),
	}
}

func (s *Service) resolveSecretString(ctx context.Context, scope domain.AuthScope, name string) string {
	s.triageMu.RLock()
	ss := s.secretStore
	s.triageMu.RUnlock()
	if ss == nil {
		return ""
	}
	plain, err := ss.ResolveSecret(ctx, scope, TriageSecretSpace, name)
	if err != nil {
		return ""
	}
	val := strings.TrimSpace(string(plain))
	for i := range plain {
		plain[i] = 0
	}
	return val
}

func (s *Service) toThreadTurnInput(in SendFrontDeskInput, prompt string) SendThreadTurnInput {
	return SendThreadTurnInput{
		Prompt:            prompt,
		Attachments:       in.Attachments,
		HarnessInstanceID: in.HarnessInstanceID,
		Model:             in.Model,
		ReasoningEffort:   in.ReasoningEffort,
		Workdir:           in.Workdir,
		RepoDir:           in.RepoDir,
		ProjectID:         in.ProjectID,
		RepoIDs:           in.RepoIDs,
		RepoAccessMode:    in.RepoAccessMode,
		ReadOnly:          in.ReadOnly,
		ExplicitNodeID:    in.ExplicitNodeID,
		PreferredNodeID:   in.PreferredNodeID,
		SourceChannel:     fallbackTitleStr(in.SourceChannel, "web"),
		SourceActor:       in.SourceActor,
		SourceMessageID:   in.SourceMessageID,
		Origin:            fallbackTitleStr(in.Origin, "web"),
	}
}

func topTwoCandidateProbs(out ClassifierOutput, candidates []TriageCandidate) (id1 string, p1 float64, id2 string, p2 float64) {
	type pair struct {
		id string
		p  float64
	}
	valid := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		valid[c.ThreadID] = struct{}{}
	}
	list := make([]pair, 0, len(out.CandidateProbs)+1)
	for id, p := range out.CandidateProbs {
		if _, ok := valid[id]; ok {
			list = append(list, pair{id: id, p: p})
		}
	}
	if _, ok := valid[out.TargetChoice]; ok && out.TargetConfidence > 0 {
		found := false
		for i := range list {
			if list[i].id == out.TargetChoice {
				if out.TargetConfidence > list[i].p {
					list[i].p = out.TargetConfidence
				}
				found = true
				break
			}
		}
		if !found {
			list = append(list, pair{id: out.TargetChoice, p: out.TargetConfidence})
		}
	}
	slices.SortFunc(list, func(a, b pair) int {
		if a.p > b.p {
			return -1
		}
		if a.p < b.p {
			return 1
		}
		return 0
	})
	if len(list) >= 1 {
		id1, p1 = list[0].id, list[0].p
	}
	if len(list) >= 2 {
		id2, p2 = list[1].id, list[1].p
	}
	return id1, p1, id2, p2
}

func buildTriageTrace(layer string, out ClassifierOutput, latencyMS int64, decision string, candidates []TriageCandidate, fallbackReason string) *domain.TriageTrace {
	titleByID := make(map[string]string, len(candidates))
	for _, c := range candidates {
		titleByID[c.ThreadID] = c.Title
	}
	probs := make([]domain.TriageProbability, 0, 5)
	if id1, p1, id2, p2 := topTwoCandidateProbs(out, candidates); id1 != "" {
		probs = append(probs, domain.TriageProbability{Label: "match: " + fallbackTitleStr(titleByID[id1], id1), Prob: p1})
		if id2 != "" && p2 >= 0.15 {
			probs = append(probs, domain.TriageProbability{Label: "match: " + fallbackTitleStr(titleByID[id2], id2), Prob: p2})
		}
	}
	if out.IsStatusInquiry > 0 {
		probs = append(probs, domain.TriageProbability{Label: "is_status_inquiry", Prob: out.IsStatusInquiry})
	}
	if out.NeedsHeavyTools > 0 {
		probs = append(probs, domain.TriageProbability{Label: "needs_heavy_tools", Prob: out.NeedsHeavyTools})
	}
	if out.IsOneShotLookup > 0 {
		probs = append(probs, domain.TriageProbability{Label: "is_one_shot_lookup", Prob: out.IsOneShotLookup})
	}
	if out.IsMultiIntent > 0 {
		probs = append(probs, domain.TriageProbability{Label: "is_multi_intent", Prob: out.IsMultiIntent})
	}
	return &domain.TriageTrace{
		Layer:          layer,
		Backend:        out.Backend,
		LatencyMS:      latencyMS,
		Decision:       decision,
		Probs:          probs,
		FallbackReason: fallbackReason,
	}
}

func matchTriageRule(rule domain.TriageRule, prompt, sourceChannel string) bool {
	if !rule.Enabled {
		return false
	}
	val := strings.TrimSpace(rule.MatchValue)
	if val == "" {
		return false
	}
	lowerPrompt := strings.ToLower(strings.TrimSpace(prompt))
	switch rule.MatchKind {
	case domain.TriageRuleMatchKeywordAny:
		replacer := strings.NewReplacer("，", ",", "、", ",", "|", ",", "/", ",")
		parts := strings.Split(replacer.Replace(val), ",")
		for _, part := range parts {
			kw := strings.ToLower(strings.TrimSpace(part))
			if kw != "" && strings.Contains(lowerPrompt, kw) {
				return true
			}
		}
		return false
	case domain.TriageRuleMatchPrefix:
		return strings.HasPrefix(lowerPrompt, strings.ToLower(val))
	case domain.TriageRuleMatchSourceChannel:
		ch := strings.ToLower(strings.TrimSpace(sourceChannel))
		if ch == "" {
			ch = "web"
		}
		target := strings.ToLower(val)
		return ch == target || strings.Contains(ch, target)
	default:
		return false
	}
}

func (s *Service) applyCustomTriageRules(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread *domain.Thread,
	spaceID *string,
	in *SendFrontDeskInput,
	mode *domain.TriageMode,
	cfg domain.TriageConfig,
	prompt string,
) (bool, FrontDeskResult, error) {
	if len(cfg.Rules) == 0 {
		return false, FrontDeskResult{}, nil
	}
	for _, rule := range cfg.Rules {
		if !matchTriageRule(rule, prompt, in.SourceChannel) {
			continue
		}
		ruleLabel := strings.TrimSpace(rule.Name)
		if ruleLabel == "" {
			ruleLabel = string(rule.MatchKind) + ":" + rule.MatchValue
		}
		trace := &domain.TriageTrace{
			Layer:     "Layer 0 · 自定义规则",
			Backend:   "rule:" + ruleLabel,
			LatencyMS: 0,
			Decision:  string(rule.Action),
		}
		switch rule.Action {
		case domain.TriageRuleActionRouteThread:
			if err := s.checkTurnBudget(ctx, scope, nil, s.now()); err != nil {
				return true, FrontDeskResult{}, err
			}
			targetID, err := s.resolveOrCreateRuleTargetThread(ctx, scope, mainThread.SpaceID, mainThread.ID, mainThread.OriginMaskID, rule.TargetThread)
			if err != nil {
				return true, FrontDeskResult{}, err
			}
			res, err := s.routeMatchedStream(ctx, scope, *mainThread, targetID, *in, prompt, trace)
			return true, res, err

		case domain.TriageRuleActionDirectAnswer:
			_, allActive, err := s.loadActiveStreamCandidates(ctx, scope, *spaceID, mainThread.ID)
			if err != nil {
				return true, FrontDeskResult{}, err
			}
			gen := s.resolveTextGenerator(ctx, scope, cfg)
			res, err := s.answerFrontDeskDirectly(ctx, scope, *mainThread, *in, allActive, prompt, gen, trace)
			return true, res, err

		case domain.TriageRuleActionForceSpaceReadOnly:
			in.ReadOnly = true
			if targetSpace := strings.TrimSpace(rule.TargetSpace); targetSpace != "" && targetSpace != *spaceID {
				*spaceID = targetSpace
				in.SpaceID = targetSpace
				nextMain, err := s.EnsureMainThread(ctx, scope, targetSpace)
				if err != nil {
					return true, FrontDeskResult{}, err
				}
				*mainThread = nextMain
				*mode = cfg.EffectiveMode(targetSpace)
			}
			continue

		case domain.TriageRuleActionSpawnWithCapability:
			gen := s.resolveTextGenerator(ctx, scope, cfg)
			res, err := s.spawnStreamWithCapability(ctx, scope, *mainThread, *in, prompt, rule.TargetCapabilityID, gen, trace)
			return true, res, err
		}
	}
	return false, FrontDeskResult{}, nil
}

func (s *Service) resolveOrCreateRuleTargetThread(
	ctx context.Context,
	scope domain.AuthScope,
	spaceID, mainThreadID, originMaskID, targetSpec string,
) (string, error) {
	spec := strings.TrimSpace(targetSpec)
	if th, err := s.store.Threads().GetThread(ctx, scope, spec); err == nil && th.ID != mainThreadID {
		return th.ID, nil
	}
	threads, err := s.store.Threads().ListThreads(ctx, scope, domain.ThreadFilter{
		SpaceID: spaceID,
		Limit:   80,
	})
	if err != nil {
		return "", err
	}
	lowerSpec := strings.ToLower(spec)
	for _, th := range threads {
		if th.ID == mainThreadID || th.Kind == domain.ThreadKindMain {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(th.Title), spec) || strings.Contains(strings.ToLower(th.Title), lowerSpec) {
			return th.ID, nil
		}
	}
	created, err := s.CreateThread(ctx, scope, CreateThreadInput{
		SpaceID:       spaceID,
		Title:         spec,
		TitleLocked:   true,
		OriginMaskID:  originMaskID,
		SourceChannel: "frontdesk",
	})
	if err != nil {
		return "", err
	}
	return created.ID, nil
}

func (s *Service) spawnStreamWithCapability(
	ctx context.Context,
	scope domain.AuthScope,
	mainThread domain.Thread,
	in SendFrontDeskInput,
	prompt string,
	capabilityID string,
	gen TriageTextGenerator,
	trace *domain.TriageTrace,
) (FrontDeskResult, error) {
	_ = gen
	if err := s.checkTurnBudget(ctx, scope, nil, s.now()); err != nil {
		return FrontDeskResult{}, err
	}
	capID := strings.TrimSpace(capabilityID)
	statusLine := "已按规则调度后台执行…"
	if capID != "" {
		if cp, err := s.store.Capabilities().GetCapabilityProfile(ctx, scope, capID); err == nil && cp.Name != "" {
			statusLine = "已按能力「" + cp.Name + "」后台执行…"
		}
	}
	now := s.now()
	created, err := s.CreateThread(ctx, scope, CreateThreadInput{
		SpaceID:       mainThread.SpaceID,
		Title:         deriveConciseTitle(prompt),
		TitleLocked:   false,
		TitleUnlocked: true,
		OriginMaskID:  mainThread.OriginMaskID,
		SourceChannel: "frontdesk",
	})
	if err != nil {
		return FrontDeskResult{}, err
	}
	turnIn := s.toThreadTurnInput(in, prompt)
	if capID != "" {
		turnIn.CapabilityID = capID
		turnIn.HarnessInstanceID = ""
	}
	sendRes, err := s.dispatchNewStream(ctx, scope, created.ID, turnIn)
	if err != nil {
		return FrontDeskResult{}, err
	}
	s.scheduleAsyncTitleSummary(scope, created.ID, prompt)
	reply := "命中自定义规则，已在独立会话中派发。"
	meta := domain.TurnTriageMeta{
		Lane:             domain.TriageLaneSpawnStreams,
		SpawnedThreadIDs: []string{created.ID},
		Trace:            trace,
	}
	turn, err := s.createFrontDeskReceiptTurn(ctx, scope, mainThread.ID, prompt, reply, meta, now)
	if err != nil {
		return FrontDeskResult{}, err
	}
	return FrontDeskResult{
		Lane:         domain.TriageLaneSpawnStreams,
		MainThreadID: mainThread.ID,
		Turn:         &turn,
		Run:          sendRes.Run,
		Queued:       sendRes.Queued,
		ReplyText:    reply,
		SpawnedStreams: []FrontDeskStreamRef{{
			ThreadID:   created.ID,
			Title:      created.Title,
			StatusLine: statusLine,
			Group:      "working",
		}},
		Trace: trace,
	}, nil
}

func bindRoute(meta *domain.TurnTriageMeta, res SendThreadTurnResult) {
	meta.RoutedTurnID, meta.RoutedInboxID = "", ""
	if res.Turn != nil {
		meta.RoutedTurnID = res.Turn.ID
	} else if res.InboxItem != nil {
		meta.RoutedInboxID = res.InboxItem.ID
	}
}
