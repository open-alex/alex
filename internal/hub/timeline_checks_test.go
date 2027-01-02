package hub

import (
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

// checkRig is a desk that has put a matter off, is woken for it, and has one conversation that
// did part of it.
type checkRig struct {
	*deskRig
	said string          // the matter
	task domain.ThreadID // what was handed out for it
	wake protocol.DispatchCommandParams
}

func newCheckRig(t *testing.T) *checkRig {
	r := &checkRig{deskRig: newDeskRig(t, domain.HarnessCodex)}
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r.says("手册上线以后核对一遍", nil)
	first := r.turn(1)
	r.said = eventAbout(t, first, "手册上线")
	r.task = r.starts(first, r.said, 1, "写手册")
	r.settles(first, "todo", "等手册上线", r.said)
	r.ends(first, "派出去了，上线以后我来核对。")
	r.ends(r.work(r.task, 1), "手册写好了，在排队上线。")
	heard := r.turn(2)
	r.settles(heard, "done", "", eventAbout(t, heard, "做完了"))
	r.ends(heard, "手册写好了，还在排队。")
	r.wake = r.turn(3)
	r.told(r.wake, "你放着没做完的", "unchanged: true")
	return r
}

// settlesAs puts something down about one thing, with whatever else the tool takes.
func (r *deskRig) settlesAs(cmd protocol.DispatchCommandParams, item map[string]any) {
	r.Helper()
	out, why := r.uses(cmd, protocol.DeskSettleTool, map[string]any{"items": []any{item}})
	if raw, _ := json.Marshal(out); why != "" || strings.Contains(string(raw), `"error"`) {
		r.Fatalf("settle %v: %s %s", item, why, raw)
	}
}

func (r *checkRig) unchanged() {
	r.Helper()
	r.settlesAs(r.wake, map[string]any{"event_id": r.said, "as": "todo", "note": "还在排队", "unchanged": true})
}

const stillQueued = "李总，手册仍然没有上线，和刚才比没有变化。"

// shows tells whether the page has that answer, and how many checks it has.
func (r *checkRig) shows(answer string) (shown bool, checks []timelineCheck) {
	r.Helper()
	view := timelineOf(r.T, r.h, "")
	for _, row := range view.Rows {
		shown = shown || strings.Contains(row.Text, answer)
	}
	return shown, view.Checks
}

// Alex woke the desk by itself and it put down that nothing is new: his page gets no answer more,
// only when that was. All of it stays where the desk works, and nothing calls him.
func TestACheckThatFoundNothingStaysOffThePage(t *testing.T) {
	r := newCheckRig(t)
	before := timelineOf(t, r.h, "")
	progress := func() (p Progress, unread int) {
		if w := webCall(t, r.h, "GET", "/api/v1/progress", nil, viaLocal); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatal(w.Code, w.Body)
		}
		if err := r.h.store.Reader().QueryRow(`SELECT (SELECT count(*) FROM threads WHERE unread<>0)+(SELECT count(*) FROM system_state WHERE key LIKE 'unread-reply:%')`).Scan(&unread); err != nil {
			t.Fatal(err)
		}
		return p, unread
	}
	was, unread := progress()
	r.unchanged()
	if live := timelineOf(t, r.h, "").Rows; !live[len(live)-1].Checking {
		t.Fatalf("while it goes on: %s", reads(live))
	}
	r.ends(r.wake, stillQueued)
	after := timelineOf(t, r.h, "")
	said := func(rows []*timelineRow) []*timelineRow { // without the line that it is at it, also once more
		return slices.DeleteFunc(slices.Clone(rows), func(r *timelineRow) bool { return r.Kind == "news" && r.State != "" })
	}
	after.Rows = said(after.Rows)
	if len(before.Rows) != 4 || reads(after.Rows) != reads(said(before.Rows)) {
		t.Fatalf("before\n%s\nafter\n%s", reads(before.Rows), reads(after.Rows))
	}
	if len(after.Checks) != 1 {
		t.Fatalf("%+v", after.Checks)
	}
	c := after.Checks[0]
	report := after.Rows[len(after.Rows)-1]
	if c.Event != r.said || c.Matter.ID != string(r.task) || c.Matter.Title != "写手册" || len(c.About) != 1 || c.About[0] != r.task || time.Since(c.At) > time.Minute || !c.Thread.Desk {
		t.Fatalf("%+v", c)
	}
	// The cell of the matter is the one that said how the work went.
	if report.Matter == nil || report.Matter.ID != string(r.task) || report.Matter.Title != "写手册" || !strings.Contains(strings.Join(report.Events, " "), r.said) {
		t.Fatalf("%+v %v", report.Matter, report.Events)
	}
	if whole := wholeOf(t, r.h, string(c.ID)); whole.Text != stillQueued {
		t.Fatalf("opened from there: %+v", whole)
	}
	if !strings.Contains(openThread(t, r.h, r.desk).said(), stillQueued) {
		t.Fatal("it is gone from the conversation of the desk")
	}
	if now, n := progress(); n != unread || len(now.Owner) != len(was.Owner) || len(now.Done) != len(was.Done) || len(now.Desk) != len(was.Desk) {
		t.Fatalf("it calls him: %d unread, %+v", n, now)
	}
	// Also once somebody else has the seat.
	if err := leaveSeat(t.Context(), r.h, r.desk); err != nil {
		t.Fatal(err)
	}
	if shown, checks := r.shows(stillQueued); shown || len(checks) != 1 {
		t.Fatalf("after the seat changed hands: %v %+v", shown, checks)
	}
}

// What the desk puts down is not enough where something else is on record: the answer is shown.
func TestACheckThatFoundSomethingIsShown(t *testing.T) {
	product := func(t *testing.T, r *checkRig, tid domain.ThreadID, state string) {
		t.Helper()
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := r.h.store.Writer().Exec(`INSERT INTO products(id,thread_id,place,kind,title,commit_id,state,known,created_at,changed_at) VALUES(?,?,?,'code','手册',?,?,1,?,?)`,
			domain.NewID("prd"), tid, state, strings.Repeat("a", 40), state, now, now); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		during func(t *testing.T, r *checkRig)
		stands string
	}{
		"没有登记":          {during: func(_ *testing.T, r *checkRig) { r.settles(r.wake, "todo", "还在排队", r.said) }},
		"这一轮什么都没写":      {during: func(*testing.T, *checkRig) {}},
		"后来又改口":         {during: func(_ *testing.T, r *checkRig) { r.unchanged(); r.settles(r.wake, "todo", "有了新情况", r.said) }},
		"误标，其实上线了":      {during: func(t *testing.T, r *checkRig) { r.unchanged(); product(t, r, r.task, "live") }},
		"误标，其实没过检查":     {during: func(t *testing.T, r *checkRig) { r.unchanged(); product(t, r, r.task, "failed") }},
		"误标，总台自己的那份上线了": {during: func(t *testing.T, r *checkRig) { r.unchanged(); product(t, r, r.desk, "live") }},
		"误标，同时要他定": {stands: standsOwner, during: func(t *testing.T, r *checkRig) {
			r.unchanged()
			if _, why := r.uses(r.wake, ownerRequestTool, map[string]any{"action": "wrap", "need_owner": []string{"请定发哪一版"}}); why != "" {
				t.Fatal(why)
			}
		}},
		"误标，同时问了他": {stands: standsOwner, during: func(t *testing.T, r *checkRig) {
			r.unchanged()
			if _, why := r.uses(r.wake, protocol.ChoiceTool, map[string]any{"question": "发哪一版？", "options": []map[string]string{{"name": "新版", "result": "马上发"}, {"name": "旧版", "result": "不动"}}}); why != "" {
				t.Fatal(why)
			}
		}},
		"误标，同时又派了一件": {during: func(_ *testing.T, r *checkRig) { r.unchanged(); r.starts(r.wake, r.said, 2, "催上线") }},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCheckRig(t)
			tc.during(t, r)
			r.ends(r.wake, stillQueued)
			shown, checks := r.shows(stillQueued)
			if !shown || len(checks) != 0 {
				t.Fatalf("shown %v, %d checks: %s", shown, len(checks), reads(timelineOf(t, r.h, "").Rows))
			}
			for _, row := range timelineOf(t, r.h, "").Rows {
				if !strings.Contains(row.Text, stillQueued) {
					continue
				}
				if tc.stands != "" && row.Stands != tc.stands {
					t.Fatalf("it is %q", row.Stands)
				}
				if name != "误标，同时又派了一件" && (row.Matter == nil || row.Matter.ID != string(r.task)) { // the cell it has already
					t.Fatalf("it is about %+v", row.Matter)
				}
			}
		})
	}
}

// Several things in one turn: one that is not unchanged, and all of it is said. Work that came to
// an end is news whatever the desk puts down.
func TestACheckOfSeveralThings(t *testing.T) {
	for name, wrong := range map[string]bool{"只标了一件": false, "两件都标了": true} {
		t.Run(name, func(t *testing.T) {
			r := newDeskRig(t, domain.HarnessCodex)
			r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
			r.says("手册和账单都弄一下", nil)
			first := r.turn(1)
			said := eventAbout(t, first, "手册和账单")
			a, b := r.starts(first, said, 1, "写手册"), r.starts(first, said, 2, "对账单")
			r.ends(r.work(a, 1), "手册好了")
			broke := r.work(b, 1)
			r.mac.event(broke.SessionID, protocol.EventSessionError, ending(broke, map[string]any{"error_class": "protocol_error", "message": "disk is gone"}))
			r.settles(first, "done", "", said)
			r.ends(first, "派了")
			next := r.turn(2)
			r.settlesAs(next, map[string]any{"event_id": eventAbout(t, next, "手册好了"), "as": "done", "unchanged": true})
			r.settlesAs(next, map[string]any{"event_id": eventAbout(t, next, "没做成"), "as": "done", "unchanged": wrong})
			r.ends(next, "手册好了，账单断了。")
			view := timelineOf(t, r.h, "")
			last := view.Rows[len(view.Rows)-1]
			if last.Text != "手册好了，账单断了。" || len(view.Checks) != 0 || last.Stands != standsBroke {
				t.Fatalf("%s %q %+v", reads(view.Rows), last.Stands, view.Checks)
			}
		})
	}
}

// After two checks without anything new the desk lets go of it and it is his. That is said.
func TestACheckThatLeavesItToHimIsShown(t *testing.T) {
	r := newCheckRig(t)
	r.unchanged()
	r.ends(r.wake, "第一次核对，没有变化。")
	tendDesk(t.Context(), r.h)
	r.wake = r.turn(4)
	r.unchanged()
	r.ends(r.wake, stillQueued)
	waitForCondition(t, 30*time.Second, func() bool { // the one that looks after each turn may be at it
		tendDesk(t.Context(), r.h)
		return r.state(r.said) == store.DeskWaiting
	}, "it is left to him")
	shown, checks := r.shows(stillQueued)
	if row := lastRow(t, r.h); !shown || len(checks) != 1 || row.Stands != standsOwner {
		t.Fatalf("shown %v, %d checks, %q", shown, len(checks), row.Stands)
	}
}

// What he says himself is answered before his eyes, whatever the desk puts down: where he began
// the turn, and where he spoke while the desk was checking.
func TestHisOwnWordsAreAlwaysAnswered(t *testing.T) {
	r := newCheckRig(t)
	r.mac.begins(r.wake)
	if res := r.says("到哪了", map[string]any{"urgent": true, "thread_id": r.desk}); res.ThreadID != r.desk {
		t.Fatalf("%+v", res)
	}
	r.unchanged()
	r.ends(r.wake, "还在排队，没有变化。")
	if shown, checks := r.shows("还在排队，没有变化。"); !shown || len(checks) != 0 {
		t.Fatalf("he spoke meanwhile: shown %v, %d checks: %s", shown, len(checks), reads(timelineOf(t, r.h, "").Rows))
	}

	r = newCheckRig(t)
	r.unchanged()
	r.ends(r.wake, stillQueued)
	again := r.turn(4)
	r.settles(again, "done", "", r.said)
	r.ends(again, "手册上线了。")
	r.says("现在呢", nil)
	his := r.turn(5)
	r.settlesAs(his, map[string]any{"event_id": eventAbout(t, his, "现在呢"), "as": "done", "unchanged": true})
	r.ends(his, "还是没有新进展。")
	if shown, _ := r.shows("还是没有新进展。"); !shown {
		t.Fatal(reads(timelineOf(t, r.h, "").Rows))
	}
}

// A matter that waits for him cannot be called unchanged.
func TestWaitingForHimIsNotUnchanged(t *testing.T) {
	r := newCheckRig(t)
	out, _ := r.uses(r.wake, protocol.DeskSettleTool, map[string]any{"items": []any{map[string]any{"event_id": r.said, "as": "waiting", "note": "请他定", "unchanged": true}}})
	if raw, _ := json.Marshal(out); !strings.Contains(string(raw), "不能写 unchanged") || r.state(r.said) != store.DeskTodo {
		t.Fatal(string(raw), r.state(r.said))
	}
	if w := webCall(t, r.h, http.MethodGet, "/api/v1/timeline?topic="+string(r.task), nil, viaDomain); w.Code == 200 && strings.Contains(w.Body.String(), `"checks"`) {
		t.Fatal("checks on the page of one matter")
	}
}

// A time that has come is a check like any other. What it waited for having happened is news.
func TestACheckAtATimeHePutOff(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r.h.cfg.HomeDir = t.TempDir()
	r.says("一分钟后再看一眼构建", nil)
	first := r.turn(1)
	r.mac.begins(first)
	asks(t, r.h, first, map[string]any{"action": "wait", "until": "time", "seconds": 60, "then": "再看一眼构建"})
	r.settles(first, "done", "", eventAbout(t, first, "再看一眼"))
	r.ends(first, "好的。")
	r.quiet(1)
	comes := func(after time.Duration) {
		r.h.SetClock(func() time.Time { return time.Now().Add(after) })
		r.h.TickTriggers(t.Context())
		r.h.tickControls(t.Context())
		r.h.drainPendingMissions(t.Context())
	}
	comes(61 * time.Second)
	next := r.turn(2)
	r.settlesAs(next, map[string]any{"event_id": eventAbout(t, next, "到点的"), "as": "done", "unchanged": true})
	r.ends(next, "构建还在跑，没有变化。")
	view := timelineOf(t, r.h, "")
	if strings.Contains(reads(view.Rows), "没有变化") || len(view.Checks) != 1 || view.Checks[0].Matter.Title != "再看一眼构建" {
		t.Fatalf("%s %+v", reads(view.Rows), view.Checks)
	}
	var p Progress
	if w := webCall(t, r.h, "GET", "/api/v1/progress", nil, viaLocal); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || len(p.Desk) != 1 || p.Desk[0].State != "answer_only" {
		t.Fatalf("there is something for him to look at: %+v", p.Desk)
	}
	var unread int
	if err := r.h.store.Reader().QueryRow(`SELECT (SELECT count(*) FROM threads WHERE unread<>0)+(SELECT count(*) FROM system_state WHERE key LIKE 'unread-reply:%')`).Scan(&unread); err != nil || unread != 0 {
		t.Fatal("it calls him: ", unread, err)
	}

	r.says("上线了就核对", nil)
	his := r.turn(3)
	r.mac.begins(his)
	commit := strings.Repeat("abc1234567", 4)
	writeBoard(t, r.h, "site", "", map[string]any{"commit": commit, "title": "换图标", "state": "queued"})
	asks(t, r.h, his, map[string]any{"action": "wait", "until": "release", "commit": commit, "then": "核对上线"})
	r.settles(his, "done", "", eventAbout(t, his, "上线了就核对"))
	r.ends(his, "上线以后我来看。")
	writeBoard(t, r.h, "site", "", map[string]any{"commit": commit, "title": "换图标", "state": "live", "version": "1.2"})
	comes(3 * time.Minute)
	live := r.turn(4)
	r.settlesAs(live, map[string]any{"event_id": eventAbout(t, live, "到点的"), "as": "done", "unchanged": true})
	r.ends(live, "已经上线。")
	if view = timelineOf(t, r.h, ""); len(view.Checks) != 1 || view.Rows[len(view.Rows)-1].Text != "已经上线。" {
		t.Fatalf("%s %+v", reads(view.Rows), view.Checks)
	}
}
