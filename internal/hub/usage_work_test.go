package hub

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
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
