package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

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
	Thread  domain.ThreadID   `json:"thread,omitempty"`
	Message domain.MessageID  `json:"message,omitempty"` // whose words were quoted: an answer of Alex, or the owner's own
	About   []domain.ThreadID `json:"about,omitempty"`   // the conversations those words list, when they are about several
	text    string            // those words, as the model got them
}

func (q *quote) about() []domain.ThreadID {
	if q == nil {
		return nil
	}
	return slices.Clone(q.About)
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
	cameOf := func(message string) (p OutboxPayload) {
		if row, err := h.store.OutboxByKey(ctx, "feishu-reply-"+message); err == nil {
			_ = json.Unmarshal([]byte(row.PayloadJSON), &p)
		}
		return p
	}
	for said := ev.bot.key(ev.ParentID); said != ""; said = cameOf(said).With { // a picture is part of the sentence after it
		if m, err := h.store.GetMessageByExternalID(ctx, said); err == nil {
			return &quote{Thread: m.ThreadID, Message: m.ID}
		}
	}
	roots := []string{parent.ParentID}
	if ev.ChatType == "p2p" { // in a topic all messages share one root
		roots = append(roots, parent.RootID, ev.RootID)
	}
	for _, id := range roots {
		if m, err := h.store.GetMessageByExternalID(ctx, ev.bot.key(id)); id != "" && err == nil {
			answer, _, _, _ := answerTo(ctx, h, m)
			switch about := cameOf(ev.bot.key(id)).About; len(about) {
			case 0:
				return &quote{Thread: m.ThreadID, Message: answer}
			case 1:
				return &quote{Thread: about[0], Message: answer}
			default:
				return &quote{About: about, Message: answer}
			}
		}
	}
	thread, _ := h.store.ThreadOfNotice(ctx, ev.ParentID)
	return &quote{Thread: thread}
}

// quoteOnPage takes a message the owner quotes on the page, which he can see there.
func quoteOnPage(ctx context.Context, h *Hub, req *SendRequest) error {
	words, err := h.store.Words(ctx, []domain.MessageID{req.Quote}, 1)
	if err != nil {
		return err
	}
	m, there := words[req.Quote]
	if there && !m.Recalled && ownWords(ctx, h, *req) {
		th, err := h.store.GetThread(ctx, m.ThreadID)
		if err != nil {
			return err
		}
		if h.localProfileAllowed(ctx, th) {
			req.quoted = &quote{Thread: th.ID, Message: m.ID}
			return nil
		}
	}
	return refusal(say.T("你引用的那句找不到了，可能已经撤回。去掉引用再发一次"))
}

// saidIn lists what was answered to a message, oldest first. If it began a turn,
// that is what its executors said before their next turn, whatever others say
// meanwhile. Else it is the last words before the next message or, if that one
// joined the same turn, the first ones after it.
func saidIn(ctx context.Context, h *Hub, m domain.Message) (said []domain.Message, err error) {
	rows, err := h.store.Reader().QueryContext(ctx, `WITH me AS (SELECT rowid AS n FROM messages WHERE id=?1),
 by AS (SELECT session_id AS id FROM instructions WHERE json_extract(item,'$.input_message_id')=?1),
 next AS (SELECT min(m.rowid) AS n FROM messages m, me WHERE m.thread_id=?2 AND m.rowid>me.n AND CASE WHEN EXISTS (SELECT 1 FROM by)
  THEN m.id IN (SELECT json_extract(item,'$.input_message_id') FROM instructions WHERE session_id IN (SELECT id FROM by))
  ELSE m.sender_type='user' AND m.sender_id<>'handoff' END)
 SELECT r.id, r.session_id, r.content, r.unfinished, EXISTS (SELECT 1 FROM by) FROM messages r, me, next WHERE r.thread_id=?2 AND r.sender_type='assistant' AND r.recalled=0 AND r.rowid>me.n
  AND (NOT EXISTS (SELECT 1 FROM by) OR r.session_id IN (SELECT id FROM by) AND r.rowid<coalesce(next.n, r.rowid+1))
 ORDER BY r.rowid<coalesce(next.n, r.rowid+1) DESC, CASE WHEN r.rowid<coalesce(next.n, r.rowid+1) THEN -r.rowid ELSE r.rowid END`, m.ID, m.ThreadID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for began := true; began && rows.Next(); {
		var r domain.Message
		if err := rows.Scan(&r.ID, &r.SessionID, &r.Content, &r.Unfinished, &began); err != nil {
			return nil, err
		}
		said = append(said, r)
	}
	slices.Reverse(said)
	return said, rows.Err()
}

// answerTo finds what was answered to a message, and its last part. half tells that
// the turn ended before it had said everything.
func answerTo(ctx context.Context, h *Hub, m domain.Message) (id domain.MessageID, text string, half bool, err error) {
	said, err := saidIn(ctx, h, m)
	if err != nil || len(said) == 0 {
		return "", "", false, err
	}
	last := said[len(said)-1]
	return last.ID, strings.TrimSpace(wholeAnswer(said[:len(said)-1]) + "\n\n" + last.Content), last.Unfinished, nil
}

// wholeAnswer is what stands above the next words of a turn: its answers before
// the owner cut in or somebody else took it over. Who goes on after a half one
// says it anew.
func wholeAnswer(said []domain.Message) string {
	var parts []string
	for _, m := range said {
		if !m.Unfinished {
			parts = append(parts, m.Content)
		}
	}
	return strings.Join(parts, "\n\n")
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
	listed := func(p place) bool { return slices.Contains(req.quoted.About, p.ID) }
	among := slices.ContainsFunc(near, listed)
	if among {
		q.Text = say.T("你引用的那张卡片里不止一件事，这句还没发出去。点一下说的是哪件：")
	}
	for _, p := range near {
		if (listed(p) || !among && !p.aside) && len(q.Options) < 4 {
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

// picked goes on answering a Feishu message once the owner has chosen what it
// was about. It returns what the card with the question says from then on.
func picked(ctx context.Context, h *Hub, req SendRequest, res SendResult, card string) (text string) {
	cfg, err := readFeishuConfig(ctx, h)
	key := "feishu-reply-" + req.ExternalMsgID
	row, e := h.store.OutboxByKey(ctx, key)
	again := 0
	if err = cmp.Or(err, e); err == nil {
		again, err = h.store.ReopenOutbox(ctx, row.ID)
	}
	if err != nil {
		feishuLog("消息 %s 选好了，但接不上原来的回复: %v", req.feishuRoute.ReplyTo, err)
		return ""
	}
	r := replyTo(ctx, h, *req.feishuRoute)
	// The question went out under the plain key, and Feishu sends each key once.
	r.id, r.key, r.route.Shown.Again = row.ID, key+":picked", again
	rich, ok := r.client.(FeishuRichClient)
	if ok = ok && card != ""; ok {
		r.route.Card = card
	}
	switch {
	case ok && res.RouteAction == "stopped":
		r.link(ctx, res)
		text, going := howStopsGo(ctx, h, r.route.Stops)
		if len(r.route.Stops) == 0 {
			text = res.StatusText
		}
		if !going {
			r.mark(ctx, rich, FeishuReactionDone)
		} else {
			r.mark(ctx, rich, FeishuReactionProcessing)
		}
		if err = r.said(ctx, going); err != nil {
			feishuLog("消息 %s 的回复没记下来: %v", r.route.ReplyTo, err)
		}
		return text
	case ok && res.RouteAction == "status_reply":
		r.mark(ctx, rich, FeishuReactionDone)
		_ = r.said(ctx, false)
		return res.StatusText
	case res.RouteAction == "dropped":
		text = say.T("你在网页上放下了这句，没有发出去。")
	}
	r.answer(ctx, cfg, res)
	return text
}

// followPicked is for a choice made on the page. The question in Feishu must not
// go on asking.
func followPicked(ctx context.Context, h *Hub, req SendRequest, res SendResult) {
	if req.feishuRoute == nil {
		return
	}
	row, _ := h.store.OutboxByKey(ctx, "feishu-reply-"+req.ExternalMsgID)
	var p OutboxPayload
	_ = json.Unmarshal([]byte(row.PayloadJSON), &p)
	text := cmp.Or(picked(ctx, h, req, res, p.Card), say.T("已经在网页上选好了。"))
	r := replyTo(ctx, h, *req.feishuRoute)
	if rich, ok := r.client.(FeishuRichClient); ok && p.Card != "" {
		if err := rich.PatchCard(context.WithoutCancel(ctx), r.target, p.Card, feishuTextCard(rich, r.target, text)); err != nil {
			feishuLog("在网页上选好了，但飞书里那张反问没改成: %v", err)
		}
	}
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
	says := func(text string) map[string]any {
		return BuildFeishuReplyCards(FeishuReplyCardInput{ChatType: "p2p", Markdown: text}, FeishuCardLinkOptions{WebBaseURL: webBase(h), Brand: cfg.Brand})[0]
	}
	card, question := says(say.T("你选了：%s", label)), ""
	if event.Event.Context != nil {
		question = event.Event.Context.OpenMessageID
	}
	ctx = context.WithoutCancel(ctx)
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, feishuCardActionAsyncTimeout)
		defer cancel()
		res, req, err := pickRoute(ctx, h, id, routePick{Choice: choice}, SendRequest{by: fromFeishu(feishuOwnerBinding(cfg)), ownerBinding: feishuOwnerBinding(cfg)})
		if err == nil {
			if text := picked(ctx, h, req, res, question); text != "" {
				card = says(text)
			}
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
		if err := <-done; err != nil {
			card = says(say.T("「%s」没办成：%s", label, failureReason(ctx, h, err)))
		}
		if rich, ok := h.botClient(ctx, w.Feishu.BotScope).(FeishuRichClient); ok && question != "" {
			_ = rich.PatchCard(ctx, replyTo(ctx, h, *w.Feishu).target, question, card)
		}
	}()
	return toast("info", say.T("正在处理，稍等"))
}
