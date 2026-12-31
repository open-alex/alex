package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// What counts as done is the owner's to say. Alex fills nothing in for him.
func TestHostedMissionKeepsTheOwnersMilestones(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	if err := h.store.UpsertNode(ctx, domain.Node{ID: "n", Name: "local"}); err != nil {
		t.Fatal(err)
	}
	folder := store.ProjectFolder{Path: "/work/app", NodeID: "n", VCS: "git"}
	pid, err := h.store.SaveProject(ctx, store.Project{Name: "app", Folders: []store.ProjectFolder{folder}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := h.store.SaveProject(ctx, store.Project{Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	policy := store.ProjectPolicy{NodeID: "n", Repository: folder.Path, Check: "regression", Finish: "staging", Branch: "main", Default: true}
	if err = h.store.SetProjectPolicy(ctx, pid, &policy); err != nil {
		t.Fatal(err)
	}
	create := func(project string, custom []string) domain.MissionID {
		t.Helper()
		body := map[string]any{"goal": "核对验收", "title": "发布", "project_id": project}
		if custom != nil {
			body["milestones"] = custom
		}
		b, e := json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/missions", strings.NewReader(string(b)))
		req.Header.Set("X-Alex-Web", "1")
		req.Header.Set("Origin", "http://localhost")
		req.RemoteAddr = "127.0.0.1:11011"
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, req)
		var got struct{ Revision domain.MissionRevision }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !slices.Equal(got.Revision.Milestones, custom) {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
		return got.Revision.MissionID
	}
	create(pid, nil)
	create(pid, []string{})
	create(other, nil)
	create("", nil)
	manual := []string{"本人核对演示", "确认后签收"}
	mid := create(pid, manual)
	if _, _, err = h.store.ReviseMission(ctx, mid, "更改目标", nil, []string{}, "owner", "改为手工核验"); err != nil {
		t.Fatal(err)
	}
	_, revs, err := h.store.GetMission(ctx, mid)
	if err != nil || len(revs) != 2 || !slices.Equal(revs[0].Milestones, manual) || len(revs[1].Milestones) != 0 {
		t.Fatalf("old criteria lost or explicit reset ignored: %+v, %v", revs, err)
	}
}

// alexsOwn is a mission that Alex opened itself, for one change.
func alexsOwn(t *testing.T, h *Hub) domain.MissionID {
	t.Helper()
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateMission(t.Context(), domain.Mission{AgentID: ag.ID, Title: "改一处错别字"}, "改一处错别字", nil, nil, alexAuthor)
	if err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func TestWhatHeReadsOfHisOwnCheck(t *testing.T) {
	commit := strings.Repeat("a", 40)
	after := func(t *testing.T, results ...protocol.ProjectResult) store.MissionControl {
		t.Helper()
		h, _, _, now := controlPair(t)
		mid := alexsOwn(t, h)
		_, err := h.store.ChangeControl(t.Context(), mid, store.ControlChange{Now: *now, State: store.MissionControl{Revision: 1, Phase: "checking", Job: &protocol.ProjectJob{ID: "job_test", Step: "check", Check: "npm test", Finish: "commit"}}})
		if err != nil {
			t.Fatal(err)
		}
		read := func() store.MissionControl {
			c, err := h.store.Control(t.Context(), mid)
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
		for _, r := range results {
			h.recordProjectResult(t.Context(), mid, read(), r)
		}
		return read()
	}
	pass := protocol.ProjectResult{Status: "passed", Summary: "npm test 通过", Commit: commit, Exam: []string{"package.json"}} // once in a copy, once more to commit it
	c := after(t, pass, pass)
	if c.Phase != "done" || strings.Count(c.Detail, "这次也改了检查要用的 package.json。") != 1 {
		t.Errorf("he is not told that the change touched its own check: %q", c.Detail)
	}
	c = after(t, protocol.ProjectResult{Status: "failed", Summary: strings.Repeat("ok 1 - something else\n", 40) + "not ok 41 - expected 42, got 41"})
	if u := c.Uncommitted; u == nil || !strings.HasSuffix(u.Why, "expected 42, got 41") || len(u.Why) > 400 {
		t.Errorf("he does not read why it failed: %+v", u)
	}
}

func TestProjectDeliveryReceipts(t *testing.T) {
	commit, hash := strings.Repeat("a", 40), strings.Repeat("b", 64)
	pass := protocol.ProjectResult{Status: "passed", Summary: "检查通过", Commit: commit, BinaryHash: hash}
	plain := protocol.ProjectResult{Status: "passed", Summary: "检查通过", Commit: commit}
	for _, tc := range []struct {
		name, check, finish string
		results             []protocol.ProjectResult
		done                bool
	}{
		{"empty-success", "go-test", "verify", []protocol.ProjectResult{{Status: "passed"}}, false},
		{"short-commit", "go-test", "verify", []protocol.ProjectResult{{Status: "passed", Summary: "通过", Commit: commit[:9]}}, false},
		{"missing-build", "regression", "staging", []protocol.ProjectResult{plain}, false},
		{"wrong-commit", "go-test", "commit", []protocol.ProjectResult{plain, {Status: "passed", Summary: "已集成", Commit: strings.Repeat("c", 40)}}, false},
		{"wrong-binary", "regression", "staging", []protocol.ProjectResult{pass, pass, {Status: "passed", Summary: "已切换", Commit: commit, BinaryHash: strings.Repeat("d", 64)}}, false},
		{"verify", "go-test", "verify", []protocol.ProjectResult{plain}, true},
		{"commit", "go-test", "commit", []protocol.ProjectResult{plain, plain}, true},
		{"regression-verify", "regression", "verify", []protocol.ProjectResult{pass}, true},
		{"regression-commit", "regression", "commit", []protocol.ProjectResult{pass, pass}, true},
		{"staging", "regression", "staging", []protocol.ProjectResult{pass, pass, pass}, true},
		{"own-command", "npm ci && npm test", "commit", []protocol.ProjectResult{plain, plain}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _, now := controlPair(t)
			mid := alexsOwn(t, h)
			ctx := t.Context()
			c := store.MissionControl{Revision: 1, Phase: "checking", Job: &protocol.ProjectJob{ID: "job_test", Step: "check", Check: tc.check, Finish: tc.finish}}
			var err error
			c, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: *now})
			if err != nil {
				t.Fatal(err)
			}
			for _, result := range tc.results {
				if c, err = h.store.Control(ctx, mid); err != nil {
					t.Fatal(err)
				}
				h.recordProjectResult(ctx, mid, c, result)
				c, err = h.store.Control(ctx, mid)
				if err != nil {
					t.Fatal(err)
				}
			}
			m, _, err := h.store.GetMission(ctx, mid)
			if err != nil {
				t.Fatal(err)
			}
			p, err := h.progress(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if tc.done {
				if m.Status != domain.MissionCompleted || !hasCard(p.Done, mid) || !c.VerifiedJob() {
					t.Fatalf("not completed: %+v", c)
				}
			} else if m.Status != domain.MissionActive || !hasCard(p.Owner, mid) || hasCard(p.Done, mid) || !c.Asked || c.Phase != "review" || len(c.Evidence) == 0 || c.Evidence[len(c.Evidence)-1].Passed {
				t.Fatalf("invalid receipt accepted: %+v", c)
			}
		})
	}
}

func TestProjectReleaseEvidence(t *testing.T) {
	r := protocol.ProjectResult{Status: "passed", Summary: "健康回读通过", Commit: strings.Repeat("a", 40), BinaryHash: strings.Repeat("b", 64)}
	c := store.MissionControl{Job: &protocol.ProjectJob{Step: "release", Check: "regression", Finish: "staging"}, Evidence: []store.CheckResult{
		{Step: "独立检查", Passed: true},
		{Step: "构建", Passed: true, Detail: r.Commit + " · " + r.BinaryHash},
		{Step: "分支集成", Passed: true},
	}}
	if problem := c.ReceiptProblem(r); problem != "" {
		t.Fatal("legacy build rejected", problem)
	}
	c.Evidence[1].Detail = "另一个版本"
	if c.ReceiptProblem(r) == "" {
		t.Fatal("accepted unrelated legacy build")
	}
	for i := range c.Evidence {
		c.Evidence[i].Commit = r.Commit
		c.Evidence[i].BinaryHash = r.BinaryHash
	}
	c.Evidence[2].Commit = strings.Repeat("e", 40)
	if c.ReceiptProblem(r) == "" {
		t.Fatal("accepted integration of another commit")
	}
	c.Evidence = c.Evidence[:2]
	if c.ReceiptProblem(r) == "" {
		t.Fatal("accepted missing integration")
	}
}

func TestAutoCloseRequiresVerifiedDelivery(t *testing.T) {
	for _, fault := range []string{"missing-health", "duplicate-deploy", "wrong-version", "unfinished-step"} {
		t.Run(fault, func(t *testing.T) {
			h, _, mid, now := controlPair(t)
			ctx := t.Context()
			c := store.MissionControl{Revision: 1, Phase: "done", Job: &protocol.ProjectJob{Step: "release", Check: "regression", Finish: "staging"}}
			r := protocol.ProjectResult{Status: "passed", Summary: "通过", Commit: strings.Repeat("a", 40), BinaryHash: strings.Repeat("b", 64)}
			for _, step := range []string{"独立检查", "构建", "分支集成", "演练部署", "健康回读"} {
				recordEvidence(&c, step, r, *now)
			}
			switch fault {
			case "missing-health":
				c.Evidence = c.Evidence[:4]
			case "duplicate-deploy":
				c.Evidence = append(c.Evidence, c.Evidence[3])
			case "wrong-version":
				c.Evidence[2].BinaryHash = strings.Repeat("c", 64)
			case "unfinished-step":
				c.Job.Step = "integrate"
			}
			_, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: *now, Complete: true})
			if !errors.Is(err, store.ErrStaleControl) {
				t.Fatalf("invalid completion returned %v", err)
			}
			report, err := h.auditAnswer(ctx, mid)
			if err != nil || !strings.Contains(report, "尚未完结") {
				t.Fatalf("unexpected audit %q, %v", report, err)
			}
		})
	}
}

func TestAmbiguousReleaseNeedsOwnerReview(t *testing.T) {
	h, _, _, now := controlPair(t)
	mid := alexsOwn(t, h)
	ctx := t.Context()
	c := store.MissionControl{Revision: 1, Phase: "closing", Uncommitted: &store.Uncommitted{}, Job: &protocol.ProjectJob{Step: "release", Check: "regression", Finish: "staging"}}
	r := protocol.ProjectResult{Status: "passed", Summary: "已切换", Commit: strings.Repeat("a", 40), BinaryHash: strings.Repeat("b", 64)}
	for _, step := range []string{"独立检查", "构建", "分支集成"} {
		recordEvidence(&c, step, r, *now)
	}
	c.Evidence = append(c.Evidence, c.Evidence[2])
	h.recordProjectResult(ctx, mid, c, r)
	p, err := h.progress(ctx)
	if err != nil || !hasCard(p.Owner, mid) || hasCard(p.Done, mid) {
		t.Fatalf("expected owner review, got %+v, %v", p, err)
	}
	report, err := h.auditAnswer(ctx, mid)
	if err != nil || !strings.Contains(report, "尚未完结") || !strings.Contains(report, "分支集成 · 未满足 · 收到重复回执") {
		t.Fatalf("unexpected audit %q, %v", report, err)
	}
}

func TestResumeRequiresTheSamePolicyAndGoal(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	ag, per, e := h.EnsureDefaults(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if err := h.store.UpsertNode(ctx, domain.Node{ID: "node", Name: "local"}); err != nil {
		t.Fatal(err)
	}
	folder := store.ProjectFolder{Path: "/work/repo", NodeID: "node", VCS: "git"}
	pid, e := h.store.SaveProject(ctx, store.Project{Name: "project", Folders: []store.ProjectFolder{folder}})
	if e != nil {
		t.Fatal(e)
	}
	policy := store.ProjectPolicy{NodeID: folder.NodeID, Repository: folder.Path, Check: "go-test", Finish: "verify"}
	set := func() {
		t.Helper()
		if e := h.store.SetProjectPolicy(ctx, pid, &policy); e != nil {
			t.Fatal(e)
		}
	}
	set()
	m, _, e := h.store.CreateLinkedMission(ctx, domain.Mission{AgentID: ag.ID, Title: "test"}, "goal", nil, nil, "owner", pid, "")
	if e != nil {
		t.Fatal(e)
	}
	chat, err := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "test", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	th, err := h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: m.ID}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	params := protocol.DispatchCommandParams{CWD: folder.Path}
	project := h.observeProject(ctx, SendRequest{ownerBinding: webOwner}, th, &params, folder.NodeID)
	saved := store.Delivery{ProjectID: project.ID, Item: store.MissionMailboxItem{MissionID: m.ID, NodeID: folder.NodeID, ProjectScope: h.projectScope(ctx, project, m.ID)}}
	restore := func(want bool) {
		t.Helper()
		next := protocol.DispatchCommandParams{CWD: folder.Path}
		if ok := h.restoreObservation(ctx, saved, th, &next); ok != want || ok && next.ObserveRepo != folder.Path {
			t.Fatalf("restored=%v repo=%q, wanted %v", ok, next.ObserveRepo, want)
		}
	}
	restore(true)
	policy.Finish = "commit"
	policy.Branch = "main"
	set()
	restore(false)
	policy.Finish = "verify"
	policy.Branch = ""
	set()
	restore(true)
	if _, _, err = h.store.ReviseMission(ctx, m.ID, "another goal", nil, nil, "owner", "scope changed"); err != nil {
		t.Fatal(err)
	}
	restore(false)
}

// changed ends a turn that left something new in the hosted checkout.
func changed(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams) {
	t.Helper()
	finishWith(t, h, cmd, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "b", After: "c"}})
}

// passes lets a device report every step the policy asks for as done.
func passes(t *testing.T, h *Hub, mid domain.MissionID) {
	t.Helper()
	for range 3 {
		c, err := h.store.Control(t.Context(), mid)
		if err != nil {
			t.Fatal(err)
		}
		if c.Job == nil || c.Asked || c.Phase == "done" {
			return
		}
		if c.Job.Step == "integrate" {
			at := checkoutOf(h, c.Job.Change.After)
			at.head, at.committed = strings.Repeat("a", 40), c.Job.Change.After
		}
		h.recordProjectResult(t.Context(), mid, c, protocol.ProjectResult{Status: "passed", Summary: "检查通过", Commit: strings.Repeat("a", 40), BinaryHash: strings.Repeat("b", 64)})
	}
}

func missionStatus(t *testing.T, h *Hub, mid domain.MissionID) domain.MissionStatus {
	t.Helper()
	m, _, err := h.store.GetMission(t.Context(), mid)
	if err != nil {
		t.Fatal(err)
	}
	return m.Status
}

func board(t *testing.T, h *Hub) Progress {
	t.Helper()
	p, err := h.progress(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A check that passes says that this step broke nothing, not that all the owner
// asked for is done. Only they can say that.
func TestOwnersGoalIsDoneWhenTheySaySo(t *testing.T) {
	for name, given := range map[string][]string{
		"没写完成标准":    nil,
		"写了两条":      {"接口改完", "文档更新"},
		"以前替本人填的标准": {"独立检查通过", "提交已进入目标分支"},
	} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			id := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "先修接口，再补文档，最后部署，你盯到底"}, viaLocal).ThreadID
			cmd := nextDispatch(t, cmds)
			told := asks(t, h, cmd, map[string]any{"action": "goal", "goal": "接口和文档一致", "milestones": given})["receipt"].(string)
			mid := mustThread(t, h, id).MissionID
			if _, revs, err := h.store.GetMission(t.Context(), mid); err != nil || !slices.Equal(revs[0].Milestones, given) {
				t.Errorf("Alex made up what counts as done: %q %v", revs[0].Milestones, err)
			}
			if given == nil && strings.Contains(told, "完成标准") {
				t.Errorf("and told the owner %q", told)
			}
			changed(t, h, cmd)
			passes(t, h, mid)
			if missionStatus(t, h, mid) != domain.MissionActive {
				t.Fatal("closed after its first step")
			}
			p := board(t, h)
			i := slices.IndexFunc(p.Owner, func(it ProgressItem) bool { return it.Mission == mid })
			if i < 0 || p.Owner[i].Phase != "confirm" || p.Owner[i].Generation == "" || p.Owner[i].Thread != id {
				t.Fatalf("not asked whether it is done: %+v", p.Owner)
			}
			// Everything the button needs comes with the card.
			all := []int{}
			for n := range p.Owner[i].Criteria {
				all = append(all, n)
			}
			if !slices.Equal(p.Owner[i].Criteria, given) {
				t.Errorf("asked about %q", p.Owner[i].Criteria)
			}
			if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/workspace", map[string]any{"action": "complete", "checked": all, "revision": p.Owner[i].Revision}, nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			if p = board(t, h); !hasCard(p.Done, mid) || hasCard(p.Owner, mid) {
				t.Fatalf("the owner's word did not close it: %+v", p)
			}
		})
	}
}

// What nobody set a goal for is a small thing of its own. It neither moves nor
// closes a goal that happens to be the only one in the project.
func TestASmallFixIsNotPartOfAnotherGoal(t *testing.T) {
	h, cmds := ownerSite(t)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把登录页做到上线"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	big := domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线"})["mission_id"].(string))
	finishReply(t, h, cmd)
	id := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "README 里有个错别字，改一下"}, viaLocal).ThreadID
	changed(t, h, nextDispatch(t, cmds))
	small := mustThread(t, h, id).MissionID
	if small == "" || small == big {
		t.Fatalf("the fix belongs to %q, the goal is %q", small, big)
	}
	passes(t, h, small)
	if got := missionStatus(t, h, small); got != domain.MissionCompleted {
		t.Errorf("the fix is %s", got)
	}
	if got := missionStatus(t, h, big); got != domain.MissionActive {
		t.Errorf("the goal is %s", got)
	}
}

// A conversation goes on after its goal is done. What it changes then is looked
// after like any other change, and what the goal came to stays as it was.
func TestAfterTheGoalIsDone(t *testing.T) {
	h, cmds := ownerSite(t)
	id := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页你盯到上线"}, viaLocal).ThreadID
	cmd := nextDispatch(t, cmds)
	first := domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线"})["mission_id"].(string))
	changed(t, h, cmd)
	passes(t, h, first)
	// He says so here. Had he pressed the button instead, what he says next would
	// take the goal up again, see TestWordsAfterTheButtonTakeTheGoalUpAgain.
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页就到这里吧", "thread_id": string(id)}, viaLocal)
	cmd = nextDispatch(t, cmds)
	asks(t, h, cmd, map[string]any{"action": "confirm_done", "generation": controlOf(t, h, id).Generation})
	finishReply(t, h, cmd)
	if got := missionStatus(t, h, first); got != domain.MissionCompleted {
		t.Fatalf("the goal is %s", got)
	}
	before := board(t, h).Done
	say := func(prompt string) protocol.DispatchCommandParams {
		t.Helper()
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": prompt, "thread_id": string(id)}, viaLocal)
		cmd := nextDispatch(t, cmds)
		if cmd.ObserveRepo != hostedRepo {
			t.Fatalf("nobody looks after what %q changes", prompt)
		}
		return cmd
	}

	finishReply(t, h, say("标题现在是什么颜色"))
	if got := mustThread(t, h, id).MissionID; got != first {
		t.Fatalf("a question made a task: %q", got)
	}

	changed(t, h, say("标题再改大一点"))
	second := mustThread(t, h, id).MissionID
	if second == first {
		t.Fatal("the change is nobody's")
	}
	passes(t, h, second)
	if got := missionStatus(t, h, second); got != domain.MissionCompleted {
		t.Errorf("the change is %s", got)
	}
	if _, it := placed(t, h, ofMission(second)); it.Title != "标题再改大一点" {
		t.Errorf("the change is called %q", it.Title)
	}
	was := slices.IndexFunc(before, ofMission(first))
	is := slices.IndexFunc(board(t, h).Done, ofMission(first))
	if was < 0 || is < 0 || !reflect.DeepEqual(before[was], board(t, h).Done[is]) {
		t.Errorf("the goal looks different now: %+v, was %+v", board(t, h).Done, before)
	}
	var page struct{ Threads []domain.Thread }
	if w := webCall(t, h, "GET", "/api/v1/missions/"+string(first), nil, nil); json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Threads) != 1 || page.Threads[0].ID != id {
		t.Errorf("the goal has lost its conversation: %s", w.Body)
	}

	cmd = say("注册页你也盯到上线")
	third := domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "goal": "注册页上线"})["mission_id"].(string))
	changed(t, h, cmd)
	if third == second || third == first || mustThread(t, h, id).MissionID != third || missionStatus(t, h, third) != domain.MissionActive {
		t.Errorf("the next goal is %q", third)
	}
	if _, it := placed(t, h, ofMission(third)); it.Phase != "checking" {
		t.Errorf("its first change is not looked after: %+v", it)
	}
}

// A goal he ticked off on a page is open again as soon as he says more in its
// conversation. The change he asks for then is part of it, and he has the last word.
func TestWordsAfterTheButtonTakeTheGoalUpAgain(t *testing.T) {
	h, cmds := ownerSite(t)
	id := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页你盯到上线"}, viaLocal).ThreadID
	cmd := nextDispatch(t, cmds)
	goal := domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线"})["mission_id"].(string))
	changed(t, h, cmd)
	passes(t, h, goal)
	if w := webCall(t, h, "POST", "/api/v1/missions/"+string(goal)+"/workspace", map[string]any{"action": "complete", "checked": []int{}, "revision": 1}, nil); w.Code != http.StatusOK || missionStatus(t, h, goal) != domain.MissionCompleted {
		t.Fatal(w.Code, w.Body)
	}
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "标题再改大一点", "thread_id": string(id)}, viaLocal)
	finishWith(t, h, nextDispatch(t, cmds), map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "b", Before: "c", After: "d"}})
	if got := mustThread(t, h, id).MissionID; got != goal || missionStatus(t, h, goal) != domain.MissionActive {
		t.Fatalf("the change went to %q, not to the goal %q", got, goal)
	}
	passes(t, h, goal)
	if lanes, it := placed(t, h, ofMission(goal)); !slices.Equal(lanes, []string{"等你"}) || it.Phase != "confirm" {
		t.Fatalf("%v %+v", lanes, it)
	}
}

// Work that waits for a release goes on once the owner has confirmed it.
func TestReleaseWaitTakesTheOwnersWord(t *testing.T) {
	h, dep, mid, now := controlPair(t)
	ctx := t.Context()
	if _, err := h.store.ChangeControl(ctx, dep, store.ControlChange{State: store.MissionControl{Revision: 1, Phase: "checking", Job: &protocol.ProjectJob{ID: "job", Step: "check", Check: "regression", Finish: "staging"}}, Now: *now}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Released: true, Instruction: "核对线上"}); err != nil {
		t.Fatal(err)
	}
	passes(t, h, dep)
	c, err := h.store.Control(ctx, dep)
	if err != nil || missionStatus(t, h, dep) != domain.MissionActive {
		t.Fatalf("closed by itself: %+v %v", c, err)
	}
	if err = h.store.ChangeMission(ctx, dep, store.MissionChange{Action: "complete", Checked: &[]int{}, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(conditionInterval)
	h.tickControls(ctx)
	if c, err = h.store.Control(ctx, mid); err != nil || c.WaitID != "" {
		t.Fatalf("still waits: %+v %v", c, err)
	}
}
