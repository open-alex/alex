package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

var threadIDRe = regexp.MustCompile(`thr_[0-9A-Za-z]+`)

// This is a routing window, independent of the lifetime of a Hub or CLI process.
const feishuWarmWindow = 24 * time.Hour

// Who decided where a sentence goes, when no classifier did.
const (
	byRule  = "rule"  // nothing points anywhere, so the fixed rule of that entry
	byOwner = "owner" // the owner said so: a quote, an id, a button, /new
)

// At startup the local node can register before the machine holding the CLI
// session. Give the original node a bounded chance to reconnect before fallback.
func (h *Hub) waitForWarmNode(ctx context.Context, id domain.NodeID) error {
	defer during(ctx, tookDevice)()
	remaining := time.Until(h.startedAt.Add(10 * time.Second))
	if id == "" || remaining <= 0 || h.nodes.IsOnline(id) {
		return nil
	}
	deadline := time.NewTimer(remaining)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return nil
		case <-tick.C:
			if h.nodes.IsOnline(id) {
				return nil
			}
		}
	}
}

// place is a conversation the entry a sentence came through may reach.
type place struct {
	domain.Thread
	running bool     // has something the owner could stop
	turns   []string // which turns that would be
	latest  bool     // the one that a sentence goes on with that points nowhere
	shared  bool     // others read it too
	aside   bool     // in Feishu, a goal or a scheduled task: only for who points at it, or stops it
}

// reachable lists the latest conversations a sentence may go to, latest first.
func reachable(ctx context.Context, h *Hub, req *SendRequest, most int) ([]place, error) {
	live, err := h.store.LiveTurns(ctx, "")
	again, e := goesOnByItself(ctx, h, "")
	if err = cmp.Or(err, e); err != nil {
		return nil, err
	}
	live = append(live, again...)
	going, handed, on := goingOn(ctx, h)
	route := req.feishuRoute
	mine := ownWords(ctx, h, *req)
	also := make([]domain.ThreadID, 0, len(live)) // however long ago it was begun
	for _, d := range live {
		also = append(also, d.Item.ThreadID)
	}
	var spoke []domain.ThreadID
	if mine {
		if spoke, err = spokeOf(ctx, h); err != nil {
			return nil, err
		}
		also = append(also, spoke...)
	}
	var threads, here []domain.Thread // here is what was said in this Feishu chat before
	if route == nil {
		if at := req.quoted.ThreadID(); at != "" {
			also = append(also, at)
		}
		threads, err = h.store.ListThreads(ctx, most)
		for _, id := range also {
			if err == nil && !slices.ContainsFunc(threads, func(th domain.Thread) bool { return th.ID == id }) {
				var th domain.Thread
				th, err = h.store.GetThread(ctx, id)
				threads = append(threads, th)
			}
		}
	} else {
		if req.ExternalChatID == "" {
			req.ExternalChatID = "main"
		}
		if here, err = saidHere(ctx, h, route, most); err == nil {
			threads, err = andElsewhere(ctx, h, *req, here, also, most)
		}
	}
	if err != nil {
		return nil, err
	}
	chats, err := h.store.ChatsOf(ctx, threads)
	if err != nil {
		return nil, err
	}
	var out []place
	var line []domain.ThreadID // a private chat of somebody else is one line of talk, and so is a topic in a group
	for _, th := range threads {
		sess, err := h.store.GetLatestSessionByThread(ctx, th.ID)
		// Answers Alex gave by itself never reached a CLI, so there is nothing in
		// them to continue.
		if errors.Is(err, sql.ErrNoRows) && th.Status == "completed" && th.MissionID == "" {
			continue
		}
		taken := err == nil && sess.Status == domain.SessionDetachedExternal // the owner goes on with it in a terminal
		ch := chats[th.ChatID]
		p := place{Thread: th, shared: route == nil && !ownedIn(ctx, h, th.ID, ch)}
		for _, d := range live {
			if d.Item.ThreadID == th.ID {
				p.running, p.turns = true, append(p.turns, d.Item.ID)
			}
		}
		if on && th.ID == going && !handed.Run.Stopped {
			p.running, p.turns = true, append(p.turns, handed.Run.ID)
		}
		if route != nil {
			if !pageConversation(ctx, h, *req, th) && (ch.ExternalChatID != req.ExternalChatID || (domain.IsExternalTrustDomain(req.ExternalChatID) && ch.TrustDomain != req.ExternalChatID)) {
				continue
			}
			p.aside = ch.Channel != "feishu" && (th.MissionID != "" || ch.Channel == "trigger" || ch.Channel == "mission")
			k := slices.IndexFunc(here, func(o domain.Thread) bool { return o.ID == th.ID })
			// Others in a topic must not talk into work that is under way.
			if !mine && !p.aside && h.now().Sub(th.UpdatedAt) <= feishuWarmWindow && (route.ChatType == "p2p" && k >= 0 || route.FeishuThreadID != "" && k == 0 && atRest(h, sess)) {
				line = append(line, th.ID)
			}
		}
		if !taken || req.Quote != "" && req.quoted.ThreadID() == th.ID { // which says so, rather than have it go elsewhere
			out = append(out, p)
		}
	}
	if len(line) > 0 {
		last, err := h.store.LastSpokenTo(ctx, line)
		if err != nil {
			return nil, err
		}
		for i := range out {
			out[i].latest = out[i].ID == last
		}
	}
	return out, whereHeWas(ctx, h, *req, spoke, here, out)
}

func saidHere(ctx context.Context, h *Hub, route *OutboxPayload, limit int) ([]domain.Thread, error) {
	return h.store.ListFeishuBotThreads(ctx, route.ChatID, route.ChatType, route.FeishuThreadID, route.OwnerScope, route.BotScope, limit)
}

// andElsewhere adds what else a sentence in Feishu may be about: in the owner's
// private chat what he began on the page and, however old they are, what runs,
// where he spoke today and what he points at.
func andElsewhere(ctx context.Context, h *Hub, req SendRequest, here []domain.Thread, also []domain.ThreadID, most int) ([]domain.Thread, error) {
	threads := slices.Clone(here)
	pointed := append(req.quoted.AboutThreads(), domain.ThreadID(threadIDRe.FindString(req.Prompt)), req.quoted.ThreadID())
	more := slices.Clone(pointed)
	if req.feishuRoute.ChatType == "p2p" && h.verifiedOwner(ctx, req.ownerBinding) {
		page, err := h.store.ListPageThreads(ctx, most)
		if err != nil {
			return nil, err
		}
		threads, more = append(threads, page...), append(more, also...)
		if at, _, on := goingOn(ctx, h); on {
			more = append(more, at)
		}
	}
	for _, id := range more {
		if th, err := h.store.GetThread(ctx, id); id != "" && err == nil && pageConversation(ctx, h, req, th) {
			threads = append(threads, th)
		}
	}
	for _, id := range pointed {
		if id == "" || slices.ContainsFunc(threads, func(th domain.Thread) bool { return th.ID == id }) {
			continue
		}
		all, err := saidHere(ctx, h, req.feishuRoute, -1)
		if err != nil {
			return nil, err
		}
		if k := slices.IndexFunc(all, func(th domain.Thread) bool { return th.ID == id }); k >= 0 {
			threads = append(threads, all[k])
		}
	}
	slices.SortStableFunc(threads, func(a, b domain.Thread) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(b.ID, a.ID))
	})
	return slices.CompactFunc(threads, func(a, b domain.Thread) bool { return a.ID == b.ID }), nil
}

// nearest picks what the classifier gets to see. What runs is always there: it
// cannot be stopped otherwise, and "nothing else runs" would not be true.
func nearest(places []place, most int) []place {
	for _, p := range places {
		if p.running && most > 3 {
			most--
		}
	}
	return slices.DeleteFunc(places, func(p place) bool {
		if p.running {
			return false
		}
		most--
		return most < 0
	})
}

// pointed is where the owner put a sentence without leaving anything to guess.
func pointed(req SendRequest, places []place) (choice, why string) {
	at := func(id domain.ThreadID) bool {
		return id != "" && slices.ContainsFunc(places, func(p place) bool { return p.ID == id })
	}
	switch id := domain.ThreadID(threadIDRe.FindString(req.Prompt)); {
	case req.newTopic || req.ForceNewSession:
		return decide.New, say.T("你要求新开一条")
	case req.ThreadID != "":
		return decide.Say + "_" + string(req.ThreadID), say.T("你开着这条对话")
	case at(id):
		return decide.Say + "_" + string(id), say.T("你写了这条对话的编号")
	}
	if id := req.quoted.ThreadID(); at(id) {
		return decide.Say + "_" + string(id), say.T("你引用的消息在这条对话里")
	}
	if _, sets := goalSet(req.Prompt); sets {
		if r := req.feishuRoute; r != nil && r.FeishuThreadID != "" && len(places) > 0 {
			return decide.Say + "_" + string(places[0].ID), say.T("你在这条对话里定下目标")
		}
		return decide.New, say.T("你用 /goal 立了一个新目标")
	}
	// A single upload without a caption can be the screenshot that an
	// earlier answer requested. Let the classifier see the attachment
	// count. Never route a failed batch or several new files this way.
	if req.freshFiles && (!req.wordless || len(req.AssetIDs) != 1) {
		return decide.New, say.T("单独处理这批附件")
	}
	return "", ""
}

// takesUpAgain finds the conversation a sentence is about among those further
// back than the classifier gets to see at first. Common words count for little:
// the ones that few conversations have say most about which one is meant. That
// only looks them up, and a classifier says whether one of them is meant.
func takesUpAgain(ctx context.Context, h *Hub, req SendRequest, words string, near []place) (place, float64, bool) {
	all := earlierPlaces(ctx, h, req, words, near)
	if len(all) == 0 {
		return place{}, 0, false
	}
	said, _ := talks(ctx, h, all)
	v, ok := inPassing(ctx, h, decide.Earlier(said, words), func(ClassifierCandidate) bool { return true }, earlierPatience)
	_, talk := decide.Target(v.Choice)
	k := slices.IndexFunc(said, func(t decide.Talk) bool { return t.ID == talk })
	if !ok || k < 0 || v.Sure < decide.SureEnough {
		return place{}, 0, false
	}
	return all[k], v.Sure, true
}

// earlierPlaces only ranks candidates. The desk asks about them alongside
// the main classification instead of starting another round afterwards.
func earlierPlaces(ctx context.Context, h *Hub, req SendRequest, words string, near []place) []place {
	all, err := reachable(ctx, h, &req, 200)
	if err != nil {
		return nil
	}
	var ids []domain.ThreadID
	all = slices.DeleteFunc(all, func(p place) bool {
		return p.shared || p.aside || slices.ContainsFunc(near, func(n place) bool { return n.ID == p.ID })
	})
	for _, p := range all {
		ids = append(ids, p.ID)
	}
	texts, err := h.store.ThreadTexts(ctx, ids)
	if err != nil || len(texts) == 0 {
		return nil
	}
	score := relevance(texts, words)
	all = slices.DeleteFunc(all, func(p place) bool { return score[p.ID] == 0 })
	slices.SortStableFunc(all, func(a, b place) int { return cmp.Compare(score[b.ID], score[a.ID]) })
	all = all[:min(len(all), 4)]
	return all
}

// relevance only orders candidates. A classifier must still decide whether any match.
func relevance(texts map[domain.ThreadID]string, words string) map[domain.ThreadID]float64 {
	has, in := map[domain.ThreadID]map[string]bool{}, map[string]int{}
	for id, text := range texts {
		has[id] = map[string]bool{}
		for _, w := range sag2.Tokenize(text) {
			if !has[id][w] {
				has[id][w] = true
				in[w]++
			}
		}
	}
	score := map[domain.ThreadID]float64{}
	seen := map[string]bool{}
	for _, w := range sag2.Tokenize(words) {
		if seen[w] || utf8.RuneCountInString(w) < 2 || in[w] > max(3, len(texts)/10) {
			continue
		}
		seen[w] = true
		for id := range has {
			if has[id][w] {
				score[id] += math.Log(1 + float64(len(texts))/float64(in[w]))
			}
		}
	}
	return score
}

// byDefault is where a sentence goes that points nowhere, if nobody can tell
// what it means. It never looks at the words.
func byDefault(places []place) (choice, why string) {
	if k := slices.IndexFunc(places, func(p place) bool { return p.latest }); k >= 0 {
		return decide.Say + "_" + string(places[k].ID), say.T("接着最近一条对话")
	}
	return decide.New, say.T("新开一条对话")
}

// IntakeSend finds out what to do with a sentence that was not said inside a
// conversation. What the owner pointed at counts first. Then the classifier
// says what the words mean, or a fixed rule applies. Unsure, Alex asks.
func (h *Hub) IntakeSend(ctx context.Context, req SendRequest) (SendResult, error) {
	ctx = timed(ctx)
	places, err := reachable(ctx, h, &req, 20)
	if err != nil {
		return SendResult{}, err
	}
	log := store.Route{ID: domain.NewID("rte"), At: h.now(), Channel: cmp.Or(req.Channel, "cli"), By: byOwner, Sure: 1}
	// The page gives its messages no id of their own.
	req.ExternalMsgID = cmp.Or(req.ExternalMsgID, log.ID)
	log.Message, log.Permission = req.ExternalMsgID, req.PermissionMode

	choice, why := pointed(req, places)
	var asked store.Route // what Alex had just asked
	var question RouteQuestion
	mine := ownWords(ctx, h, req)
	if q := req.quoted; q != nil && (mine || choice != "") {
		q.Text = quoteForModel(ctx, h, q.Message)
		req.modelPrompt, log.Quoted = cmp.Or(req.modelPrompt, req.Prompt)+q.Text, q.Message
	}
	if choice == "" {
		if tid, ok := deskFor(ctx, h, req); ok {
			return toDesk(ctx, h, req, log, places, tid)
		}
	}
	if verb, id := decide.Target(choice); choice != "" {
		tid := domain.ThreadID(id)
		if verb == decide.Say && slices.ContainsFunc(places, func(p place) bool { return p.ID == tid && p.running }) && saysStop(ctx, h, &req, tid) {
			choice, why = decide.Stop+"_"+id, say.T("按意思判断")
		} else {
			hearPlace(ctx, h, &req, tid)
		}
	} else {
		c := readClassifier(ctx, h)
		// What others can read is no place for a guess, and what they wrote
		// there is not for the classifier to go by.
		near := nearest(slices.DeleteFunc(slices.Clone(places), func(p place) bool { return p.shared || p.aside && !p.running }), 8)
		if ask := whichQuoted(req, places); ask != nil && mine {
			log.By, log.Choice, log.Sure = byRule, "quote", 0
			return askWhere(ctx, h, req, log, places, *ask)
		}
		at, before, same := inBreath(ctx, h, req, places)
		if same {
			hearPlace(ctx, h, &req, at.ID)
			log.By, log.Choice, log.Sure = before.by.label(), decide.Say+"_"+string(at.ID), before.Sure
			log.Skipped, log.MS = before.skipped, before.took.Milliseconds()
			return carryOut(ctx, h, req, log, places, say.T("按意思判断"))
		}
		if c.On && mine {
			said, just := talks(ctx, h, near)
			where := placesToName(ctx, h, req, "")
			words := wordsToSort(req)
			q := decide.Route(said, just, words)
			cuts := askSplit(req, c, just, &q)
			q.Also = append(q.Also, where.asked...)
			q.Options = slices.DeleteFunc(q.Options, func(o decide.Option) bool {
				verb, talk := decide.Target(o.ID)
				k := slices.IndexFunc(said, func(t decide.Talk) bool { return t.ID == talk })
				return verb == decide.Say && k >= 0 && near[k].aside
			})
			started := time.Now()
			answered := during(ctx, tookJudge)
			v, err := choose(ctx, h, c, q)
			answered()
			if ctx.Err() != nil {
				return SendResult{}, ctx.Err()
			}
			log.Skipped, log.MS = v.skipped, (before.took + v.took).Milliseconds()
			if err == nil {
				if parts := decide.Parts(words, cuts, v.Also[decide.Split]); len(parts) > 0 {
					if preview, ok := splitPreview(ctx, h, req, parts, v, said, just, near); ok {
						log.By, log.Choice, log.Sure = v.by.label(), decide.Split, v.Also[decide.Split].Sure
						return askWhere(ctx, h, req, log, places, preview)
					}
				}
				// Precedence: explicit targets, stop, a new thread and splitting
				// are already resolved. A doubtful status card must not apply
				// guessed destinations or attach a critique to an old task.
				if decide.ReviewOverall(v.Answer) {
					return reviewProgress(ctx, h, req, places, log, v, words, started)
				}
				where.heed(&req, v.Also)
				named := goWith(ctx, h, &req, "", v.by, v.Also[decide.Executor])
				at := func(talk string) int { return slices.IndexFunc(said, func(t decide.Talk) bool { return t.ID == talk }) }
				real := func(choice string) string {
					verb, talk := decide.Target(choice)
					if k := at(talk); k >= 0 {
						return verb + "_" + string(near[k].ID)
					}
					return choice
				}
				log.By, log.Choice, log.Sure = v.by.label(), real(v.Choice), v.Sure
				verb, talk := decide.Target(v.Choice)
				k := at(talk)
				ends := verb == decide.Stop || verb == decide.StopAll || verb == decide.Unclear
				settled := decide.Settled(v.Answer, k >= 0 && near[k].running) && (!ends || v.by.mayStop())
				if verb == decide.New && !decide.SaysNew(v.Answer) || verb == decide.Chat || !settled && !ends {
					from := h.now()
					old, sure, ok := takesUpAgain(ctx, h, req, words, near)
					if log.MS += h.now().Sub(from).Milliseconds(); ok {
						log.Choice, log.Sure, settled = decide.Say+"_"+string(old.ID), sure, true
						if !slices.ContainsFunc(places, func(p place) bool { return p.ID == old.ID }) {
							places = append(places, old)
						}
					}
				}
				if !settled && !ends && len(req.AssetIDs) > 0 {
					// Someone who sends a picture wants it looked at. Where that was done
					// is shown and can be changed.
					if settled = true; verb != decide.Say || k < 0 || near[k].running {
						log.Choice = decide.New
					}
				}
				if !settled {
					ask := asking(v.Answer, real, places, near, at(just.In))
					if ends && !v.by.mayStop() {
						ask.Text = say.T("分类器还没通过试用，停任务前都会先问你；在「模型」页点「存下并试一下」，通过后就直接停。") + ask.Text
					}
					return askWhere(ctx, h, req, log, places, ask)
				}
				if verb == decide.Stop && k >= 0 && named && passedOn(ctx, h, req, near[k].ID) {
					log.Choice = decide.Say + "_" + string(near[k].ID)
				}
				choice, why = log.Choice, say.T("按意思判断")
				if just.In == decide.Which {
					asked, question = lastUnanswered(ctx, h)
					req.modelPrompt = cmp.Or(req.modelPrompt, req.Prompt) + askedBefore(question)
				}
			}
		}
	}
	if choice == "" {
		if req.freshFiles { // no reliable link to a previous conversation
			choice, why = decide.New, say.T("单独处理这批附件")
		} else {
			choice, why = byDefault(places)
		}
		log.By, log.Sure = byRule, 0
	}
	log.Choice = choice
	res, err := carryOut(ctx, h, req, log, places, why)
	if verb, _ := decide.Target(choice); err == nil && verb == decide.Say && question.ID != "" {
		answeredInWords(ctx, h, asked, question, choice)
	}
	return res, err
}

// A second opinion uses only the time left for the original classifier.
// Ambiguity and an unavailable reviewer both need the owner's choice. Falling
// back to the most recent conversation could redirect a live task.
func reviewProgress(ctx context.Context, h *Hub, req SendRequest, places []place, log store.Route, v verdict, words string, started time.Time) (SendResult, error) {
	review, cancel := context.WithDeadline(ctx, started.Add(routePatience(v.by)))
	defer cancel()
	var answer decide.Answer
	err := review.Err()
	if err == nil {
		answer, err = askCandidate(review, h, v.by, decide.ReplyKind(words))
	}
	if ctx.Err() != nil {
		return SendResult{}, ctx.Err()
	}
	log.By, log.Choice, log.Sure, log.MS = v.by.label(), v.Choice, v.Sure, time.Since(started).Milliseconds()
	if choice := decide.ReviewedReply(answer); err == nil && review.Err() == nil && choice != "" {
		log.Choice, log.Sure = choice, answer.Sure
		return carryOut(ctx, h, req, log, places, say.T("按意思判断"))
	}
	return askWhere(ctx, h, req, log, places, RouteQuestion{
		Text: say.T("你想听我的看法，还是了解任务进展？"),
		Options: []RouteOption{
			{decide.Chat, say.T("听听你的看法")},
			{decide.Overall, say.T("看全部进度")},
			{decide.Recap, say.T("说说做过哪些事")},
			{decide.New, say.T("当成一件新的事")},
		},
	})
}

// wordsToSort is what a classifier gets to see of a sentence.
func wordsToSort(req SendRequest) string {
	words := bothEnds(req.Prompt, 200)
	if req.wordless {
		words = ""
	}
	if n := len(req.AssetIDs); n > 0 {
		words = strings.TrimSpace(fmt.Sprintf("%s (with %d attached files)", words, n))
	}
	return words
}

// carryOut does what was chosen and keeps a record of it.
func carryOut(ctx context.Context, h *Hub, req SendRequest, log store.Route, places []place, why string) (SendResult, error) {
	choice := cmp.Or(log.Picked, log.Choice)
	verb, id := decide.Target(choice)
	tid := domain.ThreadID(id)
	var running []domain.ThreadID
	for _, p := range places {
		if p.running {
			running = append(running, p.ID)
		}
	}
	res := SendResult{RouteAction: "new_session"}
	var err error
	req.small = verb == decide.Chat || verb == decide.Recap
	if req.small {
		if verb == decide.Recap {
			why = say.T("回顾做过的事")
			req.modelPrompt = cmp.Or(req.modelPrompt, req.Prompt) + recapPrompt(h.now())
		} else {
			why, req.title = say.T("随口一问，放在闲聊里"), say.T("闲聊")
		}
		if places, tid, err = ongoing(ctx, h, req, places, verb); err != nil {
			return res, err
		}
		if verb = decide.New; tid != "" {
			verb = decide.Say
		}
	}
	switch verb {
	case decide.Stop:
		if !slices.Contains(running, tid) {
			var th domain.Thread
			if th, err = h.store.GetThread(ctx, tid); err == nil {
				req.ThreadID = tid
				res, err = h.receipt(ctx, req, "", say.T("「%s」当时在跑的那一轮已经结束了，没有停别的。", plainLabel(feishu.CleanThreadTitle(th.Title), 48)))
			}
			res.RouteAction = "stopped"
			break
		}
		res, err = stopNamed(ctx, h, req, tid, slices.DeleteFunc(inHand(ctx, h, running), func(r domain.ThreadID) bool { return r == tid }))
		res = offerOther(ctx, h, req, res)
	case decide.StopAll:
		res, err = stopEach(ctx, h, req, inHand(ctx, h, running))
	case decide.Overall:
		res, err = answerProgress(ctx, h, req, "", nil)
	case decide.Say, decide.New:
		req.modelPrompt += quotedFrom(ctx, h, req, tid)
		action := "new_session"
		if verb == decide.Say {
			action = "append_warm"
			if k := slices.IndexFunc(places, func(p place) bool { return p.ID == tid }); k >= 0 && places[k].running && !h.AtRest(ctx, tid) {
				action = "steer_running"
			} else if k < 0 && req.feishuRoute != nil {
				return SendResult{}, feishu.RefusalError(say.T("这条对话现在接不上，请到网页打开它再说"))
			}
			if req.ThreadID == "" {
				req.ThreadID, req.placed = tid, true
				if err = asItWas(ctx, h, &req); err != nil {
					return SendResult{}, err
				}
			}
		}
		req.PermissionMode = turnTier(ctx, h, req, log.At)
		if err = inDefaultProject(ctx, h, &req); err != nil {
			return SendResult{}, err
		}
		res, err = h.Send(ctx, req)
		if res.RouteAction == "receipt" { // Alex answered it by itself
			action = "status_reply"
		}
		res = offerOther(ctx, h, req, res)
		if res.RouteAction = action; res.Held {
			res.RouteAction = "held"
		}
	default:
		err = fmt.Errorf("unknown choice %q", choice)
	}
	if err != nil {
		return res, err
	}
	log.ThreadID = res.ThreadID
	if err := h.store.SaveRoute(ctx, log); err != nil {
		fmt.Fprintf(os.Stderr, "alex router: 判断没记下来: %v\n", err)
	}
	res.RouteReason, res.RouteBackend, res.RouteConfidence = why, log.By, log.Sure
	h.bus.Publish("intake.routed", map[string]any{
		"action": res.RouteAction, "thread_id": res.ThreadID, "backend": log.By, "confidence": log.Sure, "reason": why,
	})
	return res, nil
}

// stopEach carries out "stop everything" and says so in each conversation.
func stopEach(ctx context.Context, h *Hub, req SendRequest, running []domain.ThreadID) (SendResult, error) {
	if len(running) == 1 {
		return stopNamed(ctx, h, req, running[0], nil)
	}
	if len(running) == 0 {
		return answerAside(ctx, h, req, say.T("现在没有在跑的任务。"))
	}
	res := SendResult{RouteAction: "stopped"}
	said, failures := make([]string, len(running)), make([]error, len(running))
	routes := make([]OutboxPayload, len(running))
	var all sync.WaitGroup // none of them waits for another to end
	for i, id := range running {
		copied := req
		if req.feishuRoute != nil {
			routes[i] = *req.feishuRoute
			copied.feishuRoute = &routes[i]
		}
		all.Go(func() {
			one, words, err := stopOne(ctx, h, copied, id, nil)
			_ = h.store.MarkRepeated(ctx, words)
			if failures[i] = err; err != nil {
				one.StatusText = say.T("有一件%s", err.Error())
			}
			said[i] = "- " + one.StatusText
		})
		req.ExternalMsgID = "" // the message is one, its copies are not it
	}
	all.Wait()
	if route := req.feishuRoute; route != nil {
		for _, r := range routes {
			route.Stops = append(route.Stops, r.Stops...)
		}
	}
	th, err := h.store.GetThread(ctx, running[len(running)-1])
	failed := cmp.Or(cmp.Or(failures...), err)
	if err == nil {
		res.ChatID, res.ThreadID = th.ChatID, th.ID
	}
	res.StatusText = strings.TrimSpace(strings.Join(said, "\n") + "\n\n" + schedulesStand(ctx, h, ""))
	if _, err = answerAside(ctx, h, req, res.StatusText); err != nil {
		failed = cmp.Or(failed, err)
	}
	if failed != nil {
		return res, feishu.RefusalError(res.StatusText)
	}
	return res, nil
}

// RouteQuestion is what Alex asks when it is not sure enough to act.
type RouteQuestion struct {
	Destinations []RouteOption `json:"destinations,omitempty"`
	Revision     int           `json:"revision,omitempty"`
	Parts        []routePart   `json:"parts,omitempty"`
	Away         bool          `json:"away,omitempty"`
	ID           string        `json:"id"`
	Said         string        `json:"said"`
	Text         string        `json:"text"`
	Options      []RouteOption `json:"options"`
	Passed       bool          `json:"passed,omitempty"` // the owner has said something else since
}

type RouteOption struct {
	Choice string `json:"choice"`
	Label  string `json:"label"`
}

// waiting is a sentence kept until the owner says where it belongs. Who may
// say so is settled again then, so nothing here vouches for anybody.
type waiting struct {
	Request     SendRequest    `json:"request"`
	ModelPrompt string         `json:"model_prompt,omitempty"`
	Feishu      *OutboxPayload `json:"feishu,omitempty"`
	Quoted      *feishu.Quote  `json:"quote,omitempty"`
	Question    RouteQuestion  `json:"question"`
	Turns       []string       `json:"turns,omitempty"` // what was running, and all a stop is about
	All         int            `json:"all,omitempty"`   // in how many conversations
}

// asking turns an unsure answer into the few options worth showing. The
// conversation the owner was just in is one of them: last is its place in near.
func asking(a decide.Answer, real func(string) string, places, near []place, last int) RouteQuestion {
	var running []string
	title := map[string]string{}
	aside := map[string]bool{}
	for _, p := range near {
		title[string(p.ID)], aside[string(p.ID)] = plainLabel(feishu.CleanThreadTitle(p.Title), 24), p.aside
		if p.running {
			running = append(running, string(p.ID))
		}
	}
	all := 0
	for _, p := range places {
		if p.running {
			all++
		}
	}
	odds := a.Odds
	if len(odds) == 0 {
		odds = map[string]float64{a.Choice: 1}
	}
	// The likeliest first, and among about equals the latest.
	rough := func(p float64) int { return int(p*10 + 0.5) }
	var likely []string
	for choice, p := range odds {
		if p >= 0.05 {
			likely = append(likely, choice)
		}
	}
	slices.SortFunc(likely, func(x, y string) int {
		return cmp.Or(cmp.Compare(rough(odds[y]), rough(odds[x])), cmp.Compare(x, y))
	})
	q := RouteQuestion{Text: say.T("没听准这句是说哪件事，点一下：")}
	add := func(choice string) {
		verb, id := decide.Target(choice)
		label := map[string]string{
			decide.Say: say.T("接着说「%s」", title[id]), decide.Stop: say.T("停掉「%s」", title[id]), decide.StopAll: say.T("%d 件全部停下", all),
			decide.Overall: say.T("看全部进度"), decide.Recap: say.T("说说做过哪些事"), decide.Chat: say.T("只是随口一问"), decide.New: say.T("当成一件新的事"),
		}[verb]
		if label != "" && (verb != decide.Say || !aside[id]) && len(q.Options) < 6 && !slices.ContainsFunc(q.Options, func(o RouteOption) bool { return o.Choice == choice }) {
			q.Options = append(q.Options, RouteOption{choice, label})
		}
	}
	verb, id := decide.Target(real(a.Choice))
	// What it is most often about is there to tap, however unlikely it looked:
	// what the owner was just in, and what runs.
	var sure []string
	if last >= 0 {
		sure = append(sure, decide.Say+"_"+string(near[last].ID))
	}
	for _, r := range running[:min(len(running), 2)] {
		if r := decide.Say + "_" + r; !slices.Contains(sure, r) {
			sure = append(sure, r)
		}
	}
	if verb == decide.Stop || verb == decide.StopAll || verb == decide.Unclear {
		q.Text = say.T("你是要停下在跑的事吗？现在都没有停，点一下：")
		if verb == decide.Stop {
			running = slices.Insert(slices.DeleteFunc(running, func(r string) bool { return r == id }), 0, id)
		}
		listed := min(len(running), 3)
		for _, r := range running[:listed] {
			add(decide.Stop + "_" + r)
		}
		if all > 1 {
			add(decide.StopAll)
		}
		if listed > 0 && all > listed {
			q.Text = fewListed(all, listed)
		}
		if verb == decide.Stop && len(running) < 3 {
			add(decide.Say + "_" + id)
		}
		if sure = nil; last >= 0 && !near[last].running { // it may be that which is to be dropped
			add(decide.Say + "_" + string(near[last].ID))
		}
	}
	if verb == decide.Which {
		q.Text = say.T("你说的是哪件事？点一下，我去那条对话里答：")
		order := make([]int, len(near))
		for i := range order {
			order[i] = i
		}
		odd := func(i int) int { return rough(odds[fmt.Sprintf("%s_T%d", decide.Say, i+1)]) }
		slices.SortStableFunc(order, func(i, j int) int { return cmp.Compare(odd(j), odd(i)) })
		likely = nil
		for _, i := range order[:min(len(order), 4)] {
			likely = append(likely, fmt.Sprintf("%s_T%d", decide.Say, i+1))
		}
	}
	keep := sure
	for i, choice := range likely {
		likely[i] = real(choice)
		if len(q.Options)+len(keep) < 4 && !slices.Contains(keep, likely[i]) {
			keep = append(keep, likely[i])
		}
	}
	for _, choice := range slices.Concat(likely, keep) {
		if slices.Contains(keep, choice) {
			add(choice)
		}
	}
	if verb == decide.Which && slices.ContainsFunc(places, func(p place) bool {
		return !p.shared && !p.aside && !slices.ContainsFunc(near, func(n place) bool { return n.ID == p.ID })
	}) {
		q.Options = append(q.Options, RouteOption{decide.Recap, say.T("不在这里面，找找更早的")})
	}
	add(decide.New)
	return q
}

// meant is what still runs of all that ran when a question was asked: the same
// turn, that turn taken up again after its device restarted, and what had been
// said by then and went out since.
func meant(ctx context.Context, h *Hub, w waiting, asked time.Time, live []store.Delivery) []store.Delivery {
	return slices.DeleteFunc(slices.Clone(live), func(d store.Delivery) bool {
		again := d.Item.Again
		if slices.Contains(w.Turns, d.Item.ID) || d.PriorID != "" && slices.Contains(w.Turns, d.PriorID) || again != nil && slices.Contains(w.Turns, again.First) {
			return false
		}
		words, err := h.store.FollowupsOf(ctx, d.Item.ID)
		return err != nil || len(words) == 0 || slices.ContainsFunc(words, func(f store.Followup) bool { return f.At.After(asked) })
	})
}

// fewListed says that there is more to stop than there are choices for.
func fewListed(all, listed int) string {
	return say.T("你是要停下在跑的事吗？现在都没有停。有 %d 件在跑，这里只列了 %d 件，别的要点开它再停：", all, listed)
}

// asOfNow is a question as it stands now: without the stops that have nothing
// left to stop. left is what it is about and still runs, live all that runs.
func asOfNow(w waiting, left, live []store.Delivery, title func(domain.ThreadID) string) RouteQuestion {
	threads := func(list []store.Delivery) (ids []domain.ThreadID) {
		for _, d := range list {
			if !slices.Contains(ids, d.Item.ThreadID) {
				ids = append(ids, d.Item.ThreadID)
			}
		}
		return ids
	}
	runs, busy := threads(left), threads(live)
	q := w.Question
	q.Options = nil
	asks, had, listed, again := false, 0, 0, ""
	for _, o := range w.Question.Options {
		verb, id := decide.Target(o.Choice)
		switch tid := domain.ThreadID(id); verb {
		case decide.Stop:
			asks = true
			if had++; !slices.Contains(runs, tid) {
				if again == "" && slices.Contains(busy, tid) {
					again = title(tid)
				}
				continue
			}
			listed++
		case decide.StopAll: // comes after those it is made of
			asks = true
			if len(runs) == 0 || len(runs) == 1 && listed > 0 {
				continue
			}
			if o.Label = say.T("%d 件全部停下", len(runs)); len(runs) == 1 {
				o.Label = say.T("停掉「%s」", title(runs[0]))
			}
		}
		q.Options = append(q.Options, o)
	}
	switch {
	case !asks:
	case len(runs) == 0 && again != "":
		q.Text = say.T("当时在跑的那一轮已经结束，不用停了。「%s」后来又在做别的，要停它就直接说。要是说的不是这个，点一下：", again)
	case len(runs) == 0:
		q.Text = say.T("当时在跑的事都已经结束，不用停了。要是说的不是这个，点一下：")
	case w.All > had:
		now := say.T("你是要停下在跑的事吗？现在都没有停，点一下：")
		if listed > 0 && len(runs) > listed {
			now = fewListed(len(runs), listed)
		}
		q.Text = strings.Replace(q.Text, fewListed(w.All, had), now, 1)
	}
	return q
}

// askWhere keeps the sentence and returns the question.
func askWhere(ctx context.Context, h *Hub, req SendRequest, log store.Route, places []place, q RouteQuestion) (SendResult, error) {
	q.ID, q.Said = log.ID, req.Prompt
	var turns []string
	all := 0
	for _, p := range places {
		if turns = append(turns, p.turns...); p.running {
			all++
		}
	}
	raw, err := json.Marshal(waiting{req, req.modelPrompt, req.feishuRoute, req.quoted, q, turns, all})
	if err != nil {
		return SendResult{}, err
	}
	log.Waiting = string(raw)
	if err = h.store.SaveRoute(ctx, log); err != nil {
		return SendResult{}, err
	}
	h.bus.Publish("intake.asked", map[string]any{"id": log.ID})
	return SendResult{RouteAction: "ask", RouteBackend: log.By, RouteConfidence: log.Sure, StatusText: q.Text, Asking: &q}, nil
}

// pickRoute carries out what the owner chose. who proves who that is and comes
// from the tap, not from the stored sentence. An empty choice drops it.
func pickRoute(ctx context.Context, h *Hub, id string, pick routePick, who SendRequest) (SendResult, SendRequest, error) {
	choice := pick.Choice
	if !h.verifiedOwner(ctx, who.ownerBinding) {
		return SendResult{}, SendRequest{}, feishu.RefusalError(say.T("只有本人能选"))
	}
	release, err := holdRoute(h, id)
	if err != nil {
		return SendResult{}, SendRequest{}, err
	}
	defer release()
	log, w, err := waitingFor(ctx, h, id)
	if err != nil {
		return SendResult{}, SendRequest{}, err
	}
	if len(w.Question.Parts) > 0 && (who.ownerBinding != webOwner || w.Feishu != nil || log.Channel != "web" || w.Request.Channel != "web") {
		return SendResult{}, SendRequest{}, feishu.RefusalError(say.T("只有本人能选"))
	}
	if w.Question.Revision != pick.Revision {
		return SendResult{}, SendRequest{}, feishu.RefusalError(say.T("原来的对话已经变了，请重新确认去处。"))
	}
	if choice != "change_part" && (pick.Part != 0 || pick.To != "") {
		return SendResult{}, SendRequest{}, feishu.RefusalError(say.T("没有这个选项"))
	}
	if choice != "" && choice != "change_part" && !slices.ContainsFunc(w.Question.Options, func(o RouteOption) bool { return o.Choice == choice }) {
		return SendResult{}, SendRequest{}, feishu.RefusalError(say.T("没有这个选项"))
	}
	req := w.Request
	req.modelPrompt, req.feishuRoute, req.quoted, req.by, req.ownerBinding = w.ModelPrompt, w.Feishu, w.Quoted, who.by, who.ownerBinding
	if former(ctx, h, req.feishuRoute) { // asked in a chat that is not the owner's any more
		req.Channel, req.feishuRoute = "web", nil
	}
	places, err := reachable(ctx, h, &req, 20)
	if err != nil {
		return SendResult{}, req, err
	}
	if choice == "change_part" {
		res, err := changePart(ctx, h, log, w, pick, places)
		return res, req, err
	}
	if len(w.Question.Parts) > 0 {
		req.by.Away = w.Question.Away
		if log.Picked == decide.Split && choice == "" {
			// Dropping the remaining piece cannot allow a resend of the first.
			log.Waiting = ""
			return SendResult{RouteAction: "dropped"}, req, h.store.SaveRoute(ctx, log)
		}
		if log.Picked != "" && choice != "" && log.Picked != choice {
			return SendResult{}, req, alreadyPicked(sql.ErrNoRows)
		}
		if choice == decide.Split {
			res, err := sendParts(ctx, h, req, log, w, places)
			return res, req, err
		}
		// "Combine" still means the original, single destination, which
		// could have closed while the owner was choosing.
		if choice != "" && choice != decide.New && !currentSplitChoice(ctx, h, choice, places) {
			return SendResult{}, req, feishu.RefusalError(say.T("原来的对话已经变了，请重新确认去处。"))
		}
	}
	kept, began := log.Waiting, log.Picked != ""
	log.Picked = cmp.Or(choice, "dropped")
	if choice == "" {
		log.Waiting = ""
		return SendResult{RouteAction: "dropped"}, req, h.store.SaveRoute(ctx, log)
	}
	if began {
		// The Hub went away while it was being sent. It may have arrived.
		if _, err = h.store.GetMessageByExternalID(ctx, log.Message); err == nil {
			log.Waiting = ""
			return SendResult{}, req, cmp.Or(h.store.SaveRoute(ctx, log), alreadyPicked(sql.ErrNoRows))
		}
	}
	if verb, _ := decide.Target(choice); verb == decide.Stop || verb == decide.StopAll {
		live, err := h.store.LiveTurns(ctx, "")
		again, e := goesOnByItself(ctx, h, "")
		if err = cmp.Or(err, e); err != nil {
			return SendResult{}, req, err
		}
		left := meant(ctx, h, w, log.At, append(live, again...))
		for i := range places {
			places[i].running = slices.ContainsFunc(left, func(d store.Delivery) bool { return d.Item.ThreadID == places[i].ID })
		}
	}
	// It stays until it has arrived, so that nothing said gets lost.
	if err = h.store.SaveRoute(ctx, log); err != nil {
		return SendResult{}, req, err
	}
	log.Waiting = ""
	res, err := carryOut(ctx, h, req, log, places, say.T("你选的"))
	if err != nil {
		// Nothing was done, so the sentence waits on.
		log.Waiting, log.Picked = kept, ""
		if e := h.store.SaveRoute(ctx, log); e != nil {
			err = errors.Join(err, e)
		}
	}
	return res, req, err
}

// holdRoute keeps a sentence from being placed twice at a time, by two taps or
// by a request the browser repeats.
func holdRoute(h *Hub, id string) (release func(), err error) {
	if _, busy := h.placing.LoadOrStore(id, true); busy {
		return nil, feishu.RefusalError(say.T("这句正在处理，稍等一下"))
	}
	return func() { h.placing.Delete(id) }, nil
}

func waitingFor(ctx context.Context, h *Hub, id string) (store.Route, waiting, error) {
	var w waiting
	log, err := h.store.RouteByID(ctx, id)
	if err == nil && log.Waiting == "" {
		err = sql.ErrNoRows
	}
	if err == nil {
		err = json.Unmarshal([]byte(log.Waiting), &w)
	}
	return log, w, alreadyPicked(err)
}

func alreadyPicked(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return feishu.RefusalError(say.T("这句已经处理过了"))
	}
	return err
}
