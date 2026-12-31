package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// inSettings picks the tier in the settings, as the page does it.
func inSettings(t *testing.T, h *Hub, tier string) {
	t.Helper()
	if w := webCall(t, h, "PATCH", "/api/v1/config", map[string]any{"default_permission": tier, "confirmed": true}, nil); w.Code != 200 {
		t.Fatalf("%s: %d %s", tier, w.Code, w.Body)
	}
}

func shownTier(t *testing.T, h *Hub, tid domain.ThreadID) (tier string, actual *actualTier) {
	t.Helper()
	var v struct {
		Tier   string      `json:"permission_mode"`
		Actual *actualTier `json:"permission_actual"`
	}
	if w := webCall(t, h, "GET", "/api/v1/threads/"+string(tid), nil, nil); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return v.Tier, v.Actual
}

func TestSettingsHoldThreeTiers(t *testing.T) {
	h := newTestHub(t)
	save := func(body map[string]any) (int, string) {
		t.Helper()
		w := webCall(t, h, "PATCH", "/api/v1/config", body, nil)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	kept := func(want string, means domain.PermissionMode) {
		t.Helper()
		if got := h.GetRuntimeConfig(t.Context()).DefaultPermission; got != want || h.defaultTier(t.Context()) != means {
			t.Fatalf("kept %q which means %q, want %q and %q", got, h.defaultTier(t.Context()), want, means)
		}
	}
	kept("", domain.PermBypass) // never chosen
	for _, path := range []string{"/api/v1/config", "/api/v1/status"} {
		if got := webCall(t, h, "GET", path, nil, nil); got.Code != 200 || !strings.Contains(got.Body.String(), `"default_permission":"bypass"`) {
			t.Fatalf("%s: %d %s", path, got.Code, got.Body)
		}
	}
	// Older pages echo all the fields they read even when changing only the language.
	if code, body := save(map[string]any{"language": "en", "default_permission": "bypass"}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	kept("", domain.PermBypass)
	save(map[string]any{"language": "", "default_permission": "auto"})
	kept("auto", domain.PermAuto)
	if code, body := save(map[string]any{"default_permission": "bypass"}); code != http.StatusConflict || !strings.Contains(body, "先确认") {
		t.Fatalf("%d %s", code, body)
	}
	kept("auto", domain.PermAuto)
	if code, body := save(map[string]any{"default_permission": "full_access", "confirmed": true}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	kept("bypass", domain.PermBypass)
	// The language page sends everything back that it has read.
	if code, body := save(map[string]any{"default_permission": "bypass", "language": "en"}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	save(map[string]any{"language": ""})
	kept("bypass", domain.PermBypass)
	save(map[string]any{"default_permission": "default"})
	kept("default", domain.PermDefault)
	// Leaving it out, as an older page does, is not a choice either.
	save(map[string]any{"default_node": "mac"})
	kept("default", domain.PermDefault)
	for _, no := range []string{"plan", "read-only", "acceptEverything", "自动"} {
		if code, body := save(map[string]any{"default_permission": no, "confirmed": true}); code != 400 || !strings.Contains(body, "只能选") {
			t.Fatalf("%s: %d %s", no, code, body)
		}
	}
	kept("default", domain.PermDefault)
	save(map[string]any{"default_permission": "auto"})
	kept("auto", domain.PermAuto)

	// What an earlier Alex may have written.
	for old, want := range map[string]domain.PermissionMode{"default": domain.PermDefault, "accept_edits": domain.PermAuto, "bypass": domain.PermBypass, "plan": domain.PermDefault, "whatever": domain.PermDefault} {
		if err := h.store.SetSystemState(t.Context(), runtimeConfigKey, `{"default_permission":"`+old+`"}`); err != nil {
			t.Fatal(err)
		}
		if got := h.defaultTier(t.Context()); got != want {
			t.Errorf("%s means %s, want %s", old, got, want)
		}
	}
}

// A program can run commands in its own turn, also "alex" and requests to the Hub.
// It must not get itself more room that way.
func TestOnlyThePageGivesMoreRoom(t *testing.T) {
	outside := map[string]func(*http.Request){
		"command line": func(r *http.Request) {
			r.Header.Del("X-Alex-Web")
			r.Header.Del("Origin")
			r.Header.Del("Sec-Fetch-Site")
		},
		"says it is the page": func(r *http.Request) { r.Header.Del("Origin") },
	}
	for name, via := range outside {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			settings := func(body map[string]any) *httptest.ResponseRecorder {
				return webCall(t, h, "PATCH", "/api/v1/config", body, via)
			}
			for _, tier := range []string{"bypass", "auto", "default"} { // nobody has chosen one yet
				if w := settings(map[string]any{"default_permission": tier, "confirmed": true}); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "请在网页的设置里改") {
					t.Fatalf("%s: %d %s", tier, w.Code, w.Body)
				}
			}
			inSettings(t, h, "default")
			if w := settings(map[string]any{"default_permission": "auto"}); w.Code != http.StatusForbidden {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			// The command line sends back all it has read when it changes something else.
			if w := webCall(t, h, "PATCH", "/api/v1/config", map[string]any{"default_permission": "default", "default_effort": "high"}, everybody["alex 命令"]); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if got := h.GetRuntimeConfig(t.Context()); got.DefaultPermission != "default" || got.DefaultEffort != "high" {
				t.Fatalf("%+v", got)
			}

			send := func(body map[string]any) *httptest.ResponseRecorder {
				body["prompt"], body["harness"] = "把旧的都删了", "cc"
				return webCall(t, h, "POST", "/api/v1/chat/send", body, via)
			}
			res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			mac.done(mac.dispatched(1))
			for _, body := range []map[string]any{{"permission_mode": "bypass"}, {"permission_mode": "auto"}, {"permission_mode": "bypass", "thread_id": res.ThreadID}} {
				if w := send(body); w.Code == 200 || !strings.Contains(w.Body.String(), "只能在网页上") {
					t.Fatalf("%v: %d %s", body, w.Code, w.Body)
				}
			}
			mac.noMore(1)
			if n := threadCount(t, h); n != 1 {
				t.Fatalf("%d conversations", n)
			}
			// Less room is fine, and does not turn the conversation.
			if w := send(map[string]any{"permission_mode": "plan", "thread_id": res.ThreadID}); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if cmd := mac.dispatched(2); cmd.PermissionMode != domain.PermPlan {
				t.Fatal(cmd.PermissionMode)
			}
			if tier, _ := shownTier(t, h, res.ThreadID); tier != "default" {
				t.Fatalf("the conversation is now in %s", tier)
			}
		})
	}
}

// Wherever the owner speaks, a new conversation works in the tier from the
// settings, and a schedule he set up as well.
func TestEveryEntranceFollowsTheSettings(t *testing.T) {
	entrances := map[string]func(t *testing.T, h *Hub){
		"web": func(t *testing.T, h *Hub) {
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaLocal)
		},
		"home": func(t *testing.T, h *Hub) { atHome(t, h, "整理值班手册", nil) },
		"domain": func(t *testing.T, h *Hub) {
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaDomain)
		},
		"feishu": func(t *testing.T, h *Hub) {
			if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_1", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "整理值班手册", ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}); err != nil {
				t.Fatal(err)
			}
		},
		"command line": func(t *testing.T, h *Hub) {
			if w := webCall(t, h, "POST", "/api/v1/chat/send", SendRequest{Channel: "cli", ExternalChatID: "main", Prompt: "整理值班手册"}, func(r *http.Request) { r.Header.Del("X-Alex-Web") }); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		},
		"schedule": func(t *testing.T, h *Hub) {
			comesDue(t, h, newTask(t, h, nil))
		},
	}
	for name, say := range entrances {
		for _, tier := range []string{"", "default", "auto", "bypass"} {
			t.Run(name+" "+tier, func(t *testing.T) {
				h, mac := ownerDesk(t)
				if tier != "" {
					inSettings(t, h, tier)
				}
				say(t, h)
				want := domain.PermissionMode(tier)
				if tier == "" {
					want = domain.PermBypass
					if name == "command line" {
						want = domain.PermAuto
					}
				}
				if cmd := mac.dispatched(1); cmd.PermissionMode != want {
					t.Fatalf("works in %q, want %q", cmd.PermissionMode, want)
				}
			})
		}
	}
}

// A verified private message still starts in the default project. Its tier is
// kept independently of later settings, including across a restart.
func TestOwnerDefaultInTheHostedProject(t *testing.T) {
	h, mac := ownerDesk(t)
	hostedAt(t, h, mac.id)
	res := tellFeishu(t, h, "om_screen", "查看登录页截图")
	first := mac.dispatched(1)
	if first.By != protocol.ByOwner || first.PermissionMode != domain.PermBypass || first.CWD != hostedRepo || first.ObserveRepo != hostedRepo {
		t.Fatalf("private message: %q in %q at %q, observing %q", first.By, first.PermissionMode, first.CWD, first.ObserveRepo)
	}
	mac.done(first)
	settled(t, h, res.ThreadID)
	inSettings(t, h, "auto")
	h = rebootHub(t, h, mac)
	wantTier(t, h, res.ThreadID, "bypass")
	if h.defaultTier(t.Context()) != domain.PermAuto {
		t.Fatal("lost the owner's explicit auto setting")
	}
	tell(t, h, res.ThreadID, "再核对一遍", nil)
	wantTurn(t, mac.dispatched(2), "再核对一遍", domain.PermBypass)
}

// A command may change the model. Neither that nor naming an existing
// full-access conversation lets it claim the owner's implicit tier.
func TestImplicitFullAccessIsOnlyForTheOwner(t *testing.T) {
	h, mac := ownerDesk(t)
	patch := map[string]any{"default_model": "new-model"}
	if w := webCall(t, h, "PATCH", "/api/v1/config", patch, everybody["alex 命令"]); w.Code != http.StatusOK || h.GetRuntimeConfig(t.Context()).DefaultPermission != "" {
		t.Fatalf("unrelated update chose a tier: %d %s", w.Code, w.Body)
	}
	if got := h.GetRuntimeConfig(t.Context()).DefaultModel; got != "new-model" {
		t.Fatalf("model change was lost: %q", got)
	}
	patch["default_permission"] = "bypass"
	if w := webCall(t, h, "PATCH", "/api/v1/config", patch, everybody["alex 命令"]); w.Code != http.StatusForbidden || h.GetRuntimeConfig(t.Context()).DefaultPermission != "" {
		t.Fatalf("command changed the owner's tier: %d %s", w.Code, w.Body)
	}
	res := chat(t, h, "核实账单", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	wantTurn(t, first, "核实账单", domain.PermBypass)
	mac.done(first)
	settled(t, h, res.ThreadID)
	for _, id := range []domain.ThreadID{"", res.ThreadID} {
		body := map[string]any{"thread_id": id, "prompt": "另一项", "permission_mode": "full_access"}
		if got := webCall(t, h, "POST", "/api/v1/chat/send", body, notThePage); got.Code == http.StatusOK || !strings.Contains(got.Body.String(), "只能在网页上") {
			t.Fatalf("program got more: %d %s", got.Code, got.Body)
		}
	}
	tier := turnTier(t.Context(), h, taskSays(domain.Trigger{State: domain.TriggerState{Unproved: true}}, &store.Firing{}), h.now())
	if tier != domain.PermAuto {
		t.Fatalf("unsigned schedule got %s", tier)
	}
	got := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": res.ThreadID, "prompt": "再看一遍"}, notThePage)
	if got.Code != http.StatusOK {
		t.Fatalf("%d %s", got.Code, got.Body)
	}
	second := mac.dispatched(2)
	if second.By != "" || second.PermissionMode != domain.PermAuto {
		t.Fatalf("program continued as %q under %q", second.By, second.PermissionMode)
	}
	wantTier(t, h, res.ThreadID, "bypass")
}

// A conversation keeps its tier when the settings change, when it goes on in a
// new session and when another program takes over. Only the owner changes it.
func TestConversationKeepsItsTier(t *testing.T) {
	h, mac := ownerDesk(t)
	inSettings(t, h, "auto")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.done(mac.dispatched(1))
	inSettings(t, h, "bypass")
	tell(t, h, res.ThreadID, "再加一节交接", nil)
	second := mac.dispatched(2)
	if second.PermissionMode != domain.PermAuto {
		t.Fatalf("the settings changed a conversation that was there before: %s", second.PermissionMode)
	}
	mac.done(second)

	tell(t, h, res.ThreadID, "先别自己动手", map[string]any{"permission_mode": "default"})
	third := mac.dispatched(3)
	if tier, _ := shownTier(t, h, res.ThreadID); third.PermissionMode != domain.PermDefault || tier != "default" {
		t.Fatalf("%s, shown as %s", third.PermissionMode, tier)
	}
	mac.done(third)
	tell(t, h, res.ThreadID, "换个会话接着做", map[string]any{"force_new_session": true})
	if next := mac.dispatched(4); next.PermissionMode != domain.PermDefault || next.SessionID == third.SessionID {
		t.Fatalf("%+v", next)
	}
	// What is new follows the settings.
	other := chat(t, h, "起草发布说明", map[string]string{"harness": "cc"})
	if cmd := mac.dispatched(5); cmd.PermissionMode != domain.PermBypass {
		t.Fatal(cmd.PermissionMode)
	}
	if tier, _ := shownTier(t, h, other.ThreadID); tier != "bypass" {
		t.Fatal(tier)
	}
}

// What the settings say later is for new conversations, also in the middle of a turn.
func TestTheProgramThatTakesOverKeepsTheTier(t *testing.T) {
	for _, tier := range []string{"default", "auto"} {
		t.Run(tier, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac", runs(domain.HarnessCodex, domain.HarnessCC))
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "codex"}}, "is_default": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			inSettings(t, h, tier)
			res := chat(t, h, "整理值班手册", map[string]string{"harness": "", "tier": "workhorse"})
			first := mac.dispatched(1)
			inSettings(t, h, "bypass")
			mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			if took := mac.dispatched(2); took.Harness != domain.HarnessCodex || string(took.PermissionMode) != tier {
				t.Fatalf("%s in %s", took.Harness, took.PermissionMode)
			}
			if shown, _ := shownTier(t, h, res.ThreadID); shown != tier {
				t.Fatalf("shown as %s", shown)
			}
		})
	}
}

// Until a device is updated its Alex takes auto for ask. With Codex that lets it
// write in its directory without a word, which is less than auto and more than
// ask. So what the owner did not change goes through, and ask is turned down
// before there is a conversation.
func TestAnOldDeviceTakesAutoAndNotAskForCodex(t *testing.T) {
	desk := func(t *testing.T, harness domain.HarnessKind) (*Hub, *stopDevice, *mockFeishuOpenAPI) {
		mock := newMockFeishuOpenAPI(t)
		h, _ := setupFeishuLiveHub(t, mock, true)
		t.Cleanup(func() { h.StopFeishu(context.Background()) })
		h.nodes.DisconnectNode("nod_test")
		mac := newStopDevice(t, h, "mac", runs(harness), func(d *stopDevice, _ *domain.Node) { d.old = true })
		if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": string(harness)}}, "is_default": true}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return h, mac, mock
	}
	tier := map[string]string{"harness": "", "tier": "workhorse"}
	for harness, want := range map[domain.HarnessKind]struct{ mode, note string }{
		domain.HarnessCC:    {"default", "现在按「询问」执行"},
		domain.HarnessCodex: {"auto", "还不会让 Codex 自己检查有风险的步骤。它在当前目录里照样直接动手"},
		domain.HarnessAgy:   {"auto", "它改文件、跑命令照样直接做"},
		domain.HarnessPi:    {},
	} {
		t.Run(string(harness), func(t *testing.T) {
			h, mac, _ := desk(t, harness)
			inSettings(t, h, "auto")
			res := chat(t, h, "整理值班手册", tier)
			cmd := mac.dispatched(1)
			if cmd.PermissionMode != domain.PermAuto {
				t.Fatalf("sent out in %s", cmd.PermissionMode)
			}
			mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "native"})
			shown, actual := shownTier(t, h, res.ThreadID)
			switch {
			case shown != "auto":
				t.Fatalf("the conversation is in %s", shown)
			case want.note == "" && actual != nil:
				t.Fatalf("%+v", actual)
			case want.note != "" && (actual == nil || string(actual.Mode) != want.mode || !strings.Contains(actual.Note, want.note) || !strings.Contains(actual.Note, "到设备页更新它")):
				t.Fatalf("%+v", actual)
			}
		})
	}
	t.Run("ask in the settings", func(t *testing.T) {
		h, mac, mock := desk(t, domain.HarnessCodex)
		inSettings(t, h, "default")
		for _, path := range []string{"/api/v1/chat/send", "/api/v1/intake/send"} {
			w := webCall(t, h, "POST", path, map[string]string{"prompt": "整理值班手册", "tier": "workhorse"}, viaLocal)
			if w.Code == 200 || !strings.Contains(w.Body.String(), "先更新这台设备，或者在网页上换一档权限再发") {
				t.Errorf("%s: %d %s", path, w.Code, w.Body)
			}
		}
		tellFeishu(t, h, "om_1", "整理值班手册")
		waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_1"), "先更新这台设备") }, "Feishu to say why")
		mac.noMore(0)
		if n := threadCount(t, h); n != 0 {
			t.Errorf("%d conversations nobody works on", n)
		}
		// What it is told to do works.
		inSettings(t, h, "auto")
		chat(t, h, "整理值班手册", tier)
		if cmd := mac.dispatched(1); cmd.PermissionMode != domain.PermAuto {
			t.Fatal(cmd.PermissionMode)
		}
	})
}

// Conversations from before keep what they had. Read-only ones stay so until
// the owner picks a tier.
func TestOldConversationsKeepWhatTheyHad(t *testing.T) {
	for had, want := range map[string]domain.PermissionMode{"default": domain.PermDefault, "accept_edits": domain.PermAuto, "bypass": domain.PermBypass, "plan": domain.PermPlan} {
		t.Run(had, func(t *testing.T) {
			h, mac := ownerDesk(t)
			inSettings(t, h, "bypass")
			res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			mac.done(mac.dispatched(1))
			if _, err := h.store.Writer().ExecContext(t.Context(), "DELETE FROM system_state WHERE key=?", tierKey(res.ThreadID)); err != nil {
				t.Fatal(err)
			}
			if _, err := h.store.Writer().ExecContext(t.Context(), "UPDATE sessions SET permission_mode=? WHERE thread_id=?", had, res.ThreadID); err != nil {
				t.Fatal(err)
			}
			if tier, _ := shownTier(t, h, res.ThreadID); tier != string(want) {
				t.Errorf("shown as %s", tier)
			}
			tell(t, h, res.ThreadID, "再加一节交接", nil)
			if cmd := mac.dispatched(2); cmd.PermissionMode != want || cmd.ResumeRef == "" {
				t.Fatalf("goes on in %s, resuming %q", cmd.PermissionMode, cmd.ResumeRef)
			}
		})
	}
}

// Full access is for the owner's own work. Groups and everything Alex only
// reads for stay as they are, whatever the settings say.
func TestFullAccessStopsWhereReadingIsAllThereIs(t *testing.T) {
	t.Run("groups", func(t *testing.T) {
		h, mac := ownerDesk(t)
		inSettings(t, h, "bypass")
		mac.answersOthers(repeats)
		ask, q := inGroup(t, h, "ou_colleague", "把旧的都删了")
		if q.Turn.PermissionMode != domain.PermPlan || mac.count(protocol.MethodDispatchCommand) != 0 {
			t.Fatalf("a group works in %s", q.Turn.PermissionMode)
		}
		if tier, _ := shownTier(t, h, ask.ThreadID); tier != "plan" {
			t.Errorf("shown as %s", tier)
		}
		if kept, _ := keptTier(t.Context(), h, ask.ThreadID); kept != "" {
			t.Errorf("a group keeps %s", kept)
		}
	})
	t.Run("missions", func(t *testing.T) {
		h := newTestHub(t)
		inSettings(t, h, "bypass")
		m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: "核对", AgentID: "a"}, "修复", nil, []string{"通过"}, "owner")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.store.StartAdvance(t.Context(), m.ID, store.MissionMailboxItem{RequestID: "x", Advance: &store.MissionAdvance{Revision: 1, Phase: "review", Remaining: 2, State: "queued"}}); err != nil {
			t.Fatal(err)
		}
		var got SendRequest
		h.missionDispatchFn = func(ctx context.Context, req SendRequest) (SendResult, error) {
			got = req
			return SendResult{ThreadID: "th", SessionID: "ses"}, h.store.BindMissionRun(ctx, m.ID, req.missionItemID, "th", "ses", "node", "in")
		}
		// It plans first, reading only, and then does the work.
		for _, want := range []domain.PermissionMode{domain.PermPlan, domain.PermBypass} {
			item, _, err := h.DispatchNextMissionItem(t.Context(), m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.PermissionMode != want {
				t.Errorf("runs in %q, want %q", got.PermissionMode, want)
			}
			msg, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: "th", SessionID: "ses", SenderType: "assistant", Content: `{"action":"work","task":"核对输出","check":"预期值相同"}`})
			if err != nil {
				t.Fatal(err)
			}
			if err = h.store.LinkMissionReply(t.Context(), m.ID, item.ID, "ses", msg.ID, msg.Content); err != nil {
				t.Fatal(err)
			}
			if _, _, err = h.store.SettleMissionRun(t.Context(), m.ID, item.ID, "done", "", 3); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("a mission's own conversation", func(t *testing.T) {
		h := newTestHub(t)
		inSettings(t, h, "bypass")
		mac := newStopDevice(t, h, "mac")
		ag, _, err := h.EnsureDefaults(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: "核对", AgentID: ag.ID}, "修复", nil, []string{"通过"}, "owner")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.store.StartAdvance(t.Context(), m.ID, store.MissionMailboxItem{RequestID: "x", Harness: "cc", Advance: &store.MissionAdvance{Revision: 1, Phase: "review", Remaining: 2, State: "queued"}}); err != nil {
			t.Fatal(err)
		}
		// What it only read for is over. The work goes by the settings, and that is
		// what the conversation shows.
		for n, want := range []domain.PermissionMode{domain.PermPlan, domain.PermBypass} {
			h.drainPendingMissions(t.Context())
			cmd := mac.dispatched(n + 1)
			if cmd.PermissionMode != want {
				t.Fatalf("turn %d runs in %q, want %q", n+1, cmd.PermissionMode, want)
			}
			if tier, _ := shownTier(t, h, cmd.ThreadID); tier != string(want) {
				t.Errorf("turn %d is shown as %s", n+1, tier)
			}
			mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "native", "permission_mode": string(want)}))
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": `{"action":"work","task":"核对输出","check":"预期值相同"}`}))
			mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
			waitForCondition(t, 5*time.Second, func() bool {
				box, err := h.store.ListMissionMailbox(t.Context(), m.ID)
				return err == nil && box[n].Status == "done"
			}, "the turn to be settled")
		}
	})
	for name, kept := range map[string]string{"waits that only answer": "bypass", "waits that only answer, begun before tiers were kept": ""} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			inSettings(t, h, "bypass")
			id := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "盯着构建，两分钟后告诉我跑完没有"}, viaLocal).ThreadID
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "goal", "goal": "构建通过"}) // more than a reminder, so it is not over once that is said
			finishReply(t, h, cmd)
			th := mustThread(t, h, id)
			if w := webCall(t, h, "POST", "/api/v1/missions/"+string(th.MissionID)+"/wait", map[string]any{"kind": "time", "at": h.now().Add(2 * time.Minute), "thread_id": th.ID, "instruction": "看构建跑完没有", "answer_only": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if err := h.store.SetSystemState(t.Context(), tierKey(th.ID), kept); err != nil {
				t.Fatal(err)
			}
			setTestNow(h, h.now().Add(3*60e9))
			h.tickControls(t.Context())
			wake := nextDispatch(t, cmds)
			if wake.PermissionMode != domain.PermPlan {
				t.Fatalf("looks in %s", wake.PermissionMode)
			}
			// Alex reading something by itself does not turn the conversation, nor does
			// it hold back what the owner says about it next.
			wantTier(t, h, th.ID, "bypass")
			finishReply(t, h, wake)
			if w := webCall(t, h, "POST", "/api/v1/missions/"+string(th.MissionID)+"/instruct", map[string]any{"thread_id": th.ID, "instruction": "那就把旧的都删了"}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if cmd := nextDispatch(t, cmds); cmd.PermissionMode != domain.PermBypass {
				t.Errorf("%q runs in %s", cmd.UserPrompt, cmd.PermissionMode)
			}
			wantTier(t, h, th.ID, "bypass")
		})
	}
}

// One conversation cannot get done through another what it may not do itself.
func TestAnotherConversationLendsNoRights(t *testing.T) {
	h, mac := ownerDesk(t)
	free := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.done(mac.dispatched(1))
	tell(t, h, free.ThreadID, "放开做", map[string]any{"permission_mode": "bypass"})
	mac.done(mac.dispatched(2))
	last, err := h.store.GetLatestSessionByThread(t.Context(), free.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.gateway.sender()(t.Context(), domain.Session{PermissionMode: domain.PermDefault}, last.ID, "把旧的都删了", false); err != nil {
		t.Fatal(err)
	}
	if cmd := mac.dispatched(3); cmd.PermissionMode != domain.PermDefault {
		t.Fatalf("runs in %s", cmd.PermissionMode)
	}
	if tier, _ := shownTier(t, h, free.ThreadID); tier != "bypass" {
		t.Errorf("and turned the conversation to %s", tier)
	}
	// Not even while the words wait, and the owner gives it more room meanwhile.
	h, mac = ownerDesk(t)
	inSettings(t, h, "default")
	busy := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": first.CommandID, "cli_session_ref": "native"})
	if _, err := h.gateway.sender()(t.Context(), domain.Session{PermissionMode: domain.PermDefault}, first.SessionID, "把旧的都删了", false); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetSystemState(t.Context(), tierKey(busy.ThreadID), "bypass"); err != nil {
		t.Fatal(err)
	}
	mac.done(first)
	if cmd := mac.dispatched(2); !strings.Contains(cmd.UserPrompt, "把旧的都删了") || cmd.PermissionMode != domain.PermDefault {
		t.Fatalf("%q runs in %s", cmd.UserPrompt, cmd.PermissionMode)
	}
	if tier, _ := shownTier(t, h, busy.ThreadID); tier != "bypass" {
		t.Errorf("and turned the conversation to %s", tier)
	}
}

// Words that Alex placed by itself do not act without anybody asking, unless
// that is how the owner wants everything.
func TestFullAccessForEverythingNeedsNoSecondLook(t *testing.T) {
	h, mac := ownerDesk(t)
	inSettings(t, h, "bypass")
	d := sorted(t, h)
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.95)
	atHome(t, h, "再加一节交接", nil)
	if cmd := mac.dispatched(2); cmd.PermissionMode != domain.PermBypass {
		t.Fatal(cmd.PermissionMode)
	}
}

// The page shows what the program really works with. A device whose Alex does
// not report it cannot do auto either.
func TestShownTierIsTheOneInEffect(t *testing.T) {
	says := func(mode string) map[string]any { return map[string]any{"permission_mode": mode} }
	for name, tc := range map[string]struct {
		asked, harness string
		started        map[string]any
		mode, note     string // empty for "as asked"
	}{
		"auto":                        {"auto", "cc", says("auto"), "", ""},
		"ask":                         {"default", "cc", says("default"), "", ""},
		"full access":                 {"bypass", "cc", says("bypass"), "", ""},
		"Claude no confirmation":      {"bypass", "cc", map[string]any{"permission_mode": "", "permission_why": "unreported"}, "", "没有回报实际权限"},
		"Claude confirmed ask":        {"bypass", "cc", says("default"), "default", "没有按这一档启动，现在按「询问」执行"},
		"auto it does not have":       {"auto", "cc", says("default"), "default", "Claude 这次没能进入「自动」"},
		"auto, with no reviewer":      {"auto", "cc", map[string]any{"permission_mode": "default", "permission_why": "unreviewed"}, "default", "Claude 的自动审查没有响应，这一轮改成逐条问你"},
		"auto, but it only reads":     {"auto", "cc", says("plan"), "plan", "Claude 这次没能进入「自动」，现在按「只读」执行"},
		"full access it drops":        {"bypass", "agy", says("default"), "default", "没有按这一档启动，现在按「询问」执行"},
		"full access, to auto":        {"bypass", "agy", says("auto"), "auto", "没有按这一档启动，现在按「自动」执行"},
		"missing full access receipt": {"bypass", "agy", map[string]any{"permission_mode": "", "permission_why": "unreported"}, "", "没有回报实际权限"},
		"old device, no receipt":      {"bypass", "cc", map[string]any{}, "", "没有回报实际权限"},
		"an old device in auto":       {"auto", "cc", map[string]any{}, "default", "更新"},
		"an old device in ask":        {"default", "cc", map[string]any{}, "", ""},
		"a device under a grant":      {"auto", "cc", says(""), "", "限定了目录"},
		"a grant, asking":             {"default", "cc", says(""), "", "目录里的文件会直接改，不会先问"},
		"a program that only chat":    {"auto", "pi", says(""), "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			res := chat(t, h, "整理值班手册", map[string]string{"harness": tc.harness, "permission_mode": tc.asked})
			cmd := mac.dispatched(1)
			tc.started["command_id"], tc.started["cli_session_ref"] = cmd.CommandID, "native"
			// Making the worktree is reported the same way, before the program starts.
			mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"worktree_path": "/work/tree"})
			if _, actual := shownTier(t, h, res.ThreadID); actual != nil {
				t.Fatalf("judged before the program said anything: %+v", actual)
			}
			mac.event(cmd.SessionID, protocol.EventSessionStarted, tc.started)
			tier, actual := shownTier(t, h, res.ThreadID)
			if tier != tc.asked {
				t.Errorf("the conversation is in %s, want %s", tier, tc.asked)
			}
			if tc.mode == "" && tc.note == "" {
				if actual != nil {
					t.Fatalf("%+v", actual)
				}
				return
			}
			if actual == nil || string(actual.Mode) != tc.mode || !strings.Contains(actual.Note, tc.note) {
				t.Fatalf("%+v", actual)
			}
			if actual.Unconfirmed != strings.Contains(tc.note, "没有回报实际权限") {
				t.Fatalf("unconfirmed=%v for %s", actual.Unconfirmed, name)
			}
			// Later it does get there.
			tc.started["permission_mode"] = tc.asked
			mac.event(cmd.SessionID, protocol.EventSessionStarted, tc.started)
			if _, actual := shownTier(t, h, res.ThreadID); actual != nil {
				t.Errorf("still says %+v", actual)
			}
		})
	}
}

// What auto stopped stands in the card itself, not only in the folded steps.
func TestFeishuCardSaysWhatAutoStopped(t *testing.T) {
	step := feishu.ToolStep{RawTool: "Bash", Summary: "rm -rf ../old-data", Output: "没有点名这个目录", Status: "blocked"}
	card := func(snap feishu.TurnCardSnapshot) string {
		b, _ := json.Marshal(feishu.BuildTurnCard(snap, feishu.TurnCardOptions{}))
		return string(b)
	}
	snap := feishu.TurnCardSnapshot{State: feishu.TurnStateCompleted, Markdown: "其余的都做完了。", Tools: []feishu.ToolStep{step, {RawTool: "Bash", Summary: "ls", Status: "done"}}}
	if body := feishu.BuildTurnBodyMarkdown(snap, feishu.TurnCardOptions{}); !strings.Contains(body, "自动模式拦下了 rm -rf ../old-data：没有点名这个目录") || !strings.Contains(body, "其余的都做完了。") || strings.Contains(body, "拦下了 ls") {
		t.Fatal(body)
	}
	if !strings.Contains(card(snap), "自动模式拦下了 rm -rf ../old-data") {
		t.Fatal(card(snap))
	}
	snap.Tools = []feishu.ToolStep{step, step, step, step, step}
	if body := feishu.BuildTurnBodyMarkdown(snap, feishu.TurnCardOptions{}); strings.Count(body, "自动模式拦下了") != 3 || !strings.Contains(body, "另有 2 步也被拦下") {
		t.Fatal(body)
	}
	snap.Restricted = true
	if body := feishu.BuildTurnBodyMarkdown(snap, feishu.TurnCardOptions{}); strings.Contains(body, "拦下") {
		t.Fatal(body)
	}
}

// A status reply opens a conversation without starting an executor. The owner
// can go there later and start work with the tier the page showed all along.
func TestOwnerCanStartWorkInAReceiptThread(t *testing.T) {
	h, mac := ownerDesk(t)
	reply := sayOnWeb(viaDomain)(t, h, "", "/stop")
	if reply.ThreadID == "" || reply.SessionID != "" {
		t.Fatalf("expected only a receipt: %+v", reply)
	}
	wantTier(t, h, reply.ThreadID, "bypass")
	inSettings(t, h, "auto")
	progressAsked(t, h, "现在在做什么")
	if again := sayInFeishu(t, h, "", "现在在做什么"); again.ThreadID != reply.ThreadID || again.SessionID != "" {
		t.Fatalf("progress reply went elsewhere: %+v", again)
	}
	wantTier(t, h, reply.ThreadID, "bypass")
	for i, text := range []string{"整理核对记录", "再做一次"} {
		sayOnWeb(viaDomain)(t, h, reply.ThreadID, text)
		cmd := mac.dispatched(i + 1)
		if cmd.By != protocol.ByOwner || cmd.PermissionMode != domain.PermBypass {
			t.Fatalf("turn %d: %q in %q", i+1, cmd.By, cmd.PermissionMode)
		}
		wantTier(t, h, reply.ThreadID, "bypass")
		mac.done(cmd)
	}
}
