package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestWorkingStateLedgerBounded500(t *testing.T) {
	var milestones []string
	for i := range 40 {
		milestones = append(milestones, strings.Repeat("milestone_step_", 5)+string(rune('A'+i%26)))
	}
	var files []string
	for range 20 {
		files = append(files, "/workspace/github.com/open-alex/alex/internal/hub/some_deeply_nested_component.go")
	}
	ledger := WorkingStateLedger{
		MissionID:      MissionID(NewID("mis")),
		RevisionNo:     12,
		Objective:      strings.Repeat("Build deterministic personal assistant control plane with multi-node routing. ", 12),
		MilestonesDone: milestones,
		ActiveTask:     "Implement bounded ledger enforcement and prefix freeze verification",
		Blockers: []string{
			"Upstream Anthropic 503 cooldown",
			"Codex MCP elicitation approval required under on-request",
			"Worktree cleanup pending crash test",
			"Fourth blocker should be trimmed cleanly",
		},
		NextAction: "Run E2E scenario G04 and G06 after wiring node journal ack",
		KeyFiles:   files,
		LastError:  strings.Repeat("err detail ", 40),
	}

	rendered, toks := ledger.RenderBounded()
	if toks > MaxLedgerTokens {
		t.Fatalf("ledger tokens = %d > MaxLedgerTokens (%d)\npayload=%s", toks, MaxLedgerTokens, rendered)
	}
	if !strings.Contains(rendered, "NextAction") && !strings.Contains(rendered, "next_action") {
		t.Fatalf("expected next_action preserved in %s", rendered)
	}
	if !strings.Contains(rendered, "objective") {
		t.Fatalf("expected objective preserved in %s", rendered)
	}
}

func TestBoundTaskReportCeiling4000(t *testing.T) {
	small := "short build passed cleanly"
	sum, trunc, toks := BoundTaskReport(small, "/tmp/ref.log")
	if trunc || sum != small || toks == 0 {
		t.Fatalf("unexpected small report handling: trunc=%v toks=%d", trunc, toks)
	}

	large := strings.Repeat("HEADER_LINE_0123456789 ", 400) +
		strings.Repeat("MIDDLE_NOISE_9876543210 ", 5000) +
		strings.Repeat("TAIL_SUMMARY_FOUND_BUG ", 300)
	sum, trunc, toks = BoundTaskReport(large, "transcripts/task_99.log")
	if !trunc {
		t.Fatalf("expected truncation for oversized output")
	}
	if toks > MaxReportTokens {
		t.Fatalf("report tokens = %d > MaxReportTokens (%d)", toks, MaxReportTokens)
	}
	if !strings.Contains(sum, "transcripts/task_99.log") {
		t.Fatalf("missing transcript_ref in bounded summary")
	}
	if !strings.Contains(sum, "HEADER_LINE_") || !strings.Contains(sum, "TAIL_SUMMARY_") {
		t.Fatalf("missing head or tail excerpt in bounded summary")
	}
}

// What the owner named goes last when there is no room, and the goal never goes.
func TestLedgerKeepsGoalAndWhatHeNamed(t *testing.T) {
	long := func(s string) string { return s + strings.Repeat("说得很细的要求", 60) }
	l := WorkingStateLedger{MissionID: "mis_1", RevisionNo: 3, Objective: "交付清单" + strings.Repeat("把每一项都核对清楚", 60), LastError: "上次没过",
		MilestonesDone: []string{"旧的一步"}, KeyFiles: []string{"docs/list.md"}, Constraints: []string{long("甲不许动"), long("乙不许动")}}
	for i := range 20 {
		l.Criteria = append(l.Criteria, long(fmt.Sprintf("标准%02d", i)))
	}
	text, n := l.RenderBounded()
	if n > MaxLedgerTokens || n != EstimateTokens(text) {
		t.Fatalf("%d tokens: %s", n, text)
	}
	var got WorkingStateLedger
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	if utf8.RuneCountInString(got.Objective) < 100 || !strings.HasPrefix(got.Objective, "交付清单") {
		t.Errorf("the goal is down to %q", got.Objective)
	}
	if len(got.Constraints) != 2 || len(got.Criteria) == 0 || got.MilestonesDone != nil || got.KeyFiles != nil {
		t.Errorf("%+v", got)
	}
	if want := fmt.Sprintf("还有 %d 条", 20-len(got.Criteria)); !strings.Contains(got.More, want) || !strings.Contains(got.More, "alex_mission_status") {
		t.Errorf("says %q, not %q", got.More, want)
	}

	short := WorkingStateLedger{MissionID: "mis_1", Objective: "交付清单", Constraints: []string{"不动甲"}}
	for i := range 12 {
		short.Criteria = append(short.Criteria, fmt.Sprintf("标准%02d", i))
	}
	text, _ = short.RenderBounded()
	if !strings.Contains(text, "标准08") || strings.Contains(text, "标准09") || !strings.Contains(text, "还有 3 条") {
		t.Errorf("not ten in all: %s", text)
	}
	short.Criteria = short.Criteria[:3]
	if text, _ = short.RenderBounded(); strings.Contains(text, "alex_mission_status") || !strings.Contains(text, "标准02") {
		t.Errorf("three are few: %s", text)
	}
}
