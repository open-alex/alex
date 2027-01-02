package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func TestWaitHistorySeparatesCompletionFromIntervention(t *testing.T) {
	for _, way := range []string{"met", "intervention", "cancel", "pending"} {
		t.Run(way, func(t *testing.T) {
			h, dep, mid, now := controlPair(t)
			ctx := t.Context()
			if _, e := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Instruction: "复查发布结果"}); e != nil {
				t.Fatal(e)
			}
			c, _ := h.store.Control(ctx, mid)
			want, n := "cancelled", 0
			switch way {
			case "met":
				if e := h.store.UpdateMissionStatus(ctx, dep, domain.MissionCompleted); e != nil {
					t.Fatal(e)
				}
				now.move(time.Minute)
				h.tickControls(ctx)
				h.tickControls(ctx)
				want, n = "met", 1
			case "cancel":
				if _, e := h.answerControl(ctx, mid, ownerAnswer{Generation: c.Generation}, true); e != nil {
					t.Fatal(e)
				}
			case "intervention":
				want = "intervened"
				now.move(time.Hour)
				h.tickControls(ctx)
				c, _ = h.store.Control(ctx, mid)
				if _, e := h.answerControl(ctx, mid, ownerAnswer{Generation: c.Generation, Instruction: "改查已经保存的记录"}, false); e != nil {
					t.Fatal(e)
				}
			case "pending":
				want = "waiting"
			}
			h = New(h.store, nil, Config{})
			p, e := h.progress(ctx)
			if e != nil || len(p.Conditions) != 1 {
				t.Fatalf("wait disappeared: %+v %v", p, e)
			}
			w := p.Conditions[0]
			if w.State != want || w.Count != n || w.DependsOn != dep || !strings.Contains(w.Target, "前置构建") || w.Action != "复查发布结果" || (w.Next != nil) != (want == "waiting") {
				t.Fatalf("bad wait: %+v", w)
			}
			tr, e := h.store.GetTrigger(ctx, c.WaitID)
			if e != nil || tr.RunCount != n || tr.Enabled != (way == "pending") {
				t.Fatalf("wrong count: %+v %v", tr, e)
			}
			if _, _, e := h.FireTriggerByID(ctx, c.WaitID); e == nil {
				t.Fatal("manual replay accepted")
			}
		})
	}
}

func TestLegacyWaitDisplaysItsSubjectAndActualOutcome(t *testing.T) {
	h, _, mid, now := controlPair(t)
	ctx := t.Context()
	original := "复核登录行为先 hold 住，等 abc1234 推到 origin 之后再开始"
	raw := resumeText(original)
	m := domain.Mission{Title: shorten(raw, 48), Ledger: domain.WorkingStateLedger{Objective: raw}}
	title, act := waitAction(m, domain.Trigger{Prompt: raw}, waitRequest{Kind: "git", Commit: "abc1234"})
	if want := "复核登录行为先 hold 住，等 目标提交 推到 origin 之后再开始"; title != want || act != want {
		t.Fatalf("unreadable %q %q", title, act)
	}
	id := domain.TriggerID(domain.NewID("trg"))
	tr := domain.Trigger{ID: id, AgentID: "a", MissionID: mid, Kind: "condition", Prompt: raw, Enabled: true, ScheduleExpr: `{"kind":"git","commit":"abc1234","branch":"refs/remotes/origin/main"}`, NextRunAt: now.Now().Add(time.Minute)}
	if _, err := h.store.ChangeControl(ctx, mid, store.ControlChange{Now: now.Now(), State: store.MissionControl{Revision: 1, Phase: "waiting"}, Wait: &tr}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetSystemState(ctx, waitSubjectKey(id), "修复登录过期提示"); err != nil {
		t.Fatal(err)
	}
	p, err := h.progress(ctx)
	if err != nil || len(p.Waiting) != 1 || p.Waiting[0].Detail != "改好了，等它进 origin/main，由你或别的任务合入" || !strings.Contains(p.Conditions[0].Target, "修复登录过期提示") || strings.Contains(p.Conditions[0].Target, "refs/") {
		t.Fatalf("%+v %v", p.Waiting, err)
	}
}

// Of a commit whose release is waited for he reads that, whatever a branch is called, and not what the last look at it found.
func TestWaitForReleaseSaysSo(t *testing.T) {
	for spec, want := range map[string]string{
		`{"kind":"release","commit":"abc1234","board":"site","subject":"换图标"}`:             "改好了，排队上线",
		`{"kind":"git","commit":"abc1234","branch":"refs/remotes/origin/main"}`:            "改好了，等它进 origin/main，由你或别的任务合入",
		`{"kind":"git","commit":"abc1234","branch":"refs/remotes/origin/release/preview"}`: "改好了，等它进 origin/release/preview，由你或别的任务合入",
	} {
		h, _, mid, now := controlPair(t)
		tr := domain.Trigger{ID: domain.TriggerID(domain.NewID("trg")), AgentID: "a", MissionID: mid, Kind: "condition", Prompt: "核对线上版本", LastError: "本地尚未看到指定提交", Enabled: true, ScheduleExpr: spec, NextRunAt: now.Now().Add(time.Minute)}
		if _, err := h.store.ChangeControl(t.Context(), mid, store.ControlChange{Now: now.Now(), State: store.MissionControl{Revision: 1, Phase: "waiting"}, Wait: &tr}); err != nil {
			t.Fatal(err)
		}
		p, err := h.progress(t.Context())
		if err != nil || len(p.Waiting) != 1 || p.Waiting[0].Detail != want || p.Conditions[0].Plain != want || p.Conditions[0].Release != strings.HasSuffix(want, "排队上线") || (p.Conditions[0].Short == "排队上线") != strings.HasSuffix(want, "排队上线") {
			t.Errorf("%s: %+v %v", spec, p.Waiting, err)
		}
		if text := p.summaryText(nil); !strings.Contains(text, want) || strings.Contains(text, "目标代码变更") || strings.Contains(text, "本地尚未") {
			t.Errorf("%s: %s", spec, text)
		}
	}
}

// What happens next is shown as it was registered. Only the commit, which is an
// address, gives way to a name.
func TestWaitActionPreservesWorkOnEitherSide(t *testing.T) {
	for _, given := range []string{
		"梳理等待逻辑，等 abc1234 合入 main 后再开始",
		"等 abc1234 合入 origin/main 后再复查登录",
		"先核对权限，等 abc1234 进入 main 后再验收",
		"等待页检查 abc1234 的显示",
		"复查登录",
	} {
		want := strings.ReplaceAll(given, "abc1234", "目标提交")
		if title, got := waitAction(domain.Mission{Title: "登录"}, domain.Trigger{Prompt: given}, waitRequest{Kind: "git", Commit: "abc1234"}); got != want || title != "登录" {
			t.Errorf("%s => %s · %s", given, title, got)
		}
	}
}

func TestSidebarRetainsOldWorkAndApprovals(t *testing.T) {
	h, dep, mid, now := controlPair(t)
	ctx := t.Context()
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := h.store.UpsertChat(ctx, domain.Chat{AgentID: ag.ID, PersonaID: per.ID, Channel: "web", ExternalChatID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	create := func(status string, m domain.MissionID) domain.ThreadID {
		now.move(time.Second)
		th, e := h.store.CreateThread(ctx, domain.Thread{ChatID: ch.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: m, Title: "测试对话", Status: status, UpdatedAt: now.Now()}, store.ByOwner)
		if e != nil {
			t.Fatal(e)
		}
		return th.ID
	}
	wait := create("completed", mid)
	if _, e := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Thread: wait, Mission: dep, Instruction: "核对清单"}); e != nil {
		t.Fatal(e)
	}
	run := create("running", "")
	pending := create("completed", "")
	if _, e := h.store.CreateApproval(ctx, domain.Approval{ThreadID: pending, Kind: domain.ApprovalToolPerm}); e != nil {
		t.Fatal(e)
	}
	for range 55 {
		create("completed", "")
	}
	recent, e := h.store.ListThreads(ctx, 50)
	if e != nil || len(recent) != 50 {
		t.Fatalf("recent %d %v", len(recent), e)
	}
	page, e := h.store.ListThreadPage(ctx, store.ThreadFilter{Limit: 50})
	if e != nil || len(page.Threads) != 53 || page.Threads[50].ID != pending || page.Threads[51].ID != run || page.Threads[52].ID != wait || page.Total != 58 {
		t.Fatalf("sidebar %d of %d %v", len(page.Threads), page.Total, e)
	}
}

func TestProgressDistinguishesReplyIdleAndInterruption(t *testing.T) {
	h, dep, mid, now := controlPair(t)
	ctx := t.Context()
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := h.store.UpsertChat(ctx, domain.Chat{AgentID: ag.ID, PersonaID: per.ID, Channel: "web", ExternalChatID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	thread := func(status string, m domain.MissionID) domain.ThreadID {
		th, e := h.store.CreateThread(ctx, domain.Thread{AgentID: ag.ID, PersonaID: per.ID, ChatID: ch.ID, MissionID: m, Title: "原对话", Status: status}, store.ByOwner)
		if e != nil {
			t.Fatal(e)
		}
		return th.ID
	}
	tid := thread("completed", mid)
	unknown := thread("outcome_unknown", "")
	working := thread("running", dep)
	idle, _, e := h.store.CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: "待计划的项目"}, projectSetupGoal, nil, nil, "owner")
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = h.store.EnqueueMissionMailbox(ctx, mid, store.MissionMailboxItem{ThreadID: tid, ControlRevision: 1, ReplyID: "reply", Instruction: "查询构建记录", Status: "done"}); e != nil {
		t.Fatal(e)
	}
	if _, e = h.store.ChangeControl(ctx, mid, store.ControlChange{State: store.MissionControl{Revision: 1, Thread: tid, Phase: "review"}, Now: now.Now()}); e != nil {
		t.Fatal(e)
	}
	p, e := h.progress(ctx)
	if e != nil || len(p.Owner) != 0 || len(p.Done) != 0 || len(p.Replied) != 1 || p.Replied[0].Thread != tid || len(p.Idle) != 1 || p.Idle[0].Mission != idle.ID || len(p.Interrupted) != 1 || p.Interrupted[0].Thread != unknown || len(p.Doing) != 1 || p.Doing[0].Thread != working {
		t.Fatalf("unexpected states %+v %v", p, e)
	}
	cover := handsOver(t, h)
	report, e := h.coverageReport(ctx, cover.ThreadID)
	if e != nil || strings.Count(report, "](/") != 4 || !strings.Contains(report, "已回复") || !strings.Contains(report, "已中断") || !strings.Contains(report, "待开始") {
		t.Fatalf("missing coverage: %s %v", report, e)
	}
	if _, e = h.store.CreateApproval(ctx, domain.Approval{ThreadID: tid, Kind: domain.ApprovalToolPerm}); e != nil {
		t.Fatal(e)
	}
	p, e = h.progress(ctx)
	if e != nil || len(p.Owner) != 1 || p.Owner[0].Approval == "" || p.Owner[0].Mission != mid || len(p.Replied) != 0 {
		t.Fatalf("approval hidden: %+v %v", p, e)
	}
}

func TestLegacyWakeAttributionNeedsMatchingDispatch(t *testing.T) {
	h, _, mid, now := controlPair(t)
	ctx := t.Context()
	const thread domain.ThreadID = "thread"
	prompt := resumeText("等 abc1234 推到 origin 后核对版本")
	tr := domain.Trigger{ID: domain.TriggerID(domain.NewID("trg")), AgentID: "a", MissionID: mid, Kind: "condition", Prompt: prompt, ScheduleExpr: `{"kind":"git","commit":"abc1234","branch":"refs/remotes/origin/main","thread_id":"thread","subject":"修复登录过期提示"}`, NextRunAt: now.Now()}
	c, e := h.store.ChangeControl(ctx, mid, store.ControlChange{Now: now.Now(), State: store.MissionControl{Revision: 1, Phase: "waiting", Thread: thread}, Wait: &tr})
	if e != nil {
		t.Fatal(e)
	}
	now.move(time.Minute)
	automatic := store.MissionMailboxItem{AuthorID: "condition", Instruction: prompt, ThreadID: thread}
	if _, e = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now.Now(), FinishWait: tr.ID, Enqueue: &automatic}); e != nil {
		t.Fatal(e)
	}
	// Reproduce the historical format without a revision or wait ID.
	for i, input := range []domain.MessageID{"wake", "also-user"} {
		it := store.MissionMailboxItem{AuthorID: "owner", RequestID: "control-" + string(input), ThreadID: thread, InputID: input, EnqueuedAt: now.Now().Add(time.Duration(i) * time.Minute), Instruction: prompt, Status: "done"}
		if _, _, e = h.store.EnqueueMissionMailbox(ctx, mid, it); e != nil {
			t.Fatal(e)
		}
	}
	messages := []domain.Message{{ID: "wake", SenderID: "mission", SenderType: "user", Content: prompt}, {ID: "also-user", SenderID: "mission", SenderType: "user", Content: prompt}, {ID: "web", SenderID: "web", SenderType: "user", Content: prompt}}
	h.labelPriorControlMessages(ctx, domain.Thread{ID: thread, MissionID: mid}, messages)
	if messages[0].SenderType != "system" || !strings.Contains(messages[0].Content, "修复登录过期提示") || messages[1].SenderType != "user" || messages[2].SenderType != "user" {
		t.Fatalf("historical origin mismatch: %+v", messages)
	}
}

func TestHandoverIdentifiesSeparateRepliesWithTheSameTitle(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, minute := range []int{37, 42} {
		at := time.Date(2026, 12, 21, 1, minute, 0, 0, time.Local)
		m, _, e := h.store.CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: "复查登录"}, "复查登录", nil, nil, "owner")
		if e != nil {
			t.Fatal(e)
		}
		tr, e := h.store.CreateTrigger(ctx, domain.Trigger{MissionID: m.ID, AgentID: ag.ID, Kind: "condition", RunCount: 1, Prompt: "复查登录", ScheduleExpr: `{"kind":"check","check":"ci"}`})
		if e != nil {
			t.Fatal(e)
		}
		if _, _, e = h.store.EnqueueMissionMailbox(ctx, m.ID, store.MissionMailboxItem{Status: "done", ReplyID: "reply", WaitID: tr.ID, ControlRevision: 1, Instruction: "复查登录", AuthorID: "condition", EnqueuedAt: at}); e != nil {
			t.Fatal(e)
		}
		if _, e = h.store.ChangeControl(ctx, m.ID, store.ControlChange{Now: at, State: store.MissionControl{Revision: 1, Since: at, Phase: "review"}}); e != nil {
			t.Fatal(e)
		}
		want = append(want, "[复查登录 · "+at.Format("01-02 15:04")+"](/missions/"+string(m.ID)+")")
	}
	res := handsOver(t, h)
	text, e := h.coverageReport(ctx, res.ThreadID)
	if e != nil || strings.Count(text, "已回复") != 2 || !strings.Contains(text, want[0]) || !strings.Contains(text, want[1]) {
		t.Fatalf("missing reply identities: %s %v", text, e)
	}
}

func TestWaitForMissionUsesDependencyNameInUserText(t *testing.T) {
	h, dep, mid, _ := controlPair(t)
	ctx := t.Context()
	if _, e := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Instruction: "请核对事项 " + string(dep) + " 的发布回执"}); e != nil {
		t.Fatal(e)
	}
	p, e := h.progress(ctx)
	if e != nil || len(p.Conditions) != 1 || p.Conditions[0].Action != "请核对事项 前置构建 的发布回执" || p.Conditions[0].DependsOn != dep {
		t.Fatalf("unidentified dependency %+v %v", p, e)
	}
}
