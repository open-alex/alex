package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A model that needs the owner to decide puts a question with a few ways to go on, and
// its turn is over. What he picks is said in the conversation as a sentence of his, by
// the way of any other. It gives nobody a right: approvals are elsewhere, and nothing
// here reads or writes one.

const (
	phaseChoice = "choice"

	longestQuestion = 600 // letters
	longestOption   = 40
	longestResult   = 200
)

type choiceOption struct {
	Name        string `json:"name"`
	Result      string `json:"result"`
	Recommended bool   `json:"recommended,omitempty"`
}

// choiceView is a question as the pages show it.
type choiceView struct {
	ID       string            `json:"id"`
	Thread   domain.ThreadID   `json:"thread_id"`
	Message  domain.MessageID  `json:"message_id,omitempty"` // of his, which the turn that asked is for
	Question string            `json:"question"`
	Options  []choiceOption    `json:"options"`
	State    store.ChoiceState `json:"state"`
	Picked   *int              `json:"picked,omitempty"`
	Note     string            `json:"note,omitempty"` // how it ended
	At       time.Time         `json:"at"`
	Ended    *time.Time        `json:"ended_at,omitempty"`
}

func viewChoice(c store.Choice) *choiceView {
	v := &choiceView{ID: c.ID, Thread: c.Thread, Message: c.Message, Question: c.Question, State: c.State, Note: choiceEnd(c), At: c.At}
	for i, o := range c.Options {
		v.Options = append(v.Options, choiceOption{o.Name, o.Result, i == c.Recommended})
	}
	if c.State == store.ChoicePicked {
		v.Picked = &c.Picked
	}
	if !c.Ended.IsZero() {
		v.Ended = &c.Ended
	}
	return v
}

func choiceEnd(c store.Choice) string {
	switch c.State {
	case store.ChoicePicked:
		return pickedWords(c, c.Picked)
	case store.ChoiceTyped:
		return say.T("你在对话里答了")
	case store.ChoiceDismissed:
		return say.T("你先放着了")
	case store.ChoiceReplaced:
		return say.T("后来换了一个问题")
	case store.ChoiceStopped:
		return say.T("你叫停了")
	case store.ChoiceClosed:
		return say.T("对话归档了，或者这件事已经了结")
	}
	return ""
}

func pickedWords(c store.Choice, option int) string {
	return say.T("选了「%s」", c.Options[option].Name)
}

// askChoice is for a turn that works for him, or goes on with what is his by itself.
// What others say puts no question before him.
func askChoice(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, raw json.RawMessage) (any, error) {
	if h == nil {
		return nil, errors.New("nobody is there to ask")
	}
	if by := worksFor(ctx, h, sess); by.Name != theOwner && by.Name != itself || !h.localProfileAllowed(ctx, th) {
		return nil, say.Errorf(cmp.Or(by.unsure, say.Later("这一轮不是在做本人的事，问不了他。把问题写在回答里")))
	}
	c, err := readChoice(raw)
	if err != nil {
		return nil, err
	}
	turn, err := h.store.SpokenTurn(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	c.ID, c.Thread, c.Session, c.Turn, c.Message, c.At = domain.NewID("cho"), th.ID, sess.ID, turn.Command, turn.Message, h.now()
	id := c.ID
	if c, err = h.store.AskChoice(ctx, c); err != nil {
		return nil, err
	}
	if c.ID == id {
		choiceMoved(ctx, h, th.ID)
		askInFeishu(ctx, h, c)
	}
	return map[string]string{"status": "asked", "message": say.T("已经问了。现在把结论写成最后一条答复，结束这一轮，不要等，也不要再问。本人答了会在这条对话里接着，可能要过很久。")}, nil
}

// readChoice takes the arguments of the tool, also those from before it had options.
func readChoice(raw json.RawMessage) (c store.Choice, err error) {
	var q struct {
		Question, Summary, Recommended string
		Options                        []store.ChoiceOption
	}
	if err = json.Unmarshal(raw, &q); err != nil {
		return c, err
	}
	if q.Question == "" && len(q.Options) == 0 {
		q.Question = q.Summary
		q.Options = []store.ChoiceOption{{Name: say.T("可以"), Result: say.T("照这样做下去")}, {Name: say.T("先不要"), Result: say.T("停在这里，什么都不做")}}
	}
	line := func(s string) string { return strings.Join(strings.Fields(scrub(s)), " ") }
	c.Question, c.Recommended = strings.TrimSpace(scrub(q.Question)), -1
	if n := len(q.Options); n < protocol.FewestOptions || n > protocol.MostOptions {
		return c, fmt.Errorf("nothing was asked: %d options, and it takes %d to %d", n, protocol.FewestOptions, protocol.MostOptions)
	}
	if c.Question == "" || utf8.RuneCountInString(c.Question) > longestQuestion {
		return c, fmt.Errorf("nothing was asked: the question takes 1 to %d letters", longestQuestion)
	}
	for i, o := range q.Options {
		o = store.ChoiceOption{Name: line(o.Name), Result: line(o.Result)} // and nothing else a model may have put there
		switch {
		case o.Name == "" || utf8.RuneCountInString(o.Name) > longestOption:
			return c, fmt.Errorf("nothing was asked: the name of an option takes 1 to %d letters", longestOption)
		case o.Result == "" || utf8.RuneCountInString(o.Result) > longestResult:
			return c, fmt.Errorf("nothing was asked: the result of %q takes 1 to %d letters", o.Name, longestResult)
		case slices.ContainsFunc(c.Options, func(other store.ChoiceOption) bool { return other.Name == o.Name }):
			return c, fmt.Errorf("nothing was asked: two options are called %q", o.Name)
		}
		if c.Options = append(c.Options, o); o.Name == line(q.Recommended) {
			c.Recommended = i
		}
	}
	if line(q.Recommended) != "" && c.Recommended < 0 {
		return c, fmt.Errorf("nothing was asked: no option is called %q", q.Recommended)
	}
	return c, nil
}

// choiceMoved shows on the pages and in Feishu how the question of a conversation stands.
func choiceMoved(ctx context.Context, h *Hub, tid domain.ThreadID) {
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	ctx = context.WithoutCancel(ctx)
	h.feishuLive.background(func() { settleChoiceCards(ctx, h) })
}

// endChoice puts the question of a conversation away, if there is one.
func endChoice(ctx context.Context, h *Hub, tid domain.ThreadID, state store.ChoiceState) (bool, error) {
	id, err := h.store.EndChoice(ctx, tid, state, h.now())
	if id != "" {
		choiceMoved(ctx, h, tid)
	}
	return id != "", err
}

// saidInstead is for what he says in a conversation that has a question for him. Nobody
// works out whether it is the answer: a model that still has to know asks again. It is
// told what the question was, as this may be another one.
func saidInstead(ctx context.Context, h *Hub, req *SendRequest) {
	if req.chose || req.missionItemID != "" || req.firing != nil || req.taken != nil || !ownWords(ctx, h, *req) {
		return
	}
	c, err := openChoice(ctx, h, req.ThreadID)
	if err != nil {
		return
	}
	if ended, _ := h.store.EndChoiceByID(ctx, c.ID, store.ChoiceTyped, h.now()); ended {
		choiceMoved(ctx, h, c.Thread)
		req.asked = c.Question
		req.modelPrompt += "\n\n[Alex 的记录] 你问过本人「" + plainLabel(c.Question, 300) + "」。他没有点选项，说的是上面这句。那个问题已经收起，还需要他定就再问。"
	}
}

// leftOpen tells whether he has put the last question of a conversation off. What it was
// about is as unsettled as before, whatever he says there next.
func leftOpen(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	all, err := h.store.ChoicesIn(ctx, tid)
	return err != nil || len(all) > 0 && all[len(all)-1].State == store.ChoiceDismissed
}

// choiceOverError is for whoever comes second.
type choiceOverError struct{ store.Choice }

func (e choiceOverError) Error() string {
	if e.State == store.ChoicePicked {
		return say.T("已经选过了：%s", choiceEnd(e.Choice))
	}
	return say.T("这个问题已经收起了：%s", choiceEnd(e.Choice))
}

// pickChoice takes what he picked, once. The answer is on record before it goes out. If it
// cannot, the question is his again. route is for what comes of a tap in Feishu.
func pickChoice(ctx context.Context, h *Hub, id string, option int, by speaker, route *OutboxPayload) (c store.Choice, res SendResult, err error) {
	if c, err = h.store.GetChoice(ctx, id); err != nil {
		return c, res, err
	}
	if c.State != store.ChoiceOpen {
		return c, res, choiceOverError{c}
	}
	if option < 0 || option >= len(c.Options) {
		return c, res, say.Errorf("没有这个选项")
	}
	req, err := pickedSentence(ctx, h, c, option, by, route)
	if err != nil {
		return c, res, err
	}
	ours, err := h.store.PickChoice(ctx, id, option, req.Channel, pack(req), h.now())
	if err != nil {
		return c, res, err
	}
	if c, err = h.store.GetChoice(ctx, id); err != nil {
		return c, res, err
	}
	if !ours {
		return c, res, choiceOverError{c}
	}
	res, err = sayPicked(ctx, h, c)
	go reconcileWraps(context.WithoutCancel(ctx), h, c.Thread)
	return c, res, err
}

// pickedSentence is the sentence that his click stands for. It goes where his next word there
// would, so that the same session goes on.
func pickedSentence(ctx context.Context, h *Hub, c store.Choice, option int, by speaker, route *OutboxPayload) (SendRequest, error) {
	th, err := h.store.GetThread(ctx, c.Thread)
	if err != nil {
		return SendRequest{}, err
	}
	binding, entry := whoseTask(ctx, h, speaker{Name: itself}, th)
	if binding == "" {
		binding, entry = whoseConversation(ctx, h, th.ID)
	}
	if binding == "" {
		return SendRequest{}, say.Errorf("这条对话不是你的，答不了")
	}
	o := c.Options[option]
	req := SendRequest{ThreadID: th.ID, Channel: "web", ExternalChatID: "main", ExternalMsgID: domain.NewID("pick"), by: by, ownerBinding: binding, saidAt: entry, feishuRoute: route, chose: true, asked: c.Question, Prompt: pickedWords(c, option)}
	if route != nil {
		req.Channel = "feishu"
	}
	req.modelPrompt = req.Prompt + "\n\n[Alex 的记录] 你问过本人「" + plainLabel(c.Question, longestQuestion) + "」。他点的是「" + o.Name + "」，后果是：" + o.Result + "。照这个接着做。这是在选做法，不是批准：要批准的操作照常去要批准。"
	return req, nil
}

// sayPicked says what he picked in the conversation. Under its number it is said once.
func sayPicked(ctx context.Context, h *Hub, c store.Choice) (SendResult, error) {
	ctx = context.WithoutCancel(ctx)
	req := unpack(store.Followup{Request: c.Request})
	if stops := c.Options[c.Picked].Stops; stops != "" { // once more after a restart, which finds nothing left to stop
		req.modelPrompt = req.Prompt + "\n\n[Alex 的记录] 你请本人确认停哪件，他点的是「" + c.Options[c.Picked].Name + "」，Alex 已经照办：" + stopPicked(ctx, h, stops, c.At) + "不用再停一次，也不要重派。用一句话告诉他结果，把这句和他之前让停的那句都销账。"
	}
	res, err := h.Send(ctx, req)
	if err != nil {
		if e := h.store.ReopenChoice(ctx, c.ID); e != nil {
			return res, e
		}
		choiceMoved(ctx, h, c.Thread)
		return res, err
	}
	if err = h.store.ChoiceSent(ctx, c.ID); err != nil {
		return res, err
	}
	if req.feishuRoute != nil && !res.Held { // or answerLater does, when it goes out
		followTap(ctx, h, req, res)
	}
	return res, nil
}

// sendPicked says what a Hub that went down in between did not get to say.
func sendPicked(ctx context.Context, h *Hub) {
	list, _ := h.store.UnsentChoices(ctx, h.now().Add(-time.Minute))
	for _, c := range list {
		if _, err := sayPicked(ctx, h, c); err == nil {
			choiceMoved(ctx, h, c.Thread)
		}
	}
}

func choiceRoutes(h *Hub, mux *http.ServeMux) {
	handle := func(pattern string, do func(r *http.Request, id string) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
			out, err := do(r.WithContext(context.WithoutCancel(r.Context())), r.PathValue("id"))
			var over choiceOverError
			var refused feishu.RefusalError
			switch {
			case errors.As(err, &over):
				http.Error(w, err.Error(), http.StatusConflict)
			case errors.As(err, &refused), errors.Is(err, ErrNoCapable), errors.Is(err, errNodeOffline):
				http.Error(w, notSent(h, r, err), http.StatusBadRequest)
			default:
				answerPage(w, out, err, say.T("这个问题不在了，请刷新"))
			}
		})
	}
	handle("POST /api/v1/choices/{id}/pick", func(r *http.Request, id string) (any, error) {
		in := struct{ Option int }{-1}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		c, res, err := pickChoice(r.Context(), h, id, in.Option, speaker{Name: theOwner, Proved: byHisHand(h, r), Away: !localWeb(r)}, nil)
		if err != nil {
			return nil, err
		}
		choiceMoved(r.Context(), h, c.Thread)
		return map[string]any{"choice": viewChoice(c), "held": res.Held, "status_text": res.StatusText}, nil
	})
	handle("POST /api/v1/choices/{id}/dismiss", func(r *http.Request, id string) (any, error) {
		ended, err := h.store.EndChoiceByID(r.Context(), id, store.ChoiceDismissed, h.now())
		if err != nil {
			return nil, err
		}
		c, err := h.store.GetChoice(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if !ended {
			return nil, choiceOverError{c}
		}
		choiceMoved(r.Context(), h, c.Thread)
		go reconcileWraps(context.WithoutCancel(r.Context()), h, c.Thread)
		return map[string]any{"choice": viewChoice(c)}, nil
	})
}

// choicesIn lists what was asked in a conversation, for its page.
func choicesIn(ctx context.Context, h *Hub, tid domain.ThreadID) ([]*choiceView, error) {
	list, err := h.store.ChoicesIn(ctx, tid)
	out := make([]*choiceView, len(list))
	for i, c := range list {
		out[i] = viewChoice(c)
	}
	return out, err
}

// openChoice is the question that a conversation has for him.
func openChoice(ctx context.Context, h *Hub, tid domain.ThreadID) (store.Choice, error) {
	list, err := h.store.OpenChoices(ctx, tid)
	if err == nil && (tid == "" || len(list) == 0) {
		err = sql.ErrNoRows
	}
	if err != nil {
		return store.Choice{}, err
	}
	return list[0], nil
}
