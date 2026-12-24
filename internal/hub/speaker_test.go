package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// signedBy is who said each sentence of a conversation, as it is on record.
func signedBy(t *testing.T, h *Hub, tid domain.ThreadID) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range messagesIn(t, h, tid) {
		if m.SenderType == "user" {
			out[m.Content], _ = h.store.GetSystemState(t.Context(), "said-by:"+string(m.ID))
		}
	}
	return out
}

func sessionOf(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams) domain.Session {
	t.Helper()
	sess, err := h.store.GetSession(t.Context(), cmd.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

// The names are only what the entrance made out. A claim that does not hold any
// more, or that an earlier version let anybody make, is nobody's.
func TestWhoSaysIt(t *testing.T) {
	h, _ := ownerSite(t)
	was := feishuOwnerBinding(h.GetFeishuConfig(t.Context()))
	his := SendRequest{by: speaker{Name: theOwner}, ownerBinding: was}
	if by := whoSays(t.Context(), h, his); by.Name != theOwner {
		t.Fatalf("%+v", by)
	}
	bindTo(t, h, "ou_new")
	if by := whoSays(t.Context(), h, his); by != (speaker{}) {
		t.Fatalf("the former account is %+v", by)
	}
	for _, c := range []struct {
		step store.MissionMailboxItem
		want string
	}{
		{store.MissionMailboxItem{OwnerEntry: "web", AuthorID: "owner"}, theOwner},
		{store.MissionMailboxItem{AuthorID: "owner"}, "cli"},
		{store.MissionMailboxItem{AuthorID: "alex"}, "cli"},
		{store.MissionMailboxItem{AuthorID: "principal:ops"}, "principal:ops"},
		{store.MissionMailboxItem{AuthorID: "condition", ControlRevision: 3}, itself},
		{store.MissionMailboxItem{AuthorID: "coordinator", Advance: &store.MissionAdvance{}}, itself},
	} {
		if by := ofStep(c.step); by.Name != c.want {
			t.Errorf("%+v: %q", c, by.Name)
		}
	}
}

// What cannot be looked up gives nobody more than he would get.
func TestWhatCannotBeReadIsNotTheirs(t *testing.T) {
	h, cmds := ownerSite(t)
	if _, err := h.UpdateRuntimeConfig(t.Context(), domain.RuntimeConfig{DefaultPermission: "bypass"}); err != nil {
		t.Fatal(err)
	}
	_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "先看看", "cwd": "/work/other", "permission_mode": "plan"})
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	cli := speaker{Name: "cli"}
	for _, it := range []thing{{"goal", "msn_x"}, {"task", "tsk_x"}, {"thread", string(his.ThreadID)}, {"session", string(his.SessionID)}, {"words", "flw_x"}} {
		if got := may(gone, h, cli, it); got != nothing {
			t.Errorf("%v: %v", it, got)
		}
	}
	if !byOthers(gone, h, SendRequest{by: cli, ThreadID: his.ThreadID}) {
		t.Error("they go on in it as if it were theirs")
	}
	if tier := tierOf(gone, h, SendRequest{by: cli, ThreadID: his.ThreadID}); tier != domain.PermDefault {
		t.Errorf("it works with %s", tier)
	}
	if tier := tierOf(t.Context(), h, SendRequest{by: cli}); tier != domain.PermBypass {
		t.Errorf("a new conversation works with %s", tier)
	}
}

// Whose a goal is goes by who set it last.
func TestAGoalTheOwnerTookOverIsHis(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, _ := ownerSite(t)
			addTestCollaborator(t, h)
			mid := newGoal(t, h, "值班手册", via)
			for i, step := range []struct {
				via  func(*http.Request)
				want int
			}{{via, http.StatusOK}, {viaLocal, http.StatusOK}, {via, http.StatusForbidden}} {
				if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/revise", map[string]any{"goal": "写完值班手册", "reason": "改一下"}, step.via); w.Code != step.want {
					t.Fatalf("%d: %d %s", i, w.Code, w.Body)
				}
			}
		})
	}
}

// A conversation is somebody else's only while it is on record who said all of
// it. Earlier versions wrote nothing down.
func TestAConversationWithUnsignedWordsIsTheOwners(t *testing.T) {
	h, cmds := ownerSite(t)
	_, theirs := says(t, h, cmds, noOwner, "好的", map[string]string{"prompt": "整理值班手册", "cwd": "/work/other"})
	whose := func() reach {
		return may(t.Context(), h, speaker{Name: "cli"}, thing{"thread", string(theirs.ThreadID)})
	}
	if whose() != changes {
		t.Fatal("it is not theirs")
	}
	if _, err := h.store.AppendMessage(t.Context(), domain.Message{ChatID: mustThread(t, h, theirs.ThreadID).ChatID, ThreadID: theirs.ThreadID, SenderType: "user", SenderID: "web", Direction: "inbound", Content: "这句没记是谁说的"}); err != nil {
		t.Fatal(err)
	}
	if whose() != looks {
		t.Fatal("it still is")
	}
}

// Every sentence is signed, however it gets into its conversation.
func TestEverySentenceIsSigned(t *testing.T) {
	want := func(t *testing.T, h *Hub, tid domain.ThreadID, all map[string]string) {
		t.Helper()
		got := signedBy(t, h, tid)
		for words, name := range all {
			if by, said := got[words]; !said || by != name {
				t.Errorf("%q is by %q: %v", words, by, got)
			}
		}
	}
	t.Run("一起发出去的几句", func(t *testing.T) {
		h, cmds := ownerSite(t)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册", "harness": "codex"}, viaLocal)
		first := nextDispatch(t, cmds)
		for _, words := range []string{"看看标题", "看看目录"} {
			if held := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": words, "thread_id": string(first.ThreadID)}, noOwner); !held.Held {
				t.Fatalf("%+v", held)
			}
		}
		finishReply(t, h, first)
		if cmd := nextDispatch(t, cmds); cmd.UserPrompt != "看看标题\n\n看看目录" {
			t.Fatalf("%q", cmd.UserPrompt)
		}
		want(t, h, first.ThreadID, map[string]string{"整理值班手册": theOwner, "看看标题": "cli", "看看目录": "cli"})
	})
	t.Run("停止", func(t *testing.T) {
		h, cmds := ownerSite(t)
		tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaLocal).ThreadID
		nextDispatch(t, cmds)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "/stop", "thread_id": string(tid)}, viaLocal)
		want(t, h, tid, map[string]string{"/stop": theOwner})
	})
	t.Run("Alex 自己答的", func(t *testing.T) {
		h, cmds := ownerSite(t)
		_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "整理值班手册"})
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "/stop", "thread_id": string(his.ThreadID)}, viaLocal)
		want(t, h, his.ThreadID, map[string]string{"/stop": theOwner})
	})
	t.Run("设备太忙退回来的", func(t *testing.T) {
		for name, via := range programs {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, via).ThreadID
			turnedAway(t.Context(), h, nextDispatch(t, cmds).CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "busy"})
			list, err := h.store.Followups(t.Context(), tid)
			if by := map[string]string{"命令行": "cli", "协作者": "principal:ops"}[name]; err != nil || len(list) != 1 || unpack(list[0]).by.Name != by {
				t.Errorf("%s: %+v %v", name, list, err)
			}
		}
	})
	t.Run("群里", func(t *testing.T) {
		h, cmds := ownerSite(t)
		openFeishuGroup(t, h, "oc_group")
		if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_1", ChatID: "oc_group", ChatType: "group", SenderID: "ou_owner", MsgType: "text", Text: "@_user_1 看看日志", IsMention: true}); err != nil {
			t.Fatal(err)
		}
		cmd := nextDispatch(t, cmds)
		for words, by := range signedBy(t, h, cmd.ThreadID) {
			if by != "" {
				t.Errorf("%q is by %q, though anybody there may have said it", words, by)
			}
		}
		if by := worksFor(t.Context(), h, sessionOf(t, h, cmd)); by != (speaker{}) {
			t.Errorf("it works for %+v", by)
		}
	})
}

// A model that carries out what the owner said may add to a turn of his that is
// under way. Where none is, it begins one, and that is not his.
func TestAModelBeginsNothingInHisName(t *testing.T) {
	h, cmds := ownerSite(t)
	_, there := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮"})
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "去那边说一声", "cwd": "/work/other"}, viaLocal)
	here := nextDispatch(t, cmds)
	if _, refused := calls(t, h, here, "alex_session_send", map[string]any{"session_id": there.SessionID, "message": "顺便改一下"}); refused != "" {
		t.Fatal(refused)
	}
	cmd := nextDispatch(t, cmds)
	if cmd.ThreadID != there.ThreadID || cmd.PermissionMode != domain.PermPlan {
		t.Fatalf("mode=%s", cmd.PermissionMode)
	}
	answers(t, h, cmd, "看过了")
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(there.ThreadID)}, viaLocal)
	running := nextDispatch(t, cmds)
	if out, refused := calls(t, h, here, "alex_session_send", map[string]any{"session_id": running.SessionID, "message": "圆角也去掉"}); refused != "" || out["steered"] != true || running.PermissionMode != domain.PermDefault {
		t.Fatalf("%v %s", out, refused)
	}
}

// The alex command shows that it is on his computer. That is not him: a model
// can run it in its own turn.
func TestTheCommandLineDoesNotSpeakForHim(t *testing.T) {
	for name, want := range map[string]string{"本人网页": theOwner, "alex 命令": "cli", "裸请求": "cli", "本人令牌": "cli"} {
		h, cmds := ownerSite(t)
		addBoss(t, h)
		_, his := says(t, h, cmds, viaLocal, "好的", map[string]string{"prompt": "登录页用蓝色按钮"})
		_, cmd := says(t, h, cmds, everybody[name], "好的", map[string]string{"prompt": "把旧的都删了", "thread_id": string(his.ThreadID)})
		if by := signedBy(t, h, his.ThreadID)["把旧的都删了"]; by != want || (cmd.PermissionMode == domain.PermPlan) != (want != theOwner) {
			t.Errorf("%s: it is signed %q and runs with %s", name, by, cmd.PermissionMode)
		}
	}
}

// A step that Alex takes by itself does not carry out what he says just now.
func TestAStepOfAlexsAddsNothingToATurnOfHis(t *testing.T) {
	h, cmds := ownerSite(t)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaLocal)
	own := nextDispatch(t, cmds)
	if _, err := h.Send(t.Context(), SendRequest{Channel: "trigger", Prompt: "看看流水线", CWD: "/work/other", by: speaker{Name: itself}}); err != nil {
		t.Fatal(err)
	}
	out, refused := calls(t, h, nextDispatch(t, cmds), "alex_session_send", map[string]any{"session_id": own.SessionID, "message": "顺便改一下"})
	if refused != "" || out["steered"] == true {
		t.Fatalf("%v %s", out, refused)
	}
	finishReply(t, h, own)
	if cmd := nextDispatch(t, cmds); cmd.UserPrompt != "顺便改一下" || cmd.PermissionMode != domain.PermPlan {
		t.Fatalf("%q mode=%s", cmd.UserPrompt, cmd.PermissionMode)
	}
}

// A conversation they opened under the owner's goal is theirs, and what they do
// there still is his work.
func TestOthersOnlyReadInTheirConversationUnderHisGoal(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			mid := newGoal(t, h, "登录页上线", viaLocal)
			tellGoal(t, h, mid, map[string]any{"instruction": "看看从哪开始", "cwd": hostedRepo}, via)
			first := nextDispatch(t, cmds)
			finishReply(t, h, first)
			theirs := speaker{Name: signedBy(t, h, first.ThreadID)["看看从哪开始"]}
			if may(t.Context(), h, theirs, thing{"thread", string(first.ThreadID)}) != changes {
				t.Fatalf("the conversation is not theirs: %+v", theirs)
			}
			_, cmd := says(t, h, cmds, via, "好的", map[string]string{"prompt": "把按钮改掉", "thread_id": string(first.ThreadID)})
			if first.PermissionMode != domain.PermPlan || cmd.PermissionMode != domain.PermPlan {
				t.Fatalf("mode=%s, then %s", first.PermissionMode, cmd.PermissionMode)
			}
		})
	}
}

// Another executor takes a turn over, and it still is who it was that asked.
func TestAnotherExecutorWorksForTheSame(t *testing.T) {
	h, cmds := ownerSite(t)
	node, err := h.store.GetNode(t.Context(), "nod_test")
	if err == nil {
		node.Harnesses = append(node.Harnesses, domain.NodeHarness{Harness: domain.HarnessCC, Status: "ready", Capabilities: map[string]any{"asks": true}})
		err = h.store.UpsertNode(t.Context(), node)
	}
	if err == nil {
		_, err = h.UpdateModelTier(t.Context(), "workhorse", domain.ModelTier{IsDefault: true, Candidates: []domain.ModelCandidate{{Harness: domain.HarnessCodex}, {Harness: domain.HarnessCC}}})
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.Send(t.Context(), SendRequest{Channel: "trigger", Prompt: "看看流水线", Tier: "workhorse", CWD: hostedRepo, by: speaker{Name: itself}}); err != nil {
		t.Fatal(err)
	}
	cmd := nextDispatch(t, cmds)
	h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionError, Payload: json.RawMessage(`{"error_class":"rate_limit","message":"quota"}`)})
	next := nextDispatch(t, cmds)
	if next.Harness == cmd.Harness || next.PermissionMode != domain.PermDefault {
		t.Fatalf("%s mode=%s", next.Harness, next.PermissionMode)
	}
	if by := worksFor(t.Context(), h, sessionOf(t, h, next)); by.Name != itself {
		t.Fatalf("it works for %+v", by)
	}
}

// A step that Alex takes for the owner writes down what counts as his, and ticks
// off what is on the list for his goal.
func TestAStepOfAlexsIsForTheOwner(t *testing.T) {
	h, cmds := ownerSite(t)
	mid := newGoal(t, h, "登录页上线", viaLocal)
	todo, err := h.store.CreateTask(t.Context(), domain.Task{MissionID: mid, Title: "上线前检查", Status: domain.TaskPending})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Send(t.Context(), SendRequest{Channel: "trigger", Prompt: "看看流水线", CWD: "/work/other", by: speaker{Name: itself}}); err != nil {
		t.Fatal(err)
	}
	cmd := nextDispatch(t, cmds)
	if trust := trustOf(t.Context(), h, sessionOf(t, h, cmd)); trust != domain.TrustDomainOwner {
		t.Errorf("trust=%q", trust)
	}
	if _, refused := calls(t, h, cmd, "alex_task_update", map[string]any{"task_id": todo.ID, "status": "done"}); refused != "" {
		t.Error(refused)
	}
	if _, refused := calls(t, h, cmd, "alex_mission_revise", map[string]any{"mission_id": mid, "goal": "登录页下线", "reason": "改一下"}); !strings.Contains(refused, "目标只有本人能改") {
		t.Errorf("refused=%q", refused)
	}
}

// A tool without a door works for nobody.
func TestAToolWithoutADoorDoesNotWork(t *testing.T) {
	h, _ := ownerSite(t)
	if err := letsTool(t.Context(), h, domain.Session{}, domain.Thread{}, "alex_new_thing", nil); err == nil || !strings.Contains(err.Error(), "alex_new_thing 没有执行") {
		t.Fatal(err)
	}
}

// The goal a tool is about is the one of its conversation if it names none. Who
// asks is told what really keeps him from changing it.
func TestWhyAModelLeavesTheGoalAlone(t *testing.T) {
	revise := map[string]any{"goal": "登录页下线", "reason": "改一下"}
	begin := func(t *testing.T) (*Hub, <-chan protocol.DispatchCommandParams, domain.MissionID, domain.ThreadID) {
		t.Helper()
		h, cmds := ownerSite(t)
		addTestCollaborator(t, h)
		mid := newGoal(t, h, "登录页上线", viaLocal)
		tellGoal(t, h, mid, map[string]any{"instruction": "先看看", "cwd": "/work/other"}, viaLocal)
		cmd := nextDispatch(t, cmds)
		finishReply(t, h, cmd)
		return h, cmds, mid, cmd.ThreadID
	}
	unchanged := func(t *testing.T, h *Hub, mid domain.MissionID) {
		t.Helper()
		if _, rev := latestGoal(t, h, mid); rev.RevisionNo != 1 {
			t.Errorf("%+v", rev)
		}
	}
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds, mid, tid := begin(t)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "改一下目标", "thread_id": string(tid)}, via)
			if _, refused := calls(t, h, nextDispatch(t, cmds), "alex_mission_revise", revise); !strings.Contains(refused, "目标只有本人能改") {
				t.Errorf("refused=%q", refused)
			}
			unchanged(t, h, mid)
		})
	}
	t.Run("本人的话里夹着别人的话", func(t *testing.T) {
		h, cmds, mid, tid := begin(t)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "改一下目标", "thread_id": string(tid)}, viaLocal)
		cmd := nextDispatch(t, cmds)
		h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionStarted, Payload: json.RawMessage(`{"cli_session_ref":"native-1"}`)})
		th := mustThread(t, h, tid)
		more, err := h.store.AppendMessage(t.Context(), domain.Message{ChatID: th.ChatID, ThreadID: tid, SenderType: "user", SenderID: "cli", Direction: "inbound", Content: "改成下线"})
		if err != nil {
			t.Fatal(err)
		}
		noteSpeaker(t.Context(), h, SendRequest{by: speaker{Name: "cli"}}, more.ID)
		if _, refused := calls(t, h, cmd, "alex_mission_revise", revise); !strings.Contains(refused, "不只本人说过话") || strings.Contains(refused, "只有本人能改") {
			t.Errorf("refused=%q", refused)
		}
		unchanged(t, h, mid)
	})
	t.Run("换绑以前的账号", func(t *testing.T) {
		h, cmds, mid, tid := begin(t)
		fromPhone(t, h, "oc_old", "om_1", "接着 "+string(tid)+" 改一下目标")
		cmd := nextDispatch(t, cmds)
		if cmd.ThreadID != tid {
			t.Fatalf("%+v", cmd)
		}
		bindTo(t, h, "ou_new")
		if _, refused := calls(t, h, cmd, "alex_mission_revise", revise); !strings.Contains(refused, "飞书账号已经不是本人绑定的") || strings.Contains(refused, "只有本人能改") {
			t.Errorf("refused=%q", refused)
		}
		if by := worksFor(t.Context(), h, sessionOf(t, h, cmd)); by != (speaker{}) {
			t.Errorf("it works for %+v", by)
		}
		unchanged(t, h, mid)
	})
	t.Run("两个别人一起说的", func(t *testing.T) {
		h, cmds := ownerSite(t)
		addTestCollaborator(t, h)
		mid := newGoal(t, h, "值班手册", noOwner)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册", "cwd": "/work/other"}, noOwner)
		cmd := nextDispatch(t, cmds)
		more, err := h.store.AppendMessage(t.Context(), domain.Message{ChatID: mustThread(t, h, cmd.ThreadID).ChatID, ThreadID: cmd.ThreadID, SenderType: "user", SenderID: "cli", Direction: "inbound", Content: "改成下线"})
		if err != nil {
			t.Fatal(err)
		}
		noteSpeaker(t.Context(), h, SendRequest{by: speaker{Name: "principal:ops"}}, more.ID)
		if _, refused := calls(t, h, cmd, "alex_mission_revise", map[string]any{"mission_id": mid, "goal": "登录页下线", "reason": "改一下"}); !strings.Contains(refused, "目标只有本人能改") {
			t.Errorf("refused=%q", refused)
		}
	})
}

// A registered name without a token is what anybody on this machine can write in
// a request, so it gives no approvals, and neither do the rights of an owner.
func TestANameWithoutATokenProvesNothing(t *testing.T) {
	for _, token := range []string{"", "guess"} {
		h, cmds := ownerSite(t)
		for _, p := range []Principal{{ID: "ops", Role: RoleCollaborator}, {ID: "chief", Role: RoleOwner}} {
			if _, err := h.UpsertPrincipal(t.Context(), Principal{ID: "owner", Role: RoleOwner}, p); err != nil {
				t.Fatal(err)
			}
		}
		via := asPrincipal("ops", token)
		theirs := thingsOf(t, h, cmds, via)
		if w := webCall(t, h, "POST", "/api/v1/approvals/"+theirs["approval"]+"/resolve", map[string]any{"approved": true}, via); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "只有本人能批准或拒绝") {
			t.Errorf("token %q: %d %s", token, w.Code, w.Body)
		}
		if list, err := h.store.ListApprovals(t.Context(), string(domain.ApprovalPending)); err != nil || len(list) != 2 {
			t.Errorf("token %q: something was decided: %+v %v", token, list, err)
		}
		if !throughTheDoor(h, "POST", "/api/v1/threads/"+theirs["thread"]+"/interrupt", via) {
			t.Errorf("token %q: they cannot stop what they began", token)
		}
		chief := func(r *http.Request) { noOwner(r); asPrincipal("chief", token)(r) }
		if throughTheDoor(h, "PATCH", "/api/v1/config", chief) || throughTheDoor(h, "DELETE", "/api/v1/nodes/nod_test", chief) {
			t.Errorf("token %q: the name of an owner is enough", token)
		}
	}
}
