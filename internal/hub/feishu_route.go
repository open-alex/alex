package hub

import (
	"cmp"
	"context"

	"strings"
	"time"
	"unicode"

	"database/sql"
	"errors"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const newTopicKey = "feishu-new-topic:"

// newTopicCommand reads "/new". With words behind it they start a new
// conversation. Alone it counts for the next message in this chat.
func newTopicCommand(ctx context.Context, h *Hub, chat, text string) (rest string, fresh, alone bool, err error) {
	word, rest := text, ""
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		word, rest = text[:i], strings.TrimSpace(text[i:])
	}
	if strings.EqualFold(word, "/new") {
		if rest != "" {
			return rest, true, false, nil
		}
		return "", true, true, h.store.SetSystemState(ctx, newTopicKey+chat, h.now().UTC().Format(time.RFC3339))
	}
	kept, err := h.store.GetSystemState(ctx, newTopicKey+chat)
	if errors.Is(err, sql.ErrNoRows) || err == nil && kept == "" {
		return text, false, false, nil
	}
	if err != nil {
		return text, false, false, err
	}
	at, _ := time.Parse(time.RFC3339, kept)
	return text, h.now().Sub(at) < feishuWarmWindow, false, h.store.SetSystemState(ctx, newTopicKey+chat, "")
}

// quote is what a reply points at, as far as Alex can tell.
type quote struct {
	Thread  domain.ThreadID  `json:"thread,omitempty"`
	Message domain.MessageID `json:"message,omitempty"` // whose words were quoted: an answer of Alex, or the owner's own
	text    string           // those words, as the model got them
}

func (q *quote) words() string {
	if q == nil {
		return ""
	}
	return q.text
}

func (q *quote) thread() domain.ThreadID {
	if q == nil {
		return ""
	}
	return q.Thread
}

// findQuote goes from a message in Feishu to the conversation it belongs to. A
// card of Alex answers one of the owner's messages, or was sent because of one.
func findQuote(ctx context.Context, h *Hub, ev FeishuInboundEvent, parent FeishuMessage) *quote {
	if m, err := h.store.GetMessageByExternalID(ctx, ev.bot.key(ev.ParentID)); err == nil {
		return &quote{Thread: m.ThreadID, Message: m.ID}
	}
	roots := []string{parent.ParentID}
	if ev.ChatType == "p2p" { // in a topic all messages share one root
		roots = append(roots, parent.RootID, ev.RootID)
	}
	for _, id := range roots {
		if m, err := h.store.GetMessageByExternalID(ctx, ev.bot.key(id)); id != "" && err == nil {
			answer, _, _, _ := answerTo(ctx, h, m)
			return &quote{Thread: m.ThreadID, Message: answer}
		}
	}
	thread, _ := h.store.ThreadOfNotice(ctx, ev.ParentID)
	return &quote{Thread: thread}
}

// answerTo finds what was answered to a message. If it began a turn, these are the
// last words of its executors, also of one that took it over, before their next turn,
// whatever others say meanwhile. Else they are the last words before the next message
// or, if that one joined the same turn, the first ones after it. half tells that the
// turn ended before it had said everything.
func answerTo(ctx context.Context, h *Hub, m domain.Message) (id domain.MessageID, text string, half bool, err error) {
	err = h.store.Reader().QueryRowContext(ctx, `WITH me AS (SELECT rowid AS n FROM messages WHERE id=?1),
 later AS (SELECT m.rowid AS n, m.id, m.sender_id FROM messages m, me WHERE m.thread_id=?2 AND m.rowid>me.n AND m.sender_type='user'),
 turn AS (SELECT ?1 AS id UNION ALL SELECT id FROM later WHERE sender_id='handoff' AND n<coalesce((SELECT min(n) FROM later WHERE sender_id<>'handoff'), n+1)),
 by AS (SELECT session_id AS id FROM instructions WHERE json_extract(item,'$.input_message_id') IN (SELECT id FROM turn)
  AND rowid>=coalesce((SELECT min(rowid) FROM instructions WHERE json_extract(item,'$.input_message_id')=?1), 0)),
 next AS (SELECT min(m.rowid) AS n FROM messages m, me WHERE m.thread_id=?2 AND m.rowid>me.n AND CASE WHEN EXISTS (SELECT 1 FROM by)
  THEN m.id NOT IN (SELECT id FROM turn) AND m.id IN (SELECT json_extract(item,'$.input_message_id') FROM instructions WHERE session_id IN (SELECT id FROM by))
  ELSE m.sender_type='user' AND m.sender_id<>'handoff' END)
 SELECT r.id, r.content, r.unfinished FROM messages r, me, next WHERE r.thread_id=?2 AND r.sender_type='assistant' AND r.recalled=0 AND r.rowid>me.n
  AND (NOT EXISTS (SELECT 1 FROM by) OR r.session_id IN (SELECT id FROM by) AND r.rowid<coalesce(next.n, r.rowid+1))
 ORDER BY r.rowid<coalesce(next.n, r.rowid+1) DESC, CASE WHEN r.rowid<coalesce(next.n, r.rowid+1) THEN -r.rowid ELSE r.rowid END LIMIT 1`, m.ID, m.ThreadID).Scan(&id, &text, &half)
	return id, wholeAnswer(ctx, h, m.ID, text), half, err
}

// wholeAnswer puts what a turn had answered before somebody else took it over
// above its last answer. Each of them was asked with a message of its own.
func wholeAnswer(ctx context.Context, h *Hub, turn domain.MessageID, last string) string {
	var all string
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT group_concat(content, char(10)||char(10)) FROM (SELECT r.content FROM messages t JOIN messages m ON m.thread_id=t.thread_id AND m.rowid<=t.rowid
  JOIN instructions i ON i.session_id IN (SELECT id FROM sessions WHERE thread_id=t.thread_id) AND json_extract(i.item,'$.input_message_id')=m.id JOIN messages r ON r.id=json_extract(i.item,'$.reply_message_id')
 WHERE t.id=? AND r.recalled=0 AND m.rowid>=(SELECT max(f.rowid) FROM messages f WHERE f.thread_id=t.thread_id AND f.sender_type='user' AND f.sender_id<>'handoff' AND f.rowid<=t.rowid) ORDER BY m.rowid)`, turn).Scan(&all)
	if !strings.Contains(all, last) { // it came too late to be linked to its turn
		return last
	}
	return all
}

// quoteForModel repeats the quoted words. Even the conversation they come from
// cannot tell by itself that these are the ones the owner means.
func quoteForModel(ctx context.Context, h *Hub, id domain.MessageID) string {
	var who, text string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT sender_type, content FROM messages WHERE id=? AND recalled=0`, id).Scan(&who, &text)
	if err != nil || text == "" {
		return ""
	}
	block, _ := WrapExternalData("conversation", "quoted_message", "[quoted "+who+"]: "+clip(scrub(text), 1200))
	return "\n\n" + block
}

// quotedWith repeats what was quoted with a message that is sent again after a
// restart.
func quotedWith(ctx context.Context, h *Hub, message domain.MessageID) string {
	var id domain.MessageID
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT r.quoted FROM messages m JOIN routes r ON r.message_key=m.external_msg_id WHERE m.id=? AND m.external_msg_id<>''`, message).Scan(&id)
	return quoteForModel(ctx, h, id)
}

// whichQuoted asks what a sentence is about that quotes something Alex cannot
// place. Sending it anywhere else would go against what the owner pointed at.
func whichQuoted(req SendRequest, near []place) *RouteQuestion {
	if req.quoted == nil || req.feishuRoute == nil || req.feishuRoute.FeishuThreadID != "" {
		return nil
	}
	q := RouteQuestion{Text: say.T("没认出你引用的是哪件事，这句还没发出去。点一下它该去哪：")}
	if req.quoted.Thread != "" {
		q.Text = say.T("你引用的那条对话在飞书里接不上，这句还没发出去。点一下它该去哪：")
	}
	for _, p := range near {
		if !p.aside && len(q.Options) < 4 {
			q.Options = append(q.Options, RouteOption{decide.Say + "_" + string(p.ID), say.T("接着说「%s」", plainLabel(cleanThreadTitle(p.Title), 24))})
		}
	}
	if len(q.Options) == 0 {
		return nil
	}
	q.Options = append(q.Options, RouteOption{decide.New, say.T("当成一件新的事")})
	return &q
}

// ask puts the choice under the message, one button for each option.
func (r *feishuReply) ask(ctx context.Context, q *RouteQuestion) {
	var buttons []map[string]any
	for _, o := range q.Options {
		buttons = append(buttons, map[string]any{
			"tag": "button", "text": map[string]any{"tag": "plain_text", "content": o.Label}, "type": "default", "width": "fill", "size": "medium", "margin": "4px 0px 0px 0px",
			"behaviors": []map[string]any{{"type": "callback", "value": map[string]any{"action": "route", "route": q.ID, "choice": o.Choice}}},
		})
	}
	text := q.Text
	if _, rich := r.client.(FeishuRichClient); !rich {
		text += say.T("\n\n到网页首页点选：%s", webBase(r.h))
	}
	r.say(ctx, FeishuTurnStateCompleted, "", text, buttons...)
}

// followPicked goes on answering a Feishu message once the owner has chosen
// what it was about, on the card or on the page.
func followPicked(ctx context.Context, h *Hub, req SendRequest, res SendResult) {
	if req.feishuRoute == nil {
		return
	}
	cfg, err := readFeishuConfig(ctx, h)
	key := "feishu-reply-" + req.ExternalMsgID
	row, e := h.store.OutboxByKey(ctx, key)
	if err = cmp.Or(err, e); err == nil {
		err = h.store.ReopenOutbox(ctx, row.ID)
	}
	if err != nil {
		feishuLog("消息 %s 选好了，但接不上原来的回复: %v", req.feishuRoute.ReplyTo, err)
		return
	}
	r := replyTo(ctx, h, *req.feishuRoute)
	// The question went out under the plain key, and Feishu sends each key once.
	r.id, r.key = row.ID, key+":picked"
	r.answer(ctx, cfg, res)
}

func routeFromCard(ctx context.Context, h *Hub, event *callback.CardActionTriggerEvent, cfg domain.FeishuConfig, budget time.Duration) *callback.CardActionTriggerResponse {
	id, _ := event.Event.Action.Value["route"].(string)
	choice, _ := event.Event.Action.Value["choice"].(string)
	toast := func(kind, text string) *callback.CardActionTriggerResponse {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: kind, Content: text}}
	}
	_, w, err := waitingFor(ctx, h, id)
	if err != nil {
		return toast("info", failureReason(ctx, h, err))
	}
	label := ""
	for _, o := range w.Question.Options {
		if o.Choice == choice {
			label = o.Label
		}
	}
	if label == "" || w.Feishu == nil {
		return toast("error", say.T("没有这个选项"))
	}
	card := BuildFeishuReplyCards(FeishuReplyCardInput{ChatType: "p2p", Markdown: say.T("你选了：%s", label)}, FeishuCardLinkOptions{WebBaseURL: webBase(h), Brand: cfg.Brand})[0]
	ctx = context.WithoutCancel(ctx)
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, feishuCardActionAsyncTimeout)
		defer cancel()
		res, req, err := pickRoute(ctx, h, id, choice, SendRequest{by: speaker{Name: theOwner}, ownerBinding: feishuOwnerBinding(cfg)})
		if err == nil {
			followPicked(ctx, h, req, res)
		}
		done <- err
	}()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			return toast("error", failureReason(ctx, h, err))
		}
		return &callback.CardActionTriggerResponse{Card: &callback.Card{Type: "raw", Data: card}}
	case <-timer.C:
	}
	go func() {
		ctx, cancel := context.WithTimeout(ctx, feishuCardActionAsyncTimeout)
		defer cancel()
		text := ""
		if err := <-done; err != nil {
			text = say.T("「%s」没办成：%s", label, failureReason(ctx, h, err))
			card = BuildFeishuReplyCards(FeishuReplyCardInput{ChatType: "p2p", Markdown: text}, FeishuCardLinkOptions{WebBaseURL: webBase(h), Brand: cfg.Brand})[0]
		}
		if rich, ok := h.getFeishuClient(ctx).(FeishuRichClient); ok && event.Event.Context != nil {
			_ = rich.PatchCard(ctx, event.Event.Context.OpenMessageID, card)
		}
	}()
	return toast("info", say.T("正在处理，稍等"))
}
