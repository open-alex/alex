package hub

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// rung is a conversation in which a reminder has just been said, with less than
// the owner may do there.
func rung(t *testing.T) *timer {
	k := newTimer(t)
	first := k.send("先帮我想个猫的名字，两分钟后再提醒我给猫喂药", map[string]any{"external_msg_id": "web_cat"}, nil)
	k.does(first, "叫年糕吧", func() { k.later(first, map[string]any{"then": "给猫喂药", "answer_only": true}) })
	wake := k.due()
	if wake.PermissionMode != domain.PermPlan {
		t.Fatalf("%+v", wake)
	}
	k.does(wake, "该给年糕喂药了", nil)
	return k
}

// What Alex did there by itself had less rights. The owner has not taken any
// away, so whatever he does next has those he left it with.
func TestAReminderTakesNoRightsFromTheOwner(t *testing.T) {
	moves := func(k *timer, message string, from, to domain.ThreadID) protocol.DispatchCommandParams {
		k.Helper()
		log := store.Route{ID: domain.NewID("rte"), Message: message, ThreadID: from, At: k.h.now(), Channel: "web", By: byOwner, Choice: decide.New}
		if err := k.h.store.SaveRoute(k.Context(), log); err != nil {
			k.Fatal(err)
		}
		if code, _, body := move(k.T, k.h, log.ID, to); code != 200 {
			k.Fatal(body)
		}
		return nextDispatch(k.T, k.cmds)
	}
	for name, next := range map[string]func(*timer) protocol.DispatchCommandParams{
		"这句话改到新对话": func(k *timer) protocol.DispatchCommandParams {
			return moves(k, "web_cat", k.tid, "")
		},
		"别处的话改到这里": func(k *timer) protocol.DispatchCommandParams {
			here := k.tid
			k.tid = ""
			other := k.send("再起一个小名", map[string]any{"external_msg_id": "web_other"}, nil)
			k.does(other, "糕糕", nil)
			return moves(k, "web_other", k.tid, here)
		},
		"在飞书里接着说": func(k *timer) protocol.DispatchCommandParams {
			k.tid = ""
			sayInFeishu(k.T, k.h, "", "两分钟后提醒我给猫喂药")
			first := k.heard()
			k.does(first, "好", func() { k.later(first, map[string]any{"then": "给猫喂药", "answer_only": true}) })
			wake := k.due()
			k.event(wake, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
			sayInFeishu(k.T, k.h, "", "顺便记到喂药表里") // while he is being told
			k.event(wake, protocol.EventSessionCompleted, map[string]any{})
			return k.heard()
		},
	} {
		t.Run(name, func(t *testing.T) {
			if cmd := next(rung(t)); cmd.PermissionMode != domain.PermDefault {
				t.Errorf("goes on with %q", cmd.PermissionMode)
			}
		})
	}
	t.Run("对话页", func(t *testing.T) {
		k := rung(t)
		var v struct{ Session domain.Session }
		if err := json.Unmarshal(k.call("GET", "/api/v1/threads/"+string(k.tid), nil), &v); err != nil || v.Session.PermissionMode != domain.PermDefault {
			t.Fatalf("the page goes on with %q: %v", v.Session.PermissionMode, err)
		}
	})
	t.Run("首页", func(t *testing.T) {
		k := rung(t)
		req := SendRequest{ThreadID: k.tid, ownerBinding: webOwner}
		if err := asItWas(t.Context(), k.h, &req); err != nil || req.PermissionMode != domain.PermDefault {
			t.Fatalf("the home page goes on with %q: %v", req.PermissionMode, err)
		}
	})
	t.Run("事项后面的一步", func(t *testing.T) {
		k := newTimer(t)
		first := k.send("照顾好年糕", nil, nil)
		k.does(first, "好", func() { asks(t, k.h, first, map[string]any{"action": "goal", "goal": "照顾好猫"}) })
		mid := mustThread(t, k.h, k.tid).MissionID
		for _, only := range []bool{true, false} {
			k.call("POST", "/api/v1/missions/"+string(mid)+"/wait", map[string]any{"kind": "time", "at": k.h.now().Add(2 * time.Minute), "instruction": "记到喂药表里", "answer_only": only})
			wake := k.due()
			if (wake.PermissionMode == domain.PermPlan) != only {
				t.Fatalf("answer only %v: %q", only, wake.PermissionMode)
			}
			k.does(wake, "好了", nil)
		}
	})
}

// A session goes on with other rights only for what Alex does in between. What the
// owner changes himself, what somebody else says and what the device cannot give
// begin another one, and that one is told what was said.
func TestWhoSpeaksWithOtherRightsStartsAnew(t *testing.T) {
	managed := func(k *timer) {
		k.device(func(nc *nodeConn) { nc.registered, nc.managedCodex, nc.managedVersion = true, true, 2 })
	}
	for _, tc := range []struct {
		name, from, to string
		before, then   func(*timer)
	}{
		{"他改成只读", "default", "plan", nil, nil},
		{"他改成能动手", "plan", "default", nil, nil},
		// Its network is fixed when it starts, and the old one may still have
		// something running.
		{"受管 Codex 定了目标", "default", "default", managed, func(k *timer) {
			cmd := k.send("这件事你负责到底", nil, nil)
			k.does(cmd, "好", func() { asks(k.T, k.h, cmd, map[string]any{"action": "goal", "goal": "照顾好猫"}) })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTimer(t)
			if tc.before != nil {
				tc.before(k)
			}
			first := k.send("先帮我想个猫的名字", map[string]any{"permission_mode": tc.from}, nil)
			k.does(first, "叫年糕吧", nil)
			if tc.then != nil {
				tc.then(k)
			}
			next := k.send("再想一个", map[string]any{"permission_mode": tc.to}, nil)
			if next.SessionID == first.SessionID || next.ResumeRef != "" || string(next.PermissionMode) != tc.to {
				t.Fatalf("%+v", next)
			}
			k.wantIn(next.LedgerBlock, "叫年糕吧")
		})
	}
}

// A Codex of his own takes another network from one turn to the next.
func TestAGoalGoesOnInTheConversationItWasSetIn(t *testing.T) {
	k := newTimer(t)
	first := k.send("先帮我想个猫的名字", nil, nil)
	k.does(first, "叫年糕吧", nil)
	goal := k.send("照顾它的事你负责到底", nil, nil)
	k.does(goal, "好", func() { asks(t, k.h, goal, map[string]any{"action": "goal", "goal": "照顾好猫"}) })
	next := k.send("再想一个", nil, nil)
	if next.SessionID != first.SessionID || next.ResumeRef != k.native || !first.ChatNetwork || next.ChatNetwork {
		t.Fatalf("%+v", next)
	}
}

// He asked on his private site. What the wake changes stays out of the delivery of
// the project, like the rest of what he says there.
func TestAWakeKeepsToTheEntryItWasAskedAt(t *testing.T) {
	for name, tc := range map[string]struct {
		via      func(*http.Request)
		observes string
	}{"本机": {viaLocal, hostedRepo}, "域名": {viaDomain, hostedRepo}} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			id := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "整理一下日志"}, viaLocal).ThreadID
			finishReply(t, h, nextDispatch(t, cmds))
			sayOnWeb(tc.via)(t, h, id, "过两分钟接着整理")
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "继续整理日志"})
			finishReply(t, h, cmd)
			setTestNow(h, h.now().Add(3*time.Minute))
			h.tickControls(t.Context())
			if wake := nextDispatch(t, cmds); wake.ObserveRepo != tc.observes {
				t.Fatalf("observes %q: %+v", wake.ObserveRepo, wake)
			}
		})
	}
}

// The bot belongs to somebody else by the time the reminder is due. He is not the
// one who asked, and the chat is not his.
func TestAWakeIsNotForWhoeverHasTheBotNow(t *testing.T) {
	for name, only := range map[string]bool{"提醒": true, "接着做": false} {
		t.Run(name, func(t *testing.T) {
			k := newTimer(t)
			sayInFeishu(t, k.h, "", "两分钟后提醒我给猫喂药")
			first := k.heard()
			k.does(first, "好", func() { k.later(first, map[string]any{"then": "给猫喂药", "answer_only": only}) })
			cfg := k.h.GetFeishuConfig(t.Context())
			cfg.OwnerOpenID = "ou_other"
			if _, err := k.h.SaveFeishuConfigWithSecret(t.Context(), cfg, "", false); err != nil {
				t.Fatal(err)
			}
			wake := k.due()
			if wake.ResumeRef != "" || wake.SessionID == first.SessionID || wake.ChatNetwork {
				t.Fatalf("goes on in the conversation of the one before: %+v", wake)
			}
			k.wantOut(wake.PrefixBlock+wake.LedgerBlock, "林舟", "先说结论")
		})
	}
}
