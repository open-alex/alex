package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

const wentWrong = "calculation mismatch"

// failsForGood makes a change whose check fails until Alex has no try left and
// asks the owner.
func failsForGood(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, tell sayFunc) (domain.ThreadID, store.MissionControl) {
	t.Helper()
	tid := tell(t, h, "", "修复计算结果").ThreadID
	tree := func(i int) string { return strings.Repeat(string(rune('a'+i)), 40) }
	var c store.MissionControl
	for i := range 3 {
		cmd := nextDispatch(t, cmds)
		finishWith(t, h, cmd, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: tree(25), Before: tree(i), After: tree(i + 1)}})
		var err error
		if c, err = h.store.Control(t.Context(), mustThread(t, h, tid).MissionID); err != nil || c.Phase != "checking" {
			t.Fatalf("try %d is not checked: %+v %v", i, c, err)
		}
		h.recordProjectResult(t.Context(), mustThread(t, h, tid).MissionID, c, protocol.ProjectResult{Status: "failed", Summary: wentWrong})
	}
	c, err := h.store.Control(t.Context(), mustThread(t, h, tid).MissionID)
	if err != nil || c.Phase != "review" || !c.Asked || c.Attempt != 2 {
		t.Fatalf("the owner is not asked: %+v %v", c, err)
	}
	return tid, c
}

func controlOf(t *testing.T, h *Hub, tid domain.ThreadID) store.MissionControl {
	t.Helper()
	c, err := h.store.Control(t.Context(), mustThread(t, h, tid).MissionID)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A check that failed for good leaves a change in the checkout. What the owner
// says next goes on from that change, with what went wrong, wherever he says it.
func TestFailedCheckGoesOnFromEverywhere(t *testing.T) {
	const words = "按上次失败的结果继续修复"
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid, was := failsForGood(t, h, cmds, tell)
			if res := tell(t, h, tid, words); res.ThreadID != tid || res.SessionID == "" {
				t.Fatalf("no turn to follow: %+v", res)
			}
			cmd := nextDispatch(t, cmds)
			if cmd.ThreadID != tid || cmd.ObserveRepo != hostedRepo || cmd.UserPrompt != words || !strings.Contains(cmd.LedgerBlock, wentWrong) {
				t.Fatalf("observe=%q prompt=%q ledger=%q", cmd.ObserveRepo, cmd.UserPrompt, cmd.LedgerBlock)
			}
			c := controlOf(t, h, tid)
			if c.Phase != "working" || c.Asked || c.Attempt != 0 || c.Job == nil || c.Job.Change != was.Job.Change || c.Uncommitted.Hold != store.HoldFailed {
				t.Fatalf("the change is lost: %+v", c)
			}
			if lanes, _ := placed(t, h, ofMission(mustThread(t, h, tid).MissionID)); len(lanes) != 1 || lanes[0] != "正在做" {
				t.Fatalf("shown in %v", lanes)
			}
			said := 0
			for _, m := range messagesIn(t, h, tid) {
				if m.Content == words && m.SenderType == "user" {
					said++
				}
			}
			if said != 1 {
				t.Fatalf("the sentence is there %d times", said)
			}
			// The workspace still has the change, so it is not clean before the turn.
			finishWith(t, h, cmd, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: was.Job.Change.Base, Before: was.Job.Change.After, After: strings.Repeat("e", 40), DirtyStart: true}})
			if c = controlOf(t, h, tid); c.Phase != "checking" || c.Asked {
				t.Fatalf("the repair is not checked: %+v", c)
			}
		})
	}
}

// "重新检查" is what the failed check itself tells the owner to send.
func TestRecheckFromEverywhere(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid, was := failsForGood(t, h, cmds, tell)
			res := tell(t, h, tid, "重新检查")
			if res.ThreadID != tid || res.SessionID != "" || !strings.Contains(res.StatusText, "已安排重新检查") {
				t.Fatalf("%+v", res)
			}
			select {
			case cmd := <-cmds:
				t.Fatalf("it went to the model: %q", cmd.UserPrompt)
			case <-time.After(100 * time.Millisecond):
			}
			if c := controlOf(t, h, tid); c.Asked || c.Held() || c.Job != nil || !c.Uncommitted.Look || c.Uncommitted.Change != was.Job.Change { // the device is asked what lies there first
				t.Fatalf("%+v", c)
			}
			all := messagesIn(t, h, tid)
			if n := len(all); all[n-2].Content != "重新检查" || all[n-1].Content != res.StatusText {
				t.Fatalf("not kept in the conversation: %+v", all[n-2:])
			}
		})
	}
}

// Work that takes longer than an hour asks the owner. His word to it is the
// answer, also while it still runs.
func TestWordToLongWorkAnswersItsQuestion(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid := tell(t, h, "", "把登录页做上线").ThreadID
			asks(t, h, nextDispatch(t, cmds), map[string]any{"action": "goal", "goal": "登录页上线"})
			setTestNow(h, h.now().Add(time.Hour+time.Minute))
			h.tickControls(t.Context())
			if c := controlOf(t, h, tid); !c.Asked || c.WaitID != "" {
				t.Fatalf("not asked: %+v", c)
			}
			tell(t, h, tid, "不急，继续做")
			if c := controlOf(t, h, tid); c.Asked || !c.AskAt.Equal(h.now().Add(stallInterval)) {
				t.Fatalf("still asks: %+v", c)
			}
			if lanes, _ := placed(t, h, ofMission(mustThread(t, h, tid).MissionID)); len(lanes) != 1 || lanes[0] != "正在做" {
				t.Fatalf("shown in %v", lanes)
			}
		})
	}
}

// A conversation without a directory waits for something in the default project.
// The owner's answer goes on there, like the wake itself would.
func TestAnsweredWaitGoesOnInItsProject(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			projects, err := h.store.HostedProjects(t.Context())
			if err != nil || len(projects) != 1 {
				t.Fatal(projects, err)
			}
			policy := projects[0].ProjectPolicy
			policy.Default = false
			if err = h.store.SetProjectPolicy(t.Context(), projects[0].ID, &policy); err != nil {
				t.Fatal(err)
			}
			tid := tell(t, h, "", "随便聊聊").ThreadID
			cmd := nextDispatch(t, cmds)
			if cmd.CWD != "." {
				t.Fatalf("began in %q", cmd.CWD)
			}
			policy.Default = true
			if err = h.store.SetProjectPolicy(t.Context(), projects[0].ID, &policy); err != nil {
				t.Fatal(err)
			}
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "mission", "mission_id": addMission(t, h, "支付改造"), "then": "接着做"})
			finishReply(t, h, cmd)
			setTestNow(h, h.now().Add(time.Hour+time.Minute))
			h.tickControls(t.Context())
			tell(t, h, tid, "不等了，直接做")
			if cmd = nextDispatch(t, cmds); cmd.ThreadID != tid || cmd.CWD != hostedRepo || cmd.ObserveRepo != hostedRepo {
				t.Fatalf("cwd=%q observe=%q", cmd.CWD, cmd.ObserveRepo)
			}
		})
	}
}

// The entry used to keep some of these out by the way. Who says it has to do so
// alone: nobody but the owner, by himself, gets into the default project, has
// his changes checked and committed, or restarts what failed.
func TestNobodyElseGetsWhatTheOwnerGets(t *testing.T) {
	inFeishu := func(change func(*Hub, *FeishuInboundEvent)) sayFunc {
		return func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
			t.Helper()
			ev := FeishuInboundEvent{MessageID: domain.NewID("om"), ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text, ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}
			change(h, &ev)
			res, err := h.HandleFeishuInbound(t.Context(), ev)
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
	}
	page := func(edit func(*http.Request)) sayFunc {
		return func(t *testing.T, h *Hub, thread domain.ThreadID, text string) SendResult {
			t.Helper()
			return speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": string(thread)}, edit)
		}
	}
	direct := func(req SendRequest) sayFunc {
		return func(t *testing.T, h *Hub, thread domain.ThreadID, text string) SendResult {
			t.Helper()
			req.Prompt, req.ThreadID = text, thread
			res, err := h.Send(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
	}
	for _, tc := range []struct {
		name string
		say  sayFunc
		into bool // can name the owner's conversation
	}{
		{"群里的别人", inFeishu(func(_ *Hub, ev *FeishuInboundEvent) {
			ev.ChatID, ev.ChatType, ev.SenderID, ev.IsMention, ev.ownerBinding = "oc_ops", "group", "ou_colleague", true, ""
		}), false},
		{"群里的本人", inFeishu(func(_ *Hub, ev *FeishuInboundEvent) {
			ev.ChatID, ev.ChatType, ev.IsMention = "oc_ops", "group", true
		}), false},
		{"没核验过的私聊", inFeishu(func(_ *Hub, ev *FeishuInboundEvent) { ev.ownerBinding = "" }), false},
		{"换绑以前的私聊", inFeishu(func(h *Hub, ev *FeishuInboundEvent) {
			before := h.GetFeishuConfig(t.Context())
			before.OwnerOpenID = "ou_before"
			ev.ownerBinding = feishuOwnerBinding(before)
		}), false},
		{"协作者", page(asPrincipal("ops", "ops-token")), true},
		{"命令行自称网页", func(t *testing.T, h *Hub, thread domain.ThreadID, text string) SendResult {
			return speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": string(thread), "channel": "web", "ownerBinding": webOwner, "ownerEntry": "web"}, viaLocal)
		}, true},
		{"定时任务", direct(SendRequest{Channel: "trigger", ExternalChatID: "trigger:trg_1"}), true},
		{"旧绑定留在排队里的话", direct(SendRequest{Channel: "feishu", ownerBinding: "someone"}), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			openFeishuGroup(t, h, "oc_ops")
			tc.say(t, h, "", "把日志采样率调低")
			if cmd := nextDispatch(t, cmds); cmd.CWD == hostedRepo || cmd.ObserveRepo != "" {
				t.Fatalf("cwd=%q observe=%q", cmd.CWD, cmd.ObserveRepo)
			} else {
				finishReply(t, h, cmd)
			}
			if !tc.into {
				return
			}
			tid, was := failsForGood(t, h, cmds, sayOnWeb(viaLocal))
			tc.say(t, h, tid, "重新检查")
			if c := controlOf(t, h, tid); c.Phase == "checking" || c.Phase == "repairing" {
				t.Fatalf("restarted what failed: %+v", c)
			}
			if cmd := nextDispatch(t, cmds); cmd.ObserveRepo != "" || strings.Contains(cmd.LedgerBlock, wentWrong) {
				t.Fatalf("observe=%q ledger=%q", cmd.ObserveRepo, cmd.LedgerBlock)
			}
			if c := controlOf(t, h, tid); c.Job != nil && c.Job.ID != was.Job.ID {
				t.Fatalf("a check began: %+v", c)
			}
		})
	}
}

// A conversation that others read as well is nobody's private place, not even
// when the owner goes on with it by himself.
func TestSharedConversationIsNotTheOwnersAlone(t *testing.T) {
	inGroup := func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) domain.ThreadID {
		t.Helper()
		openFeishuGroup(t, h, "oc_ops")
		res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_group", ChatID: "oc_ops", ChatType: "group", SenderID: "ou_colleague", MsgType: "text", Text: "看下构建", IsMention: true})
		if err != nil {
			t.Fatal(err)
		}
		finishReply(t, h, nextDispatch(t, cmds))
		return res.ThreadID
	}
	for name, via := range map[string]func(*http.Request){"本机": viaLocal, "域名": viaDomain} {
		t.Run("群里的对话在"+name+"接着说", func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid := inGroup(t, h, cmds)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接着改", "thread_id": string(tid), "cwd": hostedRepo}, via)
			if cmd := nextDispatch(t, cmds); cmd.ObserveRepo != "" || cmd.PermissionMode != domain.PermPlan {
				t.Fatalf("observe=%q mode=%s", cmd.ObserveRepo, cmd.PermissionMode)
			}
		})
	}
	// Older versions kept every Feishu chat under one name.
	t.Run("私聊和群混在一起的旧对话", func(t *testing.T) {
		h, cmds := ownerSite(t)
		tid, was := failsForGood(t, h, cmds, sayInFeishu)
		th := mustThread(t, h, tid)
		row, err := h.store.CreateOutbox(t.Context(), domain.OutboxEntry{Channel: "feishu", IdempotencyKey: "old", PayloadJSON: `{"chat_id":"oc_ops","chat_type":"group"}`})
		if err == nil {
			err = h.store.LinkOutbox(t.Context(), row.ID, th.ChatID, tid)
		}
		if err != nil {
			t.Fatal(err)
		}
		if res := sayInFeishu(t, h, "", "重新检查"); res.ThreadID == tid {
			t.Fatal("the private chat goes on with it")
		}
		finishReply(t, h, nextDispatch(t, cmds))
		dm := feishuOwnerBinding(h.GetFeishuConfig(t.Context()))
		if _, err = h.Send(t.Context(), SendRequest{Channel: "feishu", ExternalChatID: "main", ThreadID: tid, Prompt: "重新检查", ownerBinding: dm, feishuRoute: &OutboxPayload{ChatID: "oc_dm", ChatType: "p2p", OwnerScope: dm}}); err != nil {
			t.Fatal(err)
		}
		if cmd := nextDispatch(t, cmds); cmd.ThreadID != tid || cmd.ObserveRepo != "" {
			t.Fatalf("observe=%q", cmd.ObserveRepo)
		}
		if c := controlOf(t, h, tid); c.Phase == "checking" || c.Job != nil && c.Job.ID != was.Job.ID {
			t.Fatalf("restarted what failed: %+v", c)
		}
	})
}

// What the owner adds on the page of a mission may have to wait for its turn.
// It is still his word when that comes.
func TestQueuedInstructionStaysTheOwners(t *testing.T) {
	h, cmds := ownerSite(t)
	tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把登录页做上线"}, viaDomain).ThreadID
	first := nextDispatch(t, cmds)
	mid := asks(t, h, first, map[string]any{"action": "goal", "goal": "登录页上线"})["mission_id"].(string)
	if w := webCall(t, h, "POST", "/api/v1/missions/"+mid+"/instruct", map[string]string{"instruction": "再补一页说明", "thread_id": string(tid)}, viaDomain); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	finishReply(t, h, first)
	h.tickControls(t.Context())
	h.drainPendingMissions(t.Context())
	if cmd := nextDispatch(t, cmds); cmd.ThreadID != tid || cmd.ObserveRepo != hostedRepo {
		t.Fatalf("observe=%q", cmd.ObserveRepo)
	}
}
