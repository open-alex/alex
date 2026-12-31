package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func checkDelay(t *testing.T, h *Hub, tid domain.ThreadID, kind string, owner bool) {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/progress", nil, viaLocal)
	var p Progress
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
		t.Fatalf("progress: %d %s", w.Code, w.Body)
	}
	var found int
	for _, it := range append(p.Owner, p.Doing...) {
		if it.Thread != tid {
			continue
		}
		found++
		if kind == "" && it.Delay == nil {
			continue
		}
		if it.Delay == nil || it.Delay.Kind != kind || !strings.Contains(it.Delay.Text, "分钟") || (it.Phase == "attention") != owner {
			t.Fatalf("want %s owner %t, got %+v in %s", kind, owner, it.Delay, it.Phase)
		}
	}
	if found != 1 {
		t.Fatalf("expected one item for %s: %s", tid, w.Body)
	}
	for _, row := range append(p.Home, p.Desk...) {
		if row.Thread == tid {
			if kind != "" && (!strings.Contains(row.Detail, "分钟") || (row.State == resultOwner) != owner || row.State == resultFailed) {
				t.Fatalf("wrong home row: %+v", row)
			}
			return
		}
	}
	t.Fatalf("missing home row for %s", tid)
}

func TestTurnDelaySilentQueueAndDisconnect(t *testing.T) {
	h := newTestHub(t)
	oneAtATime(t, h)
	mac := newStopDevice(t, h, "mac")
	first := chat(t, h, "整理清单", nil)
	cmd := mac.dispatched(1)
	mac.begins(cmd)
	next := chat(t, h, "对账单", nil)
	if !next.Queued {
		t.Fatal("second turn did not queue")
	}
	base := time.Now()
	setTestNow(h, base.Add(11*time.Minute))
	checkDelay(t, h, next.ThreadID, "queued", false)
	checkDelay(t, h, first.ThreadID, "", false)
	setTestNow(h, base.Add(25*time.Minute))
	checkDelay(t, h, first.ThreadID, "silent", false)
	mac.event(cmd.SessionID, protocol.EventToolStarted, map[string]any{"id": "compile", "kind": "command", "tool": "shell", "target": "make"})
	setTestNow(h, base.Add(2*time.Hour))
	checkDelay(t, h, first.ThreadID, "", false)
	mac.event(cmd.SessionID, protocol.EventToolCompleted, map[string]any{"id": "compile", "kind": "command", "status": "ok"})
	checkDelay(t, h, first.ThreadID, "", false)
	mac.drop()
	checkDelay(t, h, first.ThreadID, "offline", false)
	mac.connect(cmd.SessionID)
	checkDelay(t, h, first.ThreadID, "", false)
	checkDelay(t, h, next.ThreadID, "", false)
	if mac.count(protocol.MethodInterruptTurn) != 0 || len(mac.begun()) != 1 {
		t.Fatal("watch changed dispatch")
	}
}

func TestTurnDelayRepeating(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	th := chat(t, h, "看一下记录", nil).ThreadID
	cmd := mac.dispatched(1)
	mac.begins(cmd)
	base := time.Now()
	step := func(i int, kind, target, output string) {
		t.Helper()
		at := base.Add(time.Duration(i) * 4 * time.Minute)
		_, err := h.store.UpsertToolRun(t.Context(), domain.ToolRun{ThreadID: th, SessionID: cmd.SessionID, ID: fmt.Sprint(i), Kind: kind, Tool: "shell", Target: target, OutputPreview: output, Status: "ok", StartedAt: at, CompletedAt: &at})
		if err != nil {
			t.Fatal(err)
		}
		setTestNow(h, at.Add(time.Second))
	}
	for i := 0; i < 4; i++ {
		step(i, "command", "git status", "clean")
	}
	checkDelay(t, h, th, "repeating", false)
	live, err := h.store.LiveTurns(t.Context(), th)
	if err != nil || len(live) != 1 {
		t.Fatal(live, err)
	}
	loop, err := inspectTurn(t.Context(), h, live[0], h.now())
	if err != nil || loop == nil {
		t.Fatal(loop, err)
	}
	quiet, err := inspectTurn(t.Context(), h, live[0], h.now().Add(noOutputAfter))
	if err != nil || quiet == nil || quiet.Kind != "silent" || quiet.key != loop.key {
		t.Fatalf("same episode: %+v %+v %v", loop, quiet, err)
	}
	step(4, "command", "git status", "changed")
	checkDelay(t, h, th, "", false)
	step(5, "file", "new.go", "")
	for i := 6; i < 9; i++ {
		step(i, "command", "git status", "changed")
	}
	checkDelay(t, h, th, "", false)
	for i := 9; i < 13; i++ {
		step(i, "command", "gh run view 123", "pending")
	}
	checkDelay(t, h, th, "", false)
	setTestNow(h, base.Add(time.Hour))
	mac.event(cmd.SessionID, protocol.EventActivityNote, map[string]any{"kind": protocol.ActivityBackground, "text": "compile"})
	setTestNow(h, base.Add(2*time.Hour))
	checkDelay(t, h, th, "", false)
}

func TestTurnDelayDeskOnceAndRecovery(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("派出去整理清单", nil)
	first := r.turn(1)
	id := eventAbout(t, first, "整理清单")
	th := r.starts(first, id, 1, "整理清单")
	r.settles(first, "todo", "等清单", id)
	r.ends(first, "已经交出去了")
	task := r.work(th, 1)
	r.mac.begins(task)
	now := time.Now().Add(25 * time.Minute)
	setTestNow(r.h, now)
	// The rig tends the desk by itself too. A call that meets that one gives way.
	tends := func(done func() bool, msg string) {
		t.Helper()
		waitForCondition(t, 5*time.Second, func() bool { tendDesk(t.Context(), r.h); return done() }, msg)
	}
	notices := func() []store.DeskEvent {
		list, err := r.h.store.OpenDeskDelays(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	tends(func() bool { return len(notices()) > 0 }, "no notice")
	tendDesk(t.Context(), r.h)
	checkDelay(t, r.h, th, "silent", false)
	open := notices()
	if len(open) != 1 || !open[0].Quiet() || len(r.turns(r.desk)) != 1 {
		t.Fatalf("desk was woken or got duplicate notices: %+v", open)
	}
	setTestNow(r.h, now.Add(askAfterNotice+time.Minute))
	tendDesk(t.Context(), r.h)
	checkDelay(t, r.h, th, "silent", true)
	r.mac.event(task.SessionID, protocol.EventToolStarted, map[string]any{"id": "read", "kind": "command", "target": "ls"})
	tends(func() bool { return r.state(open[0].ID) == store.DeskSettled }, "stale inbox notice")
	checkDelay(t, r.h, th, "", false)
	if len(r.turns(r.desk)) != 1 || len(r.turns(th)) != 1 || r.mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatal("unexpected wake, restart or stop")
	}
}

func TestTurnDelayDeskRestartAndDirectWork(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("派出去整理记录", nil)
	first := r.turn(1)
	id := eventAbout(t, first, "整理记录")
	th := r.starts(first, id, 1, "整理记录")
	r.settles(first, "todo", "等记录", id)
	r.ends(first, "已交出去")
	task := r.work(th, 1)
	r.mac.begins(task)
	own := chat(t, r.h, "单独做的事", map[string]string{"harness": "codex"})
	direct := r.work(own.ThreadID, 1)
	r.mac.begins(direct)
	now := time.Now().Add(25 * time.Minute)
	setTestNow(r.h, now)
	deskNews(t.Context(), r.h, r.desk)
	open, err := r.h.store.OpenDeskDelays(t.Context())
	if err != nil || len(open) != 1 || open[0].Thread != th {
		t.Fatalf("unexpected notice: %+v %v", open, err)
	}
	r.mac.drop()
	r.h = restarted(t, r.h)
	setTestNow(r.h, now)
	r.mac.serve(r.h)
	r.mac.connect(task.SessionID, direct.SessionID)
	checkDelay(t, r.h, th, "", false)
	deskNews(t.Context(), r.h, r.desk)
	setTestNow(r.h, now.Add(25*time.Minute))
	deskNews(t.Context(), r.h, r.desk)
	checkDelay(t, r.h, own.ThreadID, "silent", false)
	checkDelay(t, r.h, th, "silent", true)
	var n int
	if err = r.h.store.Reader().QueryRowContext(t.Context(), "SELECT count(*) FROM desk_events WHERE kind='delay'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("notices after restart: %d %v", n, err)
	}
}

func TestTurnDelayWaitAndPendingMission(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	th := chat(t, h, "一小时后接着做", map[string]string{"harness": "cc"}).ThreadID
	cmd := mac.dispatched(1)
	mac.begins(cmd)
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "继续整理"})
	live, err := h.store.LiveTurns(t.Context(), th)
	if err != nil || len(live) != 1 {
		t.Fatal(live, err)
	}
	now := time.Now().Add(30 * time.Minute)
	if s, err := inspectTurn(t.Context(), h, live[0], now); s != nil || err != nil {
		t.Fatalf("registered wait: %+v %v", s, err)
	}
	agent, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateMission(t.Context(), domain.Mission{AgentID: agent.ID, Title: "核对记录"}, "核对记录", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = h.store.EnqueueMissionMailbox(t.Context(), m.ID, store.MissionMailboxItem{Instruction: "整理记录"}); err != nil {
		t.Fatal(err)
	}
	setTestNow(h, now)
	checkDelay(t, h, "", "queued", false)
}
