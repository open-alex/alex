package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	defaultTurnHistoryLimit     = 12
	defaultTurnHistoryMaxChars  = 16000
	defaultForkSnapshotTurns    = 6
	defaultForkSnapshotMaxChars = 6000
	defaultInboxDrainBatchLimit = 64
)

// CreateThreadInput configures creating a standalone conversational topic Thread.
type CreateThreadInput struct {
	Topic         string
	SpaceID       string
	ProjectID     string
	RepoIDs       []string
	Title         string
	TitleLocked   bool
	TitleUnlocked bool
	OriginMaskID  string
	SourceChannel string
	SourceActor   string
}

// UpdateThreadInput modifies mutable Thread metadata (rename, origin mask binding, and archive/unarchive).
type UpdateThreadInput struct {
	Topic            *string
	Title            *string
	OriginMaskID     *string
	State            *domain.ThreadState
	SkipAutoSediment bool
}

// SendThreadTurnInput executes one user -> assistant dialogue turn inside a Thread.
type SendThreadTurnInput struct {
	wakeup            *wakeupDelivery // only the reactor may attach a scheduled delivery
	Prompt            string
	Quoted            *domain.QuotedMessage
	Attachments       []domain.InputAttachment
	CapabilityID      string
	PreferTags        []string
	HarnessInstanceID string
	Model             string
	ReasoningEffort   string
	Workdir           string
	RepoDir           string
	ProjectID         string
	RepoIDs           []string
	RepoAccessMode    domain.RepoAccessMode
	BaseRef           string
	ReadOnly          bool
	ShowProcess       *bool
	ParkedSessionID   string
	ExplicitNodeID    string
	PreferredNodeID   string
	Selector          domain.NodeSelector
	FallbackHarnesses []string
	SourceChannel     string
	SourceActor       string
	SourceActorID     string
	SourceMessageID   string
	ParentMessageID   string
	Origin            string             // "web" | "channel" | "api" | "timer" | "system" | "delegation" | "event_rule"
	SenderTrust       domain.SenderTrust // Hub-authoritative speaker verification; required (owner) for channel origin
	Audience          domain.Audience    // owner_private | shared_group | external_person
	Interrupt         bool               // when true and a Turn Run is active, enqueue + cancel active Run to preempt it
}

// SendThreadTurnResult indicates whether the prompt started a Turn/Run immediately or was
// persisted into the Thread's serial inbox queue while an active Run is still executing.
type SendThreadTurnResult struct {
	Turn           *domain.Turn
	Run            *domain.Run
	LinkedMatter   *domain.Matter
	Queued         bool
	InboxItem      *domain.ThreadInboxItem
	QueuedCount    int
	ActiveRunState domain.RunState
}

// PromoteThreadInput escalates a conversational Thread into a tracked Matter.
type PromoteThreadInput struct {
	Title                 string
	Kind                  domain.MatterKind
	Mode                  domain.MatterMode
	Intent                string
	OriginTurnID          string
	ParentMatterID        string
	ProjectID             string
	RepoIDs               []string
	CapabilityID          string
	PreferTags            []string
	PreferredNodeID       string
	Selector              domain.NodeSelector
	ReadOnly              bool
	CallerVisibility      domain.Visibility
	CallerToolsRestricted bool
	CallerAllowedTools    []string
	Audience              domain.Audience
	MaxBudgetUSD          float64
	Fork                  bool
	AutoDispatch          bool
}

// RouteInboundChannelInput supplies vendor-agnostic IM metadata for Hub-side thread routing.
// No idle timeout is applied; direct chats remain on a continuous Thread unless explicitly reset,
// directed at a historical card/thread via reply references, or routed via single-bot multi-thread.
type RouteInboundChannelInput struct {
	Channel         string
	SessionKey      string
	ChatID          string
	ThreadKey       string
	ChatType        string // "p2p" | "group" | "topic"
	ParentMessageID string
	RootMessageID   string
	SpaceID         string
	P2PMode         string // "dedicated" (default, one persistent thread per bot) | "main"
	MaskID          string // optional ChannelMask ID worn by this channel instance (empty = unmasked Alex)
	DefaultTitle    string
	SourceActor     string
	MessageText     string // clean plain user text without quote blocks (optional; used when multi_thread_enabled)
	HasAttachments  bool   // true when message carries image/file/audio attachments
	IsSlashCommand  bool   // true for slash commands (deterministic rule 0 bypass)
}

// RouteInboundChannelResult identifies the resolved Thread, optional backing Matter, and binding preferences.
type RouteInboundChannelResult struct {
	Thread           domain.Thread
	Matter           *domain.Matter
	Binding          domain.ChannelBinding
	MatchedBy        string // "message_ref" | "thread_binding" | "channel_binding" | "main_thread" | "dedicated_thread" | "multi_thread_match" | "multi_thread_new" | "multi_thread_default"
	DecisionRule     string // structured rule hit in the routing priority stack
	RoutingNote      string // optional non-intrusive one-line footer hint on ambiguous routing
	CreatedNewThread bool
}

// EnsureMainThread returns the canonical persistent main conversation Thread for spaceID,
// creating it lazily and idempotently on first access.
func (s *Service) EnsureMainThread(ctx context.Context, scope domain.AuthScope, spaceID string) (domain.Thread, error) {
	return ensureMain(ctx, s.store, scope, spaceID, s.now())
}

func ensureMain(ctx context.Context, repos domain.Repos, scope domain.AuthScope, spaceID string, now time.Time) (domain.Thread, error) {
	if strings.TrimSpace(spaceID) == "" {
		spaceID = domain.DefaultSpaceID
	}
	if t, err := repos.Threads().GetMainThread(ctx, scope, spaceID); err == nil {
		return t, nil
	} else if !errors.Is(err, domain.ErrNotFound) {
		return domain.Thread{}, fmt.Errorf("engine.ensure_main_thread.get(%s): %w", spaceID, err)
	}

	created := domain.Thread{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		SpaceID:       spaceID,
		OwnerUserID:   scope.UserID,
		Kind:          domain.ThreadKindMain,
		State:         domain.ThreadStateOpen,
		Title:         "",
		TitleLocked:   true,
		SourceChannel: "web",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := repos.Threads().CreateThread(ctx, scope, created); err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return repos.Threads().GetMainThread(ctx, scope, spaceID)
		}
		return domain.Thread{}, fmt.Errorf("engine.ensure_main_thread.create(%s): %w", spaceID, err)
	}
	return created, nil
}

// CreateThread creates an open standalone topic Thread.
func (s *Service) CreateThread(ctx context.Context, scope domain.AuthScope, in CreateThreadInput) (domain.Thread, error) {
	if strings.TrimSpace(in.SpaceID) == "" {
		in.SpaceID = domain.DefaultSpaceID
	}
	if strings.TrimSpace(in.SourceChannel) == "" {
		in.SourceChannel = "web"
	}
	topic := strings.TrimSpace(in.Topic)
	if len([]rune(topic)) > 100 || strings.ContainsAny(topic, "\x00\r\n") {
		return domain.Thread{}, domain.ErrInvalidInput
	}
	title := strings.TrimSpace(in.Title)
	now := s.now()
	t := domain.Thread{
		ID:            domain.NewID(),
		TenantID:      scope.TenantID,
		SpaceID:       in.SpaceID,
		ProjectID:     strings.TrimSpace(in.ProjectID),
		RepoIDs:       dedupNonEmpty(in.RepoIDs),
		OwnerUserID:   scope.UserID,
		Kind:          domain.ThreadKindTopic,
		State:         domain.ThreadStateOpen,
		Title:         title,
		Topic:         topic,
		TitleLocked:   !in.TitleUnlocked && (in.TitleLocked || title != ""),
		OriginMaskID:  strings.TrimSpace(in.OriginMaskID),
		SourceChannel: strings.TrimSpace(in.SourceChannel),
		SourceActor:   strings.TrimSpace(in.SourceActor),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.store.Threads().CreateThread(ctx, scope, t); err != nil {
		return domain.Thread{}, fmt.Errorf("engine.create_thread: %w", err)
	}
	return t, nil
}

// UpdateThread renames (locking the title) or archives/unarchives a Thread.
func (s *Service) UpdateThread(ctx context.Context, scope domain.AuthScope, threadID string, in UpdateThreadInput) (domain.Thread, error) {
	t, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil {
		return domain.Thread{}, err
	}
	if in.Topic != nil {
		t.Topic = strings.TrimSpace(*in.Topic)
		if t.Kind == domain.ThreadKindMain || t.OwnerUserID != scope.UserID || len([]rune(t.Topic)) > 100 || strings.ContainsAny(t.Topic, "\x00\r\n") {
			return domain.Thread{}, domain.ErrInvalidInput
		}
	}
	if in.Title != nil {
		t.Title = strings.TrimSpace(*in.Title)
		t.TitleLocked = true
	}
	if in.OriginMaskID != nil {
		clean := strings.TrimSpace(*in.OriginMaskID)
		if clean != "" {
			if _, mErr := s.store.Masks().GetChannelMask(ctx, scope, clean); mErr != nil {
				return domain.Thread{}, fmt.Errorf("channel mask %q not found: %w", clean, mErr)
			}
		}
		t.OriginMaskID = clean
	}
	prevState := t.State
	if in.State != nil {
		switch *in.State {
		case domain.ThreadStateOpen:
			t.State = domain.ThreadStateOpen
		case domain.ThreadStateArchived:
			if t.Kind == domain.ThreadKindMain {
				return domain.Thread{}, fmt.Errorf("canonical main thread cannot be archived: %w", domain.ErrInvalidInput)
			}
			t.State = domain.ThreadStateArchived
		default:
			return domain.Thread{}, fmt.Errorf("invalid thread state %q: %w", *in.State, domain.ErrInvalidInput)
		}
	}
	t.UpdatedAt = s.now()
	if err := s.store.Threads().UpdateThread(ctx, scope, t); err != nil {
		return domain.Thread{}, fmt.Errorf("engine.update_thread(%s): %w", threadID, err)
	}
	if in.Title != nil && t.Title != "" {
		if m, ok, mErr := s.store.Matters().GetMatterByThread(ctx, scope, t.ID); mErr == nil && ok {
			if uErr := s.store.Matters().UpdateMatterTitle(ctx, scope, m.ID, t.Title, t.UpdatedAt); uErr != nil {
				obs.Logger(ctx).Warn("sync linked matter title failed", "thread_id", t.ID, "matter_id", m.ID, "err", uErr)
			}
		}
	}
	if prevState != domain.ThreadStateArchived && t.State == domain.ThreadStateArchived && !in.SkipAutoSediment {
		s.scheduleAutoSediment(scope, t.ID, false)
	}
	return t, nil
}

// SummarizeThreadTitle uses the configured small LLM (with clean fallback) to generate an
// informative title from the thread's conversation turns and linked Matter intent, updating
// both the Thread and any linked Matter.
func (s *Service) SummarizeThreadTitle(ctx context.Context, scope domain.AuthScope, threadID string) (domain.Thread, error) {
	t, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil {
		return domain.Thread{}, err
	}
	if t.Kind == domain.ThreadKindMain {
		return t, nil
	}
	turns, err := s.store.Threads().ListTurnsByThread(ctx, scope, t.ID, 6)
	if err != nil {
		return domain.Thread{}, fmt.Errorf("engine.summarize_title.list_turns(%s): %w", threadID, err)
	}
	var source strings.Builder
	if m, ok, mErr := s.store.Matters().GetMatterByThread(ctx, scope, t.ID); mErr == nil && ok && strings.TrimSpace(m.ContextPack.Intent) != "" {
		fmt.Fprintf(&source, "Task intent: %s\n", truncateRunes(strings.TrimSpace(m.ContextPack.Intent), 600))
	}
	for _, turn := range turns {
		if u := strings.TrimSpace(turn.UserText); u != "" {
			fmt.Fprintf(&source, "User: %s\n", truncateRunes(u, 500))
		}
		if a := strings.TrimSpace(turn.AssistantText); a != "" {
			fmt.Fprintf(&source, "Result: %s\n", truncateRunes(stripMarkdownSyntax(a), 400))
		}
		if source.Len() >= 1400 {
			break
		}
	}
	input := strings.TrimSpace(source.String())
	if input == "" {
		input = t.Title
	}
	gen := s.resolveTextGenerator(ctx, scope, s.TriageConfig())
	if gen == nil {
		return domain.Thread{}, fmt.Errorf("未配置小模型（请在 设置 → 智能分诊 配置小模型地址与密钥）: %w", domain.ErrInvalidInput)
	}
	tCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	newTitle, genErr := gen.GenerateTitle(tCtx, input)
	cancel()
	if genErr != nil {
		obs.Logger(ctx).Warn("manual summarize thread title via small llm failed", "thread_id", threadID, "err", genErr)
		return domain.Thread{}, fmt.Errorf("模型总结标题失败: %w", genErr)
	}
	newTitle = strings.TrimSpace(newTitle)
	if newTitle == "" {
		return domain.Thread{}, errors.New("模型返回了空标题")
	}
	now := s.now()
	t.Title = newTitle
	t.TitleLocked = true
	t.UpdatedAt = now
	if err := s.store.Threads().UpdateThread(ctx, scope, t); err != nil {
		return domain.Thread{}, fmt.Errorf("engine.summarize_title.update_thread(%s): %w", threadID, err)
	}
	if m, ok, mErr := s.store.Matters().GetMatterByThread(ctx, scope, t.ID); mErr == nil && ok {
		if uErr := s.store.Matters().UpdateMatterTitle(ctx, scope, m.ID, newTitle, now); uErr != nil {
			obs.Logger(ctx).Warn("sync summarized matter title failed", "thread_id", t.ID, "matter_id", m.ID, "err", uErr)
		}
	}
	s.notifyThreadUpdated(scope.TenantID, t)
	return t, nil
}

// SendThreadTurn records a linear dialogue Turn on threadID, automatically resumes the parked
// native session for the chosen (thread, node, harness, workdir) tuple when present, or assembles
// bounded cold-start context (linked Matter.ContextPack + recent full Turns) otherwise.
// When the Thread already has an active Turn Run (and is not awaiting approval), the message is
// persisted into thread_inbox for FIFO batch consumption once the active Run terminates, preventing
// concurrent --resume races; setting Interrupt cancels the active Run so this message runs next.
func (s *Service) SendThreadTurn(ctx context.Context, scope domain.AuthScope, threadID string, in SendThreadTurnInput) (SendThreadTurnResult, error) {
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" && len(in.Attachments) == 0 {
		return SendThreadTurnResult{}, fmt.Errorf("prompt or attachments required: %w", domain.ErrInvalidInput)
	}
	if readOnlyRequest.MatchString(strings.TrimSpace(in.Prompt)) {
		in.ReadOnly = true
		in.RepoAccessMode = domain.RepoAccessReadOnly
	}
	if err := domain.ValidateModelName(in.Model); err != nil {
		return SendThreadTurnResult{}, fmt.Errorf("invalid model: %w", err)
	}
	if err := domain.ValidateReasoningEffort(in.ReasoningEffort); err != nil {
		return SendThreadTurnResult{}, fmt.Errorf("invalid reasoning_effort: %w", err)
	}
	thread, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil {
		return SendThreadTurnResult{}, fmt.Errorf("engine.send_turn.get_thread: %w", err)
	}
	if thread.OwnerUserID != scope.UserID || thread.TenantID != scope.TenantID {
		return SendThreadTurnResult{}, domain.ErrForbidden
	}
	if thread.SourceChannel == domain.GoalImportChannel {
		if len(in.RepoIDs) > 0 || len(thread.RepoIDs) > 0 || in.RepoDir != "" || in.Workdir != "" || in.ParkedSessionID != "" || in.ProjectID != "" || thread.ProjectID != "" {
			return SendThreadTurnResult{}, domain.ErrForbidden
		}
		in.ReadOnly = true
	}
	var linkedMatter *domain.Matter
	if m, found, mErr := s.store.Matters().GetMatterByThread(ctx, scope, thread.ID); mErr != nil {
		return SendThreadTurnResult{}, fmt.Errorf("engine.send_turn.get_matter: %w", mErr)
	} else if found {
		if isTopicPlan(m) {
			return SendThreadTurnResult{}, fmt.Errorf("请从目标接续并单独审批本步: %w", domain.ErrAwaitingApproval)
		}
		if m.State == domain.MatterStateDone || m.State == domain.MatterStateCanceled {
			return SendThreadTurnResult{}, fmt.Errorf("matter %s is %s; reopen before sending follow-up: %w", m.ID, m.State, domain.ErrInvalidTransition)
		}
		linkedMatter = &m
	}
	if thread.State != domain.ThreadStateOpen {
		return SendThreadTurnResult{}, fmt.Errorf("thread %s is %s: %w", thread.ID, thread.State, domain.ErrConflict)
	}
	origin, sourceChannel, senderTrust, audience, trustErr := resolveTurnTrustAndAudience(in, linkedMatter)
	if trustErr != nil {
		return SendThreadTurnResult{}, trustErr
	}
	in.Origin = origin
	in.SourceChannel = sourceChannel
	in.SenderTrust = senderTrust
	in.Audience = audience
	if thread.Kind == domain.ThreadKindMain && audience != domain.AudienceOwnerPrivate {
		return SendThreadTurnResult{}, fmt.Errorf("non-private audience %q cannot target canonical main thread: %w", audience, domain.ErrForbidden)
	}
	if audience == domain.AudienceSharedGroup {
		spFalse := false
		in.ShowProcess = &spFalse
	}
	if len(in.Attachments) > 0 {
		resolvedAtts, aErr := s.resolveInputAttachments(ctx, s.store, scope, thread.SpaceID, in.Attachments)
		if aErr != nil {
			return SendThreadTurnResult{}, aErr
		}
		in.Attachments = resolvedAtts
	}
	if in.HarnessInstanceID == "" && strings.TrimSpace(in.CapabilityID) == "" && len(in.PreferTags) == 0 {
		if maskCtx, mErr := s.resolveThreadMask(ctx, scope, thread.OriginMaskID); mErr == nil && maskCtx != nil && maskCtx.Mask.DefaultCapabilityID != "" {
			in.CapabilityID = maskCtx.Mask.DefaultCapabilityID
		}
	}

	now := s.now()
	if err := s.checkTurnBudget(ctx, scope, linkedMatter, now); err != nil {
		return SendThreadTurnResult{}, err
	}

	activeRun, err := s.findActiveThreadTurnRun(ctx, scope, thread.ID)
	if err != nil {
		return SendThreadTurnResult{}, err
	}
	if activeRun != nil {
		return s.enqueueThreadInboxAndMaybeInterrupt(ctx, scope, thread, linkedMatter, *activeRun, in, prompt, now)
	}

	turn, run, deduped, err := s.dispatchThreadTurnNow(ctx, scope, thread, linkedMatter, in, prompt, nil, now)
	if err != nil {
		if errors.Is(err, domain.ErrConflict) {
			// Concurrent writer won the idx_runs_one_active_per_thread slot; fall back cleanly to inbox queueing.
			raceRun, rErr := s.findActiveThreadTurnRun(ctx, scope, thread.ID)
			if rErr != nil {
				return SendThreadTurnResult{}, rErr
			}
			if raceRun != nil {
				return s.enqueueThreadInboxAndMaybeInterrupt(ctx, scope, thread, linkedMatter, *raceRun, in, prompt, now)
			}
		}
		return SendThreadTurnResult{}, err
	}
	if deduped && turn.ID == "" {
		queuedItems, qErr := s.store.Threads().ListQueuedThreadInbox(ctx, scope, thread.ID, defaultInboxDrainBatchLimit)
		if qErr != nil {
			obs.Logger(ctx).Warn("list queued thread inbox after deduped dispatch failed", "thread_id", thread.ID, "err", qErr)
		}
		return SendThreadTurnResult{
			LinkedMatter: linkedMatter,
			Queued:       true,
			QueuedCount:  len(queuedItems),
		}, nil
	}
	if !deduped && s.onTurnCreated != nil {
		s.onTurnCreated(scope.TenantID, turn, run, linkedMatter, 0)
	}
	var runPtr *domain.Run
	if run.ID != "" {
		runPtr = &run
	}
	return SendThreadTurnResult{
		Turn:         &turn,
		Run:          runPtr,
		LinkedMatter: linkedMatter,
		Queued:       false,
	}, nil
}

func (s *Service) findActiveThreadTurnRun(ctx context.Context, scope domain.AuthScope, threadID string) (*domain.Run, error) {
	existingRuns, err := s.store.Runs().ListRunsByThread(ctx, scope, threadID)
	if err != nil {
		return nil, fmt.Errorf("engine.send_turn.list_runs: %w", err)
	}
	var active *domain.Run
	for i := range existingRuns {
		r := existingRuns[i]
		if cErr := domain.CanInjectRunMessage(r.State); errors.Is(cErr, domain.ErrAwaitingApproval) {
			return nil, fmt.Errorf("run %s is %s: %w", r.ID, r.State, cErr)
		}
		if r.IsTurnRun() && domain.IsActiveRunState(r.State) && active == nil {
			copied := r
			active = &copied
		}
	}
	return active, nil
}

func (s *Service) enqueueThreadInboxAndMaybeInterrupt(
	ctx context.Context,
	scope domain.AuthScope,
	thread domain.Thread,
	linkedMatter *domain.Matter,
	activeRun domain.Run,
	in SendThreadTurnInput,
	prompt string,
	now time.Time,
) (SendThreadTurnResult, error) {
	sourceChannel := strings.TrimSpace(in.SourceChannel)
	if sourceChannel == "" {
		sourceChannel = "web"
	}
	origin := strings.TrimSpace(in.Origin)
	if origin == "" {
		if sourceChannel == "web" {
			origin = "web"
		} else {
			origin = "channel"
		}
	}
	corr := obs.GetCorrelation(ctx)
	var item domain.ThreadInboxItem
	var duplicateTurn *domain.Turn
	var duplicateRun *domain.Run
	var duplicateSkipped bool
	var linkedMatterID string
	if linkedMatter != nil {
		linkedMatterID = linkedMatter.ID
	}
	sourceMsgID := strings.TrimSpace(in.SourceMessageID)
	shouldClaimRef := sourceMsgID != "" && sourceChannel != "web" && (origin == "channel" || origin == "api" || origin == "event_rule")
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if in.wakeup != nil {
			if err := in.wakeup.admit(ctx, tx, scope, thread, now); err != nil {
				return err
			}
		}
		if shouldClaimRef {
			existing, claimed, cErr := tx.Routing().ClaimChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
				Channel:           claimChannelForOrigin(sourceChannel, origin),
				ExternalMessageID: sourceMsgID,
				ThreadID:          thread.ID,
				CreatedAt:         now,
			})
			if cErr != nil {
				return cErr
			}
			if !claimed {
				duplicateSkipped = true
				if existing.TurnID != "" {
					if t, tErr := tx.Threads().GetTurn(ctx, scope, existing.TurnID); tErr == nil {
						duplicateTurn = &t
						if t.ActiveRunID != "" {
							if r, rErr := tx.Runs().GetRun(ctx, scope, t.ActiveRunID); rErr == nil {
								duplicateRun = &r
							}
						}
					}
				}
				return nil
			}
		}
		var eErr error
		item, eErr = tx.Threads().EnqueueThreadInbox(ctx, scope, domain.ThreadInboxItem{
			ID:                domain.NewID(),
			TenantID:          scope.TenantID,
			ThreadID:          thread.ID,
			SourceChannel:     sourceChannel,
			SourceActor:       strings.TrimSpace(in.SourceActor),
			SourceActorID:     strings.TrimSpace(in.SourceActorID),
			SourceMessageID:   sourceMsgID,
			Origin:            origin,
			SenderTrust:       in.SenderTrust,
			Audience:          in.Audience,
			Prompt:            prompt,
			Quoted:            s.resolveQuotedMessageFallback(ctx, scope, thread, sourceChannel, origin, in.ParentMessageID, in.Quoted),
			Attachments:       in.Attachments,
			HarnessInstanceID: in.HarnessInstanceID,
			Model:             in.Model,
			ReasoningEffort:   in.ReasoningEffort,
			Workdir:           in.Workdir,
			RepoDir:           in.RepoDir,
			BaseRef:           in.BaseRef,
			ReadOnly:          in.ReadOnly,
			ShowProcess:       cloneBoolPtr(in.ShowProcess),
			PreferredNodeID:   in.PreferredNodeID,
			Selector:          in.Selector,
			FallbackHarnesses: in.FallbackHarnesses,
			Status:            domain.ThreadInboxStatusQueued,
			CreatedAt:         now,
			UpdatedAt:         now,
		})
		if eErr != nil {
			return eErr
		}
		if bErr := bindAttachmentsTx(ctx, tx, scope, "inbox", item.ID, in.Attachments, now); bErr != nil {
			return bErr
		}
		if sourceMsgID != "" && sourceChannel != "web" && !shouldClaimRef {
			if err := tx.Routing().RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
				Channel:           claimChannelForOrigin(sourceChannel, origin),
				ExternalMessageID: sourceMsgID,
				ThreadID:          thread.ID,
				CreatedAt:         now,
			}); err != nil {
				return err
			}
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    thread.SpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "inbox",
			Identity:   domain.IdentityOwner,
			Kind:       "thread.inbox.queued",
			ThreadID:   thread.ID,
			MatterID:   linkedMatterID,
			RunID:      activeRun.ID,
			TraceID:    corr.TraceID,
			Summary:    fmt.Sprintf("Queued message while run %s is %s", activeRun.ID, activeRun.State),
			OccurredAt: now,
		})
	})
	if err != nil {
		return SendThreadTurnResult{}, fmt.Errorf("engine.send_turn.enqueue_inbox: %w", err)
	}
	if duplicateSkipped {
		if duplicateTurn != nil {
			return SendThreadTurnResult{
				Turn:         duplicateTurn,
				Run:          duplicateRun,
				LinkedMatter: linkedMatter,
			}, nil
		}
		queuedItems, qErr := s.store.Threads().ListQueuedThreadInbox(ctx, scope, thread.ID, defaultInboxDrainBatchLimit)
		if qErr != nil {
			obs.Logger(ctx).Warn("list queued thread inbox after duplicate skip failed", "thread_id", thread.ID, "err", qErr)
		}
		return SendThreadTurnResult{
			LinkedMatter:   linkedMatter,
			Queued:         true,
			QueuedCount:    len(queuedItems),
			ActiveRunState: activeRun.State,
		}, nil
	}

	if in.Interrupt {
		if _, cErr := s.CancelRun(ctx, scope, activeRun.ID); cErr != nil && !errors.Is(cErr, domain.ErrConflict) {
			obs.Logger(ctx).Warn("interrupt active turn run failed", "thread_id", thread.ID, "run_id", activeRun.ID, "err", cErr)
		}
	}

	queuedItems, qErr := s.store.Threads().ListQueuedThreadInbox(ctx, scope, thread.ID, defaultInboxDrainBatchLimit)
	if qErr != nil {
		obs.Logger(ctx).Warn("list queued thread inbox count failed", "thread_id", thread.ID, "err", qErr)
	}
	queuedCount := len(queuedItems)
	if s.onThreadInboxUpdated != nil {
		s.onThreadInboxUpdated(scope.TenantID, thread.ID, queuedCount)
	}
	return SendThreadTurnResult{
		LinkedMatter:   linkedMatter,
		Queued:         true,
		InboxItem:      &item,
		QueuedCount:    queuedCount,
		ActiveRunState: activeRun.State,
	}, nil
}

func (s *Service) dispatchThreadTurnNow(
	ctx context.Context,
	scope domain.AuthScope,
	thread domain.Thread,
	linkedMatter *domain.Matter,
	in SendThreadTurnInput,
	prompt string,
	consumedInboxIDs []string,
	now time.Time,
) (domain.Turn, domain.Run, bool, error) {
	origin, sourceChannel, senderTrust, audience, trustErr := resolveTurnTrustAndAudience(in, linkedMatter)
	if trustErr != nil {
		return domain.Turn{}, domain.Run{}, false, trustErr
	}
	in.Origin = origin
	in.SourceChannel = sourceChannel
	in.SenderTrust = senderTrust
	in.Audience = audience
	if thread.Kind == domain.ThreadKindMain && audience != domain.AudienceOwnerPrivate {
		return domain.Turn{}, domain.Run{}, false, fmt.Errorf("non-private audience %q cannot target canonical main thread: %w", audience, domain.ErrForbidden)
	}
	if audience == domain.AudienceSharedGroup {
		spFalse := false
		in.ShowProcess = &spFalse
	}
	maskCtx, err := s.resolveThreadMask(ctx, scope, thread.OriginMaskID)
	if err != nil {
		return domain.Turn{}, domain.Run{}, false, fmt.Errorf("engine.send_turn.resolve_agent: %w", err)
	}
	// A main-thread lookup is scoped to this question. It must not silently
	// reuse a previous checkout or become a writable default for the next turn.
	lookup := false
	canLookup := linkedMatter == nil && in.ReadOnly && in.ProjectID == "" && thread.ProjectID == "" && len(thread.RepoIDs) == 0 &&
		len(in.RepoIDs) == 0 && in.RepoDir == "" && in.Workdir == "" && in.BaseRef == "" &&
		goalWebTurn(scope, thread, domain.Turn{ThreadID: thread.ID, Origin: in.Origin, SourceChannel: in.SourceChannel, SourceActor: in.SourceActor, Attachments: in.Attachments})
	if canLookup {
		if err := s.bindLookupRepository(ctx, scope, thread.SpaceID, prompt, "", &in); err != nil {
			return domain.Turn{}, domain.Run{}, false, err
		}
		lookup = len(in.RepoIDs) != 0
	}
	// Inherit legacy RepoDir / BaseRef from the thread's most recent run when no explicit repo/workdir
	// override is supplied, so follow-up turns and wakeup timers continue inside an isolated worktree
	// instead of falling back to a bare host workdir rejected by the writable OS sandbox.
	if in.RepoDir == "" && in.Workdir == "" && len(in.RepoIDs) == 0 && len(thread.RepoIDs) == 0 {
		prevRuns, rErr := s.store.Runs().ListRunsByThread(ctx, scope, thread.ID)
		if rErr != nil {
			return domain.Turn{}, domain.Run{}, false, fmt.Errorf("读取原工作区失败: %w", rErr)
		}
		for index, prev := range slices.Backward(prevRuns) {
			if prev.RepoDir == "" {
				continue
			}
			// Lookup identities can be used for subsequent owner lookups, never
			// for writes or other actors. Explicit bindings take priority above.
			if key, ok := strings.CutPrefix(strings.TrimPrefix(prev.SessionWorkspace, "ro:"), lookupWorkspacePrefix); ok {
				if !canLookup {
					continue
				}
				repoID, _, valid := strings.Cut(key, ":")
				// An old or removed repository must not block future questions
				// or silently redirect them into a different checkout.
				if index != len(prevRuns)-1 || !valid || repoID == "" || !prev.ReadOnly {
					break
				}
				if err := s.bindLookupRepository(ctx, scope, thread.SpaceID, "", repoID, &in); err != nil {
					return domain.Turn{}, domain.Run{}, false, err
				}
				lookup = len(in.RepoIDs) != 0
				break
			}
			if strings.HasPrefix(prev.RepoDir, "managed:") || strings.HasPrefix(prev.RepoDir, "worktree:") || in.ExplicitNodeID != "" && in.ExplicitNodeID != prev.NodeID {
				return domain.Turn{}, domain.Run{}, false, fmt.Errorf("原工作区无法在当前绑定上恢复，请明确选择仓库: %w", domain.ErrConflict)
			}
			in.ExplicitNodeID = prev.NodeID
			in.RepoDir = prev.RepoDir
			if in.BaseRef == "" {
				in.BaseRef = prev.BaseRef
			}
			break
		}
	}

	if linkedMatter != nil && linkedMatter.ReadOnlyLocked {
		in.ReadOnly = true
	}
	manualHarnessOverride := in.HarnessInstanceID != "" && in.HarnessInstanceID != "mock"
	manualModelOverride := strings.TrimSpace(in.Model)
	manualEffortOverride := strings.TrimSpace(in.ReasoningEffort)
	if maskCtx != nil {
		m := maskCtx.Mask
		if !manualHarnessOverride && strings.TrimSpace(in.CapabilityID) == "" && len(in.PreferTags) == 0 && m.DefaultCapabilityID != "" {
			in.CapabilityID = m.DefaultCapabilityID
		}
		if !in.ReadOnly && m.ReadOnlyDefault {
			in.ReadOnly = true
		}
	}

	effectiveProjectID := strings.TrimSpace(in.ProjectID)
	if effectiveProjectID == "" && linkedMatter != nil {
		effectiveProjectID = strings.TrimSpace(linkedMatter.ProjectID)
	}
	if effectiveProjectID == "" {
		effectiveProjectID = strings.TrimSpace(thread.ProjectID)
	}
	effectiveRepoIDs := dedupNonEmpty(in.RepoIDs)
	if len(effectiveRepoIDs) == 0 {
		effectiveRepoIDs = dedupNonEmpty(thread.RepoIDs)
	}
	schedHarness := in.HarnessInstanceID
	if !manualHarnessOverride && schedHarness == "mock" {
		schedHarness = ""
	}
	var staticL0 string
	var inlineMaskCtx *ChannelMaskWithDocs
	toolProfile := resolveThreadToolProfile(thread, maskCtx)
	if schedHarness != "mock" {
		// Build byte-stable L0 before scheduling so session fingerprint can guide warm-session affinity.
		staticL0 = s.buildL0StaticContext(ctx, scope, maskCtx, true, audience)
	} else {
		inlineMaskCtx = maskCtx
	}
	maskFingerprint := computeMaskSessionFingerprint(staticL0, maskCtx, toolProfile, audience)

	schedRes, topoPlan, jointRes, err := s.scheduleForThread(ctx, scope, thread, linkedMatter, prompt, in.Attachments, topologyScheduleInput{
		SpaceID:           thread.SpaceID,
		ProjectID:         effectiveProjectID,
		RepoIDs:           effectiveRepoIDs,
		RepoAccessMode:    in.RepoAccessMode,
		ReadOnly:          in.ReadOnly,
		HasLegacyRepoDir:  in.RepoDir != "",
		HarnessInstanceID: schedHarness,
		Selector:          in.Selector,
		ExplicitNodeID:    in.ExplicitNodeID,
		PreferredNodeID:   in.PreferredNodeID,
		Now:               now,
	}, JointScheduleIntent{
		CapabilityID:     strings.TrimSpace(in.CapabilityID),
		PreferTags:       domain.NormalizeCapabilityTags(in.PreferTags),
		HarnessOverride:  strings.TrimSpace(schedHarness),
		ModelOverride:    manualModelOverride,
		EffortOverride:   manualEffortOverride,
		NeedsAttachments: len(in.Attachments) > 0,
		NeedsVision:      hasVisualAttachment(in.Attachments),
	}, manualHarnessOverride, maskCtx, maskFingerprint, toolProfile)
	if err != nil {
		return domain.Turn{}, domain.Run{}, false, err
	}
	if jointRes != nil {
		in.HarnessInstanceID = jointRes.ResolvedHarness
		if manualModelOverride == "" && jointRes.ResolvedModel != "" {
			in.Model = jointRes.ResolvedModel
		}
		if manualEffortOverride == "" && jointRes.ResolvedEffort != "" && !domain.ModelHasEffortSuffix(in.Model) {
			in.ReasoningEffort = jointRes.ResolvedEffort
		}
		if payload, mErr := json.Marshal(jointRes); mErr == nil {
			matterID := ""
			if linkedMatter != nil {
				matterID = linkedMatter.ID
			}
			if aErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:     thread.SpaceID,
				Visibility:  domain.VisibilityPrivate,
				Source:      "scheduler",
				Identity:    domain.IdentitySystem,
				Kind:        "decision.schedule.resolved",
				ThreadID:    thread.ID,
				MatterID:    matterID,
				NodeID:      jointRes.ChosenNodeID,
				TraceID:     obs.GetCorrelation(ctx).TraceID,
				Summary:     fmt.Sprintf("Joint schedule selected %s (%s) on %s", jointRes.CapabilityID, jointRes.ResolvedHarness, jointRes.ChosenNodeID),
				PayloadJSON: payload,
				OccurredAt:  now,
			}); aErr != nil {
				obs.Logger(ctx).Warn("append turn joint schedule audit failed", "thread_id", thread.ID, "err", aErr)
			}
		}
	} else if in.HarnessInstanceID == "" {
		in.HarnessInstanceID = "mock"
	}
	if in.HarnessInstanceID == "mock" {
		staticL0 = ""
		inlineMaskCtx = maskCtx
		maskFingerprint = computeMaskSessionFingerprint("", maskCtx, toolProfile, audience)
	} else if staticL0 == "" {
		staticL0 = s.buildL0StaticContext(ctx, scope, maskCtx, true, audience)
		inlineMaskCtx = nil
		maskFingerprint = computeMaskSessionFingerprint(staticL0, maskCtx, toolProfile, audience)
	}
	if thread.SourceChannel == domain.GoalImportChannel && in.HarnessInstanceID == "mock" {
		return domain.Turn{}, domain.Run{}, false, fmt.Errorf("目标导入需要已授权的真实 Agent: %w", domain.ErrNodeCapabilityUnsupported)
	}
	if len(in.Attachments) > 0 && schedRes.Chosen != nil && !nodeSupportsInputAttachments(*schedRes.Chosen) {
		ver := strings.TrimSpace(schedRes.Chosen.NodeCommit)
		if len(ver) > 7 {
			ver = ver[:7]
		}
		if ver == "" {
			ver = "legacy"
		}
		return domain.Turn{}, domain.Run{}, false, fmt.Errorf("目标节点 %s (%s) 暂不支持附件能力（缺少 %s），请先升级该节点后重试: %w",
			schedRes.Chosen.ID, ver, domain.NodeCapInputAttachments, domain.ErrNodeCapabilityUnsupported)
	}
	runAttachments := buildRunAttachmentSpecs(ctx, s.store, scope, in.Attachments)
	runMounts, runRemotes := topoPlan.resolveRunMounts(schedRes.Chosen.ID, in.BaseRef)
	// Attached repositories can have uncommitted local edits. Read the
	// configured branch in a detached workspace, not the owner's checkout.
	if lookup {
		for i, m := range runMounts {
			if m.MountMode == domain.RepoMountAttached && m.VCSType == string(domain.RepoVCSGit) && m.BaseRef == "" {
				runMounts[i].BaseRef = fallbackTitleStr(m.DefaultBranch, "HEAD")
			}
		}
	}
	effectiveRepoDir := in.RepoDir
	effectiveBaseRef := in.BaseRef
	if effectiveRepoDir == "" {
		if key, defBase := primaryMountRepoKey(topoPlan.spaceSlug, runMounts); key != "" {
			effectiveRepoDir = key
			if effectiveBaseRef == "" {
				effectiveBaseRef = defBase
			}
		}
	}
	workdirKey, err := nativeWorkspace(topoPlan, runMounts, in.Workdir, effectiveRepoDir, effectiveBaseRef)
	if err != nil {
		return domain.Turn{}, domain.Run{}, false, err
	}
	if lookup {
		workdirKey = lookupWorkspacePrefix + in.RepoIDs[0] + ":" + workdirKey
	}
	actorKey := domain.EffectiveActorKey(in.SourceActorID, in.SourceActor)
	workdirKey = sessionWorkspaceKey(workdirKey, sourceChannel, actorKey, in.ReadOnly)
	principalActor := computePrincipalActorScope(origin, sourceChannel, actorKey)

	worktreeScope := strings.TrimSpace(thread.WorktreeScope)
	assignThreadWorktreeScope := false
	if worktreeScope == "" && !lookup && (len(runMounts) > 0 || effectiveRepoDir != "") {
		worktreeScope = s.resolveInitialWorktreeScope(ctx, scope, thread, linkedMatter)
		assignThreadWorktreeScope = true
	}

	var nativeSessionID, usageBaseID, interveningDelta string
	// A caller-provided ID cannot bypass ownership, mask freshness or workspace checks.
	// This ACP driver currently creates a fresh session for every prompt.
	// Ephemeral FreshCheckout lookups get a brand-new RunId cwd every turn, so never attempt resume.
	freshOnly := lookup || in.HarnessInstanceID == "acp" || slices.ContainsFunc(schedRes.Chosen.HarnessDescriptors, func(h domain.HarnessDescriptor) bool { return h.ID == in.HarnessInstanceID && h.Kind == "acp" })
	canResumeMode := !in.ReadOnly || nodeSupportsPrincipalIsolation(*schedRes.Chosen)
	if canResumeMode && !freshOnly {
		sess, ok, lookupErr := s.store.Threads().GetThreadSession(ctx, scope, thread.ID, thread.OriginMaskID, schedRes.Chosen.ID, in.HarnessInstanceID, workdirKey)
		if lookupErr != nil {
			return domain.Turn{}, domain.Run{}, false, lookupErr
		}
		if ok && sessionMatchesFingerprint(sess, maskCtx, maskFingerprint, toolProfile) {
			resolvedSID, resolvedBase, delta, rErr := s.resolveResumableSession(ctx, scope, thread.ID, sess, workdirKey, in.ReadOnly)
			if rErr != nil {
				return domain.Turn{}, domain.Run{}, false, rErr
			}
			nativeSessionID = resolvedSID
			usageBaseID = resolvedBase
			interveningDelta = delta
		}
	}
	if requested := strings.TrimSpace(in.ParkedSessionID); requested != "" && requested != nativeSessionID {
		return domain.Turn{}, domain.Run{}, false, domain.ErrForbidden
	}

	var effectivePrompt string
	var packJSON []byte
	var linkedMatterID string
	var linkedPack *domain.ContextPack
	if linkedMatter != nil {
		linkedMatterID = linkedMatter.ID
		linkedPack = &linkedMatter.ContextPack
		packJSON, err = json.Marshal(linkedMatter.ContextPack)
		if err != nil {
			return domain.Turn{}, domain.Run{}, false, fmt.Errorf("engine.send_turn.marshal_pack: %w", err)
		}
	}
	resolvedQuoted := s.resolveQuotedMessageFallback(ctx, scope, thread, sourceChannel, origin, in.ParentMessageID, in.Quoted)
	userInputForModel := formatTurnUserInputWithQuote(prompt, resolvedQuoted)
	if nativeSessionID != "" {
		// Native CLI session resumes on the exact (thread, mask, node, harness, workdir) tuple, keeping Prompt Cache warm.
		// When read-only queries or system receipts occurred since the last run in this session, append only those
		// compact intervening turns to the prompt tail so prefix cache remains hot without dropping context.
		if interveningDelta != "" {
			effectivePrompt = interveningDelta + "\n\n[User]\n" + userInputForModel
		} else {
			effectivePrompt = userInputForModel
		}
	} else {
		effectivePrompt, err = s.buildColdStartTurnPrompt(ctx, scope, thread, inlineMaskCtx, linkedPack, userInputForModel, audience)
		if err != nil {
			return domain.Turn{}, domain.Run{}, false, fmt.Errorf("engine.send_turn.history: %w", err)
		}
	}
	goals, goalErr := s.goalContext(ctx, scope, thread, domain.Turn{ThreadID: thread.ID, SourceChannel: sourceChannel, Origin: origin, SourceActor: in.SourceActor, UserText: prompt, Attachments: in.Attachments})
	if goalErr != nil {
		return domain.Turn{}, domain.Run{}, false, fmt.Errorf("load active goals: %w", goalErr)
	}
	effectivePrompt += goals
	if in.HarnessInstanceID != "mock" {
		// Append L3 ephemeral per-turn metadata strictly to the TAIL of the user prompt (both cold-start and --resume)
		// so the static L0 prefix and conversation history prefix remain 100% cache-hit stable.
		l3Tail := s.buildL3TurnMetaTail(ctx, scope, now, sourceChannel, in.SourceActor, thread.SpaceID, schedRes.Chosen.ID, senderTrust, origin, audience)
		if l3Tail != "" {
			if in.ReadOnly {
				l3Tail += "\n[Output Policy: readonly workspace; keep scratch files under $TMPDIR and deliver durable reports inline or via alex_brain_write / alex_publish_html instead of host /tmp.]"
			}
			effectivePrompt = strings.TrimRight(effectivePrompt, "\n") + "\n\n" + l3Tail
		}
	}

	fallbacks := in.FallbackHarnesses
	if fallbacks == nil && in.HarnessInstanceID != "mock" {
		fallbacks = s.defaultFallbacksExcluding(in.HarnessInstanceID)
	}

	corr := obs.GetCorrelation(ctx)
	turnID := domain.NewID()
	runID := domain.NewID()
	run := domain.Run{
		ID:                runID,
		TenantID:          scope.TenantID,
		MatterID:          linkedMatterID,
		ThreadID:          thread.ID,
		TurnID:            turnID,
		NodeID:            schedRes.Chosen.ID,
		HarnessInstanceID: in.HarnessInstanceID,
		Model:             in.Model,
		ReasoningEffort:   in.ReasoningEffort,
		State:             domain.RunStateQueued,
		ParkedSessionID:   nativeSessionID,
		UsageBaseID:       usageBaseID,
		WorktreeScope:     worktreeScope,
		MaskFingerprint:   maskFingerprint,
		ToolProfile:       toolProfile,
		SessionWorkspace:  workdirKey, ResumeRequested: new(nativeSessionID != ""),
		Workdir:           in.Workdir,
		RepoDir:           effectiveRepoDir,
		BaseRef:           effectiveBaseRef,
		ReadOnly:          in.ReadOnly,
		FallbackHarnesses: fallbacks,
		TraceID:           corr.TraceID,
		Prompt:            prompt,
		Attachments:       in.Attachments,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	outboxPayload, err := json.Marshal(DispatchStartRunPayload{
		TenantID:              scope.TenantID,
		UserID:                scope.UserID,
		MatterID:              linkedMatterID,
		ThreadID:              thread.ID,
		TurnID:                turnID,
		RunID:                 run.ID,
		NodeID:                run.NodeID,
		HarnessInstanceID:     run.HarnessInstanceID,
		Model:                 run.Model,
		ReasoningEffort:       run.ReasoningEffort,
		Prompt:                effectivePrompt,
		ContextPackJSON:       packJSON,
		Workdir:               run.Workdir,
		RepoDir:               run.RepoDir,
		SpaceSlug:             topoPlan.spaceSlug,
		ProjectSlug:           topoPlan.projectSlug,
		FreshCheckout:         lookup,
		RepoMounts:            runMounts,
		RemoteRepos:           runRemotes,
		RepoAccessMode:        topoPlan.repoAccessMode,
		BaseRef:               run.BaseRef,
		ParkedSessionID:       run.ParkedSessionID,
		WorktreeScope:         run.WorktreeScope,
		MaskID:                thread.OriginMaskID,
		PrincipalActor:        principalActor,
		ReadOnly:              run.ReadOnly,
		StaticContextMarkdown: staticL0,
		InputAttachments:      runAttachments,
		Traceparent:           obs.InjectTraceparent(ctx),
	})
	if err != nil {
		return domain.Turn{}, domain.Run{}, false, fmt.Errorf("engine.send_turn.marshal_outbox: %w", err)
	}
	auditPayload, err := json.Marshal(schedRes)
	if err != nil {
		return domain.Turn{}, domain.Run{}, false, fmt.Errorf("engine.send_turn.marshal_audit: %w", err)
	}

	var createdTurn domain.Turn
	var createdRun domain.Run
	var deduped bool
	sourceMsgID := strings.TrimSpace(in.SourceMessageID)
	shouldClaimRef := len(consumedInboxIDs) == 0 && sourceMsgID != "" && sourceChannel != "web" && (origin == "channel" || origin == "api" || origin == "event_rule")
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if in.wakeup != nil {
			if err := in.wakeup.admit(ctx, tx, scope, thread, now); err != nil {
				return err
			}
		}
		if shouldClaimRef {
			existing, claimed, cErr := tx.Routing().ClaimChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
				Channel:           claimChannelForOrigin(sourceChannel, origin),
				ExternalMessageID: sourceMsgID,
				ThreadID:          thread.ID,
				TurnID:            turnID,
				CreatedAt:         now,
			})
			if cErr != nil {
				return cErr
			}
			if !claimed {
				deduped = true
				if existing.TurnID != "" {
					t, tErr := tx.Threads().GetTurn(ctx, scope, existing.TurnID)
					if tErr != nil {
						return tErr
					}
					createdTurn = t
					if t.ActiveRunID != "" {
						if r, rErr := tx.Runs().GetRun(ctx, scope, t.ActiveRunID); rErr == nil {
							createdRun = r
						}
					}
				}
				return nil
			}
		}
		var tErr error
		createdTurn, tErr = tx.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID:              turnID,
			TenantID:        scope.TenantID,
			ThreadID:        thread.ID,
			SourceChannel:   sourceChannel,
			SourceActor:     strings.TrimSpace(in.SourceActor),
			SourceActorID:   strings.TrimSpace(in.SourceActorID),
			SourceMessageID: sourceMsgID,
			Origin:          origin,
			SenderTrust:     senderTrust,
			Audience:        audience,
			UserText:        prompt,
			Quoted:          resolvedQuoted,
			Attachments:     in.Attachments,
			ActiveRunID:     run.ID,
			Status:          domain.TurnStatusRunning,
			ShowProcess:     cloneBoolPtr(in.ShowProcess),
			CreatedAt:       now,
		})
		if tErr != nil {
			return tErr
		}
		if assignThreadWorktreeScope {
			if err := tx.Threads().SetThreadWorktreeScopeIfEmpty(ctx, scope, thread.ID, worktreeScope); err != nil {
				return err
			}
		}
		if err := tx.Runs().CreateRun(ctx, scope, run); err != nil {
			return err
		}
		createdRun = run
		if bErr := bindAttachmentsTx(ctx, tx, scope, "turn", createdTurn.ID, in.Attachments, now); bErr != nil {
			return bErr
		}
		if bErr := bindAttachmentsTx(ctx, tx, scope, "run", run.ID, in.Attachments, now); bErr != nil {
			return bErr
		}
		if linkedMatter != nil {
			canResumeToActive := linkedMatter.State == domain.MatterStateIntake || linkedMatter.State == domain.MatterStateVerifying
			if linkedMatter.State == domain.MatterStateWaitingHuman {
				openGate, gCheckErr := hasOpenGateTx(ctx, tx, scope, linkedMatter.ID, linkedMatter.ThreadID)
				if gCheckErr != nil {
					return gCheckErr
				}
				if !openGate {
					steps, sErr := tx.Runs().ListStepsByMatter(ctx, scope, linkedMatter.ID)
					if sErr != nil {
						return sErr
					}
					// Only resume non-DAG turn matters automatically; DAG matters with failed steps require explicit step retry.
					canResumeToActive = len(steps) == 0
				}
			}
			if canResumeToActive {
				if err := tx.Matters().TransitionMatterState(ctx, scope, linkedMatter.ID, linkedMatter.State, domain.MatterStateActive, now); err != nil {
					return err
				}
				linkedMatter.State = domain.MatterStateActive
			}
		}
		if len(consumedInboxIDs) > 0 {
			if err := tx.Threads().ConsumeThreadInboxItems(ctx, scope, consumedInboxIDs, createdTurn.ID, now); err != nil {
				return err
			}
		}
		if sourceMsgID != "" && sourceChannel != "web" && !shouldClaimRef {
			if err := tx.Routing().RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
				Channel:           claimChannelForOrigin(sourceChannel, origin),
				ExternalMessageID: sourceMsgID,
				ThreadID:          thread.ID,
				TurnID:            createdTurn.ID,
				CreatedAt:         now,
			}); err != nil {
				return err
			}
		}
		if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:     thread.SpaceID,
			Visibility:  domain.VisibilityPrivate,
			Source:      "scheduler",
			Identity:    domain.IdentitySystem,
			Kind:        "decision.scheduler.picked",
			ThreadID:    thread.ID,
			MatterID:    linkedMatterID,
			RunID:       run.ID,
			NodeID:      run.NodeID,
			TraceID:     corr.TraceID,
			Summary:     fmt.Sprintf("Scheduled turn onto node %s (%s)", schedRes.Chosen.ID, schedRes.Chosen.Name),
			PayloadJSON: auditPayload,
			OccurredAt:  now,
		}); err != nil {
			return err
		}
		return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxTopicNodeStartRun,
			PayloadJSON:    outboxPayload,
			IdempotencyKey: "start_run:" + run.ID,
			TraceID:        corr.TraceID,
			RunAt:          now,
			MaxAttempts:    5,
		})
	})
	if err != nil {
		return domain.Turn{}, domain.Run{}, false, fmt.Errorf("engine.send_turn.tx: %w", err)
	}
	return createdTurn, createdRun, deduped, nil
}

// CancelThreadInbox cancels queued inbox items for threadID (all queued items when itemIDs is empty).
func (s *Service) CancelThreadInbox(ctx context.Context, scope domain.AuthScope, threadID string, itemIDs []string) (int64, error) {
	canceled, err := s.store.Threads().CancelThreadInboxItems(ctx, scope, threadID, itemIDs, s.now())
	if err != nil {
		return 0, fmt.Errorf("engine.cancel_thread_inbox(%s): %w", threadID, err)
	}
	if s.onThreadInboxUpdated != nil {
		if remaining, rErr := s.store.Threads().ListQueuedThreadInbox(ctx, scope, threadID, defaultInboxDrainBatchLimit); rErr != nil {
			obs.Logger(ctx).Warn("list remaining thread inbox after cancel failed", "thread_id", threadID, "err", rErr)
		} else {
			s.onThreadInboxUpdated(scope.TenantID, threadID, len(remaining))
		}
	}
	return canceled, nil
}

// drainThreadInbox coalesces all queued FIFO messages on threadID into a single Turn and dispatches
// it once the thread has no active Turn Run.
func (s *Service) drainThreadInbox(ctx context.Context, scope domain.AuthScope, threadID string) bool {
	if threadID == "" {
		return false
	}
	items, err := s.store.Threads().ListQueuedThreadInbox(ctx, scope, threadID, defaultInboxDrainBatchLimit)
	if err != nil || len(items) == 0 {
		return false
	}
	thread, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil || thread.State != domain.ThreadStateOpen {
		return false
	}
	var linkedMatter *domain.Matter
	if m, found, mErr := s.store.Matters().GetMatterByThread(ctx, scope, thread.ID); mErr == nil && found {
		if m.State == domain.MatterStateDone || m.State == domain.MatterStateCanceled {
			return false
		}
		linkedMatter = &m
	}
	if active, aErr := s.findActiveThreadTurnRun(ctx, scope, thread.ID); aErr != nil || active != nil {
		return false
	}

	now := s.now()
	if err := s.checkTurnBudget(ctx, scope, linkedMatter, now); err != nil {
		obs.Logger(ctx).Warn("drain inbox: budget precheck failed", "thread_id", threadID, "err", err)
		return false
	}

	mergedInput, mergedPrompt, ids := mergeInboxItems(items)
	turn, run, deduped, dErr := s.dispatchThreadTurnNow(ctx, scope, thread, linkedMatter, mergedInput, mergedPrompt, ids, now)
	if dErr != nil {
		obs.Logger(ctx).Warn("drain thread inbox dispatch failed", "thread_id", threadID, "count", len(items), "err", dErr)
		if errors.Is(dErr, domain.ErrUntrustedSender) {
			// Discard tainted untrusted inbox items so a single bad row can never jam the thread queue forever (Opus P2-4).
			untrustedIDs := make([]string, 0, len(items))
			trustedItems := make([]domain.ThreadInboxItem, 0, len(items))
			for _, it := range items {
				itOrigin := strings.TrimSpace(it.Origin)
				if itOrigin == "" && it.SourceChannel != "" && it.SourceChannel != "web" && it.SourceChannel != "frontdesk" {
					itOrigin = "channel"
				}
				// Opus A10 Recheck P2-D: classify unrecognized/external trust values individually so
				// a single corrupted row never cancels legitimate Owner items queued in the same batch.
				isValidTrust := it.SenderTrust == domain.SenderTrustOwner ||
					(it.SenderTrust == domain.SenderTrustSystem && itOrigin != "channel") ||
					(it.SenderTrust == "" && itOrigin != "channel")
				if !isValidTrust || it.SenderTrust == domain.SenderTrustExternal || (itOrigin == "channel" && it.SenderTrust != domain.SenderTrustOwner) {
					untrustedIDs = append(untrustedIDs, it.ID)
				} else {
					trustedItems = append(trustedItems, it)
				}
			}
			if len(untrustedIDs) == 0 {
				untrustedIDs = ids
				trustedItems = nil
			}
			if _, cErr := s.store.Threads().CancelThreadInboxItems(ctx, scope, threadID, untrustedIDs, now); cErr != nil {
				obs.Logger(ctx).Warn("discard untrusted thread inbox items failed", "thread_id", threadID, "err", cErr)
				return false
			}
			if aErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:    thread.SpaceID,
				Visibility: domain.VisibilityPrivate,
				Source:     "inbox",
				Identity:   domain.IdentitySystem,
				Kind:       "decision.inbox.untrusted_discarded",
				ThreadID:   thread.ID,
				TraceID:    obs.GetCorrelation(ctx).TraceID,
				Summary:    fmt.Sprintf("Discarded %d untrusted queued inbox item(s)", len(untrustedIDs)),
				OccurredAt: now,
			}); aErr != nil {
				obs.Logger(ctx).Warn("append untrusted inbox discard audit failed", "thread_id", threadID, "err", aErr)
			}
			if len(trustedItems) == 0 {
				if s.onThreadInboxUpdated != nil {
					s.onThreadInboxUpdated(scope.TenantID, thread.ID, 0)
				}
				return false
			}
			// Immediately dispatch the remaining trusted Owner items that were queued behind the tainted row.
			items = trustedItems
			mergedInput, mergedPrompt, ids = mergeInboxItems(items)
			turn, run, deduped, dErr = s.dispatchThreadTurnNow(ctx, scope, thread, linkedMatter, mergedInput, mergedPrompt, ids, now)
			if dErr != nil {
				obs.Logger(ctx).Warn("drain thread inbox dispatch failed after discarding untrusted items", "thread_id", threadID, "count", len(items), "err", dErr)
				return false
			}
		} else {
			return false
		}
	}
	if !deduped && s.onTurnCreated != nil {
		s.onTurnCreated(scope.TenantID, turn, run, linkedMatter, len(items))
	}
	if s.onThreadInboxUpdated != nil {
		if remaining, rErr := s.store.Threads().ListQueuedThreadInbox(ctx, scope, thread.ID, defaultInboxDrainBatchLimit); rErr != nil {
			obs.Logger(ctx).Warn("list remaining thread inbox after drain failed", "thread_id", thread.ID, "err", rErr)
		} else {
			s.onThreadInboxUpdated(scope.TenantID, thread.ID, len(remaining))
		}
	}
	return true
}

func mergeInboxItems(items []domain.ThreadInboxItem) (SendThreadTurnInput, string, []string) {
	ids := make([]string, 0, len(items))
	var in SendThreadTurnInput
	for _, it := range items {
		ids = append(ids, it.ID)
		if it.HarnessInstanceID != "" {
			in.HarnessInstanceID = it.HarnessInstanceID
		}
		if it.Model != "" {
			in.Model = it.Model
		}
		if it.ReasoningEffort != "" {
			in.ReasoningEffort = it.ReasoningEffort
		}
		if it.Workdir != "" {
			in.Workdir = it.Workdir
		}
		if it.RepoDir != "" {
			in.RepoDir = it.RepoDir
		}
		if it.BaseRef != "" {
			in.BaseRef = it.BaseRef
		}
		// A merged timer must never lose its read-only constraint to a later message.
		in.ReadOnly = in.ReadOnly || it.ReadOnly
		if it.ShowProcess != nil {
			in.ShowProcess = cloneBoolPtr(it.ShowProcess)
		}
		if it.PreferredNodeID != "" {
			in.PreferredNodeID = it.PreferredNodeID
		}
		if len(it.Selector.Requires) > 0 || len(it.Selector.Prefers) > 0 {
			in.Selector = it.Selector
		}
		if it.FallbackHarnesses != nil {
			in.FallbackHarnesses = it.FallbackHarnesses
		}
		if it.SourceChannel != "" {
			in.SourceChannel = it.SourceChannel
		}
		if it.SourceActor != "" {
			in.SourceActor = it.SourceActor
		}
		if it.SourceActorID != "" {
			in.SourceActorID = it.SourceActorID
		}
		if it.SourceMessageID != "" {
			in.SourceMessageID = it.SourceMessageID
		}
		if it.Origin != "" {
			in.Origin = it.Origin
		}
		// Preserve SenderTrust & Audience conservatively across coalesced inbox items:
		// any untrusted item taints the batch (rejected fail-closed on dispatch);
		// strictest audience wins (external_person > shared_group > owner_private).
		itOrigin := strings.TrimSpace(it.Origin)
		if itOrigin == "" && it.SourceChannel != "" && it.SourceChannel != "web" && it.SourceChannel != "frontdesk" {
			itOrigin = "channel"
		}
		if it.SenderTrust == domain.SenderTrustExternal || (itOrigin == "channel" && it.SenderTrust != domain.SenderTrustOwner) {
			in.SenderTrust = domain.SenderTrustExternal
		} else if in.SenderTrust != domain.SenderTrustExternal {
			if it.SenderTrust == domain.SenderTrustOwner {
				in.SenderTrust = domain.SenderTrustOwner
			} else if in.SenderTrust == "" && it.SenderTrust != "" {
				in.SenderTrust = it.SenderTrust
			}
		}
		in.Audience = strictestAudience(in.Audience, it.Audience)
		if len(it.Attachments) > 0 {
			in.Attachments = append(in.Attachments, it.Attachments...)
		}
	}
	if in.HarnessInstanceID == "" {
		in.HarnessInstanceID = "mock"
	}
	if len(items) == 1 {
		in.Prompt = items[0].Prompt
		in.Quoted = items[0].Quoted
		return in, items[0].Prompt, ids
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[合并了排队期间收到的 %d 条消息，请一并理解并统一回应]\n", len(items))
	for i, it := range items {
		line := strings.TrimSpace(formatTurnUserInputWithQuote(it.Prompt, it.Quoted))
		if len(it.Attachments) > 0 {
			tag := domain.DefaultPromptForAttachments(it.Attachments)
			if line == "" {
				line = tag
			} else {
				line = line + " " + tag
			}
		}
		fmt.Fprintf(&b, "\n%d. (%s) %s\n", i+1, it.CreatedAt.UTC().Format("15:04:05"), line)
	}
	merged := strings.TrimSpace(b.String())
	in.Prompt = merged
	return in, merged, ids
}

func (s *Service) scheduleForThread(
	ctx context.Context,
	scope domain.AuthScope,
	thread domain.Thread,
	linkedMatter *domain.Matter,
	prompt string,
	attachments []domain.InputAttachment,
	topoIn topologyScheduleInput,
	intent JointScheduleIntent,
	manualHarnessOverride bool,
	maskCtx *ChannelMaskWithDocs,
	maskFingerprint string,
	toolProfile string,
) (ScheduleResult, topologySchedulePlan, *JointScheduleResult, error) {
	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return ScheduleResult{}, topologySchedulePlan{}, nil, fmt.Errorf("engine.send_turn.list_nodes: %w", err)
	}
	health, err := s.store.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil {
		return ScheduleResult{}, topologySchedulePlan{}, nil, fmt.Errorf("engine.send_turn.list_health: %w", err)
	}
	mentionedNode := ""
	if strings.TrimSpace(topoIn.PreferredNodeID) == "" && strings.TrimSpace(topoIn.ExplicitNodeID) == "" && len(topoIn.RepoIDs) == 0 && strings.TrimSpace(prompt) != "" {
		if mentioned := MatchUniqueOnlineNodeMention(prompt, nodes); mentioned != "" {
			mentionedNode = mentioned
			topoIn.PreferredNodeID = mentioned
		}
	}
	topoPlan, topoErr := s.prepareTopologySchedule(ctx, scope, nodes, topoIn)
	if topoErr != nil {
		return ScheduleResult{}, topologySchedulePlan{}, nil, topoErr
	}
	if len(attachments) > 0 {
		topoPlan.req.NeedsAttachments = true
	}
	explicitJoint := intent.CapabilityID != "" || len(intent.PreferTags) > 0
	tryJoint := explicitJoint || (!manualHarnessOverride && topoIn.HarnessInstanceID == "")
	var profiles []domain.CapabilityProfile
	if tryJoint {
		var pErr error
		profiles, pErr = s.store.Capabilities().ListCapabilityProfiles(ctx, scope)
		if pErr != nil {
			return ScheduleResult{}, topologySchedulePlan{}, nil, fmt.Errorf("engine.send_turn.list_capabilities: %w", pErr)
		}
	}

	// Single warm-session affinity mechanism across all thread kinds (including main & masked threads):
	// never overrides CapabilityProfile routing or node filters, only scores eligible warm candidates inside ScheduleJoint/PickNode.
	if !manualHarnessOverride &&
		strings.TrimSpace(topoIn.HarnessInstanceID) == "" &&
		strings.TrimSpace(topoIn.ExplicitNodeID) == "" &&
		strings.TrimSpace(topoIn.PreferredNodeID) == "" &&
		mentionedNode == "" {
		if warmNode, warmHarness, warmModel := s.resolveWarmSessionAffinity(ctx, scope, thread, maskCtx, maskFingerprint, toolProfile, topoIn.ReadOnly, nodes, health, topoIn.Now); warmNode != "" {
			topoPlan.req.WarmSessionNodeID = warmNode
			intent.WarmSessionHarnessID = warmHarness
			intent.WarmSessionModel = warmModel
		}
	}

	if tryJoint {
		jRes, jErr := ScheduleJoint(nodes, health, profiles, topoPlan.req, intent)
		if jErr == nil && jRes.ChosenNode != nil {
			s.markCircuitHalfOpenIfExpired(ctx, scope, health, jRes.ChosenNode.ID, jRes.ResolvedHarness, topoIn.Now)
			return ScheduleResult{Chosen: jRes.ChosenNode, ChosenID: jRes.ChosenNode.ID}, topoPlan, &jRes, nil
		}
		if explicitJoint || !hasOnlineMockNode(nodes) {
			if auditPayload, mErr := json.Marshal(jRes); mErr == nil {
				matterID := ""
				if linkedMatter != nil {
					matterID = linkedMatter.ID
				}
				if aErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
					SpaceID:     thread.SpaceID,
					Visibility:  domain.VisibilityPrivate,
					Source:      "scheduler",
					Identity:    domain.IdentitySystem,
					Kind:        "decision.scheduler.rejected",
					ThreadID:    thread.ID,
					MatterID:    matterID,
					TraceID:     obs.GetCorrelation(ctx).TraceID,
					Summary:     "Joint scheduler found no eligible (node, capability): " + jErr.Error(),
					PayloadJSON: auditPayload,
					OccurredAt:  topoIn.Now,
				}); aErr != nil {
					obs.Logger(ctx).Warn("append turn joint scheduler rejection audit failed", "thread_id", thread.ID, "err", aErr)
				}
			}
			if len(attachments) > 0 && hasAttachmentCapRejectionJoint(jRes.Decisions) {
				return ScheduleResult{}, topoPlan, &jRes, fmt.Errorf("当前在线节点暂不支持附件能力（缺少 %s），请升级节点后重试: %w",
					domain.NodeCapInputAttachments, domain.ErrNodeCapabilityUnsupported)
			}
			return ScheduleResult{}, topoPlan, &jRes, fmt.Errorf("engine.send_turn.schedule_joint: %w", jErr)
		}
	}
	if topoPlan.req.HarnessInstanceID == "" {
		topoPlan.req.HarnessInstanceID = "mock"
	}
	schedRes, schedErr := PickNode(nodes, health, topoPlan.req)
	if schedErr != nil {
		auditPayload, mErr := json.Marshal(schedRes)
		if mErr == nil {
			matterID := ""
			if linkedMatter != nil {
				matterID = linkedMatter.ID
			}
			if aErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:     thread.SpaceID,
				Visibility:  domain.VisibilityPrivate,
				Source:      "scheduler",
				Identity:    domain.IdentitySystem,
				Kind:        "decision.scheduler.rejected",
				ThreadID:    thread.ID,
				MatterID:    matterID,
				TraceID:     obs.GetCorrelation(ctx).TraceID,
				Summary:     "Scheduler found no eligible node: " + schedErr.Error(),
				PayloadJSON: auditPayload,
				OccurredAt:  topoIn.Now,
			}); aErr != nil {
				obs.Logger(ctx).Warn("failed to append turn scheduler rejection audit", "err", aErr)
			}
		}
		if len(attachments) > 0 && hasAttachmentCapRejectionNode(schedRes.Decisions) {
			return schedRes, topoPlan, nil, fmt.Errorf("当前在线节点暂不支持附件能力（缺少 %s），请升级节点后重试: %w",
				domain.NodeCapInputAttachments, domain.ErrNodeCapabilityUnsupported)
		}
		return schedRes, topoPlan, nil, fmt.Errorf("engine.send_turn.pick_node: %w", schedErr)
	}
	s.markCircuitHalfOpenIfExpired(ctx, scope, health, schedRes.Chosen.ID, topoPlan.req.HarnessInstanceID, topoIn.Now)
	return schedRes, topoPlan, nil, nil
}

// resolveWarmSessionAffinity returns the freshest online parked (node, harness, model) tuple
// for thread matching its current mask, tool profile, and rw/ro mode. The returned hint is scored
// softly inside ScheduleJoint so CapabilityProfile membership and hard filters always win.
func (s *Service) resolveWarmSessionAffinity(
	ctx context.Context,
	scope domain.AuthScope,
	thread domain.Thread,
	maskCtx *ChannelMaskWithDocs,
	maskFingerprint string,
	toolProfile string,
	readOnly bool,
	nodes []domain.Node,
	health []domain.HarnessHealth,
	now time.Time,
) (nodeID, harnessID, model string) {
	sessions, err := s.store.Threads().ListThreadSessions(ctx, scope, thread.ID)
	if err != nil || len(sessions) == 0 {
		return "", "", ""
	}
	nodeByID := make(map[string]domain.Node, len(nodes))
	for _, n := range nodes {
		nodeByID[n.ID] = n
	}
	healthMap := indexHealth(health)
	poolCooling := coolingPools(health, now)

	var matched *domain.ThreadSession
	for i := range sessions {
		sess := sessions[i]
		if sess.MaskID != thread.OriginMaskID || sess.HarnessInstanceID == "" || sess.HarnessInstanceID == "mock" {
			continue
		}
		if readOnly != strings.HasPrefix(sess.WorkdirKey, "ro:") {
			continue
		}
		if !sessionMatchesFingerprint(sess, maskCtx, maskFingerprint, toolProfile) {
			continue
		}
		n, ok := nodeByID[sess.NodeID]
		if !ok || !domain.CanScheduleOnNode(n.State) {
			continue
		}
		if readOnly && !nodeSupportsPrincipalIsolation(n) {
			continue
		}
		if len(n.HarnessInstances) > 0 && !slices.Contains(n.HarnessInstances, sess.HarnessInstanceID) {
			continue
		}
		if hh, ok := healthMap[n.ID+"|"+sess.HarnessInstanceID]; ok {
			if isCooling(hh, now) || (hh.QuotaPool != "" && poolCooling[hh.QuotaPool]) {
				continue
			}
		}
		cp := sess
		matched = &cp
		break
	}
	if matched == nil {
		return "", "", ""
	}
	if runs, rErr := s.store.Runs().ListRunsByThread(ctx, scope, thread.ID); rErr == nil {
		for _, r := range slices.Backward(runs) {
			if r.State == domain.RunStateSucceeded && r.NodeID == matched.NodeID && r.HarnessInstanceID == matched.HarnessInstanceID && r.ParkedSessionID == matched.NativeSessionID {
				model = strings.TrimSpace(r.Model)
				break
			}
		}
	}
	return matched.NodeID, matched.HarnessInstanceID, model
}

func resolveThreadToolProfile(thread domain.Thread, maskCtx *ChannelMaskWithDocs) string {
	if thread.Kind == domain.ThreadKindMain && thread.OriginMaskID == "" {
		return domain.ToolProfileAdmin
	}
	if maskCtx != nil && hasAnyAdminTool(maskCtx.Mask.AllowedTools) {
		return domain.ToolProfileAdmin
	}
	return domain.ToolProfileStandard
}

func hasAnyAdminTool(tools []string) bool {
	for _, t := range tools {
		switch strings.TrimSpace(t) {
		case "alex_list_projects",
			"alex_list_repositories",
			"alex_inspect_node_path",
			"alex_probe_repo_remote",
			"alex_list_channels",
			"alex_create_project",
			"alex_register_repository",
			"alex_link_project_repository",
			"alex_unlink_project_repository",
			"alex_verify_repo_binding",
			"alex_update_channel_routing":
			return true
		}
	}
	return false
}

func claimChannelForOrigin(sourceChannel, origin string) string {
	if origin == "event_rule" {
		return "event_rule:" + sourceChannel
	}
	return sourceChannel
}

func computePrincipalActorScope(origin, sourceChannel, actorKey string) string {
	switch origin {
	case "event_rule":
		sum := sha256.Sum256([]byte("rule:" + sourceChannel + ":" + actorKey))
		return "rule_" + hex.EncodeToString(sum[:])[:16]
	case "timer":
		if sourceChannel == "timer" && (actorKey == "" || actorKey == "timer") {
			return "timer"
		}
	}
	if sourceChannel == "" || sourceChannel == "web" || sourceChannel == "frontdesk" {
		if actorKey == "" {
			return "owner"
		}
	}
	if sourceChannel == "timer" {
		return "timer"
	}
	sum := sha256.Sum256([]byte(sourceChannel + ":" + actorKey))
	return "actor_" + hex.EncodeToString(sum[:])[:16]
}

// resolveInitialWorktreeScope assigns a durable worktree_scope once for a thread.
// For existing in-flight Matters that already ran under pre-W1.2 Node rules (which keyed
// worktrees by MatterID), it preserves linkedMatter.ID so dirty worktrees are never orphaned on upgrade.
func (s *Service) resolveInitialWorktreeScope(ctx context.Context, scope domain.AuthScope, thread domain.Thread, linkedMatter *domain.Matter) string {
	if linkedMatter != nil {
		if thread.Kind == domain.ThreadKindMatter && thread.LastTurnAt == nil {
			return linkedMatter.ID
		}
		if prevRuns, err := s.store.Runs().ListRunsByThread(ctx, scope, thread.ID); err == nil {
			for _, r := range slices.Backward(prevRuns) {
				if r.WorktreeScope != "" {
					return r.WorktreeScope
				}
				if r.RepoDir != "" || r.WorktreePath != "" {
					if r.MatterID != "" {
						return r.MatterID
					}
					return thread.ID
				}
			}
		}
		return linkedMatter.ID
	}
	return thread.ID
}

func computeMaskSessionFingerprint(staticL0 string, maskCtx *ChannelMaskWithDocs, toolProfile string, audience domain.Audience) string {
	aud := domain.NormalizeAudience(audience)
	if aud == "" {
		aud = domain.AudienceOwnerPrivate
	}
	var b strings.Builder
	b.Grow(160)
	fmt.Fprintf(&b, "contract=a10\nprofile=%s\naudience=%s\n", toolProfile, aud)
	if maskCtx != nil {
		m := maskCtx.Mask
		tools := slices.Clone(m.AllowedTools)
		slices.Sort(tools)
		fmt.Fprintf(&b, "mask=%s\nvis=%s\nrestricted=%t\nro=%t\ntools=%s\nl0=%s\n",
			m.ID, m.Visibility, m.AllowedToolsRestricted, m.ReadOnlyDefault, strings.Join(tools, ","), staticL0)
	} else {
		b.WriteString("unmasked\n")
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])[:32]
}

// resolveTurnTrustAndAudience enforces Hub-authoritative sender trust admission and normalizes
// (origin, sourceChannel, senderTrust, audience). Channel and unknown origins fail closed unless
// SenderTrustOwner was explicitly verified by Hub.
func resolveTurnTrustAndAudience(in SendThreadTurnInput, linkedMatter *domain.Matter) (origin, sourceChannel string, trust domain.SenderTrust, audience domain.Audience, err error) {
	sourceChannel = strings.TrimSpace(in.SourceChannel)
	if sourceChannel == "" {
		sourceChannel = "web"
	}
	origin = strings.TrimSpace(in.Origin)
	if origin == "" {
		if sourceChannel == "web" || sourceChannel == "frontdesk" {
			origin = "web"
		} else {
			origin = "channel"
		}
	}
	switch origin {
	case "web", "frontdesk", "api":
		switch in.SenderTrust {
		case "", domain.SenderTrustOwner:
			trust = domain.SenderTrustOwner
		case domain.SenderTrustSystem:
			trust = domain.SenderTrustSystem
		case domain.SenderTrustExternal:
			return "", "", "", "", fmt.Errorf("external sender cannot invoke %s turn: %w", origin, domain.ErrUntrustedSender)
		default:
			return "", "", "", "", fmt.Errorf("invalid sender trust %q for %s turn: %w", in.SenderTrust, origin, domain.ErrUntrustedSender)
		}
	case "timer", "system", "delegation", "event_rule":
		switch in.SenderTrust {
		case "", domain.SenderTrustSystem:
			trust = domain.SenderTrustSystem
		case domain.SenderTrustOwner:
			trust = domain.SenderTrustOwner
		case domain.SenderTrustExternal:
			return "", "", "", "", fmt.Errorf("untrusted external sender cannot trigger %s turn: %w", origin, domain.ErrUntrustedSender)
		default:
			return "", "", "", "", fmt.Errorf("invalid sender trust %q for %s turn: %w", in.SenderTrust, origin, domain.ErrUntrustedSender)
		}
	case "channel":
		if in.SenderTrust != domain.SenderTrustOwner {
			return "", "", "", "", fmt.Errorf("untrusted channel sender (trust=%q): %w", in.SenderTrust, domain.ErrUntrustedSender)
		}
		trust = domain.SenderTrustOwner
	default:
		if in.SenderTrust != domain.SenderTrustOwner {
			return "", "", "", "", fmt.Errorf("untrusted origin %q (trust=%q): %w", origin, in.SenderTrust, domain.ErrUntrustedSender)
		}
		trust = domain.SenderTrustOwner
	}

	audience = domain.NormalizeAudience(in.Audience)
	if audience == "" && linkedMatter != nil {
		audience = domain.NormalizeAudience(linkedMatter.Audience)
	}
	if audience == "" {
		audience = domain.AudienceOwnerPrivate
	}
	return origin, sourceChannel, trust, audience, nil
}

func strictestAudience(a, b domain.Audience) domain.Audience {
	rank := func(aud domain.Audience) int {
		switch domain.NormalizeAudience(aud) {
		case domain.AudienceExternalPerson:
			return 3
		case domain.AudienceSharedGroup:
			return 2
		case domain.AudienceOwnerPrivate:
			return 1
		}
		return 0
	}
	if rank(b) > rank(a) {
		return domain.NormalizeAudience(b)
	}
	return domain.NormalizeAudience(a)
}

func isTurnTrustedForRetry(t domain.Turn) (domain.SenderTrust, bool) {
	if t.SenderTrust == domain.SenderTrustExternal {
		return "", false
	}
	origin := strings.TrimSpace(t.Origin)
	if origin == "" && t.SourceChannel != "" && t.SourceChannel != "web" && t.SourceChannel != "frontdesk" {
		origin = "channel"
	}
	switch origin {
	case "channel":
		if t.SenderTrust != domain.SenderTrustOwner {
			return "", false
		}
		return domain.SenderTrustOwner, true
	case "timer", "system", "delegation", "event_rule":
		if t.SenderTrust == domain.SenderTrustOwner {
			return domain.SenderTrustOwner, true
		}
		return domain.SenderTrustSystem, true
	case "web", "frontdesk", "api", "":
		if t.SenderTrust == domain.SenderTrustSystem {
			return domain.SenderTrustSystem, true
		}
		return domain.SenderTrustOwner, true
	default:
		if t.SenderTrust == domain.SenderTrustOwner {
			return domain.SenderTrustOwner, true
		}
		return "", false
	}
}

func sessionWorkspaceKey(baseKey, sourceChannel, actorKey string, readOnly bool) string {
	k := domain.ActorWorkspaceKey(baseKey, sourceChannel, actorKey)
	if readOnly {
		return "ro:" + k
	}
	return k
}

func nodeSupportsPrincipalIsolation(n domain.Node) bool {
	return slices.Contains(n.Capabilities, domain.NodeCapPrincipalIsolation)
}

func sessionMatchesFingerprint(sess domain.ThreadSession, maskCtx *ChannelMaskWithDocs, maskFingerprint, toolProfile string) bool {
	if sess.ToolProfile != "" && toolProfile != "" && sess.ToolProfile != toolProfile {
		return false
	}
	if sess.MaskFingerprint != "" {
		return sess.MaskFingerprint == maskFingerprint
	}
	if maskCtx != nil && sess.UpdatedAt.Before(maskCtx.Mask.UpdatedAt) {
		return false
	}
	return true
}

func (s *Service) resolveResumableSession(
	ctx context.Context,
	scope domain.AuthScope,
	threadID string,
	sess domain.ThreadSession,
	workdirKey string,
	readOnly bool,
) (nativeSessionID, usageBaseID, interveningDelta string, err error) {
	latest, err := s.store.Threads().LatestCompletedRunID(ctx, scope, threadID)
	if err != nil {
		return "", "", "", err
	}
	if latest == "" {
		return sess.NativeSessionID, "", "", nil
	}
	prev, err := s.store.Runs().GetRun(ctx, scope, latest)
	if err != nil {
		return "", "", "", err
	}
	matchesTuple := func(r domain.Run) bool {
		return r.ThreadID == threadID &&
			r.NodeID == sess.NodeID &&
			r.HarnessInstanceID == sess.HarnessInstanceID &&
			r.NativeWorkspaceKey() == workdirKey &&
			r.ReadOnly == readOnly &&
			r.ParkedSessionID == sess.NativeSessionID
	}
	var baseRun domain.Run
	if matchesTuple(prev) {
		baseRun = prev
	} else {
		// Another run happened after this session (e.g. a read-only lookup or a different repo).
		// Resume safely if ONLY read-only runs / system receipts intervened; cold-start if a
		// writable run intervened in a different workspace (preserving Repo A->B->A safety).
		runs, rErr := s.store.Runs().ListRunsByThread(ctx, scope, threadID)
		if rErr != nil {
			return "", "", "", rErr
		}
		baseIdx := -1
		for i := len(runs) - 1; i >= 0; i-- {
			if runs[i].State == domain.RunStateSucceeded && matchesTuple(runs[i]) {
				baseIdx = i
				baseRun = runs[i]
				break
			}
		}
		if baseIdx < 0 {
			return "", "", "", nil
		}
		for _, r := range runs[baseIdx+1:] {
			if r.State != domain.RunStateSucceeded {
				continue
			}
			if !r.ReadOnly && r.NativeWorkspaceKey() != workdirKey {
				return "", "", "", nil
			}
		}
	}
	delta, overflow, dErr := s.buildInterveningTurnsDelta(ctx, scope, threadID, baseRun.TurnID)
	if dErr != nil {
		return "", "", "", dErr
	}
	if overflow {
		// Too many or too large intervening turns to inject intact: cold-start cleanly instead of silently dropping newer context.
		return "", "", "", nil
	}
	return sess.NativeSessionID, baseRun.ID, delta, nil
}

func (s *Service) buildInterveningTurnsDelta(ctx context.Context, scope domain.AuthScope, threadID, baseTurnID string) (string, bool, error) {
	if baseTurnID == "" {
		return "", false, nil
	}
	baseTurn, err := s.store.Threads().GetTurn(ctx, scope, baseTurnID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	recent, err := s.store.Threads().ListRecentCompletedTurns(ctx, scope, threadID, defaultTurnHistoryLimit+1)
	if err != nil {
		return "", false, err
	}
	if len(recent) > defaultTurnHistoryLimit && recent[0].Seq > baseTurn.Seq {
		return "", true, nil
	}
	var entries []string
	remaining := defaultForkSnapshotMaxChars
	const maxReplayedQuotes = 3
	// Count backwards which turns get quote expansion so only the most recent 3 quoted turns expand.
	quotedAllowed := make(map[string]bool, maxReplayedQuotes)
	for _, t := range slices.Backward(recent) {
		if t.Seq <= baseTurn.Seq || t.Quoted.IsEmpty() {
			continue
		}
		quotedAllowed[t.ID] = true
		if len(quotedAllowed) >= maxReplayedQuotes {
			break
		}
	}
	for _, t := range recent {
		if t.Seq <= baseTurn.Seq {
			continue
		}
		if t.TriageMetaJSON != "" {
			var meta domain.TurnTriageMeta
			if uErr := json.Unmarshal([]byte(t.TriageMetaJSON), &meta); uErr == nil && len(meta.GoalRefs) > 0 {
				continue
			}
		}
		var b strings.Builder
		var q *domain.QuotedMessage
		if quotedAllowed[t.ID] {
			q = t.Quoted
		}
		userTxt := strings.TrimSpace(formatTurnUserInputWithQuote(t.UserText, q))
		reply := strings.TrimSpace(t.AssistantText)
		if t.Origin == "system" && userTxt == "" && reply != "" {
			fmt.Fprintf(&b, "[System Milestone] %s", reply)
		} else {
			if userTxt != "" {
				fmt.Fprintf(&b, "User: %s\n", userTxt)
			}
			if reply != "" {
				fmt.Fprintf(&b, "Assistant: %s", reply)
			}
		}
		line := strings.TrimSpace(b.String())
		if line == "" {
			continue
		}
		rLen := len([]rune(line))
		if rLen > remaining {
			return "", true, nil
		}
		remaining -= rLen
		entries = append(entries, line)
	}
	if len(entries) == 0 {
		return "", false, nil
	}
	return "[Intervening Turns]\n" + strings.Join(entries, "\n\n"), false, nil
}

func hasAttachmentCapRejectionJoint(decisions []JointCandidateDecision) bool {
	want := "missing_capability:" + domain.NodeCapInputAttachments
	for _, d := range decisions {
		if !d.Eligible && d.Reason == want {
			return true
		}
	}
	return false
}

func hasAttachmentCapRejectionNode(decisions []CandidateDecision) bool {
	want := "missing_capability:" + domain.NodeCapInputAttachments
	for _, d := range decisions {
		if !d.Eligible && d.Reason == want {
			return true
		}
	}
	return false
}

func hasOnlineMockNode(nodes []domain.Node) bool {
	for _, n := range nodes {
		if !domain.CanScheduleOnNode(n.State) {
			continue
		}
		if len(n.HarnessInstances) == 0 || slices.Contains(n.HarnessInstances, "mock") {
			return true
		}
	}
	return false
}

// BuildTurnColdStartPrompt deterministically injects an optional linked Matter ContextPack plus
// the newest completed Turns (both user prompt and assistant reply) fitting within maxChars when
// starting without a parked native CLI session.
func BuildTurnColdStartPrompt(pack *domain.ContextPack, recentTurns []domain.Turn, prompt string, maxChars int) string {
	var sections []string
	if pack != nil {
		// Front-desk matter creation copies the first request verbatim into Intent.
		// Keep the user block and every other contract field.
		snapshot := *pack
		if len(recentTurns) == 0 && snapshot.Intent == prompt {
			snapshot.Intent = ""
		}
		prefix := BuildRunPrompt(snapshot, "")
		prefix = strings.TrimSuffix(prefix, "\n[Task]\n")
		if trimmed := strings.TrimSpace(prefix); trimmed != "" {
			sections = append(sections, trimmed)
		}
	}
	if len(recentTurns) > 0 && maxChars > 0 {
		remaining := maxChars
		var selected []string
		expandedQuotes := 0
		const maxColdStartQuotes = 3
		for _, t := range slices.Backward(recentTurns) {

			// Goal receipts are rendered from the current revision when relevant, never replayed as generic history.
			if t.TriageMetaJSON != "" {
				var meta domain.TurnTriageMeta
				if err := json.Unmarshal([]byte(t.TriageMetaJSON), &meta); err == nil && len(meta.GoalRefs) > 0 {
					continue
				}
			}
			var block strings.Builder
			var q *domain.QuotedMessage
			if !t.Quoted.IsEmpty() && expandedQuotes < maxColdStartQuotes {
				q = t.Quoted
				expandedQuotes++
			}
			userTxt := strings.TrimSpace(formatTurnUserInputWithQuote(t.UserText, q))
			reply := strings.TrimSpace(t.AssistantText)
			if t.Origin == "system" && userTxt == "" && reply != "" {
				fmt.Fprintf(&block, "[System Milestone] %s\n", reply)
			} else {
				if userTxt != "" {
					fmt.Fprintf(&block, "User: %s\n", userTxt)
				}
				if reply != "" {
					fmt.Fprintf(&block, "Assistant: %s\n", reply)
				}
			}
			entry := block.String()
			rLen := len([]rune(entry))
			if rLen > remaining {
				if len(selected) == 0 && remaining > 64 {
					selected = append(selected, truncateRunes(entry, remaining))
				}
				break
			}
			remaining -= rLen
			selected = append(selected, entry)
		}
		slices.Reverse(selected)
		if len(selected) > 0 {
			sections = append(sections, "[Recent Conversation]\n"+strings.TrimSpace(strings.Join(selected, "\n")))
		}
	}
	if len(sections) == 0 {
		return prompt
	}
	return strings.Join(sections, "\n\n") + "\n\n[User]\n" + prompt
}

func (s *Service) buildColdStartTurnPrompt(
	ctx context.Context,
	scope domain.AuthScope,
	thread domain.Thread,
	inlineMaskCtx *ChannelMaskWithDocs,
	linkedPack *domain.ContextPack,
	prompt string,
	audience domain.Audience,
) (string, error) {
	recent, err := s.store.Threads().ListRecentCompletedTurns(ctx, scope, thread.ID, defaultTurnHistoryLimit)
	if err != nil {
		return "", err
	}
	effectivePrompt := BuildTurnColdStartPrompt(linkedPack, recent, prompt, defaultTurnHistoryMaxChars)
	if inlineMaskCtx != nil {
		if preamble := BuildL0StaticContext(domain.OwnerProfile{}, inlineMaskCtx, true, audience); preamble != "" {
			effectivePrompt = preamble + "\n\n" + effectivePrompt
		}
	}
	return effectivePrompt, nil
}

func (s *Service) refineUnlockedThreadTitle(ctx context.Context, scope domain.AuthScope, th domain.Thread, run domain.Run, now time.Time) {
	gen := s.resolveTextGenerator(ctx, scope, s.TriageConfig())
	if gen == nil {
		return
	}
	var b strings.Builder
	if p := strings.TrimSpace(run.Prompt); p != "" {
		fmt.Fprintf(&b, "User request: %s\n", truncateRunes(p, 700))
	}
	if sum := strings.TrimSpace(stripMarkdownSyntax(run.Summary)); sum != "" {
		fmt.Fprintf(&b, "Outcome: %s\n", truncateRunes(sum, 500))
	}
	if b.Len() == 0 {
		return
	}
	title, byLLM := s.generateTitleWithFallback(ctx, gen, b.String())
	if !byLLM || title == "" || title == th.Title {
		return
	}
	th.Title = title
	th.TitleLocked = true
	th.UpdatedAt = now
	if err := s.store.Threads().UpdateThread(ctx, scope, th); err != nil {
		obs.Logger(ctx).Debug("auto-refine thread title failed", "thread_id", th.ID, "err", err)
		return
	}
	if m, ok, mErr := s.store.Matters().GetMatterByThread(ctx, scope, th.ID); mErr == nil && ok {
		if uErr := s.store.Matters().UpdateMatterTitle(ctx, scope, m.ID, title, now); uErr != nil {
			obs.Logger(ctx).Debug("auto-refine linked matter title failed", "matter_id", m.ID, "err", uErr)
		}
	}
	s.notifyThreadUpdated(scope.TenantID, th)
}

func stripMarkdownSyntax(s string) string {
	out := strings.TrimSpace(s)
	if out == "" {
		return ""
	}
	for {
		openIdx := strings.IndexByte(out, '[')
		if openIdx < 0 {
			break
		}
		midIdx := strings.Index(out[openIdx:], "](")
		if midIdx < 0 {
			break
		}
		midIdx += openIdx
		closeIdx := strings.IndexByte(out[midIdx+2:], ')')
		if closeIdx < 0 {
			break
		}
		closeIdx += midIdx + 2
		label := out[openIdx+1 : midIdx]
		out = out[:openIdx] + label + out[closeIdx+1:]
	}
	out = strings.NewReplacer("**", "", "__", "", "`", "", "~~", "").Replace(out)
	return strings.TrimSpace(out)
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func isStaleSessionError(errMsg string) bool {
	lower := strings.ToLower(strings.TrimSpace(errMsg))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "no conversation found") ||
		strings.Contains(lower, "no such session") ||
		strings.Contains(lower, "session does not exist") ||
		strings.Contains(lower, "conversation does not exist") ||
		strings.Contains(lower, "no rollout found") ||
		strings.Contains(lower, "thread/resume failed") {
		return true
	}
	return strings.Contains(lower, "not found") &&
		(strings.Contains(lower, "conversation") || strings.Contains(lower, "session") || strings.Contains(lower, "thread"))
}

func (s *Service) handleTurnRunTerminal(ctx context.Context, scope domain.AuthScope, run domain.Run) {
	now := s.now()
	if run.State == domain.RunStateSucceeded {
		s.recoverCircuitHealthy(ctx, scope, run.NodeID, run.HarnessInstanceID, now)
		if run.ThreadID != "" {
			if statusText := strings.TrimSpace(stripMarkdownSyntax(run.Summary)); statusText != "" && statusText != "agy turn completed" {
				if uErr := s.store.Threads().UpdateThreadStatusLine(ctx, scope, run.ThreadID, truncateRunes(strings.ReplaceAll(statusText, "\n", " "), 64), now); uErr != nil {
					obs.Logger(ctx).Debug("update thread status_line on terminal failed", "thread_id", run.ThreadID, "err", uErr)
				}
			}
			if th, tErr := s.store.Threads().GetThread(ctx, scope, run.ThreadID); tErr == nil && !th.TitleLocked && th.Kind != domain.ThreadKindMain {
				s.refineUnlockedThreadTitle(ctx, scope, th, run, now)
			}
		}
		isLookup := strings.HasPrefix(strings.TrimPrefix(run.NativeWorkspaceKey(), "ro:"), lookupWorkspacePrefix)
		canPark := !isLookup && !run.ReadOnly
		if !isLookup && run.ReadOnly && run.NodeID != "" {
			if nRec, nErr := s.store.Nodes().GetNode(ctx, scope, run.NodeID); nErr == nil && nodeSupportsPrincipalIsolation(nRec) {
				canPark = true
			}
		}
		if canPark && run.ParkedSessionID != "" && run.ThreadID != "" {
			maskID := ""
			if th, tErr := s.store.Threads().GetThread(ctx, scope, run.ThreadID); tErr == nil {
				maskID = th.OriginMaskID
			}
			if err := s.store.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{
				ThreadID:          run.ThreadID,
				MaskID:            maskID,
				NodeID:            run.NodeID,
				HarnessInstanceID: run.HarnessInstanceID,
				WorkdirKey:        run.NativeWorkspaceKey(),
				NativeSessionID:   run.ParkedSessionID,
				MaskFingerprint:   run.MaskFingerprint,
				ToolProfile:       run.ToolProfile,
				UpdatedAt:         now,
			}); err != nil {
				obs.Logger(ctx).Warn("upsert thread session on terminal failed", "thread_id", run.ThreadID, "run_id", run.ID, "err", err)
			}
		}
		if !s.drainThreadInbox(ctx, scope, run.ThreadID) {
			s.completeDerivedMatterTurnMilestone(ctx, scope, run, now)
		}
		return
	}
	if (run.State == domain.RunStateFailedFatal || run.State == domain.RunStateFailedTransient) &&
		(run.ResumeRequested == nil || *run.ResumeRequested) && run.ParkedSessionID != "" && run.ThreadID != "" &&
		(isStaleSessionError(run.ErrorMessage) || isStaleSessionError(run.Summary)) {
		if s.evictStaleSessionAndRetryTurn(ctx, scope, run, now) {
			return
		}
	}
	isRateLimit := run.State == domain.RunStateFailedTransient && run.ErrorCode == "rate_limited"
	if run.State != domain.RunStateFailedQuota && !isRateLimit {
		s.updateThreadStatusLineOnNonSuccess(ctx, scope, run, now)
		if !s.drainThreadInbox(ctx, scope, run.ThreadID) && run.State != domain.RunStateCanceled {
			s.failDerivedMatterTurnMilestone(ctx, scope, run, now)
		}
		return
	}
	cooldown := 15 * time.Minute
	cState := domain.CircuitStateQuotaExhausted
	if isRateLimit {
		cooldown = 2 * time.Minute
		cState = domain.CircuitStateRateLimited
	}
	until := now.Add(cooldown)
	if err := s.tripHarnessCircuit(ctx, scope, run.NodeID, run.HarnessInstanceID, cState, &until, run.ErrorMessage, now); err != nil {
		obs.Logger(ctx).Warn("trip harness circuit for turn run failed", "run_id", run.ID, "err", err)
	}
	isLookupInterrupted := strings.HasPrefix(strings.TrimPrefix(run.NativeWorkspaceKey(), "ro:"), lookupWorkspacePrefix)
	canParkInterrupted := !isLookupInterrupted && !run.ReadOnly
	if !isLookupInterrupted && run.ReadOnly && run.NodeID != "" {
		if nRec, nErr := s.store.Nodes().GetNode(ctx, scope, run.NodeID); nErr == nil && nodeSupportsPrincipalIsolation(nRec) {
			canParkInterrupted = true
		}
	}
	if canParkInterrupted && run.ParkedSessionID != "" && run.ThreadID != "" {
		maskID := ""
		if th, tErr := s.store.Threads().GetThread(ctx, scope, run.ThreadID); tErr == nil {
			maskID = th.OriginMaskID
		}
		if err := s.store.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{
			ThreadID:          run.ThreadID,
			MaskID:            maskID,
			NodeID:            run.NodeID,
			HarnessInstanceID: run.HarnessInstanceID,
			WorkdirKey:        run.NativeWorkspaceKey(),
			NativeSessionID:   run.ParkedSessionID,
			MaskFingerprint:   run.MaskFingerprint,
			ToolProfile:       run.ToolProfile,
			UpdatedAt:         now,
		}); err != nil {
			obs.Logger(ctx).Warn("park interrupted turn session failed", "thread_id", run.ThreadID, "run_id", run.ID, "err", err)
		}
	}
	profiles, _ := s.store.Capabilities().ListCapabilityProfiles(ctx, scope) //nolint:errcheck // best-effort load; falls back to legacy fallback list when empty
	useJointFallback := run.HarnessInstanceID != "mock" && (hasConfiguredRoleModels(profiles) || (strings.TrimSpace(run.Model) != "" && hasEnabledCapabilityProfiles(profiles)))
	fallbacks := filterFallbacks(run.FallbackHarnesses, run.HarnessInstanceID)
	if !useJointFallback && len(fallbacks) == 0 {
		s.updateThreadStatusLineOnNonSuccess(ctx, scope, run, now)
		if s.onTurnTerminal != nil {
			s.onTurnTerminal(scope.TenantID, run)
		}
		if !s.drainThreadInbox(ctx, scope, run.ThreadID) {
			s.failDerivedMatterTurnMilestone(ctx, scope, run, now)
		}
		return
	}
	if !s.retryTurnOnFallback(ctx, scope, run, fallbacks, profiles, useJointFallback, now) {
		s.updateThreadStatusLineOnNonSuccess(ctx, scope, run, now)
		if s.onTurnTerminal != nil {
			s.onTurnTerminal(scope.TenantID, run)
		}
		if !s.drainThreadInbox(ctx, scope, run.ThreadID) {
			s.failDerivedMatterTurnMilestone(ctx, scope, run, now)
		}
	}
}

func (s *Service) updateThreadStatusLineOnNonSuccess(ctx context.Context, scope domain.AuthScope, run domain.Run, now time.Time) {
	if run.ThreadID == "" {
		return
	}
	// Do not overwrite status_line if another run on this thread or matter is still active.
	if runs, err := s.store.Runs().ListRunsByThread(ctx, scope, run.ThreadID); err == nil {
		for _, r := range runs {
			if r.ID != run.ID && domain.IsActiveRunState(r.State) {
				return
			}
		}
	}
	if run.MatterID != "" {
		if runs, err := s.store.Runs().ListRunsByMatter(ctx, scope, run.MatterID); err == nil {
			for _, r := range runs {
				if r.ID != run.ID && domain.IsActiveRunState(r.State) {
					return
				}
			}
		}
		if steps, err := s.store.Runs().ListStepsByMatter(ctx, scope, run.MatterID); err == nil && len(steps) > 0 {
			var done, active, halted int
			for _, st := range steps {
				switch st.State {
				case domain.StepStateSucceeded, domain.StepStateSkipped:
					done++
				case domain.StepStatePending, domain.StepStateReady, domain.StepStateRunning, domain.StepStateBlocked:
					active++
				case domain.StepStateFailed, domain.StepStateCanceled:
					halted++
				}
			}
			if active > 0 {
				return
			}
			if halted > 0 {
				s.setThreadStatusLineBestEffort(ctx, scope, run.ThreadID, fmt.Sprintf("推进计划已中断（%d/%d 已完成，可点击恢复）", done, len(steps)), now)
				return
			}
		}
	}
	var statusLine string
	switch run.State {
	case domain.RunStateCanceled:
		statusLine = "本轮执行已取消（可补充指令继续）"
	case domain.RunStateFailedQuota:
		statusLine = "额度受限，等待处理"
	case domain.RunStateFailedTransient, domain.RunStateFailedFatal:
		if msg := strings.TrimSpace(stripMarkdownSyntax(run.ErrorMessage)); msg != "" {
			statusLine = truncateRunes("执行失败："+strings.ReplaceAll(msg, "\n", " "), 64)
		} else {
			statusLine = "最近一轮执行失败，可重试或补充指令"
		}
	case domain.RunStateQueued, domain.RunStateDispatching, domain.RunStateRunning, domain.RunStateAwaitingApproval, domain.RunStateCancelling, domain.RunStateSucceeded, domain.RunStateOutcomeUnknown:
		return
	}
	if statusLine != "" {
		s.setThreadStatusLineBestEffort(ctx, scope, run.ThreadID, statusLine, now)
	}
}

// evictStaleSessionAndRetryTurn deletes a missing/expired native CLI session from thread_sessions
// and dispatches a single cold-start retry on the same Turn (ParkedSessionID=""), preventing loops.
func (s *Service) evictStaleSessionAndRetryTurn(ctx context.Context, scope domain.AuthScope, failedRun domain.Run, now time.Time) bool {
	thread, err := s.store.Threads().GetThread(ctx, scope, failedRun.ThreadID)
	if err != nil {
		return false
	}
	workdirKey := failedRun.NativeWorkspaceKey()
	if dErr := s.store.Threads().DeleteThreadSession(ctx, scope, failedRun.ThreadID, thread.OriginMaskID, failedRun.NodeID, failedRun.HarnessInstanceID, workdirKey); dErr != nil {
		obs.Logger(ctx).Warn("evict stale thread session failed", "thread_id", failedRun.ThreadID, "session_id", failedRun.ParkedSessionID, "err", dErr)
	}
	if thread.OriginMaskID != "" {
		if dErr := s.store.Threads().DeleteThreadSession(ctx, scope, failedRun.ThreadID, "", failedRun.NodeID, failedRun.HarnessInstanceID, workdirKey); dErr != nil {
			obs.Logger(ctx).Debug("evict legacy unscoped thread session failed", "thread_id", failedRun.ThreadID, "err", dErr)
		}
	}

	source, sourceErr := s.store.Threads().GetTurn(ctx, scope, failedRun.TurnID)
	if sourceErr != nil {
		return false
	}
	retryTrust, trusted := isTurnTrustedForRetry(source)
	if !trusted {
		obs.Logger(ctx).Warn("refused cold-start retry for untrusted turn", "turn_id", failedRun.TurnID, "origin", source.Origin, "sender_trust", source.SenderTrust)
		return false
	}

	var linkedPack *domain.ContextPack
	var linkedAudience domain.Audience
	var packJSON []byte
	if failedRun.MatterID != "" {
		if m, mErr := s.store.Matters().GetMatter(ctx, scope, failedRun.MatterID); mErr == nil {
			linkedPack = &m.ContextPack
			linkedAudience = m.Audience
			packJSON, _ = json.Marshal(m.ContextPack) //nolint:errcheck // best-effort context attachment during cold-start retry
		}
	}
	retryAudience := domain.NormalizeAudience(source.Audience)
	if retryAudience == "" {
		retryAudience = domain.NormalizeAudience(linkedAudience)
	}
	if retryAudience == "" {
		retryAudience = domain.AudienceOwnerPrivate
	}
	maskCtx, _ := s.resolveThreadMask(ctx, scope, thread.OriginMaskID) //nolint:errcheck // best-effort mask context on cold-start retry
	var staticL0 string
	var inlineMaskCtx *ChannelMaskWithDocs
	if failedRun.HarnessInstanceID != "mock" {
		staticL0 = s.buildL0StaticContext(ctx, scope, maskCtx, true, retryAudience)
	} else {
		inlineMaskCtx = maskCtx
	}
	effectivePrompt, pErr := s.buildColdStartTurnPrompt(ctx, scope, thread, inlineMaskCtx, linkedPack, failedRun.Prompt, retryAudience)
	if pErr != nil {
		effectivePrompt = failedRun.Prompt
	}
	if goals, goalErr := s.retryGoalContext(ctx, scope, thread, failedRun); goalErr == nil {
		effectivePrompt += goals
	} else {
		return false
	}
	if failedRun.HarnessInstanceID != "mock" {
		retrySrcChannel := fallbackTitleStr(source.SourceChannel, thread.SourceChannel)
		retrySrcActor := fallbackTitleStr(source.SourceActor, thread.SourceActor)
		if l3Tail := s.buildL3TurnMetaTail(ctx, scope, now, retrySrcChannel, retrySrcActor, thread.SpaceID, failedRun.NodeID, retryTrust, source.Origin, retryAudience); l3Tail != "" {
			effectivePrompt = strings.TrimRight(effectivePrompt, "\n") + "\n\n" + l3Tail
		}
	}

	nextRun := domain.Run{
		ColdRetry:       true,
		ResumeRequested: new(false), SessionWorkspace: failedRun.SessionWorkspace,
		ID:                domain.NewID(),
		TenantID:          scope.TenantID,
		MatterID:          failedRun.MatterID,
		ThreadID:          failedRun.ThreadID,
		TurnID:            failedRun.TurnID,
		NodeID:            failedRun.NodeID,
		HarnessInstanceID: failedRun.HarnessInstanceID,
		Model:             failedRun.Model,
		ReasoningEffort:   failedRun.ReasoningEffort,
		Workdir:           failedRun.Workdir,
		RepoDir:           failedRun.RepoDir,
		BaseRef:           failedRun.BaseRef,
		WorktreeScope:     failedRun.WorktreeScope,
		MaskFingerprint:   failedRun.MaskFingerprint,
		ToolProfile:       failedRun.ToolProfile,
		ReadOnly:          failedRun.ReadOnly,
		FallbackHarnesses: failedRun.FallbackHarnesses,
		TraceID:           failedRun.TraceID,
		Prompt:            failedRun.Prompt,
		State:             domain.RunStateQueued,
		Attachments:       failedRun.Attachments,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	principalActor := computePrincipalActorScope(source.Origin, source.SourceChannel, domain.EffectiveActorKey(source.SourceActorID, source.SourceActor))
	var retryPlan topologySchedulePlan
	var retryMounts []domain.MountedRepoSpec
	var retryRemotes []domain.RemoteRepoHint
	if strings.HasPrefix(strings.TrimPrefix(workdirKey, "ro:"), "mounts:") {
		nodes, nErr := s.store.Nodes().ListNodes(ctx, scope)
		if nErr != nil {
			return false
		}
		retryPlan, err = s.prepareTopologySchedule(ctx, scope, nodes, topologyScheduleInput{SpaceID: thread.SpaceID, ProjectID: thread.ProjectID, RepoIDs: thread.RepoIDs, ExplicitNodeID: failedRun.NodeID, HarnessInstanceID: failedRun.HarnessInstanceID, ReadOnly: failedRun.ReadOnly, Now: now})
		if err != nil {
			return false
		}
		retryMounts, retryRemotes = retryPlan.resolveRunMounts(nextRun.NodeID, nextRun.BaseRef)
		key, kErr := nativeWorkspace(retryPlan, retryMounts, nextRun.Workdir, nextRun.RepoDir, nextRun.BaseRef)
		if kErr != nil || sessionWorkspaceKey(key, source.SourceChannel, domain.EffectiveActorKey(source.SourceActorID, source.SourceActor), nextRun.ReadOnly) != workdirKey {
			return false
		}
	}
	runAttachments := buildRunAttachmentSpecs(ctx, s.store, scope, nextRun.Attachments)
	outboxPayload, err := json.Marshal(DispatchStartRunPayload{
		TenantID:              scope.TenantID,
		UserID:                scope.UserID,
		MatterID:              nextRun.MatterID,
		ThreadID:              nextRun.ThreadID,
		TurnID:                nextRun.TurnID,
		RunID:                 nextRun.ID,
		NodeID:                nextRun.NodeID,
		HarnessInstanceID:     nextRun.HarnessInstanceID,
		Model:                 nextRun.Model,
		ReasoningEffort:       nextRun.ReasoningEffort,
		Prompt:                effectivePrompt,
		ContextPackJSON:       packJSON,
		Workdir:               nextRun.Workdir,
		RepoDir:               nextRun.RepoDir,
		BaseRef:               nextRun.BaseRef,
		WorktreeScope:         nextRun.WorktreeScope,
		MaskID:                thread.OriginMaskID,
		PrincipalActor:        principalActor,
		ReadOnly:              nextRun.ReadOnly,
		StaticContextMarkdown: staticL0,
		SpaceSlug:             retryPlan.spaceSlug, ProjectSlug: retryPlan.projectSlug, RepoAccessMode: retryPlan.repoAccessMode, RepoMounts: retryMounts, RemoteRepos: retryRemotes,
		InputAttachments: runAttachments,
		Traceparent:      obs.InjectTraceparent(ctx),
	})
	if err != nil {
		return false
	}
	if err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Runs().CreateRun(ctx, scope, nextRun); err != nil {
			return err
		}
		if bErr := bindAttachmentsTx(ctx, tx, scope, "run", nextRun.ID, nextRun.Attachments, now); bErr != nil {
			return bErr
		}
		if err := tx.Threads().UpdateTurnRun(ctx, scope, nextRun.TurnID, nextRun.ID, domain.TurnStatusRunning, now); err != nil {
			return err
		}
		if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    thread.SpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "engine",
			Identity:   domain.IdentitySystem,
			Kind:       "decision.session.evicted",
			ThreadID:   nextRun.ThreadID,
			MatterID:   nextRun.MatterID,
			RunID:      nextRun.ID,
			NodeID:     nextRun.NodeID,
			TraceID:    nextRun.TraceID,
			Summary:    fmt.Sprintf("Evicted stale native session %s and retried with cold-start history", failedRun.ParkedSessionID),
			OccurredAt: now,
		}); err != nil {
			return err
		}
		return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxTopicNodeStartRun,
			PayloadJSON:    outboxPayload,
			IdempotencyKey: "start_run:" + nextRun.ID,
			TraceID:        nextRun.TraceID,
			RunAt:          now,
			MaxAttempts:    5,
		})
	}); err != nil {
		obs.Logger(ctx).Warn("cold-start retry after stale session eviction failed", "turn_id", failedRun.TurnID, "err", err)
		return false
	}
	return true
}

func (s *Service) retryTurnOnFallback(ctx context.Context, scope domain.AuthScope, failedRun domain.Run, fallbacks []string, profiles []domain.CapabilityProfile, useJoint bool, now time.Time) bool {
	// Enforce bounded automatic quota retries per Turn (max 2 retries = 3 total attempts).
	const maxTurnQuotaRetries = 2
	if turnRuns, listErr := s.store.Runs().ListRunsByThread(ctx, scope, failedRun.ThreadID); listErr == nil {
		attempts := 0
		for _, r := range turnRuns {
			if r.TurnID == failedRun.TurnID {
				attempts++
			}
		}
		if attempts > maxTurnQuotaRetries {
			obs.Logger(ctx).Warn("turn quota handoff cap reached", "turn_id", failedRun.TurnID, "attempts", attempts)
			return false
		}
	}
	source, sourceErr := s.store.Threads().GetTurn(ctx, scope, failedRun.TurnID)
	if sourceErr != nil {
		return false
	}
	retryTrust, trusted := isTurnTrustedForRetry(source)
	if !trusted {
		obs.Logger(ctx).Warn("refused quota fallback retry for untrusted turn", "turn_id", failedRun.TurnID, "origin", source.Origin, "sender_trust", source.SenderTrust)
		return false
	}
	thread, err := s.store.Threads().GetThread(ctx, scope, failedRun.ThreadID)
	if err != nil {
		return false
	}
	var linkedPack *domain.ContextPack
	var linkedAudience domain.Audience
	var packJSON []byte
	if failedRun.MatterID != "" {
		if m, mErr := s.store.Matters().GetMatter(ctx, scope, failedRun.MatterID); mErr == nil {
			linkedPack = &m.ContextPack
			linkedAudience = m.Audience
			packJSON, _ = json.Marshal(m.ContextPack) //nolint:errcheck // best-effort context attachment during quota retry
		}
	}
	retryAudience := domain.NormalizeAudience(source.Audience)
	if retryAudience == "" {
		retryAudience = domain.NormalizeAudience(linkedAudience)
	}
	if retryAudience == "" {
		retryAudience = domain.AudienceOwnerPrivate
	}
	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return false
	}
	health, err := s.store.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil {
		return false
	}
	maskCtx, _ := s.resolveThreadMask(ctx, scope, thread.OriginMaskID) //nolint:errcheck // best-effort mask context on fallback retry
	var (
		chosenHarness string
		chosenModel   string
		chosenEffort  string
		chosenNode    *domain.Node
		chosenPlan    topologySchedulePlan
		jointAudit    *JointScheduleResult
	)
	if useJoint {
		maskDefaultCapID := ""
		if maskCtx != nil {
			maskDefaultCapID = strings.TrimSpace(maskCtx.Mask.DefaultCapabilityID)
		}
		capID := matchProfileIDForFailedRun(profiles, failedRun, maskDefaultCapID)
		topoPlan, tErr := s.prepareTopologySchedule(ctx, scope, nodes, topologyScheduleInput{
			SpaceID:          thread.SpaceID,
			ProjectID:        thread.ProjectID,
			RepoIDs:          thread.RepoIDs,
			ReadOnly:         failedRun.ReadOnly,
			HasLegacyRepoDir: failedRun.RepoDir != "",
			PreferredNodeID:  failedRun.NodeID,
			Now:              now,
		})
		if tErr != nil {
			return false
		}
		if len(failedRun.Attachments) > 0 {
			topoPlan.req.NeedsAttachments = true
		}
		jRes, jErr := ScheduleJoint(nodes, health, profiles, topoPlan.req, JointScheduleIntent{
			CapabilityID:     capID,
			NeedsAttachments: len(failedRun.Attachments) > 0,
			NeedsVision:      hasVisualAttachment(failedRun.Attachments),
		})
		if jErr != nil || jRes.ChosenNode == nil {
			obs.Logger(ctx).Warn("turn quota handoff found no eligible configured candidate",
				"turn_id", failedRun.TurnID, "capability_id", capID, "err", jErr)
			return false
		}
		chosenHarness = jRes.ResolvedHarness
		chosenModel = strings.TrimSpace(jRes.ResolvedModel)
		chosenEffort = strings.TrimSpace(jRes.ResolvedEffort)
		if domain.ModelHasEffortSuffix(chosenModel) {
			chosenEffort = ""
		}
		chosenNode = jRes.ChosenNode
		chosenPlan = topoPlan
		jointAudit = &jRes
		s.markCircuitHalfOpenIfExpired(ctx, scope, health, chosenNode.ID, chosenHarness, now)
	} else {
		for _, candidate := range fallbacks {
			topoPlan, tErr := s.prepareTopologySchedule(ctx, scope, nodes, topologyScheduleInput{
				SpaceID:           thread.SpaceID,
				ProjectID:         thread.ProjectID,
				RepoIDs:           thread.RepoIDs,
				ReadOnly:          failedRun.ReadOnly,
				HasLegacyRepoDir:  failedRun.RepoDir != "",
				HarnessInstanceID: candidate,
				PreferredNodeID:   failedRun.NodeID,
				Now:               now,
			})
			if tErr != nil {
				continue
			}
			res, pErr := PickNode(nodes, health, topoPlan.req)
			if pErr == nil {
				chosenHarness = candidate
				chosenNode = res.Chosen
				chosenPlan = topoPlan
				break
			}
		}
	}
	if chosenHarness == "" || chosenNode == nil {
		return false
	}
	var staticL0 string
	var inlineMaskCtx *ChannelMaskWithDocs
	if chosenHarness != "mock" {
		staticL0 = s.buildL0StaticContext(ctx, scope, maskCtx, true, retryAudience)
	} else {
		inlineMaskCtx = maskCtx
	}
	effectivePrompt, pErr := s.buildColdStartTurnPrompt(ctx, scope, thread, inlineMaskCtx, linkedPack, failedRun.Prompt, retryAudience)
	if pErr != nil {
		effectivePrompt = failedRun.Prompt
	}
	if goals, goalErr := s.retryGoalContext(ctx, scope, thread, failedRun); goalErr == nil {
		effectivePrompt += goals
	} else {
		return false
	}
	if chosenHarness != "mock" {
		retrySrcChannel := fallbackTitleStr(source.SourceChannel, thread.SourceChannel)
		retrySrcActor := fallbackTitleStr(source.SourceActor, thread.SourceActor)
		if l3Tail := s.buildL3TurnMetaTail(ctx, scope, now, retrySrcChannel, retrySrcActor, thread.SpaceID, chosenNode.ID, retryTrust, source.Origin, retryAudience); l3Tail != "" {
			effectivePrompt = strings.TrimRight(effectivePrompt, "\n") + "\n\n" + l3Tail
		}
	}
	nextRun := domain.Run{
		ResumeRequested: new(false), SessionWorkspace: failedRun.SessionWorkspace,
		ID:                domain.NewID(),
		TenantID:          scope.TenantID,
		MatterID:          failedRun.MatterID,
		ThreadID:          failedRun.ThreadID,
		TurnID:            failedRun.TurnID,
		NodeID:            chosenNode.ID,
		HarnessInstanceID: chosenHarness,
		Model:             chosenModel,
		ReasoningEffort:   chosenEffort,
		Workdir:           failedRun.Workdir,
		RepoDir:           failedRun.RepoDir,
		BaseRef:           failedRun.BaseRef,
		WorktreeScope:     failedRun.WorktreeScope,
		MaskFingerprint:   failedRun.MaskFingerprint,
		ToolProfile:       failedRun.ToolProfile,
		ReadOnly:          failedRun.ReadOnly,
		FallbackHarnesses: filterFallbacks(fallbacks, chosenHarness),
		TraceID:           failedRun.TraceID,
		Prompt:            failedRun.Prompt,
		State:             domain.RunStateQueued,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	retryMounts, retryRemotes := chosenPlan.resolveRunMounts(nextRun.NodeID, nextRun.BaseRef)
	nextRun.SessionWorkspace, err = nativeWorkspace(chosenPlan, retryMounts, nextRun.Workdir, nextRun.RepoDir, nextRun.BaseRef)
	if err != nil {
		return false
	}
	principalActor := computePrincipalActorScope(source.Origin, source.SourceChannel, domain.EffectiveActorKey(source.SourceActorID, source.SourceActor))
	nextRun.SessionWorkspace = sessionWorkspaceKey(nextRun.SessionWorkspace, source.SourceChannel, domain.EffectiveActorKey(source.SourceActorID, source.SourceActor), nextRun.ReadOnly)
	nextRun.Attachments = failedRun.Attachments
	runAttachments := buildRunAttachmentSpecs(ctx, s.store, scope, nextRun.Attachments)
	outboxPayload, err := json.Marshal(DispatchStartRunPayload{
		TenantID:              scope.TenantID,
		UserID:                scope.UserID,
		MatterID:              nextRun.MatterID,
		ThreadID:              nextRun.ThreadID,
		TurnID:                nextRun.TurnID,
		RunID:                 nextRun.ID,
		NodeID:                nextRun.NodeID,
		HarnessInstanceID:     nextRun.HarnessInstanceID,
		Model:                 nextRun.Model,
		ReasoningEffort:       nextRun.ReasoningEffort,
		Prompt:                effectivePrompt,
		ContextPackJSON:       packJSON,
		Workdir:               nextRun.Workdir,
		RepoDir:               nextRun.RepoDir,
		SpaceSlug:             chosenPlan.spaceSlug,
		ProjectSlug:           chosenPlan.projectSlug,
		RepoMounts:            retryMounts,
		RemoteRepos:           retryRemotes,
		RepoAccessMode:        chosenPlan.repoAccessMode,
		BaseRef:               nextRun.BaseRef,
		WorktreeScope:         nextRun.WorktreeScope,
		MaskID:                thread.OriginMaskID,
		PrincipalActor:        principalActor,
		ReadOnly:              nextRun.ReadOnly,
		StaticContextMarkdown: staticL0,
		InputAttachments:      runAttachments,
		Traceparent:           obs.InjectTraceparent(ctx),
	})
	if err != nil {
		return false
	}
	if err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Runs().CreateRun(ctx, scope, nextRun); err != nil {
			return err
		}
		if bErr := bindAttachmentsTx(ctx, tx, scope, "run", nextRun.ID, nextRun.Attachments, now); bErr != nil {
			return bErr
		}
		if err := tx.Threads().UpdateTurnRun(ctx, scope, nextRun.TurnID, nextRun.ID, domain.TurnStatusRunning, now); err != nil {
			return err
		}
		if jointAudit != nil {
			if auditPayload, mErr := json.Marshal(jointAudit); mErr == nil {
				if aErr := tx.Events().AppendEvent(ctx, scope, domain.Event{
					SpaceID:     thread.SpaceID,
					Visibility:  domain.VisibilityPrivate,
					Source:      "scheduler",
					Identity:    domain.IdentitySystem,
					Kind:        "decision.schedule.resolved",
					ThreadID:    nextRun.ThreadID,
					MatterID:    nextRun.MatterID,
					RunID:       nextRun.ID,
					NodeID:      nextRun.NodeID,
					TraceID:     nextRun.TraceID,
					Summary:     fmt.Sprintf("Quota handoff selected %s (%s/%s) on %s", jointAudit.CapabilityID, nextRun.HarnessInstanceID, nextRun.Model, nextRun.NodeID),
					PayloadJSON: auditPayload,
					OccurredAt:  now,
				}); aErr != nil {
					return aErr
				}
			}
		}
		return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxTopicNodeStartRun,
			PayloadJSON:    outboxPayload,
			IdempotencyKey: "start_run:" + nextRun.ID,
			TraceID:        nextRun.TraceID,
			RunAt:          now,
			MaxAttempts:    5,
		})
	}); err != nil {
		obs.Logger(ctx).Warn("retry turn on fallback harness failed", "turn_id", failedRun.TurnID, "harness", chosenHarness, "err", err)
		return false
	}
	return true
}

// PromoteThreadToMatter converts a topic Thread in-place into a tracked Matter, or forks a
// dedicated Matter Thread when invoked from the canonical main Thread (or when Fork is true)
// so the user's continuous main conversation is never locked inside a Matter's terminal lifecycle.
func (s *Service) PromoteThreadToMatter(ctx context.Context, scope domain.AuthScope, threadID string, in PromoteThreadInput) (domain.Matter, domain.Thread, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return domain.Matter{}, domain.Thread{}, fmt.Errorf("title required: %w", domain.ErrInvalidInput)
	}
	src, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil {
		return domain.Matter{}, domain.Thread{}, err
	}
	shouldFork := in.Fork || src.Kind == domain.ThreadKindMain
	if !shouldFork {
		if existing, found, mErr := s.store.Matters().GetMatterByThread(ctx, scope, src.ID); mErr != nil {
			return domain.Matter{}, domain.Thread{}, mErr
		} else if found {
			return existing, src, fmt.Errorf("thread %s already belongs to matter %s: %w", src.ID, existing.ID, domain.ErrConflict)
		}
	}
	if in.Kind == "" {
		in.Kind = domain.MatterKindGeneral
	}
	if in.Mode == "" {
		in.Mode = domain.MatterModeAuto
	}
	intent := strings.TrimSpace(in.Intent)
	if intent == "" {
		intent = title
	}
	targetMaskID := src.OriginMaskID
	var srcMaskCtx *ChannelMaskWithDocs
	if src.OriginMaskID != "" {
		if mCtx, mErr := s.resolveThreadMask(ctx, scope, src.OriginMaskID); mErr == nil && mCtx != nil {
			srcMaskCtx = mCtx
		}
	}

	now := s.now()
	targetThread := src
	var originThreadID, originTurnID string
	var background string
	originSourceChannel := src.SourceChannel
	originSourceActor := src.SourceActor
	var originTrust domain.SenderTrust
	var originAudience domain.Audience
	if srcTurns, lErr := s.store.Threads().ListTurnsByThread(ctx, scope, src.ID, 200); lErr == nil {
		if shouldFork {
			background = buildForkBackgroundSnapshot(srcTurns, strings.TrimSpace(in.OriginTurnID), defaultForkSnapshotTurns, defaultForkSnapshotMaxChars)
		}
		originTurnID, originSourceChannel, originSourceActor, originTrust, originAudience = resolveForkOriginProvenance(src, srcTurns, strings.TrimSpace(in.OriginTurnID))
	} else {
		obs.Logger(ctx).Warn("promote thread: failed to snapshot origin turns", "thread_id", src.ID, "err", lErr)
	}
	if originTrust == domain.SenderTrustExternal {
		return domain.Matter{}, domain.Thread{}, fmt.Errorf("untrusted external turn cannot open a tracked matter: %w", domain.ErrUntrustedSender)
	}
	if shouldFork {
		originThreadID = src.ID
		statusLine := ""
		if in.AutoDispatch {
			statusLine = "正在后台调度执行…"
		}
		targetThread = domain.Thread{
			ID:            domain.NewID(),
			TenantID:      scope.TenantID,
			SpaceID:       src.SpaceID,
			OwnerUserID:   scope.UserID,
			Kind:          domain.ThreadKindMatter,
			State:         domain.ThreadStateOpen,
			Title:         title,
			TitleLocked:   true,
			StatusLine:    statusLine,
			OriginMaskID:  targetMaskID,
			SourceChannel: originSourceChannel,
			SourceActor:   originSourceActor,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
	} else {
		originTurnID = ""
		targetThread.Kind = domain.ThreadKindMatter
		targetThread.State = domain.ThreadStateOpen
		targetThread.Title = title
		targetThread.TitleLocked = true
		if targetMaskID != "" && targetThread.OriginMaskID == "" {
			targetThread.OriginMaskID = targetMaskID
		}
		targetThread.UpdatedAt = now
	}
	parentMatterID := strings.TrimSpace(in.ParentMatterID)
	var parentAudience domain.Audience
	if parentMatterID == "" {
		if srcMatter, found, pmErr := s.store.Matters().GetMatterByThread(ctx, scope, src.ID); pmErr == nil && found {
			parentMatterID = srcMatter.ID
			parentAudience = srcMatter.Audience
		}
	} else if pm, pmErr := s.store.Matters().GetMatter(ctx, scope, parentMatterID); pmErr == nil {
		parentAudience = pm.Audience
	}
	matterAudience := strictestAudience(strictestAudience(in.Audience, originAudience), parentAudience)
	if matterAudience == "" {
		if bindings, bErr := s.store.Routing().ListChannelBindingsByThread(ctx, scope, src.ID); bErr == nil {
			for _, b := range bindings {
				if ct := strings.ToLower(strings.TrimSpace(b.ChatType)); ct != "" && ct != "p2p" {
					matterAudience = domain.AudienceSharedGroup
					break
				}
			}
		}
	}
	if matterAudience == "" {
		matterAudience = domain.AudienceOwnerPrivate
	}
	if err := s.checkDelegationDepth(ctx, scope, src.SpaceID, parentMatterID); err != nil {
		return domain.Matter{}, domain.Thread{}, err
	}
	attenIn := attenuationInput{
		ParentMatterID:   parentMatterID,
		CallerVisibility: in.CallerVisibility,
		CallerReadOnly:   in.ReadOnly,
		CallerRestricted: in.CallerToolsRestricted,
		CallerTools:      in.CallerAllowedTools,
	}
	if srcMaskCtx != nil {
		attenIn.OriginVisibility = srcMaskCtx.Mask.Visibility
		attenIn.OriginReadOnly = srcMaskCtx.Mask.ReadOnlyDefault
		attenIn.OriginRestricted = srcMaskCtx.Mask.AllowedToolsRestricted
		attenIn.OriginTools = srcMaskCtx.Mask.AllowedTools
	}
	atten := s.resolveMatterAttenuation(ctx, scope, attenIn)
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID == "" {
		projectID = src.ProjectID
	}
	repoIDs := dedupNonEmpty(in.RepoIDs)
	if len(repoIDs) == 0 {
		repoIDs = dedupNonEmpty(src.RepoIDs)
	}
	targetThread.ProjectID = projectID
	targetThread.RepoIDs = repoIDs
	m := domain.Matter{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        src.SpaceID,
		ProjectID:      projectID,
		ParentMatterID: parentMatterID,
		RootMatterID:   atten.RootMatterID,
		ThreadID:       targetThread.ID,
		OriginThreadID: originThreadID,
		OriginTurnID:   originTurnID,
		OwnerUserID:    scope.UserID,
		Kind:           in.Kind,
		Mode:           in.Mode,
		State:          domain.MatterStateIntake,
		Title:          title,
		SourceChannel:  originSourceChannel,
		SourceActor:    originSourceActor,
		Audience:       matterAudience,
		ContextPack: domain.ContextPack{
			Version:    1,
			Intent:     intent,
			Background: background,
		},
		VisibilityCeiling:      atten.VisibilityCeiling,
		ReadOnlyLocked:         atten.ReadOnlyLocked,
		AllowedToolsRestricted: atten.AllowedToolsRestricted,
		AllowedTools:           atten.AllowedTools,
		MaxBudgetUSD:           in.MaxBudgetUSD,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	corr := obs.GetCorrelation(ctx)
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if shouldFork {
			if err := tx.Threads().CreateThread(ctx, scope, targetThread); err != nil {
				return err
			}
		} else {
			if err := tx.Threads().UpdateThread(ctx, scope, targetThread); err != nil {
				return err
			}
		}
		if err := tx.Matters().CreateMatter(ctx, scope, m); err != nil {
			return err
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    m.SpaceID,
			Visibility: domain.VisibilitySpace,
			Source:     "engine",
			Identity:   domain.IdentityOwner,
			Kind:       "matter.created",
			ThreadID:   targetThread.ID,
			MatterID:   m.ID,
			TraceID:    corr.TraceID,
			Summary:    "Promoted matter from thread: " + m.Title,
			OccurredAt: now,
		})
	})
	if err != nil {
		return domain.Matter{}, domain.Thread{}, fmt.Errorf("engine.promote_thread(%s): %w", threadID, err)
	}
	if in.AutoDispatch {
		if _, dErr := s.SendThreadTurn(ctx, scope, targetThread.ID, SendThreadTurnInput{
			Prompt:          intent,
			CapabilityID:    strings.TrimSpace(in.CapabilityID),
			PreferTags:      domain.NormalizeCapabilityTags(in.PreferTags),
			ProjectID:       projectID,
			RepoIDs:         repoIDs,
			PreferredNodeID: strings.TrimSpace(in.PreferredNodeID),
			Selector:        in.Selector,
			ReadOnly:        in.ReadOnly || atten.ReadOnlyLocked,
			SourceChannel:   originSourceChannel,
			SourceActor:     originSourceActor,
			Origin:          "delegation",
			SenderTrust:     domain.SenderTrustSystem,
			Audience:        matterAudience,
		}); dErr != nil {
			obs.Logger(ctx).Warn("promote thread: auto-dispatch failed",
				"matter_id", m.ID,
				"thread_id", targetThread.ID,
				"err", dErr,
			)
		} else if refreshed, gErr := s.store.Matters().GetMatter(ctx, scope, m.ID); gErr == nil {
			m = refreshed
		}
	}
	return m, targetThread, nil
}

func resolveForkOriginProvenance(src domain.Thread, turns []domain.Turn, originTurnID string) (turnID, channel, actor string, trust domain.SenderTrust, audience domain.Audience) {
	channel = src.SourceChannel
	actor = src.SourceActor
	turnID = originTurnID
	var matched *domain.Turn
	if originTurnID != "" {
		for i := range turns {
			if turns[i].ID == originTurnID {
				matched = &turns[i]
				break
			}
		}
	}
	if matched == nil {
		for i := len(turns) - 1; i >= 0; i-- {
			if turns[i].Origin == "system" {
				continue
			}
			matched = &turns[i]
			turnID = turns[i].ID
			break
		}
	}
	if matched != nil {
		if isMeaningfulOriginChannel(matched.SourceChannel) {
			channel = strings.TrimSpace(matched.SourceChannel)
		}
		if strings.TrimSpace(matched.SourceActor) != "" {
			actor = strings.TrimSpace(matched.SourceActor)
		}
		trust = matched.SenderTrust
		audience = domain.NormalizeAudience(matched.Audience)
	}
	return turnID, channel, actor, trust, audience
}

// ResolveInboundRoute deterministically maps an inbound IM message to its owning Thread without
// idle timeouts: explicit reply/quote citations win first, then native topic thread bindings, then
// persisted channel bindings, and finally either the Space's canonical main Thread or a dedicated Thread.
func (s *Service) ResolveInboundRoute(ctx context.Context, scope domain.AuthScope, in RouteInboundChannelInput) (RouteInboundChannelResult, error) {
	channel := strings.TrimSpace(in.Channel)
	sessionKey := strings.TrimSpace(in.SessionKey)
	if channel == "" || sessionKey == "" {
		return RouteInboundChannelResult{}, fmt.Errorf("channel and session_key required: %w", domain.ErrInvalidInput)
	}
	spaceID := strings.TrimSpace(in.SpaceID)
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	binding, hasBinding, err := s.store.Routing().GetChannelBinding(ctx, scope, channel, sessionKey)
	if err != nil {
		return RouteInboundChannelResult{}, fmt.Errorf("engine.route.get_binding: %w", err)
	}

	isP2P := strings.EqualFold(strings.TrimSpace(in.ChatType), "p2p")

	// 1. Direct reply/quote citation routes strictly back to the referenced Thread (e.g. an older Matter card
	//    or a prior candidate topic thread in this chat).
	archivedRefFallbackNote := ""
	for _, refMsgID := range []string{strings.TrimSpace(in.ParentMessageID), strings.TrimSpace(in.RootMessageID)} {
		if refMsgID == "" {
			continue
		}
		ref, found, rErr := s.store.Routing().LookupChannelMessageRef(ctx, scope, channel, refMsgID)
		if rErr != nil {
			return RouteInboundChannelResult{}, fmt.Errorf("engine.route.lookup_ref: %w", rErr)
		}
		if !found {
			continue
		}
		t, tErr := s.store.Threads().GetThread(ctx, scope, ref.ThreadID)
		if tErr != nil || (!isP2P && t.Kind == domain.ThreadKindMain) {
			continue
		}
		if !s.isMessageRefSurfaceCompatible(ctx, scope, channel, sessionKey, strings.TrimSpace(in.ChatID), isP2P, t) {
			continue
		}
		now := s.now()
		prevActiveID := binding.ActiveThreadID
		multiThreadOn := hasBinding && binding.Prefs.MultiThreadEnabled != nil && *binding.Prefs.MultiThreadEnabled
		rule := "message_ref"

		if !s.isThreadAcceptingInbound(ctx, scope, t) {
			// If the quoted thread is an archived plain topic member of this binding (e.g. auto-archived
			// after 24h idle), reopen it transparently so follow-up quotes never fail with 409 conflict (Opus P1-3).
			reopened := false
			if hasBinding && !in.IsSlashCommand && t.State == domain.ThreadStateArchived && t.Kind == domain.ThreadKindTopic {
				if _, hasMatter, mErr := s.store.Matters().GetMatterByThread(ctx, scope, t.ID); mErr == nil && !hasMatter {
					if members, memErr := s.store.Routing().ListChannelBindingThreads(ctx, scope, channel, sessionKey, 64); memErr == nil {
						for _, m := range members {
							if m.ThreadID != t.ID {
								continue
							}
							t.State = domain.ThreadStateOpen
							t.UpdatedAt = now
							if uErr := s.store.Threads().UpdateThread(ctx, scope, t); uErr == nil {
								binding.ActiveThreadID = t.ID
								binding.UpdatedAt = now
								if bErr := s.store.Routing().UpsertChannelBinding(ctx, scope, binding); bErr != nil {
									obs.Logger(ctx).Debug("update binding active_thread on reopened message_ref failed", "thread_id", t.ID, "err", bErr)
								}
								if bErr := s.store.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
									Channel:      channel,
									SessionKey:   sessionKey,
									ThreadID:     t.ID,
									Role:         m.Role,
									AutoCreated:  m.AutoCreated,
									LastRoutedAt: now,
									CreatedAt:    m.CreatedAt,
								}); bErr != nil {
									obs.Logger(ctx).Debug("touch binding thread on reopened message_ref failed", "thread_id", t.ID, "err", bErr)
								}
								reopened = true
								rule = "message_ref_reopened"
								s.notifyThreadUpdated(scope.TenantID, t)
							}
							break
						}
					}
				}
			}
			if !reopened {
				archivedRefFallbackNote = "原话题已归档或已结束，已归入当前话题继续"
				break
			}
		} else if hasBinding && !in.IsSlashCommand {
			// When quoting an open thread that belongs to this chat's multi-thread pool,
			// promote it to the chat's most-recently-routed thread so follow-ups stick.
			if members, mErr := s.store.Routing().ListChannelBindingThreads(ctx, scope, channel, sessionKey, 64); mErr == nil {
				for _, m := range members {
					if m.ThreadID == t.ID {
						binding.ActiveThreadID = t.ID
						binding.UpdatedAt = now
						if uErr := s.store.Routing().UpsertChannelBinding(ctx, scope, binding); uErr != nil {
							obs.Logger(ctx).Debug("update binding active_thread on message_ref failed", "thread_id", t.ID, "err", uErr)
						}
						if uErr := s.store.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
							Channel:      channel,
							SessionKey:   sessionKey,
							ThreadID:     t.ID,
							Role:         m.Role,
							AutoCreated:  m.AutoCreated,
							LastRoutedAt: now,
							CreatedAt:    m.CreatedAt,
						}); uErr != nil {
							obs.Logger(ctx).Debug("touch binding thread on message_ref failed", "thread_id", t.ID, "err", uErr)
						}
						break
					}
				}
			}
		}
		res := s.buildRouteResult(ctx, scope, t, binding, "message_ref")
		res.DecisionRule = rule
		if multiThreadOn || prevActiveID != t.ID {
			s.recordChannelRouteDecision(ctx, scope, spaceID, channelRouteAudit{
				Rule:           rule,
				Channel:        channel,
				SessionKey:     sessionKey,
				ActiveThreadID: prevActiveID,
				ChosenThreadID: t.ID,
			})
		}
		return res, nil
	}

	attachArchivedRefNote := func(res RouteInboundChannelResult, err error) (RouteInboundChannelResult, error) {
		if err == nil && archivedRefFallbackNote != "" && res.RoutingNote == "" {
			res.RoutingNote = archivedRefFallbackNote
		}
		return res, err
	}

	effectiveMaskID := strings.TrimSpace(in.MaskID)
	if hasBinding && strings.TrimSpace(binding.MaskIDOverride) != "" {
		effectiveMaskID = strings.TrimSpace(binding.MaskIDOverride)
	}
	// 2. Existing active binding (native topic thread, P2P, or group) if still open and non-terminal.
	// Defense-in-depth: never route a non-P2P chat into the owner's canonical main Thread.
	if hasBinding {
		if t, tErr := s.store.Threads().GetThread(ctx, scope, binding.ActiveThreadID); tErr == nil && s.isThreadAcceptingInbound(ctx, scope, t) && (isP2P || t.Kind != domain.ThreadKindMain) {
			allowBackfillMain := t.Kind == domain.ThreadKindMain &&
				strings.EqualFold(strings.TrimSpace(in.ChatType), "p2p") &&
				strings.EqualFold(strings.TrimSpace(in.P2PMode), "main")
			hasOverride := strings.TrimSpace(binding.MaskIDOverride) != ""
			if effectiveMaskID != "" && (hasOverride && t.OriginMaskID != effectiveMaskID || t.OriginMaskID == "" && (t.Kind != domain.ThreadKindMain || allowBackfillMain)) {
				t.OriginMaskID = effectiveMaskID
				t.UpdatedAt = s.now()
				if uErr := s.store.Threads().UpdateThread(ctx, scope, t); uErr != nil {
					obs.Logger(ctx).Debug("sync origin_mask_id on bound thread failed", "thread_id", t.ID, "err", uErr)
				}
			}
			return attachArchivedRefNote(s.resolveExistingBindingRoute(ctx, scope, in, spaceID, effectiveMaskID, binding, t))
		}
		// If the previously active candidate thread was archived (e.g. 24h single-turn auto-archive),
		// fall back to this binding's canonical open default thread instead of minting a duplicate default.
		if members, mErr := s.store.Routing().ListChannelBindingThreads(ctx, scope, channel, sessionKey, 32); mErr == nil {
			for _, m := range members {
				if m.Role != domain.ChannelBindingThreadDefault || m.ThreadID == binding.ActiveThreadID {
					continue
				}
				if defTh, gErr := s.store.Threads().GetThread(ctx, scope, m.ThreadID); gErr == nil && s.isThreadAcceptingInbound(ctx, scope, defTh) && (isP2P || defTh.Kind != domain.ThreadKindMain) {
					now := s.now()
					binding.ActiveThreadID = defTh.ID
					binding.UpdatedAt = now
					if uErr := s.store.Routing().UpsertChannelBinding(ctx, scope, binding); uErr != nil {
						obs.Logger(ctx).Debug("restore default active_thread_id failed", "thread_id", defTh.ID, "err", uErr)
					}
					return attachArchivedRefNote(s.resolveExistingBindingRoute(ctx, scope, in, spaceID, effectiveMaskID, binding, defTh))
				}
			}
		}
	}

	// 3. Establish initial (or replacement after archive/terminal Matter) binding.
	var target domain.Thread
	var matchedBy string
	switch {
	case in.ThreadKey != "":
		target, err = s.CreateThread(ctx, scope, CreateThreadInput{
			SpaceID:       spaceID,
			Title:         "",
			TitleLocked:   false,
			OriginMaskID:  effectiveMaskID,
			SourceChannel: channel,
			SourceActor:   in.SourceActor,
		})
		matchedBy = "thread_binding"
	case in.ChatType == "p2p" && strings.EqualFold(strings.TrimSpace(in.P2PMode), "main"):
		target, err = s.EnsureMainThread(ctx, scope, spaceID)
		if err == nil {
			if effectiveMaskID != "" && target.OriginMaskID == "" {
				target.OriginMaskID = effectiveMaskID
				target.UpdatedAt = s.now()
				if uErr := s.store.Threads().UpdateThread(ctx, scope, target); uErr != nil {
					obs.Logger(ctx).Warn("backfill origin_mask_id on space main thread failed", "thread_id", target.ID, "mask_id", effectiveMaskID, "err", uErr)
				}
			}
		}
		matchedBy = "main_thread"
	default:
		defaultTitle := strings.TrimSpace(in.DefaultTitle)
		target, err = s.CreateThread(ctx, scope, CreateThreadInput{
			SpaceID:       spaceID,
			Title:         defaultTitle,
			TitleLocked:   defaultTitle != "",
			OriginMaskID:  effectiveMaskID,
			SourceChannel: channel,
			SourceActor:   in.SourceActor,
		})
		matchedBy = "dedicated_thread"
	}
	if err != nil {
		return RouteInboundChannelResult{}, err
	}
	now := s.now()
	binding = domain.ChannelBinding{
		Channel:        channel,
		SessionKey:     sessionKey,
		ChatID:         strings.TrimSpace(in.ChatID),
		ThreadKey:      strings.TrimSpace(in.ThreadKey),
		ChatType:       strings.TrimSpace(in.ChatType),
		ActiveThreadID: target.ID,
		MaskIDOverride: binding.MaskIDOverride,
		Prefs:          binding.Prefs,
		UpdatedAt:      now,
	}
	if err := s.store.Routing().UpsertChannelBinding(ctx, scope, binding); err != nil {
		return RouteInboundChannelResult{}, fmt.Errorf("engine.route.upsert_binding: %w", err)
	}
	if err := s.store.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
		Channel:      channel,
		SessionKey:   sessionKey,
		ThreadID:     target.ID,
		Role:         domain.ChannelBindingThreadDefault,
		LastRoutedAt: now,
		CreatedAt:    now,
	}); err != nil {
		obs.Logger(ctx).Warn("upsert initial channel_binding_thread failed", "channel", channel, "session_key", sessionKey, "thread_id", target.ID, "err", err)
	}
	res := s.buildRouteResult(ctx, scope, target, binding, matchedBy)
	res.DecisionRule = matchedBy
	return attachArchivedRefNote(res, nil)
}

func (s *Service) isThreadAcceptingInbound(ctx context.Context, scope domain.AuthScope, t domain.Thread) bool {
	if t.State != domain.ThreadStateOpen {
		return false
	}
	if m, found, err := s.store.Matters().GetMatterByThread(ctx, scope, t.ID); err == nil && found {
		return m.State != domain.MatterStateDone && m.State != domain.MatterStateCanceled
	}
	return true
}

// isMessageRefSurfaceCompatible prevents cross-surface citation routing (e.g. a P2P DM quoting a
// diverted group Gate card jumping into a shared group thread, or Group A jumping into DM/Group B;
// closes Opus P1-1 and cross-surface N6).
func (s *Service) isMessageRefSurfaceCompatible(
	ctx context.Context,
	scope domain.AuthScope,
	channel, sessionKey, chatID string,
	isP2P bool,
	target domain.Thread,
) bool {
	if bindings, err := s.store.Routing().ListChannelBindingsByThread(ctx, scope, target.ID); err == nil {
		hasChannelBinding := false
		matchedSurface := false
		for _, b := range bindings {
			if b.Channel != channel {
				continue
			}
			hasChannelBinding = true
			bIsP2P := strings.EqualFold(strings.TrimSpace(b.ChatType), "p2p")
			sameChat := (chatID != "" && b.ChatID == chatID) || (sessionKey != "" && b.SessionKey == sessionKey)
			// Opus A10 Recheck P2-A: require matching chat_id/session_key in BOTH p2p and group surfaces
			// so colleague DM-B can never cite into Owner/colleague DM-A's thread.
			if isP2P == bIsP2P && sameChat {
				matchedSurface = true
				break
			}
		}
		if hasChannelBinding && !matchedSurface {
			return false
		}
	}
	if m, found, err := s.store.Matters().GetMatterByThread(ctx, scope, target.ID); err == nil && found {
		if isP2P && m.Audience == domain.AudienceSharedGroup {
			return false
		}
		if !isP2P && m.Audience == domain.AudienceOwnerPrivate {
			return false
		}
		if m.OriginThreadID != "" {
			if originBindings, bErr := s.store.Routing().ListChannelBindingsByThread(ctx, scope, m.OriginThreadID); bErr == nil {
				hasOriginChannelBinding := false
				matchedOrigin := false
				for _, b := range originBindings {
					if b.Channel != channel {
						continue
					}
					hasOriginChannelBinding = true
					bIsP2P := strings.EqualFold(strings.TrimSpace(b.ChatType), "p2p")
					sameChat := (chatID != "" && b.ChatID == chatID) || (sessionKey != "" && b.SessionKey == sessionKey)
					if isP2P == bIsP2P && sameChat {
						matchedOrigin = true
						break
					}
				}
				if hasOriginChannelBinding && !matchedOrigin {
					return false
				}
			}
		}
	}
	return true
}

func (s *Service) buildRouteResult(ctx context.Context, scope domain.AuthScope, t domain.Thread, b domain.ChannelBinding, matchedBy string) RouteInboundChannelResult {
	res := RouteInboundChannelResult{
		Thread:    t,
		Binding:   b,
		MatchedBy: matchedBy,
	}
	if m, found, err := s.store.Matters().GetMatterByThread(ctx, scope, t.ID); err == nil && found {
		res.Matter = &m
	}
	return res
}

// ResetChannelBinding rebinds (channel, sessionKey) either back to the Space canonical main Thread
// (targetMode == "main") or to a fresh standalone topic Thread (targetMode == "new_topic"), keeping
// existing per-channel harness/model/show_process preferences intact.
func (s *Service) ResetChannelBinding(
	ctx context.Context,
	scope domain.AuthScope,
	channel, sessionKey, chatID, threadKey, chatType, spaceID, targetMode, title, sourceActor string,
) (domain.Thread, domain.ChannelBinding, error) {
	channel = strings.TrimSpace(channel)
	sessionKey = strings.TrimSpace(sessionKey)
	if channel == "" || sessionKey == "" {
		return domain.Thread{}, domain.ChannelBinding{}, fmt.Errorf("channel and session_key required: %w", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(spaceID) == "" {
		spaceID = domain.DefaultSpaceID
	}
	existing, _, err := s.store.Routing().GetChannelBinding(ctx, scope, channel, sessionKey)
	if err != nil {
		return domain.Thread{}, domain.ChannelBinding{}, err
	}
	var target domain.Thread
	if strings.EqualFold(strings.TrimSpace(targetMode), "main") {
		if !strings.EqualFold(strings.TrimSpace(chatType), "p2p") {
			return domain.Thread{}, domain.ChannelBinding{}, fmt.Errorf("main thread binding is only permitted in direct P2P chats: %w", domain.ErrForbidden)
		}
		target, err = s.EnsureMainThread(ctx, scope, spaceID)
	} else {
		target, err = s.CreateThread(ctx, scope, CreateThreadInput{
			SpaceID:       spaceID,
			Title:         strings.TrimSpace(title),
			TitleLocked:   strings.TrimSpace(title) != "",
			SourceChannel: channel,
			SourceActor:   sourceActor,
		})
	}
	if err != nil {
		return domain.Thread{}, domain.ChannelBinding{}, err
	}
	now := s.now()
	binding := domain.ChannelBinding{
		Channel:        channel,
		SessionKey:     sessionKey,
		ChatID:         strings.TrimSpace(chatID),
		ThreadKey:      strings.TrimSpace(threadKey),
		ChatType:       strings.TrimSpace(chatType),
		ActiveThreadID: target.ID,
		MaskIDOverride: existing.MaskIDOverride,
		Prefs:          existing.Prefs,
		UpdatedAt:      now,
	}
	if err := s.store.Routing().UpsertChannelBinding(ctx, scope, binding); err != nil {
		return domain.Thread{}, domain.ChannelBinding{}, err
	}
	role := domain.ChannelBindingThreadCandidate
	if strings.EqualFold(strings.TrimSpace(targetMode), "main") {
		role = domain.ChannelBindingThreadDefault
	} else {
		// Ensure existing default member is preserved; if no members exist yet, new thread becomes default.
		if members, mErr := s.store.Routing().ListChannelBindingThreads(ctx, scope, channel, sessionKey, 8); mErr == nil && len(members) == 0 {
			role = domain.ChannelBindingThreadDefault
		}
	}
	if err := s.store.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
		Channel:      channel,
		SessionKey:   sessionKey,
		ThreadID:     target.ID,
		Role:         role,
		LastRoutedAt: now,
		CreatedAt:    now,
	}); err != nil {
		obs.Logger(ctx).Warn("upsert channel_binding_thread on reset failed", "channel", channel, "session_key", sessionKey, "thread_id", target.ID, "err", err)
	}
	return target, binding, nil
}

// UpdateChannelBindingPrefs updates harness/model/show_process/multi_thread_enabled defaults on a Hub-persisted channel binding.
func (s *Service) UpdateChannelBindingPrefs(
	ctx context.Context,
	scope domain.AuthScope,
	route RouteInboundChannelInput,
	harness, model *string,
	showProcess *bool,
	multiThreadEnabled *bool,
) (domain.ChannelBinding, error) {
	route.IsSlashCommand = true
	resolved, err := s.ResolveInboundRoute(ctx, scope, route)
	if err != nil {
		return domain.ChannelBinding{}, err
	}
	b := resolved.Binding
	if b.Channel == "" {
		b.Channel = strings.TrimSpace(route.Channel)
		b.SessionKey = strings.TrimSpace(route.SessionKey)
		b.ChatID = strings.TrimSpace(route.ChatID)
		b.ThreadKey = strings.TrimSpace(route.ThreadKey)
		b.ChatType = strings.TrimSpace(route.ChatType)
		b.ActiveThreadID = resolved.Thread.ID
	}
	if harness != nil {
		b.Prefs.Harness = strings.TrimSpace(*harness)
	}
	if model != nil {
		if err := domain.ValidateModelName(*model); err != nil {
			return domain.ChannelBinding{}, err
		}
		b.Prefs.Model = strings.TrimSpace(*model)
	}
	if showProcess != nil {
		v := *showProcess
		b.Prefs.ShowProcess = &v
	}
	if multiThreadEnabled != nil {
		v := *multiThreadEnabled
		b.Prefs.MultiThreadEnabled = &v
	}
	b.UpdatedAt = s.now()
	if err := s.store.Routing().UpsertChannelBinding(ctx, scope, b); err != nil {
		return domain.ChannelBinding{}, err
	}
	return b, nil
}

// RecordChannelMessageRef persists an external IM message/card reference mapped to threadID/turnID.
func (s *Service) RecordChannelMessageRef(ctx context.Context, scope domain.AuthScope, ref domain.ChannelMessageRef) error {
	ref.CreatedAt = s.now()
	return s.store.Routing().RecordChannelMessageRef(ctx, scope, ref)
}

// buildForkBackgroundSnapshot extracts up to maxTurns newest turns from srcTurns (stopping at
// originTurnID when specified) bounded to maxChars runes so a forked Matter inherits immediate
// conversational context without sharing the source thread's mutable native CLI session ID.
func buildForkBackgroundSnapshot(srcTurns []domain.Turn, originTurnID string, maxTurns, maxChars int) string {
	if len(srcTurns) == 0 || maxTurns <= 0 || maxChars <= 0 {
		return ""
	}
	cutoff := len(srcTurns)
	if originTurnID != "" {
		for i, t := range srcTurns {
			if t.ID == originTurnID {
				cutoff = i + 1
				break
			}
		}
	}
	window := srcTurns[:cutoff]
	formatted := make([]string, 0, min(len(window), maxTurns))
	remaining := maxChars
	for i := len(window) - 1; i >= 0 && len(formatted) < maxTurns && remaining > 0; i-- {
		t := window[i]
		isOrigin := originTurnID != "" && t.ID == originTurnID
		if t.Status != domain.TurnStatusSucceeded && !isOrigin {
			continue
		}
		var entry strings.Builder
		if u := strings.TrimSpace(t.UserText); u != "" {
			fmt.Fprintf(&entry, "Turn #%d User: %s\n", t.Seq, u)
		}
		if a := strings.TrimSpace(t.AssistantText); a != "" {
			fmt.Fprintf(&entry, "Turn #%d Assistant: %s\n", t.Seq, a)
		}
		block := strings.TrimSpace(entry.String())
		if block == "" {
			continue
		}
		runes := []rune(block)
		if len(runes) > remaining {
			if len(formatted) > 0 {
				break
			}
			block = string(runes[:remaining]) + "…"
			remaining = 0
		} else {
			remaining -= len(runes) + 2
		}
		formatted = append(formatted, block)
	}
	if len(formatted) == 0 {
		return ""
	}
	for i, j := 0, len(formatted)-1; i < j; i, j = i+1, j-1 {
		formatted[i], formatted[j] = formatted[j], formatted[i]
	}
	return strings.Join(formatted, "\n\n")
}

func fallbackTitleStr(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}

// Check before materializing front-desk targets and again on actual admission,
// since concurrent runs can consume budget between those two steps.
func (s *Service) checkTurnBudget(ctx context.Context, scope domain.AuthScope, matter *domain.Matter, now time.Time) error {
	limits, spent, err := s.budgetSnapshot(ctx, scope, now)
	if err != nil {
		return fmt.Errorf("engine.send_turn.daily_spent: %w", err)
	}
	var target domain.Matter
	if matter != nil {
		target = *matter
	}
	if err := CheckBudget(target, 0, spent, limits); err != nil {
		s.metrics.LoopCapHits.WithLabelValues("budget_precheck").Inc()
		return fmt.Errorf("engine.send_turn.budget: %w", err)
	}
	return nil
}

// Hash all resolved mounts, including directories. A project can reuse the same
// primary checkout while changing secondary repositories or read permissions.
func nativeWorkspace(plan topologySchedulePlan, mounts []domain.MountedRepoSpec, workdir, repo, base string) (string, error) {
	if len(mounts) == 0 && len(plan.repoIDs) == 0 && plan.projectID == "" && (repo == "" || base == "" && workdir == "") {
		return domain.WorkspaceKey(workdir, repo), nil
	}
	stable := slices.Clone(mounts)
	for i := range stable {
		if stable[i].BaseRef == "" {
			stable[i].BaseRef = base
		}
	}
	raw, err := json.Marshal([]any{plan.projectID, plan.repoIDs, plan.repoAccessMode, workdir, repo, base, stable})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("mounts:%x", sha256.Sum256(raw)), nil
}
