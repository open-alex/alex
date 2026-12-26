package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func controlPair(t *testing.T) (*Hub, domain.MissionID, domain.MissionID, *time.Time) {
	t.Helper()
	h := newTestHub(t)
	now := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)
	h.SetClock(func() time.Time { return now })
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var ids []domain.MissionID
	for _, title := range []string{"前置构建", "等版本到达后验证"} {
		m, _, err := h.store.CreateMission(t.Context(), domain.Mission{AgentID: ag.ID, Title: title}, title, nil, nil, "owner")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	return h, ids[0], ids[1], &now
}

func TestCIWaitResumesOriginalThreadOnce(t *testing.T) {
	ctx := t.Context()
	h := newTestHub(t)
	repo := store.ProjectFolder{NodeID: "nod_ci", Path: "/work/repo", VCS: "git"}
	if err := h.store.UpsertNode(ctx, domain.Node{ID: repo.NodeID, Name: "local"}); err != nil {
		t.Fatal(err)
	}
	id, err := h.store.SaveProject(ctx, store.Project{Name: "local", Folders: []store.ProjectFolder{repo}})
	if err != nil {
		t.Fatal(err)
	}
	policy := store.ProjectPolicy{NodeID: repo.NodeID, Repository: repo.Path, Check: "regression", CIProbe: "regression", Finish: "verify", Default: true}
	if err = h.store.SetProjectPolicy(ctx, id, &policy); err != nil {
		t.Fatal(err)
	}
	const prompt = "提交之后等 CI 跑完接着做"
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := h.store.UpsertChat(ctx, domain.Chat{AgentID: ag.ID, PersonaID: per.ID, Channel: "web", ExternalChatID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateLinkedMission(ctx, domain.Mission{AgentID: ag.ID, Title: prompt}, prompt, nil, nil, "owner", id, "")
	if err != nil {
		t.Fatal(err)
	}
	mid := m.ID
	th, err := h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: mid, Title: prompt, Status: "completed"}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := h.registerWait(ctx, mid, waitRequest{Kind: "check", Check: "regression", Instruction: prompt, Thread: th.ID}); err != nil || !strings.Contains(receipt, "当前提交的本机完整回归通过") {
		t.Fatalf("CI receipt: %s %v", receipt, err)
	}
	c, err := h.store.Control(ctx, mid)
	if err != nil || c.WaitID == "" || c.Thread != th.ID {
		t.Fatalf("missing wait: %+v %v", c, err)
	}
	tr, err := h.store.GetTrigger(ctx, c.WaitID)
	var q waitRequest
	if err != nil || json.Unmarshal([]byte(tr.ScheduleExpr), &q) != nil || q.Kind != "check" || q.Check != "regression" || tr.Prompt != prompt {
		t.Fatalf("wrong CI condition: %+v %v", tr, err)
	}
	now := c.Since.Add(time.Hour)
	h.SetClock(func() time.Time { return now })
	h.tickControls(ctx) // No node connected, so no successful check yet.
	c, err = h.store.Control(ctx, mid)
	if err != nil || !c.Asked || c.WaitID != tr.ID {
		t.Fatalf("expected an open question after one hour: %+v %v", c, err)
	}
	if items, e := h.store.ListMissionMailbox(ctx, mid); e != nil || len(items) != 0 {
		t.Fatalf("premature dispatch: %+v %v", items, e)
	}

	// Simulate a positive probe and a duplicate callback with the same snapshot.
	now = now.Add(conditionInterval)
	if err = h.resumeControlled(ctx, mid, c, ownerAnswer{Instruction: tr.Prompt}, true, "本机完整回归通过 · abc123def"); err != nil {
		t.Fatal(err)
	}
	if err = h.resumeControlled(ctx, mid, c, ownerAnswer{Instruction: tr.Prompt}, true, "本机完整回归通过 · abc123def"); !errors.Is(err, store.ErrStaleControl) {
		t.Fatalf("duplicate result: %v", err)
	}
	after := New(h.store, nil, Config{})
	after.SetClock(func() time.Time { return now })
	after.tickControls(ctx)
	finished, err := after.store.GetTrigger(ctx, c.WaitID)
	if err != nil || finished.Enabled || finished.RunCount != 1 || after.held(ctx, mid) {
		t.Fatalf("wait survived restart: %+v %v", finished, err)
	}
	items, err := after.store.ListMissionMailbox(ctx, mid)
	if err != nil || len(items) != 1 || items[0].AuthorID != "condition" {
		t.Fatalf("expected one continuation: %+v %v", items, err)
	}
	after.missionDispatchFn = func(_ context.Context, req SendRequest) (SendResult, error) {
		if req.ThreadID != th.ID || req.MissionID != mid || req.CWD != repo.Path || req.NodeName != string(repo.NodeID) {
			t.Errorf("wrong destination: %+v", req)
		}
		if req.Prompt != prompt || !strings.Contains(req.modelPrompt, prompt) || !strings.Contains(req.modelPrompt, "不再重复登记") || !strings.Contains(req.controlNotice, "abc123def") || !strings.Contains(req.modelPrompt, "abc123def") {
			t.Errorf("lost resume context: %q / %q", req.Prompt, req.modelPrompt)
		}
		return SendResult{ThreadID: th.ID, SessionID: "ses_ci"}, nil
	}
	if _, sent, e := after.DispatchNextMissionItem(ctx, mid); e != nil || sent == nil {
		t.Fatalf("dispatch: %+v %v", sent, e)
	}
}

func TestOneHourQuestionAfterRestartAndExtension(t *testing.T) {
	h, dep, mid, now := controlPair(t)
	ctx := t.Context()
	receipt, err := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Instruction: "验证新版本"})
	if want := "在等你确认[《前置构建》](/missions/" + string(dep) + ")做完，你确认了就开始这一件。"; err != nil || receipt != want {
		t.Fatalf("receipt=%q %v", receipt, err)
	}
	c, err := h.store.Control(ctx, mid)
	if err != nil || c.WaitID == "" || !c.AskAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("wait=%+v %v", c, err)
	}
	if _, err = h.registerWait(ctx, dep, waitRequest{Kind: "mission", Mission: mid, Instruction: "不能互等"}); err == nil {
		t.Fatal("cycle accepted")
	}
	for i := 0; i < 59; i++ {
		*now = now.Add(time.Minute)
		h.tickControls(ctx)
	}
	c, _ = h.store.Control(ctx, mid)
	if c.Asked || !c.AskAt.Equal(now.Add(time.Minute)) {
		t.Fatal("poll reset stall clock")
	}
	if arr, _ := h.store.ListMissionMailbox(ctx, mid); len(arr) > 0 {
		t.Fatal("waiting consumed model calls")
	}
	another := New(h.store, nil, Config{})
	another.SetClock(func() time.Time { return *now })
	*now = now.Add(time.Minute)
	another.tickControls(ctx)
	asked, _ := h.store.Control(ctx, mid)
	if !asked.Asked || !another.held(ctx, mid) {
		t.Fatalf("not asking after one hour %+v", asked)
	}
	another.tickControls(ctx)
	same, _ := h.store.Control(ctx, mid)
	if same.Generation != asked.Generation {
		t.Fatal("duplicate question")
	}
	p, e := another.progress(ctx)
	if e != nil || len(p.Waiting) != 0 {
		t.Fatalf("stalled wait projected twice %+v %v", p, e)
	}
	if !hasCard(p.Owner, mid) {
		t.Fatal("missing owner action")
	}
	q := ownerAnswer{Generation: asked.Generation, WaitSeconds: 7200}
	if _, err = another.answerControl(ctx, mid, q, false); err != nil {
		t.Fatal(err)
	}
	if _, err = another.answerControl(ctx, mid, q, false); !errors.Is(err, store.ErrStaleControl) {
		t.Fatalf("double answer %v", err)
	}
	extended, _ := h.store.Control(ctx, mid)
	if extended.Asked || !extended.AskAt.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("new deadline %+v", extended)
	}
	*now = now.Add(119 * time.Minute)
	h.tickControls(ctx)
	p, _ = h.progress(ctx)
	if !hasCard(p.Waiting, mid) || hasCard(p.Owner, mid) {
		t.Fatal("asked during extension")
	}
	*now = now.Add(time.Minute)
	h.tickControls(ctx)
	c, _ = h.store.Control(ctx, mid)
	if !c.Asked {
		t.Fatal("no reminder at extended time")
	}
	if err = h.store.UpdateMissionStatus(ctx, dep, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	h.tickControls(ctx)
	h.tickControls(ctx)
	p, _ = h.progress(ctx)
	if hasCard(p.Owner, mid) || hasCard(p.Waiting, mid) || !hasCard(p.Doing, mid) {
		t.Fatalf("condition did not withdraw question: %+v", p)
	}
	items, _ := h.store.ListMissionMailbox(ctx, mid)
	if len(items) != 1 || items[0].Instruction != "验证新版本" {
		t.Fatalf("successor %+v", items)
	}
	if _, err = h.answerControl(ctx, mid, ownerAnswer{Generation: c.Generation, Instruction: "不应插队"}, false); !errors.Is(err, store.ErrStaleControl) {
		t.Fatalf("late answer %v", err)
	}
}

// A predecessor that ends without the awaited result must reach the owner
// at the next poll, not after the one-hour stall clock.
func TestUnreachableWaitAsksOwnerAtOnce(t *testing.T) {
	h, dep, mid, now := controlPair(t)
	ctx := t.Context()
	if _, err := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Instruction: "验证新版本"}); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	h.tickControls(ctx)
	if c, _ := h.store.Control(ctx, mid); c.Asked {
		t.Fatal("asked while predecessor still active")
	}
	if err := h.store.UpdateMissionStatus(ctx, dep, domain.MissionArchived); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	h.tickControls(ctx)
	asked, _ := h.store.Control(ctx, mid)
	if !asked.Asked || asked.WaitID == "" {
		t.Fatalf("archived predecessor still silently awaited %+v", asked)
	}
	if items, _ := h.store.ListMissionMailbox(ctx, mid); len(items) != 0 {
		t.Fatalf("unmet condition dispatched work %+v", items)
	}
	p, err := h.progress(ctx)
	if err != nil || hasCard(p.Waiting, mid) || !hasCard(p.Owner, mid) {
		t.Fatalf("not projected to owner %+v %v", p, err)
	}
	for _, it := range p.Owner {
		if it.Mission == mid && !strings.Contains(it.Detail, "已归档") {
			t.Fatalf("owner card lacks reason: %q", it.Detail)
		}
	}
	// The same reason is not asked again and an extension is respected.
	*now = now.Add(time.Minute)
	h.tickControls(ctx)
	if same, _ := h.store.Control(ctx, mid); same.Generation != asked.Generation {
		t.Fatal("duplicate question")
	}
	if _, err = h.answerControl(ctx, mid, ownerAnswer{Generation: asked.Generation, WaitSeconds: 1800}, false); err != nil {
		t.Fatal(err)
	}
	for range 29 {
		*now = now.Add(time.Minute)
		h.tickControls(ctx)
	}
	if c, _ := h.store.Control(ctx, mid); c.Asked {
		t.Fatal("re-asked during owner extension")
	}
	*now = now.Add(time.Minute)
	h.tickControls(ctx)
	c, _ := h.store.Control(ctx, mid)
	if !c.Asked {
		t.Fatal("no reminder at extended time")
	}
	if _, err = h.answerControl(ctx, mid, ownerAnswer{Generation: c.Generation, Instruction: "直接验证当前版本"}, false); err != nil {
		t.Fatal(err)
	}
	items, _ := h.store.ListMissionMailbox(ctx, mid)
	if len(items) != 1 || items[0].Instruction != "直接验证当前版本" {
		t.Fatalf("owner instruction not handed over %+v", items)
	}
	if after, _ := h.store.Control(ctx, mid); after.WaitID != "" {
		t.Fatal("dead wait kept after owner took over")
	}
}

func TestReleasedWaitOnCompletedGoalWithoutReceiptAsks(t *testing.T) {
	h, dep, mid, now := controlPair(t)
	ctx := t.Context()
	if _, err := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Released: true, Instruction: "发版后验证"}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.UpdateMissionStatus(ctx, dep, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	h.tickControls(ctx)
	c, _ := h.store.Control(ctx, mid)
	if !c.Asked || c.WaitID == "" {
		t.Fatalf("completed goal without release receipt still awaited %+v", c)
	}
	tr, _ := h.store.GetTrigger(ctx, c.WaitID)
	if !tr.Enabled || !strings.Contains(tr.LastError, "健康回执") {
		t.Fatalf("wait should keep polling with the reason %+v", tr)
	}
}

func hasCard(cards []ProgressItem, id domain.MissionID) bool {
	for _, v := range cards {
		if v.Mission == id {
			return true
		}
	}
	return false
}

func TestOwnerInterventionRacesCondition(t *testing.T) {
	h, dep, mid, now := controlPair(t)
	ctx := t.Context()
	_, err := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Instruction: "原指令"})
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	h.tickControls(ctx)
	c, _ := h.store.Control(ctx, mid)
	if err = h.store.UpdateMissionStatus(ctx, dep, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if i%2 == 0 {
				h.tickControl(ctx, mid, c)
			} else {
				_, _ = h.answerControl(ctx, mid, ownerAnswer{Generation: c.Generation, Instruction: "人工接手"}, false)
			}
		})
	}
	wg.Wait()
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if err != nil || len(items) != 1 || (items[0].Instruction != "原指令" && items[0].Instruction != "人工接手") {
		t.Fatalf("bad handoff %+v %v", items, err)
	}
	tr, _ := h.store.GetTrigger(ctx, c.WaitID)
	count := 0
	if items[0].Instruction == "原指令" {
		count = 1
	}
	if tr.Enabled || tr.RunCount != count || items[0].WaitID != c.WaitID {
		t.Fatalf("expected %d automatic resumes, got %+v", count, tr)
	}
}
func TestWaitOwnerReplyAndDeadline(t *testing.T) {
	h, dep, mid, now := controlPair(t)
	ctx := t.Context()
	_, err := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Instruction: "先检查", Deadline: now.Add(3 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(61 * time.Minute)
	h.tickControls(ctx)
	c, _ := h.store.Control(ctx, mid)
	if c.Asked {
		t.Fatal("explicit deadline should win")
	}
	*now = now.Add(119 * time.Minute)
	h.tickControls(ctx)
	c, _ = h.store.Control(ctx, mid)
	for _, q := range []ownerAnswer{{WaitSeconds: -1}, {WaitSeconds: 10, Instruction: "不能同时选择"}, {Instruction: "  "}} {
		q.Generation = c.Generation
		if _, err = h.answerControl(ctx, mid, q, false); err == nil {
			t.Fatal("invalid answer accepted")
		}
	}
	if _, err = h.answerControl(ctx, mid, ownerAnswer{Generation: c.Generation, Instruction: "按本机已经装好的版本验证，不用等了"}, false); err != nil {
		t.Fatal(err)
	}
	items, _ := h.store.ListMissionMailbox(ctx, mid)
	if len(items) != 1 || items[0].Instruction != "按本机已经装好的版本验证，不用等了" {
		t.Fatalf("incorrect reply %+v", items)
	}
}
func TestNoProgressByAttemptCountAndRemoteIsolation(t *testing.T) {
	h, _, mid, now := controlPair(t)
	ctx := t.Context()
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: store.MissionControl{Phase: "repairing", Revision: 1, Since: *now, AskAt: now.Add(stallInterval)}, Now: *now})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		*now = now.Add(10 * time.Minute)
		c.Attempt = i
		c, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: *now})
		if err != nil {
			t.Fatal(err)
		}
		p, _ := h.progress(ctx)
		if !hasCard(p.Doing, mid) || hasCard(p.Owner, mid) {
			t.Fatalf("repair still automatic %+v", p)
		}
	}
	*now = now.Add(10 * time.Minute)
	h.tickControls(ctx)
	if !h.held(ctx, mid) {
		t.Fatal("repair loop used more tokens")
	}
	c, _ = h.store.Control(ctx, mid)
	resp := peerCall(h, http.MethodPost, fmt.Sprintf("/api/v1/missions/%s/answer", mid), `{"generation":"`+c.Generation+`","instruction":"untrusted"}`, remotePeer, nil)
	if resp.Code != http.StatusForbidden {
		t.Fatalf("unauthorized reply %d", resp.Code)
	}
}

// Whether a wake may change anything is what was registered. Neither the goal nor
// the instruction decides it by the words in them.
func TestConditionRespectsInquiryScopeAfterRestart(t *testing.T) {
	const ci = "提交之后等 CI 跑完接着做"
	for _, tc := range []struct{ goal, instruction string }{
		{"现在在做什么，哪些做了，哪些还没做", ci},
		{"这个事项是完结了吗", ci},
		{"上次为什么改、现在卡哪、下一步呢", "等前一件发完版再开始"},
		{"修复目录选择", "从哪能看到任务整体进度"},
		{"现在进展怎么样了", "等 1 分钟后继续"},
		{"现在的进度", "修复目录打不开的问题"},
		{"同类审计做一下，其他没有 JSON 标签的结构体都查一遍", "先 hold 住这件事，等前一件发完版再开始"},
		{"审计后修复发现的问题", ci},
		{"修复进度页的遗漏", ci},
		{"继续帮我把这个项目做好", ci},
	} {
		for _, readOnly := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/只回答=%v", tc.goal, readOnly), func(t *testing.T) {
				ctx := t.Context()
				h, _, mid, now := controlPair(t)
				if _, _, e := h.store.ReviseMission(ctx, mid, tc.goal, nil, nil, "owner", "调整本轮目标"); e != nil {
					t.Fatal(e)
				}
				_, err := h.registerWait(ctx, mid, waitRequest{Kind: "time", At: now.Add(time.Minute), Instruction: tc.instruction, AnswerOnly: readOnly})
				if err != nil {
					t.Fatal(err)
				}
				*now = now.Add(time.Minute)
				h.tickControls(ctx)
				after := New(h.store, nil, Config{})
				after.SetClock(func() time.Time { return *now })
				after.missionDispatchFn = func(_ context.Context, req SendRequest) (SendResult, error) {
					if req.Prompt != tc.instruction || (req.PermissionMode == domain.PermPlan) != readOnly {
						t.Errorf("goal %q received permission %q, expected read-only=%v", tc.goal, req.PermissionMode, readOnly)
					}
					if readOnly && (!strings.Contains(req.modelPrompt, "只读") || !strings.Contains(req.modelPrompt, tc.goal)) {
						t.Error("the native turn did not receive the question's scope")
					}
					return SendResult{ThreadID: "original", SessionID: "native"}, nil
				}
				if _, r, e := after.DispatchNextMissionItem(ctx, mid); e != nil || r == nil {
					t.Fatalf("dispatch: %v %v", r, e)
				}
			})
		}
	}
}
