package hub

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestAdvanceControl(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	m, _, err := h.store.CreateMission(ctx, domain.Mission{Title: "核对", AgentID: "a"}, "修复", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	call := func(action, body string, owner bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/missions/"+string(m.ID)+"/"+action, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Origin", "http://127.0.0.1")
		if owner {
			req.Header.Set("X-Alex-Web", "1")
		}
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, req)
		return w
	}
	const body = `{"revision":1,"node":"local","cwd":"/tmp/demo","steps":2,"harness":"cc","request_id":"x"}`
	for _, action := range []string{"advance", "pause"} {
		if r := call(action, body, false); r.Code != 403 {
			t.Fatal("owner control required", r.Code)
		}
	}
	for _, bad := range []string{strings.Replace(body, "/tmp/demo", ".", 1), strings.Replace(body, "steps\":2", "steps\":99", 1), body + body, strings.Replace(body, "cc", "pi", 1)} {
		if r := call("advance", bad, true); r.Code != 400 {
			t.Fatal("invalid run", r.Code)
		}
	}
	if _, err := h.UpdateBudgetConfig(ctx, BudgetConfig{DailyCostLimitUSD: 1}); err != nil {
		t.Fatal(err)
	}
	h.RecordTurnUsageAccounting(ctx, true, 1)
	if r := call("advance", body, true); r.Code != 409 || !strings.Contains(r.Body.String(), "每天的上限是 $1.00") {
		t.Fatal("budget", r.Body)
	}
	a := &store.MissionAdvance{Revision: 1, Phase: "review", Remaining: 1, State: "queued", Note: "先复查"}
	_, err = h.store.StartAdvance(ctx, m.ID, store.MissionMailboxItem{RequestID: "pending", Advance: a})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = h.DispatchNextMissionItem(ctx, m.ID); err == nil {
		t.Fatal("continued while budget paused")
	}
	if r := call("pause", "{}", true); r.Code != 200 {
		t.Fatal(r.Body)
	}
	items, err := h.store.ListMissionMailbox(ctx, m.ID)
	if err != nil || len(items) != 1 || items[0].Status != "cancelled" {
		t.Fatal("pause lost", err)
	}
}

func TestAdvancePromptIncludesOwnerDecision(t *testing.T) {
	rev := domain.MissionRevision{RevisionNo: 2, Goal: "检查报告", Constraints: []string{"只读"}, Milestones: []string{"覆盖数据"}}
	it := store.MissionMailboxItem{ID: "new", NodeName: "mini", CWD: "/work", Advance: &store.MissionAdvance{Revision: 2, Note: "只看近七天", Phase: "review"}}
	past := store.MissionMailboxItem{ID: "last", NodeName: "mini", CWD: "/work", Advance: &store.MissionAdvance{Revision: 2, State: "blocked", Summary: "要看多久？"}}
	other := past
	other.CWD = "/other"
	other.Instruction = "无关目录"
	prompt := advancePrompt(rev, it, []store.MissionMailboxItem{past, other})
	for _, want := range []string{"只看近七天", "要看多久？", "只读", "覆盖数据", "检查报告"} {
		if !strings.Contains(prompt, want) {
			t.Fatal("lost", want)
		}
	}
	if strings.Contains(prompt, "无关目录") {
		t.Fatal("unrelated history")
	}
}

// A step of a goal ends with a decision. What the executor said before it stays in
// the conversation and does not stop the goal.
func TestAStepMaySaySomethingBeforeItsDecision(t *testing.T) {
	const words, plan = "测试在后台跑，跑完我再定。", `{"action":"work","task":"核对输出","check":"预期值相同"}`
	for _, harness := range []string{"cc", "codex"} {
		for _, c := range []struct {
			name  string
			shown []string
			text  string
			last  int
			on    bool
		}{
			{"only the decision", []string{plan}, plan, 0, true},
			{"words just before it", []string{words, plan}, plan, 0, true},
			{"an answer before it", []string{words, plan}, words + "\n\n" + plan, len(plan), true},
			{"nothing was shown of it", nil, words + "\n\n" + plan, len(plan), true},
			{"it speaks of a decision", []string{words, plan}, words + "\n\n" + plan, len(words + "\n\n" + plan), false},
			{"the decision came before its last words", []string{plan, words}, plan + "\n\n" + words, len(words), false},
		} {
			t.Run(harness+" "+c.name, func(t *testing.T) {
				h := newTestHub(t)
				mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) {
					d.dirs, d.runs = []string{"/work"}, []domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex}
				})
				m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: "核对", AgentID: "a"}, "修复", nil, nil, "owner")
				if err != nil {
					t.Fatal(err)
				}
				if w := webCall(t, h, http.MethodPost, "/api/v1/missions/"+string(m.ID)+"/advance", map[string]any{"revision": 1, "node": "mac", "cwd": "/work", "steps": 2, "harness": harness, "request_id": "x"}, nil); w.Code >= 300 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				run := mac.dispatched(1)
				for _, s := range c.shown {
					mac.event(run.SessionID, protocol.EventAssistantDelta, ending(run, map[string]any{"text": s}))
				}
				mac.event(run.SessionID, protocol.EventAssistantMessage, ending(run, map[string]any{"text": c.text, "last_answer": c.last}))
				mac.event(run.SessionID, protocol.EventSessionCompleted, ending(run, map[string]any{}))
				var steps []store.MissionMailboxItem
				waitForCondition(t, 10*time.Second, func() bool {
					steps, err = h.store.ListMissionMailbox(t.Context(), m.ID)
					return err == nil && steps[0].Status != "in_flight" && steps[0].Status != "pending"
				}, "the step is not settled")
				if (len(steps) == 2) != c.on {
					t.Errorf("there are %d steps, and the first says %+v", len(steps), steps[0].Advance)
				}
			})
		}
	}
}
