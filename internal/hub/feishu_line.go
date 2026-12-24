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
	Parts   []messageResource `json:"parts,omitempty"`
	Binding string            `json:"binding,omitempty"`
}

func keepEvent(ev FeishuInboundEvent) *feishuKept {
	return &feishuKept{ev, ev.resources, ev.ownerBinding}
}

func (k *feishuKept) event(bot *botConnection) FeishuInboundEvent {
	ev := k.FeishuInboundEvent
	ev.resources, ev.ownerBinding, ev.bot = k.Parts, k.Binding, bot
	return ev
}

// feishuTaken is a message between its arrival and what comes of it.
type feishuTaken struct {
	ev     FeishuInboundEvent
	cfg    domain.FeishuConfig
	reply  *feishuReply
	late   bool              // left over from before a restart
	before *feishuTaken      // what was said before it in a private chat
	next   chan *feishuTaken // what was said after it
	gone   chan struct{}     // closed when its author took it back
	off    []string          // the pictures in it whose author took them back
	done   chan struct{}     // closed when res says what came of it
	res    SendResult
	cancel context.CancelFunc // breaks off, and the row keeps the message for the next start
}

func newFeishuTaken(cfg domain.FeishuConfig, ev FeishuInboundEvent) *feishuTaken {
	return &feishuTaken{ev: ev, cfg: cfg, cancel: func() {}, next: make(chan *feishuTaken, 1), gone: make(chan struct{}), done: make(chan struct{})}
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

// takeOff tells a sentence that nothing has come of yet to go without a picture.
// It reports whether there is one.
func (m *feishuLiveManager) takeOff(words, picture string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.taken[words]
	if t != nil {
		t.off = append(t.off, picture)
	}
	return t != nil
}

// takenOff returns those pictures, once.
func (m *feishuLiveManager) takenOff(t *feishuTaken) (off []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	off, t.off = t.off, nil
	return off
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
	m.working.Go(func() { t.work(ctx, m) })
}

func (t *feishuTaken) work(ctx context.Context, m *feishuLiveManager) {
	h := m.hub
	defer t.cancel()
	defer close(t.done)
	defer m.forget(t)
	if t.before != nil {
		select {
		case <-t.before.done:
		case <-ctx.Done():
			return
		}
		t.before = nil
	}
	if t.late {
		awaitDevice(ctx, h)
	}
	joined := t.ev.ChatType == "p2p" && t.ev.wordless() && t.joinWords(ctx, m)
	if joined || t.isGone() {
		t.reply.leave(ctx)
		t.recallLate(ctx, m)
		return
	}
	off := m.takenOff(t)
	t.ev.resources = slices.DeleteFunc(t.ev.resources, func(p messageResource) bool { return slices.Contains(off, t.ev.bot.key(p.From)) })
	if ctx.Err() != nil {
		return
	}
	res, err := h.startFromFeishu(ctx, t.cfg, t.ev, t.reply)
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
	t.recallLate(ctx, m)
}

// recallLate sees to what was taken back while the message was on its way.
func (t *feishuTaken) recallLate(ctx context.Context, m *feishuLiveManager) {
	m.forget(t)
	if t.isGone() {
		_, _ = m.hub.HandleFeishuRecall(ctx, t.key())
	}
	for _, picture := range m.takenOff(t) {
		_, _ = m.hub.HandleFeishuRecall(ctx, picture)
	}
}

// wordless is a message that brings something without saying what to do with it.
func (ev FeishuInboundEvent) wordless() bool {
	return ev.MsgType == "image" || ev.MsgType == "file" || len(ev.resources) > 0 && strings.TrimSpace(ev.Text) == ""
}

// joinWords waits for what is said after a picture and hands the picture over to
// it, if it goes with it.
func (t *feishuTaken) joinWords(ctx context.Context, m *feishuLiveManager) bool {
	patience := time.NewTimer(m.patience)
	defer patience.Stop()
	select {
	case next := <-t.next:
		if !next.goesWith(t) {
			return false
		}
		next.ev.resources = slices.Concat(t.ev.resources, next.ev.resources)
		if next.ev.ParentID != "" {
			next.ev.ParentID, next.ev.RootID = "", "" // it quotes what it now contains
		}
		bg := context.WithoutCancel(ctx)
		_, _ = m.hub.store.PatchOutbox(bg, next.reply.id, OutboxPayload{Kept: keepEvent(next.ev)})
		_, _ = m.hub.store.PatchOutbox(bg, t.reply.id, OutboxPayload{With: next.key()})
		return true
	case <-patience.C:
	case <-t.gone:
	case <-ctx.Done():
	}
	return false
}

// goesWith tells whether a message belongs to the picture sent right before it.
// "/stop" does: whoever says that does not want the picture looked at either.
func (t *feishuTaken) goesWith(picture *feishuTaken) bool {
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
	cfg, err := readFeishuConfig(ctx, h)
	var bot *botConnection
	if p.BotScope != "" {
		h.feishuMgr.mu.Lock()
		bot = h.feishuMgr.bots[p.BotScope]
		h.feishuMgr.mu.Unlock()
		if bot == nil {
			return nil // it may still be connecting, see startExtraBots
		}
		cfg, err = bot.cfg, nil
	}
	if err != nil {
		return err
	}
	kept, mark := p.Kept, p.Shown.Reaction
	p.Kept, p.Shown = nil, feishuShown{}
	t := newFeishuTaken(cfg, kept.event(bot))
	t.late = true
	if p.OwnerScope != "" && p.OwnerScope != feishuOwnerBinding(cfg) || refuseFeishu(ctx, h, cfg, t.ev) != "" {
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
