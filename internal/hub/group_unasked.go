package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// In a group where the owner switched it on, a bot also hears what mentions
// nobody. It keeps that for a few minutes, so that colleagues can answer first.
// Then the classifier on this machine reads the talk around it and says whether it
// is a question for this bot that nobody has taken up, see decide.GroupTalk. If it
// is, it is worked on like one with a mention: in the same room, with the same
// tools and the same check before anything is posted. If not, its words are
// forgotten.

const (
	unaskedWait   = 3 * time.Minute
	unaskedAgain  = time.Minute      // after Feishu or the classifier did not answer
	unaskedGiveUp = 30 * time.Minute // of that
	unaskedBefore = 15 * time.Minute // is read along
	inHandFor     = time.Hour        // the same problem is not answered twice

	linesBefore, linesAfter = 6, 24 // the classifier has little room

	// staysOut is what an executor writes instead of an answer nobody asked it for.
	staysOut = "ALEX_STAYS_OUT"
)

// unaskedTrouble is since when a message could not be looked at. It holds up none
// of the others.
type unaskedTrouble struct{ since, next time.Time }

// answersUnasked tells whether a bot may speak in a group without a mention.
func answersUnasked(ctx context.Context, h *Hub, bot, chat string) (bool, error) {
	g, err := h.store.GetGroup(ctx, bot, chat)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || !g.Unasked || !g.ClosedAt.IsZero() || !g.LeftAt.IsZero() {
		return false, err
	}
	if !maySpeak(ctx, h, bot, chat) {
		return false, nil
	}
	if bot != "" {
		return true, nil
	}
	main, err := readFeishuConfig(ctx, h)
	return err == nil && slices.Contains(main.AllowedChatIDs, chat), err
}

// hearUnasked keeps what somebody said without a mention until others had time to
// answer. It returns why nothing comes of it right now.
func hearUnasked(ctx context.Context, h *Hub, ev FeishuInboundEvent) (silent string, err error) {
	const no = "group message without a mention"
	bot := ev.bot
	if bot != nil && !h.checkBot(bot.scope, bot) {
		return "bot scope mismatch", nil
	}
	on, err := answersUnasked(ctx, h, bot.scopeID(), ev.ChatID)
	if err != nil || !on {
		return no, err
	}
	said := groupQuestion(ev)
	// The owner knows how to call it, and a picture alone cannot be judged.
	if ev.SenderID == bot.settings(h.GetFeishuConfig(ctx)).OwnerOpenID || !slices.Contains([]string{"", "text", "post"}, ev.MsgType) || said == "" {
		return no, nil
	}
	topic, err := h.store.TopicOf(ctx, bot.scopeID(), ev.ChatID, ev.ThreadID, ev.RootID, ev.ParentID)
	if err != nil {
		return "", err
	}
	at := h.now()
	if !ev.sentAt.IsZero() && ev.sentAt.Before(at) {
		at = ev.sentAt
	}
	_, err = h.store.TakeAsk(ctx, domain.GroupAsk{
		Shared: sharedMessage(ev), Voice: botVoice(bot.scopeID(), h.GetFeishuConfig(ctx)), Key: bot.key(ev.MessageID), Bot: bot.scopeID(), ChatID: ev.ChatID, Topic: cmp.Or(topic, ev.ThreadID, ev.RootID, ev.MessageID), MessageID: ev.MessageID, InTopic: ev.ThreadID != "",
		QuotedID: ev.ParentID, Asker: ev.SenderID, Question: said, Unasked: true, State: domain.AskHeard, CreatedAt: at,
	})
	if errors.Is(err, store.ErrAskTaken) {
		return "duplicate external_msg_id ignored", nil
	}
	if err != nil {
		return "", err
	}
	h.groups.heed(ctx, h)
	return "colleagues may answer first", nil
}

// heed looks at what was heard once its time has come, and sees to it that
// somebody does so for the rest. One look goes on at a time.
func (d *groupDesk) heed(ctx context.Context, h *Hub) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	if d.looking {
		d.lookAgain = true
		return
	}
	if d.timer != nil {
		d.timer.Stop()
	}
	ctx, stop := context.WithCancel(context.WithoutCancel(ctx))
	d.looking, d.stopLook = true, stop
	d.wg.Go(func() {
		defer stop()
		for {
			next := d.lookAtHeard(ctx, h)
			d.mu.Lock()
			if d.lookAgain && !d.stopped {
				d.lookAgain = false
				d.mu.Unlock()
				continue
			}
			d.looking, d.lookAgain = false, false
			if next > 0 && !d.stopped {
				d.timer = time.AfterFunc(next, func() { d.heed(ctx, h) })
			}
			d.mu.Unlock()
			return
		}
	})
}

// lookAtHeard goes through what is due, and returns how long the rest has. It is
// not called twice at once, and trouble is its own.
func (d *groupDesk) lookAtHeard(ctx context.Context, h *Hub) (next time.Duration) {
	later := func(wait time.Duration) {
		if wait = max(wait, time.Millisecond); next == 0 || wait < next {
			next = wait
		}
	}
	heard, err := h.store.HeardAsks(ctx)
	if err != nil {
		if ctx.Err() == nil {
			feishu.Log("没读到群里没 @ 的话: %v", err)
			later(unaskedAgain)
		}
		return next
	}
	if d.trouble == nil {
		d.trouble = map[string]unaskedTrouble{}
	}
	for id := range d.trouble { // what somebody took back or the owner switched off
		if !slices.ContainsFunc(heard, func(a domain.GroupAsk) bool { return a.ID == id }) {
			delete(d.trouble, id)
		}
	}
	for _, a := range heard {
		if ctx.Err() != nil {
			return 0
		}
		now := h.now()
		if wait := a.CreatedAt.Add(cmp.Or(d.patience, unaskedWait)).Sub(now); wait > 0 {
			later(wait)
			continue
		}
		if now.Sub(a.CreatedAt) > askTooOld {
			passAsk(ctx, h, a)
			continue
		}
		had := d.trouble[a.ID]
		if wait := had.next.Sub(now); wait > 0 {
			later(wait)
			continue
		}
		j, err := jobFor(ctx, h, a)
		if err != nil { // it is still connecting
			d.trouble[a.ID] = unaskedTrouble{next: now.Add(unaskedAgain)}
			later(unaskedAgain)
			continue
		}
		take, err := forUs(ctx, h, j)
		switch {
		case ctx.Err() != nil:
			return 0
		case err != nil && (had.since.IsZero() || now.Sub(had.since) < unaskedGiveUp):
			if had.since.IsZero() {
				had.since = now
				feishu.Log("群 %s 里没 @ 的话没能判断，过一会再看: %v", a.ChatID, err)
			}
			had.next = now.Add(unaskedAgain)
			d.trouble[a.ID] = had
			later(unaskedAgain)
			continue
		case err != nil || !take:
			passAsk(ctx, h, a)
		default:
			a.State = domain.AskWaiting
			moved, e := h.store.MoveAsk(ctx, a, domain.AskHeard)
			if !moved && e == nil {
				passAsk(ctx, h, a)
				continue
			}
			if err = e; err != nil {
				feishu.Log("群 %s 里没 @ 的问题没接下来: %v", a.ChatID, err)
				later(unaskedAgain)
				continue
			}
			h.bus.Publish("group.updated", map[string]any{"chat_id": a.ChatID})
			d.nextAsk(ctx, h)
		}
	}
	return next
}

// passAsk keeps the bot out of something that nobody asked it.
func passAsk(ctx context.Context, h *Hub, a domain.GroupAsk) {
	if err := h.store.PassAsk(context.WithoutCancel(ctx), a.ID, h.now()); err != nil {
		feishu.Log("群 %s 里不归它的一句没放下: %v", a.ChatID, err)
	}
}

// forUs tells whether the bot should answer what was said without a mention.
func forUs(ctx context.Context, h *Hub, j *groupJob) (bool, error) {
	a := j.ask
	if on, err := answersUnasked(ctx, h, a.Bot, a.ChatID); err != nil || !on {
		return false, err
	}
	if spoke, err := h.store.SpokeUnasked(ctx, a.Bot, a.ChatID, a.Topic); err != nil || spoke {
		return false, err
	}
	if n, _, err := h.store.AskedSince(ctx, a.ChatID, a.Asker, h.now().Add(-time.Hour)); err != nil || n >= asksPerHour {
		return false, err
	}
	ask, err := groupJudge(ctx, h, judgePatience)
	if err != nil {
		return false, err
	}
	talk, id, err := talkAround(ctx, h, j)
	if err != nil || id == "" {
		return false, err
	}
	last, err := h.store.AsksIn(ctx, a.Bot, a.ChatID, 200) // most of it was passed over
	if err != nil {
		return false, err
	}
	for _, o := range last {
		if slices.Contains([]domain.AskState{domain.AskWaiting, domain.AskWorking, domain.AskAnswered, domain.AskUnsure}, o.State) && h.now().Sub(o.CreatedAt) < inHandFor {
			talk.InHand = append(talk.InHand, shorten(o.Question, 200))
		}
	}
	got, err := talk.Pick(ctx, ask)
	return got == id && err == nil, err
}

// stillUnanswered tells, before an answer is posted that nobody asked the bot for,
// whether anybody still waits for it.
func stillUnanswered(ctx context.Context, h *Hub, j *groupJob) (bool, error) {
	if on, err := answersUnasked(ctx, h, j.ask.Bot, j.ask.ChatID); err != nil || !on {
		return false, err
	}
	ask, err := groupJudge(ctx, h, judgePatience)
	if err != nil {
		return false, err
	}
	talk, id, err := talkAround(ctx, h, j)
	if err != nil || id == "" {
		return false, err
	}
	return talk.Open(ctx, id, ask)
}

// talkAround reads from Feishu what was said around a message, and which line the
// message is. That is empty if it was taken back, or if the owner has spoken there
// since: he is at it himself. Nothing of it is kept.
func talkAround(ctx context.Context, h *Hub, j *groupJob) (t decide.GroupTalk, id string, err error) {
	a, p := j.ask, j.profile
	since := a.CreatedAt.Add(-unaskedBefore)
	topic := ""
	if a.InTopic { // the list of a group leaves these out
		m, err := j.client.GetMessage(ctx, a.MessageID)
		if err != nil {
			return t, "", err
		}
		topic = m.ThreadID
	}
	said, err := saidSince(ctx, j.client, a.ChatID, topic, since)
	if err != nil {
		return t, "", err
	}
	is := func(m feishu.Message) bool { return m.MessageID == a.MessageID }
	if i := slices.IndexFunc(said, is); topic == "" && i >= 0 && said[i].ThreadID != "" { // it was answered in a topic of its own
		more, err := saidSince(ctx, j.client, a.ChatID, said[i].ThreadID, since)
		if err != nil {
			return t, "", err
		}
		for _, m := range more {
			if !slices.ContainsFunc(said, func(o feishu.Message) bool { return o.MessageID == m.MessageID }) {
				said = append(said, m)
			}
		}
	}
	slices.Reverse(said)
	slices.SortStableFunc(said, func(a, b feishu.Message) int { return feishuTime(a.CreatedAt).Compare(feishuTime(b.CreatedAt)) })
	at := slices.IndexFunc(said, is)
	if at < 0 || slices.ContainsFunc(said[at+1:], func(m feishu.Message) bool { return j.cfg.OwnerOpenID != "" && m.SenderID == j.cfg.OwnerOpenID }) {
		return t, "", nil
	}
	t = decide.GroupTalk{Name: cmp.Or(strings.TrimSpace(p.Name), "Alex"), Job: jobOf(p)}
	if g, err := h.store.GetGroup(ctx, a.Bot, a.ChatID); err == nil {
		t.Group = g.Name
	}
	called := map[string]string{}
	for i, m := range said {
		if i < at-linesBefore || i > at && i < len(said)-linesAfter {
			continue
		}
		text := strings.TrimSpace(m.Content)
		if strings.HasPrefix(text, "{") { // some answer with what Feishu keeps
			text = feishu.Words(m.MsgType, text, nil)
		}
		if i != at && (text == "" || text == feishu.PlaceholderCardText || m.SenderID == j.cfg.AppID) {
			continue
		}
		if called[m.SenderID] == "" {
			called[m.SenderID] = cmp.Or(m.Sender, fmt.Sprint("同事", len(called)+1))
			if strings.HasPrefix(m.SenderID, "cli_") {
				called[m.SenderID] = cmp.Or(m.Sender, "一个机器人")
			}
		}
		one := decide.Line{ID: fmt.Sprint("M", len(t.Lines)+1), Ago: int(h.now().Sub(feishuTime(cmp.Or(m.CreatedAt, fmt.Sprint(a.CreatedAt.UnixMilli())))).Minutes()), From: called[m.SenderID], Text: shorten(text, 200), Old: i != at}
		if i == at {
			id = one.ID
		}
		t.Lines = append(t.Lines, one)
	}
	return t, id, nil
}

// jobOf is what a profile says it answers. One that says nothing answers what
// has to do with work.
func jobOf(p domain.Profile) string {
	job := cmp.Or(strings.TrimSpace(p.Solves), "回答同事工作上的问题：怎么做、在哪里、出了故障怎么排查")
	if not := strings.TrimSpace(p.NotFor); not != "" {
		job += "；不管" + not
	}
	return shorten(job, 600)
}

// saidSince has the newest first.
func saidSince(ctx context.Context, client feishu.Client, chat, topic string, since time.Time) ([]feishu.Message, error) {
	if c, ok := client.(*feishu.OpenLarkClient); ok {
		return c.SaidSince(ctx, chat, topic, since)
	}
	said, _, err := client.ListRecentMessages(ctx, chat, 50)
	return said, err
}

// switchUnasked is the owner's word whether a bot answers in a group without a
// mention. What it heard and has not taken up is forgotten when he says no.
func switchUnasked(ctx context.Context, h *Hub, profile, chat string, on bool) error {
	h.groups.his.Lock()
	defer h.groups.his.Unlock()
	list, err := listGroups(ctx, h)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(g groupView) bool { return g.Profile == profile && g.Chat == chat })
	if i < 0 {
		return sql.ErrNoRows
	}
	bot := list[i].bot
	if err = h.store.SwitchUnasked(ctx, domain.Group{Bot: bot, ChatID: chat, ProfileID: profile, JoinedAt: h.now(), Unasked: on}); err == nil && !on {
		err = h.store.PassHeard(ctx, bot, chat, h.now())
	}
	h.bus.Publish("group.updated", map[string]any{"chat_id": chat})
	return err
}
