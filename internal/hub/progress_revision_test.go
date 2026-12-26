package hub

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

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
	waits := append(slices.Clone(rows), ProgressItem{Title: "第四件"}, ProgressItem{Title: "第五件"}, ProgressItem{Title: "第六件"})
	p := Progress{Doing: rows, Owner: waits, Waiting: rows, Done: rows}
	web, dm := p.summaryText(onPage), p.summaryText(nil)
	for _, lane := range []string{"doing", "owner", "waiting", "done"} {
		if strings.Count(web, "(/progress?show="+lane+")") != 1 {
			t.Errorf("missing full list for %s: %s", lane, web)
		}
	}
	// Five of those that wait for him, and one of each other lane.
	for _, result := range []string{web, dm} {
		if strings.Count(result, "另有 1 项") != 1 || strings.Count(result, "另有 2 项") != 3 || strings.Count(result, "首项") != 4 ||
			strings.Count(result, "第二项") != 1 || strings.Count(result, "第三项") != 1 || !strings.Contains(result, "第五件") || strings.Contains(result, "第六件") {
			t.Errorf("wrong summary budget: %s", result)
		}
	}
	if few := (Progress{Owner: rows[:1], Done: waits}).summaryText(onPage); strings.Count(few, "\n- ") != 4 {
		t.Errorf("not four rows: %s", few)
	}
	if strings.Contains(dm, "](/") || strings.Contains((Progress{Doing: rows}).summaryText(onPage), "另有") {
		t.Fatal("invalid destination or false overflow notice")
	}
}

func summaryOf(t *testing.T, h *Hub, web bool) string {
	text, _ := h.progressSummary(t.Context(), web)
	return text
}

// "What got done lately" is answered with what did, and not with four zeros.
func TestProgressSummaryLeavesOutWhatIsEmpty(t *testing.T) {
	h, mac := ownerDesk(t)
	progress := func(web bool) string { return summaryOf(t, h, web) }
	id := map[int]domain.ThreadID{}
	for i := range 6 {
		id[i+1] = chat(t, h, fmt.Sprintf("第 %d 件", i+1), map[string]string{"harness": "cc"}).ThreadID
		mac.answers(mac.dispatched(i+1), "好了")
	}
	want := "现在没有在做的事，也没有在等你的。\n\n**刚完成 · 6** · [另有 2 项，查看全部](/progress?show=done)"
	for _, i := range []int{6, 5, 4, 3} {
		want += fmt.Sprintf("\n- [第 %d 件](/c/%s) · 已回复", i, id[i])
	}
	if got := progress(true); got != want {
		t.Errorf("%s", got)
	}
	if got := progress(false); strings.Contains(got, "](/") || !strings.Contains(got, "**刚完成 · 6** · [另有 2 项，查看全部](https://alex.example.com/progress?show=done)") {
		t.Errorf("%s", got)
	}
	endedAt(t, h, time.Now().Add(-48*time.Hour), id[1], id[2], id[3], id[4], id[5])
	if got := progress(true); !strings.HasSuffix(got, "**刚完成 · 1**\n- [第 6 件](/c/"+string(id[6])+") · 已回复") {
		t.Errorf("%s", got)
	}
	endedAt(t, h, time.Now().Add(-48*time.Hour), id[6])
	if got := progress(true); got != "现在没有在做的事，也没有在等你的。" {
		t.Errorf("%s", got)
	}
	running := chat(t, h, "跑全量备份", map[string]string{"harness": "cc"}).ThreadID
	mac.dispatched(7)
	if got := progress(true); got != "有 1 件在做，没有在等你的。\n\n**正在做 · 1**\n- [跑全量备份](/c/"+string(running)+") · 正在执行" {
		t.Errorf("%s", got)
	}
}

// It says how many got done lately however many there are, and whatever else
// there is to say: goals reached a month ago do not take their place.
func TestProgressSummaryCountsAllThatGotDone(t *testing.T) {
	h, mac := ownerDesk(t)
	for i := range 18 {
		chat(t, h, fmt.Sprintf("第 %d 件", i+1), map[string]string{"harness": "cc"})
		mac.answers(mac.dispatched(i+1), "好了")
	}
	if got := summaryOf(t, h, true); !strings.Contains(got, "**刚完成 · 18** · [另有 14 项，查看全部](/progress?show=done)") {
		t.Errorf("%s", got)
	}
	agent, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		m, _, err := h.store.CreateMission(t.Context(), domain.Mission{AgentID: agent.ID, Title: fmt.Sprintf("上个月的项目 %d", i+1), Status: domain.MissionActive}, "目标", nil, nil, "owner")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.store.Writer().Exec(`UPDATE missions SET status='completed',updated_at=? WHERE id=?`, h.now().Add(-30*24*time.Hour).UTC().Format(time.RFC3339Nano), m.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, title := range []string{"写周报", "核对合同", "跑全量备份", "清理旧日志"} {
		chat(t, h, title, map[string]string{"harness": "cc"})
	}
	if got := summaryOf(t, h, true); !strings.Contains(got, "**刚完成 · 18** · [另有 16 项，查看全部](/progress?show=done)") || strings.Contains(got, "上个月") {
		t.Errorf("%s", got)
	}
	if got := summaryOf(t, h, false); !strings.Contains(got, "**刚完成 · 18** · [另有 16 项，查看全部](https://alex.example.com/progress?show=done)") {
		t.Errorf("%s", got)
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
			if summary := progressText(t, h); !strings.Contains(summary, want) {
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
		lane := p.Interrupted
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
