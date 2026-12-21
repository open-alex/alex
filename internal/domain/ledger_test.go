package domain

import (
	"strings"
	"testing"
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
