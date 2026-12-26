package domain

import (
	"encoding/json"
	"fmt"
	"slices"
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

// The goal keeps the room that it has when nothing else is named. What the owner named is
// first shortened and then fewer, and it says so.
func TestLedgerKeepsGoalAndWhatHeNamed(t *testing.T) {
	render := func(l WorkingStateLedger) (got WorkingStateLedger) {
		t.Helper()
		text, n := l.RenderBounded()
		if n > MaxLedgerTokens || n != EstimateTokens(text) {
			t.Fatalf("%d tokens: %s", n, text)
		}
		if err := json.Unmarshal([]byte(text), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	long := func(s string, runes int) string { return s + strings.Repeat("细", runes-utf8.RuneCountInString(s)) }
	for _, goal := range []int{20, 120, 186, 300, 400, 440, 450, 600} {
		for _, each := range []int{10, 45, 190, 420} {
			l := WorkingStateLedger{MissionID: MissionID(NewID("mis")), RevisionNo: 3, Objective: long("交付清单", goal),
				MilestonesDone: []string{"旧的一步"}, KeyFiles: []string{"docs/list.md"}}
			alone := render(l)
			l.Constraints = []string{long("甲不许动", each), long("乙不许动", each)}
			for i := range 6 {
				l.Criteria = append(l.Criteria, long(fmt.Sprintf("标准%02d", i), each))
			}
			got := render(l)
			if got.Objective != alone.Objective {
				t.Errorf("a goal of %d next to items of %d is down from %d to %d", goal, each, utf8.RuneCountInString(alone.Objective), utf8.RuneCountInString(got.Objective))
			}
			missing, short := 8-len(got.Constraints)-len(got.Criteria), false
			for i, it := range append(slices.Clone(got.Constraints), got.Criteria...) {
				n := utf8.RuneCountInString(it)
				short = short || n < each
				if missing > 0 && n > 30 || n < min(each, 30) {
					t.Errorf("a goal of %d, item %d of %d has %d and %d are missing", goal, i, each, n, missing)
				}
			}
			if len(got.Criteria) > 0 && len(got.Constraints) < 2 {
				t.Errorf("a goal of %d: criteria stay before constraints: %+v", goal, got)
			}
			want := ""
			if missing > 0 {
				want = fmt.Sprintf("还有 %d 条，用 alex_mission_status 看", missing)
			} else if short {
				want = "没写全，用 alex_mission_status 看"
			}
			if !strings.HasSuffix(got.More, want) || want == "" && got.More != "" {
				t.Errorf("a goal of %d next to items of %d says %q, not %q", goal, each, got.More, want)
			}
			if goal == 186 && len(got.Constraints)+len(got.Criteria) != 8 {
				t.Errorf("%d are missing though they fit when shorter", missing)
			}
		}
	}

	short := WorkingStateLedger{MissionID: "mis_1", Objective: "交付清单", Constraints: []string{"不动甲"}}
	for i := range 12 {
		short.Criteria = append(short.Criteria, fmt.Sprintf("标准%02d", i))
	}
	text, _ := short.RenderBounded()
	if !strings.Contains(text, "标准08") || strings.Contains(text, "标准09") || !strings.Contains(text, "还有 3 条") {
		t.Errorf("not ten in all: %s", text)
	}
	short.Criteria = short.Criteria[:3]
	if text, _ = short.RenderBounded(); strings.Contains(text, "alex_mission_status") || !strings.Contains(text, "标准02") {
		t.Errorf("three are few: %s", text)
	}
}
