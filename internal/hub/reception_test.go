package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// A desk that is busy leaves its seat to another and goes on as it was, with its tools.
func TestSeatIsLeftByTheBusy(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("整理甲项目的手册", nil)
	old := r.desk
	a := r.turn(1)
	r.mac.begins(a)
	mine := eventAbout(t, a, "整理甲项目的手册")
	listed := func(id domain.ThreadID) bool {
		w := webCall(t, r.h, "GET", "/api/v1/threads", nil, viaLocal)
		return w.Code == 200 && strings.Contains(w.Body.String(), string(id))
	}
	if !listed(old) {
		t.Fatal("what the desk is doing is not in the list")
	}

	next := r.says("用一句话解释日食", nil)
	if next.ThreadID == old || next.Held || readDesk(t.Context(), r.h).Thread != next.ThreadID {
		t.Fatalf("not heard by a new one: %+v", next)
	}
	b := r.work(next.ThreadID, 1)
	if !b.Desk || strings.Contains(b.LedgerBlock, mine) {
		t.Fatalf("desk %v:\n%s", b.Desk, b.LedgerBlock)
	}
	r.told(b, "你是本人的总台", "整理甲项目的手册", string(old), "在做", "上一位接待")
	if th, _ := r.h.store.GetThread(t.Context(), old); th.Title != "整理甲项目的手册" {
		t.Fatalf("it is still called %q", th.Title)
	}
	// What the one that left was asked stays in its own hands, also when it is over.
	r.settles(b, "done", "", eventAbout(t, b, "日食"))
	r.ends(b, "月亮挡住了太阳。")
	time.Sleep(400 * time.Millisecond)
	tendDesk(t.Context(), r.h)
	if got := len(r.turns(next.ThreadID)); got != 1 {
		t.Fatalf("the new one was woken for what another does: %d turns", got)
	}
	r.settles(a, "done", "", mine)
	r.ends(a, "手册整理好了。")
	tell(t, r.h, old, "再补一页目录", nil)
	if again := r.work(old, 2); !again.Desk {
		t.Fatal("its tools changed, so its session would begin again")
	}
}

func TestSeatIsLeftWhenLongUnused(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("记一下周五交材料", nil)
	first := r.desk
	a := r.turn(1)
	r.settles(a, "done", "", eventAbout(t, a, "周五"))
	r.ends(a, "记下了。")

	later := func(by time.Duration) { r.h.SetClock(func() time.Time { return time.Now().Add(by) }) }
	later(seatStale - time.Minute)
	if res := r.says("改成周四", nil); res.ThreadID != first {
		t.Fatalf("still warm: %+v", res)
	}
	b := r.turn(2)
	r.settles(b, "done", "", eventAbout(t, b, "改成周四"))
	r.ends(b, "改好了。")
	later(seatStale + time.Minute)
	res := r.says("明天天气怎么样", nil)
	if res.ThreadID == first {
		t.Fatal("cold, and still asked")
	}
	r.told(r.work(res.ThreadID, 1), "别的对话手上的事", "上一位接待", "改好了")
}

// What adds to another matter goes there word for word and stands there only.
func TestSeatPassesWordsOn(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r.says("整理甲项目的手册", nil)
	old := r.desk
	a := r.turn(1)
	r.settles(a, "done", "", eventAbout(t, a, "整理甲项目的手册"))
	r.ends(a, "手册整理好了。")
	r.h.SetClock(func() time.Time { return time.Now().Add(seatStale + time.Minute) })

	const words = "手册里再补一页目录"
	res := r.says(words, nil)
	b := r.work(res.ThreadID, 1)
	out, why := r.uses(b, protocol.DeskPassTool, map[string]any{"thread_id": old})
	if why != "" || out["thread_id"] != string(old) {
		t.Fatal(why, out)
	}
	checkReceptionStays(t, r, b)
	asks(t, r.h, b, map[string]any{"action": "wrap"}) // it has edited a file, and says that nothing is left of that
	more := r.work(old, 2)
	if !more.Desk || !strings.Contains(more.UserPrompt, words) {
		t.Fatalf("%+v", more)
	}
	r.ends(b, "交过去了。")
	r.ends(more, "目录补好了。")
	if rows := deskRows(t, r.h); len(rows) != 1 || rows[0].Thread != old {
		t.Fatalf("handing over added another matter: %+v", rows)
	}
	got := reads(timelineOf(t, r.h, "").Rows)
	if strings.Count(got, "："+words) != 1 || strings.Contains(got, "交过去了") || !strings.Contains(got, "目录补好了") {
		t.Fatal(got)
	}
	// A second try does not send it twice.
	if _, why := r.uses(b, protocol.DeskPassTool, map[string]any{"thread_id": old}); why == "" || len(r.turns(old)) != 2 {
		t.Fatal(why, len(r.turns(old)))
	}
}

func TestSeatPassesNewWorkToAnother(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r.says("整理甲项目的手册，先问我要哪一版", nil)
	old := r.desk
	a := r.turn(1)
	r.settles(a, "done", "", eventAbout(t, a, "整理甲项目"))
	r.ends(a, "要哪一版？")

	const words = "帮我写个请假条"
	if res := r.says(words, nil); res.ThreadID != old {
		t.Fatalf("%+v", res)
	}
	b := r.turn(2)
	out, why := r.uses(b, protocol.DeskPassTool, map[string]any{})
	to, _ := out["thread_id"].(string)
	if why != "" || to == "" || to == string(old) || readDesk(t.Context(), r.h).Thread != domain.ThreadID(to) {
		t.Fatal(why, out)
	}
	c := r.work(domain.ThreadID(to), 1)
	if !c.Desk || !strings.Contains(c.UserPrompt, words) {
		t.Fatalf("%+v", c)
	}
	r.told(c, "你是本人的总台", words)
	// Handing over is all it did, and leaves nothing to account for.
	r.mac.event(b.SessionID, protocol.EventToolCompleted, ending(b, map[string]any{"id": domain.NewID("step"), "kind": "mcp", "tool": "mcp__alex__" + protocol.DeskPassTool, "status": "ok"}))
	r.ends(b, "换一条办。")
	r.settles(c, "done", "", eventAbout(t, c, words))
	r.ends(c, "请假条写好了。")
	if rows := deskRows(t, r.h); len(rows) != 2 {
		t.Fatalf("handing over hid the original matter: %+v", rows)
	}
	got := reads(timelineOf(t, r.h, "").Rows)
	if strings.Count(got, "："+words) != 1 || strings.Contains(got, "换一条办") || !strings.Contains(got, "请假条写好了") {
		t.Fatal(got)
	}
}

// Words handed on begin with no more than he allows the conversation they go to,
// whatever the desk itself works with.
func TestPassingWordsOnKeepsToTheTiers(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		theirs, picked, later, wants domain.PermissionMode
		toNew                        bool
	}{
		{name: "the other conversation allows less", theirs: domain.PermDefault, wants: domain.PermDefault},
		{name: "a wider pick at the desk does not widen it", theirs: domain.PermDefault, picked: domain.PermAuto, wants: domain.PermDefault},
		{name: "a narrower pick at the desk holds", picked: domain.PermDefault, wants: domain.PermDefault},
		{name: "he allows less by then", later: domain.PermDefault, wants: domain.PermDefault},
		{name: "a narrower pick holds for new work", picked: domain.PermDefault, wants: domain.PermDefault, toNew: true},
		{name: "nothing narrows it", wants: domain.PermAuto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newDeskRig(t, domain.HarnessCodex)
			r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
			inSettings(t, r.h, string(domain.PermAuto))
			r.says("整理甲项目的手册", nil)
			old := r.desk
			a := r.turn(1)
			r.settles(a, "done", "", eventAbout(t, a, "整理甲项目的手册"))
			r.ends(a, "手册整理好了。")
			r.h.SetClock(func() time.Time { return time.Now().Add(seatStale + time.Minute) })

			more := map[string]any{}
			if tc.picked != "" {
				more["permission_mode"] = tc.picked
			}
			res := r.says("手册里再补一页目录", more)
			b := r.work(res.ThreadID, 1)
			if tc.theirs != "" {
				if err := r.h.store.SetSystemState(t.Context(), tierKey(old), string(tc.theirs)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.later != "" {
				inSettings(t, r.h, string(tc.later))
			}
			args := map[string]any{"thread_id": old}
			if tc.toNew {
				args = map[string]any{}
			}
			out, why := r.uses(b, protocol.DeskPassTool, args)
			if why != "" {
				t.Fatal(why)
			}
			to, _ := out["thread_id"].(string)
			n := 1
			if !tc.toNew {
				n = 2
			}
			if got := r.work(domain.ThreadID(to), n).PermissionMode; got != tc.wants {
				t.Fatalf("it works with %s, not %s", got, tc.wants)
			}
		})
	}
}

func TestSeatKeepsQuickLookups(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r.says("核对本地版本", nil)
	cmd := r.turn(1)
	r.mac.begins(cmd)
	for _, step := range []struct{ kind, tool string }{
		{"file", "Read"}, {"command", "shell"}, {"search", "web_search"}, {"thinking", "reasoning"},
		{"mcp", "mcp__alex__alex_desk_inbox"}, {"file", "TodoWrite"}, {"tool", "write_stdin"},
	} {
		payload := ending(cmd, map[string]any{"id": step.tool, "kind": step.kind, "tool": step.tool})
		r.mac.event(cmd.SessionID, protocol.EventToolStarted, payload)
		r.mac.event(cmd.SessionID, protocol.EventToolCompleted, payload)
	}
	if _, why := r.uses(cmd, "alex_ping", map[string]any{}); why != "" {
		t.Fatal(why)
	}
	r.settles(cmd, "done", "", eventAbout(t, cmd, "本地版本"))
	r.mac.answers(cmd, "版本一致。")
	rows := timelineOf(t, r.h, "").Rows
	if !isDesk(t.Context(), r.h, r.desk) || len(rows) != 2 || rows[0].DeskWork || rows[1].Report != "" || rows[1].Text != "版本一致。" {
		t.Fatal(reads(rows))
	}
}

func TestSeatLeavesAfterSilentMinute(t *testing.T) {
	was := seatWorkAfter
	seatWorkAfter = 250 * time.Millisecond
	t.Cleanup(func() { seatWorkAfter = was })
	r := newDeskRig(t, domain.HarnessCodex)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r.says("比较两种设计", nil)
	cmd := r.turn(1)
	r.mac.begins(cmd)
	if !isDesk(t.Context(), r.h, r.desk) {
		t.Fatal("left immediately")
	}
	waitForCondition(t, 3*time.Second, func() bool {
		id := readDesk(t.Context(), r.h).Thread
		return id != "" && id != r.desk
	}, "the timer to move a silent turn without any tool event")
	rows := timelineOf(t, r.h, "").Rows
	if len(rows) != 1 || !rows[0].DeskWork || rows[0].State != "running" {
		t.Fatal(reads(rows))
	}
	r.mac.answers(cmd, "第一种更省空间。")
	if row := lastRow(t, r.h); row.Report != "done" || row.Steps != 0 {
		t.Fatalf("silent work: report %q, steps %d", row.Report, row.Steps)
	}
}

func TestSeatIsLeftAtFirstEdit(t *testing.T) {
	for _, tool := range []string{"Edit", "Write", "apply_patch", "file_change", "mcp__alex__alex_write_file_scoped", "files"} {
		t.Run(tool, func(t *testing.T) {
			ctx := t.Context()
			r := newDeskRig(t, domain.HarnessCodex)
			r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
			r.says("先解释一下版本号", nil)
			a := r.turn(1)
			r.settles(a, "done", "", eventAbout(t, a, "版本号"))
			r.ends(a, "版本号标识一次发布。")
			if id := r.says("更新版本文件", nil).ThreadID; id != r.desk {
				t.Fatal("a direct answer lost its seat")
			}
			b := r.turn(2)
			r.mac.begins(b)
			r.mac.event(b.SessionID, protocol.EventToolStarted, ending(a, map[string]any{"id": "late", "kind": "file", "tool": "Edit"}))
			if err := leaveForWork(ctx, r.h, a.ThreadID, a.SessionID, a.CommandID, false); err != nil || !isDesk(ctx, r.h, r.desk) {
				t.Fatal("a stale timer or edit displaced a later turn", err)
			}
			step := ending(b, map[string]any{"id": "work", "kind": "file", "tool": tool, "target": "version.txt"})
			event := eventAbout(t, b, "更新版本文件")
			switch tool {
			case "files":
				r.mac.event(b.SessionID, protocol.EventAssistantMessage, ending(b, map[string]any{"text": "更新好了。"}))
				if err := leaveForWork(ctx, r.h, b.ThreadID, b.SessionID, b.CommandID, false); err != nil || !isDesk(ctx, r.h, r.desk) {
					t.Fatal("a timer fired after the answer", err)
				}
				r.mac.event(b.SessionID, protocol.EventSessionCompleted, ending(b, map[string]any{"files": []protocol.TurnFile{{Path: "version.txt", Added: 1}}}))
			case "file_change":
				r.mac.event(b.SessionID, protocol.EventToolCompleted, step)
			default:
				r.mac.event(b.SessionID, protocol.EventToolStarted, step)
			}
			next := readDesk(ctx, r.h).Thread
			if next == "" || next == r.desk || !satThere(ctx, r.h, r.desk) {
				t.Fatalf("the seat did not rotate: %q", next)
			}
			if tool != "files" {
				if r.h.AtRest(ctx, r.desk) {
					t.Fatal("work stopped when leaving the desk")
				}
				r.mac.event(b.SessionID, protocol.EventToolCompleted, step)
				if tool != "file_change" {
					r.settles(b, "done", "", event)
				}
				r.mac.answers(b, "更新好了。")
			}
			waitForCondition(t, 3*time.Second, func() bool { return r.state(event) == store.DeskSettled }, "the answered request to leave the inbox")
			rows := timelineOf(t, r.h, "").Rows
			if len(rows) != 4 || rows[1].Report != "" || !rows[2].DeskWork || rows[3].Report != "done" || rows[3].Text != "更新好了。" {
				t.Fatal(reads(rows))
			}
			if id := r.says("解释一下日食", nil).ThreadID; id != next {
				t.Fatalf("next sentence went to %s instead of %s", id, next)
			}
		})
	}
}

// Exercise both triggers while the desk is only coordinating other work.
func checkReceptionStays(t *testing.T, r *deskRig, cmd protocol.DispatchCommandParams) {
	t.Helper()
	ctx := t.Context()
	r.mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": domain.NewID("step"), "kind": "file", "tool": "Edit"}))
	if err := leaveForWork(ctx, r.h, cmd.ThreadID, cmd.SessionID, cmd.CommandID, false); err != nil || !isDesk(ctx, r.h, cmd.ThreadID) {
		t.Fatal("coordination displaced reception", err)
	}
}

func TestSeatStaysForDispatchAndInboxWake(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("整理手册", nil)
	first := r.turn(1)
	event := eventAbout(t, first, "整理手册")
	child := r.starts(first, event, 1, "写手册")
	r.settles(first, "done", "", event)
	checkReceptionStays(t, r, first)
	r.ends(first, "已经派出去了。")
	r.ends(r.work(child, 1), "手册写好了。")
	wake := r.turn(2)
	r.told(wake, "派出的任务做完了")
	checkReceptionStays(t, r, wake)
}
