package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// ask is the owner writing to a bot. It answers what reached the model.
func (p *profilePage) ask(cmds <-chan protocol.DispatchCommandParams, app, id, words string) protocol.DispatchCommandParams {
	p.t.Helper()
	p.town.says(p.t, app, id, "ou_me_"+strings.TrimPrefix(app, "cli_"), "p2p", words)
	cmd := nextDispatch(p.t, cmds)
	waitForCondition(p.t, 5*time.Second, func() bool { return p.h.feishuLive.running(cmd.SessionID) != nil }, "his message to be under way")
	return cmd
}

// onPage goes on with a conversation on the page.
func (p *profilePage) onPage(thread domain.ThreadID, words string) SendResult {
	p.t.Helper()
	return speak(p.t, p.h, "/api/v1/chat/send", map[string]string{"thread_id": string(thread), "prompt": words}, viaLocal)
}

func stillKnows(t *testing.T, cmd, first protocol.DispatchCommandParams, voice string) {
	t.Helper()
	if cmd.ThreadID != first.ThreadID || cmd.SessionID != first.SessionID || cmd.ResumeRef != "native-"+string(first.SessionID) {
		t.Fatalf("forgot what was said: %s after %s, %q for %q", cmd.SessionID, first.SessionID, cmd.ResumeRef, cmd.UserPrompt)
	}
	if !strings.Contains(cmd.PrefixBlock, voice) {
		t.Fatalf("talks another way: %s", cmd.PrefixBlock)
	}
}

// He asks a second bot, goes on at his desk and then on the phone again.
func TestATalkWithASecondBotGoesOnWhereverHeIs(t *testing.T) {
	cmds := make(chan protocol.DispatchCommandParams, 4)
	p := newProfilePage(t, cmds)
	id := p.create("支付答疑")
	app := p.scan(id)
	p.waits("支付答疑", feishu.BotConnected)
	first := p.ask(cmds, app, "om_1", "退款多久到账")
	finishReply(t, p.h, first)
	p.onPage(first.ThreadID, "周末算吗")
	next := nextDispatch(t, cmds)
	stillKnows(t, next, first, "支付答疑的口气")
	res := p.onPage(first.ThreadID, "国庆呢")
	mustSteer(t, p.h, res)
	if res.ThreadID != first.ThreadID {
		t.Fatalf("what he adds meanwhile does not reach the same talk: %+v", res)
	}
	finishReply(t, p.h, next)
	next = p.ask(cmds, app, "om_2", "春节呢")
	stillKnows(t, next, first, "支付答疑的口气")
	finishReply(t, p.h, next)

	// From now on it talks like another one. The talk goes on in the new words.
	other := p.create("退款答疑")
	now := p.list()["支付答疑"]
	p.do("PUT", "/"+id, store.ProfileSave{ProfileContent: now.ProfileContent, Base: now.Revision, StyleOf: other}, nil)
	next = p.ask(cmds, app, "om_3", "元旦呢")
	if next.ThreadID != first.ThreadID || !strings.Contains(next.PrefixBlock, "退款答疑的口气") || !strings.Contains(next.LedgerBlock, "退款多久到账") {
		t.Fatalf("not the same talk in the new words: %+v", next)
	}
	finishReply(t, p.h, next)
	p.onPage(first.ThreadID, "五一呢")
	next2 := nextDispatch(t, cmds)
	stillKnows(t, next2, next, "退款答疑的口气")
	finishReply(t, p.h, next2)

	// What he began at his desk keeps its own words and does not begin again.
	p.onPage("", "整理值班手册")
	desk := nextDispatch(t, cmds)
	finishReply(t, p.h, desk)
	stillKnows(t, p.ask(cmds, app, "om_desk", string(desk.ThreadID)+" 再加一节交接"), desk, desk.PrefixBlock)
}

// Whichever bot he writes to, it is his own Alex: it knows him, may do what he
// may do, and talks as the profile of the bot says.
func TestEveryBotIsTheOwnersOwnAlexInPrivate(t *testing.T) {
	cmds := make(chan protocol.DispatchCommandParams, 4)
	p := newProfilePage(t, cmds)
	if w := webCall(t, p.h, "PUT", "/api/v1/settings", personalSettings{Name: "林舟", Style: "独立判断", Revision: "new", On: true}, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	app := p.scan(p.create("支付答疑"))
	p.waits("支付答疑", feishu.BotConnected)
	main := p.h.GetFeishuConfig(t.Context())
	main.DefaultTier = "frontier"
	if _, err := p.h.SaveFeishuConfigWithSecret(t.Context(), main, "", false); err != nil {
		t.Fatal(err)
	}
	cmd := p.ask(cmds, app, "om_mine", "以后回答都先给结论")
	if !strings.Contains(cmd.PrefixBlock, "支付答疑的口气") || !strings.Contains(cmd.LedgerBlock, "林舟") || cmd.PermissionMode == domain.PermPlan {
		t.Fatalf("not his own Alex in the words of the profile: %+v", cmd)
	}
	sess, err := p.h.store.GetSession(t.Context(), cmd.SessionID)
	if err != nil || sess.Tier != "frontier" {
		t.Fatalf("not on the tier he set meanwhile: %q %v", sess.Tier, err)
	}
	if _, refused := calls(t, p.h, cmd, "alex_owner_request", map[string]any{"action": "update_profile", "preferences": []string{"以后回答都先给结论"}}); refused != "" {
		t.Fatal("does not remember what he says:", refused)
	}
	finishReply(t, p.h, cmd)
	if next := p.ask(cmds, app, "om_next", "我是谁"); !strings.Contains(next.LedgerBlock, "先给结论") {
		t.Fatalf("%+v", next)
	}
}

// A sentence means the same to every bot of his, and so does a command.
func TestASecondBotStopsWhatHeWantsStopped(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	before := h.GetFeishuConfig(t.Context())
	cfg := domain.FeishuConfig{Mode: "ws", Brand: "feishu", AppID: "cli_second", OwnerOpenID: "ou_me"}
	bot := secondBot(t, h, cfg, feishu.NewOpenLarkClientWithBaseURL("feishu", "cli_second", "s", mock.srv.URL))
	tell := func(id, text string) SendResult {
		t.Helper()
		res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{bot: bot, MessageID: id, ChatID: "oc_second", ChatType: "p2p", SenderID: "ou_me", MsgType: "text", Text: text, ownerBinding: feishuOwnerBinding(cfg)})
		if err != nil {
			t.Fatal(text, err)
		}
		return res
	}
	d := sorted(t, h)
	d.says(decide.New, "", 0.95)
	work := tell("om_1", "整理值班手册")
	d.says(decide.Stop, "整理值班手册", 0.95)
	if res := tell("om_2", "停下"); res.RouteAction != "stopped" || res.ThreadID != work.ThreadID {
		t.Fatalf("%+v", res)
	}
	if got := mac.stopped(1); got.SessionID != work.SessionID {
		t.Fatalf("stopped %s, want %s", got.SessionID, work.SessionID)
	}
	mac.killed(mac.dispatched(1))
	d.says(decide.New, "", 0.95)
	work = tell("om_3", "核对发布清单")
	if res := tell("om_4", "/stop"); res.ThreadID != work.ThreadID || !strings.Contains(res.StatusText, "核对发布清单") {
		t.Fatalf("%+v", res)
	}
	if got := mac.stopped(2); got.SessionID != work.SessionID {
		t.Fatalf("stopped %s, want %s", got.SessionID, work.SessionID)
	}
	mac.killed(mac.dispatched(2))
	if res := tell("om_5", "/process off"); !strings.Contains(res.StatusText, "关闭") {
		t.Fatalf("%+v", res)
	}
	off := false
	before.ShowProcess = &off
	was, _ := json.Marshal(before)
	if now, _ := json.Marshal(h.GetFeishuConfig(t.Context())); string(now) != string(was) {
		t.Fatalf("the main bot was changed along with it:\n%s\n%s", now, was)
	}

	// Small talk stays with the bot it was with.
	d.says(decide.Chat, "", 0.9)
	desk := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "珠峰有多高"}, viaLocal)
	mac.rest(3)
	first := tell("om_6", "晚饭吃什么好")
	mac.rest(4)
	if next := tell("om_7", "讲个笑话"); first.ThreadID == desk.ThreadID || next.ThreadID != first.ThreadID {
		t.Fatalf("small talk went from %s to %s, the page has %s", first.ThreadID, next.ThreadID, desk.ThreadID)
	}
	mac.rest(5)
	if again := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "你是谁做的"}, viaLocal); again.ThreadID != desk.ThreadID {
		t.Fatalf("small talk on the page went to %s, not %s", again.ThreadID, desk.ThreadID)
	}
}

// Alex told him to say this about files that did not pass, and it needs no model.
func TestASecondBotHasTheFilesCheckedAgain(t *testing.T) {
	cmds := make(chan protocol.DispatchCommandParams, 4)
	p := newProfilePage(t, cmds)
	h, ctx := p.h, t.Context()
	app := p.scan(p.create("支付答疑"))
	p.waits("支付答疑", feishu.BotConnected)
	cmd := p.ask(cmds, app, "om_1", "整理值班手册")
	finishReply(t, h, cmd)
	th, err := h.store.GetThread(ctx, cmd.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateLinkedMission(ctx, domain.Mission{Title: "值班手册", AgentID: th.AgentID}, "整理值班手册", nil, nil, "owner", "", th.ID)
	if err == nil {
		_, err = h.store.ChangeControl(ctx, m.ID, store.ControlChange{Now: h.now(), State: store.MissionControl{Revision: 1, Thread: th.ID, Phase: "review", Asked: true, Since: h.now(),
			Uncommitted: &store.Uncommitted{Node: "nod_test", Change: protocol.ProjectChange{Repository: "/work/app"}, Files: []string{"duty.md"}, Threads: []domain.ThreadID{th.ID}, Revision: 1, Hold: store.HoldFailed}}})
	}
	if err != nil {
		t.Fatal(err)
	}
	h.nodes.patience = 20 * time.Millisecond // nobody is there to look at the files
	d := sorted(t, h)
	d.says(decide.Say, "整理值班手册", 0.95)
	p.town.says(t, app, "om_2", "ou_me_dev1", "p2p", "重新检查")
	waitForCondition(t, 5*time.Second, func() bool { return p.mock.mark("om_2") == "DONE" }, "his answer")
	if c, err := h.store.Control(ctx, m.ID); err != nil || c.Uncommitted.Hold != "" || len(cmds) != 0 {
		t.Fatalf("%+v %v, %d turns", c.Uncommitted, err, len(cmds))
	}
}

// What he can press on a card of the main bot he can press on every bot's.
func TestTheCardsOfASecondBotTakeHisAnswer(t *testing.T) {
	cmds := make(chan protocol.DispatchCommandParams, 4)
	p := newProfilePage(t, cmds)
	h, ctx := p.h, t.Context()
	app := p.scan(p.create("支付答疑"))
	p.waits("支付答疑", feishu.BotConnected)
	cmd := p.ask(cmds, app, "om_1", "清理一下目录")
	shown := func(id, button string) {
		t.Helper()
		waitForCondition(t, 5*time.Second, func() bool {
			cards, _ := p.mock.repliesTo(id)
			return strings.Contains(strings.ReplaceAll(strings.Join(cards, "\n"), `\`, ""), button)
		}, button)
	}
	asks := func(id string) {
		t.Helper()
		h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventApprovalRequested,
			Payload: mustJSON(t, ending(cmd, map[string]any{"approval_id": id, "payload": `{"command":"rm -rf build"}`}))})
		shown("om_1", id)
	}
	approved := func(id string) bool {
		apr, err := h.lookupApproval(ctx, domain.ApprovalID(id))
		return err == nil && apr.Status == domain.ApprovalApproved
	}
	yes := func(id string) map[string]any {
		return map[string]any{"action": "approval_resolve", "approval_id": id, "decision": "approve"}
	}
	asks("apr_1")
	p.town.taps(t, app, "ou_someone", yes("apr_1"))
	time.Sleep(200 * time.Millisecond)
	if approved("apr_1") {
		t.Fatal("somebody else approved it")
	}
	p.town.taps(t, app, "ou_me_dev1", yes("apr_1"))
	waitForCondition(t, 5*time.Second, func() bool { return approved("apr_1") }, "his approval")
	// A reminder comes from the main bot, whoever he was talking to.
	asks("apr_2")
	if _, err := h.handleFeishuCardAction(ctx, &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: h.GetFeishuConfig(ctx).OwnerOpenID}, Action: &callback.CallBackAction{Value: yes("apr_2")},
	}}); err != nil || !approved("apr_2") {
		t.Fatal("not from the main bot", err)
	}

	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionError, Payload: mustJSON(t, ending(cmd, map[string]any{"message": "构建失败"}))})
	waitForCondition(t, 5*time.Second, func() bool { return h.feishuLive.running(cmd.SessionID) == nil }, "the turn to end")
	shown("om_1", `"action":"retry"`)
	p.town.taps(t, app, "ou_me_dev1", p.mock.buttons("retry")[0])
	again := nextDispatch(t, cmds)
	if again.ThreadID != cmd.ThreadID || again.UserPrompt != "清理一下目录" || !strings.Contains(again.PrefixBlock, "支付答疑的口气") {
		t.Fatalf("%+v", again)
	}
	finishReply(t, h, again)
	shown("om_card", "好的")

	d := sorted(t, h)
	d.says(decide.Say, "清理一下目录", 0.4)
	p.town.says(t, app, "om_2", "ou_me_dev1", "p2p", "再清一下缓存")
	shown("om_2", `"action":"route"`)
	q := waitingOnPage(t, h, viaLocal)[0]
	p.town.taps(t, app, "ou_me_dev1", map[string]any{"action": "route", "route": q.ID, "choice": labelled(t, &q, "当成一件新的事")})
	next := nextDispatch(t, cmds)
	if next.ThreadID == cmd.ThreadID || next.UserPrompt != "再清一下缓存" || !strings.Contains(next.PrefixBlock, "支付答疑的口气") {
		t.Fatalf("%+v", next)
	}
	finishReply(t, h, next)
	waitForCondition(t, 5*time.Second, func() bool { cards, _ := p.mock.repliesTo("om_2"); return len(cards) > 1 }, "the answer under his message")
	for _, c := range p.mock.snapshotCalls() {
		if c.Method != http.MethodGet && c.App != "" && c.App != app {
			t.Fatalf("%s answered for it: %+v", c.App, c)
		}
	}
}

// thinks holds up what is said to Alex until the returned function is called.
func (d *decider) thinks() (enough func()) {
	think := make(chan struct{})
	d.mu.Lock()
	d.hang = think
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		d.hang = nil
		d.mu.Unlock()
		close(think)
	}
}

// The bots of the profiles connect after the main one, and only then can what
// they had not begun be taken up.
func TestASentenceToASecondBotOutlivesARestart(t *testing.T) {
	cmds := make(chan protocol.DispatchCommandParams, 4)
	p := newProfilePage(t, cmds)
	h := p.h
	app := p.scan(p.create("支付答疑"))
	p.waits("支付答疑", feishu.BotConnected)
	finishReply(t, h, p.ask(cmds, app, "om_1", "退款多久到账"))
	d := sorted(t, h)
	d.says(decide.New, "", 1)
	enough := d.thinks()
	p.town.says(t, app, "om_2", "ou_me_dev1", "p2p", "整理值班手册")
	waitForCondition(t, 5*time.Second, func() bool { return p.mock.mark("om_2") == "OnIt" }, "the mark")
	h.StopFeishu(t.Context())
	enough()
	if len(cmds) != 0 {
		t.Fatal("wrong fixture: it did not think")
	}
	if err := h.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	cmd := nextDispatch(t, cmds)
	if cmd.UserPrompt != "整理值班手册" || !strings.Contains(cmd.PrefixBlock, "支付答疑的口气") {
		t.Fatalf("%q as %s", cmd.UserPrompt, cmd.PrefixBlock)
	}
	answers(t, h, cmd, "手册分三章")
	waitForCondition(t, 5*time.Second, func() bool {
		return p.mock.mark("om_2") == "DONE" && strings.Contains(p.mock.under("om_2"), "手册分三章")
	}, "the answer")
}

// Nothing may begin for a bot that was switched off while Alex still thought.
func TestASwitchedOffBotDoesNotBegin(t *testing.T) {
	cmds := make(chan protocol.DispatchCommandParams, 4)
	p := newProfilePage(t, cmds)
	h := p.h
	id := p.create("支付答疑")
	app := p.scan(id)
	p.waits("支付答疑", feishu.BotConnected)
	finishReply(t, h, p.ask(cmds, app, "om_1", "退款多久到账"))
	d := sorted(t, h)
	d.says(decide.New, "", 1)
	enough := d.thinks()
	p.town.says(t, app, "om_2", "ou_me_dev1", "p2p", "整理值班手册")
	waitForCondition(t, 5*time.Second, func() bool { return p.mock.mark("om_2") == "OnIt" }, "the mark")
	before := p.mock.written()
	p.do("PUT", "/"+id+"/enabled", false, nil)
	enough()
	waitForCondition(t, 5*time.Second, func() bool { row, _ := p.lastReply(); return row.Status == "canceled" }, "the message to be let go")
	if _, said := p.lastReply(); said["why"] != "机器人已停用，没有发出。" {
		t.Errorf("the record says %v", said)
	}
	time.Sleep(200 * time.Millisecond)
	if now := p.mock.written(); len(cmds) != 0 || now != before {
		t.Fatalf("%d turns began, %d more reached Feishu", len(cmds), now-before)
	}
}

// The offer to stop what was taken back is a card of the bot he wrote to, and only
// that bot can change it.
func TestASecondBotSaysHowTheStopWent(t *testing.T) {
	cmds := make(chan protocol.DispatchCommandParams, 4)
	p := newProfilePage(t, cmds)
	app := p.scan(p.create("支付答疑"))
	p.waits("支付答疑", feishu.BotConnected)
	for i, tapped := range []bool{false, true} {
		id := fmt.Sprint("om_", i)
		cmd := p.ask(cmds, app, id, "整理值班手册")
		p.town.happens(t, app, id+"_back", "im.message.recalled_v1", map[string]any{"message_id": id, "chat_id": "oc_p2p" + app})
		waitForCondition(t, 5*time.Second, func() bool { return len(p.mock.buttons("interrupt")) > i }, "the offer")
		button := p.mock.buttons("interrupt")[i]
		card := ""
		offered := func() bool {
			var offer OutboxPayload
			row, err := p.h.store.OutboxByKey(t.Context(), fmt.Sprint("feishu-recalled-", button["recalled"]))
			if err != nil || json.Unmarshal([]byte(row.PayloadJSON), &offer) != nil || offer.Card == card {
				return false
			}
			card = offer.Card
			return true
		}
		waitForCondition(t, 5*time.Second, offered, "the record of the offer")
		if tapped {
			p.town.taps(t, app, "ou_me_dev1", button)
			waitForCondition(t, 5*time.Second, offered, "the record of the card he tapped, see taps")
		}
		finishReply(t, p.h, cmd)
		waitForCondition(t, 8*time.Second, func() bool { return len(p.mock.rewritten()[card]) > 0 }, "the card to say how it went")
	}
	for _, c := range p.mock.snapshotCalls() {
		if c.Method != http.MethodGet && c.App != "" && c.App != app {
			t.Fatalf("%s answered for it: %+v", c.App, c)
		}
	}
}

// Whose Alex it is, a second bot knows from the main one only. As long as that one
// does not say, it has nothing of his and changes nothing, and his page says so.
func TestASecondBotThatCannotTellTheOwnerKnowsNothingOfHis(t *testing.T) {
	cmds := make(chan protocol.DispatchCommandParams, 4)
	p := newProfilePage(t, cmds)
	if w := webCall(t, p.h, "PUT", "/api/v1/settings", personalSettings{Name: "林舟", Revision: "new", On: true}, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	app := p.scan(p.create("支付答疑"))
	p.waits("支付答疑", feishu.BotConnected)
	if bot := p.list()["支付答疑"].Bot; bot.Stranger {
		t.Fatalf("%+v", bot)
	}
	main := p.h.GetFeishuConfig(t.Context())
	main.OwnerOpenID = ""
	if _, err := p.h.UpdateFeishuConfig(t.Context(), main); err != nil {
		t.Fatal(err)
	}
	if bot := p.list()["支付答疑"].Bot; !bot.Stranger {
		t.Fatalf("%+v", bot)
	}
	if cmd := p.ask(cmds, app, "om_mine", "我昨天交代的事怎么样了"); cmd.PermissionMode != domain.PermPlan || !strings.Contains(cmd.LedgerBlock, "当前来源未验证为本人") || strings.Contains(cmd.LedgerBlock, "林舟") {
		t.Fatalf("%+v", cmd)
	}
}
