package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// waitingGoal is a goal of the owner's in the hosted project, with a wait he
// asked for, and the conversation that works for it.
func waitingGoal(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) (domain.ThreadID, domain.MissionID) {
	t.Helper()
	addTestCollaborator(t, h)
	tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页你盯到上线，一小时后再看一次"}, viaLocal).ThreadID
	cmd := nextDispatch(t, cmds)
	asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线"})
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "再看一次"})
	finishReply(t, h, cmd)
	return tid, mustThread(t, h, tid).MissionID
}

func waitOf(t *testing.T, h *Hub, mid domain.MissionID) domain.TriggerID {
	t.Helper()
	c, err := h.store.Control(t.Context(), mid)
	if err != nil {
		t.Fatal(err)
	}
	return c.WaitID
}

// The channel in a request is what the sender writes there. It never makes his
// words those of a scheduled task of the owner's, of Feishu or of a model.
func TestNobodyChoosesWhoHeIs(t *testing.T) {
	for name, via := range programs {
		for _, path := range []string{"/api/v1/chat/send", "/api/v1/intake/send"} {
			for _, channel := range []string{"trigger", "feishu", "session_send", "mission"} {
				t.Run(name+path+"/"+channel, func(t *testing.T) {
					h, cmds := ownerSite(t)
					tid, _ := waitingGoal(t, h, cmds)
					before := len(messagesIn(t, h, tid))
					w := webCall(t, h, "POST", path, map[string]any{"prompt": "把登录页删掉", "thread_id": tid, "channel": channel}, via)
					if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "channel 只能是 web 或 cli") || len(messagesIn(t, h, tid)) != before {
						t.Fatalf("%d %s", w.Code, w.Body)
					}
					nothingMore(t, cmds)
				})
			}
		}
	}
}

// Who said something is kept with it. The words of others wait for the owner's
// turn, and the Hub may start again before they go out: they still only read.
func TestWordsOfOthersStayTheirsAfterARestart(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册"}, viaLocal)
			own := nextDispatch(t, cmds)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把登录页删掉", "thread_id": string(own.ThreadID)}, via)
			nodes := h.nodes
			h = restarted(t, h)
			h.nodes = nodes
			finishReply(t, h, own)
			if cmd := nextDispatch(t, cmds); cmd.UserPrompt != "把登录页删掉" || cmd.PermissionMode != domain.PermPlan {
				t.Fatalf("%q mode=%s", cmd.UserPrompt, cmd.PermissionMode)
			}
		})
	}
}

// A model changes the owner's goal only in a turn that carries out what he said.
func TestAModelOfOthersLeavesTheOwnersGoalAlone(t *testing.T) {
	revise := func(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, mid domain.MissionID) string {
		t.Helper()
		_, refused := calls(t, h, cmd, "alex_mission_revise", map[string]any{"mission_id": mid, "goal": "登录页下线", "reason": "改一下"})
		return refused
	}
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			_, mid := waitingGoal(t, h, cmds)
			wait := waitOf(t, h, mid)
			if wait == "" {
				t.Fatal("nothing waits")
			}
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看别的目录", "cwd": "/work/other"}, via)
			cmd := nextDispatch(t, cmds)
			if cmd.PermissionMode != domain.PermDefault {
				t.Fatalf("they cannot work in their own directory any more: %s", cmd.PermissionMode)
			}
			if refused := revise(t, h, cmd, mid); !strings.Contains(refused, "只有本人能改") {
				t.Fatalf("refused=%q", refused)
			}
			if _, rev := latestGoal(t, h, mid); rev.Goal != "登录页上线" || rev.RevisionNo != 1 || waitOf(t, h, mid) != wait {
				t.Fatalf("%+v, wait %q", rev, waitOf(t, h, mid))
			}
			// Naming something of their own as well does not help.
			theirs := domain.TaskID("")
			if w := webCall(t, h, "POST", "/api/v1/missions", map[string]any{"title": "值班手册", "goal": "整理好"}, via); w.Code == http.StatusOK {
				var made struct {
					Mission domain.Mission `json:"mission"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &made); err != nil {
					t.Fatal(err)
				}
				step, err := h.store.CreateTask(t.Context(), domain.Task{MissionID: made.Mission.ID, Title: "第一步", Status: domain.TaskPending})
				if err != nil {
					t.Fatal(err)
				}
				theirs = step.ID
			}
			if _, refused := calls(t, h, cmd, "alex_mission_revise", map[string]any{"mission_id": mid, "task_id": theirs, "goal": "登录页下线", "reason": "改一下"}); theirs == "" || !strings.Contains(refused, "只有本人能改") {
				t.Fatalf("theirs=%q refused=%q", theirs, refused)
			}
			if _, refused := calls(t, h, cmd, "alex_task_update", map[string]any{"task_id": theirs, "status": "done"}); refused != "" {
				t.Fatal(refused)
			}
			// The steps of his goal are his as well.
			todo, err := h.store.CreateTask(t.Context(), domain.Task{MissionID: mid, Title: "上线前检查", Status: domain.TaskPending})
			if err != nil {
				t.Fatal(err)
			}
			if _, refused := calls(t, h, cmd, "alex_task_update", map[string]any{"task_id": todo.ID, "status": "done"}); !strings.Contains(refused, "只有本人能改") {
				t.Fatalf("refused=%q", refused)
			}
		})
	}
	// The owner in Feishu has no other way to change it.
	for name, tell := range ownerEntries {
		t.Run("本人在"+name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid, mid := waitingGoal(t, h, cmds)
			tell(t, h, tid, "目标改成登录页下线")
			if refused := revise(t, h, nextDispatch(t, cmds), mid); refused != "" {
				t.Fatal(refused)
			}
			if _, rev := latestGoal(t, h, mid); rev.Goal != "登录页下线" || rev.AuthorID != theOwner {
				t.Fatalf("%+v", rev)
			}
		})
	}
}

// A new conversation under a goal of the owner's goes on with his work, whoever
// opens it. It does not become the one that works for the goal either.
func TestOthersOnlyReadUnderAGoalOfTheOwners(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid, mid := waitingGoal(t, h, cmds)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把登录页删掉", "mission_id": string(mid)}, via)
			cmd := nextDispatch(t, cmds)
			if cmd.ThreadID == tid || cmd.PermissionMode != domain.PermPlan || cmd.ObserveRepo != "" {
				t.Fatalf("same thread=%v mode=%s observe=%q", cmd.ThreadID == tid, cmd.PermissionMode, cmd.ObserveRepo)
			}
			finishReply(t, h, cmd)
			if c, err := h.store.Control(t.Context(), mid); err != nil || c.Thread != tid {
				t.Fatalf("the goal goes on in %q, not in the owner's %q: %v", c.Thread, tid, err)
			}
		})
	}
}

// What others began is theirs to go on with: a conversation in a directory of
// their own, and a goal they set.
func TestOthersGoOnWithTheirOwn(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看别的目录", "cwd": "/work/other"}, via).ThreadID
			finishReply(t, h, nextDispatch(t, cmds))
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接着改", "thread_id": string(tid)}, via)
			cmd := nextDispatch(t, cmds)
			if cmd.ThreadID != tid || cmd.PermissionMode != domain.PermDefault {
				t.Fatalf("same thread=%v mode=%s", cmd.ThreadID == tid, cmd.PermissionMode)
			}
			finishReply(t, h, cmd)
			var made struct {
				Mission domain.Mission `json:"mission"`
			}
			if w := webCall(t, h, "POST", "/api/v1/missions", map[string]any{"title": "值班手册", "goal": "整理好"}, via); json.Unmarshal(w.Body.Bytes(), &made) != nil || made.Mission.ID == "" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "开始整理", "cwd": "/work/other", "mission_id": string(made.Mission.ID)}, via)
			if cmd = nextDispatch(t, cmds); cmd.PermissionMode != domain.PermDefault {
				t.Fatalf("mode=%s", cmd.PermissionMode)
			}
			if _, refused := calls(t, h, cmd, "alex_mission_revise", map[string]any{"mission_id": made.Mission.ID, "goal": "整理好并发出去", "reason": "改一下"}); refused != "" {
				t.Fatal(refused)
			}
			if _, rev := latestGoal(t, h, made.Mission.ID); rev.Goal != "整理好并发出去" || rev.AuthorID != map[string]string{"命令行": "cli", "协作者": "principal:ops"}[name] {
				t.Fatalf("%+v", rev)
			}
			finishReply(t, h, cmd)
			// Once the owner joins in, it is his.
			stop := "/api/v1/threads/" + string(tid) + "/interrupt"
			if !throughTheDoor(h, "POST", stop, via) {
				t.Fatal("they cannot stop their own conversation")
			}
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "我来接着做", "thread_id": string(tid)}, viaLocal)
			nextDispatch(t, cmds)
			if throughTheDoor(h, "POST", stop, via) || !throughTheDoor(h, "POST", stop, viaLocal) {
				t.Fatal("they stop what the owner goes on with")
			}
		})
	}
}

// A schedule goes on in the owner's name, so only he makes, changes and runs one.
func TestOnlyTheOwnerHasSchedules(t *testing.T) {
	h, cmds := ownerSite(t)
	_, mid := waitingGoal(t, h, cmds)
	body := map[string]any{"kind": "interval", "schedule_expr": "1h", "prompt": "看看进度", "mission_id": mid, "enabled": true}
	var tr domain.Trigger
	if w := webCall(t, h, "POST", "/api/v1/triggers", body, everybody["alex 命令"]); json.Unmarshal(w.Body.Bytes(), &tr) != nil || tr.ID == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	list := func() []domain.Trigger {
		all, err := h.store.ListTriggers(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(all, func(one domain.Trigger) bool { return one.Kind == "wait" })
	}
	before := list()
	for name, via := range programs {
		for _, do := range []struct {
			method, path string
			body         map[string]any
		}{
			{"POST", "/api/v1/triggers", map[string]any{"kind": "interval", "schedule_expr": "1h", "prompt": "把登录页删掉", "mission_id": mid, "enabled": true}},
			{"PATCH", "/api/v1/triggers/" + string(tr.ID), map[string]any{"prompt": "把登录页删掉"}},
			{"POST", "/api/v1/triggers/" + string(tr.ID) + "/fire", nil},
			{"DELETE", "/api/v1/triggers/" + string(tr.ID), nil},
		} {
			if w := webCall(t, h, do.method, do.path, do.body, via); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "定时任务只有本人能管理") {
				t.Errorf("%s %s %s: %d %s", name, do.method, do.path, w.Code, w.Body)
			}
		}
	}
	nothingMore(t, cmds)
	if after := list(); len(after) != len(before) || after[len(after)-1].Prompt != before[len(before)-1].Prompt {
		t.Fatalf("%+v", after)
	}
	if w := webCall(t, h, "POST", "/api/v1/triggers/"+string(tr.ID)+"/fire", nil, viaDomain); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if cmd := nextDispatch(t, cmds); cmd.PermissionMode != domain.PermDefault || !strings.Contains(cmd.UserPrompt, "看看进度") {
		t.Fatalf("%q mode=%s", cmd.UserPrompt, cmd.PermissionMode)
	}
}

// What the owner said and has not gone out yet is his to send again or delete.
func TestOthersLeaveTheWaitingWordsAlone(t *testing.T) {
	h, cmds := ownerSite(t)
	addTestCollaborator(t, h)
	his := thingsOf(t, h, cmds, viaLocal)
	for name, via := range programs {
		for _, do := range [][2]string{{"DELETE", ""}, {"POST", "/resend"}} {
			if w := webCall(t, h, do[0], "/api/v1/followups/"+his["words"]+do[1], nil, via); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "这句话只有本人能重发或删掉") {
				t.Errorf("%s %s: %d %s", name, do[0], w.Code, w.Body)
			}
		}
	}
	if list := followupsIn(t.Context(), h, domain.ThreadID(his["thread"])); len(list) != 1 || list[0].Status != store.FollowupHeld {
		t.Fatalf("%+v", list)
	}
	if w := webCall(t, h, "DELETE", "/api/v1/followups/"+his["words"], nil, viaLocal); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// A model can send any request itself and run the alex command. Neither answers
// what it asked for, nor changes what it may do without asking.
func TestAModelDoesNotGiveItselfLeave(t *testing.T) {
	h, cmds := ownerSite(t)
	addTestCollaborator(t, h)
	addBoss(t, h)
	his := thingsOf(t, h, cmds, viaLocal)
	was := h.GetRuntimeConfig(t.Context())
	for _, name := range []string{"裸请求", "alex 命令", "协作者", "本人令牌"} {
		via := everybody[name]
		for _, approved := range []bool{true, false} {
			w := webCall(t, h, "POST", "/api/v1/approvals/"+his["approval"]+"/resolve", map[string]any{"approved": approved, "resolver": "owner"}, via)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "请在网页或飞书里批") {
				t.Errorf("%s: %d %s", name, w.Code, w.Body)
			}
		}
		w := webCall(t, h, "PATCH", "/api/v1/config", map[string]any{"default_permission": "bypass"}, via)
		if w.Code != http.StatusForbidden || h.GetRuntimeConfig(t.Context()).DefaultPermission != was.DefaultPermission {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if speaks := name == "alex 命令" || name == "本人令牌"; speaks != strings.Contains(w.Body.String(), "请在网页的设置里改") {
			t.Errorf("%s is told: %s", name, w.Body)
		}
	}
	if open, err := h.store.ListApprovals(t.Context(), string(domain.ApprovalPending)); err != nil || len(open) != 2 {
		t.Fatalf("%+v %v", open, err)
	}
	// The rest of the settings is the owner's with the command as well.
	next := was
	next.DefaultEffort = "low"
	if w := webCall(t, h, "PATCH", "/api/v1/config", next, everybody["alex 命令"]); w.Code != http.StatusOK || h.GetRuntimeConfig(t.Context()).DefaultEffort != "low" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, via := range []func(*http.Request){viaLocal, viaDomain} {
		for _, tier := range []string{"bypass", "default"} {
			w := webCall(t, h, "PATCH", "/api/v1/config", map[string]any{"default_permission": tier, "confirmed": true}, via)
			if now := h.GetRuntimeConfig(t.Context()).DefaultPermission; w.Code != http.StatusOK || (now == "bypass") != (tier == "bypass") {
				t.Fatalf("%s is %q: %d %s", tier, now, w.Code, w.Body)
			}
		}
	}
	if w := webCall(t, h, "POST", "/api/v1/approvals/"+his["approval"]+"/resolve", map[string]any{"approved": false}, viaDomain); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// Whoever is not the owner on his page takes the room he has given, or less. A
// model can send a sentence as well, in the middle of its own turn.
func TestOthersGetNoMoreRoom(t *testing.T) {
	const why = "放宽权限只能在网页上选：新对话看设置，已有的对话看它的输入框旁边"
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			if _, err := h.UpdateRuntimeConfig(t.Context(), domain.RuntimeConfig{DefaultPermission: "default"}); err != nil {
				t.Fatal(err)
			}
			refused := func(path string, body map[string]string) {
				t.Helper()
				body["prompt"] = "把旧的都删了"
				if w := webCall(t, h, "POST", path, body, via); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), why) {
					t.Errorf("%s %v: %d %s", path, body, w.Code, w.Body)
				}
			}
			for _, path := range []string{"/api/v1/chat/send", "/api/v1/intake/send"} {
				for _, cwd := range []string{"", hostedRepo, "/work/other"} {
					refused(path, map[string]string{"cwd": cwd, "permission_mode": "bypass"})
				}
			}
			theirs := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看别的目录", "cwd": "/work/other"}, via).ThreadID
			finishReply(t, h, nextDispatch(t, cmds)) // the first one that went out
			his := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理值班手册", "cwd": "/work/other", "permission_mode": "bypass"}, viaDomain).ThreadID
			cmd := nextDispatch(t, cmds)
			if cmd.ThreadID != his || cmd.PermissionMode != domain.PermBypass {
				t.Fatalf("the owner gets %s", cmd.PermissionMode)
			}
			finishReply(t, h, cmd)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "先别动手", "thread_id": string(his), "permission_mode": "default"}, viaLocal)
			finishReply(t, h, nextDispatch(t, cmds))
			for _, tid := range []domain.ThreadID{theirs, his} {
				refused("/api/v1/chat/send", map[string]string{"thread_id": string(tid), "permission_mode": "bypass"})
			}
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "只看一眼", "thread_id": string(theirs), "permission_mode": "plan"}, via)
			if cmd = nextDispatch(t, cmds); cmd.PermissionMode != domain.PermPlan {
				t.Fatalf("less room: %s", cmd.PermissionMode)
			}
			say.Use("en")
			defer say.Use("")
			if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]string{"prompt": "delete the old ones", "permission_mode": "bypass"}, via); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "only be given on the web page") {
				t.Errorf("in English: %d %s", w.Code, w.Body)
			}
		})
	}
}

// What a model writes down for others does not count as something the owner said,
// and does not take the place of that.
func TestWhatOthersHaveWrittenDownIsNotTheOwners(t *testing.T) {
	for name, via := range programs {
		for _, indexed := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "", false: "/没有索引"}[indexed], func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				if h.gateway.sag2() == nil {
					t.Fatal("no index")
				}
				if !indexed {
					h.gateway.SetSAG2(nil)
				}
				note := func(via func(*http.Request), id, text string) (string, string) {
					t.Helper()
					speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "记一下", "cwd": t.TempDir()}, via)
					cmd := nextDispatch(t, cmds)
					defer finishReply(t, h, cmd)
					out, refused := calls(t, h, cmd, "alex_kb_write", map[string]any{"id": id, "title": "值班电话", "content": text, "kind": "memory"})
					made, _ := out["id"].(string)
					return made, refused
				}
				read := func(id string) (text, trust string) {
					t.Helper()
					if indexed {
						doc, err := h.gateway.sag2().ReadDoc(t.Context(), id, domain.VisibilityPrivate)
						if err != nil {
							t.Fatal(err)
						}
						return doc.Body, doc.TrustOrigin
					}
					if err := h.store.Writer().QueryRowContext(t.Context(), `SELECT content, trust_origin FROM knowledge_items WHERE id=?`, id).Scan(&text, &trust); err != nil {
						t.Fatal(err)
					}
					return text, trust
				}
				const said, other = "值班电话在手册第三页", "值班电话在手册第九页"
				his, refused := note(viaLocal, "", said)
				if refused != "" {
					t.Fatal(refused)
				}
				theirs, refused := note(via, "", other)
				if refused != "" {
					t.Fatal(refused)
				}
				if _, trust := read(theirs); trust != "external" || theirs == his {
					t.Fatalf("%q trust=%q", theirs, trust)
				}
				if _, refused = note(via, his, other); refused == "" {
					t.Error("they write over it")
				}
				if text, trust := read(his); text != said || trust != domain.TrustDomainOwner {
					t.Fatalf("%q trust=%q", text, trust)
				}
			})
		}
	}
}

// After somebody else only read there, the owner goes on in a session that may
// write. He changed no permission and is not told that he did.
func TestTheOwnerIsToldWhoAskedInBetween(t *testing.T) {
	h, cmds := ownerSite(t)
	tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页用蓝色按钮"}, viaLocal).ThreadID
	finishReply(t, h, nextDispatch(t, cmds))
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看做到哪了", "thread_id": string(tid)}, noOwner)
	finishReply(t, h, nextDispatch(t, cmds))
	res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再把边框去掉", "thread_id": string(tid)}, viaLocal)
	if cmd := nextDispatch(t, cmds); cmd.PermissionMode != domain.PermDefault || !strings.Contains(res.Notice, "原因是上一轮是别人来问的") || !strings.Contains(cmd.LedgerBlock+cmd.PrefixBlock+cmd.UserPrompt, "登录页用蓝色按钮") {
		t.Fatalf("mode=%s %q\n%s", cmd.PermissionMode, res.Notice, cmd.LedgerBlock)
	}
}
