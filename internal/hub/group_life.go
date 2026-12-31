package hub

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// joinGroup keeps that a bot was put into a group, by whomever, and has it say
// once what it is there for.
func joinGroup(ctx context.Context, h *Hub, bot *botConnection, chat, name, by string) error {
	if chat == "" || bot != nil && !h.checkBot(bot.scope, bot) {
		return nil
	}
	group, err := h.store.JoinGroup(ctx, domain.Group{Bot: bot.scopeID(), ChatID: chat, ProfileID: bot.profileID(), Name: name, AddedBy: by, JoinedAt: h.now()})
	if err != nil {
		return err
	}
	defer h.bus.Publish("group.updated", map[string]any{"chat_id": chat})
	open := group.ClosedAt.IsZero()
	if bot == nil {
		open = slices.Contains(h.GetFeishuConfig(ctx).AllowedChatIDs, chat)
	}
	if !open || !group.GreetedAt.IsZero() {
		return nil
	}
	if _, err := groupJudge(ctx, h, judgePatience); err != nil { // it could not keep its word
		feishu.Log("进了群 %s，没有打招呼: %v", chat, err)
		tellMute(ctx, h, bot, chat, err)
		return nil
	}
	h.groups.aside(func() {
		if err := greetGroup(context.WithoutCancel(ctx), h, group); err != nil {
			feishu.Log("进了群 %s，没能打招呼: %v", chat, err)
		}
	})
	return nil
}

const muteKey = "feishu-groups-mute"

// tellMute tells the owner in private that his bots answer in no group, once
// until they do. Nobody else would: the group sees a bot that keeps silent.
func tellMute(ctx context.Context, h *Hub, bot *botConnection, chat string, why error) {
	h.groups.aside(func() {
		h.groups.mute.Lock()
		defer h.groups.mute.Unlock()
		ctx := context.WithoutCancel(ctx)
		if told, err := h.store.GetSystemState(ctx, muteKey); told != "" || err != nil && !errors.Is(err, sql.ErrNoRows) {
			return
		}
		key := bot.scopeID()
		text := say.T("我在%s里，但是不会回答：%s。\n\n回答发出去之前要先在本机检查一遍。到网页「模型」页打开本机的分类器，我就去群里打招呼，@ 我就回答。这件事只提醒这一次。", feishuGroupLabel(ctx, h, key, chat, 0), why.Error())
		at := h.now().UTC().Format(time.RFC3339Nano)
		err := tellPrivately(ctx, h, h.botClient(ctx, key), bot.settings(h.GetFeishuConfig(ctx)), text, "/models", muteKey+at)
		if err == nil {
			err = h.store.SetSystemState(ctx, muteKey, at)
		}
		if err != nil {
			feishu.Log("没能告诉本人群里不回答: %v", err)
		}
	})
}

// unmuteGroups greets the groups that a bot was put into while nothing could be
// checked. ctx may end before that is done.
func unmuteGroups(ctx context.Context, h *Hub) {
	ctx = context.WithoutCancel(ctx)
	if _, err := groupJudge(ctx, h, judgePatience); err != nil {
		return
	}
	h.groups.aside(func() {
		groups, err := h.store.ListGroups(ctx)
		if err == nil {
			err = h.store.SetSystemState(ctx, muteKey, "")
		}
		main := h.GetFeishuConfig(ctx).AllowedChatIDs
		for _, g := range groups {
			open := g.ClosedAt.IsZero() && (g.Bot != "" || slices.Contains(main, g.ChatID))
			// Without AddedBy it was there before Alex kept that, or is only known from a question.
			if open && g.AddedBy != "" && g.GreetedAt.IsZero() && g.LeftAt.IsZero() && h.botClient(ctx, g.Bot) != nil {
				err = errors.Join(err, greetGroup(ctx, h, g))
			}
		}
		if err != nil {
			feishu.Log("分类器开了，没能到每个群里打招呼: %v", err)
		}
	})
}

func greetGroup(ctx context.Context, h *Hub, g domain.Group) error {
	if !maySpeak(ctx, h, g.Bot, g.ChatID) {
		return nil
	}
	expected := botVoice(g.Bot, h.GetFeishuConfig(ctx))
	at := feishu.GroupPlace{Bot: g.Bot, Chat: g.ChatID}
	words, err := introduce(ctx, h, g, at)
	if err != nil {
		return err
	}
	if first, err := h.store.GreetGroup(ctx, g.Bot, g.ChatID, h.now()); err != nil || !first {
		return err
	}
	_, err = postAsBot(ctx, h, h.botClient(ctx, g.Bot), at, words, "", domain.ComputeHash("hello", g.Bot, g.ChatID, g.JoinedAt.String()), expected)
	return err
}

// introduce says what the profile is for. The owner wrote that for the bot and
// not for colleagues, so it is checked like an answer.
func introduce(ctx context.Context, h *Hub, g domain.Group, at feishu.GroupPlace) (decide.Cleared, error) {
	if g.ProfileID == "" {
		return decide.Hello(), nil
	}
	p, err := h.store.GetProfile(ctx, g.ProfileID)
	if err != nil {
		return decide.Cleared{}, err
	}
	text := say.T("大家好，我是「%s」。有问题 @ 我就行。", p.Name)
	if solves := strings.TrimRight(shorten(p.Solves, 160), "。. "); solves != "" {
		text = say.T("大家好，我是「%s」，管这些：%s。有问题 @ 我就行。", p.Name, solves)
	}
	known, err := ownPlaces(ctx, h, "")
	if err != nil {
		return decide.Cleared{}, err
	}
	v := clearForGroup(ctx, h, decide.Draft{Room: at.Room(), Text: text, Code: p.CodeDetails}, "", known, func(context.Context, string) (string, error) {
		return "", feishu.ErrNotCleared // there is a sentence for that already
	})
	if v.Cleared == (decide.Cleared{}) {
		return decide.Hello(), nil
	}
	return v.Cleared, nil
}

// leaveGroup ends all that has to do with a group which a bot is out of.
func leaveGroup(ctx context.Context, h *Hub, bot, chat string) error {
	stopped, err := h.store.StopAsks(ctx, bot, chat, say.T("它已经不在这个群里。"), h.now(), domain.AskWaiting, domain.AskWorking, domain.AskUnsure, domain.AskFailed)
	h.groups.end(stopped...)
	threads, e := h.store.GroupThreads(ctx, bot, chat)
	err = errors.Join(err, e, h.store.PassHeard(ctx, bot, chat, h.now()), h.store.LeaveGroup(ctx, bot, chat, h.now()))
	away := true
	for _, id := range threads {
		if sess, e := h.store.GetLatestSessionByThread(ctx, id); e == nil {
			leaveRoom(ctx, h, domain.GroupAsk{ThreadID: id, SessionID: sess.ID}, true)
		}
		err = errors.Join(err, h.store.ChangeThread(ctx, id, "", &away))
	}
	h.bus.Publish("group.updated", map[string]any{"chat_id": chat})
	h.bus.Publish("thread.updated", nil)
	return err
}

// silenceGroup stops what is being answered in a group that the owner closed.
func silenceGroup(ctx context.Context, h *Hub, bot, chat string) error {
	stopped, err := h.store.StopAsks(ctx, bot, chat, say.T("你关掉了这个群。"), h.now(), domain.AskWaiting, domain.AskWorking)
	h.groups.end(stopped...)
	h.bus.Publish("group.updated", map[string]any{"chat_id": chat})
	return errors.Join(err, h.store.PassHeard(ctx, bot, chat, h.now()))
}

// groupsView is what the page shows of all groups together.
type groupsView struct {
	Problem  string      `json:"problem,omitempty"` // why nothing is answered in any of them
	HisAlone []string    `json:"his_alone"`         // devices whose Claude answers nobody but the owner
	Groups   []groupView `json:"groups"`
	Networks []string    `json:"networks"`
}

// groupView is one bot in one group. Profile is empty for the main bot.
type groupView struct {
	Connection string         `json:"connection"`
	Voice      string         `json:"voice"`
	Profile    string         `json:"profile_id"`
	By         string         `json:"by"`
	Chat       string         `json:"chat_id"`
	Name       string         `json:"name,omitempty"`
	AddedBy    string         `json:"added_by,omitempty"` // you or colleague, if Feishu told
	Open       bool           `json:"open"`
	Unasked    bool           `json:"unasked"`       // it answers without a mention, too
	Off        bool           `json:"off,omitempty"` // with its profile
	Today      store.GroupUse `json:"today"`
	Week       store.GroupUse `json:"week"`
	bot        string
}

func viewGroups(ctx context.Context, h *Hub) (v groupsView, err error) {
	v = groupsView{HisAlone: []string{}, Groups: []groupView{}, Networks: []string{}}
	if _, err := groupJudge(ctx, h, judgePatience); err != nil {
		v.Problem = err.Error()
	}
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return v, err
	}
	for _, n := range nodes {
		alone := func(on domain.NodeHarness) bool {
			return on.Harness == domain.HarnessCC && on.Capabilities["his_alone"] == true
		}
		if h.nodes.IsOnline(n.ID) && slices.ContainsFunc(n.Harnesses, alone) {
			v.HisAlone = append(v.HisAlone, n.Name)
		}
	}
	nets, err := ownNetworks(ctx, h)
	if err != nil {
		return v, err
	}
	for _, n := range nets {
		v.Networks = append(v.Networks, n.String())
	}
	if v.Groups, err = listGroups(ctx, h); err != nil || len(v.Groups) == 0 {
		return v, err
	}
	now := h.now()
	y, m, d := now.Local().Date()
	today, err := h.store.GroupUsesSince(ctx, time.Date(y, m, d, 0, 0, 0, 0, time.Local))
	if err != nil {
		return v, err
	}
	week, err := h.store.GroupUsesSince(ctx, now.Add(-7*24*time.Hour))
	for i := range v.Groups {
		g := &v.Groups[i]
		key := [2]string{g.bot, g.Chat}
		g.Today, g.Week = today[key], week[key]
	}
	return v, err
}

// listGroups lists where the owner's bots are. The main one is only heard in
// those that he opened, which he may have written into the settings by hand.
func listGroups(ctx context.Context, h *Hub) ([]groupView, error) {
	list, err := h.store.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	profiles, err := h.store.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	named, err := botNames(ctx, h)
	if err != nil {
		return nil, err
	}
	cfg := h.GetFeishuConfig(ctx)
	out := []groupView{}
	for _, g := range list {
		owner, v := cfg.OwnerOpenID, groupView{Profile: g.ProfileID, By: named(g.ProfileID), Chat: g.ChatID, Name: g.Name, Open: g.ClosedAt.IsZero(), Unasked: g.Unasked, bot: g.Bot}
		if g.Bot == "" {
			v.Open = slices.Contains(cfg.AllowedChatIDs, g.ChatID)
		} else {
			i := slices.IndexFunc(profiles, func(p domain.Profile) bool { return feishuOwnerBinding(feishu.BotConfig(p)) == g.Bot })
			if i < 0 {
				continue
			}
			owner, v.Off = profiles[i].Bot.Owner, !profiles[i].Enabled
		}
		if !g.LeftAt.IsZero() {
			continue
		}
		if g.AddedBy != "" {
			v.AddedBy = "colleague"
			if g.AddedBy == owner {
				v.AddedBy = "you"
			}
		}
		out = append(out, v)
	}
	for _, id := range cfg.AllowedChatIDs {
		if !slices.ContainsFunc(out, func(v groupView) bool { return v.bot == "" && v.Chat == id }) {
			out = append(out, groupView{By: named(""), Chat: id, Open: true})
		}
	}
	for i := range out {
		g := &out[i]
		g.Connection = botVoice(g.bot, cfg)
		voice, e := groupVoice(ctx, h, g.Chat)
		if e != nil {
			return nil, e
		}
		switch voice {
		case "":
			g.Voice = "auto"
		case "silent":
			g.Voice = "silent"
		case g.Connection:
			g.Voice = "only"
		default:
			g.Voice = "other"
		}
	}
	return out, nil
}

// switchGroup is the owner's word whether a bot answers in a group.
func switchGroup(ctx context.Context, h *Hub, g groupView, open bool) error {
	if g.bot == "" {
		cfg, err := readFeishuConfig(ctx, h)
		if err != nil {
			return err
		}
		cfg.AllowedChatIDs = slices.DeleteFunc(cfg.AllowedChatIDs, func(id string) bool { return id == g.Chat })
		if open {
			cfg.AllowedChatIDs = append(cfg.AllowedChatIDs, g.Chat)
		}
		_, err = h.UpdateFeishuConfig(ctx, cfg) // which stops what runs
		return err
	}
	closed := h.now()
	if open {
		closed = time.Time{}
	}
	err := h.store.SwitchGroup(ctx, g.bot, g.Chat, closed)
	if err == nil && !open {
		err = silenceGroup(ctx, h, g.bot, g.Chat)
	}
	return err
}

// switchGroups does it for all that are meant.
func switchGroups(ctx context.Context, h *Hub, open bool, meant func(groupView) bool) error {
	h.groups.his.Lock()
	defer h.groups.his.Unlock()
	list, err := listGroups(ctx, h)
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(g groupView) bool { return !meant(g) })
	if len(list) == 0 {
		return sql.ErrNoRows
	}
	for _, g := range list {
		if g.Open != open {
			err = errors.Join(err, switchGroup(ctx, h, g, open))
		}
	}
	return err
}

// silenceGroups ends what bots that are gone were asked in groups.
func silenceGroups(ctx context.Context, h *Hub, there map[string]bool) error {
	open, err := h.store.OpenAsks(ctx)
	if err != nil {
		return err
	}
	for _, a := range open {
		if there[a.Bot] {
			continue
		}
		stopped, e := h.store.StopAsks(ctx, a.Bot, a.ChatID, feishu.ErrBotOff.Error(), h.now(), domain.AskWaiting, domain.AskWorking)
		err = errors.Join(err, e)
		h.groups.end(stopped...)
	}
	return err
}

// recallAsk forgets a question from a group that whoever asked it took back, and
// stops looking for an answer.
func recallAsk(ctx context.Context, h *Hub, message string) (m domain.Message, ours bool, err error) {
	a, err := h.store.AskByKey(ctx, message)
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	m = domain.Message{ExternalMsgID: message, ThreadID: a.ThreadID, Recalled: true}
	if err != nil {
		return m, true, err
	}
	if _, err = h.store.WithdrawAsk(ctx, a.ID, h.now()); err != nil {
		return m, true, err
	}
	h.groups.end(a)
	if a.State == domain.AskWaiting {
		h.groups.aside(func() { markAsk(context.WithoutCancel(ctx), h, a, feishu.ReactionStopped) })
	}
	defer h.bus.Publish("group.updated", map[string]any{"chat_id": a.ChatID})
	said, err := h.store.RecallMessageByExternalID(ctx, message)
	if errors.Is(err, sql.ErrNoRows) { // nobody had begun
		return m, true, nil
	}
	if err == nil {
		m = said
		h.bus.Publish("message.recalled", map[string]any{"message_id": m.ID, "thread_id": m.ThreadID, "external_msg_id": message})
	}
	return m, true, err
}
