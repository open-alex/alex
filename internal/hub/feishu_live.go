package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

type feishuLiveTurn struct {
	mu          sync.Mutex
	threadID    domain.ThreadID
	sessionID   domain.SessionID // the manager's lock guards it: another executor may take over
	outboxID    domain.OutboxID
	seed        string // makes Feishu drop what it is sent twice
	client      feishu.RichClient
	target      feishu.ReplyTarget
	showProcess bool
	startedAt   time.Time

	where    string // where it was last seen, in the words of whereAt
	snap     feishu.TurnCardSnapshot
	opts     feishu.TurnCardOptions
	cardSess feishu.TurnCardSession

	openDone  chan struct{}
	dirty     bool
	immediate bool
	moved     bool // somebody else has just taken it over, and may be done already
	finished  bool
	finalText string
	draft     string           // the paragraph being written
	revision  int              // how far of it is there
	said      domain.MessageID // the last message in finalText
	receipts  []string         // what Alex did on request in this turn
	delivered bool
	stopSaid  bool // the owner reads elsewhere that it was stopped
	again     int  // how often its message was to be answered once more by then
	outage    outage
	settling  bool // by the outbox worker, which sees to the order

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
	reactions *feishu.ReactionTracker
	tick      time.Duration // how often a card in progress is brought up to date

	mu        sync.Mutex
	turns     []*feishuLiveTurn // in the order they were asked for, which is the order a session goes through its own
	approvals map[domain.ApprovalID]*feishu.ApprovalCardRef
	taken     map[string]*feishuTaken // messages nothing has come of yet, see feishu_line.go
	last      map[string]*feishuTaken // the latest one of each private chat
	patience  time.Duration
	working   *sync.WaitGroup // on what is in taken
	wg        *sync.WaitGroup // everything else Stop waits for, both added to under mu
}

func newFeishuLiveManager(h *Hub) *feishuLiveManager {
	return &feishuLiveManager{
		hub:  h,
		tick: feishu.LiveTickInterval,
		reactions: feishu.NewReactionTracker(func(ctx context.Context, row domain.OutboxID, id string) {
			if strings.HasPrefix(string(row), "ask_") { // a question from a group has no such row
				_ = h.store.MarkAsk(context.WithoutCancel(ctx), string(row), id)
				return
			}
			_, _ = h.store.PatchOutbox(context.WithoutCancel(ctx), row, map[string]any{"shown": map[string]string{"reaction": id}})
		}),
		approvals: make(map[domain.ApprovalID]*feishu.ApprovalCardRef),
		taken:     map[string]*feishuTaken{},
		last:      map[string]*feishuTaken{},
		patience:  feishu.Patience,
		working:   new(sync.WaitGroup),
		wg:        new(sync.WaitGroup),
	}
}

// Stop cancels all active live turn goroutines and waits for them to exit cleanly.
func (m *feishuLiveManager) Stop() {
	// What begins from here on is for the next Stop. Added to the ones that are
	// waited for, it could bring the Hub down.
	m.mu.Lock()
	for _, t := range m.taken {
		t.cancel()
	}
	begun := m.working
	m.working = new(sync.WaitGroup)
	m.mu.Unlock()
	begun.Wait() // each of them may still open a turn
	m.mu.Lock()
	for _, t := range m.turns {
		t.cancel()
	}
	begun, m.wg = m.wg, new(sync.WaitGroup)
	m.mu.Unlock()
	begun.Wait()
}

func (m *feishuLiveManager) background(work func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.wg.Go(work)
}

// DeliverInstantReply sends a static Schema 2.0 reply card immediately (e.g. status_reply)
// and marks the original message accordingly. It returns the message that shows the card, and no error only when
// that is confirmed.
func (m *feishuLiveManager) DeliverInstantReply(ctx context.Context, client feishu.RichClient, target feishu.ReplyTarget, state feishu.TurnState, markdown, idemKey string, buttons ...map[string]any) (string, error) {
	defer m.reactions.Forget(target.OriginMessageID)
	id, err := client.SendReplyCards(ctx, target, feishu.InstantCards(client, target, state, markdown, buttons...), idemKey)
	reaction := feishu.ReactionDone
	switch {
	case err != nil || state == feishu.TurnStateFailed:
		reaction = feishu.ReactionFailed
	case len(buttons) > 0 && target.ThreadID == "":
		// Routing needs an answer. A queued sentence in a known thread proceeds on its own.
		reaction = feishu.ReactionWaitingHuman
	case state == feishu.TurnStateRunning:
		reaction = feishu.ReactionProcessing
	}
	m.reactions.SetState(ctx, client, target.OriginMessageID, reaction)
	return id, err
}

// StartTurn registers an active Feishu live turn and launches its background lifecycle goroutine.
func (m *feishuLiveManager) StartTurn(ctx context.Context, client feishu.RichClient, res SendResult, target feishu.ReplyTarget, showProcess bool, outboxID domain.OutboxID) {
	if client == nil || res.ThreadID == "" {
		return
	}
	if t := m.cardOf(outboxID); t != nil {
		m.showAgain(ctx, t, res)
		return
	}
	t := m.newTurn(ctx, client, res, target, showProcess, outboxID)
	m.mu.Lock()
	if other := m.unfinished(func(t *feishuLiveTurn) bool { return outboxID != "" && t.outboxID == outboxID }); other != nil {
		m.mu.Unlock() // it is being sent again already
		t.cancel()
		m.showAgain(ctx, other, res)
		return
	}
	if prev := m.open(res.SessionID); prev != nil && res.Steered {
		prev.handOn(t)
	}
	m.turns = append(m.turns, t)
	m.wg.Go(func() { m.runTurn(t) })
	m.mu.Unlock()
}

func (m *feishuLiveManager) newTurn(ctx context.Context, client feishu.RichClient, res SendResult, target feishu.ReplyTarget, showProcess bool, outboxID domain.OutboxID) *feishuLiveTurn {
	again := feishuAgain(ctx, m.hub, outboxID)
	m.reactions.Keep(target.OriginMessageID, outboxID, feishuMark(ctx, m.hub, outboxID))
	seed := cmp.Or(string(outboxID), domain.NewID("fsh"))
	if again > 0 {
		seed += fmt.Sprint(":", again)
	}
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
	return &feishuLiveTurn{
		threadID:    res.ThreadID,
		sessionID:   res.SessionID,
		outboxID:    outboxID,
		seed:        seed,
		client:      client,
		target:      target,
		showProcess: showProcess,
		startedAt:   m.hub.now(),
		snap: feishu.TurnCardSnapshot{
			ThreadID:   string(res.ThreadID),
			Reply:      string(outboxID),
			SessionID:  string(res.SessionID),
			Title:      nameOnCard(m.hub, target),
			NodeName:   res.NodeName,
			Harness:    string(res.Harness),
			Model:      model,
			State:      feishu.TurnStateRunning,
			Phase:      say.T("正在处理…"),
			Notice:     res.Notice,
			Tier:       tierNote(ctx, m.hub, res.SessionID),
			WebURL:     webURL,
			Restricted: target.Restricted,
		},
		opts: feishu.TurnCardOptions{
			WebBaseURL:   target.WebBaseURL,
			Brand:        client.Brand(),
			LinkOpenMode: target.LinkOpenMode,
			Again:        again,
		},
		again:    again,
		openDone: make(chan struct{}),
		ctx:      turnCtx,
		cancel:   cancel,
		wakeCh:   make(chan struct{}, 1),
	}
}

// feishuMark is Alex's mark on a message, left there for instance when it was
// first answered with a question.
func feishuMark(ctx context.Context, h *Hub, row domain.OutboxID) (id string) {
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(json_extract(payload_json,'$.shown.reaction'),'') FROM outbox WHERE id=?`, row).Scan(&id)
	return id
}

// feishuAgain is how often a message was to be answered once more.
func feishuAgain(ctx context.Context, h *Hub, row domain.OutboxID) (again int) {
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(json_extract(payload_json,'$.shown.again'),0) FROM outbox WHERE id=?`, row).Scan(&again)
	return again
}

// handOn passes everything a turn has shown on to the message that was added to
// it, which gets the answer.
func (t *feishuLiveTurn) handOn(next *feishuLiveTurn) {
	t.mu.Lock()
	shown := feishu.CloneTurnSnapshot(t.snap)
	shown.Notice, shown.Reply = strings.TrimSpace(shown.Notice+"\n\n"+next.snap.Notice), next.snap.Reply
	next.snap, next.finalText, next.receipts, next.startedAt = shown, t.finalText, t.receipts, t.startedAt
	t.snap.State, t.snap.Notice, t.snap.Tier, t.snap.Tools, t.snap.Thinking = feishu.TurnStateMerged, "", "", nil, nil
	t.finalText, t.finished = say.T(feishu.Merged), true
	t.mu.Unlock()
	t.wake(true)
}

// open finds the turn a session is in. The caller holds the lock.
func (m *feishuLiveManager) open(session domain.SessionID) *feishuLiveTurn {
	return m.unfinished(func(t *feishuLiveTurn) bool { return session != "" && t.sessionID == session })
}

func (m *feishuLiveManager) unfinished(is func(*feishuLiveTurn) bool) *feishuLiveTurn {
	for _, t := range m.turns {
		if is(t) && !t.over() {
			return t
		}
	}
	return nil
}

func (t *feishuLiveTurn) over() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.finished
}

// cardOf finds what still shows for the message a row answers.
func (m *feishuLiveManager) cardOf(row domain.OutboxID) *feishuLiveTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.unfinished(func(t *feishuLiveTurn) bool { return row != "" && t.outboxID == row })
}

// saidBefore waits until earlier cards of the same message have said their last
// words. What this one will say must not come above them.
func (t *feishuLiveTurn) saidBefore(m *feishuLiveManager) {
	m.mu.Lock()
	var earlier []context.Context
	for _, other := range m.turns {
		if other == t {
			break
		}
		if other.outboxID == t.outboxID && t.outboxID != "" {
			earlier = append(earlier, other.ctx)
		}
	}
	m.mu.Unlock()
	for _, one := range earlier {
		<-one.Done()
	}
	// The last of them let go of the mark. It may have done so before this one looked.
	m.reactions.Keep(t.target.OriginMessageID, t.outboxID, feishuMark(t.ctx, m.hub, t.outboxID))
}

// showAgain goes on with the card of a sentence that is sent once more, maybe to
// another session. With a second card this one would stay open, and take the next
// answer of its session.
func (m *feishuLiveManager) showAgain(ctx context.Context, t *feishuLiveTurn, res SendResult) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.over() {
		return // the turn has ended already, and it says so
	}
	m.turns = append(slices.DeleteFunc(m.turns, func(other *feishuLiveTurn) bool { return other == t }), t)
	t.mu.Lock()
	t.again = feishuAgain(ctx, m.hub, t.outboxID) // or it could not close its row
	t.goesTo(res)
	t.mu.Unlock()
	t.wake(true)
	m.wg.Go(func() {
		if _, words, state := endedUnseen(context.WithoutCancel(ctx), m.hub, t); words != "" {
			t.end(words, state)
		}
		m.showPlace(t)
		t.wake(true)
	})
}

// goesTo says on a card who does the work now. The caller holds both locks.
func (t *feishuLiveTurn) goesTo(res SendResult) {
	t.sessionID = res.SessionID
	t.snap.SessionID, t.snap.NodeName, t.snap.Harness, t.snap.Model = string(res.SessionID), res.NodeName, string(res.Harness), res.Model
	t.snap.Notice = strings.TrimSpace(res.Notice + "\n\n" + strings.Join(t.receipts, "\n\n"))
}

func (m *feishuLiveManager) running(session domain.SessionID) *feishuLiveTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.open(session)
}

// findTurn finds the latest turn whose answer has not reached Feishu, of a
// session or else of a conversation.
func (m *feishuLiveManager) findTurn(thread domain.ThreadID, session domain.SessionID) *feishuLiveTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range slices.Backward(m.turns) {
		if t.sessionID == session || session == "" && t.threadID == thread {
			return t
		}
	}
	return nil
}

func (m *feishuLiveManager) removeTurn(t *feishuLiveTurn) {
	m.mu.Lock()
	m.turns = slices.DeleteFunc(m.turns, func(other *feishuLiveTurn) bool { return other == t })
	m.mu.Unlock()
}

// carryOn keeps the card open for the executor that takes over at a limit.
func (m *feishuLiveManager) carryOn(from domain.SessionID, res SendResult) {
	if t := m.running(from); t != nil {
		m.move(t, res)
	}
}

// move hands a card to the session that has its turn now, and reports whether it
// was somebody else's before. Words said into that turn may have a card with
// that session already, and the later ones get the answer.
func (m *feishuLiveManager) move(t *feishuLiveTurn, res SendResult) bool {
	tier := tierNote(t.ctx, m.hub, res.SessionID)
	m.mu.Lock()
	first := m.open(res.SessionID)
	t.mu.Lock() // it hears the new one from here on, but after what is read now
	moves := !t.finished && t.sessionID != res.SessionID
	if moves {
		t.goesTo(res)
		t.moved, t.snap.Waits, t.snap.Tier = true, "", tier
		if first != nil {
			t.snap.Notice = "" // it is on the other one
			first.handOn(t)
		}
	}
	m.mu.Unlock()
	if moves && first == nil {
		_, turn := readRow(t.ctx, m.hub, t.outboxID)
		t.hearSoFar(m.hub, turn)
	}
	t.mu.Unlock()
	if moves {
		joinTurn(t.ctx, m.hub, t.outboxID, res)
		t.wake(true)
	}
	return moves
}

// hearSoFar gives a card what its turn has said until now. Somebody else who goes
// on after half an answer says it anew. The caller holds its lock.
func (t *feishuLiveTurn) hearSoFar(h *Hub, turn domain.MessageID) {
	said, _ := saidIn(t.ctx, h, domain.Message{ID: turn, ThreadID: t.threadID})
	if n := len(said); n > 0 {
		t.said = said[n-1].ID
		said[n-1].Unfinished = said[n-1].Unfinished && said[n-1].SessionID != t.sessionID
	}
	t.finalText = feishu.WholeAnswer(said)
	if t.snap.Markdown = t.finalText; !t.showProcess {
		return
	}
	saying, _ := h.store.OpenDraft(t.ctx, t.threadID, t.sessionID)
	t.draft, t.revision, t.snap.Markdown = saying.ID, saying.Revision, strings.TrimSpace(t.finalText+"\n\n"+saying.Text)
}

// missed ends a turn that was over before its card could hear of it. It reports
// whether somebody else answers the message.
func (m *feishuLiveManager) missed(t *feishuLiveTurn) bool {
	told, words, state := endedUnseen(t.ctx, m.hub, t)
	if words != "" {
		t.end(words, state)
		t.wake(true)
	}
	return told
}

// addReceipt adds what Alex did on request to the card of the running turn.
func (m *feishuLiveManager) addReceipt(session domain.SessionID, text string) {
	if m == nil {
		return
	}
	t := m.running(session)
	if t == nil {
		return
	}
	t.mu.Lock()
	t.receipts = append(t.receipts, text)
	t.snap.Notice = strings.TrimSpace(t.snap.Notice + "\n\n" + text)
	t.mu.Unlock()
	t.wake(true)
}

func (m *feishuLiveManager) openCard(ctx context.Context, t *feishuLiveTurn, snap feishu.TurnCardSnapshot, opts feishu.TurnCardOptions) (feishu.TurnCardSession, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	ctx, done := feishu.ToItsEnd(ctx)
	defer done()
	sess, err := t.client.OpenTurnCard(ctx, t.target, snap, opts)
	if err == nil && sess != nil {
		keepCard(ctx, m.hub, t.outboxID, sess)
	}
	return sess, err
}

func (m *feishuLiveManager) runTurn(t *feishuLiveTurn) {
	defer t.cancel()
	defer m.removeTurn(t)
	t.saidBefore(m)

	if m.missed(t) {
		close(t.openDone)
		return
	}

	// 1. Show at once that the message is taken in, or what it waits for.
	m.showPlace(t)

	// 2. Open streaming TurnCard if show_process is enabled.
	if t.showProcess {
		t.mu.Lock()
		initSnap := feishu.CloneTurnSnapshot(t.snap)
		initSnap.Elapsed = m.hub.now().Sub(t.startedAt)
		initOpts := t.opts
		sess := t.cardSess
		t.mu.Unlock()

		var openErr error
		if sess == nil {
			sess, openErr = m.openCard(t.ctx, t, initSnap, initOpts)
		}

		t.mu.Lock()
		if openErr == nil && sess != nil {
			t.cardSess = sess
			if sess.MessageID() != "" {
				t.target.ChainAnchorID = sess.MessageID()
			}
		}
		needImg := t.opts.LoadingImageKey == "" && t.snap.State == feishu.TurnStateRunning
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
			_ = m.finalizeTurn(t.ctx, t)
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

	ticker := time.NewTicker(m.tick)
	defer ticker.Stop()

	flush := func() {
		t.mu.Lock()
		if t.cardSess == nil {
			t.dirty = false
			t.immediate = false
			t.mu.Unlock()
			return
		}
		snap := feishu.CloneTurnSnapshot(t.snap)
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
			t.mu.Lock()
			fin := t.finished
			t.mu.Unlock()
			if fin {
				_ = m.finalizeTurn(t.ctx, t)
			}
			return
		case <-t.wakeCh:
			t.mu.Lock()
			fin, moved := t.finished, t.moved
			imm := t.immediate
			t.moved = false
			t.mu.Unlock()
			if !fin && moved && m.missed(t) {
				return
			}
			if fin {
				stopDebounce()
				_ = m.finalizeTurn(t.ctx, t)
				return
			}
			if imm {
				stopDebounce()
				flush()
				continue
			}
			if debounce == nil {
				debounce = time.NewTimer(feishu.LiveDebounceDelay)
				debounceCh = debounce.C
			}
		case <-debounceCh:
			debounce = nil
			debounceCh = nil
			flush()
		case <-ticker.C:
			m.showPlace(t)
			flush()
		}
	}
}

// showPlace tells what a turn waits for, on its card and with the mark on the
// message, and takes that back once the turn goes on.
func (m *feishuLiveManager) showPlace(t *feishuLiveTurn) {
	m.mu.Lock()
	session := t.sessionID
	m.mu.Unlock()
	state, text, mark := "running", say.T("正在执行"), feishu.ReactionProcessing
	th, err := m.hub.store.GetThread(t.ctx, t.threadID)
	if last, lastErr := m.hub.store.GetLatestSessionByThread(t.ctx, t.threadID); err == nil && lastErr == nil && last.ID == session {
		if last.Status == domain.SessionWaitingApproval {
			t.mu.Lock()
			t.where, t.snap.Phase = "approval", say.T("在等你批准，见另一张卡片。")
			t.snap.Held = t.snap.Phase
			t.mu.Unlock()
			return // the approval card and its mark say more
		}
		if state, text = whereAt(t.ctx, m.hub, th); state != "running" && (th.Status == "queued" || state == "in_terminal") {
			mark = feishu.ReactionQueued
		}
	}
	t.mu.Lock()
	was := t.where
	t.where, t.snap.Held = text, ""
	if state != "running" {
		t.snap.Phase, t.snap.Held, t.snap.Retrying = text, text, ""
	} else if was != "" && was != text {
		t.snap.Phase = say.T("正在处理…")
	}
	t.mu.Unlock()
	if was == text {
		return
	}
	if !m.reactions.SetWhile(t.ctx, t.client, t.target.OriginMessageID, mark, func() bool {
		sess, err := m.hub.store.GetSession(t.ctx, session)
		return err == nil && sess.Status != domain.SessionWaitingApproval
	}) {
		t.mu.Lock()
		t.where = was // the next look shows it, once the owner has answered
		t.mu.Unlock()
	}
}

// errInTurn leaves an answer to the outbox worker.
var errInTurn = errors.New("an earlier answer comes first")

// send has an answer come as messages of its own, unless he is still owed an earlier one
// in the conversation: then it stays in its row, and both are tried at once.
func (m *feishuLiveManager) send(ctx context.Context, t *feishuLiveTurn, to feishu.ReplyTarget, cards []map[string]any, key string) (last string, err error) {
	var owed bool
	if !t.settling {
		_ = m.hub.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM outbox o JOIN outbox mine ON mine.id=?
 WHERE o.status='pending' AND o.channel='feishu' AND o.thread_id=mine.thread_id AND o.thread_id<>'' AND o.rowid<mine.rowid
  AND coalesce(json_extract(o.payload_json,'$.text'),'')<>'' AND json_extract(o.payload_json,'$.bot_scope') IS json_extract(mine.payload_json,'$.bot_scope'))`, t.outboxID).Scan(&owed)
	}
	if owed {
		m.hub.ensureOutboxWorker().Hurry()
		return "", errInTurn
	}
	return t.client.SendReplyCards(ctx, to, cards, key)
}

func (m *feishuLiveManager) finalizeTurn(turnCtx context.Context, t *feishuLiveTurn) error {
	began := m.hub.now()
	t.mu.Lock()
	if t.delivered {
		t.mu.Unlock()
		return nil
	}
	snap := feishu.CloneTurnSnapshot(t.snap)
	snap.Elapsed = m.hub.now().Sub(t.startedAt)
	if snap.State == feishu.TurnStateRunning {
		snap.State = feishu.TurnStateCompleted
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
	again := t.again
	t.delivered = true
	t.mu.Unlock()

	bgCtx, cancel := context.WithTimeout(context.WithoutCancel(turnCtx), 20*time.Second)
	defer cancel()
	snap = restingAtLimit(bgCtx, m.hub, t.threadID, snap)
	finalText = snap.Markdown

	if finalText == "" && snap.State == feishu.TurnStateCompleted {
		told, words := saidUnseen(bgCtx, m.hub, t)
		if told {
			return nil
		}
		finalText, snap.Markdown = words, words
	}

	said, got := finalText, brought{}
	if !target.Restricted {
		got = bring(context.WithoutCancel(turnCtx), m.hub, t.client, outboxID, t.threadID, said)
		finalText += got.note
		snap.Markdown, opts.Pictures = finalText, got.pictures
		bgCtx, cancel = context.WithTimeout(context.WithoutCancel(turnCtx), 20*time.Second)
		defer cancel()
	}
	links := feishu.CardLinkOptions{WebBaseURL: target.WebBaseURL, Brand: t.client.Brand(), LinkOpenMode: target.LinkOpenMode, Pictures: got.pictures}

	var deliveryErr error
	anew, kept, last := true, "", ""
	if sess != nil {
		cardBytes := 0
		if tmpCard := feishu.BuildTurnCard(snap, opts); tmpCard != nil {
			cardBytes, _ = feishu.CardMetrics(tmpCard)
		}
		oversized := utf8.RuneCountInString(finalText) > feishu.MaxCardMarkdownRunes || cardBytes > feishu.SafeCardMaxBytes
		if oversized && finalText != "" {
			// TurnCard keeps concise lead + collapsed trace, remaining body relays via ReplyCards.
			leadSnap := snap
			leadSnap.Markdown, _ = feishu.TruncateMarkdown(finalText, 900, say.T("…（完整内容见下方接力卡片）"))
			deliveryErr = feishu.Harmless(sess.Update(bgCtx, leadSnap, opts))
			relayTarget := target
			if sess.MessageID() != "" {
				relayTarget.ChainAnchorID = sess.MessageID()
			}
			cards := feishu.BuildReplyCards(feishu.ReplyCardInput{
				Markdown:   finalText,
				State:      snap.State,
				WebURL:     snap.WebURL,
				ChatType:   target.ChatType,
				Visibility: target.Visibility,
				Whole:      got.whole,
			}, links)
			if !feishu.Outage(deliveryErr) { // or both are for later
				var rErr error
				if last, rErr = m.send(bgCtx, t, relayTarget, cards, "relay:"+t.seed); rErr != nil {
					deliveryErr = rErr
				}
			}
		} else {
			anew, deliveryErr = false, feishu.Harmless(sess.Update(bgCtx, snap, opts))
		}
	} else if snap.State != feishu.TurnStateMerged && (snap.State != feishu.TurnStateCanceled || finalText != "") { // without a card there is nothing to close
		// The process is not shown, or its card could not be opened: deliver via static Schema 2.0 reply card(s).
		if finalText == "" && snap.State == feishu.TurnStateFailed {
			finalText = snap.ErrorMessage
		}
		if aside := strings.TrimSpace(snap.Notice + "\n\n" + snap.Tier); aside != "" && !target.Restricted {
			finalText = strings.TrimSpace(finalText + "\n\n> " + strings.ReplaceAll(aside, "\n", "\n> ")) // the phone previews the beginning
		}
		replyWebURL := snap.WebURL
		if snap.State == feishu.TurnStateCompleted && got.note == "" && utf8.RuneCountInString(finalText) <= feishu.ReplyFlatThresholdRunes {
			replyWebURL = ""
		}
		cards := feishu.BuildReplyCards(feishu.ReplyCardInput{
			Markdown:     finalText,
			State:        snap.State,
			ErrorMessage: snap.ErrorMessage,
			ThreadID:     string(t.threadID),
			Reply:        snap.Reply,
			AllowRetry:   snap.State == feishu.TurnStateFailed && !target.Restricted,
			Buttons:      feishu.LimitButtons(snap),
			WebURL:       replyWebURL,
			ChatType:     target.ChatType,
			Visibility:   target.Visibility,
			Whole:        got.whole,
		}, links)
		last, deliveryErr = m.send(bgCtx, t, target, cards, "final:"+t.seed)
		if snap.State == feishu.TurnStateResting && len(cards) == 1 {
			kept = last // what it says is over some day, see overOnCard
		}
	}

	if deliveryErr == nil {
		got.follow(bgCtx, m.hub)
		reaction, status := feishu.ReactionDone, "sent"
		switch snap.State {
		case feishu.TurnStateFailed:
			reaction = feishu.ReactionFailed
		case feishu.TurnStateCanceled, feishu.TurnStateUnsent, feishu.TurnStateResting:
			reaction = feishu.ReactionStopped
		case feishu.TurnStateMerged:
			reaction, status = feishu.ReactionStopped, "canceled"
		}
		m.reactions.SetState(bgCtx, t.client, target.OriginMessageID, reaction)
		if outboxID != "" {
			if anew && feishuAgain(bgCtx, m.hub, outboxID) == again {
				_, _ = m.hub.store.PatchOutbox(bgCtx, outboxID, OutboxPayload{Card: kept, Shown: feishu.Shown{Anew: true, Answer: last}})
			}
			_ = m.hub.store.CloseOutbox(bgCtx, outboxID, status, again)
		}
	} else {
		if !feishu.Outage(deliveryErr) && !errors.Is(deliveryErr, errInTurn) { // it is still on its way
			m.reactions.SetState(bgCtx, t.client, target.OriginMessageID, feishu.ReactionFailed)
		}
		// As it was said: whoever sends it again adds the rest.
		fallback := cmp.Or(said, finalText)
		if fallback == "" || snap.State == feishu.TurnStateFailed { // the new card has the answer from the conversation
			fallback = cmp.Or(snap.ErrorMessage, fallback)
		}
		if fallback != "" && feishuAgain(bgCtx, m.hub, outboxID) == again {
			_, _ = m.hub.store.PatchOutbox(bgCtx, outboxID, OutboxPayload{Text: fallback, Shown: feishu.Shown{State: snap.State}, Outage: t.outage.after(began, deliveryErr)})
		}
	}
	m.reactions.Forget(target.OriginMessageID)
	return deliveryErr
}

// OnAssistantDelta appends streaming text to an active Feishu live turn (debounced 350ms).
// The page calls the same words one paragraph, so they share the draft ID.
// Without the process only an answer counts, which comes as a message, also half of one.
func (m *feishuLiveManager) OnAssistantDelta(sessionID domain.SessionID, draft string, revision int, delta string) {
	if delta == "" {
		return
	}
	t := m.running(sessionID)
	if t == nil || !t.showProcess {
		return
	}
	t.mu.Lock()
	if t.draft == draft && revision <= t.revision {
		t.mu.Unlock()
		return
	}
	if t.draft != draft && t.snap.Markdown != "" {
		t.snap.Markdown += "\n\n"
	}
	t.draft, t.revision = draft, revision
	t.snap.Markdown += delta
	t.snap.Phase, t.snap.Retrying = say.T("正在写回答…"), ""
	t.mu.Unlock()
	t.wake(false)
}

// OnToolStarted records a started tool step and triggers an immediate card refresh.
func (m *feishuLiveManager) OnToolStarted(_ domain.ThreadID, sessionID domain.SessionID, tr domain.ToolRun) {
	t := m.running(sessionID)
	if t == nil {
		return
	}
	lbl := protocol.HumanizeTool(tr.Tool)
	step := feishu.ToolStep{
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
	t.snap.Phase, t.snap.Retrying = say.T("正在%s…", lbl.DisplayName), ""
	if lbl.DisplayName == tr.Tool {
		t.snap.Phase = say.T("正在使用工具 %s…", tr.Tool)
	}
	t.mu.Unlock()
	t.wake(true)
}

// OnToolCompleted updates a tool step status/output and triggers an immediate card refresh.
func (m *feishuLiveManager) OnToolCompleted(_ domain.ThreadID, sessionID domain.SessionID, tr domain.ToolRun) {
	t := m.running(sessionID)
	if t == nil {
		return
	}
	lbl := protocol.HumanizeTool(tr.Tool)
	st := "done"
	switch strings.ToLower(strings.TrimSpace(tr.Status)) {
	case "failed", "error", "refused":
		st = "error"
	case "denied":
		st = "denied"
	case "interrupted":
		st = "stopped"
	case "running", "blocked", feishu.Unclear:
		st = tr.Status
	}
	step := feishu.ToolStep{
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

// OnTier shows what a session works with where that is not what was chosen, or
// takes it back.
func (m *feishuLiveManager) OnTier(ctx context.Context, id domain.SessionID) {
	if m == nil {
		return
	}
	t := m.running(id)
	if t == nil {
		return
	}
	note := tierNote(ctx, m.hub, id)
	t.mu.Lock()
	changed := t.snap.Tier != note
	t.snap.Tier = note
	t.mu.Unlock()
	if changed {
		t.wake(true)
	}
}

// OnActivityNote records a thought, why the turn is still running, or that the model
// does not answer and is asked again, and nudges an immediate refresh. The other notes
// are what a command prints, which comes with its step.
func (m *feishuLiveManager) OnActivityNote(_ domain.ThreadID, sessionID domain.SessionID, kind, text string) {
	text = strings.TrimSpace(text)
	thought := strings.EqualFold(kind, "reasoning") || strings.EqualFold(kind, "thinking")
	if kind != protocol.ActivityRetry && (text == "" || !thought && kind != protocol.ActivityNotice) {
		return
	}
	t := m.running(sessionID)
	if t == nil {
		return
	}
	t.mu.Lock()
	switch t.snap.Retrying = ""; kind {
	case protocol.ActivityRetry:
		t.snap.Retrying = text
	case protocol.ActivityNotice:
		t.snap.Waits = text
	default:
		t.snap.Thinking = append(t.snap.Thinking, text)
	}
	t.mu.Unlock()
	t.wake(true)
}

// OnUsageReported names the model that did the work. What it used is on the page.
func (m *feishuLiveManager) OnUsageReported(_ domain.ThreadID, sessionID domain.SessionID, model string, _, _ int64, _ float64) {
	t := m.running(sessionID)
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.snap.Model == "" && strings.TrimSpace(model) != "" {
		t.snap.Model = strings.TrimSpace(model)
	}
	t.mu.Unlock()
	t.wake(false)
}

// OnAssistantMessage stores the authoritative final assistant reply text for an active Feishu live turn.
// What was kept of the same turn before, when it broke off or the owner cut in, stays above it,
// except for the half that the text has whole.
// Returns true if owned by feishuLiveManager (caller MUST NOT attach to Outbox prematurely).
func (m *feishuLiveManager) OnAssistantMessage(sessionID domain.SessionID, id domain.MessageID, text, half string) bool {
	t := m.running(sessionID)
	if t == nil {
		return false
	}
	t.mu.Lock()
	if t.said != id {
		t.said, t.finalText = id, strings.TrimSpace(strings.TrimSuffix(t.finalText, half)+"\n\n"+text)
		t.snap.Markdown = t.finalText
	}
	t.mu.Unlock()
	t.wake(false) // its helpers may take a while yet
	return true
}

// OnSessionTerminal marks the active turn completed/failed/canceled and wakes finalization.
// words say why it failed, or how a turn the owner stopped came to its end.
func (m *feishuLiveManager) OnSessionTerminal(ctx context.Context, _ domain.ThreadID, sessionID domain.SessionID, state feishu.TurnState, words string) {
	t := m.running(sessionID)
	if t == nil {
		if state == feishu.TurnStateCompleted {
			closeUntold(context.WithoutCancel(ctx), m.hub, sessionID)
		}
		return
	}
	at := restingAtLimit(ctx, m.hub, t.threadID, feishu.TurnCardSnapshot{State: state}) // or it looks failed until the last update
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		return
	}
	t.snap.State, t.snap.Limit = at.State, at.Limit
	switch {
	case state == feishu.TurnStateCanceled:
		if t.finalText == "" && t.snap.Markdown != "" { // what is said between steps is no answer
			words += say.T("还没写出结果，上面是它边做边说的话。")
		}
		// Without them half an answer looks like a whole one.
		if text := cmp.Or(strings.TrimSpace(t.finalText), strings.TrimSpace(t.snap.Markdown)); text != "" {
			words = feishu.CloseMarkdownFences(text) + "\n\n> " + words
		} else if t.stopSaid && !t.showProcess {
			words = ""
		}
		t.finalText = words
	case words != "":
		t.snap.ErrorMessage = words
		for i := range t.snap.Tools {
			if t.snap.Tools[i].Status == "running" {
				t.snap.Tools[i].Status = feishu.Unclear
			}
		}
	}
	t.finished = true
	t.mu.Unlock()
	t.wake(true)
}

// OnApprovalRequested sends an interactive GateCard to the conversation the turn came from and
// transitions the origin reaction to Alarm. Anything else reaches the owner through ownerNotices.
func (m *feishuLiveManager) OnApprovalRequested(ctx context.Context, apr domain.Approval, th domain.Thread) {
	t := m.running(apr.SessionID)
	if t == nil {
		return
	}
	t.mu.Lock()
	client, target := t.client, t.target
	t.mu.Unlock()
	ref := m.trackApproval(apr, client, target)
	reqBase := context.WithoutCancel(ctx)
	m.background(func() {
		bgCtx, cancel := context.WithTimeout(reqBase, 15*time.Second)
		defer cancel()

		m.reactions.SetState(bgCtx, client, target.OriginMessageID, feishu.ReactionWaitingHuman)
		if sent, err := m.sendApprovalCard(bgCtx, ref, th.Title); err == nil {
			state := noticeState{Message: sent}
			if route, ok := privateRoute(bgCtx, m.hub, th.ID); ok && route.ChatID == target.ChatID && route.ChatType == target.ChatType {
				state.ApprovalRoute = &route
			}
			_, _ = m.hub.store.CreateOutbox(bgCtx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: noticePrefix + string(apr.ID), PayloadJSON: state.String(), Status: "sent"})
		}
	})
}

// trackApproval must run before the card is sent, so an answer given meanwhile still reaches it.
func (m *feishuLiveManager) trackApproval(apr domain.Approval, client feishu.RichClient, target feishu.ReplyTarget) *feishu.ApprovalCardRef {
	ref := &feishu.ApprovalCardRef{
		Approval:        apr,
		OriginMessageID: target.OriginMessageID,
		Busy:            true,
		Client:          client,
		Target:          target,
	}
	m.mu.Lock()
	m.approvals[apr.ID] = ref
	m.mu.Unlock()
	return ref
}

func (m *feishuLiveManager) sendApprovalCard(ctx context.Context, ref *feishu.ApprovalCardRef, title string) (string, error) {
	card, _ := requestCard(ctx, m.hub, ref.Approval, ref.Target, ref.Client.Brand(), title)
	msgID, err := ref.Client.SendInteractiveCard(ctx, ref.Target, card, "feishu-apr-"+string(ref.Approval.ID))

	ref.Mu.Lock()
	ref.MessageID = msgID
	ref.Mu.Unlock()
	ref.ShowNext(ctx) // it may have been answered while it was on its way
	return msgID, err
}

// requestCard is the card of a request, and whether the owner can approve it there.
func requestCard(ctx context.Context, h *Hub, apr domain.Approval, target feishu.ReplyTarget, brand, title string) (card map[string]any, canApprove bool) {
	webURL := ""
	if !target.Restricted && target.WebBaseURL != "" {
		webURL = strings.TrimRight(target.WebBaseURL, "/") + "/c/" + string(apr.ThreadID)
	}
	return feishu.BuildApprovalCardWithDecision(feishu.ApprovalCardInput{
		Approval:    apr,
		NodeName:    nodeLabel(ctx, h, apr.NodeID),
		ThreadTitle: feishu.CleanThreadTitle(title),
		WebURL:      webURL,
		Restricted:  target.Restricted,
	}, feishu.CardLinkOptions{
		WebBaseURL:   target.WebBaseURL,
		Brand:        brand,
		LinkOpenMode: target.LinkOpenMode,
	})
}

// notAllShown returns the card when the rest cannot be reviewed. Alex
// takes no yes from there: a card that was sent before an update may still have
// the button for it.
func (m *feishuLiveManager) notAllShown(ctx context.Context, apr domain.Approval) map[string]any {
	m.mu.Lock()
	ref := m.approvals[apr.ID]
	m.mu.Unlock()
	var target feishu.ReplyTarget
	if ref != nil {
		target = ref.Target
	} else if route, ok := m.lookupThreadTarget(ctx, apr.ThreadID); ok {
		target = route
	} else { // asked for on the page, so its card went to the owner alone
		target = feishu.ReplyTarget{WebBaseURL: webBase(m.hub), LinkOpenMode: feishu.LinkOpenSidebarSemi}
	}
	th, _ := m.hub.store.GetThread(ctx, apr.ThreadID)
	if card, canApprove := requestCard(ctx, m.hub, apr, target, m.hub.GetFeishuConfig(ctx).Brand, th.Title); !canApprove {
		return card
	}
	return nil
}

func nodeLabel(ctx context.Context, h *Hub, id domain.NodeID) string {
	if n, err := h.store.GetNode(ctx, id); err == nil && n.Name != "" {
		return n.Name
	}
	return string(id)
}

// OnApprovalResolved shows the answer on the approval card and, once nothing else waits for the owner, the
// work as in progress again: after a refusal it goes on another way.
// The first answer stays, unless it was an approval that became void before the device heard of it.
func (m *feishuLiveManager) OnApprovalResolved(ctx context.Context, apr domain.Approval, approved bool, via, resolver, note string, skipPatch bool) {
	m.mu.Lock()
	ref := m.approvals[apr.ID]
	m.mu.Unlock()
	if ref == nil {
		return
	}

	thTitle := ""
	if th, err := m.hub.store.GetThread(ctx, apr.ThreadID); err == nil {
		thTitle = feishu.CleanThreadTitle(th.Title)
	}
	webURL := ""
	if !ref.Target.Restricted && ref.Target.WebBaseURL != "" {
		webURL = strings.TrimRight(ref.Target.WebBaseURL, "/") + "/c/" + string(apr.ThreadID)
	}
	res := feishu.ApprovalResolution{
		Approval:    apr,
		NodeName:    nodeLabel(ctx, m.hub, apr.NodeID),
		ThreadTitle: thTitle,
		Approved:    approved,
		ResolvedVia: via,
		Resolver:    resolver,
		Note:        note,
		ResolvedAt:  m.hub.now(),
		WebURL:      webURL,
		Restricted:  ref.Target.Restricted,
	}

	ref.Mu.Lock()
	if !skipPatch && (!ref.Settled || apr.Status == domain.ApprovalExpired) {
		ref.Next = &res
	}
	ref.Settled = true
	patch := ref.Next != nil && !ref.Busy && ref.MessageID != ""
	ref.Busy = ref.Busy || patch
	ref.Mu.Unlock()

	react := ref.OriginMessageID != ""
	if ref.Client == nil || !patch && !react {
		return
	}
	resBase := context.WithoutCancel(ctx)
	m.background(func() {
		bgCtx, cancel := context.WithTimeout(resBase, 10*time.Second)
		defer cancel()
		if patch {
			ref.ShowNext(bgCtx)
		}
		if react {
			m.reactions.SetWhile(bgCtx, ref.Client, ref.OriginMessageID, feishu.ReactionProcessing, func() bool { return m.goesOn(bgCtx, ref.OriginMessageID) })
		}
	})
}

// goesOn tells whether the turn that a message began is still at work, with
// nothing left in it for the owner to answer.
func (m *feishuLiveManager) goesOn(ctx context.Context, message string) bool {
	var session domain.SessionID
	m.mu.Lock()
	for _, t := range m.turns {
		t.mu.Lock()
		if t.target.OriginMessageID == message && !t.finished {
			session = t.sessionID
		}
		t.mu.Unlock()
	}
	m.mu.Unlock()
	if session == "" {
		return false
	}
	asked, err := m.hub.store.SessionApprovals(ctx, session)
	return err == nil && !slices.ContainsFunc(asked, func(a domain.Approval) bool {
		return a.Status == domain.ApprovalPending && !isToolAsk(a.ID)
	})
}

func (m *feishuLiveManager) patchApprovalCardIfKnown(ctx context.Context, id domain.ApprovalID, card map[string]any, settled bool) {
	m.mu.Lock()
	ref := m.approvals[id]
	m.mu.Unlock()
	if ref == nil {
		return
	}
	ref.Mu.Lock()
	msgID := ref.MessageID
	client, target := ref.Client, ref.Target
	ref.Settled = ref.Settled || settled
	ref.Mu.Unlock()
	if msgID != "" && client != nil {
		_ = client.PatchCard(ctx, target, msgID, card)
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
	ref.Mu.Lock()
	restricted := ref.Target.Restricted
	ref.Mu.Unlock()
	return restricted
}

// lookupThreadTarget resolves the latest known Feishu target audience for a thread.
// Checks active in-memory turns first, then recent Feishu outbox entries.
func (m *feishuLiveManager) lookupThreadTarget(ctx context.Context, tid domain.ThreadID) (feishu.ReplyTarget, bool) {
	if t := m.findTurn(tid, ""); t != nil {
		t.mu.Lock()
		target := t.target
		t.mu.Unlock()
		return target, true
	}
	p, ok := feishuRoute(ctx, m.hub, tid)
	if !ok {
		return feishu.ReplyTarget{}, false
	}
	ct := strings.ToLower(strings.TrimSpace(p.ChatType))
	return feishu.ReplyTarget{
		ChatID:          p.ChatID,
		OriginMessageID: p.ReplyTo,
		ChatType:        ct,
		ThreadID:        string(tid),
		WebBaseURL:      webBase(m.hub),
		LinkOpenMode:    feishu.LinkOpenSidebarSemi,
		Restricted:      ct != "p2p",
	}, true
}

// feishuRoute finds where the latest reply in a conversation went, unless that
// is not for the owner any more.
func feishuRoute(ctx context.Context, h *Hub, tid domain.ThreadID) (OutboxPayload, bool) {
	for _, status := range []string{"pending", "sent"} {
		entries, err := h.store.ListOutbox(ctx, status)
		if err != nil {
			continue
		}
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			if e.Channel != "feishu" || e.ThreadID != tid {
				continue
			}
			var p OutboxPayload
			if json.Unmarshal([]byte(e.PayloadJSON), &p) == nil && p.Recalled == "" && (p.ChatID != "" || p.ReplyTo != "" || p.ChatType != "") {
				return p.address(), !former(ctx, h, &p)
			}
		}
	}
	return OutboxPayload{}, false
}
