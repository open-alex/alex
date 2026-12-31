package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	asksAtOnce   = 2  // of all groups together, and one of the same
	asksPerHour  = 20 // of one group
	askTries     = 3
	askLimit     = 10 * time.Minute
	askTooOld    = 12 * time.Hour // nobody waits any more
	askBusyWait  = time.Second
	askBusyLimit = 10 * time.Minute
	askReconnect = 90 * time.Second
	asksRecall   = 24 * time.Hour // for so long, and so many lines, it knows
	asksRecalled = 6              // what else it was asked in the group
)

var (
	errHubStops = errors.New("alex stops")
	errAskOver  = errors.New("the question is settled")

	errNobodyToTell = errors.New("nobody to tell")
)

// groupDesk answers what is asked in groups. The questions are in the database,
// so that none is lost; this knows what is being worked on right now.
type groupDesk struct {
	voice   sync.RWMutex
	his     sync.Mutex // while the owner decides about one of them
	mute    sync.Mutex // while he is told that nothing is answered
	mu      sync.Mutex
	stopped bool
	jobs    map[string]*groupJob
	wg      sync.WaitGroup

	// For what was said without a mention, see heed.
	looking   bool
	lookAgain bool
	stopLook  context.CancelFunc
	timer     *time.Timer
	patience  time.Duration // instead of unaskedWait, in tests
	trouble   map[string]unaskedTrouble
}

// groupJob is one question while it is worked on, with the profile as it was
// when that began.
type groupJob struct {
	ask     domain.GroupAsk
	profile domain.Profile
	client  feishu.Client
	cfg     domain.FeishuConfig // of the bot
	stop    context.CancelCauseFunc
	asked   domain.SessionID // an executor is at work on it right now, and may use the tools
}

// hearGroup takes a question from a group in and does the rest afterwards. It
// returns why the bot stays silent. Nothing is kept then.
func hearGroup(ctx context.Context, h *Hub, main domain.FeishuConfig, ev FeishuInboundEvent) (silent string, err error) {
	bot := ev.bot
	switch {
	case ev.MessageID == "" || ev.ChatID == "" || ev.SenderID == "":
		return "group message without a sender", nil
	case !ev.IsMention:
		return hearUnasked(ctx, h, ev)
	case bot != nil && !h.checkBot(bot.scope, bot):
		return "bot scope mismatch", nil
	}
	open := bot != nil || slices.Contains(main.AllowedChatIDs, ev.ChatID)
	group, err := h.store.JoinGroup(ctx, domain.Group{Bot: bot.scopeID(), ChatID: ev.ChatID, ProfileID: bot.profileID(), JoinedAt: h.now()})
	if err != nil {
		return "", err
	}
	if !open {
		if err := noteClosedGroup(ctx, h, main, ev.ChatID); err != nil {
			feishu.Log("群 %s 有人 @ 机器人，没能提醒本人: %v", ev.ChatID, err)
		}
		return "group outside Feishu allowlist", nil
	}
	if !group.ClosedAt.IsZero() {
		return "the owner closed this group", nil
	}
	if !maySpeak(ctx, h, bot.scopeID(), ev.ChatID) {
		return "another voice", nil
	}
	if _, err := groupJudge(ctx, h, judgePatience); err != nil {
		feishu.Log("群 %s 里有人 @，没有回答: %v", ev.ChatID, err)
		tellMute(ctx, h, bot, ev.ChatID, err)
		return "nothing here can check an answer", nil
	}
	topic, err := h.store.TopicOf(ctx, bot.scopeID(), ev.ChatID, ev.ThreadID, ev.RootID, ev.ParentID)
	if err != nil {
		return "", err
	}
	a := domain.GroupAsk{
		Shared: sharedMessage(ev), Voice: botVoice(bot.scopeID(), main), Key: bot.key(ev.MessageID), Bot: bot.scopeID(), ChatID: ev.ChatID, Topic: cmp.Or(topic, ev.ThreadID, ev.RootID, ev.MessageID), MessageID: ev.MessageID, InTopic: ev.ThreadID != "",
		QuotedID: ev.ParentID, Asker: ev.SenderID, Question: groupQuestion(ev), State: domain.AskWaiting, CreatedAt: h.now(),
	}
	n, told, err := h.store.AskedSince(ctx, ev.ChatID, ev.SenderID, h.now().Add(-time.Hour))
	if err != nil {
		return "", err
	}
	if n >= asksPerHour {
		a.State, a.EndedAt = domain.AskTooMany, h.now()
	}
	if a, err = h.store.TakeAsk(ctx, a); errors.Is(err, store.ErrAskTaken) {
		return "duplicate external_msg_id ignored", nil
	} else if err != nil {
		return "", err
	}
	defer h.bus.Publish("group.updated", map[string]any{"chat_id": a.ChatID})
	if a.State == domain.AskTooMany {
		if told {
			return "too many questions", nil
		}
		client := h.botClient(ctx, a.Bot)
		h.groups.aside(func() {
			if _, err := postAsBot(context.WithoutCancel(ctx), h, client, whereAsked(a), decide.TooMany(), "", a.ID, a.Voice); err != nil {
				feishu.Log("群 %s 问的太多，没能说一声: %v", a.ChatID, err)
			}
		})
		return "", nil
	}
	if group.Name == "" {
		h.groups.aside(func() { nameGroups(context.WithoutCancel(ctx), h, a.Bot, time.Minute) })
	}
	h.groups.nextAsk(ctx, h)
	return "", nil
}

// nameGroups asks Feishu what the groups of a bot are called now.
func nameGroups(ctx context.Context, h *Hub, bot string, maxAge time.Duration) {
	news, err := h.store.NameGroups(ctx, bot, feishuGroupNames(ctx, h, bot, maxAge))
	if err != nil {
		feishu.Log("群名没存下来: %v", err)
	}
	if news {
		h.bus.Publish("group.updated", nil)
	}
}

// groupQuestion is what was said without the mention, and what came with it.
func groupQuestion(ev FeishuInboundEvent) string {
	switch ev.MsgType {
	case "", "text", "post":
		said := strings.TrimSpace(feishu.MentionPrefixRe.ReplaceAllString(strings.TrimSpace(ev.Text), ""))
		if len(ev.resources) == 0 {
			return said
		}
		if strings.HasPrefix(said, "{") { // pictures and nothing else
			said = ""
		}
		return strings.TrimSpace(said + "\n" + feishu.NotOpened("image", ev.resources))
	}
	return feishu.NotOpened(ev.MsgType, ev.resources)
}

func (b *botConnection) profileID() string {
	if b == nil {
		return ""
	}
	return b.profile
}

func whereAsked(a domain.GroupAsk) feishu.GroupPlace {
	return feishu.GroupPlace{Bot: a.Bot, Chat: a.ChatID, Topic: a.Topic, Under: a.MessageID, InTopic: a.InTopic}
}

// nextAsk begins as many of the open questions as may be worked on at once, the
// oldest first.
func (d *groupDesk) nextAsk(ctx context.Context, h *Hub) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	ctx = context.WithoutCancel(ctx)
	open, err := h.store.OpenAsks(ctx)
	if err != nil {
		feishu.Log("没读到群里还没答的问题: %v", err)
		return
	}
	busy := map[string]bool{}
	for _, j := range d.jobs {
		busy[j.ask.ChatID] = true
	}
	for _, a := range open {
		if d.jobs[a.ID] != nil {
			continue
		}
		if !maySpeak(ctx, h, a.Bot, a.ChatID) || a.Voice != "" && a.Voice != botVoice(a.Bot, h.GetFeishuConfig(ctx)) {
			a.State, a.EndedAt = domain.AskStopped, h.now()
			_, _ = h.store.MoveAsk(ctx, a, domain.AskWaiting, domain.AskWorking)
			continue
		}
		if h.now().Sub(a.CreatedAt) > askTooOld && h.now().Sub(a.StartedAt) > askTooOld { // the owner may have had it tried again
			if a.Unasked {
				passAsk(ctx, h, a)
				continue
			}
			a.State, a.Why, a.EndedAt = domain.AskFailed, say.T("Alex 没有开着，这条过了半天才看到，没有再回。"), h.now()
			_, _ = h.store.MoveAsk(ctx, a, domain.AskWaiting, domain.AskWorking)
			continue
		}
		if len(d.jobs) >= asksAtOnce || busy[a.ChatID] {
			busy[a.ChatID] = true                                         // those after it wait for it
			d.wg.Go(func() { markAsk(ctx, h, a, feishu.ReactionQueued) }) // until its turn comes
			continue
		}
		j, err := jobFor(ctx, h, a)
		if err != nil {
			feishu.Log("群 %s 里的问题先等着: %v", a.ChatID, err)
			continue
		}
		busy[a.ChatID] = true
		if d.jobs == nil {
			d.jobs = map[string]*groupJob{}
		}
		d.jobs[a.ID] = j
		answering, stop := context.WithCancelCause(ctx)
		j.stop = stop
		d.wg.Go(func() {
			answerGroup(answering, h, j)
			j.stop(nil)
			d.mu.Lock()
			delete(d.jobs, a.ID)
			d.mu.Unlock()
			h.bus.Publish("group.updated", map[string]any{"chat_id": a.ChatID})
			d.nextAsk(ctx, h)
		})
	}
}

// jobFor gets what a question is answered with. A bot that is still connecting
// answers later.
func jobFor(ctx context.Context, h *Hub, a domain.GroupAsk) (*groupJob, error) {
	j := &groupJob{ask: a, client: h.botClient(ctx, a.Bot), cfg: h.GetFeishuConfig(ctx)}
	if j.client == nil {
		return nil, say.Errorf("机器人没有连上")
	}
	if a.Bot == "" {
		j.profile.Name = strings.TrimSpace(j.cfg.DisplayName)
		return j, nil
	}
	h.feishuMgr.mu.Lock()
	bot := h.feishuMgr.bots[a.Bot]
	h.feishuMgr.mu.Unlock()
	if bot == nil {
		return nil, feishu.ErrBotOff
	}
	p, err := h.store.GetProfile(ctx, bot.profile)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !p.Enabled {
		err = feishu.ErrBotOff
	}
	j.profile, j.cfg = p, bot.cfg
	return j, err
}

// at finds the question that an executor works on now in a session.
func (d *groupDesk) at(session domain.SessionID) *groupJob {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, j := range d.jobs {
		if session != "" && j.asked == session {
			return j
		}
	}
	return nil
}

// asking says which session may use the tools from now on, if any.
func (d *groupDesk) asking(j *groupJob, session domain.SessionID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	j.asked = session
}

// working keeps who works on a question.
func (d *groupDesk) working(ctx context.Context, h *Hub, j *groupJob, change func(a *domain.GroupAsk)) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	change(&j.ask)
	moved, err := h.store.MoveAsk(context.WithoutCancel(ctx), j.ask, domain.AskWaiting, domain.AskWorking)
	if err == nil && !moved {
		err = errAskOver
	}
	return err
}

// end lets go of questions that were settled by somebody else.
func (d *groupDesk) end(asks ...domain.GroupAsk) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, a := range asks {
		if j := d.jobs[a.ID]; j != nil {
			j.stop(errAskOver)
		}
	}
}

// aside does something that nobody waits for but halt.
func (d *groupDesk) aside(what func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.stopped {
		d.wg.Go(what)
	}
}

// halt puts everything down until resume. What was begun stays open.
func (d *groupDesk) halt() {
	d.mu.Lock()
	d.stopped = true
	if d.timer != nil {
		d.timer.Stop()
	}
	if d.stopLook != nil {
		d.stopLook()
	}
	for _, j := range d.jobs {
		j.stop(errHubStops)
	}
	d.mu.Unlock()
	d.wg.Wait()
}

func (d *groupDesk) resume(ctx context.Context, h *Hub) {
	d.mu.Lock()
	d.stopped = false
	d.mu.Unlock()
	d.nextAsk(ctx, h)
	d.heed(ctx, h)
}

// answerGroup answers one question. Whatever goes wrong, the group hears one of
// the fixed sentences and the owner finds the rest on his page.
func answerGroup(ctx context.Context, h *Hub, j *groupJob) {
	if err := h.groups.working(ctx, h, j, func(a *domain.GroupAsk) { a.State, a.StartedAt = domain.AskWorking, h.now() }); err != nil {
		feishu.Log("群 %s 里的问题没有开始答: %v", j.ask.ChatID, err)
		return
	}
	markAsk(ctx, h, j.ask, feishu.ReactionProcessing)
	said, err := workOnAsk(ctx, h, j)
	var v groupVerdict
	out := err == nil && j.ask.Unasked && strings.Contains(said, staysOut)
	if err == nil && !out {
		v, err = checkForGroup(ctx, h, j, said)
	}
	if err == nil && !out && j.ask.Unasked { // somebody may have answered meanwhile
		var open bool
		open, err = stillUnanswered(ctx, h, j)
		out = err == nil && !open
	}
	if ctx.Err() != nil {
		if errors.Is(context.Cause(ctx), errAskOver) {
			leaveRoom(ctx, h, j.ask, false)
			markAsk(context.WithoutCancel(ctx), h, j.ask, feishu.ReactionStopped)
		}
		return // or it goes on after the restart
	}
	if out {
		passAsk(ctx, h, j.ask)
		return
	}
	a, words, whom, mark := j.ask, v.Cleared, "", feishu.ReactionDone
	a.State, a.Draft, a.EndedAt = domain.AskAnswered, "", h.now()
	switch {
	case err != nil:
		words, mark = decide.CannotNow(), feishu.ReactionFailed
		a.State, a.Why = domain.AskFailed, err.Error()
	case words == (decide.Cleared{}):
		words, whom, mark = decide.NotSure(), j.cfg.OwnerOpenID, feishu.ReactionStopped
		a.State, a.Why, a.Draft, a.Found = domain.AskUnsure, errText(v.Err), scrub(v.Draft), findings(v.Found)
	}
	var post feishu.GroupPost
	if err = nil; !a.Unasked || a.State != domain.AskFailed { // nobody there waits to hear that it cannot
		post, err = postAsBot(ctx, h, j.client, whereAsked(a), words, whom, fmt.Sprint(a.ID, "-", a.Try), a.Voice)
	}
	switch {
	case ctx.Err() != nil:
		return
	case feishu.NotInThatGroup(err): // and nobody said so
		if err := leaveGroup(context.WithoutCancel(ctx), h, a.Bot, a.ChatID); err != nil {
			feishu.Log("不在群 %s 里了，没收拾干净: %v", a.ChatID, err)
		}
		return
	case err != nil:
		mark = feishu.ReactionFailed
		a.State, a.Why, a.Draft = domain.AskFailed, say.T("答案没有送到群里。")+"\n\n"+scrub(err.Error()), scrub(v.Draft)
	}
	a.Posted = string(post)
	moved, err := h.store.MoveAsk(context.WithoutCancel(ctx), a, domain.AskWorking)
	if err != nil || !moved {
		feishu.Log("群 %s 里的问题答了，没记下来: %v", a.ChatID, err)
		return
	}
	if a.State == domain.AskAnswered {
		if _, err = h.store.AppendMessage(context.WithoutCancel(ctx), domain.Message{ThreadID: a.ThreadID, ChatID: chatOf(ctx, h, a.ThreadID), SessionID: a.SessionID,
			SenderType: "assistant", SenderID: "alex", Direction: "outbound", Content: v.Cleared.In(whereAsked(a).Room())}); err != nil {
			feishu.Log("群 %s 里的答案没存进对话: %v", a.ChatID, err)
		}
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": a.ThreadID})
	markAsk(ctx, h, a, mark)
	if a.State == domain.AskFailed {
		tellWhy(ctx, h, j, a)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func findings(found []decide.Finding) (out []domain.AskFinding) {
	for _, f := range found {
		out = append(out, domain.AskFinding{Kind: f.Kind, Text: scrub(f.Text)})
	}
	return out
}

func chatOf(ctx context.Context, h *Hub, thread domain.ThreadID) domain.ChatID {
	th, _ := h.store.GetThread(context.WithoutCancel(ctx), thread)
	return th.ChatID
}

// tellWhy gives the owner the reason in private, where he can do something about
// it. The group only heard that there is no answer now.
func tellWhy(ctx context.Context, h *Hub, j *groupJob, a domain.GroupAsk) {
	why, _, _ := strings.Cut(a.Why, "\n\n") // what follows is in the executor's own words
	group, asked := feishuGroupLabel(ctx, h, a.Bot, a.ChatID, time.Minute), feishu.PlainInMD(a.Question)
	text := say.T("%s里有人 @ 我，我没能回答：「%s」\n\n%s\n\n到网页「等你」里可以再试一次，或者自己写一句。", group, asked, why)
	if a.Unasked {
		text = say.T("%s里有一问没人答，我也没能答上，没有在群里说话：「%s」\n\n%s\n\n到网页「等你」里可以再试一次，或者自己写一句。", group, asked, why)
	}
	if err := tellPrivately(ctx, h, j.client, j.cfg, text, "/progress?show=owner", a.ID+":owner"); err != nil {
		feishu.Log("没能转告本人: %v", err)
	}
}

// tellPrivately says something about a group to the owner alone, with a way to the
// page where he can see to it.
func tellPrivately(ctx context.Context, h *Hub, client feishu.Client, cfg domain.FeishuConfig, text, page, key string) error {
	rich, ok := client.(feishu.RichClient)
	if !ok || cfg.OwnerOpenID == "" {
		return errNobodyToTell
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	in, link := feishu.ReplyCardInput{ChatType: "p2p", Markdown: text}, feishu.CardLinkOptions{WebBaseURL: webBase(h), Brand: cfg.Brand, LinkOpenMode: feishu.LinkOpenSidebarSemi}
	if link.WebBaseURL != "" {
		in.WebURL = link.WebBaseURL + page
	}
	_, err := rich.SendInteractiveCard(ctx, feishu.ReplyTarget{ChatID: "open_id:" + cfg.OwnerOpenID, ChatType: "p2p"}, feishu.BuildReplyCards(in, link)[0], key)
	return err
}

// markAsk puts an emoji under a question in place of the last one.
func markAsk(ctx context.Context, h *Hub, a domain.GroupAsk, state feishu.ReactionState) {
	rich, ok := h.botClient(ctx, a.Bot).(feishu.RichClient)
	if !ok || a.Unasked && state != feishu.ReactionDone { // whoever wrote it did not ask the bot
		return
	}
	marks := h.feishuLive.reactions
	marks.Keep(a.MessageID, domain.OutboxID(a.ID), a.Mark)
	marks.SetWhile(ctx, rich, a.MessageID, state, func() bool {
		now, err := h.store.GetAsk(ctx, a.ID)
		return state != feishu.ReactionQueued || err == nil && now.State == domain.AskWaiting
	})
	if state != feishu.ReactionQueued && state != feishu.ReactionProcessing {
		marks.Forget(a.MessageID)
	}
}

// clearForGroup and what comes of it, in the words of the job.
func checkForGroup(ctx context.Context, h *Hub, j *groupJob, said string) (groupVerdict, error) {
	sess, err := h.store.GetSession(ctx, j.ask.SessionID)
	if err != nil {
		return groupVerdict{}, err
	}
	known, err := ownPlaces(ctx, h, sess.NodeID)
	if err != nil {
		return groupVerdict{}, err
	}
	posted, err := saidInTopic(ctx, h, j.ask)
	if err != nil {
		return groupVerdict{}, err
	}
	d := decide.Draft{Room: whereAsked(j.ask).Room(), Text: said, Posted: posted, Code: j.profile.CodeDetails}
	v := clearForGroup(ctx, h, d, j.ask.Question, known, func(ctx context.Context, prompt string) (string, error) {
		return rewriteApart(ctx, h, j, prompt)
	})
	var checks []store.EgressCheck
	for i, c := range v.Checks {
		came := "rewrite"
		if i == len(v.Checks)-1 {
			if came = "owner"; v.Cleared != (decide.Cleared{}) {
				came = "cleared"
			}
		}
		checks = append(checks, store.EgressCheck{AskID: j.ask.ID, Look: i + 1, Hash: c.Hash, Sure: c.Sure, Found: c.Found, Problem: c.Problem, Took: c.Took, CameTo: came, At: h.now()})
	}
	if err := h.store.AddEgressChecks(context.WithoutCancel(ctx), checks); err != nil {
		return groupVerdict{}, err
	}
	return v, nil
}

// saidInTopic is what the bot posted there last, the oldest first. A few
// harmless words can give something away together.
func saidInTopic(ctx context.Context, h *Hub, a domain.GroupAsk) (posted []string, err error) {
	said, err := h.store.ListMessages(ctx, a.ThreadID, 20)
	for _, m := range said {
		if m.SenderType == "assistant" && !m.Recalled {
			posted = append(posted, m.Content)
		}
	}
	return posted[max(0, len(posted)-3):], err
}

// leaveRoom has the device end what it does for a question, and with forget
// clear away all it kept of the conversation. A device that is away does so by
// itself after a week.
func leaveRoom(ctx context.Context, h *Hub, a domain.GroupAsk, forget bool) {
	ctx = context.WithoutCancel(ctx)
	sess, err := h.store.GetSession(ctx, a.SessionID)
	if err != nil || a.ThreadID == "" {
		return
	}
	h.groups.aside(func() {
		if _, err := h.nodes.callRPC(ctx, sess.NodeID, protocol.MethodLeaveOutsider, protocol.LeaveOutsiderParams{ThreadID: a.ThreadID, Close: forget}, 10*time.Second); err != nil {
			feishu.Log("设备上那一轮没停干净: %v", err)
		}
	})
}
