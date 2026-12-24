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

func TestDeliveryChecklistUsesFullPolicy(t *testing.T) {
	h, _, _, now := controlPair(t)
	mid := alexsOwn(t, h)
	ctx := t.Context()
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: store.MissionControl{Revision: 1, Phase: "checking", Job: &protocol.ProjectJob{ID: "job", Step: "check", Finish: "staging", Check: "regression"}}, Now: *now})
	if err == nil {
		c, err = h.store.Control(ctx, mid)
	}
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
		report, e := h.auditAnswer(ctx, mid)
		if e != nil || strings.Contains(report, "演练站已更新到这个版本，没有推送") != (n == 5) || strings.Contains(report, "已核验") || strings.Count(report, "无法判断") != 5-n {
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
	h, dep, _, now := controlPair(t)
	mid := alexsOwn(t, h)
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
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: store.MissionControl{Revision: 1, Phase: "checking", Job: &protocol.ProjectJob{ID: "job", Step: "check", Finish: "staging", Check: "regression"}}, Now: *now})
	if err == nil {
		c, err = h.store.Control(ctx, mid)
	}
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
	h, _, _, now := controlPair(t)
	mid := alexsOwn(t, h)
	ctx := t.Context()
	cover := handsOver(t, h)
	task, err := h.store.CreateTask(ctx, domain.Task{MissionID: mid, Title: "复核结果", Status: domain.TaskDone})
	if err != nil {
		t.Fatal(err)
	}
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{Now: *now, State: store.MissionControl{
		Revision: 1, Phase: "checking",
		Job: &protocol.ProjectJob{ID: "job", Step: "check", Check: "go-test", Finish: "verify"},
	}})
	if err == nil {
		c, err = h.store.Control(ctx, mid)
	}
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
		audit, err := h.auditAnswer(ctx, mid)
		if err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{"progress": p.summaryText(nil), "handover": report, "audit": audit} {
			if strings.Contains(body, "检查通过，改动还没有提交") != verified || (!verified && !strings.Contains(body, "1 个子任务未完成")) {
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
	if _, _, err := h.store.ReviseMission(ctx, mid, "核对提交", nil, []string{"检查", "复核"}, alexAuthor, "追加复核"); err != nil {
		t.Fatal(err)
	}
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{Now: *now, State: store.MissionControl{
		Revision: 2, Phase: "checking",
		Job: &protocol.ProjectJob{ID: "job", Step: "check", Check: "go-test", Finish: "verify"},
	}})
	if err == nil {
		c, err = h.store.Control(ctx, mid)
	}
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

// Every end says how far it got. None of them pushes, and "做完了吗" must not
// be answered as if the owner's goal were finished by a passing check.
func TestDoneSaysHowFarItGot(t *testing.T) {
	for finish, want := range map[string]string{
		"verify":  "检查通过，改动还没有提交",
		"commit":  "检查通过，已提交到 笔记本 的 main，没有推送",
		"staging": "演练站已更新到这个版本，没有推送",
	} {
		t.Run(finish, func(t *testing.T) {
			for _, own := range []bool{true, false} {
				h, _, mid, now := controlPair(t)
				ctx := t.Context()
				if err := h.store.UpsertNode(ctx, domain.Node{ID: "nod_laptop", Name: "笔记本"}); err != nil {
					t.Fatal(err)
				}
				if own {
					mid = alexsOwn(t, h)
				}
				job := &protocol.ProjectJob{ID: "job", Step: "check", Check: "regression", Finish: finish, Change: protocol.ProjectChange{Branch: "main"}}
				if _, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: store.MissionControl{Revision: 1, Phase: "checking", Node: "nod_laptop", Job: job}, Now: *now}); err != nil {
					t.Fatal(err)
				}
				passes(t, h, mid)
				says := func(when string, parts ...string) {
					t.Helper()
					audit, err := h.auditAnswer(ctx, mid)
					if err != nil {
						t.Fatal(err)
					}
					for name, text := range map[string]string{"audit": audit, "progress": h.progressSummary(ctx, false)} {
						for _, part := range append(parts, want) {
							if !strings.Contains(text, part) {
								t.Errorf("%s %s lacks %q: %s", when, name, part, text)
							}
						}
						if strings.Contains(text, "核验完结") || strings.Contains(text, "已交付") {
							t.Errorf("%s %s claims too much: %s", when, name, text)
						}
					}
				}
				if own {
					says("closed by its check")
					continue
				}
				says("checked", "等你确认是否做完")
				if err := h.store.ChangeMission(ctx, mid, store.MissionChange{Action: "complete", Checked: &[]int{}, Revision: 1}); err != nil {
					t.Fatal(err)
				}
				says("confirmed", "你已确认做完")
			}
		})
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
	body, err := after.auditAnswer(ctx, mid)
	if err != nil {
		t.Fatal(err)
	}
	for _, str := range []string{"第 2 版", "之前只看到了构建成功", "已建立回读 · 已勾选", "通过真机核对 · 待核对", "尚未完结"} {
		if !strings.Contains(body, str) {
			t.Errorf("lost %q: %s", str, body)
		}
	}
	ambiguous, err := missionReport(ctx, after, domain.Thread{}, "", false)
	if err != nil || ambiguous["mission_id"] != nil || ambiguous["report"] == "" { // which one is meant is up to the model
		t.Fatalf("guessed mission %v %v", ambiguous, err)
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
	req := MissionInstructRequest{Instruction: "改为检查本机构建", RequestID: "owner-action", ownerEntry: "web"}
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

// The owner's word starts the count of tries and the clock anew. What was changed
// stays on record with whatever held it, wherever he says it.
func TestTheOwnersWordKeepsWhatIsNotCommitted(t *testing.T) {
	now := time.Now()
	for _, thread := range []domain.ThreadID{"one", "other"} {
		for _, hold := range []store.Hold{store.HoldHalf, store.HoldFailed, store.HoldBlocked, store.HoldAsk, store.HoldFree, store.HoldRevised, store.HoldStopped} {
			u := store.Uncommitted{Node: "nod", Files: []string{"a.go"}, Hold: hold, Why: "原因", Threads: []domain.ThreadID{"one"}}
			state := store.MissionControl{Thread: "one", Attempt: 2, Phase: "review", Asked: true, Uncommitted: &u, Job: &protocol.ProjectJob{Step: "check"}, Evidence: []store.CheckResult{{Step: "独立检查"}}}
			resumeState(&state, thread, now, false)
			if state.Uncommitted.Hold != hold || state.Job == nil || len(state.Evidence) != 1 || state.Asked || state.Attempt != 0 || state.Thread != thread || !state.AskAt.Equal(now.Add(time.Hour)) {
				t.Fatalf("%s: %+v", hold, state)
			}
		}
	}
}

func TestOnlyOneJobPerNodeDuringSelfUpgrade(t *testing.T) {
	all := map[domain.MissionID]store.MissionControl{}
	add := func(mid domain.MissionID, node domain.NodeID, step, id string) {
		p := "checking"
		if step != "check" {
			p = "closing"
		}
		all[mid] = store.MissionControl{Phase: p, Node: node, Job: &protocol.ProjectJob{ID: id, Step: step}, Uncommitted: &store.Uncommitted{Node: node}}
	}
	add("early", "a", "check", "job_a")
	add("late", "a", "check", "job_b")
	add("integrate", "a", "integrate", "job_c")
	add("release", "a", "release", "job_d")
	add("other", "b", "check", "job_c")
	add("changed", "a", "integrate", "job_0")
	all["changed"].Uncommitted.Look = true // nothing goes on there until the device has told what lies there now
	for _, want := range []domain.MissionID{"release", "integrate", "early", "late", "changed"} {
		for i := 0; i < 24; i++ {
			got := firstProjectJobs(all)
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
	if err == nil {
		c, err = h.store.Control(ctx, mid)
	}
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
	if u := ready.Uncommitted; ready.Asked || ready.Job != nil || !u.Look || u.Hold != "" || u.Change != snap { // what lies there by now, once the device can be asked
		t.Fatal("manual recheck lost the snapshot", ready)
	}
	items, _ := h.store.ListMissionMailbox(ctx, mid)
	if len(items) != 0 {
		t.Fatal("a check replayed a user command", items)
	}
	// What may have been committed already is not done again by itself.
	for _, step := range []string{"integrate", "release"} {
		c, _ := h.store.Control(ctx, mid)
		job := *again.Job
		job.Step = step
		c.Job, c.Phase, c.Rechecks, c.Uncommitted.Hold = &job, "closing", 0, ""
		if c, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: *now}); err != nil {
			t.Fatal(err)
		}
		h.recordProjectResult(ctx, mid, c, interrupted)
		if after, _ := h.store.Control(ctx, mid); !after.Asked || after.Phase != "review" {
			t.Fatalf("%s was repeated: %+v", step, after)
		}
		if step == "integrate" { // the files are still there, and he may have them checked
			if after, _ := h.store.Control(ctx, mid); !isRecheck(after, "重新检查") {
				t.Fatalf("no way on: %+v", after)
			}
		} else if after, _ := h.store.Control(ctx, mid); isRecheck(after, "重新检查") {
			t.Fatalf("a release was repeatable: %+v", after)
		}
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
	expect := h.progressSummary(ctx, false)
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
