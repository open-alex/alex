package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

type told struct {
	Text   string
	At     time.Time
	Failed bool
}

// page reads what the item says under "waiting for you" in the browser.
func (r *awayRig) page(title string) told {
	r.Helper()
	w := r.web("GET", "/api/v1/progress", nil)
	var p struct {
		Owner []struct {
			Title  string
			Notice told
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); w.Code != http.StatusOK || err != nil {
		r.Fatalf("progress: %d %s", w.Code, w.Body.String())
	}
	for _, it := range p.Owner {
		if it.Title == title {
			return it.Notice
		}
	}
	r.Fatalf("%q does not wait for the owner: %s", title, w.Body.String())
	return told{}
}

func (r *awayRig) sees(title, text string, failed bool) {
	r.Helper()
	got := r.page(title)
	if got.Text != text || got.Failed != failed {
		r.Fatalf("%q says %+v, want %q", title, got, text)
	}
	if arrived := text == "已发到飞书"; arrived == got.At.IsZero() || arrived && time.Since(got.At).Abs() > time.Minute {
		r.Fatalf("%q was sent at %v", title, got.At)
	}
}

// settings changes the Feishu settings the way the Channels page does.
func (r *awayRig) settings(change map[string]any) map[string]any {
	r.Helper()
	const path = "/api/v1/channels/feishu/config"
	cfg := map[string]any{}
	if err := json.Unmarshal(r.web("GET", path, nil).Body.Bytes(), &cfg); err != nil {
		r.Fatal(err)
	}
	for k, v := range change {
		if cfg[k] = v; v == nil {
			delete(cfg, k)
		}
	}
	if w := r.web("PUT", path, cfg); w.Code != http.StatusOK {
		r.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	saved := map[string]any{}
	if err := json.Unmarshal(r.web("GET", path, nil).Body.Bytes(), &saved); err != nil {
		r.Fatal(err)
	}
	return saved
}

func (r *awayRig) refuse(on bool) {
	r.mock.mu.Lock()
	defer r.mock.mu.Unlock()
	r.mock.createFail = on
}

func TestFeishuPageSaysWhetherTheCardArrived(t *testing.T) {
	r := started(t)
	r.ask(r.say("", "把发布分支推上去"), "apr_shown", "git push origin main")
	r.wait(20 * time.Second)
	r.sees("把发布分支推上去", "", false)
	r.wait(30 * time.Second)
	r.want(1)
	r.sees("把发布分支推上去", "已发到飞书", false)

	// This one shows in the Feishu conversation it was asked in.
	r.ask(r.dm("om_cache", "/new 清理缓存"), "apr_cache", "rm -rf build")
	waitForCondition(t, 3*time.Second, func() bool { return len(r.rows()) == 2 }, "the request is shown in the conversation")
	r.sees("清理缓存", "已发到飞书", false)
	r.want(1)

	r.online(false)
	r.fail(r.say("", "整理这周的账单"), domain.ErrQuotaExhaust, "usage limit reached")
	r.wait(50 * time.Second)
	r.sees("整理这周的账单", "没送到：飞书没连上", true)
	r.restart()
	r.sees("整理这周的账单", "没送到：飞书没连上", true)

	r.refuse(true)
	r.online(true)
	r.wait(10 * time.Second)
	r.sees("整理这周的账单", "没送到：飞书返回「bot has no availability to this user」（230013）", true)
	if row := r.rows()[2]; row.Status != "pending" || strings.Contains(row.PayloadJSON, `"text"`) {
		t.Fatalf("an older Hub would post this row: %+v", row)
	}
	r.refuse(false)
	r.wait(noticeMaxRetry)
	r.sees("整理这周的账单", "已发到飞书", false)
	r.sees("把发布分支推上去", "已发到飞书", false)

	r.fail(r.say("", "核对报表"), domain.ErrAPI5xx, "503")
	r.wait(50 * time.Second)
	r.sees("核对报表", "已发到飞书", false)
}

// Feishu has refused for a while, so the next attempt is minutes away when something new comes up.
func TestFeishuPageSaysItBetweenAttempts(t *testing.T) {
	r := started(t)
	r.refuse(true)
	r.ask(r.say("", "把发布分支推上去"), "apr_first", "git push origin main")
	for range 6 {
		r.wait(time.Minute)
	}
	tries := len(r.cards())
	r.ask(r.say("", "清理缓存"), "apr_second", "rm -rf build")
	r.wait(50 * time.Second)
	if len(r.cards()) != tries {
		t.Fatal("setup: it was tried right away")
	}
	r.sees("清理缓存", "没送到：飞书返回「bot has no availability to this user」（230013）", true)
}

// The turn ends while the card is still held back. From then on nothing more is tried.
func TestFeishuPageDropsAnOldSendingError(t *testing.T) {
	r := started(t)
	r.refuse(true)
	res := r.say("", "把发布分支推上去")
	r.ask(res, "apr_ended", "git push origin main")
	r.wait(time.Minute)
	if got := r.page("把发布分支推上去"); !got.Failed {
		t.Fatalf("setup: %+v", got)
	}
	r.finish(res)
	tries := len(r.cards())
	r.wait(time.Minute)
	if body := r.web("GET", "/api/v1/progress", nil).Body.String(); len(r.cards()) != tries || !strings.Contains(body, `"owner":[]`) {
		t.Fatalf("%d tries, then %d: %s", tries, len(r.cards()), body)
	}
}

func TestFeishuPageSaysFeishuIsOutOfReach(t *testing.T) {
	r := started(t)
	r.mock.srv.Close()
	r.ask(r.say("", "把发布分支推上去"), "apr_dark", "git push origin main")
	r.wait(50 * time.Second)
	r.sees("把发布分支推上去", "没送到：飞书没连上", true)

	stuck := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGatewayTimeout) }))
	t.Cleanup(stuck.Close)
	r.h.feishuMgr.activeClient = NewOpenLarkFeishuClientWithBaseURL("feishu", "cli_stuck", "sec_stuck", stuck.URL)
	r.wait(noticeMaxRetry)
	r.sees("把发布分支推上去", "没送到：飞书没连上", true)

	// The network is back, but the secret was changed on Feishu's side.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":10014,"msg":"app secret invalid"}`))
	}))
	t.Cleanup(srv.Close)
	r.h.feishuMgr.activeClient = NewOpenLarkFeishuClientWithBaseURL("feishu", "cli_stale", "sec_stale", srv.URL)
	r.wait(noticeMaxRetry)
	r.sees("把发布分支推上去", "没送到：飞书返回「app secret invalid」（10014）", true)
}

func TestFeishuPageSaysWhatIsNotSetUp(t *testing.T) {
	r := started(t)
	r.ask(r.say("", "把发布分支推上去"), "apr_setup", "git push origin main")
	r.settings(map[string]any{"owner_open_id": ""})
	r.wait(time.Minute)
	r.sees("把发布分支推上去", "没送到：没绑定你的飞书账号", true)
	r.settings(map[string]any{"mode": "http", "base_url": "http://127.0.0.1:1"})
	r.sees("把发布分支推上去", "没送到：这种接入方式发不了私聊", true)

	// Someone who does not use Feishu is not bothered with it.
	if w := r.web("DELETE", "/api/v1/channels/feishu/config", nil); w.Code != http.StatusOK {
		t.Fatalf("unbind: %d %s", w.Code, w.Body.String())
	}
	r.wait(time.Minute)
	r.sees("把发布分支推上去", "", false)
	r.want(0)
}

// Not everything that waits is worth a card. The page must not call that a failure.
func TestFeishuPageSaysWhyThereIsNoCard(t *testing.T) {
	r := started(t)
	res := r.say("", "看看要不要合并")
	args, _ := json.Marshal(map[string]string{"kind": "plan_confirm", "summary": "要不要现在合并"})
	r.h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: res.SessionID, NodeID: "nod_test", ToolName: "alex_approval_request", Arguments: args})
	r.finish(res)
	var made struct{ Mission struct{ ID domain.MissionID } }
	if w := r.web("POST", "/api/v1/missions", map[string]any{"title": "写季度总结", "goal": "写季度总结"}); json.Unmarshal(w.Body.Bytes(), &made) != nil || made.Mission.ID == "" {
		t.Fatalf("mission: %d %s", w.Code, w.Body.String())
	}
	if _, err := r.h.store.ChangeControl(t.Context(), made.Mission.ID, store.ControlChange{Now: r.now(), State: store.MissionControl{Revision: 1, Phase: "working", Asked: true, Since: r.now()}}); err != nil {
		t.Fatal(err)
	}

	shown := r.dm("om_quota", "/new 整理这周的账单")
	r.fail(shown, domain.ErrQuotaExhaust, "usage limit reached")
	waitForCondition(t, 3*time.Second, func() bool {
		for _, o := range must(r.h.store.ListOutbox(t.Context(), "sent")) {
			if o.IdempotencyKey == "feishu-reply-om_quota" {
				return true
			}
		}
		return false
	}, "the conversation shows the failure")

	again := r.say("", "备份照片")
	r.fail(again, domain.ErrQuotaExhaust, "usage limit reached")
	r.wait(time.Minute)
	r.want(1)
	r.fail(r.say(again.ThreadID, "备份照片"), domain.ErrQuotaExhaust, "usage limit reached")
	r.wait(time.Minute)
	r.want(1)

	r.wait(time.Minute)
	r.sees("看看要不要合并", "只在网页提醒", false)
	r.sees("写季度总结", "只在网页提醒", false)
	r.sees("整理这周的账单", "飞书原对话里已经说过", false)
	r.sees("备份照片", "同一件事，没有再发飞书", false)
}

func TestFeishuSwitchTurnsPrivateCardsOff(t *testing.T) {
	r := started(t)
	r.online(false)
	r.ask(r.say("", "关之前就在等"), "apr_before", "git push origin main")
	r.wait(time.Minute)
	if len(r.rows()) != 1 {
		t.Fatalf("rows %+v", r.rows())
	}
	if saved := r.settings(map[string]any{"private_notices": false}); saved["private_notices"] != false {
		t.Fatalf("the switch did not stay off: %v", saved)
	}
	r.online(true)
	r.ask(r.say("", "关之后才来"), "apr_after", "rm -rf build")
	r.fail(r.say("", "关着的时候停下"), domain.ErrAPI5xx, "503")
	r.wait(2 * time.Minute)
	r.want(0)
	if len(r.rows()) != 1 {
		t.Fatalf("new rows while off: %+v", r.rows())
	}
	r.sees("关之前就在等", "", false)
	r.sees("关之后才来", "", false)

	// A page from before the switch, or a script, saves without knowing about it.
	if saved := r.settings(map[string]any{"private_notices": nil, "context_window": 12}); saved["private_notices"] != false {
		t.Fatalf("saving something else turned it back on: %v", saved)
	}
	r.restart()
	r.wait(2 * time.Minute)
	r.want(0)

	r.settings(map[string]any{"private_notices": true})
	r.wait(10 * time.Second)
	r.want(1, "2 件事", "git push origin main", "rm -rf build")
	if strings.Contains(r.cards()[0], "关着的时候停下") {
		t.Fatalf("an old failure came up: %s", r.cards()[0])
	}
	r.sees("关之后才来", "已发到飞书", false)
}

// Switching it on later must not bring up a step that went void long ago.
func TestFeishuSwitchedOffKeepsNoVoidSteps(t *testing.T) {
	r := started(t)
	r.settings(map[string]any{"private_notices": false})
	r.ask(r.say("", "把发布分支推上去"), "apr_off", "git push origin main")
	r.h.nodes.detachConn("nod_test", r.h.nodes.conn("nod_test"))
	r.web("POST", "/api/v1/approvals/apr_off/resolve", map[string]any{"approved": true})
	r.forward(13 * time.Hour)
	r.h.expireApprovals(t.Context())
	if a, err := r.h.lookupApproval(t.Context(), "apr_off"); err != nil || a.Status != domain.ApprovalExpired {
		t.Fatalf("setup: %+v %v", a, err)
	}
	r.settings(map[string]any{"private_notices": true})
	r.wait(time.Minute)
	r.want(0)
}
