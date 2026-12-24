package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

type classifierView struct {
	On         bool            `json:"on"`
	Candidates []candidateView `json:"candidates"`
	Recent     []routeView     `json:"recent"`
}

type candidateView struct {
	ClassifierCandidate
	ID string `json:"id"`
}

type routeView struct {
	store.Route
	Title string `json:"title,omitempty"`
	Asked bool   `json:"asked,omitempty"` // still waits for the owner
}

func viewClassifier(ctx context.Context, h *Hub, c Classifier) classifierView {
	v := classifierView{On: c.On, Candidates: []candidateView{}, Recent: []routeView{}}
	for _, one := range c.Candidates {
		v.Candidates = append(v.Candidates, candidateView{one, one.id()})
	}
	recent, _ := h.store.RecentRoutes(ctx, 20)
	for _, r := range recent {
		// The choice names the conversation by id, which says nothing to a reader.
		verb, id := decide.Target(r.Choice)
		one := routeView{Route: r, Asked: r.Waiting != ""}
		one.Choice = verb
		if th, err := h.store.GetThread(ctx, domain.ThreadID(id)); id != "" && err == nil {
			one.Title = plainLabel(cleanThreadTitle(th.Title), 40)
		}
		one.Picked, _ = decide.Target(r.Picked)
		v.Recent = append(v.Recent, one)
	}
	return v
}

// routesIn tells the page which messages of a conversation were put there by
// Alex, and by whom, so that the owner can move a wrong one.
func routesIn(ctx context.Context, h *Hub, tid domain.ThreadID) map[domain.MessageID]store.Route {
	list, err := h.store.RoutesInThread(ctx, tid)
	if err != nil {
		return map[domain.MessageID]store.Route{}
	}
	return list
}

func routeHandlers(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/classifier", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, viewClassifier(r.Context(), h, readClassifier(r.Context(), h)))
	})
	mux.HandleFunc("PUT /api/v1/classifier", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Classifier
			Keys map[string]string `json:"keys"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		saved, err := saveClassifier(r.Context(), h, body.Classifier, body.Keys)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, viewClassifier(r.Context(), h, saved))
	})
	mux.HandleFunc("POST /api/v1/classifier/{id}/try", func(w http.ResponseWriter, r *http.Request) {
		// It costs a while and perhaps money, so a closed page does not waste it.
		c, err := tryClassifier(context.WithoutCancel(r.Context()), h, r.PathValue("id"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, viewClassifier(r.Context(), h, c))
	})
	mux.HandleFunc("GET /api/v1/routes/waiting", func(w http.ResponseWriter, r *http.Request) {
		ctx, out := r.Context(), []RouteQuestion{}
		if h.ownerWorkspace(r) {
			list, err := h.store.WaitingRoutes(ctx)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			live, err := h.store.LiveTurns(ctx, "")
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			for _, one := range list {
				var kept waiting
				if json.Unmarshal([]byte(one.Waiting), &kept) == nil {
					out = append(out, asOfNow(kept, meant(ctx, h, kept, one.At, live), live, func(tid domain.ThreadID) string {
						th, _ := h.store.GetThread(ctx, tid)
						return plainLabel(cleanThreadTitle(th.Title), 24)
					}))
				}
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /api/v1/routes/{id}/pick", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Choice string `json:"choice"`
		}
		answerRoute(h, w, r, &body, func(ctx context.Context, who SendRequest) (SendResult, error) {
			res, req, err := pickRoute(ctx, h, r.PathValue("id"), body.Choice, who)
			if err == nil {
				followPicked(ctx, h, req, res)
			}
			return res, err
		})
	})
	mux.HandleFunc("POST /api/v1/routes/{id}/move", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ThreadID domain.ThreadID `json:"thread_id"`
		}
		answerRoute(h, w, r, &body, func(ctx context.Context, who SendRequest) (SendResult, error) {
			return moveRoute(ctx, h, r.PathValue("id"), body.ThreadID, who)
		})
	})
}

func answerRoute(h *Hub, w http.ResponseWriter, r *http.Request, body any, do func(context.Context, SendRequest) (SendResult, error)) {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	var who SendRequest
	h.identifyWebRequest(r, &who)
	res, err := do(context.WithoutCancel(r.Context()), who)
	if err != nil {
		http.Error(w, failureReason(r.Context(), h, err), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// leave stops the turn that a sentence began in a conversation it is taken out
// of. Whatever else was said to that turn, or waits behind it, is none of that
// sentence's business: it goes out as soon as the turn is over, unless the turn
// got everything done all the same, as on a device the stop did not reach.
func leave(ctx context.Context, h *Hub, msg domain.Message) (note string, err error) {
	defer goOn(ctx, h, msg.ThreadID, "") // it may be over at once
	ctx, release := hold(ctx, h, msg.ThreadID)
	defer release()
	live, err := h.store.LiveTurns(ctx, msg.ThreadID)
	if err != nil || len(live) == 0 {
		return "", err
	}
	k := slices.IndexFunc(live, func(d store.Delivery) bool { return d.Item.InputID == msg.ID })
	if k < 0 {
		return say.T("原来在做的事听到过这句，仍在继续；不要它了就点停止。"), nil
	}
	turn := live[k].Item.ID
	heard, err := h.store.FollowupsOf(ctx, turn)
	if err != nil {
		return "", err
	}
	mark := func(past string) {
		for _, f := range heard {
			if f.Past = past; f.Message != msg.ID {
				_, _ = h.store.MoveFollowup(ctx, f, store.FollowupSent)
			}
		}
	}
	mark(turn) // endTurn gives them back
	said, err := h.InterruptThread(ctx, msg.ThreadID, "moved")
	if err != nil {
		mark("")
		return say.T("因为它开始的这一轮：%s", failureReason(ctx, h, err)), nil
	}
	words, err := h.store.Followups(ctx, msg.ThreadID)
	if err != nil {
		return "", err
	}
	for _, f := range words {
		if f.Message == msg.ID || f.Status != store.FollowupHeld {
			continue
		}
		f.Past = turn
		if _, err = h.store.MoveFollowup(ctx, f, store.FollowupHeld); err != nil {
			return "", err
		}
	}
	return say.T("因为它开始的这一轮：%s", said), nil
}

// cameBefore shows a new conversation what a sentence came after where it was
// said. "One more, but stricter" means nothing without it.
func cameBefore(ctx context.Context, h *Hub, msg domain.Message) (string, error) {
	list, err := h.store.ListMessages(ctx, msg.ThreadID, 100)
	if err != nil {
		return "", err
	}
	asked, answered := "", ""
	for _, m := range list {
		switch {
		case m.ID == msg.ID && asked != "":
			block, _ := WrapExternalData("conversation", "before_it", "[user]: "+clip(scrub(asked), 600)+"\n[assistant]: "+clip(scrub(answered), 1200))
			return "\n\n这句话是从另一条对话挪过来的，那边前面说的是下面这些，只用来看懂它：\n" + block, nil
		case m.ID == msg.ID:
			return "", nil
		case m.Recalled:
		case m.SenderType == "user":
			asked, answered = m.Content, ""
		case m.SenderType == "assistant":
			answered = strings.TrimSpace(answered + "\n" + m.Content)
		}
	}
	return "", nil
}

// moveRoute sends a sentence that went to the wrong conversation to another one,
// or to a new one. What the wrong one began because of it is stopped.
func moveRoute(ctx context.Context, h *Hub, id string, to domain.ThreadID, who SendRequest) (SendResult, error) {
	if !h.verifiedOwner(ctx, who.ownerBinding) {
		return SendResult{}, refusal(say.T("只有本人能改"))
	}
	release, err := holdRoute(h, id)
	if err != nil {
		return SendResult{}, err
	}
	defer release()
	log, err := h.store.RouteByID(ctx, id)
	if err != nil {
		return SendResult{}, err
	}
	if log.MovedTo != "" {
		return SendResult{}, refusal(say.T("这句已经改过一次了，请到新的那条对话里再改"))
	}
	msg, err := h.store.GetMessageByExternalID(ctx, log.Message)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (msg.Recalled || msg.SenderType != "user" || msg.ThreadID != log.ThreadID) {
		return SendResult{}, refusal(say.T("这句话已经不在原来的对话里了"))
	}
	if err != nil {
		return SendResult{}, err
	}
	if to == msg.ThreadID {
		return SendResult{}, refusal(say.T("它就在这条对话里"))
	}
	// Moved, it counts as what the owner says now.
	from, err := h.store.GetThread(ctx, msg.ThreadID)
	his, e := h.store.IsOwnerWord(ctx, msg.ID)
	if err = cmp.Or(err, e); err != nil {
		return SendResult{}, err
	}
	if !his || !h.localProfileAllowed(ctx, from) {
		return SendResult{}, refusal(say.T("Alex 分不清是不是你本人说的，不能替你挪走。要办这件事，自己在新对话里说一遍"))
	}
	if msg.Truncated { // saved before Alex kept long words whole
		return SendResult{}, refusal(say.T("这句太长，Alex 只留了开头和结尾，搬过去会缺中间。请把原文复制到那条对话里再发一次"))
	}
	// What Alex answered by itself has no session.
	was, err := h.store.GetLatestSessionByThread(ctx, msg.ThreadID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SendResult{}, err
	}
	q := quote{Message: log.Quoted, text: quoteForModel(ctx, h, log.Quoted)}
	req := SendRequest{Channel: "web", ThreadID: to, Prompt: msg.Content, modelPrompt: msg.Content + q.text, quoted: &q, by: who.by, ownerBinding: who.ownerBinding, Tier: was.Tier, PermissionMode: log.Permission, placed: to != ""}
	if log.Permission != "" { // it goes along, and opens nothing up there
		req.PermissionMode = lesser(log.Permission, tierOf(ctx, h, SendRequest{ThreadID: to}))
	}
	req.PermissionMode = turnTier(ctx, h, req, log.At)
	title := say.T("新对话")
	if to != "" {
		th, err := h.store.GetThread(ctx, to)
		if err != nil {
			return SendResult{}, err
		}
		title = plainLabel(cleanThreadTitle(th.Title), 48)
		if !h.localProfileAllowed(ctx, th) {
			return SendResult{}, refusal(say.T("「%s」是群里的对话，别人也看得到，不能直接挪过去。真要在那里说，打开它自己发", title))
		}
		req.Tier = "" // as that conversation has it
	} else {
		if err = inDefaultProject(ctx, h, &req); err != nil {
			return SendResult{}, err
		}
		if q.text == "" { // a quote already says what it is about
			before, err := cameBefore(ctx, h, msg)
			if err != nil {
				return SendResult{}, err
			}
			req.modelPrompt += before
		}
	}
	for _, a := range msg.Attachments {
		req.AssetIDs = append(req.AssetIDs, a.ID)
	}
	next := store.Route{ID: domain.NewID("rte"), At: h.now(), Channel: "web", By: byOwner, Choice: decide.New, Sure: 1, Quoted: log.Quoted, Permission: log.Permission}
	next.Message, req.ExternalMsgID = next.ID, next.ID
	if to != "" {
		next.Choice = decide.Say + "_" + string(to)
	}
	// First where it belongs. If that fails, nothing has changed.
	res, err := h.Send(ctx, req)
	if err != nil {
		return res, err
	}
	next.ThreadID, log.MovedTo = res.ThreadID, res.ThreadID
	if err = errors.Join(h.store.SaveRoute(ctx, next), h.store.SaveRoute(ctx, log)); err != nil {
		return res, err
	}
	note := say.T("这句话改到了「%s」。", title)
	said, err := leave(ctx, h, msg)
	if err != nil {
		return res, err
	}
	note += said
	_, err = h.store.AppendMessage(ctx, domain.Message{ChatID: msg.ChatID, ThreadID: msg.ThreadID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: note})
	h.bus.Publish("thread.updated", map[string]any{"thread_id": msg.ThreadID})
	res.RouteAction = "moved"
	return res, err
}
