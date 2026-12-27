package hub

import (
	"context"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Deliver a complete turn over the device connection. No synthetic control
// ticks: both the first check and the later result must arrive before the
// first ten-second maintenance pass, without another request from the owner.
func TestShortCheckFinishesBeforeMaintenance(t *testing.T) {
	s := newSite(t)
	_, mid, turn := s.goal("把登录页的字调大并检查", "调大登录页的字")
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	s.h.StartBackground(ctx)
	s.edit("login.go", "2")
	s.stops(turn, "done")
	began := time.Now()
	waitForCondition(t, 4*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.titles) > 0
	}, "start an independent check")
	s.checks("passed")
	waitForCondition(t, 4*time.Second, func() bool {
		c := s.control(mid)
		return c.Uncommitted == nil && len(c.Evidence) > 0
	}, "persist the result of the running check")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.commits != 1 || s.committed["login.go"] != "2" {
		t.Errorf("expected one commit of the checked contents, got %d", s.commits)
	}
	t.Logf("hand-off to stored result: %s", time.Since(began))
}

func TestLongCheckFallsBackToMaintenance(t *testing.T) {
	s := newSite(t)
	_, mid := underCheck(s)
	ctx := t.Context()
	c := s.control(mid)
	started := c.Job.ID
	before := s.mac.count(protocol.MethodProjectJob)
	recent := map[domain.MissionID]int{mid: quickProjectReads}
	for range quickProjectReads + 2 {
		s.h.pollRecentChecks(ctx, recent)
	}
	if len(recent) != 0 || s.mac.count(protocol.MethodProjectJob)-before != quickProjectReads {
		t.Fatal("long checks must revert to the normal polling interval")
	}
	if s.control(mid).Job.ID != started {
		t.Fatal("querying the check restarted it")
	}
	s.checks("passed")
	s.h.tickControls(ctx)
	s.wants(mid, "等你", "confirm", "检查通过，已提交")
}
