package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// endsWaits puts waits on record that ended, each of a mission and a conversation of its own
// and for another of each kind, and one more commit whose release came.
func endsWaits(t *testing.T, h *Hub, n int) (last domain.Trigger) {
	t.Helper()
	ctx := t.Context()
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		th, err := h.store.CreateThread(ctx, domain.Thread{AgentID: ag.ID, PersonaID: per.ID, Title: fmt.Sprintf("对话 %d", i)}, store.ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		m, _, err := h.store.CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: fmt.Sprintf("做完的 %d", i)}, "核对线上版本", nil, nil, "owner")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.store.Writer().ExecContext(ctx, `UPDATE missions SET status='completed', updated_at='2026-01-01T00:00:00Z' WHERE id=?`, m.ID); err != nil {
			t.Fatal(err)
		}
		q := []waitRequest{{Kind: "git", Commit: fmt.Sprintf("abc%04x", i), Branch: "refs/remotes/origin/main"}, {Kind: waitRelease, Commit: fmt.Sprintf("def%04x", i), Board: "site", Subject: "换图标"}, {Kind: waitThread, After: th.ID}, {Kind: "mission", Mission: m.ID}}[i%4]
		q.Thread, q.Instruction = th.ID, "核对线上版本"
		spec, _ := json.Marshal(q)
		at := h.now().Add(-time.Duration(n-i) * time.Hour)
		if last, err = h.store.CreateTrigger(ctx, domain.Trigger{AgentID: ag.ID, MissionID: m.ID, Kind: "condition", ScheduleExpr: string(spec), Prompt: "核对线上版本", RunCount: 1, NextRunAt: at}); err != nil {
			t.Fatal(err)
		}
		if _, err = h.store.Writer().ExecContext(ctx, `UPDATE triggers SET enabled=0,last_run_at=? WHERE id=?`, at.UTC().Format(time.RFC3339Nano), last.ID); err != nil {
			t.Fatal(err)
		}
	}
	return last
}

// readsOf counts how often something asks the database. A pool that keeps no connection
// closes one after every read, and counts that.
func readsOf(h *Hub, do func()) int64 {
	db := h.store.Reader()
	db.SetMaxIdleConns(-1)
	defer db.SetMaxIdleConns(4)
	before := db.Stats().MaxIdleClosed
	do()
	return db.Stats().MaxIdleClosed - before
}

// Every open page reads the state of things over and over, and the minute check, the desk and
// new conversations do as well. What ended long ago must not make that slower, nor longer.
func TestEndedWaitsCostNothing(t *testing.T) {
	size, reads := map[int]int{}, map[int]int64{}
	for _, n := range []int{10, 200} {
		h, _ := ownerDesk(t)
		endsWaits(t, h, n)
		var p Progress
		reads[n] = readsOf(h, func() {
			w := webCall(t, h, "GET", "/api/v1/progress", nil, viaLocal)
			if size[n] = w.Body.Len(); json.Unmarshal(w.Body.Bytes(), &p) != nil || len(p.Conditions) != 0 || p.EndedWaits != n {
				t.Fatalf("%d on record, %d sent: %s", p.EndedWaits, len(p.Conditions), w.Body)
			}
		})
		if reads[n] == 0 {
			t.Fatal("counted no read")
		}
	}
	if reads[10] != reads[200] || size[200]-size[10] > 1 {
		t.Fatalf("reads %v, bytes %v", reads, size)
	}
}

// All of them can still be read, a page at a time, and those of one mission or conversation.
func TestEndedWaitsAreReadByThePage(t *testing.T) {
	h, _ := ownerDesk(t)
	last := endsWaits(t, h, 60)
	read := func(query string) (waits []WaitInfo, next string) {
		t.Helper()
		var v struct {
			Waits []WaitInfo
			Next  string
		}
		w := webCall(t, h, "GET", "/api/v1/waits"+query, nil, viaLocal)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return v.Waits, v.Next
	}
	first, next := read("")
	if len(first) != waitPage || first[0].ID != last.ID || first[0].State != "met" || next != string(first[waitPage-1].ID) {
		t.Fatalf("%d %s", len(first), next)
	}
	rest, none := read("?before=" + next)
	if len(rest) != 10 || none != "" || rest[0].ID >= first[waitPage-1].ID {
		t.Fatalf("%d %q", len(rest), none)
	}
	if first[1].Target != "「换图标」的发布结果" && first[1].Kind == waitRelease || first[0].Title != "做完的 59" {
		t.Fatalf("%+v", first[:2])
	}
	for _, query := range []string{"?mission=" + string(last.MissionID), "?thread=" + string(first[0].Thread)} {
		if got, _ := read(query); len(got) != 1 || got[0].ID != last.ID {
			t.Fatalf("%s: %+v", query, got)
		}
	}
	a := readsOf(h, func() { read("?limit=5") })
	if b := readsOf(h, func() { read("?limit=50") }); a != b {
		t.Fatalf("%d reads for 5, %d for 50", a, b)
	}
}

// A row about a wait that ended keeps it, and the page of its conversation finds what he said
// when he put the work off. Nobody else reads that.
func TestARowKeepsTheEndedWaitItIsAbout(t *testing.T) {
	h, cmds := ownerSite(t)
	const words = "跟进这批上线，有结果就核对"
	tid := newOnWeb(viaDomain)(t, h, "", words).ThreadID
	cmd := nextDispatch(t, cmds)
	writeBoard(t, h, "site", "", map[string]any{"commit": "abcdef0", "state": releaseLive})
	asks(t, h, cmd, releaseArgs("abcdef0"))
	id := controlOf(t, h, tid).WaitID
	finishReply(t, h, cmd)
	setTestNow(h, h.now().Add(2*conditionInterval))
	h.tickControls(t.Context())
	finishReply(t, h, nextDispatch(t, cmds))
	h.tickControls(t.Context())
	endsWaits(t, h, 3)

	var p Progress
	if w := webCall(t, h, "GET", "/api/v1/progress", nil, viaDomain); json.Unmarshal(w.Body.Bytes(), &p) != nil {
		t.Fatal(w.Body)
	}
	if len(p.Replied) != 1 || p.Replied[0].WaitID != id || p.Replied[0].Live != liveNow {
		t.Fatalf("the row: %+v", p.Replied)
	}
	if len(p.Conditions) != 1 || p.Conditions[0].ID != id || p.Conditions[0].State != "met" || p.Conditions[0].Origin == nil || p.EndedWaits != 4 {
		t.Fatalf("%d on record, sent: %+v", p.EndedWaits, p.Conditions)
	}
	for whose, edit := range map[string]func(*http.Request){words: viaDomain, "": noOwner} {
		var v struct{ Waits []WaitInfo }
		w := webCall(t, h, "GET", "/api/v1/waits?thread="+string(tid), nil, edit)
		if json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Waits) != 1 || v.Waits[0].ID != id {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if o := v.Waits[0].Origin; (o != nil) != (whose != "") || o != nil && (o.Text != whose || o.Receipt == "") {
			t.Fatalf("%q: %+v", whose, o)
		}
	}
}

// A mission may be named by the words that woke it. The list of missions reads as it did
// when each of them came with everything it had ever waited for.
func TestAListNamesMissionsByWhatTheyWaitedFor(t *testing.T) {
	h, _ := ownerDesk(t)
	raw := resumeText("复核登录行为先 hold 住，等 abc1234 推到 origin 之后再开始")
	ids := map[domain.MissionID]string{}
	for _, tr := range []domain.Trigger{endsWaits(t, h, 1), endsWaits(t, h, 1)} {
		title, want := shorten(raw, 48), "复核登录行为先 hold 住，等 目标提交 推到 origin 之后再开始"
		if len(ids) == 1 {
			title, want = "等 abc1234 上线后核对", "等 目标提交 上线后核对"
		}
		ledger, _ := json.Marshal(domain.WorkingStateLedger{Objective: raw})
		for _, q := range [][]any{
			{`UPDATE missions SET title=?, ledger_json=? WHERE id=?`, title, string(ledger), tr.MissionID},
			{`UPDATE triggers SET prompt='接着做', schedule_expr='{"kind":"git","commit":"abc1234","branch":"refs/remotes/origin/main"}' WHERE id=?`, tr.ID},
		} {
			if _, err := h.store.Writer().ExecContext(t.Context(), q[0].(string), q[1:]...); err != nil {
				t.Fatal(err)
			}
		}
		ids[tr.MissionID] = want
	}
	var v struct{ Missions []domain.Mission }
	if w := webCall(t, h, "GET", "/api/v1/missions", nil, viaLocal); json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Missions) != 2 {
		t.Fatal(w.Body)
	}
	for _, m := range v.Missions {
		if m.Title != ids[m.ID] {
			t.Errorf("%q, want %q", m.Title, ids[m.ID])
		}
	}
}

// Once a release is through, or Alex is back after one, what waits for it goes on right away
// and only once, not at its next minute.
func TestAReleaseIsNotedRightAway(t *testing.T) {
	for _, when := range []string{"while Alex runs", "while Alex was away"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			h, cmds := ownerSite(t)
			tid := newOnWeb(viaDomain)(t, h, "", "跟进这批上线，有结果就核对").ThreadID
			cmd := nextDispatch(t, cmds)
			writeBoard(t, h, "site", "", map[string]any{"commit": "abcdef0", "state": "queued"})
			asks(t, h, cmd, releaseArgs("abcdef0"))
			finishReply(t, h, cmd)
			id := controlOf(t, h, tid).WaitID
			before, err := h.store.GetTrigger(t.Context(), id)
			if err != nil || !before.NextRunAt.After(h.now().Add(conditionInterval/2)) {
				t.Fatalf("it is looked at soon anyway: %v %v", before.NextRunAt, err)
			}
			live := func() { writeBoard(t, h, "site", "", map[string]any{"commit": "abcdef0", "state": releaseLive}) }
			if when != "while Alex runs" {
				live()
			}
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			h.StartBackground(ctx)
			if when == "while Alex runs" {
				time.Sleep(publishingLook + time.Second) // past the look after its start
				live()
			}
			select {
			case cmd = <-cmds:
				has(t, cmd.UserPrompt, "核对上线结果 abcdef0")
			case <-time.After(3 * publishingLook):
				t.Fatal("it still waits")
			}
			select {
			case again := <-cmds:
				t.Fatalf("went on twice: %s", again.UserPrompt)
			case <-time.After(publishingLook + time.Second):
			}
			if tr, err := h.store.GetTrigger(t.Context(), id); err != nil || tr.RunCount != 1 || tr.Prompt != before.Prompt || tr.ScheduleExpr != before.ScheduleExpr {
				t.Fatalf("%+v %v", tr, err)
			}
		})
	}
}

// What was not waited for has no release on record if its project ever had one, and nothing
// is said of it if that project has no releases.
func TestProjectsThatRelease(t *testing.T) {
	h, _ := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	endsWaits(t, h, 5) // into a branch, a release, two for other work, and into a branch again
	writeBoard(t, h, "site", "", map[string]any{"commit": "abc0004", "state": "queued"})
	list, err := h.store.WaitPage(t.Context(), "", "", "", 5)
	if err != nil || len(list) != 5 {
		t.Fatal(list, err)
	}
	names := map[domain.MissionID]string{}
	for i, name := range []string{"在发布记录里", "等做完", "等对话", "等过发布", "只等过合入"} {
		names[list[i].MissionID] = name
	}
	got, err := projectsThatRelease(t.Context(), h, names)
	if err != nil || len(got) != 2 || !got["在发布记录里"] || !got["等过发布"] {
		t.Fatalf("%v %v", got, err)
	}
}
