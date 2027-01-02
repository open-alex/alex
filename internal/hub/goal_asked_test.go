package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
)

const throughMark = "[负责到底]"

// A new goal that begins like an old one goes to the desk and not into the old conversation,
// and the turn is told to set it. What only looks like the same words is not.
func TestAGoalInWordsGoesToTheDesk(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCC)
	old := r.says("负责到底：把导出修好", map[string]any{"force_new_session": true})
	r.ends(r.work(old.ThreadID, 1), "修好了，已上线。")
	d := sorted(t, r.h)
	const goal = "负责到底：手机上不要卡"
	d.mu.Lock()
	d.goals = []string{goal}
	d.mu.Unlock()
	d.says(decide.Say, "把导出修好", .97)
	got := r.says(goal, nil)
	if got.ThreadID == old.ThreadID || got.ThreadID != readDesk(t.Context(), r.h).Thread {
		t.Fatalf("it went into the old conversation: %+v", got)
	}
	if cmd := r.work(got.ThreadID, 1); strings.Count(cmd.LedgerBlock, throughMark) != 1 {
		t.Fatalf("it is not told to set a goal:\n%s", cmd.LedgerBlock)
	}
	if got = r.says("导出的文件名也改一下", nil); got.ThreadID != old.ThreadID {
		t.Fatalf("an addition no longer goes where it belongs: %+v", got)
	}
	if cmd := r.work(old.ThreadID, 2); strings.Contains(cmd.LedgerBlock, throughMark) {
		t.Fatalf("told to set a goal without being asked:\n%s", cmd.LedgerBlock)
	}
}

// It is the same where he says it in a conversation itself, until there is a goal.
func TestAGoalInWordsIsHeardInAConversation(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	d.mu.Lock()
	d.goals = []string{"一直推到做完"}
	d.mu.Unlock()
	first := chat(t, h, "看看导出", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	if strings.Contains(cmd.LedgerBlock, throughMark) {
		t.Fatal(cmd.LedgerBlock)
	}
	mac.works(cmd, "cli-1")
	mac.ran(cmd, "看过了。")
	chat(t, h, "一直推到做完，别停", map[string]string{"harness": "cc", "thread_id": string(first.ThreadID)})
	if cmd = mac.dispatched(2); !strings.Contains(cmd.LedgerBlock, throughMark) {
		t.Fatalf("not told:\n%s", cmd.LedgerBlock)
	}
	mac.works(cmd, "cli-1")
	asks(t, h, cmd, map[string]any{"action": "goal", "goal": "导出修好", "milestones": []string{"能导出"}})
	if g := pursuitIn(t.Context(), h, first.ThreadID); !g.active() {
		t.Fatalf("no goal: %+v", g)
	}
}

// What one wait after the other was to do is no goal of his: the page offers none to go on
// with, and the one he sets then takes its place.
func TestWaitsAreNoGoal(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("一分钟后再看一眼构建", nil)
	first := r.turn(1)
	r.mac.begins(first)
	asks(t, r.h, first, map[string]any{"action": "wait", "until": "time", "seconds": 60, "then": "再看一眼构建"})
	r.settles(first, "done", "", eventAbout(t, first, "再看一眼"))
	r.ends(first, "好的。")
	tell(t, r.h, r.desk, "改成看部署，十分钟后", nil)
	next := r.turn(2)
	r.mac.begins(next)
	asks(t, r.h, next, map[string]any{"action": "cancel_wait"})
	asks(t, r.h, next, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "看一眼部署"})
	r.settles(next, "done", "", eventAbout(t, next, "改成看部署")) // or the desk begins a turn for it by itself
	r.ends(next, "改好了。")
	none := func() {
		t.Helper()
		if g := goalOfThread(t.Context(), r.h, mustThread(t, r.h, r.desk)); g != nil {
			t.Fatalf("offered as his goal: %+v", g)
		}
	}
	none()
	// Nobody can have it gone on with, and where that was done before it comes to rest.
	mid := mustThread(t, r.h, r.desk).MissionID
	if err := resumePursuit(t.Context(), r.h, mid, r.desk, true); err == nil {
		t.Fatal("a wait is pursued like a goal")
	}
	old := &pursuit{ID: "prs_old", Mission: mid, Thread: r.desk, Revision: 1, Tier: domain.PermDefault, Since: r.h.now(), Until: r.h.now().Add(pursuitLasts), Round: 1, Limit: 20, Every: 20, State: goalUnderWay}
	if !old.save(t.Context(), r.h) {
		t.Fatal("not saved")
	}
	carryOn(t.Context(), r.h)
	if got := pursuitOf(t.Context(), r.h, mid); got.active() || len(r.turns(r.desk)) != 2 {
		t.Fatalf("it goes on: %+v", got)
	}
	tell(t, r.h, r.desk, "负责到底：把构建修好", nil)
	cmd := r.turn(3)
	r.mac.begins(cmd)
	none()
	asks(t, r.h, cmd, map[string]any{"action": "goal", "goal": "构建修好", "milestones": []string{"构建通过"}})
	g := goalOfThread(t.Context(), r.h, mustThread(t, r.h, r.desk))
	if g == nil || g.Goal != "构建修好" || g.Pursuit == nil {
		t.Fatalf("not the goal he set: %+v", g)
	}
}
