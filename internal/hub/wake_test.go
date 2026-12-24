package hub

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// timer is a conversation in which the owner has something done later.
type timer struct {
	*talk
	native string // the executor's own conversation
}

// newTimer has a profile for the page and for Feishu, as the owner has.
func newTimer(t *testing.T) *timer {
	t.Helper()
	k := &timer{talk: newTalk(t)}
	k.device(func(nc *nodeConn) { nc.turnRights = true })
	k.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	var s personalSettings
	if err := json.Unmarshal(k.call("GET", "/api/v1/settings", nil), &s); err != nil {
		t.Fatal(err)
	}
	k.call("PUT", "/api/v1/settings", map[string]any{"revision": s.Revision, "name": "林舟", "style": "先给结论", "web_enabled": true, "bind_feishu": true})
	k.call("PUT", "/api/v1/settings/instructions", map[string]any{"revision": 0, "markdown": "先说结论", "web": true, "feishu": true})
	setTestNow(k.h, time.Date(2026, 12, 24, 9, 0, 40, 0, time.Local))
	return k
}

// device changes what the device says it can do.
func (k *timer) device(can func(*nodeConn)) {
	k.h.nodes.mu.Lock()
	defer k.h.nodes.mu.Unlock()
	can(k.h.nodes.conns["nod_test"])
}

// does is the device doing a turn. It keeps to the native conversation it was
// handed, or begins one.
func (k *timer) does(cmd protocol.DispatchCommandParams, text string, during func()) {
	k.Helper()
	if k.native = cmd.ResumeRef; k.native == "" {
		k.native = "native-" + string(cmd.SessionID)
	}
	k.event(cmd, protocol.EventSessionStarted, map[string]any{"cli_session_ref": k.native})
	if during != nil {
		during()
	}
	k.event(cmd, protocol.EventAssistantMessage, map[string]any{"text": text})
	k.event(cmd, protocol.EventSessionCompleted, map[string]any{})
}

// later has the model register a wait for what the owner just said.
func (k *timer) later(cmd protocol.DispatchCommandParams, args map[string]any) map[string]any {
	k.Helper()
	all := map[string]any{"action": "wait", "until": "time", "seconds": 120}
	maps.Copy(all, args)
	return asks(k.T, k.h, cmd, all)
}

// due lets the time pass and hears what Alex asks of the device.
func (k *timer) due() protocol.DispatchCommandParams {
	k.Helper()
	setTestNow(k.h, k.h.now().Add(3*time.Minute))
	k.h.tickControls(k.Context())
	return k.heard()
}

// shown is the permission the page shows for the conversation and sends along
// with the next sentence.
func (k *timer) shown() string {
	k.Helper()
	var v struct {
		Threads []struct {
			ID      domain.ThreadID `json:"id"`
			Session struct {
				Mode string `json:"permission_mode"`
			} `json:"latest_session"`
		} `json:"threads"`
	}
	if err := json.Unmarshal(k.call("GET", "/api/v1/threads", nil), &v); err != nil {
		k.Fatal(err)
	}
	for _, th := range v.Threads {
		if th.ID == k.tid {
			return th.Session.Mode
		}
	}
	return ""
}

// What the owner asked for later comes from the same Alex who was there when he
// asked, and who is still there when he goes on.
func TestAlexRemembersWhenTheTimeIsUp(t *testing.T) {
	for _, tc := range []struct {
		name, harness, entry string
		reminder, managed    bool
		oldProgram           bool
	}{
		{"Codex 提醒", "codex", "本机", true, false, false},
		{"Codex 接着做", "codex", "本机", false, false, false},
		{"Claude 提醒", "cc", "本机", true, false, false},
		{"Claude 接着做", "cc", "本机", false, false, false},
		{"域名提醒", "codex", "域名", true, false, false},
		{"飞书提醒", "codex", "飞书", true, false, false},
		{"Codex 由 Alex 管理", "codex", "本机", true, true, false},
		{"Claude 由 Alex 管理", "cc", "本机", true, true, false},
		{"Claude 设备程序还没更新", "cc", "本机", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTimer(t)
			if tc.managed {
				k.device(func(nc *nodeConn) { nc.registered, nc.managedCodex, nc.managedVersion = true, true, 2 })
			}
			k.device(func(nc *nodeConn) { nc.turnRights = !tc.oldProgram })
			tell := func(text string) protocol.DispatchCommandParams {
				t.Helper()
				if tc.entry == "本机" {
					return k.send(text, map[string]any{"harness": tc.harness, "permission_mode": k.shown()}, nil)
				}
				ownerEntries[tc.entry](t, k.h, k.tid, text)
				return k.heard()
			}
			first := tell("先帮我想个猫的名字，两分钟后再提醒我给猫喂药")
			if first.PrefixBlock == "" || first.PermissionMode != domain.PermDefault || first.ChatNetwork != (tc.harness == "codex") {
				t.Fatalf("%+v", first)
			}
			args := map[string]any{"then": "给猫喂药"}
			if tc.reminder {
				args["answer_only"] = true
			}
			k.does(first, "叫年糕吧", func() { k.later(first, args) })
			native := k.native
			// Another session would be another program, and the commands that this one
			// has running in the background would be gone.
			between := tell("再想一个")
			if between.SessionID != first.SessionID || between.ResumeRef != native || between.ChatNetwork != first.ChatNetwork {
				t.Fatalf("the reminder has changed how he talks: %+v", between)
			}
			k.does(between, "汤圆", nil)

			wake := k.due()
			if wake.SessionID != first.SessionID || wake.ResumeRef != native {
				t.Fatalf("woke up as somebody else: %+v", wake)
			}
			if (wake.PermissionMode == domain.PermPlan) != tc.reminder || wake.ChatNetwork != (first.ChatNetwork && !tc.reminder) {
				t.Fatalf("woke up with %q, network %v", wake.PermissionMode, wake.ChatNetwork)
			}
			k.does(wake, "该给年糕喂药了", nil)
			if got := k.shown(); got != string(domain.PermDefault) {
				t.Errorf("the page goes on with %q", got)
			}

			next := tell("喂了。你刚给它起的啥名来着")
			if next.SessionID != first.SessionID || next.ResumeRef != native || next.PermissionMode != domain.PermDefault || next.ChatNetwork != first.ChatNetwork {
				t.Fatalf("does not go on as before: %+v", next)
			}
			k.does(next, "年糕", nil)
			k.wantTold()
		})
	}
}

// Between asking and the time being up he goes on talking as before.
func TestTalkingGoesOnWhileAlexWaits(t *testing.T) {
	k := newTimer(t)
	first := k.send("先帮我想个猫的名字，两分钟后再提醒我给猫喂药", nil, nil)
	k.does(first, "叫年糕吧", func() { k.later(first, map[string]any{"then": "给猫喂药", "answer_only": true}) })
	native := k.native
	next := k.send("换个名字", nil, nil)
	if next.ResumeRef != native {
		t.Fatalf("forgot the name: %+v", next)
	}
	k.does(next, "那叫汤圆", nil)
	wake := k.due()
	if wake.ResumeRef != native {
		t.Fatalf("forgot the name: %+v", wake)
	}
	k.does(wake, "该给汤圆喂药了", nil)
	k.wantTold()
}

// Sometimes a new conversation is needed. It gets what was said, and the notice
// does not claim otherwise.
func TestWakeInANewConversationIsToldWhatWasSaid(t *testing.T) {
	for _, tc := range []struct {
		name, why       string
		device, changes func(*timer)
	}{
		{"全局指令改了", "全局指令、角色或技能和上一轮不同", nil, func(k *timer) {
			k.call("PUT", "/api/v1/settings/instructions", map[string]any{"revision": 1, "markdown": "回答尽量短", "web": true})
		}},
		{"设备程序还没更新", "联网权限变了", func(k *timer) {
			k.device(func(nc *nodeConn) { nc.turnRights = false })
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTimer(t)
			if tc.device != nil {
				tc.device(k)
			}
			first := k.send("先帮我想个猫的名字，两分钟后再提醒我给猫喂药", nil, nil)
			k.does(first, "叫年糕吧", func() { k.later(first, map[string]any{"then": "给猫喂药", "answer_only": true}) })
			if tc.changes != nil {
				tc.changes(k)
			}
			wake := k.due()
			if wake.ResumeRef != "" {
				t.Fatalf("went on in a conversation that does not fit: %+v", wake)
			}
			k.wantIn(wake.LedgerBlock, "先帮我想个猫的名字", "叫年糕吧", "林舟")
			k.wantTold("已换新会话，原因是" + tc.why + carried)
			k.does(wake, "该给年糕喂药了", nil)

			next := k.send("喂了。你刚给它起的啥名来着", map[string]any{"permission_mode": k.shown()}, nil)
			if next.ResumeRef == "" {
				k.wantIn(next.LedgerBlock, "叫年糕吧")
			}
		})
	}
}

// He can put a mission off on its page as well.
func TestWaitSetOnThePageIsHisToo(t *testing.T) {
	k := newTimer(t)
	first := k.send("先帮我想个猫的名字，照顾好它", nil, nil)
	k.does(first, "叫年糕吧", func() { asks(t, k.h, first, map[string]any{"action": "goal", "goal": "照顾好猫"}) })
	native, mid := k.native, mustThread(t, k.h, k.tid).MissionID
	k.call("POST", "/api/v1/missions/"+string(mid)+"/wait", map[string]any{"kind": "time", "at": k.h.now().Add(2 * time.Minute), "instruction": "给猫喂药", "answer_only": true})
	if wake := k.due(); wake.ResumeRef != native || wake.PermissionMode != domain.PermPlan {
		t.Fatalf("woke up as somebody else: %+v", wake)
	}
}

// Nobody can say that the owner asked for this one. It gets neither his
// conversation nor his profile.
func TestWaitOfSomebodyElseGetsNothingOfTheOwner(t *testing.T) {
	k := newTimer(t)
	first := k.send("先帮我想个猫的名字", nil, nil)
	k.does(first, "叫年糕吧", func() {
		asks(t, k.h, first, map[string]any{"action": "goal", "goal": "照顾好猫"})
	})
	mid := mustThread(t, k.h, k.tid).MissionID
	if _, err := k.h.registerWait(t.Context(), mid, waitRequest{Kind: "time", At: k.h.now().Add(time.Minute), Instruction: "给猫喂药", AnswerOnly: true, Thread: k.tid}); err != nil {
		t.Fatal(err)
	}
	wake := k.due()
	if wake.ResumeRef != "" || wake.ChatNetwork || strings.Contains(wake.LedgerBlock+wake.PrefixBlock, "林舟") || strings.Contains(wake.LedgerBlock, "年糕") {
		t.Fatalf("%+v", wake)
	}
}
