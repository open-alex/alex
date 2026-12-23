package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// settle picks the tier in the settings, as the page does it.
func settle(t *testing.T, h *Hub, tier string) {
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
	kept("", domain.PermAuto) // never chosen
	if code, body := save(map[string]any{"default_permission": "bypass"}); code != http.StatusConflict || !strings.Contains(body, "先确认") {
		t.Fatalf("%d %s", code, body)
	}
	kept("", domain.PermAuto)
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
			if _, err := h.fireTrigger(t.Context(), domain.Trigger{ID: "tr", Name: "日报", Prompt: "写日报", Tier: "workhorse"}, "schedule"); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, say := range entrances {
		for _, tier := range []string{"", "default", "auto", "bypass"} {
			t.Run(name+" "+tier, func(t *testing.T) {
				h, mac := ownerDesk(t)
				if tier != "" {
					settle(t, h, tier)
				}
				say(t, h)
				want := domain.PermissionMode(tier)
				if tier == "" {
					want = domain.PermAuto
				}
				if cmd := mac.dispatched(1); cmd.PermissionMode != want {
					t.Fatalf("works in %q, want %q", cmd.PermissionMode, want)
				}
			})
		}
	}
}

// A conversation keeps its tier when the settings change, when it goes on in a
// new session and when another program takes over. Only the owner changes it.
func TestConversationKeepsItsTier(t *testing.T) {
	h, mac := ownerDesk(t)
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.done(mac.dispatched(1))
	settle(t, h, "bypass")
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

func TestTheProgramThatTakesOverKeepsTheTier(t *testing.T) {
	h, mac := ownerDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "agy"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	chat(t, h, "整理值班手册", map[string]string{"harness": "", "tier": "workhorse", "permission_mode": "default"})
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	if took := mac.dispatched(2); took.Harness != domain.HarnessAgy || took.PermissionMode != domain.PermDefault {
		t.Fatalf("%s in %s", took.Harness, took.PermissionMode)
	}
}

// Conversations from before keep what they had. Read-only ones stay so until
// the owner picks a tier.
func TestOldConversationsKeepWhatTheyHad(t *testing.T) {
	for had, want := range map[string]domain.PermissionMode{"default": domain.PermDefault, "accept_edits": domain.PermAuto, "bypass": domain.PermBypass, "plan": domain.PermPlan} {
		t.Run(had, func(t *testing.T) {
			h, mac := ownerDesk(t)
			settle(t, h, "bypass")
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

// Nobody can pick a tier in Feishu. A private chat there must not end up
// read-only because Alex looked something up by itself.
func TestFeishuIsNotLeftReadOnly(t *testing.T) {
	h, mac := ownerDesk(t)
	say := func(id, text string) {
		t.Helper()
		if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: id, ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text, ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}); err != nil {
			t.Fatal(err)
		}
	}
	say("om_1", "整理值班手册")
	first := mac.dispatched(1)
	mac.done(first)
	if _, err := h.store.Writer().ExecContext(t.Context(), "DELETE FROM system_state WHERE key=?", tierKey(first.ThreadID)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.Writer().ExecContext(t.Context(), "UPDATE sessions SET permission_mode='plan' WHERE thread_id=?", first.ThreadID); err != nil {
		t.Fatal(err)
	}
	say("om_2", "再加一节交接")
	if cmd := mac.dispatched(2); cmd.ThreadID != first.ThreadID || cmd.PermissionMode != domain.PermAuto {
		t.Fatalf("%+v", cmd)
	}
}

// Full access is for the owner's own work. Groups and everything Alex only
// reads for stay as they are, whatever the settings say.
func TestFullAccessStopsWhereReadingIsAllThereIs(t *testing.T) {
	t.Run("groups", func(t *testing.T) {
		h, mac := ownerDesk(t)
		settle(t, h, "bypass")
		openFeishuGroup(t, h, "oc_ops")
		res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_g", ChatID: "oc_ops", ChatType: "group", SenderID: "ou_colleague", MsgType: "text", Text: "把旧的都删了", IsMention: true})
		if err != nil {
			t.Fatal(err)
		}
		if cmd := mac.dispatched(1); cmd.PermissionMode != domain.PermPlan {
			t.Fatalf("a group works in %s", cmd.PermissionMode)
		}
		if tier, _ := shownTier(t, h, res.ThreadID); tier != "plan" {
			t.Errorf("shown as %s", tier)
		}
		if kept, _ := keptTier(t.Context(), h, res.ThreadID); kept != "" {
			t.Errorf("a group keeps %s", kept)
		}
	})
	t.Run("missions", func(t *testing.T) {
		h := newTestHub(t)
		settle(t, h, "bypass")
		m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: "核对", AgentID: "a"}, "修复", nil, []string{"通过"}, "owner")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.store.StartAdvance(t.Context(), m.ID, store.MissionMailboxItem{RequestID: "x", Advance: &store.MissionAdvance{Revision: 1, Phase: "review", Remaining: 2, State: "queued"}}); err != nil {
			t.Fatal(err)
		}
		var got SendRequest
		h.missionDispatchFn = func(_ context.Context, req SendRequest) (SendResult, error) {
			got = req
			return SendResult{ThreadID: "th", SessionID: "ses"}, h.store.BindMissionRun(t.Context(), m.ID, req.missionItemID, "th", "ses", "node", "in")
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
			if err = h.store.LinkMissionReply(t.Context(), m.ID, item.ID, "ses", msg.ID); err != nil {
				t.Fatal(err)
			}
			if _, _, err = h.store.SettleMissionRun(t.Context(), m.ID, item.ID, "done", "", 3); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("waits that only answer", func(t *testing.T) {
		h, cmds := ownerSite(t)
		settle(t, h, "bypass")
		th, cmd, _ := waits(t, h, cmds, "两分钟后告诉我跑完没有", map[string]any{"until": "time", "seconds": 120, "then": "看构建跑完没有", "answer_only": true})
		finishReply(t, h, cmd)
		setTestNow(h, h.now().Add(3*60e9))
		h.tickControls(t.Context())
		wake := nextDispatch(t, cmds)
		if wake.PermissionMode != domain.PermPlan {
			t.Fatalf("looks in %s", wake.PermissionMode)
		}
		// Alex reading something by itself does not turn the conversation.
		if tier, _ := shownTier(t, h, th.ID); tier != "bypass" {
			t.Errorf("the conversation is now in %s", tier)
		}
	})
}

// One conversation cannot get done through another what it may not do itself.
func TestAnotherConversationLendsNoRights(t *testing.T) {
	h, mac := ownerDesk(t)
	free := chat(t, h, "整理值班手册", map[string]string{"harness": "cc", "permission_mode": "bypass"})
	mac.done(mac.dispatched(1))
	last, err := h.store.GetLatestSessionByThread(t.Context(), free.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.gateway.sender()(t.Context(), domain.Session{PermissionMode: domain.PermDefault}, last.ID, "把旧的都删了"); err != nil {
		t.Fatal(err)
	}
	if cmd := mac.dispatched(2); cmd.PermissionMode != domain.PermDefault {
		t.Fatalf("runs in %s", cmd.PermissionMode)
	}
	if tier, _ := shownTier(t, h, free.ThreadID); tier != "bypass" {
		t.Errorf("and turned the conversation to %s", tier)
	}
}

// Words that Alex placed by itself do not act without anybody asking, unless
// that is how the owner wants everything.
func TestFullAccessForEverythingNeedsNoSecondLook(t *testing.T) {
	h, mac := ownerDesk(t)
	settle(t, h, "bypass")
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
		"auto":                     {"auto", "cc", says("auto"), "", ""},
		"ask":                      {"default", "cc", says("default"), "", ""},
		"full access":              {"bypass", "cc", says("bypass"), "", ""},
		"auto it does not have":    {"auto", "cc", says("default"), "default", "Claude 这次没能进入「自动」"},
		"full access it drops":     {"bypass", "agy", says("default"), "default", "没有按这一档启动"},
		"an old device in auto":    {"auto", "cc", map[string]any{}, "default", "更新"},
		"an old device in ask":     {"default", "cc", map[string]any{}, "", ""},
		"a device under a grant":   {"auto", "cc", says(""), "", "授权"},
		"a grant, asking":          {"default", "cc", says(""), "", ""},
		"a program that only chat": {"auto", "pi", says(""), "", ""},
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
				t.Errorf("the conversation is in %s", tier)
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
	step := FeishuToolStep{RawTool: "Bash", Summary: "rm -rf ../old-data", Output: "没有点名这个目录", Status: "blocked"}
	card := func(snap FeishuTurnCardSnapshot) string {
		b, _ := json.Marshal(BuildFeishuTurnCard(snap, FeishuTurnCardOptions{}))
		return string(b)
	}
	snap := FeishuTurnCardSnapshot{State: FeishuTurnStateCompleted, Markdown: "其余的都做完了。", Tools: []FeishuToolStep{step, {RawTool: "Bash", Summary: "ls", Status: "done"}}}
	if body := BuildFeishuTurnBodyMarkdown(snap, FeishuTurnCardOptions{}); !strings.Contains(body, "自动模式拦下了 rm -rf ../old-data：没有点名这个目录") || !strings.Contains(body, "其余的都做完了。") || strings.Contains(body, "拦下了 ls") {
		t.Fatal(body)
	}
	if !strings.Contains(card(snap), "自动模式拦下了 rm -rf ../old-data") {
		t.Fatal(card(snap))
	}
	snap.Tools = []FeishuToolStep{step, step, step, step, step}
	if body := BuildFeishuTurnBodyMarkdown(snap, FeishuTurnCardOptions{}); strings.Count(body, "自动模式拦下了") != 3 || !strings.Contains(body, "另有 2 步也被拦下") {
		t.Fatal(body)
	}
	snap.Restricted = true
	if body := BuildFeishuTurnBodyMarkdown(snap, FeishuTurnCardOptions{}); strings.Contains(body, "拦下") {
		t.Fatal(body)
	}
}
