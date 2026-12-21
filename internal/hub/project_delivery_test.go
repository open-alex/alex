package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestHostedMissionCapturesProjectDefaultsOnlyAtCreation(t *testing.T) {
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
	want := projectMilestones(policy)
	create := func(project string, custom, expected []string) domain.MissionID {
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
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !slices.Equal(got.Revision.Milestones, expected) {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
		return got.Revision.MissionID
	}
	mid := create(pid, nil, want)
	create(pid, []string{}, want)
	manual := []string{"本人核对演示", "确认后签收"}
	create(pid, manual, manual)
	create(other, nil, nil)
	create("", nil, nil)
	if err = h.store.SetProjectPolicy(ctx, pid, nil); err != nil {
		t.Fatal(err)
	}
	create(pid, nil, nil)
	if _, _, err = h.store.ReviseMission(ctx, mid, "更改目标", nil, []string{}, "owner", "改为手工核验"); err != nil {
		t.Fatal(err)
	}
	_, revs, err := h.store.GetMission(ctx, mid)
	if err != nil || len(revs) != 2 || !slices.Equal(revs[0].Milestones, want) || len(revs[1].Milestones) != 0 {
		t.Fatalf("old criteria lost or explicit reset ignored: %+v, %v", revs, err)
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, mid, now := controlPair(t)
			ctx := t.Context()
			c := store.MissionControl{Revision: 1, AutoClose: true, Phase: "checking", Job: &protocol.ProjectJob{ID: "job_test", Step: "check", Check: tc.check, Finish: tc.finish}}
			var err error
			c, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: *now})
			if err != nil {
				t.Fatal(err)
			}
			for _, result := range tc.results {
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
			c := store.MissionControl{Revision: 1, AutoClose: true, Phase: "done", Job: &protocol.ProjectJob{Step: "release", Check: "regression", Finish: "staging"}}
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
			report, err := h.auditAnswer(ctx, mid, false)
			if err != nil || !strings.Contains(report, "尚未完结") {
				t.Fatalf("unexpected audit %q, %v", report, err)
			}
		})
	}
}

func TestAmbiguousReleaseNeedsOwnerReview(t *testing.T) {
	h, _, mid, now := controlPair(t)
	ctx := t.Context()
	c := store.MissionControl{Revision: 1, AutoClose: true, Phase: "closing", Job: &protocol.ProjectJob{Step: "release", Check: "regression", Finish: "staging"}}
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
	report, err := h.auditAnswer(ctx, mid, false)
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
	th, err := h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	params := protocol.DispatchCommandParams{CWD: folder.Path}
	project := h.observeProject(ctx, SendRequest{ownerBinding: localWebBinding}, th, &params, folder.NodeID)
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
