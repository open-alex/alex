package server

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestFrontDeskActiveRunReplacesStaleTurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		state    domain.RunState
		contains string
		stall    bool
	}{
		{domain.RunStateQueued, "排队", false},
		{domain.RunStateDispatching, "派发", true},
		{domain.RunStateRunning, "codex @local", true},
		{domain.RunStateAwaitingApproval, "等待你的确认", false},
		{domain.RunStateCancelling, "正在停止", false},
		{domain.RunStateOutcomeUnknown, "待核对", false},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			t.Parallel()
			item := frontDeskStreamItemDTO{StatusLine: "上一轮已停止", ActiveHarness: "other", ActiveNodeID: "stale", WorktreePath: "old"}
			run := domain.Run{State: tc.state, NodeID: "local", HarnessInstanceID: "codex", UpdatedAt: time.Now()}
			item.useActiveRun(run)
			if item.ActiveRunUpdatedAt == nil || !item.ActiveRunUpdatedAt.Equal(run.UpdatedAt) {
				t.Fatal("active run timestamp missing or stale")
			}
			if !strings.Contains(item.StatusLine, tc.contains) || item.ActiveNodeID != "local" || item.ActiveHarness != "codex" || item.WorktreePath != "" || (item.ActiveRunStallAt != nil) != tc.stall {
				t.Fatalf("wrong live summary: %+v", item)
			}
			item.OpenGateCount = 1
			item.useActiveRun(run)
			if item.StatusLine != "" {
				t.Fatal("live run masked the pending gate")
			}
		})
	}
}
