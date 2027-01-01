package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// tellGoal says something under a goal and returns what the Hub answered.
func tellGoal(t *testing.T, h *Hub, mid domain.MissionID, body map[string]any, via func(*http.Request)) (int, string) {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/instruct", body, via)
	return w.Code, w.Body.String()
}

func statusOf(t *testing.T, h *Hub, mid domain.MissionID) domain.MissionStatus {
	t.Helper()
	m, _, err := h.store.GetMission(t.Context(), mid)
	if err != nil {
		t.Fatal(err)
	}
	return m.Status
}

// newGoal is a goal without a conversation so far.
func newGoal(t *testing.T, h *Hub, title string, via func(*http.Request)) domain.MissionID {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/missions", map[string]any{"title": title, "goal": title}, via)
	var made struct {
		Mission domain.Mission `json:"mission"`
	}
	if w.Code/100 != 2 || json.Unmarshal(w.Body.Bytes(), &made) != nil || made.Mission.ID == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return made.Mission.ID
}

func goalNow(t *testing.T, h *Hub, mid domain.MissionID) store.MissionControl {
	t.Helper()
	c, err := h.store.Control(t.Context(), mid)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A goal of the owner's that stands still starts again when he says so. What he
// has lined up there would run with his rights.
func TestOnlyTheOwnerStartsHisGoalAgain(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			mid := newGoal(t, h, "登录页上线", viaLocal)
			if _, _, err := h.store.EnqueueMissionMailbox(t.Context(), mid, store.MissionMailboxItem{Instruction: "把按钮改成蓝色", AuthorID: "owner", OwnerEntry: "web"}); err != nil {
				t.Fatal(err)
			}
			for range MissionMaxConsecutiveFailures {
				if _, _, err := h.store.RecordMissionOutcome(t.Context(), mid, true, MissionMaxConsecutiveFailures); err != nil {
					t.Fatal(err)
				}
			}
			for _, again := range []bool{false, true} {
				code, body := tellGoal(t, h, mid, map[string]any{"instruction": "看看进度", "resume": again}, via)
				if want := map[bool]int{false: http.StatusConflict, true: http.StatusForbidden}[again]; code != want || !strings.Contains(body, "只有本人能让它重新开始") {
					t.Errorf("resume=%v: %d %s", again, code, body)
				}
			}
			if n, _ := h.store.GetMissionFailureCount(t.Context(), mid); statusOf(t, h, mid) != MissionPausedStatus || n != MissionMaxConsecutiveFailures {
				t.Fatalf("%s after %d failures", statusOf(t, h, mid), n)
			}
			nothingMore(t, cmds)
			if code, body := tellGoal(t, h, mid, map[string]any{"instruction": "接着做", "resume": true}, viaLocal); code != http.StatusOK {
				t.Fatalf("the owner himself: %d %s", code, body)
			}
			if cmd := nextDispatch(t, cmds); !strings.HasSuffix(cmd.UserPrompt, "把按钮改成蓝色") {
				t.Fatalf("%q", cmd.UserPrompt)
			}
			theirs := newGoal(t, h, "值班手册", via)
			if err := h.store.UpdateMissionStatus(t.Context(), theirs, MissionPausedStatus); err != nil {
				t.Fatal(err)
			}
			if code, body := tellGoal(t, h, theirs, map[string]any{"instruction": "接着做", "resume": true}, via); code != http.StatusOK || statusOf(t, h, theirs) != domain.MissionActive {
				t.Fatalf("their own: %d %s", code, body)
			}
		})
	}
}

// How the instructions of others go neither stops a goal of the owner's nor
// makes up for what failed there.
func TestOthersDoNotCountForTheOwnersGoal(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			mid := newGoal(t, h, "登录页上线", viaLocal)
			failures := func(want int) {
				t.Helper()
				if n, err := h.store.GetMissionFailureCount(t.Context(), mid); err != nil || n != want || statusOf(t, h, mid) != domain.MissionActive {
					t.Fatalf("%d failures, want %d, and it is %s (%v)", n, want, statusOf(t, h, mid), err)
				}
			}
			if _, _, err := h.store.RecordMissionOutcome(t.Context(), mid, true, MissionMaxConsecutiveFailures); err != nil {
				t.Fatal(err)
			}
			for range MissionMaxConsecutiveFailures {
				if code, body := tellGoal(t, h, mid, map[string]any{"instruction": "看看进度", "node": "nowhere"}, via); code != http.StatusOK || !strings.Contains(body, `"status":"failed"`) {
					t.Fatalf("%d %s", code, body)
				}
				failures(1)
			}
			if code, body := tellGoal(t, h, mid, map[string]any{"instruction": "看看进度"}, via); code != http.StatusOK {
				t.Fatalf("%d %s", code, body)
			}
			finishReply(t, h, nextDispatch(t, cmds))
			failures(1)
			m, _, err := h.store.GetMission(t.Context(), mid)
			if err != nil {
				t.Fatal(err)
			}
			if p, err := h.store.MissionMailboxProgress(t.Context(), m); err != nil || p != (store.MailboxProgress{}) {
				t.Fatalf("the goal shows it as its own work: %+v %v", p, err)
			}
			for range 2 {
				if code, body := tellGoal(t, h, mid, map[string]any{"instruction": "改标题", "node": "nowhere"}, viaLocal); code != http.StatusOK {
					t.Fatalf("%d %s", code, body)
				}
			}
			if statusOf(t, h, mid) != MissionPausedStatus {
				t.Fatal("the owner's own failures do not count any more")
			}
			theirs := newGoal(t, h, "值班手册", via)
			for range MissionMaxConsecutiveFailures {
				tellGoal(t, h, theirs, map[string]any{"instruction": "接着做", "node": "nowhere"}, via)
			}
			if statusOf(t, h, theirs) != MissionPausedStatus {
				t.Fatal("their own goal goes on failing")
			}
		})
	}
}

// chain begins to work for a goal step by step, as the owner does on his page.
func chain(t *testing.T, h *Hub, mid domain.MissionID) {
	t.Helper()
	if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/advance", map[string]any{"revision": 1, "node": "nod_test", "harness": "codex", "cwd": "/work/other", "steps": 3, "request_id": "r1"}, viaLocal); w.Code/100 != 2 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// endsStep answers a step as a device does, which names the instruction.
func endsStep(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, text string) {
	t.Helper()
	which := `"command_id":"` + cmd.CommandID + `","mission_item_id":"` + cmd.CommandID + `"`
	for _, ev := range []protocol.NodeEventParams{
		{EventType: protocol.EventSessionStarted, Payload: json.RawMessage(`{"cli_session_ref":"native-` + string(cmd.SessionID) + `"}`)},
		{EventType: protocol.EventAssistantMessage, Payload: json.RawMessage(`{"text":"` + text + `",` + which + `}`)},
		{EventType: protocol.EventSessionCompleted, Payload: json.RawMessage(`{` + which + `}`)},
	} {
		ev.SessionID = cmd.SessionID
		h.handleNodeEvent(t.Context(), ev)
	}
}

// The owner lets a goal go on by itself. Others may ask something at any step,
// and it still gets to its end.
func TestAChainGoesOnWhileOthersAsk(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			mid := newGoal(t, h, "登录页上线", viaLocal)
			if code, body := tellGoal(t, h, mid, map[string]any{"instruction": "先看看现状"}, via); code != http.StatusOK {
				t.Fatalf("%d %s", code, body)
			}
			first := nextDispatch(t, cmds)
			chain(t, h, mid) // it waits for that one
			nothingMore(t, cmds)
			finishReply(t, h, first)
			for i, says := range []string{
				`{\"action\":\"work\",\"task\":\"改标题\",\"check\":\"标题变短\"}`,
				`{\"action\":\"passed\",\"summary\":\"改好了\",\"evidence\":\"标题四个字\"}`,
				`{\"action\":\"ready\",\"summary\":\"都做完了\"}`,
			} {
				step := nextDispatch(t, cmds)
				if step.CWD != "/work/other" || step.PermissionMode != map[bool]domain.PermissionMode{true: domain.PermAuto, false: domain.PermPlan}[i == 1] {
					t.Fatalf("step %d: mode=%s in %s: %s", i, step.PermissionMode, step.CWD, step.UserPrompt)
				}
				if code, body := tellGoal(t, h, mid, map[string]any{"instruction": "看看做到哪了"}, via); code != http.StatusOK {
					t.Fatalf("%d %s", code, body)
				}
				endsStep(t, h, step, says)
				if theirs := nextDispatch(t, cmds); !strings.HasSuffix(theirs.UserPrompt, "看看做到哪了") {
					t.Fatalf("%q", theirs.UserPrompt)
				} else {
					finishReply(t, h, theirs)
				}
			}
			items, err := h.store.ListMissionMailbox(t.Context(), mid)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(items, func(it store.MissionMailboxItem) bool {
				return it.Advance != nil && it.Advance.State == "ready" && it.Advance.Evidence == "标题四个字"
			}) {
				t.Fatalf("%s", asJSON(t, items))
			}
			// The owner's own word stops it, as before.
			if code, body := tellGoal(t, h, mid, map[string]any{"instruction": "先停一下，换个做法"}, viaLocal); code != http.StatusOK {
				t.Fatalf("%d %s", code, body)
			}
			finishReply(t, h, nextDispatch(t, cmds))
			nothingMore(t, cmds)
		})
	}
	t.Run("本人说了话就停", func(t *testing.T) {
		h, cmds := ownerSite(t)
		mid := newGoal(t, h, "登录页上线", viaLocal)
		chain(t, h, mid)
		step := nextDispatch(t, cmds)
		if code, body := tellGoal(t, h, mid, map[string]any{"instruction": "换个做法"}, viaLocal); code != http.StatusOK {
			t.Fatalf("%d %s", code, body)
		}
		endsStep(t, h, step, `{\"action\":\"work\",\"task\":\"改标题\",\"check\":\"标题变短\"}`)
		if cmd := nextDispatch(t, cmds); !strings.HasSuffix(cmd.UserPrompt, "换个做法") {
			t.Fatalf("%q", cmd.UserPrompt)
		} else {
			finishReply(t, h, cmd)
		}
		nothingMore(t, cmds)
	})
}

// Nobody knows what became of something others asked. The owner's goal goes on
// without a look at it from him, and so does he.
func TestTheOwnerDoesNotSettleWhatOthersAsked(t *testing.T) {
	for name, via := range programs {
		for _, chat := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "/在事项页下指令", true: "/在对话里问"}[chat], func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				mid := newGoal(t, h, "登录页上线", viaLocal)
				tellGoal(t, h, mid, map[string]any{"instruction": "把标题改短"}, viaLocal)
				his := nextDispatch(t, cmds)
				finishReply(t, h, his)
				if chat {
					speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看进度", "thread_id": string(his.ThreadID)}, via)
				} else {
					tellGoal(t, h, mid, map[string]any{"instruction": "看看进度", "thread_id": his.ThreadID}, via)
				}
				theirs := nextDispatch(t, cmds)
				if theirs.ThreadID != his.ThreadID {
					t.Fatalf("%s", theirs.ThreadID)
				}
				if !chat {
					if err := h.store.MarkMissionUnknown(t.Context(), mid, theirs.CommandID); err != nil {
						t.Fatal(err)
					}
				}
				if err := h.store.SettleDelivery(t.Context(), theirs.CommandID, theirs.SessionID, "needs_review"); err != nil {
					t.Fatal(err)
				}
				if err := h.store.UpdateSessionStatusOnly(t.Context(), theirs.SessionID, domain.SessionFailed); err != nil {
					t.Fatal(err)
				}
				if _, err := h.store.ChangeControl(t.Context(), mid, store.ControlChange{State: goalNow(t, h, mid), Now: h.now(), Enqueue: &store.MissionMailboxItem{Instruction: "再改颜色", AuthorID: "owner", OwnerEntry: "web"}}); err != nil {
					t.Fatal(err)
				}
				h.drainPendingMissions(t.Context())
				cmd := nextDispatch(t, cmds)
				if !strings.HasSuffix(cmd.UserPrompt, "再改颜色") {
					t.Fatalf("%q", cmd.UserPrompt)
				}
				finishReply(t, h, cmd)
				if code, body := tellGoal(t, h, mid, map[string]any{"instruction": "边框去掉"}, viaLocal); code != http.StatusOK {
					t.Fatalf("%d %s", code, body)
				}
				finishReply(t, h, nextDispatch(t, cmds))
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "发一版", "thread_id": string(his.ThreadID)}, viaLocal)
				finishReply(t, h, nextDispatch(t, cmds))
				if c := goalNow(t, h, mid); c.Thread != his.ThreadID || c.Phase != "review" {
					t.Fatalf("his last turn is over, and the goal says %s", c.Phase)
				}
				var signed string
				if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT group_concat(id) FROM instructions WHERE mission_id=? AND json_extract(item,'$.others')`, mid).Scan(&signed); err != nil || signed != theirs.CommandID {
					t.Fatalf("counts as theirs: %s %v", signed, err)
				}
			})
		}
	}
}

// Alex asks the owner, waits for something or checks what was made. That goes on
// just the same when others say something there.
func TestOthersLeaveAGoalAsItIs(t *testing.T) {
	for name, via := range programs {
		for _, how := range []string{"说话", "下指令"} {
			for _, state := range []string{"asked", "waiting", "review", "checking"} {
				t.Run(name+how+"/"+state, func(t *testing.T) {
					h, cmds := ownerSite(t)
					addTestCollaborator(t, h)
					tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页"}, viaLocal).ThreadID
					cmd := nextDispatch(t, cmds)
					asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线"})
					if state == "waiting" {
						asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "接着看"})
					}
					finishReply(t, h, cmd)
					mid := mustThread(t, h, tid).MissionID
					if c := goalNow(t, h, mid); state != "waiting" {
						c.Phase, c.Asked, c.Detail = state, state == "asked", "还差一项"
						if state == "asked" {
							c.Phase = "review"
						}
						if _, err := h.store.ChangeControl(t.Context(), mid, store.ControlChange{State: c, Now: h.now()}); err != nil {
							t.Fatal(err)
						}
					}
					was := goalNow(t, h, mid)
					if how == "说话" {
						speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看进度", "thread_id": string(tid)}, via)
					} else if code, body := tellGoal(t, h, mid, map[string]any{"instruction": "看看进度"}, via); code != http.StatusOK {
						t.Fatalf("%d %s", code, body)
					}
					same := func(when string) {
						t.Helper()
						now := goalNow(t, h, mid)
						if a, b := asJSON(t, was), asJSON(t, now); a != b {
							t.Fatalf("%s it was\n%s\nand is\n%s", when, a, b)
						}
					}
					same("while they are answered")
					if how == "说话" || state == "review" || state == "checking" {
						theirs := nextDispatch(t, cmds)
						if theirs.PermissionMode != domain.PermPlan {
							t.Fatalf("mode=%s", theirs.PermissionMode)
						}
						finishReply(t, h, theirs)
					}
					same("after that")
				})
			}
		}
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The first to say something under a new goal may be somebody else. It still goes
// on where the owner says something.
func TestAGoalGoesOnWhereTheOwnerSpeaks(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			mid := newGoal(t, h, "登录页上线", viaLocal)
			tellGoal(t, h, mid, map[string]any{"instruction": "看看从哪开始"}, via)
			theirs := nextDispatch(t, cmds)
			finishReply(t, h, theirs)
			if c := goalNow(t, h, mid); c.Thread != "" || c.Phase != "" {
				t.Fatalf("%+v", c)
			}
			tellGoal(t, h, mid, map[string]any{"instruction": "把标题改短"}, viaLocal)
			his := nextDispatch(t, cmds)
			if c := goalNow(t, h, mid); c.Thread != his.ThreadID || his.ThreadID == theirs.ThreadID {
				t.Fatalf("it goes on in %s, he is in %s and they in %s", c.Thread, his.ThreadID, theirs.ThreadID)
			}
			finishReply(t, h, his)
			tellGoal(t, h, mid, map[string]any{"instruction": "看看好了没有"}, via)
			theirs = nextDispatch(t, cmds)
			finishReply(t, h, theirs)
			if c := goalNow(t, h, mid); c.Thread != his.ThreadID || theirs.ThreadID == his.ThreadID {
				t.Fatalf("it goes on in %s, he is in %s and they in %s", c.Thread, his.ThreadID, theirs.ThreadID)
			}
		})
	}
}

// Somebody stops what he asked under the owner's goal. The rest of it goes on.
func TestOthersStopWhatIsTheirs(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			mid := newGoal(t, h, "登录页上线", viaLocal)
			tellGoal(t, h, mid, map[string]any{"instruction": "看看从哪开始"}, via)
			theirs := nextDispatch(t, cmds)
			tellGoal(t, h, mid, map[string]any{"instruction": "把标题改短"}, viaLocal)
			if w := webCall(t, h, "POST", "/api/v1/threads/"+string(theirs.ThreadID)+"/interrupt", nil, via); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: theirs.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage(`{"stopped":true,"command_id":"` + theirs.CommandID + `"}`)})
			if cmd := nextDispatch(t, cmds); !strings.HasSuffix(cmd.UserPrompt, "把标题改短") {
				t.Fatalf("%q", cmd.UserPrompt)
			}
		})
	}
}

// What others asked and what they still have running does not hold up the owner's
// goal, whether he stops a step of his, ends his last one or says that it is done.
func TestOthersDoNotHoldUpTheOwnersGoal(t *testing.T) {
	for name, via := range programs {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			mid := newGoal(t, h, "登录页上线", viaLocal)
			tellGoal(t, h, mid, map[string]any{"instruction": "把标题改短"}, viaLocal)
			his := nextDispatch(t, cmds)
			tellGoal(t, h, mid, map[string]any{"instruction": "看看进度", "thread_id": his.ThreadID}, via)
			if w := webCall(t, h, "POST", "/api/v1/threads/"+string(his.ThreadID)+"/interrupt", nil, viaLocal); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: his.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage(`{"stopped":true,"command_id":"` + his.CommandID + `"}`)})
			if c := goalNow(t, h, mid); strings.Contains(c.Detail, "后面还排着") {
				t.Fatalf("only they wait: %s", c.Detail)
			}
			if cmd := nextDispatch(t, cmds); !strings.HasSuffix(cmd.UserPrompt, "看看进度") {
				t.Fatalf("%q", cmd.UserPrompt)
			} else {
				finishReply(t, h, cmd)
			}

			// They begin a conversation of their own under it, and that is busy.
			theirs := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看别的页面", "mission_id": string(mid), "cwd": hostedRepo}, via).ThreadID
			busy := nextDispatch(t, cmds)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "边框去掉", "thread_id": string(his.ThreadID)}, viaLocal)
			finishReply(t, h, nextDispatch(t, cmds))
			if c := goalNow(t, h, mid); c.Thread != his.ThreadID || c.Phase != "review" || mustThread(t, h, theirs).Status == "completed" {
				t.Fatalf("his last turn is over, and the goal says %s", c.Phase)
			}

			if _, _, err := h.store.EnqueueMissionMailbox(t.Context(), mid, store.MissionMailboxItem{Instruction: "看看进度", AuthorID: "cli", Others: true}); err != nil {
				t.Fatal(err)
			}
			if err := h.store.ChangeMission(t.Context(), mid, store.MissionChange{Action: "complete", Checked: &[]int{}, Revision: 1}); err != nil {
				t.Fatalf("he says that it is done: %v", err)
			}
			finishReply(t, h, busy)
			if statusOf(t, h, mid) != domain.MissionCompleted {
				t.Fatal("their answer opens it again")
			}
		})
	}
}

// A change of the owner's is checked and committed while something others asked
// still waits. Something he said himself comes first.
func TestAChangeIsCheckedWhileOthersWait(t *testing.T) {
	for _, others := range []bool{true, false} {
		h, _ := ownerSite(t)
		projects, err := h.store.HostedProjects(t.Context())
		if err != nil || len(projects) != 1 {
			t.Fatal(projects, err)
		}
		ag, _, err := h.EnsureDefaults(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		m, _, err := h.store.CreateLinkedMission(t.Context(), domain.Mission{Title: "登录页上线", AgentID: ag.ID}, "登录页上线", nil, nil, theOwner, projects[0].ID, "")
		if err != nil {
			t.Fatal(err)
		}
		c, err := h.store.ChangeControl(t.Context(), m.ID, store.ControlChange{Now: h.now(), State: store.MissionControl{Revision: 1, Phase: "checking", Node: "nod_test", CWD: hostedRepo,
			Uncommitted: &store.Uncommitted{Node: "nod_test", Change: protocol.ProjectChange{Repository: hostedRepo, Branch: "main"}},
			Job:         &protocol.ProjectJob{ID: "job", Step: "check", Check: "regression", Finish: "commit", Change: protocol.ProjectChange{Branch: "main"}}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = h.store.EnqueueMissionMailbox(t.Context(), m.ID, store.MissionMailboxItem{Instruction: "看看进度", AuthorID: "cli", Others: others}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			h.pollProjectJob(ctx, m.ID, c)
			close(done)
		}()
		asked := false
		for left := false; !asked && !left; {
			select {
			case <-done:
				left = true
			case <-time.After(5 * time.Millisecond):
				h.nodes.mu.Lock()
				asked = len(h.nodes.pendingRPC) > 0
				h.nodes.mu.Unlock()
			}
		}
		cancel()
		<-done
		if asked != others {
			t.Errorf("others=%v: the device is asked for the check=%v", others, asked)
		}
	}
}

// In a directory that Alex does not look after, others may change something. The
// owner's goal is not done as long as they are at it.
func TestAGoalIsNotDoneWhileOthersWrite(t *testing.T) {
	done := func(t *testing.T, h *Hub, mid domain.MissionID) (int, string) {
		w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/workspace", map[string]any{"action": "complete", "checked": []int{}, "revision": 1}, viaLocal)
		return w.Code, w.Body.String()
	}
	for name, via := range programs {
		for _, where := range []string{"他的对话里", "他们自己新开的"} {
			t.Run(name+"/"+where, func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				mid := newGoal(t, h, "值班手册", viaLocal)
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "整理手册", "mission_id": string(mid), "cwd": "/work/other"}, viaLocal)
				his := nextDispatch(t, cmds)
				finishReply(t, h, his)
				if where == "他的对话里" {
					tellGoal(t, h, mid, map[string]any{"instruction": "把第三章重写", "thread_id": his.ThreadID}, via)
				} else {
					speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把第三章重写", "mission_id": string(mid), "cwd": "/work/other"}, via)
				}
				theirs := nextDispatch(t, cmds)
				if code, body := done(t, h, mid); theirs.PermissionMode != domain.PermAuto || code == http.StatusOK || !strings.Contains(body, "有对话正在执行或等待审批") || statusOf(t, h, mid) != domain.MissionActive {
					t.Fatalf("mode=%s %d %s", theirs.PermissionMode, code, body)
				}
				finishReply(t, h, theirs)
				if code, body := done(t, h, mid); code != http.StatusOK || statusOf(t, h, mid) != domain.MissionCompleted {
					t.Fatalf("%d %s", code, body)
				}
			})
		}
	}
	t.Run("那台设备断了，他先往下做了", func(t *testing.T) {
		h := newTestHub(t)
		mac, mini := newStopDevice(t, h, "mac"), newStopDevice(t, h, "mini")
		project(t, h, "手册", sameRepoAt("/work/other", mac.id, mini.id)...)
		mid := newGoal(t, h, "值班手册", viaLocal)
		res := chat(t, h, "整理手册", map[string]string{"node": "mac", "harness": "cc", "mission_id": string(mid), "cwd": "/work/other"})
		mac.ran(mac.dispatched(1), "好的")
		rests(t, h, res.ThreadID)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把第三章重写", "thread_id": string(res.ThreadID), "node": "mini"}, noOwner)
		theirs := mini.dispatched(1)
		mini.drop()
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "目录重排一下", "thread_id": string(res.ThreadID)}, viaLocal)
		mac.ran(mac.dispatched(2), "排好了")
		rests(t, h, res.ThreadID)
		if code, body := done(t, h, mid); theirs.PermissionMode != domain.PermAuto || code == http.StatusOK || !strings.Contains(body, "有对话正在执行或等待审批") {
			t.Fatalf("mode=%s %d %s", theirs.PermissionMode, code, body)
		}
		mini.connect(theirs.SessionID)
		mini.heartbeat(theirs.SessionID)
		mini.ran(theirs, "写好了")
		waitForCondition(t, 3*time.Second, func() bool { code, _ := done(t, h, mid); return code == http.StatusOK }, "the goal to be done")
	})
	t.Run("那一轮还在设备上排队", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		oneAtATime(t, h)
		mid := newGoal(t, h, "值班手册", viaLocal)
		chat(t, h, "别的事占着设备", map[string]string{"node": "mac", "harness": "cc", "cwd": "/work/x"})
		first := mac.dispatched(1)
		if res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把第三章重写", "mission_id": string(mid), "node": "mac", "harness": "cc", "cwd": "/work/other"}, noOwner); !res.Queued {
			t.Fatalf("%+v", res)
		}
		if code, body := done(t, h, mid); code == http.StatusOK || !strings.Contains(body, "有对话正在执行或等待审批") {
			t.Fatalf("%d %s", code, body)
		}
		mac.done(first)
		mac.ran(mac.dispatched(2), "写好了")
		waitForCondition(t, 3*time.Second, func() bool { code, _ := done(t, h, mid); return code == http.StatusOK }, "the goal to be done")
	})
	t.Run("按了停，设备还没回来", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		mid := newGoal(t, h, "值班手册", viaLocal)
		res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把第三章重写", "mission_id": string(mid), "node": "mac", "harness": "cc", "cwd": "/work/other"}, noOwner)
		theirs := mac.dispatched(1)
		mac.drop()
		pressStop(t, h, res.ThreadID)
		if code, body := done(t, h, mid); code == http.StatusOK || !strings.Contains(body, "有对话正在执行或等待审批") {
			t.Fatalf("%d %s", code, body)
		}
		mac.connect(theirs.SessionID)
		mac.heartbeat(theirs.SessionID)
		mac.stopped(1)
		mac.killed(theirs)
		waitForCondition(t, 3*time.Second, func() bool { code, _ := done(t, h, mid); return code == http.StatusOK }, "the goal to be done")
	})
	t.Run("设备在，那一轮丢了", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		mid := newGoal(t, h, "值班手册", viaLocal)
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把第三章重写", "mission_id": string(mid), "node": "mac", "harness": "cc", "cwd": "/work/other"}, noOwner)
		theirs := mac.dispatched(1)
		mac.event(theirs.SessionID, protocol.EventSessionStarted, ending(theirs, map[string]any{"cli_session_ref": "native-theirs"}))
		if code, _ := done(t, h, mid); code == http.StatusOK {
			t.Fatal("they are still writing")
		}
		setTestNow(h, h.now().Add(time.Minute))
		mac.heartbeat() // without that turn
		waitForCondition(t, 3*time.Second, func() bool {
			s, err := h.store.GetSession(t.Context(), theirs.SessionID)
			return err == nil && s.Status == domain.SessionOutcomeUnknown
		}, "the turn to be lost")
		if code, body := done(t, h, mid); code != http.StatusOK || statusOf(t, h, mid) != domain.MissionCompleted {
			t.Fatalf("%d %s", code, body)
		}
	})
}

// A small job of Alex's own closes once its check has passed, whatever others
// still ask under it. What they may be writing comes first.
func TestAlexsOwnGoalClosesWhileOthersAsk(t *testing.T) {
	for who, asks := range map[string]struct {
		via    func(*http.Request)
		cwd    string
		closes bool
	}{"别人在看": {noOwner, hostedRepo, true}, "别人在改别的目录": {noOwner, "/work/other", false}, "本人": {viaLocal, "/work/other", false}} {
		h, cmds := ownerSite(t)
		mid := alexsOwn(t, h)
		theirs := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看进度", "mission_id": string(mid), "cwd": asks.cwd}, asks.via).ThreadID
		busy := nextDispatch(t, cmds)
		c := goalNow(t, h, mid)
		c.Revision, c.Phase, c.Node, c.CWD = 1, "checking", "nod_test", hostedRepo
		c.Job = &protocol.ProjectJob{ID: "job", Step: "check", Check: "regression", Finish: "commit", Change: protocol.ProjectChange{Branch: "main"}}
		if _, err := h.store.ChangeControl(t.Context(), mid, store.ControlChange{Now: h.now(), State: c}); err != nil {
			t.Fatal(err)
		}
		passes(t, h, mid)
		if done := statusOf(t, h, mid) == domain.MissionCompleted; done != asks.closes || mustThread(t, h, theirs).Status == "completed" {
			t.Errorf("%s: closed=%v", who, done)
		}
		finishReply(t, h, busy)
		passes(t, h, mid) // the device says so again each time it is asked
		if who != "本人" && statusOf(t, h, mid) != domain.MissionCompleted {
			t.Errorf("%s: it stays open for good", who)
		}
	}
}
