package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestCronWakeupRecurringRescheduleAndMaxRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, t.TempDir()+"/alex.db", obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := NewService(st, obs.NewMetrics())
	scope := domain.DefaultAuthScope()
	now := time.Date(2026, 12, 11, 0, 30, 0, 0, time.UTC) // 08:30 Asia/Shanghai
	svc.now = func() time.Time { return now }

	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID: "node-1", TenantID: scope.TenantID, Name: "Node 1", State: domain.NodeStateOnline,
		CapacitySlots: 4, HarnessInstances: []string{"mock"}, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}

	th, err := svc.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}

	// Invalid cron expression rejected.
	if _, err := svc.ScheduleThreadWakeup(ctx, scope, ScheduleWakeupInput{
		ThreadID: th.ID,
		Prompt:   "bad cron",
		CronExpr: "not-a-cron",
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid cron, got %v", err)
	}

	// Valid daily 09:00 Asia/Shanghai cron with MaxRuns=2.
	tm1, err := svc.ScheduleThreadWakeup(ctx, scope, ScheduleWakeupInput{
		ThreadID:          th.ID,
		Prompt:            "每日早间节点巡检并汇报异常",
		Reason:            "每日 09:00 早报巡检",
		CronExpr:          "0 9 * * *",
		Timezone:          "Asia/Shanghai",
		MaxRuns:           2,
		HarnessInstanceID: "mock",
	})
	if err != nil {
		t.Fatalf("ScheduleThreadWakeup cron: %v", err)
	}
	wantFirst := time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC) // 09:00 CST = 01:00 UTC
	if !tm1.FireAt.Equal(wantFirst) {
		t.Fatalf("first FireAt = %s, want %s", tm1.FireAt, wantFirst)
	}

	// Fire 1st occurrence -> must auto-schedule 2nd occurrence for tomorrow 09:00 CST.
	now = wantFirst
	if err := svc.HandleThreadWakeupTimer(ctx, tm1); err != nil {
		t.Fatalf("HandleThreadWakeupTimer #1: %v", err)
	}
	listed, err := svc.ListThreadTimers(ctx, scope, th.ID)
	if err != nil {
		t.Fatalf("ListThreadTimers after #1: %v", err)
	}
	var nextTimer *ThreadTimerView
	for i := range listed {
		if listed[i].Timer.ID != tm1.ID {
			nextTimer = &listed[i]
		}
	}
	if nextTimer == nil {
		t.Fatalf("expected rescheduled 2nd cron timer, got %+v", listed)
	}
	wantSecond := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	if !nextTimer.Timer.FireAt.Equal(wantSecond) {
		t.Fatalf("second FireAt = %s, want %s", nextTimer.Timer.FireAt, wantSecond)
	}
	if nextTimer.Payload.RunCount != 1 || nextTimer.Payload.CronExpr != "0 9 * * *" {
		t.Fatalf("unexpected 2nd timer payload: %+v", nextTimer.Payload)
	}

	// Fire 2nd occurrence -> reaches MaxRuns=2, must NOT schedule a 3rd timer.
	now = wantSecond
	if err := svc.HandleThreadWakeupTimer(ctx, nextTimer.Timer); err != nil {
		t.Fatalf("HandleThreadWakeupTimer #2: %v", err)
	}
	after2, err := st.Outbox().ListScheduledTimers(ctx, scope, TimerKindThreadWakeup, 50)
	if err != nil {
		t.Fatalf("ListScheduledTimers after #2: %v", err)
	}
	for _, tm := range after2 {
		var p ThreadWakeupPayload
		if uErr := json.Unmarshal(tm.PayloadJSON, &p); uErr != nil {
			t.Fatalf("unmarshal timer payload: %v", uErr)
		}
		if p.RunCount >= 2 {
			t.Fatalf("expected cron series to stop at MaxRuns=2, found timer with RunCount=%d", p.RunCount)
		}
	}
}
