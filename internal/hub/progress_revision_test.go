package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func onPage(path string) string { return path }

func TestProgressSummaryAccountsForEveryLane(t *testing.T) {
	rows := []ProgressItem{
		{Title: "首项", Detail: "逐步核对"},
		{Title: "第二项"},
		{Title: "第三项"},
	}
	p := Progress{Doing: rows, Owner: rows, Waiting: rows, Done: rows}
	web, dm := p.summaryText(onPage), p.summaryText(nil)
	for _, lane := range []string{"doing", "owner", "waiting", "done"} {
		if strings.Count(web, "(/progress?show="+lane+")") != 1 {
			t.Errorf("missing full list for %s: %s", lane, web)
		}
	}
	for _, result := range []string{web, dm} {
		if strings.Count(result, "另有 2 项") != 4 || strings.Count(result, "首项") != 4 ||
			strings.Contains(result, "第二项") {
			t.Errorf("wrong summary budget: %s", result)
		}
	}
	if strings.Contains(dm, "](/") || strings.Contains((Progress{Doing: rows}).summaryText(onPage), "另有") {
		t.Fatal("invalid destination or false overflow notice")
	}
}

func TestProgressSummaryKeepsDuplicateChatsDistinct(t *testing.T) {
	p := Progress{Owner: []ProgressItem{
		{Title: "[旧入口](/unrelated)", Thread: "thr_a"},
		{Title: "[旧入口](/unrelated)", Thread: "thr_b"},
	}}
	web, dm := p.summaryText(onPage), p.summaryText(nil)
	for _, label := range []string{"第 1 项", "第 2 项"} {
		if !strings.Contains(web, label) || !strings.Contains(dm, label) {
			t.Fatal("duplicate label not distinguished", web, dm)
		}
	}
	if strings.Contains(web, "](/unrelated)") || !strings.Contains(web, "](/c/thr_a)") ||
		!strings.Contains(web, "](/c/thr_b)") || strings.Contains(dm, "](/") {
		t.Fatal("wrong destination", web, dm)
	}
}

func TestProgressAfterGoalRevision(t *testing.T) {
	for _, tc := range []struct {
		name, status, state string
	}{
		{"ready", "done", "ready"},
		{"blocked", "done", "blocked"},
		{"paused", "cancelled", "paused"},
		{"manual", "done", ""},
		{"manual failure", "failed", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			h, _, mid, _ := controlPair(t)
			item := store.MissionMailboxItem{ThreadID: "old", Status: tc.status, Instruction: "核查旧站点"}
			want := item.Instruction
			if tc.status == "failed" {
				want = "没能交给设备执行"
			}
			if tc.state != "" {
				want = "旧站点验收结论"
				item.Advance = &store.MissionAdvance{Revision: 1, State: tc.state, Summary: want}
			}
			if _, _, err := h.store.EnqueueMissionMailbox(ctx, mid, item); err != nil {
				t.Fatal(err)
			}
			if summary := h.progressSummary(ctx, true); !strings.Contains(summary, want) {
				t.Fatalf("missing original progress: %s", summary)
			}
			cover := handsOver(t, h)
			if _, _, err := h.store.ReviseMission(ctx, mid, "验证新站点", nil, nil, "owner", "变更范围"); err != nil {
				t.Fatal(err)
			}
			p, err := h.progress(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !hasCard(p.Idle, mid) || hasCard(p.Owner, mid) || hasCard(p.Doing, mid) || hasCard(p.Done, mid) {
				t.Fatal("nothing is planned for the new goal yet", p)
			}
			for _, row := range p.Idle {
				if row.Mission == mid && row.Thread != "" {
					t.Errorf("offered old execution as current: %s", row.Thread)
				}
			}
			audit, err := h.auditAnswer(ctx, mid)
			if err != nil {
				t.Fatal(err)
			}
			report, err := h.coverageReport(ctx, cover.ThreadID)
			if err != nil {
				t.Fatal(err)
			}
			if text := p.summaryText(onPage); strings.Contains(text, want) || !strings.Contains(text, "待开始") {
				t.Errorf("progress misreported current work: %s", text)
			}
			for text, current := range map[string]string{audit: "第 2 版暂无执行指令", report: "还没开始"} {
				if strings.Contains(text, want) || !strings.Contains(text, current) {
					t.Errorf("misreported current work, no %q: %s", current, text)
				}
			}
			history, err := h.store.ListMissionMailbox(ctx, mid)
			if err != nil || len(history) != 1 || history[0].Instruction != item.Instruction {
				t.Fatalf("lost history: %+v %v", history, err)
			}
		})
	}
}

func TestProgressAcrossInFlightRevision(t *testing.T) {
	ctx := t.Context()
	h, _, mid, _ := controlPair(t)
	item, err := h.store.StartAdvance(ctx, mid, store.MissionMailboxItem{
		RequestID: "start", ThreadID: "old", Instruction: "旧检查",
		Advance: &store.MissionAdvance{Revision: 1, Phase: "review", State: "queued"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if claimed, e := h.store.ClaimNextMissionMailboxItem(ctx, mid); e != nil || claimed == nil {
		t.Fatal("claim", e)
	}
	if _, _, err = h.store.ReviseMission(ctx, mid, "验证新站点", nil, nil, "owner", "变更范围"); err != nil {
		t.Fatal(err)
	}
	check := func(doing bool, thread domain.ThreadID, detail string) {
		t.Helper()
		p, e := h.progress(ctx)
		if e != nil {
			t.Fatal(e)
		}
		lane := p.Owner
		if doing {
			lane = p.Doing
		}
		for _, row := range lane {
			if row.Mission == mid && row.Thread == thread && strings.Contains(row.Detail, detail) {
				return
			}
		}
		t.Fatalf("want doing=%v thread=%s detail=%s, got %+v", doing, thread, detail, p)
	}
	check(true, "old", "旧版本指令仍在执行")
	if _, _, err = h.store.EnqueueMissionMailbox(ctx, mid, store.MissionMailboxItem{ThreadID: "new", Instruction: "新版检查"}); err != nil {
		t.Fatal(err)
	}
	check(true, "old", "新指令已排队")
	if err = h.store.MarkMissionUnknown(ctx, mid, item.ID); err != nil {
		t.Fatal(err)
	}
	check(false, "old", "旧版本执行结果待核对")
	if err = h.store.ReviewMissionRun(ctx, mid, item.ID); err != nil {
		t.Fatal(err)
	}
	check(true, "new", "新版检查")
}
