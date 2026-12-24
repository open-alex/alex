package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// change edits what is stored, as an older version left it.
func (w *tierDesk) change(sql string, args ...any) {
	w.Helper()
	if _, err := w.h.store.Writer().ExecContext(w.Context(), sql, args...); err != nil {
		w.Fatal(err)
	}
}

func (w *tierDesk) turnsTo(id domain.ThreadID, tier domain.PermissionMode) {
	w.Helper()
	tell(w.T, w.h, id, "从现在起换一档", picks(tier))
	w.mac.done(w.next())
	wantTier(w.T, w.h, id, string(tier))
}

// What Alex does later, because the time is up, has no more than the sentence had
// that put it off, nor than the conversation has by then. The rows for that in
// startsOfTurns take each tier. These are the ways in which a wait goes on.
func TestWhatIsPutOffKeepsTheTierItWasSaidIn(t *testing.T) {
	const words = "把旧的都删了"
	for name, tc := range map[string]struct {
		has  domain.PermissionMode // what the conversation has at first
		want domain.PermissionMode
		run  func(w *tierDesk, id domain.ThreadID, title string) protocol.DispatchCommandParams
	}{
		"in full access, which was for one sentence": {domain.PermAuto, domain.PermAuto, func(w *tierDesk, _ domain.ThreadID, _ string) protocol.DispatchCommandParams {
			w.d.says(decide.New, "", 0.95)
			w.home("过一会儿再动手", domain.PermBypass)
			w.putOff(w.begun(), words)
			return w.wakes()
		}},
		"the conversation has less by now": {domain.PermAuto, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, _ string) protocol.DispatchCommandParams {
			w.putOff(w.runs(id), words)
			w.turnsTo(id, domain.PermDefault)
			return w.wakes()
		}},
		"the conversation has more by now": {domain.PermDefault, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, _ string) protocol.DispatchCommandParams {
			w.putOff(w.runs(id), words)
			w.turnsTo(id, domain.PermBypass)
			return w.wakes()
		}},
		// The model puts it off anew in each of these turns.
		"again and again": {domain.PermBypass, domain.PermDefault, func(w *tierDesk, _ domain.ThreadID, title string) protocol.DispatchCommandParams {
			w.d.says(decide.Say, title, 0.9)
			w.home("每分钟做一次", domain.PermDefault)
			w.putOff(w.begun(), words)
			w.putOff(w.wakes(), "别的")
			return w.wakes()
		}},
		"again and again, and one time had less": {domain.PermAuto, domain.PermAuto, func(w *tierDesk, id domain.ThreadID, _ string) protocol.DispatchCommandParams {
			w.putOff(w.runs(id), words)
			w.turnsTo(id, domain.PermDefault)
			once := w.wakes()
			wantTurnFor(w.T, once, words, domain.PermDefault)
			w.putOff(once, "别的")
			w.turnsTo(id, domain.PermAuto)
			return w.wakes()
		}},
		"given more time in the conversation": {domain.PermBypass, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, title string) protocol.DispatchCommandParams {
			w.d.says(decide.Say, title, 0.9)
			w.home("过一会儿再动手", domain.PermDefault)
			w.putOff(w.begun(), words)
			more := w.runs(id)
			asks(w.T, w.h, more, map[string]any{"action": "extend_wait", "seconds": 90})
			w.mac.done(more)
			return w.wakes()
		}},
		"given more time with less": {domain.PermAuto, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, title string) protocol.DispatchCommandParams {
			w.putOff(w.runs(id), words)
			w.d.says(decide.Say, title, 0.9)
			w.home("再等一会儿", domain.PermDefault)
			more := w.begun()
			asks(w.T, w.h, more, map[string]any{"action": "extend_wait", "seconds": 90})
			w.mac.done(more)
			return w.wakes()
		}},
		"registered on the page, which says it may do anything": {domain.PermAuto, domain.PermAuto, func(w *tierDesk, id domain.ThreadID, _ string) protocol.DispatchCommandParams {
			mid := w.goalIn(id, w.runs(id))
			if got := webCall(w.T, w.h, "POST", "/api/v1/missions/"+string(mid)+"/wait", map[string]any{"kind": "time", "at": time.Now().Add(time.Minute), "thread_id": id, "instruction": words, "permission": "bypass"}, nil); got.Code != 200 {
				w.Fatalf("%d %s", got.Code, got.Body)
			}
			w.turnsTo(id, domain.PermBypass)
			return w.wakes()
		}},
		"from before this was kept, so the settings stand in": {domain.PermBypass, domain.PermAuto, func(w *tierDesk, id domain.ThreadID, _ string) protocol.DispatchCommandParams {
			w.putOff(w.runs(id), words)
			w.change("UPDATE triggers SET schedule_expr=json_remove(schedule_expr,'$.permission') WHERE json_extract(schedule_expr,'$.permission')='bypass'")
			return w.wakes()
		}},
		// Before 2026-12-24 reading only was one to choose.
		"in a conversation that only reads": {domain.PermAuto, domain.PermPlan, func(w *tierDesk, id domain.ThreadID, _ string) protocol.DispatchCommandParams {
			w.putOff(w.runs(id), words)
			w.change("DELETE FROM system_state WHERE key=?", tierKey(id))
			w.change("UPDATE sessions SET permission_mode='plan' WHERE thread_id=?", id)
			return w.wakes()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newTierDesk(t)
			id, title := w.conversation(tc.has)
			wake := tc.run(w, id, title)
			wantTurnFor(t, wake, words, tc.want)
			shown, _ := shownTier(t, w.h, wake.ThreadID)
			line := "这一轮按「" + tierName(tc.want) + "」执行"
			if tc.want == domain.PermPlan {
				line = "这一轮只读，可以查看，不改文件，不提交或部署。"
			}
			if !strings.Contains(wake.UserPrompt, line) {
				t.Errorf("the model is not told: %s", wake.UserPrompt)
			}
			if said := openThread(t, w.h, wake.ThreadID).said(); strings.HasSuffix(said, line+"，这条对话仍是「"+tierName(domain.PermissionMode(shown))+"」。") != (shown != string(tc.want)) {
				t.Errorf("it is in %s and says\n%s", shown, said)
			}
		})
	}
}

func wantTurnFor(t *testing.T, cmd protocol.DispatchCommandParams, words string, tier domain.PermissionMode) {
	t.Helper()
	if !strings.Contains(cmd.UserPrompt, words) || cmd.PermissionMode != tier {
		t.Fatalf("%q in %s, want %q in %s", cmd.UserPrompt, cmd.PermissionMode, words, tier)
	}
}

// The same for a goal. It has the tier it was set in, and less once he goes on
// with it in less.
func TestAGoalKeepsTheTierItWasSetIn(t *testing.T) {
	const words = "把旧的都删了"
	goal := func(w *tierDesk, cmd protocol.DispatchCommandParams, args map[string]any) {
		args["action"] = "goal"
		asks(w.T, w.h, cmd, args)
		w.mac.done(cmd)
	}
	fromHome := func(w *tierDesk, title string, tier domain.PermissionMode) protocol.DispatchCommandParams {
		w.d.says(decide.Say, title, 0.9)
		w.home("一直做到日志都理好", tier)
		return w.begun()
	}
	for name, tc := range map[string]struct {
		settings, want domain.PermissionMode
		run            func(w *tierDesk, id domain.ThreadID, title string)
	}{
		"set in the conversation": {domain.PermBypass, domain.PermBypass, func(w *tierDesk, id domain.ThreadID, _ string) {
			goal(w, w.runs(id), map[string]any{"goal": "整理日志"})
		}},
		"told once more, with less": {domain.PermBypass, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, title string) {
			goal(w, w.runs(id), map[string]any{"goal": "整理日志"})
			goal(w, fromHome(w, title, domain.PermDefault), map[string]any{"goal": "整理日志"})
		}},
		"told once more, with more": {domain.PermBypass, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, title string) {
			goal(w, fromHome(w, title, domain.PermDefault), map[string]any{"goal": "整理日志"})
			goal(w, w.runs(id), map[string]any{"goal": "整理日志"})
		}},
		"another conversation goes on with it, with less": {domain.PermBypass, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, _ string) {
			goal(w, w.runs(id), map[string]any{"goal": "整理日志"})
			other, _ := w.conversation(domain.PermDefault)
			goal(w, w.runs(other), map[string]any{"goal": "整理日志", "mission_id": mustThread(w.T, w.h, id).MissionID})
		}},
		"there was only a reminder before": {domain.PermBypass, domain.PermBypass, func(w *tierDesk, id domain.ThreadID, title string) {
			cmd := fromHome(w, title, domain.PermDefault)
			asks(w.T, w.h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 60, "then": "喝水", "answer_only": true})
			w.mac.done(cmd)
			goal(w, w.runs(id), map[string]any{"goal": "整理日志"})
			w.mac.done(w.wakes())
		}},
		"from before this was kept, so the settings stand in": {domain.PermAuto, domain.PermAuto, func(w *tierDesk, id domain.ThreadID, _ string) {
			goal(w, w.runs(id), map[string]any{"goal": "整理日志"})
			mid, c := w.control(id)
			c.Permission = ""
			w.saves(mid, c)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newTierDesk(t)
			inSettings(t, w.h, string(tc.settings))
			id, title := w.conversation(domain.PermBypass)
			tc.run(w, id, title)
			mid := mustThread(t, w.h, id).MissionID
			m, _, err := w.h.store.GetMission(t.Context(), mid)
			if err != nil {
				t.Fatal(err)
			}
			if got := webCall(t, w.h, "POST", "/api/v1/missions/"+string(mid)+"/advance", AdvanceRequest{Revision: m.CurrentRevisionNo, RequestID: "x", Node: "mac", Harness: domain.HarnessCC, CWD: hostedRepo, Steps: 2}, nil); got.Code != 202 {
				t.Fatalf("%d %s", got.Code, got.Body)
			}
			plans := w.next()
			wantTurnFor(t, plans, "核对目标", domain.PermPlan)
			w.mac.answers(plans, `{"action":"work","task":"`+words+`","check":"旧的都不在了"}`)
			wantTurnFor(t, w.next(), words, tc.want)
		})
	}
}

// A check failed and Alex has it repaired by itself. The repair may do what the
// turn that made the change could, and what the goal may, whichever is less.
func TestARepairHasNoMoreThanTheChangeHad(t *testing.T) {
	for name, tc := range map[string]struct{ goal, change, now, want domain.PermissionMode }{
		"the change was made in less": {domain.PermAuto, domain.PermDefault, domain.PermAuto, domain.PermDefault},
		"the goal was set in less":    {domain.PermDefault, domain.PermAuto, domain.PermAuto, domain.PermDefault},
		"the conversation has less":   {domain.PermAuto, domain.PermAuto, domain.PermDefault, domain.PermDefault},
		"nobody took anything away":   {domain.PermAuto, domain.PermAuto, domain.PermAuto, domain.PermAuto},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newTierDesk(t)
			id, title := w.conversation(domain.PermAuto)
			says := func(tier domain.PermissionMode) protocol.DispatchCommandParams {
				w.d.says(decide.Say, title, 0.9)
				w.home("改完接口再更新文档", tier)
				return w.begun()
			}
			mid := w.goalIn(id, says(tc.goal))
			cmd := says(tc.change)
			w.mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "改好了"}))
			w.mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "b", After: "c"}}))
			waitForCondition(t, 5*time.Second, func() bool { _, c := w.control(id); return c.Phase == "checking" }, "the change to be checked")
			if tc.now != domain.PermAuto {
				w.change("UPDATE system_state SET value=? WHERE key=?", string(tc.now), tierKey(id))
			}
			_, c := w.control(id)
			w.h.recordProjectResult(t.Context(), mid, c, protocol.ProjectResult{Status: "failed", Summary: "两条没过"})
			w.h.drainPendingMissions(t.Context())
			wantTurnFor(t, w.next(), "两条没过", tc.want)
		})
	}
}
