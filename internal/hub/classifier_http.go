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

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

type classifierView struct {
	DeskSort    bool            `json:"desk_sort,omitempty"`
	TopicMode   string          `json:"topic_mode,omitempty"`
	TopicPaused bool            `json:"topic_paused,omitempty"`
	On          bool            `json:"on"`
	Candidates  []candidateView `json:"candidates"`
	Recent      []routeView     `json:"recent"`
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
	v := classifierView{On: c.On, DeskSort: c.DeskSort, TopicMode: c.TopicMode, Candidates: []candidateView{}, Recent: []routeView{}}
	if c.TopicMode == "auto" {
		v.TopicPaused, _ = h.store.TopicPaused(ctx)
	}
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
			one.Title = plainLabel(feishu.CleanThreadTitle(th.Title), 40)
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
		unmuteGroups(r.Context(), h)
		go reconcileWraps(context.WithoutCancel(r.Context()), h, "")
		writeJSON(w, http.StatusOK, viewClassifier(r.Context(), h, saved))
	})
	mux.HandleFunc("POST /api/v1/classifier/{id}/try", func(w http.ResponseWriter, r *http.Request) {
		// It costs a while and perhaps money, so a closed page does not waste it.
		test := tryClassifier
		if r.URL.Query().Get("topics") == "1" {
			test = tryTopics
		}
		c, err := test(context.WithoutCancel(r.Context()), h, r.PathValue("id"))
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
			again, e := goesOnByItself(ctx, h, "")
			if live, err = append(live, again...), cmp.Or(err, e); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			for _, one := range list {
				var kept waiting
				if json.Unmarshal([]byte(one.Waiting), &kept) == nil {
					q := asOfNow(kept, meant(ctx, h, kept, one.At, live), live, func(tid domain.ThreadID) string {
						th, _ := h.store.GetThread(ctx, tid)
						return plainLabel(feishu.CleanThreadTitle(th.Title), 24)
					})
					availableSplit(ctx, h, &q)
					if one.Picked != decide.Split {
						q.Passed, _ = h.store.OwnerSpokeSince(ctx, one.At, theOwner)
					}
					out = append(out, q)
				}
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /api/v1/routes/{id}/pick", func(w http.ResponseWriter, r *http.Request) {
		var body routePick
		answerRoute(h, w, r, &body, func(ctx context.Context, who SendRequest) (SendResult, error) {
			res, req, err := pickRoute(ctx, h, r.PathValue("id"), body, who)
			if err == nil && body.Choice != "change_part" {
				followPicked(ctx, h, req, res)
			}
			return res, err
		})
	})
	mux.HandleFunc("POST /api/v1/routes/{id}/move", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ThreadID domain.ThreadID    `json:"thread_id"`
			With     []domain.MessageID `json:"with"`
		}
		answerRoute(h, w, r, &body, func(ctx context.Context, who SendRequest) (SendResult, error) {
			return moveRoute(ctx, h, r.PathValue("id"), body.ThreadID, body.With, who)
		})
	})
	mux.HandleFunc("GET /api/v1/routes/{id}/after", func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) {
			http.Error(w, say.T("只有本人能改"), http.StatusForbidden)
			return
		}
		after := []saidAfter{}
		if _, msg, err := movable(r.Context(), h, r.PathValue("id")); err == nil {
			after, err = whatFollowed(r.Context(), h, msg)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		writeJSON(w, http.StatusOK, after)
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

// leave stops the turn that a sentence, or one of those that go with it, began in
// a conversation they are taken out of. Whatever else was said to that turn, or
// waits behind it, is none of their business: it goes out as soon as the turn is
// over, unless the turn got everything done all the same, as on a device the stop
// did not reach. How the stop went is told where the turn is.
func leave(ctx context.Context, h *Hub, tid domain.ThreadID, gone []domain.MessageID) (note string, err error) {
	defer goOn(ctx, h, tid, "") // it may be over at once
	ctx, release := hold(ctx, h, tid)
	defer release()
	live, err := h.store.LiveTurns(ctx, tid)
	if err != nil || len(live) == 0 {
		return "", err
	}
	k := slices.IndexFunc(live, func(d store.Delivery) bool { return slices.Contains(gone, d.Item.InputID) })
	if k < 0 {
		for _, d := range live {
			heard, err := h.store.FollowupsOf(ctx, d.Item.ID)
			if err != nil {
				return "", err
			}
			if slices.ContainsFunc(heard, func(f store.Followup) bool { return slices.Contains(gone, f.Message) }) {
				return say.T("原来在做的事听到过这句，仍在继续；不要它了就点停止。"), nil
			}
		}
		return "", nil
	}
	turn := live[k].Item.ID
	heard, err := h.store.FollowupsOf(ctx, turn)
	if err != nil {
		return "", err
	}
	mark := func(past string) {
		for _, f := range heard {
			if f.Past = past; !slices.Contains(gone, f.Message) && !isRecalled(ctx, h, f.Message) {
				_, _ = h.store.MoveFollowup(ctx, f, store.FollowupSent)
			}
		}
	}
	mark(turn) // endTurn gives them back
	if _, err = h.InterruptThread(ctx, tid, "moved"); err != nil {
		mark("")
		return say.T("它在这里开始的事没能停下：%s", failureReason(ctx, h, err)), nil
	}
	words, err := h.store.Followups(ctx, tid)
	if err != nil {
		return "", err
	}
	for _, f := range words {
		if slices.Contains(gone, f.Message) || f.Status != store.FollowupHeld {
			continue
		}
		f.Past = turn
		if _, err = h.store.MoveFollowup(ctx, f, store.FollowupHeld); err != nil {
			return "", err
		}
	}
	return "", nil
}

// cameBefore shows a new conversation what a sentence came after where it was
// said. "One more, but stricter" means nothing without it. One that still waits there
// has no ID.
func cameBefore(ctx context.Context, h *Hub, msg domain.Message) (string, error) {
	list, err := h.store.ListMessages(ctx, msg.ThreadID, 100)
	if err != nil {
		return "", err
	}
	asked, answered := "", ""
	var before domain.MessageID
	if msg.ID == "" { // it waits there and comes after everything
		list = append(list, msg)
	}
	for _, m := range list {
		switch {
		case m.ID == msg.ID && asked != "":
			block, _ := WrapExternalData("conversation", "before_it", "[user]: "+clip(scrub(asked), 600)+"\n[assistant]: "+clip(scrub(answered), 1200))
			return "\n\n这句话是从另一条对话挪过来的，那边前面说的是下面这些，只用来看懂它：\n" + block + madeIn(ctx, h, before, ""), nil
		case m.ID == msg.ID:
			return "", nil
		case m.Recalled:
		case m.SenderType == "user":
			asked, answered, before = m.Content, "", m.ID
		case m.SenderType == "assistant":
			answered = strings.TrimSpace(answered + "\n" + m.Content)
		}
	}
	return "", nil
}

// movable finds a sentence that can still be taken elsewhere.
func movable(ctx context.Context, h *Hub, id string) (log store.Route, msg domain.Message, err error) {
	if log, err = h.store.RouteByID(ctx, id); err != nil {
		return log, msg, err
	}
	if log.MovedTo != "" {
		return log, msg, feishu.RefusalError(say.T("这句已经改过一次了，请到新的那条对话里再改"))
	}
	msg, err = h.store.GetMessageByExternalID(ctx, log.Message)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (msg.Recalled || msg.SenderType != "user" || msg.ThreadID != log.ThreadID) {
		err = feishu.RefusalError(say.T("这句话已经不在原来的对话里了"))
	}
	return log, msg, err
}

// moveRoute sends a sentence that went to the wrong conversation to another one,
// or to a new one, together with those the owner says belong to it. What the
// wrong one began because of them is stopped.
func moveRoute(ctx context.Context, h *Hub, id string, to domain.ThreadID, with []domain.MessageID, who SendRequest) (SendResult, error) {
	if !h.verifiedOwner(ctx, who.ownerBinding) {
		return SendResult{}, feishu.RefusalError(say.T("只有本人能改"))
	}
	release, err := holdRoute(h, id)
	if err != nil {
		return SendResult{}, err
	}
	defer release()
	log, msg, err := movable(ctx, h, id)
	if err != nil {
		return SendResult{}, err
	}
	if to == msg.ThreadID {
		return SendResult{}, feishu.RefusalError(say.T("它就在这条对话里"))
	}
	after, err := whatFollowed(ctx, h, msg)
	if err != nil {
		return SendResult{}, err
	}
	// Moved, it counts as what the owner says now.
	from, err := h.store.GetThread(ctx, msg.ThreadID)
	his, e := h.store.IsOwnerWord(ctx, msg.ID)
	if err = cmp.Or(err, e); err != nil {
		return SendResult{}, err
	}
	if !his || !h.localProfileAllowed(ctx, from) {
		return SendResult{}, feishu.RefusalError(say.T("Alex 分不清是不是你本人说的，不能替你挪走。要办这件事，自己在新对话里说一遍"))
	}
	after = slices.DeleteFunc(after, func(s saidAfter) bool { return !slices.Contains(with, s.ID) })
	if msg.Truncated || slices.ContainsFunc(after, func(s saidAfter) bool { return s.cut }) { // saved before Alex kept long words whole
		return SendResult{}, feishu.RefusalError(say.T("这句太长，Alex 只留了开头和结尾，搬过去会缺中间。请把原文复制到那条对话里再发一次"))
	}
	// What Alex answered by itself has no session.
	was, err := h.store.GetLatestSessionByThread(ctx, msg.ThreadID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SendResult{}, err
	}
	q := feishu.Quote{Message: log.Quoted, Text: quoteForModel(ctx, h, log.Quoted)}
	req := SendRequest{Channel: "web", ThreadID: to, Prompt: msg.Content, modelPrompt: msg.Content + q.Text, quoted: &q, by: who.by, ownerBinding: who.ownerBinding, Tier: was.Tier, placed: to != "", moved: true}
	origin, prompt := movedPart(ctx, h, log, msg.Content)
	if parent, _ := originalPart(log.ID); parent != "" {
		verb, _ := decide.Target(log.Choice)
		if origin == "" || verb == decide.Stop || who.ownerBinding != webOwner || !splitTarget(ctx, h, from) {
			return SendResult{}, feishu.RefusalError(say.T("原来的对话已经变了，请重新确认去处。"))
		}
		req.modelPrompt, req.placed = prompt, true
	}
	if log.Permission != "" { // it goes along, and opens nothing up there
		req.PermissionMode = lesser(log.Permission, tierOf(ctx, h, req))
	}
	req.PermissionMode = turnTier(ctx, h, req, log.At)
	for _, a := range msg.Attachments {
		req.AssetIDs = append(req.AssetIDs, a.ID)
	}
	gone, keys := []domain.MessageID{msg.ID}, []string{msg.ExternalMsgID}
	for _, s := range after {
		if s.tier != "" { // said together, they get what the narrowest has
			req.PermissionMode = lesser(cmp.Or(req.PermissionMode, h.defaultTier(ctx)), s.tier)
			log.Permission = req.PermissionMode
		}
		req.Prompt, req.modelPrompt = req.Prompt+"\n\n"+s.Text, req.modelPrompt+"\n\n"+s.Text
		req.AssetIDs, gone = append(req.AssetIDs, s.assets...), append(gone, s.ID)
		keys = append(keys, s.key)
	}
	title := say.T("新对话")
	if to != "" {
		th, err := h.store.GetThread(ctx, to)
		if err != nil {
			return SendResult{}, err
		}
		title = plainLabel(feishu.CleanThreadTitle(th.Title), 48)
		if !h.localProfileAllowed(ctx, th) {
			return SendResult{}, feishu.RefusalError(say.T("「%s」是群里的对话，别人也看得到，不能直接挪过去。真要在那里说，打开它自己发", title))
		}
		if origin != "" && !splitTarget(ctx, h, th) {
			return SendResult{}, feishu.RefusalError(say.T("原来的对话已经变了，请重新确认去处。"))
		}
		req.Tier = "" // as that conversation has it
	} else if q.Text == "" && origin == "" { // a quote already says what it is about
		before, err := cameBefore(ctx, h, msg)
		if err != nil {
			return SendResult{}, err
		}
		req.modelPrompt += before
	}
	if err = inDefaultProject(ctx, h, &req); err != nil {
		return SendResult{}, err
	}
	req.modelPrompt += quotedFrom(ctx, h, req, to)
	next := store.Route{ID: domain.NewID("rte"), At: h.now(), Channel: "web", By: byOwner, Choice: decide.New, Sure: 1, Quoted: log.Quoted, Permission: log.Permission}
	if origin != "" {
		if len(after) > 0 || strings.Contains(log.ID, ".with.") {
			// The moved message now contains additional words and is no
			// longer the exact original piece for combining on the timeline.
			next.ID += ".with"
		}
		next.ID += ".from." + origin
		next.Permission = req.PermissionMode
	}
	next.Message, req.ExternalMsgID = next.ID, next.ID
	req.modelPrompt += mentionedWith(ctx, h, next.ID, keys...)
	if to != "" {
		next.Choice = decide.Say + "_" + string(to)
	}
	// First where it belongs. If that fails, nothing has changed.
	res, err := h.Send(ctx, req)
	if err != nil {
		return res, err
	}
	_, _ = callOffLimitWait(ctx, h, msg.ThreadID, "") // it is done there now
	next.ThreadID, log.MovedTo = res.ThreadID, res.ThreadID
	if err = errors.Join(h.store.SaveRoute(ctx, next), h.store.SaveRoute(ctx, log)); err != nil {
		return res, err
	}
	if err = goneAlong(ctx, h, log, after); err != nil {
		return res, err
	}
	note := say.T("「%s」这句改到了「%s」。", plainLabel(msg.Content, 24), title)
	if len(after) > 0 {
		note = say.T("「%s」和后面 %d 句改到了「%s」。", plainLabel(msg.Content, 24), len(after), title)
	}
	said, err := leave(ctx, h, msg.ThreadID, gone)
	if err != nil {
		return res, err
	}
	note += said
	_, err = h.store.AppendMessage(ctx, domain.Message{ChatID: msg.ChatID, ThreadID: msg.ThreadID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: note})
	for _, id := range []domain.ThreadID{msg.ThreadID, res.ThreadID} {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": id})
	}
	res.RouteAction = "moved"
	return res, err
}
