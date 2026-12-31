package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// written counts what reached a conversation in Feishu: messages and changed cards,
// not the marks on a message.
func (m *mockFeishuOpenAPI) written() int {
	n := 0
	for _, c := range m.snapshotCalls() {
		if c.Method != http.MethodGet && !strings.Contains(c.Path, "/reactions") && (strings.HasPrefix(c.Path, "/open-apis/im/v1/messages") || strings.HasPrefix(c.Path, "/open-apis/cardkit/")) {
			n++
		}
	}
	return n
}

// lastReply is the record of the message that came in last.
func (p *profilePage) lastReply() (domain.OutboxEntry, map[string]any) {
	p.t.Helper()
	rows, err := p.h.store.ListOutbox(p.t.Context(), "")
	if err != nil || len(rows) == 0 {
		p.t.Fatalf("%+v %v", rows, err)
	}
	var said map[string]any
	if err = json.Unmarshal([]byte(rows[len(rows)-1].PayloadJSON), &said); err != nil {
		p.t.Fatal(err)
	}
	return rows[len(rows)-1], said
}

func (p *profilePage) notSent(cmd protocol.DispatchCommandParams, before int) {
	p.t.Helper()
	h, ctx := p.h, p.t.Context()
	row, said := p.lastReply()
	if row.Status != "canceled" || said["why"] != "机器人已停用，没有发出。" {
		p.t.Fatalf("the record says %s %v", row.Status, said)
	}
	turns, err := h.store.LiveTurns(ctx, row.ThreadID)
	if err != nil || len(turns) != 1 || turns[0].Item.StopAt == nil {
		p.t.Fatalf("still at work for nobody: %+v %v", turns, err)
	}
	// The device was about done and says so.
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventAssistantMessage, Payload: mustJSON(p.t, ending(cmd, map[string]any{"text": "三个工作日"}))})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionCompleted, Payload: mustJSON(p.t, ending(cmd, map[string]any{}))})
	waitForCondition(p.t, 5*time.Second, func() bool { return h.feishuLive.running(cmd.SessionID) == nil && !h.feishuLive.holds(row.ID) }, "the turn to end")
	if _, err = h.DrainOutboxOnce(ctx); err != nil {
		p.t.Fatal(err)
	}
	if now := p.mock.written(); now != before {
		p.t.Fatalf("%d more reached Feishu", now-before)
	}
	messages, err := h.store.ListMessages(ctx, row.ThreadID, 50)
	if err != nil {
		p.t.Fatal(err)
	}
	notes := 0
	for _, m := range messages {
		if m.Content == "机器人已停用，没有发出。" {
			notes++
		}
	}
	if notes != 1 {
		p.t.Fatalf("the conversation says it %d times: %+v", notes, messages)
	}
	if after, _ := p.lastReply(); after.Status != "canceled" {
		p.t.Fatalf("the record changed to %s", after.Status)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestABotThatIsGoneDoesNotFinishItsAnswer(t *testing.T) {
	for name, end := range map[string]func(*profilePage, string){
		"停用":  func(p *profilePage, id string) { p.do("PUT", "/"+id+"/enabled", false, nil) },
		"删除":  func(p *profilePage, id string) { p.do("DELETE", "/"+id, nil, nil) },
		"换一个": func(p *profilePage, id string) { p.scan(id) },
		// Whoever began to answer before a restart still holds the client of then.
		"重启过再停用": func(p *profilePage, id string) {
			if err := p.h.StartFeishu(p.t.Context()); err != nil {
				p.t.Fatal(err)
			}
			p.waits("支付答疑", feishu.BotConnected)
			p.do("PUT", "/"+id+"/enabled", false, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			cmds := make(chan protocol.DispatchCommandParams, 4)
			p := newProfilePage(t, cmds)
			id := p.create("支付答疑")
			app := p.scan(id)
			p.waits("支付答疑", feishu.BotConnected)
			p.town.says(t, app, "om_mine", "ou_me_dev1", "p2p", "退款多久到账")
			cmd := nextDispatch(t, cmds)
			waitForCondition(t, 5*time.Second, func() bool {
				_, said := p.lastReply()
				shown, _ := said["shown"].(map[string]any)
				return shown["turn"] != nil && shown["reaction"] != nil && p.h.feishuLive.running(cmd.SessionID) != nil
			}, "the turn to be shown")
			before := p.mock.written()
			row, _ := p.lastReply()
			if err := stopReplyTurn(t.Context(), p.h, row.ThreadID, "msg_he_asked_elsewhere"); err != nil {
				t.Fatal(err)
			}
			if turns, err := p.h.store.LiveTurns(t.Context(), row.ThreadID); err != nil || len(turns) != 1 || turns[0].Item.StopAt != nil {
				t.Fatalf("stopped a turn that belongs to another message: %+v %v", turns, err)
			}
			end(p, id)
			p.notSent(cmd, before)
			if on := p.mock.countPathContains("/reactions/", http.MethodDelete); on == 0 {
				t.Fatal("the message still looks as if somebody was at it")
			}
		})
	}
}

// Whatever waited for the bot is closed, and every conversation told once, even
// if the page that switched it off is closed by then.
func TestWhatABotLeavesBehindIsWoundUpOnce(t *testing.T) {
	p := newProfilePage(t, nil)
	ctx, h := t.Context(), p.h
	id := p.create("支付答疑")
	p.scan(id)
	p.waits("支付答疑", feishu.BotConnected)
	saved, err := h.store.GetProfile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	of := feishuOwnerBinding(feishu.BotConfig(saved))
	for _, row := range []struct {
		key, scope string
		thread     domain.ThreadID
	}{{"one", of, "thd_a"}, {"two", of, "thd_a"}, {"nowhere yet", of, ""}, {"the main bot's", "", "thd_a"}} {
		raw, _ := json.Marshal(OutboxPayload{BotScope: row.scope, ChatID: "oc_dm", ReplyTo: "om_1"})
		if _, err = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", ChatID: "cht_a", ThreadID: row.thread, IdempotencyKey: row.key, PayloadJSON: string(raw)}); err != nil {
			t.Fatal(err)
		}
	}
	if err = h.store.SetProfileEnabled(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	news, done := h.bus.Subscribe()
	defer done()
	closed, cancel := context.WithCancel(ctx)
	cancel()
	for range 2 {
		if err = profilesChanged(closed, h); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := h.store.ListOutbox(ctx, "")
	if err != nil || len(rows) != 4 {
		t.Fatalf("%+v %v", rows, err)
	}
	for _, row := range rows {
		if want := map[bool]string{true: "pending", false: "canceled"}[row.IdempotencyKey == "the main bot's"]; row.Status != want {
			t.Errorf("%s is %s", row.IdempotencyKey, row.Status)
		}
	}
	for thread, want := range map[domain.ThreadID]int{"thd_a": 1, "": 0} {
		if said, err := h.store.ListMessages(ctx, thread, 50); err != nil || len(said) != want {
			t.Errorf("conversation %q was told %d times: %v", thread, len(said), err)
		}
	}
	for {
		select {
		case e := <-news:
			if e.Type == "thread.updated" {
				return
			}
		default:
			t.Fatal("whoever has the conversation open sees nothing of it")
		}
	}
}

func TestWithoutTheRecoveryKeyTheBotsSayWhy(t *testing.T) {
	p := newProfilePage(t, nil)
	id := p.create("支付答疑")
	p.scan(id)
	p.waits("支付答疑", feishu.BotConnected)
	p.h.StopFeishu(t.Context())
	cfg := p.h.GetFeishuConfig(t.Context())
	cfg.Mode, cfg.BaseURL = "http", p.mock.srv.URL
	if _, err := p.h.SaveFeishuConfigWithSecret(t.Context(), cfg, "", false); err != nil {
		t.Fatal(err)
	}
	vault := p.h.vault
	p.h.vault = nil
	defer func() { p.h.vault = vault }()
	if err := p.h.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	if b := p.list()["支付答疑"].Bot; b.State != feishu.BotFailed || !strings.Contains(b.Problem, "恢复密钥") {
		t.Fatalf("%+v", b)
	}
	if w := p.call("POST", "/"+id+"/bot", nil); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "恢复密钥") {
		t.Fatalf("scanned for a key it cannot keep: %d %s", w.Code, w.Body)
	}
	p.do("DELETE", "/"+id, nil, nil)
}

// Feishu hands each message to one of the connections of an application, so two
// of them would each miss half.
func TestTheMainBotAndAProfileNeverHaveOneApplication(t *testing.T) {
	p := newProfilePage(t, nil)
	ctx, h := t.Context(), p.h
	p.create("还没有机器人的")
	app := p.scan(p.create("支付答疑"))
	p.waits("支付答疑", feishu.BotConnected)
	main := h.GetFeishuConfig(ctx)
	taken := main
	taken.AppID = app
	if w := webCall(t, h, "PUT", "/api/v1/channels/feishu/config", taken, nil); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "「支付答疑」") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if now := h.GetFeishuConfig(ctx).AppID; now != main.AppID {
		t.Fatalf("the main bot is %s now", now)
	}
	none := main
	none.AppID, none.Enabled = "", false
	if w := webCall(t, h, "PUT", "/api/v1/channels/feishu/config", none, nil); w.Code != http.StatusOK {
		t.Fatalf("no application at all is taken for the bot of a profile without one: %d %s", w.Code, w.Body)
	}
	// Set up like that by an earlier version, or by hand.
	raw, _ := json.Marshal(taken)
	if err := h.store.SetSystemState(ctx, feishu.ConfigKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := h.StartFeishu(ctx); err != nil {
		t.Fatal(err)
	}
	if b := p.list()["支付答疑"].Bot; b.State != feishu.BotFailed || !strings.Contains(b.Problem, "渠道") {
		t.Fatalf("%+v", b)
	}
	taken.DisplayName = "别的事还能改"
	if w := webCall(t, h, "PUT", "/api/v1/channels/feishu/config", taken, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// Starting what runs already must not leave answers lying.
func TestASecondStartStillSendsWhatIsWaiting(t *testing.T) {
	p := newProfilePage(t, nil)
	if err := p.h.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	reply, _ := json.Marshal(OutboxPayload{ChatID: "oc_dm", ReplyTo: "om_1", ChatType: "p2p", Text: "三个工作日"})
	if _, err := p.h.store.CreateOutbox(t.Context(), domain.OutboxEntry{Channel: "feishu", IdempotencyKey: "waiting", PayloadJSON: string(reply)}); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 5*time.Second, func() bool { row, _ := p.lastReply(); return row.Status == "sent" }, "the waiting answer")
}
