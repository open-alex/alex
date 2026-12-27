package hub

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// feishuPatience is how long a picture waits for the words that go with it.
// Leaving the album and typing a short question on a phone takes about that
// long, and without the question nobody can tell what the picture is for.
const feishuPatience = 10 * time.Second

// feishuOnlyParts is what the model hears when nothing was said about a picture.
var feishuOnlyParts = say.Later("请查看随消息提交的附件。")

// feishuKept is a message as it came. Feishu takes it for delivered, so it stays
// in its row until something has come of it.
type feishuKept struct {
	FeishuInboundEvent
	Parts     []messageResource `json:"parts,omitempty"`
	Binding   string            `json:"binding,omitempty"`
	SentAt    time.Time         `json:"sent_at,omitzero"`
	FirstPart time.Time         `json:"first_part,omitzero"`
}

func keepEvent(ev FeishuInboundEvent) *feishuKept {
	return &feishuKept{ev, ev.resources, ev.ownerBinding, ev.sentAt, ev.firstPart}
}

func (k *feishuKept) event(bot *botConnection) FeishuInboundEvent {
	ev := k.FeishuInboundEvent
	ev.resources, ev.ownerBinding, ev.bot = k.Parts, k.Binding, bot
	ev.sentAt, ev.firstPart = k.SentAt, k.FirstPart
	return ev
}

// feishuTaken is a message between its arrival and what comes of it.
type feishuTaken struct {
	ev       FeishuInboundEvent
	cfg      domain.FeishuConfig
	reply    *feishuReply
	late     bool              // left over from before a restart
	before   *feishuTaken      // what was said before it in a private chat
	next     chan *feishuTaken // what was said after it
	partGone chan struct{}     // while waiting for words, closed if a joined upload was recalled
	gone     chan struct{}     // closed when its author took it back
	done     chan struct{}     // closed when res says what came of it
	res      SendResult
	cancel   context.CancelFunc // breaks off, and the row keeps the message for the next start
}

func newFeishuTaken(cfg domain.FeishuConfig, ev FeishuInboundEvent) *feishuTaken {
	t := &feishuTaken{ev: ev, cfg: cfg, cancel: func() {}, next: make(chan *feishuTaken, 1), gone: make(chan struct{}), done: make(chan struct{})}
	if ev.wordless() {
		t.partGone = make(chan struct{})
	}
	return t
}

func (t *feishuTaken) key() string { return t.ev.bot.key(t.ev.MessageID) }

// announce makes a message known before its row is written, so that nobody takes
// the row for one that was left behind. It reports false for a second copy.
func (m *feishuLiveManager) announce(t *feishuTaken) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.taken[t.key()] != nil {
		return false
	}
	m.taken[t.key()] = t
	return true
}

func (m *feishuLiveManager) forget(t *feishuTaken) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.taken, t.key())
}

func (m *feishuLiveManager) knows(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.taken[key] != nil
}

// takeBack tells a message that nothing has come of yet that its author took it
// back. It reports whether there is one.
func (m *feishuLiveManager) takeBack(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.taken[key]
	if t != nil && !t.isGone() {
		close(t.gone)
	}
	return t != nil
}

func (t *feishuTaken) isGone() bool {
	select {
	case <-t.gone:
		return true
	default:
		return false
	}
}

// begin marks a message and works on it in its turn. What was said in a row in
// one private chat is taken in a row: the second may belong to what the first is
// about to begin.
func (m *feishuLiveManager) begin(ctx context.Context, t *feishuTaken, mark string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, t.cancel = context.WithCancel(ctx)
	if t.ev.ChatType == "p2p" {
		chat := t.ev.bot.key(t.ev.ChatID)
		if t.before = m.last[chat]; t.before != nil {
			t.before.next <- t
		}
		m.last[chat] = t
	}
	if rich, ok := t.reply.client.(FeishuRichClient); ok && isValidFeishuMessageID(t.ev.MessageID) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		m.reactions.keep(t.ev.MessageID, t.reply.id, mark)
		put := m.reactions.first(ctx, rich, t.ev.MessageID)
		m.wg.Go(func() { defer cancel(); put() })
	}
	m.working.Go(func() { workOn(ctx, m, t) })
}

func workOn(ctx context.Context, m *feishuLiveManager, t *feishuTaken) {
	h := m.hub
	defer t.cancel()
	defer close(t.done)
	defer func() {
		m.forget(t)
		if t.ev.bot == nil {
			return
		}
		// It may have been switched off while the message was on its way.
		if err := silenceBots(ctx, h); err != nil {
			feishuLog("消息 %s 的机器人停用了，没收好尾: %v", t.ev.MessageID, err)
		}
	}()
	if t.before != nil {
		select {
		case <-t.before.done:
		case <-ctx.Done():
			return
		}
	}
	t.ev.afterMissingFiles = t.followsMissingFiles(ctx, h)
	t.before = nil
	if t.late {
		awaitDevice(ctx, h)
	}
	var joined bool
	var res SendResult
	var err error
	if t.ev.ChatType == "p2p" && t.ev.wordless() && len(t.ev.resources) <= feishuMaxParts {
		joined, err = t.joinWords(ctx, m)
	}
	if joined || t.isGone() {
		t.reply.leave(ctx)
		return
	}
	if ctx.Err() != nil {
		return
	}
	if err == nil {
		res, err = h.startFromFeishu(ctx, t.cfg, t.ev, t.reply)
	} else {
		t.ev.resources = nil // no download or reaction on a recalled message
		err = unreadBatch(ctx, h, t.reply, t.ev, err)
	}
	if ctx.Err() != nil {
		return // the next start finds out from the row how far it got
	}
	_, _ = h.store.PatchOutbox(context.WithoutCancel(ctx), t.reply.id, map[string]any{"kept": nil})
	if err != nil {
		res = t.reply.fail(ctx, t.cfg, t.ev, res, err)
	} else {
		t.reply.answer(ctx, t.cfg, res)
	}
	t.res = res
	h.bus.Publish("feishu.inbound", map[string]any{"message_id": t.ev.MessageID, "chat_id": t.ev.ChatID, "thread_id": res.ThreadID})
	m.forget(t)
	if t.isGone() {
		_, _ = h.HandleFeishuRecall(ctx, t.key())
	}
}

// wordless is a message that brings something without saying what to do with it.
func (ev FeishuInboundEvent) wordless() bool {
	return ev.MsgType == "image" || ev.MsgType == "file" || len(ev.resources) > 0 && strings.TrimSpace(ev.Text) == ""
}

// joinWords waits for what is said after a picture and hands the picture over to
// it, if it goes with it.
func (t *feishuTaken) joinWords(ctx context.Context, m *feishuLiveManager) (bool, error) {
	wait := m.patience
	if len(t.ev.resources) > 1 {
		// Typing a question about several files takes longer than a caption.
		// Ordinary text never enters this wait.
		wait = min(3*wait, 30*time.Second)
	}
	patience := time.NewTimer(wait)
	defer patience.Stop()
	var next *feishuTaken
	withdrawn := t.partGone
	select {
	case next = <-t.next:
	case <-withdrawn:
	case <-patience.C:
	case <-t.gone:
	case <-ctx.Done():
	}
	// Seal the batch under the same lock that accepts a recall. After
	// this point an already dispatched sentence has its own recall path.
	m.mu.Lock()
	t.partGone = nil
	m.mu.Unlock()
	select {
	case <-withdrawn:
		return false, say.Errorf("这批里有附件已撤回，整批都没有交给助手。需要处理的附件请重新发送。")
	default:
	}
	if next == nil || t.isGone() || !next.goesWith(t) {
		return false, nil
	}
	next.ev.resources = slices.Concat(t.ev.resources, next.ev.resources)
	next.ev.firstPart = t.firstFileAt()
	// When the text quotes the picture itself, retain any explicit
	// destination the picture already had.
	next.ev.ParentID, next.ev.RootID = t.ev.ParentID, t.ev.RootID
	bg := context.WithoutCancel(ctx)
	_, _ = m.hub.store.PatchOutbox(bg, next.reply.id, OutboxPayload{Kept: keepEvent(next.ev)})
	_, _ = m.hub.store.PatchOutbox(bg, t.reply.id, OutboxPayload{With: next.key()})
	return true, nil
}

func (m *feishuLiveManager) withdrawPendingPart(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.taken[key]
	if t == nil || t.partGone == nil {
		return false
	}
	select {
	case <-t.partGone:
	default:
		close(t.partGone)
	}
	return true
}

// goesWith tells whether a message belongs to the picture sent right before it.
// "/stop" does: whoever says that does not want the picture looked at either.
func (t *feishuTaken) goesWith(picture *feishuTaken) bool {
	if !t.samePrivateLine(picture) || t.ev.sentAt.Before(picture.ev.sentAt) || !withinFileWindow(picture.firstFileAt(), t.ev.sentAt) {
		return false
	}
	if len(picture.ev.resources)+len(t.ev.resources) > feishuMaxParts || !slices.Contains([]string{"text", "post", "image", "file"}, t.ev.MsgType) {
		return false
	}
	if t.ev.ParentID != "" && !slices.ContainsFunc(picture.ev.resources, func(p messageResource) bool { return p.From == t.ev.ParentID }) {
		return false
	}
	fields := feishuCommandFields(t.ev.MsgType, t.ev.Text)
	return (len(fields) == 0 || fields[0] == "/stop") && !strings.EqualFold(strings.TrimSpace(t.ev.Text), "/new")
}

// takeUpKept goes on with a message that nothing had come of when the Hub went
// away.
func takeUpKept(ctx context.Context, h *Hub, row domain.OutboxEntry, p OutboxPayload) error {
	main, err := readFeishuConfig(ctx, h)
	if err != nil {
		return err
	}
	var bot *botConnection
	if p.BotScope != "" {
		h.feishuMgr.mu.Lock()
		bot = h.feishuMgr.bots[p.BotScope]
		h.feishuMgr.mu.Unlock()
		if bot == nil || bot.client == nil {
			return nil // it may still be connecting, see openBots
		}
	}
	cfg := bot.settings(main)
	kept, mark := p.Kept, p.Shown.Reaction
	p.Kept, p.Shown = nil, feishuShown{}
	t := newFeishuTaken(cfg, kept.event(bot))
	t.late = true
	if p.OwnerScope != "" && p.OwnerScope != feishuOwnerBinding(main) || refuseFeishu(ctx, h, cfg, t.ev) != "" {
		_, err = h.store.UpdateOutboxStatus(ctx, row.ID, "canceled", 0) // somebody else is the owner now
		return err
	}
	if !h.feishuLive.announce(t) {
		return nil
	}
	// The question it was answered with, if any, is asked again.
	if _, err = h.store.ForgetWaiting(ctx, t.key()); err != nil {
		h.feishuLive.forget(t)
		return err
	}
	t.reply = replyTo(ctx, h, p)
	t.reply.id, t.reply.key = row.ID, row.IdempotencyKey
	h.feishuLive.begin(ctx, t, mark)
	return nil
}

// awaitDevice gives the devices the moment they need to come back after a
// restart. Without one, nothing can be started.
func awaitDevice(ctx context.Context, h *Hub) {
	for time.Since(h.startedAt) < 10*time.Second && ctx.Err() == nil {
		h.nodes.mu.RLock()
		online := len(h.nodes.conns)
		h.nodes.mu.RUnlock()
		if online > 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// cannotRead says so when a message is of a kind that nothing can be made of.
func cannotRead(kind string) string {
	switch kind {
	case "", "text", "post", "image", "file", "interactive":
		return ""
	case "audio":
		return say.T("我还听不了语音，这句没有办。请打字说一遍。")
	case "media":
		return say.T("我还看不了视频，这条没有办。请用文字、图片或文件发给我。")
	}
	return say.T("这种消息我还看不了，这条没有办。请用文字、图片或文件发给我。")
}

// pictureTitle names a conversation that begins without a word.
func pictureTitle(h *Hub, parts []messageResource) string {
	if len(parts) > 0 && parts[0].Kind != "image" && parts[0].Name != "" {
		return parts[0].Name
	}
	return say.T("图片 · %s", h.now().Local().Format("15:04"))
}
