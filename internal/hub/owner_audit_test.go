package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestOwnerIntentDisambiguation(t *testing.T) {
	for _, q := range []string{"继续帮我把这句话翻译成法语", "不要继续推进", "列出「持续推进」的同义词", "这个版本需要推进到哪里？", "先不推进这个任务"} {
		if asksForGoal(q) {
			t.Errorf("misread as an instruction: %s", q)
		}
	}
	for _, q := range []string{"继续帮我把这个项目做好", "持续推进本期任务", "请帮我跟进发版"} {
		if !asksForGoal(q) {
			t.Errorf("missed goal: %s", q)
		}
	}
	for _, q := range []string{"帮我 cover 现在所有没完成的任务吧，我要睡觉了", "接手全部未完成的事项", "请照看剩下的任务"} {
		if !coverageRequest.MatchString(q) {
			t.Errorf("missed coverage: %s", q)
		}
	}
	for _, q := range []string{"不要帮我 cover 所有没完成的任务", "解释一下“接手所有任务”", "这个事项是完结了吗，没完成就接着做", "上次为什么改？帮我再改回去", "请等 CI 跑完再继续", "正在修复进度展示的错误"} {
		if coverageRequest.MatchString(q) || completionQuestion.MatchString(q) || reasonQuestion.MatchString(q) || asksProgress(q) || mentionsProgress(q) {
			t.Errorf("swallowed action or quote: %s", q)
		}
	}
}
func TestDeliveryChecklistUsesFullPolicy(t *testing.T) {
	h, _, mid, now := controlPair(t)
	ctx := t.Context()
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: store.MissionControl{Revision: 1, AutoClose: true, Phase: "checking", Job: &protocol.ProjectJob{ID: "job", Step: "check", Finish: "staging", Check: "regression"}}, Now: *now})
	if err != nil {
		t.Fatal(err)
	}
	r := protocol.ProjectResult{Status: "passed", Summary: "校验通过", Commit: strings.Repeat("a", 40), BinaryHash: strings.Repeat("b", 64)}
	for _, n := range []int{0, 2, 3, 5} {
		items := c.DeliveryChecklist()
		if len(items) != 5 {
			t.Fatalf("incomplete denominator %+v", items)
		}
		for i, item := range items {
			if item.Passed != (i < n) || item.Missing != (i >= n) {
				t.Fatalf("step %d/%d: %+v", i, n, item)
			}
		}
		report, e := h.auditAnswer(ctx, mid, false)
		if e != nil || strings.Contains(report, "已核验完结") != (n == 5) || strings.Count(report, "无法判断") != 5-n {
			t.Fatalf("%d: %q %v", n, report, e)
		}
		if n != 5 {
			h.recordProjectResult(ctx, mid, c, r)
			c, err = h.store.Control(ctx, mid)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	c.Evidence[0].Commit = strings.Repeat("c", 40)
	if c.VerifiedJob() {
		t.Fatal("cross-version release accepted")
	}
}

// The CLI reads the mission detail. A completed status or a reply must not
// read as delivered there while the audit answer says otherwise.
func TestMissionDetailCarriesDeliveryVerdict(t *testing.T) {
	h, dep, mid, now := controlPair(t)
	ctx := t.Context()
	get := func(id domain.MissionID, owner bool) MissionDelivery {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/missions/"+string(id), nil)
		r.RemoteAddr = "127.0.0.1:1234"
		if owner {
			r.Header.Set("X-Alex-Web", "1")
			r.Header.Set("Origin", "http://127.0.0.1")
		}
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		var body struct {
			Delivery *MissionDelivery `json:"delivery"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Delivery == nil {
			t.Fatalf("mission detail without delivery verdict: %d %s", w.Code, w.Body.String())
		}
		return *body.Delivery
	}
	if err := h.store.UpdateMissionStatus(ctx, dep, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	if d := get(dep, true); d.Verified || d.Steps != 0 || d.Passed != 0 {
		t.Fatalf("completed status taken as delivery: %+v", d)
	}
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: store.MissionControl{Revision: 1, AutoClose: true, Phase: "checking", Job: &protocol.ProjectJob{ID: "job", Step: "check", Finish: "staging", Check: "regression"}}, Now: *now})
	if err != nil {
		t.Fatal(err)
	}
	r := protocol.ProjectResult{Status: "passed", Summary: "校验通过", Commit: strings.Repeat("a", 40), BinaryHash: strings.Repeat("b", 64)}
	next := func() {
		t.Helper()
		h.recordProjectResult(ctx, mid, c, r)
		if c, err = h.store.Control(ctx, mid); err != nil {
			t.Fatal(err)
		}
	}
	next()
	if d := get(mid, true); d.Verified || d.Steps != 5 || d.Passed != 2 || len(d.Checklist) != 5 || !d.Checklist[4].Missing {
		t.Fatalf("partial delivery misreported: %+v", d)
	}
	if d := get(mid, false); d.Verified || d.Steps != 5 || d.Passed != 2 || d.Checklist != nil {
		t.Fatalf("viewer got receipt details or wrong counts: %+v", d)
	}
	next()
	next()
	if m, _, e := h.store.GetMission(ctx, mid); e != nil || m.Status != domain.MissionCompleted {
		t.Fatalf("release receipts did not complete the mission: %v", e)
	}
	if d := get(mid, true); !d.Verified || d.Steps != 5 || d.Passed != 5 {
		t.Fatalf("verified release not reported: %+v", d)
	}
}
func TestDeliveryVerdictFollowsTaskUpdates(t *testing.T) {
	h, _, mid, now := controlPair(t)
	ctx := t.Context()
	cover, err := h.cover(ctx, SendRequest{Prompt: "接手全部未完成的事项"}, "")
	if err != nil {
		t.Fatal(err)
	}
	task, err := h.store.CreateTask(ctx, domain.Task{MissionID: mid, Title: "复核结果", Status: domain.TaskDone})
	if err != nil {
		t.Fatal(err)
	}
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{Now: *now, State: store.MissionControl{
		Revision: 1, AutoClose: true, Phase: "checking",
		Job: &protocol.ProjectJob{ID: "job", Step: "check", Check: "go-test", Finish: "verify"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	h.recordProjectResult(ctx, mid, c, protocol.ProjectResult{Status: "passed", Summary: "检查通过", Commit: strings.Repeat("a", 40)})
	check := func(verified bool) {
		t.Helper()
		p, err := h.progress(ctx)
		if err != nil || len(p.Done) != 1 || p.Done[0].Mission != mid || len(p.Done[0].Evidence) != 1 || !p.Done[0].Evidence[0].Passed {
			t.Fatalf("lost the original check: %+v %v", p.Done, err)
		}
		report, err := h.coverageReport(ctx, cover.ThreadID)
		if err != nil {
			t.Fatal(err)
		}
		audit, err := h.auditAnswer(ctx, mid, false)
		if err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{"progress": p.summaryText(false), "handover": report, "audit": audit} {
			if strings.Contains(body, "已核验完结") != verified || (!verified && !strings.Contains(body, "1 个子任务未完成")) {
				t.Errorf("%s verified=%v: %s", name, verified, body)
			}
		}
	}
	check(true)
	for _, status := range []domain.TaskStatus{domain.TaskBlocked, domain.TaskDone} {
		if err := h.store.UpdateTaskReport(ctx, task.ID, status, "", ""); err != nil {
			t.Fatal(err)
		}
		check(status == domain.TaskDone)
	}
}

func TestDeliveryRequiresCurrentDistinctChecks(t *testing.T) {
	h, _, mid, now := controlPair(t)
	ctx := t.Context()
	if _, _, err := h.store.ReviseMission(ctx, mid, "核对提交", nil, []string{"检查", "复核"}, "owner", "追加复核"); err != nil {
		t.Fatal(err)
	}
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{Now: *now, State: store.MissionControl{
		Revision: 2, AutoClose: true, Phase: "checking",
		Job: &protocol.ProjectJob{ID: "job", Step: "check", Check: "go-test", Finish: "verify"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	h.recordProjectResult(ctx, mid, c, protocol.ProjectResult{Status: "passed", Summary: "检查通过", Commit: strings.Repeat("a", 40)})
	m, _, err := h.store.GetMission(ctx, mid)
	if err != nil || m.Status != domain.MissionCompleted {
		t.Fatalf("completion: %v %v", m.Status, err)
	}
	// Simulate old or inconsistent workspace data without changing the receipts.
	for _, tc := range []struct {
		revision int
		checked  string
		missing  int
	}{{1, "[0,1]", 2}, {2, "[0,0]", 1}, {2, "[1,2]", 1}, {2, "[1,0]", 0}} {
		if _, err := h.store.Writer().ExecContext(ctx, "UPDATE mission_workspace SET revision=?,checked_json=? WHERE mission_id=?", tc.revision, tc.checked, mid); err != nil {
			t.Fatal(err)
		}
		f, err := h.deliveryFacts(ctx, m)
		d := f.public(false)
		if err != nil || d.Verified != (tc.missing == 0) || d.Unchecked != tc.missing || d.Passed != 1 || d.Checklist != nil {
			t.Fatalf("workspace %+v: %+v %v", tc, d, err)
		}
		if tc.missing > 0 && !strings.Contains(h.progressSummary(ctx, true), "条验收条件未勾选") {
			t.Errorf("missing acceptance gap for %+v", tc)
		}
	}
}

func TestOwnerReceiptUsesRevisionAfterClockAdvance(t *testing.T) {
	h, _, mid, now := controlPair(t)
	ctx := t.Context()
	_, _, err := h.store.ReviseMission(ctx, mid, "回读交付版本", nil, []string{"已建立回读", "通过真机核对"}, "owner", "之前只看到了构建成功")
	if err != nil {
		t.Fatal(err)
	}
	checked := []int{0}
	if err = h.store.ChangeMission(ctx, mid, store.MissionChange{Revision: 2, Checked: &checked}); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(7 * 24 * time.Hour)
	after := New(h.store, nil, Config{})
	after.SetClock(func() time.Time { return *now })
	body, err := after.auditAnswer(ctx, mid, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, str := range []string{"第 2 版", "之前只看到了构建成功", "已建立回读 · 已勾选", "通过真机核对 · 待核对", "尚未完结"} {
		if !strings.Contains(body, str) {
			t.Errorf("lost %q: %s", str, body)
		}
	}
	ambiguous, err := after.auditAnswer(ctx, "", false)
	if err != nil || ambiguous != "" { // nothing said, so the sentence goes to the model
		t.Fatalf("guessed mission %q %v", ambiguous, err)
	}
}
func TestManualInstructionReplacesWaitExactlyOnce(t *testing.T) {
	h, dep, mid, now := controlPair(t)
	ctx := t.Context()
	if _, e := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Instruction: "依赖满足后原指令"}); e != nil {
		t.Fatal(e)
	}
	old, _ := h.store.Control(ctx, mid)
	*now = now.Add(time.Hour)
	h.tickControls(ctx)
	var dispatches int
	h.missionDispatchFn = func(_ context.Context, req SendRequest) (SendResult, error) {
		dispatches++
		if req.Prompt != "改为检查本机构建" {
			t.Errorf("wrong command: %s", req.Prompt)
		}
		return SendResult{ThreadID: "thr_owner", SessionID: "ses_owner"}, nil
	}
	req := MissionInstructRequest{Instruction: "改为检查本机构建", RequestID: "owner-action", fromOwnerWeb: true}
	res, err := h.InstructMission(ctx, mid, req)
	if err != nil || !res.Dispatched || res.Item.ID == "" {
		t.Fatalf("manual instruction stuck %+v %v", res, err)
	}
	oldRes, err := h.InstructMission(ctx, mid, req)
	if err != nil || oldRes.Item.ID != res.Item.ID || dispatches != 1 {
		t.Fatal("manual correction repeated")
	}
	if err = h.store.UpdateMissionStatus(ctx, dep, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	h.tickControl(ctx, mid, old)
	items, _ := h.store.ListMissionMailbox(ctx, mid)
	if len(items) != 1 || h.held(ctx, mid) {
		t.Fatalf("old condition survived %+v", items)
	}
}
func TestWaitForReleaseNeedsEvidence(t *testing.T) {
	h, dep, mid, _ := controlPair(t)
	ctx := t.Context()
	if e := h.store.UpdateMissionStatus(ctx, dep, domain.MissionCompleted); e != nil {
		t.Fatal(e)
	}
	q := waitRequest{Kind: "mission", Mission: dep, Released: true}
	if status := h.checkCondition(ctx, mid, store.MissionControl{}, q); status.ready || !status.ask {
		t.Fatal("manual completion woke a release-specific wait")
	}
	q.Released = false
	if status := h.checkCondition(ctx, mid, store.MissionControl{}, q); !status.ready || status.ask {
		t.Fatal("ordinary wait ignored completion")
	}
}

func TestClaimSurvivesDisconnectedCaller(t *testing.T) {
	h, _, mid, _ := controlPair(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	it, _, err := h.store.EnqueueMissionMailbox(ctx, mid, store.MissionMailboxItem{Instruction: "核对原指令"})
	if err != nil {
		t.Fatal(err)
	}
	h.missionDispatchFn = func(durable context.Context, req SendRequest) (SendResult, error) {
		cancel()
		if durable.Err() != nil {
			t.Error("HTTP disconnect cancelled a claimed instruction")
		}
		return SendResult{ThreadID: "thr_owner", SessionID: "ses_owner"}, nil
	}
	got, _, err := h.DispatchNextMissionItem(ctx, mid)
	if err != nil || got.ID != it.ID {
		t.Fatal(err, got)
	}
	items, e := h.store.ListMissionMailbox(t.Context(), mid)
	if e != nil || len(items) != 1 || items[0].SessionID != "ses_owner" {
		t.Fatalf("claim stranded %+v %v", items, e)
	}
}
func TestRepairStateCannotAdoptForeignChanges(t *testing.T) {
	now := time.Now()
	initial := store.MissionControl{Thread: "one", CWD: "/work/repo", Attempt: 2, Phase: "review", Asked: true, Job: &protocol.ProjectJob{Step: "check", Change: protocol.ProjectChange{Repository: "/work/repo", After: "verified"}}}
	for _, which := range []string{"same", "other", "dirty", "conflict", "integrated"} {
		state := initial
		job := *initial.Job
		state.Job = &job
		thread := state.Thread
		switch which {
		case "other":
			thread = "other"
		case "dirty":
			state.Job.Change.DirtyStart = true
		case "conflict":
			state.Job.Change.Conflict = "核对工作区"
		case "integrated":
			state.Job.Step = "release"
		}
		resumeState(&state, thread, now, false)
		if (state.Job != nil) != (which == "same") || state.Asked || state.Attempt != 0 || !state.AskAt.Equal(now.Add(time.Hour)) {
			t.Fatalf("%s: %+v", which, state)
		}
	}
}

func TestOnlyOneJobPerNodeDuringSelfUpgrade(t *testing.T) {
	now := time.Now()
	all := map[domain.MissionID]store.MissionControl{}
	add := func(mid domain.MissionID, node domain.NodeID, step, id string) {
		p := "checking"
		if step != "check" {
			p = "closing"
		}
		all[mid] = store.MissionControl{Phase: p, Node: node, Job: &protocol.ProjectJob{ID: id, Step: step}}
	}
	add("early", "a", "check", "job_a")
	add("late", "a", "check", "job_b")
	add("integrate", "a", "integrate", "job_c")
	add("release", "a", "release", "job_d")
	add("other", "b", "check", "job_c")
	for _, want := range []domain.MissionID{"release", "integrate", "early", "late"} {
		for i := 0; i < 24; i++ {
			got := firstProjectJobs(all, now)
			if len(got) != 2 || got["a"] != want || got["b"] != "other" {
				t.Fatalf("wanted %s, got %+v", want, got)
			}
		}
		delete(all, want)
	}
}
func TestInterruptedCheckRevalidatesSameSnapshotOnce(t *testing.T) {
	h, _, mid, now := controlPair(t)
	ctx := t.Context()
	const repo = "/work/repo"
	snap := protocol.ProjectChange{Repository: repo, Branch: "main", Base: strings.Repeat("b", 40), Before: strings.Repeat("c", 40), After: strings.Repeat("d", 40)}
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: store.MissionControl{
		Revision: 1, Node: "local", Phase: "checking", CWD: repo, Since: *now, AskAt: now.Add(time.Hour),
		Job: &protocol.ProjectJob{ID: domain.NewID("job"), Step: "check", Finish: "staging", Check: "regression", Change: snap},
	}, Now: *now})
	if err != nil {
		t.Fatal(err)
	}
	id := c.Job.ID
	interrupted := protocol.ProjectResult{Status: "interrupted", Summary: "进程已关闭"}
	h.recordProjectResult(ctx, mid, c, interrupted)
	again, _ := h.store.Control(ctx, mid)
	if again.Phase != "checking" || again.Rechecks != 1 || again.Job.ID == id || again.Job.Change != snap || again.Asked || again.AskAt != c.AskAt {
		t.Fatalf("bad recovery: %+v", again)
	}
	h.recordProjectResult(ctx, mid, again, interrupted)
	blocked, _ := h.store.Control(ctx, mid)
	if !blocked.Asked || blocked.Phase != "review" || blocked.Job.ID != again.Job.ID {
		t.Fatal("unbounded recheck", blocked)
	}
	if _, e := h.answerControl(ctx, mid, ownerAnswer{Generation: blocked.Generation, Instruction: "重新检查"}, false); e != nil {
		t.Fatal(e)
	}
	ready, _ := h.store.Control(ctx, mid)
	if ready.Asked || ready.Phase != "checking" || ready.Job.Change != snap || ready.Job.ID == blocked.Job.ID {
		t.Fatal("manual recheck lost the snapshot", ready)
	}
	items, _ := h.store.ListMissionMailbox(ctx, mid)
	if len(items) != 0 {
		t.Fatal("a check replayed a user command", items)
	}
	for _, step := range []string{"integrate", "release"} {
		ready.Job.Step = step
		if retryableSnapshot(ready) || isRecheck(ready, "重新检查") {
			t.Fatal("non-check operation was repeatable")
		}
	}
	ready.Job.Step = "check"
	ready.Job.Change.DirtyStart = true
	if retryableSnapshot(ready) {
		t.Fatal("dirty checkout automatically retried")
	}
}

func TestVerifiedDMProgressMatchesWebWithoutModel(t *testing.T) {
	h, binding, calls, _ := verifiedDMFixture(t)
	ctx := t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const marker = "交接清单仅本人可见"
	if _, _, err = h.store.CreateMission(ctx, domain.Mission{Title: marker, AgentID: ag.ID}, "核对进度", nil, nil, "owner"); err != nil {
		t.Fatal(err)
	}
	expect := h.progressSummary(ctx, true)
	if !strings.Contains(expect, marker) {
		t.Fatalf("web missing goal: %s", expect)
	}
	const asked = "现在在做什么，哪些做了，哪些还没做"
	progressAsked(t, h, asked)
	for _, tc := range []struct {
		id, key, kind string
		allow         bool
	}{
		{"owner", binding, "p2p", true}, {"unsigned", "", "p2p", false}, {"other", "old-binding", "p2p", false}, {"group", binding, "group", false},
	} {
		res, e := h.HandleFeishuInbound(ctx, FeishuInboundEvent{MessageID: "msg_" + tc.id, ChatID: "oc_qa", ChatType: tc.kind, SenderID: "ou_owner", MsgType: "text", Text: asked, ownerBinding: tc.key})
		if e != nil {
			t.Fatal(e)
		}
		if tc.allow && (res.RouteAction != "status_reply" || res.StatusText != expect) {
			t.Fatalf("verified reply %+v", res)
		}
		if !tc.allow && (res.RouteAction == "status_reply" || strings.Contains(res.StatusText, marker)) {
			t.Fatal("private owner progress disclosed")
		}
		if tc.allow {
			select {
			case cmd := <-calls:
				t.Fatalf("progress sent to %s", cmd.Harness)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
}

func TestOnlyRealControlInputsReceiveAttribution(t *testing.T) {
	h, _, mid, now := controlPair(t)
	ctx := t.Context()
	var message domain.MessageID = "input"
	var tid domain.ThreadID = "thread"
	next := store.MissionMailboxItem{AuthorID: "condition", Instruction: "原任务", ThreadID: tid, InputID: message, Reason: "本机验证通过"}
	if controlNotice(next) != "" {
		t.Fatal("caller-supplied author was mistaken for a Hub dispatch")
	}
	if _, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: store.MissionControl{Revision: 1, Thread: tid, Phase: "queued"}, Enqueue: &next, Now: *now}); err != nil {
		t.Fatal(err)
	}
	msgs := []domain.Message{
		{ID: message, SenderType: "user", SenderID: "mission", Content: "原任务"},
		{ID: "other", SenderType: "user", SenderID: "mission", Content: "原任务"},
	}
	h.labelPriorControlMessages(ctx, domain.Thread{ID: tid, MissionID: mid}, msgs)
	if msgs[0].SenderType != "system" || !strings.Contains(msgs[0].Content, next.Reason) || msgs[1].SenderType != "user" {
		t.Fatal("wrong attribution", msgs)
	}
}

func TestProgressQuestionIsTheWholeSentence(t *testing.T) {
	for _, q := range []string{
		"现在在做什么", "现在在做什么，哪些做了，哪些还没做", "你在忙什么？", "当前进度", "当前任务进度", "当前进度怎么样了？",
		"进展如何", "怎么样了", "hi，进度怎么样了", "麻烦看一下进度，谢谢", "有没有需要我处理的", "有哪些等我", "还有哪些任务",
		"跑完了吗", "还在跑吗", "好了吗", "status", "Status?",
		"有没有新的进展", "进度到哪一步了", "现在进展到哪一步了", "任务进行得怎么样了", "活干得怎么样了", "进展顺利吗", "你那边进度怎么样",
		"进度更新一下", "给个进度", "来个进度", "发我进度", "报一下进度", "进度说一下", "我想知道进度", "想看下进度",
		"最新进展", "最近进展如何", "进度咋样", "昨晚的任务怎么样了", "刚才的任务好了吗", "上午那个怎么样了", "刚刚那个跑完了吗",
		"那个任务怎么样了", "昨天的进度", "进度汇报一下",
	} {
		if !asksProgress(q) {
			t.Errorf("not answered: %s", q)
		}
	}
	for _, q := range []string{
		"", "？", "你好", "好的", "谢谢", "什么情况", "等我", "做完了吗", "任务做完了吗", "没有进展", "进度条", "git status", "status 500",
		"写一份本周项目进展周报", "CI 跑完了吗", "登录页修好了吗", "登录页修好了吗？另外把支付页也看一下", "现在在做什么，顺便把登录页改了",
		"看看哪些还没做，按优先级排一下", "为什么没有进度", "从哪能看到任务状态",
		"发布到哪一步了", "进度更新一下文档", "给个进度条", "来个进度页", "最新版本好了吗", "昨晚的构建怎么样了", "那个接口怎么样了",
		"这个状态是什么", "这个状态怎么样", "状态更新一下", "我想知道", "昨天", "最新", "那个任务", "报一下", "测试进行得怎么样了", "任务怎么跑", "活动进展",
	} {
		if asksProgress(q) {
			t.Errorf("swallowed: %q", q)
		}
	}
}
