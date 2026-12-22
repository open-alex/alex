package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const (
	feishuLiveDebounceDelay = 350 * time.Millisecond
	feishuLiveTickInterval  = 5 * time.Second
)

type feishuApprovalCardRef struct {
	mu              sync.Mutex
	approval        domain.Approval
	originMessageID string
	messageID       string
	opening         bool
	resolved        bool
	patched         bool
	pendingRes      *FeishuApprovalResolution
	client          FeishuRichClient
	target          FeishuReplyTarget
}

type feishuLiveTurn struct {
	mu          sync.Mutex
	threadID    domain.ThreadID
	sessionID   domain.SessionID
	outboxID    domain.OutboxID
	client      FeishuRichClient
	target      FeishuReplyTarget
	showProcess bool
	startedAt   time.Time

	snap     FeishuTurnCardSnapshot
	opts     FeishuTurnCardOptions
	cardSess FeishuTurnCardSession

	openingCard bool
	openDone    chan struct{}
	dirty       bool
	immediate   bool
	finished    bool
	finalText   string
	delivered   bool

	ctx    context.Context
	cancel context.CancelFunc
	wakeCh chan struct{}
}

func (t *feishuLiveTurn) wake(immediate bool) {
	t.mu.Lock()
	t.dirty = true
	if immediate {
		t.immediate = true
	}
	t.mu.Unlock()
	select {
	case t.wakeCh <- struct{}{}:
	default:
	}
}

// feishuLiveManager orchestrates Feishu CardKit streaming turns, emoji lifecycle reactions,
// oversized multi-card relays, and bidirectional approval GateCard synchronization.
// No mutex is ever held across network I/O.
type feishuLiveManager struct {
	hub       *Hub
	reactions *feishuReactionTracker

	mu        sync.Mutex
	byThread  map[domain.ThreadID]*feishuLiveTurn
	bySession map[domain.SessionID]*feishuLiveTurn
	approvals map[domain.ApprovalID]*feishuApprovalCardRef
	wg        sync.WaitGroup
}

func newFeishuLiveManager(h *Hub) *feishuLiveManager {
	return &feishuLiveManager{
		hub:       h,
		reactions: newFeishuReactionTracker(),
		byThread:  make(map[domain.ThreadID]*feishuLiveTurn),
		bySession: make(map[domain.SessionID]*feishuLiveTurn),
		approvals: make(map[domain.ApprovalID]*feishuApprovalCardRef),
	}
}

// Stop cancels all active live turn goroutines and waits for them to exit cleanly.
func (m *feishuLiveManager) Stop() {
	m.mu.Lock()
	var cancels []context.CancelFunc
	for _, t := range m.byThread {
		if t.cancel != nil {
			cancels = append(cancels, t.cancel)
		}
	}
	m.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	m.wg.Wait()
}

// DeliverInstantReply sends a static Schema 2.0 reply card immediately (e.g. status_reply)
// and sets the DONE emoji reaction. Returns nil only when confirmed delivered.
func (m *feishuLiveManager) DeliverInstantReply(ctx context.Context, client FeishuRichClient, target FeishuReplyTarget, markdown string, outboxID domain.OutboxID, idemKey string) error {
	if client == nil {
		return nil
	}
	webURL := ""
	if !target.Restricted && target.WebBaseURL != "" && target.ThreadID != "" {
		webURL = strings.TrimRight(target.WebBaseURL, "/") + "/c/" + target.ThreadID
	}
	cards := BuildFeishuReplyCards(FeishuReplyCardInput{
		Markdown:   markdown,
		State:      FeishuTurnStateCompleted,
		WebURL:     webURL,
		ChatType:   target.ChatType,
		Visibility: target.Visibility,
	}, FeishuCardLinkOptions{
		WebBaseURL:   target.WebBaseURL,
		Brand:        client.Brand(),
		LinkOpenMode: target.LinkOpenMode,
	})
	_, err := client.SendReplyCards(ctx, target, cards, idemKey)
	if err != nil {
		m.reactions.SetState(ctx, client, target.OriginMessageID, FeishuReactionFailed)
		return err
	}
	m.reactions.SetState(ctx, client, target.OriginMessageID, FeishuReactionDone)
	if outboxID != "" {
		_, _ = m.hub.store.UpdateOutboxStatus(ctx, outboxID, "sent", 0)
	}
	return nil
}

// StartTurn registers an active Feishu live turn and launches its background lifecycle goroutine.
func (m *feishuLiveManager) StartTurn(ctx context.Context, client FeishuRichClient, res SendResult, target FeishuReplyTarget, showProcess bool, outboxID domain.OutboxID) {
	if client == nil || res.ThreadID == "" {
		return
	}
	now := m.hub.now()
	webURL := ""
	if !target.Restricted && target.WebBaseURL != "" {
		webURL = strings.TrimRight(target.WebBaseURL, "/") + "/c/" + string(res.ThreadID)
	}
	model := res.Model
	if model == "" && res.SessionID != "" {
		if sess, sErr := m.hub.store.GetSession(ctx, res.SessionID); sErr == nil && sess.Model != "" {
			model = sess.Model
		}
	}
	turnCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	t := &feishuLiveTurn{
		threadID:    res.ThreadID,
		sessionID:   res.SessionID,
		outboxID:    outboxID,
		client:      client,
		target:      target,
		showProcess: showProcess,
		startedAt:   now,
		snap: FeishuTurnCardSnapshot{
			ThreadID:   string(res.ThreadID),
			SessionID:  string(res.SessionID),
			NodeName:   res.NodeName,
			Harness:    string(res.Harness),
			Model:      model,
			State:      FeishuTurnStateRunning,
			Phase:      "正在处理…",
			Notice:     res.Notice,
			WebURL:     webURL,
			Restricted: target.Restricted,
		},
		opts: FeishuTurnCardOptions{
			WebBaseURL:   target.WebBaseURL,
			Brand:        client.Brand(),
			LinkOpenMode: target.LinkOpenMode,
		},
		openDone: make(chan struct{}),
		ctx:      turnCtx,
		cancel:   cancel,
		wakeCh:   make(chan struct{}, 1),
	}

	m.mu.Lock()
	if prev := m.byThread[res.ThreadID]; prev != nil && prev.cancel != nil {
		prev.cancel()
	}
	m.byThread[res.ThreadID] = t
	if res.SessionID != "" {
		m.bySession[res.SessionID] = t
	}
	m.mu.Unlock()

	m.wg.Add(1)
	go m.runTurn(t)
}

func (m *feishuLiveManager) findTurn(threadID domain.ThreadID, sessionID domain.SessionID) *feishuLiveTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sessionID != "" {
		if t := m.bySession[sessionID]; t != nil {
			return t
		}
	}
	return m.byThread[threadID]
}

func (m *feishuLiveManager) removeTurn(t *feishuLiveTurn) {
	m.mu.Lock()
	if m.byThread[t.threadID] == t {
		delete(m.byThread, t.threadID)
	}
	if t.sessionID != "" && m.bySession[t.sessionID] == t {
		delete(m.bySession, t.sessionID)
	}
	m.mu.Unlock()
}

func (m *feishuLiveManager) runTurn(t *feishuLiveTurn) {
	defer m.wg.Done()
	defer t.cancel()

	// 1. Show processing reaction immediately.
	m.reactions.SetState(t.ctx, t.client, t.target.OriginMessageID, FeishuReactionProcessing)

	// 2. Open streaming TurnCard if show_process is enabled.
	if t.showProcess {
		t.mu.Lock()
		t.openingCard = true
		initSnap := t.snap
		initSnap.Elapsed = m.hub.now().Sub(t.startedAt)
		initOpts := t.opts
		t.mu.Unlock()

		sess, openErr := t.client.OpenTurnCard(t.ctx, t.target, initSnap, initOpts)

		t.mu.Lock()
		t.openingCard = false
		if openErr == nil && sess != nil {
			t.cardSess = sess
			if sess.MessageID() != "" {
				t.target.ChainAnchorID = sess.MessageID()
			}
		}
		needImg := t.opts.LoadingImageKey == "" && t.snap.State == FeishuTurnStateRunning
		t.mu.Unlock()

		var imgKey string
		if needImg {
			imgKey = t.client.EnsureLoadingImageKey(t.ctx)
		}

		t.mu.Lock()
		if imgKey != "" && t.opts.LoadingImageKey == "" {
			t.opts.LoadingImageKey = imgKey
		}
		close(t.openDone)
		alreadyFinished := t.finished
		t.mu.Unlock()

		// Fast-finish race guard: terminal event arrived while OpenTurnCard was in flight.
		if alreadyFinished {
			m.finalizeTurn(t.ctx, t)
			m.removeTurn(t)
			return
		}
	} else {
		close(t.openDone)
	}

	var debounce *time.Timer
	var debounceCh <-chan time.Time
	stopDebounce := func() {
		if debounce != nil {
			if !debounce.Stop() {
				select {
				case <-debounce.C:
				default:
				}
			}
			debounce = nil
			debounceCh = nil
		}
	}
	defer stopDebounce()

	ticker := time.NewTicker(feishuLiveTickInterval)
	defer ticker.Stop()

	flush := func() {
		t.mu.Lock()
		if !t.showProcess || t.cardSess == nil {
			t.dirty = false
			t.immediate = false
			t.mu.Unlock()
			return
		}
		snap := cloneTurnSnapshot(t.snap)
		snap.Elapsed = m.hub.now().Sub(t.startedAt)
		opts := t.opts
		sess := t.cardSess
		t.dirty = false
		t.immediate = false
		t.mu.Unlock()

		_ = sess.Update(t.ctx, snap, opts)
	}

	for {
		select {
		case <-t.ctx.Done():
			m.removeTurn(t)
			return
		case <-t.wakeCh:
			t.mu.Lock()
			fin := t.finished
			imm := t.immediate
			t.mu.Unlock()
			if fin {
				stopDebounce()
				m.finalizeTurn(t.ctx, t)
				m.removeTurn(t)
				return
			}
			if imm {
				stopDebounce()
				flush()
				continue
			}
			if debounce == nil {
				debounce = time.NewTimer(feishuLiveDebounceDelay)
				debounceCh = debounce.C
			}
		case <-debounceCh:
			debounce = nil
			debounceCh = nil
			flush()
		case <-ticker.C:
			if t.showProcess {
				flush()
			}
		}
	}
}

func (m *feishuLiveManager) finalizeTurn(turnCtx context.Context, t *feishuLiveTurn) {
	t.mu.Lock()
	if t.delivered {
		t.mu.Unlock()
		return
	}
	snap := cloneTurnSnapshot(t.snap)
	snap.Elapsed = m.hub.now().Sub(t.startedAt)
	if snap.State == FeishuTurnStateRunning {
		snap.State = FeishuTurnStateCompleted
	}
	finalText := strings.TrimSpace(t.finalText)
	if finalText == "" {
		finalText = strings.TrimSpace(snap.Markdown)
	}
	snap.Markdown = finalText
	opts := t.opts
	sess := t.cardSess
	target := t.target
	outboxID := t.outboxID
	showProcess := t.showProcess
	t.delivered = true
	t.mu.Unlock()

	bgCtx, cancel := context.WithTimeout(context.WithoutCancel(turnCtx), 20*time.Second)
	defer cancel()

	var deliveryErr error
	if showProcess && sess != nil {
		cardBytes := 0
		if tmpCard := BuildFeishuTurnCard(snap, opts); tmpCard != nil {
			cardBytes, _ = FeishuCardMetrics(tmpCard)
		}
		oversized := utf8.RuneCountInString(finalText) > feishuMaxCardMarkdownRunes || cardBytes > feishuSafeCardMaxBytes
		if oversized && finalText != "" {
			// TurnCard keeps concise lead + collapsed trace, remaining body relays via ReplyCards.
			leadSnap := snap
			leadSnap.Markdown, _ = truncateFeishuMarkdown(finalText, 900, "…（完整内容见下方接力卡片）")
			deliveryErr = sess.Update(bgCtx, leadSnap, opts)
			relayTarget := target
			if sess.MessageID() != "" {
				relayTarget.ChainAnchorID = sess.MessageID()
			}
			cards := BuildFeishuReplyCards(FeishuReplyCardInput{
				Markdown:   finalText,
				State:      snap.State,
				WebURL:     snap.WebURL,
				ChatType:   target.ChatType,
				Visibility: target.Visibility,
			}, FeishuCardLinkOptions{
				WebBaseURL:   target.WebBaseURL,
				Brand:        t.client.Brand(),
				LinkOpenMode: target.LinkOpenMode,
			})
			relaySeed := fmt.Sprintf("relay:%s:%s:%s", target.OriginMessageID, t.outboxID, t.sessionID)
			if target.OriginMessageID == "" && t.outboxID == "" {
				relaySeed += ":" + domain.NewID("fsh")
			}
			if _, rErr := t.client.SendReplyCards(bgCtx, relayTarget, cards, relaySeed); rErr != nil && deliveryErr == nil {
				deliveryErr = rErr
			}
		} else {
			deliveryErr = sess.Update(bgCtx, snap, opts)
		}
	} else {
		// Quiet mode (show_process=false) or OpenTurnCard failed: deliver via static Schema 2.0 reply card(s).
		if finalText == "" && snap.State == FeishuTurnStateFailed {
			finalText = snap.ErrorMessage
		}
		if snap.Notice != "" && !target.Restricted {
			finalText = strings.TrimSpace(finalText + "\n\n> " + snap.Notice) // the phone previews the beginning
		}
		replyWebURL := snap.WebURL
		if snap.State == FeishuTurnStateCompleted && utf8.RuneCountInString(finalText) <= replyFlatThresholdRunes {
			replyWebURL = ""
		}
		cards := BuildFeishuReplyCards(FeishuReplyCardInput{
			Markdown:     finalText,
			State:        snap.State,
			ErrorMessage: snap.ErrorMessage,
			ThreadID:     string(t.threadID),
			AllowRetry:   snap.State == FeishuTurnStateFailed && !target.Restricted,
			WebURL:       replyWebURL,
			ChatType:     target.ChatType,
			Visibility:   target.Visibility,
		}, FeishuCardLinkOptions{
			WebBaseURL:   target.WebBaseURL,
			Brand:        t.client.Brand(),
			LinkOpenMode: target.LinkOpenMode,
		})
		finalSeed := fmt.Sprintf("final:%s:%s:%s", target.OriginMessageID, t.outboxID, t.sessionID)
		if target.OriginMessageID == "" && t.outboxID == "" {
			finalSeed += ":" + domain.NewID("fsh")
		}
		_, deliveryErr = t.client.SendReplyCards(bgCtx, target, cards, finalSeed)
	}

	if deliveryErr == nil {
		if snap.State == FeishuTurnStateFailed {
			m.reactions.SetState(bgCtx, t.client, target.OriginMessageID, FeishuReactionFailed)
		} else {
			m.reactions.SetState(bgCtx, t.client, target.OriginMessageID, FeishuReactionDone)
		}
		if outboxID != "" {
			_, _ = m.hub.store.UpdateOutboxStatus(bgCtx, outboxID, "sent", 0)
		}
	} else {
		m.reactions.SetState(bgCtx, t.client, target.OriginMessageID, FeishuReactionFailed)
		fallback := finalText
		if fallback == "" {
			fallback = snap.ErrorMessage
		}
		if fallback != "" {
			m.hub.attachPendingFeishuReply(bgCtx, t.threadID, fallback)
		}
	}
	m.reactions.Forget(target.OriginMessageID)
}

func cloneTurnSnapshot(s FeishuTurnCardSnapshot) FeishuTurnCardSnapshot {
	cp := s
	if len(s.Tools) > 0 {
		cp.Tools = append([]FeishuToolStep(nil), s.Tools...)
	}
	if len(s.Thinking) > 0 {
		cp.Thinking = append([]string(nil), s.Thinking...)
	}
	return cp
}

// OnAssistantDelta appends streaming text to an active Feishu live turn (debounced 350ms).
func (m *feishuLiveManager) OnAssistantDelta(threadID domain.ThreadID, sessionID domain.SessionID, delta string) {
	if delta == "" {
		return
	}
	t := m.findTurn(threadID, sessionID)
	if t == nil {
		return
	}
	t.mu.Lock()
	t.snap.Markdown += delta
	t.mu.Unlock()
	t.wake(false)
}

// OnToolStarted records a started tool step and triggers an immediate card refresh.
func (m *feishuLiveManager) OnToolStarted(threadID domain.ThreadID, sessionID domain.SessionID, tr domain.ToolRun) {
	t := m.findTurn(threadID, sessionID)
	if t == nil {
		return
	}
	lbl := protocol.HumanizeTool(tr.Tool)
	step := FeishuToolStep{
		ID:          tr.ID,
		RawTool:     tr.Tool,
		DisplayName: lbl.DisplayName,
		Category:    lbl.Category,
		Summary:     tr.Target,
		Input:       tr.InputPreview,
		Status:      "running",
	}
	t.mu.Lock()
	found := false
	for i := range t.snap.Tools {
		if t.snap.Tools[i].ID == tr.ID {
			t.snap.Tools[i] = step
			found = true
			break
		}
	}
	if !found {
		t.snap.Tools = append(t.snap.Tools, step)
	}
	t.snap.Phase = "正在" + lbl.DisplayName + "…"
	t.mu.Unlock()
	t.wake(true)
}

// OnToolCompleted updates a tool step status/output and triggers an immediate card refresh.
func (m *feishuLiveManager) OnToolCompleted(threadID domain.ThreadID, sessionID domain.SessionID, tr domain.ToolRun) {
	t := m.findTurn(threadID, sessionID)
	if t == nil {
		return
	}
	lbl := protocol.HumanizeTool(tr.Tool)
	st := "done"
	switch strings.ToLower(strings.TrimSpace(tr.Status)) {
	case "failed", "error", "denied":
		st = "error"
	case "running":
		st = "running"
	}
	step := FeishuToolStep{
		ID:          tr.ID,
		RawTool:     tr.Tool,
		DisplayName: lbl.DisplayName,
		Category:    lbl.Category,
		Summary:     tr.Target,
		Input:       tr.InputPreview,
		Output:      tr.OutputPreview,
		Status:      st,
		Elapsed:     time.Duration(tr.DurationMS) * time.Millisecond,
	}
	t.mu.Lock()
	found := false
	for i := range t.snap.Tools {
		if t.snap.Tools[i].ID == tr.ID {
			t.snap.Tools[i] = step
			found = true
			break
		}
	}
	if !found {
		t.snap.Tools = append(t.snap.Tools, step)
	}
	t.mu.Unlock()
	t.wake(true)
}

// OnActivityNote records a short status/thinking note and nudges an immediate refresh.
func (m *feishuLiveManager) OnActivityNote(threadID domain.ThreadID, sessionID domain.SessionID, kind, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	t := m.findTurn(threadID, sessionID)
	if t == nil {
		return
	}
	t.mu.Lock()
	if strings.EqualFold(kind, "reasoning") || strings.EqualFold(kind, "thinking") {
		t.snap.Thinking = append(t.snap.Thinking, text)
	} else {
		t.snap.Phase = text
	}
	t.mu.Unlock()
	t.wake(true)
}

// OnUsageReported accumulates token usage, cost, and backfills resolved model on the active turn snapshot.
func (m *feishuLiveManager) OnUsageReported(threadID domain.ThreadID, sessionID domain.SessionID, model string, inTok, outTok int64, costUSD float64) {
	t := m.findTurn(threadID, sessionID)
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.snap.Model == "" && strings.TrimSpace(model) != "" {
		t.snap.Model = strings.TrimSpace(model)
	}
	t.snap.TokensIn += inTok
	t.snap.TokensOut += outTok
	t.snap.CostUSD += costUSD
	t.mu.Unlock()
	t.wake(false)
}

// OnAssistantMessage stores the authoritative final assistant reply text for an active Feishu live turn.
// Returns true if owned by feishuLiveManager (caller MUST NOT attach to Outbox prematurely).
func (m *feishuLiveManager) OnAssistantMessage(threadID domain.ThreadID, sessionID domain.SessionID, text string) bool {
	t := m.findTurn(threadID, sessionID)
	if t == nil {
		return false
	}
	t.mu.Lock()
	t.finalText = text
	t.snap.Markdown = text
	t.mu.Unlock()
	return true
}

// OnSessionTerminal marks the active turn completed/failed/canceled and wakes finalization.
func (m *feishuLiveManager) OnSessionTerminal(threadID domain.ThreadID, sessionID domain.SessionID, state FeishuTurnState, errMsg string) {
	t := m.findTurn(threadID, sessionID)
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		return
	}
	t.snap.State = state
	if errMsg != "" {
		t.snap.ErrorMessage = errMsg
	}
	t.finished = true
	t.mu.Unlock()
	t.wake(true)
}

// OnApprovalRequested sends an interactive GateCard to Feishu and transitions the origin reaction to Alarm.
func (m *feishuLiveManager) OnApprovalRequested(ctx context.Context, apr domain.Approval, th domain.Thread, nodeName string) {
	t := m.findTurn(th.ID, apr.SessionID)
	var (
		client FeishuRichClient
		target FeishuReplyTarget
	)
	if t != nil {
		t.mu.Lock()
		client = t.client
		target = t.target
		t.mu.Unlock()
	} else {
		// Fallback: only send if this thread has a Feishu outbox origin and an active rich client.
		cli, ok := m.hub.getFeishuClient(ctx).(FeishuRichClient)
		if !ok {
			return
		}
		entries, err := m.hub.store.ListOutbox(ctx, "pending")
		if err != nil {
			return
		}
		var found *OutboxPayload
		for _, e := range entries {
			if e.Channel == "feishu" && e.ThreadID == th.ID {
				var p OutboxPayload
				if json.Unmarshal([]byte(e.PayloadJSON), &p) == nil && (p.ChatID != "" || p.ReplyTo != "") {
					found = &p
					break
				}
			}
		}
		if found == nil {
			return
		}
		if found.BotScope != "" {
			cli, ok = m.hub.botClient(ctx, found.BotScope).(FeishuRichClient)
			if !ok {
				return
			}
		}
		client = cli
		pubURL := m.hub.getPublicHubURL()
		target = FeishuReplyTarget{
			ChatID:          found.ChatID,
			OriginMessageID: found.ReplyTo,
			ChatType:        found.ChatType,
			WebBaseURL:      pubURL,
			LinkOpenMode:    feishuLinkOpenSidebarSemi,
			Restricted:      found.BotScope != "" || !strings.EqualFold(found.ChatType, "p2p"),
		}
	}

	ref := &feishuApprovalCardRef{
		approval:        apr,
		originMessageID: target.OriginMessageID,
		opening:         true,
		client:          client,
		target:          target,
	}
	m.mu.Lock()
	m.approvals[apr.ID] = ref
	m.mu.Unlock()

	webURL := ""
	if !target.Restricted && target.WebBaseURL != "" {
		webURL = strings.TrimRight(target.WebBaseURL, "/") + "/c/" + string(th.ID)
	}
	card := BuildFeishuApprovalCard(FeishuApprovalCardInput{
		Approval:    apr,
		NodeName:    nodeName,
		ThreadTitle: cleanThreadTitle(th.Title),
		WebURL:      webURL,
		Restricted:  target.Restricted,
	}, FeishuCardLinkOptions{
		WebBaseURL:   target.WebBaseURL,
		Brand:        client.Brand(),
		LinkOpenMode: target.LinkOpenMode,
	})

	reqBase := context.WithoutCancel(ctx)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		bgCtx, cancel := context.WithTimeout(reqBase, 15*time.Second)
		defer cancel()

		m.reactions.SetState(bgCtx, client, target.OriginMessageID, FeishuReactionWaitingHuman)
		msgID, err := client.SendInteractiveCard(bgCtx, target, card, "feishu-apr-"+string(apr.ID))

		ref.mu.Lock()
		ref.opening = false
		if err == nil {
			ref.messageID = msgID
		}
		pendingRes := ref.pendingRes
		alreadyPatched := ref.patched
		if pendingRes != nil && !alreadyPatched && msgID != "" {
			ref.patched = true
		}
		ref.mu.Unlock()

		// Race guard: Web resolved approval while SendInteractiveCard was still in flight.
		if pendingRes != nil && !alreadyPatched && msgID != "" {
			resCard := BuildFeishuResolvedApprovalCard(*pendingRes, FeishuCardLinkOptions{
				WebBaseURL:   target.WebBaseURL,
				Brand:        client.Brand(),
				LinkOpenMode: target.LinkOpenMode,
			})
			_ = client.PatchCard(bgCtx, msgID, resCard)
		}
	}()
}

// OnApprovalResolved idempotently locks the approval card and switches reaction back to OnIt when approved.
func (m *feishuLiveManager) OnApprovalResolved(ctx context.Context, apr domain.Approval, approved bool, via, resolver, note string, skipPatch bool) {
	m.mu.Lock()
	ref := m.approvals[apr.ID]
	m.mu.Unlock()
	if ref == nil {
		return
	}

	nodeName := string(apr.NodeID)
	if n, err := m.hub.store.GetNode(ctx, apr.NodeID); err == nil && n.Name != "" {
		nodeName = n.Name
	}
	thTitle := ""
	if th, err := m.hub.store.GetThread(ctx, apr.ThreadID); err == nil {
		thTitle = cleanThreadTitle(th.Title)
	}
	webURL := ""
	if !ref.target.Restricted && ref.target.WebBaseURL != "" {
		webURL = strings.TrimRight(ref.target.WebBaseURL, "/") + "/c/" + string(apr.ThreadID)
	}
	res := FeishuApprovalResolution{
		Approval:    apr,
		NodeName:    nodeName,
		ThreadTitle: thTitle,
		Approved:    approved,
		ResolvedVia: via,
		Resolver:    resolver,
		Note:        note,
		ResolvedAt:  m.hub.now(),
		WebURL:      webURL,
		Restricted:  ref.target.Restricted,
	}

	resBase := context.WithoutCancel(ctx)
	ref.mu.Lock()
	ref.resolved = true
	if skipPatch || ref.patched {
		ref.patched = true
		originID := ref.originMessageID
		cli := ref.client
		ref.mu.Unlock()
		if approved && originID != "" && cli != nil {
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				bgCtx, cancel := context.WithTimeout(resBase, 10*time.Second)
				defer cancel()
				m.reactions.SetState(bgCtx, cli, originID, FeishuReactionProcessing)
			}()
		}
		return
	}
	if ref.opening {
		ref.pendingRes = &res
		originID := ref.originMessageID
		cli := ref.client
		ref.mu.Unlock()
		if approved && originID != "" && cli != nil {
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				bgCtx, cancel := context.WithTimeout(resBase, 10*time.Second)
				defer cancel()
				m.reactions.SetState(bgCtx, cli, originID, FeishuReactionProcessing)
			}()
		}
		return
	}
	msgID := ref.messageID
	client := ref.client
	target := ref.target
	originID := ref.originMessageID
	ref.patched = true
	ref.mu.Unlock()

	if msgID != "" && client != nil {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			bgCtx, cancel := context.WithTimeout(resBase, 10*time.Second)
			defer cancel()
			resCard := BuildFeishuResolvedApprovalCard(res, FeishuCardLinkOptions{
				WebBaseURL:   target.WebBaseURL,
				Brand:        client.Brand(),
				LinkOpenMode: target.LinkOpenMode,
			})
			_ = client.PatchCard(bgCtx, msgID, resCard)
			if approved && originID != "" {
				m.reactions.SetState(bgCtx, client, originID, FeishuReactionProcessing)
			}
		}()
	} else if approved && originID != "" && client != nil {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			bgCtx, cancel := context.WithTimeout(resBase, 10*time.Second)
			defer cancel()
			m.reactions.SetState(bgCtx, client, originID, FeishuReactionProcessing)
		}()
	}
}

func (m *feishuLiveManager) patchApprovalCardIfKnown(ctx context.Context, id domain.ApprovalID, card map[string]any) {
	m.mu.Lock()
	ref := m.approvals[id]
	m.mu.Unlock()
	if ref == nil {
		return
	}
	ref.mu.Lock()
	msgID := ref.messageID
	client := ref.client
	ref.patched = true
	ref.mu.Unlock()
	if msgID != "" && client != nil {
		_ = client.PatchCard(ctx, msgID, card)
	}
}

// approvalTargetRestricted reports whether the approval card belongs to a restricted (non-p2p) audience.
// Fails closed (returns true) when no tracked approval target is found.
func (m *feishuLiveManager) approvalTargetRestricted(id domain.ApprovalID) bool {
	m.mu.Lock()
	ref := m.approvals[id]
	m.mu.Unlock()
	if ref == nil {
		return true
	}
	ref.mu.Lock()
	restricted := ref.target.Restricted
	ref.mu.Unlock()
	return restricted
}

// lookupThreadTarget resolves the latest known Feishu target audience for a thread.
// Checks active in-memory turns first, then recent Feishu outbox entries.
func (m *feishuLiveManager) lookupThreadTarget(ctx context.Context, tid domain.ThreadID) (FeishuReplyTarget, bool) {
	m.mu.Lock()
	t := m.byThread[tid]
	m.mu.Unlock()
	if t != nil {
		t.mu.Lock()
		target := t.target
		t.mu.Unlock()
		return target, true
	}
	for _, status := range []string{"pending", "sent"} {
		entries, err := m.hub.store.ListOutbox(ctx, status)
		if err != nil {
			continue
		}
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			if e.Channel != "feishu" || e.ThreadID != tid {
				continue
			}
			var p OutboxPayload
			if json.Unmarshal([]byte(e.PayloadJSON), &p) == nil && (p.ChatID != "" || p.ReplyTo != "" || p.ChatType != "") {
				ct := strings.ToLower(strings.TrimSpace(p.ChatType))
				return FeishuReplyTarget{
					ChatID:          p.ChatID,
					OriginMessageID: p.ReplyTo,
					ChatType:        ct,
					ThreadID:        string(tid),
					WebBaseURL:      m.hub.getPublicHubURL(),
					LinkOpenMode:    feishuLinkOpenSidebarSemi,
					Restricted:      ct != "p2p",
				}, true
			}
		}
	}
	return FeishuReplyTarget{}, false
}
