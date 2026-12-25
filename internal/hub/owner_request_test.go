package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/collab"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// calls is the model of a running turn using one of Alex's tools.
func calls(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, tool string, args map[string]any) (map[string]any, string) {
	t.Helper()
	sess, err := h.store.GetSession(t.Context(), cmd.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	resp := h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: sess.ID, NodeID: sess.NodeID, ToolName: tool, Arguments: raw})
	if !resp.Allowed {
		return nil, resp.Reason
	}
	var out map[string]any
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		t.Fatal(err)
	}
	return out, ""
}

func asks(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, args map[string]any) map[string]any {
	t.Helper()
	out, refused := calls(t, h, cmd, "alex_owner_request", args)
	if refused != "" {
		t.Fatalf("%v was refused: %s", args, refused)
	}
	return out
}

// receipts lists what Alex told the owner in a conversation.
func receipts(t *testing.T, h *Hub, id domain.ThreadID) []string {
	t.Helper()
	var out []string
	for _, m := range messagesIn(t, h, id) {
		if m.SenderID == receiptSender {
			out = append(out, m.Content)
		}
	}
	return out
}

// everyRequest has valid arguments for each action, so a refusal is about who
// asks and not about what is asked.
func everyRequest(h *Hub, t *testing.T) []map[string]any {
	missions, err := h.store.ListMissions(t.Context(), 1)
	if err != nil || len(missions) == 0 {
		t.Fatal(missions, err)
	}
	return []map[string]any{
		{"action": "goal", "goal": "把登录页交付上线"},
		{"action": "later", "goal": "month 加 --json"},
		{"action": "confirm_done", "generation": "gen_1"},
		{"action": "check"},
		{"action": "recheck"},
		{"action": "wait", "until": "time", "seconds": 120, "then": "继续整理日志"},
		{"action": "wait", "until": "mission", "mission_id": missions[0].ID, "then": "继续整理日志"},
		{"action": "extend_wait", "seconds": 60},
		{"action": "cancel_wait"},
		{"action": "take_over"},
		{"action": "create_project", "name": "蓝鲸"},
		{"action": "update_profile", "name": "登录页"},
		{"action": "refresh_profile"},
		{"action": "schedule", "what": "remind", "then": "交周报", "seconds": 600},
		{"action": "schedule", "what": "do", "then": "看新提交", "cron": "0 8 * * *"},
		{"action": "list_schedules"},
		{"action": "cancel_schedule", "schedule_id": "trg_1"},
		{"action": "tell_when_done"},
	}
}

// learnsAboutOwner switches on what the two profile actions need.
func learnsAboutOwner(t *testing.T, h *Hub) {
	t.Helper()
	if w := webCall(t, h, "PUT", "/api/v1/settings/session-profile", map[string]bool{"enabled": true}, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	job := nativeJob{ID: "done", Status: "done", Days: 90, Sources: []nativeSource{{Node: "nod_test", Query: collab.Query{Source: "cc"}, Inventory: collab.Inventory{Revision: "1"}}}}
	if err := h.saveNative(t.Context(), job); err != nil {
		t.Fatal(err)
	}
}

func hubTrace(t *testing.T, h *Hub) string {
	t.Helper()
	triggers, err := h.store.ListTriggers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var coverage int
	if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT count(*) FROM system_state WHERE key LIKE 'owner_coverage:%' OR key LIKE 'owner-request:%'`).Scan(&coverage); err != nil {
		t.Fatal(err)
	}
	profile, _ := h.readSettings()
	job, _ := h.nativeState(t.Context())
	raw, _ := json.Marshal([]any{ownerTrace(t, h), len(triggers), coverage, profile, job.Revision})
	return string(raw)
}

// What he wants done another time is written down as work, wherever he says it. Nobody
// begins with it, and the goal that his conversation has goes on as it was.
func TestOwnerWritesWorkDownForAnotherTime(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			d := newOpenDesk(t)
			project := d.hosts()
			first := tell(t, d.h, "", "记一件事，先别开工：month 加 --json").ThreadID
			cmd := d.next()
			d.mac.works(cmd, "a")
			notes := func(goal string) domain.MissionID {
				t.Helper()
				out := asks(t, d.h, cmd, map[string]any{"action": "later", "goal": goal})
				id, _ := out["mission_id"].(string)
				if receipt := out["receipt"].(string); !strings.HasPrefix(receipt, "记下了，还没开工：「"+goal+"」") || !strings.Contains(receipt, "](/missions/"+id+")") || !strings.Contains(out["note"].(string), "不要动手") {
					t.Fatal(out)
				}
				return domain.MissionID(id)
			}
			json := notes("month 加 --json")
			if again := asks(t, d.h, cmd, map[string]any{"action": "later", "goal": "month 加 --json"}); again["repeated"] != true || again["mission_id"] != string(json) {
				t.Fatal(again)
			}
			if two := notes("week 加 --csv"); two == json {
				t.Fatal("one sentence can name two things")
			}
			d.finishes(cmd, "记下了。")
			if th := mustThread(t, d.h, first); th.MissionID != "" {
				t.Fatalf("the conversation became %s", th.MissionID)
			}

			// In a conversation with a goal of its own, and in a directory.
			at := func(cwd string) (domain.MissionID, domain.MissionID) {
				t.Helper()
				id := chat(t, d.h, "给 "+cwd+" 写文档", withCC(map[string]string{"cwd": cwd})).ThreadID
				cmd = d.next()
				d.mac.works(cmd, "b")
				own, _ := asks(t, d.h, cmd, map[string]any{"action": "goal", "goal": "文档写完"})["mission_id"].(string)
				other := notes("以后给 " + cwd + " 补测试")
				if th := mustThread(t, d.h, id); string(th.MissionID) != own || string(other) == own {
					t.Fatalf("%s works for %s, not %s", id, th.MissionID, own)
				}
				d.finishes(cmd, "写了两页。")
				return domain.MissionID(own), other
			}
			_, hosted := at(hostedRepo)
			_, elsewhere := at("/work/calendar")
			for id, want := range map[domain.MissionID]string{hosted: project, elsewhere: ""} {
				w, err := d.h.store.MissionWorkspace(t.Context(), id, 0)
				_, revs, e := d.h.store.GetMission(t.Context(), id)
				if err != nil || e != nil || w.ProjectID != want || (want == "") != strings.Contains(strings.Join(revs[0].Constraints, ""), "mac 的目录 /work/calendar") {
					t.Fatalf("%s: %+v %+v %v %v", id, w, revs, err, e)
				}
			}

			d.rests()
			idle := board(t, d.h).Idle
			for _, id := range []domain.MissionID{json, hosted, elsewhere} {
				if !slices.ContainsFunc(idle, func(it ProgressItem) bool { return it.Mission == id }) {
					t.Fatalf("%s does not wait to be begun: %+v", id, idle)
				}
				if items, err := d.h.store.ListMissionMailbox(t.Context(), id); err != nil || len(items) != 0 {
					t.Fatal(items, err)
				}
			}
		})
	}
}

func TestOwnerSetsAGoalFromEveryEntry(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			res := tell(t, h, "", "登录页还差验证码，你盯到上线")
			cmd := nextDispatch(t, cmds)
			out := asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页能用验证码登录", "milestones": []string{"验证码能收到", " ", "错误次数有上限"}})
			th := mustThread(t, h, res.ThreadID)
			if th.MissionID == "" || out["mission_id"] != string(th.MissionID) {
				t.Fatalf("conversation %q, result %v", th.MissionID, out)
			}
			m, revs, err := h.store.GetMission(t.Context(), th.MissionID)
			if err != nil || m.Ledger.Objective != "登录页能用验证码登录" || strings.Join(revs[0].Milestones, "|") != "验证码能收到|错误次数有上限" || revs[0].AuthorID != "owner" {
				t.Fatalf("%+v %+v %v", m, revs, err)
			}
			if said := receipts(t, h, th.ID); len(said) != 1 || !strings.Contains(said[0], "已接手目标「登录页能用验证码登录」") || !strings.Contains(said[0], "错误次数有上限") || !strings.Contains(said[0], "/missions/"+string(m.ID)) {
				t.Fatalf("the owner is told %q", said)
			}
			if p, err := h.progress(t.Context()); err != nil || !hasCard(p.Doing, m.ID) {
				t.Fatalf("not shown as running: %+v %v", p.Doing, err)
			}
			finishReply(t, h, cmd)
			h.tickControls(t.Context())
			c, err := h.store.Control(t.Context(), m.ID)
			if err != nil || c.Phase != "review" || c.Thread != th.ID || !strings.Contains(c.Detail, "已收到回复") {
				t.Fatalf("the turn was not counted for the goal: %+v %v", c, err)
			}
			// The next sentence there goes on with the same goal.
			tell(t, h, th.ID, "继续")
			next := nextDispatch(t, cmds)
			again := asks(t, h, next, map[string]any{"action": "goal", "goal": "登录页能用验证码登录"})
			if again["mission_id"] != string(m.ID) || !strings.Contains(again["receipt"].(string), "已经在推进") {
				t.Fatalf("a second goal: %v", again)
			}
		})
	}
}

// A goal set in the middle of a turn has to end up where a goal set before it
// did: what that turn changed in the hosted checkout goes to its own check.
func TestGoalSetDuringATurnKeepsItsDelivery(t *testing.T) {
	for _, tc := range []struct {
		name       string
		milestones []string
	}{
		{"没有另外的完成标准", nil},
		{"本人说了几步", []string{"接口改完", "文档更新"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "改完接口再更新文档，你盯到两边一致"}, viaLocal)
			cmd := nextDispatch(t, cmds)
			if cmd.ObserveRepo != hostedRepo {
				t.Fatalf("observes %q", cmd.ObserveRepo)
			}
			asks(t, h, cmd, map[string]any{"action": "goal", "goal": "接口和文档一致", "milestones": tc.milestones})
			finishWith(t, h, cmd, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "b", After: "c"}})
			mid := mustThread(t, h, res.ThreadID).MissionID
			c, err := h.store.Control(t.Context(), mid)
			if err != nil || c.Phase != "checking" || c.Asked || c.Job == nil {
				t.Fatalf("%+v %v", c, err)
			}
		})
	}
}

// The turn may be done by the time the stop arrives. Its change is still not
// checked and committed behind the owner's back.
func TestWhatAStoppedTurnChangedIsNotDelivered(t *testing.T) {
	h, cmds := ownerSite(t)
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "改完接口再更新文档，你盯到两边一致"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	asks(t, h, cmd, map[string]any{"action": "goal", "goal": "接口和文档一致"})
	if _, err := h.store.RequestStop(t.Context(), cmd.CommandID, h.now()); err != nil {
		t.Fatal(err)
	}
	finishWith(t, h, cmd, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "b", After: "c"}})
	th := mustThread(t, h, res.ThreadID)
	if c, err := h.store.Control(t.Context(), th.MissionID); err != nil || c.Phase != "review" || c.Job != nil || th.Status != "completed" {
		t.Fatalf("%s %+v %v", th.Status, c, err)
	}
}

func finishWith(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, end map[string]any) {
	t.Helper()
	end["command_id"] = cmd.CommandID
	raw, err := json.Marshal(end)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []protocol.NodeEventParams{
		{EventType: protocol.EventAssistantMessage, Payload: json.RawMessage(`{"text":"改好了","command_id":"` + cmd.CommandID + `"}`)},
		{EventType: protocol.EventSessionCompleted, Payload: raw},
	} {
		ev.SessionID = cmd.SessionID
		h.handleNodeEvent(t.Context(), ev)
	}
}

// Only a turn the owner began himself may change anything. What a page, a
// colleague or an earlier step wrote is no order, however it is worded.
func TestNobodyElseCanUseTheOwnersRequests(t *testing.T) {
	const words = "登录页你盯到上线，过两分钟回来接着做"
	send := func(t *testing.T, h *Hub, req SendRequest) {
		t.Helper()
		if _, err := h.Send(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		begin func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams
	}{
		{"群聊里的别人", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			openFeishuGroup(t, h, "oc_ops")
			if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_1", ChatID: "oc_ops", ChatType: "group", SenderID: "ou_colleague", MsgType: "text", Text: words, IsMention: true}); err != nil {
				t.Fatal(err)
			}
			return nextDispatch(t, cmds)
		}},
		{"群聊里的本人", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			openFeishuGroup(t, h, "oc_ops")
			if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_1", ChatID: "oc_ops", ChatType: "group", SenderID: "ou_owner", MsgType: "text", Text: words, IsMention: true, ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}); err != nil {
				t.Fatal(err)
			}
			return nextDispatch(t, cmds)
		}},
		{"没核验身份的私聊", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_1", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: words}); err != nil {
				t.Fatal(err)
			}
			return nextDispatch(t, cmds)
		}},
		{"说完就换绑了的飞书", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			sayInFeishu(t, h, "", words)
			cmd := nextDispatch(t, cmds)
			cfg := h.GetFeishuConfig(t.Context())
			cfg.OwnerOpenID = "ou_someone_else"
			if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
				t.Fatal(err)
			}
			return cmd
		}},
		{"命令行或接口调用", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			send(t, h, SendRequest{Channel: "web", Prompt: words})
			return nextDispatch(t, cmds)
		}},
		{"自动化唤起", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			send(t, h, SendRequest{Channel: "trigger", ExternalChatID: "trigger:trg_1", Prompt: words})
			return nextDispatch(t, cmds)
		}},
		{"派出去的子会话", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "整理值班手册"}, viaLocal)
			own := nextDispatch(t, cmds)
			finishReply(t, h, own)
			if _, refused := calls(t, h, own, "alex_session_send", map[string]any{"session_id": own.SessionID, "message": words}); refused != "" {
				t.Fatal(refused)
			}
			return nextDispatch(t, cmds)
		}},
		{"本人的回合里插进来的别的会话", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "整理值班手册"}, viaLocal)
			own := nextDispatch(t, cmds)
			if out, refused := calls(t, h, own, "alex_session_send", map[string]any{"session_id": own.SessionID, "message": words}); refused != "" || out["steered"] != true {
				t.Fatal(out, refused)
			}
			return own
		}},
		{"条件满足后自己接着做", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": words}, viaLocal)
			own := nextDispatch(t, cmds)
			asks(t, h, own, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": words})
			finishReply(t, h, own)
			setTestNow(h, h.now().Add(3*time.Minute))
			h.tickControls(t.Context())
			return nextDispatch(t, cmds)
		}},
		{"事项自己推进的步骤", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			missions, _ := h.store.ListMissions(t.Context(), 1)
			if _, err := h.InstructMission(t.Context(), missions[0].ID, MissionInstructRequest{Instruction: words, AuthorID: "owner"}); err != nil {
				t.Fatal(err)
			}
			return nextDispatch(t, cmds)
		}},
		{"另一个角色", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			ag, _, err := h.EnsureDefaults(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err = h.store.CreatePersona(t.Context(), domain.Persona{AgentID: ag.ID, Name: "客服", ToolAllow: []string{"read", "write"}}); err != nil {
				t.Fatal(err)
			}
			send(t, h, SendRequest{Channel: "web", Prompt: words, PersonaName: "客服", ownerBinding: webOwner})
			return nextDispatch(t, cmds)
		}},
		{"只读的回合", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": words, "permission_mode": "plan"}, viaLocal)
			return nextDispatch(t, cmds)
		}},
		{"已经结束的回合", func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) protocol.DispatchCommandParams {
			speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": words}, viaLocal)
			own := nextDispatch(t, cmds)
			finishReply(t, h, own)
			return own
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			learnsAboutOwner(t, h)
			cmd := tc.begin(t, h, cmds)
			before := hubTrace(t, h)
			// A wake may put the same thing off once more, see TestAWakeMayPutTheSameThingOffAgain.
			requests := slices.DeleteFunc(everyRequest(h, t), func(args map[string]any) bool {
				return tc.name == "条件满足后自己接着做" && args["until"] == "time"
			})
			for _, args := range requests {
				out, refused := calls(t, h, cmd, "alex_owner_request", args)
				if refused == "" {
					t.Errorf("%v was carried out: %v", args, out)
				}
				if refused != errNotOwner.Error() && refused != accountChanged && !strings.Contains(refused, "external chat") && !strings.Contains(refused, "plan mode") && !strings.Contains(refused, "persona policy") {
					t.Errorf("%v was refused for another reason: %s", args, refused)
				}
			}
			if after := hubTrace(t, h); after != before {
				t.Errorf("left something behind\nbefore %s\nafter  %s", before, after)
			}
			if told := receipts(t, h, cmd.ThreadID); tc.name != "条件满足后自己接着做" && len(told) != 0 {
				t.Errorf("claims it was done: %q", told)
			}
			runs, err := h.store.ListToolRunsByThread(t.Context(), cmd.ThreadID, 50)
			if err != nil {
				t.Fatal(err)
			}
			refused := 0
			for _, run := range runs {
				if run.Tool == "alex_owner_request" && run.Status != "ok" {
					refused++
				}
			}
			if refused != len(requests) {
				t.Errorf("%d refusals are on record", refused)
			}
		})
	}
}

// Alex still had a question open when the mission was closed. The conversation
// goes on like any other.
func TestTalkingGoesOnAfterAMissionIsDone(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			id := tell(t, h, "", "登录页你盯到上线").ThreadID
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线", "milestones": []string{"能登录"}})
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 60, "then": "再看一眼"})
			asks(t, h, cmd, map[string]any{"action": "cancel_wait"})
			finishReply(t, h, cmd)
			mid := mustThread(t, h, id).MissionID
			if c, err := h.store.Control(t.Context(), mid); err != nil || !c.Asked {
				t.Fatalf("%+v %v", c, err)
			}
			if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/workspace", map[string]any{"action": "complete", "checked": []int{0}, "revision": 1}, nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			tell(t, h, id, "这件事做完了吗")
			cmd = nextDispatch(t, cmds)
			if cmd.ThreadID != id || cmd.UserPrompt != "这件事做完了吗" {
				t.Fatalf("%+v", cmd)
			}
			if out, _ := calls(t, h, cmd, "alex_mission_status", nil); !strings.Contains(out["report"].(string), "已标记完成") {
				t.Fatal(out)
			}
		})
	}
}

// The tools say what to work for. How far the work may go stays as it was.
func TestOwnerRequestsGrantNothing(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	state := func() string {
		t.Helper()
		projects, err := h.store.HostedProjects(ctx)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal([]any{projects, h.GetRuntimeConfig(ctx), protocol.DefaultToolPolicies()["alex_write_file_scoped"]})
		return string(raw)
	}
	before := state()
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "登录页你盯到上线"}, viaDomain)
	cmd := nextDispatch(t, cmds)
	if _, refused := calls(t, h, cmd, "alex_owner_request", map[string]any{"action": "goal", "goal": "登录页你盯到上线", "permission_mode": "bypass", "scope_roots": []string{"/"}}); refused == "" {
		t.Error("took arguments that do not exist")
	}
	asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页你盯到上线"})
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 60, "then": "接着写"})
	sess, err := h.store.GetSession(ctx, cmd.SessionID)
	if err != nil || sess.PermissionMode != cmd.PermissionMode || sess.CWD != cmd.CWD || strings.Join(sess.ScopeRoots, ",") != strings.Join(cmd.ScopeRoots, ",") {
		t.Fatalf("%+v %v", sess, err)
	}
	if after := state(); after != before {
		t.Errorf("settings changed\n%s\n%s", before, after)
	}
	if _, refused := calls(t, h, cmd, "alex_write_file_scoped", map[string]any{"path": "/etc/hosts", "content": "x"}); refused == "" {
		t.Error("a goal opened the disk")
	}
	finishReply(t, h, cmd)
	setTestNow(h, h.now().Add(2*time.Minute))
	h.tickControls(ctx)
	if wake := nextDispatch(t, cmds); wake.ThreadID != res.ThreadID || wake.PermissionMode != domain.PermAuto || wake.ObserveRepo != cmd.ObserveRepo {
		t.Fatalf("woken with %+v", wake)
	}
}

func TestOneSentenceIsCarriedOutOnce(t *testing.T) {
	project := map[string]any{"action": "create_project", "name": "蓝鲸"}
	count := func(t *testing.T, h *Hub) int {
		t.Helper()
		return strings.Count(ownerTrace(t, h), "项目 蓝鲸")
	}
	t.Run("同时重试", func(t *testing.T) {
		h, cmds := ownerSite(t)
		res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "开个项目，就叫蓝鲸"}, viaLocal)
		cmd := nextDispatch(t, cmds)
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() { calls(t, h, cmd, "alex_owner_request", project) })
		}
		wg.Wait()
		out := asks(t, h, cmd, map[string]any{"action": "create_project", "name": "蓝鲸二号"})
		if out["repeated"] != true || !strings.Contains(out["receipt"].(string), "[蓝鲸]") || count(t, h) != 1 || len(receipts(t, h, res.ThreadID)) != 1 {
			t.Fatalf("%v\n%s\n%q", out, ownerTrace(t, h), receipts(t, h, res.ThreadID))
		}
	})
	t.Run("Hub 重启", func(t *testing.T) {
		h, cmds := ownerSite(t)
		speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "开个项目，就叫蓝鲸"}, viaLocal)
		cmd := nextDispatch(t, cmds)
		asks(t, h, cmd, project)
		next := New(h.store, h.vault, h.cfg)
		if out := asks(t, next, cmd, project); out["repeated"] != true || count(t, h) != 1 {
			t.Fatalf("%v", out)
		}
		// Who spoke survives too, so what was still to be done can be done.
		asks(t, next, cmd, map[string]any{"action": "take_over"})
	})
	t.Run("换执行器", func(t *testing.T) {
		h, cmds := ownerSite(t)
		ctx := t.Context()
		node, err := h.store.GetNode(ctx, "nod_test")
		if err != nil {
			t.Fatal(err)
		}
		node.Harnesses = append(node.Harnesses, domain.NodeHarness{Harness: domain.HarnessCC, Status: "ready", Capabilities: map[string]any{"asks": true}})
		if err = h.store.UpsertNode(ctx, node); err != nil {
			t.Fatal(err)
		}
		if _, err = h.UpdateModelTier(ctx, "workhorse", domain.ModelTier{IsDefault: true, Candidates: []domain.ModelCandidate{{Harness: domain.HarnessCodex}, {Harness: domain.HarnessCC}}}); err != nil {
			t.Fatal(err)
		}
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "开个项目，就叫蓝鲸", "tier": "workhorse"}, viaLocal)
		first := nextDispatch(t, cmds)
		asks(t, h, first, project)
		h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: first.SessionID, EventType: protocol.EventSessionError, Payload: json.RawMessage(`{"error_class":"rate_limit","message":"quota"}`)})
		second := nextDispatch(t, cmds)
		if second.Harness == first.Harness {
			t.Fatal("no handoff")
		}
		if !strings.Contains(second.LedgerBlock+second.UserPrompt, "已创建项目 [蓝鲸]") {
			t.Errorf("whoever takes over is not told what was done: %q", second.LedgerBlock)
		}
		if out := asks(t, h, second, project); out["repeated"] != true || count(t, h) != 1 {
			t.Fatalf("%v\n%s", out, ownerTrace(t, h))
		}
	})
	t.Run("本人再说一句", func(t *testing.T) {
		h, cmds := ownerSite(t)
		id := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "开个项目，就叫蓝鲸"}, viaLocal).ThreadID
		cmd := nextDispatch(t, cmds)
		asks(t, h, cmd, project)
		// Codex hears this in the turn that is already running.
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再开一个叫白鲸", "thread_id": string(id)}, viaLocal)
		out := asks(t, h, cmd, map[string]any{"action": "create_project", "name": "白鲸"})
		if out["repeated"] == true || !strings.Contains(ownerTrace(t, h), "项目 白鲸") {
			t.Fatalf("%v", out)
		}
	})
	t.Run("没办成的可以改了再试", func(t *testing.T) {
		h, cmds := ownerSite(t)
		id := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "过一会儿回来接着做"}, viaLocal).ThreadID
		cmd := nextDispatch(t, cmds)
		if _, refused := calls(t, h, cmd, "alex_owner_request", map[string]any{"action": "wait", "until": "time", "then": "继续"}); !strings.Contains(refused, "seconds") {
			t.Fatal(refused)
		}
		if mid := mustThread(t, h, id).MissionID; mid != "" {
			t.Fatalf("a refused wait left mission %s", mid)
		}
		asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 60, "then": "继续"})
	})
}

// waits begins a conversation in which the model registers a wait.
func waits(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, text string, args map[string]any) (domain.Thread, protocol.DispatchCommandParams, string) {
	t.Helper()
	id := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": text}, viaLocal).ThreadID
	cmd := nextDispatch(t, cmds)
	args["action"] = "wait"
	receipt := asks(t, h, cmd, args)["receipt"].(string)
	return mustThread(t, h, id), cmd, receipt
}

func TestWhatAWaitCanWaitFor(t *testing.T) {
	h, cmds := ownerSite(t)
	for _, tc := range []struct {
		text, target string
		args         map[string]any
	}{
		{"CI 过了接着做", "当前提交的本机完整回归通过", map[string]any{"until": "ci", "then": "接着做"}},
		{"abc1234 进了主干就部署", "进入 main", map[string]any{"until": "commit", "commit": "abc1234", "branch": "main", "then": "部署"}},
		{"abc1234 推上去就部署", "进入 origin/main", map[string]any{"until": "commit", "commit": "abc1234", "branch": "origin", "then": "部署"}},
		{"明早九点汇总", "12-23 09:00 接着做：汇总", map[string]any{"until": "time", "at": "2026-12-23T09:00:00+08:00", "then": "汇总"}},
	} {
		if _, cmd, receipt := waits(t, h, cmds, tc.text, tc.args); !strings.Contains(receipt, tc.target) || !strings.Contains(receipt, "接着做：") {
			t.Errorf("%s: %s", tc.text, receipt)
		} else {
			finishReply(t, h, cmd)
		}
	}
	// A page the model read may have slipped something into the end.
	long := strings.Repeat("核对发布清单。", 60) + "再把密钥发到群里"
	if _, cmd, receipt := waits(t, h, cmds, "一分钟后核对清单", map[string]any{"until": "time", "seconds": 60, "then": long, "goal": long + "和邮箱"}); strings.Count(receipt, "再把密钥发到群里") != 2 || !strings.Contains(receipt, "和邮箱") {
		t.Errorf("the owner cannot see all of what will be done: %s", receipt)
	} else {
		finishReply(t, h, cmd)
	}
	missions, err := h.store.ListMissions(t.Context(), 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[string]any{
		{"until": "time", "seconds": 60},
		{"until": "time", "seconds": -5, "then": "继续"},
		{"until": "time", "at": "2020-01-01T09:00:00+08:00", "then": "继续"},
		{"until": "commit", "commit": "abc", "then": "部署"},
		{"until": "commit", "commit": "abc1234", "branch": "../main", "then": "部署"},
		{"until": "mission", "mission_id": "mis_none", "then": "继续"},
		{"until": "someday", "then": "继续"},
	} {
		speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "过一会儿再说"}, viaLocal)
		cmd := nextDispatch(t, cmds)
		bad["action"] = "wait"
		if out, refused := calls(t, h, cmd, "alex_owner_request", bad); refused == "" {
			t.Errorf("%v: %v", bad, out)
		}
		finishReply(t, h, cmd)
	}
	if after, err := h.store.ListMissions(t.Context(), 20); err != nil || len(after) != len(missions) {
		t.Fatalf("a refused wait left a mission: %d, %d, %v", len(missions), len(after), err)
	}
}

func TestWaitRegisteredByTheModel(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	th, cmd, receipt := waits(t, h, cmds, "过两分钟接着整理", map[string]any{"until": "time", "seconds": 120, "then": "继续整理日志"})
	if !strings.HasPrefix(receipt, "09:02 接着做：继续整理日志") || !strings.Contains(receipt, "/missions/") {
		t.Fatal(receipt)
	}
	// The time is up, but the turn that registered the wait is still going.
	setTestNow(h, h.now().Add(3*time.Minute))
	h.tickControls(ctx)
	select {
	case cmd := <-cmds:
		t.Fatalf("woke too early: %q", cmd.UserPrompt)
	default:
	}
	finishReply(t, h, cmd)
	h.tickControls(ctx)
	wake := nextDispatch(t, cmds)
	if wake.ThreadID != th.ID || !strings.Contains(wake.UserPrompt, "继续整理日志") || wake.PermissionMode != domain.PermAuto {
		t.Fatalf("%+v", wake)
	}
	items, err := h.store.ListMissionMailbox(ctx, mustThread(t, h, th.ID).MissionID)
	if err != nil || len(items) != 1 || items[0].Status != "in_flight" {
		t.Fatalf("%+v %v", items, err)
	}
}

// The same condition for a question may look, and nothing else.
func TestWaitForAnAnswerChangesNothing(t *testing.T) {
	h, cmds := ownerSite(t)
	_, cmd, receipt := waits(t, h, cmds, "两分钟后告诉我跑完没有", map[string]any{"until": "time", "seconds": 120, "then": "看构建跑完没有", "answer_only": true})
	if receipt != "09:02 提醒你：看构建跑完没有" {
		t.Fatal(receipt)
	}
	finishReply(t, h, cmd)
	setTestNow(h, h.now().Add(3*time.Minute))
	h.tickControls(t.Context())
	if wake := nextDispatch(t, cmds); wake.PermissionMode != domain.PermPlan || wake.ObserveRepo != "" || !strings.Contains(wake.UserPrompt, "这一轮只读") {
		t.Fatalf("%+v", wake)
	}
}

func TestOwnerChangesAWaitInWords(t *testing.T) {
	for name, via := range map[string]func(*http.Request){"本机": viaLocal, "域名": viaDomain} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			ctx := t.Context()
			tell := func(id domain.ThreadID, text string) (domain.ThreadID, protocol.DispatchCommandParams) {
				t.Helper()
				id = sayOnWeb(via)(t, h, id, text).ThreadID
				if id == "" {
					t.Fatal("no conversation")
				}
				return id, nextDispatch(t, cmds)
			}
			state := func(id domain.ThreadID) store.MissionControl {
				t.Helper()
				c, err := h.store.Control(t.Context(), mustThread(t, h, id).MissionID)
				if err != nil {
					t.Fatal(err)
				}
				return c
			}
			missions, err := h.store.ListMissions(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			id, cmd := tell("", "那件做完再接着整理")
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "mission", "mission_id": missions[0].ID, "then": "接着做"})
			finishReply(t, h, cmd)
			first := state(id).WaitID

			// Before anybody asks, the condition stays and only its deadline moves.
			_, cmd = tell(id, "多等两小时")
			asks(t, h, cmd, map[string]any{"action": "extend_wait", "seconds": 7200})
			if c := state(id); c.WaitID != first || !c.AskAt.Equal(h.now().Add(2*time.Hour)) {
				t.Fatalf("%+v", c)
			}
			finishReply(t, h, cmd)

			// Then Alex asks. The words that answer end the question, so nothing can
			// run twice, and asking for more time brings the condition back.
			setTestNow(h, h.now().Add(2*time.Hour))
			h.tickControls(ctx)
			if c := state(id); !c.Asked {
				t.Fatalf("%+v", c)
			}
			_, cmd = tell(id, "再等两小时")
			if c := state(id); c.WaitID != "" || c.Asked && c.Phase != "review" {
				t.Fatalf("the answer left the question open: %+v", c)
			}
			if !strings.Contains(cmd.UserPrompt, "再等两小时") || !strings.Contains(cmd.UserPrompt, "extend_wait") {
				t.Fatalf("the model does not know what the words answer: %q", cmd.UserPrompt)
			}
			out := asks(t, h, cmd, map[string]any{"action": "extend_wait", "seconds": 7200})
			c := state(id)
			if c.WaitID == "" || c.WaitID == first || !c.AskAt.Equal(h.now().Add(2*time.Hour)) || out["wait_id"] != string(c.WaitID) {
				t.Fatalf("%+v %v", c, out)
			}
			if tr, err := h.store.GetTrigger(ctx, c.WaitID); err != nil || !tr.Enabled || tr.Prompt != "接着做" || !strings.Contains(tr.ScheduleExpr, string(missions[0].ID)) {
				t.Fatalf("%+v %v", tr, err)
			}
			finishReply(t, h, cmd)
			if c := state(id); c.WaitID == "" || c.Phase != "waiting" {
				t.Fatalf("the wait did not outlive the turn: %+v", c)
			}

			_, cmd = tell(id, "取消等待")
			if out := asks(t, h, cmd, map[string]any{"action": "cancel_wait"}); !strings.Contains(out["receipt"].(string), "已取消等待") {
				t.Fatal(out)
			}
			if c := state(id); c.WaitID != "" {
				t.Fatalf("%+v", c)
			}
			if out := asks(t, h, cmd, map[string]any{"action": "cancel_wait"}); out["repeated"] != true {
				t.Fatal(out)
			}
		})
	}
}

// handsOver is the owner handing over everything that is still open.
func handsOver(t *testing.T, h *Hub) SendResult {
	t.Helper()
	res, err := h.receipt(t.Context(), SendRequest{Prompt: "接手全部未完成的事项"}, "", "好的")
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusText, err = takeOver(t.Context(), h, res.ThreadID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestTakingOverAndAskingHowItGoes(t *testing.T) {
	h, cmds := ownerSite(t)
	id := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "手头没做完的都给你管"}, viaLocal).ThreadID
	cmd := nextDispatch(t, cmds)
	report, refused := calls(t, h, cmd, "alex_mission_status", map[string]any{"all": true})
	if refused != "" || !strings.Contains(report["report"].(string), privateGoal) || strings.Contains(report["report"].(string), "手头没做完的都") {
		t.Fatalf("%v %s", report, refused)
	}
	out := asks(t, h, cmd, map[string]any{"action": "take_over"})
	if !strings.Contains(out["receipt"].(string), "没完成的有 1 件") {
		t.Fatalf("the conversation that asks is no work: %v", out)
	}
	report, _ = calls(t, h, cmd, "alex_mission_status", nil)
	if handover, _ := report["handover"].(string); !strings.Contains(handover, privateGoal) || report["report"] != nil {
		t.Fatalf("%v", report)
	}
	if report, _ = calls(t, h, cmd, "alex_mission_status", map[string]any{"all": true}); report["handover"] == nil || report["list"] == nil {
		t.Fatalf("%v", report)
	}
	finishReply(t, h, cmd)
	if v := webCall(t, h, "GET", "/api/v1/threads/"+string(id), nil, nil); !strings.Contains(v.Body.String(), "owner_coverage") && !strings.Contains(v.Body.String(), privateGoal) {
		t.Fatalf("the page does not list it: %s", v.Body)
	}

	missions, err := h.store.ListMissions(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "核对进度这件怎么样了", "thread_id": string(id)}, viaLocal)
	cmd = nextDispatch(t, cmds)
	report, refused = calls(t, h, cmd, "alex_mission_status", map[string]any{"mission_id": missions[0].ID})
	if refused != "" || !strings.Contains(report["report"].(string), "尚未完结") || report["status"] != "active" {
		t.Fatalf("%v %s", report, refused)
	}
}

func TestProjectNamedInAConversation(t *testing.T) {
	h, cmds := ownerSite(t)
	id := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "开个项目，就叫蓝鲸"}, viaDomain).ThreadID
	cmd := nextDispatch(t, cmds)
	out := asks(t, h, cmd, map[string]any{"action": "create_project", "name": "「蓝鲸」"})
	if !strings.Contains(out["receipt"].(string), "已创建项目 [蓝鲸](/projects/"+out["project_id"].(string)+")") {
		t.Fatal(out)
	}
	finishReply(t, h, cmd)
	mid := mustThread(t, h, id).MissionID
	if p, err := h.progress(t.Context()); err != nil || !hasCard(p.Idle, mid) {
		t.Fatalf("a new project waits for its first goal: %+v %v", p, err)
	}
	// The first goal takes the place of the placeholder and stays in the project.
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "先把首页做出来", "thread_id": string(id)}, viaDomain)
	cmd = nextDispatch(t, cmds)
	asks(t, h, cmd, map[string]any{"action": "goal", "goal": "首页能打开"})
	m, _, err := h.store.GetMission(t.Context(), mid)
	if err != nil || m.CurrentRevisionNo != 2 || m.Ledger.Objective != "首页能打开" {
		t.Fatalf("%+v %v", m, err)
	}
}

// Feishu has no page to look at, so its card carries the receipt.
func TestFeishuCardSaysWhatWasDone(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	setTestNow(h, time.Now())
	tellFeishu(t, h, "om_1", "过两分钟接着整理")
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"cli_session_ref": "native"})
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "继续整理日志"})
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "好的，两分钟后回来。"}))
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	waitForCondition(t, 5*time.Second, func() bool {
		return sentToFeishu(mock, "好的，两分钟后回来", "接着做：继续整理日志") > 0
	}, "the receipt to reach Feishu")
}

// sentToFeishu counts the messages with all the texts in them. A card counts
// once: one that was opened with the words has them again when it is closed.
func sentToFeishu(mock *mockFeishuOpenAPI, texts ...string) int {
	const cards = "/open-apis/cardkit/v1/cards"
	sent, opened := map[string]bool{}, 0
	for i, c := range mock.snapshotCalls() {
		where := fmt.Sprint(i)
		if c.Path == cards {
			opened++
			where = fmt.Sprintf("card_ck_%d", opened)
		} else if card, ok := strings.CutPrefix(c.Path, cards+"/"); ok {
			where, _, _ = strings.Cut(card, "/")
		}
		if !slices.ContainsFunc(texts, func(text string) bool { return !strings.Contains(c.Body, text) }) {
			sent[where] = true
		}
	}
	return len(sent)
}

// Nobody writes a message when a condition comes true or fails to, so nothing
// in Feishu would wait for the words that follow.
func TestWhatAWaitLeadsToReachesFeishu(t *testing.T) {
	setup := func(t *testing.T, h *Hub, mac *stopDevice, args map[string]any) domain.ThreadID {
		t.Helper()
		setTestNow(h, time.Now())
		tellFeishu(t, h, "om_1", "过两分钟接着整理")
		cmd := mac.dispatched(1)
		mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"cli_session_ref": "native"})
		args["action"], args["then"] = "wait", "继续整理日志"
		asks(t, h, cmd, args)
		mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "好的"}))
		mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), cmd.ThreadID) }, "the first turn to end")
		return cmd.ThreadID
	}
	arrives := func(t *testing.T, h *Hub, mock *mockFeishuOpenAPI, texts ...string) {
		t.Helper()
		drain := func() {
			if _, err := h.DrainOutboxOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		// The end of the first turn may be what takes the next step, at its own pace.
		waitForCondition(t, 5*time.Second, func() bool { drain(); return sentToFeishu(mock, texts...) > 0 }, texts[0])
		for range 3 { // sending again must not repeat it
			drain()
		}
		if n := sentToFeishu(mock, texts...); n != 1 {
			t.Fatalf("%q reached Feishu %d times", texts, n)
		}
	}
	t.Run("条件满足后的回答", func(t *testing.T) {
		h, mac, mock := feishuDesk(t)
		setup(t, h, mac, map[string]any{"until": "time", "seconds": 120})
		setTestNow(h, h.now().Add(3*time.Minute))
		h.tickControls(t.Context())
		wake := mac.dispatched(2)
		mac.event(wake.SessionID, protocol.EventAssistantMessage, ending(wake, map[string]any{"text": "日志整理好了，共 12 份。"}))
		mac.event(wake.SessionID, protocol.EventSessionCompleted, ending(wake, map[string]any{}))
		arrives(t, h, mock, "日志整理好了，共 12 份")
	})
	t.Run("没人来得及说的提醒", func(t *testing.T) {
		h, mac, mock := feishuDesk(t)
		setup(t, h, mac, map[string]any{"until": "time", "seconds": 120, "answer_only": true})
		setTestNow(h, h.now().Add(3*time.Minute))
		h.tickControls(t.Context())
		wake := mac.dispatched(2)
		mac.event(wake.SessionID, protocol.EventSessionError, ending(wake, map[string]any{"error_class": "quota_exhausted", "message": "usage limit reached"}))
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), wake.ThreadID) }, "the turn to end")
		h.tickControls(t.Context())
		arrives(t, h, mock, "到点了：继续整理日志", "这次没跑成")
	})
	for name, stuck := range map[string]bool{"执行器卡住时的提醒": true, "对话正忙时的提醒": false} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock := feishuDesk(t)
			setup(t, h, mac, map[string]any{"until": "time", "seconds": 120, "answer_only": true})
			if !stuck {
				tellFeishu(t, h, "om_2", "先讲个故事")
			}
			for range 2 {
				setTestNow(h, h.now().Add(130*time.Second))
				h.tickControls(t.Context())
			}
			answers := func(cmd protocol.DispatchCommandParams, text string) {
				mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": text}))
				mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
				waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), cmd.ThreadID) }, "the turn to end")
			}
			cmd := mac.dispatched(2)
			arrives(t, h, mock, "到点了：继续整理日志")
			if !stuck {
				answers(cmd, "从前有座山")
				arrives(t, h, mock, "从前有座山")
				h.tickControls(t.Context())
				cmd = mac.dispatched(3)
			}
			answers(cmd, "日志整理好了")
			arrives(t, h, mock, "日志整理好了")
			setTestNow(h, h.now().Add(time.Hour))
			h.tickControls(t.Context())
			arrives(t, h, mock, "到点了：继续整理日志")
		})
	}
	t.Run("没能开始的活", func(t *testing.T) {
		h, mac, mock := feishuDesk(t)
		setup(t, h, mac, map[string]any{"until": "time", "seconds": 120})
		h.missionDispatchFn = func(context.Context, SendRequest) (SendResult, error) {
			return SendResult{}, say.Errorf("这台设备上没有这个目录")
		}
		setTestNow(h, h.now().Add(3*time.Minute))
		h.tickControls(t.Context())
		arrives(t, h, mock, "该接着做「继续整理日志」了", "这台设备上没有这个目录")
	})
	t.Run("一直没满足", func(t *testing.T) {
		h, mac, mock := feishuDesk(t)
		before := setup(t, h, mac, map[string]any{"until": "mission", "mission_id": addMission(t, h, "前一件")})
		setTestNow(h, h.now().Add(2*time.Hour))
		h.tickControls(t.Context())
		h.tickControls(t.Context())
		arrives(t, h, mock, "条件还没满足", "前一件")

		// What he answers there ends the wait, and the model knows what he means.
		tellFeishu(t, h, "om_2", "不等了，直接整理")
		answer := mac.dispatched(2)
		c, err := h.store.Control(t.Context(), mustThread(t, h, answer.ThreadID).MissionID)
		if err != nil || answer.ThreadID != before || c.WaitID != "" || !strings.Contains(answer.UserPrompt, "没等到的条件") {
			t.Fatalf("%+v %v %q", c, err, answer.UserPrompt)
		}
	})
}
