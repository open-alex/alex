package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestReleaseWaitRechecksOpenTasks(t *testing.T) {
	h, _, mid, now := controlPair(t)
	dep := alexsOwn(t, h)
	ctx := t.Context()
	if _, err := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Released: true, Instruction: "发版后验证"}); err != nil {
		t.Fatal(err)
	}
	scope := handsOver(t, h)
	task, err := h.store.CreateTask(ctx, domain.Task{MissionID: dep, Title: "复核当前版本", Status: domain.TaskDone})
	if err != nil {
		t.Fatal(err)
	}
	c, err := h.store.ChangeControl(ctx, dep, store.ControlChange{Now: *now, State: store.MissionControl{
		Revision: 1, Phase: "checking",
		Job: &protocol.ProjectJob{ID: "job", Step: "check", Check: "regression", Finish: "staging"},
	}})
	if err == nil {
		c, err = h.store.Control(ctx, dep)
	}
	if err != nil {
		t.Fatal(err)
	}
	r := protocol.ProjectResult{Status: "passed", Summary: "模拟健康回执", Commit: strings.Repeat("a", 40), BinaryHash: strings.Repeat("b", 64)}
	for range 3 {
		h.recordProjectResult(ctx, dep, c, r)
		c, err = h.store.Control(ctx, dep)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !c.VerifiedJob() {
		t.Fatalf("missing baseline release receipt: %+v", c)
	}
	if err = h.store.UpdateTaskReport(ctx, task.ID, domain.TaskBlocked, "核对未通过", ""); err != nil {
		t.Fatal(err)
	}
	body, err := h.coverageReport(ctx, scope.ThreadID)
	if err != nil || strings.Contains(body, "演练站已更新到这个版本，没有推送") || !strings.Contains(body, "1 个子任务未完成") {
		t.Errorf("handover misreported a later task update: %s, %v", body, err)
	}
	*now = now.Add(time.Minute)
	h.tickControls(ctx)
	waiting, err := h.store.Control(ctx, mid)
	if err != nil || waiting.WaitID == "" || waiting.Asked {
		t.Fatalf("premature release wake or escalation: %+v %v", waiting, err)
	}
	tr, err := h.store.GetTrigger(ctx, waiting.WaitID)
	if err != nil || !tr.Enabled || tr.RunCount != 0 || !strings.Contains(tr.LastError, "子任务") || strings.Contains(tr.LastError, "缺少") {
		t.Fatalf("not an absent release: %+v %v", tr, err)
	}
	if err = h.store.UpdateTaskReport(ctx, task.ID, domain.TaskDone, "核对通过", ""); err != nil {
		t.Fatal(err)
	}
	body, err = h.coverageReport(ctx, scope.ThreadID)
	if err != nil || !strings.Contains(body, "演练站已更新到这个版本，没有推送") || !strings.Contains(body, "上次检查 · "+tr.LastError) {
		t.Fatalf("handover confused a past observation with the current verdict: %s, %v", body, err)
	}
	*now = now.Add(time.Minute)
	h.tickControls(ctx)
	body, err = h.coverageReport(ctx, scope.ThreadID)
	if err != nil || !strings.Contains(body, "演练站已更新到这个版本，没有推送") || strings.Contains(body, "1 个子任务未完成") {
		t.Fatalf("handover did not recover after polling: %s, %v", body, err)
	}
	*now = now.Add(time.Minute)
	h.tickControls(ctx)
	tr, err = h.store.GetTrigger(ctx, waiting.WaitID)
	items, readErr := h.store.ListMissionMailbox(ctx, mid)
	if err != nil || readErr != nil || tr.RunCount != 1 || tr.Enabled || len(items) != 1 || items[0].AuthorID != "condition" {
		t.Fatalf("not exactly one release wake: %+v %v %v", tr, err, readErr)
	}
}
