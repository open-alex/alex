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

// changes ends a turn that has changed something in the project.
func (w *tierDesk) changes(cmd protocol.DispatchCommandParams) { w.leaves(cmd, "c") }

// leaves ends a turn with the project like this. "b" is how it was before.
func (w *tierDesk) leaves(cmd protocol.DispatchCommandParams, tree string) {
	w.Helper()
	w.mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "改好了"}))
	w.mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "b", After: tree}}))
}

// repairs has the check of that change fail, and is the turn that begins then.
func (w *tierDesk) repairs(id domain.ThreadID, why string) protocol.DispatchCommandParams {
	w.Helper()
	mid, c := w.control(id)
	w.h.recordProjectResult(w.Context(), mid, c, protocol.ProjectResult{Status: "failed", Summary: why})
	w.h.drainPendingMissions(w.Context())
	return w.next()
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
		"in the tier chosen for the new conversation": {domain.PermAuto, domain.PermBypass, func(w *tierDesk, _ domain.ThreadID, _ string) protocol.DispatchCommandParams {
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
		// The model puts it off anew in each of these turns.
		"again and again": {domain.PermBypass, domain.PermDefault, func(w *tierDesk, _ domain.ThreadID, title string) protocol.DispatchCommandParams {
			w.d.says(decide.Say, title, 0.9)
			w.home("每分钟做一次", domain.PermDefault)
			w.putOff(w.begun(), words)
			w.putOff(w.wakes(), words)
			return w.wakes()
		}},
		"given more time in the conversation": {domain.PermBypass, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, title string) protocol.DispatchCommandParams {
			w.d.says(decide.Say, title, 0.9)
			w.home("过一会儿再动手", domain.PermDefault)
			w.putOff(w.begun(), words)
			more := w.runs(id)
			asks(w.T, w.h, more, map[string]any{"action": "extend_wait", "at": w.h.now().Add(90 * time.Second).Format(time.RFC3339)})
			w.mac.done(more)
			return w.wakes()
		}},
		"registered on the page, which says it may do anything": {domain.PermAuto, domain.PermAuto, func(w *tierDesk, id domain.ThreadID, _ string) protocol.DispatchCommandParams {
			mid := w.goalIn(id, w.runs(id))
			if got := webCall(w.T, w.h, "POST", "/api/v1/missions/"+string(mid)+"/wait", map[string]any{"kind": "time", "at": time.Now().Add(time.Minute), "thread_id": id, "instruction": words, "permission": "bypass"}, nil); got.Code != 200 {
				w.Fatalf("%d %s", got.Code, got.Body)
			}
			w.change("UPDATE system_state SET value='bypass' WHERE key=?", tierKey(id)) // so that it does not hold it back
			return w.wakes()
		}},
		"from before this was kept, so the settings stand in": {domain.PermBypass, domain.PermAuto, func(w *tierDesk, id domain.ThreadID, _ string) protocol.DispatchCommandParams {
			w.putOff(w.runs(id), words)
			w.change("UPDATE triggers SET schedule_expr=json_remove(schedule_expr,'$.permission') WHERE json_extract(schedule_expr,'$.permission')='bypass'")
			return w.wakes()
		}},
		"from before this was kept, and he picks more there": {domain.PermAuto, domain.PermBypass, func(w *tierDesk, id domain.ThreadID, _ string) protocol.DispatchCommandParams {
			w.putOff(w.runs(id), words)
			w.change("UPDATE triggers SET schedule_expr=json_remove(schedule_expr,'$.permission')")
			w.turnsTo(id, domain.PermBypass)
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
		"made for something put off": {domain.PermBypass, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, title string) {
			cmd := fromHome(w, title, domain.PermDefault)
			asks(w.T, w.h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 60, "then": "接着理", "goal": "整理日志"})
			w.mac.done(cmd)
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
			w.goalIn(id, says(tc.goal))
			cmd := says(tc.change)
			w.changes(cmd)
			waitForCondition(t, 5*time.Second, func() bool { _, c := w.control(id); return c.Phase == "checking" }, "the change to be checked")
			if tc.now != domain.PermAuto {
				w.change("UPDATE system_state SET value=? WHERE key=?", string(tc.now), tierKey(id))
			}
			wantTurnFor(t, w.repairs(id, "两条没过"), "两条没过", tc.want)
		})
	}
}

// The owner set a goal, or had something put off, in ask. Then he picks more in
// that conversation himself, and what Alex goes on with by itself has that as well.
// Nothing else gives it more.
func TestWhatAlexGoesOnWithHasWhatTheOwnerPicksThere(t *testing.T) {
	const words = "把旧的都删了"
	const ask, auto, full = domain.PermDefault, domain.PermAuto, domain.PermBypass
	says := func(tier domain.PermissionMode) func(*tierDesk, domain.ThreadID, string) {
		return func(w *tierDesk, id domain.ThreadID, _ string) {
			tell(w.T, w.h, id, "以后你自己判断，不用每步问我", picks(tier))
			w.mac.done(w.next())
		}
	}
	ways := map[string]struct {
		settings, has, want domain.PermissionMode // has is what the conversation has before
		more                func(w *tierDesk, id domain.ThreadID, title string)
	}{
		"auto, picked there":                        {auto, ask, auto, says(auto)},
		"auto, picked there, which had full access": {auto, full, ask, says(auto)},
		"full access, picked there":                 {full, ask, full, says(full)},
		"nothing picked":                            {full, full, ask, says("")},
		"full access for a sentence from the home page": {full, full, ask, func(w *tierDesk, _ domain.ThreadID, title string) {
			w.d.says(decide.Say, title, 0.9)
			w.home("先看一眼", full)
			w.mac.done(w.next())
		}},
		"full access, picked by a program": {full, full, ask, func(w *tierDesk, id domain.ThreadID, _ string) {
			w.commandLine("先看一眼", id, full)
			w.mac.done(w.next())
		}},
		"nothing picked by a program, where no tier was kept yet": {auto, full, ask, func(w *tierDesk, id domain.ThreadID, _ string) {
			w.change("DELETE FROM system_state WHERE key=?", tierKey(id))
			w.change("UPDATE sessions SET permission_mode='bypass' WHERE thread_id=?", id)
			w.commandLine("先看一眼", id, "")
			w.mac.done(w.next())
		}},
		"full access, picked in the settings": {ask, full, ask, func(w *tierDesk, _ domain.ThreadID, _ string) { inSettings(w.T, w.h, string(full)) }},
	}
	goesOn := map[string]func(w *tierDesk, id domain.ThreadID, first protocol.DispatchCommandParams, more func()) protocol.DispatchCommandParams{
		"put off": func(w *tierDesk, _ domain.ThreadID, first protocol.DispatchCommandParams, more func()) protocol.DispatchCommandParams {
			w.putOff(first, words)
			more()
			return w.wakes()
		},
		"the next step": func(w *tierDesk, id domain.ThreadID, first protocol.DispatchCommandParams, more func()) protocol.DispatchCommandParams {
			mid := w.goalIn(id, first)
			if got := webCall(w.T, w.h, "POST", "/api/v1/missions/"+string(mid)+"/advance", AdvanceRequest{Revision: 1, RequestID: "x", Node: "mac", Harness: domain.HarnessCC, CWD: hostedRepo, Steps: 2}, nil); got.Code != 202 {
				w.Fatalf("%d %s", got.Code, got.Body)
			}
			plans := w.next()
			more()
			w.mac.answers(plans, `{"action":"work","task":"`+words+`","check":"旧的都不在了"}`)
			return w.next()
		},
		"a repair": func(w *tierDesk, id domain.ThreadID, first protocol.DispatchCommandParams, more func()) protocol.DispatchCommandParams {
			asks(w.T, w.h, first, map[string]any{"action": "goal", "goal": "整理日志"})
			w.changes(first)
			checking := func() bool { w.h.tickControls(w.Context()); _, c := w.control(id); return c.Phase == "checking" }
			waitForCondition(w.T, 5*time.Second, checking, "the change to be checked")
			more()
			waitForCondition(w.T, 5*time.Second, checking, "the change to be checked once more")
			return w.repairs(id, words)
		},
	}
	for what, goesOn := range goesOn {
		for name, way := range ways {
			t.Run(what+", "+name, func(t *testing.T) {
				t.Parallel()
				w := newTierDesk(t)
				inSettings(t, w.h, string(way.settings))
				id, title := w.conversation(way.has)
				w.d.says(decide.Say, title, 0.9)
				w.home("一直做到日志都理好", ask)
				wantTurnFor(t, goesOn(w, id, w.begun(), func() { way.more(w, id, title) }), words, way.want)
			})
		}
	}
}

// Work waits for his answer, and he picks more along with it. Every step from then
// on goes by that.
func TestAnAnswerWithMoreIsForTheStepsAfterIt(t *testing.T) {
	w := newTierDesk(t)
	id, _ := w.conversation(domain.PermDefault)
	w.goalIn(id, w.runs(id))
	w.mac.done(w.asksOwner(id))
	w.overdue(id)
	tell(t, w.h, id, "接着改，不用每步问我", picks(domain.PermAuto))
	cmd := w.begun()
	wantTurnFor(t, cmd, "接着改", domain.PermAuto)
	w.changes(cmd)
	waitForCondition(t, 5*time.Second, func() bool { _, c := w.control(id); return c.Phase == "checking" }, "the change to be checked")
	wantTurnFor(t, w.repairs(id, "两条没过"), "两条没过", domain.PermAuto)
}

// He narrows the conversation along with a word on work that is under way. That
// gives the goal no more than it was set in.
func TestAnAnswerWithLessLeavesTheGoalAsItWas(t *testing.T) {
	w := newTierDesk(t)
	id, title := w.conversation(domain.PermBypass)
	w.d.says(decide.Say, title, 0.9)
	w.home("一直做到日志都理好", domain.PermDefault)
	w.goalIn(id, w.begun())
	cmd := w.runs(id)
	w.asksMeanwhile(id)
	stops := w.mac.count(protocol.MethodInterruptTurn)
	tell(t, w.h, id, "以后别全放开", picks(domain.PermAuto))
	w.mac.stopped(stops + 1)
	w.mac.killed(cmd)
	wantTurnFor(t, w.next(), "以后别全放开", domain.PermAuto)
	if _, c := w.control(id); c.Permission != domain.PermDefault {
		t.Errorf("the goal is in %s by now", c.Permission)
	}
}
