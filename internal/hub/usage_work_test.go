package hub

import (
	"encoding/json"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestUsageByWorkAndOrigin(t *testing.T) {
	h := privateTestHub(t)
	ctx := t.Context()
	now := time.Now().Local()
	h.SetClock(func() time.Time { return now })
	m, _, err := h.store.CreateMission(ctx, domain.Mission{AgentID: "agt", Title: "整理账单"}, "整理", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	const title = "另一条记录"
	var schedule domain.ThreadID
	work := func(origin store.Origin, status domain.SessionStatus, mid domain.MissionID, command string, uses ...int64) {
		t.Helper()
		th, err := h.store.CreateThread(ctx, domain.Thread{Title: title, MissionID: mid, AgentID: "agt"}, origin)
		if err != nil {
			t.Fatal(err)
		}
		sess, err := h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, Harness: domain.HarnessCodex, Status: status})
		if err != nil {
			t.Fatal(err)
		}
		if origin == store.BySchedule {
			schedule = th.ID
		}
		if command == "old" {
			if _, err = h.store.Writer().ExecContext(ctx, "UPDATE threads SET begun_by='' WHERE id=?", th.ID); err != nil {
				t.Fatal(err)
			}
			command = ""
		}
		for _, n := range uses {
			if err = h.store.RecordUsage(ctx, domain.UsageEvent{SessionID: sess.ID, ThreadID: th.ID, MissionID: mid, Harness: domain.HarnessCodex, CommandID: command, InputTokens: n, OutputTokens: 1, CreatedAt: now.Add(-time.Minute)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	work(store.ByOwner, domain.SessionCompleted, m.ID, "first", 100, 200)
	work(store.ByOwner, domain.SessionInterrupted, m.ID, "second", 300)
	work(store.BySchedule, domain.SessionPausedQuota, "", "daily", 400)
	work(store.ByOther, domain.SessionOutcomeUnknown, "", "elsewhere", 500)
	work(store.ByOwner, domain.SessionFailed, "", "old", 600)
	if err = h.store.RecordUsage(ctx, domain.UsageEvent{SessionID: "classifier", Harness: domain.HarnessCC, InputTokens: 10, CostUSD: 0.02, CreatedAt: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	type row struct {
		Key, Label, Kind string
		Turns, Runs      int
		Tokens           int     `json:"total_tokens"`
		Cost             float64 `json:"cost_usd"`
	}
	type usage struct {
		Totals map[string]any
		Work   []row `json:"by_work"`
		Daily  []store.UsageDailyPoint
	}
	get := func(source string, via func(*http.Request)) (u usage) {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/telemetry/usage?range=7d&begun_by="+source, nil, via)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &u) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return u
	}
	all := get("", viaDomain)
	for _, k := range []string{"succeeded_runs", "failed_runs", "interrupted_runs", "quota_runs", "unknown_runs"} {
		if all.Totals[k] != float64(1) {
			t.Errorf("%s: %+v", k, all.Totals)
		}
	}
	if len(all.Work) != 5 || all.Totals["sessions"] != float64(5) || all.Totals["runs"] != float64(7) {
		t.Fatalf("wrong counts %+v", all)
	}
	sum := 0
	for _, w := range all.Work {
		sum += w.Tokens
	}
	if sum != 2116 || all.Daily[len(all.Daily)-1].Day != now.Format("2006-01-02") {
		t.Errorf("sum=%d days=%+v", sum, all.Daily)
	}
	for origin, tokens := range map[string]int{"owner": 603, "schedule": 401, "other": 501, "alex": 10, "unknown": 601} {
		part := get(origin, viaLocal)
		if len(part.Work) != 1 || part.Work[0].Tokens != tokens {
			t.Fatalf("%s %+v", origin, part)
		}
		r := part.Work[0]
		switch origin {
		case "owner":
			if r.Kind != "mission" || r.Key != string(m.ID) || r.Label != m.Title || r.Turns != 2 || r.Runs != 3 || r.Cost != 0 {
				t.Errorf("work: %+v", r)
			}
		case "schedule":
			if r.Kind != "thread" || r.Key != string(schedule) || r.Label != title || part.Totals["quota_runs"] != float64(1) || part.Totals["sessions"] != float64(1) {
				t.Errorf("task: %+v", part)
			}
		case "alex":
			if r.Kind != "internal" || r.Cost != 0.02 {
				t.Errorf("internal: %+v", r)
			}
		}
	}
	if w := webCall(t, h, "GET", "/api/v1/telemetry/usage?begun_by=unknown-source", nil, viaDomain); w.Code != 400 {
		t.Fatalf("invalid filter: %d", w.Code)
	}
	if u := get("", func(r *http.Request) { r.Header.Del("X-Alex-Web") }); len(u.Work) > 0 {
		t.Fatal("private titles outside the owner's page")
	}
}

// The first report of an instruction may arrive before a model registers the
// new goal. One instruction must not count as a turn for two different goals.
func TestUsageFollowsOneInstructionAcrossGoals(t *testing.T) {
	h, mac := ownerDesk(t)
	ctx := t.Context()
	say := func(tid domain.ThreadID, kind, words string, n int) protocol.DispatchCommandParams {
		t.Helper()
		speak(t, h, "/api/v1/chat/send", map[string]string{"thread_id": string(tid), "harness": kind, "prompt": words}, viaDomain)
		cmd := mac.dispatched(n)
		mac.works(cmd, "cli-"+string(cmd.SessionID))
		return cmd
	}
	record := func(cmd protocol.DispatchCommandParams, in, cached, write, out int64, usd float64) {
		t.Helper()
		mac.spent(cmd, map[string]any{"input_tokens": in, "cached_tokens": cached, "cache_write": write, "output_tokens": out, "cost_usd": usd})
	}
	goal := func(cmd protocol.DispatchCommandParams, title string) domain.MissionID {
		t.Helper()
		asks(t, h, cmd, map[string]any{"action": "goal", "goal": title})
		return mustThread(t, h, cmd.ThreadID).MissionID
	}
	finish := func(cmd protocol.DispatchCommandParams) {
		t.Helper()
		mac.answers(cmd, "核对好了。")
		settled(t, h, cmd.ThreadID)
	}

	a := say("", "cc", "核对第一份账单", 1)
	record(a, 10, 1, 2, 3, .10)
	first := goal(a, "核对甲")
	finish(a)
	if err := h.store.UpdateMissionStatus(ctx, first, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	b := say(a.ThreadID, "cc", "接下来负责另一件事", 2)
	if a.SessionID != b.SessionID {
		t.Fatal("fixture needs the same Claude session across goals")
	}
	record(b, 20, 2, 4, 6, .30)
	second := goal(b, "核对乙")
	if first == second || second == "" {
		t.Fatalf("goal did not change: %s", second)
	}
	record(b, 30, 3, 6, 9, .45)
	// The device may send the previous report again before it sees the ack.
	// Use the same source sequence, command and session.
	replayed, err := json.Marshal(ending(b, map[string]any{"input_tokens": 30, "cached_tokens": 3, "cache_write": 6, "output_tokens": 9, "cost_usd": .45}))
	if err != nil {
		t.Fatal(err)
	}
	if err = h.processNodeEvent(ctx, protocol.NodeEventParams{NodeID: mac.id, SessionID: b.SessionID, Seq: mac.seq, EventType: protocol.EventUsageReported, Payload: replayed}); err != nil {
		t.Fatal(err)
	}
	finish(b)
	c := say(a.ThreadID, "agy", "再核对一次", 3)
	record(c, 40, 4, 0, 7, .4)
	finish(c)
	d := say(a.ThreadID, "agy", "核对附件", 4)
	if d.SessionID != c.SessionID || d.Harness != domain.HarnessAgy {
		t.Fatal("fixture needs an Antigravity session with two running totals")
	}
	record(d, 80, 8, 0, 15, .9)
	finish(d)

	check := func(h *Hub) {
		t.Helper()
		got := webCall(t, h, "GET", "/api/v1/telemetry/usage?range=7d&begun_by=owner", nil, viaDomain)
		var report store.TelemetryUsageReport
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &report) != nil {
			t.Fatal(got.Code, got.Body)
		}
		if len(report.ByWork) != 2 {
			t.Fatalf("unexpected work: %+v", report.ByWork)
		}
		type counts struct {
			turns                 int
			runs, in, cached, out int64
			cost                  float64
		}
		want := map[string]counts{string(first): {1, 1, 13, 1, 3, .1}, string(second): {3, 4, 153, 13, 30, 1.25}}
		for _, row := range report.ByWork {
			n := want[row.Key]
			if row.Kind != "mission" || row.Turns != n.turns || row.Runs != n.runs || row.InputTokens != n.in || row.OutputTokens != n.out || row.TotalTokens != n.in+n.out || row.CachedTokens != n.cached || math.Abs(row.CostUSD-n.cost) > 1e-9 {
				t.Errorf("work: %+v, want %+v", row, n)
			}
			delete(want, row.Key)
		}
		if len(want) > 0 || report.Totals.Runs != 5 || report.Totals.InputTokens != 166 || report.Totals.OutputTokens != 33 || math.Abs(report.Totals.TotalCostUSD-1.35) > 1e-9 {
			t.Fatalf("totals: %+v missing %+v", report.Totals, want)
		}
		foot := footer(t, h, a.ThreadID)
		if foot.InputTokens != 166 || foot.OutputTokens != 33 || math.Abs(foot.CostUSD-1.35) > 1e-9 {
			t.Fatalf("footer: %+v", foot)
		}
	}
	check(h)
	check(rebootHub(t, h, mac))
}
